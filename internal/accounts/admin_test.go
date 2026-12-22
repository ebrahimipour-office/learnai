package accounts

import (
	"errors"
	"testing"
)

// AC-14: a done action leaves one audit row, a refused one none; rows last a year.
func TestAdminActionsAreAudited(t *testing.T) {
	s, now := open(t)
	newUser(t, s, "boss@x.org", "correct-horse") // id 1
	if err := s.SetAdmin("boss@x.org", true); err != nil {
		t.Fatal(err)
	}
	cookie, _, _ := s.Login("boss@x.org", "correct-horse", "ip")
	if ss, ok := s.Lookup(cookie); !ok || !ss.Admin {
		t.Fatalf("admin session: %+v", ss)
	}
	rows := 0
	check := func(what string, err, want error) {
		t.Helper()
		if want == nil {
			rows++
		}
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", what, err, want)
		}
		if a, err := s.Audit(); err != nil || len(a) != rows {
			t.Fatalf("%s: %d audit rows, want %d (%v)", what, len(a), rows, err)
		}
	}

	id, first, err := s.AdminInvite(1, "u@x.org", 0, true)
	check("invite", err, nil)
	if a, _ := s.Audit(); a[0].Action != "invite" || a[0].ActorMail != "boss@x.org" || a[0].TargetMail != "u@x.org" || !a[0].LinkShown {
		t.Errorf("row: %+v", a[0])
	}
	_, _, err = s.AdminInvite(1, "u@x.org", 0, true)
	check("invite twice", err, ErrExists)
	_, _, err = s.AdminInvite(1, "nope", 0, true)
	check("bad address", err, ErrEmail)
	_, err = s.AdminLink(1, id, "reset", false)
	check("reset without a password", err, ErrNoUser)
	second, err := s.AdminLink(1, id, "reinvite", false)
	check("reinvite", err, nil)
	if err := s.RedeemInvite(first, "password-one"); !errors.Is(err, ErrInvite) {
		t.Errorf("replaced invite: %v", err)
	}
	if err := s.RedeemInvite(second, "password-one"); err != nil {
		t.Fatal(err)
	}
	_, err = s.AdminLink(1, id, "reinvite", false)
	check("reinvite an active user", err, ErrNoUser)

	uc, _, err := s.Login("u@x.org", "password-one", "ip")
	if err != nil {
		t.Fatal(err)
	}
	reset, err := s.AdminLink(1, id, "reset", false)
	check("reset", err, nil)
	if _, ok := s.Lookup(uc); !ok {
		t.Error("an unused reset link ended the session")
	}
	if _, ok := s.InviteUser(reset); !ok {
		t.Error("reset link does not work")
	}
	check("disable self", s.AdminSetDisabled(1, 1, true), ErrSelf)
	check("disable nobody", s.AdminSetDisabled(1, 99, true), ErrNoUser)
	check("disable", s.AdminSetDisabled(1, id, true), nil)
	if _, ok := s.Lookup(uc); ok {
		t.Error("disabled user still signed in")
	}
	_, err = s.AdminLink(1, id, "reset", false)
	check("reset a disabled user", err, ErrNoUser)
	check("enable", s.AdminSetDisabled(1, id, false), nil)

	us, _ := s.List()
	if !us[1].Seen.Equal(now.Local()) || us[1].Status() != "active" || us[1].Admin { // seen outlives the session
		t.Errorf("listed: %+v", us[1])
	}
	if _, err := s.Delete("u@x.org"); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.Audit(); a[0].TargetMail != "" || a[0].Target != id {
		t.Errorf("deleted target: %+v", a[0])
	}
	s.SetAdmin("boss@x.org", false)
	if ss, ok := s.Lookup(cookie); !ok || ss.Admin {
		t.Error("the flag outlived its removal")
	}
	check("enable active", s.AdminSetDisabled(1, 1, false), nil)
	if _, ok := s.Lookup(cookie); !ok {
		t.Error("enabling an active user ended their session")
	}

	*now = now.AddDate(1, 0, 1)
	rows = 0
	check("after a year", s.AdminSetDisabled(1, 1, false), nil)
	var n int
	if s.db.QueryRow(`SELECT count(*) FROM audit`).Scan(&n); n != 1 {
		t.Errorf("%d rows stored, want the old ones gone", n)
	}
}
