package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"learninghub/internal/ai"
	"learninghub/internal/ai/anthropicapi"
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

// CR-144: a 401 for the old key that arrives after a new key was saved leaves the new key valid.
func TestLateRejectionKeepsNewKey(t *testing.T) {
	m, acc := serverManager(t)
	id := addUser(t, acc, "a@x.org")
	if err := acc.SetMasterKey(make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	if err := acc.SaveKey(id, "sk-ant-old"); err != nil {
		t.Fatal(err)
	}
	arrived, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer sk-ant-old" {
			w.Write([]byte(`{"data":[],"has_more":false}`))
			return
		}
		close(arrived)
		<-release
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"no"}}`))
	}))
	defer srv.Close()
	t.Setenv("ANTHROPIC_BASE_URL", srv.URL)
	tn, err := m.get(id, false)
	if err != nil {
		t.Fatal(err)
	}
	ad := anthropicapi.New(anthropicapi.Config{})
	kr := newKeyring(m.sm, id, ad, tn.runner)
	var mails []string
	kr.mail = func(_ int64, _, kind, _ string) { mails = append(mails, kind) }

	done := make(chan error, 1)
	go func() {
		_, err := ai.LiveCheck(context.Background(), ad, tn.root)
		done <- err
	}()
	<-arrived
	saveErr := kr.Save(t.Context(), "sk-ant-new")
	close(release)
	if err := <-done; ai.Code(err) != "auth_required" {
		t.Errorf("the old key's run: %v", err)
	}
	if saveErr != nil {
		t.Fatal(saveErr)
	}
	if info, ok := kr.Info(); !ok || info.Invalid {
		t.Errorf("new key: saved %v, invalid %v", ok, info.Invalid)
	}
	if len(mails) != 1 || mails[0] != "key_replaced" {
		t.Errorf("emails: %q, want only key_replaced", mails)
	}
}
