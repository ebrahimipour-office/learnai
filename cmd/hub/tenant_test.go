package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"learninghub/internal/accounts"
	"learninghub/internal/config"
	"learninghub/internal/httpserver"
)

// AC-1 (T23.3): two users share nothing, and deleting an account removes its folder.
func TestTenantsAreIsolated(t *testing.T) {
	const origin = "https://hub.example.org"
	cfg := config.DefaultConfig(t.TempDir())
	cfg.Mode, cfg.Server.PublicOrigin = "server", origin
	acc, err := accounts.Open(filepath.Join(cfg.BaseDir, "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	sm, _ := httpserver.NewSecurityManager("127.0.0.1:8787")
	sm.Accounts, sm.PublicOrigin = acc, origin
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := newManager(ctx, cfg, sm)
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()
	h := httpserver.Wrap("", sm, m).Handler

	login := func(email string) (cookie, csrf string) {
		inv, _ := acc.AddUser(email, 0)
		if err := acc.RedeemInvite(inv, "correct-horse"); err != nil {
			t.Fatal(err)
		}
		tok, sess, err := acc.Login(email, "correct-horse", "1.2.3.4")
		if err != nil {
			t.Fatal(err)
		}
		return tok, sess.CSRF
	}
	do := func(method, path, cookie string, form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Host = "hub.example.org"
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", origin)
		}
		r.AddCookie(&http.Cookie{Name: "hub_session", Value: cookie})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	ca, csrfA := login("a@x.org")
	cb, _ := login("b@x.org")

	w := do("POST", "/roadmaps/drafts/sample", ca, url.Values{"csrf_token": {csrfA}})
	draft := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(draft, "/roadmaps/drafts/") {
		t.Fatalf("sample draft: %d %s", w.Code, w.Body)
	}
	if a := do("GET", "/roadmaps/new", ca, nil).Body.String(); !strings.Contains(a, draft) {
		t.Fatalf("user A does not see their own draft: %.600s", a)
	}
	if b := do("GET", "/roadmaps/new", cb, nil).Body.String(); strings.Contains(b, draft) {
		t.Fatal("user B sees user A's draft")
	}
	if w := do("GET", draft, cb, nil); w.Code != http.StatusNotFound {
		t.Fatalf("B opening A's draft id: %d, want 404", w.Code)
	}

	// Deleting account A: the sweep closes the tenant, then removes the folder; B stays.
	idA, _ := acc.Delete("a@x.org")
	us, _ := acc.List()
	live := map[int64]bool{}
	for _, u := range us {
		live[u.ID] = true
	}
	m.dropDeleted(live)
	if _, err := os.Stat(m.dir(idA)); !os.IsNotExist(err) {
		t.Fatalf("folder of deleted user still there: %v", err)
	}
	if len(us) != 1 {
		t.Fatalf("users left: %d", len(us))
	}
	if _, err := os.Stat(m.dir(us[0].ID)); err != nil {
		t.Fatalf("B's folder gone: %v", err)
	}
}

// CR-95: while a deleted user's folder is on disk, a new user never gets that id.
func TestHighestUserDir(t *testing.T) {
	base := t.TempDir()
	if got := highestUserDir(base); got != 0 {
		t.Fatalf("no users folder: %d", got)
	}
	for _, d := range []string{"3", "12", "notes"} {
		os.MkdirAll(filepath.Join(base, "users", d), 0o700)
	}
	if got := highestUserDir(base); got != 12 {
		t.Fatalf("highest: %d, want 12", got)
	}
}

// CR-99: the idle sweep never closes a tenant while a request is using it.
func TestSweepSkipsTenantInUse(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	cfg.Mode, cfg.Server.PublicOrigin = "server", "https://hub.example.org"
	acc, err := accounts.Open(filepath.Join(cfg.BaseDir, "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	sm, _ := httpserver.NewSecurityManager("127.0.0.1:8787")
	sm.Accounts = acc
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := newManager(ctx, cfg, sm)
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()
	m.idle = 0
	acc.AddUser("a@x.org", 0)
	us, _ := acc.List()
	id := us[0].ID

	tn, err := m.get(id, true) // a request in flight
	if err != nil {
		t.Fatal(err)
	}
	m.sweep(acc)
	if m.ts[id] != tn {
		t.Fatal("sweep closed a tenant in use")
	}
	if err := tn.db.Reader().Ping(); err != nil {
		t.Fatalf("database closed under a request: %v", err)
	}
	tn.inflight.Add(-1)
	m.sweep(acc)
	if m.ts[id] != nil {
		t.Fatal("idle tenant not closed once the request ended")
	}
}

// CR-102: master-key rotation refuses to run while something listens on the configured address.
func TestServerRunning(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if !serverRunning(addr) {
		t.Error("listener not detected")
	}
	l.Close()
	if serverRunning(addr) {
		t.Error("closed port reported as running")
	}
}
