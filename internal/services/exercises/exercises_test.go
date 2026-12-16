package exercises_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/ai/fake"
	"learninghub/internal/config"
	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/jobs"
	"learninghub/internal/schema"
	"learninghub/internal/services/exercises"
	"learninghub/internal/store"
	"learninghub/skills"
)

const key = "a3f9c2d41b7e8f06"

type env struct {
	t      *testing.T
	db     *store.DB
	root   *fsx.Root
	runner *jobs.Runner
	ad     *fake.Adapter
	svc    *exercises.Service
}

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
	if err := root.MkdirAll("topics/02-http/lesson", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteNew("topics/02-http/lesson/lesson.md", []byte("# HTTP\n\nlesson body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'go', 'Go', '{}')`,
		`INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name, status) VALUES
			(2, 1, '` + key + `', 'HTTP', 'http', 2, 'http', '02-http', 'content_ready'),
			(3, 1, 'bbbbbbbbbbbbbbbb', 'Routing', 'routing', 3, 'routing', '03-routing', 'created')`,
		`INSERT INTO files (id, topic_id, kind, owner_type, owner_id, rel_path, sha256, size_bytes) VALUES
			(1, 2, 'lesson', 'lesson_version', 1, 'topics/02-http/lesson/lesson.md', 'x', 1)`,
		`INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current) VALUES (1, 2, 1, 1, '[]', 1)`,
	} {
		if _, err := db.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ad := &fake.Adapter{Scenario: fake.OK}
	r := jobs.New(db, 1)
	r.Poll, r.Heartbeat, r.Files = 20*time.Millisecond, time.Hour, root
	cfg := config.DefaultConfig(dir).Exercises
	cfg.CountDefault = 3 // CR-83: good() has 3 exercises, and the requested count is now enforced
	svc := &exercises.Service{DB: db, Root: root, Adapter: ad, Model: "m1", Language: "fa", Timeout: time.Minute, Stall: time.Minute,
		Config: cfg, MaxSource: 64}
	r.Register(domain.JobKindExercises, svc.Handle)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return &env{t, db, root, r, ad, svc}
}

func exercise(title, slug, ext string, points ...int) map[string]any {
	var criteria []map[string]any
	for i, p := range points {
		criteria = append(criteria, map[string]any{"id": "c" + string(rune('1'+i)), "description": "d", "max_points": p, "category": "correctness"})
	}
	return map[string]any{
		"title": title, "type": "coding", "difficulty": "easy", "weight": 2,
		"statement_markdown": "Write it.",
		"answer":             map[string]any{"slug": slug, "ext": ext, "language": "go", "starter": "package main"},
		"rubric": map[string]any{
			"reference_answer": map[string]any{"format": "code", "content": "package main"},
			"criteria":         criteria,
		},
	}
}

func output(ex ...map[string]any) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"exercises": ex,
		"suggestions": []map[string]string{{"kind": "supplementary", "title": "TLS", "reason": "next"}}})
	return b
}

func good() json.RawMessage {
	return output(exercise("Hello handler", "Hello Handler!", "go", 60, 40),
		exercise("Explain context", "explain-context", ".md", 100),
		exercise("Status codes", "status_codes", ".go", 50, 50))
}

func (e *env) run(topicID int64, out json.RawMessage, params string) (status, code string) {
	e.t.Helper()
	e.ad.Output = out
	id, err := e.runner.Enqueue(context.Background(), jobs.Job{Kind: domain.JobKindExercises,
		Scope: "topic:" + string(rune('0'+topicID)), TopicID: topicID, Params: json.RawMessage(params)})
	if err != nil {
		e.t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var c *string
		if err := e.db.Writer().QueryRow(`SELECT status, error_code FROM jobs WHERE id = ?`, id).Scan(&status, &c); err != nil {
			e.t.Fatal(err)
		}
		if status != "queued" && status != "running" {
			if c != nil {
				code = *c
			}
			return status, code
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatalf("job %d did not finish", id)
	return
}

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.db.Writer().QueryRow(q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) read(rel string) []byte {
	e.t.Helper()
	b, err := e.root.ReadFile(rel)
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

func TestFirstSet(t *testing.T) {
	e := setup(t)
	if st, code := e.run(2, good(), `{}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	md := e.read("topics/02-http/exercises/v1/exercises.md")
	for _, h := range []string{"## [q01] Hello handler\n", "## [q02] Explain context\n", "## [q03] Status codes\n"} {
		if !strings.Contains(string(md), h) {
			t.Errorf("exercises.md lacks %q:\n%s", h, md)
		}
	}
	mb := e.read("topics/02-http/exercises/v1/manifest.json")
	if err := schema.ValidateManifest(mb); err != nil {
		t.Fatal(err)
	}
	var m schema.Manifest
	_ = json.Unmarshal(mb, &m)
	if err := exercises.CheckHeadings(md, &m); err != nil {
		t.Fatal(err)
	}
	if m.Topic.StableKey != key || m.Set.Version != 1 || m.Set.Generator.JobID == 0 || m.Set.Generator.Skill != "exercise-generator" {
		t.Errorf("manifest header %+v", m)
	}
	want := []string{"q01-hello-handler.go", "q02-explain-context.md", "q03-status-codes.go"}
	for i, ex := range m.Exercises {
		if ex.Answer.FileName != want[i] {
			t.Errorf("file_name %d = %s, want %s", i, ex.Answer.FileName, want[i])
		}
		a := e.read("topics/02-http/answers/v1/" + want[i])
		if !strings.Contains(string(a), "@hub:topic="+key+",set=v1,ex="+ex.ID) || !strings.Contains(string(a), fsx.AnswerMarker) {
			t.Errorf("answer %s:\n%s", want[i], a)
		}
	}
	if err := schema.ValidateRubric(e.read("topics/02-http/.internal/rubric-v1.json")); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT COUNT(*) FROM exercises x JOIN exercise_sets s ON s.id = x.set_id JOIN files f ON f.id = x.answer_file_id
		WHERE s.topic_id = 2 AND s.is_current = 1 AND f.kind = 'answer' AND f.immutable = 1 AND f.owner_id = x.id`); n != 3 {
		t.Errorf("exercise rows with answer files = %d, want 3", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM files WHERE owner_type = 'exercise_set' AND owner_id = (SELECT id FROM exercise_sets WHERE topic_id = 2)`); n != 3 {
		t.Errorf("set files = %d, want 3", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM exercises WHERE template_norm_sha256 IS NOT NULL AND template_norm_sha256 != template_sha256`); n != 3 {
		t.Errorf("exercises with a normalized template hash = %d, want 3", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM topics WHERE id = 2 AND status = 'exercises_ready'`); n != 1 {
		t.Error("topic status not exercises_ready")
	}
	if n := e.count(`SELECT COUNT(*) FROM suggestions WHERE topic_id = 2 AND title = 'TLS'`); n != 1 {
		t.Error("suggestion not stored")
	}
	if calls := e.ad.Calls(); len(calls) != 1 {
		t.Errorf("adapter runs = %d, want 1", len(calls))
	}
}

func TestInvalidThenValidRetriesOnce(t *testing.T) {
	e := setup(t)
	e.ad.Scenario = fake.InvalidThenValid
	if st, code := e.run(2, good(), `{}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	calls := e.ad.Calls()
	if len(calls) != 2 || !strings.Contains(calls[1], "rejected by the validator") || strings.Contains(calls[0], "rejected") {
		t.Fatalf("prompts: %q", calls)
	}
}

func TestInvalidTwiceFailsCleanly(t *testing.T) {
	for name, tc := range map[string]struct {
		scenario string
		out      json.RawMessage
	}{
		"invalid_json":    {fake.InvalidJSON, good()},
		"points_not_100":  {fake.OK, output(exercise("A", "a", ".go", 60, 30))},
		"ext_not_allowed": {fake.OK, output(exercise("A", "a", ".exe", 100))},
	} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			e.ad.Scenario = tc.scenario
			if st, code := e.run(2, tc.out, `{}`); st != "failed" || code != ai.Code(ai.ErrInvalidOutput) {
				t.Fatalf("status %s (%s)", st, code)
			}
			if n := len(e.ad.Calls()); n != 2 {
				t.Errorf("adapter runs = %d, want 2", n)
			}
			if _, err := e.root.Stat("topics/02-http/exercises"); err == nil {
				t.Error("exercises dir created on failure")
			}
			if n := e.count(`SELECT COUNT(*) FROM exercise_sets`); n != 0 {
				t.Errorf("sets = %d", n)
			}
		})
	}
}

func TestNeedsLesson(t *testing.T) {
	e := setup(t)
	if st, _ := e.run(3, good(), `{}`); st != "failed" {
		t.Fatalf("status %s", st)
	}
	if n := len(e.ad.Calls()); n != 0 {
		t.Errorf("adapter ran %d times without a lesson", n)
	}
}

// T13.8(f): lesson.md is capped by max_source_bytes like qa/flashcards.
func TestLessonOverCapFails(t *testing.T) {
	e := setup(t)
	if err := e.root.WriteAtomic("topics/02-http/lesson/lesson.md", []byte(strings.Repeat("a", 65)), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, code := e.run(2, good(), `{}`); st != "failed" || code != "source_too_large" || len(e.ad.Calls()) != 0 {
		t.Errorf("status %s code %s calls %d, want failed source_too_large and no AI call", st, code, len(e.ad.Calls()))
	}
}

func TestNewVersionKeepsOld(t *testing.T) {
	e := setup(t)
	if st, code := e.run(2, good(), `{}`); st != "succeeded" {
		t.Fatalf("v1: %s (%s)", st, code)
	}
	rows, err := e.db.Writer().Query(`SELECT rel_path FROM files WHERE topic_id = 2`)
	if err != nil {
		t.Fatal(err)
	}
	v1 := map[string]string{} // lesson + every v1 file: exercises.md, manifest, rubric, answers
	for rows.Next() {
		var rel string
		if err := rows.Scan(&rel); err != nil {
			t.Fatal(err)
		}
		v1[rel] = fsx.HashBytes(e.read(rel))
	}
	if err := rows.Close(); err != nil || len(v1) < 6 {
		t.Fatalf("v1 files: %d (%v)", len(v1), err)
	}
	if st, _ := e.run(2, good(), `{}`); st != "failed" {
		t.Fatalf("second set without confirm: %s", st)
	}
	if n := e.count(`SELECT COUNT(*) FROM audit_log`); n != 0 {
		t.Errorf("audit rows before confirm: %d", n)
	}
	e.attempt(1, map[int]string{1: "evaluated 50 []"})
	if _, err := e.db.Writer().Exec(`UPDATE topics SET status = 'evaluated' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if st, code := e.run(2, good(), `{"confirm_new_version":true}`); st != "succeeded" {
		t.Fatalf("v2: %s (%s)", st, code)
	}
	if n := e.count(`SELECT COUNT(*) FROM topics WHERE id = 2 AND status = 'exercises_ready'`); n != 1 {
		t.Error("evaluated topic with a new set: status not exercises_ready (CR-80)")
	}
	if n := e.count(`SELECT COUNT(*) FROM attempts a JOIN attempt_items i ON i.attempt_id = a.id JOIN exercise_sets s ON s.id = a.set_id
		WHERE s.version = 1 AND a.topic_score = 50 AND i.score = 50`); n != 1 {
		t.Error("v1 attempt not kept")
	}
	for rel, h := range v1 {
		if fsx.HashBytes(e.read(rel)) != h {
			t.Errorf("%s changed", rel)
		}
	}
	e.read("topics/02-http/answers/v2/q01-hello-handler.go")
	if n := e.count(`SELECT COUNT(*) FROM exercise_sets WHERE topic_id = 2 AND is_current = 1 AND version = 2`); n != 1 {
		t.Error("v2 not current")
	}
	if n := e.count(`SELECT COUNT(*) FROM exercise_sets WHERE topic_id = 2 AND is_current = 0 AND version = 1`); n != 1 {
		t.Error("v1 row not kept as history")
	}
	if n := e.count(`SELECT COUNT(*) FROM audit_log a JOIN exercise_sets s ON s.id = a.target_id
		WHERE a.action = 'new_exercise_set' AND a.target_type = 'exercise_set' AND s.version = 2
		AND json_extract(a.detail, '$.previous_version') = 1`); n != 1 {
		t.Error("no audit_log row for confirmed v2")
	}
}

func TestExistingAnswerRejectsWholeCommit(t *testing.T) {
	e := setup(t)
	if err := e.root.MkdirAll("topics/02-http/answers/v1", 0o755); err != nil {
		t.Fatal(err)
	}
	mine := []byte("my old answer\n")
	if err := e.root.WriteNew("topics/02-http/answers/v1/q02-explain-context.md", mine, 0o644); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.run(2, good(), `{}`); st != "failed" {
		t.Fatalf("status %s", st)
	}
	if got := e.read("topics/02-http/answers/v1/q02-explain-context.md"); string(got) != string(mine) {
		t.Error("existing answer was changed")
	}
	for _, rel := range []string{"topics/02-http/answers/v1/q01-hello-handler.go", "topics/02-http/exercises/v1/manifest.json", "topics/02-http/.internal/rubric-v1.json"} {
		if _, err := e.root.Stat(rel); err == nil {
			t.Errorf("%s left behind", rel)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM files WHERE kind != 'lesson'`); n != 0 {
		t.Errorf("file rows = %d", n)
	}
}

func TestBuildRejectsSmuggledHeading(t *testing.T) {
	ex := exercise("A", "a", ".go", 100)
	ex["statement_markdown"] = "text\n\n## [q02] fake\n"
	_, err := exercises.Build(output(ex), exercises.Meta{StableKey: key, TopicTitle: "T", Version: 1, CreatedAt: "2026-11-01T00:00:00Z",
		Generator: schema.ManifestGenerator{Adapter: "fake", Skill: "s", SkillVersion: "1"}, AllowedExts: []string{".go"}, CountMin: 1, CountMax: 5})
	if !errors.Is(err, ai.ErrInvalidOutput) || !strings.Contains(err.Error(), "headings") {
		t.Fatalf("err = %v", err)
	}
}

// Rule 2 of TDD §5.1: each manifest id appears exactly once, in order, as "## [qNN] <title>".
func TestCheckHeadings(t *testing.T) {
	m := &schema.Manifest{Exercises: []schema.ManifestExercise{{ID: "q01", Title: "A b"}, {ID: "q02", Title: "C"}}}
	cases := map[string]string{
		"ok":        "# T\n\n## [q01] A b\n\nx\n\n## [q02] C\n\ny\n",
		"ok crlf":   "# T\r\n\r\n## [q01] A b\r\n\r\nx\r\n\r\n## [q02] C\r\n",
		"missing":   "# T\n\n## [q01] A b\n\nx\n",
		"duplicate": "## [q01] A b\n\n## [q01] A b\n\n## [q02] C\n",
		"swapped":   "## [q02] C\n\n## [q01] A b\n",
		"title":     "## [q01] A\n\n## [q02] C\n",
		"no space":  "## [q01]A b\n\n## [q02] C\n",
	}
	for name, md := range cases {
		err := exercises.CheckHeadings([]byte(md), m)
		if wantOK := strings.HasPrefix(name, "ok"); (err == nil) != wantOK {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// T4.6: an external topic the AI forgot in the rubric is mirrored as do_not_penalize, in one run (no retry).
func TestExternalKnowledgeMirroredInRubric(t *testing.T) {
	e := setup(t)
	ex := exercise("TLS client", "tls", ".go", 100)
	ex["external_knowledge"] = []map[string]string{{"topic": "X.509", "note": "certificate basics"}, {"topic": "DNS", "note": "lookup"}}
	ex["rubric"].(map[string]any)["out_of_scope_knowledge"] = []map[string]string{{"topic": "dns", "handling": "do_not_penalize"}}
	if st, code := e.run(2, output(ex, exercise("B", "b", ".go", 100), exercise("C", "c", ".go", 100)), `{}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	if n := len(e.ad.Calls()); n != 1 {
		t.Errorf("adapter runs = %d, want 1", n)
	}
	var r schema.Rubric
	_ = json.Unmarshal(e.read("topics/02-http/.internal/rubric-v1.json"), &r)
	got := r.Exercises[0].OutOfScopeKnowledge
	if len(got) != 2 || got[0].Topic != "dns" || got[1].Topic != "X.509" || got[1].Handling != "do_not_penalize" {
		t.Errorf("out_of_scope_knowledge = %+v", got)
	}
	if n := e.count(`SELECT COUNT(*) FROM exercises WHERE ex_id = 'q01' AND external_deps LIKE '%X.509%'`); n != 1 {
		t.Error("external_deps not stored")
	}
}

// CR-30: five AI out-of-scope topics plus five other external topics must not overflow the
// rubric's cap of 5; the mirrored external topics win.
func TestOutOfScopeMergeStaysUnderCap(t *testing.T) {
	e := setup(t)
	ex := exercise("TLS client", "tls", ".go", 100)
	var ext, oos []map[string]string
	for _, s := range []string{"v", "w", "x", "y", "z"} {
		ext = append(ext, map[string]string{"topic": s, "note": "n"})
	}
	for _, s := range []string{"a", "b", "c", "d", "e"} {
		oos = append(oos, map[string]string{"topic": s, "handling": "do_not_penalize"})
	}
	ex["external_knowledge"] = ext
	ex["rubric"].(map[string]any)["out_of_scope_knowledge"] = oos
	if st, code := e.run(2, output(ex, exercise("B", "b", ".go", 100), exercise("C", "c", ".go", 100)), `{}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	var r schema.Rubric
	_ = json.Unmarshal(e.read("topics/02-http/.internal/rubric-v1.json"), &r)
	var got []string
	for _, o := range r.Exercises[0].OutOfScopeKnowledge {
		got = append(got, o.Topic)
	}
	if strings.Join(got, ",") != "v,w,x,y,z" {
		t.Errorf("out_of_scope_knowledge = %v", got)
	}
}

// B5: criterion ids are the app's (c1..cN), like qNN; a real agy reply with "crit-1-…" ids must
// be accepted on the first try instead of costing a retry.
func TestBuildAssignsCriterionIDs(t *testing.T) {
	raw, err := os.ReadFile("testdata/agy-crit-ids.json") // real agy 1.5.3 output from the T7.0 run
	if err != nil {
		t.Fatal(err)
	}
	set, err := exercises.Build(raw, exercises.Meta{StableKey: key, TopicTitle: "T", Version: 1, CreatedAt: "2026-11-01T00:00:00Z",
		Generator: schema.ManifestGenerator{Adapter: "fake", Skill: "s", SkillVersion: "1"}, AllowedExts: []string{".go", ".md"}, CountMin: 1, CountMax: 5})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, ex := range set.Rubric.Exercises {
		for k, c := range ex.Criteria {
			if want := fmt.Sprintf("c%d", k+1); c.ID != want {
				t.Fatalf("%s criterion %d id = %q, want %q", ex.ID, k, c.ID, want)
			}
		}
	}
	if !bytes.Contains(set.RubricJSON, []byte(`"id": "c4"`)) || bytes.Contains(set.RubricJSON, []byte("crit-")) {
		t.Fatal("rubric.json does not carry the app's criterion ids")
	}
}

// withSource gives topic 2 a chapter source.md the way roadmaps.Confirm records it (TDD §12.6).
func withSource(t *testing.T, db *store.DB, root *fsx.Root, text string) string {
	t.Helper()
	rel := "topics/02-http/source.md"
	if err := root.MkdirAll("topics/02-http", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteNew(rel, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	sha := fsx.HashString(text)
	if _, err := db.Writer().Exec(`INSERT INTO files (id, topic_id, kind, owner_type, owner_id, rel_path, sha256, size_bytes, observed_sha256)
		VALUES (99, 2, 'source', 'topic', 2, ?, ?, ?, ?)`, rel, sha, len(text), sha); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Writer().Exec(`UPDATE topics SET source_file_id = 99, source_sha256 = ? WHERE id = 2`, sha); err != nil {
		t.Fatal(err)
	}
	return rel
}

func TestChapterSourceErrors(t *testing.T) {
	for _, tc := range []struct{ name, text, code string }{
		{"at limit", strings.Repeat("a", 64), ""},
		{"too large", strings.Repeat("a", 65), "source_too_large"},
		{"missing", "", "source_missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t)
			rel := withSource(t, e.db, e.root, tc.text)
			if tc.code == "source_missing" {
				if err := e.root.Remove(rel); err != nil {
					t.Fatal(err)
				}
			}
			st, code := e.run(2, good(), `{}`)
			if tc.code == "" {
				if st != "succeeded" {
					t.Fatalf("status %s (%s)", st, code)
				}
				return
			}
			if st != "failed" || code != tc.code || len(e.ad.Calls()) != 0 {
				t.Errorf("status %s code %s calls %d, want failed %s and no AI call", st, code, len(e.ad.Calls()), tc.code)
			}
		})
	}
}

// CR-33: a panic inside the commit transaction is undone in-process; no restart needed.
func TestPanicInTxLeavesNoFiles(t *testing.T) {
	e := setup(t)
	exercises.SetInCommitTx(t, func() { panic("boom") })
	if st, _ := e.run(2, good(), `{}`); st != "failed" {
		t.Fatalf("status %s, want failed", st)
	}
	for _, rel := range []string{"topics/02-http/exercises/v1/manifest.json", "topics/02-http/.internal/rubric-v1.json", "topics/02-http/answers/v1/q01-hello-handler.go"} {
		if e.root.Exists(rel) {
			t.Errorf("orphan %s left behind", rel)
		}
	}
}

// CR-03: a crash between the file writes and the transaction leaves orphan files; the next start
// removes them and the next job writes the same v1.
func TestCrashBeforeTxRecovers(t *testing.T) {
	e := setup(t)
	exercises.SetBeforeCommitTx(t, func() { panic("crash") })
	if st, _ := e.run(2, good(), `{}`); st != "failed" {
		t.Fatalf("crashed job: %s", st)
	}
	exercises.SetBeforeCommitTx(t, func() {})
	set := "topics/02-http/exercises/v1/manifest.json"
	if !e.root.Exists(set) {
		t.Fatal("crash left no files (test setup)")
	}
	if _, err := e.runner.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{set, "topics/02-http/.internal/rubric-v1.json", "topics/02-http/answers/v1/q01-hello-handler.go"} {
		if e.root.Exists(rel) {
			t.Errorf("orphan %s not removed", rel)
		}
	}
	if st, code := e.run(2, good(), `{}`); st != "succeeded" {
		t.Fatalf("next job: %s (%s)", st, code)
	}
	if n := e.count(`SELECT COUNT(*) FROM exercise_sets WHERE topic_id = 2 AND version = 1 AND is_current = 1`); n != 1 {
		t.Error("next job did not record v1")
	}
}

// T12.4: the hidden go test is kept in the rubric for a .go answer and dropped for any other.
func TestBuildKeepsGoTestOnlyForGo(t *testing.T) {
	raw, err := os.ReadFile("testdata/agy-crit-ids.json")
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	for _, x := range out["exercises"].([]any) {
		x.(map[string]any)["rubric"].(map[string]any)["go_test"] = "  package main\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n"
	}
	raw, _ = json.Marshal(out)
	set, err := exercises.Build(raw, exercises.Meta{StableKey: key, TopicTitle: "T", Version: 1, CreatedAt: "2026-11-01T00:00:00Z",
		Generator: schema.ManifestGenerator{Adapter: "fake", Skill: "s", SkillVersion: "1"}, AllowedExts: []string{".go", ".md"}, CountMin: 1, CountMax: 5})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var goSeen, otherSeen bool
	for i, ex := range set.Rubric.Exercises {
		isGo := set.Manifest.Exercises[i].Answer.Ext == ".go"
		goSeen, otherSeen = goSeen || isGo, otherSeen || !isGo
		if isGo != (ex.GoTest != "") || (isGo && !strings.HasPrefix(ex.GoTest, "package main")) {
			t.Errorf("%s (%s): go_test = %q", ex.ID, set.Manifest.Exercises[i].Answer.Ext, ex.GoTest)
		}
	}
	if !goSeen || !otherSeen {
		t.Fatal("fixture needs both a .go and a non-.go exercise")
	}
}

// attempt records attempt no on topic 2's current set; items maps an exercise's ord to "status score error_types".
func (e *env) attempt(no int, items map[int]string) {
	e.t.Helper()
	var setID int64
	if err := e.db.Writer().QueryRow(`SELECT id FROM exercise_sets WHERE topic_id = 2 AND is_current = 1`).Scan(&setID); err != nil {
		e.t.Fatal(err)
	}
	res, err := e.db.Writer().Exec(`INSERT INTO files (topic_id, rel_path, kind, sha256, size_bytes) VALUES (2, ?, 'result', 's', 1)`, fmt.Sprintf("r%d-%d", setID, no))
	if err != nil {
		e.t.Fatal(err)
	}
	f, _ := res.LastInsertId()
	res, err = e.db.Writer().Exec(`INSERT INTO attempts (set_id, attempt_no, mode, rubric_version, started_at, finished_at, topic_score,
		answered_count, total_count, is_partial, result_file, summary_file) VALUES (?, ?, 'full', 1, 's', 'f', 50, 1, 1, 0, ?, ?)`, setID, no, f, f)
	if err != nil {
		e.t.Fatal(err)
	}
	a, _ := res.LastInsertId()
	for ord, it := range items {
		var status, errTypes string
		var score int
		fmt.Sscanf(it, "%s %d %s", &status, &score, &errTypes)
		if _, err := e.db.Writer().Exec(`INSERT INTO attempt_items (attempt_id, exercise_id, status, score, error_types)
			SELECT ?, id, ?, ?, ? FROM exercises WHERE set_id = ? AND ord = ?`, a, status, score, errTypes, setID, ord); err != nil {
			e.t.Fatal(err)
		}
	}
}

// T17.1: only the latest attempt counts; error types most frequent first, weak items lowest score first,
// both capped at 5; the threshold is strict and unanswered items are not weak.
func TestWeaknesses(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if f, ok, err := exercises.Weaknesses(ctx, e.db.Reader(), 2, 70); err != nil || ok || f.ErrorTypes == nil || f.Weak == nil {
		t.Fatalf("no set: %+v %v %v", f, ok, err)
	}
	var ex []map[string]any
	for i := 1; i <= 7; i++ {
		ex = append(ex, exercise(fmt.Sprintf("Ex %d", i), fmt.Sprintf("ex-%d", i), "go", 100))
	}
	if st, code := e.run(2, output(ex...), `{"count":7}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	if _, ok, err := exercises.Weaknesses(ctx, e.db.Reader(), 2, 70); err != nil || ok {
		t.Fatalf("set without attempt: ok=%v err=%v", ok, err)
	}
	e.attempt(1, map[int]string{1: `evaluated 10 ["old"]`})
	e.attempt(2, map[int]string{
		1: `evaluated 69 ["b","a"]`, 2: `evaluated 70 ["a","c"]`, 3: `evaluated 0 ["a","b"]`, 4: `unanswered 0 []`,
		5: `evaluated 30 ["d","e","f"]`, 6: `carried_over 50 []`, 7: `evaluated 20 []`,
	})
	f, ok, err := exercises.Weaknesses(ctx, e.db.Reader(), 2, 70)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if got := strings.Join(f.ErrorTypes, ","); got != "a,b,c,d,e" {
		t.Errorf("error types = %s", got)
	}
	var weak []string
	for _, w := range f.Weak {
		weak = append(weak, fmt.Sprintf("%s:%d", w.Title, w.Score))
	}
	if got := strings.Join(weak, ","); got != "Ex 3:0,Ex 7:20,Ex 5:30,Ex 6:50,Ex 1:69" {
		t.Errorf("weak = %s", got)
	}
}

// T17.1: a topic never attempted gets today's task.json; after an attempt the next set's task.json has focus.
func TestTaskFocus(t *testing.T) {
	e := setup(t)
	if st, code := e.run(2, good(), `{}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	task := func() map[string]json.RawMessage {
		in := e.ad.Inputs()
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(in[len(in)-1]["task.json"]), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	if m := task(); m["focus"] != nil || m["topic"] == nil {
		t.Errorf("first task.json = %v, want no focus", m)
	}
	e.attempt(1, map[int]string{1: `evaluated 40 ["nil-map"]`, 2: `evaluated 90 []`})
	if st, code := e.run(2, good(), `{"confirm_new_version":true}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	var got bytes.Buffer
	if err := json.Compact(&got, task()["focus"]); err != nil || got.String() != `{"error_types":["nil-map"],"weak_exercises":[{"title":"Hello handler","score":40}]}` {
		t.Errorf("focus = %s (%v)", got.String(), err)
	}
}

// T17.4: hints reach the rubric only, never exercises.md or manifest.json; over 3 or over 500 runes is invalid output.
func TestHintsOnlyInRubric(t *testing.T) {
	e := setup(t)
	a := exercise("Hello handler", "hello", ".go", 100)
	a["hints"] = []string{"HINT-general", "  ", "HINT-specific"}
	b := exercise("Explain context", "explain-context", ".md", 100)
	if st, code := e.run(2, output(a, b, exercise("Third", "third", ".go", 100)), `{}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	rb := e.read("topics/02-http/.internal/rubric-v1.json")
	if err := schema.ValidateRubric(rb); err != nil {
		t.Fatal(err)
	}
	var r schema.Rubric
	_ = json.Unmarshal(rb, &r)
	if got := r.Exercises[0].Hints; len(got) != 2 || got[0] != "HINT-general" || got[1] != "HINT-specific" {
		t.Errorf("q01 hints = %q", got)
	}
	if r.Exercises[1].Hints != nil || strings.Contains(string(rb), `"hints":[]`) {
		t.Errorf("q02 without hints wrote %q", r.Exercises[1].Hints)
	}
	for _, f := range []string{"topics/02-http/exercises/v1/exercises.md", "topics/02-http/exercises/v1/manifest.json"} {
		if strings.Contains(string(e.read(f)), "HINT-") {
			t.Errorf("%s leaks a hint", f)
		}
	}

	meta := exercises.Meta{StableKey: key, TopicTitle: "T", Version: 1, CreatedAt: "2026-11-01T00:00:00Z",
		Generator: schema.ManifestGenerator{Adapter: "fake", Skill: "s", SkillVersion: "1"}, AllowedExts: []string{".go"}, CountMin: 1, CountMax: 5}
	for name, hs := range map[string][]string{"four": {"a", "b", "c", "d"}, "long": {strings.Repeat("ب", 501)}} {
		x := exercise("X", "x", ".go", 100)
		x["hints"] = hs
		if _, err := exercises.Build(output(x), meta); !errors.Is(err, ai.ErrInvalidOutput) {
			t.Errorf("%s: err = %v, want ErrInvalidOutput", name, err)
		}
	}
	x := exercise("X", "x", ".go", 100)
	x["hints"] = []string{strings.Repeat("ب", 500), "b", "c"}
	if _, err := exercises.Build(output(x), meta); err != nil {
		t.Errorf("3 hints of 500 runes: %v", err)
	}
}

// T21.2: titles the user flagged broken reach focus.avoid, even before any attempt.
func TestWeaknessesAvoidFlagged(t *testing.T) {
	e := setup(t)
	if st, code := e.run(2, good(), `{}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	if _, err := e.db.Writer().Exec(`INSERT INTO exercise_flags (exercise_id, reason) SELECT id, 'x' FROM exercises WHERE ex_id = 'q02'`); err != nil {
		t.Fatal(err)
	}
	f, ok, err := exercises.Weaknesses(context.Background(), e.db.Reader(), 2, 70)
	if err != nil || !ok || len(f.Avoid) != 1 || f.Weak == nil {
		t.Fatalf("%+v %v %v", f, ok, err)
	}
	var title string
	_ = e.db.Reader().QueryRow(`SELECT title FROM exercises WHERE ex_id = 'q02'`).Scan(&title)
	if f.Avoid[0] != title {
		t.Errorf("avoid %q, want %q", f.Avoid[0], title)
	}
}

// T21.4: a mixed set reads the sub-topics' lessons, needs two of them, and Go shuffles the AI's order.
func TestMixedSet(t *testing.T) {
	e := setup(t)
	for _, q := range []string{
		`INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name, status) VALUES
			(4, 1, 'cccccccccccccccc', 'Web', 'web', 1, 'web', '01-web', 'created')`,
		`UPDATE topics SET parent_id = 4 WHERE id IN (2, 3)`,
	} {
		if _, err := e.db.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	mixed := func(titles ...string) json.RawMessage {
		var ex []map[string]any
		for i, st := range titles {
			x := exercise(fmt.Sprintf("Ex %d", i+1), fmt.Sprintf("ex-%d", i+1), ".go", 100)
			x["source_topic"] = st
			ex = append(ex, x)
		}
		return output(ex...)
	}
	if st, _ := e.run(4, mixed("HTTP", "Routing"), `{"mixed":true}`); st != "failed" {
		t.Fatalf("one sub-topic lesson: status %s, want failed", st)
	}
	var msg string
	if err := e.db.Writer().QueryRow(`SELECT error_message FROM jobs WHERE id = 1`).Scan(&msg); err != nil || !strings.Contains(msg, "two sub-topics") {
		t.Errorf("error_message = %q (%v)", msg, err)
	}
	if n := len(e.ad.Calls()); n != 0 {
		t.Errorf("adapter ran %d times", n)
	}

	if err := e.root.MkdirAll("topics/03-routing/lesson", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := e.root.WriteNew("topics/03-routing/lesson/lesson.md", []byte("routing body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO files (id, topic_id, kind, owner_type, owner_id, rel_path, sha256, size_bytes) VALUES
			(2, 3, 'lesson', 'lesson_version', 2, 'topics/03-routing/lesson/lesson.md', 'x', 1)`,
		`INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current) VALUES (2, 3, 1, 2, '[]', 1)`,
	} {
		if _, err := e.db.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if st, code := e.run(4, mixed("HTTP", "Routing", "HTTP", "Routing"), `{"mixed":true,"count":4}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	if n := e.count(`SELECT COUNT(*) FROM topics WHERE id = 4 AND status = 'exercises_ready'`); n != 1 {
		t.Error("chapter with a mixed set and no lesson: status not exercises_ready")
	}
	in := e.ad.Inputs()[0]
	if l := in["lesson.md"]; !strings.Contains(l, "# HTTP\n") || !strings.Contains(l, "# Routing\n\nrouting body") {
		t.Errorf("lesson.md = %q", l)
	}
	if !strings.Contains(in["task.json"], `"mixed_subtopics": [`) {
		t.Errorf("task.json = %s", in["task.json"])
	}
	var m schema.Manifest
	if err := json.Unmarshal(e.read("topics/01-web/exercises/v1/manifest.json"), &m); err != nil {
		t.Fatal(err)
	}
	var order []string
	for i, x := range m.Exercises {
		if x.ID != fmt.Sprintf("q%02d", i+1) || x.SourceTopic == "" || !strings.HasSuffix(x.Answer.FileName, x.Answer.Slug+".go") {
			t.Errorf("exercise %d = %+v", i, x)
		}
		order = append(order, x.Title)
	}
	if got := strings.Join(order, ","); got == "Ex 1,Ex 2,Ex 3,Ex 4" {
		t.Errorf("order not shuffled: %s", got)
	}
}

func TestBuildMixedChecksSourceTopic(t *testing.T) {
	meta := exercises.Meta{StableKey: key, TopicTitle: "Web", Version: 1, AllowedExts: []string{".go", ".md"}, CountMin: 1, CountMax: 30,
		Subtopics: []string{"HTTP", "Routing"}, Seed: 1}
	ex := func(st string) map[string]any {
		x := exercise("T "+st, "t", ".go", 100)
		x["source_topic"] = st
		return x
	}
	for name, out := range map[string]json.RawMessage{
		"unknown":   output(ex("HTTP"), ex("TLS")),
		"one topic": output(ex("HTTP"), ex("HTTP")),
	} {
		if _, err := exercises.Build(out, meta); !errors.Is(err, ai.ErrInvalidOutput) {
			t.Errorf("%s: err = %v, want ErrInvalidOutput", name, err)
		}
	}
	meta.Subtopics = nil // a normal set drops source_topic
	set, err := exercises.Build(output(ex("HTTP")), meta)
	if err != nil || set.Manifest.Exercises[0].SourceTopic != "" {
		t.Errorf("normal set: err %v, source_topic %q", err, set.Manifest.Exercises[0].SourceTopic)
	}
}

// CR-83: the requested count is checked; a wrong one is retried once with the reason, then fails with both numbers.
func TestRequestedCount(t *testing.T) {
	e := setup(t)
	ten := func(n int) json.RawMessage {
		var ex []map[string]any
		for i := 1; i <= n; i++ {
			ex = append(ex, exercise(fmt.Sprintf("Ex %d", i), fmt.Sprintf("ex-%d", i), ".go", 100))
		}
		return output(ex...)
	}
	e.ad.Scenario = fake.InvalidThenValid // first call is invalid, the retry returns Output
	if st, code := e.run(2, ten(10), `{"count":10}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	if n := e.count(`SELECT COUNT(*) FROM exercises`); n != 10 {
		t.Errorf("set has %d exercises, want 10", n)
	}

	e.ad.Scenario = fake.OK
	meta := exercises.Meta{StableKey: key, TopicTitle: "T", Version: 1, CreatedAt: "2026-11-01T00:00:00Z",
		Generator: schema.ManifestGenerator{Adapter: "fake", Skill: "s", SkillVersion: "1"}, AllowedExts: []string{".go"}, CountMin: 1, CountMax: 12, Count: 10}
	_, err := exercises.Build(ten(6), meta)
	if !errors.Is(err, ai.ErrInvalidOutput) || !strings.Contains(err.Error(), "10") || !strings.Contains(err.Error(), "6") {
		t.Errorf("wrong count: %v, want ErrInvalidOutput naming 10 and 6", err)
	}
	if st, code := e.run(2, ten(6), `{"count":10,"confirm_new_version":true}`); st != "failed" || code != ai.Code(ai.ErrInvalidOutput) {
		t.Errorf("wrong count twice: %s %s", st, code)
	}
	if n := e.count(`SELECT COUNT(*) FROM exercises`); n != 10 {
		t.Errorf("a failed job left exercises behind: %d", n)
	}
}

// T22.10: a hidden test that its own reference answer fails is retried with the reason, then fails with no files;
// "skipped" (nothing could be judged) never rejects.
func TestReferenceMustPassItsTest(t *testing.T) {
	withTest := func() json.RawMessage {
		ex := exercise("A", "a", ".go", 100)
		ex["rubric"].(map[string]any)["go_test"] = "package main\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n"
		return output(ex, exercise("B", "b", ".md", 100), exercise("C", "c", ".md", 100))
	}
	for status, wantJob := range map[string]string{"failed": "failed", "skipped": "succeeded"} {
		e := setup(t)
		e.svc.CheckGoTest = func(_ context.Context, _ string, _, _ []byte) schema.Compile {
			return schema.Compile{Status: status, Output: "FAIL: TestX"}
		}
		e.ad.Scenario = fake.OK
		if st, _ := e.run(2, withTest(), `{}`); st != wantJob {
			t.Errorf("%s: job %s, want %s", status, st, wantJob)
		}
		if status == "failed" {
			if calls := e.ad.Calls(); len(calls) != 2 || !strings.Contains(calls[1], "FAIL: TestX") {
				t.Errorf("retry prompts: %q", calls)
			}
			if _, err := e.root.Stat("topics/02-http/exercises"); err == nil {
				t.Error("exercises written for a rejected set")
			}
		}
	}
}
