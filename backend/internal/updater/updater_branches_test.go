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

// 本文件用可编程的假 Docker/注册表服务覆盖 updateOne 的跳过条件、
// 检查/拉取失败分支、rebuild 各阶段失败与回滚、旧镜像清理规则。
// 与 updater_test.go 中的 dockerFake 相互独立，避免影响已有用例的固定期望。

const (
	branchContainerID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	branchNewID       = "new-container-id"
	branchOldImageID  = "sha256:oldimg"
	branchNewImageID  = "sha256:newimg"
)

type branchStub struct {
	t *testing.T

	// 旧容器（Docker 中当前运行的容器）
	state     string
	listEmpty bool
	config    map[string]any
	hostCfg   map[string]any
	networks  map[string]any
	mounts    []map[string]any

	// 新容器
	newHealth   string // 空字符串表示没有 healthcheck
	newStatus   string
	newExitCode int
	newLogs     string // /containers/<newID>/logs 返回的最后几行（原始文本，不带帧头）

	// 镜像
	localInspectStatus int      // 首次 InspectImage(imageRef) 的状态码，0 表示 200
	localDigests       []string // 首次 InspectImage 的 RepoDigests
	pulledImageID      string   // 拉取后 InspectImage 的 Id
	pulledDigests      []string // 拉取后 InspectImage 的 RepoDigests
	oldImageTags       []string // 清理时旧镜像的 RepoTags
	oldInspectStatus   int      // 清理时旧镜像 inspect 的状态码
	imageRemoveStatus  int      // 删除旧镜像的状态码

	// 注册表
	remoteHeader string // Docker-Content-Digest；空字符串表示不返回该头
	remoteStatus int

	// 写操作状态码（0 表示成功）
	pullStatus       int
	stopStatus       int
	renameStatus     int // 任意 rename 失败
	renameBackStatus int // 仅「改回原名」失败
	createStatus     int
	startStatus      int
	startOldStatus   int

	// 目标与自身识别
	targets      []models.ContainerTarget
	selfID       string
	listOverride []map[string]any

	// 网络（静态 IP 重建）
	disconnectStatus    int
	connectStatus       int
	staticConnectStatus int // 只对带 IPAMConfig 的 connect 生效，模拟地址被占用

	// 观测点
	imageInspectCalls atomic.Int32
	oldImageInspects  atomic.Int32
	pullCalls         atomic.Int32
	stopCalls         atomic.Int32
	renameCalls       atomic.Int32
	renameBack        atomic.Bool
	createCalls       atomic.Int32
	createBody        atomic.Value
	startNewCalls     atomic.Int32
	startOldCalls     atomic.Int32
	removeNewCalls    atomic.Int32
	removeNewForce    atomic.Value
	removeBackupCalls atomic.Int32
	removeImageCalls  atomic.Int32
	disconnectCalls   atomic.Int32
	connectCalls      atomic.Int32
	staticConnectSeen atomic.Bool
	lastDisconnect    atomic.Value
	lastConnect       atomic.Value
}

func newBranchStub(t *testing.T) *branchStub {
	t.Helper()
	return &branchStub{
		t:     t,
		state: "running",
		config: map[string]any{
			"Image":    "nginx:latest",
			"Hostname": branchContainerID[:12],
			"Labels":   map[string]any{"com.docker.compose.image": branchOldImageID},
		},
		hostCfg:       map[string]any{"NetworkMode": "bridge", "AutoRemove": false, "ContainerIDFile": ""},
		networks:      map[string]any{"bridge": map[string]any{"IPAddress": "172.17.0.2", "Aliases": []string{"nginx"}}},
		mounts:        []map[string]any{{"Type": "volume", "Name": "data", "Destination": "/data", "RW": true}},
		newHealth:     "healthy",
		newStatus:     "running",
		localDigests:  []string{"nginx@sha256:old"},
		pulledImageID: branchNewImageID,
		pulledDigests: []string{"nginx@sha256:new"},
		remoteHeader:  "sha256:new",
	}
}

// writeStatus 按状态码写响应；0 与 204 都表示成功。
func (s *branchStub) writeStatus(w http.ResponseWriter, status int) {
	if status == 0 || status == http.StatusNoContent {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"message":"`+http.StatusText(status)+`"}`)
}

func (s *branchStub) mux() *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		if s.listOverride != nil {
			_ = json.NewEncoder(w).Encode(s.listOverride)
			return
		}
		if s.listEmpty {
			_ = json.NewEncoder(w).Encode([]map[string]any{})
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"Id": branchContainerID, "Names": []string{"/nginx"}, "Image": "nginx:latest",
			"ImageID": branchOldImageID, "State": s.state, "Status": "Up 1 hour",
		}})
	})
	mux.HandleFunc("/containers/"+branchContainerID+"/json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": branchContainerID, "Name": "/nginx", "Image": branchOldImageID,
			"State":           map[string]any{"Status": s.state, "Running": s.state == "running"},
			"Config":          s.config,
			"HostConfig":      s.hostCfg,
			"Mounts":          s.mounts,
			"NetworkSettings": map[string]any{"Networks": s.networks},
		})
	})
	mux.HandleFunc("/images/nginx:latest/json", func(w http.ResponseWriter, r *http.Request) {
		n := s.imageInspectCalls.Add(1)
		if n == 1 && s.localInspectStatus != 0 && s.localInspectStatus != http.StatusOK {
			w.WriteHeader(s.localInspectStatus)
			_, _ = io.WriteString(w, `{"message":"No such image"}`)
			return
		}
		id, digests := branchOldImageID, s.localDigests
		if n >= 2 {
			id, digests = s.pulledImageID, s.pulledDigests
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": id, "RepoTags": []string{"nginx:latest"}, "RepoDigests": digests,
		})
	})
	// 显式指定 tag 时容器会改用新的镜像引用查询（见 updater_tag_test.go）。
	mux.HandleFunc("/images/"+branchTagRef+"/json", func(w http.ResponseWriter, r *http.Request) {
		n := s.imageInspectCalls.Add(1)
		id, digests := branchOldImageID, s.localDigests
		if n >= 2 {
			id, digests = s.pulledImageID, s.pulledDigests
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": id, "RepoTags": []string{branchTagRef}, "RepoDigests": digests,
		})
	})
	mux.HandleFunc("/images/"+branchOldImageID+"/json", func(w http.ResponseWriter, r *http.Request) {
		s.oldImageInspects.Add(1)
		if s.oldInspectStatus != 0 && s.oldInspectStatus != http.StatusOK {
			w.WriteHeader(s.oldInspectStatus)
			_, _ = io.WriteString(w, `{"message":"No such image"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": branchOldImageID, "RepoTags": s.oldImageTags, "RepoDigests": []string{},
		})
	})
	mux.HandleFunc("/images/"+branchOldImageID, func(w http.ResponseWriter, r *http.Request) {
		s.removeImageCalls.Add(1)
		s.writeStatus(w, s.imageRemoveStatus)
	})
	mux.HandleFunc("/images/create", func(w http.ResponseWriter, r *http.Request) {
		s.pullCalls.Add(1)
		if s.pullStatus != 0 && s.pullStatus != http.StatusOK {
			w.WriteHeader(s.pullStatus)
			_, _ = io.WriteString(w, `{"message":"pull failed"}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"status":"Downloaded"}`+"\n")
	})
	mux.HandleFunc("/containers/"+branchContainerID+"/stop", func(w http.ResponseWriter, r *http.Request) {
		s.stopCalls.Add(1)
		s.writeStatus(w, s.stopStatus)
	})
	mux.HandleFunc("/containers/"+branchContainerID+"/start", func(w http.ResponseWriter, r *http.Request) {
		s.startOldCalls.Add(1)
		s.writeStatus(w, s.startOldStatus)
	})
	mux.HandleFunc("/containers/"+branchContainerID+"/rename", func(w http.ResponseWriter, r *http.Request) {
		s.renameCalls.Add(1)
		if r.URL.Query().Get("name") == "nginx" {
			s.renameBack.Store(true)
			if s.renameBackStatus != 0 {
				s.writeStatus(w, s.renameBackStatus)
				return
			}
		}
		s.writeStatus(w, s.renameStatus)
	})
	mux.HandleFunc("/containers/create", func(w http.ResponseWriter, r *http.Request) {
		s.createCalls.Add(1)
		b, _ := io.ReadAll(r.Body)
		s.createBody.Store(string(b))
		if s.createStatus != 0 && s.createStatus != http.StatusCreated {
			w.WriteHeader(s.createStatus)
			_, _ = io.WriteString(w, `{"message":"create failed"}`)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"Id":"`+branchNewID+`","Warnings":[]}`)
	})
	mux.HandleFunc("/containers/"+branchNewID+"/start", func(w http.ResponseWriter, r *http.Request) {
		s.startNewCalls.Add(1)
		s.writeStatus(w, s.startStatus)
	})
	mux.HandleFunc("/containers/"+branchNewID+"/json", func(w http.ResponseWriter, r *http.Request) {
		state := map[string]any{
			"Status": s.newStatus, "Running": s.newStatus == "running", "ExitCode": s.newExitCode,
		}
		if s.newHealth != "" {
			state["Health"] = map[string]any{"Status": s.newHealth}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": branchNewID, "Name": "/nginx", "State": state,
			"Config": map[string]any{}, "HostConfig": map[string]any{},
			"NetworkSettings": map[string]any{"Networks": map[string]any{}},
		})
	})
	mux.HandleFunc("/containers/"+branchNewID, func(w http.ResponseWriter, r *http.Request) {
		s.removeNewCalls.Add(1)
		s.removeNewForce.Store(r.URL.Query().Get("force"))
		w.WriteHeader(http.StatusNoContent)
	})
	// 真实 daemon 返回「8 字节帧头 + 内容」的多路复用流。
	mux.HandleFunc("/containers/"+branchNewID+"/logs", func(w http.ResponseWriter, r *http.Request) {
		if s.newLogs == "" {
			_, _ = io.WriteString(w, `{"message":"no logs"}`)
			return
		}
		payload := []byte(s.newLogs)
		header := []byte{1, 0, 0, 0, 0, 0, 0, byte(len(payload))}
		_, _ = w.Write(append(header, payload...))
	})
	mux.HandleFunc("/containers/"+branchContainerID, func(w http.ResponseWriter, r *http.Request) {
		s.removeBackupCalls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	// 静态 IP 重建：disconnect 释放地址 → create 重新绑定 → 失败时 connect 还原。
	mux.HandleFunc("/networks/", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/disconnect"):
			s.disconnectCalls.Add(1)
			s.lastDisconnect.Store(string(b))
			s.writeStatus(w, s.disconnectStatus)
		case strings.HasSuffix(r.URL.Path, "/connect"):
			s.connectCalls.Add(1)
			s.lastConnect.Store(string(b))
			if strings.Contains(string(b), "IPAMConfig") {
				s.staticConnectSeen.Store(true)
				if s.staticConnectStatus != 0 {
					s.writeStatus(w, s.staticConnectStatus)
					return
				}
			}
			s.writeStatus(w, s.connectStatus)
		default:
			http.NotFound(w, r)
		}
	})
	return mux
}

// staticIPStub 模拟生产中的 danmu-api：compose 自定义网络 + 固定 IPv4。
func staticIPStub(t *testing.T) *branchStub {
	t.Helper()
	s := newBranchStub(t)
	s.hostCfg["NetworkMode"] = "danmu_default"
	s.networks["danmu_default"] = map[string]any{
		"IPAMConfig": map[string]any{"IPv4Address": "192.168.160.2"},
		"IPAddress":  "192.168.160.2",
		"MacAddress": "02:42:c0:a8:a0:02",
		"Aliases":    []string{"danmu-api", branchContainerID[:12]},
	}
	return s
}

// updater 启动假服务并返回配置好的 Updater 与 store。
func (s *branchStub) updater(t *testing.T, cleanup bool) (*Updater, *store.Store) {
	t.Helper()
	dsrv := httptest.NewServer(s.mux())
	t.Cleanup(dsrv.Close)
	dcli := docker.NewClientForTest(dsrv.URL, dsrv.Client())

	rsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.remoteStatus != 0 && s.remoteStatus != http.StatusOK {
			w.WriteHeader(s.remoteStatus)
			return
		}
		if s.remoteHeader != "" {
			w.Header().Set("Docker-Content-Digest", s.remoteHeader)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(rsrv.Close)
	reg := registry.NewClientWithMirrorAndHTTP(true, strings.TrimPrefix(rsrv.URL, "http://"), rsrv.Client())

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	targets := s.targets
	if targets == nil {
		targets = []models.ContainerTarget{{Name: "nginx", Mode: models.ContainerModeAuto}}
	}
	if err := st.ReplaceContainerTargets(targets); err != nil {
		t.Fatalf("targets: %v", err)
	}
	live := config.NewLiveSettings(3600, false, "", false)
	live.Apply(config.Settings{ScanInterval: 3600, ScanMode: config.ScanModeInterval, AutoUpdateCleanup: cleanup})
	u := New(dcli, st, live, reg, notification.NewDispatcher(st))
	if s.selfID != "" {
		u.selfID = s.selfID
	} else {
		// 测试进程不在容器内，注入一个不匹配任何测试容器 ID 的自身 ID，
		// 以启用 fail-closed 保护下的正常更新路径。
		u.selfID = "branch-test-self"
	}
	return u, st
}

func TestUpdateSkipConditions(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(*branchStub)
		wantSkip string // 期望留痕的原因片段；空表示不应产生记录
	}{
		{"container is not running", func(s *branchStub) { s.state = "exited" }, "未运行"},
		{"AutoRemove would break rollback", func(s *branchStub) { s.hostCfg["AutoRemove"] = true }, "AutoRemove"},
		{"network namespace joined from another container", func(s *branchStub) {
			s.hostCfg["NetworkMode"] = "container:5f1c0d"
		}, "命名空间"},
		{"pid namespace joined from a service", func(s *branchStub) { s.hostCfg["PidMode"] = "service:web" }, "命名空间"},
		{"image reference is digest pinned", func(s *branchStub) { s.config["Image"] = "nginx@sha256:abc123" }, "digest"},
		{"container is vigil itself", func(s *branchStub) { s.selfID = branchContainerID[:12] }, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newBranchStub(t)
			tc.mutate(s)
			u, st := s.updater(t, false)

			if !u.Run(context.Background()) {
				t.Fatal("Run returned false")
			}
			if s.pullCalls.Load() != 0 || s.stopCalls.Load() != 0 || s.createCalls.Load() != 0 {
				t.Fatalf("skipped container was touched: pull=%d stop=%d create=%d",
					s.pullCalls.Load(), s.stopCalls.Load(), s.createCalls.Load())
			}
			list, err := st.ListContainerUpdates(10)
			if err != nil {
				t.Fatalf("list history: %v", err)
			}
			if tc.wantSkip == "" {
				if len(list) != 0 {
					t.Fatalf("skipped container left history: %+v", list)
				}
				return
			}
			// 跳过必须留痕：页面要能说明「为什么不更新」，而不是只有日志。
			if len(list) != 1 || list[0].Status != models.ContainerUpdateSkipped {
				t.Fatalf("history=%+v, want single skipped record", list)
			}
			if !strings.Contains(list[0].Error, tc.wantSkip) {
				t.Fatalf("error=%q, want substring %q", list[0].Error, tc.wantSkip)
			}
		})
	}
}

func TestSkipRecordIsDeduplicatedPerDay(t *testing.T) {
	s := newBranchStub(t)
	s.hostCfg["AutoRemove"] = true
	u, st := s.updater(t, false)

	u.Run(context.Background())
	u.Run(context.Background())

	list, err := st.ListContainerUpdates(10)
	if err != nil {
		t.Fatalf("list history: %v", err)
	}
	if len(list) != 1 || list[0].Status != models.ContainerUpdateSkipped {
		t.Fatalf("history=%+v, want one deduplicated skip record", list)
	}
}

// 静态 IP 容器必须能更新：断开旧容器释放地址 → 新容器绑同一地址 → 成功路径不留快照。
func TestRebuildKeepsStaticIP(t *testing.T) {
	s := staticIPStub(t)
	u, st := s.updater(t, false)

	if !u.Run(context.Background()) {
		t.Fatal("Run returned false")
	}
	if got := s.disconnectCalls.Load(); got != 1 {
		t.Fatalf("disconnect calls=%d, want 1", got)
	}
	if got := s.connectCalls.Load(); got != 0 {
		t.Fatalf("connect calls=%d, want 0 on the success path", got)
	}
	disc, _ := s.lastDisconnect.Load().(string)
	if !strings.Contains(disc, branchContainerID) || !strings.Contains(disc, "true") {
		t.Fatalf("disconnect body=%q, want container id and force", disc)
	}
	body, _ := s.createBody.Load().(string)
	if !strings.Contains(body, `"IPv4Address":"192.168.160.2"`) {
		t.Fatalf("create body lost the static IP: %s", body)
	}
	if !strings.Contains(body, `"MacAddress":"02:42:c0:a8:a0:02"`) {
		t.Errorf("create body lost the endpoint MAC: %s", body)
	}
	if !strings.Contains(body, `"io.vigil.upgrade.original-id":"`+branchContainerID+`"`) {
		t.Errorf("create body lost the ownership label: %s", body)
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateSuccess {
		t.Fatalf("history=%+v", list)
	}
	if _, ok, _ := st.LoadNetworkStash("nginx"); ok {
		t.Fatal("success path must clear the network stash")
	}
}

// 重建失败时旧容器必须拿回原静态 IP，而不是变成「起来了但没网络」。
func TestStaticIPRebuildRollbackReconnects(t *testing.T) {
	s := staticIPStub(t)
	s.newHealth = "unhealthy"
	u, st := s.updater(t, false)

	u.Run(context.Background())

	if got := s.disconnectCalls.Load(); got != 1 {
		t.Fatalf("disconnect calls=%d, want 1", got)
	}
	if got := s.connectCalls.Load(); got != 1 {
		t.Fatalf("connect calls=%d, want 1", got)
	}
	conn, _ := s.lastConnect.Load().(string)
	if !strings.Contains(conn, "192.168.160.2") {
		t.Fatalf("reconnect body=%q, want the original static IP", conn)
	}
	if !s.renameBack.Load() || s.startOldCalls.Load() == 0 {
		t.Error("old container was not renamed back and restarted")
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateRolledBack {
		t.Fatalf("history=%+v", list)
	}
	if _, ok, _ := st.LoadNetworkStash("nginx"); ok {
		t.Fatal("rollback must clear the network stash")
	}
}

// 静态地址被其它容器抢占时退回动态 IP，并在记录里说明降级原因。
func TestStaticIPRollbackFallsBackToDynamicIP(t *testing.T) {
	s := staticIPStub(t)
	s.newHealth = "unhealthy"
	s.staticConnectStatus = http.StatusConflict
	u, st := s.updater(t, false)

	u.Run(context.Background())

	if got := s.connectCalls.Load(); got != 2 {
		t.Fatalf("connect calls=%d, want 2 (static retry + dynamic fallback)", got)
	}
	conn, _ := s.lastConnect.Load().(string)
	if strings.Contains(conn, "IPAMConfig") {
		t.Fatalf("fallback connect body=%q, want no static IP", conn)
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 {
		t.Fatalf("history=%+v", list)
	}
	if !strings.Contains(list[0].Error, "静态 IP") || !strings.Contains(list[0].Error, "动态 IP") {
		t.Fatalf("error=%q, want a降级 explanation", list[0].Error)
	}
}

// 进程在 disconnect 与 reconnect 之间退出：启动对账必须把备份容器接回原地址。
func TestReconcileRestoresStaticIPBackup(t *testing.T) {
	s := newBranchStub(t)
	backup := "nginx-vigil-old-1700000000000000000"
	s.listOverride = []map[string]any{{
		"Id": branchContainerID, "Names": []string{"/" + backup}, "Image": "nginx:latest",
		"ImageID": branchOldImageID, "State": "exited", "Status": "Exited (0)",
	}}
	u, st := s.updater(t, false)
	if _, err := st.CreateContainerUpdate(&models.ContainerUpdate{
		ContainerName: "nginx", Status: models.ContainerUpdateRunning, StartedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed update record: %v", err)
	}
	if err := st.SaveNetworkStash("nginx",
		`[{"network":"danmu_default","ipv4":"192.168.160.2","mac_address":"02:42:c0:a8:a0:02"}]`); err != nil {
		t.Fatalf("seed network stash: %v", err)
	}

	u.ReconcileOrphans(context.Background())

	if got := s.connectCalls.Load(); got != 1 {
		t.Fatalf("connect calls=%d, want 1", got)
	}
	conn, _ := s.lastConnect.Load().(string)
	if !strings.Contains(conn, "192.168.160.2") {
		t.Fatalf("reconnect body=%q, want the original static IP", conn)
	}
	if !s.renameBack.Load() {
		t.Error("backup container was not renamed back")
	}
	if s.startOldCalls.Load() == 0 {
		t.Error("restored container was not started")
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateRolledBack {
		t.Fatalf("history=%+v", list)
	}
	if _, ok, _ := st.LoadNetworkStash("nginx"); ok {
		t.Fatal("reconcile must clear the network stash after restoring")
	}
}

// 断开的不是「静态 IP 端点」而是全部非默认网络：地址冲突也可能来自小地址池、
// macvlan/ipvlan 驱动或端点 DriverOpts，回滚时按快照全部接回。
func TestRebuildDetachesAllCustomNetworks(t *testing.T) {
	s := staticIPStub(t)
	s.networks["metrics_net"] = map[string]any{
		"IPAddress": "10.9.0.7",
		"Aliases":   []string{"metrics"},
	}
	s.newHealth = "unhealthy"
	u, _ := s.updater(t, false)

	u.Run(context.Background())

	if got := s.disconnectCalls.Load(); got != 2 {
		t.Fatalf("disconnect calls=%d, want 2 (static + dynamic custom network)", got)
	}
	if got := s.connectCalls.Load(); got != 2 {
		t.Fatalf("connect calls=%d, want 2", got)
	}
	if !s.staticConnectSeen.Load() {
		t.Error("static endpoint was not reconnected with its IPAM config")
	}
	conn, _ := s.lastConnect.Load().(string)
	if strings.Contains(conn, "IPAMConfig") {
		t.Errorf("dynamic endpoint must not be reconnected with a static IP: %q", conn)
	}
	if !strings.Contains(conn, "metrics") {
		t.Errorf("dynamic endpoint lost its aliases: %q", conn)
	}
}

// 启动失败必须把新容器最后几行日志写进记录：只有「start: exit status 1」用户无从下手。
func TestRebuildRecordsStartupLogsOnFailure(t *testing.T) {
	s := newBranchStub(t)
	s.startStatus = http.StatusInternalServerError
	s.newLogs = "panic: missing DATABASE_URL\n"
	u, st := s.updater(t, false)

	u.Run(context.Background())

	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 {
		t.Fatalf("history=%+v", list)
	}
	if list[0].Status != models.ContainerUpdateRolledBack {
		t.Fatalf("status=%q, want rolled-back", list[0].Status)
	}
	if !strings.Contains(list[0].Error, "panic: missing DATABASE_URL") {
		t.Fatalf("error=%q, want the container startup logs", list[0].Error)
	}
	if !strings.Contains(list[0].Error, "start") {
		t.Errorf("error=%q, want the failing stage", list[0].Error)
	}
}

// 占名容器没有本次升级标记（可能是人手创建的）：对账必须放弃恢复而不是删掉它。
func TestReconcileRefusesUnownedContainer(t *testing.T) {
	s := newBranchStub(t)
	backup := "nginx-vigil-old-1700000000000000000"
	s.listOverride = []map[string]any{
		{"Id": branchContainerID, "Names": []string{"/" + backup}, "Image": "nginx:latest",
			"ImageID": branchOldImageID, "State": "exited", "Status": "Exited (0)"},
		{"Id": "intruder-id", "Names": []string{"/nginx"}, "Image": "nginx:latest",
			"ImageID": branchNewImageID, "State": "created", "Status": "Created"},
	}
	u, st := s.updater(t, false)
	if _, err := st.CreateContainerUpdate(&models.ContainerUpdate{
		ContainerName: "nginx", Status: models.ContainerUpdateRunning, StartedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed update record: %v", err)
	}

	u.ReconcileOrphans(context.Background())

	if s.renameBack.Load() {
		t.Error("reconcile renamed the backup over a container it does not own")
	}
	if got := s.connectCalls.Load(); got != 0 {
		t.Errorf("connect calls=%d, want 0 (stash must be left for manual recovery)", got)
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateRunning {
		t.Fatalf("history=%+v, want the interrupted row left for the next start", list)
	}
}

func TestRunIgnoresNotifyTargetsAndVanishedContainers(t *testing.T) {
	t.Run("notify target is never rebuilt", func(t *testing.T) {
		s := newBranchStub(t)
		s.targets = []models.ContainerTarget{{Name: "nginx", Mode: models.ContainerModeNotify}}
		u, st := s.updater(t, false)

		if !u.Run(context.Background()) {
			t.Fatal("Run returned false")
		}
		if s.pullCalls.Load() != 0 || s.stopCalls.Load() != 0 {
			t.Fatalf("notify target was updated: pull=%d stop=%d", s.pullCalls.Load(), s.stopCalls.Load())
		}
		if list, _ := st.ListContainerUpdates(10); len(list) != 0 {
			t.Fatalf("notify target left history: %+v", list)
		}
	})

	t.Run("target that no longer exists is skipped", func(t *testing.T) {
		s := newBranchStub(t)
		s.listEmpty = true
		u, _ := s.updater(t, false)

		if !u.Run(context.Background()) {
			t.Fatal("Run returned false")
		}
		if s.pullCalls.Load() != 0 || s.stopCalls.Load() != 0 {
			t.Fatalf("vanished target was updated: pull=%d stop=%d", s.pullCalls.Load(), s.stopCalls.Load())
		}
	})

	t.Run("missing registry client only skips", func(t *testing.T) {
		s := newBranchStub(t)
		u, st := s.updater(t, false)
		u.SetRegistry(nil)

		if !u.Run(context.Background()) {
			t.Fatal("Run returned false")
		}
		if s.pullCalls.Load() != 0 || s.stopCalls.Load() != 0 {
			t.Fatalf("container was touched without registry: pull=%d stop=%d",
				s.pullCalls.Load(), s.stopCalls.Load())
		}
		list, _ := st.ListContainerUpdates(10)
		if len(list) != 1 || list[0].Status != models.ContainerUpdateSkipped {
			t.Fatalf("missing registry should record a skip: %+v", list)
		}
	})
}

func TestUpdateSkipsWhenRemoteDigestMatchesLocal(t *testing.T) {
	s := newBranchStub(t)
	s.remoteHeader = "sha256:old" // 与本地 RepoDigests 一致
	u, st := s.updater(t, false)

	if !u.Run(context.Background()) {
		t.Fatal("Run returned false")
	}
	if s.pullCalls.Load() != 0 || s.stopCalls.Load() != 0 {
		t.Fatalf("up-to-date image was pulled/rebuilt: pull=%d stop=%d", s.pullCalls.Load(), s.stopCalls.Load())
	}
	if list, _ := st.ListContainerUpdates(10); len(list) != 0 {
		t.Fatalf("up-to-date container left history: %+v", list)
	}
}

func TestUpdateRecordsCheckFailure(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(*branchStub)
		wantInErr string
	}{
		{"registry returns an error", func(s *branchStub) { s.remoteStatus = http.StatusInternalServerError }, "check"},
		{"registry returns no digest header", func(s *branchStub) { s.remoteHeader = "" }, "empty digest"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newBranchStub(t)
			tc.mutate(s)
			u, st := s.updater(t, false)

			u.Run(context.Background())
			if s.pullCalls.Load() != 0 || s.stopCalls.Load() != 0 {
				t.Fatalf("container was touched after check failure: pull=%d stop=%d",
					s.pullCalls.Load(), s.stopCalls.Load())
			}
			list, _ := st.ListContainerUpdates(10)
			if len(list) != 1 || list[0].Status != models.ContainerUpdateFailed {
				t.Fatalf("history=%+v", list)
			}
			if !strings.Contains(list[0].Error, tc.wantInErr) {
				t.Fatalf("error=%q, want substring %q", list[0].Error, tc.wantInErr)
			}
		})
	}
}

func TestUpdateProceedsWhenLocalImageInspectFails(t *testing.T) {
	s := newBranchStub(t)
	s.localInspectStatus = http.StatusNotFound // 本地没有该 tag 的镜像记录
	u, st := s.updater(t, false)

	u.Run(context.Background())
	if s.pullCalls.Load() != 1 || s.createCalls.Load() != 1 {
		t.Fatalf("update did not proceed: pull=%d create=%d", s.pullCalls.Load(), s.createCalls.Load())
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateSuccess {
		t.Fatalf("history=%+v", list)
	}
	if list[0].OldDigest != "" {
		t.Errorf("old digest=%q, want empty when local image is unknown", list[0].OldDigest)
	}
}

func TestUpdateSkipsWhenPulledImageIsUnchanged(t *testing.T) {
	s := newBranchStub(t)
	s.pulledImageID = branchOldImageID
	s.pulledDigests = []string{"nginx@sha256:old"}
	u, st := s.updater(t, false)

	u.Run(context.Background())
	if s.stopCalls.Load() != 0 || s.createCalls.Load() != 0 {
		t.Fatalf("container was rebuilt although image did not change: stop=%d create=%d",
			s.stopCalls.Load(), s.createCalls.Load())
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateSkipped {
		t.Fatalf("history=%+v, want single skipped record", list)
	}
}

func TestForceUpdateRebuildsWhenImageUnchanged(t *testing.T) {
	s := newBranchStub(t)
	s.pulledImageID = branchOldImageID
	s.pulledDigests = []string{"nginx@sha256:old"}
	u, st := s.updater(t, false)

	if !u.UpdateOneWithImageForce(context.Background(), "nginx", "nginx:latest", true) {
		t.Fatal("UpdateOneWithImageForce returned false")
	}
	if s.pullCalls.Load() != 1 {
		t.Fatalf("force update did not pull: pull=%d", s.pullCalls.Load())
	}
	if s.createCalls.Load() != 1 {
		t.Fatalf("force update kept the same image but did not rebuild: create=%d", s.createCalls.Load())
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateSuccess {
		t.Fatalf("history=%+v, want single success record", list)
	}
}

func TestRebuildFailureStages(t *testing.T) {
	cases := []struct {
		name           string
		mutate         func(*branchStub)
		wantStatus     models.ContainerUpdateStatus
		wantErrorStage string
		wantStop       int32
		wantRename     int32
		wantCreate     int32
		wantStartNew   int32
		wantRenameBack bool
		wantStartOld   bool
		wantRemoveNew  bool
	}{
		{
			name:       "stop fails leaves old container untouched",
			mutate:     func(s *branchStub) { s.stopStatus = http.StatusConflict },
			wantStatus: models.ContainerUpdateFailed, wantErrorStage: "stop:",
			wantStop: 1,
		},
		{
			name:       "rename fails restarts old container in place",
			mutate:     func(s *branchStub) { s.renameStatus = http.StatusInternalServerError },
			wantStatus: models.ContainerUpdateRolledBack, wantErrorStage: "rename:",
			wantStop: 1, wantRename: 1, wantStartOld: true,
		},
		{
			name:       "create fails rolls back to old container",
			mutate:     func(s *branchStub) { s.createStatus = http.StatusConflict },
			wantStatus: models.ContainerUpdateRolledBack, wantErrorStage: "create:",
			wantStop: 1, wantRename: 2, wantCreate: 1, wantRenameBack: true, wantStartOld: true,
		},
		{
			name:       "start of new container fails rolls back",
			mutate:     func(s *branchStub) { s.startStatus = http.StatusInternalServerError },
			wantStatus: models.ContainerUpdateRolledBack, wantErrorStage: "start:",
			wantStop: 1, wantRename: 2, wantCreate: 1, wantStartNew: 1,
			wantRenameBack: true, wantStartOld: true, wantRemoveNew: true,
		},
		{
			name:       "unhealthy new container rolls back",
			mutate:     func(s *branchStub) { s.newHealth = "unhealthy" },
			wantStatus: models.ContainerUpdateRolledBack, wantErrorStage: "health:",
			wantStop: 1, wantRename: 2, wantCreate: 1, wantStartNew: 1,
			wantRenameBack: true, wantStartOld: true, wantRemoveNew: true,
		},
		{
			name: "rollback that cannot rename back is reported as failed",
			mutate: func(s *branchStub) {
				s.newHealth = "unhealthy"
				s.renameBackStatus = http.StatusInternalServerError
			},
			wantStatus: models.ContainerUpdateFailed, wantErrorStage: "health:",
			wantStop: 1, wantRename: 2, wantCreate: 1, wantStartNew: 1,
			wantRenameBack: true, wantStartOld: true, wantRemoveNew: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newBranchStub(t)
			tc.mutate(s)
			u, st := s.updater(t, false)

			u.Run(context.Background())

			if got := s.stopCalls.Load(); got != tc.wantStop {
				t.Errorf("stop calls=%d, want %d", got, tc.wantStop)
			}
			if got := s.renameCalls.Load(); got != tc.wantRename {
				t.Errorf("rename calls=%d, want %d", got, tc.wantRename)
			}
			if got := s.createCalls.Load(); got != tc.wantCreate {
				t.Errorf("create calls=%d, want %d", got, tc.wantCreate)
			}
			if got := s.startNewCalls.Load(); got != tc.wantStartNew {
				t.Errorf("start new calls=%d, want %d", got, tc.wantStartNew)
			}
			if got := s.renameBack.Load(); got != tc.wantRenameBack {
				t.Errorf("renamed back=%v, want %v", got, tc.wantRenameBack)
			}
			if got := s.startOldCalls.Load() > 0; got != tc.wantStartOld {
				t.Errorf("old container restarted=%v, want %v", got, tc.wantStartOld)
			}
			if got := s.removeNewCalls.Load() > 0; got != tc.wantRemoveNew {
				t.Errorf("new container removed=%v, want %v", got, tc.wantRemoveNew)
			}
			if tc.wantRemoveNew {
				if force, _ := s.removeNewForce.Load().(string); force != "1" {
					t.Errorf("rollback remove force=%q, want 1", force)
				}
			}

			list, err := st.ListContainerUpdates(10)
			if err != nil || len(list) != 1 {
				t.Fatalf("history=%+v err=%v", list, err)
			}
			if list[0].Status != tc.wantStatus {
				t.Errorf("status=%q, want %q (error=%q)", list[0].Status, tc.wantStatus, list[0].Error)
			}
			if !strings.HasPrefix(list[0].Error, tc.wantErrorStage) {
				t.Errorf("error=%q, want prefix %q", list[0].Error, tc.wantErrorStage)
			}
		})
	}
}

func TestCleanupOldImageRules(t *testing.T) {
	cases := []struct {
		name        string
		cleanup     bool
		mutate      func(*branchStub)
		wantInspect int32
		wantRemove  int32
	}{
		{"cleanup disabled", false, nil, 0, 0},
		{"dangling old image is removed", true, nil, 1, 1},
		{"old image with only the updated tag is removed", true, func(s *branchStub) {
			s.oldImageTags = []string{"nginx:latest"}
		}, 1, 1},
		{"old image shared with another tag is kept", true, func(s *branchStub) {
			s.oldImageTags = []string{"nginx:latest", "nginx:1.25"}
		}, 1, 0},
		{"old image inspect failure keeps the image", true, func(s *branchStub) {
			s.oldInspectStatus = http.StatusNotFound
		}, 1, 0},
		{"remove conflict does not fail the update", true, func(s *branchStub) {
			s.imageRemoveStatus = http.StatusConflict
		}, 1, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newBranchStub(t)
			if tc.mutate != nil {
				tc.mutate(s)
			}
			u, st := s.updater(t, tc.cleanup)

			u.Run(context.Background())

			if got := s.oldImageInspects.Load(); got != tc.wantInspect {
				t.Errorf("old image inspects=%d, want %d", got, tc.wantInspect)
			}
			if got := s.removeImageCalls.Load(); got != tc.wantRemove {
				t.Errorf("old image removals=%d, want %d", got, tc.wantRemove)
			}
			list, _ := st.ListContainerUpdates(10)
			if len(list) != 1 || list[0].Status != models.ContainerUpdateSuccess {
				t.Fatalf("cleanup must not change the update outcome: %+v", list)
			}
		})
	}
}

func TestUpdateOneRunsForNotifyTarget(t *testing.T) {
	s := newBranchStub(t)
	s.targets = []models.ContainerTarget{{Name: "nginx", Mode: models.ContainerModeNotify}}
	u, st := s.updater(t, false)

	if !u.UpdateOne(context.Background(), "nginx") {
		t.Fatal("UpdateOne returned false")
	}
	if s.createCalls.Load() != 1 {
		t.Fatalf("create calls=%d, want 1", s.createCalls.Load())
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateSuccess {
		t.Fatalf("history=%+v", list)
	}
}

func TestIsSelfMatchesIDPrefixes(t *testing.T) {
	u := &Updater{selfID: "abc123def456"}
	for _, id := range []string{"abc123def456", "abc123def4567890"} {
		if !u.IsSelf(id) {
			t.Errorf("IsSelf(%q) = false, want true", id)
		}
	}
	// 只允许「容器 ID 以自身 ID 为前缀」：反向前缀会把任意短字符串当成自身。
	for _, id := range []string{"", "abc123", "zzz999", "xabc123def456"} {
		if u.IsSelf(id) {
			t.Errorf("IsSelf(%q) = true, want false", id)
		}
	}
	empty := &Updater{}
	if empty.IsSelf("abc123") {
		t.Error("IsSelf without detected self id should be false")
	}
	// 过短的自身 ID 不具备区分度，不能用于判断。
	short := &Updater{selfID: "abcdef12345"}
	if short.IsSelf("abcdef12345") {
		t.Error("IsSelf should reject a self id shorter than 12 characters")
	}
}

func TestTruncateAndBackupNameAreBounded(t *testing.T) {
	if got := truncate("abc", 10); got != "abc" {
		t.Errorf("truncate short string=%q", got)
	}
	long := strings.Repeat("错", maxErrorRunes+100)
	got := truncate(long, maxErrorRunes)
	if runes := []rune(got); len(runes) != maxErrorRunes+1 || runes[maxErrorRunes] != '…' {
		t.Fatalf("truncate kept %d runes, want %d + ellipsis", len(runes), maxErrorRunes)
	}

	if got := backupName("nginx"); !strings.HasPrefix(got, "nginx-vigil-old-") {
		t.Errorf("backupName(nginx)=%q", got)
	}
	if got := backupName(strings.Repeat("a", 300)); len(got) > 120 {
		t.Errorf("backupName length=%d, want <= 120", len(got))
	}
	if got := backupName("   "); !strings.HasPrefix(got, "container-vigil-old-") {
		t.Errorf("backupName(blank)=%q", got)
	}
}
