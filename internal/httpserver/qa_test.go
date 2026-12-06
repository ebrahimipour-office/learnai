package httpserver_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"learninghub/internal/ai/fake"
)

func (e *env) qaJobs() (n int) {
	e.t.Helper()
	if err := e.db.Writer().QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind = 'qa'`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) qaRows() (n int) {
	e.t.Helper()
	if err := e.db.Writer().QueryRow(`SELECT COUNT(*) FROM lesson_qa`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// T10.21: ask about the lesson → qa job → answer stored in lesson_qa and rendered safely under the lesson.
func TestLessonQuestion(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	ask := func(q string) int { return e.post("/topics/1/jobs/qa", url.Values{"question": {q}}, true).Code }

	if c := ask("چرا؟"); c != http.StatusConflict {
		t.Errorf("no lesson: want 409, got %d", c)
	}
	e.ad.Output = lessonOutput("درس")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	if page := e.get("/topics/1").Body.String(); !strings.Contains(page, `action="/topics/1/jobs/qa"`) || !strings.Contains(page, `maxlength="2000"`) {
		t.Error("lesson page: want the question form")
	}

	for name, q := range map[string]string{"empty": "  \n ", "too long": strings.Repeat("س", 2001)} {
		// T13.8(b): 422 so htmx swaps the Persian message in instead of a generic «کد 400».
		if rec := e.post("/topics/1/jobs/qa", url.Values{"question": {q}}, true); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "پرسش باید بین") {
			t.Errorf("%s question: want 422 with the message, got %d", name, rec.Code)
		}
	}
	if c := ask("x"); c != http.StatusAccepted {
		t.Fatalf("valid question: want 202, got %d", c)
	}
	noCSRF := strings.NewReader(url.Values{"question": {"x"}}.Encode())
	r, _ := http.NewRequest(http.MethodPost, "/topics/1/jobs/qa", noCSRF)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Host = "127.0.0.1:8787"
	if rec := e.do(r); rec.Code != http.StatusForbidden {
		t.Errorf("no CSRF: want 403, got %d", rec.Code)
	}
	id, _ = e.lastJob() // the "x" job above
	e.pollUntilDone(id)
	if n := e.qaJobs(); n != 1 {
		t.Fatalf("only the valid request may enqueue; qa jobs = %d", n)
	}

	// Invalid output fails the job and stores nothing.
	e.ad.Scenario = fake.InvalidJSON
	if c := ask("بدون پاسخ"); c != http.StatusAccepted {
		t.Fatalf("want 202, got %d", c)
	}
	id, _ = e.lastJob()
	e.pollUntilDone(id)
	if _, st := e.lastJob(); st != "failed" {
		t.Errorf("invalid output: job %s, want failed", st)
	}
	before := e.qaRows()

	// A hostile answer and question are shown escaped/sanitized.
	e.ad.Scenario = fake.OK
	ans, _ := json.Marshal(map[string]string{"answer_markdown": "پاسخ **مهم** <script>alert(1)</script> [x](javascript:alert(2)) <img src=x onerror=alert(3)>"})
	e.ad.Output = ans
	if c := ask(`<b onclick="evil()">سؤال</b>`); c != http.StatusAccepted {
		t.Fatalf("want 202, got %d", c)
	}
	id, _ = e.lastJob()
	e.pollUntilDone(id)
	if _, st := e.lastJob(); st != "succeeded" {
		t.Fatalf("qa job %s", st)
	}
	if n := e.qaRows(); n != before+1 {
		t.Errorf("lesson_qa rows = %d, want %d", n, before+1)
	}
	in := e.ad.Inputs()
	last := in[len(in)-1]
	if last["question.md"] != `<b onclick="evil()">سؤال</b>` || !strings.Contains(last["lesson.md"], "ادامه متن درس") {
		t.Errorf("AI inputs: want question.md and lesson.md, got %v", last)
	}
	page := e.get("/topics/1").Body.String()
	if !strings.Contains(page, "<strong>مهم</strong>") || !strings.Contains(page, "<summary><bdi>&lt;b onclick=") {
		t.Error("want the rendered answer and the escaped question")
	}
	for _, bad := range []string{"<script>alert", "javascript:alert", "onerror=", `<b onclick`} {
		if strings.Contains(page, bad) {
			t.Errorf("page contains %q", bad)
		}
	}
	if card := e.get("/jobs/" + itoa(id) + "/card").Body.String(); !strings.Contains(card, `href="/topics/1#qa"`) {
		t.Error("finished qa card: want a link to the answer")
	}
}

// T13.12(b): a lesson page renders only the newest 30 questions; ?qa=all shows the rest.
func TestLessonQuestionsCapped(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	e.ad.Output = lessonOutput("درس")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	_, err := e.db.Writer().Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 100)
		INSERT INTO jobs(id, kind, scope_key, topic_id, status) SELECT 1000+i, 'qa', 'topic:1', 1, 'succeeded' FROM n`)
	if err == nil {
		_, err = e.db.Writer().Exec(`INSERT INTO lesson_qa(topic_id, lesson_version_id, question, answer_md, job_id)
			SELECT 1, (SELECT id FROM lesson_versions WHERE topic_id = 1), 'پرسش-' || (id-1000) || '؟', 'پاسخ', id FROM jobs WHERE kind = 'qa'`)
	}
	if err != nil {
		t.Fatal(err)
	}
	page := e.get("/topics/1").Body.String()
	if n := strings.Count(page, `class="qa-item"`); n != 30 {
		t.Errorf("want 30 questions, got %d", n)
	}
	if !strings.Contains(page, "پرسش-100؟") || strings.Contains(page, "پرسش-70؟") || !strings.Contains(page, "qa=all#qa") {
		t.Error("want the newest 30 and a «نمایش همه» link")
	}
	all := e.get("/topics/1/lesson?v=1&qa=all").Body.String()
	if n := strings.Count(all, `class="qa-item"`); n != 100 || strings.Contains(all, "qa=all#qa") {
		t.Errorf("?qa=all: want 100 questions and no link, got %d", n)
	}
}

// reportItem gives the latest attempt's q01 item a report file on disk and returns the item id.
func (e *env) reportItem(body string) int64 {
	e.t.Helper()
	w := e.db.Writer()
	var item int64
	if err := w.QueryRow(`SELECT i.id FROM attempt_items i JOIN exercises x ON x.id = i.exercise_id WHERE x.ex_id = 'q01' ORDER BY i.id DESC LIMIT 1`).Scan(&item); err != nil {
		e.t.Fatal(err)
	}
	rel := "topics/01-http/attempts/q01-report.md"
	abs := filepath.Join(e.base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
		e.t.Fatal(err)
	}
	res, err := w.Exec(`INSERT INTO files (topic_id, kind, rel_path, sha256, size_bytes) VALUES (1, 'report', ?, 'h', 1)`, rel)
	if err != nil {
		e.t.Fatal(err)
	}
	f, _ := res.LastInsertId()
	if _, err := w.Exec(`UPDATE attempt_items SET report_file = ? WHERE id = ?`, f, item); err != nil {
		e.t.Fatal(err)
	}
	return item
}

// T18.4: a question about one exercise report sends report.md (never the rubric) and shows only under that report.
func TestReportQuestion(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	e.evaluate("q01", "q02") // q02 has no report file
	item := e.reportItem("# گزارش\nREPORT-BODY خطای منطقی")
	var noReport int64
	if err := e.db.Writer().QueryRow(`SELECT i.id FROM attempt_items i JOIN exercises x ON x.id = i.exercise_id WHERE x.ex_id = 'q02'`).Scan(&noReport); err != nil {
		t.Fatal(err)
	}
	ask := func(topic string, item int64, q string) int {
		return e.post("/topics/"+topic+"/jobs/qa", url.Values{"question": {q}, "attempt_item_id": {itoa(item)}, "tab": {"reports"}}, true).Code
	}
	page := e.get("/topics/1/reports?attempt=1&ex=q01").Body.String()
	if !strings.Contains(page, `name="attempt_item_id" value="`+itoa(item)+`"`) || !strings.Contains(page, `id="report-qa"`) {
		t.Fatal("report page: want the question form for this item")
	}
	if strings.Contains(e.get("/topics/1/reports?attempt=1").Body.String(), `id="report-qa"`) {
		t.Error("no report selected: no question form")
	}

	for name, c := range map[string]int{
		"other topic": ask("2", item, "چرا؟"),
		"no report":   ask("1", noReport, "چرا؟"),
		"missing":     ask("1", 999, "چرا؟"),
		"not a num":   e.post("/topics/1/jobs/qa", url.Values{"question": {"x"}, "attempt_item_id": {"x"}}, true).Code,
	} {
		if c != http.StatusNotFound {
			t.Errorf("%s: want 404, got %d", name, c)
		}
	}
	if c := ask("1", item, " "); c != http.StatusUnprocessableEntity {
		t.Errorf("empty question: want 422, got %d", c)
	}
	if c := ask("1", item, strings.Repeat("س", 2001)); c != http.StatusUnprocessableEntity {
		t.Errorf("long question: want 422, got %d", c)
	}
	noCSRF := strings.NewReader(url.Values{"question": {"x"}, "attempt_item_id": {itoa(item)}}.Encode())
	r, _ := http.NewRequest(http.MethodPost, "/topics/1/jobs/qa", noCSRF)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Host = "127.0.0.1:8787"
	if rec := e.do(r); rec.Code != http.StatusForbidden {
		t.Errorf("no CSRF: want 403, got %d", rec.Code)
	}
	e.unack()
	if c := ask("1", item, "چرا؟"); c == http.StatusAccepted {
		t.Error("without the privacy ack the question must not be queued")
	}
	if _, err := e.db.Writer().Exec(`INSERT INTO meta (key, value) VALUES ('privacy_ack', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if n := e.qaJobs(); n != 0 {
		t.Fatalf("rejected requests queued %d qa jobs", n)
	}

	ans, _ := json.Marshal(map[string]string{"answer_markdown": "پاسخ **گزارش** <script>alert(1)</script>"})
	e.ad.Output = ans
	if c := ask("1", item, "خطای منطقی یعنی چه؟"); c != http.StatusAccepted {
		t.Fatalf("valid report question: want 202, got %d", c)
	}
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	if _, st := e.lastJob(); st != "succeeded" {
		t.Fatalf("qa job %s", st)
	}
	in := e.ad.Inputs()
	last := in[len(in)-1]
	if last["report.md"] != "# گزارش\nREPORT-BODY خطای منطقی" || last["question.md"] != "خطای منطقی یعنی چه؟" || last["lesson.md"] == "" {
		t.Errorf("AI inputs: want report.md, question.md and lesson.md, got keys %v", keys(last))
	}
	var task map[string]string
	if err := json.Unmarshal([]byte(last["task.json"]), &task); err != nil || task["about"] != "report" || task["exercise"] == "" {
		t.Errorf("task.json: %v %v", task, err)
	}
	for k, v := range last {
		if strings.Contains(k, "rubric") || strings.Contains(v, "SECRET-REF") {
			t.Errorf("input %s leaks the rubric", k)
		}
	}
	var stored int64
	if err := e.db.Writer().QueryRow(`SELECT attempt_item_id FROM lesson_qa WHERE job_id = ?`, id).Scan(&stored); err != nil || stored != item {
		t.Errorf("stored attempt_item_id = %d (%v), want %d", stored, err, item)
	}

	page = e.get("/topics/1/reports?attempt=1&ex=q01").Body.String()
	if !strings.Contains(page, "<strong>گزارش</strong>") || strings.Contains(page, "<script>alert") {
		t.Error("report page: want the sanitized answer")
	}
	if strings.Contains(e.get("/topics/1").Body.String(), "خطای منطقی یعنی چه؟") {
		t.Error("a report question must not show under the lesson")
	}
	card := e.get("/jobs/" + itoa(id) + "/card").Body.String()
	link := "/topics/1/reports?item=" + itoa(item)
	if !strings.Contains(card, `href="`+link+`"`) {
		t.Fatalf("finished card: want a link to the report, got %s", card)
	}
	if rec := e.get(link); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/topics/1/reports?v=1&attempt=1&ex=q01#report-qa" {
		t.Errorf("item link: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := e.get("/topics/2/reports?item=" + itoa(item)); rec.Code != http.StatusNotFound {
		t.Errorf("item of another topic: want 404, got %d", rec.Code)
	}
}

func keys(m map[string]string) (out []string) {
	for k := range m {
		out = append(out, k)
	}
	return out
}
