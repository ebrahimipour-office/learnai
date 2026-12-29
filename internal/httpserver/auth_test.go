package httpserver_test

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"learninghub/internal/accounts"
	"learninghub/internal/httpserver"
)

const origin = "https://hub.example.org"

// signedInEnv is a server-mode app with one user (a@x.org / correct-horse).
func signedInEnv(t *testing.T) (*env, *accounts.Store) {
	t.Helper()
	acc, err := accounts.Open(filepath.Join(t.TempDir(), "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { acc.Close() })
	inv, _ := acc.AddUser("a@x.org", 0)
	if err := acc.RedeemInvite(inv, "correct-horse"); err != nil {
		t.Fatal(err)
	}
	envSM = func(sm *httpserver.SecurityManager) { sm.Accounts, sm.PublicOrigin = acc, origin }
	t.Cleanup(func() { envSM = nil })
	return newEnv(t, func(s *httpserver.Settings) { s.Server = true }), acc
}

func (e *env) getc(path, cookie string) *httptest.ResponseRecorder {
	return e.req("GET", path, cookie, nil)
}

func (e *env) req(method, path, cookie string, form url.Values, hdr ...string) *httptest.ResponseRecorder {
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	r := httptest.NewRequest(method, path, body)
	r.Host = "hub.example.org"
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", origin)
	}
	if cookie != "" {
		r.AddCookie(&http.Cookie{Name: "hub_session", Value: cookie})
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	return rec
}

var csrfRe = regexp.MustCompile(`name="csrf_token" value="([0-9a-f]+)"`)

func csrfOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	m := csrfRe.FindStringSubmatch(rec.Body.String())
	if m == nil {
		t.Fatalf("no csrf_token in page (status %d)", rec.Code)
	}
	return m[1]
}

func login(t *testing.T, e *env, pw string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	pre := csrfOf(t, e.req("GET", "/login", "", nil))
	rec := e.req("POST", "/login", "", url.Values{"csrf_token": {pre}, "email": {"a@x.org"}, "password": {pw}})
	for _, c := range rec.Result().Cookies() {
		if c.Name == "hub_session" {
			if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
				t.Errorf("cookie flags: %+v", c)
			}
			return rec, c.Value
		}
	}
	return rec, ""
}

// AC-4: without a session every non-public route sends the browser to /login (401 for htmx/JSON).
func TestServerModeRequiresSession(t *testing.T) {
	e, _ := signedInEnv(t)
	for _, p := range []string{"/topics", "/settings", "/jobs", "/review", "/files/1", "/roadmaps/new", "/account"} {
		if rec := e.getc(p, ""); rec.Code != 303 || rec.Header().Get("Location") != "/login?next="+url.QueryEscape(p) {
			t.Errorf("GET %s: %d %q", p, rec.Code, rec.Header().Get("Location"))
		}
	}
	if rec := e.req("GET", "/topics", "", nil, "HX-Request", "true"); rec.Code != 401 {
		t.Errorf("htmx: %d", rec.Code)
	}
	if rec := e.req("GET", "/topics", "", nil, "Accept", "application/json"); rec.Code != 401 {
		t.Errorf("json: %d", rec.Code)
	}
	if rec := e.getc("/topics", "forged-cookie"); rec.Code != 303 {
		t.Errorf("forged cookie: %d", rec.Code)
	}
	for _, p := range []string{"/healthz", "/login", "/static/app.css"} {
		if rec := e.getc(p, ""); rec.Code != 200 {
			t.Errorf("public %s: %d", p, rec.Code)
		}
	}
	if rec := e.req("POST", "/settings/model", "", url.Values{"csrf_token": {"x"}}); rec.Code != 303 {
		t.Errorf("POST without session: %d", rec.Code)
	}
}

func TestServerModeLoginFlow(t *testing.T) {
	e, acc := signedInEnv(t)
	if rec, c := login(t, e, "wrong-password"); c != "" || rec.Code != 422 || !strings.Contains(rec.Body.String(), `role="alert"`) {
		t.Errorf("wrong password: %d cookie=%q", rec.Code, c)
	}
	// CR-155: a failed sign-in keeps the typed address, escaped.
	pre := csrfOf(t, e.req("GET", "/login", "", nil))
	bad := e.req("POST", "/login", "", url.Values{"csrf_token": {pre}, "email": {`a"<b>@x.org`}, "password": {"wrong-password"}})
	if !strings.Contains(bad.Body.String(), `value="a&#34;&lt;b&gt;@x.org"`) {
		t.Errorf("failed login: the email is not kept: %d", bad.Code)
	}
	rec, cookie := login(t, e, "correct-horse")
	if rec.Code != 303 || cookie == "" {
		t.Fatalf("login: %d", rec.Code)
	}
	page := e.getc("/topics", cookie)
	if page.Code != 200 || !strings.Contains(page.Body.String(), `action="/logout"`) {
		t.Fatalf("topics: %d", page.Code)
	}
	tok := csrfOf(t, e.getc("/account", cookie))

	// FR-7: the process-wide token is not valid for a session; the session's own is.
	if rec := e.req("POST", "/logout", cookie, url.Values{"csrf_token": {e.sm.CSRFToken()}}); rec.Code != 403 {
		t.Errorf("process token on a session: %d", rec.Code)
	}
	// Password change: rotates the cookie and ends the old one.
	rec = e.req("POST", "/account/password", cookie, url.Values{"csrf_token": {tok}, "current": {"correct-horse"}, "password": {"brand-new-password"}})
	if rec.Code != 303 {
		t.Fatalf("change password: %d", rec.Code)
	}
	if e.getc("/topics", cookie).Code != 303 {
		t.Error("the old session survived a password change")
	}
	var fresh string
	for _, c := range rec.Result().Cookies() {
		fresh = c.Value
	}
	if e.getc("/topics", fresh).Code != 200 {
		t.Error("the rotated session is not valid")
	}
	ftok := csrfOf(t, e.getc("/account", fresh))
	if rec := e.req("POST", "/logout", fresh, url.Values{"csrf_token": {ftok}}); rec.Code != 303 {
		t.Fatalf("logout: %d", rec.Code)
	}
	if e.getc("/topics", fresh).Code != 303 {
		t.Error("logout left the session valid")
	}

	// Disable ends sessions; invite links are single use.
	_, c2 := login(t, e, "brand-new-password")
	if c2 == "" {
		t.Fatal("login with the new password")
	}
	acc.SetDisabled("a@x.org", true)
	if e.getc("/topics", c2).Code != 303 {
		t.Error("disable left a session alive")
	}
	inv, _ := acc.AddUser("b@x.org", 0)
	if rec := e.getc("/invite/"+inv, ""); rec.Code != 200 {
		t.Fatalf("invite page: %d", rec.Code)
	}
	form := url.Values{"csrf_token": {csrfOf(t, e.getc("/invite/"+inv, ""))}, "password": {"long-enough-password"}}
	if rec := e.req("POST", "/invite/"+inv, "", form); rec.Code != 303 {
		t.Errorf("redeem: %d", rec.Code)
	}
	if rec := e.getc("/invite/"+inv, ""); rec.Code != 404 {
		t.Errorf("used invite: %d", rec.Code)
	}
}

// CR-145: signing in returns to the page the session ended on; an answer save returns to its editor.
func TestLoginNext(t *testing.T) {
	e, _ := signedInEnv(t)
	form := url.Values{"csrf_token": {"x"}, "content": {"my text"}}
	for _, c := range []struct {
		method, path string
		form         url.Values
		want         string
	}{
		{"GET", "/topics/1/answers?v=2&x=a%26b", nil, "/login?next=" + url.QueryEscape("/topics/1/answers?v=2&x=a%26b")},
		{"POST", "/files/5/edit", form, "/login?next=" + url.QueryEscape("/files/5/edit")},
		{"POST", "/topics/1/notes", form, "/login"},
	} {
		if rec := e.req(c.method, c.path, "", c.form); rec.Code != 303 || rec.Header().Get("Location") != c.want {
			t.Errorf("%s %s: %d %q, want %q", c.method, c.path, rec.Code, rec.Header().Get("Location"), c.want)
		}
	}

	next := "/files/5/edit?a=1&b=2"
	page := e.req("GET", "/login?next="+url.QueryEscape(next), "", nil)
	field := `name="next" value="` + html.EscapeString(next) + `"`
	if !strings.Contains(page.Body.String(), field) {
		t.Fatalf("the sign-in page lacks %s", field)
	}
	try := func(pw, next string) *httptest.ResponseRecorder {
		return e.req("POST", "/login", "", url.Values{"csrf_token": {csrfOf(t, page)}, "email": {"a@x.org"}, "password": {pw}, "next": {next}})
	}
	if rec := try("wrong-password", next); rec.Code != 422 || !strings.Contains(rec.Body.String(), field) {
		t.Errorf("wrong password: %d, the target must stay in the form", rec.Code)
	}
	if rec := try("correct-horse", next); rec.Code != 303 || rec.Header().Get("Location") != next {
		t.Errorf("right password: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := try("correct-horse", "//evil.org"); rec.Header().Get("Location") != "/topics" {
		t.Errorf("open redirect to %q", rec.Header().Get("Location"))
	}
}

func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{
		"": "/topics", "//evil": "/topics", `/\evil`: "/topics", "https://evil": "/topics", "javascript:alert(1)": "/topics",
		"/\t/evil": "/topics", "topics": "/topics", "/files/5/edit?a=1&b=%2F": "/files/5/edit?a=1&b=%2F",
	} {
		if got := httpserver.SafeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestServerModeLoginThrottle(t *testing.T) {
	e, _ := signedInEnv(t)
	for i := 0; i < 5; i++ {
		login(t, e, "wrong-password")
	}
	if rec, c := login(t, e, "correct-horse"); rec.Code != 429 || c != "" {
		t.Errorf("throttled login: %d cookie=%q", rec.Code, c)
	}
}
