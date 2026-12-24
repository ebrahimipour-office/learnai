package httpserver_test

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"learninghub/internal/domain"
	"learninghub/internal/httpserver"
	"learninghub/internal/i18n"
	"learninghub/internal/jobs"
)

// T23.1 / AC-7: the PRD 5.4 routes are unregistered in server mode (the mux's own 404) and still there otherwise.
func TestServerModeClosesUnsafeRoutes(t *testing.T) {
	routes := []struct{ method, path string }{
		{"POST", "/files/x/open"}, {"POST", "/settings/adapter"}, {"POST", "/settings/skills/s/upgrade"},
		{"GET", "/sync"}, {"POST", "/sync/scan"}, {"POST", "/sync/1/apply"},
		{"POST", "/topics/x/jobs/drills"}, {"POST", "/topics/x/drills/d"},
	}
	for _, server := range []bool{false, true} {
		e := newEnv(t, func(s *httpserver.Settings) { s.Server = server })
		for _, rt := range routes {
			form := url.Values{"csrf_token": {e.sm.CSRFToken()}}
			req := httptest.NewRequest(rt.method, rt.path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", "http://127.0.0.1:8787")
			rec := e.do(req)
			closed := rec.Code == http.StatusNotFound && rec.Body.String() == "404 page not found\n"
			// These handlers answer 404 for an unknown id too, so "still open" is only checkable on the rest.
			ambiguous := rt.path == "/files/x/open" || strings.HasPrefix(rt.path, "/topics/x/")
			if closed != server && (server || !ambiguous) {
				t.Errorf("server=%v %s %s: closed=%v (status %d)", server, rt.method, rt.path, closed, rec.Code)
			}
		}
		body := e.do(httptest.NewRequest("GET", "/settings", nil)).Body.String()
		if strings.Contains(body, `href="/sync"`) == server {
			t.Errorf("server=%v: sync nav link presence wrong", server)
		}
		// T23.8: first-run step 1 points at the key page, not the local tool check.
		body = e.do(httptest.NewRequest("GET", "/topics", nil)).Body.String()
		if !strings.Contains(body, `id="first-h"`) || strings.Contains(body, `action="/settings/doctor"`) == server || strings.Contains(body, `href="/settings/ai"`) != server {
			t.Errorf("server=%v: first-run AI step wrong", server)
		}
	}
}

func TestServerModeHostAndOrigin(t *testing.T) {
	sm, _ := httpserver.NewSecurityManager("127.0.0.1:8787")
	sm.PublicOrigin = "https://hub.example.org"
	h := sm.SecurityMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	do := func(method, host, remote string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/topics", nil)
		req.Host, req.RemoteAddr = host, remote
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := do("GET", "hub.example.org", "127.0.0.1:5000", nil); rec.Code != 200 || rec.Header().Get("Strict-Transport-Security") == "" {
		t.Errorf("public host: %d, HSTS %q", rec.Code, rec.Header().Get("Strict-Transport-Security"))
	}
	if rec := do("GET", "127.0.0.1:8787", "127.0.0.1:5000", nil); rec.Code != 403 {
		t.Errorf("loopback Host in server mode: %d, want 403", rec.Code)
	}
	fwd := map[string]string{"X-Forwarded-Host": "hub.example.org"}
	if rec := do("GET", "127.0.0.1:8787", "127.0.0.1:5000", fwd); rec.Code != 200 {
		t.Errorf("forwarded host from the proxy: %d, want 200", rec.Code)
	}
	if rec := do("GET", "127.0.0.1:8787", "203.0.113.9:5000", fwd); rec.Code != 403 {
		t.Errorf("forwarded host from a non-loopback peer: %d, want 403", rec.Code)
	}
	post := func(origin string) int {
		return do("POST", "hub.example.org", "127.0.0.1:5000", map[string]string{"Origin": origin, "X-CSRF-Token": sm.CSRFToken()}).Code
	}
	if c := post("https://hub.example.org"); c != 200 {
		t.Errorf("public Origin: %d, want 200", c)
	}
	if c := post("http://127.0.0.1:8787"); c != 403 {
		t.Errorf("loopback Origin in server mode: %d, want 403", c)
	}
}

// FR-27, FR-29: a server user sets their own token budget (above the config value too) and sees their storage.
func TestServerBudgetAndStorage(t *testing.T) {
	used := int64(100 << 20)
	e := newEnv(t, func(s *httpserver.Settings) {
		s.Server, s.TokenBudget = true, 1000
		s.Storage = func() (int64, int64) { return used, 500 << 20 }
	})
	b := e.settingsPage(false)
	if !strings.Contains(b, `name="budget" min="0" step="1" required value="1000"`) || !strings.Contains(b, `id="storage"`) || strings.Contains(b, `href="#backups"`) {
		t.Errorf("settings: want the default budget and storage without a warning\n%s", b)
	}
	for _, bad := range []string{"", "-1", "x"} {
		if rec := e.post("/settings/token-budget", url.Values{"budget": {bad}}, false); rec.Code != 422 {
			t.Errorf("budget %q: %d", bad, rec.Code)
		}
	}
	for _, v := range []string{"5000", "0"} {
		if rec := e.post("/settings/token-budget", url.Values{"budget": {v}}, false); rec.Code != 303 {
			t.Fatalf("budget %s: %d", v, rec.Code)
		}
		if b := e.settingsPage(false); !strings.Contains(b, `required value="`+v+`"`) {
			t.Errorf("budget %s not shown", v)
		}
	}
	used = 400 << 20
	if b := e.settingsPage(false); !strings.Contains(b, `href="#backups"`) {
		t.Error("no notice at 80%")
	}
	local := newEnv(t)
	if rec := local.post("/settings/token-budget", url.Values{"budget": {"1"}}, false); rec.Code != 404 {
		t.Errorf("local mode: %d, want 404", rec.Code)
	}
	if b := local.settingsPage(false); strings.Contains(b, `id="storage"`) || strings.Contains(b, `name="budget"`) {
		t.Error("local mode shows server settings")
	}
}

// A full quota is explained where the work was asked for, not reported as an internal error.
func TestFullQuotaMessages(t *testing.T) {
	full := func() error { return domain.ErrQuota }
	envRunner = func(r *jobs.Runner) { r.Admit = full }
	defer func() { envRunner = nil }()
	e := newEnv(t)
	e.seedTopics()
	want := i18n.T("fa", "editor.err.quota")
	for path, form := range map[string]url.Values{
		"/topics/1/jobs/lesson":  {},
		"/roadmaps/1/jobs/batch": {"kind": {"lesson"}, "confirm": {"1"}},
	} {
		if rec := e.post(path, form, true); rec.Code != 422 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %.200s", path, rec.Code, rec.Body)
		}
	}
}

// CR-135: a server user has no access to the host's disk, so no page names its folders or a shell command.
func TestServerModeHidesHostPaths(t *testing.T) {
	for _, server := range []bool{false, true} {
		e := newEnv(t, func(s *httpserver.Settings) { s.Server = server })
		e.exerciseSet()
		for _, path := range []string{"/settings", "/topics/1/answers"} {
			body := html.UnescapeString(e.get(path).Body.String())
			if strings.Contains(body, e.root.BaseDir()) == server {
				t.Errorf("server=%v: %s shows the data folder: want %v", server, path, !server)
			}
		}
	}
}
