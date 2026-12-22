package httpserver

import (
	"cmp"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"learninghub/internal/domain"
	"learninghub/internal/jobs"
	"learninghub/internal/services/topics"
)

// batchView is the batch page: a preview, the result of queueing, or of canceling (T17.3, TDD §15.3).
type batchView struct {
	RoadmapID, GroupID int64
	Kind               string
	topics.Batch
	Queue         int   // preview: jobs a confirm queues, at most batch_max
	Estimate      int64 // preview: Queue × mean tokens of recent jobs of Kind
	EstimateKnown bool
	BudgetOn      bool
	BudgetLeft    int64 // today's budget not yet spent; may be negative

	Done         bool  // queued: the result is shown
	Queued, Left int   // jobs queued; eligible topics past batch_max
	BatchID      int64 // first queued job; 0 = none queued
	Canceled     int
	CancelDone   bool
}

var batchKinds = map[string]domain.JobKind{"lesson": domain.JobKindLesson, "exercises": domain.JobKindExercises}

// batchJobs previews, then with confirm=1 queues, one lesson or exercises job per eligible topic of a roadmap or chapter.
func (a *app) batchJobs(w http.ResponseWriter, r *http.Request) {
	rid, ok := pathID(r)
	kind, kok := batchKinds[r.FormValue("kind")]
	var gid int64
	if g := r.FormValue("group"); g != "" {
		var err error
		if gid, err = strconv.ParseInt(g, 10, 64); err != nil || gid < 1 {
			kok = false
		}
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !kok {
		http.Error(w, a.t("msg.batch.invalid"), http.StatusBadRequest)
		return
	}
	b, err := a.topics.BatchTopics(r.Context(), rid, gid, kind)
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("listing batch topics", "roadmap", rid, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	v := &batchView{RoadmapID: rid, GroupID: gid, Kind: string(kind), Batch: b}
	limit := cmp.Or(a.settings.BatchMax, 20)
	if r.FormValue("confirm") != "1" {
		db := a.settings.DB.Reader()
		v.Queue = min(len(b.IDs), limit)
		avg, known, err := jobs.AvgTokens(r.Context(), db, kind)
		if err != nil {
			slog.Error("averaging job tokens", "error", err) // the estimate shows as unknown
		}
		v.Estimate, v.EstimateKnown = int64(v.Queue)*avg, known && err == nil
		budget := a.tokenBudget(r.Context())
		if v.BudgetOn = budget > 0; v.BudgetOn {
			today, err := jobs.TokensSince(r.Context(), db, jobs.DayStart(time.Now()))
			if err != nil {
				slog.Error("summing today's tokens", "error", err)
			}
			v.BudgetLeft = budget - today
		}
		a.render(w, http.StatusOK, "batch", "layout", &pageData{Title: a.t("msg.title.batch"), Batch: v})
		return
	}
	v.Done = true
	for i, id := range b.IDs {
		if v.Queued == limit {
			v.Left = len(b.IDs) - i
			break
		}
		p := map[string]any{}
		if kind == domain.JobKindExercises {
			p["confirm_new_version"], p["count"] = false, 0 // as generateExercises with no current set and the default count
		} else {
			p["confirm_regenerate"] = false
		}
		if v.BatchID > 0 {
			p["batch"] = v.BatchID
		}
		params, _ := json.Marshal(p)
		jid, err := a.runner.Enqueue(r.Context(), jobs.Job{Kind: kind, Scope: topics.Scope(id), TopicID: id, Params: params})
		switch {
		case errors.Is(err, domain.ErrScopeBusy):
			v.Skipped++
		case errors.Is(err, domain.ErrQuota):
			http.Error(w, a.t("editor.err.quota")+" "+a.t("msg.batch.partial", v.Queued), http.StatusUnprocessableEntity)
			return
		case err != nil:
			slog.Error("queueing batch job", "topic", id, "error", err)
			http.Error(w, a.t("msg.batch.partial", v.Queued), http.StatusInternalServerError)
			return
		default:
			v.Queued++
			if v.BatchID == 0 { // mark the first job too, so its auto-retry (same params) is in the batch (CR-67)
				v.BatchID = jid
				if _, err := a.settings.DB.Writer().ExecContext(r.Context(), `UPDATE jobs SET params = json_set(params, '$.batch', ?1) WHERE id = ?1`, jid); err != nil {
					slog.Error("marking batch job", "job", jid, "error", err) // only cancel batch of its auto-retry is lost
				}
			}
		}
	}
	a.render(w, http.StatusOK, "batch", "layout", &pageData{Title: a.t("msg.title.batch"), Batch: v})
}

// cancelBatch cancels the batch's still-queued jobs; running ones are left alone. CSRF is checked by the middleware.
func (a *app) cancelBatch(w http.ResponseWriter, r *http.Request) {
	rid, ok := pathID(r)
	batch, err := strconv.ParseInt(r.PathValue("batch"), 10, 64)
	if !ok || err != nil || batch < 1 {
		http.NotFound(w, r)
		return
	}
	ids, err := a.topics.BatchQueued(r.Context(), rid, batch)
	if err != nil {
		slog.Error("listing batch jobs", "batch", batch, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	v := &batchView{RoadmapID: rid, CancelDone: true}
	for _, id := range ids {
		switch ok, err := a.runner.CancelQueued(r.Context(), id); { // started meanwhile: not ours to stop
		case err != nil:
			slog.Error("canceling batch job", "job", id, "error", err)
		case ok:
			v.Canceled++
		}
	}
	a.render(w, http.StatusOK, "batch", "layout", &pageData{Title: a.t("msg.title.batch"), Batch: v})
}

// setTarget stores or clears (empty "target") a roadmap's target date and returns to /topics (T21.9).
func (a *app) setTarget(w http.ResponseWriter, r *http.Request) {
	rid, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	date := r.FormValue("target")
	if _, err := time.Parse(time.DateOnly, date); date != "" && err != nil {
		http.Error(w, a.t("msg.target.invalid"), http.StatusBadRequest)
		return
	}
	switch err := a.topics.SetTarget(r.Context(), rid, date); {
	case errors.Is(err, domain.ErrNotFound):
		http.NotFound(w, r)
		return
	case err != nil:
		slog.Error("setting roadmap target", "roadmap", rid, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/topics", http.StatusSeeOther)
}
