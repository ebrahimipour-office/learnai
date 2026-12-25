package httpserver_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"learninghub/internal/httpserver"
)

// T18.3: /review walks the due cards, then the due drills, of every active topic, one at a time.
func TestReviewSession(t *testing.T) {
	e := newEnv(t, func(s *httpserver.Settings) { s.RunTests = true })
	e.exerciseSet()   // topic 1 with a lesson
	e.evaluate("q01") // score 50: topic 1 is weak
	if _, err := e.db.Writer().Exec(`INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, due_at, job_id)
		SELECT 99, 1, id, 'f', 'b', '2999-01-01T00:00:00.000Z', 1 FROM lesson_versions WHERE topic_id = 1`); err != nil { // a card not due: «done», not «no cards»
		t.Fatal(err)
	}
	page := func(path string) string {
		t.Helper()
		rec := e.do(httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		return rec.Body.String()
	}

	if b := page("/review"); !strings.Contains(b, "مرور امروز تمام شد") || !strings.Contains(b, `<a href="/topics/1/reports">`) || !strings.Contains(b, `<a href="/review" aria-current="page">`) {
		t.Fatalf("empty queue: want «done», the weak topics and the nav link\n%s", b)
	}
	if b := page("/topics"); strings.Contains(b, "شروع مرور") {
		t.Error("/topics: no «شروع مرور» with nothing due")
	}

	if _, err := e.db.Writer().Exec(`
		INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, due_at, job_id)
			SELECT 1, 1, id, 'جلوی **یک**', 'پشت', '2000-01-02T00:00:00.000Z', 1 FROM lesson_versions WHERE topic_id = 1 AND is_current = 1;
		INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, due_at, job_id)
			SELECT 2, 1, lesson_version_id, 'جلوی دو', 'پشت', '2000-01-01T00:00:00.000Z', 1 FROM flashcards WHERE id = 1;
		INSERT INTO drills (id, topic_id, lesson_version_id, concept, program, kind, expected, explanation_md, due_at, job_id)
			SELECT 1, 1, lesson_version_id, 'defer', 'package main', 'output', 'x', 'چرا', '2000-01-01T00:00:00.000Z', 1 FROM flashcards WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if b := page("/topics"); !strings.Contains(b, `<a href="/review" class="button primary">شروع مرور (۳)</a>`) {
		t.Error("/topics: want «شروع مرور (۳)»")
	}

	// T22.12: 2 cards fit 3 per drill, so the drill comes first; its answer reveals on /review with «بعدی».
	b := page("/review")
	if !strings.Contains(b, `action="/topics/1/drills/1"`) || !strings.Contains(b, "۲ کارت و ۱ تمرین باقی مانده") {
		t.Fatalf("first item: want the drill with counts\n%s", b)
	}
	rec := e.post("/topics/1/drills/1", url.Values{"choice": {"output"}, "prediction": {"x"}, "confidence": {"2"}, "return": {"review"}}, false)
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/review?topic=1&answer=") || !strings.HasSuffix(loc, "#drill-result") {
		t.Fatalf("answer from /review: %d %s", rec.Code, loc)
	}
	if b = page(strings.TrimSuffix(loc, "#drill-result")); !strings.Contains(b, "</svg> درست پیش‌بینی کردی") || !strings.Contains(b, `<a href="/review" class="button primary">بعدی</a>`) {
		t.Fatalf("reveal on /review\n%s", b)
	}
	// Then the oldest card first, with return=review in its form.
	b = page("/review")
	if !strings.Contains(b, "جلوی دو") || strings.Contains(b, "جلوی <strong>یک") || !strings.Contains(b, "۲ کارت و ۰ تمرین باقی مانده") ||
		!strings.Contains(b, `action="/topics/1/cards/2"`) || !strings.Contains(b, `name="return" value="review"`) {
		t.Fatalf("card item: want card 2 with counts\n%s", b)
	}
	grade := func(card string, ret string) *httptest.ResponseRecorder {
		return e.post("/topics/1/cards/"+card, url.Values{"grade": {"3"}, "box": {"1"}, "return": {ret}}, false)
	}
	if rec := grade("2", "review"); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/review" {
		t.Fatalf("grade from /review: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if b = page("/review"); !strings.Contains(b, "جلوی <strong>یک</strong>") || !strings.Contains(b, "۱ کارت و ۰ تمرین") {
		t.Fatalf("second item: want card 1\n%s", b)
	}
	// Any other return value keeps today's destination (no open redirect).
	if rec := grade("1", "https://evil.example/"); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/topics/1#cards" {
		t.Fatalf("foreign return: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	loc = strings.TrimSuffix(loc, "#drill-result")
	// Another topic's answer is 404, as on the topic page's actions.
	if c := e.do(httptest.NewRequest(http.MethodGet, strings.Replace(loc, "topic=1", "topic=2", 1), nil)).Code; c != http.StatusNotFound {
		t.Errorf("answer of another topic: %d, want 404", c)
	}
	if b = page("/review"); !strings.Contains(b, "مرور امروز تمام شد") {
		t.Fatalf("all done\n%s", b)
	}
}

// With run_tests off, /review never offers drills.
func TestReviewSessionDrillsOff(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	if _, err := e.db.Writer().Exec(`INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, due_at, job_id)
		SELECT 99, 1, id, 'f', 'b', '2999-01-01T00:00:00.000Z', 1 FROM lesson_versions WHERE topic_id = 1`); err != nil { // a card not due: «done», not «no cards»
		t.Fatal(err)
	}
	if _, err := e.db.Writer().Exec(`INSERT INTO drills (topic_id, lesson_version_id, concept, program, kind, expected, explanation_md, due_at, job_id)
		SELECT 1, id, 'c', 'p', 'output', 'x', 'e', '2000-01-01T00:00:00.000Z', 1 FROM lesson_versions WHERE topic_id = 1`); err != nil {
		t.Fatal(err)
	}
	b := e.do(httptest.NewRequest(http.MethodGet, "/review", nil)).Body.String()
	if !strings.Contains(b, "مرور امروز تمام شد") || strings.Contains(b, "/drills/") {
		t.Fatalf("run_tests off: want no drill\n%s", b)
	}
}

// T21.7: the activity calendar has 12 weeks of cells; counts per local day pick the shade, and empty days stay empty.
func TestReviewActivityCalendar(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	if _, err := e.db.Writer().Exec(`INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, due_at, job_id)
		SELECT 1, 1, id, 'f', 'b', '2999-01-01T00:00:00.000Z', 1 FROM lesson_versions WHERE topic_id = 1 AND is_current = 1`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, at := range []time.Time{now, now, now, now.Add(-36 * time.Hour), now.AddDate(0, 0, -200)} { // the last one is out of range
		if _, err := e.db.Writer().Exec(`INSERT INTO card_reviews (card_id, knew, box_before, box_after, reviewed_at) VALUES (1, 1, 1, 2, ?)`,
			at.Format("2006-01-02T15:04:05.000Z")); err != nil {
			t.Fatal(err)
		}
	}
	b := e.do(httptest.NewRequest(http.MethodGet, "/review", nil)).Body.String()
	if n := strings.Count(b, `<ol class="act-grid">`) + strings.Count(b, `<li class="act-`); n != 1+84 {
		t.Errorf("calendar cells = %d, want 84 in one grid", n-1)
	}
	if !strings.Contains(b, `<li class="act-2" title="`) || !strings.Contains(b, `<li class="act-1" title="`) {
		t.Errorf("want one day with 3 reviews (act-2) and one with 1 (act-1)\n%s", b)
	}
	if strings.Count(b, `class="act-3`)+strings.Count(b, `class="act-4`) != 0 {
		t.Error("no day should reach act-3 or act-4")
	}
}

// T22.12: a session stops after session_size items; «continue» starts a new one, and a refresh changes nothing.
func TestReviewSessionStops(t *testing.T) {
	e := newEnv(t, func(s *httpserver.Settings) { s.Review.SessionSize = 1 })
	e.exerciseSet()
	if _, err := e.db.Writer().Exec(`
		INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, due_at, job_id)
			SELECT 1, 1, id, 'یک', 'پشت', '2000-01-02T00:00:00.000Z', 1 FROM lesson_versions WHERE topic_id = 1 AND is_current = 1;
		INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, due_at, job_id)
			SELECT 2, 1, lesson_version_id, 'دو', 'پشت', '2000-01-03T00:00:00.000Z', 1 FROM flashcards WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		return e.do(httptest.NewRequest(http.MethodGet, path, nil))
	}
	if b := get("/review").Body.String(); !strings.Contains(b, `action="/topics/1/cards/1"`) {
		t.Fatalf("first card\n%s", b)
	}
	e.post("/topics/1/cards/1", url.Values{"grade": {"3"}, "box": {"1"}, "return": {"review"}}, false)
	b := get("/review").Body.String()
	if !strings.Contains(b, "۱ مورد در این جلسه انجام شد") || !strings.Contains(b, `href="/review?continue=1"`) || strings.Contains(b, "/cards/2") {
		t.Fatalf("session end\n%s", b)
	}
	rec := get("/review?continue=1")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/review" || !strings.Contains(rec.Header().Get("Set-Cookie"), "review_from=") {
		t.Fatalf("continue: %d %v", rec.Code, rec.Header())
	}
	req := httptest.NewRequest(http.MethodGet, "/review", nil)
	req.AddCookie(&http.Cookie{Name: "review_from", Value: "9999999999"})
	if b := e.do(req).Body.String(); !strings.Contains(b, `action="/topics/1/cards/2"`) {
		t.Fatalf("new session\n%s", b)
	}
}
