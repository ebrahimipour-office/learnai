package archive

import (
	"archive/zip"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"learninghub/internal/store"
)

const maxManifest = 64 << 20

var (
	// ErrTooLarge reports that a backup's declared unpacked size exceeds the allowed limit (FR-58).
	ErrTooLarge = errors.New("backup exceeds the allowed size")
	// ErrUnsafeDB reports that an untrusted backup database failed safety checks (FR-60).
	ErrUnsafeDB = errors.New("backup database is not safe to import")
)

// RestoreOptions tightens Restore for an untrusted upload (server mode, FR-58..FR-61).
type RestoreOptions struct {
	MaxUnpacked int64 // 0 = no limit; checked against the manifest before writing anything
	SkipSkills  bool  // ignore .agent/ and skills/ entries (the server installs its own)
	Untrusted   bool  // refuse triggers/views in app.db, interrupt active jobs, drop local AI settings
}

// isSkill reports whether a ZIP entry is AI prompt text: .agent/, or skills/ in older ZIPs (FR-61, CR-127).
func isSkill(n string) bool {
	return strings.HasPrefix(n, ".agent/") || strings.HasPrefix(n, "skills/")
}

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
func Restore(zipPath, dest string) error {
	return RestoreWith(zipPath, dest, RestoreOptions{})
}

// RestoreWith is Restore with extra checks for untrusted uploads (server mode).
func RestoreWith(zipPath, dest string, opts RestoreOptions) (err error) {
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
	var total int64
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
		case e.Size < 0:
			return fmt.Errorf("%s has a negative size", e.Path)
		}
		listed[e.Path] = true
		if opts.SkipSkills && isSkill(e.Path) {
			continue
		}
		if e.Size > math.MaxInt64-total {
			return ErrTooLarge
		}
		total += e.Size
		if opts.MaxUnpacked > 0 && total > opts.MaxUnpacked {
			return fmt.Errorf("%w: manifest declares more than %d bytes", ErrTooLarge, opts.MaxUnpacked)
		}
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
		if opts.SkipSkills && isSkill(e.Path) {
			continue
		}
		if err = extract(root, byName[e.Path], e); err != nil {
			return err
		}
	}
	dbPath := filepath.Join(dest, DBName)
	if err = store.QuickCheck(dbPath); err != nil {
		return fmt.Errorf("restored database failed its integrity check: %w", err)
	}
	if opts.Untrusted {
		if err = sanitizeDB(dbPath); err != nil {
			return err
		}
	}
	return nil
}

func sqliteDSN(absPath, query string) string {
	escaped := strings.NewReplacer("%", "%25", "#", "%23", "?", "%3f").Replace(filepath.ToSlash(absPath))
	return "file:" + escaped + "?" + query
}

// sanitizeDB inspects an untrusted app.db before any migration can run on it (FR-60):
// refuses unexpected schema versions, triggers and views, marks active jobs interrupted,
// and drops local-only AI settings.
func sanitizeDB(dbPath string) error {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return err
	}
	ro, err := sql.Open("sqlite", sqliteDSN(absPath, "mode=ro&_pragma=busy_timeout(5000)"))
	if err != nil {
		return err
	}
	ro.SetMaxOpenConns(1)
	var ver int
	if err := ro.QueryRow(`PRAGMA user_version;`).Scan(&ver); err != nil {
		ro.Close()
		return fmt.Errorf("%w: reading user_version: %v", ErrUnsafeDB, err)
	}
	if ver < 1 || ver > store.SchemaVersion() {
		ro.Close()
		return fmt.Errorf("%w: schema v%d is outside 1..%d", ErrUnsafeDB, ver, store.SchemaVersion())
	}
	var bad string
	err = ro.QueryRow(`SELECT type FROM sqlite_master WHERE type IN ('trigger', 'view') LIMIT 1`).Scan(&bad)
	ro.Close()
	if err == nil {
		return fmt.Errorf("%w: contains a %s", ErrUnsafeDB, bad)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: inspecting schema: %v", ErrUnsafeDB, err)
	}

	rw, err := sql.Open("sqlite", sqliteDSN(absPath, "_pragma=trusted_schema(0)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"))
	if err != nil {
		return err
	}
	defer rw.Close()
	rw.SetMaxOpenConns(1)
	if _, err := rw.Exec(`UPDATE jobs
		SET status = 'failed', error_code = 'interrupted', error_message = 'interrupted on import',
		    finished_at = strftime('%Y-%m-%dT%H:%M:%fZ','now'), commit_journal = NULL, cancel_requested = 0
		WHERE status IN ('queued', 'running')`); err != nil {
		return fmt.Errorf("%w: clearing active jobs: %v", ErrUnsafeDB, err)
	}
	var hasNotBefore bool
	rows, err := rw.Query(`PRAGMA table_info(jobs)`)
	if err != nil {
		return fmt.Errorf("%w: reading jobs columns: %v", ErrUnsafeDB, err)
	}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err == nil && name == "not_before" {
			hasNotBefore = true
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("%w: reading jobs columns: %v", ErrUnsafeDB, err)
	}
	if hasNotBefore {
		if _, err := rw.Exec(`UPDATE jobs SET not_before = NULL WHERE status = 'failed' AND error_code = 'interrupted' AND not_before IS NOT NULL`); err != nil {
			return fmt.Errorf("%w: clearing retry time: %v", ErrUnsafeDB, err)
		}
	}
	if _, err := rw.Exec(`DELETE FROM meta WHERE key = 'adapter_kind' OR key LIKE 'adapter_model:%'`); err != nil {
		return fmt.Errorf("%w: dropping local settings: %v", ErrUnsafeDB, err)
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
	// The editor shows a history file's time (T26.3); a wrong one is no reason to fail the restore.
	_ = root.Chtimes(rel, f.Modified, f.Modified)
	return nil
}
