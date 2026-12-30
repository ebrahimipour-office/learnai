package httpserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/services/library"
	"learninghub/internal/services/roadmaps"
)

const maxShareDescription = 500 // characters

// shareView is the preview an admin reads before publishing one of their own courses.
type shareView struct {
	ID                 int64
	Title, Description string
	SHA                string // of the content shown: publishing refuses anything else
	Content            *library.Content
	Gaps               *library.Gaps
}

// libraryRoutes (F-42, T26.5): every signed-in user may add a shared course; publishing and removing answer
// 404 to everyone but admins.
func (a *app) libraryRoutes(mux *http.ServeMux) {
	admin := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !isAdmin(w) {
				http.NotFound(w, r)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /library", func(w http.ResponseWriter, r *http.Request) { a.libraryPage(w, http.StatusOK, "", 0) })
	mux.HandleFunc("POST /library/{n}/add", a.addCourse)
	mux.HandleFunc("GET /library/share", admin(a.showShare))
	mux.HandleFunc("POST /library", admin(a.shareCourse))
	mux.HandleFunc("POST /library/{n}/remove", admin(a.removeCourse))
}

// libraryPage lists the shared courses. again > 0 is a course whose outline the user already has: ask first.
func (a *app) libraryPage(w http.ResponseWriter, status int, errMsg string, again int) {
	list, err := a.settings.Library.List()
	if err != nil {
		a.adminFailed(w, "listing shared courses", err)
		return
	}
	a.render(w, status, "library", "layout", &pageData{Title: a.t("library.title"), Error: errMsg, Library: list, LibraryAgain: again})
}

// addCourse copies a shared course into the user's own folder: no key, no job, no token.
func (a *app) addCourse(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	a.addMu.Lock() // a double click must find the first copy and ask
	defer a.addMu.Unlock()
	course, content, err := a.settings.Library.Get(n)
	if err == nil && r.FormValue("again") != "1" {
		var have bool
		err = a.settings.DB.Reader().QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM roadmap_revisions WHERE sha256 = ?)`,
			fsx.HashString(content.Outline)).Scan(&have)
		if err == nil && have {
			a.libraryPage(w, http.StatusConflict, "", n)
			return
		}
	}
	if err == nil {
		_, err = library.Add(r.Context(), a.drafts, a.settings.Admit, course.Title, content)
	}
	switch {
	case err == nil:
		http.Redirect(w, r, "/topics", http.StatusSeeOther)
	case errors.Is(err, domain.ErrNotFound):
		a.libraryPage(w, http.StatusNotFound, a.t("library.err.gone"), 0)
	case errors.Is(err, domain.ErrQuota):
		a.libraryPage(w, http.StatusUnprocessableEntity, a.t("editor.err.quota"), 0)
	case errors.Is(err, library.ErrStale), errors.Is(err, library.ErrDamaged):
		a.runner.Log.Error("adding a shared course", "course", n, "error", err)
		a.libraryPage(w, http.StatusConflict, a.t("library.err.damaged"), 0)
	default:
		a.adminFailed(w, "adding a shared course", err)
	}
}

// loadShare reads what publishing the admin's own course ?course= would copy. It writes the error response
// itself and then returns nil.
func (a *app) loadShare(w http.ResponseWriter, r *http.Request) *shareView {
	id, err := strconv.ParseInt(r.FormValue("course"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return nil
	}
	v := &shareView{ID: id}
	v.Content, v.Gaps, err = library.Collect(r.Context(), a.settings.DB, a.root, id)
	if err == nil {
		err = a.settings.DB.Reader().QueryRowContext(r.Context(), `SELECT title FROM roadmaps WHERE id = ?`, id).Scan(&v.Title)
	}
	var b []byte
	if err == nil {
		b, err = json.Marshal(v.Content)
	}
	switch {
	case err == nil:
		v.SHA = fsx.HashBytes(b)
		return v
	case errors.Is(err, domain.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, library.ErrStale):
		a.libraryPage(w, http.StatusConflict, a.t("share.err.stale"), 0)
	case errors.Is(err, library.ErrDamaged):
		a.libraryPage(w, http.StatusConflict, a.t("share.err.empty"), 0)
	default:
		a.adminFailed(w, "reading a course to share", err)
	}
	return nil
}

func (a *app) sharePage(w http.ResponseWriter, status int, errMsg string, v *shareView) {
	a.render(w, status, "library", "layout", &pageData{Title: a.t("share.title"), Error: errMsg, Share: v})
}

func (a *app) showShare(w http.ResponseWriter, r *http.Request) {
	if v := a.loadShare(w, r); v != nil {
		a.sharePage(w, http.StatusOK, "", v)
	}
}

func (a *app) shareCourse(w http.ResponseWriter, r *http.Request) {
	v := a.loadShare(w, r)
	if v == nil {
		return
	}
	v.Title, v.Description = strings.TrimSpace(r.FormValue("title")), strings.TrimSpace(strings.ReplaceAll(r.FormValue("description"), "\r\n", "\n")) // as maxlength counts it
	switch {
	case r.FormValue("sha") != v.SHA:
		a.sharePage(w, http.StatusConflict, a.t("share.err.changed"), v)
		return
	case r.FormValue("read") != "1":
		a.sharePage(w, http.StatusUnprocessableEntity, a.t("share.err.read"), v)
		return
	case v.Title == "" || utf8.RuneCountInString(v.Title) > roadmaps.MaxTitleRunes || utf8.RuneCountInString(v.Description) > maxShareDescription:
		a.sharePage(w, http.StatusUnprocessableEntity, a.t("share.err.text", a.digits(strconv.Itoa(roadmaps.MaxTitleRunes)), a.digits(strconv.Itoa(maxShareDescription))), v)
		return
	}
	err := a.sm.Accounts.AuditShare(UserID(r), "share", func() error {
		_, err := a.settings.Library.Put(library.Course{Title: v.Title, Description: v.Description,
			Language: a.settings.ContentLanguage, Publisher: UserID(r)}, v.Content)
		return err
	})
	switch {
	case errors.Is(err, library.ErrTooLarge):
		a.sharePage(w, http.StatusUnprocessableEntity, a.t("share.err.large", faSize(a.uiLang(), library.MaxBytes)), v)
	case err != nil:
		a.adminFailed(w, "sharing a course", err)
	default:
		http.Redirect(w, r, "/library", http.StatusSeeOther)
	}
}

func (a *app) removeCourse(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	err = a.sm.Accounts.AuditShare(UserID(r), "unshare", func() error { return a.settings.Library.Remove(n) })
	if err != nil && !errors.Is(err, domain.ErrNotFound) { // already gone is what was asked for
		a.adminFailed(w, "removing a shared course", err)
		return
	}
	http.Redirect(w, r, "/library", http.StatusSeeOther)
}
