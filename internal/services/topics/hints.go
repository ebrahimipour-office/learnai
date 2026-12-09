package topics

import (
	"context"
	"database/sql"
	"errors"

	"learninghub/internal/domain"
)

// CurrentExercise returns the row id of exercise exID in the topic's current set and that set's rubric
// path (T17.5); domain.ErrNotFound when the topic has no current set or the set has no such exercise.
func (s *Service) CurrentExercise(ctx context.Context, topicID int64, exID string) (id int64, rubricRel string, err error) {
	err = s.db.Reader().QueryRowContext(ctx, `
		SELECT e.id, f.rel_path FROM exercises e
			JOIN exercise_sets x ON x.id = e.set_id AND x.is_current = 1
			JOIN files f ON f.id = x.rubric_file
		WHERE x.topic_id = ? AND e.ex_id = ?`, topicID, exID).Scan(&id, &rubricRel)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", domain.ErrNotFound
	}
	return id, rubricRel, err
}

// RevealHint records hint level of an exercise only when it is the next one and exists (level == revealed+1 <= n);
// any other level, such as a repeated click, changes nothing.
func (s *Service) RevealHint(ctx context.Context, exerciseID int64, level, n int) error {
	_, err := s.db.Writer().ExecContext(ctx, `
		INSERT OR IGNORE INTO hint_reveals (exercise_id, level)
		SELECT ?1, ?2 WHERE ?2 <= ?3 AND ?2 = 1 + (SELECT COALESCE(MAX(level), 0) FROM hint_reveals WHERE exercise_id = ?1)`,
		exerciseID, level, n)
	return err
}

// SetBroken flags or unflags an exercise of the current set as broken (T21.2). The reason stays in the DB
// and never reaches the evaluator (RK5).
func (s *Service) SetBroken(ctx context.Context, exerciseID int64, broken bool, reason string) error {
	q, args := `DELETE FROM exercise_flags WHERE exercise_id = ?`, []any{exerciseID}
	if broken {
		q, args = `INSERT OR IGNORE INTO exercise_flags (exercise_id, reason) VALUES (?, ?)`, []any{exerciseID, reason}
	}
	tx, err := s.db.Writer().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		action := map[bool]string{true: "flag_exercise", false: "unflag_exercise"}[broken]
		if _, err := tx.ExecContext(ctx, `INSERT INTO audit_log (action, target_type, target_id) VALUES (?, 'exercise', ?)`, action, exerciseID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
