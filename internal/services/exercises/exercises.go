// Package exercises is the exercise-set job handler (R3.2, TDD §6.6): prepare → ai → validate → commit.
// The AI returns JSON only; this package writes exercises.md, manifest.json, rubric-vN.json,
// the answer templates and every DB row.
package exercises

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/ai/prompt"
	"learninghub/internal/config"
	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/jobs"
	"learninghub/internal/roadmap"
	"learninghub/internal/schema"
	"learninghub/internal/store"
	"learninghub/skills"
)

const skillName = "exercise-generator"

// Params is jobs.params for an exercises job.
type Params struct {
	ConfirmNewVersion bool `json:"confirm_new_version"`
	Count             int  `json:"count"` // 0 = config count_default
	// Mixed builds the chapter's set from its sub-topics' lessons, interleaved (T21.4, F-09).
	Mixed bool `json:"mixed"`
}

// MaxMixed caps how many sub-topic lessons a mixed set reads.
const MaxMixed = 8

// ErrMixedNeedsTwo refuses a mixed set for a topic with fewer than two sub-topics that have a lesson.
var ErrMixedNeedsTwo = fmt.Errorf("%w: mixed practice needs at least two sub-topics with a lesson", domain.ErrInvalidInput)

type subLesson struct{ Title, Rel string }

// mixedLessons lists the active sub-topics that have a current lesson, in document order, at most MaxMixed.
func mixedLessons(ctx context.Context, db *sql.DB, id int64) ([]subLesson, error) {
	rows, err := db.QueryContext(ctx, `SELECT t.title, f.rel_path FROM topics t
		JOIN lesson_versions v ON v.topic_id = t.id AND v.is_current = 1 JOIN files f ON f.id = v.file_id
		WHERE t.parent_id = ? AND t.state = 'active' ORDER BY t.ord LIMIT ?`, id, MaxMixed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []subLesson
	for rows.Next() {
		var l subLesson
		if err := rows.Scan(&l.Title, &l.Rel); err != nil {
			return nil, err
		}
		l.Title = oneLine(l.Title)
		out = append(out, l)
	}
	return out, rows.Err()
}

type Service struct {
	DB         *store.DB
	Root       *fsx.Root
	Adapter    ai.Adapter
	Model      string
	Language   string
	Timeout    time.Duration // config jobs.timeout_exercises
	Stall      time.Duration // config jobs.stall_timeout
	Config     config.ExercisesConfig
	MaxSource  int64   // config limits.max_source_bytes
	ScoreBelow float64 // config review.score_below; 0 = 70

	// CheckGoTest runs a hidden go_test against the reference answer (T22.10); nil = evaluation.run_tests is off.
	// Only a "failed" status rejects the output: skipped means nothing could be judged.
	CheckGoTest func(ctx context.Context, name string, answer, goTest []byte) schema.Compile
}

type topic struct {
	ID                                    int64
	Title, Roadmap, Dir, StableKey, Group string
	Source                                string // rel path of the chapter's source.md; "" = no source text
}

func SetRel(dir string, v int) string {
	return path.Join("topics", dir, "exercises", fmt.Sprintf("v%d", v))
}
func AnswersRel(dir string, v int) string {
	return path.Join("topics", dir, "answers", fmt.Sprintf("v%d", v))
}
func RubricRel(dir string, v int) string {
	return path.Join("topics", dir, ".internal", fmt.Sprintf("rubric-v%d.json", v))
}

// Handle is the jobs.Handler for domain.JobKindExercises.
func (s *Service) Handle(ctx context.Context, j jobs.Job) error {
	var p Params
	if err := json.Unmarshal(j.Params, &p); err != nil {
		return fmt.Errorf("%w: params: %v", domain.ErrInvalidInput, err)
	}
	count := p.Count
	if count == 0 {
		count = s.Config.CountDefault
	}
	if count < s.Config.CountMin || count > s.Config.CountMax {
		return fmt.Errorf("%w: count %d outside [%d, %d]", domain.ErrInvalidInput, count, s.Config.CountMin, s.Config.CountMax)
	}

	// 1) prepare
	s.phase(ctx, j.ID, "prepare")
	t, err := s.loadTopic(ctx, j.TopicID)
	if err != nil {
		return err
	}
	var lessonMD []byte
	var subtopics []string
	if p.Mixed {
		lessonMD, subtopics, err = s.mixedLesson(ctx, t)
	} else {
		lessonMD, err = s.currentLesson(ctx, t)
	}
	if err != nil {
		return err
	}
	var curID int64
	var maxVer int
	err = s.DB.Writer().QueryRowContext(ctx, `SELECT COALESCE((SELECT id FROM exercise_sets WHERE topic_id = ? AND is_current = 1), 0),
		COALESCE((SELECT MAX(version) FROM exercise_sets WHERE topic_id = ?), 0)`, t.ID, t.ID).Scan(&curID, &maxVer)
	if err != nil {
		return err
	}
	if curID != 0 && !p.ConfirmNewVersion {
		return fmt.Errorf("%w: topic %d already has an exercise set; a new one needs confirm_new_version", domain.ErrInvalidState, t.ID)
	}
	focus, hasAttempt, err := Weaknesses(ctx, s.DB.Reader(), t.ID, cmp.Or(s.ScoreBelow, 70))
	if err != nil {
		return err
	}
	var fp *Focus
	if hasAttempt {
		fp = &focus
	}
	in, err := s.input(j.ID, t, lessonMD, count, fp, subtopics)
	if err != nil {
		return err
	}
	req, err := (&prompt.Composer{Root: s.Root}).Compose(in)
	if err != nil {
		return err
	}
	req.Model, req.Timeout, req.StallTimeout = ai.ModelFor(s.Adapter, s.Model), s.Timeout, s.Stall
	if _, err := s.DB.Writer().ExecContext(ctx, `UPDATE jobs SET inputs_fingerprint = ?, adapter = ?, model = ?, skill = ?, skill_version = ? WHERE id = ?`,
		fsx.HashBytes(slices.Concat(in.Files["task.json"], lessonMD, in.Files["source.md"])), s.Adapter.Name(), ai.ModelFor(s.Adapter, s.Model), req.Skill.Name, req.Skill.Version, j.ID); err != nil {
		return err
	}
	meta := Meta{StableKey: t.StableKey, TopicTitle: t.Title, Version: maxVer + 1,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
		Generator:   schema.ManifestGenerator{Adapter: s.Adapter.Name(), Model: ai.ModelFor(s.Adapter, s.Model), Skill: req.Skill.Name, SkillVersion: req.Skill.Version, JobID: j.ID},
		AllowedExts: s.Config.AllowedAnswerExts, CountMin: s.Config.CountMin, CountMax: s.Config.CountMax, Count: count,
		Subtopics: subtopics, Seed: uint64(j.ID)}

	// 2) ai + validate (one automatic retry on invalid output)
	s.phase(ctx, j.ID, "ai")
	var set *Set
	resp, err := ai.WatchValid(ctx, s.Adapter, req, nil, func(raw json.RawMessage) (err error) {
		s.phase(ctx, j.ID, "validate")
		if set, err = Build(raw, meta); err != nil {
			return err
		}
		return s.checkReferences(ctx, j.ID, set)
	})
	if resp != nil {
		usage, _ := json.Marshal(resp.Usage)
		if _, uerr := s.DB.Writer().ExecContext(context.WithoutCancel(ctx), `UPDATE jobs SET usage = ?, log_dir = ? WHERE id = ?`,
			string(usage), resp.RawLogDir, j.ID); uerr != nil {
			return errors.Join(err, uerr)
		}
	}
	if err != nil {
		return err
	}

	// 3) commit
	return j.Commit(ctx, func(ctx context.Context) error { return s.commit(ctx, j, t, curID, set) })
}

// checkReferences rejects (so the AI retries once with the reason) a hidden test that its own reference answer fails.
func (s *Service) checkReferences(ctx context.Context, jobID int64, set *Set) error {
	if s.CheckGoTest == nil {
		return nil
	}
	for _, ex := range set.Rubric.Exercises {
		ref := ex.ReferenceAnswer
		if ex.GoTest == "" || ref.Format != "code" {
			continue
		}
		c := s.CheckGoTest(ctx, fmt.Sprintf("%d-%s-ref", jobID, ex.ID), []byte(ref.Content), []byte(ex.GoTest))
		if c.Status == "failed" {
			return fmt.Errorf("%w: exercise %s: its reference_answer fails its own go_test:\n%s", ai.ErrInvalidOutput, ex.ID, c.Output)
		}
	}
	return ctx.Err()
}

func (s *Service) phase(ctx context.Context, id int64, phase string) {
	_, _ = s.DB.Writer().ExecContext(ctx, `UPDATE jobs SET phase = ? WHERE id = ?`, phase, id) // display only
}

func (s *Service) loadTopic(ctx context.Context, id int64) (topic, error) {
	t := topic{ID: id}
	err := s.DB.Writer().QueryRowContext(ctx, `SELECT t.title, r.title, t.dir_name, t.stable_key, COALESCE(g.title, ''), COALESCE(f.rel_path, '')
		FROM topics t JOIN roadmaps r ON r.id = t.roadmap_id LEFT JOIN groups g ON g.id = t.group_id
		LEFT JOIN files f ON f.id = t.source_file_id WHERE t.id = ?`, id).
		Scan(&t.Title, &t.Roadmap, &t.Dir, &t.StableKey, &t.Group, &t.Source)
	if errors.Is(err, sql.ErrNoRows) {
		return t, fmt.Errorf("%w: topic %d", domain.ErrNotFound, id)
	}
	return t, err
}

// currentLesson reads the lesson the exercises are built on; exercises need one (TDD §6.6 inputs).
func (s *Service) currentLesson(ctx context.Context, t topic) ([]byte, error) {
	var rel string
	err := s.DB.Writer().QueryRowContext(ctx, `SELECT f.rel_path FROM lesson_versions v JOIN files f ON f.id = v.file_id
		WHERE v.topic_id = ? AND v.is_current = 1`, t.ID).Scan(&rel)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: topic %d has no lesson yet", domain.ErrInvalidState, t.ID)
	}
	if err != nil {
		return nil, err
	}
	return prompt.ReadSource(s.Root, rel, s.MaxSource) // capped like qa/flashcards (T13.8)
}

// mixedLesson joins the sub-topic lessons into one lesson.md (the sandbox takes a single lesson file),
// each under a "# <sub-topic>" heading; together they stay within limits.max_source_bytes.
func (s *Service) mixedLesson(ctx context.Context, t topic) ([]byte, []string, error) {
	subs, err := mixedLessons(ctx, s.DB.Writer(), t.ID)
	if err != nil {
		return nil, nil, err
	}
	if len(subs) < 2 {
		return nil, nil, ErrMixedNeedsTwo
	}
	var md []byte
	titles := make([]string, len(subs))
	for i, l := range subs {
		b, err := prompt.ReadSource(s.Root, l.Rel, s.MaxSource)
		if err != nil {
			return nil, nil, err
		}
		md = fmt.Appendf(md, "# %s\n\n%s\n\n", l.Title, b)
		titles[i] = l.Title
	}
	if int64(len(md)) > s.MaxSource {
		return nil, nil, fmt.Errorf("%w: sub-topic lessons together are over %d bytes", ai.ErrSourceTooLarge, s.MaxSource)
	}
	return md, titles, nil
}

func (s *Service) input(jobID int64, t topic, lessonMD []byte, count int, focus *Focus, subtopics []string) (prompt.Input, error) {
	read := func(rel string) ([]byte, error) {
		b, err := s.Root.ReadFile(rel)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", rel, err)
		}
		return b, nil
	}
	in := prompt.Input{JobID: jobID, Task: ai.TaskExercises}
	var err error
	if in.Agents, err = read("AGENTS.md"); err != nil {
		return in, err
	}
	if in.Profile, err = read("profile.md"); err != nil {
		return in, err
	}
	if in.Skill, err = read(skills.SkillRel(skillName)); err != nil {
		return in, err
	}
	if in.Schema, err = schema.GetSchemaBytes("ai-exercises-output.schema.json"); err != nil {
		return in, err
	}
	task := map[string]any{
		"topic": t.Title, "group": t.Group, "roadmap": t.Roadmap, "language": s.Language,
		"exercise_count": count, "allowed_answer_exts": s.Config.AllowedAnswerExts,
		"criteria_points_total": 100,
	}
	if subtopics != nil { // T21.4: absent for a normal set, so its task.json is unchanged
		task["mixed_subtopics"] = subtopics
	}
	if focus != nil { // T17.1: a topic never attempted keeps today's task.json byte for byte
		task["focus"] = focus
	}
	taskJSON, err := json.MarshalIndent(task, "", "  ")
	if err != nil {
		return in, err
	}
	in.Files = map[string][]byte{"task.json": taskJSON, "lesson.md": lessonMD}
	if t.Source != "" { // TDD §12.8: exercises stay inside the chapter text
		if in.Files["source.md"], err = prompt.ReadSource(s.Root, t.Source, s.MaxSource); err != nil {
			return in, err
		}
	}
	return in, nil
}

// commit writes every file with WriteNew (never overwrite, R3.3), then records it all in one
// transaction. Any failure removes the files this job created; files that were already there
// make the whole commit fail and are left untouched.
func (s *Service) commit(ctx context.Context, j jobs.Job, t topic, curID int64, set *Set) error {
	v := set.Manifest.Set.Version
	files := set.Files(t.Dir)
	journal := make([]map[string]string, len(files))
	for i, f := range files {
		journal[i] = map[string]string{"rel_path": f.Rel, "sha256": fsx.HashBytes(f.Data)}
	}
	jb, _ := json.Marshal(journal)
	if _, err := s.DB.Writer().ExecContext(ctx, `UPDATE jobs SET commit_journal = ? WHERE id = ?`, string(jb), j.ID); err != nil {
		return err
	}

	var done []string
	undo := func() {
		for _, rel := range done {
			_ = s.Root.Remove(rel)
		}
	}
	for _, f := range files {
		if err := s.Root.MkdirAll(path.Dir(f.Rel), 0o755); err != nil {
			undo()
			return err
		}
		if err := s.Root.WriteNew(f.Rel, f.Data, 0o644); err != nil {
			undo()
			return fmt.Errorf("writing %s: %w", f.Rel, err)
		}
		done = append(done, f.Rel)
	}

	beforeCommitTx()
	// CR-33: a panic inside the transaction must not leave orphan files either.
	committed := false
	defer func() {
		if !committed {
			undo()
		}
	}()
	err := s.DB.WithTx(ctx, func(tx *sql.Tx) error {
		inCommitTx()
		if curID != 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE exercise_sets SET is_current = 0 WHERE id = ?`, curID); err != nil {
				return err
			}
		}
		setID, err := Record(ctx, tx, t.ID, t.Dir, sql.NullInt64{Int64: j.ID, Valid: true}, set)
		if err != nil {
			return err
		}
		if curID != 0 { // a replaced set means the user confirmed confirm_new_version (R3.2)
			if _, err := tx.ExecContext(ctx, `INSERT INTO audit_log (action, target_type, target_id, detail)
				SELECT 'new_exercise_set', 'exercise_set', ?, json_object('topic_id', ?, 'job_id', ?, 'version', ?,
					'previous_set_id', id, 'previous_version', version) FROM exercise_sets WHERE id = ?`,
				setID, t.ID, j.ID, v, curID); err != nil {
				return err
			}
		}
		for _, x := range set.Out.Suggestions {
			title := oneLine(x.Title)
			if title == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO suggestions (topic_id, job_id, kind, title, title_norm, reason)
				VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (topic_id, kind, title_norm) DO NOTHING`,
				t.ID, j.ID, x.Kind, title, roadmap.Normalize(title), x.Reason); err != nil {
				return err
			}
		}
		ref, _ := json.Marshal(map[string]int64{"exercise_set_id": setID})
		_, err = tx.ExecContext(ctx, `UPDATE jobs SET result_ref = ? WHERE id = ?`, string(ref), j.ID)
		return err
	})
	committed = err == nil
	return err
}

// File is one file of a set, with the files.kind it is recorded under.
type File struct {
	Rel, Kind string
	Data      []byte
}

// Files lists what the set puts in the topic folder dir: three set files, then the answers in manifest order.
func (set *Set) Files(dir string) []File {
	v := set.Manifest.Set.Version
	files := []File{
		{path.Join(SetRel(dir, v), "exercises.md"), "exercises_md", set.ExercisesMD},
		{path.Join(SetRel(dir, v), "manifest.json"), "manifest", set.ManifestJSON},
		{RubricRel(dir, v), "rubric", set.RubricJSON},
	}
	for _, a := range set.Answers {
		files = append(files, File{path.Join(AnswersRel(dir, v), a.FileName), "answer", a.Content})
	}
	return files
}

// Record inserts set, whose Files(dir) are on disk, as the topic's current set. The caller has already unset
// is_current of the set it replaces; jobID is NULL for a shared set (T26.4).
func Record(ctx context.Context, tx *sql.Tx, topicID int64, dir string, jobID sql.NullInt64, set *Set) (setID int64, err error) {
	files := set.Files(dir)
	ids := make([]int64, len(files))
	for i, f := range files {
		immutable := 0
		if f.Kind == "answer" {
			immutable = 1
		}
		sha := fsx.HashBytes(f.Data)
		res, err := tx.ExecContext(ctx, `INSERT INTO files (topic_id, kind, owner_type, rel_path, sha256, size_bytes, immutable, observed_sha256)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, topicID, f.Kind, map[bool]string{true: "exercise", false: "exercise_set"}[f.Kind == "answer"],
			f.Rel, sha, len(f.Data), immutable, sha)
		if err != nil {
			return 0, err
		}
		if ids[i], err = res.LastInsertId(); err != nil {
			return 0, err
		}
	}
	g := set.Manifest.Set.Generator
	res, err := tx.ExecContext(ctx, `INSERT INTO exercise_sets (topic_id, version, exercises_file, manifest_file, rubric_file, rubric_version,
		is_current, job_id, skill, skill_version, model) VALUES (?, ?, ?, ?, ?, 1, 1, ?, ?, ?, ?)`,
		topicID, set.Manifest.Set.Version, ids[0], ids[1], ids[2], jobID, g.Skill, g.SkillVersion, g.Model)
	if err != nil {
		return 0, err
	}
	if setID, err = res.LastInsertId(); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE files SET owner_id = ? WHERE id IN (?, ?, ?)`, setID, ids[0], ids[1], ids[2]); err != nil {
		return 0, err
	}
	for i, ex := range set.Manifest.Exercises {
		fileID, content := ids[3+i], set.Answers[i].Content
		deps, _ := json.Marshal(ex.ExternalKnowledge)
		if ex.ExternalKnowledge == nil {
			deps = []byte("[]")
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO exercises (set_id, ex_id, ord, title, type, difficulty, weight, answer_file_id, template_sha256,
			template_norm_sha256, external_deps) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, setID, ex.ID, ex.Order, ex.Title, ex.Type,
			ex.Difficulty, ex.Weight, fileID, fsx.HashBytes(content), fsx.NormalizedAnswerSHA(content), string(deps))
		if err != nil {
			return 0, err
		}
		exID, err := res.LastInsertId()
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE files SET owner_id = ? WHERE id = ?`, exID, fileID); err != nil {
			return 0, err
		}
	}
	// A new set has no answers or attempts, whatever the old one had (CR-80). Not status.Recompute: it would
	// call a chapter with a mixed set but no lesson of its own "created".
	_, err = tx.ExecContext(ctx, `UPDATE topics SET status = 'exercises_ready', updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')
		WHERE id = ?`, topicID)
	return setID, err
}

// beforeCommitTx runs between the file writes and the DB transaction; tests replace it to simulate a crash (CR-03).
var beforeCommitTx = func() {}

// inCommitTx runs first inside the commit transaction; tests replace it to inject a panic (CR-33).
var inCommitTx = func() {}
