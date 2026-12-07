package httpserver

import (
	"errors"
	"log/slog"
	"net/http"

	"learninghub/internal/domain"
	"learninghub/internal/jobs"
	"learninghub/internal/services/topics"
)

// buildProject queues an end-of-chapter project (T19.2); only a chapter group of a tree roadmap gets one.
func (a *app) buildProject(w http.ResponseWriter, r *http.Request) {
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
		http.Error(w, "خطای داخلی", http.StatusInternalServerError)
		return
	}
	chapter := false
	for _, c := range p.Children {
		chapter = chapter || !c.Archived
	}
	if !chapter {
		a.respond(w, r, http.StatusUnprocessableEntity, id, nil, "پروژه فصل فقط برای گروه فصل در نقشه درختی ساخته می‌شود.")
		return
	}
	_, err = a.runner.Enqueue(r.Context(), jobs.Job{Kind: domain.JobKindProject, Scope: topics.Scope(id), TopicID: id, Params: []byte("{}")})
	a.afterEnqueue(w, r, id, err)
}

// evaluateProject queues the grading of the topic's latest chapter project (T19.3); 422 without one.
func (a *app) evaluateProject(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	var n int
	if err := a.settings.DB.Reader().QueryRowContext(r.Context(), `SELECT COUNT(*) FROM projects WHERE topic_id = ?`, id).Scan(&n); err != nil {
		slog.Error("counting projects", "topic", id, "error", err)
		http.Error(w, "خطای داخلی", http.StatusInternalServerError)
		return
	}
	if n == 0 {
		a.respond(w, r, http.StatusUnprocessableEntity, id, nil, "این موضوع هنوز پروژه فصل ندارد.")
		return
	}
	_, err := a.runner.Enqueue(r.Context(), jobs.Job{Kind: domain.JobKindProjectEvaluate, Scope: topics.Scope(id), TopicID: id, Params: []byte("{}")})
	a.afterEnqueue(w, r, id, err)
}
