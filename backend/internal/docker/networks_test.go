package docker

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDisconnectNetworkIsIdempotent(t *testing.T) {
	var gotBody string
	mux := http.NewServeMux()
	mux.HandleFunc("/networks/danmu_default/disconnect", func(w http.ResponseWriter, r *http.Request) {
		b, _ := readBody(r)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/networks/already-gone/disconnect", func(w http.ResponseWriter, r *http.Request) {
		// 容器本来就没连在该网络：按幂等成功处理，回滚才能无条件重放。
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"container is not connected to network"}`))
	})
	mux.HandleFunc("/networks/broken/disconnect", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"network broken not found"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	if err := c.DisconnectNetwork(context.Background(), "danmu_default", "abc", true); err != nil {
		t.Fatalf("DisconnectNetwork: %v", err)
	}
	var payload struct {
		Container string `json:"Container"`
		Force     bool   `json:"Force"`
	}
	if err := json.Unmarshal([]byte(gotBody), &payload); err != nil {
		t.Fatalf("decode body %q: %v", gotBody, err)
	}
	if payload.Container != "abc" || !payload.Force {
		t.Fatalf("payload=%+v, want container=abc force=true", payload)
	}
	if err := c.DisconnectNetwork(context.Background(), "already-gone", "abc", true); err != nil {
		t.Fatalf("403 must be treated as already disconnected: %v", err)
	}
	if err := c.DisconnectNetwork(context.Background(), "broken", "abc", true); err == nil {
		t.Fatal("404 must be reported as an error")
	}
}

func TestConnectNetworkSendsStaticIP(t *testing.T) {
	var body atomic.Value
	mux := http.NewServeMux()
	mux.HandleFunc("/networks/danmu_default/connect", func(w http.ResponseWriter, r *http.Request) {
		b, _ := readBody(r)
		body.Store(string(b))
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/networks/dup/connect", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"endpoint with name abc already exists"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClientForTest(srv.URL, srv.Client())

	ep := EndpointSettings{
		IPAMConfig: &EndpointIPAMConfig{IPv4Address: "192.168.160.2"},
		Aliases:    []string{"danmu-api"},
		MacAddress: "02:42:c0:a8:a0:02",
	}
	if err := c.ConnectNetwork(context.Background(), "danmu_default", "abc", ep); err != nil {
		t.Fatalf("ConnectNetwork: %v", err)
	}
	got, _ := body.Load().(string)
	for _, want := range []string{`"Container":"abc"`, `"IPv4Address":"192.168.160.2"`, `"danmu-api"`, `"02:42:c0:a8:a0:02"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("connect body=%q, want substring %q", got, want)
		}
	}
	if err := c.ConnectNetwork(context.Background(), "dup", "abc", ep); err != nil {
		t.Fatalf("403 on connect must be treated as already attached: %v", err)
	}
	// 不带任何端点配置时也必须能接回网络（动态 IP 兜底）。
	if err := c.ConnectNetwork(context.Background(), "danmu_default", "abc", EndpointSettings{}); err != nil {
		t.Fatalf("connect without endpoint config: %v", err)
	}
	got, _ = body.Load().(string)
	if strings.Contains(got, "EndpointConfig") {
		t.Fatalf("empty endpoint settings must not send EndpointConfig: %q", got)
	}
}

func readBody(r *http.Request) ([]byte, error) {
	defer r.Body.Close()
	return io.ReadAll(r.Body)
}
