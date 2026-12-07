package projects_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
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
func setup(t *testing.T) *env {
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
	svc := &projects.Service{DB: db, Root: root, Adapter: ad, Model: "m1", Language: "fa", Timeout: time.Minute, Stall: time.Minute, MaxSource: 1 << 16}
	r.Register(domain.JobKindProject, svc.Handle)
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
	id, err := e.runner.Enqueue(context.Background(), jobs.Job{Kind: domain.JobKindProject, Scope: fmt.Sprintf("topic:%d", topic), TopicID: topic, Params: json.RawMessage(`{}`)})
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
	e := setup(t)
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
