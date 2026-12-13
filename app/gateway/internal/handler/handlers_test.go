package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequireAdmin(t *testing.T) {
	called := false
	next := func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}
	h := requireAdmin(next)

	req := httptest.NewRequest(http.MethodGet, "/api/admin/users", nil)
	rec := httptest.NewRecorder()
	h(rec, req.WithContext(context.WithValue(req.Context(), "role", "user")))
	if body := rec.Body.String(); !strings.Contains(body, "40301") || !strings.Contains(body, "需要管理员权限") {
		t.Fatalf("body = %q, want forbidden error", body)
	}
	if called {
		t.Fatal("next handler should not run for normal user")
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/admin/users", nil)
	rec2 := httptest.NewRecorder()
	h(rec2, req2.WithContext(context.WithValue(req2.Context(), "role", "admin")))
	if rec2.Code != http.StatusOK || !called {
		t.Fatalf("admin status = %d called=%v", rec2.Code, called)
	}
}
