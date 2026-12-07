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

// T19.3: grading is queued only when the topic has a chapter project.
func TestEvaluateProject(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	if c := e.post("/topics/1/jobs/project-evaluate", nil, true).Code; c != http.StatusUnprocessableEntity {
		t.Errorf("no project: want 422, got %d", c)
	}
	for _, q := range []string{
		`INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (900, 1, 'rubric', 'topics/x/.internal/project-v1.json', 'h', 1)`,
		`INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (900, 'project', 'topic:1', 1, 'succeeded')`,
		`INSERT INTO projects (topic_id, version, spec_file, job_id) VALUES (1, 1, 900, 900)`,
	} {
		if _, err := e.db.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if c := e.post("/topics/1/jobs/project-evaluate", nil, true).Code; c != http.StatusAccepted {
		t.Fatalf("with a project: want 202, got %d", c)
	}
	var kind string
	if err := e.db.Writer().QueryRow(`SELECT kind FROM jobs WHERE topic_id = 1 ORDER BY id DESC LIMIT 1`).Scan(&kind); err != nil || kind != "project_evaluate" {
		t.Errorf("queued job kind = %q (%v), want project_evaluate", kind, err)
	}
}
