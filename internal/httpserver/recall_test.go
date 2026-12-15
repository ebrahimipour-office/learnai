package httpserver_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func recallOutput(term string, covered bool, evidence string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"keywords":       []map[string]any{{"term": term, "covered": covered, "evidence": evidence}, {"term": "Ghost", "covered": true, "evidence": evidence}},
		"misconceptions": []string{"یک برداشت نادرست"}})
	return b
}

// T21.6: recall text → recall job → recall-NNN.md + recall_attempts; coverage counts only lesson keywords
// whose quote is in the text.
func TestRecall(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	send := func(text string) int { return e.post("/topics/1/jobs/recall", url.Values{"text": {text}}, true).Code }
	const text = "Request یعنی   درخواست کلاینت به سرور"

	if c := send(text); c != http.StatusConflict {
		t.Errorf("no lesson: want 409, got %d", c)
	}
	e.ad.Output = lessonOutput("درس")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	if c := send("  \n "); c != http.StatusUnprocessableEntity {
		t.Errorf("empty text: want 422, got %d", c)
	}

	// CR-77: 422 over 64 KiB raw; 413 over the body cap still carries #job-area, so a resubmit has its target.
	for n, want := range map[int]int{33_000: http.StatusUnprocessableEntity, 200_000: http.StatusRequestEntityTooLarge} {
		rec := e.post("/topics/1/jobs/recall", url.Values{"text": {strings.Repeat("م", n)}}, true)
		if body := rec.Body.String(); rec.Code != want || !strings.Contains(body, `id="job-area"`) || !strings.Contains(body, "حداکثر ۶۴ کیلوبایت") {
			t.Errorf("%d letters: %d, want %d in #job-area with the limit\n%s", n, rec.Code, want, body)
		}
	}

	run := func(out json.RawMessage) {
		t.Helper()
		e.ad.Output = out
		if c := send(text); c != http.StatusAccepted {
			t.Fatalf("want 202, got %d", c)
		}
		id, _ := e.lastJob()
		e.pollUntilDone(id)
		if id, st := e.lastJob(); st != "succeeded" {
			var msg string
			_ = e.db.Writer().QueryRow(`SELECT COALESCE(error_message, '') FROM jobs WHERE id = ?`, id).Scan(&msg)
			t.Fatalf("recall job %s: %s", st, msg)
		}
	}
	run(recallOutput("Request", true, "یعنی درخواست کلاینت")) // spacing differs from the text: still found
	run(recallOutput("Request", true, "جمله‌ای که نیست"))     // fabricated quote: not covered

	e.ad.Output = recallOutput("Request", false, "")
	if c := send(strings.Repeat("م", 30_000)); c != http.StatusAccepted { // CR-77
		t.Errorf("30,000 letters: want 202, got %d", c)
	}
	id, _ = e.lastJob()
	e.pollUntilDone(id)

	rows, err := e.db.Writer().Query(`SELECT f.rel_path, a.covered, a.total FROM recall_attempts a JOIN files f ON f.id = a.file_id ORDER BY a.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := []struct {
		rel            string
		covered, total int
	}{{"recall-001.md", 1, 1}, {"recall-002.md", 0, 1}, {"recall-003.md", 0, 1}} // "Ghost" is not a lesson keyword: total stays 1
	for i := 0; rows.Next(); i++ {
		var rel string
		var c, n int
		if err := rows.Scan(&rel, &c, &n); err != nil {
			t.Fatal(err)
		}
		if i >= len(want) || !strings.HasSuffix(rel, want[i].rel) || c != want[i].covered || n != want[i].total {
			t.Errorf("row %d = %s %d/%d, want %+v", i, rel, c, n, want)
		}
	}
	if page := e.get("/topics/1").Body.String(); !strings.Contains(page, `action="/topics/1/jobs/recall"`) || !strings.Contains(page, "recall-002.md") {
		t.Error("lesson page: want the recall form and the recall list")
	}
}
