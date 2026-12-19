// Package recall is the blank-page recall job (T21.6): the learner writes what they remember of the
// current lesson, the AI says per lesson keyword whether the text covers it (with a quote) and lists
// misconceptions, and Go counts the coverage. The text is kept as recall/recall-NNN.md, never rewritten.
package recall

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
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

const skillName = "recall-checker"

// MaxText bounds one recall text, in bytes.
const MaxText = 64 << 10

// Params is jobs.params for a recall job.
type Params struct {
	Text string `json:"text"`
}

// CheckText trims text and rejects an empty or over-long one.
func CheckText(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > MaxText {
		return text, fmt.Errorf("%w: the recall text must be 1 to %d bytes", domain.ErrInvalidInput, MaxText)
	}
	return text, nil
}

type Service struct {
	DB        *store.DB
	Root      *fsx.Root
	Adapter   ai.Adapter
	Model     string
	Language  string
	Timeout   time.Duration // config jobs.timeout_lesson
	Stall     time.Duration // config jobs.stall_timeout
	MaxSource int64         // config limits.max_source_bytes; caps lesson.md
}

// FileRel is the n-th recall file of the topic folder dir.
func FileRel(dir string, n int) string {
	return path.Join("topics", dir, "recall", fmt.Sprintf("recall-%03d.md", n))
}

// Result is the validated AI output.
type Result struct {
	Keywords []struct {
		Term     string `json:"term"`
		Covered  bool   `json:"covered"`
		Evidence string `json:"evidence"`
	} `json:"keywords"`
	Misconceptions []string `json:"misconceptions"`
}

// Validate checks the AI output against its schema.
func Validate(raw json.RawMessage) (Result, error) {
	var r Result
	if err := schema.ValidateAIRecallOutput(raw); err != nil {
		return r, fmt.Errorf("%w: %v", ai.ErrInvalidOutput, err)
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return r, fmt.Errorf("%w: %v", ai.ErrInvalidOutput, err)
	}
	return r, nil
}

// Coverage counts the lesson keywords the AI marked covered with a quote found in text. Only keywords of
// the lesson count (an invented one is ignored, a missing one is not covered); a quote not in the text
// means not covered. missed keeps the lesson's order.
func Coverage(lesson []string, r Result, text string) (covered int, missed []string) {
	claimed := map[string]string{} // folded term -> evidence of a covered row
	for _, k := range r.Keywords {
		if t := fold(k.Term); k.Covered && t != "" {
			claimed[t] = k.Evidence
		}
	}
	missed = []string{}
	for _, kw := range lesson {
		if ev, ok := claimed[fold(kw)]; ok && evaluation.QuoteInAnswer([]byte(text), ev, kw) {
			covered++
		} else {
			missed = append(missed, kw)
		}
	}
	return covered, missed
}

func fold(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// Handle is the jobs.Handler for domain.JobKindRecall.
func (s *Service) Handle(ctx context.Context, j jobs.Job) error {
	var p Params
	if err := json.Unmarshal(j.Params, &p); err != nil {
		return fmt.Errorf("%w: params: %v", domain.ErrInvalidInput, err)
	}
	text, err := CheckText(p.Text)
	if err != nil {
		return err
	}
	db := s.DB.Writer()
	_, _ = db.ExecContext(ctx, `UPDATE jobs SET phase = 'prepare' WHERE id = ?`, j.ID)
	var title, dir, lessonRel, keywords string
	var versionID int64
	err = db.QueryRowContext(ctx, `SELECT t.title, t.dir_name, lv.id, lf.rel_path, lv.keywords
		FROM topics t JOIN lesson_versions lv ON lv.topic_id = t.id AND lv.is_current = 1 JOIN files lf ON lf.id = lv.file_id
		WHERE t.id = ?`, j.TopicID).Scan(&title, &dir, &versionID, &lessonRel, &keywords)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: topic %d has no lesson", domain.ErrInvalidState, j.TopicID)
	}
	if err != nil {
		return err
	}
	var kwObjs []struct {
		Term string `json:"term"`
	}
	if json.Unmarshal([]byte(keywords), &kwObjs) != nil || len(kwObjs) == 0 {
		return fmt.Errorf("%w: the current lesson has no keywords", domain.ErrInvalidState)
	}

	var kw []string // distinct, as the lesson wrote them: the total coverage is counted against
	seen := map[string]bool{}
	for _, k := range kwObjs {
		if t := strings.TrimSpace(k.Term); t != "" && !seen[fold(t)] {
			seen[fold(t)] = true
			kw = append(kw, t)
		}
	}
	if len(kw) == 0 {
		return fmt.Errorf("%w: the current lesson has no keywords", domain.ErrInvalidState)
	}
	terms, _ := json.Marshal(kw)
	in := prompt.Input{JobID: j.ID, Task: ai.TaskRecall, Files: map[string][]byte{"keywords.json": terms, "recall.md": []byte(text)}}
	for _, f := range []struct {
		dst *[]byte
		rel string
	}{{&in.Agents, "AGENTS.md"}, {&in.Profile, "profile.md"}, {&in.Skill, skills.SkillRel(skillName)}} {
		if *f.dst, err = s.Root.ReadFile(f.rel); err != nil {
			return fmt.Errorf("reading %s: %w", f.rel, err)
		}
	}
	if in.Schema, err = schema.GetSchemaBytes("ai-recall-output.schema.json"); err != nil {
		return err
	}
	if in.Files["lesson.md"], err = prompt.ReadSource(s.Root, lessonRel, s.MaxSource); err != nil {
		return err
	}
	if in.Files["task.json"], err = json.MarshalIndent(map[string]string{"topic": title, "language": s.Language}, "", "  "); err != nil {
		return err
	}
	req, err := (&prompt.Composer{Root: s.Root}).Compose(in)
	if err != nil {
		return err
	}
	model := ai.ModelFor(s.Adapter, s.Model)
	req.Model, req.Timeout, req.StallTimeout = model, s.Timeout, s.Stall
	inputs, _ := json.Marshal(in.Files) // sorted keys: a stable fingerprint
	if _, err := db.ExecContext(ctx, `UPDATE jobs SET phase = 'ai', inputs_fingerprint = ?, adapter = ?, model = ?, skill = ?, skill_version = ? WHERE id = ?`,
		fsx.HashBytes(inputs), s.Adapter.Name(), model, req.Skill.Name, req.Skill.Version, j.ID); err != nil {
		return err
	}
	var res Result
	resp, err := ai.WatchValid(ctx, s.Adapter, req, nil, func(raw json.RawMessage) (err error) {
		res, err = Validate(raw)
		return err
	})
	if resp != nil {
		usage, _ := json.Marshal(resp.Usage)
		if _, uerr := db.ExecContext(context.WithoutCancel(ctx), `UPDATE jobs SET usage = ?, log_dir = ? WHERE id = ?`,
			string(usage), resp.RawLogDir, j.ID); uerr != nil {
			return errors.Join(err, uerr)
		}
	}
	if err != nil {
		return err
	}
	covered, missed := Coverage(kw, res, text)
	return j.Commit(ctx, func(ctx context.Context) error {
		return s.commit(ctx, j, dir, versionID, text, covered, len(kw), missed, res.Misconceptions)
	})
}

// commit writes the next recall-NNN.md with WriteNew, then records it in one transaction; a failure removes it.
func (s *Service) commit(ctx context.Context, j jobs.Job, dir string, versionID int64, text string, covered, total int, missed, misc []string) error {
	if err := s.Root.MkdirAll(path.Join("topics", dir, "recall"), 0o755); err != nil {
		return err
	}
	var rel string
	body := []byte(text + "\n")
	for n := 1; ; n++ { // a file the user dropped in is never overwritten
		rel = FileRel(dir, n)
		jb, _ := json.Marshal([]map[string]string{{"rel_path": rel, "sha256": fsx.HashBytes(body)}})
		if _, err := s.DB.Writer().ExecContext(ctx, `UPDATE jobs SET phase = 'commit', commit_journal = ? WHERE id = ?`, string(jb), j.ID); err != nil {
			return err
		}
		err := s.Root.WriteNew(rel, body, 0o644)
		if errors.Is(err, fsx.ErrFileExists) {
			continue
		}
		if err != nil {
			return fmt.Errorf("writing %s: %w", rel, err)
		}
		break
	}
	committed := false
	defer func() { // also on a panic inside the transaction
		if !committed {
			_ = s.Root.Remove(rel)
		}
	}()
	err := s.DB.WithTx(ctx, func(tx *sql.Tx) error {
		sha := fsx.HashBytes(body)
		res, err := tx.ExecContext(ctx, `INSERT INTO files (topic_id, kind, owner_type, rel_path, sha256, size_bytes, immutable, observed_sha256)
			VALUES (?, 'answer', 'recall_attempt', ?, ?, ?, 1, ?)`, j.TopicID, rel, sha, len(body), sha)
		if err != nil {
			return err
		}
		fid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		mj, _ := json.Marshal(missed)
		cj, _ := json.Marshal(append([]string{}, misc...))
		res, err = tx.ExecContext(ctx, `INSERT INTO recall_attempts (topic_id, lesson_version_id, file_id, covered, total, missed, misconceptions, job_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, j.TopicID, versionID, fid, covered, total, string(mj), string(cj), j.ID)
		if err != nil {
			return err
		}
		rid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE files SET owner_id = ? WHERE id = ?`, rid, fid); err != nil {
			return err
		}
		ref, _ := json.Marshal(map[string]int64{"recall_attempt_id": rid})
		_, err = tx.ExecContext(ctx, `UPDATE jobs SET result_ref = ? WHERE id = ?`, string(ref), j.ID)
		return err
	})
	committed = err == nil
	return err
}

// Row is one finished recall of a topic.
type Row struct {
	ID             int64
	File           string // recall-NNN.md
	Version        int    // lesson version the keywords came from
	Covered, Total int
	Missed         []string
	Misconceptions []string
	CreatedAt      string
}

// Percent is the coverage rounded to a whole number.
func (r Row) Percent() int { return (r.Covered*100 + r.Total/2) / r.Total }

// Querier is satisfied by *sql.DB and *sql.Tx.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// List returns the topic's recalls, newest first; limit < 0 = all.
func List(ctx context.Context, q Querier, topicID int64, limit int) ([]Row, error) {
	rows, err := q.QueryContext(ctx, `SELECT a.id, f.rel_path, lv.version, a.covered, a.total, a.missed, a.misconceptions, a.created_at
		FROM recall_attempts a JOIN files f ON f.id = a.file_id JOIN lesson_versions lv ON lv.id = a.lesson_version_id
		WHERE a.topic_id = ? ORDER BY a.id DESC LIMIT ?`, topicID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		var rel, missed, misc string
		if err := rows.Scan(&r.ID, &rel, &r.Version, &r.Covered, &r.Total, &missed, &misc, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.File = path.Base(rel)
		if err := errors.Join(json.Unmarshal([]byte(missed), &r.Missed), json.Unmarshal([]byte(misc), &r.Misconceptions)); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
