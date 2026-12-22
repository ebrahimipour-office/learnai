package main

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"io"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/ai/anthropicapi"
	"learninghub/internal/config"
	"learninghub/internal/httpserver"
	"learninghub/internal/i18n"
	"learninghub/internal/mailer"
)

const smtpPassword = "SMTP-secret-pw"

type sentMail struct{ to, subject, body string }

// fakeSMTP accepts mail for hub/smtpPassword; startTLS=false leaves the extension out.
func fakeSMTP(t *testing.T, startTLS bool) (mailer.Mailer, chan sentMail) {
	t.Helper()
	ts := httptest.NewTLSServer(nil) // only for its certificate for 127.0.0.1
	t.Cleanup(ts.Close)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got := make(chan sentMail, 20)
	serve := func(c net.Conn) {
		defer func() { c.Close() }()
		r := bufio.NewReader(c)
		say := func(s string) { io.WriteString(c, s+"\r\n") }
		say("220 fake")
		var to string
		secure := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimSpace(line)
			switch verb := strings.ToUpper(strings.Fields(line + " x")[0]); verb {
			case "EHLO":
				if startTLS && !secure {
					say("250-fake")
					say("250 STARTTLS")
				} else {
					say("250-fake")
					say("250 AUTH PLAIN")
				}
			case "STARTTLS":
				if !startTLS {
					say("502 no")
					continue
				}
				say("220 go")
				tc := tls.Server(c, &tls.Config{Certificates: ts.TLS.Certificates})
				c, r, secure = tc, bufio.NewReader(tc), true
			case "AUTH":
				if b, _ := base64.StdEncoding.DecodeString(strings.Fields(line)[2]); secure && string(b) == "\x00hub\x00"+smtpPassword {
					say("235 ok")
				} else {
					say("535 no")
				}
			case "RCPT":
				to = strings.Trim(line[len("RCPT TO:"):], "<>")
				if strings.HasPrefix(to, "bounce") {
					say("550 no mailbox " + to)
				} else {
					say("250 ok")
				}
			case "DATA":
				say("354 go")
				var raw strings.Builder
				for {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if l == ".\r\n" {
						break
					}
					raw.WriteString(strings.TrimPrefix(l, ".")) // dot-stuffing
				}
				m, err := mail.ReadMessage(strings.NewReader(raw.String()))
				if err != nil {
					t.Error(err)
					return
				}
				subj, _ := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
				body, _ := io.ReadAll(quotedprintable.NewReader(m.Body))
				got <- sentMail{to, subj, strings.ReplaceAll(string(body), "\r\n", "\n")}
				say("250 ok")
			case "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	return mailer.Mailer{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, User: "hub", Password: smtpPassword,
		Sender: "Learning Hub <hub@example.org>", TLS: ts.Client().Transport.(*http.Transport).TLSClientConfig}, got
}

func nextMail(t *testing.T, got chan sentMail) sentMail {
	t.Helper()
	select {
	case m := <-got:
		return m
	case <-time.After(10 * time.Second):
		t.Fatal("no email arrived")
		return sentMail{}
	}
}

func noMail(t *testing.T, got chan sentMail) {
	t.Helper()
	select {
	case m := <-got:
		t.Fatalf("unexpected email %+v", m)
	case <-time.After(300 * time.Millisecond):
	}
}

// FR-34: no TLS, a foreign certificate or a wrong password sends nothing and leaks nothing.
func TestMailerRefusals(t *testing.T) {
	plain, got := fakeSMTP(t, false)
	if err := plain.Send("a@x.org", "s", "b"); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("without STARTTLS: %v", err)
	}
	noMail(t, got)
	m, got := fakeSMTP(t, true)
	if err := m.Send("a@x.org", "سلام", "خط یک\n.\nend"); err != nil {
		t.Fatal(err)
	}
	if g := nextMail(t, got); g != (sentMail{"a@x.org", "سلام", "خط یک\n.\nend\n"}) { // SMTP ends the last line
		t.Errorf("received %+v", g)
	}
	bad := m
	bad.TLS = nil
	if err := bad.Send("a@x.org", "s", "b"); err == nil {
		t.Error("untrusted certificate accepted")
	}
	bad = m
	bad.Password = "WRONG-secret"
	if err := bad.Send("a@x.org", "s", "b"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("wrong password: %v", err)
	}
	if err := m.Send("a@x.org\r\nBcc: b@x.org", "s", "b"); err == nil {
		t.Error("header injection accepted")
	}
	noMail(t, got)
}

func TestNewPostman(t *testing.T) {
	cfg := config.DefaultConfig(t.TempDir())
	if p, err := newPostman(cfg, nil); p != nil || err != nil {
		t.Errorf("no host: %v %v", p, err)
	}
	cfg.Server.SMTP = config.SMTPConfig{Host: "mx", Port: 587, User: "hub", Sender: "h@x.org"}
	if _, err := newPostman(cfg, nil); err == nil {
		t.Error("user without a password accepted")
	}
	cfg.Server.SMTP.PasswordFile = filepath.Join(cfg.BaseDir, "pw")
	if _, err := newPostman(cfg, nil); err == nil || !strings.Contains(err.Error(), "outside base_dir") {
		t.Errorf("password inside base_dir: %v", err)
	}
	cfg.Server.SMTP.PasswordFile = filepath.Join(t.TempDir(), "pw")
	os.WriteFile(cfg.Server.SMTP.PasswordFile, []byte("from-file\n"), 0o600)
	if p, err := newPostman(cfg, nil); err != nil || p.smtp.Password != "from-file" {
		t.Errorf("password file: %v", err)
	}
	t.Setenv(smtpPasswordEnv, "from-env")
	if p, err := newPostman(cfg, nil); err != nil || p.smtp.Password != "from-env" {
		t.Errorf("environment wins: %v", err)
	}
}

// Every kind has a text in both languages, with its link filled in.
func TestMailTexts(t *testing.T) {
	for _, kind := range []string{"invite", "reset", "operator_reset", "password", "key_replaced", "key_invalid", "closed"} {
		for _, lang := range []string{"fa", "en"} {
			s, b := i18n.T(lang, "mail."+kind+".subject"), i18n.T(lang, "mail."+kind+".body", "LINK")
			if strings.HasPrefix(s, "mail.") || strings.Contains(b, "%!") || !strings.Contains(b, "\nLINK\n") {
				t.Errorf("%s %s: %q %q", lang, kind, s, b)
			}
		}
	}
}

// AC-11, AC-12, AC-23 and FR-38..FR-41 through the real handler and a TLS mail server.
func TestAccountEmails(t *testing.T) {
	var log syncBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	defer slog.SetDefault(old)

	m, acc := serverManager(t)
	smtp, got := fakeSMTP(t, true)
	m.sm.Mail = (&postman{cfg: m.cfg, acc: acc, smtp: smtp}).mail
	h := httpserver.Wrap("", m.sm, m).Handler
	do := func(method, path, cookie, csrf string, form url.Values, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Host, r.RemoteAddr = "hub.example.org", "127.0.0.1:4000" // the reverse proxy
		if method == "POST" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("X-CSRF-Token", csrf)
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "hub_session", Value: cookie})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	anon := m.sm.CSRFToken()

	id := addUser(t, acc, "a@x.org")
	addUser(t, acc, "off@x.org")
	acc.SetDisabled("off@x.org", true)
	inv, _ := acc.ResetPassword("a@x.org")
	if err := acc.RedeemInvite(inv, "correct-horse"); err != nil {
		t.Fatal(err)
	}
	cookie, sess, err := acc.Login("a@x.org", "correct-horse", "ip")
	if err != nil {
		t.Fatal(err)
	}
	if w := do("POST", "/settings/ui-language", cookie, sess.CSRF, url.Values{"ui_language": {"en"}}); w.Code != 303 {
		t.Fatalf("language: %d", w.Code)
	}

	// The same page for a disabled, an unknown and a known address; a forged host gets nothing.
	if w := do("GET", "/login", "", "", nil); !strings.Contains(w.Body.String(), `href="/forgot"`) {
		t.Error("no link on the sign-in page")
	}
	if w := do("POST", "/forgot", "", anon, url.Values{"email": {"a@x.org"}}, "X-Forwarded-Host", "evil.example"); w.Code != 403 {
		t.Errorf("forged host: %d", w.Code)
	}
	var pages []string
	for _, e := range []string{"off@x.org", "nobody@x.org", "a@x.org"} {
		w := do("POST", "/forgot", "", anon, url.Values{"email": {e}})
		pages = append(pages, w.Result().Status+w.Body.String())
	}
	if pages[0] != pages[1] || pages[1] != pages[2] || !strings.HasPrefix(pages[0], "200") {
		t.Errorf("answers differ: %q", pages)
	}
	mail := nextMail(t, got)
	link := regexp.MustCompile(`https://hub\.example\.org(/invite/[0-9a-f]{64})\n`).FindStringSubmatch(mail.body)
	if mail.to != "a@x.org" || mail.subject != "Set a new Learning Hub password" || link == nil || strings.Contains(mail.body, "evil") {
		t.Fatalf("reset email: %+v", mail)
	}
	noMail(t, got)

	if w := do("POST", link[1], "", anon, url.Values{"password": {"brand-new-password"}}); w.Code != 303 {
		t.Fatalf("redeem: %d", w.Code)
	}
	if mail := nextMail(t, got); mail.subject != i18n.T("en", "mail.password.subject") {
		t.Errorf("password notice: %+v", mail)
	}
	if w := do("POST", link[1], "", anon, url.Values{"password": {"brand-new-password"}}); w.Code != 404 {
		t.Errorf("second use: %d", w.Code)
	}
	if w := do("GET", "/topics", cookie, "", nil); w.Code != 303 {
		t.Errorf("old session: %d", w.Code)
	}

	// Key notices: once per rejection.
	if err := acc.SetMasterKey(make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	if err := acc.SaveKey(id, "sk-ant-first"); err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") == "Bearer sk-ant-first" {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"no"}}`)
			return
		}
		io.WriteString(w, `{"data":[],"has_more":false}`)
	}))
	defer api.Close()
	t.Setenv("ANTHROPIC_BASE_URL", api.URL)
	tn, err := m.get(id, false)
	if err != nil {
		t.Fatal(err)
	}
	ad := anthropicapi.New(anthropicapi.Config{})
	kr := newKeyring(m.sm, id, ad, tn.runner)
	for range 2 {
		if _, err := ai.LiveCheck(t.Context(), ad, tn.root); err == nil {
			t.Fatal("rejected key accepted")
		}
	}
	if info, _ := kr.Info(); info.Invalid {
		if mail := nextMail(t, got); mail.subject != i18n.T("en", "mail.key_invalid.subject") {
			t.Errorf("invalid key notice: %+v", mail)
		}
	} else {
		t.Error("the run did not mark the key invalid")
	}
	noMail(t, got)
	if err := kr.Save(t.Context(), "sk-ant-second"); err != nil {
		t.Fatal(err)
	}
	if mail := nextMail(t, got); mail.subject != i18n.T("en", "mail.key_replaced.subject") || strings.Contains(mail.body, "sk-ant") {
		t.Errorf("replaced key notice: %+v", mail)
	}

	// Closing the account: sessions listed, the password asked for, then the usual deletion.
	cookie, sess, err = acc.Login("a@x.org", "brand-new-password", "ip")
	if err != nil {
		t.Fatal(err)
	}
	other, _, _ := acc.Login("a@x.org", "brand-new-password", "ip")
	page := do("GET", "/account", cookie, "", nil).Body.String()
	if strings.Count(page, "this session") != 1 || !strings.Contains(page, `action="/account/close"`) || !strings.Contains(page, "up to 7 days") {
		t.Errorf("account page: %s", page)
	}
	if w := do("POST", "/account/sessions", cookie, sess.CSRF, url.Values{}); w.Code != 303 {
		t.Errorf("sign out elsewhere: %d", w.Code)
	}
	if _, ok := acc.Lookup(other); ok {
		t.Error("the other session is alive")
	}
	if w := do("POST", "/account/close", cookie, sess.CSRF, url.Values{"current": {"wrong"}}); w.Code != 422 {
		t.Errorf("close with a wrong password: %d", w.Code)
	}
	w := do("POST", "/account/close", cookie, sess.CSRF, url.Values{"current": {"brand-new-password"}})
	if w.Code != 303 || w.Header().Get("Location") != "/login?closed=1" {
		t.Fatalf("close: %d %s", w.Code, w.Body)
	}
	if mail := nextMail(t, got); mail.to != "a@x.org" || mail.subject != i18n.T("en", "mail.closed.subject") {
		t.Errorf("closing email: %+v", mail)
	}
	if w := do("GET", "/topics", cookie, "", nil); w.Code != 303 {
		t.Errorf("session after closing: %d", w.Code)
	}
	m.sweep(acc)
	if _, err := os.Stat(m.dir(id)); !os.IsNotExist(err) {
		t.Errorf("folder still there: %v", err)
	}

	// A refused address is logged without the address.
	m.sm.Mail(9, "bounce@x.org", "closed", "")
	for end := time.Now().Add(10 * time.Second); !strings.Contains(log.String(), "Sending an email failed") && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if l := log.String(); !strings.Contains(l, "no mailbox <address>") {
		t.Errorf("bounce not logged: %s", l)
	}
	for _, s := range []string{"@x.org", smtpPassword} {
		if strings.Contains(log.String(), s) {
			t.Errorf("the log holds %q: %s", s, log.String())
		}
	}
}

// FR-42: without SMTP the page points to the operator and nothing is sent.
func TestForgotWithoutMail(t *testing.T) {
	m, _ := serverManager(t)
	h := httpserver.Wrap("", m.sm, m).Handler
	for _, method := range []string{"GET", "POST"} {
		r := httptest.NewRequest(method, "/forgot", nil)
		r.Host = "hub.example.org"
		r.Header.Set("X-CSRF-Token", m.sm.CSRFToken())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), i18n.T("fa", "auth.forgot.nomail")) || strings.Contains(w.Body.String(), `action="/forgot"`) {
			t.Errorf("%s: %d %s", method, w.Code, w.Body)
		}
	}
}
