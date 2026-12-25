package httpserver_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"learninghub/internal/httpserver"
)

// T16.5: build drills only with run_tests on; predict, see the real output and the explanation; Leitner schedule.
func TestDrills(t *testing.T) {
	// run_tests off: no section, a note pointing at /settings, and the server refuses to build.
	off := newEnv(t)
	off.seedTopics()
	off.ad.Output = lessonOutput("درس")
	off.post("/topics/1/jobs/lesson", nil, true)
	id, _ := off.lastJob()
	off.pollUntilDone(id)
	if page := off.get("/topics/1").Body.String(); strings.Contains(page, `id="drills"`) || !strings.Contains(page, `evaluation.run_tests</code> روشن در دسترس است؛ <a href="/settings">`) {
		t.Error("run_tests off: want the section hidden and a note linking /settings")
	}
	if c := off.post("/topics/1/jobs/drills", nil, true).Code; c != http.StatusBadRequest {
		t.Errorf("run_tests off: want 400, got %d", c)
	}
	if _, err := off.db.Writer().Exec(`INSERT INTO drills (topic_id, lesson_version_id, concept, program, kind, expected, explanation_md, job_id)
		SELECT 1, id, 'c', 'p', 'output', 'x', 'e', ? FROM lesson_versions WHERE topic_id = 1`, id); err != nil {
		t.Fatal(err)
	}
	if list := off.do(httptest.NewRequest(http.MethodGet, "/topics", nil)).Body.String(); strings.Contains(list, "#drills") {
		t.Error("run_tests off: /topics must not link to the hidden drills section")
	}

	e := newEnv(t, func(s *httpserver.Settings) { s.RunTests = true })
	e.seedTopics()
	if c := e.post("/topics/1/jobs/drills", nil, true).Code; c != http.StatusConflict {
		t.Errorf("no lesson: want 409, got %d", c)
	}
	e.ad.Output = lessonOutput("درس")
	e.post("/topics/1/jobs/lesson", nil, true)
	lessonJob, _ := e.lastJob()
	e.pollUntilDone(lessonJob)
	e.seedExercise(1, ".go")
	if page := e.get("/topics/1").Body.String(); !strings.Contains(page, `id="drills"`) || !strings.Contains(page, ">ساخت تمرین</button>") {
		t.Error("run_tests on, no drills: want the section with the build button")
	}
	if c := e.post("/topics/1/jobs/drills", nil, true).Code; c != http.StatusAccepted {
		t.Fatalf("build: want 202, got %d", c)
	}
	j, _ := e.lastJob()
	e.pollUntilDone(j) // no drills handler in this env; the job service is covered by internal/services/drills

	// Three drills, seeded as the job would store them; hostile text in the program, the key and the explanation.
	if _, err := e.db.Writer().Exec(`INSERT INTO drills (id, topic_id, lesson_version_id, concept, program, kind, expected, explanation_md, job_id)
		SELECT 1, 1, lv.id, 'defer', 'package main // <script>alert(1)</script>', 'output', 'a  ' || char(10) || '<b>x</b>' || char(10), 'چرا؟ <img src=x onerror=alert(3)> [x](javascript:alert(2)) **defer**', ?
		FROM lesson_versions lv WHERE lv.topic_id = 1;
		INSERT INTO drills (id, topic_id, lesson_version_id, concept, program, kind, expected, explanation_md, job_id)
		SELECT 2, 1, lesson_version_id, 'race', 'package main', 'nondeterministic', '1', 'ناپایدار', job_id FROM drills WHERE id = 1;
		INSERT INTO drills (id, topic_id, lesson_version_id, concept, program, kind, expected, explanation_md, job_id)
		SELECT 3, 1, lesson_version_id, 'unused', 'package main', 'compile_error', 'declared and not used: x', 'متغیر', job_id FROM drills WHERE id = 1`, lessonJob); err != nil {
		t.Fatal(err)
	}
	page := e.get("/topics/1").Body.String()
	if !strings.Contains(page, "۳ تمرین از ۳") || !strings.Contains(page, `<div class="md" dir="ltr"><pre><code>package main // &lt;script&gt;`) {
		t.Error("want three due drills with the program escaped in an LTR code block")
	}
	if strings.Contains(page, "اطمینان و درستی") {
		t.Error("no answers: the calibration must stay hidden")
	}
	if list := e.do(httptest.NewRequest(http.MethodGet, "/topics", nil)).Body.String(); !strings.Contains(list, `تمرین‌های پیش‌بینی سررسید: <span><a href="/topics/1#drills">`) {
		t.Error("/topics: want the due drills under «برای مرور»")
	}
	for _, label := range []string{`aria-label="خروجی پیش‌بینی‌شده"`, "<legend>چقدر مطمئنی؟</legend>", `name="confidence" value="1" required`} {
		if !strings.Contains(page, label) {
			t.Errorf("form: missing %s", label)
		}
	}

	answer := func(drill, choice, conf, pred string) *httptest.ResponseRecorder {
		return e.post("/topics/1/drills/"+drill, url.Values{"choice": {choice}, "confidence": {conf}, "prediction": {pred}}, false)
	}
	state := func(drill string) (box, dueDays int) {
		box = e.count(`SELECT box FROM drills WHERE id = ` + drill)
		dueDays = e.count(`SELECT CAST(round(julianday(due_at) - julianday('now')) AS INTEGER) FROM drills WHERE id = ` + drill)
		return
	}
	for _, bad := range []url.Values{
		{"choice": {"output"}, "confidence": {"0"}}, {"choice": {"output"}, "confidence": {"4"}},
		{"choice": {"run"}, "confidence": {"2"}}, {"choice": {"output"}}, {"choice": {"output"}, "confidence": {"2"}, "prediction": {strings.Repeat("x", 9000)}},
	} {
		if c := e.post("/topics/1/drills/1", bad, false).Code; c != http.StatusBadRequest {
			t.Errorf("%v: want 400, got %d", bad, c)
		}
	}
	if c := answer("99", "output", "2", "").Code; c != http.StatusNotFound {
		t.Errorf("unknown drill: want 404, got %d", c)
	}
	if c := e.post("/topics/2/drills/1", url.Values{"choice": {"output"}, "confidence": {"2"}}, false).Code; c != http.StatusNotFound {
		t.Errorf("another topic's drill: want 404, got %d", c)
	}
	req := httptest.NewRequest(http.MethodPost, "/topics/1/drills/1", strings.NewReader("choice=output&confidence=2"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c := e.do(req).Code; c != http.StatusForbidden {
		t.Errorf("no CSRF: want 403, got %d", c)
	}
	if n := e.count(`SELECT COUNT(*) FROM drill_answers`); n != 0 {
		t.Fatalf("refused answers stored %d rows", n)
	}

	// Correct: CRLF and trailing spaces are ignored ⇒ box 2, due in 8 days (confidence 3 = Easy); the reveal escapes the key.
	rec := answer("1", "output", "3", "a\r\n<b>x</b>  \r\n\r\n")
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/topics/1?answer=") {
		t.Fatalf("answer: %d %q", rec.Code, loc)
	}
	if b, d := state("1"); b != 2 || d != 8 {
		t.Errorf("correct: box %d due in %d days, want 2 and 8 (Easy, first review)", b, d)
	}
	reveal := e.get(strings.TrimSuffix(rec.Header().Get("Location"), "#drill-result")).Body.String()
	if !strings.Contains(reveal, "</svg> درست پیش‌بینی کردی") || !strings.Contains(reveal, "<pre dir=\"ltr\"><code>a  \n&lt;b&gt;x&lt;/b&gt;") || !strings.Contains(reveal, "<strong>defer</strong>") || !strings.Contains(reveal, "۲ تمرین از ۳") {
		t.Error("reveal: want the verdict, the escaped real output in LTR, the rendered explanation and drill 1 no longer due")
	}
	for _, bad := range []string{"<script>alert", "javascript:alert", "onerror=", "<b>x</b>"} {
		if strings.Contains(reveal, bad) {
			t.Errorf("reveal contains %q", bad)
		}
	}
	// A double-click's second submit records nothing and shows the same answer.
	if again := answer("1", "output", "1", "wrong"); again.Header().Get("Location") != rec.Header().Get("Location") {
		t.Errorf("double submit: redirected to %q", again.Header().Get("Location"))
	}
	if n := e.count(`SELECT COUNT(*) FROM drill_answers`); n != 1 {
		t.Errorf("double submit: %d answers, want 1", n)
	}

	// Wrong kind ⇒ box 1, due in 1 day; a right kind needs no text.
	rec = answer("2", "output", "2", "1")
	if b, d := state("2"); b != 1 || d != 1 {
		t.Errorf("wrong: box %d due in %d days, want 1 and 1", b, d)
	}
	if reveal := e.get(strings.TrimSuffix(rec.Header().Get("Location"), "#drill-result")).Body.String(); !strings.Contains(reveal, "</svg> پیش‌بینی درست نبود") || !strings.Contains(reveal, "خروجی این برنامه ثابت نیست") {
		t.Error("wrong reveal: want the verdict and the real kind")
	}
	answer("3", "compile_error", "1", "ignored")
	if b, _ := state("3"); b != 2 {
		t.Errorf("compile_error predicted: box %d, want 2", b)
	}
	if n := e.count(`SELECT COUNT(*) FROM drill_answers WHERE drill_id = 3 AND prediction = '' AND correct = 1 AND confidence = 1`); n != 1 {
		t.Error("compile_error answer: want a correct row with no prediction text")
	}

	// A wrong output prediction shows the first differing line; another topic's answer is not shown.
	if _, err := e.db.Writer().Exec(`UPDATE drills SET due_at = '2000-01-01T00:00:00.000Z' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	rec = answer("1", "output", "3", "a\n<b>y</b>")
	if b, d := state("1"); b != 1 || d != 1 {
		t.Errorf("wrong output: box %d due in %d days, want 1 and 1", b, d)
	}
	loc := strings.TrimSuffix(rec.Header().Get("Location"), "#drill-result")
	if !strings.Contains(e.get(loc).Body.String(), "اولین تفاوت در خط ۲") {
		t.Error("wrong output: want the first differing line")
	}
	if strings.Contains(e.get(strings.Replace(loc, "/topics/1", "/topics/2", 1)).Body.String(), `id="drill-result"`) {
		t.Error("another topic must not reveal this answer")
	}

	// T16.6: «زیاد» was right once in two ⇒ 50% and the overconfidence note; «کم» 1 of 1.
	page = e.get("/topics/1").Body.String()
	for _, want := range []string{"اطمینان و درستی", `<meter min="0" max="100" value="50" aria-hidden="true"></meter> ۵۰٪ درست`, "(۱ از ۱)", "بیش از حد مطمئنی</strong>"} {
		if !strings.Contains(page, want) {
			t.Errorf("calibration: missing %s", want)
		}
	}
}

// seedExercise gives the topic a current exercise set whose one answer file has the extension ext (F-26).
func (e *env) seedExercise(topic int64, ext string) {
	e.t.Helper()
	b := 800 + topic*10
	for _, q := range []string{
		`INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES
			(?1, ?2, 'exercises_md', 'f26/' || ?2 || '/exercises.md', 'h', 1),
			(?1 + 1, ?2, 'manifest', 'f26/' || ?2 || '/manifest.json', 'h', 1),
			(?1 + 2, ?2, 'rubric', 'f26/' || ?2 || '/rubric.json', 'h', 1),
			(?1 + 3, ?2, 'answer', 'f26/' || ?2 || '/q01' || ?3, 'h', 1)`,
		`INSERT INTO exercise_sets (id, topic_id, version, exercises_file, manifest_file, rubric_file, is_current) VALUES (?1, ?2, 1, ?1, ?1 + 1, ?1 + 2, 1)`,
		`INSERT INTO exercises (set_id, ex_id, ord, title, type, difficulty, weight, answer_file_id, template_sha256) VALUES (?1, 'q01', 1, 't', 'coding', 'easy', 1, ?1 + 3, 'h')`,
	} {
		if _, err := e.db.Writer().Exec(q, b, topic, ext); err != nil {
			e.t.Fatal(err)
		}
	}
}

// F-26 (T22.17): drills are offered and built only for a topic with a current Go exercise; existing drills stay.
func TestDrillsGoOnly(t *testing.T) {
	e := newEnv(t, func(s *httpserver.Settings) { s.RunTests = true })
	e.seedTopics()
	e.ad.Output = lessonOutput("درس")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	const button, note = `action="/topics/1/jobs/drills"`, "تمرین پیش‌بینی برنامه Go است"
	if page := e.get("/topics/1").Body.String(); strings.Contains(page, button) || !strings.Contains(page, note) {
		t.Error("no exercise set: want the note, not the button")
	}
	e.seedExercise(1, ".py")
	calls := len(e.ad.Inputs())
	if rec := e.post("/topics/1/jobs/drills", nil, true); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), note) {
		t.Errorf("only .py answers: want 422 with the note, got %d", rec.Code)
	}
	if last, _ := e.lastJob(); last != id || len(e.ad.Inputs()) != calls {
		t.Error("only .py answers: no job and no AI call")
	}
	if _, err := e.db.Writer().Exec(`INSERT INTO drills (topic_id, lesson_version_id, concept, program, kind, expected, explanation_md, job_id)
		SELECT 1, id, 'c', 'package main', 'output', 'x', 'e', ? FROM lesson_versions WHERE topic_id = 1`, id); err != nil {
		t.Fatal(err)
	}
	if page := e.get("/topics/1").Body.String(); !strings.Contains(page, `id="drills"`) || !strings.Contains(page, "/drills/1") || strings.Contains(page, button) {
		t.Error("existing drill in a non-Go topic: want it shown and answerable, without the build button")
	}
	if _, err := e.db.Writer().Exec(`UPDATE files SET rel_path = 'f26/1/q01.go' WHERE id = 813`); err != nil {
		t.Fatal(err)
	}
	if page := e.get("/topics/1").Body.String(); !strings.Contains(page, button) {
		t.Error("a .go answer: want the build button")
	}
	if c := e.post("/topics/1/jobs/drills", nil, true).Code; c != http.StatusAccepted {
		t.Errorf("a .go answer: want 202, got %d", c)
	}
}
