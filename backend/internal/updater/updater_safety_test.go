package updater

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"vigil/internal/config"
	"vigil/internal/docker"
	"vigil/internal/models"
	"vigil/internal/notification"
	"vigil/internal/registry"
	"vigil/internal/store"
)

// 本文件补充 updater_branches_test.go 未覆盖的安全路径：
//   - 拉取后的摘要与 registry 判定不一致时进入 verify 失败且绝不重建；
//   - 回滚失败/成功时的历史状态与通知内容；
//   - 创建请求失败但容器已按原名落地时，回滚前要补偿删除占名容器；
//   - 无法识别自身容器时 fail-closed 不动任何容器；
//   - 单飞锁在 Run/UpdateOne/StartOne 三处入口的原子拒绝。

// capturedMessage 是 webhook 渠道收到的载荷（只取断言需要的字段）。
type capturedMessage struct {
	Title    string `json:"title"`
	Message  string `json:"message"`
	Markdown string `json:"markdown"`
}

// webhookCapture 启动假 webhook 接收端，把通知载荷送进通道供断言，
// 避免为验证异步 fanout 而固定 sleep。
type webhookCapture struct {
	url string
	ch  chan capturedMessage
}

func newWebhookCapture(t *testing.T) *webhookCapture {
	t.Helper()
	c := &webhookCapture{ch: make(chan capturedMessage, 8)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var msg capturedMessage
		_ = json.Unmarshal(body, &msg) // 解不出时留零值，由断言阶段报错
		c.ch <- msg
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	c.url = srv.URL
	return c
}

// wait 等待一条通知；超时即失败。
func (c *webhookCapture) wait(t *testing.T) capturedMessage {
	t.Helper()
	select {
	case msg := <-c.ch:
		return msg
	case <-time.After(5 * time.Second):
		t.Fatal("webhook notification was not delivered")
		return capturedMessage{}
	}
}

// addWebhookChannel 注册一个指向假接收端的启用渠道。
func addWebhookChannel(t *testing.T, st *store.Store, url string) {
	t.Helper()
	cfg, err := json.Marshal(map[string]string{"url": url})
	if err != nil {
		t.Fatalf("marshal channel config: %v", err)
	}
	if _, err := st.CreateChannel("webhook", "test-hook", string(cfg), true); err != nil {
		t.Fatalf("create webhook channel: %v", err)
	}
}

func TestUpdateVerifyFailsWhenPulledDigestDiffersFromRegistry(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(*branchStub)
		wantInErr string
	}{
		{
			name:      "pulled digest differs from registry digest",
			mutate:    func(s *branchStub) { s.pulledDigests = []string{"nginx@sha256:someone-else"} },
			wantInErr: "does not match registry",
		},
		{
			name:      "pulled image carries no digest at all",
			mutate:    func(s *branchStub) { s.pulledDigests = nil },
			wantInErr: "does not match registry",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newBranchStub(t)
			tc.mutate(s)
			u, st := s.updater(t, false)

			u.Run(context.Background())

			// verify 阶段失败必须发生在任何容器写操作之前
			if got := s.stopCalls.Load(); got != 0 {
				t.Errorf("stop calls=%d, want 0 (verify failure must not touch the container)", got)
			}
			if got := s.createCalls.Load(); got != 0 {
				t.Errorf("create calls=%d, want 0 (verify failure must not rebuild)", got)
			}
			list, err := st.ListContainerUpdates(10)
			if err != nil || len(list) != 1 {
				t.Fatalf("history=%+v err=%v", list, err)
			}
			rec := list[0]
			if rec.Status != models.ContainerUpdateFailed {
				t.Errorf("status=%q, want failed", rec.Status)
			}
			if !strings.HasPrefix(rec.Error, "verify:") {
				t.Errorf("error=%q, want verify: prefix", rec.Error)
			}
			if !strings.Contains(rec.Error, tc.wantInErr) {
				t.Errorf("error=%q, want substring %q", rec.Error, tc.wantInErr)
			}
			// 拉取发生过了，新镜像信息应留痕便于人工核对
			if rec.NewImageID != branchNewImageID {
				t.Errorf("new image id=%q, want %q", rec.NewImageID, branchNewImageID)
			}
		})
	}
}

func TestUpdateRollbackFailureNotifiesOperator(t *testing.T) {
	s := newBranchStub(t)
	s.newHealth = "unhealthy"
	s.renameBackStatus = http.StatusInternalServerError // 回滚改名失败
	u, st := s.updater(t, false)
	hook := newWebhookCapture(t)
	addWebhookChannel(t, st, hook.url)

	u.Run(context.Background())

	list, err := st.ListContainerUpdates(10)
	if err != nil || len(list) != 1 {
		t.Fatalf("history=%+v err=%v", list, err)
	}
	rec := list[0]
	if rec.Status != models.ContainerUpdateFailed {
		t.Fatalf("status=%q, want failed when rollback cannot complete", rec.Status)
	}
	if !strings.Contains(rec.Error, "回滚未完成，请人工检查旧容器") {
		t.Errorf("error=%q, want manual-intervention hint", rec.Error)
	}
	if !strings.Contains(rec.Error, "备份容器") {
		t.Errorf("error=%q, want backup container name for manual recovery", rec.Error)
	}

	msg := hook.wait(t)
	if !strings.Contains(msg.Message, "回滚: 未完成") {
		t.Errorf("notification text=%q, want rollback-failed wording", msg.Message)
	}
	if !strings.Contains(msg.Message, "health") {
		t.Errorf("notification text=%q, want failing stage", msg.Message)
	}
	if !strings.Contains(msg.Markdown, "未完成") {
		t.Errorf("notification markdown=%q, want rollback-failed wording", msg.Markdown)
	}
	if !strings.Contains(msg.Message, "nginx") {
		t.Errorf("notification text=%q, want container name", msg.Message)
	}
}

func TestUpdateRollbackSuccessNotifiesRecovery(t *testing.T) {
	s := newBranchStub(t)
	s.newHealth = "unhealthy"
	u, st := s.updater(t, false)
	hook := newWebhookCapture(t)
	addWebhookChannel(t, st, hook.url)

	u.Run(context.Background())

	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateRolledBack {
		t.Fatalf("history=%+v, want single rolled-back record", list)
	}

	msg := hook.wait(t)
	if !strings.Contains(msg.Message, "回滚: 已完成") {
		t.Errorf("notification text=%q, want rollback-done wording", msg.Message)
	}
	if strings.Contains(msg.Message, "未完成") {
		t.Errorf("notification text=%q, must not ask for manual intervention", msg.Message)
	}
}

func TestRunFailsClosedWhenSelfContainerIsUnknown(t *testing.T) {
	s := newBranchStub(t)
	u, st := s.updater(t, false)
	u.selfID = "" // 无法确认哪个容器是自己

	if !u.Run(context.Background()) {
		t.Fatal("Run should report a completed (no-op) cycle when self id is unknown")
	}
	if got := s.pullCalls.Load(); got != 0 {
		t.Errorf("pull calls=%d, want 0", got)
	}
	if got := s.stopCalls.Load(); got != 0 {
		t.Errorf("stop calls=%d, want 0 (must never stop anything without self id)", got)
	}
	if got := s.createCalls.Load(); got != 0 {
		t.Errorf("create calls=%d, want 0", got)
	}
	if list, _ := st.ListContainerUpdates(10); len(list) != 0 {
		t.Fatalf("history=%+v, want empty", list)
	}
	if u.CanManage() {
		t.Error("CanManage should be false without a self id")
	}
}

func TestSingleFlightRejectsConcurrentEntries(t *testing.T) {
	s := newBranchStub(t)
	u, st := s.updater(t, false)

	u.running.Store(true) // 模拟已有更新在跑（手动更新或上一轮 Run）
	if u.Run(context.Background()) {
		t.Error("Run should be skipped while another update holds the lock")
	}
	if u.UpdateOne(context.Background(), "nginx") {
		t.Error("UpdateOne should be rejected while another update holds the lock")
	}
	if u.StartOne(context.Background(), "nginx") {
		t.Error("StartOne should be rejected while another update holds the lock")
	}
	if !u.IsRunning() {
		t.Error("IsRunning should still report the forced-running state")
	}
	if got := s.stopCalls.Load() + s.createCalls.Load() + s.pullCalls.Load(); got != 0 {
		t.Fatalf("rejected entries touched docker %d time(s)", got)
	}
	if list, _ := st.ListContainerUpdates(10); len(list) != 0 {
		t.Fatalf("rejected entries recorded history: %+v", list)
	}

	// 锁释放后同一入口应能正常执行，证明上面的拒绝来自单飞而非环境问题
	u.running.Store(false)
	if !u.UpdateOne(context.Background(), "nginx") {
		t.Fatal("UpdateOne should succeed after the lock is released")
	}
	if got := s.createCalls.Load(); got != 1 {
		t.Fatalf("create calls=%d, want 1 after lock release", got)
	}
}

func TestStartOneRunsInBackgroundAndReleasesLock(t *testing.T) {
	s := newBranchStub(t)
	u, st := s.updater(t, false)

	if !u.StartOne(context.Background(), "nginx") {
		t.Fatal("StartOne should acquire the lock and start")
	}
	deadline := time.Now().Add(5 * time.Second)
	for u.IsRunning() {
		if time.Now().After(deadline) {
			t.Fatal("StartOne never released the single-flight lock")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// 异步入口同样要留下一条成功历史
	list, err := st.ListContainerUpdates(10)
	if err != nil || len(list) != 1 {
		t.Fatalf("history=%+v err=%v", list, err)
	}
	if list[0].Status != models.ContainerUpdateSuccess {
		t.Errorf("status=%q, want success", list[0].Status)
	}
}

// 通知里必须带上容器名与镜像引用，避免多渠道排查时无法定位对象。
func TestUpdateFailureMessageCarriesContext(t *testing.T) {
	s := newBranchStub(t)
	s.startStatus = http.StatusInternalServerError // 新容器启动失败
	u, st := s.updater(t, false)
	hook := newWebhookCapture(t)
	addWebhookChannel(t, st, hook.url)

	u.Run(context.Background())

	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateRolledBack {
		t.Fatalf("history=%+v, want rolled-back record", list)
	}
	msg := hook.wait(t)
	for _, want := range []string{"nginx", "start", "回滚: 已完成"} {
		if !strings.Contains(msg.Message, want) {
			t.Errorf("notification text=%q, want substring %q", msg.Message, want)
		}
	}
	if !strings.Contains(msg.Title, "失败") {
		t.Errorf("title=%q, want failure title", msg.Title)
	}
	if !strings.Contains(msg.Markdown, "nginx:latest") {
		t.Errorf("markdown=%q, want image reference", msg.Markdown)
	}
}

// TestRollbackRemovesOrphanContainerCreatedBeforeFailure 覆盖「创建响应丢失但容器已落地」：
// 此时原名被新容器占用，回滚的 rename 必然 409，因此必须先按名删除占位容器。
func TestRollbackRemovesOrphanContainerCreatedBeforeFailure(t *testing.T) {
	const (
		oldID    = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
		orphanID = "orphan-container-id"
	)
	var (
		orphanRemovals atomic.Int32
		orphanForce    atomic.Value
		renamedBack    atomic.Bool
		oldStarts      atomic.Int32
		listCalls      atomic.Int32
	)

	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		if listCalls.Add(1) == 1 {
			// 更新开始时：容器仍在原名下运行
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": oldID, "Names": []string{"/nginx"}, "Image": "nginx:latest",
					"ImageID": "sha256:old", "State": "running", "Status": "Up 1 hour"},
			})
			return
		}
		// 创建失败后：旧容器已改名为备份，新容器（响应丢失的那个）占着原名
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"Id": oldID, "Names": []string{"/nginx-vigil-old-1"}, "Image": "nginx:latest",
				"ImageID": "sha256:old", "State": "exited", "Status": "Exited"},
			{"Id": orphanID, "Names": []string{"/nginx"}, "Image": "nginx:latest",
				"ImageID": "sha256:new", "State": "created", "Status": "Created",
				// 只有带「本次重建」标记的占名容器才允许被删除。
				"Labels": map[string]string{"io.vigil.upgrade.original-id": oldID}},
		})
	})
	mux.HandleFunc("/containers/"+oldID+"/json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": oldID, "Name": "/nginx", "Image": "sha256:old",
			"State":      map[string]any{"Status": "running", "Running": true},
			"Config":     map[string]any{"Image": "nginx:latest", "Hostname": oldID[:12]},
			"HostConfig": map[string]any{"NetworkMode": "bridge"},
			"Mounts":     []map[string]any{},
			"NetworkSettings": map[string]any{"Networks": map[string]any{
				"bridge": map[string]any{"IPAddress": "172.17.0.2"},
			}},
		})
	})
	var imageInspects atomic.Int32
	mux.HandleFunc("/images/nginx:latest/json", func(w http.ResponseWriter, r *http.Request) {
		// 第一次是更新前的本地镜像，之后是拉取后的镜像
		id, digest := "sha256:old", "nginx@sha256:old"
		if imageInspects.Add(1) > 1 {
			id, digest = "sha256:new", "nginx@sha256:new"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": id, "RepoTags": []string{"nginx:latest"}, "RepoDigests": []string{digest},
		})
	})
	mux.HandleFunc("/images/create", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"status":"Downloaded"}`+"\n")
	})
	mux.HandleFunc("/containers/"+oldID+"/stop", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/"+oldID+"/rename", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") == "nginx" {
			renamedBack.Store(true)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/"+oldID+"/start", func(w http.ResponseWriter, r *http.Request) {
		oldStarts.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/create", func(w http.ResponseWriter, r *http.Request) {
		// 模拟连接中断：daemon 已创建容器，但响应是 500
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"message":"connection reset"}`)
	})
	mux.HandleFunc("/containers/"+orphanID, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("orphan cleanup method=%s, want DELETE", r.Method)
		}
		orphanRemovals.Add(1)
		orphanForce.Store(r.URL.Query().Get("force"))
		w.WriteHeader(http.StatusNoContent)
	})

	dsrv := httptest.NewServer(mux)
	defer dsrv.Close()
	rsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Docker-Content-Digest", "sha256:new")
		w.WriteHeader(http.StatusOK)
	}))
	defer rsrv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := st.ReplaceContainerTargets([]models.ContainerTarget{{Name: "nginx", Mode: models.ContainerModeAuto}}); err != nil {
		t.Fatalf("targets: %v", err)
	}
	live := config.NewLiveSettings(3600, false, "", false)
	u := New(docker.NewClientForTest(dsrv.URL, dsrv.Client()), st, live,
		registry.NewClientWithMirrorAndHTTP(true, strings.TrimPrefix(rsrv.URL, "http://"), rsrv.Client()),
		notification.NewDispatcher(st))
	u.selfID = "orphan-test-self"

	u.Run(context.Background())

	if got := orphanRemovals.Load(); got != 1 {
		t.Errorf("orphan removals=%d, want 1 (stale container holding the original name must be removed)", got)
	}
	if force, _ := orphanForce.Load().(string); force != "1" {
		t.Errorf("orphan remove force=%q, want 1", force)
	}
	if !renamedBack.Load() {
		t.Error("backup container was not renamed back to the original name")
	}
	if got := oldStarts.Load(); got != 1 {
		t.Errorf("old container starts=%d, want 1", got)
	}

	list, err := st.ListContainerUpdates(10)
	if err != nil || len(list) != 1 {
		t.Fatalf("history=%+v err=%v", list, err)
	}
	if list[0].Status != models.ContainerUpdateRolledBack {
		t.Errorf("status=%q, want rolled-back", list[0].Status)
	}
	if !strings.HasPrefix(list[0].Error, "create:") {
		t.Errorf("error=%q, want create: prefix", list[0].Error)
	}
}
