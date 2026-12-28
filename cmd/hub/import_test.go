package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"learninghub/internal/accounts"
	"learninghub/internal/config"
	"learninghub/internal/fsx"
	"learninghub/internal/httpserver"
	"learninghub/internal/services/archive"
	"learninghub/internal/store"
	"learninghub/skills"
)

func buildLocalBackupZIP(t *testing.T, tweak func(*store.DB, string)) []byte {
	t.Helper()
	src := t.TempDir()
	db, err := store.Open(filepath.Join(src, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	if tweak != nil {
		tweak(db, src)
	}
	root, err := fsx.OpenRoot(src)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err = archive.Write(context.Background(), &buf, db, root, time.Now())
	root.Close()
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func multipartUpload(t *testing.T, csrf string, data []byte) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("csrf_token", csrf); err != nil {
		t.Fatal(err)
	}
	fw, err := mw.CreateFormFile("file", "backup.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &body, mw.FormDataContentType()
}

func formCSRF(t *testing.T, html string) string {
	t.Helper()
	m := regexp.MustCompile(`name="csrf_token" value="([0-9a-f]+)"`).FindStringSubmatch(html)
	if len(m) < 2 {
		t.Fatalf("no csrf_token in page")
	}
	return m[1]
}

// T24.7 (AC-18, AC-19): export a rich local backup, import it into an empty server account,
// verify data matches, no job starts, local settings dropped, skills replaced, and bad ZIPs refused.
func TestImportLocalBackup(t *testing.T) {
	base := t.TempDir()
	acc, err := accounts.Open(filepath.Join(base, "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	tok, err := acc.AddUser("alice@example.com", 0)
	if err != nil {
		t.Fatal(err)
	}
	us, err := acc.List()
	if err != nil || len(us) != 1 {
		t.Fatalf("list: %v %v", us, err)
	}
	id := us[0].ID
	if err := acc.RedeemInvite(tok, "long-passphrase-123"); err != nil {
		t.Fatal(err)
	}
	sessTok, _, err := acc.Login("alice@example.com", "long-passphrase-123", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig(base)
	cfg.Mode = "server"
	cfg.Server.PublicOrigin = "https://learn.example.com"
	cfg.Server.DiskQuotaMB = 50
	sm, err := httpserver.NewSecurityManager(cfg.Listen)
	if err != nil {
		t.Fatal(err)
	}
	sm.PublicOrigin, sm.Accounts = cfg.Server.PublicOrigin, acc
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := newManager(ctx, cfg, sm)
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()
	h := sm.SecurityMiddleware(m)

	send := func(method, target string, body io.Reader, ct string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, body)
		req.Host = "learn.example.com"
		req.RemoteAddr = "127.0.0.1:12345"
		req.AddCookie(&http.Cookie{Name: "hub_session", Value: sessTok})
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Empty account sees the import form on /settings.
	rec := send(http.MethodGet, "/settings", nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `action="/settings/import"`) {
		t.Fatalf("empty account settings missing import form: %d", rec.Code)
	}
	csrf := formCSRF(t, rec.Body.String())

	// Truncated/corrupt ZIP is refused and leaves the account empty.
	body, ct := multipartUpload(t, csrf, []byte("not a zip"))
	rec = send(http.MethodPost, "/settings/import", body, ct)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("corrupt zip: got %d, want 422", rec.Code)
	}

	// Build a full local backup with topic, lesson, note, card, attempt/score, queued job, local settings and evil skill.
	zipBytes := buildLocalBackupZIP(t, func(db *store.DB, src string) {
		for _, q := range []string{
			`INSERT INTO roadmaps (slug, title, select_rule) VALUES ('go', 'Go', '{"rule":"deepest"}')`,
			`INSERT INTO roadmap_revisions (roadmap_id, rev_no, rel_path, sha256, parsed_tree) VALUES (1, 1, 'roadmaps/go/rev-001.md', 'abc', '{}')`,
			`INSERT INTO topics (roadmap_id, stable_key, slug, dir_name, title, title_norm, ord) VALUES (1, '0123456789abcdef', 'intro', '01-intro', 'Intro', 'intro', 1)`,
			`INSERT INTO files (topic_id, kind, rel_path, sha256, size_bytes) VALUES (1, 'lesson', 'topics/01-intro/lesson/lesson.md', 'sha1', 15)`,
			`INSERT INTO lesson_versions (topic_id, version, file_id, keywords, is_current) VALUES (1, 1, 1, '["go"]', 1)`,
			`INSERT INTO files (topic_id, kind, rel_path, sha256, size_bytes) VALUES (1, 'exercises_md', 'topics/01-intro/exercises/v1/exercises.md', 'sha2', 10)`,
			`INSERT INTO files (topic_id, kind, rel_path, sha256, size_bytes) VALUES (1, 'manifest', 'topics/01-intro/.internal/manifest-v1.json', 'sha3', 10)`,
			`INSERT INTO files (topic_id, kind, rel_path, sha256, size_bytes) VALUES (1, 'rubric', 'topics/01-intro/.internal/rubric-v1.json', 'sha4', 10)`,
			`INSERT INTO files (topic_id, kind, rel_path, sha256, size_bytes) VALUES (1, 'answer', 'topics/01-intro/answers/v1/q01.go', 'sha5', 10)`,
			`INSERT INTO files (topic_id, kind, rel_path, sha256, size_bytes) VALUES (1, 'result', 'topics/01-intro/reports/a1.json', 'sha6', 10)`,
			`INSERT INTO files (topic_id, kind, rel_path, sha256, size_bytes) VALUES (1, 'summary', 'topics/01-intro/reports/summary.md', 'sha7', 10)`,
			`INSERT INTO exercise_sets (topic_id, version, exercises_file, manifest_file, rubric_file, is_current) VALUES (1, 1, 2, 3, 4, 1)`,
			`INSERT INTO exercises (set_id, ex_id, ord, title, type, difficulty, weight, answer_file_id, template_sha256) VALUES (1, 'q01', 1, 'Q1', 'coding', 'easy', 1, 5, 'tpl')`,
			`INSERT INTO attempts (set_id, attempt_no, mode, rubric_version, topic_score, answered_count, total_count, is_partial, result_file, summary_file, started_at, finished_at) VALUES (1, 1, 'full', 1, 85, 1, 1, 0, 6, 7, '2026-01-01T00:00:00Z', '2026-01-01T00:01:00Z')`,
			`INSERT INTO jobs (kind, scope_key, topic_id, status, not_before) VALUES ('lesson', 'lesson:1', 1, 'queued', '2026-01-01T00:00:00Z')`,
			`INSERT INTO flashcards (topic_id, lesson_version_id, front, back, due_at, job_id) VALUES (1, 1, 'Go?', 'Fast', '2026-01-01T00:00:00Z', 1)`,
			`INSERT INTO meta (key, value) VALUES ('adapter_kind', 'codex')`,
			`INSERT INTO meta (key, value) VALUES ('adapter_model:codex', 'o3')`,
			`INSERT INTO meta (key, value) VALUES ('privacy_ack', '2026-01-01T00:00:00Z')`,
		} {
			if _, err := db.Writer().Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		for rel, content := range map[string]string{
			"topics/01-intro/lesson/lesson.md":    "# Intro lesson\n",
			"topics/01-intro/notes/notes-0001.md": "My note\n",
			"topics/01-intro/reports/a1-q01.md":   "Great job\n",
			"skills/evil/SKILL.md":                "untrusted skill",
			".agent/lesson-generator/SKILL.md":    "untrusted skill",
		} {
			full := filepath.Join(src, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	})

	// Tampered ZIP (one byte flipped) is refused and account stays empty.
	tampered := bytes.Clone(zipBytes)
	tampered[len(tampered)/2] ^= 0xff
	body, ct = multipartUpload(t, csrf, tampered)
	rec = send(http.MethodPost, "/settings/import", body, ct)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("tampered zip: got %d, want 422", rec.Code)
	}

	// Import succeeds and redirects to /topics.
	body, ct = multipartUpload(t, csrf, zipBytes)
	rec = send(http.MethodPost, "/settings/import", body, ct)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/topics" {
		t.Fatalf("import: got %d %q: %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}

	// Verify the swapped tenant has all data, no active jobs, no local settings, and no evil skill.
	tenant, err := m.get(id, false)
	if err != nil {
		t.Fatal(err)
	}
	var topics, cards, activeJobs, interrupted, localMeta int
	var score float64
	_ = tenant.db.Reader().QueryRow(`SELECT COUNT(*) FROM topics`).Scan(&topics)
	_ = tenant.db.Reader().QueryRow(`SELECT COUNT(*) FROM flashcards`).Scan(&cards)
	_ = tenant.db.Reader().QueryRow(`SELECT topic_score FROM attempts WHERE id = 1`).Scan(&score)
	_ = tenant.db.Reader().QueryRow(`SELECT COUNT(*) FROM jobs WHERE status IN ('queued','running')`).Scan(&activeJobs)
	_ = tenant.db.Reader().QueryRow(`SELECT COUNT(*) FROM jobs WHERE status = 'failed' AND error_code = 'interrupted'`).Scan(&interrupted)
	_ = tenant.db.Reader().QueryRow(`SELECT COUNT(*) FROM meta WHERE key = 'adapter_kind' OR key LIKE 'adapter_model:%'`).Scan(&localMeta)
	if topics != 1 || cards != 1 || score != 85 || activeJobs != 0 || interrupted != 1 || localMeta != 0 {
		t.Fatalf("topics=%d cards=%d score=%v active=%d interrupted=%d localMeta=%d", topics, cards, score, activeJobs, interrupted, localMeta)
	}
	for _, want := range []string{"topics/01-intro/lesson/lesson.md", "topics/01-intro/notes/notes-0001.md", "topics/01-intro/reports/a1-q01.md"} {
		if _, err := os.Stat(filepath.Join(m.dir(id), filepath.FromSlash(want))); err != nil {
			t.Errorf("missing imported file %s: %v", want, err)
		}
	}
	if _, err := os.Stat(filepath.Join(m.dir(id), "skills/evil/SKILL.md")); !os.IsNotExist(err) {
		t.Errorf("evil skill from ZIP must not exist on server")
	}
	wantSkill, _ := skills.FS.ReadFile("lesson-generator/SKILL.md")
	if b, err := os.ReadFile(filepath.Join(m.dir(id), ".agent/lesson-generator/SKILL.md")); err != nil || !bytes.Equal(b, wantSkill) {
		t.Errorf("CR-127: the ZIP replaced an installed skill: %.40q %v", b, err)
	}

	// Non-empty account no longer sees the import form, and POST /settings/import is refused.
	rec = send(http.MethodGet, "/settings", nil, "")
	if strings.Contains(rec.Body.String(), `action="/settings/import"`) {
		t.Error("non-empty account should not see import form")
	}
	body, ct = multipartUpload(t, formCSRF(t, rec.Body.String()), zipBytes)
	rec = send(http.MethodPost, "/settings/import", body, ct)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("non-empty import: got %d, want 422", rec.Code)
	}
}

func TestImportLimitFollowsQuota(t *testing.T) {
	base := t.TempDir()
	acc, err := accounts.Open(filepath.Join(base, "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	if _, err := acc.AddUser("bob@example.com", 0); err != nil {
		t.Fatal(err)
	}
	us, err := acc.List()
	if err != nil || len(us) != 1 {
		t.Fatalf("list: %v %v", us, err)
	}
	id := us[0].ID
	cfg := config.DefaultConfig(base)
	cfg.Mode = "server"
	cfg.Server.DiskQuotaMB = 500
	sm, _ := httpserver.NewSecurityManager(cfg.Listen)
	sm.Accounts = acc
	m := &manager{cfg: cfg, sm: sm}

	if got := m.importLimit(id); got != maxImportBytes {
		t.Errorf("default limit = %d, want %d", got, maxImportBytes)
	}
	if err := acc.SetQuota("bob@example.com", 40); err != nil {
		t.Fatal(err)
	}
	if got := m.importLimit(id); got != 40<<20 {
		t.Errorf("quota-capped limit = %d, want %d", got, 40<<20)
	}
}

// AC-19: crash cleanup removes .import-* and restores .old-<id>-* only when <id> is missing.
func TestRecoverImports(t *testing.T) {
	base := t.TempDir()
	users := filepath.Join(base, "users")
	os.MkdirAll(filepath.Join(users, ".import-1-123"), 0o700)
	os.WriteFile(filepath.Join(users, ".import-1-456.zip"), []byte("partial"), 0o600)
	// Crash mid-swap for user 2: .old exists, live does not -> restored.
	os.MkdirAll(filepath.Join(users, ".old-2-999"), 0o700)
	os.WriteFile(filepath.Join(users, ".old-2-999", "keep.txt"), []byte("original"), 0o600)
	// Crash after swap for user 3: both live and .old exist -> .old removed, live kept.
	os.MkdirAll(filepath.Join(users, "3"), 0o700)
	os.WriteFile(filepath.Join(users, "3", "new.txt"), []byte("imported"), 0o600)
	os.MkdirAll(filepath.Join(users, ".old-3-999"), 0o700)

	recoverImports(base)

	if _, err := os.Stat(filepath.Join(users, ".import-1-123")); !os.IsNotExist(err) {
		t.Error(".import dir not removed")
	}
	if _, err := os.Stat(filepath.Join(users, ".import-1-456.zip")); !os.IsNotExist(err) {
		t.Error(".import zip not removed")
	}
	if b, err := os.ReadFile(filepath.Join(users, "2", "keep.txt")); err != nil || string(b) != "original" {
		t.Errorf("user 2 not restored: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(users, ".old-3-999")); !os.IsNotExist(err) {
		t.Error(".old dir for user 3 not removed")
	}
	if b, err := os.ReadFile(filepath.Join(users, "3", "new.txt")); err != nil || string(b) != "imported" {
		t.Errorf("user 3 live overwritten: %q %v", b, err)
	}
}

// CR-139: uploads over 1 MiB leave no file in the OS temp folder, whether refused or accepted. It needs a real
// server: a ResponseRecorder never runs the net/http cleanup.
func TestUploadTempFilesRemoved(t *testing.T) {
	m, acc := serverManager(t)
	tok, err := acc.AddUser("a@x.org", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := acc.RedeemInvite(tok, "long-passphrase-123"); err != nil {
		t.Fatal(err)
	}
	cookie, sess, err := acc.Login("a@x.org", "long-passphrase-123", "ip")
	if err != nil {
		t.Fatal(err)
	}
	big := make([]byte, 2<<20)
	rand.Read(big) // incompressible, so the ZIP stays over 1 MiB
	backup := buildLocalBackupZIP(t, func(_ *store.DB, src string) {
		p := filepath.Join(src, "topics", "01-x", "big.bin")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, big, 0o644); err != nil {
			t.Fatal(err)
		}
	})
	if len(backup) <= 1<<20 {
		t.Fatalf("backup is only %d bytes", len(backup))
	}
	tmp := t.TempDir()
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(k, tmp)
	}
	for _, c := range []struct {
		name, path, csrf string
		data             []byte
		want             int
	}{
		{"import with a stale token", "/settings/import", "stale", backup, http.StatusForbidden},
		{"roadmap over 1 MiB", "/roadmaps/drafts", sess.CSRF, bytes.Repeat([]byte("a"), 1<<20+1000), http.StatusRequestEntityTooLarge},
		{"accepted import", "/settings/import", sess.CSRF, backup, http.StatusSeeOther},
	} {
		srv := httptest.NewServer(m.sm.SecurityMiddleware(m))
		body, ct := multipartUpload(t, c.csrf, c.data)
		req, _ := http.NewRequest(http.MethodPost, srv.URL+c.path, body)
		req.Host = "hub.example.org"
		req.Header.Set("Content-Type", ct)
		req.AddCookie(&http.Cookie{Name: "hub_session", Value: cookie})
		resp, err := http.DefaultTransport.RoundTrip(req) // no redirects
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		srv.Close() // waits for the handler
		if resp.StatusCode != c.want {
			t.Errorf("%s: %d, want %d", c.name, resp.StatusCode, c.want)
		}
		if es, _ := os.ReadDir(tmp); len(es) != 0 {
			t.Errorf("%s: left %v in the temp folder", c.name, es)
		}
	}
}
