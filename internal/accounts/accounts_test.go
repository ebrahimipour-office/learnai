package accounts

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func open(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	return s, &now
}

func newUser(t *testing.T, s *Store, email, pw string) {
	t.Helper()
	inv, err := s.AddUser(email, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RedeemInvite(inv, pw); err != nil {
		t.Fatal(err)
	}
}

func TestInviteIsSingleUseAndExpires(t *testing.T) {
	s, now := open(t)
	inv, _ := s.AddUser("A@x.org", 0)
	if _, err := s.AddUser("a@x.org", 0); !errors.Is(err, ErrExists) {
		t.Errorf("duplicate email (case): %v", err)
	}
	if err := s.RedeemInvite(inv, "short"); !errors.Is(err, ErrPassword) {
		t.Errorf("short password: %v", err)
	}
	if err := s.RedeemInvite(inv, "long-enough-pw"); err != nil {
		t.Fatal(err)
	}
	if err := s.RedeemInvite(inv, "another-long-pw"); !errors.Is(err, ErrInvite) {
		t.Errorf("second use: %v", err)
	}
	inv2, _ := s.ResetPassword("a@x.org")
	*now = now.Add(InviteTTL + time.Second)
	if s.InviteValid(inv2) || !errors.Is(s.RedeemInvite(inv2, "long-enough-pw"), ErrInvite) {
		t.Error("expired invite redeemed")
	}
}

func TestLoginThrottleAndNoEnumeration(t *testing.T) {
	s, now := open(t)
	newUser(t, s, "a@x.org", "correct-horse")
	for i := 0; i < emailFails; i++ {
		_, _, err := s.Login("a@x.org", "wrong", "1.1.1.1")
		if !errors.Is(err, ErrBadLogin) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, _, err := s.Login("a@x.org", "correct-horse", "2.2.2.2"); !errors.Is(err, ErrThrottled) {
		t.Errorf("the right password during a throttle: %v", err)
	}
	*now = now.Add(failWindow + time.Second)
	if _, _, err := s.Login("a@x.org", "correct-horse", "2.2.2.2"); err != nil {
		t.Errorf("after the window: %v", err)
	}
	_, _, e1 := s.Login("nobody@x.org", "whatever-long", "3.3.3.3")
	_, _, e2 := s.Login("a@x.org", "whatever-long", "3.3.3.3")
	if e1 != e2 {
		t.Errorf("unknown email %v vs wrong password %v", e1, e2)
	}
	for i := 0; i < ipFails; i++ {
		s.Login("u"+string(rune('a'+i))+"@x.org", "x", "9.9.9.9")
	}
	if _, _, err := s.Login("a@x.org", "correct-horse", "9.9.9.9"); !errors.Is(err, ErrThrottled) {
		t.Errorf("per-IP limit: %v", err)
	}
}

func TestSessionExpiryDisableAndPasswordChange(t *testing.T) {
	s, now := open(t)
	newUser(t, s, "a@x.org", "correct-horse")
	tok, sess, err := s.Login("a@x.org", "correct-horse", "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := s.Lookup(tok); !ok || got != sess {
		t.Fatalf("lookup: %v %v", got, ok)
	}
	// Idle expiry: used every 10 days it lives, until the 30-day absolute limit.
	for i := 0; i < 2; i++ {
		*now = now.Add(10 * 24 * time.Hour)
		if _, ok := s.Lookup(tok); !ok {
			t.Fatalf("active session expired at day %d", (i+1)*10)
		}
	}
	*now = now.Add(11 * 24 * time.Hour) // day 31 > 30 absolute
	if _, ok := s.Lookup(tok); ok {
		t.Error("session lived past the absolute limit")
	}

	tok1, _, _ := s.Login("a@x.org", "correct-horse", "1.1.1.1")
	tok2, _, _ := s.Login("a@x.org", "correct-horse", "1.1.1.1")
	*now = now.Add(15 * 24 * time.Hour)
	if _, ok := s.Lookup(tok1); ok {
		t.Error("idle session lived past 14 days")
	}
	tok3, _, _ := s.Login("a@x.org", "correct-horse", "1.1.1.1")
	u, _ := s.List()
	if _, _, err := s.ChangePassword(u[0].ID, "wrong", "new-long-password"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("wrong current password: %v", err)
	}
	ntok, _, err := s.ChangePassword(u[0].ID, "correct-horse", "new-long-password")
	if err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{tok2, tok3} {
		if _, ok := s.Lookup(old); ok {
			t.Error("a session survived the password change")
		}
	}
	if _, ok := s.Lookup(ntok); !ok {
		t.Error("the rotated session is not valid")
	}
	if err := s.SetDisabled("a@x.org", true); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Lookup(ntok); ok {
		t.Error("disable left a session alive")
	}
	if _, _, err := s.Login("a@x.org", "new-long-password", "1.1.1.1"); !errors.Is(err, ErrBadLogin) {
		t.Errorf("disabled user signed in: %v", err)
	}
	if _, err := s.Delete("a@x.org"); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.List(); len(l) != 0 {
		t.Errorf("after delete: %v", l)
	}
}

// CR-95: a new id is above every live id and above floor (the highest user folder on disk).
func TestAddUserIDFloor(t *testing.T) {
	s, _ := open(t)
	id := func(email string) int64 {
		t.Helper()
		us, _ := s.List()
		for _, u := range us {
			if u.Email == email {
				return u.ID
			}
		}
		t.Fatalf("%s not found", email)
		return 0
	}
	if _, err := s.AddUser("a@x.org", 7); err != nil {
		t.Fatal(err)
	}
	if got := id("a@x.org"); got != 8 {
		t.Errorf("first id with floor 7: %d, want 8", got)
	}
	s.AddUser("b@x.org", 0)
	if got := id("b@x.org"); got != 9 {
		t.Errorf("id after 8 with floor 0: %d, want 9", got)
	}
	s.Delete("b@x.org")
	s.AddUser("c@x.org", 9) // b's folder still on disk
	if got := id("c@x.org"); got != 10 {
		t.Errorf("deleted user's id reused: %d, want 10", got)
	}
}

// CR-101: wrong current passwords are throttled per user, like failed logins.
func TestChangePasswordThrottle(t *testing.T) {
	s, now := open(t)
	newUser(t, s, "a@x.org", "right-password")
	us, _ := s.List()
	id := us[0].ID
	for i := 0; i < 5; i++ {
		if _, _, err := s.ChangePassword(id, "wrong-password", "new-password-1"); !errors.Is(err, ErrBadLogin) {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	if _, _, err := s.ChangePassword(id, "right-password", "new-password-1"); !errors.Is(err, ErrThrottled) {
		t.Fatalf("6th attempt with the right password: %v, want ErrThrottled", err)
	}
	*now = now.Add(failWindow + time.Second)
	if _, _, err := s.ChangePassword(id, "right-password", "new-password-1"); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

// CR-104: a deletion is recorded for good and its id is never used again, even with the folder gone.
func TestDeletedIDsAreRecorded(t *testing.T) {
	s, _ := open(t)
	s.AddUser("a@x.org", 0)
	s.AddUser("b@x.org", 0)
	id, err := s.Delete("b@x.org")
	if err != nil {
		t.Fatal(err)
	}
	if gone, err := s.Deleted(); err != nil || len(gone) != 1 || !gone[id] {
		t.Errorf("deleted = %v %v, want %d", gone, err, id)
	}
	s.AddUser("c@x.org", 0)
	if us, _ := s.List(); us[len(us)-1].ID != id+1 {
		t.Errorf("new id %d, want %d", us[len(us)-1].ID, id+1)
	}
}

// CR-105: a new link ends the earlier ones, and redeeming one ends them all.
func TestOnlyNewestInviteWorks(t *testing.T) {
	s, _ := open(t)
	first, _ := s.AddUser("a@x.org", 0)
	second, err := s.ResetPassword("a@x.org")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RedeemInvite(first, "long-enough-pw"); !errors.Is(err, ErrInvite) {
		t.Errorf("older link: %v", err)
	}
	// Two links from before the fix.
	if _, err := s.db.Exec(`INSERT INTO invites(token_hash, user_id, expires) SELECT ?, user_id, expires FROM invites`, hashID("old")); err != nil {
		t.Fatal(err)
	}
	if err := s.RedeemInvite(second, "long-enough-pw"); err != nil {
		t.Fatal(err)
	}
	if s.InviteValid("old") {
		t.Error("another link of the user survived")
	}
}

// CR-106: parallel guesses cannot pass the limit together.
func TestThrottleHoldsInParallel(t *testing.T) {
	s, now := open(t)
	newUser(t, s, "a@x.org", "correct-horse")
	us, _ := s.List()
	for name, try := range map[string]func(i int) error{
		"login": func(i int) error {
			_, _, err := s.Login("a@x.org", "wrong", fmt.Sprintf("1.1.1.%d", i))
			return err
		},
		"change password": func(int) error {
			_, _, err := s.ChangePassword(us[0].ID, "wrong", "new-long-password")
			return err
		},
	} {
		errs := make(chan error, 40)
		for i := range cap(errs) {
			go func() { errs <- try(i) }()
		}
		bad, throttled := 0, 0
		for range cap(errs) {
			switch err := <-errs; {
			case errors.Is(err, ErrBadLogin):
				bad++
			case errors.Is(err, ErrThrottled):
				throttled++
			default:
				t.Errorf("%s: %v", name, err)
			}
		}
		if bad != emailFails || throttled != 40-emailFails {
			t.Errorf("%s: %d checked, %d throttled", name, bad, throttled)
		}
	}
	*now = now.Add(failWindow + time.Second)
	if _, _, err := s.Login("a@x.org", "correct-horse", "2.2.2.2"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM failures`).Scan(&n); err != nil || n != 0 {
		t.Errorf("failure rows after a good login: %d %v", n, err)
	}
}

// CR-111: accounts.db and its backups are readable by the owner only.
func TestFileModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix modes")
	}
	dir := t.TempDir()
	old := filepath.Join(dir, "old.db")
	if err := os.WriteFile(old, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{old, filepath.Join(dir, "new.db")} {
		s, err := Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if err := s.Backup(p+".backup", 7, time.Now()); err != nil {
			t.Fatal(err)
		}
		files, _ := filepath.Glob(p + ".backup/*.db")
		if len(files) != 1 {
			t.Fatalf("backups: %v", files)
		}
		for _, f := range []string{p, p + "-wal", files[0]} {
			if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("%s: %v %v", f, fi, err)
			}
		}
	}
}

// The operator's per-user storage limit wins over the config value until it is set back to 0.
func TestQuota(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetQuota("a@x.org", 5); !errors.Is(err, ErrNoUser) {
		t.Fatalf("unknown user: %v", err)
	}
	if _, err := st.AddUser("a@x.org", 0); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ set, want int64 }{{2000, 2000}, {3000, 3000}, {0, 500}} {
		if err := st.SetQuota("a@x.org", c.set); err != nil {
			t.Fatal(err)
		}
		if got := st.Quota(1, 500); got != c.want {
			t.Errorf("after SetQuota(%d): %d, want %d", c.set, got, c.want)
		}
	}
}
