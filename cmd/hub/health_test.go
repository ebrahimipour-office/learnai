package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"learninghub/internal/accounts"
)

func TestHealthz(t *testing.T) {
	st, err := accounts.Open(filepath.Join(t.TempDir(), "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	h := withHealth(st, t.TempDir(), next)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"db":"ok"`) || !strings.Contains(rec.Body.String(), `"disk":"ok"`) {
		t.Fatalf("healthy: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/topics", nil))
	if rec.Code != http.StatusTeapot {
		t.Fatal("other paths must reach next")
	}
	st.Close()
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), `"db":"fail"`) {
		t.Fatalf("closed db: %d %s", rec.Code, rec.Body)
	}
}
