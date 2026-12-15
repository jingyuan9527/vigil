package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vigil/internal/config"
	"vigil/internal/cycle"
	"vigil/internal/docker"
	"vigil/internal/models"
	"vigil/internal/notification"
	"vigil/internal/store"
	"vigil/internal/updater"
)

// 本文件补充 containers_test.go 未覆盖的写入侧行为：
//   - 目标名校验的空值/长度/字符集边界与 200 条上限；
//   - /api/containers/{name}/update 的 400/404/409/503/202 分支；
//   - /api/container-updates 的 limit 截断。

// dockerStub 是可编程的 Docker Engine 假服务（只实现容器更新用到的路由）。
type dockerStub struct {
	mu          sync.Mutex
	pingStatus  int
	containers  []map[string]any
	inspect     map[string]map[string]any
	blockList   chan struct{}
	releaseOnce sync.Once
	listCalls   atomic.Int32
	listStarted chan struct{} // 每次进入 /containers/json 时投递一个信号，便于等待后台 goroutine
}

func newDockerStub() *dockerStub {
	return &dockerStub{listStarted: make(chan struct{}, 8)}
}

func (d *dockerStub) mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		status := d.pingStatus
		d.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		_, _ = io.WriteString(w, "OK")
	})
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		d.listCalls.Add(1)
		select {
		case d.listStarted <- struct{}{}:
		default:
		}
		d.mu.Lock()
		block := d.blockList
		d.mu.Unlock()
		if block != nil {
			<-block
		}
		d.mu.Lock()
		list := append([]map[string]any(nil), d.containers...)
		d.mu.Unlock()
		if list == nil {
			list = []map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(list)
	})
	// /containers/{id}/json：更新前的同步安全预检用。未登记的容器返回 404，
	// 让预检 fail-open（保持旧行为：预检失败不阻止更新）。
	mux.HandleFunc("/containers/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/containers/"), "/json")
		d.mu.Lock()
		body, ok := d.inspect[id]
		d.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	})
	return mux
}

// setInspect 登记 /containers/{id}/json 的返回内容。
func (d *dockerStub) setInspect(id string, body map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.inspect == nil {
		d.inspect = map[string]map[string]any{}
	}
	d.inspect[id] = body
}

func (d *dockerStub) setPingStatus(status int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pingStatus = status
}

func (d *dockerStub) setContainers(list ...map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.containers = list
}

// blockListing 让下一次 /containers/json 阻塞，返回解除函数。
func (d *dockerStub) blockListing() func() {
	ch := make(chan struct{})
	d.mu.Lock()
	d.blockList = ch
	d.mu.Unlock()
	return func() { d.releaseOnce.Do(func() { close(ch) }) }
}

func runningContainer(id, name string) map[string]any {
	return map[string]any{
		"Id": id, "Names": []string{"/" + name}, "Image": "nginx:latest",
		"ImageID": "sha256:" + id, "State": "running", "Status": "Up 5 minutes",
	}
}

// newUpdateAPI 构造带 Docker 客户端与更新器的 api，并断言自身容器 ID 可识别
// （否则 handleContainerUpdate 会一直走 fail-closed 的 503 分支）。
func newUpdateAPI(t *testing.T) (*api, *store.Store, *dockerStub, *updater.Updater) {
	t.Helper()
	// 测试进程不在容器里时，用 HOSTNAME 提供合法的 12 位十六进制自身 ID。
	t.Setenv("HOSTNAME", "ceedbeef1234")

	stub := newDockerStub()
	srv := httptest.NewServer(stub.mux())
	t.Cleanup(srv.Close)
	dcli := docker.NewClientForTest(srv.URL, srv.Client())

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	live := config.NewLiveSettings(3600, false, "", true)
	up := updater.New(dcli, st, live, nil, notification.NewDispatcher(st))
	if !up.CanManage() {
		t.Fatalf("self container id not detected in this environment; update paths stay disabled")
	}
	a := &api{store: st, settings: live, jwtSecret: []byte("test"), docker: dcli, updater: up}
	return a, st, stub, up
}

func doContainerAction(a *api, method, path, body string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	rr := httptest.NewRecorder()
	a.handleContainerAction(rr, httptest.NewRequest(method, path, reader))
	return rr
}

func TestContainerTargetsNameValidation(t *testing.T) {
	a, _, _, _ := newUpdateAPI(t)

	invalid := []struct {
		name  string
		label string
	}{
		{"", "empty"},
		{"    ", "whitespace only"},
		{"-nginx", "leading dash"},
		{"nginx/redis", "path separator"},
		{"nginx redis", "space inside"},
		{strings.Repeat("a", 129), "129 chars (limit is 128)"},
	}
	for _, tc := range invalid {
		t.Run(tc.label, func(t *testing.T) {
			payload := fmt.Sprintf(`{"targets":[{"name":%q,"mode":"auto"}]}`, tc.name)
			rr := doContainerAction(a, http.MethodPut, "/api/containers/targets", payload)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s, want 400", rr.Code, rr.Body.String())
			}
		})
	}

	// 128 字符是允许的最长名字
	boundary := strings.Repeat("b", 128)
	rr := doContainerAction(a, http.MethodPut, "/api/containers/targets",
		fmt.Sprintf(`{"targets":[{"name":%q,"mode":"auto"}]}`, boundary))
	if rr.Code != http.StatusOK {
		t.Fatalf("128-char name status=%d body=%s, want 200", rr.Code, rr.Body.String())
	}
}

func TestContainerTargetsAcceptsExactlyMaxTargets(t *testing.T) {
	a, st, _, _ := newUpdateAPI(t)

	var sb strings.Builder
	sb.WriteString(`{"targets":[`)
	for i := 0; i < 200; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(fmt.Sprintf(`{"name":"c%d","mode":"notify"}`, i))
	}
	sb.WriteString(`]}`)

	rr := doContainerAction(a, http.MethodPut, "/api/containers/targets", sb.String())
	if rr.Code != http.StatusOK {
		t.Fatalf("200 targets status=%d body=%s, want 200", rr.Code, rr.Body.String())
	}
	var body struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Count != 200 {
		t.Fatalf("count=%d, want 200", body.Count)
	}
	if list, _ := st.ListContainerTargets(); len(list) != 200 {
		t.Fatalf("stored targets=%d, want 200", len(list))
	}
}

func TestContainerUpdateActionRejectsSelfAndStoppedContainers(t *testing.T) {
	t.Run("self container", func(t *testing.T) {
		a, _, stub, up := newUpdateAPI(t)
		// 自身 ID 前缀命中即视为 Vigil 自己（HOSTNAME 多为短 ID）
		stub.setContainers(runningContainer(up.SelfID()+"ffff", "vigil"))
		rr := doContainerAction(a, http.MethodPost, "/api/containers/vigil/update", "")
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s, want 400", rr.Code, rr.Body.String())
		}
		if !strings.Contains(rr.Body.String(), "自身") {
			t.Errorf("body=%s, want self-container hint", rr.Body.String())
		}
	})

	t.Run("container not running", func(t *testing.T) {
		a, _, stub, _ := newUpdateAPI(t)
		exited := runningContainer("abcdef012345", "nginx")
		exited["State"] = "exited"
		stub.setContainers(exited)
		rr := doContainerAction(a, http.MethodPost, "/api/containers/nginx/update", "")
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s, want 400", rr.Code, rr.Body.String())
		}
		if !strings.Contains(rr.Body.String(), "未运行") {
			t.Errorf("body=%s, want not-running hint", rr.Body.String())
		}
	})
}

func TestContainerUpdateActionReturns404ForUnknownContainer(t *testing.T) {
	a, st, stub, _ := newUpdateAPI(t)
	stub.setContainers(runningContainer("abcdef012345", "nginx"))

	rr := doContainerAction(a, http.MethodPost, "/api/containers/redis/update", "")
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s, want 404", rr.Code, rr.Body.String())
	}
	// 404 分支不得留下任何更新记录
	if list, _ := st.ListContainerUpdates(10); len(list) != 0 {
		t.Fatalf("history=%+v, want empty", list)
	}
}

func TestContainerUpdateActionReturns409WhenUpdaterBusy(t *testing.T) {
	a, _, stub, up := newUpdateAPI(t)
	release := stub.blockListing()
	t.Cleanup(release)

	if !up.StartOne(context.Background(), "nginx") {
		t.Fatal("StartOne should acquire the lock")
	}
	// 等后台更新真正进入 list 阶段（此刻它正被 blockList 卡住），再验证忙碌分支
	select {
	case <-stub.listStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("background update never listed containers")
	}
	if !up.IsRunning() {
		t.Fatal("updater should report running while the background update is blocked")
	}

	rr := doContainerAction(a, http.MethodPost, "/api/containers/nginx/update", "")
	if rr.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s, want 409", rr.Code, rr.Body.String())
	}
	// 忙碌时必须在列容器之前就返回：list 调用次数仍只有后台那一次
	if calls := stub.listCalls.Load(); calls != 1 {
		t.Errorf("list calls=%d, want 1 (busy check must short-circuit before listing)", calls)
	}

	release()
	deadline := time.Now().Add(3 * time.Second)
	for up.IsRunning() {
		if time.Now().After(deadline) {
			t.Fatal("background update did not release the lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// cycle 正在跑时同样要拒绝手动更新，避免扫描与重建互相踩镜像状态。
func TestContainerUpdateActionReturns409WhenCycleRunning(t *testing.T) {
	a, _, stub, _ := newUpdateAPI(t)
	stub.setContainers(runningContainer("abcdef012345", "nginx"))

	sc := &blockingScan{started: make(chan struct{}), release: make(chan struct{})}
	r := cycle.New(sc, nil)
	a.cycle = r

	done := make(chan bool, 1)
	go func() { done <- r.Run(context.Background(), true) }()
	<-sc.started

	rr := doContainerAction(a, http.MethodPost, "/api/containers/nginx/update", "")
	if rr.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s, want 409 while a scan cycle runs", rr.Code, rr.Body.String())
	}

	close(sc.release)
	if !<-done {
		t.Error("cycle should finish after release")
	}
}

func TestContainerUpdateActionReturns503WhenDockerUnreachable(t *testing.T) {
	a, _, stub, _ := newUpdateAPI(t)
	stub.setPingStatus(http.StatusInternalServerError)

	rr := doContainerAction(a, http.MethodPost, "/api/containers/nginx/update", "")
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s, want 503", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "Docker") {
		t.Errorf("body=%s, want docker-unavailable hint", rr.Body.String())
	}
}

func TestContainerUpdateActionReturns503WhenSelfIDUnknown(t *testing.T) {
	stub := newDockerStub()
	srv := httptest.NewServer(stub.mux())
	defer srv.Close()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	live := config.NewLiveSettings(3600, false, "", true)
	// 零值 Updater 没有自身容器 ID：所有自动更新入口都必须 fail-closed
	a := &api{
		store: st, settings: live, jwtSecret: []byte("test"),
		docker: docker.NewClientForTest(srv.URL, srv.Client()), updater: &updater.Updater{},
	}

	rr := doContainerAction(a, http.MethodPost, "/api/containers/nginx/update", "")
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("update status=%d body=%s, want 503", rr.Code, rr.Body.String())
	}

	// 保存 auto 目标同样必须被拒绝，notify 目标仍允许
	rr = doContainerAction(a, http.MethodPut, "/api/containers/targets", `{"targets":[{"name":"nginx","mode":"auto"}]}`)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("auto target status=%d body=%s, want 503", rr.Code, rr.Body.String())
	}
	rr = doContainerAction(a, http.MethodPut, "/api/containers/targets", `{"targets":[{"name":"nginx","mode":"notify"}]}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("notify target status=%d body=%s, want 200", rr.Code, rr.Body.String())
	}
}

func TestContainerUpdateActionAcceptsRunningContainer(t *testing.T) {
	a, _, stub, up := newUpdateAPI(t)
	stub.setContainers(runningContainer("abcdef012345", "nginx"))

	rr := doContainerAction(a, http.MethodPost, "/api/containers/nginx/update", "")
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s, want 202", rr.Code, rr.Body.String())
	}
	var body struct {
		Result string `json:"result"`
		Name   string `json:"name"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Name != "nginx" {
		t.Errorf("name=%q, want nginx", body.Name)
	}

	// 后台更新会继续走 Docker（假服务未实现 inspect），最终必须释放单飞锁
	deadline := time.Now().Add(5 * time.Second)
	for up.IsRunning() {
		if time.Now().After(deadline) {
			t.Fatal("manual update never released the single-flight lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestContainerUpdateActionRejectsUnsafeContainerBeforeStarting(t *testing.T) {
	a, st, stub, up := newUpdateAPI(t)
	const id = "abcdef012345"
	stub.setContainers(runningContainer(id, "nginx"))
	stub.setInspect(id, map[string]any{
		"Id":         id,
		"Name":       "/nginx",
		"Image":      "sha256:old",
		"Config":     map[string]any{"Image": "nginx:latest", "Hostname": "nginx"},
		"HostConfig": map[string]any{"NetworkMode": "bridge", "AutoRemove": true},
		"NetworkSettings": map[string]any{"Networks": map[string]any{
			"bridge": map[string]any{"IPAddress": "172.17.0.2"},
		}},
	})

	rr := doContainerAction(a, http.MethodPost, "/api/containers/nginx/update", "")
	if rr.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s, want 409", rr.Code, rr.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !strings.Contains(body["error"], "AutoRemove") {
		t.Errorf("error=%q, want a readable AutoRemove reason", body["error"])
	}
	if body["reason"] == "" {
		t.Errorf("reason code is empty, want the raw skip reason")
	}
	if up.IsRunning() {
		t.Error("rejected update must not start a background task")
	}
	if list, _ := st.ListContainerUpdates(10); len(list) != 0 {
		t.Fatalf("rejected update left history: %+v", list)
	}
}

// 静态 IP 不再被拒绝：预检必须放行，交给 updater 断网重绑。
func TestContainerUpdateActionAcceptsStaticIPContainer(t *testing.T) {
	a, _, stub, up := newUpdateAPI(t)
	const id = "abcdef012345"
	stub.setContainers(runningContainer(id, "danmu-api"))
	stub.setInspect(id, map[string]any{
		"Id":         id,
		"Name":       "/danmu-api",
		"Image":      "sha256:old",
		"Config":     map[string]any{"Image": "logvar/danmu-api:latest", "Hostname": "danmu-api"},
		"HostConfig": map[string]any{"NetworkMode": "danmu_default", "AutoRemove": false},
		"NetworkSettings": map[string]any{"Networks": map[string]any{
			"danmu_default": map[string]any{"IPAMConfig": map[string]any{"IPv4Address": "192.168.160.2"}},
		}},
	})

	rr := doContainerAction(a, http.MethodPost, "/api/containers/danmu-api/update", "")
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s, want 202", rr.Code, rr.Body.String())
	}

	deadline := time.Now().Add(5 * time.Second)
	for up.IsRunning() {
		if time.Now().After(deadline) {
			t.Fatal("manual update never released the single-flight lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestContainerUpdateActionAcceptsForcePull(t *testing.T) {
	a, _, stub, up := newUpdateAPI(t)
	stub.setContainers(runningContainer("abcdef012345", "nginx"))

	// 非布尔值必须被拒绝，避免把 "yes"/"1" 之类静默当成 true。
	bad := doContainerAction(a, http.MethodPost, "/api/containers/nginx/update", `{"force_pull":"yes"}`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("force_pull=yes status=%d body=%s, want 400", bad.Code, bad.Body.String())
	}

	rr := doContainerAction(a, http.MethodPost, "/api/containers/nginx/update", `{"image":"nginx:latest","force_pull":true}`)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s, want 202", rr.Code, rr.Body.String())
	}
	var body struct {
		Image     string `json:"image"`
		ForcePull bool   `json:"force_pull"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Image != "nginx:latest" || !body.ForcePull {
		t.Fatalf("body=%+v, want image + force_pull", body)
	}

	deadline := time.Now().Add(5 * time.Second)
	for up.IsRunning() {
		if time.Now().After(deadline) {
			t.Fatal("manual update never released the single-flight lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestContainerUpdateActionValidatesImageRef(t *testing.T) {
	a, _, stub, _ := newUpdateAPI(t)
	stub.setContainers(runningContainer("abcdef012345", "nginx"))

	for _, ref := range []string{"bad image", "nginx:", "nginx//app", strings.Repeat("a", 256)} {
		payload := fmt.Sprintf(`{"image":%q}`, ref)
		rr := doContainerAction(a, http.MethodPost, "/api/containers/nginx/update", payload)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("image=%q status=%d body=%s, want 400", ref, rr.Code, rr.Body.String())
		}
	}

	rr := doContainerAction(a, http.MethodPost, "/api/containers/nginx/update", `{"image":"nginx:1.27"}`)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s, want 202", rr.Code, rr.Body.String())
	}
	var body struct {
		Name  string `json:"name"`
		Image string `json:"image"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Name != "nginx" || body.Image != "nginx:1.27" {
		t.Fatalf("body=%+v, want nginx / nginx:1.27", body)
	}
}

func TestContainerUpdatesLimitReturnsNewest(t *testing.T) {
	a, st, _, _ := newUpdateAPI(t)
	for i := 0; i < 5; i++ {
		if _, err := st.CreateContainerUpdate(&models.ContainerUpdate{
			ContainerName: "c" + strconv.Itoa(i),
			ImageRef:      "nginx:latest",
			Status:        models.ContainerUpdateSuccess,
		}); err != nil {
			t.Fatalf("seed update %d: %v", i, err)
		}
	}

	rr := httptest.NewRecorder()
	a.handleContainerUpdates(rr, httptest.NewRequest(http.MethodGet, "/api/container-updates?limit=2", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d", rr.Code)
	}
	var body struct {
		Count   int                      `json:"count"`
		Updates []models.ContainerUpdate `json:"updates"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Count != 2 || len(body.Updates) != 2 {
		t.Fatalf("count=%d len=%d, want 2", body.Count, len(body.Updates))
	}
	if body.Updates[0].ContainerName != "c4" || body.Updates[1].ContainerName != "c3" {
		t.Fatalf("updates=%+v, want newest two (c4,c3)", body.Updates)
	}
}

// blockingScan 用于把 cycle 卡在扫描阶段，模拟「扫描进行中」。
type blockingScan struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingScan) Run(ctx context.Context, force bool) bool {
	close(b.started)
	<-b.release
	return true
}
