package httpserver

import (
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"learninghub/internal/domain"
	"learninghub/internal/jobs"
	"learninghub/internal/render"
	"learninghub/internal/services/topics"
)

// maxPrediction caps a predicted output; the real one is capped at 4 KiB by the sandbox.
const maxPrediction = 8 << 10

// drillReveal is a recorded prediction with the real result (T16.5); Explanation is sanitized by render.Markdown.
type drillReveal struct {
	*topics.DrillAnswer
	Explanation template.HTML
	DiffLine    int // first line where an output prediction differs from the real output; 0 = none
}

// fillDrills loads the «پیش‌بینی خروجی» section and the answer in ?answer= under the lesson.
func (a *app) fillDrills(r *http.Request, d *pageData) {
	if d.RunTests = a.settings.RunTests; !d.RunTests {
		return
	}
	var err error
	if d.Drills, err = a.topics.Drills(r.Context(), d.Panel.ID, time.Now()); err != nil {
		slog.Error("loading drills", "topic", d.Panel.ID, "error", err) // the lesson still shows
	}
	if d.GoTopic, err = a.topics.GoTopic(r.Context(), d.Panel.ID, false); err != nil {
		slog.Error("checking Go exercises", "topic", d.Panel.ID, "error", err)
	}
	id, _ := strconv.ParseInt(r.URL.Query().Get("answer"), 10, 64)
	if id <= 0 {
		return
	}
	ans, err := a.topics.DrillAnswer(r.Context(), d.Panel.ID, id)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			slog.Error("loading drill answer", "topic", d.Panel.ID, "answer", id, "error", err)
		}
		return
	}
	d.Reveal = newReveal(ans)
}

func newReveal(ans *topics.DrillAnswer) *drillReveal {
	rv := &drillReveal{DrillAnswer: ans, Explanation: render.Markdown([]byte(ans.Explanation))}
	if ans.Choice == "output" && ans.Kind == "output" {
		rv.DiffLine = topics.DiffLine(ans.Prediction, ans.Expected)
	}
	return rv
}

// buildDrills queues a drills job on the current lesson (T16.5); it runs AI code, so only with run_tests on.
func (a *app) buildDrills(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	p, err := a.topics.Panel(r.Context(), id)
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("loading topic", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	switch {
	case !a.settings.RunTests:
		a.respond(w, r, http.StatusBadRequest, id, nil, a.t("msg.drills.run_tests_off"))
		return
	case len(p.Lessons) == 0:
		a.respond(w, r, http.StatusConflict, id, nil, a.t("msg.need_lesson.exercises"))
		return
	}
	if ok, err := a.topics.GoTopic(r.Context(), id, false); err != nil {
		slog.Error("checking Go exercises", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	} else if !ok {
		a.respond(w, r, http.StatusUnprocessableEntity, id, nil, a.t("msg.drills.go_only"))
		return
	}
	_, err = a.runner.Enqueue(r.Context(), jobs.Job{Kind: domain.JobKindDrills, Scope: topics.Scope(id), TopicID: id, Params: []byte("{}")})
	a.afterEnqueue(w, r, id, err)
}

// answerDrill records a prediction and shows the real result under the lesson (T16.5).
func (a *app) answerDrill(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	drill, err := strconv.ParseInt(r.PathValue("drill"), 10, 64)
	if !ok || err != nil {
		http.NotFound(w, r)
		return
	}
	choice, pred := r.FormValue("choice"), r.FormValue("prediction")
	conf, confErr := strconv.Atoi(r.FormValue("confidence"))
	if !topics.DrillChoices[choice] || confErr != nil || conf < 1 || conf > 3 || len(pred) > maxPrediction {
		http.Error(w, a.t("msg.answer.invalid"), http.StatusBadRequest)
		return
	}
	ans, err := a.topics.AnswerDrill(r.Context(), id, drill, choice, pred, conf, time.Now())
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("answering drill", "topic", id, "drill", drill, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	to := "/topics/" + strconv.FormatInt(id, 10) + "#drills"
	switch review := r.FormValue("return") == "review"; { // only this exact value: no open redirect
	case review && ans > 0:
		to = "/review?topic=" + strconv.FormatInt(id, 10) + "&answer=" + strconv.FormatInt(ans, 10) + "#drill-result"
	case review:
		to = "/review"
	case ans > 0:
		to = "/topics/" + strconv.FormatInt(id, 10) + "?answer=" + strconv.FormatInt(ans, 10) + "#drill-result"
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}
