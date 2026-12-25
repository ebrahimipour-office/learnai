package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"learninghub/internal/httpserver"
)

// FR-30, AC-20: a closed user's changed database is backed up without opening their tenant, a disabled user's
// too; an unchanged one is skipped.
func TestBackupClosedUsers(t *testing.T) {
	m, acc := serverManager(t)
	id := addUser(t, acc, "a@x.org")
	addUser(t, acc, "never@signed.in")
	tn, err := m.get(id, false)
	if err != nil {
		t.Fatal(err)
	}
	seedTopic(t, tn, "x")
	queueJob(t, tn)
	if err := acc.SetDisabled("a@x.org", true); err != nil {
		t.Fatal(err)
	}
	m.sweep(acc) // closes the tenant
	dir := filepath.Join(m.dir(id), ".app", "backup")
	if err := os.RemoveAll(dir); err != nil { // the one its own maintenance made at start
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(m.dir(id), "app.db"), past, past); err != nil {
		t.Fatal(err)
	}
	count := func() int { es, _ := os.ReadDir(dir); return len(es) }
	now := time.Now()
	for i, want := range []int{1, 1} { // the second night finds nothing new
		m.backupClosed(acc, now.AddDate(0, 0, i))
		if n := count(); n != want {
			t.Fatalf("night %d: %d backups, want %d", i+1, n, want)
		}
	}
	if err := os.Chtimes(filepath.Join(m.dir(id), "app.db"), now, now); err != nil {
		t.Fatal(err)
	}
	m.backupClosed(acc, now.AddDate(0, 0, 2))
	if n := count(); n != 2 {
		t.Errorf("after a change: %d backups, want 2", n)
	}
	if len(m.ts) != 0 {
		t.Error("the backup opened a tenant")
	}
	if es, _ := os.ReadDir(m.dir(2)); len(es) != 0 {
		t.Errorf("files made for a user who never signed in: %v", es)
	}
}

// AC-21: one user reaching their token budget does not hold back another.
func TestTokenBudgetPerUser(t *testing.T) {
	m, acc := serverManager(t)
	k := make([]byte, 32)
	if err := acc.SetMasterKey(k); err != nil {
		t.Fatal(err)
	}
	over := map[string]bool{}
	for email, budget := range map[string]string{"a@x.org": "10", "b@x.org": "1000"} {
		id := addUser(t, acc, email)
		if err := acc.SaveKey(id, "sk-ant-test"); err != nil {
			t.Fatal(err)
		}
		tn, err := m.get(id, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{
			`INSERT INTO meta (key, value) VALUES ('token_budget', '` + budget + `')`,
			`INSERT INTO jobs (kind, scope_key, status, usage, finished_at) VALUES ('lesson', 'x', 'succeeded', '{"input_tokens":50,"output_tokens":0}', strftime('%Y-%m-%dT%H:%M:%fZ','now'))`,
		} {
			if _, err := tn.db.Writer().Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		over[email] = tn.runner.OverBudget(context.Background())
	}
	if !over["a@x.org"] || over["b@x.org"] {
		t.Errorf("over budget: %v, want only a", over)
	}
}

// lessonSSE is the provider's streamed answer to a lesson job.
const lessonSSE = `event: message_start
data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"{\"lesson_markdown\":\"a lesson long enough\",\"keywords\":[{\"term\":\"a\",\"gloss\":\"b\"}],\"suggestions\":[]}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":2}}

event: message_stop
data: {"type":"message_stop"}

`

// AC-3 in full: after saving a key and running jobs that succeed and fail, neither it nor the master key is in
// any response, log, file, database or ZIP.
func TestKeyNeverLeaks(t *testing.T) {
	const key = "sk-ant-api03-SECRETPARTOFTHEKEY-wxyz"
	var calls atomic.Int64
	var fail atomic.Bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			t.Errorf("%s sent key %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		if strings.HasSuffix(r.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"data":[{"id":"claude-opus-5-5","type":"model","display_name":"x","created_at":"2026-01-01T00:00:00Z"}],"has_more":false}`)
			return
		}
		calls.Add(1)
		if fail.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, lessonSSE)
	}))
	defer api.Close()
	t.Setenv("ANTHROPIC_BASE_URL", api.URL)

	var log syncBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)

	m, acc := serverManager(t)
	m.cfg.Adapter.Kind = "anthropic"
	master := []byte("0123456789abcdefMASTERKEY-012345")
	if err := acc.SetMasterKey(master); err != nil {
		t.Fatal(err)
	}
	secrets := map[string]string{"API key": "SECRETPARTOFTHEKEY", "master key": string(master), "master key (base64)": base64.StdEncoding.EncodeToString(master)}
	scan := func(where string, b []byte) {
		t.Helper()
		for name, s := range secrets {
			if bytes.Contains(b, []byte(s)) {
				t.Errorf("%s holds the %s", where, name)
			}
		}
	}

	h := httpserver.Wrap("", m.sm, m).Handler
	id := addUser(t, acc, "a@x.org")
	inv, _ := acc.ResetPassword("a@x.org")
	if err := acc.RedeemInvite(inv, "correct-horse"); err != nil {
		t.Fatal(err)
	}
	cookie, sess, err := acc.Login("a@x.org", "correct-horse", "1.2.3.4")
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Host = "hub.example.org"
		if method == "POST" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", "https://hub.example.org")
			r.Header.Set("X-CSRF-Token", sess.CSRF)
		}
		if strings.HasSuffix(path, "/card") { // a fragment: htmx only
			r.Header.Set("HX-Request", "true")
		}
		r.AddCookie(&http.Cookie{Name: "hub_session", Value: cookie})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var hdr bytes.Buffer
		_ = w.Header().Write(&hdr)
		scan(method+" "+path, append(hdr.Bytes(), w.Body.Bytes()...))
		return w
	}
	if w := do("POST", "/settings/ai", url.Values{"key": {key}}); w.Code != http.StatusSeeOther {
		t.Fatalf("saving the key: %d %s", w.Code, w.Body)
	}
	do("POST", "/settings/privacy", url.Values{"ack": {"1"}})
	tn, err := m.get(id, false)
	if err != nil {
		t.Fatal(err)
	}
	seedTopic(t, tn, "x")
	status := func(job int) (s string) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			_ = tn.db.Reader().QueryRow(`SELECT status FROM jobs WHERE id = ?`, job).Scan(&s)
			if s != "queued" && s != "running" && s != "" {
				return s
			}
		}
		t.Fatalf("job %d is still %q: %s", job, s, log.String())
		return
	}
	do("POST", "/topics/1/jobs/lesson", url.Values{})
	if s := status(1); s != "succeeded" {
		t.Fatalf("lesson: %s\n%s", s, log.String())
	}
	fail.Store(true)
	do("POST", "/topics/1/jobs/lesson", url.Values{"confirm_regenerate": {"1"}})
	if s := status(2); s != "failed" {
		t.Fatalf("rejected key: %s", s)
	}
	if calls.Load() < 2 {
		t.Fatalf("%d calls reached the fake API", calls.Load())
	}

	do("POST", "/settings/doctor", url.Values{})
	for _, p := range []string{"/topics", "/topics/1", "/jobs", "/jobs/1", "/jobs/2", "/jobs/2/card", "/settings", "/settings/ai", "/account"} {
		if w := do("GET", p, nil); w.Code != http.StatusOK {
			t.Errorf("GET %s: %d", p, w.Code)
		}
	}
	do("POST", "/settings/backup", url.Values{})
	w := do("POST", "/settings/archive", url.Values{})
	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatalf("archive: %d %v", w.Code, err)
	}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		scan("ZIP "+f.Name, b)
	}
	if err := acc.Backup(filepath.Join(m.cfg.BaseDir, ".app", "backup"), 7, time.Now()); err != nil {
		t.Fatal(err)
	}
	files, jobLogs := 0, 0
	_ = filepath.WalkDir(m.cfg.BaseDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Error(err)
		}
		files++
		if strings.Contains(filepath.ToSlash(p), "/logs/jobs/") {
			jobLogs++
		}
		scan(p, b)
		return nil
	})
	if files == 0 || jobLogs == 0 {
		t.Errorf("scanned %d files, %d job logs", files, jobLogs)
	}
	scan("the log", []byte(log.String()))
}

// syncBuffer is a log target several goroutines write to.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }
