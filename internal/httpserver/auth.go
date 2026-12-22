package httpserver

import (
	"errors"
	"log/slog"
	"net/http"

	"learninghub/internal/accounts"
)

// authRoutes registers the sign-in pages (server mode, T23.2). They are public in the gate except /logout and /account.
func (a *app) authRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /login", a.showLogin)
	mux.HandleFunc("POST /login", a.login)
	mux.HandleFunc("POST /logout", a.logout)
	mux.HandleFunc("GET /invite/{token}", a.showInvite)
	mux.HandleFunc("POST /invite/{token}", a.redeemInvite)
	mux.HandleFunc("GET /account", a.showAccount)
	mux.HandleFunc("POST /account/password", a.changePassword)
}

func (a *app) setCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

func (a *app) authPage(w http.ResponseWriter, status int, page, titleKey, errKey string, token string) {
	d := &pageData{Title: a.t(titleKey), Anon: page != "account", Token: token}
	if errKey != "" {
		d.Error = a.t(errKey)
	}
	a.render(w, status, page, "layout", d)
}

func (a *app) showLogin(w http.ResponseWriter, r *http.Request) {
	a.authPage(w, http.StatusOK, "login", "auth.login.title", "", "")
}

func (a *app) login(w http.ResponseWriter, r *http.Request) {
	tok, _, err := a.sm.Accounts.Login(r.FormValue("email"), r.FormValue("password"), clientIP(r))
	switch {
	case errors.Is(err, accounts.ErrThrottled):
		a.authPage(w, http.StatusTooManyRequests, "login", "auth.login.title", "auth.err.throttled", "")
	case errors.Is(err, accounts.ErrBadLogin):
		a.authPage(w, http.StatusUnprocessableEntity, "login", "auth.login.title", "auth.err.bad", "")
	case err != nil:
		slog.Error("signing in", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
	default:
		a.setCookie(w, tok, int(accounts.AbsExpiry.Seconds()))
		http.Redirect(w, r, "/topics", http.StatusSeeOther)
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
	if !a.sm.Accounts.InviteValid(t) {
		a.authPage(w, http.StatusNotFound, "invite", "auth.invite.title", "auth.err.invite", "")
		return
	}
	a.authPage(w, http.StatusOK, "invite", "auth.invite.title", "", t)
}

func (a *app) redeemInvite(w http.ResponseWriter, r *http.Request) {
	t := r.PathValue("token")
	switch err := a.sm.Accounts.RedeemInvite(t, r.FormValue("password")); {
	case errors.Is(err, accounts.ErrPassword):
		a.authPage(w, http.StatusUnprocessableEntity, "invite", "auth.invite.title", "auth.err.password", t)
	case errors.Is(err, accounts.ErrInvite):
		a.authPage(w, http.StatusNotFound, "invite", "auth.invite.title", "auth.err.invite", "")
	case err != nil:
		slog.Error("redeeming invite", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
	default:
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}
}

func (a *app) showAccount(w http.ResponseWriter, r *http.Request) {
	a.authPage(w, http.StatusOK, "account", "auth.account.title", "", "")
}

func (a *app) changePassword(w http.ResponseWriter, r *http.Request) {
	tok, _, err := a.sm.Accounts.ChangePassword(UserID(r), r.FormValue("current"), r.FormValue("password"))
	switch {
	case errors.Is(err, accounts.ErrThrottled):
		a.authPage(w, http.StatusTooManyRequests, "account", "auth.account.title", "auth.err.throttled", "")
	case errors.Is(err, accounts.ErrPassword):
		a.authPage(w, http.StatusUnprocessableEntity, "account", "auth.account.title", "auth.err.password", "")
	case errors.Is(err, accounts.ErrBadLogin):
		a.authPage(w, http.StatusUnprocessableEntity, "account", "auth.account.title", "auth.err.current", "")
	case err != nil:
		slog.Error("changing password", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
	default:
		a.setCookie(w, tok, int(accounts.AbsExpiry.Seconds()))
		http.Redirect(w, r, "/account?changed=1", http.StatusSeeOther)
	}
}
