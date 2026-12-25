package httpserver_test

import (
	"net/http"
	"strings"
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
	// F-26: a chapter without Go exercises gets 422; a Go exercise in a sub-topic is enough.
	if rec := e.post("/topics/1/jobs/project", nil, true); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "پروژه فصل یک پروژه Go است") {
		t.Errorf("no Go exercise: want 422, got %d", rec.Code)
	}
	e.seedExercise(1, ".py")
	if c := e.post("/topics/1/jobs/project", nil, true).Code; c != http.StatusUnprocessableEntity {
		t.Errorf("only .py answers: want 422, got %d", c)
	}
	e.seedExercise(2, ".go")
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

// T19.4: the project tab lists the files, each test's result and the 60/40 breakdown; no run shows «بدون آزمون».
func TestShowProject(t *testing.T) {
	e := newEnv(t)
	e.seedTopics()
	if _, err := e.db.Writer().Exec(`UPDATE topics SET parent_id = 1 WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if body := e.get("/topics/1/project").Body.String(); strings.Contains(body, "/topics/1/jobs/project\"") || !strings.Contains(body, "پروژه فصل یک پروژه Go است") {
		t.Error("no Go exercise: want the note, not the build button")
	}
	e.seedExercise(2, ".go")
	body := e.get("/topics/1/project").Body.String()
	if !strings.Contains(body, "ساخت پروژه فصل") || !strings.Contains(body, "/topics/1/jobs/project") {
		t.Fatalf("no project: want the build button\n%s", body)
	}
	if c := e.get("/topics/2").Body.String(); strings.Contains(c, "/topics/2/project") {
		t.Error("a leaf topic must not link the project tab")
	}

	dir := "topics/01-http/answers/v1/project/"
	files := map[string]string{
		"topics/01-http/.internal/project-v1.json": `{"brief":"# بساز **یک صف**","files":[],"tests":[],"criteria":[]}`,
		dir + "go.mod":        "module project\n",
		dir + "queue.go":      "package project\n",
		dir + "queue_test.go": "package project\n",
		"topics/01-http/reports/project-v1/attempt-1.json": `{"version":1,"attempt":1,"score":76,"tested":true,"tests_passed":1,"tests_total":2,
			"tests":[{"name":"TestPush","status":"pass"},{"name":"TestPop","status":"fail","output":"want 2"}],
			"criteria":[{"criterion_id":"design","awarded":7,"max":10,"comment":"خوب"}],
			"errors":[{"category":"logical","severity":"major","description":"صف خالی","location":"queue.go:3"}],
			"strengths":["نام‌گذاری"],"teaching_notes_markdown":"از **slice** استفاده کن"}`,
	}
	for rel, c := range files {
		if err := e.root.MkdirAll(rel[:strings.LastIndex(rel, "/")], 0o755); err != nil {
			t.Fatal(err)
		}
		if err := e.root.WriteNew(rel, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (900, 'project', 'topic:1', 1, 'succeeded'), (901, 'project_evaluate', 'topic:1', 1, 'succeeded')`,
		`INSERT INTO files (id, topic_id, kind, owner_type, rel_path, sha256, size_bytes) VALUES
			(900, 1, 'rubric', 'project', 'topics/01-http/.internal/project-v1.json', 'h', 1),
			(901, 1, 'answer', 'project', '` + dir + `go.mod', 'h', 1),
			(902, 1, 'answer', 'project', '` + dir + `queue.go', 'h', 1),
			(903, 1, 'answer', 'project', '` + dir + `queue_test.go', 'h', 1),
			(904, 1, 'report', 'project_evaluation', 'topics/01-http/reports/project-v1/attempt-1.json', 'h', 1)`,
		`INSERT INTO projects (id, topic_id, version, spec_file, job_id) VALUES (1, 1, 1, 900, 900)`,
		`UPDATE files SET owner_id = 1 WHERE owner_type = 'project'`,
		`INSERT INTO project_evaluations (project_id, attempt, score, tests_passed, tests_total, report_file, job_id) VALUES (1, 1, 76, 1, 2, 904, 901)`,
	} {
		if _, err := e.db.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	body = e.get("/topics/1/project").Body.String()
	for _, want := range []string{"نسخه تازه پروژه", "<strong>یک صف</strong>", `href="/files/902"`, ">queue_test.go<", "/topics/1/jobs/project-evaluate",
		"۷۶ از ۱۰۰", "۱ از ۲ سبز", "TestPush", "</svg> سبز", "</svg> قرمز", "want 2", "۷ از ۱۰ امتیاز", "صف خالی", "نام‌گذاری", "<strong>slice</strong>"} {
		if !strings.Contains(body, want) {
			t.Errorf("project tab lacks %q", want)
		}
	}
	if strings.Contains(body, "بدون آزمون") {
		t.Error("a tested report must not say «بدون آزمون»")
	}
	if strings.Contains(body, `href="/files/900"`) {
		t.Error("the reference spec must not be linked")
	}
}
