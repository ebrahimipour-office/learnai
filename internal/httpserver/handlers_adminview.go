package httpserver

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"learninghub/internal/accounts"
	"learninghub/internal/fsx"
	"learninghub/internal/services/topics"
	"learninghub/internal/store"
)

// The admin's read-only view of a learner's work (T25.2, TDD §19). It reads the learner's folder beside
// their tenant, which is never opened: that would start their jobs. Every page is recorded in the audit
// log before any content is read (FR-83).

// ErrNoData is OpenView's answer for a user who has never signed in.
var ErrNoData = errors.New("the user has no data yet")

// LearnerView is one user's data for one request. The database is open with mode=ro, so nothing can be
// written by mistake.
type LearnerView struct {
	DB   *store.DB
	Root *fsx.Root
}

func (v *LearnerView) Close() {
	v.DB.Close()
	v.Root.Close()
}

type learnerPage struct {
	User       adminUser
	Unreadable bool // the data exists but cannot be shown now
	Courses    []topics.Course
	Course     *topics.Course // course page
	Rows       []courseRow
	CourseID   int64 // topic page
	Topic      *topicView
}

// courseRow is a group or a topic of the course table, in course order.
type courseRow struct {
	*topics.Node
	Depth    int // 0–5, the levels the stylesheet indents
	Stat     topics.TopicStat
	Answered int // of Stat.Answers
}

// learner loads the user in the address, or answers 404.
func (a *app) learner(w http.ResponseWriter, r *http.Request) (u accounts.User, ok bool) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return u, false
	}
	us, err := a.sm.Accounts.List()
	if err != nil {
		a.adminFailed(w, "listing accounts", err)
		return u, false
	}
	i := slices.IndexFunc(us, func(u accounts.User) bool { return u.ID == id })
	if i < 0 {
		http.NotFound(w, r)
		return u, false
	}
	return us[i], true
}

// viewed records the visit; false means that the 500 page has been sent and no content may follow.
func (a *app) viewed(w http.ResponseWriter, r *http.Request, user, course, topic int64) bool {
	if err := a.sm.Accounts.RecordView(UserID(r), user, course, topic); err != nil {
		a.adminFailed(w, "recording an admin's view", err)
		return false
	}
	return true
}

// over is an app that reads the learner's data. It has no runner, keys or drafts, and pages are still
// rendered by a itself, in the admin's language and calendar.
func (a *app) over(v *LearnerView) *app {
	la := &app{root: v.Root, topics: topics.NewService(v.DB, v.Root), md: &mdCache{root: v.Root, max: a.md.max, entries: map[mdKey]rendered{}},
		settings: Settings{DB: v.DB, Server: true, MaxAnswerBytes: a.settings.MaxAnswerBytes, Review: a.settings.Review}}
	la.lang.Store(a.uiLang())                           // for the messages about files
	la.loc.Store(savedZone(context.Background(), v.DB)) // the pace counts the learner's days
	la.topics.Zone = la.zone
	return la
}

// openCourse opens the learner's data for a course in the address. A nil app means that the answer has
// been sent; otherwise the caller must call done.
func (a *app) openCourse(w http.ResponseWriter, r *http.Request) (u accounts.User, course int64, la *app, done func()) {
	u, ok := a.learner(w, r)
	if !ok {
		return u, 0, nil, nil
	}
	course, err := strconv.ParseInt(r.PathValue("course"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return u, 0, nil, nil
	}
	v, err := a.sm.Admin.OpenView(r.Context(), u.ID)
	if errors.Is(err, ErrNoData) {
		http.NotFound(w, r)
		return u, 0, nil, nil
	}
	if err != nil {
		slog.Error("opening a learner's data", "user", u.ID, "error", err)
		http.Redirect(w, r, "/admin/users/"+strconv.FormatInt(u.ID, 10), http.StatusSeeOther) // it says why
		return u, 0, nil, nil
	}
	return u, course, a.over(v), v.Close
}

func (a *app) showLearner(w http.ResponseWriter, r *http.Request) {
	u, ok := a.learner(w, r)
	if !ok || !a.viewed(w, r, u.ID, 0, 0) {
		return
	}
	n, err := a.sm.Admin.UserNumbers(r.Context(), u.ID)
	if err != nil {
		slog.Error("reading a user's numbers", "user", u.ID, "error", err) // the courses may still show
	}
	p := &learnerPage{User: adminUser{User: u, UserNumbers: n}}
	v, err := a.sm.Admin.OpenView(r.Context(), u.ID)
	switch {
	case errors.Is(err, ErrNoData):
	case err != nil:
		slog.Error("opening a learner's data", "user", u.ID, "error", err)
		p.Unreadable = true
	default:
		defer v.Close()
		if p.Courses, err = a.over(v).topics.Courses(r.Context(), a.settings.Review.MasteryAt); err != nil {
			a.adminFailed(w, "reading a learner's courses", err)
			return
		}
	}
	a.render(w, http.StatusOK, "adminuser", "layout", &pageData{Title: u.Email, Learner: p})
}

func (a *app) showLearnerCourse(w http.ResponseWriter, r *http.Request) {
	u, id, la, done := a.openCourse(w, r)
	if la == nil {
		return
	}
	defer done()
	found, err := la.topics.HasCourse(r.Context(), id)
	if err != nil {
		a.adminFailed(w, "looking up a learner's course", err)
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	if !a.viewed(w, r, u.ID, id, 0) {
		return
	}
	cs, err := la.topics.Courses(r.Context(), a.settings.Review.MasteryAt)
	var stats map[int64]*topics.TopicStat
	if err == nil {
		stats, err = la.topics.TopicStats(r.Context(), id)
	}
	if err != nil {
		a.adminFailed(w, "reading a learner's course", err)
		return
	}
	i := slices.IndexFunc(cs, func(c topics.Course) bool { return c.ID == id })
	if i < 0 { // deleted since HasCourse
		http.NotFound(w, r)
		return
	}
	p := &learnerPage{User: adminUser{User: u}, Course: &cs[i], Rows: courseRows(nil, cs[i].Items, stats, 0)}
	la.countAnswers(p.Rows)
	a.render(w, http.StatusOK, "admincourse", "layout", &pageData{Title: cs[i].Title, Learner: p})
}

// courseRows flattens the course tree.
func courseRows(out []courseRow, items []*topics.Node, stats map[int64]*topics.TopicStat, depth int) []courseRow {
	for _, n := range items {
		row := courseRow{Node: n, Depth: min(depth, 5)}
		if n.Kind == "topic" {
			row.Stat = *cmp.Or(stats[n.ID], &topics.TopicStat{})
		}
		out = courseRows(append(out, row), n.Items, stats, depth+1)
	}
	return out
}

// countAnswers counts the answers as the learner's answers tab does. A big course has thousands of files, so
// each folder is opened once and a few topics are read at a time; more than four at a time is not faster (T25.4).
func (a *app) countAnswers(rows []courseRow) {
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(4, len(rows)) {
		wg.Go(func() {
			for i := next.Add(1) - 1; i < int64(len(rows)); i = next.Add(1) - 1 {
				rows[i].Answered = a.answered(rows[i].Stat.Answers)
			}
		})
	}
	wg.Wait()
}

func (a *app) answered(xs []topics.Exercise) (n int) {
	if len(xs) == 0 {
		return 0
	}
	folder := path.Dir(xs[0].AnswerRel) // the answers of a set share it
	d, err := a.root.OpenDir(folder)
	if err == nil {
		defer d.Close()
	}
	for _, x := range xs {
		var status string
		if err == nil && path.Dir(x.AnswerRel) == folder {
			f, err := d.Open(path.Base(x.AnswerRel))
			status = a.openAnswerStatus(&x, f, err)
		} else {
			status = a.answerStatus(&x)
		}
		if status == topics.AnswerDone { // without EvaluatedSHA a changed answer is "done" too
			n++
		}
	}
	return n
}
