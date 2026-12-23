// Package archive writes a full backup ZIP (T22.7): a snapshot of app.db plus every file the learner
// owns, with manifest.json listing the SHA-256 of each. config.toml and the rest of .app
// (logs, work, daily backups) are not included.
package archive

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"learninghub/internal/fsx"
	"learninghub/internal/store"
)

const (
	ManifestName = "manifest.json"
	DBName       = "app.db"
	formatV1     = 1
)

// Trees and single files taken from the base dir.
var (
	// .agent holds the installed skills with the learner's edits (skills.SkillRel). "skills" is what older
	// versions listed by mistake (CR-127): kept so that their ZIPs still restore.
	dirs  = []string{"topics", "roadmaps", ".agent", ".app/profile-history", "skills"}
	files = []string{"profile.md", "AGENTS.md"}
)

type Entry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Manifest struct {
	Format        int     `json:"format"`
	Created       string  `json:"created"`
	SchemaVersion int     `json:"schema_version"`
	Files         []Entry `json:"files"`
}

// quickCheck verifies the snapshot before it enters the ZIP; tests swap it.
var quickCheck = store.QuickCheck

// Write streams the archive to w. The caller must make sure no job is writing (settings: whenIdle).
// Files are copied through a hasher one at a time, never held whole in memory.
func Write(ctx context.Context, w io.Writer, db *store.DB, root *fsx.Root, now time.Time) error {
	if err := root.MkdirAll(".app/work", 0o700); err != nil {
		return err
	}
	snapRel := fmt.Sprintf(".app/work/snapshot-%d.db", now.UnixNano())
	snapAbs := filepath.Join(root.BaseDir(), filepath.FromSlash(snapRel))
	defer root.Remove(snapRel)
	if _, err := db.Reader().ExecContext(ctx, `VACUUM INTO ?`, snapAbs); err != nil {
		return fmt.Errorf("snapshotting database: %w", err)
	}
	if err := quickCheck(snapAbs); err != nil {
		return fmt.Errorf("database snapshot failed its integrity check: %w", err)
	}
	m := Manifest{Format: formatV1, Created: now.UTC().Format(time.RFC3339)}
	if err := db.Reader().QueryRowContext(ctx, `PRAGMA user_version`).Scan(&m.SchemaVersion); err != nil {
		return err
	}
	zw := zip.NewWriter(w)
	add := func(name, rel string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Not root.Open: a learner's file may break the app's own naming rules (CR-117). FS is confined to the base dir too.
		f, err := root.FS().Open(rel)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return err // nil error = not a regular file: skipped
		}
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: info.ModTime()}
		zf, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(zf, h), f)
		if err != nil {
			return fmt.Errorf("archiving %s: %w", name, err)
		}
		m.Files = append(m.Files, Entry{Path: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))})
		return nil
	}
	if err := add(DBName, snapRel); err != nil {
		return err
	}
	for _, f := range files {
		if err := add(f, f); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	for _, d := range dirs {
		err := fs.WalkDir(root.FS(), d, func(p string, e fs.DirEntry, err error) error {
			if !utf8.ValidString(p) { // the JSON manifest cannot hold the name
				slog.Warn("Backup skips a file whose name is not valid UTF-8", "path", p)
				if e != nil && e.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if err != nil {
				if p == d {
					return nil // tree not created yet
				}
				return err
			}
			if !e.Type().IsRegular() || fsx.IsTempName(e.Name()) || strings.HasPrefix(p, "skills/.") {
				return nil // symlinks, directories, in-flight temp files
			}
			return add(p, p)
		})
		if err != nil {
			return err
		}
	}
	mf, err := zw.Create(ManifestName)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(mf).Encode(m); err != nil {
		return err
	}
	return zw.Close()
}

// WriteFile writes the archive to dst atomically: a temp file next to it, renamed only after a clean finish,
// so a full disk never leaves a file with the final name.
func WriteFile(ctx context.Context, dst string, db *store.DB, root *fsx.Root, now time.Time) error {
	tmp := path.Clean(filepath.ToSlash(dst)) + ".tmp"
	tmp = filepath.FromSlash(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = Write(ctx, f, db, root, now)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
