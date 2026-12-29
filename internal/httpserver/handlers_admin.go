package httpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"learninghub/internal/accounts"
	"learninghub/internal/jobs"
)

// AdminSource gives /admin its numbers, and read-only access to a learner's work (D15).
type AdminSource interface {
	UserNumbers(ctx context.Context, userID int64) (UserNumbers, error)
	ServerStatus() ServerStatus
	IDFloor() int64 // see accounts.Store.AddUser
	// OpenView opens the user's data for reading, without starting their jobs; ErrNoData when there is none yet.
	OpenView(ctx context.Context, userID int64) (*LearnerView, error)
}

type UserNumbers struct {
	jobs.Load
	Used, Limit int64 // storage in bytes; Limit 0 = none
}

type ServerStatus struct {
	FreeDisk   int64
	OpenUsers  int
	LastBackup time.Time // of accounts.db; zero = none yet
}

type adminUser struct {
	accounts.User
	UserNumbers
	Self bool
}

type adminView struct {
	Users []adminUser
	ServerStatus
	Running, Queued int
	Mail            bool
	Link, LinkFor   string // shown once, only without SMTP (FR-46)
}

// adminRoutes answers 404 to everyone but admins, whatever the path or method under /admin (FR-49).
func (a *app) adminRoutes(mux *http.ServeMux) {
	am := http.NewServeMux()
	am.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		notice := ""
		if r.URL.Query().Has("sent") {
			notice = a.t("admin.sent")
		}
		a.adminPage(w, r, http.StatusOK, notice, "", "", "")
	})
	am.HandleFunc("GET /admin/audit", a.showAudit)
	am.HandleFunc("GET /admin/users/{id}", a.showLearner)
	am.HandleFunc("GET /admin/users/{id}/courses/{course}", a.showLearnerCourse)
	am.HandleFunc("GET /admin/users/{id}/courses/{course}/topics/{topic}", a.showLearnerTopic)
	am.HandleFunc("GET /admin/users/{id}/courses/{course}/topics/{topic}/{tab}", a.showLearnerTopic)
	// The answer to these two POSTs is a page, so their address can be opened again (CR-149).
	home := func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/admin", http.StatusSeeOther) }
	am.HandleFunc("GET /admin/invite", home)
	am.HandleFunc("GET /admin/users/{id}/{action}", home)
	am.HandleFunc("POST /admin/invite", a.adminInvite)
	am.HandleFunc("POST /admin/users/{id}/{action}", a.adminAction)
	gate := func(w http.ResponseWriter, r *http.Request) {
		if !isAdmin(w) {
			http.NotFound(w, r)
			return
		}
		am.ServeHTTP(w, r)
	}
	mux.HandleFunc("/admin", gate)
	mux.HandleFunc("/admin/", gate)
}

func (a *app) adminPage(w http.ResponseWriter, r *http.Request, status int, notice, errMsg, link, linkFor string) {
	us, err := a.sm.Accounts.List()
	if err != nil {
		a.adminFailed(w, "listing accounts", err)
		return
	}
	v := &adminView{ServerStatus: a.sm.Admin.ServerStatus(), Mail: a.sm.Mail != nil, Link: link, LinkFor: linkFor}
	ns := make([]UserNumbers, len(us))
	slots := make(chan struct{}, 4) // four folders at a time (CR-138)
	var wg sync.WaitGroup
	for i, u := range us {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			n, err := a.sm.Admin.UserNumbers(r.Context(), u.ID)
			if err != nil { // one broken folder must not hide the others
				slog.Error("reading a user's numbers", "user", u.ID, "error", err)
			}
			ns[i] = n
		})
	}
	wg.Wait()
	for i, u := range us {
		n := ns[i]
		v.Running += n.Running
		v.Queued += n.Queued
		v.Users = append(v.Users, adminUser{User: u, UserNumbers: n, Self: u.ID == UserID(r)})
	}
	a.render(w, status, "admin", "layout", &pageData{Title: a.t("admin.title"), Notice: notice, Error: errMsg, Admin: v})
}

func (a *app) adminFailed(w http.ResponseWriter, what string, err error) {
	slog.Error(what, "error", err)
	http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
}

func (a *app) showAudit(w http.ResponseWriter, r *http.Request) {
	views := r.URL.Query().Get("views") == "1"
	rows, err := a.sm.Accounts.Audit(views)
	if err != nil {
		a.adminFailed(w, "reading the audit log", err)
		return
	}
	a.render(w, http.StatusOK, "audit", "layout", &pageData{Title: a.t("admin.audit"), Audit: rows, AuditViews: views})
}

// deliver emails the link to its user, or without SMTP shows it to the admin this one time.
func (a *app) deliver(w http.ResponseWriter, r *http.Request, id int64, kind, tok string) {
	if a.sm.Mail != nil {
		a.sm.Mail(id, "", kind, tok)
		http.Redirect(w, r, "/admin?sent=1", http.StatusSeeOther)
		return
	}
	email, err := a.sm.Accounts.Email(id)
	if err != nil {
		a.adminFailed(w, "reading an address", err)
		return
	}
	a.adminPage(w, r, http.StatusOK, "", "", a.sm.PublicOrigin+"/invite/"+tok, email)
}

func (a *app) adminInvite(w http.ResponseWriter, r *http.Request) {
	id, tok, err := a.sm.Accounts.AdminInvite(UserID(r), r.FormValue("email"), a.sm.Admin.IDFloor(), a.sm.Mail == nil)
	switch {
	case errors.Is(err, accounts.ErrEmail):
		a.adminPage(w, r, http.StatusUnprocessableEntity, "", a.t("admin.err.email"), "", "")
	case errors.Is(err, accounts.ErrExists):
		a.adminPage(w, r, http.StatusUnprocessableEntity, "", a.t("admin.err.exists"), "", "")
	case err != nil:
		a.adminFailed(w, "inviting a user", err)
	default:
		a.deliver(w, r, id, "invite", tok)
	}
}

func (a *app) adminAction(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	action, tok, mail := r.PathValue("action"), "", ""
	switch action {
	case "reinvite", "reset":
		mail = map[string]string{"reinvite": "invite", "reset": "reset"}[action]
		tok, err = a.sm.Accounts.AdminLink(UserID(r), id, action, a.sm.Mail == nil)
	case "disable", "enable":
		err = a.sm.Accounts.AdminSetDisabled(UserID(r), id, action == "disable")
	default:
		http.NotFound(w, r)
		return
	}
	switch {
	case errors.Is(err, accounts.ErrNoUser):
		a.adminPage(w, r, http.StatusConflict, "", a.t("admin.err.state"), "", "")
	case errors.Is(err, accounts.ErrSelf):
		a.adminPage(w, r, http.StatusUnprocessableEntity, "", a.t("admin.err.self"), "", "")
	case err != nil:
		a.adminFailed(w, "admin action", err)
	case mail != "":
		a.deliver(w, r, id, mail, tok)
	default:
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
	}
}
