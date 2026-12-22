package accounts

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"learninghub/internal/store"
)

// Ping reports whether the database answers (/healthz, FR-26).
func (s *Store) Ping() error { return s.db.Ping() }

// Backup writes dir/accounts-YYYY-MM-DD.db once a day and keeps the newest keep files (FR-25).
// The file holds only ciphertext of API keys; the master key is never in it.
func (s *Store) Backup(dir string, keep int, now time.Time) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	final := filepath.Join(dir, "accounts-"+now.UTC().Format("2006-01-02")+".db")
	if fi, err := os.Stat(final); err == nil && fi.Size() > 0 {
		return nil
	}
	if err := s.snapshot(final); err != nil {
		return err
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range ents {
		if n := e.Name(); strings.HasPrefix(n, "accounts-") && strings.HasSuffix(n, ".db") {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	for _, n := range names[:max(0, len(names)-max(keep, 1))] {
		_ = os.Remove(filepath.Join(dir, n))
	}
	return nil
}

// snapshot writes a checked copy of the database to final, replacing an older copy only when complete.
func (s *Store) snapshot(final string) error {
	tmp := final + ".tmp"
	_ = os.Remove(tmp) // VACUUM INTO refuses an existing file
	_, err := s.db.Exec(`VACUUM INTO ?`, tmp)
	if err == nil {
		err = os.Chmod(tmp, 0o600) // CR-111
	}
	if err == nil {
		err = store.QuickCheck(tmp)
	}
	if err == nil {
		err = os.Rename(tmp, final)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("backing up accounts.db: %w", err)
	}
	return nil
}
