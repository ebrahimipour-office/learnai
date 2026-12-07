package httpserver_test

import (
	"net/http"
	"testing"
)

// T19.2: a project is queued only on a chapter group (a topic with an active sub-record); a leaf gets 422.
func TestBuildProject(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	if c := e.post("/topics/1/jobs/project", nil, true).Code; c != http.StatusUnprocessableEntity {
		t.Errorf("leaf: want 422, got %d", c)
	}
	if _, err := e.db.Writer().Exec(`UPDATE topics SET parent_id = 1, state = 'archived' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if c := e.post("/topics/1/jobs/project", nil, true).Code; c != http.StatusUnprocessableEntity {
		t.Errorf("only an archived child: want 422, got %d", c)
	}
	if _, err := e.db.Writer().Exec(`UPDATE topics SET state = 'active' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if c := e.post("/topics/1/jobs/project", nil, true).Code; c != http.StatusAccepted {
		t.Fatalf("chapter: want 202, got %d", c)
	}
	var kind string
	if err := e.db.Writer().QueryRow(`SELECT kind FROM jobs WHERE topic_id = 1 ORDER BY id DESC LIMIT 1`).Scan(&kind); err != nil || kind != "project" {
		t.Errorf("queued job kind = %q (%v), want project", kind, err)
	}
}
