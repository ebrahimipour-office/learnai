package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"learninghub/internal/accounts"
	"learninghub/internal/httpserver"
	"learninghub/internal/i18n"
)

type client struct {
	t            *testing.T
	h            http.Handler
	cookie, csrf string
}

func signIn(t *testing.T, h http.Handler, acc *accounts.Store, email string) client {
	t.Helper()
	inv, err := acc.ResetPassword(email)
	if err == nil {
		err = acc.RedeemInvite(inv, "correct-horse")
	}
	if err != nil {
		t.Fatal(err)
	}
	cookie, sess, err := acc.Login(email, "correct-horse", "ip")
	if err != nil {
		t.Fatal(err)
	}
	return client{t, h, cookie, sess.CSRF}
}

func (c client) do(method, path string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.Host = "hub.example.org"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-CSRF-Token", c.csrf)
	r.AddCookie(&http.Cookie{Name: "hub_session", Value: c.cookie})
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	return w
}

// AC-13, AC-14 and FR-43..FR-49 through the real handler.
func TestAdminPages(t *testing.T) {
	m, acc := serverManager(t)
	if err := acc.SetMasterKey(make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	h := httpserver.Wrap("", m.sm, m).Handler
	bossID, userID := addUser(t, acc, "boss@x.org"), addUser(t, acc, "u@x.org")
	acc.SetAdmin("boss@x.org", true)
	boss, user := signIn(t, h, acc, "boss@x.org"), signIn(t, h, acc, "u@x.org")
	acc.SaveKey(userID, "sk-ant-secret-WXYZ")
	path := func(id int64, action string) string {
		return "/admin/users/" + strconv.FormatInt(id, 10) + "/" + action
	}

	// The user's content, in their own tenant.
	tn, err := m.get(userID, false)
	if err != nil {
		t.Fatal(err)
	}
	seedTopic(t, tn, "private topic")
	at := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	if _, err := tn.db.Writer().Exec(`INSERT INTO jobs(kind, scope_key, status, usage, finished_at) VALUES('lesson', 'topic:1', 'succeeded', '{"input_tokens":4000,"output_tokens":321}', ?)`, at); err != nil {
		t.Fatal(err)
	}
	if w := user.do("GET", "/topics/1", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "private topic") {
		t.Fatalf("the user's own topic: %d", w.Code)
	}
	if w := boss.do("GET", "/topics/1", nil); w.Code != 404 {
		t.Errorf("admin on another user's topic: %d", w.Code)
	}

	// Nobody but an admin learns that /admin exists, whatever the method.
	for _, p := range []string{"/admin", "/admin/audit", "/admin/audit?views=1", "/admin/invite", "/admin/nothing", path(bossID, "disable"), path(userID, "reset")} {
		for _, method := range []string{"GET", "POST", "DELETE"} {
			if w := user.do(method, p, url.Values{"email": {"x@x.org"}}); w.Code != 404 {
				t.Errorf("non-admin %s %s: %d", method, p, w.Code)
			}
		}
	}
	if strings.Contains(user.do("GET", "/account", nil).Body.String(), `href="/admin"`) {
		t.Error("non-admin sees the link")
	}
	if a, _ := acc.Audit(false); len(a) != 0 {
		t.Fatalf("a refused request was audited: %+v", a)
	}

	boss.do("POST", "/settings/ui-language", url.Values{"ui_language": {"en"}})
	page := boss.do("GET", "/admin", nil).Body.String()
	for _, want := range []string{"u@x.org", ">4321<", ">Valid<", `action="/admin/invite"`, path(userID, "disable"), path(userID, "reset"), "Free disk space"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q on the page", want)
		}
	}
	for _, bad := range []string{"private topic", "WXYZ", path(bossID, "disable")} {
		if strings.Contains(page, bad) {
			t.Errorf("the page holds %q", bad)
		}
	}

	audited := func(n int, action string, shown bool) {
		t.Helper()
		a, err := acc.Audit(false)
		if err != nil || len(a) != n || a[0].Action != action || a[0].LinkShown != shown || a[0].Actor != bossID {
			t.Fatalf("audit: %+v %v, want %d rows, %s, shown=%v", a, err, n, action, shown)
		}
	}
	// Without SMTP the link is shown once, and it works.
	w := boss.do("POST", "/admin/invite", url.Values{"email": {"new@x.org"}})
	link := regexp.MustCompile(`https://hub\.example\.org(/invite/[0-9a-f]{64})`).FindStringSubmatch(w.Body.String())
	if w.Code != 200 || link == nil {
		t.Fatalf("invite: %d %s", w.Code, w.Body)
	}
	audited(1, "invite", true)
	// CR-149: a refresh or a visit to the address of a POST only shows the list, and disabling asks first.
	for _, p := range []string{"/admin/invite", path(userID, "reset")} {
		if w := boss.do("GET", p, nil); w.Code != 303 || w.Header().Get("Location") != "/admin" {
			t.Errorf("GET %s: %d %q", p, w.Code, w.Header().Get("Location"))
		}
	}
	if w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), `data-url="/admin"`) || !strings.Contains(w.Body.String(), `data-copy="`+link[0]+`"`) {
		t.Error("the link page must not redirect, must name its own address and have a copy button")
	}
	if !regexp.MustCompile(`formaction="` + path(userID, "disable") + `" data-confirm="[^"]*u@x\.org`).MatchString(page) {
		t.Error("the disable button does not ask with the address")
	}
	audited(1, "invite", true)
	if user.do("GET", link[1], nil).Code != 200 || strings.Contains(boss.do("GET", "/admin", nil).Body.String(), "/invite/") {
		t.Error("the link is dead or shown twice")
	}
	if w := boss.do("POST", "/admin/invite", url.Values{"email": {"new@x.org"}}); w.Code != 422 || !strings.Contains(w.Body.String(), i18n.T("en", "admin.err.exists")) {
		t.Errorf("same address: %d", w.Code)
	}
	if w := boss.do("POST", path(bossID, "disable"), url.Values{}); w.Code != 422 {
		t.Errorf("disabling oneself: %d", w.Code)
	}
	if w := boss.do("POST", path(userID, "reinvite"), url.Values{}); w.Code != 409 {
		t.Errorf("reinviting an active user: %d", w.Code)
	}

	// With SMTP it goes only to the user.
	smtp, got := fakeSMTP(t, true)
	m.sm.Mail = (&postman{cfg: m.cfg, acc: acc, smtp: smtp}).mail
	w = boss.do("POST", path(userID, "reset"), url.Values{})
	if w.Code != 303 || strings.Contains(w.Body.String(), "/invite/") {
		t.Errorf("reset with SMTP: %d %s", w.Code, w.Body)
	}
	if mail := nextMail(t, got); mail.to != "u@x.org" || !strings.Contains(mail.body, "/invite/") {
		t.Errorf("reset email: %+v", mail)
	}
	audited(2, "reset", false)
	if w := user.do("GET", "/account", nil); w.Code != 200 {
		t.Errorf("an unused link signed the user out: %d", w.Code)
	}
	if w := boss.do("POST", path(userID, "disable"), url.Values{}); w.Code != 303 {
		t.Errorf("disable: %d", w.Code)
	}
	audited(3, "disable", false)
	if w := user.do("GET", "/account", nil); w.Code != 303 {
		t.Errorf("disabled user: %d", w.Code)
	}
	if w := boss.do("POST", path(userID, "enable"), url.Values{}); w.Code != 303 {
		t.Errorf("enable: %d", w.Code)
	}
	audited(4, "enable", false)
	if log := boss.do("GET", "/admin/audit", nil).Body.String(); strings.Count(log, "<tr>") != 5 || !strings.Contains(log, i18n.T("en", "admin.audit.shown")) {
		t.Errorf("audit page: %s", log)
	}

	// Views of a learner's work have their own list, by id.
	for _, p := range [][2]int64{{0, 0}, {3, 0}, {3, 12}} {
		if err := acc.RecordView(bossID, userID, p[0], p[1]); err != nil {
			t.Fatal(err)
		}
	}
	audited(4, "enable", false)
	if log := boss.do("GET", "/admin/audit", nil).Body.String(); strings.Count(log, "<tr>") != 5 {
		t.Errorf("views among the actions: %s", log)
	}
	log := boss.do("GET", "/admin/audit?views=1", nil).Body.String()
	for _, want := range []string{">User page<", ">Course 3<", ">Course 3, topic 12<", "u@x.org"} {
		if !strings.Contains(log, want) {
			t.Errorf("no %q among the views: %s", want, log)
		}
	}
	if strings.Count(log, "<tr>") != 4 {
		t.Errorf("views page: %s", log)
	}

	// FR-84: the notice names what admins see.
	if s := boss.do("GET", "/settings", nil).Body.String(); !strings.Contains(s, "Admins of this server can see your courses") || strings.Contains(s, "technically read") {
		t.Error("the privacy notice does not say what admins see")
	}

	acc.SetAdmin("boss@x.org", false) // at once, in the open session
	if w := boss.do("GET", "/admin", nil); w.Code != 404 {
		t.Errorf("former admin: %d", w.Code)
	}
}
