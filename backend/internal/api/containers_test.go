package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"vigil/internal/config"
	"vigil/internal/docker"
	"vigil/internal/models"
	"vigil/internal/notification"
	"vigil/internal/store"
	"vigil/internal/updater"
)

func newContainerTestAPI(t *testing.T) (*api, *store.Store) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	live := config.NewLiveSettings(3600, false, "", true)
	return &api{store: st, settings: live, jwtSecret: []byte("test")}, st
}

func TestContainerTargetsAPI(t *testing.T) {
	a, st := newContainerTestAPI(t)

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/containers/targets",
		strings.NewReader(`{"targets":[{"name":"nginx","mode":"auto"},{"name":"redis","mode":"notify"}]}`))
	a.handleContainerAction(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT targets status=%d body=%s", rr.Code, rr.Body.String())
	}
	list, err := st.ListContainerTargets()
	if err != nil || len(list) != 2 {
		t.Fatalf("targets=%+v err=%v", list, err)
	}
	if list[0].Name != "nginx" || list[0].Mode != models.ContainerModeAuto {
		t.Fatalf("unexpected targets: %+v", list)
	}

	// 非法模式
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/containers/targets",
		strings.NewReader(`{"targets":[{"name":"nginx","mode":"sometimes"}]}`))
	a.handleContainerAction(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid mode status=%d, want 400", rr.Code)
	}

	// 非法名称
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/containers/targets",
		strings.NewReader(`{"targets":[{"name":"bad name!","mode":"auto"}]}`))
	a.handleContainerAction(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid name status=%d, want 400", rr.Code)
	}
}

func TestContainersListWithoutDocker(t *testing.T) {
	a, st := newContainerTestAPI(t)
	_ = st.ReplaceContainerTargets([]models.ContainerTarget{{Name: "nginx", Mode: models.ContainerModeAuto}})

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/containers", nil)
	a.handleContainers(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET containers status=%d", rr.Code)
	}
	var body struct {
		DockerAvailable bool                   `json:"docker_available"`
		Containers      []models.ContainerInfo `json:"containers"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.DockerAvailable {
		t.Fatal("docker_available should be false when client is nil")
	}
	if len(body.Containers) != 1 || body.Containers[0].Name != "nginx" || body.Containers[0].State != "missing" {
		t.Fatalf("containers=%+v", body.Containers)
	}
}

func TestContainersListMergesDockerTargetsAndHistory(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "OK")
	})
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"Id": "cid-nginx", "Names": []string{"/nginx"}, "Image": "nginx:latest",
			"ImageID": "sha256:1", "State": "running", "Status": "Up 3 hours",
		}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	live := config.NewLiveSettings(3600, false, "", true)
	dcli := docker.NewClientForTest(srv.URL, srv.Client())
	up := updater.New(dcli, st, live, nil, notification.NewDispatcher(st))
	a := &api{store: st, settings: live, jwtSecret: []byte("test"), docker: dcli, updater: up}

	if err := st.ReplaceContainerTargets([]models.ContainerTarget{
		{Name: "nginx", Mode: models.ContainerModeAuto},
		{Name: "redis", Mode: models.ContainerModeNotify},
	}); err != nil {
		t.Fatalf("targets: %v", err)
	}
	if _, err := st.CreateContainerUpdate(&models.ContainerUpdate{
		ContainerName: "nginx", ImageRef: "nginx:latest",
		Status: models.ContainerUpdateFailed, Error: "pull: boom",
	}); err != nil {
		t.Fatalf("history: %v", err)
	}

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/containers", nil)
	a.handleContainers(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET containers status=%d body=%s", rr.Code, rr.Body.String())
	}
	var body struct {
		DockerAvailable bool                   `json:"docker_available"`
		Updating        bool                   `json:"updating"`
		Containers      []models.ContainerInfo `json:"containers"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !body.DockerAvailable {
		t.Error("docker_available should be true when ping succeeds")
	}
	if body.Updating {
		t.Error("updating should be false when no update is running")
	}
	if len(body.Containers) != 2 {
		t.Fatalf("containers=%+v, want docker container + missing target", body.Containers)
	}
	byName := map[string]models.ContainerInfo{}
	for _, c := range body.Containers {
		byName[c.Name] = c
	}
	nginx, ok := byName["nginx"]
	if !ok || nginx.State != "running" || !nginx.Target || nginx.Mode != models.ContainerModeAuto {
		t.Fatalf("nginx entry=%+v", nginx)
	}
	if nginx.LastUpdate == nil || nginx.LastUpdate.Status != models.ContainerUpdateFailed {
		t.Fatalf("nginx last update=%+v", nginx.LastUpdate)
	}
	redis, ok := byName["redis"]
	if !ok || redis.State != "missing" || !redis.Target || redis.Mode != models.ContainerModeNotify {
		t.Fatalf("redis entry=%+v (configured target should stay visible as missing)", redis)
	}
	if redis.LastUpdate != nil {
		t.Errorf("redis last update=%+v, want nil", redis.LastUpdate)
	}
	if body.Containers[0].Name != "nginx" || body.Containers[1].Name != "redis" {
		t.Errorf("containers not sorted by name: %+v", body.Containers)
	}
}

func TestContainerUpdateRequiresDependencies(t *testing.T) {
	a, _ := newContainerTestAPI(t)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/containers/nginx/update", nil)
	a.handleContainerAction(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("update without deps status=%d, want 503", rr.Code)
	}
}

func TestContainerTargetsDefaultsAndClears(t *testing.T) {
	a, st := newContainerTestAPI(t)
	if err := st.ReplaceContainerTargets([]models.ContainerTarget{{Name: "old", Mode: models.ContainerModeAuto}}); err != nil {
		t.Fatalf("seed targets: %v", err)
	}

	// 空列表表示清空全部目标
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/containers/targets", strings.NewReader(`{"targets":[]}`))
	a.handleContainerAction(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT empty targets status=%d body=%s", rr.Code, rr.Body.String())
	}
	if list, _ := st.ListContainerTargets(); len(list) != 0 {
		t.Fatalf("targets not cleared: %+v", list)
	}

	// 名称去空格，模式缺省为 notify
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/containers/targets",
		strings.NewReader(`{"targets":[{"name":"  nginx  ","mode":"  "}]}`))
	a.handleContainerAction(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT trimmed target status=%d body=%s", rr.Code, rr.Body.String())
	}
	list, err := st.ListContainerTargets()
	if err != nil || len(list) != 1 {
		t.Fatalf("targets=%+v err=%v", list, err)
	}
	if list[0].Name != "nginx" || list[0].Mode != models.ContainerModeNotify {
		t.Fatalf("target=%+v, want nginx/notify", list[0])
	}
}

func TestContainerTargetsRejectsDuplicatesAndOversize(t *testing.T) {
	a, _ := newContainerTestAPI(t)

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/containers/targets",
		strings.NewReader(`{"targets":[{"name":"nginx","mode":"auto"},{"name":"nginx","mode":"notify"}]}`))
	a.handleContainerAction(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("duplicate names status=%d, want 400", rr.Code)
	}

	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/containers/targets",
		strings.NewReader(`{"targets":[{"name":"`+strings.Repeat("a", 129)+`","mode":"auto"}]}`))
	a.handleContainerAction(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("129-char name status=%d, want 400", rr.Code)
	}

	var sb strings.Builder
	sb.WriteString(`{"targets":[`)
	for i := 0; i < 201; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`{"name":"c`)
		sb.WriteString(strconv.Itoa(i))
		sb.WriteString(`","mode":"auto"}`)
	}
	sb.WriteString(`]}`)
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/containers/targets", strings.NewReader(sb.String()))
	a.handleContainerAction(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("201 targets status=%d, want 400", rr.Code)
	}
}

func TestContainerActionRouting(t *testing.T) {
	a, _ := newContainerTestAPI(t)

	// 更新接口只接受 POST
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/containers/nginx/update", nil)
	a.handleContainerAction(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET update status=%d, want 405", rr.Code)
	}

	// 名称非法（URL 解码后含空格）
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/containers/bad%20name/update", nil)
	a.handleContainerAction(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid name status=%d body=%s, want 400", rr.Code, rr.Body.String())
	}

	// 未知子路径
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/containers/nginx/unknown", nil)
	a.handleContainerAction(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unknown subpath status=%d, want 404", rr.Code)
	}
}

func TestContainerUpdatesLimitClamped(t *testing.T) {
	a, st := newContainerTestAPI(t)
	for i := 0; i < 3; i++ {
		if _, err := st.CreateContainerUpdate(&models.ContainerUpdate{
			ContainerName: "nginx", ImageRef: "nginx:latest", Status: models.ContainerUpdateSuccess,
		}); err != nil {
			t.Fatalf("seed update: %v", err)
		}
	}

	for _, tc := range []struct {
		query    string
		wantCode int
		wantNum  int
	}{
		{"?limit=0", http.StatusOK, 1},   // 下限 1
		{"?limit=-5", http.StatusOK, 1},  // 负数同样被夹到 1
		{"?limit=abc", http.StatusOK, 3}, // 非法值退回默认 50
	} {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/container-updates"+tc.query, nil)
		a.handleContainerUpdates(rr, req)
		if rr.Code != tc.wantCode {
			t.Fatalf("query %q status=%d, want %d", tc.query, rr.Code, tc.wantCode)
		}
		var body struct {
			Count int `json:"count"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %q: %v", tc.query, err)
		}
		if body.Count != tc.wantNum {
			t.Errorf("query %q count=%d, want %d", tc.query, body.Count, tc.wantNum)
		}
	}
}

func TestContainerUpdatesLimit(t *testing.T) {
	a, st := newContainerTestAPI(t)
	_, _ = st.CreateContainerUpdate(&models.ContainerUpdate{
		ContainerName: "nginx", ImageRef: "nginx:latest", Status: models.ContainerUpdateSuccess,
	})

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/container-updates?limit=999", nil)
	a.handleContainerUpdates(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET updates status=%d", rr.Code)
	}
	var body struct {
		Count int `json:"count"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &body)
	if body.Count != 1 {
		t.Fatalf("count=%d, want 1", body.Count)
	}
}
