package library_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"learninghub/internal/ai/fake"
	"learninghub/internal/config"
	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/jobs"
	"learninghub/internal/roadmap"
	"learninghub/internal/schema"
	"learninghub/internal/services/evaluation"
	"learninghub/internal/services/exercises"
	"learninghub/internal/services/lessons"
	"learninghub/internal/services/library"
	"learninghub/internal/services/rebuild"
	"learninghub/internal/services/roadmaps"
	"learninghub/internal/services/syncsvc"
	"learninghub/internal/store"
	"learninghub/internal/viz"
	"learninghub/skills"
)

const (
	outline = "# Go\n\n## Basics\n\nbasics text\n\n### Types\n\ntypes text\n\n### Loops\n\nloops text\n\n## Web\n\n### HTTP\n\nhttp text\n\n### Unticked\n\nx\n\n### Archived\n\ny\n"
	marker  = "ZZPRIVATEZZ"
)

var ctx = context.Background()

// user is one account: its own folder and database.
type user struct {
	t      testing.TB
	dir    string
	db     *store.DB
	root   *fsx.Root
	drafts *roadmaps.Service
	ad     *fake.Adapter
	runner *jobs.Runner
}

func newUser(t testing.TB) *user {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	if _, err := skills.Install(root); err != nil {
		t.Fatal(err)
	}
	u := &user{t: t, dir: dir, db: db, root: root, drafts: roadmaps.NewService(db, root), ad: &fake.Adapter{Scenario: fake.OK}, runner: jobs.New(db, 1)}
	cfg := config.DefaultConfig(dir).Exercises
	cfg.CountMin, cfg.CountDefault = 2, 2
	u.runner.Poll, u.runner.Heartbeat, u.runner.Files = 5*time.Millisecond, time.Hour, root
	u.runner.Register(domain.JobKindLesson, (&lessons.Service{DB: db, Root: root, Adapter: u.ad, Language: "fa", Timeout: time.Minute, Stall: time.Minute, MaxSource: 1 << 20}).Handle)
	u.runner.Register(domain.JobKindExercises, (&exercises.Service{DB: db, Root: root, Adapter: u.ad, Language: "fa", Timeout: time.Minute, Stall: time.Minute,
		Config: cfg, MaxSource: 1 << 20}).Handle)
	u.runner.Register(domain.JobKindEvaluate, (&evaluation.Service{DB: db, Root: root, Adapter: u.ad, Language: "fa", Timeout: time.Minute, JobTimeout: time.Minute,
		Stall: time.Minute, Parallel: 1, MaxAnswerBytes: 1 << 20, MaxSource: 1 << 20}).Handle)
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); u.runner.Run(rctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return u
}

func (u *user) str(q string, args ...any) string {
	u.t.Helper()
	var s string
	if err := u.db.Writer().QueryRow(q, args...).Scan(&s); err != nil {
		u.t.Fatalf("%s: %v", q, err)
	}
	return s
}

func (u *user) exec(q string, args ...any) {
	u.t.Helper()
	if _, err := u.db.Writer().Exec(q, args...); err != nil {
		u.t.Fatalf("%s: %v", q, err)
	}
}

func (u *user) write(rel, text string) {
	u.t.Helper()
	if err := u.root.WriteAtomic(rel, []byte(text), 0o644); err != nil {
		u.t.Fatal(err)
	}
}

func (u *user) read(rel string) string {
	u.t.Helper()
	b, err := u.root.ReadFile(rel)
	if err != nil {
		u.t.Fatal(err)
	}
	return string(b)
}

func (u *user) job(kind domain.JobKind, title string, out []byte, params string) {
	u.t.Helper()
	u.ad.Output = out
	var topic int64
	if err := u.db.Writer().QueryRow(`SELECT id FROM topics WHERE title = ?`, title).Scan(&topic); err != nil {
		u.t.Fatal(err)
	}
	id, err := u.runner.Enqueue(ctx, jobs.Job{Kind: kind, Scope: fmt.Sprintf("topic:%d", topic), TopicID: topic, Params: json.RawMessage(params)})
	if err != nil {
		u.t.Fatal(err)
	}
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		switch u.str(`SELECT status FROM jobs WHERE id = ?`, id) {
		case "queued", "running":
		case "succeeded":
			return
		default:
			u.t.Fatalf("%s of %s: %s", kind, title, u.str(`SELECT error_message FROM jobs WHERE id = ?`, id))
		}
	}
	u.t.Fatalf("%s of %s did not finish", kind, title)
}

func (u *user) lesson(title, text string) {
	u.t.Helper()
	out, _ := json.Marshal(map[string]any{"lesson_markdown": text, "keywords": []map[string]string{{"term": "term " + title, "gloss": "g"}}, "suggestions": []any{}})
	u.job(domain.JobKindLesson, title, out, `{"confirm_regenerate":true}`)
}

func aiSet() []byte {
	ex := func(title, ext string) map[string]any {
		return map[string]any{"title": title, "type": "coding", "difficulty": "easy", "weight": 2, "statement_markdown": "Write it.",
			"answer": map[string]any{"slug": "a", "ext": ext, "language": "go", "starter": "package main"},
			"rubric": map[string]any{"reference_answer": map[string]any{"format": "code", "content": "package main"},
				"criteria": []map[string]any{{"id": "c1", "description": "d", "max_points": 100, "category": "correctness"}}}}
	}
	b, _ := json.Marshal(map[string]any{"exercises": []any{ex("First", ".go"), ex("Second", ".md")}, "suggestions": []any{}})
	return b
}

func (u *user) set(title string) {
	u.t.Helper()
	u.job(domain.JobKindExercises, title, aiSet(), `{"confirm_new_version":true}`)
}

func (u *user) topicDir(title string) string {
	return u.str(`SELECT dir_name FROM topics WHERE title = ?`, title)
}

// save is a save in the browser editor: the first one keeps the empty file in history/.
func (u *user) save(rel, text string) {
	u.t.Helper()
	ext := filepath.Ext(rel)
	hist := strings.TrimSuffix(filepath.ToSlash(filepath.Dir(rel))+"/history/"+filepath.Base(rel), ext)
	for n := 1; ; n++ {
		err := u.root.WriteNew(fmt.Sprintf("%s.%04d%s", hist, n, ext), []byte(u.read(rel)), 0o644)
		if errors.Is(err, fsx.ErrFileExists) {
			continue
		}
		if err != nil {
			u.t.Fatal(err)
		}
		u.write(rel, text)
		return
	}
}

// publisher has a course with something of every kind; each private thing holds marker.
func publisher(t testing.TB) *user {
	u := newUser(t)
	id, err := u.drafts.CreateDraft(ctx, marker+".md", []byte(outline))
	if err != nil {
		t.Fatal(err)
	}
	d, _ := u.drafts.Draft(ctx, id)
	c := roadmaps.Choice{Rule: roadmap.Rule{Kind: roadmap.RuleTree}}
	sel, err := d.Preview(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range sel.Topics {
		if x.Title == "Unticked" {
			c.Excluded = []string{x.StableKey}
		}
	}
	if err := u.drafts.SetChoice(ctx, d, c); err != nil {
		t.Fatal(err)
	}
	if _, _, err := u.drafts.Confirm(ctx, id); err != nil {
		t.Fatal(err)
	}
	u.exec(`UPDATE topics SET state = 'archived' WHERE title = 'Archived'`)
	u.exec(`INSERT INTO topics (roadmap_id, stable_key, title, title_norm, ord, slug, dir_name, origin) VALUES (1, 'sug', 'Extra', 'extra', 99, 'extra', '99-extra', 'suggested')`)

	u.lesson("Types", "old "+marker) // replaced below: only the current version is shared
	u.lesson("Types", "# Types\n\nabout types")
	spec, err := os.ReadFile("../../viz/testdata/goroutine.json")
	if err != nil {
		t.Fatal(err)
	}
	pic, err := viz.New(viz.KindDiagram, spec)
	if err != nil {
		t.Fatal(err)
	}
	u.lesson("HTTP", "# HTTP\n\nabout http\n\n"+pic.Fence())
	u.lesson("Loops", "# Loops\n\nabout loops")
	u.set("Types")
	u.set("Types") // v2 is current
	u.set("HTTP")
	u.set("Loops")

	types := "topics/" + u.topicDir("Types")
	u.save(types+"/answers/v2/q01-a.go", "package main // "+marker+" 1")
	u.save(types+"/answers/v2/q01-a.go", "package main // "+marker+" 2")
	u.write("topics/"+u.topicDir("Loops")+"/answers/v1/q01-a.go", marker+" by hand") // never went through the editor
	u.exec(`INSERT INTO exercise_flags (exercise_id, reason) SELECT x.id, ? FROM exercises x JOIN exercise_sets s ON s.id = x.set_id
		JOIN topics t ON t.id = s.topic_id WHERE t.title = 'HTTP' AND x.ex_id = 'q02'`, marker)

	u.write(types+"/reports/v2/attempt-0001/q01.md", marker)
	u.write(types+"/reports/v2/attempt-0001/result.json", `{"note":"`+marker+`"}`)
	u.write(types+"/notes.md", marker)
	u.write(types+"/source.md", marker)
	u.write("profile.md", marker)
	u.exec(`INSERT INTO lesson_qa (topic_id, lesson_version_id, question, answer_md, job_id) SELECT topic_id, id, ?1, ?1, job_id FROM lesson_versions WHERE is_current = 1 LIMIT 1`, marker)
	u.exec(`INSERT INTO flashcards (topic_id, lesson_version_id, front, back, job_id) SELECT topic_id, id, ?1, ?1, job_id FROM lesson_versions WHERE is_current = 1 LIMIT 1`, marker)
	u.exec(`INSERT INTO note_fts (rowid, body) SELECT id, ? FROM topics WHERE title = 'Types'`, marker)
	u.exec(`UPDATE roadmaps SET title = ?`, marker)
	return u
}

func openStore(t testing.TB, dir string) *library.Store {
	t.Helper()
	s, err := library.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func collect(t testing.TB, u *user) (*library.Content, *library.Gaps) {
	t.Helper()
	c, g, err := library.Collect(ctx, u.db, u.root, 1)
	if err != nil {
		t.Fatal(err)
	}
	return c, g
}

func noMarker(t *testing.T, dir string) {
	t.Helper()
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if bytes.Contains(b, []byte(marker)) || strings.Contains(p, strings.ToLower(marker)) {
			t.Errorf("private text of the publisher is in %s", p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

const topicList = `SELECT group_concat(x, char(10)) FROM (SELECT t.stable_key || '|' || t.title || '|' || COALESCE(t.outline, '') || '|' ||
	COALESCE(g.title, '') || '|' || COALESCE(p.title, '') AS x FROM topics t LEFT JOIN groups g ON g.id = t.group_id LEFT JOIN topics p ON p.id = t.parent_id
	WHERE t.origin = 'roadmap' AND t.state = 'active' ORDER BY t.ord)`

func TestShareAndAdd(t *testing.T) {
	a := publisher(t)
	if _, err := a.db.Writer().Exec(`INSERT INTO block_answers (lesson_version_id, block_key, spec_sha256, choice, correct)
		SELECT id, 'c1', 'h', 0, 1 FROM lesson_versions`); err != nil {
		t.Fatal(err)
	}
	content, gaps := collect(t, a)
	if want := (library.Gaps{NoLesson: []string{"Basics", "Web"}, LeftOut: []string{"Loops"}, Broken: []string{"HTTP: Second"},
		Suggested: []string{"Extra"}}); fmt.Sprint(*gaps) != fmt.Sprint(want) {
		t.Errorf("gaps %+v, want %+v", *gaps, want)
	}

	shared := t.TempDir()
	st := openStore(t, shared)
	n, err := st.Put(library.Course{Title: "Go course", Description: "d", Language: "fa", Publisher: 7}, content)
	if err != nil {
		t.Fatal(err)
	}
	noMarker(t, shared)
	course, content, err := st.Get(n)
	if err != nil {
		t.Fatal(err)
	}
	if course.Lessons != 3 || course.Sets != 2 || course.Topics != 5 || course.Publisher != 7 {
		t.Errorf("course %+v", course)
	}

	b := newUser(t)
	if _, err := library.Add(ctx, b.drafts, func(int64) error { return nil }, course.Title, content); err != nil {
		t.Fatal(err)
	}
	if got, want := b.str(topicList), a.str(topicList); got != want {
		t.Errorf("topics:\n%s\nwant:\n%s", got, want)
	}
	if got := b.str(`SELECT title || '|' || slug FROM roadmaps`); got != "Go course|go-course" {
		t.Errorf("roadmap %s", got)
	}
	if n := b.str(`SELECT COUNT(*) FROM jobs`); n != "0" || len(b.ad.Calls()) != 0 {
		t.Errorf("%s jobs, %d AI calls", n, len(b.ad.Calls()))
	}
	for _, title := range []string{"Types", "HTTP", "Loops"} {
		x, y := "topics/"+a.topicDir(title), "topics/"+b.topicDir(title)
		if a.read(x+"/lesson/lesson.md") != b.read(y+"/lesson/lesson.md") {
			t.Errorf("%s: lesson differs", title)
		}
		q := `SELECT keywords FROM lesson_versions v JOIN topics t ON t.id = v.topic_id WHERE t.title = ? AND v.is_current = 1`
		if a.str(q, title) != b.str(q, title) {
			t.Errorf("%s: keywords differ", title)
		}
	}
	for title, v := range map[string]string{"Types": "v2", "HTTP": "v1"} {
		x, y := "topics/"+a.topicDir(title), "topics/"+b.topicDir(title)
		for _, f := range []string{"/exercises/" + v + "/exercises.md", "/exercises/" + v + "/manifest.json", "/.internal/rubric-" + v + ".json"} {
			if a.read(x+f) != b.read(y+f) {
				t.Errorf("%s%s differs", title, f)
			}
		}
	}
	if b.root.Exists("topics/" + b.topicDir("Loops") + "/exercises") {
		t.Error("the set with a hand-changed answer file was copied")
	}
	rows, err := b.db.Writer().Query(`SELECT f.rel_path, x.template_sha256 FROM exercises x JOIN files f ON f.id = x.answer_file_id`)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for rows.Next() {
		var rel, sha string
		if err := rows.Scan(&rel, &sha); err != nil {
			t.Fatal(err)
		}
		files[rel] = sha
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	if len(files) != 4 {
		t.Errorf("%d answer files, want 4", len(files))
	}
	for rel, sha := range files {
		if fsx.HashString(b.read(rel)) != sha {
			t.Errorf("%s is not empty", rel)
		}
	}
	if got := b.str(`SELECT group_concat(status) FROM (SELECT status FROM topics ORDER BY ord)`); got != "created,exercises_ready,content_ready,created,exercises_ready" {
		t.Errorf("statuses %s", got)
	}
	if n := b.str(`SELECT COUNT(*) FROM lesson_fts`); n != "3" {
		t.Errorf("%s lessons are searchable, want 3", n)
	}
	if n := b.str(`SELECT COUNT(*) FROM block_answers`); n != "0" { // T27.7
		t.Errorf("%s answers of the publisher were copied", n)
	}
	// T27.3: the pictures of a shared lesson are recorded for the user who adds it.
	const blocks = `SELECT group_concat(t.title || ' ' || b.key || ' ' || b.spec_sha256) FROM lesson_blocks b
		JOIN lesson_versions v ON v.id = b.lesson_version_id JOIN topics t ON t.id = v.topic_id`
	if got := b.str(blocks); !strings.HasPrefix(got, "HTTP d1 ") || got != a.str(blocks) {
		t.Errorf("blocks %q, want %q", got, a.str(blocks))
	}
	noMarker(t, b.dir)

	// The app's own checks see a normal course: sync finds nothing and rebuild restores it from the files alone.
	run, err := (&syncsvc.Service{DB: b.db, Root: b.root}).Scan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := json.Marshal(run.Report); bytes.Contains(r, []byte("topics/")) {
		t.Errorf("sync report %s", r)
	}
	fresh, err := store.Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if rep, err := rebuild.Run(ctx, fresh, b.root); err != nil || rep.Lessons != 3 || rep.Sets != 2 || rep.Topics != 5 || len(rep.Warnings) != 0 {
		t.Errorf("rebuild %+v %v", rep, err)
	}

	// An answer to an added exercise is graded like any other (T26.5).
	b.save("topics/"+b.topicDir("Types")+"/answers/v2/q01-a.go", "package main // mine")
	b.job(domain.JobKindEvaluate, "Types", []byte(`{"exercise_id":"q01","criteria_scores":[{"criterion_id":"c1","awarded":70,"comment":"ok"}],
		"score":70,"errors":[],"strengths":[],"corrected_answer":{"format":"text","content":"x"},"teaching_notes_markdown":"n"}`), `{"mode":"incremental"}`)
	if got := b.str(`SELECT group_concat(answered_count || '/' || total_count || ' ' || is_partial) FROM attempts`); got != "1/2 1" {
		t.Errorf("attempts %q", got)
	}

	// Next versions, with the added user's own AI.
	b.lesson("Types", "# mine\n\nmy own lesson")
	b.set("Types")
	b.set("Loops")
	if got := b.str(`SELECT group_concat(x) FROM (SELECT t.title || v.version || v.is_current AS x FROM lesson_versions v JOIN topics t ON t.id = v.topic_id
		WHERE t.title = 'Types' ORDER BY v.version)`); got != "Types10,Types21" {
		t.Errorf("lesson versions %s", got)
	}
	if got := b.str(`SELECT group_concat(x) FROM (SELECT t.title || s.version || s.is_current AS x FROM exercise_sets s JOIN topics t ON t.id = s.topic_id
		ORDER BY t.ord, s.version)`); got != "Types20,Types31,Loops11,HTTP11" {
		t.Errorf("set versions %s", got)
	}
	if !strings.Contains(a.read("topics/"+a.topicDir("Types")+"/lesson/lesson.md"), "about types") {
		t.Error("the publisher's lesson changed")
	}
}

// A topic renamed in a re-import keeps its set under the old key, which a copy could not be rebuilt from.
func TestRenamedTopicSetIsLeftOut(t *testing.T) {
	u := publisher(t)
	id, err := u.drafts.CreateReimport(ctx, 1, "go.md", []byte(strings.Replace(outline, "### HTTP", "### HTTP basics", 1)))
	if err != nil {
		t.Fatal(err)
	}
	d, _ := u.drafts.Draft(ctx, id)
	sel, err := d.Preview(d.Choice)
	if err != nil {
		t.Fatal(err)
	}
	links := map[string]string{}
	for _, x := range sel.Topics {
		if x.Title == "HTTP basics" {
			links[x.StableKey] = u.str(`SELECT stable_key FROM topics WHERE title = 'HTTP'`)
		}
	}
	if _, _, err := u.drafts.ConfirmLinked(ctx, id, links); err != nil {
		t.Fatal(err)
	}
	c, gaps := collect(t, u)
	if !slices.Contains(gaps.LeftOut, "HTTP basics") {
		t.Errorf("left out %v", gaps.LeftOut)
	}
	for _, x := range c.Topics {
		if x.Title == "HTTP basics" && (x.Lesson == nil || x.Set != nil) {
			t.Errorf("lesson %v set %v, want the lesson only", x.Lesson, x.Set)
		}
	}
}

func assertEmpty(t *testing.T, u *user) {
	t.Helper()
	for _, table := range []string{"roadmaps", "roadmap_revisions", "groups", "topics", "files", "lesson_versions", "lesson_fts", "exercise_sets", "exercises", "import_drafts"} {
		if n := u.str(`SELECT COUNT(*) FROM ` + table); n != "0" {
			t.Errorf("%s rows left in %s", n, table)
		}
	}
	for _, dir := range []string{"topics", "roadmaps"} {
		_ = filepath.WalkDir(filepath.Join(u.dir, dir), func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				t.Errorf("file left: %s", p)
			}
			return nil
		})
	}
}

func TestAddIsAllOrNothing(t *testing.T) {
	content, _ := collect(t, publisher(t))
	raw, _ := json.Marshal(content)
	fresh := func() *library.Content {
		var c library.Content
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		return &c
	}
	boom := errors.New("boom")

	// Every database step.
	for _, on := range []string{"INSERT ON topics", "INSERT ON files WHEN NEW.kind = 'lesson'", "INSERT ON lesson_versions",
		"INSERT ON files WHEN NEW.kind = 'rubric'", "INSERT ON exercise_sets", "INSERT ON exercises WHEN NEW.ord = 2", "UPDATE ON topics WHEN NEW.status = 'exercises_ready'"} {
		t.Run(on, func(t *testing.T) {
			u := newUser(t)
			u.exec(`CREATE TRIGGER boom BEFORE ` + on + ` BEGIN SELECT RAISE(ABORT, 'boom'); END`)
			if _, err := library.Add(ctx, u.drafts, nil, "x", fresh()); err == nil || !strings.Contains(err.Error(), "boom") {
				t.Errorf("got %v", err)
			}
			assertEmpty(t, u)
		})
	}
	// Every file.
	var mu sync.Mutex // files are written in parallel
	total, fail := 0, 0
	defer fsx.SetWriteSyncHookForTest(func(f *os.File, data []byte) error {
		defer f.Close()
		mu.Lock()
		total++
		bad := total == fail
		mu.Unlock()
		if bad {
			return boom
		}
		_, err := f.Write(data)
		return err
	})()
	u := newUser(t)
	total = 0
	if _, err := library.Add(ctx, u.drafts, nil, "x", fresh()); err != nil {
		t.Fatal(err)
	}
	files := total
	if files != 2+5+3+2*(3+2) { // revision and choice, source.md, lessons, sets
		t.Errorf("%d files written", files)
	}
	u = newUser(t)
	for fail = 1; fail <= files; fail++ {
		total = 0
		if _, err := library.Add(ctx, u.drafts, nil, "x", fresh()); !errors.Is(err, boom) {
			t.Fatalf("file %d: got %v", fail, err)
		}
		assertEmpty(t, u)
	}
	fail = 0

	for name, c := range map[string]struct {
		change func(*library.Content)
		admit  func(int64) error
		want   error
	}{
		"quota":             {admit: func(int64) error { return domain.ErrQuota }, want: domain.ErrQuota},
		"changed key":       {change: func(c *library.Content) { c.Topics[0].Key = "0123456789abcdef" }, want: library.ErrStale},
		"topic more":        {change: func(c *library.Content) { c.Excluded = nil }, want: library.ErrStale},
		"rule of nothing":   {change: func(c *library.Content) { c.Rule = roadmap.Rule{Kind: roadmap.RuleLevel, Level: 6} }, want: library.ErrStale},
		"topic twice":       {change: func(c *library.Content) { c.Topics[3] = c.Topics[0] }, want: library.ErrDamaged},
		"empty lesson":      {change: func(c *library.Content) { c.Topics[1].Lesson.Markdown = " " }, want: library.ErrDamaged},
		"no answers":        {change: func(c *library.Content) { c.Topics[1].Set.Answers = nil }, want: library.ErrDamaged},
		"bad manifest":      {change: func(c *library.Content) { c.Topics[1].Set.Manifest = "{}" }, want: library.ErrDamaged},
		"set of another":    {change: func(c *library.Content) { c.Topics[1].Set = c.Topics[4].Set }, want: library.ErrDamaged},
		"rubric of another": {change: func(c *library.Content) { c.Topics[1].Set.Rubric = c.Topics[4].Set.Rubric }, want: library.ErrDamaged},
	} {
		t.Run(name, func(t *testing.T) {
			content := fresh()
			if c.change != nil {
				c.change(content)
			}
			if _, err := library.Add(ctx, u.drafts, c.admit, "x", content); !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
			assertEmpty(t, u)
		})
	}
}

func TestStore(t *testing.T) {
	small := &library.Content{Outline: "# A\n", Topics: []library.Topic{{Key: "k", Title: "A"}}}
	dir := t.TempDir()
	s := openStore(t, dir)
	put := func(title string) int {
		n, err := s.Put(library.Course{Title: title}, small)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	first, second := put("one"), put("two")
	list := func(s *library.Store) (out []string) {
		cs, err := s.List()
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cs {
			out = append(out, fmt.Sprintf("%d %s", c.N, c.Title))
		}
		return out
	}
	if got := fmt.Sprint(list(s)); got != "[2 two 1 one]" {
		t.Errorf("list %s", got)
	}
	if err := s.Remove(second); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(second); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get after remove: %v", err)
	}
	if err := s.Remove(second); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("second remove: %v", err)
	}
	if n := put("three"); n == second {
		t.Error("the number of a removed course was given out again")
	}

	if _, err := s.Put(library.Course{Title: " "}, small); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("no title: %v", err)
	}
	big := &library.Content{Outline: small.Outline, Topics: []library.Topic{{Key: "k", Title: "A", Lesson: &library.Lesson{Markdown: strings.Repeat("a", library.MaxBytes)}}}}
	if _, err := s.Put(library.Course{Title: "big"}, big); !errors.Is(err, library.ErrTooLarge) {
		t.Errorf("too large: %v", err)
	}

	// A crash between the two files, and a changed content.json.
	if err := os.MkdirAll(filepath.Join(dir, "9"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "9", "content.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(first), "content.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	s = openStore(t, dir)
	if _, err := os.Stat(filepath.Join(dir, "9")); !os.IsNotExist(err) {
		t.Errorf("the unfinished course is still there: %v", err)
	}
	if got := fmt.Sprint(list(s)); got != "[3 three 1 one]" {
		t.Errorf("list after restart %s", got)
	}
	if _, _, err := s.Get(first); !errors.Is(err, library.ErrDamaged) {
		t.Errorf("changed content: %v", err)
	}
}

// Goal of F-42: 200 topics with a lesson and five exercises each in under 10 seconds.
func BenchmarkAdd200(b *testing.B) {
	var md strings.Builder
	for i := range 200 {
		fmt.Fprintf(&md, "# Topic %d\n\ntext\n\n", i)
	}
	content := &library.Content{Outline: md.String(), Rule: roadmap.Rule{Kind: roadmap.RuleDeepest}}
	sel, err := (&roadmaps.Draft{Content: []byte(content.Outline)}).Preview(roadmaps.Choice{Rule: content.Rule})
	if err != nil {
		b.Fatal(err)
	}
	var out map[string][]any
	_ = json.Unmarshal(aiSet(), &out)
	x := out["exercises"][0]
	raw, _ := json.Marshal(map[string]any{"exercises": []any{x, x, x, x, x}, "suggestions": []any{}})
	for _, t := range sel.Topics {
		set, err := exercises.Build(raw, exercises.Meta{StableKey: t.StableKey, TopicTitle: t.Title, Version: 1, CreatedAt: "2026-12-30T00:00:00Z",
			Generator: schema.ManifestGenerator{Adapter: "a", Skill: "s", SkillVersion: "1"}, CountMin: 1, CountMax: 10})
		if err != nil {
			b.Fatal(err)
		}
		s := &library.Set{Exercises: string(set.ExercisesMD), Manifest: string(set.ManifestJSON), Rubric: string(set.RubricJSON)}
		for _, a := range set.Answers {
			s.Answers = append(s.Answers, string(a.Content))
		}
		content.Topics = append(content.Topics, library.Topic{Key: t.StableKey, Title: t.Title,
			Lesson: &library.Lesson{Markdown: strings.Repeat("lesson text ", 1000)}, Set: s})
	}
	for b.Loop() {
		b.StopTimer()
		u := newUser(b)
		b.StartTimer()
		if _, err := library.Add(ctx, u.drafts, nil, "big", content); err != nil {
			b.Fatal(err)
		}
	}
}
