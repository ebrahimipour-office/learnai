package httpserver

import (
	"cmp"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"learninghub/internal/domain"
	"learninghub/internal/services/topics"
)

var statusOrder = []domain.TopicStatus{domain.StatusCreated, domain.StatusContentReady,
	domain.StatusExercisesReady, domain.StatusAnswered, domain.StatusEvaluated}

func (a *app) listTopics(w http.ResponseWriter, r *http.Request) {
	f := topics.Filter{Query: r.URL.Query().Get("q"), Status: r.URL.Query().Get("status"),
		Archived: r.URL.Query().Get("archived") == "1", MasteryAt: a.settings.Review.MasteryAt}
	if a.label("label.status", f.Status) == "" {
		f.Status = "" // unknown status: show everything rather than an empty page
	}
	tree, matched, total, err := a.topics.List(r.Context(), f)
	if err != nil {
		slog.Error("listing topics", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	opts := make([]ruleOption, len(statusOrder))
	for i, s := range statusOrder {
		opts[i] = ruleOption{Value: string(s), Label: a.label("label.status", string(s)), Selected: string(s) == f.Status}
	}
	data := &pageData{Title: a.t("msg.title.topics"), Query: f.Query, Status: f.Status, Archived: f.Archived, Statuses: opts,
		Topics: tree, BusyTopics: busyTopics(tree), Matched: matched, TopicTotal: total}
	if err := a.settings.DB.Reader().QueryRowContext(r.Context(),
		`SELECT NOT EXISTS (SELECT 1 FROM lesson_versions)`).Scan(&data.FirstRun); err != nil {
		slog.Error("checking first run", "error", err) // the guide is only a hint
	}
	data.Doctor = a.doctor()
	data.CanShare = a.settings.Library != nil && isAdmin(w)
	// A search keystroke (htmx) swaps only #topic-results; the resume card and «برای مرور» do not depend
	// on the query, so they are loaded for full pages only (T12.1).
	if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-History-Restore-Request") != "true" {
		a.render(w, http.StatusOK, "topics", "topic-results", data)
		return
	}
	if a.settings.Library != nil {
		if data.Library, err = a.settings.Library.List(); err != nil {
			slog.Error("listing shared courses", "error", err) // only a link depends on it
		}
	}
	if data.Resume, err = a.topics.Resume(r.Context()); err != nil {
		slog.Error("loading resume card", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	rc := a.settings.Review
	if data.Resume != nil && data.Resume.Status == string(domain.StatusEvaluated) {
		if data.Step, err = a.topics.NextStep(r.Context(), data.Resume.ID, cmp.Or(rc.MasteryAt, 85)); err != nil {
			slog.Error("loading next step", "error", err)
			http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
			return
		}
	}
	if data.Review, err = a.topics.Review(r.Context(), cmp.Or(rc.ScoreBelow, 70), cmp.Or(rc.StaleDays, 14), time.Now()); err != nil {
		slog.Error("loading review list", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	if data.DueCards, err = a.topics.DueCards(r.Context(), time.Now()); err != nil {
		slog.Error("loading due flashcards", "error", err) // the list still shows
	}
	if a.settings.RunTests { // off hides the drills section, so a link to it would lead nowhere
		if data.DueDrills, err = a.topics.DueDrills(r.Context(), time.Now()); err != nil {
			slog.Error("loading due drills", "error", err)
		}
	}
	for _, d := range append(data.DueCards, data.DueDrills...) {
		data.DueTotal += d.N
	}
	a.render(w, http.StatusOK, "topics", "layout", data)
}

// busyTopics lists the shown topics with a queued or running job; the page polls while there are any (CR-150).
func busyTopics(nodes []*topics.Node) (ids []int64) {
	for _, n := range nodes {
		if n.Kind == "topic" && n.Busy {
			ids = append(ids, n.ID)
		}
		ids = append(ids, busyTopics(n.Items)...)
	}
	return ids
}

func (a *app) archiveTopic(w http.ResponseWriter, r *http.Request)   { a.setArchived(w, r, true) }
func (a *app) unarchiveTopic(w http.ResponseWriter, r *http.Request) { a.setArchived(w, r, false) }

// mergeTopic hands this empty topic's place to an archived topic of the same roadmap (RK8, T11.2).
func (a *app) mergeTopic(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	from, err := strconv.ParseInt(r.FormValue("from"), 10, 64)
	if !ok || err != nil {
		http.Error(w, a.t("msg.topic.invalid"), http.StatusBadRequest)
		return
	}
	switch err := a.topics.Merge(r.Context(), id, from); {
	case err == nil:
		http.Redirect(w, r, "/topics/"+strconv.FormatInt(from, 10), http.StatusSeeOther)
	case errors.Is(err, domain.ErrInvalidState):
		http.Error(w, a.t("msg.topic.merge"), http.StatusConflict)
	default:
		slog.Error("merging topics", "topic", id, "from", from, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
	}
}

// setArchived changes only topics.state (T9.12) and goes back to the topic page.
func (a *app) setArchived(w http.ResponseWriter, r *http.Request, archived bool) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	err := a.topics.SetArchived(r.Context(), id, archived)
	switch {
	case err == nil:
		http.Redirect(w, r, "/topics/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	case errors.Is(err, domain.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, domain.ErrScopeBusy):
		d, err := a.panelData(r, id, "", nil)
		if err != nil {
			slog.Error("loading topic panel", "topic", id, "error", err)
			http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
			return
		}
		d.Error = a.t("msg.topic.busy_retry")
		a.fillLesson(r, d)
		a.fillNote(r, d)
		a.render(w, http.StatusConflict, "topic", "layout", d)
	default:
		slog.Error("archiving topic", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
	}
}
