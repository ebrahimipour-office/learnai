// Package projects is the end-of-chapter project job handler (T19.2, TDD §16.7): the AI returns a brief,
// starter files, visible tests and criteria as JSON; this package writes go.mod and every file into
// topics/<dir>/answers/vN/project/, keeps the reference copy (tests and criteria) in
// topics/<dir>/.internal/project-vN.json, and records it all. A new version is a fresh copy; nothing is overwritten.
package projects

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/ai/prompt"
	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/jobs"
	"learninghub/internal/schema"
	"learninghub/internal/services/evaluation"
	"learninghub/internal/store"
	"learninghub/skills"
)

const skillName = "project-generator"

// GoMod is the go.mod the app writes; go 1.23 is the oldest release with every package gosrc allows (iter).
const GoMod = "module project\n\ngo 1.23\n"

// ErrNotChapter refuses a topic that is not a chapter group: a leaf, or any topic of a flat roadmap.
var ErrNotChapter = fmt.Errorf("%w: پروژه فصل فقط برای گروه فصل در نقشه درختی ساخته می‌شود", domain.ErrInvalidState)

type Service struct {
	DB        *store.DB
	Root      *fsx.Root
	Adapter   ai.Adapter
	Model     string
	Language  string
	Timeout   time.Duration // config jobs.timeout_exercises
	Stall     time.Duration // config jobs.stall_timeout
	MaxSource int64         // config limits.max_source_bytes; caps lesson.md and source.md

	RunTests    bool          // config evaluation.run_tests: Evaluate runs the reference tests (T19.3)
	TestTimeout time.Duration // config evaluation.test_timeout; 0 = 60s
}

// ProjectRel is the folder the learner works in; SpecRel is the reference copy used for grading.
func ProjectRel(dir string, v int) string {
	return path.Join("topics", dir, "answers", fmt.Sprintf("v%d", v), "project")
}
func SpecRel(dir string, v int) string {
	return path.Join("topics", dir, ".internal", fmt.Sprintf("project-v%d.json", v))
}

// Handle is the jobs.Handler for domain.JobKindProject.
func (s *Service) Handle(ctx context.Context, j jobs.Job) error {
	db := s.DB.Writer()
	_, _ = db.ExecContext(ctx, `UPDATE jobs SET phase = 'prepare' WHERE id = ?`, j.ID)
	var title, dir, sourceRel, lessonRel string
	var version int
	err := db.QueryRowContext(ctx, `SELECT t.title, t.dir_name, COALESCE(sf.rel_path, ''),
		COALESCE((SELECT f.rel_path FROM lesson_versions lv JOIN files f ON f.id = lv.file_id WHERE lv.topic_id = t.id AND lv.is_current = 1), ''),
		COALESCE((SELECT MAX(version) FROM projects WHERE topic_id = t.id), 0) + 1
		FROM topics t LEFT JOIN files sf ON sf.id = t.source_file_id WHERE t.id = ?`, j.TopicID).Scan(&title, &dir, &sourceRel, &lessonRel, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: topic %d", domain.ErrNotFound, j.TopicID)
	}
	if err != nil {
		return err
	}
	// A chapter is a topic with active sub-records; only the tree rule creates those.
	var subtopics []string
	rows, err := db.QueryContext(ctx, `SELECT title FROM topics WHERE parent_id = ? AND state = 'active' ORDER BY ord`, j.TopicID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return err
		}
		subtopics = append(subtopics, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(subtopics) == 0 {
		return ErrNotChapter
	}

	if version, err = s.freeVersion(dir, version); err != nil {
		return err
	}

	in, err := s.input(j.ID, ai.TaskProject, skillName, "ai-project-output.schema.json")
	if err != nil {
		return err
	}
	if lessonRel != "" {
		if in.Files["lesson.md"], err = prompt.ReadLesson(s.Root, lessonRel, s.MaxSource); err != nil {
			return err
		}
	}
	if sourceRel != "" {
		if in.Files["source.md"], err = prompt.ReadSource(s.Root, sourceRel, s.MaxSource); err != nil {
			return err
		}
	}
	if in.Files["task.json"], err = json.MarshalIndent(map[string]any{"topic": title, "subtopics": subtopics, "language": s.Language,
		"max_files": schema.ProjectMaxFiles, "max_bytes": schema.ProjectMaxBytes}, "", "  "); err != nil {
		return err
	}
	var p schema.Project
	if err := s.ask(ctx, j.ID, in, func(raw json.RawMessage) (err error) {
		if p, err = schema.ValidateAIProjectOutput(raw); err != nil {
			return err
		}
		return s.checkBuilds(ctx, j.ID, p)
	}); err != nil {
		return err
	}
	return j.Commit(ctx, func(ctx context.Context) error { return s.commit(ctx, j, dir, version, p) })
}

// checkBuilds rejects a project whose starter files plus tests do not build. Tests failing on the starter
// code are expected (the learner has not written it yet), so only a build error or a hang counts (T22.10).
func (s *Service) checkBuilds(ctx context.Context, jobID int64, p schema.Project) error {
	if !s.RunTests {
		return nil
	}
	starter, tests := map[string][]byte{}, map[string][]byte{}
	for _, f := range p.Files {
		starter[f.Path] = []byte(f.Content)
	}
	for _, f := range p.Tests {
		tests[f.Path] = []byte(f.Content)
	}
	r := evaluation.ProjectTests(ctx, s.Root, fmt.Sprintf("project-gen-%d", jobID), []byte(GoMod), starter, tests, cmp.Or(s.TestTimeout, time.Minute))
	if r.Skip == "" && r.Output != "" {
		return fmt.Errorf("the starter files and tests do not build or finish:\n%s", r.Output)
	}
	return ctx.Err()
}

// freeVersion raises v above every project version on disk: hub rebuild keeps the files but not the rows (CR-78).
func (s *Service) freeVersion(dir string, v int) (int, error) {
	for _, p := range []struct{ glob, format string }{
		{path.Join("topics", dir, ".internal", "project-v*.json"), path.Join("topics", dir, ".internal", "project-v%d.json")},
		{path.Join("topics", dir, "answers", "v*", "project"), path.Join("topics", dir, "answers", "v%d", "project")},
	} {
		found, err := fs.Glob(s.Root.FS(), p.glob)
		if err != nil {
			return 0, err
		}
		for _, rel := range found {
			var n int
			if _, err := fmt.Sscanf(rel, p.format, &n); err == nil {
				v = max(v, n+1)
			}
		}
	}
	return v, nil
}

// input reads AGENTS.md, profile.md, the skill and the output schema every AI call of this package sends.
func (s *Service) input(jobID int64, task ai.Task, skill, schemaFile string) (prompt.Input, error) {
	in := prompt.Input{JobID: jobID, Task: task, Files: map[string][]byte{}}
	var err error
	for _, f := range []struct {
		dst *[]byte
		rel string
	}{{&in.Agents, "AGENTS.md"}, {&in.Profile, "profile.md"}, {&in.Skill, skills.SkillRel(skill)}} {
		if *f.dst, err = s.Root.ReadFile(f.rel); err != nil {
			return in, fmt.Errorf("reading %s: %w", f.rel, err)
		}
	}
	in.Schema, err = schema.GetSchemaBytes(schemaFile)
	return in, err
}

// ask runs one AI call with in and records it on the job; check validates the output (one retry on invalid).
func (s *Service) ask(ctx context.Context, jobID int64, in prompt.Input, check func(json.RawMessage) error) error {
	db := s.DB.Writer()
	req, err := (&prompt.Composer{Root: s.Root}).Compose(in)
	if err != nil {
		return err
	}
	model := ai.ModelFor(s.Adapter, s.Model)
	req.Model, req.Timeout, req.StallTimeout = model, s.Timeout, s.Stall
	inputs, _ := json.Marshal(in.Files)
	if _, err := db.ExecContext(ctx, `UPDATE jobs SET phase = 'ai', inputs_fingerprint = ?, adapter = ?, model = ?, skill = ?, skill_version = ? WHERE id = ?`,
		fsx.HashBytes(inputs), s.Adapter.Name(), model, req.Skill.Name, req.Skill.Version, jobID); err != nil {
		return err
	}
	resp, err := ai.WatchValid(ctx, s.Adapter, req, nil, func(raw json.RawMessage) error {
		if err := check(raw); err != nil {
			return fmt.Errorf("%w: %v", ai.ErrInvalidOutput, err)
		}
		return nil
	})
	if resp != nil {
		usage, _ := json.Marshal(resp.Usage)
		if _, uerr := db.ExecContext(context.WithoutCancel(ctx), `UPDATE jobs SET usage = ?, log_dir = ? WHERE id = ?`,
			string(usage), resp.RawLogDir, jobID); uerr != nil {
			return errors.Join(err, uerr)
		}
	}
	return err
}

type file struct {
	rel, kind string
	b         []byte
}

// commit writes every file with WriteNew (never overwrite), then records them in one transaction; any
// failure removes the files this job created, and a file already on disk fails the commit untouched.
func (s *Service) commit(ctx context.Context, j jobs.Job, dir string, v int, p schema.Project) error {
	spec, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	files := []file{{SpecRel(dir, v), "rubric", spec}, {path.Join(ProjectRel(dir, v), "go.mod"), "answer", []byte(GoMod)}}
	for _, f := range slices.Concat(p.Files, p.Tests) {
		files = append(files, file{path.Join(ProjectRel(dir, v), f.Path), "answer", []byte(f.Content)})
	}
	journal := make([]map[string]string, len(files))
	for i, f := range files {
		journal[i] = map[string]string{"rel_path": f.rel, "sha256": fsx.HashBytes(f.b)}
	}
	jb, _ := json.Marshal(journal)
	if _, err := s.DB.Writer().ExecContext(ctx, `UPDATE jobs SET phase = 'commit', commit_journal = ? WHERE id = ?`, string(jb), j.ID); err != nil {
		return err
	}

	var done []string
	committed := false
	defer func() { // also on a panic inside the transaction (CR-33)
		if !committed {
			for _, rel := range done {
				_ = s.Root.Remove(rel)
			}
		}
	}()
	for _, f := range files {
		if err := s.Root.MkdirAll(path.Dir(f.rel), 0o755); err != nil {
			return err
		}
		if err := s.Root.WriteNew(f.rel, f.b, 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", f.rel, err)
		}
		done = append(done, f.rel)
	}
	err = s.DB.WithTx(ctx, func(tx *sql.Tx) error {
		ids := make([]int64, len(files))
		for i, f := range files {
			sha := fsx.HashBytes(f.b)
			res, err := tx.ExecContext(ctx, `INSERT INTO files (topic_id, kind, owner_type, rel_path, sha256, size_bytes, immutable, observed_sha256)
				VALUES (?, ?, 'project', ?, ?, ?, ?, ?)`, j.TopicID, f.kind, f.rel, sha, len(f.b), f.kind == "answer", sha)
			if err != nil {
				return err
			}
			if ids[i], err = res.LastInsertId(); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO projects (topic_id, version, spec_file, job_id) VALUES (?, ?, ?, ?)`, j.TopicID, v, ids[0], j.ID)
		if err != nil {
			return err
		}
		pid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE files SET owner_id = ? WHERE owner_type = 'project' AND owner_id IS NULL AND topic_id = ?`, pid, j.TopicID); err != nil {
			return err
		}
		ref, _ := json.Marshal(map[string]any{"project_id": pid, "version": v})
		_, err = tx.ExecContext(ctx, `UPDATE jobs SET result_ref = ? WHERE id = ?`, string(ref), j.ID)
		return err
	})
	committed = err == nil
	return err
}
