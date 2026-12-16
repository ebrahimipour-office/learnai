package httpserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// T17.5: step hints are revealed one at a time from the rubric, sanitized, and counted in the report without changing the score.
func TestExerciseHints(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	if page := e.get("/topics/1/exercises").Body.String(); strings.Contains(page, "راهنمای بعدی") {
		t.Fatal("a set without hints must not show the hint button")
	}

	var out map[string]any
	_ = json.Unmarshal(exOutput(), &out)
	out["exercises"].([]any)[0].(map[string]any)["hints"] = []string{"Think about **interfaces**.", "use `http.HandlerFunc` <script>alert(1)</script>"}
	e.ad.Output, _ = json.Marshal(out)
	e.post("/topics/1/jobs/exercises", url.Values{"tab": {"exercises"}, "count": {"3"}, "confirm_new_version": {"1"}}, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	if _, st := e.lastJob(); st != "succeeded" {
		t.Fatalf("exercises job %s", st)
	}

	page := e.get("/topics/1/exercises").Body.String()
	if !strings.Contains(page, "راهنمای بعدی (۱ از ۲)") || strings.Contains(page, "interfaces") {
		t.Fatal("before any reveal: button 1 of 2 and no hint text")
	}
	if strings.Count(page, "راهنمای بعدی") != 1 {
		t.Error("only exercises with hints get a button")
	}

	req := httptest.NewRequest(http.MethodPost, "/topics/1/exercises/q01/hints", strings.NewReader("level=1"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c := e.do(req).Code; c != http.StatusForbidden {
		t.Errorf("no CSRF: want 403, got %d", c)
	}
	for path, want := range map[string]int{"/topics/2/exercises/q01/hints": 404, "/topics/1/exercises/q99/hints": 404} {
		if c := e.post(path, url.Values{"level": {"1"}}, false).Code; c != want {
			t.Errorf("%s: want %d, got %d", path, want, c)
		}
	}
	if c := e.post("/topics/1/exercises/q01/hints", url.Values{"level": {"x"}}, false).Code; c != http.StatusBadRequest {
		t.Errorf("bad level: want 400, got %d", c)
	}
	if c := e.post("/topics/1/exercises/q01/hints", url.Values{"level": {"2"}}, false).Code; c != http.StatusSeeOther {
		t.Errorf("skipping ahead: want 303, got %d", c)
	}
	reveals := func() (n int) {
		_ = e.db.Writer().QueryRow(`SELECT COUNT(*) FROM hint_reveals`).Scan(&n)
		return n
	}
	if reveals() != 0 {
		t.Fatal("level 2 before level 1 must reveal nothing")
	}
	for range 2 { // double click
		rec := e.post("/topics/1/exercises/q01/hints", url.Values{"level": {"1"}}, false)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/topics/1/exercises#hint-q01" {
			t.Fatalf("reveal: %d %s", rec.Code, rec.Header().Get("Location"))
		}
	}
	if reveals() != 1 {
		t.Fatalf("double click: %d reveals, want 1", reveals())
	}
	page = e.get("/topics/1/exercises").Body.String()
	if !strings.Contains(page, "<strong>interfaces</strong>") || !strings.Contains(page, "راهنمای بعدی (۲ از ۲)") || strings.Contains(page, "HandlerFunc") {
		t.Fatal("after one reveal: hint 1 rendered, button 2 of 2, hint 2 hidden")
	}
	e.post("/topics/1/exercises/q01/hints", url.Values{"level": {"2"}}, false)
	e.post("/topics/1/exercises/q01/hints", url.Values{"level": {"3"}}, false)
	page = e.get("/topics/1/exercises").Body.String()
	if reveals() != 2 || strings.Contains(page, "راهنمای بعدی") || !strings.Contains(page, `<code dir="ltr">http.HandlerFunc</code>`) {
		t.Fatal("after the last hint: nothing more is recorded and the button is gone")
	}
	if strings.Contains(page, "<script>alert(1)</script>") {
		t.Fatal("hint text must be sanitized")
	}

	_, abs := e.answerID("q01")
	if err := os.WriteFile(abs, []byte("package main\n\nfunc main() { println(1) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.ad.Output = json.RawMessage(`{"exercise_id":"q01","criteria_scores":[{"criterion_id":"c1","awarded":70,"comment":"ok"}],
		"score":70,"errors":[],"strengths":[],"corrected_answer":{"format":"text","content":"x"},"teaching_notes_markdown":"n"}`)
	e.post("/topics/1/jobs/evaluate", url.Values{"tab": {"reports"}, "mode": {"full"}}, true)
	id, _ = e.lastJob()
	e.pollUntilDone(id)
	if _, st := e.lastJob(); st != "succeeded" {
		t.Fatalf("evaluate job %s", st)
	}
	if page := e.get("/topics/1/reports").Body.String(); !strings.Contains(page, `data-ex="q01">۷۰ <span class="note">با ۲ راهنما</span>`) {
		t.Fatal("report: same score as without hints, with the hint count")
	}
}

// CR-69: a hand-edited rubric with 4 hints stops at 3 (hint_reveals.level is 1..3) instead of a 500.
func TestExerciseHintsCapAtThree(t *testing.T) {
	e := newEnv(t)
	e.exerciseSet()
	var rel string
	if err := e.db.Writer().QueryRow(`SELECT f.rel_path FROM exercise_sets s JOIN files f ON f.id = s.rubric_file WHERE s.is_current = 1`).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(e.base, filepath.FromSlash(rel))
	b, err := os.ReadFile(abs)
	if err != nil {
		t.Fatal(err)
	}
	var rb map[string]any
	if err := json.Unmarshal(b, &rb); err != nil {
		t.Fatal(err)
	}
	rb["exercises"].([]any)[0].(map[string]any)["hints"] = []string{"h1", "h2", "h3", "h4"}
	b, _ = json.Marshal(rb)
	if err := os.WriteFile(abs, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if page := e.get("/topics/1/exercises").Body.String(); !strings.Contains(page, "راهنمای بعدی (۱ از ۳)") {
		t.Fatal("a 4-hint rubric must show 1 of 3")
	}
	for level := 1; level <= 4; level++ {
		if c := e.post("/topics/1/exercises/q01/hints", url.Values{"level": {strconv.Itoa(level)}}, false).Code; c != http.StatusSeeOther {
			t.Fatalf("level %d: want 303, got %d", level, c)
		}
	}
	var n int
	_ = e.db.Writer().QueryRow(`SELECT COUNT(*) FROM hint_reveals`).Scan(&n)
	if n != 3 {
		t.Fatalf("%d reveals, want 3", n)
	}
	if page := e.get("/topics/1/exercises").Body.String(); strings.Contains(page, "راهنمای بعدی") || strings.Contains(page, "h4") {
		t.Fatal("after 3 reveals: no button and hint 4 never shown")
	}
}
