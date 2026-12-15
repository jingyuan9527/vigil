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

const testContainerID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type dockerFake struct {
	t            *testing.T
	imageCalls   atomic.Int32
	createStatus int
	pullStatus   int
	healthStatus string
	createBody   atomic.Value
	startedOld   atomic.Bool
	renamedBack  atomic.Bool
	removedNew   atomic.Bool
	imageRemoved atomic.Bool
	stopCalls    atomic.Int32
	createCalls  atomic.Int32
}

func (f *dockerFake) mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"Id": testContainerID, "Names": []string{"/nginx"}, "Image": "nginx:latest",
			"ImageID": "sha256:old", "State": "running", "Status": "Up 2 hours",
		}})
	})
	mux.HandleFunc("/containers/"+testContainerID+"/json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{
			"Id":"`+testContainerID+`","Name":"/nginx","Image":"sha256:old",
			"State":{"Status":"running","Running":true,"Health":{"Status":"healthy"}},
			"Config":{"Image":"nginx:latest","Hostname":"`+testContainerID[:12]+`",
				"Labels":{"com.docker.compose.image":"sha256:old"},
				"Healthcheck":{"Test":["CMD","true"]}},
			"HostConfig":{"NetworkMode":"bridge","AutoRemove":false,"ContainerIDFile":""},
			"Mounts":[{"Type":"volume","Name":"data","Destination":"/data","RW":true}],
			"NetworkSettings":{"Networks":{"bridge":{"IPAddress":"172.17.0.2","Aliases":["nginx"]}}}
		}`)
	})
	mux.HandleFunc("/images/nginx:latest/json", func(w http.ResponseWriter, r *http.Request) {
		n := f.imageCalls.Add(1)
		id, digest := "sha256:old", "nginx@sha256:old"
		if n >= 2 {
			id, digest = "sha256:new", "nginx@sha256:new"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": id, "RepoTags": []string{"nginx:latest"}, "RepoDigests": []string{digest},
		})
	})
	mux.HandleFunc("/images/create", func(w http.ResponseWriter, r *http.Request) {
		if f.pullStatus != 0 && f.pullStatus != http.StatusOK {
			w.WriteHeader(f.pullStatus)
			_, _ = io.WriteString(w, `{"message":"pull failed"}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"status":"Downloaded"}`+"\n")
	})
	mux.HandleFunc("/containers/"+testContainerID+"/stop", func(w http.ResponseWriter, r *http.Request) {
		f.stopCalls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/"+testContainerID+"/rename", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") == "nginx" {
			f.renamedBack.Store(true)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/create", func(w http.ResponseWriter, r *http.Request) {
		f.createCalls.Add(1)
		b, _ := io.ReadAll(r.Body)
		f.createBody.Store(string(b))
		if f.createStatus != 0 && f.createStatus != http.StatusCreated {
			w.WriteHeader(f.createStatus)
			_, _ = io.WriteString(w, `{"message":"create failed"}`)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"Id":"new1","Warnings":[]}`)
	})
	mux.HandleFunc("/containers/new1/start", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/"+testContainerID+"/start", func(w http.ResponseWriter, r *http.Request) {
		f.startedOld.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/new1/json", func(w http.ResponseWriter, r *http.Request) {
		hs := f.healthStatus
		if hs == "" {
			hs = "healthy"
		}
		_, _ = io.WriteString(w, `{"Id":"new1","Name":"/nginx","State":{"Status":"running","Running":true,"Health":{"Status":"`+hs+`"}},"Config":{},"HostConfig":{},"NetworkSettings":{"Networks":{}}}`)
	})
	mux.HandleFunc("/containers/new1", func(w http.ResponseWriter, r *http.Request) {
		f.removedNew.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/"+testContainerID, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/images/sha256:old/json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"Id": "sha256:old", "RepoTags": []string{}, "RepoDigests": []string{}})
	})
	mux.HandleFunc("/images/sha256:old", func(w http.ResponseWriter, r *http.Request) {
		f.imageRemoved.Store(true)
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

func newTestUpdater(t *testing.T, f *dockerFake, cleanup bool) (*Updater, *store.Store, *httptest.Server) {
	t.Helper()
	dsrv := httptest.NewServer(f.mux())
	t.Cleanup(dsrv.Close)
	dcli := docker.NewClientForTest(dsrv.URL, dsrv.Client())

	rsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Docker-Content-Digest", "sha256:new")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(rsrv.Close)
	reg := registry.NewClientWithMirrorAndHTTP(true, strings.TrimPrefix(rsrv.URL, "http://"), rsrv.Client())

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := st.ReplaceContainerTargets([]models.ContainerTarget{{Name: "nginx", Mode: models.ContainerModeAuto}}); err != nil {
		t.Fatalf("targets: %v", err)
	}
	live := config.NewLiveSettings(3600, false, "", false)
	live.Apply(config.Settings{ScanInterval: 3600, ScanMode: config.ScanModeInterval, AutoUpdateCleanup: cleanup})
	u := New(dcli, st, live, reg, notification.NewDispatcher(st))
	// 测试进程不在容器内，显式注入自身 ID 以启用 fail-closed 保护下的更新路径。
	u.selfID = "test-self"
	_ = dsrv
	return u, st, dsrv
}

func TestUpdaterSuccessRebuildsAndCleansUp(t *testing.T) {
	f := &dockerFake{t: t}
	u, st, _ := newTestUpdater(t, f, true)

	if !u.Run(context.Background()) {
		t.Fatal("Run returned false")
	}
	if f.stopCalls.Load() != 1 {
		t.Fatalf("stop calls=%d", f.stopCalls.Load())
	}
	if f.createCalls.Load() != 1 {
		t.Fatalf("create calls=%d", f.createCalls.Load())
	}
	body, _ := f.createBody.Load().(string)
	for _, want := range []string{
		`"com.docker.compose.image":"sha256:new"`, `"Source":"data"`, `"Target":"/data"`, `"EndpointsConfig"`,
		// 所有权标记：按名补偿删除前靠它证明容器是本次重建创建的。
		`"io.vigil.upgrade.original-id":"` + testContainerID + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("create body missing %s: %s", want, body)
		}
	}
	if strings.Contains(body, `"Hostname":"`+testContainerID[:12]+`"`) {
		t.Errorf("create body still contains old hostname: %s", body)
	}
	if strings.Contains(body, "ContainerIDFile") {
		t.Errorf("create body still contains ContainerIDFile: %s", body)
	}
	if !f.imageRemoved.Load() {
		t.Error("old image was not removed with cleanup enabled")
	}
	list, err := st.ListContainerUpdates(10)
	if err != nil || len(list) != 1 {
		t.Fatalf("history=%+v err=%v", list, err)
	}
	if list[0].Status != models.ContainerUpdateSuccess || list[0].NewDigest != "new" {
		t.Fatalf("history=%+v", list[0])
	}
}

func TestUpdaterPullFailureLeavesContainerRunning(t *testing.T) {
	f := &dockerFake{t: t, pullStatus: http.StatusInternalServerError}
	u, st, _ := newTestUpdater(t, f, false)

	u.Run(context.Background())
	if f.stopCalls.Load() != 0 {
		t.Fatalf("container was stopped after pull failure: %d", f.stopCalls.Load())
	}
	if f.createCalls.Load() != 0 {
		t.Fatalf("container was created after pull failure: %d", f.createCalls.Load())
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateFailed || !strings.Contains(list[0].Error, "pull") {
		t.Fatalf("history=%+v", list)
	}
}

func TestUpdaterRollbackOnCreateFailure(t *testing.T) {
	f := &dockerFake{t: t, createStatus: http.StatusInternalServerError}
	u, st, _ := newTestUpdater(t, f, false)

	u.Run(context.Background())
	if !f.renamedBack.Load() {
		t.Error("old container was not renamed back")
	}
	if !f.startedOld.Load() {
		t.Error("old container was not restarted")
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateRolledBack {
		t.Fatalf("history=%+v", list)
	}
}

func TestUpdaterRollbackOnUnhealthy(t *testing.T) {
	f := &dockerFake{t: t, healthStatus: "unhealthy"}
	u, st, _ := newTestUpdater(t, f, false)

	u.Run(context.Background())
	if !f.removedNew.Load() {
		t.Error("new unhealthy container was not removed")
	}
	if !f.startedOld.Load() {
		t.Error("old container was not restarted")
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateRolledBack {
		t.Fatalf("history=%+v", list)
	}
}

func TestUpdaterManualMissing(t *testing.T) {
	f := &dockerFake{t: t}
	u, _, _ := newTestUpdater(t, f, false)
	if u.UpdateOne(context.Background(), "missing") {
		t.Fatal("UpdateOne missing returned true")
	}
}

func TestSplitBackupName(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"nginx-vigil-old-1700000000000000000", "nginx", true},
		{"my-app-vigil-old-1", "my-app", true},
		{"nginx", "", false},
		{"nginx-vigil-old-abc", "", false},
		{"-vigil-old-1", "", false},
	} {
		got, ok := splitBackupName(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("splitBackupName(%q)=(%q,%v), want (%q,%v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestReconcileOrphansRestoresBackup(t *testing.T) {
	const backupID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	var renamed, started atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"Id": backupID, "Names": []string{"/nginx-vigil-old-123"}, "Image": "nginx:latest",
			"ImageID": "sha256:old", "State": "exited", "Status": "Exited",
		}})
	})
	mux.HandleFunc("/containers/"+backupID+"/rename", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != "nginx" {
			t.Errorf("rename name=%q", r.URL.Query().Get("name"))
		}
		renamed.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/"+backupID+"/start", func(w http.ResponseWriter, r *http.Request) {
		started.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	// 只有存在未完成的更新记录时，启动对账才允许介入。
	// 时间刻意早于 ReapStale 的 1 分钟阈值：真实重启几乎必然超过 1 分钟，
	// 对账必须在回收陈旧行之前完成，否则备份容器永远不会被恢复。
	if _, err := st.CreateContainerUpdate(&models.ContainerUpdate{
		ContainerName: "nginx", ImageRef: "nginx:latest", OldImageID: "sha256:old",
		Status: models.ContainerUpdateRunning, StartedAt: time.Now().Add(-5 * time.Minute).UTC(),
	}); err != nil {
		t.Fatalf("seed interrupted update: %v", err)
	}
	live := config.NewLiveSettings(3600, false, "", false)
	u := New(docker.NewClientForTest(srv.URL, srv.Client()), st, live, nil, notification.NewDispatcher(st))
	u.selfID = "test-self"
	u.ReconcileOrphans(context.Background())

	if !renamed.Load() || !started.Load() {
		t.Fatalf("reconcile did not restore backup: renamed=%v started=%v", renamed.Load(), started.Load())
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateRolledBack || list[0].ContainerName != "nginx" {
		t.Fatalf("history=%+v", list)
	}
	if list[0].Error == "" {
		t.Error("reconcile should record why the update was rolled back")
	}
}

func TestReconcileOrphansLeavesBackupWithoutInterruptedUpdate(t *testing.T) {
	const backupID = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	var removed, renamed, started atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"Id": backupID, "Names": []string{"/web-vigil-old-42"}, "Image": "nginx:latest",
			"ImageID": "sha256:old", "State": "exited", "Status": "Exited",
		}})
	})
	mux.HandleFunc("/containers/"+backupID, func(w http.ResponseWriter, r *http.Request) {
		removed.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/"+backupID+"/rename", func(w http.ResponseWriter, r *http.Request) {
		renamed.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/"+backupID+"/start", func(w http.ResponseWriter, r *http.Request) {
		started.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	// 已成功结束的记录 + 遗留备份：不能因为备份存在就回滚一次正常的更新。
	id, err := st.CreateContainerUpdate(&models.ContainerUpdate{
		ContainerName: "web", ImageRef: "nginx:latest", OldImageID: "sha256:old",
		Status: models.ContainerUpdateRunning, StartedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("seed history: %v", err)
	}
	if err := st.FinishContainerUpdate(id, models.ContainerUpdateSuccess, "", "sha256:new", "sha256:new"); err != nil {
		t.Fatalf("finish history: %v", err)
	}

	live := config.NewLiveSettings(3600, false, "", false)
	u := New(docker.NewClientForTest(srv.URL, srv.Client()), st, live, nil, notification.NewDispatcher(st))
	u.selfID = "test-self"
	u.ReconcileOrphans(context.Background())

	if removed.Load() || renamed.Load() || started.Load() {
		t.Fatalf("reconcile touched containers without an interrupted update: removed=%v renamed=%v started=%v",
			removed.Load(), renamed.Load(), started.Load())
	}
	list, _ := st.ListContainerUpdates(10)
	if len(list) != 1 || list[0].Status != models.ContainerUpdateSuccess {
		t.Fatalf("history changed: %+v", list)
	}
}

func TestBuildCreateRequestSanitizes(t *testing.T) {
	insp := &docker.ContainerInspect{
		ID:   testContainerID,
		Name: "nginx",
		Mounts: []docker.ContainerMount{
			{Type: "volume", Name: "data", Destination: "/data", RW: true},
		},
		NetworkSettings: docker.ContainerNetworkSettings{Networks: map[string]*docker.NetworkEndpoint{
			"bridge": {IPAddress: "172.17.0.2", Aliases: []string{"nginx"}},
		}},
	}
	cfg := map[string]any{
		"Image": "nginx:latest", "Hostname": testContainerID[:12],
		"MacAddress": "02:42:ac:11:00:02",
		"Labels":     map[string]any{"com.docker.compose.image": "sha256:old"},
	}
	host := map[string]any{
		"NetworkMode": "bridge", "ContainerIDFile": "/tmp/cid",
		"Mounts": []any{},
	}
	body, err := buildCreateRequest(insp, cfg, host, "sha256:new")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	s := string(body)
	for _, notWant := range []string{"ContainerIDFile", testContainerID[:12]} {
		if strings.Contains(s, notWant) {
			t.Errorf("body still contains %s: %s", notWant, s)
		}
	}
	// 用户显式设置的 MAC 不随重建丢弃（自动分配的 MAC 才会被清理）。
	if !strings.Contains(s, "02:42:ac:11:00:02") {
		t.Errorf("explicit MacAddress was dropped: %s", s)
	}
	for _, want := range []string{"sha256:new", `"Source":"data"`, "EndpointsConfig"} {
		if !strings.Contains(s, want) {
			t.Errorf("body missing %s: %s", want, s)
		}
	}
}
