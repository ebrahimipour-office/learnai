package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"learninghub/internal/fsx"
	"learninghub/internal/store"
)

func TestWriteContentsAndHashes(t *testing.T) {
	dir := t.TempDir()
	for p, c := range map[string]string{
		"topics/go/lesson.md": "درس", "roadmaps/r.md": "r", "profile.md": "p", "AGENTS.md": "a",
		"skills/s/SKILL.md": "s", "topics/go/.x.md.tmp-0123456789abcdef": "partial", "config.toml": "secret", ".app/logs/a.log": "log",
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
	want := []string{"app.db", "AGENTS.md", "profile.md", "roadmaps/r.md", "skills/s/SKILL.md", "topics/go/lesson.md"}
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
