package drills_test

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/ai/fake"
	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/jobs"
	"learninghub/internal/services/drills"
	"learninghub/internal/store"
	"learninghub/skills"
)

type env struct {
	t      *testing.T
	db     *store.DB
	runner *jobs.Runner
	ad     *fake.Adapter
	svc    *drills.Service
}

func setup(t *testing.T) *env {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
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
	if err := root.MkdirAll("topics/02-go/lesson", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteNew("topics/02-go/lesson/lesson.md", []byte("# Goroutines\n\nlesson body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'go', 'Go', '{}')`,
		`INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name, status) VALUES
			(2, 1, 'aaaaaaaaaaaaaaaa', 'Goroutines', 'goroutines', 2, 'goroutines', '02-go', 'content_ready')`,
		`INSERT INTO files (id, topic_id, kind, owner_type, owner_id, rel_path, sha256, size_bytes) VALUES
			(1, 2, 'lesson', 'lesson_version', 1, 'topics/02-go/lesson/lesson.md', 'x', 1)`,
		`INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current) VALUES (1, 2, 1, 1, '[]', 1)`,
		// Two attempts: only the latest one's error types reach the AI, most frequent first.
		`INSERT INTO files (id, topic_id, rel_path, kind, sha256, size_bytes) VALUES
			(201, 2, 'topics/02-go/exercises.md', 'exercises_md', 's', 1), (202, 2, 'topics/02-go/r.json', 'rubric', 's', 1),
			(203, 2, 'topics/02-go/manifest.json', 'manifest', 's', 1), (204, 2, 'topics/02-go/q01.go', 'answer', 's', 1),
			(205, 2, 'topics/02-go/res1.json', 'result', 's', 1), (206, 2, 'topics/02-go/sum1.md', 'summary', 's', 1),
			(207, 2, 'topics/02-go/res2.json', 'result', 's', 1), (208, 2, 'topics/02-go/sum2.md', 'summary', 's', 1)`,
		`INSERT INTO exercise_sets (id, topic_id, version, is_current, model, exercises_file, rubric_file, manifest_file, created_at)
			VALUES (1, 2, 1, 1, 'm', 201, 202, 203, '2026-11-15T12:00:00Z')`,
		`INSERT INTO exercises (id, set_id, ex_id, ord, title, type, difficulty, weight, answer_file_id, template_sha256, template_norm_sha256, external_deps)
			VALUES (1, 1, 'q01', 1, 't', 'coding', 'medium', 1.0, 204, 's', 's', '[]')`,
		`INSERT INTO attempts (id, set_id, attempt_no, mode, rubric_version, started_at, finished_at, topic_score, answered_count, total_count, is_partial, result_file, summary_file) VALUES
			(1, 1, 1, 'full', 1, '2026-11-15T12:00:00.000Z', '2026-11-15T12:10:00.000Z', 40, 1, 1, 0, 205, 206),
			(2, 1, 2, 'full', 1, '2026-11-16T12:00:00.000Z', '2026-11-16T12:10:00.000Z', 60, 1, 1, 0, 207, 208)`,
		`INSERT INTO attempt_items (attempt_id, exercise_id, status, score, answer_sha256, flags, error_types) VALUES
			(1, 1, 'evaluated', 40, 'a', '[]', '["fixed-already"]'),
			(2, 1, 'evaluated', 60, 'b', '[]', '["defer-order","nil-map","nil-map"]')`,
	} {
		if _, err := db.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ad := &fake.Adapter{Scenario: fake.OK}
	r := jobs.New(db, 1)
	r.Poll, r.Heartbeat, r.Files = 20*time.Millisecond, time.Hour, root
	svc := &drills.Service{DB: db, Root: root, Adapter: ad, Model: "m1", Language: "fa", Timeout: time.Minute, Stall: time.Minute,
		MaxSource: 1 << 16, RunTests: true, RunTimeout: 20 * time.Second}
	r.Register(domain.JobKindDrills, svc.Handle)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return &env{t, db, r, ad, svc}
}

func output(programs ...string) json.RawMessage {
	var ds []map[string]string
	for _, p := range programs {
		ds = append(ds, map[string]string{"concept": "c", "program": p, "explanation_markdown": "چرا"})
	}
	b, _ := json.Marshal(map[string]any{"drills": ds})
	return b
}

func (e *env) enqueue() int64 {
	e.t.Helper()
	id, err := e.runner.Enqueue(context.Background(), jobs.Job{Kind: domain.JobKindDrills, Scope: "topic:2", TopicID: 2, Params: json.RawMessage(`{}`)})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// wait polls the job until cond holds on (status, phase, progress_done) or the deadline passes.
func (e *env) wait(id int64, cond func(status, phase string, done int) bool) (status, msg string) {
	e.t.Helper()
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var phase, m *string
		var done int
		if err := e.db.Writer().QueryRow(`SELECT status, phase, progress_done, error_message FROM jobs WHERE id = ?`, id).Scan(&status, &phase, &done, &m); err != nil {
			e.t.Fatal(err)
		}
		if cond(status, deref(phase), done) {
			return status, deref(m)
		}
	}
	e.t.Fatalf("job %d: condition not reached", id)
	return
}

func (e *env) finish(id int64) (status, msg string) {
	return e.wait(id, func(s, _ string, _ int) bool { return s != "queued" && s != "running" })
}

func (e *env) count() int {
	var n int
	if err := e.db.Writer().QueryRow(`SELECT COUNT(*) FROM drills`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

const (
	constant = "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tdefer fmt.Println(\"AI says 1\")\n\tfmt.Println(2)\n}\n"
	// Nanosecond clock: a different line on every run, without relying on goroutine scheduling.
	unstable = "package main\n\nimport (\n\t\"fmt\"\n\t\"time\"\n)\n\nfunc main() {\n\tfmt.Println(time.Now().UnixNano())\n}\n"
	usesOS   = "package main\n\nimport \"os\"\n\nfunc main() {\n\tos.Exit(1)\n}\n"
	broken   = "package main\n\nfunc main() {\n\tx := 1\n}\n"
	endless  = "package main\n\nfunc main() {\n\tfor {\n\t}\n}\n"
)

// T16.4: the answer key is the real run, not the AI; refused programs are dropped and logged in result_ref.
func TestHandleStoresRealResults(t *testing.T) {
	e := setup(t)
	e.ad.Output = output(constant, unstable, usesOS, broken)
	id := e.enqueue()
	if st, msg := e.finish(id); st != "succeeded" {
		t.Fatalf("job %s: %s", st, msg)
	}
	rows, err := e.db.Writer().Query(`SELECT kind, expected, box, lesson_version_id FROM drills ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var kind, expected string
		var box, lv int
		if err := rows.Scan(&kind, &expected, &box, &lv); err != nil {
			t.Fatal(err)
		}
		if box != 1 || lv != 1 {
			t.Errorf("box=%d lesson_version=%d, want 1 and 1", box, lv)
		}
		got = append(got, kind+"|"+expected)
	}
	if len(got) != 3 || got[0] != "output|2\nAI says 1\n" || !strings.HasPrefix(got[1], "nondeterministic|") ||
		!strings.HasPrefix(got[2], "compile_error|") || !strings.Contains(got[2], "declared and not used") {
		t.Fatalf("drills = %q", got)
	}
	var ref string
	if err := e.db.Writer().QueryRow(`SELECT result_ref FROM jobs WHERE id = ?`, id).Scan(&ref); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ref, `"drills":3`) || !strings.Contains(ref, `"kind":"rejected"`) || !strings.Contains(ref, `\"os\"`) {
		t.Errorf("result_ref = %s", ref)
	}
	var task struct {
		ErrorTypes []string `json:"error_types"`
	}
	in := e.ad.Inputs()
	if err := json.Unmarshal([]byte(in[len(in)-1]["task.json"]), &task); err != nil || strings.Join(task.ErrorTypes, ",") != "nil-map,defer-order" {
		t.Errorf("task.json error_types = %v (%v), want latest attempt, most frequent first", task.ErrorTypes, err)
	}
}

func TestHandleNothingStored(t *testing.T) {
	e := setup(t)

	e.ad.Scenario = fake.InvalidJSON
	if st, _ := e.finish(e.enqueue()); st != "failed" || e.count() != 0 {
		t.Errorf("invalid AI output: status %s, %d drills; want failed and none", st, e.count())
	}

	e.ad.Scenario, e.ad.Output = fake.OK, output(usesOS)
	if st, msg := e.finish(e.enqueue()); st != "failed" || !strings.Contains(msg, "قابل اجرا نبود") || e.count() != 0 {
		t.Errorf("no runnable program: status %s (%s), %d drills; want failed with a clear message", st, msg, e.count())
	}

	// Cancelled while the second program runs: the first one's result is not stored either.
	e.ad.Output = output(constant, endless)
	id := e.enqueue()
	e.wait(id, func(_, phase string, done int) bool { return phase == "validate" && done == 1 })
	if _, err := e.runner.Cancel(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.finish(id); st != "canceled" || e.count() != 0 {
		t.Errorf("cancel mid-run: status %s, %d drills; want canceled and none", st, e.count())
	}

	e.svc.RunTests = false
	if st, msg := e.finish(e.enqueue()); st != "failed" || !strings.Contains(msg, "run_tests") {
		t.Errorf("run_tests off: status %s (%s), want failed naming run_tests", st, msg)
	}
}

func TestValidate(t *testing.T) {
	ds, err := drills.Validate(json.RawMessage(`{"drills":[{"concept":" defer ","program":"p","explanation_markdown":" e "},{"concept":" ","program":"p","explanation_markdown":"e"}]}`))
	if err != nil || len(ds) != 1 || ds[0] != (drills.Drill{Concept: "defer", Program: "p", Explanation: "e"}) {
		t.Fatalf("got %+v, %v; want one trimmed drill", ds, err)
	}
	for _, raw := range []string{`{"drills":[{"concept":" ","program":" ","explanation_markdown":" "}]}`, `{"drills":[]}`, `nope`} {
		if _, err := drills.Validate(json.RawMessage(raw)); !errors.Is(err, ai.ErrInvalidOutput) {
			t.Errorf("%s: err = %v, want ErrInvalidOutput", raw, err)
		}
	}
}

// T22.18: a drill whose real run disagrees with expected_output is dropped, the rest are kept.
func TestExpectedOutputMismatchDropped(t *testing.T) {
	e := setup(t)
	d := func(p, exp string) map[string]string {
		return map[string]string{"concept": "c", "program": p, "explanation_markdown": "چرا", "expected_output": exp}
	}
	b, _ := json.Marshal(map[string]any{"drills": []map[string]string{
		d(constant, "2\r\nAI says 1  \n"), // CRLF and trailing spaces do not count
		d(constant, "AI says 1\n2\n"),     // wrong order: the explanation is wrong
		d(broken, "1\n"),                  // expected output but it does not compile
		d(broken, ""),                     // no expected_output: kept as before
	}})
	e.ad.Output = b
	id := e.enqueue()
	if st, msg := e.finish(id); st != "succeeded" {
		t.Fatalf("job %s: %s", st, msg)
	}
	var kinds string
	if err := e.db.Writer().QueryRow(`SELECT group_concat(kind, ',') FROM (SELECT kind FROM drills ORDER BY id)`).Scan(&kinds); err != nil {
		t.Fatal(err)
	}
	var ref string
	if err := e.db.Writer().QueryRow(`SELECT result_ref FROM jobs WHERE id = ?`, id).Scan(&ref); err != nil {
		t.Fatal(err)
	}
	if kinds != "output,compile_error" || strings.Count(ref, "expected_output") != 2 {
		t.Errorf("kinds = %s, result_ref = %s; want output,compile_error and two drops", kinds, ref)
	}
}
