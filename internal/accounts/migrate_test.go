package accounts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// phase1 makes an accounts.db as Phase 1 left it (no version, no quotas table) with one user, session and key.
func phase1(t *testing.T) (path, session string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "accounts.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.SetMasterKey(mk(1))
	newUser(t, s, "a@x.org", "password-one")
	if session, _, err = s.Login("a@x.org", "password-one", "ip"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveKey(1, "sk-ant-SECRET1234"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE quotas; DROP TABLE audit; ALTER TABLE users DROP COLUMN admin; ALTER TABLE users DROP COLUMN seen; PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	return path, session
}

func backups(path string) []string {
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".app", "backup", "*"))
	return files
}

// checkIntact fails unless the phase1 user can still sign in, stay signed in and use the key.
func checkIntact(t *testing.T, s *Store, session string) {
	t.Helper()
	s.SetMasterKey(mk(1))
	if ss, ok := s.Lookup(session); !ok || ss.UserID != 1 {
		t.Errorf("session lost: %+v %v", ss, ok)
	}
	if k, err := s.Key(1); err != nil || k != "sk-ant-SECRET1234" {
		t.Errorf("key lost: %q %v", k, err)
	}
	if _, _, err := s.Login("a@x.org", "password-one", "ip"); err != nil {
		t.Errorf("login: %v", err)
	}
}

// AC-22: a Phase 1 accounts.db opens with users, sessions and keys intact, and is saved first.
func TestMigratePhase1(t *testing.T) {
	path, session := phase1(t)
	if b := backups(path); len(b) != 0 {
		t.Fatalf("a new database was backed up: %v", b)
	}
	for range 2 { // the second start finds nothing to do
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if v, err := version(s.db); err != nil || v != len(migrations) {
			t.Fatalf("version %d, %v", v, err)
		}
		checkIntact(t, s, session)
		if err := s.SetQuota("a@x.org", 5); err != nil {
			t.Errorf("quotas table missing: %v", err)
		}
		if us, err := s.List(); err != nil || len(us) != 1 || us[0].Admin || us[0].Seen.IsZero() || us[0].Key != "valid" {
			t.Errorf("list: %+v %v", us, err)
		}
		s.Close()
	}
	b := backups(path)
	if len(b) != 1 || filepath.Base(b[0]) != "pre-migrate-accounts-v0.db" {
		t.Fatalf("backups: %v", b)
	}
	s, err := Open(b[0]) // the saved copy is itself a usable Phase 1 database
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	checkIntact(t, s, session)
}

func TestMigrateRefusesNewerSchema(t *testing.T) {
	path, _ := phase1(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.db.Exec(`PRAGMA user_version = 99`)
	s.Close()
	if s, err := Open(path); err == nil || !strings.Contains(err.Error(), "newer") {
		if err == nil {
			s.Close()
		}
		t.Fatalf("newer schema: %v", err)
	}
}

// A failing step leaves the old version and data, so the previous build still works.
func TestMigrateFailureRollsBack(t *testing.T) {
	path, session := phase1(t)
	released := migrations
	defer func() { migrations = released }()
	migrations = append(released[:len(released):len(released)], `DELETE FROM users; bogus`)
	if s, err := Open(path); err == nil {
		s.Close()
		t.Fatal("broken migration accepted")
	}
	if fi, err := os.Stat(backups(path)[0]); err != nil || fi.Size() == 0 {
		t.Fatalf("no backup: %v", err)
	}
	migrations = released
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	checkIntact(t, s, session)
}
