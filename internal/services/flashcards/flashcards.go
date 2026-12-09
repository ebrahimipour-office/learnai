// Package flashcards is the review card job handler (T11.3): the AI turns the current lesson's keywords into
// {cards:[{front, back}]} and this package stores them in the flashcards table. No file is written.
package flashcards

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/ai/prompt"
	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/jobs"
	"learninghub/internal/schema"
	"learninghub/internal/store"
	"learninghub/skills"
)

const skillName = "flashcard-generator"

// Card is one review card; both sides are Markdown.
type Card struct {
	Front string `json:"front"`
	Back  string `json:"back"`
}

type Service struct {
	DB         *store.DB
	Root       *fsx.Root
	Adapter    ai.Adapter
	Model      string
	Language   string
	Timeout    time.Duration // config jobs.timeout_lesson
	Stall      time.Duration // config jobs.stall_timeout
	MaxSource  int64         // config limits.max_source_bytes; caps lesson.md
	ScoreBelow float64       // config review.score_below; 0 = 70
}

// Params is jobs.params; AttemptID != 0 makes the cards from that attempt's weak reports (T20.8).
type Params struct {
	AttemptID int64 `json:"attempt_id,omitempty"`
}

// maxMistakeReports caps the reports sent to the AI.
const maxMistakeReports = 5

// Mistake is one evaluated item of an attempt scoring below the threshold, with its report file.
type Mistake struct {
	ExID, ReportRel string
}

// Querier is satisfied by *sql.DB and *sql.Tx.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Mistakes returns up to five lowest-scoring evaluated items of the attempt that has a report.
// domain.ErrNotFound: the attempt is not of this topic; domain.ErrInvalidInput: no weak item.
func Mistakes(ctx context.Context, q Querier, topicID, attemptID int64, below float64) ([]Mistake, error) {
	rows, err := q.QueryContext(ctx, `SELECT e.ex_id, f.rel_path
		FROM attempt_items i JOIN attempts a ON a.id = i.attempt_id JOIN exercise_sets es ON es.id = a.set_id
		JOIN exercises e ON e.id = i.exercise_id JOIN files f ON f.id = i.report_file
		WHERE a.id = ? AND es.topic_id = ? AND i.status = 'evaluated' AND i.score < ?
		ORDER BY i.score, e.ord LIMIT ?`, attemptID, topicID, below, maxMistakeReports)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Mistake
	for rows.Next() {
		var m Mistake
		if err := rows.Scan(&m.ExID, &m.ReportRel); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		var n int
		r2, err := q.QueryContext(ctx, `SELECT COUNT(*) FROM attempts a JOIN exercise_sets es ON es.id = a.set_id WHERE a.id = ? AND es.topic_id = ?`, attemptID, topicID)
		if err != nil {
			return nil, err
		}
		defer r2.Close()
		if r2.Next() {
			if err := r2.Scan(&n); err != nil {
				return nil, err
			}
		}
		if n == 0 {
			return nil, domain.ErrNotFound
		}
		return nil, fmt.Errorf("%w: no evaluated item below %v", domain.ErrInvalidInput, below)
	}
	return out, nil
}

// Handle is the jobs.Handler for domain.JobKindFlashcards.
func (s *Service) Handle(ctx context.Context, j jobs.Job) error {
	var p Params
	if err := json.Unmarshal(j.Params, &p); err != nil {
		return fmt.Errorf("%w: bad params: %v", domain.ErrInvalidInput, err)
	}
	db := s.DB.Writer()
	_, _ = db.ExecContext(ctx, `UPDATE jobs SET phase = 'prepare' WHERE id = ?`, j.ID)
	var title, lessonRel, keywords string
	var versionID int64
	err := db.QueryRowContext(ctx, `SELECT t.title, lv.id, lf.rel_path, lv.keywords
		FROM topics t JOIN lesson_versions lv ON lv.topic_id = t.id AND lv.is_current = 1 JOIN files lf ON lf.id = lv.file_id
		WHERE t.id = ?`, j.TopicID).Scan(&title, &versionID, &lessonRel, &keywords)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: topic %d has no lesson", domain.ErrInvalidState, j.TopicID)
	}
	if err != nil {
		return err
	}
	var kw []json.RawMessage
	if json.Unmarshal([]byte(keywords), &kw) != nil || len(kw) == 0 {
		return fmt.Errorf("%w: the current lesson has no keywords", domain.ErrInvalidState)
	}

	in := prompt.Input{JobID: j.ID, Task: ai.TaskFlashcards, Files: map[string][]byte{"keywords.json": []byte(keywords)}}
	for _, f := range []struct {
		dst *[]byte
		rel string
	}{{&in.Agents, "AGENTS.md"}, {&in.Profile, "profile.md"}, {&in.Skill, skills.SkillRel(skillName)}} {
		if *f.dst, err = s.Root.ReadFile(f.rel); err != nil {
			return fmt.Errorf("reading %s: %w", f.rel, err)
		}
	}
	if in.Schema, err = schema.GetSchemaBytes("ai-flashcards-output.schema.json"); err != nil {
		return err
	}
	if in.Files["lesson.md"], err = prompt.ReadSource(s.Root, lessonRel, s.MaxSource); err != nil {
		return err
	}
	source := "lesson"
	if p.AttemptID != 0 {
		source = "mistake"
		ms, err := Mistakes(ctx, db, j.TopicID, p.AttemptID, cmp.Or(s.ScoreBelow, 70))
		if err != nil {
			return err
		}
		var reports []byte // one data file; the rubric is never sent (§16.3)
		for _, m := range ms {
			b, err := prompt.ReadSource(s.Root, m.ReportRel, s.MaxSource)
			if err != nil {
				return err
			}
			reports = append(append(reports, "\n\n===== "+m.ExID+" =====\n\n"...), b...)
		}
		in.Files["report.md"] = reports
	}
	existing, err := column(ctx, db, `SELECT front FROM flashcards WHERE topic_id = ? AND retired_at IS NULL ORDER BY id`, j.TopicID)
	if err != nil {
		return err
	}
	if in.Files["task.json"], err = json.MarshalIndent(map[string]any{"topic": title, "language": s.Language, "existing_fronts": existing, "source": source}, "", "  "); err != nil {
		return err
	}
	req, err := (&prompt.Composer{Root: s.Root}).Compose(in)
	if err != nil {
		return err
	}
	model := ai.ModelFor(s.Adapter, s.Model)
	req.Model, req.Timeout, req.StallTimeout = model, s.Timeout, s.Stall
	inputs, _ := json.Marshal(in.Files)
	if _, err := db.ExecContext(ctx, `UPDATE jobs SET phase = 'ai', inputs_fingerprint = ?, adapter = ?, model = ?, skill = ?, skill_version = ? WHERE id = ?`,
		fsx.HashBytes(inputs), s.Adapter.Name(), model, req.Skill.Name, req.Skill.Version, j.ID); err != nil {
		return err
	}

	var cards []Card
	resp, err := ai.WatchValid(ctx, s.Adapter, req, nil, func(raw json.RawMessage) (err error) {
		cards, err = Validate(raw)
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

	return j.Commit(ctx, func(ctx context.Context) error {
		return s.DB.WithTx(ctx, func(tx *sql.Tx) error {
			for _, c := range cards {
				if _, err := tx.ExecContext(ctx, `INSERT INTO flashcards (topic_id, lesson_version_id, front, back, job_id, source, attempt_id) VALUES (?, ?, ?, ?, ?, ?, ?)`,
					j.TopicID, versionID, c.Front, c.Back, j.ID, source, sql.NullInt64{Int64: p.AttemptID, Valid: p.AttemptID != 0}); err != nil {
					return err
				}
			}
			ref, _ := json.Marshal(map[string]int64{"lesson_version_id": versionID, "cards": int64(len(cards))})
			_, err := tx.ExecContext(ctx, `UPDATE jobs SET result_ref = ? WHERE id = ?`, string(ref), j.ID)
			return err
		})
	})
}

// column returns the first column of every row of q.
func column(ctx context.Context, db *sql.DB, q string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Validate checks the AI output against its schema, trims both sides and drops cards with a blank side;
// no card left is invalid output.
func Validate(raw json.RawMessage) ([]Card, error) {
	if err := schema.ValidateAIFlashcardsOutput(raw); err != nil {
		return nil, fmt.Errorf("%w: %v", ai.ErrInvalidOutput, err)
	}
	var out struct {
		Cards []Card `json:"cards"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%w: %v", ai.ErrInvalidOutput, err)
	}
	var cards []Card
	for _, c := range out.Cards {
		c.Front, c.Back = strings.TrimSpace(c.Front), strings.TrimSpace(c.Back)
		if c.Front != "" && c.Back != "" {
			cards = append(cards, c)
		}
	}
	if len(cards) == 0 {
		return nil, fmt.Errorf("%w: no card with both sides", ai.ErrInvalidOutput)
	}
	return cards, nil
}
