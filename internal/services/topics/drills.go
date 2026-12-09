package topics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"learninghub/internal/domain"
)

// Drill is one Predict → Run → Explain program of the topic (T16.5); the answer key is not part of it.
type Drill struct {
	ID               int64
	Concept, Program string
	Box              int
}

// DrillSet is the lesson tab's «پیش‌بینی خروجی» section.
type DrillSet struct {
	Total int     // drills of the topic, any lesson version: the key comes from a real run, so it never goes stale
	Due   []Drill // due at now, oldest due first

	Calibration   []Calibration // T16.6: confidence levels with answers, low first; nil = no answers
	Overconfident bool          // «زیاد» answers are right less than 60% of the time
}

// Calibration is how often the answers given at one confidence level were right.
type Calibration struct {
	Confidence, N, Correct, Percent int // Percent is rounded down
}

// Drills returns the topic's drills, the ones due at now and the confidence calibration of their answers.
func (s *Service) Drills(ctx context.Context, topicID int64, now time.Time) (*DrillSet, error) {
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT id, concept, program, box, due_at <= ? FROM drills
		WHERE topic_id = ? AND retired_at IS NULL ORDER BY due_at, id`, now.UTC().Format(dbTime), topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	d := &DrillSet{}
	for rows.Next() {
		var x Drill
		var due bool
		if err := rows.Scan(&x.ID, &x.Concept, &x.Program, &x.Box, &due); err != nil {
			return nil, err
		}
		d.Total++
		if due {
			d.Due = append(d.Due, x)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.db.Reader().QueryContext(ctx, `SELECT a.confidence, COUNT(*), SUM(a.correct) FROM drill_answers a
		JOIN drills d ON d.id = a.drill_id WHERE d.topic_id = ? GROUP BY a.confidence ORDER BY a.confidence`, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Calibration
		if err := rows.Scan(&c.Confidence, &c.N, &c.Correct); err != nil {
			return nil, err
		}
		c.Percent = c.Correct * 100 / c.N
		d.Overconfident = d.Overconfident || c.Confidence == 3 && c.Correct*100 < 60*c.N
		d.Calibration = append(d.Calibration, c)
	}
	return d, rows.Err()
}

// DueDrills lists active topics with drills due at now, most due first.
func (s *Service) DueDrills(ctx context.Context, now time.Time) ([]DueTopic, error) {
	return s.dueTopics(ctx, `SELECT t.id, t.title, COUNT(*)`+dueDrillsFrom+` GROUP BY t.id ORDER BY COUNT(*) DESC, t.id`, now)
}

// DrillChoices are the answers a prediction picks from; the same values as drills.kind.
var DrillChoices = map[string]bool{"output": true, "nondeterministic": true, "compile_error": true}

// AnswerDrill records a prediction of a due drill and moves the drill to its next Leitner box. A drill of
// another topic is domain.ErrNotFound. A drill no longer due was just answered (a double-click), so nothing
// is recorded and its latest answer is returned; 0 = it has none.
func (s *Service) AnswerDrill(ctx context.Context, topicID, drillID int64, choice, prediction string, confidence int, now time.Time) (answerID int64, err error) {
	if !DrillChoices[choice] || confidence < 1 || confidence > 3 {
		return 0, fmt.Errorf("%w: choice %q, confidence %d", domain.ErrInvalidInput, choice, confidence)
	}
	if choice != "output" {
		prediction = ""
	}
	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var kind, expected string
		var box int
		var due bool
		var stab, diff sql.NullFloat64
		var last sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT kind, expected, box, due_at <= ?, stability, difficulty, last_review_at FROM drills WHERE id = ? AND topic_id = ? AND retired_at IS NULL`,
			now.UTC().Format(dbTime), drillID, topicID).Scan(&kind, &expected, &box, &due, &stab, &diff, &last)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: drill %d", domain.ErrNotFound, drillID)
		}
		if err != nil {
			return err
		}
		if !due {
			err := tx.QueryRowContext(ctx, `SELECT id FROM drill_answers WHERE drill_id = ? ORDER BY id DESC LIMIT 1`, drillID).Scan(&answerID)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		correct := choice == kind && (kind != "output" || DiffLine(prediction, expected) == 0)
		grade := 1 // wrong = Again; right = Hard/Good/Easy by confidence 1/2/3
		if correct {
			grade = confidence + 1
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO drill_answers (drill_id, prediction, choice, confidence, correct, grade) VALUES (?, ?, ?, ?, ?, ?)`,
			drillID, prediction, choice, confidence, correct, grade)
		if err != nil {
			return err
		}
		if answerID, err = res.LastInsertId(); err != nil {
			return err
		}
		box, _ = NextBox(box, correct)
		st, d, wait := Schedule(stab, diff, last, grade, now, s.retention())
		_, err = tx.ExecContext(ctx, `UPDATE drills SET box = ?, due_at = ?, stability = ?, difficulty = ?, last_review_at = ? WHERE id = ?`,
			box, now.Add(wait).UTC().Format(dbTime), st, d, now.UTC().Format(dbTime), drillID)
		return err
	})
	return answerID, err
}

// DrillAnswer is one recorded prediction with the drill's real result, for the reveal after answering.
type DrillAnswer struct {
	Concept, Program, Kind, Expected, Explanation string
	Choice, Prediction                            string
	Confidence, Box                               int
	Correct                                       bool
}

// DrillAnswer returns an answer of a drill of the topic; another topic's answer is domain.ErrNotFound.
func (s *Service) DrillAnswer(ctx context.Context, topicID, answerID int64) (*DrillAnswer, error) {
	a := &DrillAnswer{}
	err := s.db.Reader().QueryRowContext(ctx, `SELECT d.concept, d.program, d.kind, d.expected, d.explanation_md, a.choice, a.prediction,
		a.confidence, d.box, a.correct FROM drill_answers a JOIN drills d ON d.id = a.drill_id WHERE a.id = ? AND d.topic_id = ?`,
		answerID, topicID).Scan(&a.Concept, &a.Program, &a.Kind, &a.Expected, &a.Explanation, &a.Choice, &a.Prediction,
		&a.Confidence, &a.Box, &a.Correct)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: drill answer %d", domain.ErrNotFound, answerID)
	}
	return a, err
}

// DiffLine compares a predicted output with the real one and returns the first differing line (1-based),
// 0 = the same. CRLF counts as LF; trailing spaces of each line and trailing blank lines are ignored.
func DiffLine(predicted, actual string) int {
	p, a := outputLines(predicted), outputLines(actual)
	for i := range max(len(p), len(a)) {
		if i >= len(p) || i >= len(a) || p[i] != a[i] {
			return i + 1
		}
	}
	return 0
}

func outputLines(s string) []string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t\r")
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
