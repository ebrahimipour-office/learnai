package maintenance_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"learninghub/internal/fsx"
	"learninghub/internal/services/maintenance"
	"learninghub/internal/store"
)

func TestRunCleansExpiredAndBacksUp(t *testing.T) {
	base := t.TempDir()
	db, err := store.Open(filepath.Join(base, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	old, recent := "2026-09-01T00:00:00.000Z", "2026-11-06T00:00:00.000Z"
	// id: status, finished_at
	for _, j := range []struct {
		id       int
		status   string
		finished any
	}{{1, "succeeded", recent}, {2, "failed", recent}, {3, "failed", old}, {4, "running", nil}, {5, "succeeded", old}} {
		if _, err := db.Writer().Exec(`INSERT INTO jobs (id, kind, scope_key, status, finished_at) VALUES (?, 'lesson', ?, ?, ?)`,
			j.id, "topic:"+string(rune('0'+j.id)), j.status, j.finished); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"1", "2", "3", "4", "5", "99"} {
		for _, d := range []string{".app/work/", ".app/staging/", ".app/logs/jobs/"} {
			write(d+id+"/x", "x")
		}
	}
	write(".app/work/notes/x", "not a job dir")
	for _, day := range []string{"01", "02", "03", "04", "05", "06", "07"} {
		write(".app/backup/app-2026-10-"+day+".db", "old")
	}
	user := map[string]string{
		"topics/01-http/lesson/lesson.md":           "# HTTP\n",
		"topics/01-http/exercises/v1/answers/q1.go": "package main\n",
		"AGENTS.md": "rules\n", "profile.md": "me\n",
	}
	for rel, c := range user {
		write(rel, c)
	}
	snapshot := func() map[string]string {
		out := map[string]string{}
		filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
			rel, _ := filepath.Rel(base, p)
			if err == nil && !d.IsDir() && !strings.HasPrefix(rel, ".app") && !strings.HasPrefix(rel, "app.db") {
				b, _ := os.ReadFile(p)
				out[rel] = fsx.HashString(string(b))
			}
			return err
		})
		return out
	}
	before := snapshot()

	svc := &maintenance.Service{DB: db, Root: root, LogRetention: 30 * 24 * time.Hour}
	res, err := svc.Run(context.Background(), now, false)
	if err != nil {
		t.Fatal(err)
	}
	exists := func(rel string) bool { _, err := os.Stat(filepath.Join(base, rel)); return err == nil }
	want := map[string]bool{
		// work/staging: kept only for running and recent failed jobs
		".app/work/1": false, ".app/work/2": true, ".app/work/3": false, ".app/work/4": true, ".app/work/5": false, ".app/work/99": false,
		".app/staging/1": false, ".app/staging/2": true, ".app/staging/4": true, ".app/staging/99": false,
		// logs: kept within retention whatever the outcome
		".app/logs/jobs/1": true, ".app/logs/jobs/2": true, ".app/logs/jobs/3": false, ".app/logs/jobs/4": true,
		".app/logs/jobs/5": false, ".app/logs/jobs/99": false,
		".app/work/notes": true,
		// 7 old + today = 8 → the oldest goes
		".app/backup/app-2026-10-01.db": false, ".app/backup/app-2026-10-02.db": true, ".app/backup/app-2026-11-07.db": true,
	}
	for rel, w := range want {
		if exists(rel) != w {
			t.Errorf("%s exists = %t, want %t", rel, !w, w)
		}
	}
	if res.Backup != ".app/backup/app-2026-11-07.db" {
		t.Errorf("Backup = %q", res.Backup)
	}
	bk, err := sql.Open("sqlite", filepath.Join(base, ".app/backup/app-2026-11-07.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer bk.Close()
	var n int
	if err := bk.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&n); err != nil || n != 5 {
		t.Errorf("backup jobs = %d, %v; want 5", n, err)
	}

	// Same day again: no new backup, nothing overwritten.
	res, err = svc.Run(context.Background(), now.Add(time.Hour), false)
	if err != nil || res.Backup != "" {
		t.Errorf("second run: backup %q, err %v", res.Backup, err)
	}

	after := snapshot()
	if len(after) != len(before) {
		t.Errorf("user files changed: %v → %v", before, after)
	}
	for rel, h := range before {
		if after[rel] != h {
			t.Errorf("%s changed", rel)
		}
	}
}

// CR-10: maintenance skips symlinked entries
func TestMaintenance_SkipsSymlinkedEntries(t *testing.T) {
	base := t.TempDir()
	db, err := store.Open(filepath.Join(base, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// Create user topic directory with important user files
	topicDir := filepath.Join(base, "topics", "01-http")
	if err := os.MkdirAll(topicDir, 0o755); err != nil {
		t.Fatal(err)
	}
	answerPath := filepath.Join(topicDir, "answer.go")
	if err := os.WriteFile(answerPath, []byte("package main\n// student code"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create .app/work
	workBase := filepath.Join(base, ".app", "work")
	if err := os.MkdirAll(workBase, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create symlink .app/work/88 -> topics/01-http
	linkPath := filepath.Join(workBase, "88")
	err = os.Symlink(topicDir, linkPath)
	if err != nil && runtime.GOOS == "windows" {
		cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, topicDir)
		if out, jerr := cmd.CombinedOutput(); jerr != nil {
			t.Skipf("cannot create symlink or junction: %v / %s", err, string(out))
		}
	} else if err != nil {
		t.Skipf("symlinks not supported: %v", err)
	}

	svc := &maintenance.Service{DB: db, Root: root, LogRetention: 30 * 24 * time.Hour}
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	res, err := svc.Run(context.Background(), now, false)
	if err != nil {
		t.Fatal(err)
	}

	// Symlinked entry must NOT be removed through the symlink
	for _, removed := range res.Removed {
		if removed == ".app/work/88" {
			t.Error("maintenance removed symlinked directory")
		}
	}

	// User answer file in topics/01-http/answer.go must be intact
	b, err := os.ReadFile(answerPath)
	if err != nil {
		t.Fatalf("topics/01-http/answer.go was deleted: %v", err)
	}
	if string(b) != "package main\n// student code" {
		t.Fatalf("topics/01-http/answer.go content modified: %s", string(b))
	}
}

func TestRunSweepsStaleTempFiles(t *testing.T) {
	base := t.TempDir()
	db, err := store.Open(filepath.Join(base, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	// path -> age; want removed?
	files := map[string]struct {
		age  time.Duration
		gone bool
	}{
		"topics/go/.lesson.md.tmp-0123456789abcdef": {2 * time.Hour, true},     // WriteNew leftover
		"topics/go/.tmp-lesson.md-0123456789abcdef": {2 * time.Hour, true},     // WriteAtomic leftover
		"topics/go/.answer.md.tmp-fedcba9876543210": {10 * time.Minute, false}, // may still be in flight
		"topics/go/.tmp-notes":                      {2 * time.Hour, false},    // the learner's, not ours
		"topics/go/lesson.md":                       {2 * time.Hour, false},
		".app/work/archive-1763121600000000000.zip": {2 * time.Hour, true}, // CR-141: a crash during a full backup
		".app/work/snapshot-1763121600000000000.db": {2 * time.Hour, true},
		".app/work/archive-1763121600000000001.zip": {10 * time.Minute, false}, // may still be downloading
		".app/work/archive-notes.zip":               {2 * time.Hour, false},
		"topics/go/archive-1763121600000000000.zip": {2 * time.Hour, false},
	}
	for name, f := range files {
		p := filepath.Join(base, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-f.age), now.Add(-f.age)); err != nil {
			t.Fatal(err)
		}
	}
	// T10.7: only topics/, roadmaps/ and .app/ are swept; elsewhere in the base dir is the learner's.
	outside := filepath.Join(base, "notes", ".lesson.md.tmp-0123456789abcdef")
	if err := os.MkdirAll(filepath.Dir(outside), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(outside, now.Add(-2*time.Hour), now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := (&maintenance.Service{DB: db, Root: root, LogRetention: time.Hour}).Run(context.Background(), now, false); err != nil {
		t.Fatal(err)
	}
	for name, f := range files {
		_, err := os.Stat(filepath.Join(base, filepath.FromSlash(name)))
		if gone := os.IsNotExist(err); gone != f.gone {
			t.Errorf("%s: removed = %v, want %v", name, gone, f.gone)
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("temp file outside the app dirs was touched: %v", err)
	}
}

func TestBackupIsAtomic(t *testing.T) {
	base := t.TempDir()
	db, err := store.Open(filepath.Join(base, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	svc := &maintenance.Service{DB: db, Root: root, LogRetention: time.Hour}
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.Run(ctx, now, false); err == nil {
		t.Fatal("cancelled run: want an error")
	}
	if left, _ := filepath.Glob(filepath.Join(base, ".app/backup/*")); len(left) != 0 {
		t.Fatalf("interrupted backup left %v", left)
	}

	// Leftovers of an interrupted backup: a 0-byte final name (pre-CR-36) and a stale temp.
	today := filepath.Join(base, ".app/backup/app-2026-11-14.db")
	for _, p := range []string{today, today + ".tmp"} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	res, err := svc.Run(context.Background(), now, false)
	if err != nil || res.Backup != ".app/backup/app-2026-11-14.db" {
		t.Fatalf("second run: backup %q, err %v", res.Backup, err)
	}
	if info, err := os.Stat(today); err != nil || info.Size() == 0 {
		t.Fatalf("today's backup is missing or empty: %v", err)
	}
	if _, err := os.Stat(today + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}
}

// newBackupEnv opens a fresh app.db and root in a temp base dir.
func newBackupEnv(t *testing.T) (string, *store.DB, *maintenance.Service) {
	t.Helper()
	base := t.TempDir()
	db, err := store.Open(filepath.Join(base, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return base, db, &maintenance.Service{DB: db, Root: root, LogRetention: time.Hour}
}

// T13.3 (a): a cleanup error is reported but today's backup is still made.
func TestCleanupErrorStillBacksUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base, _, svc := newBackupEnv(t)
	if err := os.MkdirAll(filepath.Join(base, ".app"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(base, ".app/work")); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	res, err := svc.Run(context.Background(), now, false)
	if err == nil {
		t.Fatal("symlinked work dir: want an error")
	}
	if res.Backup != ".app/backup/app-2026-11-25.db" {
		t.Fatalf("backup = %q, want today's despite the cleanup error", res.Backup)
	}
}

// T13.3 (b): force remakes today's backup with the current state; the hourly pass does not.
func TestForceRemakesTodaysBackup(t *testing.T) {
	base, db, svc := newBackupEnv(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	bak := filepath.Join(base, ".app/backup/app-2026-11-25.db")
	hasRow := func() bool {
		t.Helper()
		b, err := store.OpenReadOnly(bak)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		var n int
		if err := b.Writer().QueryRow(`SELECT COUNT(*) FROM roadmaps`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n > 0
	}
	if _, err := svc.Run(context.Background(), now, false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Writer().Exec(`INSERT INTO roadmaps (slug, title, select_rule) VALUES ('r', 'R', '{}')`); err != nil {
		t.Fatal(err)
	}
	if res, err := svc.Run(context.Background(), now.Add(time.Hour), false); err != nil || res.Backup != "" || hasRow() {
		t.Fatalf("hourly pass: backup %q err %v; today's backup must stay as it was", res.Backup, err)
	}
	if res, err := svc.Run(context.Background(), now.Add(time.Hour), true); err != nil || res.Backup == "" || !hasRow() {
		t.Fatalf("forced pass: backup %q err %v; want the new row in today's backup", res.Backup, err)
	}
}

// T13.3 (c, d): a backup failing its check keeps every older one; an earlier day's temp file is removed.
func TestBadBackupKeepsOldOnesAndStaleTmpRemoved(t *testing.T) {
	base, _, svc := newBackupEnv(t)
	dir := filepath.Join(base, ".app/backup")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var old []string
	for d := 1; d <= 9; d++ {
		p := filepath.Join(dir, "app-2026-10-0"+strconv.Itoa(d)+".db")
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		old = append(old, p)
	}
	stale := filepath.Join(dir, "app-2020-01-01.db.tmp")
	if err := os.WriteFile(stale, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)

	restore := maintenance.SetQuickCheckForTest(func(string) error { return errors.New("corrupt") })
	if _, err := svc.Run(context.Background(), now, true); err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("bad backup: err = %v", err)
	}
	restore()
	for _, p := range old {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("old backup removed after a bad one: %v", err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "app-2026-11-25*")); len(left) != 0 {
		t.Fatalf("bad backup left %v", left)
	}

	if _, err := svc.Run(context.Background(), now, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("earlier day's temp file kept: %v", err)
	}
}

// T13.12(c): Run keeps the newest 20 sync_runs and drops audit_log rows older than a year.
func TestRunPrunesSyncRunsAndAudit(t *testing.T) {
	_, db, svc := newBackupEnv(t)
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	for i := range 50 {
		if _, err := db.Writer().Exec(`INSERT INTO sync_runs(started_at, report) VALUES ('x', ?)`, strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	for _, ts := range []string{"2025-01-01T00:00:00.000Z", "2026-11-01T00:00:00.000Z"} {
		if _, err := db.Writer().Exec(`INSERT INTO audit_log(ts, action) VALUES (?, 'a')`, ts); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Run(context.Background(), now, false); err != nil {
		t.Fatal(err)
	}
	var runs, oldest, audits int
	if err := db.Writer().QueryRow(`SELECT COUNT(*), MIN(CAST(report AS INTEGER)) FROM sync_runs`).Scan(&runs, &oldest); err != nil {
		t.Fatal(err)
	}
	if err := db.Writer().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE ts LIKE '2026-%'`).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	var total int
	_ = db.Writer().QueryRow(`SELECT COUNT(*) FROM audit_log`).Scan(&total)
	if runs != 20 || oldest != 30 || audits != 1 || total != 1 {
		t.Errorf("sync_runs %d (oldest %d), audit_log %d/%d; want 20 (30), 1/1", runs, oldest, audits, total)
	}
}

// FR-30: with SkipUnchanged a database not written since its newest backup gets no new one; without it, a daily one.
func TestSkipUnchanged(t *testing.T) {
	base := t.TempDir()
	db, err := store.Open(filepath.Join(base, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s := &maintenance.Service{DB: db, Root: root, LogRetention: time.Hour, SkipUnchanged: true}
	day := time.Date(2026, 12, 1, 0, 5, 0, 0, time.UTC)
	run := func(d int) string {
		t.Helper()
		res, err := s.Run(context.Background(), day.AddDate(0, 0, d), false)
		if err != nil {
			t.Fatal(err)
		}
		return res.Backup
	}
	age := func(d time.Duration) { // when the database was last written, relative to now
		t.Helper()
		for _, f := range []string{"app.db", "app.db-wal"} {
			if err := os.Chtimes(filepath.Join(base, f), time.Now().Add(d), time.Now().Add(d)); err != nil {
				t.Fatal(err)
			}
		}
	}
	age(-time.Hour)
	if run(0) == "" {
		t.Error("first backup missing")
	}
	if b := run(1); b != "" {
		t.Errorf("unchanged database backed up again: %s", b)
	}
	age(0)
	if run(2) == "" {
		t.Error("changed database not backed up")
	}
	age(-time.Hour)
	s.SkipUnchanged = false
	if run(3) == "" {
		t.Error("local mode backs up daily")
	}
}
