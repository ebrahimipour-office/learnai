package httpserver_test

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"learninghub/internal/viz"
)

const (
	feedback0 = "بافر یک جا دارد"
	feedback1 = "بی‌درنگ شاخه"
	feedback2 = "این وقتی رخ می‌دهد"
)

func question(t *testing.T) viz.Block {
	t.Helper()
	spec, err := os.ReadFile("../viz/testdata/select.json")
	if err != nil {
		t.Fatal(err)
	}
	b, err := viz.New(viz.KindCheck, spec)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// checkLesson makes version 1 of topic 1 a lesson with the question c1.
func (e *env) checkLesson(b viz.Block) {
	e.t.Helper()
	e.seedTopics()
	e.ad.Output = lessonOutput("## مقدمه\n\n" + b.Fence())
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
}

func answerForm(version, sha, choice string) url.Values {
	return url.Values{"version": {version}, "sha": {sha}, "choice": {choice}}
}

const answerURL = "/topics/1/blocks/c1/answer"

// T27.7: the page never holds the answer before it is given.
func TestAnswerNotInHTML(t *testing.T) {
	e := newEnv(t)
	b := question(t)
	e.checkLesson(b)
	body := e.get("/topics/1").Body.String()
	for _, want := range []string{`<figure class="viz viz-check" id="viz-c1">`, `<legend><bdi dir="rtl">خروجی این برنامه چیست؟</bdi></legend>`, `case ch &lt;- 2:`,
		`name="choice" value="2" required>`, `name="sha" value="` + b.SHA256 + `"`, `name="csrf_token" value="` + e.sm.CSRFToken() + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s:\n%s", want, body)
		}
	}
	for _, leak := range []string{feedback0, feedback1, feedback2, "correct", "feedback", "lh-check", " checked>", `class="result`} {
		if strings.Contains(body, leak) {
			t.Errorf("the page has %q before an answer", leak)
		}
	}
	// A wrong answer tells its own feedback only.
	body = e.post(answerURL, answerForm("1", b.SHA256, "0"), true).Body.String()
	if !strings.Contains(body, feedback0) || strings.Contains(body, feedback1) || strings.Contains(body, feedback2) || !strings.Contains(body, `class="result wrong"`) {
		t.Errorf("after a wrong answer:\n%s", body)
	}
}

func TestBlockAnswer(t *testing.T) {
	e := newEnv(t)
	b := question(t)
	e.checkLesson(b)

	rec := e.post(answerURL, answerForm("1", b.SHA256, "1"), true)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(body), `<figure class="viz viz-check" id="viz-c1">`) || strings.Contains(body, "<html") ||
		!strings.Contains(body, `class="result right"`) || !strings.Contains(body, feedback1) || !strings.Contains(body, feedback2) || strings.Count(body, " checked>") != 1 {
		t.Errorf("htmx answer: %d\n%s", rec.Code, body)
	}
	if page := e.get("/topics/1").Body.String(); !strings.Contains(page, `class="result right"`) {
		t.Error("the answer is gone after a reload")
	}
	// Without JavaScript, and the same form twice: a row each, the last one counts.
	for range 2 {
		rec = e.post(answerURL, answerForm("1", b.SHA256, "0"), false)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/topics/1/lesson?v=1#viz-c1" {
			t.Fatalf("plain form: %d %s", rec.Code, rec.Header().Get("Location"))
		}
	}
	if page := e.get("/topics/1/lesson?v=1").Body.String(); !strings.Contains(page, `class="result wrong"`) {
		t.Error("the page does not show the last answer")
	}
	if n := e.count(`SELECT COUNT(*) FROM block_answers`); n != 3 {
		t.Errorf("%d rows, want 3", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM block_answers WHERE correct = (choice = 1) AND spec_sha256 = '` + b.SHA256 + `'`); n != 3 {
		t.Errorf("%d rows graded right, want 3", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM topics WHERE id = 1 AND status = 'content_ready'`); n != 1 {
		t.Error("an answer changed the topic's status")
	}

	// Bad forms store nothing.
	for name, c := range map[string]struct {
		url  string
		form url.Values
		want int
	}{
		"no option":       {answerURL, answerForm("1", b.SHA256, ""), http.StatusBadRequest},
		"option 3":        {answerURL, answerForm("1", b.SHA256, "3"), http.StatusBadRequest},
		"option -1":       {answerURL, answerForm("1", b.SHA256, "-1"), http.StatusBadRequest},
		"no version":      {answerURL, answerForm("", b.SHA256, "1"), http.StatusBadRequest},
		"unknown version": {answerURL, answerForm("9", b.SHA256, "1"), http.StatusNotFound},
		"other topic":     {"/topics/2/blocks/c1/answer", answerForm("1", b.SHA256, "1"), http.StatusNotFound},
		"unknown topic":   {"/topics/99/blocks/c1/answer", answerForm("1", b.SHA256, "1"), http.StatusNotFound},
		"topic x":         {"/topics/x/blocks/c1/answer", answerForm("1", b.SHA256, "1"), http.StatusNotFound},
		"other key":       {"/topics/1/blocks/c2/answer", answerForm("1", b.SHA256, "1"), http.StatusConflict},
	} {
		for _, htmx := range []bool{true, false} {
			if rec := e.post(c.url, c.form, htmx); rec.Code != c.want {
				t.Errorf("%s (htmx %v): %d, want %d", name, htmx, rec.Code, c.want)
			}
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM block_answers`); n != 3 {
		t.Errorf("%d rows after bad forms, want 3", n)
	}

	// The full backup has the answers.
	rec = e.post("/settings/archive", nil, false)
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	f, err := zr.Open("app.db")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "app.db")
	if err := os.WriteFile(restored, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", restored)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM block_answers JOIN lesson_blocks ON key = block_key AND spec = ?`, string(b.Spec)).Scan(&n); err != nil || n != 3 {
		t.Errorf("%d answers in the backup (%v), want 3", n, err)
	}

	// A new version of the lesson asks again; the old one keeps its answer.
	e.post("/topics/1/jobs/lesson", url.Values{"confirm_regenerate": {"1"}}, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	if page := e.get("/topics/1").Body.String(); !strings.Contains(page, `name="version" value="2"`) || strings.Contains(page, `class="result`) {
		t.Error("the question of the new version is answered already")
	}
	if page := e.get("/topics/1/lesson?v=1").Body.String(); !strings.Contains(page, `class="result wrong"`) {
		t.Error("the old version lost its answer")
	}
}

// T27.7: a lesson edited by hand. A form of the page as it is now works before any sync; an older one is refused.
func TestBlockAnswerStale(t *testing.T) {
	e := newEnv(t)
	b := question(t)
	e.checkLesson(b)
	e.post(answerURL, answerForm("1", b.SHA256, "1"), true)

	path := filepath.Join(e.base, "topics", "01-http", "lesson", "lesson.md")
	edited, err := viz.New(viz.KindCheck, bytes.Replace(b.Spec, []byte("خروجی این برنامه چیست؟"), []byte("چه چاپ می‌شود؟"), 1))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# x\n\n"+edited.Fence()), 0o644); err != nil {
		t.Fatal(err)
	}
	if page := e.get("/topics/1").Body.String(); !strings.Contains(page, "چه چاپ می‌شود؟") || strings.Contains(page, `class="result`) {
		t.Error("the answer to the old text shows beside the new one")
	}
	if rec := e.post(answerURL, answerForm("1", edited.SHA256, "0"), true); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), feedback0) {
		t.Errorf("new form: %d\n%s", rec.Code, rec.Body.String())
	}
	const msg = "درس عوض شده است"
	for _, htmx := range []bool{true, false} {
		rec := e.post(answerURL, answerForm("1", b.SHA256, "1"), htmx)
		body := rec.Body.String()
		if rec.Code != http.StatusConflict || !strings.Contains(body, msg) || strings.Contains(body, feedback1) || htmx == strings.Contains(body, "<html") {
			t.Errorf("old form (htmx %v): %d\n%s", htmx, rec.Code, body)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM block_answers`); n != 2 {
		t.Errorf("%d rows, want 2", n)
	}
	// The question comes back as it was, and so does its answer.
	if err := os.WriteFile(path, []byte("# again\n\n"+b.Fence()), 0o644); err != nil {
		t.Fatal(err)
	}
	if page := e.get("/topics/1").Body.String(); !strings.Contains(page, `class="result right"`) {
		t.Error("the answer did not come back with its question")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if rec := e.post(answerURL, answerForm("1", edited.SHA256+"0", "0"), true); rec.Code != http.StatusConflict {
		t.Errorf("no lesson file: %d", rec.Code)
	}
}
