package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"learninghub/internal/fsx"
	"learninghub/internal/store"
	"learninghub/skills"
)

func TestWriteContentsAndHashes(t *testing.T) {
	dir := t.TempDir()
	for p, c := range map[string]string{
		"topics/go/lesson.md": "درس", "roadmaps/r.md": "r", "profile.md": "p", "AGENTS.md": "a",
		"topics/go/.x.md.tmp-0123456789abcdef": "partial", "config.toml": "secret", ".app/logs/a.log": "log",
	} {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	dst := filepath.Join(dir, "out.zip")
	if err := WriteFile(context.Background(), dst, db, root, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst + ".tmp"); err == nil {
		t.Error("temp file left behind")
	}
	b, _ := os.ReadFile(dst)
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	sums := map[string]string{}
	var m Manifest
	for _, f := range zr.File {
		rc, _ := f.Open()
		data, _ := io.ReadAll(rc)
		rc.Close()
		if f.Name == ManifestName {
			if err := json.Unmarshal(data, &m); err != nil {
				t.Fatal(err)
			}
			continue
		}
		s := sha256.Sum256(data)
		sums[f.Name] = hex.EncodeToString(s[:])
	}
	want := []string{"app.db", "AGENTS.md", "profile.md", "roadmaps/r.md", "topics/go/lesson.md"}
	if len(m.Files) != len(want) || len(sums) != len(want) {
		t.Fatalf("manifest %v, zip %v", m.Files, sums)
	}
	for _, e := range m.Files {
		if sums[e.Path] != e.SHA256 || e.SHA256 == "" {
			t.Errorf("%s: manifest hash %q != content hash %q", e.Path, e.SHA256, sums[e.Path])
		}
	}
	if m.SchemaVersion == 0 {
		t.Error("schema version missing")
	}
	if ents, _ := os.ReadDir(filepath.Join(dir, ".app/work")); len(ents) != 0 {
		t.Errorf("snapshot left in .app/work: %v", ents)
	}
}

func TestWriteFileFailureLeavesNoFinalFile(t *testing.T) {
	dir := t.TempDir()
	db, _ := store.Open(filepath.Join(dir, "app.db"))
	defer db.Close()
	root, _ := fsx.OpenRoot(dir)
	defer root.Close()
	dst := filepath.Join(dir, "out.zip")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := WriteFile(ctx, dst, db, root, time.Now()); err == nil {
		t.Fatal("want error")
	}
	for _, p := range []string{dst, dst + ".tmp"} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s exists after a failed write", p)
		}
	}
}

func writeZip(t *testing.T, entries map[string][]byte, m *Manifest) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "b.zip")
	f, _ := os.Create(p)
	zw := zip.NewWriter(f)
	for n, c := range entries {
		w, _ := zw.Create(n)
		w.Write(c)
	}
	if m != nil {
		w, _ := zw.Create(ManifestName)
		json.NewEncoder(w).Encode(m)
	}
	zw.Close()
	f.Close()
	return p
}

func entry(n string, c []byte) Entry {
	s := sha256.Sum256(c)
	return Entry{n, int64(len(c)), hex.EncodeToString(s[:])}
}

func TestRestoreRoundTripAndRefusals(t *testing.T) {
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "topics/go"), 0o755)
	os.WriteFile(filepath.Join(src, "topics/go/lesson.md"), []byte("درس"), 0o644)
	db, _ := store.Open(filepath.Join(src, "app.db"))
	defer db.Close()
	root, _ := fsx.OpenRoot(src)
	defer root.Close()
	zp := filepath.Join(t.TempDir(), "ok.zip")
	if err := WriteFile(context.Background(), zp, db, root, time.Now()); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "پوشه تازه")
	if err := Restore(zp, dest); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "topics/go/lesson.md")); string(b) != "درس" {
		t.Errorf("lesson = %q", b)
	}
	if err := store.QuickCheck(filepath.Join(dest, DBName)); err != nil {
		t.Error(err)
	}
	if err := Restore(zp, dest); err == nil {
		t.Error("restore into a non-empty folder must fail")
	}

	dbBytes, _ := os.ReadFile(filepath.Join(dest, DBName))
	good := []byte("x")
	bad := map[string]struct {
		files map[string][]byte
		m     *Manifest
	}{
		"traversal":    {map[string][]byte{"topics/../../evil": good, DBName: dbBytes}, &Manifest{Format: 1, Files: []Entry{entry("topics/../../evil", good), entry(DBName, dbBytes)}}},
		"absolute":     {map[string][]byte{"/etc/x": good, DBName: dbBytes}, &Manifest{Format: 1, Files: []Entry{entry("/etc/x", good), entry(DBName, dbBytes)}}},
		"backslash":    {map[string][]byte{`topics\x`: good, DBName: dbBytes}, &Manifest{Format: 1, Files: []Entry{entry(`topics\x`, good), entry(DBName, dbBytes)}}},
		"outside tree": {map[string][]byte{"config.toml": good, DBName: dbBytes}, &Manifest{Format: 1, Files: []Entry{entry("config.toml", good), entry(DBName, dbBytes)}}},
		"tampered":     {map[string][]byte{"profile.md": []byte("y"), DBName: dbBytes}, &Manifest{Format: 1, Files: []Entry{entry("profile.md", good), entry(DBName, dbBytes)}}},
		"unlisted":     {map[string][]byte{"profile.md": good, DBName: dbBytes}, &Manifest{Format: 1, Files: []Entry{entry(DBName, dbBytes)}}},
		"no manifest":  {map[string][]byte{DBName: dbBytes}, nil},
		"newer schema": {map[string][]byte{DBName: dbBytes}, &Manifest{Format: 1, SchemaVersion: store.SchemaVersion() + 1, Files: []Entry{entry(DBName, dbBytes)}}},
		"corrupt db":   {map[string][]byte{DBName: []byte("not sqlite at all")}, &Manifest{Format: 1, Files: []Entry{entry(DBName, []byte("not sqlite at all"))}}},
	}
	for name, c := range bad {
		d := filepath.Join(t.TempDir(), "out")
		if err := Restore(writeZip(t, c.files, c.m), d); err == nil {
			t.Errorf("%s: want error", name)
		}
		if _, err := os.Stat(filepath.Join(d, "evil")); err == nil {
			t.Errorf("%s: wrote outside", name)
		}
		if ents, _ := os.ReadDir(d); len(ents) != 0 {
			t.Errorf("%s: left %d entries behind", name, len(ents))
		}
	}
}

// CR-117: names that break the app's own rules are backed up and restored; a name that is not UTF-8 is skipped.
func TestUnusualNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot create these names")
	}
	src := t.TempDir()
	long := "topics/go/" + strings.Repeat("d", 120) + "/" + strings.Repeat("f", 110)
	names := []string{"topics/go/aux.go", "topics/go/a:b.txt", "topics/go/why?.md", "topics/go/notes.", `topics/go/a\b`, long}
	for _, n := range append(names, "topics/go/bad\xff.md", "topics/bad\xffdir/x.md") {
		p := filepath.Join(src, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(n), 0o644); err != nil {
			t.Skipf("this file system refuses %q: %v", n, err)
		}
	}
	db, err := store.Open(filepath.Join(src, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root, err := fsx.OpenRoot(src)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	zp, dest := filepath.Join(t.TempDir(), "b.zip"), filepath.Join(t.TempDir(), "out")
	if err := WriteFile(context.Background(), zp, db, root, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := Restore(zp, dest); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if b, err := os.ReadFile(filepath.Join(dest, n)); err != nil || string(b) != n {
			t.Errorf("%s: %q %v", n, b, err)
		}
	}
	if ents, _ := os.ReadDir(filepath.Join(dest, "topics")); len(ents) != 1 {
		t.Errorf("topics/ holds %d entries, want only go", len(ents))
	}
}

// T24.7 (FR-58, FR-60, FR-61): RestoreWith enforces size limits before writing, skips skills,
// refuses triggers/views and lying schema versions, interrupts active jobs and drops local AI settings.
func TestRestoreWithUntrusted(t *testing.T) {
	saved := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	makeBackup := func(t *testing.T, tweak func(*store.DB), extra map[string][]byte) string {
		t.Helper()
		src := t.TempDir()
		db, err := store.Open(filepath.Join(src, DBName))
		if err != nil {
			t.Fatal(err)
		}
		if tweak != nil {
			tweak(db)
		}
		db.Close()
		for p, c := range extra {
			full := filepath.Join(src, filepath.FromSlash(p))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, c, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(full, saved, saved); err != nil {
				t.Fatal(err)
			}
		}
		db2, err := store.Open(filepath.Join(src, DBName))
		if err != nil {
			t.Fatal(err)
		}
		defer db2.Close()
		root, err := fsx.OpenRoot(src)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		zp := filepath.Join(t.TempDir(), "backup.zip")
		if err := WriteFile(context.Background(), zp, db2, root, time.Now()); err != nil {
			t.Fatal(err)
		}
		return zp
	}

	// 1. Happy path: skips .agent/ and skills/, interrupts queued/running jobs, drops adapter_kind/adapter_model:*, keeps ui_language.
	zp := makeBackup(t, func(db *store.DB) {
		for _, q := range []string{
			`INSERT INTO jobs (kind, scope_key, status, commit_journal, not_before) VALUES ('lesson', 'lesson:1', 'queued', '{"x":1}', '2099-01-01T00:00:00Z')`,
			`INSERT INTO jobs (kind, scope_key, status) VALUES ('exercises', 'ex:1', 'running')`,
			`INSERT INTO jobs (kind, scope_key, status) VALUES ('lesson', 'lesson:2', 'succeeded')`,
			`INSERT INTO meta (key, value) VALUES ('adapter_kind', 'codex')`,
			`INSERT INTO meta (key, value) VALUES ('adapter_model:claude', 'opus')`,
			`INSERT INTO meta (key, value) VALUES ('ui_language', 'en')`,
			`INSERT INTO meta (key, value) VALUES ('calendar', 'jalali')`,
		} {
			if _, err := db.Writer().Exec(q); err != nil {
				t.Fatal(err)
			}
		}
	}, map[string][]byte{
		"topics/01-go/lesson/lesson.md": []byte("# Go\n"),
		"skills/evil/SKILL.md":          []byte("evil"),
		".agent/evil/SKILL.md":          []byte("evil"),
	})

	dest := filepath.Join(t.TempDir(), "out")
	if err := RestoreWith(zp, dest, RestoreOptions{SkipSkills: true, Untrusted: true}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"skills", ".agent"} {
		if _, err := os.Stat(filepath.Join(dest, d)); !os.IsNotExist(err) {
			t.Errorf("%s/ must be skipped, stat err = %v", d, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dest, "topics/01-go/lesson/lesson.md")); err != nil || string(b) != "# Go\n" {
		t.Errorf("lesson = %q %v", b, err)
	}
	if fi, err := os.Stat(filepath.Join(dest, "topics/01-go/lesson/lesson.md")); err != nil || !fi.ModTime().Equal(saved) { // T26.3
		t.Errorf("a restored file lost its time: %v %v", fi, err)
	}
	db, err := store.OpenReadOnly(filepath.Join(dest, DBName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var active int
	if err := db.Reader().QueryRow(`SELECT COUNT(*) FROM jobs WHERE status IN ('queued','running')`).Scan(&active); err != nil || active != 0 {
		t.Errorf("active jobs = %d, err = %v", active, err)
	}
	var interrupted, succeeded int
	_ = db.Reader().QueryRow(`SELECT COUNT(*) FROM jobs WHERE status = 'failed' AND error_code = 'interrupted' AND commit_journal IS NULL AND not_before IS NULL`).Scan(&interrupted)
	_ = db.Reader().QueryRow(`SELECT COUNT(*) FROM jobs WHERE status = 'succeeded'`).Scan(&succeeded)
	if interrupted != 2 || succeeded != 1 {
		t.Errorf("interrupted=%d succeeded=%d, want 2, 1", interrupted, succeeded)
	}
	var localKeys, keptKeys int
	_ = db.Reader().QueryRow(`SELECT COUNT(*) FROM meta WHERE key = 'adapter_kind' OR key LIKE 'adapter_model:%'`).Scan(&localKeys)
	_ = db.Reader().QueryRow(`SELECT COUNT(*) FROM meta WHERE key IN ('ui_language','calendar')`).Scan(&keptKeys)
	if localKeys != 0 || keptKeys != 2 {
		t.Errorf("localKeys=%d keptKeys=%d, want 0, 2", localKeys, keptKeys)
	}

	// 2. MaxUnpacked refuses before creating dest.
	over := filepath.Join(t.TempDir(), "over")
	if err := RestoreWith(zp, over, RestoreOptions{MaxUnpacked: 10, SkipSkills: true, Untrusted: true}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("MaxUnpacked: err = %v, want ErrTooLarge", err)
	}
	if _, err := os.Stat(over); !os.IsNotExist(err) {
		t.Errorf("dest must not be created when manifest exceeds MaxUnpacked")
	}

	// 3. Triggers and views are refused and dest is cleaned up.
	for name, ddl := range map[string]string{
		"trigger": `CREATE TRIGGER evil_trg AFTER INSERT ON meta BEGIN INSERT INTO meta VALUES ('pwn','1'); END`,
		"view":    `CREATE VIEW evil_view AS SELECT * FROM meta`,
	} {
		// Build the zip directly because store.Open succeeds on trigger/view tables.
		badZip := makeBackup(t, func(db *store.DB) {
			if _, err := db.Writer().Exec(ddl); err != nil {
				t.Fatal(err)
			}
		}, nil)
		d := filepath.Join(t.TempDir(), name)
		if err := RestoreWith(badZip, d, RestoreOptions{Untrusted: true}); !errors.Is(err, ErrUnsafeDB) {
			t.Errorf("%s: err = %v, want ErrUnsafeDB", name, err)
		}
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("%s: dest not cleaned", name)
		}
	}

	// 4. Lying manifest schema_version is caught by checking PRAGMA user_version directly.
	rawDB, _ := os.ReadFile(filepath.Join(dest, DBName))
	tmpDB := filepath.Join(t.TempDir(), DBName)
	if err := os.WriteFile(tmpDB, rawDB, 0o644); err != nil {
		t.Fatal(err)
	}
	wdb, err := sql.Open("sqlite", sqliteDSN(tmpDB, "_pragma=busy_timeout(5000)"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wdb.Exec(`PRAGMA user_version = 99`); err != nil {
		wdb.Close()
		t.Fatal(err)
	}
	wdb.Close()
	newerDB, _ := os.ReadFile(tmpDB)
	lying := writeZip(t, map[string][]byte{DBName: newerDB}, &Manifest{Format: 1, SchemaVersion: 1, Files: []Entry{entry(DBName, newerDB)}})
	if err := RestoreWith(lying, filepath.Join(t.TempDir(), "lying"), RestoreOptions{Untrusted: true}); !errors.Is(err, ErrUnsafeDB) {
		t.Errorf("lying manifest schema_version: err = %v, want ErrUnsafeDB", err)
	}
	// And user_version = 0 (arbitrary empty SQLite DB) is refused too.
	zeroDB := filepath.Join(t.TempDir(), DBName)
	zdb, err := sql.Open("sqlite", sqliteDSN(zeroDB, "_pragma=busy_timeout(5000)"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = zdb.Exec(`CREATE TABLE x (id INT)`)
	zdb.Close()
	zb, _ := os.ReadFile(zeroDB)
	zeroZip := writeZip(t, map[string][]byte{DBName: zb}, &Manifest{Format: 1, SchemaVersion: 1, Files: []Entry{entry(DBName, zb)}})
	if err := RestoreWith(zeroZip, filepath.Join(t.TempDir(), "zero"), RestoreOptions{Untrusted: true}); !errors.Is(err, ErrUnsafeDB) {
		t.Errorf("user_version 0: err = %v, want ErrUnsafeDB", err)
	}
}

// CR-127: edited skills (as skills.Install lays them out), their .bak copies and old profile versions survive
// a backup, a restore and the skills.Install of the next start.
func TestEditedSkillsSurvive(t *testing.T) {
	src := t.TempDir()
	root, err := fsx.OpenRoot(src)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := skills.Install(root); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		skills.SkillRel("lesson-generator"):          "my own lesson skill",
		".agent/lesson-generator/SKILL.1.0.0.bak.md": "older copy",
		".app/profile-history/profile.0001.md":       "old profile",
	}
	for rel, c := range want {
		if err := root.WriteAtomic(rel, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(filepath.Join(src, DBName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	zp, dest := filepath.Join(t.TempDir(), "b.zip"), filepath.Join(t.TempDir(), "out")
	if err := WriteFile(context.Background(), zp, db, root, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := Restore(zp, dest); err != nil {
		t.Fatal(err)
	}
	restored, err := fsx.OpenRoot(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if _, err := skills.Install(restored); err != nil { // the next start
		t.Fatal(err)
	}
	for rel, c := range want {
		if b, err := restored.ReadFile(rel); err != nil || string(b) != c {
			t.Errorf("%s = %q, %v; want %q", rel, b, err, c)
		}
	}
}

// CR-127: a ZIP made before the fix may hold a skills/ tree; it still restores. The rest of .app stays refused.
func TestRestoreTreesAccepted(t *testing.T) {
	src := filepath.Join(t.TempDir(), DBName)
	db, err := store.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	dbBytes, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	for name, ok := range map[string]bool{
		"skills/s/SKILL.md":  true,
		".app/hub.lock":      false,
		".app/work/x":        false,
		".agentx/s/SKILL.md": false,
	} {
		c := []byte("x")
		zp := writeZip(t, map[string][]byte{name: c, DBName: dbBytes}, &Manifest{Format: 1, Files: []Entry{entry(name, c), entry(DBName, dbBytes)}})
		if err := Restore(zp, filepath.Join(t.TempDir(), "out")); (err == nil) != ok {
			t.Errorf("%s: err = %v, want accepted = %v", name, err, ok)
		}
	}
}
