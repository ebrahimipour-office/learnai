// Package lessons is the lesson job handler (R3.1, TDD §6.6): prepare → ai → validate → commit.
// The AI only returns JSON; this package writes lesson.md, the keywords section and every DB row.
package lessons

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"learninghub/internal/ai"
	"learninghub/internal/ai/prompt"
	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/jobs"
	"learninghub/internal/roadmap"
	"learninghub/internal/schema"
	"learninghub/internal/services/exercises"
	"learninghub/internal/store"
	"learninghub/internal/viz"
	"learninghub/skills"
)

const skillName = "lesson-generator"

// Params is jobs.params for a lesson job.
type Params struct {
	ConfirmRegenerate bool   `json:"confirm_regenerate"`
	Note              string `json:"note,omitempty"`        // T20.3: learner's steer for a regeneration, ≤ MaxNote runes
	UseResults        bool   `json:"use_results,omitempty"` // T22.13: send earlier lessons' keywords and the roadmap's weak points
}

// MaxNote caps Params.Note (characters, not bytes).
const MaxNote = 500

type Service struct {
	DB        *store.DB
	Root      *fsx.Root
	Adapter   ai.Adapter
	Model     string
	Language  string
	Timeout   time.Duration // config jobs.timeout_lesson
	Stall     time.Duration // config jobs.stall_timeout
	MaxSource int64         // config limits.max_source_bytes
	MaxBytes  int64         // config limits.max_lesson_bytes; 0 = no cap
}

// Output is the AI's structured answer (ai-lesson-output.schema.json).
type Output struct {
	LessonMarkdown string    `json:"lesson_markdown"`
	Keywords       []Keyword `json:"keywords"`
	Suggestions    []struct {
		Kind   string `json:"kind"`
		Title  string `json:"title"`
		Reason string `json:"reason"`
	} `json:"suggestions"`
	Dropped []Dropped `json:"-"` // by Validate, which also puts the pictures into LessonMarkdown
}

// Keyword is one entry of lesson_versions.keywords.
type Keyword struct {
	Term  string `json:"term"`
	Gloss string `json:"gloss"`
}

type topic struct {
	ID, RoadmapID                  int64
	Title, Outline, Group, Roadmap string
	Parent                         string   // parent record's title (tree rule); "" = top level
	Children                       []string // active sub-records, each with its own lesson (§13.5)
	Prev, Next                     string
	Dir                            string
	Source                         string // rel path of the chapter's source.md; "" = no source text
}

type current struct { // the lesson version being replaced; ID 0 = first generation
	ID, Version, FileID int64
}

// FileRel is the current lesson of the topic folder dir.
func FileRel(dir string) string { return path.Join("topics", dir, "lesson", "lesson.md") }

func historyRel(dir string, version int64) string {
	return path.Join("topics", dir, "lesson", "history", fmt.Sprintf("lesson.%04d.md", version))
}

// Handle is the jobs.Handler for domain.JobKindLesson.
func (s *Service) Handle(ctx context.Context, j jobs.Job) error {
	var p Params
	if err := json.Unmarshal(j.Params, &p); err != nil {
		return fmt.Errorf("%w: params: %v", domain.ErrInvalidInput, err)
	}

	// 1) prepare
	s.phase(ctx, j.ID, "prepare")
	t, err := s.loadTopic(ctx, j.TopicID)
	if err != nil {
		return err
	}
	cur, err := s.current(ctx, t.ID)
	if err != nil {
		return err
	}
	if cur.ID != 0 && !p.ConfirmRegenerate {
		return fmt.Errorf("%w: topic %d already has a lesson; regenerating needs confirm_regenerate", domain.ErrInvalidState, t.ID)
	}
	if !utf8.ValidString(p.Note) || utf8.RuneCountInString(p.Note) > MaxNote {
		return fmt.Errorf("%w: note must be valid UTF-8 of at most %d characters", domain.ErrInvalidInput, MaxNote)
	}
	in, err := s.input(ctx, j.ID, t, p, cur)
	if err != nil {
		return err
	}
	req, err := (&prompt.Composer{Root: s.Root}).Compose(in)
	if err != nil {
		return err
	}
	req.Model, req.Timeout, req.StallTimeout = ai.ModelFor(s.Adapter, s.Model), s.Timeout, s.Stall
	if _, err := s.DB.Writer().ExecContext(ctx, `UPDATE jobs SET inputs_fingerprint = ?, adapter = ?, model = ?, skill = ?, skill_version = ? WHERE id = ?`,
		fsx.HashBytes(in.Files["task.json"]), s.Adapter.Name(), ai.ModelFor(s.Adapter, s.Model), req.Skill.Name, req.Skill.Version, j.ID); err != nil {
		return err
	}

	// 2) ai + validate
	s.phase(ctx, j.ID, "ai")
	var out Output
	resp, err := ai.WatchValid(ctx, s.Adapter, req, nil, func(raw json.RawMessage) (err error) {
		s.phase(ctx, j.ID, "validate")
		out, err = Validate(raw, s.MaxBytes)
		return err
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

	// 3) validate: done inside WatchValid, which retries once on invalid output.
	for _, d := range out.Dropped {
		slog.Info("Lesson picture dropped", "job", j.ID, "key", d.Key, "reason", d.Reason)
	}
	md := []byte(Render(out))

	// 4) commit
	return j.Commit(ctx, func(ctx context.Context) error {
		return s.commit(ctx, j, req.Skill, t, cur, md, out)
	})
}

func (s *Service) phase(ctx context.Context, id int64, phase string) {
	_, _ = s.DB.Writer().ExecContext(ctx, `UPDATE jobs SET phase = ? WHERE id = ?`, phase, id) // display only
}

func (s *Service) loadTopic(ctx context.Context, id int64) (topic, error) {
	t := topic{ID: id}
	var ord float64
	err := s.DB.Writer().QueryRowContext(ctx, `SELECT t.title, COALESCE(t.outline, ''), COALESCE(g.title, ''), r.title, r.id, t.ord, t.dir_name,
		COALESCE(f.rel_path, ''), COALESCE(p.title, '')
		FROM topics t JOIN roadmaps r ON r.id = t.roadmap_id LEFT JOIN groups g ON g.id = t.group_id
		LEFT JOIN files f ON f.id = t.source_file_id LEFT JOIN topics p ON p.id = t.parent_id WHERE t.id = ?`, id).
		Scan(&t.Title, &t.Outline, &t.Group, &t.Roadmap, &t.RoadmapID, &ord, &t.Dir, &t.Source, &t.Parent)
	if errors.Is(err, sql.ErrNoRows) {
		return t, fmt.Errorf("%w: topic %d", domain.ErrNotFound, id)
	}
	if err != nil {
		return t, err
	}
	rows, err := s.DB.Writer().QueryContext(ctx, `SELECT title FROM topics WHERE parent_id = ? AND state = 'active' ORDER BY ord`, id)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return t, err
		}
		t.Children = append(t.Children, c)
	}
	if err := rows.Err(); err != nil {
		return t, err
	}
	neighbour := func(q string) (string, error) {
		var title string
		err := s.DB.Writer().QueryRowContext(ctx, q, t.RoadmapID, ord).Scan(&title)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return title, err
	}
	if t.Prev, err = neighbour(`SELECT title FROM topics WHERE roadmap_id = ? AND state = 'active' AND ord < ? ORDER BY ord DESC LIMIT 1`); err != nil {
		return t, err
	}
	t.Next, err = neighbour(`SELECT title FROM topics WHERE roadmap_id = ? AND state = 'active' AND ord > ? ORDER BY ord LIMIT 1`)
	return t, err
}

func (s *Service) current(ctx context.Context, topicID int64) (current, error) {
	var c current
	err := s.DB.Writer().QueryRowContext(ctx, `SELECT id, version, file_id FROM lesson_versions WHERE topic_id = ? AND is_current = 1`, topicID).
		Scan(&c.ID, &c.Version, &c.FileID)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	return c, err
}

// input reads AGENTS.md, profile.md and the skill from the base dir (installed by skills.Install).
func (s *Service) input(ctx context.Context, jobID int64, t topic, p Params, cur current) (prompt.Input, error) {
	note := p.Note
	read := func(rel string) ([]byte, error) {
		b, err := s.Root.ReadFile(rel)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", rel, err)
		}
		return b, nil
	}
	in := prompt.Input{JobID: jobID, Task: ai.TaskLesson}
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
	if in.Schema, err = schema.GetSchemaBytes("ai-lesson-output.schema.json"); err != nil {
		return in, err
	}
	fields := map[string]string{
		"topic": t.Title, "group": t.Group, "roadmap": t.Roadmap,
		"previous_topic": t.Prev, "next_topic": t.Next, "language": s.Language,
	}
	if note != "" {
		fields["request"] = note
	}
	known, hard := []string{}, map[string][]string{}
	if p.UseResults {
		if known, hard, err = s.history(ctx, t); err != nil {
			return in, err
		}
	}
	task, err := marshalTask(fields, known, hard)
	if err != nil {
		return in, err
	}
	in.Files = map[string][]byte{"task.json": task, "roadmap_excerpt.md": []byte(excerpt(t))}
	if note != "" && cur.ID != 0 { // "simpler" needs the lesson that should become simpler: the file as it is now
		prev, err := s.Root.ReadFile(FileRel(t.Dir))
		if err != nil {
			return in, fmt.Errorf("reading current lesson: %w", err)
		}
		prev = viz.Plain(prev) // before the cut, which could leave half a picture
		if s.MaxSource > 0 && int64(len(prev)) > s.MaxSource {
			prev = []byte(strings.ToValidUTF8(string(prev[:s.MaxSource]), ""))
		}
		in.Files["previous_lesson.md"] = prev
	}
	if t.Source != "" { // the current bytes on disk: the user may have edited source.md
		if in.Files["source.md"], err = prompt.ReadSource(s.Root, t.Source, s.MaxSource); err != nil {
			return in, err
		}
	}
	return in, nil
}

// MaxKnownLessons and weakBelow bound what T22.13 sends about the learner.
const (
	MaxKnownLessons = 10
	weakBelow       = 70
)

func marshalTask(fields map[string]string, known []string, hard map[string][]string) ([]byte, error) {
	m := map[string]any{}
	for k, v := range fields {
		m[k] = v
	}
	if len(known) > 0 { // absent keys keep task.json byte-for-byte as before the feature
		m["known_terms"] = known
	}
	if len(hard) > 0 {
		m["difficulties"] = hard
	}
	return json.MarshalIndent(m, "", "  ")
}

// history is what the learner already has: keywords of the nearest earlier lessons of the roadmap, and the
// roadmap's frequent error types and weakest exercise titles. Never scores, answers or notes.
func (s *Service) history(ctx context.Context, t topic) ([]string, map[string][]string, error) {
	return History(ctx, s.DB.Reader(), t.RoadmapID, t.ID)
}

// History reads what a lesson of the topic may be told about the learner; both results are empty with no history.
func History(ctx context.Context, db *sql.DB, roadmapID, topicID int64) (known []string, hard map[string][]string, err error) {
	known, hard = []string{}, map[string][]string{}
	rows, err := db.QueryContext(ctx, `SELECT v.keywords FROM lesson_versions v JOIN topics x ON x.id = v.topic_id
		WHERE v.is_current = 1 AND x.roadmap_id = ? AND x.state = 'active' AND x.id != ? AND x.ord < (SELECT ord FROM topics WHERE id = ?)
		ORDER BY x.ord DESC LIMIT ?`, roadmapID, topicID, topicID, MaxKnownLessons)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, nil, err
		}
		var kws []struct{ Term string }
		if json.Unmarshal([]byte(raw), &kws) != nil {
			continue
		}
		for _, k := range kws {
			if k.Term != "" && !seen[k.Term] {
				seen[k.Term] = true
				known = append(known, k.Term)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	f, err := exercises.RoadmapWeaknesses(ctx, db, roadmapID, weakBelow)
	if err != nil {
		return nil, nil, err
	}
	if len(f.ErrorTypes) > 0 {
		hard["error_types"] = f.ErrorTypes
	}
	for _, w := range f.Weak {
		hard["weak_exercises"] = append(hard["weak_exercises"], w.Title)
	}
	return known, hard, nil
}

// excerpt places the record in the roadmap: parent title, own title, then either its sub-records
// (read from the DB, so unticked ones are never listed) or, for a leaf, its stored outline.
func excerpt(t topic) string {
	var b strings.Builder
	if t.Parent != "" {
		b.WriteString("زیربخشِ: " + t.Parent + "\n\n")
	}
	b.WriteString("# " + t.Title + "\n")
	if len(t.Children) > 0 {
		b.WriteString("\n## زیربخش‌ها (هر کدام درس جدا دارند)\n\n")
		for _, c := range t.Children {
			b.WriteString("- " + c + "\n")
		}
	} else if t.Outline != "" {
		b.WriteString("\n" + t.Outline + "\n")
	}
	return b.String()
}

// Validate checks the AI output against its schema, puts its pictures into the text and drops blank
// keywords/suggestions. A bad picture is not invalid output (T27.4).
// A rendered lesson over maxBytes (> 0) is invalid output (CR-30).
func Validate(raw json.RawMessage, maxBytes int64) (Output, error) {
	var out Output
	raw, pictures := takeBlocks(raw)
	if err := schema.ValidateAILessonOutput(raw); err != nil {
		return out, fmt.Errorf("%w: %v", ai.ErrInvalidOutput, err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("%w: %v", ai.ErrInvalidOutput, err)
	}
	out.LessonMarkdown, out.Dropped = placeBlocks(out.LessonMarkdown, pictures)
	if out.LessonMarkdown == "" {
		return out, fmt.Errorf("%w: empty lesson_markdown", ai.ErrInvalidOutput)
	}
	kw := out.Keywords[:0]
	for _, k := range out.Keywords {
		if k.Term, k.Gloss = oneLine(k.Term), oneLine(k.Gloss); k.Term != "" {
			kw = append(kw, k)
		}
	}
	out.Keywords = kw
	sg := out.Suggestions[:0]
	for _, x := range out.Suggestions {
		if x.Title, x.Reason = oneLine(x.Title), strings.TrimSpace(x.Reason); x.Title != "" {
			sg = append(sg, x)
		}
	}
	out.Suggestions = sg
	if n := int64(len(Render(out))); maxBytes > 0 && n > maxBytes {
		return out, fmt.Errorf("%w: lesson is %d bytes, over the %d-byte limit", ai.ErrInvalidOutput, n, maxBytes)
	}
	return out, nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Render is the lesson file: the AI's markdown, then the keywords section built by the app at the end (R11.2).
func Render(out Output) string {
	var b strings.Builder
	b.WriteString(out.LessonMarkdown)
	b.WriteString("\n")
	if len(out.Keywords) > 0 {
		b.WriteString("\n## کلیدواژه‌ها\n\n")
		for _, k := range out.Keywords {
			b.WriteString("- **" + k.Term + "**")
			if k.Gloss != "" {
				b.WriteString(": " + k.Gloss)
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

// commit writes the files, then records everything in one transaction. On failure it puts the
// disk back the way it was: the previous lesson.md content is restored and new files are removed.
func (s *Service) commit(ctx context.Context, j jobs.Job, skill ai.SkillRef, t topic, cur current, md []byte, out Output) error {
	rel := FileRel(t.Dir)
	var prev []byte
	var hist string
	if cur.ID != 0 {
		var err error
		if prev, err = s.Root.ReadFile(rel); err != nil {
			return fmt.Errorf("reading current lesson %s: %w", rel, err)
		}
		hist = historyRel(t.Dir, cur.Version)
	}

	journal := []jobs.JournalEntry{{RelPath: rel, SHA256: fsx.HashBytes(md), RestoreFrom: hist}}
	if hist != "" {
		journal = append(journal, jobs.JournalEntry{RelPath: hist, SHA256: fsx.HashBytes(prev)})
	}
	jb, _ := json.Marshal(journal)
	if _, err := s.DB.Writer().ExecContext(ctx, `UPDATE jobs SET commit_journal = ? WHERE id = ?`, string(jb), j.ID); err != nil {
		return err
	}

	// Keep the old version first; only then replace lesson.md (TDD I1).
	var undo func()
	if hist == "" {
		if err := s.Root.WriteNew(rel, md, 0o644); err != nil {
			return err
		}
		undo = func() { _ = s.Root.Remove(rel) }
	} else {
		removeHist := func() {}
		err := s.Root.WriteNew(hist, prev, 0o644)
		switch {
		case err == nil:
			removeHist = func() { _ = s.Root.Remove(hist) }
		case errors.Is(err, fsx.ErrFileExists):
			// Left by a crashed earlier attempt: fine if it is the same version, never overwrite otherwise.
			if b, rerr := s.Root.ReadFile(hist); rerr != nil || fsx.HashBytes(b) != fsx.HashBytes(prev) {
				return err
			}
		default:
			return err
		}
		if err := s.Root.WriteAtomic(rel, md, 0o644); err != nil {
			removeHist()
			return err
		}
		undo = func() {
			if s.Root.WriteAtomic(rel, prev, 0o644) == nil { // never drop the only copy of the old lesson
				removeHist()
			}
		}
	}

	beforeCommitTx()
	// CR-33: a panic inside the transaction must not leave orphan files either.
	committed := false
	defer func() {
		if !committed {
			undo()
		}
	}()
	err := s.record(ctx, j, skill, t, cur, hist, prev, md, out)
	committed = err == nil
	return err
}

func (s *Service) record(ctx context.Context, j jobs.Job, skill ai.SkillRef, t topic, cur current, hist string, prev, md []byte, out Output) error {
	return s.DB.WithTx(ctx, func(tx *sql.Tx) error {
		inCommitTx()
		if cur.ID != 0 {
			// The old version moves to its history file; the lesson.md row is reused for the new one.
			ph := fsx.HashBytes(prev)
			res, err := tx.ExecContext(ctx, `INSERT INTO files (topic_id, kind, owner_type, owner_id, rel_path, sha256, size_bytes, observed_sha256)
				VALUES (?, 'lesson', 'lesson_version', ?, ?, ?, ?, ?)`, t.ID, cur.ID, hist, ph, len(prev), ph)
			if err != nil {
				return err
			}
			histID, err := res.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE lesson_versions SET is_current = 0, file_id = ? WHERE id = ?`, histID, cur.ID); err != nil {
				return err
			}
			if err := IndexBlocks(ctx, tx, cur.ID, prev); err != nil { // prev may have edits no sync has seen
				return err
			}
		}

		verID, err := Record(ctx, tx, Version{TopicID: t.ID, Dir: t.Dir, FileID: cur.FileID, MD: md, Keywords: out.Keywords,
			JobID: sql.NullInt64{Int64: j.ID, Valid: true}, Skill: skill, Model: ai.ModelFor(s.Adapter, s.Model)})
		if err != nil {
			return err
		}
		for _, x := range out.Suggestions {
			// Same title again for this topic is a duplicate (T6.1 dedupe by title_norm).
			if _, err := tx.ExecContext(ctx, `INSERT INTO suggestions (topic_id, job_id, kind, title, title_norm, reason)
				VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (topic_id, kind, title_norm) DO NOTHING`,
				t.ID, j.ID, x.Kind, x.Title, roadmap.Normalize(x.Title), x.Reason); err != nil {
				return err
			}
		}
		result := map[string]any{"lesson_version_id": verID}
		if len(out.Dropped) > 0 {
			result["dropped"] = out.Dropped
		}
		ref, _ := json.Marshal(result)
		_, err = tx.ExecContext(ctx, `UPDATE jobs SET result_ref = ? WHERE id = ?`, string(ref), j.ID)
		return err
	})
}

// Version is a lesson text already on disk as FileRel(Dir), to be recorded as the topic's current lesson.
type Version struct {
	TopicID  int64
	Dir      string
	FileID   int64 // the files row of FileRel(Dir); 0 = none yet
	MD       []byte
	Keywords []Keyword
	JobID    sql.NullInt64 // NULL for a shared lesson (T26.4), like Skill and Model
	Skill    ai.SkillRef
	Model    string
}

// Record inserts v as the next version, indexes its text and pictures and updates the topic's status. The caller has
// already unset is_current of the version it replaces.
func Record(ctx context.Context, tx *sql.Tx, v Version) (versionID int64, err error) {
	sha, size := fsx.HashBytes(v.MD), len(v.MD)
	if v.FileID == 0 {
		res, err := tx.ExecContext(ctx, `INSERT INTO files (topic_id, kind, owner_type, rel_path, sha256, size_bytes, observed_sha256)
			VALUES (?, 'lesson', 'lesson_version', ?, ?, ?, ?)`, v.TopicID, FileRel(v.Dir), sha, size, sha)
		if err != nil {
			return 0, err
		}
		if v.FileID, err = res.LastInsertId(); err != nil {
			return 0, err
		}
	}
	kw, _ := json.Marshal(v.Keywords)
	res, err := tx.ExecContext(ctx, `INSERT INTO lesson_versions (topic_id, version, file_id, keywords, is_current, job_id, skill, skill_version, model)
		VALUES (?, (SELECT COALESCE(MAX(version), 0) + 1 FROM lesson_versions WHERE topic_id = ?), ?, ?, 1, ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''))`,
		v.TopicID, v.TopicID, v.FileID, string(kw), v.JobID, v.Skill.Name, v.Skill.Version, v.Model)
	if err != nil {
		return 0, err
	}
	if versionID, err = res.LastInsertId(); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE files SET owner_id = ?, sha256 = ?, size_bytes = ?, observed_sha256 = ?,
		observed_mtime = NULL, observed_at = NULL, presence = 'present' WHERE id = ?`, versionID, sha, size, sha, v.FileID); err != nil {
		return 0, err
	}
	if err := IndexText(ctx, tx, v.TopicID, v.MD); err != nil {
		return 0, err
	}
	if err := IndexBlocks(ctx, tx, versionID, v.MD); err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE topics SET status = 'content_ready', updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')
		WHERE id = ? AND status = 'created'`, v.TopicID)
	return versionID, err
}

// beforeCommitTx runs between the file writes and the DB transaction; tests replace it to simulate a crash (CR-03).
var beforeCommitTx = func() {}

// inCommitTx runs first inside the commit transaction; tests replace it to inject a panic (CR-33).
var inCommitTx = func() {}
