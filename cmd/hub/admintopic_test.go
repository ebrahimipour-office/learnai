package main

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"learninghub/internal/accounts"
	"learninghub/internal/fsx"
	"learninghub/internal/httpserver"
	"learninghub/internal/i18n"
	"learninghub/internal/schema"
	"learninghub/internal/services/evaluation"
	"learninghub/internal/store"
	"learninghub/internal/viz"
)

const (
	evil     = `<script>alert(1)</script><img src=x onerror=alert(1)>`
	topicURL = "/courses/1/topics/1"
	// T27.2: the admin sees the pictures of a lesson too.
	lessonDiagram = "```lh-diagram\n" + `{"id":"d1","title":"T","text":"X","nodes":[{"id":"a","label":"A","style":"box"},{"id":"b","label":"B","style":"box"}],"edges":[],"steps":[{"show":["a"],"text":"S"}]}` + "\n```\n"
)

// lessonCheck is a question inside the lesson; option 1 is the correct one.
func lessonCheck(t *testing.T, key, mark string) viz.Block {
	t.Helper()
	spec, _ := json.Marshal(map[string]any{"id": key, "question": "CHECK-Q " + mark, "code": "CHECK-CODE " + mark, "options": []any{
		map[string]any{"text": "CHECK-0 " + mark, "correct": false, "feedback": "FEEDBACK-0 " + mark},
		map[string]any{"text": "CHECK-1 " + mark, "correct": true, "feedback": "FEEDBACK-1 " + mark}}})
	b, err := viz.New(viz.KindCheck, spec)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// T27.7, AC-1: an answer to a question inside a lesson goes to the learner's own data only, and a plain form
// carries the token of its session.
func TestCheckAnswerIsolated(t *testing.T) {
	m, acc := serverManager(t)
	h := httpserver.Wrap("", m.sm, m).Handler
	id := addUser(t, acc, "u@x.org")
	addUser(t, acc, "v@x.org")
	db := openClosed(t, m.dir(id))
	defer db.Close()
	seedTopicWork(t, m.dir(id), db, "")
	u, v := signIn(t, h, acc, "u@x.org"), signIn(t, h, acc, "v@x.org")
	const url1 = "/topics/1/blocks/c2/answer"
	count := func() (n int) {
		t.Helper()
		if err := db.Writer().QueryRow(`SELECT COUNT(*) FROM block_answers WHERE block_key = 'c2'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	form := url.Values{"version": {"2"}, "sha": {lessonCheck(t, "c2", "").SHA256}, "choice": {"0"}}
	if w := v.do("POST", url1, form); w.Code != 404 || count() != 0 {
		t.Errorf("another user's question: %d, %d answers", w.Code, count())
	}
	p := u.page("/topics/1")
	has(t, "lesson", p, `<input type="hidden" name="csrf_token" value="`+u.csrf+`">`+"\n"+`<input type="hidden" name="version" value="2">`)
	if w := u.do("POST", url1, form); w.Code != 303 || count() != 1 {
		t.Errorf("own question: %d, %d answers", w.Code, count())
	}
}

// topicTabs is every tab of topic 1 with something chosen on it.
var topicTabs = []string{"", "?v=1", "/source", "/exercises", "/exercises?ex=q01&old=2", "/results", "/results?attempt=1&ex=q01", "/project", "/project?v=1&attempt=1", "/more", "/more?qa=all"}

func put(t *testing.T, dir, rel, text string) {
	t.Helper()
	p := filepath.Join(dir, "topics", "01-vars", filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// seedTopicWork adds to seedWork everything topic 1 can hold: an old lesson, a source, hints, two earlier
// answers, a report on q01, a graded project, questions, a note, a recall and cards. mark goes into every text.
func seedTopicWork(t *testing.T, dir string, db *store.DB, mark string) {
	t.Helper()
	seedWork(t, dir, db)
	for _, f := range [][2]string{
		{"lesson.md", "# Lesson two\n\nLESSON-NOW " + mark + "\n\n" + lessonDiagram + "\n" + lessonCheck(t, "c1", mark).Fence() + "\n" + lessonCheck(t, "c2", mark).Fence()}, {"lesson/history/v0.md", "LESSON-OLD " + mark}, {"source.md", "SOURCE " + mark},
		{"exercises/set-01/exercises.md", "# Set\n\n## [q01] q\n\nQUESTION-1 " + mark + "\n\n## [q02] q\n\nQUESTION-2\n"},
		{"exercises/set-01/manifest.json", `{"exercises":[{"id":"q01","estimated_minutes":7}]}`},
		{"exercises/set-01/q01.go", "// head\n// " + fsx.AnswerMarker + "\n\nANSWER-NOW " + mark},
		{"exercises/set-01/history/q01.0001.go", "// blank\n"}, {"exercises/set-01/history/q01.0002.go", "ANSWER-OLD " + mark},
		{"exercises/set-01/history/q01.x.go", "stray"},
		{"notes/notes-0001.md", "NOTE-OLD"}, {"notes/notes-0002.md", "NOTE-NOW " + mark},
		{"answers/v1/project/go.mod", "module calc"}, {"answers/v1/project/calc/calc.go", "PROJECT-CODE " + mark},
		{"recall/recall-001.md", "x"},
	} {
		put(t, dir, f[0], f[1])
	}
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	put(t, dir, ".internal/rubric.json", js(map[string]any{"exercises": []any{map[string]any{"id": "q01", "hints": []string{"HINT-1 " + mark, "HINT-2"}}}}))
	put(t, dir, ".internal/project.json", js(map[string]any{"brief": "BRIEF " + mark}))
	put(t, dir, "report.json", js(map[string]any{"version": 1, "attempt": 1, "score": 64, "tests_skip": "off", "teaching_notes_markdown": "PROJECT-NOTES " + mark,
		"criteria": []any{map[string]any{"criterion_id": "c1", "awarded": 6, "max": 10, "comment": "PROJECT-COMMENT " + mark}}}))
	var ev evaluation.Evaluation
	json.Unmarshal([]byte(js(map[string]any{"exercise_id": "q01", "score": 82, "criteria_scores": []any{map[string]any{"criterion_id": "c1", "awarded": 82, "comment": "COMMENT " + mark, "evidence": "ANSWER"}},
		"corrected_answer": map[string]any{"format": "text", "content": "CORRECTED"}, "teaching_notes_markdown": "TEACHING " + mark})), &ev)
	graded := []byte("ANSWER-OLD " + mark)
	rep, _, _ := evaluation.Report(evaluation.ReportInput{Weight: 1, Question: []byte("## [q01] q\n\nQUESTION-1\n"), Answer: graded, AttemptNo: 1, RubricVersion: 1,
		Rubric: schema.RubricExercise{ID: "q01", Criteria: []schema.Criterion{{ID: "c1", Description: "d", MaxPoints: 100, Category: "correctness"}}}, Eval: ev})
	put(t, dir, "reports/q01-report.md", string(rep))

	id := 20
	file := func(kind, owner, rel string) string {
		id++
		return fmt.Sprintf(`INSERT INTO files (id, topic_id, kind, owner_type, owner_id, rel_path, sha256, size_bytes) VALUES (%d, 1, '%s', '%s', 1, 'topics/01-vars/%s', 'x', 1)`, id, kind, owner, rel)
	}
	job := func(id int, kind string) string {
		return fmt.Sprintf(`INSERT INTO jobs (id, kind, scope_key, topic_id, status, log_dir, params) VALUES (%d, '%s', 'topic:1', 1, 'succeeded', 'LOGDIR-SECRET', '{"note":"PARAMS-SECRET"}')`, id, kind)
	}
	mustExec(t, db.Writer(),
		file("lesson", "", "lesson/history/v0.md"), file("source", "", "source.md"), file("report", "attempt_item", "reports/q01-report.md"), // 21, 22, 23
		file("manifest", "", ".internal/project.json"), file("result", "", "report.json"), // 24, 25
		file("answer", "project", "answers/v1/project/go.mod"), file("answer", "project", "answers/v1/project/calc/calc.go"), file("source", "", "recall/recall-001.md"), // 26, 27, 28
		job(1, "qa"), job(2, "qa"), job(3, "project"), job(4, "project_evaluate"), job(5, "recall"), job(6, "flashcards"),
		`UPDATE topics SET source_file_id = 22, source_start_line = 3, source_end_line = 9 WHERE id = 1`,
		`UPDATE lesson_versions SET version = 2 WHERE id = 1`,
		`INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current, created_at) VALUES (2, 1, 1, 21, '[]', 0, '2026-01-20T10:00:00.000Z')`,
		fmt.Sprintf(`INSERT INTO block_answers (lesson_version_id, block_key, spec_sha256, choice, correct) VALUES (1, 'c1', '%[1]s', 1, 1), (1, 'c1', '%[1]s', 0, 0)`, lessonCheck(t, "c1", mark).SHA256),
		`INSERT INTO hint_reveals (exercise_id, level) VALUES (1, 1)`, `INSERT INTO exercise_flags (exercise_id) VALUES (2)`,
		fmt.Sprintf(`INSERT INTO attempt_items (id, attempt_id, exercise_id, status, answer_sha256, score, report_file, error_types, flags) VALUES (1, 1, 1, 'evaluated', '%s', 82, 23, '[]', '[]')`, fsx.HashBytes(graded)),
		`INSERT INTO attempt_items (id, attempt_id, exercise_id, status, score, error_types, flags) VALUES (2, 1, 2, 'unanswered', 0, '[]', '[]')`,
		fmt.Sprintf(`INSERT INTO lesson_qa (topic_id, lesson_version_id, question, answer_md, job_id) VALUES (1, 1, 'LESSON-Q %[1]s', 'LESSON-A %[1]s', 1)`, mark),
		fmt.Sprintf(`INSERT INTO lesson_qa (topic_id, lesson_version_id, question, answer_md, job_id, attempt_item_id) VALUES (1, 1, 'REPORT-Q %[1]s', 'REPORT-A %[1]s', 2, 1)`, mark),
		`INSERT INTO projects (id, topic_id, version, spec_file, job_id) VALUES (1, 1, 1, 24, 3)`,
		`INSERT INTO project_evaluations (project_id, attempt, score, report_file, job_id) VALUES (1, 1, 64, 25, 4)`,
		fmt.Sprintf(`INSERT INTO recall_attempts (topic_id, lesson_version_id, file_id, covered, total, missed, misconceptions, job_id) VALUES (1, 1, 28, 1, 4, '["MISSED"]', '["WRONG %s"]', 5)`, mark),
		`INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, job_id) VALUES (1, 1, 1, 'f', 'b', 6), (2, 1, 1, 'f', 'b', 6)`,
		`UPDATE flashcards SET due_at = '2999-01-01T00:00:00.000Z' WHERE id = 2`,
		`INSERT INTO card_reviews (card_id, knew, box_before, box_after, reviewed_at) VALUES (1, 1, 1, 2, '2026-02-02T00:00:00.000Z'), (1, 0, 1, 1, '2026-02-02T00:00:00.000Z'), (2, 1, 1, 2, '2026-02-02T00:00:00.000Z')`)
}

// adminOver is an admin, reading in English, and a learner with seedTopicWork whose tenant is closed.
func adminOver(t *testing.T, mark string) (m *manager, acc *accounts.Store, boss client, id int64) {
	t.Helper()
	m, acc = serverManager(t)
	h := httpserver.Wrap("", m.sm, m).Handler
	addUser(t, acc, "boss@x.org")
	acc.SetAdmin("boss@x.org", true)
	boss = signIn(t, h, acc, "boss@x.org")
	boss.do("POST", "/settings/ui-language", url.Values{"ui_language": {"en"}})
	id = addUser(t, acc, "u@x.org")
	db := openClosed(t, m.dir(id))
	seedTopicWork(t, m.dir(id), db, mark)
	db.Close()
	return m, acc, boss, id
}

func (c client) page(path string) string {
	c.t.Helper()
	w := c.do("GET", path, nil)
	if w.Code != 200 {
		c.t.Fatalf("%s: %d", path, w.Code)
	}
	return w.Body.String()
}

func has(t *testing.T, where, page string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(page, s) {
			t.Errorf("%s lacks %q", where, s)
		}
	}
}

func lacks(t *testing.T, where, page string, bad ...string) {
	t.Helper()
	for _, s := range bad {
		if strings.Contains(page, s) {
			t.Errorf("%s has %q", where, s)
		}
	}
}

// AC-24: from /admin to any answer and its feedback by links only, with the learner's own texts and scores.
func TestAdminTopicPage(t *testing.T) {
	m, acc, boss, id := adminOver(t, "")
	base := userPath(id) + topicURL
	for _, step := range [][2]string{{"/admin", userPath(id)}, {userPath(id), userPath(id) + "/courses/1"}, {userPath(id) + "/courses/1", base},
		{base, base + "/exercises"}, {base, base + "/source"}, {base, base + "/project"}, {base, base + "/more"}, {base, base + "/results"},
		{base + "/results", base + "/results?v=1&amp;attempt=1&amp;ex=q01#report"}, {base + "/exercises", base + "/exercises?v=1&amp;ex=q01&amp;old=2#q01"},
		{base + "/more", base + "/results?v=1&amp;attempt=1&amp;ex=q01#report"}} {
		has(t, step[0], boss.page(step[0]), `href="`+step[1]+`"`)
	}

	p := boss.page(base)
	has(t, "lesson", p, "LESSON-NOW", `id="viz-d1"`, "<svg ", `<ol class="steps"><li data-show=`, i18n.T("en", "admin.view.bar", "u@x.org"), `href="`+base+`?v=1"`)
	lacks(t, "lesson", p, "LESSON-OLD")
	// T27.7: the questions with the last answer, without a form; an unanswered one keeps its answer to itself.
	has(t, "lesson", p, `id="viz-c1"`, "FEEDBACK-0", `class="result wrong"`, `id="viz-c2"`, i18n.T("en", "check.unanswered"))
	lacks(t, "lesson", p, "FEEDBACK-1", "/blocks/", i18n.T("en", "check.submit"), i18n.T("en", "check.again"))
	has(t, "old lesson", boss.page(base+"?v=1"), "LESSON-OLD")
	has(t, "source", boss.page(base+"/source"), "SOURCE")

	p = boss.page(base + "/exercises")
	has(t, "exercises", p, "QUESTION-1", "QUESTION-2", "ANSWER-NOW", "HINT-1", "HINT-2", i18n.T("en", "admin.ex.hints", "2", "1"),
		i18n.T("en", "set.broken"), i18n.T("en", "exercise.minutes", "7"), i18n.T("en", "admin.ex.answer.none"), "// blank", i18n.T("en", "set.answered", "1", "2"))
	lacks(t, "exercises", p, "ANSWER-OLD", "stray", fsx.AnswerMarker, i18n.T("en", "admin.ex.starter.none"))
	if n := strings.Count(p, ">"+i18n.T("en", "admin.ex.opened")+"<"); n != 1 {
		t.Errorf("%d hints are marked as opened", n)
	}
	p = boss.page(base + "/exercises?ex=q01&old=2")
	has(t, "earlier answer", p, "ANSWER-OLD", i18n.T("en", "admin.ex.answer.old", "2"))
	lacks(t, "earlier answer", p, "ANSWER-NOW")

	p = boss.page(base + "/results?attempt=1&ex=q01")
	q, a, f := strings.Index(p, "QUESTION-1"), strings.Index(p, "ANSWER-OLD"), strings.Index(p, "COMMENT")
	if q < 0 || a < q || f < a || strings.Contains(p, "ANSWER-NOW") {
		t.Errorf("results: question at %d, answer at %d, feedback at %d", q, a, f)
	}
	has(t, "results", p, `<span class="score">91.50</span>`, "82 of 100", "TEACHING", "CORRECTED", "REPORT-Q", "REPORT-A")
	has(t, "project", boss.page(base+"/project"), "BRIEF", "PROJECT-CODE", "module calc", i18n.T("en", "project.score", "64"), "PROJECT-COMMENT", "PROJECT-NOTES")
	p = boss.page(base + "/more")
	has(t, "more", p, "LESSON-Q", "LESSON-A", "REPORT-Q", "REPORT-A", "NOTE-NOW", "MISSED", "WRONG", i18n.T("en", "recall.coverage", "25", "1", "4"),
		"<dd>2</dd>", "<dd>1</dd>", i18n.T("en", "admin.more.cards.reviews", "67%", "2", "3"))
	lacks(t, "more", p, "NOTE-OLD")
	form := regexp.MustCompile(`<form[^>]*action="/(topics|files|jobs|admin)`)
	for _, tab := range topicTabs {
		if p := boss.page(base + tab); form.MatchString(p) || strings.Contains(p, "hx-post") {
			t.Errorf("%q has a form", tab)
		}
	}

	// Another topic, with nothing in it, opens on every tab.
	for _, tab := range []string{"", "/source", "/exercises", "/results", "/project", "/more"} {
		boss.page(userPath(id) + "/courses/1/topics/2" + tab)
	}
	n := len(views(t, acc)) // user, course, topics 1 and 2: the tabs of a topic are one page
	if n != 4 {
		t.Errorf("%d views recorded, want 4", n)
	}

	// AC-25: wrong addresses.
	other := addUser(t, acc, "other@x.org")
	db := openClosed(t, m.dir(other))
	mustExec(t, db.Writer(), `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'x', 'Other', '{}')`)
	db.Close()
	for _, p := range []string{userPath(id) + "/courses/2/topics/1", userPath(id) + "/courses/1/topics/4", userPath(id) + "/courses/1/topics/99", userPath(id) + "/courses/1/topics/x",
		base + "/answers", base + "/more/x", userPath(other) + topicURL, userPath(999) + topicURL} {
		if w := boss.do("GET", p, nil); w.Code != 404 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	if len(views(t, acc)) != n {
		t.Error("a 404 was recorded")
	}

	// The learner's own pages say the same; signing in opens their tenant, so this comes last.
	user := signIn(t, boss.h, acc, "u@x.org")
	user.do("POST", "/settings/ui-language", url.Values{"ui_language": {"en"}})
	user.do("POST", "/settings/privacy", url.Values{"ack": {"1"}})
	has(t, "own report", user.page("/topics/1/reports?attempt=1&ex=q01"), "QUESTION-1", "ANSWER-OLD", "COMMENT", "TEACHING", "91.50", "REPORT-A", ">82")
	has(t, "own lesson", user.page("/topics/1"), "LESSON-NOW", "NOTE-NOW", "LESSON-A", i18n.T("en", "recall.coverage", "25", "1", "4"))
	has(t, "own project", user.page("/topics/1/project"), "BRIEF", i18n.T("en", "project.score", "64"), "PROJECT-COMMENT")
	for _, tab := range topicTabs {
		if w := user.do("GET", base+tab, nil); w.Code != 404 {
			t.Errorf("non-admin %q: %d", tab, w.Code)
		}
	}
}

// FR-74: the page says when the answer is no longer the graded one.
func TestAdminTopicChangedAnswer(t *testing.T) {
	m, _, boss, id := adminOver(t, "")
	path := userPath(id) + topicURL + "/results?attempt=1&ex=q01"
	changed, gone := i18n.T("en", "admin.results.changed"), i18n.T("en", "admin.results.gone")
	has(t, "changed", boss.page(path), changed, `href="`+userPath(id)+topicURL+`/exercises?v=1#q01"`)
	put(t, m.dir(id), "exercises/set-01/q01.go", "ANSWER-OLD ")
	lacks(t, "same answer", boss.page(path), changed, gone)
	os.Remove(filepath.Join(m.dir(id), "topics/01-vars/exercises/set-01/q01.go"))
	p := boss.page(path)
	has(t, "no answer file", p, gone, "ANSWER-OLD")
	lacks(t, "no answer file", p, changed)
}

// FR-75: a missing, oversized or damaged file costs its own section only.
func TestAdminTopicMissingFile(t *testing.T) {
	m, _, boss, id := adminOver(t, "")
	base, dir := userPath(id)+topicURL, filepath.Join(m.dir(id), "topics", "01-vars")
	for _, c := range []struct {
		rel, tab string
		keeps    []string
	}{
		{"lesson.md", "", []string{`?v=1"`}},
		{"source.md", "/source", nil},
		{"exercises/set-01/exercises.md", "/exercises", []string{"ANSWER-NOW", "HINT-1"}},
		{"exercises/set-01/q01.go", "/exercises", []string{"QUESTION-1", "HINT-1", "// blank"}},
		{".internal/rubric.json", "/exercises", []string{"QUESTION-1", "ANSWER-NOW"}},
		{"exercises/set-01/exercises.md", "/results?ex=q01", []string{"ANSWER-OLD", "COMMENT"}},
		{"reports/q01-report.md", "/results?ex=q01", []string{"QUESTION-1", "91.50"}},
		{"answers/v1/project/calc/calc.go", "/project", []string{"BRIEF", "module calc", "PROJECT-COMMENT"}},
		{".internal/project.json", "/project", []string{"PROJECT-CODE", "PROJECT-COMMENT"}},
		{"report.json", "/project", []string{"BRIEF", "PROJECT-CODE"}},
	} {
		alerts := func(page string) int { return strings.Count(page, `role="alert"`) }
		before := alerts(boss.page(base + c.tab)) // the layout has some of its own
		p := filepath.Join(dir, filepath.FromSlash(c.rel))
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		os.Remove(p)
		page := boss.page(base + c.tab)
		has(t, "without "+c.rel, page, c.keeps...)
		if n := alerts(page) - before; n != 1 {
			t.Errorf("without %s: %d new error messages, want 1", c.rel, n)
		}
		os.WriteFile(p, b, 0o600)
	}
	put(t, m.dir(id), "exercises/set-01/q01.go", strings.Repeat("x", 2<<20))
	p := boss.page(base + "/exercises")
	has(t, "huge answer", p, "QUESTION-1", html.EscapeString(i18n.T("en", "msg.file.too_large", "topics/01-vars/exercises/set-01/q01.go")))
	if len(p) > 1<<20 {
		t.Error("the huge file is on the page")
	}
	put(t, m.dir(id), "reports/q01-report.md", "HAND-EDITED")
	has(t, "report without an answer", boss.page(base+"/results?ex=q01"), "HAND-EDITED", i18n.T("en", "admin.results.noanswer"))
	put(t, m.dir(id), "notes/notes-0003.md/x", "") // a folder is not a note
	has(t, "notes", boss.page(base+"/more"), "NOTE-NOW")
}

// AC-27.
func TestAdminPagesHideSecrets(t *testing.T) {
	m, acc, boss, id := adminOver(t, "")
	if err := acc.SetMasterKey([]byte(strings.Repeat("k", 32))); err != nil {
		t.Fatal(err)
	}
	if err := acc.SaveKey(id, "sk-ant-secret-WXYZ"); err != nil {
		t.Fatal(err)
	}
	secrets := []string{"sk-ant", "WXYZ", "LOGDIR-SECRET", "PARAMS-SECRET", "$argon2", boss.cookie, m.cfg.BaseDir, filepath.ToSlash(m.cfg.BaseDir)}
	pages := []string{"", "/courses/1"}
	for _, tab := range topicTabs {
		pages = append(pages, topicURL+tab)
	}
	for range 2 {
		for _, p := range pages {
			lacks(t, p, boss.page(userPath(id)+p), secrets...)
		}
		os.RemoveAll(filepath.Join(m.dir(id), "topics")) // the messages about missing files too
	}
}

// AC-29: HTML and script in any text of the learner or the AI are shown, not run.
func TestAdminTopicEscapes(t *testing.T) {
	_, _, boss, id := adminOver(t, evil)
	escaped := html.EscapeString(evil)
	for _, tab := range topicTabs {
		p := boss.page(userPath(id) + topicURL + tab)
		lacks(t, tab, p, "<script>alert", "<img src=x", "<img src=\"x\"")
	}
	for tab, texts := range map[string][]string{"/exercises": {"ANSWER-NOW "}, "/exercises?ex=q01&old=2": {"ANSWER-OLD "}, "/results?ex=q01": {"ANSWER-OLD ", "REPORT-Q "},
		"/project": {"PROJECT-CODE "}, "/more": {"NOTE-NOW ", "LESSON-Q ", "REPORT-Q "}} {
		for _, s := range texts {
			has(t, tab, boss.page(userPath(id)+topicURL+tab), s+escaped)
		}
	}
}

// The answer count of the course page with an oversized answer and without the folder, and the storage number,
// which is measured once a minute (T25.4).
func TestAdminCourseCounts(t *testing.T) {
	m, _, boss, id := adminOver(t, "")
	path := userPath(id) + "/courses/1"
	count := func(n string) string { return i18n.T("en", "admin.topic.of", n, "2") }
	has(t, "one answer", boss.page(path), count("1"))
	n, err := m.UserNumbers(t.Context(), id)
	if err != nil || n.Used == 0 {
		t.Fatalf("used %d, %v", n.Used, err)
	}
	put(t, m.dir(id), "exercises/set-01/q02.go", "answered")
	has(t, "two answers", boss.page(path), count("2"))
	put(t, m.dir(id), "exercises/set-01/q02.go", strings.Repeat("x", 2<<20))
	has(t, "a huge answer", boss.page(path), count("1"))
	if again, _ := m.UserNumbers(t.Context(), id); again.Used != n.Used {
		t.Errorf("the folder was measured again: %d, then %d", n.Used, again.Used)
	}
	os.RemoveAll(filepath.Join(m.dir(id), "topics/01-vars/exercises/set-01"))
	has(t, "no folder", boss.page(path), count("0"))
}
