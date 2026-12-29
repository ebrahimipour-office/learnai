package httpserver_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"learninghub/internal/ai/fake"
)

// holdWriter keeps a write transaction open until the returned func is called.
func (e *env) holdWriter() (release func()) {
	e.t.Helper()
	started, stop, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- e.db.WithTx(context.Background(), func(tx *sql.Tx) error {
			if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES ('t13_10', 'x')`); err != nil {
				return err
			}
			close(started)
			<-stop
			return nil
		})
	}()
	select {
	case <-started:
	case err := <-done:
		e.t.Fatalf("hold writer: %v", err)
	}
	return func() {
		close(stop)
		if err := <-done; err != nil {
			e.t.Errorf("hold writer: %v", err)
		}
	}
}

// startSlowRegenerate queues a second, slow lesson job on topic 1 and returns its id.
func (e *env) startSlowRegenerate() int64 {
	e.t.Helper()
	e.ad.Scenario, e.ad.Delay = fake.Slow, 3*time.Second
	if rec := e.post("/topics/1/jobs/lesson", url.Values{"confirm_regenerate": {"1"}}, true); rec.Code != http.StatusAccepted {
		e.t.Fatalf("regenerate: %d %s", rec.Code, rec.Body.String())
	}
	id, status := e.lastJob()
	if status != "queued" && status != "running" {
		e.t.Fatalf("job %d: %s, want active", id, status)
	}
	return id
}

// T13.10: the job card and draft polls read from the read pool, so an open write transaction does not delay them.
func TestPollsDoNotWaitForWriter(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	e.ad.Output = lessonOutput("## مقدمه\n\nمتن درس.")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id) // a lesson version exists, so the card poll must still see Panel.Lessons
	draftURL := e.upload("go.md", []byte("# Go\n## Phase 1\n- Types\n")).Header().Get("Location")

	id = e.startSlowRegenerate()

	release := e.holdWriter()
	defer release()
	for _, path := range []string{"/jobs/" + itoa(id) + "/card?poll=1", draftURL + "/ai?poll=1"} {
		got := make(chan *httptest.ResponseRecorder, 1)
		go func() { got <- e.get(path) }()
		var rec *httptest.ResponseRecorder
		select {
		case rec = <-got:
		case <-time.After(2 * time.Second): // a poll on the writer blocks until release
			t.Fatalf("GET %s blocked behind the open write transaction", path)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s with the writer busy: %d, want 200\n%s", path, rec.Code, rec.Body.String())
		}
	}
	if j, err := e.runner.Get(context.Background(), id); err != nil || !j.Active() {
		t.Fatalf("job %d: %+v %v", id, j, err)
	}
}

// T13.10: the trimmed panel of the job card poll renders exactly what the full panel does.
func TestJobCardPollHTMLUnchanged(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	e.ad.Output = lessonOutput("## مقدمه\n\nمتن درس.")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)

	id = e.startSlowRegenerate()
	for _, tab := range []string{"", "exercises", "answers", "reports"} {
		card := "/jobs/" + itoa(id) + "/card?tab=" + tab
		var poll, full string
		for range 20 { // the running job may change phase between the two GETs
			if poll, full = e.get(card+"&poll=1").Body.String(), e.get(card).Body.String(); poll == full {
				break
			}
		}
		if poll != full {
			t.Errorf("tab %q: poll card differs from the full-panel card\npoll:\n%s\nfull:\n%s", tab, poll, full)
		}
		if !strings.Contains(poll, "بازتولید درس") && tab == "" {
			t.Errorf("tab %q: poll card lost Panel.Lessons\n%s", tab, poll)
		}
	}
}

// T13.10: the draft poll still shows the analysis while it runs and reloads the page once it ends.
func TestDraftPollWithoutContent(t *testing.T) {
	e := newEnv(t)
	draftURL := e.upload("go.md", []byte("# Go\n## Phase 1\n- Types\n")).Header().Get("Location")
	rec := e.do(httptest.NewRequest(http.MethodGet, draftURL+"/ai?poll=1", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("HX-Refresh") != "true" {
		t.Fatalf("finished analysis poll: %d refresh=%q", rec.Code, rec.Header().Get("HX-Refresh"))
	}
	// Without poll the section is rendered from the full draft, H2 hint included.
	if body := e.get(draftURL + "/ai").Body.String(); !strings.Contains(body, "سرفصل‌های سطح ۲") {
		t.Errorf("non-poll section lost the H2 hint\n%s", body)
	}
}

// CR-76: a page holding unsent text (dirty=1) gets the finished card and a link, never a reload.
func TestPollKeepsUnsentText(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	e.ad.Output = lessonOutput("درس")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	draft := e.upload("go.md", []byte("# Go\n## Phase 1\n- Types\n")).Header().Get("Location")
	e.waitDraftJob(draft)

	const link = `<a href="">کار تمام شد`
	for _, path := range []string{"/jobs/" + itoa(id) + "/card?poll=1", draft + "/ai?poll=1"} {
		rec := e.get(path)
		if rec.Header().Get("HX-Refresh") != "true" || strings.Contains(rec.Body.String(), link) {
			t.Errorf("GET %s: a clean page must reload, refresh=%q", path, rec.Header().Get("HX-Refresh"))
		}
		rec = e.get(path + "&dirty=1")
		body := rec.Body.String()
		if rec.Header().Get("HX-Refresh") != "" || !strings.Contains(body, link) || strings.Contains(body, "every 2s") {
			t.Errorf("GET %s dirty: refresh=%q, want no reload, no polling and the link\n%s", path, rec.Header().Get("HX-Refresh"), body)
		}
	}

	id = e.startSlowRegenerate()
	rec := e.get("/jobs/" + itoa(id) + "/card?poll=1&dirty=1")
	if body := rec.Body.String(); strings.Contains(body, link) || !strings.Contains(body, "every 2s") {
		t.Errorf("a running job must keep polling\n%s", body)
	}
}

// F-25 (T22.16): a lesson-section job shows its status in that section and, once done, re-renders only that section.
func TestSectionJobFeedback(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	e.ad.Output = lessonOutput("درس")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)

	const slot, oobSection = `<div id="qa-status" hx-swap-oob="innerHTML">`, `<section id="qa" class="qa" aria-labelledby="qa-title" hx-swap-oob="true">`
	jobArea := func(body string) string { a, _, _ := strings.Cut(body, slot); return a }
	inSlot := func(body string) string {
		_, s, _ := strings.Cut(body, slot)
		s, _, _ = strings.Cut(s, "</div>\n<div id=\"recall-status\"")
		return s
	}

	// 422: the notice is in the section, not at the top.
	rec := e.post("/topics/1/jobs/qa", url.Values{"question": {" "}}, true)
	if body := rec.Body.String(); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(inSlot(body), "پرسش باید بین") || strings.Contains(jobArea(body), "پرسش باید بین") {
		t.Errorf("422: want the notice in #qa-status only\n%s", body)
	}

	// Running: the card is in the section and the page keeps polling through #job-area.
	e.ad.Scenario, e.ad.Delay = fake.Slow, 300*time.Millisecond
	ans, _ := json.Marshal(map[string]string{"answer_markdown": "پاسخ **تازه**"})
	e.ad.Output = ans
	rec = e.post("/topics/1/jobs/qa", url.Values{"question": {"چرا؟"}}, true)
	body := rec.Body.String()
	if rec.Code != http.StatusAccepted || !strings.Contains(inSlot(body), "job-card") || strings.Contains(jobArea(body), "job-card") || !strings.Contains(body, "every 2s") {
		t.Fatalf("queued: want the card in #qa-status and polling\n%s", body)
	}
	for _, other := range []string{"recall", "cards", "drills"} { // every slot is refreshed, empty
		if !strings.Contains(body, `<div id="`+other+`-status" hx-swap-oob="innerHTML"></div>`) {
			t.Errorf("queued: want an empty oob #%s-status", other)
		}
	}
	id, _ = e.lastJob()
	var done string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		rec = e.get("/jobs/" + itoa(id) + "/card?poll=1&dirty=notes") // text in another section does not hold it back
		if rec.Header().Get("HX-Refresh") != "" {
			t.Fatal("a section job must not reload the page")
		}
		if done = rec.Body.String(); !strings.Contains(done, "every 2s") {
			break
		}
	}
	if !strings.Contains(done, oobSection) || !strings.Contains(done, "<strong>تازه</strong>") || strings.Contains(done, `id="recall" class`) || strings.Contains(done, `id="notes"`) {
		t.Errorf("done: want only the qa section re-rendered with the answer\n%s", done)
	}
	// Unsent text in the same section: a link, no re-render.
	if body := e.get("/jobs/" + itoa(id) + "/card?poll=1&dirty=qa").Body.String(); strings.Contains(body, oobSection) || !strings.Contains(body, `<a href="">کار تمام شد`) {
		t.Errorf("dirty qa: want the link and no swap\n%s", body)
	}

	// Failure: message and retry in the section, no reload, no swap.
	e.ad.Scenario = fake.InvalidJSON
	e.post("/topics/1/jobs/qa", url.Values{"question": {"باز هم؟"}}, true)
	id, _ = e.lastJob()
	e.pollUntilDone(id)
	rec = e.get("/jobs/" + itoa(id) + "/card?poll=1")
	if body := rec.Body.String(); rec.Header().Get("HX-Refresh") != "" || strings.Contains(body, oobSection) ||
		!strings.Contains(inSlot(body), `action="/jobs/`+itoa(id)+`/retry"`) || !strings.Contains(inSlot(body), `class="error"`) {
		t.Errorf("failed: want error and retry in #qa-status\n%s", body)
	}
	page := e.get("/topics/1").Body.String()
	if s, r, rc := strings.Index(page, `id="qa-status"`), strings.Index(page, `action="/jobs/`+itoa(id)+`/retry"`), strings.Index(page, `id="recall-status"`); s < 0 || r < s || r > rc {
		t.Error("page load: want the failed card inside #qa-status")
	}

	// Without JavaScript the form returns to its section.
	e.ad.Scenario = fake.OK
	if rec := e.post("/topics/1/jobs/qa", url.Values{"question": {"بدون JS"}}, false); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/topics/1#qa" {
		t.Errorf("no JS: %d Location=%q, want 303 to /topics/1#qa", rec.Code, rec.Header().Get("Location"))
	}
}

// CR-150: /jobs, a job's page and /topics poll only while a job runs, with the filters and page in the URL.
func TestListPagesPollWhileActive(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	e.ad.Output = lessonOutput("درس")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	idle := func(paths ...string) {
		t.Helper()
		for _, p := range paths {
			if body := e.get(p).Body.String(); strings.Contains(body, `hx-trigger="every`) {
				t.Errorf("GET %s polls with no active job\n%s", p, body)
			}
		}
	}
	idle("/jobs", "/jobs/"+itoa(id), "/topics")

	id = e.startSlowRegenerate()
	for path, want := range map[string]string{
		"/jobs?kind=lesson&topic=1": `<div id="job-list" hx-get="/jobs?status=&amp;kind=lesson&amp;topic=1&amp;page=0" hx-trigger="every 5s" hx-select="#job-list"`,
		"/jobs/" + itoa(id):         `<div id="job-live" hx-get="/jobs/` + itoa(id) + `" hx-trigger="every 5s" hx-select="#job-live"`,
		"/topics?q=http&archived=1": `<div id="topic-poll" hx-get="/topics?q=http&amp;status=&amp;archived=1" hx-trigger="every 10s" hx-select="#topic-poll"`,
		"/topics?q=http":            `hx-select-oob="#steps-1,#score-1,#badges-1"`, // the busy topic only
		"/topics":                   `<span class="badges" id="badges-1">`,
	} {
		if body := e.get(path).Body.String(); !strings.Contains(body, want) {
			t.Errorf("GET %s: want %s\n%s", path, want, body)
		}
	}
	idle("/jobs?status=succeeded", "/topics?q="+url.QueryEscape("مسیریابی")) // the active job is not in the list

	// A later page keeps its number; a query is escaped, so it cannot add parameters.
	if _, err := e.db.Writer().Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 60)
		INSERT INTO jobs (kind, scope_key, params, status, enqueued_at) SELECT 'lesson', 'x:' || i, '{}', 'succeeded', '2026-01-01T00:00:00Z' FROM n`); err != nil {
		t.Fatal(err)
	}
	if body := e.get("/jobs?page=1").Body.String(); !strings.Contains(body, `topic=0&amp;page=1" hx-trigger="every 5s"`) {
		t.Errorf("page 1 with the active job: want its number in the poll URL\n%s", body)
	}
	if _, err := e.db.Writer().Exec(`UPDATE topics SET title = 'a&b=c', title_norm = 'a&b=c' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if body := e.get("/topics?q=a%26b%3Dc").Body.String(); !strings.Contains(body, `hx-get="/topics?q=a%26b%3Dc&amp;status="`) {
		t.Errorf("want the query escaped in the poll URL\n%s", body)
	}
}
