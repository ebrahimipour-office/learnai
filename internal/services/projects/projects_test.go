package projects_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"learninghub/internal/ai/fake"
	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/jobs"
	"learninghub/internal/schema"
	"learninghub/internal/services/projects"
	"learninghub/internal/store"
	"learninghub/skills"
)

type env struct {
	t      *testing.T
	db     *store.DB
	root   *fsx.Root
	runner *jobs.Runner
	ad     *fake.Adapter
}

// setup seeds a tree roadmap: chapter topic 1 (01-ch) with leaf 2 under it, and a flat roadmap's topic 3.
func setup(t *testing.T, runTests bool) *env {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	root, err := fsx.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	if _, err := skills.Install(root); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'go', 'Go', '{}'), (2, 'flat', 'Flat', '{}')`,
		`INSERT INTO topics (id, roadmap_id, parent_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES
			(1, 1, NULL, 'k1', 'Concurrency', 'concurrency', 1, 'ch', '01-ch'),
			(2, 1, 1, 'k2', 'Channels', 'channels', 2, 'chan', '02-chan'),
			(3, 2, NULL, 'k3', 'Alone', 'alone', 1, 'alone', '01-alone')`,
	} {
		if _, err := db.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ad := &fake.Adapter{Scenario: fake.OK, Output: output()}
	r := jobs.New(db, 1)
	r.Poll, r.Heartbeat, r.Files = 20*time.Millisecond, time.Hour, root
	svc := &projects.Service{DB: db, Root: root, Adapter: ad, Model: "m1", Language: "fa", Timeout: time.Minute, Stall: time.Minute, MaxSource: 1 << 16, RunTests: runTests, TestTimeout: 5 * time.Second}
	r.Register(domain.JobKindProject, svc.Handle)
	grader := &fake.Adapter{Scenario: fake.OK, Output: json.RawMessage(`{"criteria_scores":[{"criterion_id":"c1","awarded":50,"comment":"ok"}],"errors":[],"strengths":["s"],"teaching_notes_markdown":"n"}`)}
	ev := &projects.Service{DB: db, Root: root, Adapter: grader, Model: "m1", Language: "fa", Timeout: time.Minute, Stall: time.Minute, RunTests: runTests, TestTimeout: 5 * time.Second}
	r.Register(domain.JobKindProjectEvaluate, ev.Evaluate)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return &env{t, db, root, r, ad}
}

const (
	code = "package bank\n\nfunc Deposit(n int) int { return 0 } // TODO\n"
	test = "package bank\n\nimport \"testing\"\n\nfunc TestDeposit(t *testing.T) { if Deposit(1) != 1 { t.Fatal() } }\n"
)

func output() json.RawMessage {
	b, _ := json.Marshal(schema.Project{Brief: "یک بانک کوچک",
		Files:    []schema.ProjectFile{{Path: "bank.go", Content: code}, {Path: "account.go", Content: "package bank\n"}},
		Tests:    []schema.ProjectFile{{Path: "bank_test.go", Content: test}},
		Criteria: []schema.Criterion{{ID: "c1", Description: "Go اصطلاحی", MaxPoints: 100, Category: "code_quality"}}})
	return b
}

// run queues a project job on topic and waits for it to finish.
func (e *env) run(topic int64) (status, msg string) {
	e.t.Helper()
	return e.runKind(domain.JobKindProject, topic)
}

func (e *env) runKind(kind domain.JobKind, topic int64) (status, msg string) {
	e.t.Helper()
	id, err := e.runner.Enqueue(context.Background(), jobs.Job{Kind: kind, Scope: fmt.Sprintf("topic:%d", topic), TopicID: topic, Params: json.RawMessage(`{}`)})
	if err != nil {
		e.t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var m *string
		if err := e.db.Writer().QueryRow(`SELECT status, error_message FROM jobs WHERE id = ?`, id).Scan(&status, &m); err != nil {
			e.t.Fatal(err)
		}
		if status != "queued" && status != "running" {
			if m != nil {
				msg = *m
			}
			return
		}
	}
	e.t.Fatalf("job %d did not finish", id)
	return
}

func (e *env) tree() []string {
	e.t.Helper()
	var got []string
	err := fs.WalkDir(e.root.FS(), "topics", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			got = append(got, p)
		}
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return got
}

// T19.2: the exact file tree, a second run as v2 without touching v1, and refusal off a chapter group.
func TestHandle(t *testing.T) {
	e := setup(t, false)
	if st, msg := e.run(1); st != "succeeded" {
		t.Fatalf("job %s: %s", st, msg)
	}
	want := []string{
		"topics/01-ch/.internal/project-v1.json",
		"topics/01-ch/answers/v1/project/account.go",
		"topics/01-ch/answers/v1/project/bank.go",
		"topics/01-ch/answers/v1/project/bank_test.go",
		"topics/01-ch/answers/v1/project/go.mod",
	}
	if got := e.tree(); !slices.Equal(got, want) {
		t.Fatalf("tree:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if b, _ := e.root.ReadFile("topics/01-ch/answers/v1/project/go.mod"); string(b) != projects.GoMod {
		t.Errorf("go.mod = %q", b)
	}
	spec, _ := e.root.ReadFile("topics/01-ch/.internal/project-v1.json")
	var p schema.Project
	if err := json.Unmarshal(spec, &p); err != nil || len(p.Tests) != 1 || p.Tests[0].Content != test || p.Criteria[0].ID != "c1" {
		t.Errorf("spec keeps the reference tests and criteria: %+v (%v)", p, err)
	}
	var n, answers, owned int
	if err := e.db.Writer().QueryRow(`SELECT (SELECT COUNT(*) FROM projects WHERE topic_id = 1 AND version = 1),
		(SELECT COUNT(*) FROM files WHERE kind = 'answer' AND immutable = 1 AND rel_path LIKE 'topics/01-ch/answers/v1/project/%'),
		(SELECT COUNT(*) FROM files f JOIN projects p ON p.id = f.owner_id WHERE f.owner_type = 'project')`).Scan(&n, &answers, &owned); err != nil {
		t.Fatal(err)
	}
	if n != 1 || answers != 4 || owned != 5 {
		t.Errorf("rows: projects %d answers %d owned %d, want 1 4 5", n, answers, owned)
	}

	// The learner edited v1; a second run is v2 and leaves v1 byte for byte.
	v1 := "topics/01-ch/answers/v1/project/bank.go"
	if err := e.root.Remove(v1); err != nil {
		t.Fatal(err)
	}
	if err := e.root.WriteNew(v1, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, msg := e.run(1); st != "succeeded" {
		t.Fatalf("second job %s: %s", st, msg)
	}
	if b, _ := e.root.ReadFile(v1); string(b) != "mine" {
		t.Errorf("v1 changed: %q", b)
	}
	if !e.root.Exists("topics/01-ch/answers/v2/project/bank.go") || !e.root.Exists("topics/01-ch/.internal/project-v2.json") {
		t.Error("second run must write v2")
	}

	// CR-78: after hub rebuild the rows are gone but the files stay; the next version skips what is on disk.
	e.db.Writer().Exec(`DELETE FROM projects`)
	e.db.Writer().Exec(`DELETE FROM files`)
	old := map[string]string{}
	for _, rel := range e.tree() {
		b, _ := e.root.ReadFile(rel)
		old[rel] = string(b)
	}
	if st, msg := e.run(1); st != "succeeded" {
		t.Fatalf("job after rebuild %s: %s", st, msg)
	}
	var v int
	if err := e.db.Writer().QueryRow(`SELECT version FROM projects`).Scan(&v); err != nil || v != 3 {
		t.Errorf("version after rebuild = %d (%v), want 3", v, err)
	}
	for rel, body := range old {
		if b, _ := e.root.ReadFile(rel); string(b) != body {
			t.Errorf("%s changed", rel)
		}
	}

	// A leaf and a flat roadmap's topic get no project.
	before := len(e.tree())
	for _, id := range []int64{2, 3} {
		if st, msg := e.run(id); st != "failed" || !strings.Contains(msg, "گروه فصل") {
			t.Errorf("topic %d: %s %q, want failed off a chapter", id, st, msg)
		}
	}
	if len(e.tree()) != before {
		t.Error("a refused job must write nothing")
	}
}

// write replaces a learner file the way an editor would.
func (e *env) write(rel, content string) {
	e.t.Helper()
	_ = e.root.Remove(rel)
	if err := e.root.WriteNew(rel, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) report(rel string) projects.Report {
	e.t.Helper()
	b, err := e.root.ReadFile(rel)
	if err != nil {
		e.t.Fatal(err)
	}
	var r projects.Report
	if err := json.Unmarshal(b, &r); err != nil {
		e.t.Fatal(err)
	}
	return r
}

// T19.3: the reference tests (60%) and the AI criteria (40%) make the score; a learner who edits the
// visible test gains nothing; each grading is a new attempt file.
func TestEvaluate(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	e := setup(t, true)
	if st, msg := e.runKind(domain.JobKindProjectEvaluate, 1); st != "failed" || !strings.Contains(msg, "پروژه فصل ندارد") {
		t.Errorf("no project yet: %s %q", st, msg)
	}
	if st, msg := e.run(1); st != "succeeded" {
		t.Fatalf("project job %s: %s", st, msg)
	}
	// The starter fails the test; the learner "fixes" it by emptying the visible test.
	e.write("topics/01-ch/answers/v1/project/bank_test.go", "package bank\n\nimport \"testing\"\n\nfunc TestDeposit(t *testing.T) {}\n")
	if st, msg := e.runKind(domain.JobKindProjectEvaluate, 1); st != "succeeded" {
		t.Fatalf("evaluate %s: %s", st, msg)
	}
	r := e.report("topics/01-ch/reports/project-v1/attempt-1.json")
	if !r.Tested || r.TestsPassed != 0 || r.TestsTotal != 1 || r.Score != 20 || r.Tests[0].Status != "fail" {
		t.Errorf("edited visible test: %+v, want 0/1 and score 20 (40%% of 50)", r)
	}

	e.write("topics/01-ch/answers/v1/project/bank.go", "package bank\n\nfunc Deposit(n int) int { return n }\n")
	if st, msg := e.runKind(domain.JobKindProjectEvaluate, 1); st != "succeeded" {
		t.Fatalf("second evaluate %s: %s", st, msg)
	}
	r = e.report("topics/01-ch/reports/project-v1/attempt-2.json")
	if !r.Tested || r.TestsPassed != 1 || r.Score != 80 || r.Criteria[0].Max != 100 {
		t.Errorf("green: %+v, want 1/1 and score 80", r)
	}
	var n, passed, total, score int
	if err := e.db.Writer().QueryRow(`SELECT COUNT(*), MAX(tests_passed), MAX(tests_total), MAX(score) FROM project_evaluations`).Scan(&n, &passed, &total, &score); err != nil {
		t.Fatal(err)
	}
	if n != 2 || passed != 1 || total != 1 || score != 80 {
		t.Errorf("rows: %d evaluations, max %d/%d score %d", n, passed, total, score)
	}
	if err := e.db.Writer().QueryRow(`SELECT COUNT(*) FROM files f JOIN project_evaluations pe ON pe.report_file = f.id
		WHERE f.owner_type = 'project_evaluation' AND f.owner_id = pe.id AND f.immutable = 1`).Scan(&n); err != nil || n != 2 {
		t.Errorf("report file rows = %d (%v), want 2", n, err)
	}
}

// T19.3: with evaluation.run_tests off the score is the AI's alone and labelled "no tests".
func TestEvaluateNoTests(t *testing.T) {
	e := setup(t, false)
	if st, msg := e.run(1); st != "succeeded" {
		t.Fatalf("project job %s: %s", st, msg)
	}
	if st, msg := e.runKind(domain.JobKindProjectEvaluate, 1); st != "succeeded" {
		t.Fatalf("evaluate %s: %s", st, msg)
	}
	r := e.report("topics/01-ch/reports/project-v1/attempt-1.json")
	if r.Tested || r.Score != 50 || r.TestsSkip == "" {
		t.Errorf("no tests: %+v, want untested and score 50", r)
	}
	var passed, total *int
	if err := e.db.Writer().QueryRow(`SELECT tests_passed, tests_total FROM project_evaluations`).Scan(&passed, &total); err != nil || passed != nil || total != nil {
		t.Errorf("tests counts must be NULL: %v %v (%v)", passed, total, err)
	}
}

// T22.10: a project that does not build is rejected and writes nothing; one whose test fails on the starter code is kept.
func TestGenerationChecksBuild(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	e := setup(t, true)
	if st, msg := e.run(1); st != "succeeded" { // output(): the visible test fails on the starter, and that is fine
		t.Fatalf("starter with a failing test: %s %s", st, msg)
	}
	var p schema.Project
	_ = json.Unmarshal(output(), &p)
	p.Files[0].Content = "package bank\n\nfunc Deposit(n int) int { return undefinedName }\n"
	e.ad.Output, _ = json.Marshal(p)
	before := len(e.tree())
	if st, msg := e.run(1); st != "failed" || !strings.Contains(msg, "undefinedName") {
		t.Fatalf("broken project: %s %q", st, msg)
	}
	if n := len(e.tree()); n != before {
		t.Errorf("files %d -> %d: a rejected project left files", before, n)
	}
}
