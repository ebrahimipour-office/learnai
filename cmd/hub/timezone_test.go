package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"learninghub/internal/accounts"
	"learninghub/internal/httpserver"
)

func zoneServer(t *testing.T) (*manager, *accounts.Store, http.Handler) {
	m, acc := serverManager(t)
	return m, acc, httpserver.Wrap("", m.sm, m).Handler
}

// T24.10: two users on one server each see their own clock and their own day.
func TestTimezonePerUser(t *testing.T) {
	m, acc, h := zoneServer(t)
	at := time.Date(2026, 1, 15, 21, 0, 0, 0, time.UTC)
	want := map[string]string{"Asia/Tehran": "2026-01-16 00:30", "America/New_York": "2026-01-15 16:00"}
	for zone, shown := range want {
		email := strings.ToLower(zone[:4]) + "@x.org"
		id := addUser(t, acc, email)
		c := signIn(t, h, acc, email)
		c.do("POST", "/settings/ui-language", url.Values{"ui_language": {"en"}})
		has(t, "a page before a zone is stored", c.page("/settings"), " data-ask-zone")
		if w := c.do("POST", "/settings/timezone", url.Values{"timezone": {zone}, "auto": {"1"}}); w.Code != 204 {
			t.Fatalf("%s: %d %s", zone, w.Code, w.Body)
		}
		// the browser of another device never replaces the stored zone
		if w := c.do("POST", "/settings/timezone", url.Values{"timezone": {"Asia/Tokyo"}, "auto": {"1"}}); w.Code != 204 {
			t.Fatal(w.Code)
		}
		tn, err := m.get(id, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tn.db.Writer().Exec(`INSERT INTO meta (key, value) VALUES ('privacy_ack', ?)`, at.Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
		p := c.page("/settings")
		has(t, zone, p, shown, `value="`+zone+`"`)
		lacks(t, zone, p, "data-ask-zone")

		if w := c.do("POST", "/settings/timezone", url.Values{"timezone": {"Asia/Tokyo"}}); w.Code != 303 {
			t.Fatal(w.Code)
		}
		has(t, "after a change", c.page("/settings"), "2026-01-16 06:00")
	}
}

// Unknown names, and the two that Go accepts but that name no zone, change nothing.
func TestTimezoneInvalid(t *testing.T) {
	_, acc, h := zoneServer(t)
	addUser(t, acc, "a@x.org")
	c := signIn(t, h, acc, "a@x.org")
	c.do("POST", "/settings/timezone", url.Values{"timezone": {"Asia/Tehran"}})
	for _, bad := range []string{"", "Local", "Asia/Nowhere", "../../etc/passwd", "+03:30", strings.Repeat("a", 5000)} {
		for _, auto := range []string{"", "1"} {
			if w := c.do("POST", "/settings/timezone", url.Values{"timezone": {bad}, "auto": {auto}}); w.Code != 422 {
				t.Errorf("%.20q auto=%q: %d", bad, auto, w.Code)
			}
		}
	}
	has(t, "settings", c.page("/settings"), `value="Asia/Tehran"`)
}

// The token budget is spent per day of the user: the same job, finished between the two midnights, counts
// for one user and not for the other.
func TestTokenBudgetDayPerUser(t *testing.T) {
	m, acc, h := zoneServer(t)
	if err := acc.SetMasterKey(make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	// 26 hours apart, so their days never start at the same moment.
	now := time.Now()
	start := func(zone string) time.Time {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		y, mo, d := now.In(loc).Date()
		return time.Date(y, mo, d, 0, 0, 0, 0, loc)
	}
	early, late := "Etc/GMT+12", "Pacific/Kiritimati"
	if start(early).After(start(late)) {
		early, late = late, early
	}
	finished := start(early).Add(start(late).Sub(start(early)) / 2).UTC().Format("2006-01-02T15:04:05.000Z")
	for zone, want := range map[string]bool{early: true, late: false} {
		email := map[bool]string{true: "a@x.org", false: "b@x.org"}[want]
		id := addUser(t, acc, email)
		if err := acc.SaveKey(id, "sk-ant-test"); err != nil {
			t.Fatal(err)
		}
		c := signIn(t, h, acc, email)
		c.do("POST", "/settings/timezone", url.Values{"timezone": {zone}})
		c.do("POST", "/settings/token-budget", url.Values{"budget": {"10"}})
		tn, err := m.get(id, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tn.db.Writer().Exec(`INSERT INTO jobs (kind, scope_key, status, usage, finished_at) VALUES ('lesson', 'x', 'succeeded', '{"input_tokens":50,"output_tokens":0}', ?)`, finished); err != nil {
			t.Fatal(err)
		}
		if got := tn.runner.OverBudget(context.Background()); got != want {
			t.Errorf("%s: over budget = %v, want %v", zone, got, want)
		}
	}
}
