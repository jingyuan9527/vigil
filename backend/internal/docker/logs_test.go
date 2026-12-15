package docker

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestContainerLogsTailDemuxesFrames(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/abc/logs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("stdout") != "1" || r.URL.Query().Get("stderr") != "1" {
			t.Errorf("query=%q, want stdout+stderr", r.URL.RawQuery)
		}
		frame := func(stream byte, s string) []byte {
			header := []byte{stream, 0, 0, 0, 0, 0, 0, byte(len(s))}
			return append(header, []byte(s)...)
		}
		_, _ = w.Write(frame(1, "starting up\n"))
		_, _ = w.Write(frame(2, "panic: boom\n"))
	})
	mux.HandleFunc("/containers/tty/logs", func(w http.ResponseWriter, r *http.Request) {
		// TTY 容器是裸流，没有 8 字节帧头。
		_, _ = io.WriteString(w, "plain line\n")
	})
	mux.HandleFunc("/containers/gone/logs", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"message":"No such container"}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	got := c.ContainerLogsTail(context.Background(), "abc", 2048)
	for _, want := range []string{"starting up", "panic: boom"} {
		if !strings.Contains(got, want) {
			t.Fatalf("logs=%q, want %q", got, want)
		}
	}
	if strings.ContainsRune(got, 0) {
		t.Fatalf("logs still contain the multiplexing header: %q", got)
	}

	if got := c.ContainerLogsTail(context.Background(), "tty", 2048); got != "plain line" {
		t.Fatalf("tty logs=%q, want the raw stream", got)
	}
	if got := c.ContainerLogsTail(context.Background(), "gone", 2048); got != "" {
		t.Fatalf("missing container logs=%q, want empty (logs must never fail the rollback)", got)
	}
	if got := c.ContainerLogsTail(context.Background(), "", 2048); got != "" {
		t.Fatalf("empty id logs=%q, want empty", got)
	}
}

func TestContainerLogsTailKeepsTail(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/containers/long/logs", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", 200)+"LAST")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	got := c.ContainerLogsTail(context.Background(), "long", 32)
	if !strings.HasSuffix(got, "LAST") {
		t.Fatalf("logs=%q, want the tail to be kept", got)
	}
	if len(got) > 40 {
		t.Fatalf("logs length=%d, want it capped near 32 bytes", len(got))
	}
}
