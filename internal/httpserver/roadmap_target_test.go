package httpserver_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// T21.9: the roadmap card stores a target date and shows the pace; exercises show estimated minutes.
func TestRoadmapTargetAndMinutes(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()

	b := e.get("/topics").Body.String()
	if !strings.Contains(b, `action="/roadmaps/1/target"`) || strings.Contains(b, "مانده") {
		t.Fatalf("no target: want the form and no pace line")
	}
	day := func(n int) string { return time.Now().AddDate(0, 0, n).Format(time.DateOnly) }
	if rec := e.post("/roadmaps/1/target", url.Values{"target": {day(30)}}, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("set target: %d", rec.Code)
	}
	if b := e.get("/topics").Body.String(); !strings.Contains(b, "در هفته لازم") || !strings.Contains(b, `value="`+day(30)+`"`) {
		t.Errorf("target set: pace line or date missing")
	}
	e.post("/roadmaps/1/target", url.Values{"target": {day(-1)}}, false)
	if b := e.get("/topics").Body.String(); !strings.Contains(b, "عقب‌افتاده") {
		t.Errorf("past target: want overdue")
	}
	for _, c := range []struct {
		path, date string
		code       int
	}{{"/roadmaps/1/target", "2026-13-01", 400}, {"/roadmaps/1/target", "tomorrow", 400}, {"/roadmaps/99/target", day(1), 404}, {"/roadmaps/1/target", "", 303}} {
		if rec := e.post(c.path, url.Values{"target": {c.date}}, false); rec.Code != c.code {
			t.Errorf("%s %q: %d, want %d", c.path, c.date, rec.Code, c.code)
		}
	}
	if b := e.get("/topics").Body.String(); strings.Contains(b, "عقب‌افتاده") || strings.Contains(b, "مانده") {
		t.Errorf("cleared target still shown")
	}

	b = e.get("/topics/1/exercises").Body.String()
	if !strings.Contains(b, "حدود ۱۰ دقیقه") || !strings.Contains(b, "حدود ۵ دقیقه") || strings.Count(b, "حدود ") != 2 || !strings.Contains(b, "زمان تخمینی کل مجموعه: ۱۵ دقیقه") {
		t.Errorf("exercises tab: estimated minutes missing or wrong")
	}
}
