package httpserver

import (
	"cmp"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"learninghub/internal/domain"
	"learninghub/internal/jobs"
	"learninghub/internal/render"
	"learninghub/internal/services/flashcards"
	"learninghub/internal/services/lessons"
	"learninghub/internal/services/qa"
	"learninghub/internal/services/recall"
	"learninghub/internal/services/topics"
)

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// tabJobKind is the one job kind whose card a tab shows (B7); suggestions has none.
var tabJobKind = map[string]domain.JobKind{
	"": domain.JobKindLesson, "exercises": domain.JobKindExercises, "answers": domain.JobKindExercises, "reports": domain.JobKindEvaluate,
	"project": domain.JobKindProject,
}

var lessonTabKinds = map[string][]domain.JobKind{"": {domain.JobKindQA, domain.JobKindFlashcards, domain.JobKindDrills, domain.JobKindRecall}, "reports": {domain.JobKindQA}, "project": {domain.JobKindProjectEvaluate}}

// panelData loads the topic and its tab's latest job; job overrides the latest one when non-nil.
func (a *app) panelData(r *http.Request, id int64, tab string, job *jobs.Info) (*pageData, error) {
	load := a.topics.Panel
	if job != nil && r.URL.Query().Get("poll") == "1" && r.Header.Get("HX-Request") == "true" {
		load = a.topics.JobPanel // the 2s job card poll renders only job-response (T13.10)
	}
	p, err := load(r.Context(), id)
	if err != nil {
		return nil, err
	}
	if kind, ok := tabJobKind[tab]; ok && job == nil {
		if job, err = a.runner.Latest(r.Context(), topics.Scope(id), kind); err != nil {
			return nil, err
		}
		// T10.21, T11.3: question and card jobs show under the lesson too, whichever ran last
		for _, k := range lessonTabKinds[tab] {
			q, err := a.runner.Latest(r.Context(), topics.Scope(id), k)
			if err != nil {
				return nil, err
			}
			if q != nil && (job == nil || q.ID > job.ID) {
				job = q
			}
		}
	}
	if job == nil && r.Method == http.MethodGet { // a page view, not a job response
		if err := a.topics.Touch(r.Context(), id); err != nil {
			slog.Warn("recording topic open", "topic", id, "error", err) // the card is a convenience; still show the page
		}
	}
	title := a.label("label.tab", cmp.Or(tab, "lesson")) + " · " + p.Title
	if job != nil && job.Active() {
		title = a.label("label.job_status", job.Status) + " · " + title // T10.13: visible on a background browser tab
	}
	c := a.settings.Exercises
	d := &pageData{Title: title, Panel: p, Job: job, Tab: tab, CountMin: c.CountMin, CountMax: c.CountMax, MaxQuestion: qa.MaxQuestion}
	if tab == "" {
		if d.HasHistory, err = a.topics.HasLessonHistory(r.Context(), id); err != nil {
			return nil, err
		}
	}
	if tab == "" && p.Status == string(domain.StatusEvaluated) {
		if d.Step, err = a.topics.NextStep(r.Context(), id, cmp.Or(a.settings.Review.MasteryAt, 85)); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func (a *app) showTopic(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	d, err := a.panelData(r, id, "", nil)
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("loading topic panel", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	if d.MergeFrom, err = a.topics.MergeCandidates(r.Context(), id); err != nil {
		slog.Error("listing merge candidates", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	d.Section = sectionOf(r, d.Job)
	a.fillLesson(r, d)
	a.fillNote(r, d)
	a.render(w, http.StatusOK, "topic", "layout", d)
}

func (a *app) fillNote(r *http.Request, d *pageData) {
	var err error
	if d.Note, err = a.topics.Note(r.Context(), d.Panel.ID); err != nil {
		slog.Error("reading topic note", "topic", d.Panel.ID, "error", err) // the lesson still shows
	}
	d.NoteText = d.Note.Text
}

// saveNote writes the learner's note as the next notes-NNNN.md (T21.5). A stale sha (the note
// changed in another tab or on disk) is 409 and writes nothing; the edit stays in the box.
func (a *app) saveNote(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	text := strings.ReplaceAll(r.FormValue("note"), "\r\n", "\n") // browsers send CRLF from <textarea>
	status, msg := 0, ""
	if len(text) > topics.NoteMax || !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		status, msg = http.StatusUnprocessableEntity, "msg.note.invalid"
	} else if !a.admit(len(text)) {
		status, msg = http.StatusUnprocessableEntity, "editor.err.quota"
	} else if err := a.topics.SaveNote(r.Context(), id, text, r.FormValue("sha")); errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if errors.Is(err, topics.ErrNoteChanged) {
		status, msg = http.StatusConflict, "msg.note.changed"
	} else if err != nil {
		slog.Error("saving topic note", "topic", id, "error", err)
		status, msg = http.StatusInternalServerError, "msg.note.save_failed"
	}
	if status == 0 {
		http.Redirect(w, r, "/topics/"+strconv.FormatInt(id, 10)+"#notes", http.StatusSeeOther)
		return
	}
	d, err := a.panelData(r, id, "", nil)
	if err != nil {
		slog.Error("loading topic panel", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	a.fillLesson(r, d)
	a.fillNote(r, d)
	if utf8.ValidString(text) {
		d.NoteText = text
	}
	d.Error = a.t(msg)
	a.render(w, status, "topic", "layout", d)
}

// showSource is the chapter text tab (§12.9): source.md as on disk now; no job card (T7.0.e).
func (a *app) showSource(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	d, err := a.panelData(r, id, "source", nil)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && d.Panel.Source == nil) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("loading topic panel", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	if m, err := a.md.get(d.Panel.Source.RelPath); err != nil {
		slog.Warn("reading chapter source", "path", d.Panel.Source.RelPath, "error", err)
		d.Error = a.fileError(err, "msg.file.source_missing", d.Panel.Source.RelPath)
	} else {
		d.Lesson = m.HTML
	}
	a.render(w, http.StatusOK, "topic", "layout", d)
}

// qaShown caps the questions rendered (goldmark+bluemonday each) on a lesson page view (T13.12).
const qaShown = 30

// fillLesson renders the version in ?v= (default: current). The file is the user's, so it may be gone or edited.
func (a *app) fillLesson(r *http.Request, d *pageData) {
	pickLesson(r, d)
	if d.Viewing == nil {
		return
	}
	a.fillQuestions(r, d)
	var err error
	if d.Recalls, err = recall.List(r.Context(), a.settings.DB.Reader(), d.Panel.ID, 5); err != nil {
		slog.Error("loading recalls", "topic", d.Panel.ID, "error", err)
	}
	if d.Deck, err = a.topics.Deck(r.Context(), d.Panel.ID, time.Now()); err != nil {
		slog.Error("loading flashcards", "topic", d.Panel.ID, "error", err)
	}
	if d.Deck != nil {
		for _, c := range d.Deck.Due {
			d.Cards = append(d.Cards, cardRow{c.ID, c.Box, c.From, render.Markdown([]byte(c.Front)), render.Markdown([]byte(c.Back))})
		}
	}
	a.fillDrills(r, d)
	a.readLesson(r, d, true)
}

// pickLesson sets the version in ?v=, by default the current one.
func pickLesson(r *http.Request, d *pageData) {
	want, _ := strconv.ParseInt(r.URL.Query().Get("v"), 10, 64)
	for i := range d.Panel.Lessons {
		v := &d.Panel.Lessons[i]
		if (want == 0 && v.Current) || v.Version == want {
			d.Viewing = v
			break
		}
	}
}

// fillQuestions loads the questions about the lesson: the newest ones, or all with ?qa=all.
func (a *app) fillQuestions(r *http.Request, d *pageData) {
	limit := qaShown + 1 // one extra tells whether «نمایش همه» is needed
	if r.URL.Query().Get("qa") == "all" {
		limit = -1
	}
	qs, err := a.topics.Questions(r.Context(), d.Panel.ID, 0, limit)
	if err != nil {
		slog.Error("loading lesson questions", "topic", d.Panel.ID, "error", err) // the lesson still shows
	}
	if limit > 0 && len(qs) > qaShown {
		qs, d.QAMore = qs[:qaShown], true
	}
	for _, q := range qs {
		d.Questions = append(d.Questions, qaRow{q.Question, q.CreatedAt, q.Version, render.Markdown([]byte(q.AnswerMD))})
	}
}

// readLesson renders the lesson version shown; form is false where its questions may only be read.
func (a *app) readLesson(r *http.Request, d *pageData, form bool) {
	m, err := a.md.lesson(d.Viewing.RelPath)
	if err != nil {
		slog.Warn("reading lesson file", "path", d.Viewing.RelPath, "error", err)
		d.Error = a.fileError(err, "msg.file.lesson_missing", d.Viewing.RelPath)
		return
	}
	d.Parts, d.TOC = a.lessonParts(r, m.Parts, d.Panel.ID, d.Viewing.Version, form), m.TOC
}

// jobSections maps the lesson-tab job forms (path …/jobs/{kind}) and job kinds to the section that shows their status (F-25).
var jobSections = map[string]string{"qa": "qa", "recall": "recall", "flashcards": "cards", "drills": "drills"}

// sectionOf is the lesson section of a form's path, else of the job's kind; "" outside the lesson tab.
func sectionOf(r *http.Request, job *jobs.Info) string {
	if tabOf(r) != "" {
		return ""
	}
	_, kind, _ := strings.Cut(r.URL.Path, "/jobs/")
	if s, ok := jobSections[kind]; ok || job == nil {
		return s
	}
	return jobSections[string(job.Kind)]
}

// respond answers a job action: htmx gets the job-area fragment with status; a plain form
// is redirected back to the panel (at its section, F-25) on success or shown the panel with the notice.
func (a *app) respond(w http.ResponseWriter, r *http.Request, status int, topicID int64, job *jobs.Info, notice string) {
	if r.Header.Get("HX-Request") != "true" && status < 300 {
		to := "/topics/" + strconv.FormatInt(topicID, 10)
		if s := sectionOf(r, job); s != "" {
			to += "#" + s
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	d, err := a.panelData(r, topicID, tabOf(r), job)
	if err != nil {
		slog.Error("loading topic panel", "topic", topicID, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	d.Notice = notice
	d.Section = sectionOf(r, d.Job)
	q := r.URL.Query()
	done := d.Job != nil && !d.Job.Active()
	if d.Section == "" {
		d.Dirty = done && q.Get("dirty") != ""
	} else { // F-25: only unsent text in the job's own section holds back its re-render
		d.Dirty = done && slices.Contains(strings.Fields(q.Get("dirty")), d.Section)
		d.Swap = done && !d.Dirty && q.Get("poll") == "1" && d.Job.Status == string(domain.JobStatusSucceeded)
	}
	if d.Swap { // the poll loaded the trimmed panel; the section needs the full one
		if d.Panel, err = a.topics.Panel(r.Context(), topicID); err != nil {
			slog.Error("loading topic panel", "topic", topicID, "error", err)
			http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
			return
		}
		a.fillLesson(r, d)
	}
	if r.Header.Get("HX-Request") == "true" {
		a.render(w, status, "topic", "job-response", d)
		return
	}
	d.Error = notice
	if d.Tab == "project" {
		if err := a.fillProject(r, d); err != nil {
			slog.Error("loading chapter project", "topic", topicID, "error", err)
		}
	} else if d.Tab == "suggestions" {
		if d.Suggestions, err = a.topics.Suggestions(r.Context(), topicID); err != nil {
			slog.Error("loading suggestions", "topic", topicID, "error", err)
		}
	} else if d.Tab != "" {
		if err := a.fillSet(r, d); err != nil {
			slog.Error("loading exercise set", "topic", topicID, "error", err)
		}
	} else {
		a.fillLesson(r, d)
		a.fillNote(r, d)
	}
	a.render(w, status, "topic", "layout", d)
}

// bodyTooLarge is the 413 of SecurityMiddleware (CR-77): topic forms get it as their usual notice, so
// #job-area survives. It runs before the mux, hence no PathValue.
func (a *app) bodyTooLarge(w http.ResponseWriter, r *http.Request) {
	idText, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/topics/"), "/")
	if id, err := strconv.ParseInt(idText, 10, 64); err == nil && r.Method == http.MethodPost {
		a.respond(w, r, http.StatusRequestEntityTooLarge, id, nil, a.t("msg.body.too_large"))
		return
	}
	http.Error(w, a.t("msg.body.too_large"), http.StatusRequestEntityTooLarge)
}

func (a *app) generateLesson(w http.ResponseWriter, r *http.Request) {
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
	confirm := r.FormValue("confirm_regenerate") == "1"
	if len(p.Lessons) > 0 && !confirm {
		a.respond(w, r, http.StatusConflict, id, nil, a.t("msg.lesson.need_confirm"))
		return
	}
	note := strings.TrimSpace(r.FormValue("note"))
	if !utf8.ValidString(note) || utf8.RuneCountInString(note) > lessons.MaxNote {
		a.respond(w, r, http.StatusUnprocessableEntity, id, nil, a.t("msg.lesson.note", lessons.MaxNote))
		return
	}
	params, _ := json.Marshal(lessons.Params{ConfirmRegenerate: confirm, Note: note, UseResults: r.FormValue("use_results") == "1"})
	_, err = a.runner.Enqueue(r.Context(), jobs.Job{Kind: domain.JobKindLesson, Scope: topics.Scope(id), TopicID: id, Params: params})
	a.afterEnqueue(w, r, id, err)
}

// qaRow is one answered question under the lesson; Answer is sanitized by render.Markdown.
type qaRow struct {
	Question, CreatedAt string
	Version             int64
	Answer              template.HTML
}

// askQuestion queues a qa job about the current lesson (T10.21) or, with attempt_item_id, about that item's report (T18.4).
func (a *app) askQuestion(w http.ResponseWriter, r *http.Request) {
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
	var item int64
	if v := r.FormValue("attempt_item_id"); v != "" {
		item, _ = strconv.ParseInt(v, 10, 64)
		if _, err := a.topics.ReportItemOf(r.Context(), id, item); errors.Is(err, domain.ErrNotFound) {
			http.NotFound(w, r)
			return
		} else if err != nil {
			slog.Error("loading report item", "topic", id, "item", item, "error", err)
			http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
			return
		}
	}
	q, err := qa.CheckQuestion(r.FormValue("question"))
	if err != nil {
		a.respond(w, r, http.StatusUnprocessableEntity, id, nil, a.digits(a.t("msg.qa.length", qa.MaxQuestion)))
		return
	}
	if len(p.Lessons) == 0 {
		a.respond(w, r, http.StatusConflict, id, nil, a.t("msg.need_lesson.qa"))
		return
	}
	params, _ := json.Marshal(qa.Params{Question: q, AttemptItemID: item})
	_, err = a.runner.Enqueue(r.Context(), jobs.Job{Kind: domain.JobKindQA, Scope: topics.Scope(id), TopicID: id, Params: params})
	a.afterEnqueue(w, r, id, err)
}

// buildRecall saves the learner's blank-page recall text and checks it against the lesson keywords (T21.6).
func (a *app) buildRecall(w http.ResponseWriter, r *http.Request) {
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
	text, err := recall.CheckText(r.FormValue("text"))
	if err != nil {
		a.respond(w, r, http.StatusUnprocessableEntity, id, nil, a.t("msg.recall.empty"))
		return
	}
	if len(p.Lessons) == 0 {
		a.respond(w, r, http.StatusConflict, id, nil, a.t("msg.need_lesson.qa"))
		return
	}
	params, _ := json.Marshal(recall.Params{Text: text})
	_, err = a.runner.Enqueue(r.Context(), jobs.Job{Kind: domain.JobKindRecall, Scope: topics.Scope(id), TopicID: id, Params: params})
	a.afterEnqueue(w, r, id, err)
}

// cardRow is one due review card; Front and Back are sanitized by render.Markdown.
type cardRow struct {
	ID          int64
	Box         int
	From        int // lesson version of an older lesson; 0 = current
	Front, Back template.HTML
}

// buildCards queues a flashcards job from the current lesson's keywords (T11.3).
func (a *app) buildCards(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	d, err := a.topics.Deck(r.Context(), id, time.Now())
	if err != nil {
		slog.Error("loading flashcards", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	var p flashcards.Params
	if v := r.FormValue("attempt_id"); v != "" { // T20.8: cards from one attempt's mistakes; allowed even when lesson cards exist
		if p.AttemptID, err = strconv.ParseInt(v, 10, 64); err != nil || p.AttemptID <= 0 {
			http.Error(w, a.t("msg.answer.invalid"), http.StatusBadRequest)
			return
		}
		switch err := a.topics.Mistakes(r.Context(), id, p.AttemptID, cmp.Or(a.settings.Review.ScoreBelow, 70)); {
		case errors.Is(err, domain.ErrNotFound):
			http.NotFound(w, r)
			return
		case errors.Is(err, domain.ErrInvalidInput):
			a.respond(w, r, http.StatusUnprocessableEntity, id, nil, a.t("msg.cards.no_mistakes"))
			return
		case err != nil:
			slog.Error("loading mistakes", "topic", id, "error", err)
			http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
			return
		}
	}
	switch {
	case d.Keywords == 0:
		a.respond(w, r, http.StatusConflict, id, nil, a.t("msg.cards.no_keywords"))
		return
	case d.Current > 0 && p.AttemptID == 0:
		a.respond(w, r, http.StatusConflict, id, nil, a.t("msg.cards.exist"))
		return
	}
	params, _ := json.Marshal(p)
	_, err = a.runner.Enqueue(r.Context(), jobs.Job{Kind: domain.JobKindFlashcards, Scope: topics.Scope(id), TopicID: id, Params: params})
	a.afterEnqueue(w, r, id, err)
}

// retireCards hides the cards and drills of older lesson versions (T20.2); confirm=1 is required.
func (a *app) retireCards(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.FormValue("confirm") != "1" {
		http.Error(w, a.t("msg.answer.invalid"), http.StatusBadRequest)
		return
	}
	if err := a.topics.RetireCards(r.Context(), id, time.Now()); err != nil {
		slog.Error("retiring cards", "topic", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/topics/"+strconv.FormatInt(id, 10)+"#cards", http.StatusSeeOther)
}

// gradeCard records «بلد بودم» (knew=1) or «بلد نبودم» (knew=0) for a card and returns to the cards (T11.3).
func (a *app) gradeCard(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	card, err := strconv.ParseInt(r.PathValue("card"), 10, 64)
	grade, gradeErr := strconv.Atoi(r.FormValue("grade"))
	if !ok || err != nil {
		http.NotFound(w, r)
		return
	}
	box, boxErr := strconv.Atoi(r.FormValue("box"))
	if gradeErr != nil || grade < 1 || grade > 4 || boxErr != nil {
		http.Error(w, a.t("msg.answer.invalid"), http.StatusBadRequest)
		return
	}
	err = a.topics.GradeCard(r.Context(), id, card, box, grade, time.Now())
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		slog.Error("grading flashcard", "topic", id, "card", card, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return
	}
	to := "/topics/" + strconv.FormatInt(id, 10) + "#cards"
	if r.FormValue("return") == "review" { // only this exact value: no open redirect
		to = "/review"
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (a *app) afterEnqueue(w http.ResponseWriter, r *http.Request, topicID int64, err error) {
	switch {
	case err == nil:
		a.respond(w, r, http.StatusAccepted, topicID, nil, "")
	case errors.Is(err, domain.ErrScopeBusy):
		a.respond(w, r, http.StatusConflict, topicID, nil, a.t("msg.topic.busy"))
	case errors.Is(err, domain.ErrInvalidState):
		a.respond(w, r, http.StatusConflict, topicID, nil, a.t("msg.job.retry_failed_only"))
	case errors.Is(err, domain.ErrQuota):
		a.respond(w, r, http.StatusUnprocessableEntity, topicID, nil, a.t("editor.err.quota"))
	default:
		slog.Error("enqueueing job", "topic", topicID, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
	}
}

// loadJob returns the job in {id}; only topic jobs have a card (roadmap_analyze shows on its draft page).
func (a *app) loadJob(w http.ResponseWriter, r *http.Request) *jobs.Info {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return nil
	}
	j, err := a.runner.Get(r.Context(), id)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && j.TopicID == 0) {
		http.NotFound(w, r)
		return nil
	}
	if err != nil {
		slog.Error("loading job", "job", id, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
		return nil
	}
	return j
}

// jobCard is polled every 2s while the job is active; once it ends the page reloads to show the
// result, or gets a link to it when it holds unsent text (dirty, CR-76). A lesson-section job
// (F-25) never reloads: respond re-renders its section instead.
func (a *app) jobCard(w http.ResponseWriter, r *http.Request) {
	j := a.loadJob(w, r)
	if j == nil {
		return
	}
	if q := r.URL.Query(); !j.Active() && q.Get("poll") == "1" && q.Get("dirty") == "" && sectionOf(r, j) == "" {
		w.Header().Set("HX-Refresh", "true")
	}
	a.respond(w, r, http.StatusOK, j.TopicID, j, "")
}

func (a *app) cancelJob(w http.ResponseWriter, r *http.Request) {
	j := a.loadJob(w, r)
	if j == nil {
		return
	}
	late, err := a.runner.Cancel(r.Context(), j.ID)
	switch {
	case errors.Is(err, domain.ErrInvalidState):
		a.respond(w, r, http.StatusConflict, j.TopicID, nil, a.t("msg.job.finished"))
	case err != nil:
		slog.Error("canceling job", "job", j.ID, "error", err)
		http.Error(w, a.t("msg.internal"), http.StatusInternalServerError)
	case late:
		a.respond(w, r, http.StatusOK, j.TopicID, nil, a.jobText(jobs.LateCancelMessage))
	default:
		a.respond(w, r, http.StatusOK, j.TopicID, nil, "")
	}
}

func (a *app) retryJob(w http.ResponseWriter, r *http.Request) {
	j := a.loadJob(w, r)
	if j == nil {
		return
	}
	_, err := a.runner.Retry(r.Context(), j.ID)
	a.afterEnqueue(w, r, j.TopicID, err)
}
