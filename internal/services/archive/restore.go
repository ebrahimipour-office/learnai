package archive

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"learninghub/internal/store"
)

const maxManifest = 64 << 20

// validName accepts only the shapes Write produces: relative, forward-slash, no "..".
// A backslash or colon in a name is harmless except on Windows (separator, drive, stream).
func validName(n string) bool {
	if n == "" || n != path.Clean(n) || strings.Contains(n, "\x00") || runtime.GOOS == "windows" && strings.ContainsAny(n, `\:`) || strings.HasPrefix(n, "/") || n == ".." || strings.HasPrefix(n, "../") {
		return false
	}
	if n == DBName {
		return true
	}
	for _, f := range files {
		if n == f {
			return true
		}
	}
	for _, d := range dirs {
		if strings.HasPrefix(n, d+"/") {
			return true
		}
	}
	return false
}

// Restore unpacks a backup ZIP into dest, which must not exist or be an empty directory. Every entry is checked
// against manifest.json (name, size, SHA-256) while it is written; any problem removes what was written and
// returns an error. A newer schema than this build is refused; an older one is migrated at the next start.
func Restore(zipPath, dest string) (err error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("opening backup: %w", err)
	}
	defer zr.Close()

	byName := map[string]*zip.File{}
	for _, f := range zr.File {
		if _, dup := byName[f.Name]; dup {
			return fmt.Errorf("backup lists %q twice", f.Name)
		}
		byName[f.Name] = f
	}
	mz := byName[ManifestName]
	if mz == nil {
		return errors.New("backup has no manifest.json")
	}
	if mz.UncompressedSize64 > maxManifest {
		return errors.New("manifest.json is too large")
	}
	rc, err := mz.Open()
	if err != nil {
		return err
	}
	var m Manifest
	err = json.NewDecoder(io.LimitReader(rc, maxManifest)).Decode(&m)
	rc.Close()
	if err != nil {
		return fmt.Errorf("reading manifest.json: %w", err)
	}
	if m.Format != formatV1 {
		return fmt.Errorf("unsupported backup format %d", m.Format)
	}
	if m.SchemaVersion > store.SchemaVersion() {
		return fmt.Errorf("backup schema v%d is newer than this hub (v%d); use a newer hub", m.SchemaVersion, store.SchemaVersion())
	}
	listed := map[string]bool{}
	for _, e := range m.Files {
		f := byName[e.Path]
		switch {
		case !validName(e.Path):
			return fmt.Errorf("backup has an unsafe path %q", e.Path)
		case listed[e.Path]:
			return fmt.Errorf("manifest lists %q twice", e.Path)
		case f == nil:
			return fmt.Errorf("%s is in the manifest but not in the ZIP", e.Path)
		case !f.Mode().IsRegular():
			return fmt.Errorf("%s is not a regular file", e.Path)
		}
		listed[e.Path] = true
	}
	for n := range byName {
		if n != ManifestName && !listed[n] {
			return fmt.Errorf("%q is in the ZIP but not in the manifest", n)
		}
	}
	if !listed[DBName] {
		return errors.New("backup has no app.db")
	}

	created, err := prepareDest(dest)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			cleanDest(dest, created)
		}
	}()
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, e := range m.Files {
		if err = extract(root, byName[e.Path], e); err != nil {
			return err
		}
	}
	if err = store.QuickCheck(filepath.Join(dest, DBName)); err != nil {
		return fmt.Errorf("restored database failed its integrity check: %w", err)
	}
	return nil
}

// prepareDest accepts a missing or empty directory; created reports whether this call made it.
func prepareDest(dest string) (created bool, err error) {
	ents, err := os.ReadDir(dest)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return true, os.MkdirAll(dest, 0o755)
	case err != nil:
		return false, err
	case len(ents) > 0:
		return false, fmt.Errorf("%s is not empty; restore only writes into a new or empty folder", dest)
	}
	return false, nil
}

func cleanDest(dest string, created bool) {
	if created {
		os.RemoveAll(dest)
		return
	}
	ents, _ := os.ReadDir(dest)
	for _, e := range ents {
		os.RemoveAll(filepath.Join(dest, e.Name()))
	}
}

func extract(root *os.Root, f *zip.File, e Entry) error {
	rel := filepath.FromSlash(e.Path)
	if dir := filepath.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	h := sha256.New()
	// Read one byte past the declared size so a bomb or a lying header is caught without writing it all.
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(rc, e.Size+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("restoring %s: %w", e.Path, err)
	}
	if n != e.Size || hex.EncodeToString(h.Sum(nil)) != e.SHA256 {
		return fmt.Errorf("%s does not match the manifest (damaged or edited)", e.Path)
	}
	return nil
}
