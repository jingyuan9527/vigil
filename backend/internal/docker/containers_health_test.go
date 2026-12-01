package docker

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 本文件补充 containers_test.go 未覆盖的分支：
//   - WaitContainerHealthy 的 unhealthy 立即失败、已 healthy 时不做 2 秒沉降等待；
//   - PullImage 只有顶层 error（无 errorDetail）时的回退、非 200 状态、坏 JSON 流。

func TestWaitContainerHealthyFailsImmediatelyWhenUnhealthy(t *testing.T) {
	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/u1/json", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"Id":"u1","Name":"/u1","State":{"Status":"running","Running":true,`+
			`"Health":{"Status":"unhealthy","FailingStreak":3}},"Config":{},"HostConfig":{},`+
			`"NetworkSettings":{"Networks":{}}}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	start := time.Now()
	err := c.WaitContainerHealthy(context.Background(), "u1")
	elapsed := time.Since(start)

	if err == nil || !strings.Contains(err.Error(), "unhealthy") {
		t.Fatalf("error=%v, want unhealthy error", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("inspections=%d, want 1 (unhealthy must not keep polling)", got)
	}
	if elapsed > time.Second {
		t.Errorf("unhealthy took %v, want immediate failure", elapsed)
	}
}

func TestWaitContainerHealthyReturnsWithoutSettlingWhenAlreadyHealthy(t *testing.T) {
	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/h-ready/json", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"Id":"h-ready","Name":"/h-ready","State":{"Status":"running","Running":true,`+
			`"Health":{"Status":"healthy"}},"Config":{},"HostConfig":{},"NetworkSettings":{"Networks":{}}}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	start := time.Now()
	if err := c.WaitContainerHealthy(context.Background(), "h-ready"); err != nil {
		t.Fatalf("WaitContainerHealthy: %v", err)
	}
	elapsed := time.Since(start)

	if got := calls.Load(); got != 1 {
		t.Errorf("inspections=%d, want 1", got)
	}
	// 已 healthy 时不能走「无 healthcheck 的 2 秒沉降窗口」
	if elapsed >= 2*time.Second {
		t.Errorf("healthy container waited %v, want no settling delay", elapsed)
	}
}

func TestWaitContainerHealthyReportsTransientInspectError(t *testing.T) {
	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/gone/json", func(w http.ResponseWriter, r *http.Request) {
		// 首次 healthy，之后容器被移除：轮询必须把 inspect 错误上报，而不是死等到超时
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"Id":"gone","Name":"/gone","State":{"Status":"running","Running":true,`+
				`"Health":{"Status":"starting"}},"Config":{},"HostConfig":{},"NetworkSettings":{"Networks":{}}}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"message":"No such container: gone"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := c.WaitContainerHealthy(ctx, "gone")
	if !IsNotFound(err) {
		t.Fatalf("error=%v, want docker 404 surfaced", err)
	}
}

func TestPullImageReturnsTopLevelStreamError(t *testing.T) {
	// Docker 部分错误只在顶层 error 字段给出（没有 errorDetail）
	mux := http.NewServeMux()
	mux.HandleFunc("/images/create", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"error":"manifest unknown"}`+"\n")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	err := c.PullImage(context.Background(), "ghcr.io/foo/bar:9.9.9")
	if err == nil || !strings.Contains(err.Error(), "manifest unknown") {
		t.Fatalf("PullImage error=%v, want manifest unknown", err)
	}
	if !strings.Contains(err.Error(), "ghcr.io/foo/bar:9.9.9") {
		t.Errorf("error=%v, want image reference in message", err)
	}
}

func TestPullImageNonOKStatusIsAPIError(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/images/create", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"message":"pull access denied"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	err := c.PullImage(context.Background(), "private/app:latest")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("error=%v, want 404 APIError", err)
	}
	if !IsNotFound(err) {
		t.Error("PullImage 404 should be detectable via IsNotFound")
	}
}

func TestPullImageMalformedStreamIsReported(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/images/create", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "this is not a json frame")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	err := c.PullImage(context.Background(), "nginx:latest")
	if err == nil || !strings.Contains(err.Error(), "decode pull stream") {
		t.Fatalf("PullImage error=%v, want decode pull stream", err)
	}
}

// 并发拉取/停止不应互相干扰（同一 client 复用连接池）。
func TestContainerWritesAreSafeUnderConcurrency(t *testing.T) {
	var stopped atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/busy/stop", func(w http.ResponseWriter, r *http.Request) {
		stopped.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.StopContainer(context.Background(), "busy", 5); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent StopContainer: %v", err)
	}
	if got := stopped.Load(); got != workers {
		t.Errorf("stop calls=%d, want %d", got, workers)
	}
}
