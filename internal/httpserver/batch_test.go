package httpserver_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"learninghub/internal/ai/fake"
	"learninghub/internal/httpserver"
	"learninghub/internal/jobs"
)

// T17.3: batch lesson/exercises jobs for a roadmap or chapter: preview, confirm, cancel.
func TestBatchJobs(t *testing.T) {
	e := newEnv(t, func(s *httpserver.Settings) { s.TokenBudget, s.BatchMax = 1000, 2 })
	for _, q := range []string{
		`INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'go', 'Go', '{}')`,
		`INSERT INTO groups (id, roadmap_id, parent_id, stable_key, title, level, ord) VALUES
			(1, 1, NULL, 'g1', 'وب', 1, 1), (2, 1, 1, 'g2', 'زیر', 2, 2), (3, 1, NULL, 'g3', 'دیگر', 1, 3)`,
		`INSERT INTO topics (id, roadmap_id, group_id, stable_key, title, title_norm, ord, slug, dir_name, state) VALUES
			(1, 1, 1, 'a', 'یک', 'یک', 5, 'a', '05-a', 'active'),
			(2, 1, 2, 'b', 'دو', 'دو', 2, 'b', '02-b', 'active'),
			(3, 1, 3, 'c', 'سه', 'سه', 1, 'c', '01-c', 'active'),
			(4, 1, 1, 'd', 'چهار', 'چهار', 3, 'd', '03-d', 'archived'),
			(5, 1, 1, 'e', 'پنج', 'پنج', 4, 'e', '04-e', 'active'),
			(6, 1, 3, 'f', 'شش', 'شش', 6, 'f', '06-f', 'active')`,
	} {
		if _, err := e.db.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	// Topic 3 gets a lesson while the budget is free.
	e.ad.Output = lessonOutput("درس")
	e.post("/topics/3/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	// Spend today's budget so batch jobs stay queued; this job is also the token average (1000).
	// Topic 5 is busy with a job of its own.
	for _, q := range []string{
		`INSERT INTO jobs (kind, scope_key, status, params, usage, finished_at) VALUES ('lesson', 'spent', 'succeeded', '{}',
			'{"input_tokens":900,"output_tokens":100}', strftime('%Y-%m-%dT%H:%M:%fZ','now'))`,
		`INSERT INTO jobs (topic_id, kind, scope_key, status) VALUES (5, 'lesson', 'topic:5', 'queued')`,
	} {
		if _, err := e.db.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	busyJob, _ := e.lastJob()
	jobCount := func() (n int) {
		if err := e.db.Writer().QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// No CSRF token: refused.
	req := httptest.NewRequest(http.MethodPost, "/roadmaps/1/jobs/batch", strings.NewReader("kind=lesson&confirm=1"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if rec := e.do(req); rec.Code != http.StatusForbidden {
		t.Errorf("no CSRF: got %d, want 403", rec.Code)
	}
	// No privacy ack: sent to settings.
	if _, err := e.db.Writer().Exec(`DELETE FROM meta WHERE key = 'privacy_ack'`); err != nil {
		t.Fatal(err)
	}
	if rec := e.post("/roadmaps/1/jobs/batch", url.Values{"kind": {"lesson"}, "confirm": {"1"}}, false); rec.Code != http.StatusSeeOther {
		t.Errorf("no ack: got %d, want 303", rec.Code)
	}
	if _, err := e.db.Writer().Exec(`INSERT INTO meta (key, value) VALUES ('privacy_ack', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	before := jobCount()
	if before != 3 {
		t.Fatalf("jobs before batch = %d, want 3", before)
	}
	for name, form := range map[string]url.Values{
		"unknown kind":          {"kind": {"evaluate"}},
		"bad group":             {"kind": {"lesson"}, "group": {"x"}},
		"group of no roadmap 1": {"kind": {"lesson"}, "group": {"99"}},
	} {
		if rec := e.post("/roadmaps/1/jobs/batch", form, false); rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
			t.Errorf("%s: got %d, want 400/404", name, rec.Code)
		}
	}
	if rec := e.post("/roadmaps/9/jobs/batch", url.Values{"kind": {"lesson"}}, false); rec.Code != http.StatusNotFound {
		t.Errorf("unknown roadmap: got %d, want 404", rec.Code)
	}

	// Preview: lessons for 2, 1, 6 (roadmap order); 4 archived and 5 busy are skipped; batch_max 2.
	rec := e.post("/roadmaps/1/jobs/batch", url.Values{"kind": {"lesson"}}, false)
	page := rec.Body.String()
	for _, want := range []string{"موضوعات واجد شرایط: <strong>۳</strong> (فقط ۲ تای اول در این دسته)",
		"ردشده (بایگانی یا کار در جریان): <strong>۲</strong>", "تخمین توکن: <strong>۲۰۰۰</strong>",
		"باقی‌مانده بودجه امروز: <strong>۰</strong>", `name="confirm" value="1"`} {
		if !strings.Contains(page, want) {
			t.Errorf("preview missing %q\n%s", want, page)
		}
	}
	if jobCount() != before {
		t.Fatal("preview must not queue anything")
	}
	// Chapter filter: «دیگر» has topic 3 (has a lesson ⇒ exercises) and topic 6 (lesson).
	page = e.post("/roadmaps/1/jobs/batch", url.Values{"kind": {"exercises"}, "group": {"3"}}, false).Body.String()
	if !strings.Contains(page, "فصل <bdi>دیگر</bdi>") || !strings.Contains(page, "موضوعات واجد شرایط: <strong>۱</strong>") || !strings.Contains(page, "تخمین توکن: <strong>نامعلوم</strong>") {
		t.Errorf("chapter exercises preview\n%s", page)
	}

	// Confirm: topics 2 then 1 are queued, 6 is left for the next batch.
	page = e.post("/roadmaps/1/jobs/batch", url.Values{"kind": {"lesson"}, "confirm": {"1"}}, false).Body.String()
	if !strings.Contains(page, "۲ کار در صف، ۲ رد شد. ۱ موضوع دیگر به سقف این دسته نرسید") {
		t.Errorf("confirm result\n%s", page)
	}
	rows, err := e.db.Writer().Query(`SELECT id, topic_id, status, COALESCE(json_extract(params, '$.batch'), 0) FROM jobs WHERE id > ? ORDER BY id`, busyJob)
	if err != nil {
		t.Fatal(err)
	}
	var ids, topicIDs, batchOf []int64
	for rows.Next() {
		var id, tid, b int64
		var status string
		if err := rows.Scan(&id, &tid, &status, &b); err != nil {
			t.Fatal(err)
		}
		if status != "queued" {
			t.Errorf("job %d is %s, want queued (budget spent)", id, status)
		}
		ids, topicIDs, batchOf = append(ids, id), append(topicIDs, tid), append(batchOf, b)
	}
	rows.Close()
	if len(ids) != 2 || topicIDs[0] != 2 || topicIDs[1] != 1 || batchOf[0] != ids[0] || batchOf[1] != ids[0] {
		t.Fatalf("batch jobs: ids %v topics %v batch %v; want topics [2 1], both marked with the first id (CR-67)", ids, topicIDs, batchOf)
	}
	if !strings.Contains(page, "/roadmaps/1/jobs/batch/"+itoa(ids[0])+"/cancel") {
		t.Errorf("result must offer the batch cancel\n%s", page)
	}

	// Cancel: only the batch's queued jobs; a running one and topic 5's own job are left alone.
	if _, err := e.db.Writer().Exec(`UPDATE jobs SET status = 'running' WHERE id = ?`, ids[1]); err != nil {
		t.Fatal(err)
	}
	page = e.post("/roadmaps/1/jobs/batch/"+itoa(ids[0])+"/cancel", nil, false).Body.String()
	if !strings.Contains(page, "۱ کار در صف لغو شد") {
		t.Errorf("cancel result\n%s", page)
	}
	for id, want := range map[int64]string{ids[0]: "canceled", ids[1]: "running", busyJob: "queued"} {
		var status string
		if err := e.db.Writer().QueryRow(`SELECT status FROM jobs WHERE id = ?`, id).Scan(&status); err != nil || status != want {
			t.Errorf("job %d: %s, %v; want %s", id, status, err, want)
		}
	}
	if _, err := e.db.Writer().Exec(`UPDATE jobs SET status = 'canceled' WHERE id = ?`, ids[1]); err != nil {
		t.Fatal(err) // no runner owns it
	}

	// The roadmap card offers the batch form with its chapters.
	page = e.get("/topics").Body.String()
	for _, want := range []string{`action="/roadmaps/1/jobs/batch"`, `<option value="1">وب</option>`, `<option value="3">دیگر</option>`, `name="kind" value="exercises"`} {
		if !strings.Contains(page, want) {
			t.Errorf("/topics missing %q", want)
		}
	}
}

// CR-67: the auto-retry of a batch's first job is still found by cancel batch.
func TestBatchCancelsFirstJobRetry(t *testing.T) {
	envRunner = func(r *jobs.Runner) { r.AutoRetry, r.RetryDelay = 1, time.Hour }
	t.Cleanup(func() { envRunner = nil })
	e := newEnv(t, func(s *httpserver.Settings) { s.BatchMax = 1 })
	e.seedTopics()
	e.ad.Scenario = fake.RateLimited
	e.post("/roadmaps/1/jobs/batch", url.Values{"kind": {"lesson"}, "confirm": {"1"}}, false)
	first, _ := e.lastJob()
	var retry int64
	for deadline := time.Now().Add(5 * time.Second); retry == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no auto-retry queued within 5s")
		}
		_ = e.db.Writer().QueryRow(`SELECT id FROM jobs WHERE retry_of = ? AND status = 'queued'`, first).Scan(&retry)
	}
	if page := e.post("/roadmaps/1/jobs/batch/"+itoa(first)+"/cancel", nil, false).Body.String(); !strings.Contains(page, "۱ کار در صف لغو شد") {
		t.Errorf("cancel result\n%s", page)
	}
	var status string
	if err := e.db.Writer().QueryRow(`SELECT status FROM jobs WHERE id = ?`, retry).Scan(&status); err != nil || status != "canceled" {
		t.Fatalf("retry %d: %s, %v; want canceled", retry, status, err)
	}
}
