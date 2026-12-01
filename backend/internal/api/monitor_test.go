package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"vigil/internal/config"
	"vigil/internal/docker"
	"vigil/internal/models"
	"vigil/internal/notification"
	"vigil/internal/store"
	"vigil/internal/updater"
)

func TestMonitorMergesContainersAndOrphans(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "OK")
	})
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"Id": "cid-nginx", "Names": []string{"/nginx"}, "Image": "nginx:latest", "ImageID": "sha256:1", "State": "running", "Status": "Up 3 hours"},
			{"Id": "cid-memos", "Names": []string{"/memos"}, "Image": "neosmemo/memos:26.11.3", "ImageID": "sha256:2", "State": "running", "Status": "Up 1 hour"},
		})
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

	// 镜像表：nginx 被容器引用，redis 是孤儿引用
	if err := st.UpsertImage(&models.Image{
		Name: "library/nginx", Reference: "nginx:latest", Registry: "docker.io", Tag: "latest",
		Source: "docker", Status: models.StatusUpdateAvailable,
	}); err != nil {
		t.Fatalf("seed nginx: %v", err)
	}
	if err := st.UpsertImage(&models.Image{
		Name: "library/redis", Reference: "redis:7", Registry: "docker.io", Tag: "7",
		Source: "manual", Status: models.StatusUnknown,
	}); err != nil {
		t.Fatalf("seed redis: %v", err)
	}
	if err := st.ReplaceContainerTargets([]models.ContainerTarget{{Name: "nginx", Mode: models.ContainerModeAuto}}); err != nil {
		t.Fatalf("targets: %v", err)
	}

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/monitor", nil)
	a.handleMonitor(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET monitor status=%d body=%s", rr.Code, rr.Body.String())
	}

	var body struct {
		DockerAvailable bool                    `json:"docker_available"`
		Containers      []models.MonitorItem    `json:"containers"`
		OrphanImages    []models.MonitoredImage `json:"orphan_images"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !body.DockerAvailable {
		t.Fatal("docker_available should be true")
	}
	if len(body.Containers) != 2 {
		t.Fatalf("containers len=%d, want 2: %+v", len(body.Containers), body.Containers)
	}

	// nginx 容器应挂载镜像信息 + 目标模式
	var nginx *models.MonitorItem
	for i := range body.Containers {
		if body.Containers[i].Name == "nginx" {
			nginx = &body.Containers[i]
		}
	}
	if nginx == nil {
		t.Fatal("nginx container not found")
	}
	if !nginx.Target || nginx.Mode != models.ContainerModeAuto {
		t.Fatalf("nginx target/mode wrong: %+v", nginx)
	}
	if nginx.ImageInfo == nil || nginx.ImageInfo.Reference != "nginx:latest" || nginx.ImageInfo.Status != models.StatusUpdateAvailable {
		t.Fatalf("nginx image_info wrong: %+v", nginx.ImageInfo)
	}

	// redis 引用未被任何容器引用，应出现在孤儿分组
	if len(body.OrphanImages) != 1 || body.OrphanImages[0].Reference != "redis:7" {
		t.Fatalf("orphan_images wrong: %+v", body.OrphanImages)
	}
}

func TestMonitorWithoutDockerKeepsTargets(t *testing.T) {
	a, st := newContainerTestAPI(t)
	_ = st.ReplaceContainerTargets([]models.ContainerTarget{{Name: "nginx", Mode: models.ContainerModeAuto}})

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/monitor", nil)
	a.handleMonitor(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d", rr.Code)
	}
	var body struct {
		DockerAvailable bool                 `json:"docker_available"`
		Containers      []models.MonitorItem `json:"containers"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &body)
	if body.DockerAvailable {
		t.Fatal("docker_available should be false")
	}
	if len(body.Containers) != 1 || body.Containers[0].Name != "nginx" || body.Containers[0].State != "missing" {
		t.Fatalf("containers=%+v", body.Containers)
	}
}
