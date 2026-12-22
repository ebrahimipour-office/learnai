package httpserver

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"learninghub/internal/domain"
	"learninghub/internal/jobs"
)

// jobKinds and jobStatuses feed the /jobs filter selects (T20.6).
var (
	jobKinds    = []string{"lesson", "exercises", "evaluate", "roadmap_analyze", "chapter_detect", "qa", "flashcards", "drills", "project", "project_evaluate", "recall"}
	jobStatuses = []string{"queued", "running", "succeeded", "failed", "canceled"}
)

// showJobs lists job history, newest first, filtered by ?status=&kind=&topic= (T20.6).
func (a *app) showJobs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := jobs.Filter{Status: q.Get("status"), Kind: q.Get("kind")}
	f.TopicID, _ = strconv.ParseInt(q.Get("topic"), 10, 64)
	f.Page, _ = strconv.Atoi(q.Get("page"))
	list, more, err := a.runner.List(r.Context(), f)
	if err != nil {
		slog.Error("listing jobs", "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	a.render(w, http.StatusOK, "jobs", "layout", &pageData{Title: a.t("jobs.title"), JobList: list, JobFilter: f, JobMore: more,
		JobKinds: jobKinds, JobStatuses: jobStatuses})
}

// showJob is one job's detail page: params, steps, error, tool, tokens and the retry chain.
func (a *app) showJob(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	d, err := a.runner.GetDetail(r.Context(), id)
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("loading job detail", "job", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	a.render(w, http.StatusOK, "jobs", "layout", &pageData{Title: a.t("jobs.detail", a.digits(strconv.FormatInt(id, 10))), JobDetail: d})
}

// jobWait says why a queued job has not started; "" when there is nothing to say (FR-28).
func (a *app) jobWait(i *jobs.Info) string {
	switch {
	case i.Status != string(domain.JobStatusQueued):
		return ""
	case i.OverBudget && a.keyMissing(): // the runner holds the queue for both reasons
		return a.t("aikey.need")
	case i.OverBudget:
		return a.t("job.overbudget")
	case !a.settings.Server:
		return ""
	case i.ServerFull:
		return a.t("job.wait.server")
	case i.Ahead > 0:
		return a.t("job.wait.ahead", a.digits(strconv.Itoa(i.Ahead)))
	}
	return ""
}
