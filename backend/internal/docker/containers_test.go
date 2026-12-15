package docker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestListAndInspectContainers(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/json", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("all") != "1" {
			t.Errorf("all=%q, want 1", r.URL.Query().Get("all"))
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"Id": "abc", "Names": []string{"/nginx"}, "Image": "nginx:latest",
				"ImageID": "sha256:1", "State": "running", "Status": "Up 2 hours",
				"NetworkMode": "bridge",
			},
		})
	})
	mux.HandleFunc("/containers/abc/json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{
			"Id":"abc","Name":"/nginx","Image":"sha256:1",
			"State":{"Status":"running","Running":true},
			"Config":{"Image":"nginx:latest","Hostname":"abc"},
			"HostConfig":{"NetworkMode":"bridge","AutoRemove":false},
			"Mounts":[{"Type":"volume","Name":"data","Destination":"/data"}],
			"NetworkSettings":{"Networks":{"bridge":{"IPAddress":"172.17.0.2","Aliases":["nginx"]}}}
		}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	list, err := c.ListContainers(context.Background(), true)
	if err != nil {
		t.Fatalf("ListContainers: %v", err)
	}
	if len(list) != 1 || list[0].Name != "nginx" || list[0].Image != "nginx:latest" {
		t.Fatalf("unexpected list: %+v", list)
	}

	insp, err := c.InspectContainer(context.Background(), "abc")
	if err != nil {
		t.Fatalf("InspectContainer: %v", err)
	}
	if insp.Name != "nginx" || !insp.State.Running {
		t.Fatalf("unexpected inspect: %+v", insp)
	}
	if !strings.Contains(string(insp.Config), "nginx:latest") {
		t.Fatalf("Config raw lost: %s", insp.Config)
	}
	if insp.NetworkSettings.Networks["bridge"].IPAddress != "172.17.0.2" {
		t.Fatalf("network endpoint lost: %+v", insp.NetworkSettings.Networks)
	}
}

func TestContainerWrites(t *testing.T) {
	var renamed, created, started, removed, imageRemoved atomic.Bool
	var createBody string
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/c1/stop", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") != "10" {
			t.Errorf("stop timeout=%q, want 10", r.URL.Query().Get("t"))
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/c1/rename", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != "nginx-vigil-old-1" {
			t.Errorf("rename name=%q", r.URL.Query().Get("name"))
		}
		renamed.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/create", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != "nginx" {
			t.Errorf("create name=%q", r.URL.Query().Get("name"))
		}
		b, _ := io.ReadAll(r.Body)
		createBody = string(b)
		created.Store(true)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"Id":"new1","Warnings":[]}`)
	})
	mux.HandleFunc("/containers/new1/start", func(w http.ResponseWriter, r *http.Request) {
		started.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/containers/old1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("remove method=%s", r.Method)
		}
		removed.Store(true)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/images/sha256:old", func(w http.ResponseWriter, r *http.Request) {
		imageRemoved.Store(true)
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())
	ctx := context.Background()

	if err := c.StopContainer(ctx, "c1", 10); err != nil {
		t.Fatalf("StopContainer: %v", err)
	}
	if err := c.RenameContainer(ctx, "c1", "nginx-vigil-old-1"); err != nil {
		t.Fatalf("RenameContainer: %v", err)
	}
	id, err := c.CreateContainer(ctx, "nginx", []byte(`{"Image":"nginx:latest"}`))
	if err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}
	if id != "new1" {
		t.Fatalf("create id=%q", id)
	}
	if err := c.StartContainer(ctx, id); err != nil {
		t.Fatalf("StartContainer: %v", err)
	}
	if err := c.RemoveContainer(ctx, "old1", false); err != nil {
		t.Fatalf("RemoveContainer: %v", err)
	}
	if err := c.RemoveImage(ctx, "sha256:old", false); err != nil {
		t.Fatalf("RemoveImage: %v", err)
	}
	if !renamed.Load() || !created.Load() || !started.Load() || !removed.Load() || !imageRemoved.Load() {
		t.Fatalf("writes not all observed: rename=%v create=%v start=%v remove=%v image=%v",
			renamed.Load(), created.Load(), started.Load(), removed.Load(), imageRemoved.Load())
	}
	if !strings.Contains(createBody, "nginx:latest") {
		t.Fatalf("create body=%s", createBody)
	}
}

func TestPullImageStream(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/images/create", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("fromImage") != "ghcr.io/foo/bar" {
			t.Errorf("fromImage=%q", r.URL.Query().Get("fromImage"))
		}
		if r.URL.Query().Get("tag") != "1.2.3" {
			t.Errorf("tag=%q", r.URL.Query().Get("tag"))
		}
		if r.Header.Get("X-Registry-Auth") == "" {
			t.Errorf("missing X-Registry-Auth")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"status":"Pulling from foo/bar"}
{"status":"Download complete"}
`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	if err := c.PullImage(context.Background(), "ghcr.io/foo/bar:1.2.3"); err != nil {
		t.Fatalf("PullImage: %v", err)
	}
}

func TestPullImageReportsStreamError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/images/create", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"error":"denied","errorDetail":{"message":"access denied"}}`+"\n")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	err := c.PullImage(context.Background(), "private/app:latest")
	if err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("PullImage error=%v, want access denied", err)
	}
}

func TestWaitContainerHealthy(t *testing.T) {
	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/h1/json", func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		status := "starting"
		boolStr := "true"
		if n >= 2 {
			status = "healthy"
			boolStr = "true"
		}
		_, _ = io.WriteString(w, `{"Id":"h1","Name":"/h1","State":{"Status":"running","Running":`+boolStr+
			`,"Health":{"Status":"`+status+`"}},"Config":{},"HostConfig":{},"NetworkSettings":{"Networks":{}}}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	if err := c.WaitContainerHealthy(context.Background(), "h1"); err != nil {
		t.Fatalf("WaitContainerHealthy: %v", err)
	}
	if calls.Load() < 2 {
		t.Fatalf("expected at least 2 polls, got %d", calls.Load())
	}
}

func TestWaitContainerHealthyNoHealthcheck(t *testing.T) {
	shrinkStartStabilization(t)
	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/h2/json", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"Id":"h2","Name":"/h2","State":{"Status":"running","Running":true,"StartedAt":"2026-01-01T00:00:00Z"},"Config":{},"HostConfig":{},"NetworkSettings":{"Networks":{}}}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	if err := c.WaitContainerHealthy(context.Background(), "h2"); err != nil {
		t.Fatalf("WaitContainerHealthy: %v", err)
	}
	if calls.Load() < 2 {
		t.Fatalf("expected a stabilization window with multiple polls, got %d", calls.Load())
	}
}

// 无 healthcheck + restart: always：容器崩掉会被 daemon 立刻拉起，
// 只看 Running 会把崩溃循环当成成功，然后删掉还能回滚的备份容器。
func TestWaitContainerHealthyRejectsRestartLoop(t *testing.T) {
	shrinkStartStabilization(t)
	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/loop/json", func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		restarts := 0
		if n >= 2 {
			restarts = 1
		}
		_, _ = io.WriteString(w, `{"Id":"loop","Name":"/loop","State":{"Status":"running","Running":true,`+
			`"RestartCount":`+strconv.Itoa(restarts)+`,"StartedAt":"2026-01-01T00:00:0`+strconv.Itoa(restarts)+`Z"},`+
			`"Config":{},"HostConfig":{},"NetworkSettings":{"Networks":{}}}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	err := c.WaitContainerHealthy(context.Background(), "loop")
	if err == nil || !strings.Contains(err.Error(), "restarted") {
		t.Fatalf("error=%v, want a restart-loop failure", err)
	}
}

// 有 healthcheck 时也要识别重启：重启后立刻 healthy 说明新镜像不稳定。
func TestWaitContainerHealthyRejectsRestartWithHealthcheck(t *testing.T) {
	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/hloop2/json", func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"Id":"hloop2","Name":"/hloop2","State":{"Status":"running","Running":true,`+
				`"RestartCount":0,"StartedAt":"2026-01-01T00:00:00Z","Health":{"Status":"starting"}},`+
				`"Config":{},"HostConfig":{},"NetworkSettings":{"Networks":{}}}`)
			return
		}
		_, _ = io.WriteString(w, `{"Id":"hloop2","Name":"/hloop2","State":{"Status":"running","Running":true,`+
			`"RestartCount":1,"StartedAt":"2026-01-01T00:00:05Z","Health":{"Status":"healthy"}},`+
			`"Config":{},"HostConfig":{},"NetworkSettings":{"Networks":{}}}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	if err := c.WaitContainerHealthy(context.Background(), "hloop2"); err == nil || !strings.Contains(err.Error(), "restarted") {
		t.Fatalf("error=%v, want a restart-loop failure", err)
	}
}

// shrinkStartStabilization 把稳定窗口缩到毫秒级，避免测试真的等 10 秒。
func shrinkStartStabilization(t *testing.T) {
	t.Helper()
	prevWindow, prevPoll := containerStartStabilization, containerStartPollInterval
	containerStartStabilization = 150 * time.Millisecond
	containerStartPollInterval = 20 * time.Millisecond
	t.Cleanup(func() {
		containerStartStabilization = prevWindow
		containerStartPollInterval = prevPoll
	})
}

func TestIdempotentRemovalsAndAPIError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/missing", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"message":"No such container"}`)
	})
	mux.HandleFunc("/images/missing", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"message":"No such image"}`)
	})
	mux.HandleFunc("/containers/conflict/stop", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"message":"container is paused"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())
	ctx := context.Background()

	if err := c.RemoveContainer(ctx, "missing", false); err != nil {
		t.Fatalf("RemoveContainer 404 should be idempotent: %v", err)
	}
	if err := c.RemoveImage(ctx, "missing", false); err != nil {
		t.Fatalf("RemoveImage 404 should be idempotent: %v", err)
	}
	err := c.StopContainer(ctx, "conflict", 10)
	if !IsConflict(err) {
		t.Fatalf("StopContainer conflict err=%v", err)
	}
	if !IsNotFound(&APIError{StatusCode: http.StatusNotFound}) {
		t.Fatal("IsNotFound should match 404 APIError")
	}
}

func TestEscapePathKeepsImageSlash(t *testing.T) {
	if got := escapePath("ghcr.io/foo/bar:1.2.3"); got != "ghcr.io/foo/bar:1.2.3" {
		t.Fatalf("escapePath=%q", got)
	}
	if got := escapePath("../../containers/json"); got != "" {
		t.Fatalf("escapePath traversal=%q, want empty", got)
	}
	repo, tag := splitImageRef("ghcr.io/foo/bar:1.2.3")
	if repo != "ghcr.io/foo/bar" || tag != "1.2.3" {
		t.Fatalf("splitImageRef=(%q,%q)", repo, tag)
	}
	repo, tag = splitImageRef("nginx")
	if repo != "nginx" || tag != "latest" {
		t.Fatalf("splitImageRef default=(%q,%q)", repo, tag)
	}
}

func TestSplitImageRefHandlesRegistryPort(t *testing.T) {
	// 最后一个冒号后含 "/" 时是端口而不是 tag
	repo, tag := splitImageRef("localhost:5000/team/app")
	if repo != "localhost:5000/team/app" || tag != "latest" {
		t.Fatalf("splitImageRef(no tag)=(%q,%q)", repo, tag)
	}
	repo, tag = splitImageRef("localhost:5000/team/app:2.0")
	if repo != "localhost:5000/team/app" || tag != "2.0" {
		t.Fatalf("splitImageRef(with tag)=(%q,%q)", repo, tag)
	}
}

func TestStartAndStopTreatNotModifiedAsSuccess(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/already/start", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotModified)
	})
	mux.HandleFunc("/containers/already/stop", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotModified)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())
	ctx := context.Background()

	if err := c.StartContainer(ctx, "already"); err != nil {
		t.Fatalf("StartContainer 304 should be success: %v", err)
	}
	if err := c.StopContainer(ctx, "already", 5); err != nil {
		t.Fatalf("StopContainer 304 should be success: %v", err)
	}
}

func TestCreateContainerRequiresIDInResponse(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/create", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"Id":"","Warnings":[]}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	id, err := c.CreateContainer(context.Background(), "nginx", []byte("{}"))
	if err == nil || !strings.Contains(err.Error(), "empty id") {
		t.Fatalf("CreateContainer id=%q err=%v, want empty id error", id, err)
	}
}

func TestAPIErrorBodyFallbacks(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/plain/stop", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, "  boom  \n")
	})
	mux.HandleFunc("/containers/blank/stop", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})
	mux.HandleFunc("/images/busy", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"message":"image is being used by stopped container"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())
	ctx := context.Background()

	// 非 JSON 错误体：保留原文（去首尾空白）
	err := c.StopContainer(ctx, "plain", 5)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error type=%T, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusInternalServerError || apiErr.Message != "boom" {
		t.Fatalf("api error=%+v", apiErr)
	}
	if IsNotFound(err) || IsConflict(err) {
		t.Fatal("500 should be neither not-found nor conflict")
	}

	// 空错误体：回退到状态码文案
	err = c.StopContainer(ctx, "blank", 5)
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadGateway || apiErr.Message != "Bad Gateway" {
		t.Fatalf("blank body error=%v", err)
	}

	// 409：镜像仍被引用时保留为可判别的冲突错误
	err = c.RemoveImage(ctx, "busy", false)
	if !IsConflict(err) {
		t.Fatalf("RemoveImage conflict err=%v", err)
	}
}

func TestWaitContainerHealthyReportsEarlyExit(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/dead/json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"Id":"dead","Name":"/dead","State":{"Status":"exited","Running":false,"ExitCode":137},`+
			`"Config":{},"HostConfig":{},"NetworkSettings":{"Networks":{}}}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	start := time.Now()
	err := c.WaitContainerHealthy(context.Background(), "dead")
	if err == nil || !strings.Contains(err.Error(), "exited before becoming healthy") {
		t.Fatalf("error=%v, want early exit error", err)
	}
	if !strings.Contains(err.Error(), "137") {
		t.Errorf("error=%v, want exit code in message", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("early exit took %v, want immediate failure", elapsed)
	}
}

func TestWaitContainerHealthyHonorsCallerDeadline(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/slow/json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"Id":"slow","Name":"/slow","State":{"Status":"running","Running":true,`+
			`"Health":{"Status":"starting"}},"Config":{},"HostConfig":{},"NetworkSettings":{"Networks":{}}}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	err := c.WaitContainerHealthy(ctx, "slow")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error=%v, want deadline exceeded", err)
	}
}
