package httpserver

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"learninghub/internal/accounts"
)

// authRoutes registers the sign-in pages (server mode, T23.2). They are public in the gate except /logout and /account*.
func (a *app) authRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /login", a.showLogin)
	mux.HandleFunc("POST /login", a.login)
	mux.HandleFunc("POST /logout", a.logout)
	mux.HandleFunc("GET /invite/{token}", a.showInvite)
	mux.HandleFunc("POST /invite/{token}", a.redeemInvite)
	mux.HandleFunc("GET /account", a.showAccount)
	mux.HandleFunc("POST /account/password", a.changePassword)
	mux.HandleFunc("POST /account/sessions", a.logoutOthers)
	mux.HandleFunc("POST /account/close", a.closeAccount)
	mux.HandleFunc("GET /forgot", a.showForgot)
	mux.HandleFunc("POST /forgot", a.forgot)
}

func (a *app) setCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

func (a *app) authPage(w http.ResponseWriter, status int, page, titleKey, errKey string, token string) {
	d := &pageData{Title: a.t(titleKey), Anon: true, Token: token}
	if errKey != "" {
		d.Error = a.t(errKey)
	}
	a.render(w, status, page, "layout", d)
}

func (a *app) showLogin(w http.ResponseWriter, r *http.Request) {
	a.loginPage(w, r, http.StatusOK, "")
}

func (a *app) loginPage(w http.ResponseWriter, r *http.Request, status int, errKey string) {
	d := &pageData{Title: a.t("auth.login.title"), Anon: true, LoginNext: safeNext(r.FormValue("next"))}
	if r.URL.Query().Has("closed") {
		d.Notice = a.t("auth.close.done")
	}
	if errKey != "" {
		d.Error = a.t(errKey)
		d.LoginEmail = r.PostFormValue("email")
	}
	a.render(w, status, "login", "layout", d)
}

// safeNext returns s when it is an address on this site, else /topics: it comes from the URL, so a link
// from anywhere can set it (no open redirect).
func safeNext(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") ||
		strings.ContainsFunc(s, func(c rune) bool { return c == '\\' || unicode.IsControl(c) }) {
		return "/topics"
	}
	return s
}

func (a *app) forgotPage(w http.ResponseWriter, status int, notice, errMsg string) {
	a.render(w, status, "forgot", "layout", &pageData{Title: a.t("auth.forgot.title"), Anon: true, Notice: notice, Error: errMsg})
}

func (a *app) showForgot(w http.ResponseWriter, r *http.Request) {
	if a.sm.Mail == nil {
		a.forgotPage(w, http.StatusOK, a.t("auth.forgot.nomail"), "")
		return
	}
	a.forgotPage(w, http.StatusOK, "", "")
}

// forgot answers the same, after the same work, for every address (FR-35): the lookup runs after the answer.
func (a *app) forgot(w http.ResponseWriter, r *http.Request) {
	if a.sm.Mail == nil {
		a.showForgot(w, r)
		return
	}
	email := r.FormValue("email")
	switch err := a.sm.Accounts.AllowReset(email, clientIP(r)); {
	case errors.Is(err, accounts.ErrThrottled):
		a.forgotPage(w, http.StatusTooManyRequests, "", a.t("auth.forgot.throttled"))
	case err != nil:
		slog.Error("password reset request", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
	default:
		go func() {
			id, tok, err := a.sm.Accounts.StartReset(email)
			if err == nil {
				a.sm.Mail(id, "", "reset", tok)
			} else if !errors.Is(err, accounts.ErrNoUser) {
				slog.Error("starting a password reset", "error", err)
			}
		}()
		a.forgotPage(w, http.StatusOK, a.t("auth.forgot.sent"), "")
	}
}

func (a *app) login(w http.ResponseWriter, r *http.Request) {
	tok, _, err := a.sm.Accounts.Login(r.FormValue("email"), r.FormValue("password"), clientIP(r))
	switch {
	case errors.Is(err, accounts.ErrThrottled):
		a.loginPage(w, r, http.StatusTooManyRequests, "auth.err.throttled")
	case errors.Is(err, accounts.ErrBadLogin):
		a.loginPage(w, r, http.StatusUnprocessableEntity, "auth.err.bad")
	case err != nil:
		slog.Error("signing in", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
	default:
		a.setCookie(w, tok, int(accounts.AbsExpiry.Seconds()))
		http.Redirect(w, r, safeNext(r.FormValue("next")), http.StatusSeeOther)
	}
}

func (a *app) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.sm.Accounts.Logout(c.Value)
	}
	a.setCookie(w, "", -1)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (a *app) showInvite(w http.ResponseWriter, r *http.Request) {
	t := r.PathValue("token")
	if _, ok := a.sm.Accounts.InviteUser(t); !ok {
		a.authPage(w, http.StatusNotFound, "invite", "auth.invite.title", "auth.err.invite", "")
		return
	}
	a.authPage(w, http.StatusOK, "invite", "auth.invite.title", "", t)
}

func (a *app) redeemInvite(w http.ResponseWriter, r *http.Request) {
	t := r.PathValue("token")
	id, _ := a.sm.Accounts.InviteUser(t)
	switch err := a.sm.Accounts.RedeemInvite(t, r.FormValue("password")); {
	case errors.Is(err, accounts.ErrPassword):
		a.authPage(w, http.StatusUnprocessableEntity, "invite", "auth.invite.title", "auth.err.password", t)
	case errors.Is(err, accounts.ErrInvite):
		a.authPage(w, http.StatusNotFound, "invite", "auth.invite.title", "auth.err.invite", "")
	case err != nil:
		slog.Error("redeeming invite", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
	default:
		a.sm.notify(id, "", "password")
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}
}

func (a *app) accountPage(w http.ResponseWriter, r *http.Request, status int, errMsg string) {
	d := &pageData{Title: a.t("auth.account.title"), Error: errMsg, Kept: a.keptText()}
	if c, err := r.Cookie(sessionCookie); err == nil {
		if d.Sessions, err = a.sm.Accounts.Sessions(UserID(r), c.Value); err != nil {
			slog.Error("listing sessions", "error", err)
		}
	}
	a.render(w, status, "account", "layout", d)
}

func (a *app) showAccount(w http.ResponseWriter, r *http.Request) {
	a.accountPage(w, r, http.StatusOK, "")
}

func (a *app) logoutOthers(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(sessionCookie)
	if err == nil {
		err = a.sm.Accounts.LogoutOthers(UserID(r), c.Value)
	}
	if err != nil {
		slog.Error("signing out other sessions", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}

// closeAccount deletes the account; the manager's sweep then stops the user's jobs and removes the folder (FR-40).
func (a *app) closeAccount(w http.ResponseWriter, r *http.Request) {
	email, err := a.sm.Accounts.CloseAccount(UserID(r), r.FormValue("current"))
	if err != nil {
		a.accountError(w, r, err)
		return
	}
	a.sm.notify(UserID(r), email, "closed")
	a.setCookie(w, "", -1)
	http.Redirect(w, r, "/login?closed=1", http.StatusSeeOther)
}

// accountError answers a refused password on the account page.
func (a *app) accountError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, accounts.ErrThrottled):
		a.accountPage(w, r, http.StatusTooManyRequests, a.t("auth.err.throttled"))
	case errors.Is(err, accounts.ErrPassword):
		a.accountPage(w, r, http.StatusUnprocessableEntity, a.t("auth.err.password"))
	case errors.Is(err, accounts.ErrBadLogin):
		a.accountPage(w, r, http.StatusUnprocessableEntity, a.t("auth.err.current"))
	default:
		slog.Error("account change", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
	}
}

func (a *app) changePassword(w http.ResponseWriter, r *http.Request) {
	tok, _, err := a.sm.Accounts.ChangePassword(UserID(r), r.FormValue("current"), r.FormValue("password"))
	if err != nil {
		a.accountError(w, r, err)
		return
	}
	a.sm.notify(UserID(r), "", "password")
	a.setCookie(w, tok, int(accounts.AbsExpiry.Seconds()))
	http.Redirect(w, r, "/account?changed=1", http.StatusSeeOther)
}
