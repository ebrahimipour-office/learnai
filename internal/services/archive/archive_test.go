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
