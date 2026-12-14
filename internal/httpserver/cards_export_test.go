package httpserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// T21.8: cards download as an Anki TSV per topic and per roadmap; tabs are escaped, retired cards left out.
func TestExportCardsTSV(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	runJob := func(path string) {
		e.post(path, nil, true)
		id, _ := e.lastJob()
		e.pollUntilDone(id)
		if _, st := e.lastJob(); st != "succeeded" {
			t.Fatalf("%s: job %s", path, st)
		}
	}
	e.ad.Output = lessonOutput("درس")
	runJob("/topics/1/jobs/lesson")
	e.ad.Output, _ = json.Marshal(map[string]any{"cards": []map[string]string{
		{"front": "روی\tبا تب", "back": "```\na\tb\n```"},
		{"front": "کهنه", "back": "پاسخ کهنه"},
	}})
	runJob("/topics/1/jobs/flashcards")
	if _, err := e.db.Writer().Exec(`UPDATE flashcards SET retired_at = '2026-01-01T00:00:00.000Z' WHERE front = 'کهنه'`); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/topics/1/cards.tsv", "/roadmaps/1/export/cards.tsv"} {
		rec := e.get(path)
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/tab-separated-values") {
			t.Fatalf("%s: %d %q", path, rec.Code, rec.Header().Get("Content-Type"))
		}
		lines := strings.Split(strings.TrimSuffix(rec.Body.String(), "\n"), "\n")
		if len(lines) != 3 || lines[0] != "#separator:tab" || lines[1] != "#html:true" {
			t.Fatalf("%s: want 2 header lines and 1 card, got %q", path, lines)
		}
		f := strings.Split(lines[2], "\t")
		if len(f) != 2 || !strings.Contains(f[0], "روی&#9;با تب") || !strings.Contains(f[1], `<code dir="ltr">a&#9;b&#10;</code></pre>`) {
			t.Errorf("%s: card line %q", path, lines[2])
		}
	}
	if rec := e.get("/topics/2/cards.tsv"); rec.Code != http.StatusOK || strings.Count(rec.Body.String(), "\n") != 2 {
		t.Errorf("topic without cards: %d %q", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"/topics/99/cards.tsv", "/roadmaps/99/export/cards.tsv"} {
		if c := e.get(path).Code; c != http.StatusNotFound {
			t.Errorf("%s: want 404, got %d", path, c)
		}
	}
	if !strings.Contains(e.get("/topics/1").Body.String(), `href="/topics/1/cards.tsv"`) {
		t.Error("topic page: want the export link")
	}
}
