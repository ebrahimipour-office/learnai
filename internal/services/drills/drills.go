// Package drills is the Predict → Run → Explain job handler (T16.4): the AI writes short Go programs
// ({drills:[{concept, program, explanation_markdown}]}), this package builds and runs each one in the closed
// sandbox (evaluation.RunProgram) and stores the real result as the answer key. No file is written.
package drills

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"learninghub/internal/ai"
	"learninghub/internal/ai/prompt"
	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/jobs"
	"learninghub/internal/schema"
	"learninghub/internal/services/evaluation"
	"learninghub/internal/services/exercises"
	"learninghub/internal/store"
	"learninghub/skills"
)

const (
	skillName = "output-predictor"
	runs      = 5 // a program printing the same thing 5 times counts as deterministic
)

// ErrRunTestsOff refuses a drills job while evaluation.run_tests is off: it is the only setting under which
// the app runs code.
var ErrRunTestsOff = fmt.Errorf("%w: %s", domain.ErrInvalidState, RunTestsOffText)

// RunTestsOffText and NoneRunnableText end up in jobs.error_message; the UI translates them (CR-92).
const (
	RunTestsOffText  = "تمرین پیش‌بینی خروجی برنامه را اجرا می‌کند و فقط با `evaluation.run_tests` روشن ساخته می‌شود"
	NoneRunnableText = "هیچ‌یک از برنامه‌های AI قابل اجرا نبود (import یا directive غیرمجاز، اتمام مهلت یا خروجی خالی)"
)

// Drill is one program the AI wrote; the answer key is not part of it.
type Drill struct {
	Concept     string `json:"concept"`
	Program     string `json:"program"`
	Explanation string `json:"explanation_markdown"`
	// Expected is the output the explanation assumes (T22.18). Optional; never stored or shown: a drill
	// whose real run disagrees is dropped, since its explanation would be wrong.
	Expected string `json:"expected_output,omitempty"`
}

type Service struct {
	DB         *store.DB
	Root       *fsx.Root
	Adapter    ai.Adapter
	Model      string
	Language   string
	Timeout    time.Duration // config jobs.timeout_lesson
	Stall      time.Duration // config jobs.stall_timeout
	MaxSource  int64         // config limits.max_source_bytes; caps lesson.md and source.md
	RunTests   bool          // config evaluation.run_tests
	RunTimeout time.Duration // config evaluation.test_timeout; shared by the runs of one program
}

// Handle is the jobs.Handler for domain.JobKindDrills.
func (s *Service) Handle(ctx context.Context, j jobs.Job) error {
	if !s.RunTests {
		return ErrRunTestsOff
	}
	db := s.DB.Writer()
	_, _ = db.ExecContext(ctx, `UPDATE jobs SET phase = 'prepare' WHERE id = ?`, j.ID)
	var title, lessonRel, sourceRel string
	var versionID int64
	err := db.QueryRowContext(ctx, `SELECT t.title, lv.id, lf.rel_path, COALESCE(sf.rel_path, '')
		FROM topics t JOIN lesson_versions lv ON lv.topic_id = t.id AND lv.is_current = 1 JOIN files lf ON lf.id = lv.file_id
		LEFT JOIN files sf ON sf.id = t.source_file_id WHERE t.id = ?`, j.TopicID).Scan(&title, &versionID, &lessonRel, &sourceRel)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: topic %d has no lesson", domain.ErrInvalidState, j.TopicID)
	}
	if err != nil {
		return err
	}
	focus, _, err := exercises.Weaknesses(ctx, s.DB.Reader(), j.TopicID, 0)
	if err != nil {
		return err
	}

	in := prompt.Input{JobID: j.ID, Task: ai.TaskDrills, Files: map[string][]byte{}}
	for _, f := range []struct {
		dst *[]byte
		rel string
	}{{&in.Agents, "AGENTS.md"}, {&in.Profile, "profile.md"}, {&in.Skill, skills.SkillRel(skillName)}} {
		if *f.dst, err = s.Root.ReadFile(f.rel); err != nil {
			return fmt.Errorf("reading %s: %w", f.rel, err)
		}
	}
	if in.Schema, err = schema.GetSchemaBytes("ai-drills-output.schema.json"); err != nil {
		return err
	}
	// The current bytes on disk: the user may have edited lesson.md or source.md.
	if in.Files["lesson.md"], err = prompt.ReadSource(s.Root, lessonRel, s.MaxSource); err != nil {
		return err
	}
	if sourceRel != "" {
		if in.Files["source.md"], err = prompt.ReadSource(s.Root, sourceRel, s.MaxSource); err != nil {
			return err
		}
	}
	existing := []string{}
	rows, err := db.QueryContext(ctx, `SELECT concept FROM drills WHERE topic_id = ? AND retired_at IS NULL ORDER BY id`, j.TopicID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return err
		}
		existing = append(existing, c)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if in.Files["task.json"], err = json.MarshalIndent(map[string]any{"topic": title, "language": s.Language, "error_types": focus.ErrorTypes, "existing_concepts": existing}, "", "  "); err != nil {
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

	var drills []Drill
	resp, err := ai.WatchValid(ctx, s.Adapter, req, nil, func(raw json.RawMessage) (err error) {
		drills, err = Validate(raw)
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

	// The answer key comes from running each program, never from the AI.
	if _, err := db.ExecContext(ctx, `UPDATE jobs SET phase = 'validate', progress_done = 0, progress_total = ? WHERE id = ?`, len(drills), j.ID); err != nil {
		return err
	}
	type kept struct {
		Drill
		kind, expected string
	}
	var keep []kept
	type dropped struct {
		Concept string `json:"concept"`
		Kind    string `json:"kind"`
		Reason  string `json:"reason"`
	}
	drop := []dropped{}
	for i, d := range drills {
		r := evaluation.RunProgram(ctx, s.Root, fmt.Sprintf("drill-%d-%d", j.ID, i+1), []byte(d.Program), runs, s.RunTimeout)
		if err := ai.CtxErr(ctx); err != nil {
			return err // cancelled or timed out mid-run: nothing is stored
		}
		switch {
		case r.Kind == evaluation.RunRejected || r.Kind == evaluation.RunTimeout:
			drop = append(drop, dropped{d.Concept, r.Kind, clip(r.Output, 300)})
		case strings.TrimSpace(r.Output) == "":
			drop = append(drop, dropped{d.Concept, r.Kind, "empty output"})
		case d.Expected != "" && (r.Kind != evaluation.RunOutput || lines(d.Expected) != lines(r.Output)):
			drop = append(drop, dropped{d.Concept, r.Kind, "real output differs from expected_output: " + clip(r.Output, 300)})
		default:
			keep = append(keep, kept{d, r.Kind, r.Output})
		}
		_, _ = db.ExecContext(ctx, `UPDATE jobs SET progress_done = ? WHERE id = ?`, i+1, j.ID)
	}
	for _, d := range drop {
		slog.Info("Drill dropped", "job", j.ID, "concept", d.Concept, "kind", d.Kind, "reason", d.Reason)
	}
	if len(keep) == 0 {
		return fmt.Errorf("%w: %s (%d)", ai.ErrInvalidOutput, NoneRunnableText, len(drills))
	}

	return j.Commit(ctx, func(ctx context.Context) error {
		return s.DB.WithTx(ctx, func(tx *sql.Tx) error {
			for _, d := range keep {
				if _, err := tx.ExecContext(ctx, `INSERT INTO drills (topic_id, lesson_version_id, concept, program, kind, expected, explanation_md, job_id)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, j.TopicID, versionID, d.Concept, d.Program, d.kind, d.expected, d.Explanation, j.ID); err != nil {
					return err
				}
			}
			ref, _ := json.Marshal(map[string]any{"lesson_version_id": versionID, "drills": len(keep), "dropped": drop})
			_, err := tx.ExecContext(ctx, `UPDATE jobs SET result_ref = ? WHERE id = ?`, string(ref), j.ID)
			return err
		})
	})
}

// Validate checks the AI output against its schema and trims each field; a drill with a blank field is
// dropped and no drill left is invalid output.
func Validate(raw json.RawMessage) ([]Drill, error) {
	if err := schema.ValidateAIDrillsOutput(raw); err != nil {
		return nil, fmt.Errorf("%w: %v", ai.ErrInvalidOutput, err)
	}
	var out struct {
		Drills []Drill `json:"drills"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%w: %v", ai.ErrInvalidOutput, err)
	}
	var drills []Drill
	for _, d := range out.Drills {
		d.Concept, d.Explanation = strings.TrimSpace(d.Concept), strings.TrimSpace(d.Explanation)
		if d.Concept != "" && strings.TrimSpace(d.Program) != "" && d.Explanation != "" {
			drills = append(drills, d)
		}
	}
	if len(drills) == 0 {
		return nil, fmt.Errorf("%w: no drill with a concept, a program and an explanation", ai.ErrInvalidOutput)
	}
	return drills, nil
}

// lines folds CRLF and trailing spaces, so only a real difference in what was printed counts.
func lines(s string) string {
	ls := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, l := range ls {
		ls[i] = strings.TrimRight(l, " \t")
	}
	return strings.TrimSpace(strings.Join(ls, "\n"))
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
