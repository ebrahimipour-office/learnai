package httpserver

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"learninghub/internal/domain"
	"learninghub/internal/render"
	"learninghub/internal/services/lessons"
	"learninghub/internal/viz"
)

// lessonPart is a render.Part as one page shows it. Question is set instead of Block for a question. The parts
// are cached for every page view, so the learner's answer is added here (docs/lesson-visuals.md §6).
type lessonPart struct {
	render.Part
	Question *lessonCheck
}

// lessonCheck is a question inside a lesson (T27.7). Before an answer the template may show neither the correct
// option nor any feedback; after a wrong one only the feedback of that option, so trying again means something.
type lessonCheck struct {
	*viz.Check
	Key, SHA         string
	CSRF             string // set by render
	TopicID, Version int64
	Chosen           int  // index of the last choice; -1 = not answered
	Form             bool // false: shown without a form
	Error            string
}

func (c *lessonCheck) Answered() bool { return c.Chosen >= 0 && c.Chosen < len(c.Options) }

// Right reports whether the last choice is the correct one.
func (c *lessonCheck) Right() bool { return c.Answered() && c.Options[c.Chosen].Correct }

// Choice is the last choice; call it only when Answered.
func (c *lessonCheck) Choice() viz.Option { return c.Options[c.Chosen] }

// lessonParts adds the learner's answers to the questions among parts.
func (a *app) lessonParts(r *http.Request, parts []render.Part, topicID, version int64, form bool) []lessonPart {
	out := make([]lessonPart, len(parts))
	var answers map[lessons.QuestionID]int
	for i, p := range parts {
		out[i].Part = p
		if p.Block == nil || p.Block.Check == nil {
			continue
		}
		if answers == nil {
			var err error
			if answers, err = lessons.Answers(r.Context(), a.settings.DB.Reader(), topicID, version); err != nil {
				slog.Error("loading lesson answers", "topic", topicID, "error", err) // the questions still show
				answers = map[lessons.QuestionID]int{}
			}
		}
		q := &lessonCheck{Check: p.Block.Check, Key: p.Block.Key, SHA: p.Block.SHA256, TopicID: topicID, Version: version, Chosen: -1, Form: form}
		if c, ok := answers[lessons.QuestionID{Key: q.Key, SHA256: q.SHA}]; ok {
			q.Chosen = c
		}
		out[i].Question = q
	}
	return out
}

// answerCheck records the answer to a question inside a lesson (T27.7). htmx gets the question alone; a plain
// form goes back to it.
func (a *app) answerCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	key := r.PathValue("key")
	version, verr := strconv.ParseInt(r.FormValue("version"), 10, 64)
	choice, cerr := strconv.Atoi(r.FormValue("choice"))
	if verr != nil || cerr != nil {
		http.Error(w, a.t("msg.answer.invalid"), http.StatusBadRequest)
		return
	}
	b, err := lessons.Answer(r.Context(), a.settings.DB, a.root, id, version, lessons.QuestionID{Key: key, SHA256: r.FormValue("sha")}, choice)
	htmx := r.Header.Get("HX-Request") == "true"
	q := &lessonCheck{Check: b.Check, Key: key, SHA: b.SHA256, TopicID: id, Version: version, Chosen: choice, Form: true}
	status := http.StatusOK
	switch {
	case errors.Is(err, domain.ErrNotFound):
		http.NotFound(w, r)
		return
	case errors.Is(err, domain.ErrInvalidInput):
		http.Error(w, a.t("msg.answer.invalid"), http.StatusBadRequest)
		return
	case errors.Is(err, lessons.ErrQuestionChanged):
		status = http.StatusConflict
		q.Error = a.t("msg.check.changed")
	case err != nil:
		slog.Error("answering a lesson question", "topic", id, "key", key, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	if htmx {
		a.render(w, status, "topic", "lesson-check-swap", &pageData{Parts: []lessonPart{{Question: q}}})
		return
	}
	if status == http.StatusOK {
		http.Redirect(w, r, "/topics/"+strconv.FormatInt(id, 10)+"/lesson?v="+strconv.FormatInt(version, 10)+"#viz-"+key, http.StatusSeeOther)
		return
	}
	d, err := a.panelData(r, id, "", nil) // the lesson as it is now
	if err != nil {
		slog.Error("loading topic panel", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	a.fillLesson(r, d)
	a.fillNote(r, d)
	d.Error = q.Error
	a.render(w, status, "topic", "layout", d)
}
