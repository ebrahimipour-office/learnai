package httpserver_test

import (
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T21.5: the lesson tab saves the learner's note as a new file; a stale sha is 409 and writes
// nothing; lesson Q&A gets the note as inputs/notes.md.
func TestTopicNotes(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	dir := filepath.Join(e.base, "topics", "01-http", "notes")
	shaOf := func() string {
		t.Helper()
		page := e.get("/topics/1").Body.String()
		m := profileSHARe.FindStringSubmatch(page)
		if m == nil || !strings.Contains(page, `action="/topics/1/notes"`) {
			t.Fatalf("notes form not shown\n%s", page)
		}
		return m[1]
	}
	save := func(text, sha string) *http.Response {
		return e.post("/topics/1/notes", url.Values{"note": {text}, "sha": {sha}}, false).Result()
	}
	old := shaOf()
	if rs := save("هدر Host\r\nالزامی است", old); rs.StatusCode != http.StatusSeeOther {
		t.Fatalf("first save: %d", rs.StatusCode)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "notes-0001.md")); string(b) != "هدر Host\nالزامی است" {
		t.Fatalf("notes-0001.md = %q", b)
	}
	rec := e.post("/topics/1/notes", url.Values{"note": {"از تب دیگر"}, "sha": {old}}, false)
	if rec.Code != http.StatusConflict || !strings.Contains(html.UnescapeString(rec.Body.String()), "از تب دیگر") {
		t.Fatalf("stale sha: %d, want 409 with the edit kept", rec.Code)
	}
	if rs := save("هدر Host الزامی است؛ Content-Length هم", shaOf()); rs.StatusCode != http.StatusSeeOther {
		t.Fatalf("second save: %d", rs.StatusCode)
	}
	// The body cap (413) or the note cap (422), whichever is lower.
	if rs := save(strings.Repeat("x", 64<<10+1), shaOf()); rs.StatusCode != http.StatusUnprocessableEntity && rs.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("too large: %d", rs.StatusCode)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 2 {
		t.Fatalf("want notes-0001 and notes-0002 only, got %d files", len(ents))
	}

	e.ad.Output = lessonOutput("درس")
	e.post("/topics/1/jobs/lesson", nil, true)
	id, _ := e.lastJob()
	e.pollUntilDone(id)
	e.post("/topics/1/jobs/qa", url.Values{"question": {"چرا؟"}}, true)
	id, _ = e.lastJob()
	e.pollUntilDone(id)
	in := e.ad.Inputs()
	if got := in[len(in)-1]["notes.md"]; got != "هدر Host الزامی است؛ Content-Length هم" {
		t.Errorf("qa notes.md = %q", got)
	}
}
