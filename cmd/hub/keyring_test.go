package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// CR-96: the probe of a new key sends that key, never the host's ANTHROPIC_API_KEY, and spaces are no key.
func TestKeyringSaveProbesOnlyTheGivenKey(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.Header.Get("X-Api-Key")+r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"no"}}`))
	}))
	defer srv.Close()
	t.Setenv("ANTHROPIC_API_KEY", "host-key")
	t.Setenv("ANTHROPIC_BASE_URL", srv.URL)
	k := &keyring{}
	if err := k.Save(context.Background(), "   "); err == nil || len(sent) != 0 {
		t.Fatalf("spaces: err=%v, requests=%v", err, sent)
	}
	if err := k.Save(context.Background(), " user-key "); err == nil {
		t.Fatal("a rejected key was accepted")
	}
	if len(sent) == 0 || !strings.Contains(sent[0], "user-key") || strings.Contains(sent[0], "host-key") {
		t.Fatalf("probe sent %q, want user-key", sent)
	}
}
