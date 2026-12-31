package httpserver

import (
	"bytes"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"learninghub/internal/accounts"
	"learninghub/internal/domain"
	"learninghub/internal/render"
	"learninghub/internal/services/evaluation"
	"learninghub/internal/services/exercises"
	"learninghub/internal/services/recall"
	"learninghub/internal/services/topics"
)

// The topic page of the admin's view (T25.3, TDD §19.3). The data comes from the functions behind the
// learner's own pages, so texts and scores are equal. A file that cannot be read is an Err of its own
// section (FR-75); only a database error fails the page.

// learnerTabs are the tabs below the topic's address; "" is the lesson.
var learnerTabs = map[string]bool{"": true, "source": true, "exercises": true, "results": true, "project": true, "more": true}

// topicView is what the topic page shows besides pageData's fields.
type topicView struct {
	Base string // the topic's address
	Tab  string

	// exercises and answers
	Answers      []learnerAnswer
	QuestionsErr string // exercises.md; also on the results tab
	HintsErr     bool

	Graded *gradedAnswer // results: the exercise in ?ex=

	Runs  []projectRun // every grading of every version, newest first
	Files []learnerText

	ReportQs  []reportQA
	Note      *learnerText // nil = none
	CardStats topics.CardStat
}

// learnerText is a text file of the learner. It is never HTML.
type learnerText struct {
	Name  string
	Text  string
	Prose bool // written text, not code: wraps and follows its own direction
	Err   string
}

type learnerHint struct {
	HTML   template.HTML
	Opened bool
}

type learnerAnswer struct {
	exerciseRow
	Question  template.HTML
	AllHints  []learnerHint
	File      learnerText // the current answer, or version Shown
	Old       []int       // earlier versions, oldest first
	Shown     int         // 0 = current
	Starter   *learnerText
	NoStarter bool // the starter is not known (a file edited outside the browser)
}

type gradedAnswer struct {
	Question template.HTML
	Answer   learnerText // as it was graded
	Feedback template.HTML
	Err      string // the report cannot be read
	Current  string // status of the answer file against the graded one
}

type projectRun struct {
	Version, Attempt, Score int64 // Attempt 0 = never graded
	At                      string
}

type reportQA struct {
	qaRow
	SetVersion, AttemptNo int64
	ExID                  string
}

func (a *app) showLearnerTopic(w http.ResponseWriter, r *http.Request) {
	tab := r.PathValue("tab")
	id, err := strconv.ParseInt(r.PathValue("topic"), 10, 64)
	if err != nil || !learnerTabs[tab] {
		http.NotFound(w, r)
		return
	}
	u, course, la, done := a.openCourse(w, r)
	if la == nil {
		return
	}
	defer done()
	found, err := la.topics.HasTopic(r.Context(), course, id)
	if err != nil {
		a.adminFailed(w, "looking up a learner's topic", err)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	if !a.viewed(w, r, u.ID, course, id) {
		return
	}
	d, err := la.learnerTopic(r, u, course, id, tab)
	if errors.Is(err, domain.ErrNotFound) { // deleted since HasTopic
		http.NotFound(w, r)
		return
	}
	if err != nil {
		a.adminFailed(w, "reading a learner's topic", err)
		return
	}
	a.render(w, http.StatusOK, "admintopic", "layout", d)
}

// learnerTopic loads one tab; a is the app over the learner's data.
func (a *app) learnerTopic(r *http.Request, u accounts.User, course, id int64, tab string) (*pageData, error) {
	p, err := a.topics.Panel(r.Context(), id)
	if err != nil {
		return nil, err
	}
	v := &topicView{Tab: tab, Base: "/admin/users/" + strconv.FormatInt(u.ID, 10) + "/courses/" + strconv.FormatInt(course, 10) + "/topics/" + strconv.FormatInt(id, 10)}
	d := &pageData{Title: p.Title, Panel: p, Learner: &learnerPage{User: adminUser{User: u}, CourseID: course, Topic: v}}
	switch tab {
	case "":
		if pickLesson(r, d); d.Viewing != nil {
			a.readLesson(r, d, false)
		}
	case "source":
		if p.Source != nil {
			if m, err := a.md.get(p.Source.RelPath); err != nil {
				slog.Warn("reading chapter source", "path", p.Source.RelPath, "error", err)
				d.Error = a.fileError(err, "msg.file.source_missing", p.Source.RelPath)
			} else {
				d.Lesson = m.HTML
			}
		}
	case "exercises":
		err = a.learnerAnswers(r, d, v)
	case "results":
		err = a.learnerResults(r, d, v)
	case "project":
		err = a.learnerProject(r, d, v)
	case "more":
		err = a.learnerMore(r, d, v)
	}
	return d, err
}

// text reads a file the way the editor shows it: an answer without its template header.
func (a *app) text(rel string) learnerText {
	t := learnerText{Name: path.Base(rel), Prose: prose(rel)}
	b, err := a.md.read(rel)
	if err != nil {
		slog.Warn("reading a learner's file", "path", rel, "error", err)
		t.Err = a.fileError(err, "admin.file.missing", rel)
		return t
	}
	_, t.Text = editable(bytes.ToValidUTF8(b, []byte("\uFFFD")))
	return t
}

func prose(rel string) bool {
	ext := strings.ToLower(path.Ext(rel))
	return ext == ".md" || ext == ".txt"
}

// questionsOf returns a set's exercise texts by id, without their headings, which the page writes itself.
func (a *app) questionsOf(s *topics.SetVersion) (get func(exID string) template.HTML, errText string) {
	md, err := a.md.read(s.ExercisesRel)
	if err != nil {
		slog.Warn("reading exercises file", "path", s.ExercisesRel, "error", err)
		errText = a.fileError(err, "msg.file.exercises_missing", s.ExercisesRel)
	}
	return func(exID string) template.HTML {
		_, body, _ := bytes.Cut(exercises.Section(md, exID), []byte("\n"))
		return render.Markdown(body)
	}, errText
}

// learnerAnswers fills the exercises tab. ?ex= and ?old= show an earlier version of one answer.
func (a *app) learnerAnswers(r *http.Request, d *pageData, v *topicView) error {
	d.Tab = "answers" // fillSet then compares the answer files
	if err := a.fillSet(r, d); err != nil || d.Set == nil {
		return err
	}
	question, errText := a.questionsOf(d.Set)
	v.QuestionsErr = errText
	hints := a.rubricHints(d.Set.RubricRel)
	v.HintsErr = hints == nil
	minutes := a.manifestMinutes(d.Set.ManifestRel)
	old, _ := strconv.Atoi(r.URL.Query().Get("old"))
	for _, x := range d.Exercises {
		x.Minutes = minutes[x.ExID]
		f := editFile{Rel: x.AnswerRel, Owner: "exercise"}
		hist := f.histDir()
		l := learnerAnswer{exerciseRow: x, Question: question(x.ExID), Old: a.answerHistory(x.AnswerRel, hist)}
		for i, h := range hints[x.ExID] {
			l.AllHints = append(l.AllHints, learnerHint{render.Markdown([]byte(h)), i < x.Revealed})
		}
		rel := x.AnswerRel
		for _, n := range l.Old {
			if n == old && r.URL.Query().Get("ex") == x.ExID {
				l.Shown, rel = n, historyRel(x.AnswerRel, hist, n)
			}
		}
		l.File = a.text(rel)
		if x.Status != topics.AnswerEmpty { // an unanswered file is the starter itself
			// The first save moves the template to history/, unless the file was changed outside the browser before.
			l.NoStarter = true
			if len(l.Old) > 0 {
				first := historyRel(x.AnswerRel, hist, l.Old[0])
				if sha, _, err := a.root.HashFile(first); err == nil && sha == x.TemplateSHA {
					s := a.text(first)
					l.Starter, l.NoStarter = &s, false
				}
			}
		}
		v.Answers = append(v.Answers, l)
	}
	return nil
}

// learnerResults fills the results tab: the attempts, and with ?ex= one exercise in one place (FR-74).
func (a *app) learnerResults(r *http.Request, d *pageData, v *topicView) error {
	d.Tab = "reports"
	if err := a.fillSet(r, d); err != nil || d.ReportItem == nil {
		return err
	}
	x := d.ReportItem
	question, errText := a.questionsOf(d.Set)
	v.QuestionsErr = errText
	g := &gradedAnswer{Question: question(x.ExID), Err: d.Error}
	d.Error = "" // it is about the report, so it shows there
	v.Graded = g
	g.Current = a.answerStatus(&topics.Exercise{AnswerRel: x.AnswerRel, EvaluatedSHA: x.AnswerSHA})
	if g.Err != "" {
		return nil
	}
	b, err := a.md.read(x.ReportRel)
	if err != nil { // gone since fillSet read it
		g.Err = a.fileError(err, "msg.file.report_missing", x.ReportRel)
		return nil
	}
	answer, feedback, ok := evaluation.SplitReport(b)
	if !ok { // edited by hand: the whole report is all there is
		g.Answer.Err, g.Feedback = a.t("admin.results.noanswer"), d.ReportMD
		return nil
	}
	g.Answer = learnerText{Text: string(bytes.ToValidUTF8(answer, []byte("\uFFFD"))), Prose: prose(x.AnswerRel)}
	g.Feedback = render.Markdown(feedback)
	return nil
}

// learnerProject fills the project tab; ?v= and ?attempt= pick a version and one of its gradings.
func (a *app) learnerProject(r *http.Request, d *pageData, v *topicView) error {
	q := r.URL.Query()
	version, _ := strconv.ParseInt(q.Get("v"), 10, 64)
	attempt, _ := strconv.ParseInt(q.Get("attempt"), 10, 64)
	if err := a.fillProjectAt(r.Context(), d, version, attempt); err != nil || d.Project == nil {
		return err
	}
	for _, f := range d.Project.Files {
		t := a.text(f.Rel)
		t.Name = f.Name
		v.Files = append(v.Files, t)
	}
	rows, err := a.settings.DB.Reader().QueryContext(r.Context(), `SELECT p.version, COALESCE(e.attempt, 0), COALESCE(e.score, 0), COALESCE(e.created_at, p.created_at)
		FROM projects p LEFT JOIN project_evaluations e ON e.project_id = p.id WHERE p.topic_id = ? ORDER BY p.version DESC, e.attempt DESC`, d.Panel.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var x projectRun
		if err := rows.Scan(&x.Version, &x.Attempt, &x.Score, &x.At); err != nil {
			return err
		}
		v.Runs = append(v.Runs, x)
	}
	return rows.Err()
}

// learnerMore fills the last tab: questions, the note, recalls and cards.
func (a *app) learnerMore(r *http.Request, d *pageData, v *topicView) error {
	ctx, id := r.Context(), d.Panel.ID
	a.fillQuestions(r, d)
	limit := qaShown + 1
	if r.URL.Query().Get("qa") == "all" {
		limit = -1
	}
	qs, err := a.topics.ReportQuestions(ctx, id, limit)
	if err != nil {
		return err
	}
	if limit > 0 && len(qs) > qaShown {
		qs, d.QAMore = qs[:qaShown], true
	}
	for _, q := range qs {
		v.ReportQs = append(v.ReportQs, reportQA{qaRow{q.Question.Question, q.CreatedAt, q.Version, render.Markdown([]byte(q.AnswerMD))}, q.SetVersion, q.AttemptNo, q.ExID})
	}
	if n, err := a.topics.Note(ctx, id); err != nil {
		slog.Warn("reading a learner's note", "topic", id, "error", err)
		v.Note = &learnerText{Err: a.t("admin.note.unreadable")}
	} else if n.Rel != "" {
		v.Note = &learnerText{Text: strings.ToValidUTF8(n.Text, "\uFFFD"), Prose: true}
	}
	if d.Recalls, err = recall.List(ctx, a.settings.DB.Reader(), id, -1); err != nil {
		return err
	}
	if d.Deck, err = a.topics.Deck(ctx, id, time.Now()); err != nil {
		return err
	}
	v.CardStats, err = a.topics.TopicRecall(ctx, id)
	return err
}
