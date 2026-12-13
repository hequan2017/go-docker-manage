package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type capturedRequest struct {
	method      string
	path        string
	auth        string
	contentType string
	body        heartbeatPayload
}

func TestSendOnce(t *testing.T) {
	var mu sync.Mutex
	var captured capturedRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		captured.method = r.Method
		captured.path = r.URL.EscapedPath()
		captured.auth = r.Header.Get("Authorization")
		captured.contentType = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&captured.body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":null}`))
	}))
	defer server.Close()

	reporter := New(Config{
		BaseURL:        server.URL + "/",
		NodeID:         "node 1",
		Token:          "secret-token",
		ActiveSessions: func() int { return 2 },
		Capacity:       func() int { return 8 },
		Status:         func() string { return "degraded" },
	})
	if !reporter.Enabled() {
		t.Fatal("Reporter 应启用")
	}
	if err := reporter.sendOnce(context.Background()); err != nil {
		t.Fatalf("sendOnce 失败: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if captured.method != http.MethodPost {
		t.Fatalf("方法错误: %s", captured.method)
	}
	if captured.path != "/api/admin/nodes/node%201/heartbeat" {
		t.Fatalf("路径错误: %s", captured.path)
	}
	if captured.auth != "Bearer secret-token" {
		t.Fatalf("Authorization 错误: %q", captured.auth)
	}
	if captured.contentType != "application/json" {
		t.Fatalf("Content-Type 错误: %q", captured.contentType)
	}
	if captured.body.ActiveSessions != 2 || captured.body.Capacity != 8 || captured.body.Status != "degraded" {
		t.Fatalf("心跳内容错误: %#v", captured.body)
	}
}

func TestDisabledReporter(t *testing.T) {
	reporter := New(Config{NodeID: "node-1"})
	if reporter.Enabled() {
		t.Fatal("未配置 ControlURL 时不应启用")
	}
	if err := reporter.sendOnce(context.Background()); err != nil {
		t.Fatalf("关闭状态 sendOnce 应返回 nil: %v", err)
	}
	done := make(chan struct{})
	go func() {
		reporter.Run(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("关闭状态 Run 应立即返回")
	}
}

func TestSendFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("control offline"))
	}))
	defer server.Close()
	reporter := New(Config{BaseURL: server.URL, NodeID: "node-1"})
	err := reporter.sendOnce(context.Background())
	if err == nil || !contains(err.Error(), "HTTP 502") || !contains(err.Error(), "control offline") {
		t.Fatalf("错误信息不清晰: %v", err)
	}
}

func TestRunPeriodic(t *testing.T) {
	requests := make(chan struct{}, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- struct{}{}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	reporter := New(Config{
		BaseURL:        server.URL,
		NodeID:         "node-1",
		Interval:       10 * time.Millisecond,
		ActiveSessions: func() int { return 1 },
		Capacity:       func() int { return 4 },
		Status:         func() string { return "online" },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go reporter.Run(ctx)
	for i := 0; i < 2; i++ {
		select {
		case <-requests:
		case <-time.After(2 * time.Second):
			t.Fatalf("第 %d 次心跳未到达", i+1)
		}
	}
	cancel()
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
