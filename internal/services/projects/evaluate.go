package projects

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/jobs"
	"learninghub/internal/schema"
	"learninghub/internal/scoring"
	"learninghub/internal/services/evaluation"
)

const (
	evalSkill = "project-evaluator"
	// The learner may grow the project past what the AI wrote, within reason for one prompt.
	maxLearnerFiles = 64
	maxLearnerBytes = 256 << 10
)

// ErrNoProject is a project_evaluate job on a topic (or version) without a chapter project.
var ErrNoProject = fmt.Errorf("%w: %s", domain.ErrInvalidState, NoProjectText)

// NoProjectText ends up in jobs.error_message; the UI translates it (CR-92).
const NoProjectText = "این موضوع پروژه فصل ندارد"

// EvalParams is jobs.params for a project_evaluate job; Version 0 is the latest project.
type EvalParams struct {
	Version int `json:"version,omitempty"`
}

// ReportRel is the immutable report of one grading of project version v.
func ReportRel(dir string, v, attempt int) string {
	return path.Join("topics", dir, "reports", fmt.Sprintf("project-v%d", v), fmt.Sprintf("attempt-%d.json", attempt))
}

// Report is reports/project-vN/attempt-K.json (T19.3). Tested false: the tests did not run and the
// score is the AI's alone ("no tests"); TestsPassed and TestsTotal are then 0.
type Report struct {
	Version       int                     `json:"version"`
	Attempt       int                     `json:"attempt"`
	Score         int                     `json:"score"`
	Tested        bool                    `json:"tested"`
	TestsPassed   int                     `json:"tests_passed"`
	TestsTotal    int                     `json:"tests_total"`
	Tests         []evaluation.TestResult `json:"tests"`
	TestsSkip     string                  `json:"tests_skip,omitempty"`
	TestsOutput   string                  `json:"tests_output,omitempty"`
	Criteria      []ReportCriterion       `json:"criteria"`
	Errors        []json.RawMessage       `json:"errors"`
	Strengths     []string                `json:"strengths"`
	TeachingNotes string                  `json:"teaching_notes_markdown"`
}

type ReportCriterion struct {
	ID      string `json:"criterion_id"`
	Awarded int    `json:"awarded"`
	Max     int    `json:"max"`
	Comment string `json:"comment"`
}

// Evaluate is the jobs.Handler for domain.JobKindProjectEvaluate (TDD §16.7 item 4): the reference
// tests from .internal/ run against the learner's code (60%), the AI grades the criteria (40%), and
// the report is written once with WriteNew.
func (s *Service) Evaluate(ctx context.Context, j jobs.Job) error {
	var p EvalParams
	if err := json.Unmarshal(j.Params, &p); err != nil {
		return fmt.Errorf("%w: params: %v", domain.ErrInvalidInput, err)
	}
	db := s.DB.Writer()
	_, _ = db.ExecContext(ctx, `UPDATE jobs SET phase = 'prepare' WHERE id = ?`, j.ID)
	var pid int64
	var version, attempt int
	var title, dir, specRel string
	err := db.QueryRowContext(ctx, `SELECT p.id, p.version, t.title, t.dir_name, f.rel_path,
		COALESCE((SELECT MAX(attempt) FROM project_evaluations WHERE project_id = p.id), 0) + 1
		FROM projects p JOIN topics t ON t.id = p.topic_id JOIN files f ON f.id = p.spec_file
		WHERE p.topic_id = ? AND (? = 0 OR p.version = ?) ORDER BY p.version DESC LIMIT 1`,
		j.TopicID, p.Version, p.Version).Scan(&pid, &version, &title, &dir, &specRel, &attempt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoProject
	}
	if err != nil {
		return err
	}
	b, err := s.Root.ReadFile(specRel)
	if err != nil {
		return fmt.Errorf("reading %s: %w", specRel, err)
	}
	// Validated again: .internal/ is on disk, and its tests are what runs.
	spec, err := schema.ValidateAIProjectOutput(b)
	if err != nil {
		return fmt.Errorf("%w: %s: %v", domain.ErrInvalidState, specRel, err)
	}
	learner, err := s.learnerFiles(ProjectRel(dir, version))
	if err != nil {
		return err
	}

	run := evaluation.ProjectRun{Skip: "evaluation.run_tests is off"}
	if s.RunTests {
		_, _ = db.ExecContext(ctx, `UPDATE jobs SET phase = 'tests' WHERE id = ?`, j.ID)
		tests := map[string][]byte{}
		for _, t := range spec.Tests {
			tests[t.Path] = []byte(t.Content)
		}
		run = evaluation.ProjectTests(ctx, s.Root, fmt.Sprintf("project-%d", j.ID), []byte(GoMod), learner, tests, cmp.Or(s.TestTimeout, time.Minute))
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	in, err := s.input(j.ID, ai.TaskProjectEvaluate, evalSkill, "ai-project-evaluation-output.schema.json")
	if err != nil {
		return err
	}
	type status struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	results := make([]status, len(run.Tests))
	for i, t := range run.Tests {
		results[i] = status{t.Name, cmp.Or(t.Status, "not_run")}
	}
	answer := []schema.ProjectFile{}
	for _, f := range slices.Sorted(maps.Keys(learner)) {
		if !strings.HasSuffix(f, "_test.go") {
			answer = append(answer, schema.ProjectFile{Path: f, Content: string(learner[f])})
		}
	}
	for name, v := range map[string]any{
		"task.json":   map[string]any{"topic": title, "language": s.Language, "brief": spec.Brief, "tests": results, "tests_run": run.Skip == "", "tests_output": run.Output},
		"rubric.json": map[string]any{"criteria": spec.Criteria},
		"answer.json": answer,
	} {
		if in.Files[name], err = json.MarshalIndent(v, "", "  "); err != nil {
			return err
		}
	}
	var grade schema.ProjectEvaluation
	if err := s.ask(ctx, j.ID, in, func(raw json.RawMessage) (err error) {
		grade, err = schema.ValidateAIProjectEvaluation(raw, spec.Criteria)
		return err
	}); err != nil {
		return err
	}

	r := Report{Version: version, Attempt: attempt, Tests: run.Tests, TestsSkip: run.Skip, TestsOutput: run.Output,
		Errors: grade.Errors, Strengths: grade.Strengths, TeachingNotes: grade.TeachingNotes}
	maxOf := map[string]int{}
	for _, c := range spec.Criteria {
		maxOf[c.ID] = c.MaxPoints
	}
	scores := make([]schema.CriteriaScore, len(grade.CriteriaScores))
	for i, c := range grade.CriteriaScores {
		scores[i] = schema.CriteriaScore{CriterionID: c.CriterionID, Awarded: c.Awarded, Max: maxOf[c.CriterionID]}
		r.Criteria = append(r.Criteria, ReportCriterion{c.CriterionID, c.Awarded, maxOf[c.CriterionID], c.Comment})
	}
	if run.Skip == "" {
		r.TestsPassed, r.TestsTotal = run.Passed, len(run.Tests)
	}
	r.Score, r.Tested = scoring.ProjectScore(r.TestsPassed, r.TestsTotal, scores)
	return j.Commit(ctx, func(ctx context.Context) error { return s.commitReport(ctx, j, pid, dir, r) })
}

// learnerFiles reads every .go file under the project folder (hidden folders skipped), keyed by its
// path inside the project.
func (s *Service) learnerFiles(rel string) (map[string][]byte, error) {
	files, size := map[string][]byte{}, 0
	err := fs.WalkDir(s.Root.FS(), rel, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && p != rel && strings.HasPrefix(d.Name(), "."):
			return fs.SkipDir
		case !d.Type().IsRegular() || !strings.HasSuffix(p, ".go"):
			return nil
		}
		b, err := s.Root.ReadFile(p)
		if err != nil {
			return err
		}
		if size += len(b); size > maxLearnerBytes || len(files) >= maxLearnerFiles {
			return fmt.Errorf("%w: پوشه پروژه بیش از %d فایل یا %d KiB کد Go دارد", domain.ErrInvalidInput, maxLearnerFiles, maxLearnerBytes>>10)
		}
		files[strings.TrimPrefix(p, rel+"/")] = b
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: پوشه %s نیست", domain.ErrInvalidState, rel)
	}
	return files, err
}

// commitReport writes the report with WriteNew, then records it in one transaction; a failure removes it.
func (s *Service) commitReport(ctx context.Context, j jobs.Job, pid int64, dir string, r Report) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	rel := ReportRel(dir, r.Version, r.Attempt)
	jb, _ := json.Marshal([]map[string]string{{"rel_path": rel, "sha256": fsx.HashBytes(b)}})
	if _, err := s.DB.Writer().ExecContext(ctx, `UPDATE jobs SET phase = 'commit', commit_journal = ? WHERE id = ?`, string(jb), j.ID); err != nil {
		return err
	}
	if err := s.Root.MkdirAll(path.Dir(rel), 0o755); err != nil {
		return err
	}
	if err := s.Root.WriteNew(rel, b, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", rel, err)
	}
	committed := false
	defer func() { // also on a panic inside the transaction (CR-33)
		if !committed {
			_ = s.Root.Remove(rel)
		}
	}()
	var passed, total any // NULL when the tests did not run
	if r.Tested {
		passed, total = r.TestsPassed, r.TestsTotal
	}
	err = s.DB.WithTx(ctx, func(tx *sql.Tx) error {
		sha := fsx.HashBytes(b)
		res, err := tx.ExecContext(ctx, `INSERT INTO files (topic_id, kind, owner_type, rel_path, sha256, size_bytes, immutable, observed_sha256)
			VALUES (?, 'report', 'project_evaluation', ?, ?, ?, 1, ?)`, j.TopicID, rel, sha, len(b), sha)
		if err != nil {
			return err
		}
		fid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		res, err = tx.ExecContext(ctx, `INSERT INTO project_evaluations (project_id, attempt, score, tests_passed, tests_total, report_file, job_id)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, pid, r.Attempt, r.Score, passed, total, fid, j.ID)
		if err != nil {
			return err
		}
		eid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE files SET owner_id = ? WHERE id = ?`, eid, fid); err != nil {
			return err
		}
		ref, _ := json.Marshal(map[string]any{"project_evaluation_id": eid, "score": r.Score, "tested": r.Tested})
		_, err = tx.ExecContext(ctx, `UPDATE jobs SET result_ref = ? WHERE id = ?`, string(ref), j.ID)
		return err
	})
	committed = err == nil
	return err
}
