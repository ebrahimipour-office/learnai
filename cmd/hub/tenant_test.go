package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"learninghub/internal/accounts"
	"learninghub/internal/config"
	"learninghub/internal/httpserver"
	"learninghub/internal/store"
	"learninghub/skills"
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
	m.sweep(acc)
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
	m.idle = -1 // not 0: two readings of the Windows clock can be equal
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

// serverManager is a manager over an empty base dir with accounts.db.
func serverManager(t *testing.T) (*manager, *accounts.Store) {
	t.Helper()
	cfg := config.DefaultConfig(t.TempDir())
	cfg.Mode, cfg.Server.PublicOrigin = "server", "https://hub.example.org"
	acc, err := accounts.Open(filepath.Join(cfg.BaseDir, "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { acc.Close() })
	sm, _ := httpserver.NewSecurityManager("127.0.0.1:8787")
	sm.Accounts, sm.PublicOrigin = acc, cfg.Server.PublicOrigin
	ctx, cancel := context.WithCancel(context.Background())
	m, err := newManager(ctx, cfg, sm)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); m.close() })
	return m, acc
}

func addUser(t *testing.T, acc *accounts.Store, email string) int64 {
	t.Helper()
	if _, err := acc.AddUser(email, 0); err != nil {
		t.Fatal(err)
	}
	us, _ := acc.List()
	for _, u := range us {
		if u.Email == email {
			return u.ID
		}
	}
	t.Fatalf("%s not added", email)
	return 0
}

func seedTopic(t *testing.T, tn *tenant, title string) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'go', 'Go', '{}')`,
		`INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES (1, 1, 'a', '` + title + `', 'x', 1, 'x', '01-x')`,
	} {
		if _, err := tn.db.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

// CR-103: the 413 page is built from the sender's own data, whoever's tenant was opened last.
func TestTooLargePageIsTheSenders(t *testing.T) {
	m, acc := serverManager(t)
	h := httpserver.Wrap("", m.sm, m).Handler
	a, b := addUser(t, acc, "a@x.org"), addUser(t, acc, "b@x.org")
	inv, _ := acc.ResetPassword("a@x.org")
	if err := acc.RedeemInvite(inv, "correct-horse"); err != nil {
		t.Fatal(err)
	}
	cookie, _, err := acc.Login("a@x.org", "correct-horse", "1.2.3.4")
	if err != nil {
		t.Fatal(err)
	}
	ta, err := m.get(a, false)
	if err != nil {
		t.Fatal(err)
	}
	tb, err := m.get(b, false) // opened last
	if err != nil {
		t.Fatal(err)
	}
	seedTopic(t, tb, "secret of B")
	post := func(htmx bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/topics/1/notes", strings.NewReader("note="+strings.Repeat("x", 2<<20)))
		r.Host = "hub.example.org"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "https://hub.example.org")
		if htmx {
			r.Header.Set("HX-Request", "true")
		}
		r.AddCookie(&http.Cookie{Name: "hub_session", Value: cookie})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, htmx := range []bool{false, true} {
		if w := post(htmx); strings.Contains(w.Body.String(), "secret of B") {
			t.Errorf("htmx=%v: A sees B's topic", htmx)
		}
	}
	seedTopic(t, ta, "topic of A")
	if w := post(false); w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), "topic of A") {
		t.Errorf("A's own topic: %d, want 413 with the topic page", w.Code)
	}
	if n := ta.inflight.Load(); n != 0 {
		t.Errorf("inflight = %d after the requests", n)
	}
}

// CR-104: only a recorded deletion removes a folder; a missing account row (older or empty accounts.db) does not.
func TestStartKeepsFoldersWithoutAccount(t *testing.T) {
	m, acc := serverManager(t)
	keep := filepath.Join(m.dir(7), "topics", "mine.md")
	if err := os.MkdirAll(filepath.Dir(keep), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	gone := addUser(t, acc, "gone@x.org")
	if err := os.MkdirAll(m.dir(gone), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := acc.Delete("gone@x.org"); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	m.start(acc)
	slog.SetDefault(old)
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("file of a user without an account row: %v", err)
	}
	if !strings.Contains(log.String(), "User folder without an account is kept") || !strings.Contains(log.String(), "user=7") {
		t.Errorf("no warning: %s", log.String())
	}
	if _, err := os.Stat(m.dir(gone)); !os.IsNotExist(err) {
		t.Errorf("folder of the deleted user: %v", err)
	}
}

func queueJob(t *testing.T, tn *tenant) {
	t.Helper()
	due := time.Now().Add(2 * time.Minute).UTC().Format("2006-01-02T15:04:05.000Z")
	if _, err := tn.db.Writer().Exec(`INSERT INTO jobs (kind, scope_key, status, not_before) VALUES ('lesson', 'topic:1', 'queued', ?)`, due); err != nil {
		t.Fatal(err)
	}
}

// CR-109: a retry that is not due yet keeps the tenant open.
func TestSweepKeepsTenantWithWaitingRetry(t *testing.T) {
	m, acc := serverManager(t)
	m.idle = -1 // not 0: two readings of the Windows clock can be equal
	id := addUser(t, acc, "a@x.org")
	tn, err := m.get(id, false)
	if err != nil {
		t.Fatal(err)
	}
	queueJob(t, tn)
	m.sweep(acc)
	if m.ts[id] == nil {
		t.Fatal("tenant closed with a waiting retry")
	}
	if _, err := tn.db.Writer().Exec(`UPDATE jobs SET status = 'canceled'`); err != nil {
		t.Fatal(err)
	}
	m.sweep(acc)
	if m.ts[id] != nil {
		t.Error("idle tenant not closed after the job ended")
	}
}

// CR-112: disabling a user closes their tenant and leaves the queue for later.
func TestSweepClosesDisabledUser(t *testing.T) {
	m, acc := serverManager(t)
	id := addUser(t, acc, "a@x.org")
	tn, err := m.get(id, false)
	if err != nil {
		t.Fatal(err)
	}
	queueJob(t, tn)
	if err := acc.SetDisabled("a@x.org", true); err != nil {
		t.Fatal(err)
	}
	m.sweep(acc)
	if m.ts[id] != nil {
		t.Fatal("tenant of a disabled user still open")
	}
	if err := acc.SetDisabled("a@x.org", false); err != nil {
		t.Fatal(err)
	}
	if tn, err = m.get(id, false); err != nil {
		t.Fatal(err)
	}
	var st string
	if err := tn.db.Writer().QueryRow(`SELECT status FROM jobs`).Scan(&st); err != nil || st != "queued" {
		t.Errorf("job after enabling: %q %v", st, err)
	}
}

// CR-137: a start opens only the users with unfinished jobs, and brings every database to this schema.
func TestStartOpensOnlyUsersWithJobs(t *testing.T) {
	m, acc := serverManager(t)
	idle, queued, crashed, disabled := addUser(t, acc, "idle@x.org"), addUser(t, acc, "queued@x.org"), addUser(t, acc, "crashed@x.org"), addUser(t, acc, "disabled@x.org")
	addUser(t, acc, "never@signed.in")
	due := time.Now().Add(time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	for id, status := range map[int64]string{idle: "succeeded", queued: "queued", crashed: "running", disabled: "queued"} {
		db := openClosed(t, m.dir(id))
		mustExec(t, db.Writer(), `INSERT INTO jobs (kind, scope_key, status, not_before) VALUES ('lesson', 'topic:1', '`+status+`', '`+due+`')`)
		if id == idle {
			previousSchema(t, db)
		}
		db.Close()
	}
	if err := acc.SetDisabled("disabled@x.org", true); err != nil {
		t.Fatal(err)
	}
	m.start(acc)
	m.mu.Lock()
	open := slices.Sorted(maps.Keys(m.ts))
	m.mu.Unlock()
	if want := []int64{queued, crashed}; !slices.Equal(open, want) {
		t.Errorf("open after the start: %v, want %v", open, want)
	}
	if v, err := store.FileVersion(filepath.Join(m.dir(idle), "app.db")); err != nil || v != store.SchemaVersion() {
		t.Errorf("idle user's schema: v%d %v", v, err)
	}
}

// previousSchema undoes the newest migration (0031), as if an older hub had made db. Change it with each migration.
func previousSchema(t *testing.T, db *store.DB) {
	t.Helper()
	mustExec(t, db.Writer(), `DROP TABLE lesson_blocks`, fmt.Sprintf(`PRAGMA user_version = %d`, store.SchemaVersion()-1))
}

// T27.4: a server user has no upgrade button, so opening their folder upgrades old skills and keeps a copy; a
// local install still waits for the button.
func TestTenantUpgradesSkills(t *testing.T) {
	old := []byte("---\nname: lesson-generator\nversion: 1.4.0\n---\nold rules\n")
	want, err := skills.FS.ReadFile("lesson-generator/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"server", "local"} {
		cfg := config.DefaultConfig(t.TempDir())
		cfg.Mode = mode
		dir := filepath.Join(cfg.BaseDir, ".agent", "lesson-generator")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), old, 0o644); err != nil {
			t.Fatal(err)
		}
		sm, _ := httpserver.NewSecurityManager("127.0.0.1:8787")
		for range 2 { // opening again changes nothing
			tn, err := openTenant(context.Background(), cfg, sm, false, 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			tn.close()
		}
		got, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
		if err != nil {
			t.Fatal(err)
		}
		baks, _ := filepath.Glob(filepath.Join(dir, "*.bak.md"))
		if mode == "local" {
			if !bytes.Equal(got, old) || len(baks) != 0 {
				t.Errorf("local: the skill changed without the button; backups %v", baks)
			}
			continue
		}
		if !bytes.Equal(got, want) {
			t.Errorf("server: skill not upgraded: %.80s", got)
		}
		if len(baks) != 1 {
			t.Fatalf("server: backups %v, want one", baks)
		}
		if b, _ := os.ReadFile(baks[0]); !bytes.Equal(b, old) {
			t.Errorf("server: backup = %q", b)
		}
	}
}
