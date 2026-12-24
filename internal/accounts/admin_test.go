package accounts

import (
	"errors"
	"sync"
	"testing"
	"time"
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
		if a, err := s.Audit(false); err != nil || len(a) != rows {
			t.Fatalf("%s: %d audit rows, want %d (%v)", what, len(a), rows, err)
		}
	}

	id, first, err := s.AdminInvite(1, "u@x.org", 0, true)
	check("invite", err, nil)
	if a, _ := s.Audit(false); a[0].Action != "invite" || a[0].ActorMail != "boss@x.org" || a[0].TargetMail != "u@x.org" || !a[0].LinkShown {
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
	if a, _ := s.Audit(false); a[0].TargetMail != "" || a[0].Target != id {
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

// FR-82: one row per page and hour, listed apart from the actions, which many views must not push out.
func TestRecordView(t *testing.T) {
	s, now := open(t)
	newUser(t, s, "boss@x.org", "correct-horse") // id 1
	newUser(t, s, "u@x.org", "correct-horse")    // id 2
	if err := s.AdminSetDisabled(1, 2, false); err != nil {
		t.Fatal(err)
	}
	rows := func(what string, want int) []AuditRow {
		t.Helper()
		a, err := s.Audit(true)
		if err != nil || len(a) != want {
			t.Fatalf("%s: %d views, want %d (%v)", what, len(a), want, err)
		}
		return a
	}
	view := func(actor, target, course, topic int64) {
		t.Helper()
		if err := s.RecordView(actor, target, course, topic); err != nil {
			t.Fatal(err)
		}
	}
	view(1, 2, 3, 4)
	if r := rows("first", 1)[0]; r.Action != "view" || r.ActorMail != "boss@x.org" || r.TargetMail != "u@x.org" || r.Course != 3 || r.Topic != 4 || r.LinkShown || !r.At.Equal(*now) {
		t.Errorf("row: %+v", r)
	}
	*now = now.Add(time.Hour - time.Second)
	view(1, 2, 3, 4)
	rows("again within the hour", 1)
	*now = now.Add(time.Second)
	view(1, 2, 3, 4)
	rows("an hour later", 2)
	for i, p := range [][4]int64{{1, 2, 0, 0}, {1, 2, 3, 0}, {1, 2, 3, 5}, {1, 2, 4, 4}, {1, 1, 3, 4}, {2, 2, 3, 4}} {
		view(p[0], p[1], p[2], p[3])
		rows("another page", 3+i)
	}

	var wg sync.WaitGroup // the tabs of a restored browser window
	for range 8 {
		wg.Go(func() {
			if err := s.RecordView(1, 2, 9, 9); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	rows("opened together", 9)

	for i := range int64(auditRows) {
		view(1, 2, 100, i+1)
	}
	if a := rows("capped", auditRows); a[0].Topic != auditRows {
		t.Errorf("newest first: %+v", a[0])
	}
	if a, err := s.Audit(false); err != nil || len(a) != 1 || a[0].Action != "enable" {
		t.Errorf("actions: %+v %v", a, err)
	}

	*now = now.AddDate(1, 0, 1)
	view(1, 2, 3, 4)
	var n int
	if s.db.QueryRow(`SELECT count(*) FROM audit`).Scan(&n); n != 1 {
		t.Errorf("%d rows stored after a year, want 1", n)
	}

	s.db.Exec(`DROP TABLE audit`)
	if s.RecordView(1, 2, 3, 4) == nil { // FR-83 rests on this
		t.Error("a view that was not recorded reported success")
	}
}
