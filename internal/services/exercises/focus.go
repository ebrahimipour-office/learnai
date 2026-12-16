package exercises

import (
	"context"
	"database/sql"
	"errors"
)

// Focus is what the topic's latest attempt got wrong (TDD §15.1); new exercises and drills aim at it.
type Focus struct {
	ErrorTypes []string   `json:"error_types"`     // most frequent first, at most 5
	Weak       []WeakItem `json:"weak_exercises"`  // lowest score first, at most 5
	Avoid      []string   `json:"avoid,omitempty"` // titles the user flagged broken (T21.2); not to be repeated
}

type WeakItem struct {
	Title string `json:"title"`
	Score int    `json:"score"`
}

// Weaknesses reads the Focus of the latest attempt on the topic's current set; ok is false when there is
// none (flagged titles alone also make it ok). Weak items scored under below; an unanswered item is unseen, not weak. Error types are counted as
// topics.Review counts them.
func Weaknesses(ctx context.Context, db *sql.DB, topicID int64, below float64) (f Focus, ok bool, err error) {
	f.Avoid, err = collect(ctx, db, `SELECT x.title FROM exercise_flags f JOIN exercises x ON x.id = f.exercise_id
		JOIN exercise_sets es ON es.id = x.set_id WHERE es.topic_id = ? AND es.is_current = 1 ORDER BY x.ord`, []any{topicID},
		func(r *sql.Rows) (v string, err error) {
			err = r.Scan(&v)
			return
		})
	if err != nil {
		return f, false, err
	}
	var attemptID int64
	err = db.QueryRowContext(ctx, `SELECT a.id FROM exercise_sets es JOIN attempts a ON a.set_id = es.id
		WHERE es.topic_id = ? AND es.is_current = 1 ORDER BY a.attempt_no DESC LIMIT 1`, topicID).Scan(&attemptID)
	if errors.Is(err, sql.ErrNoRows) {
		f.ErrorTypes, f.Weak = []string{}, []WeakItem{}
		return f, len(f.Avoid) > 0, nil
	}
	if err != nil {
		return f, false, err
	}
	f.ErrorTypes, err = collect(ctx, db, `SELECT j.value FROM attempt_items i JOIN json_each(i.error_types) j WHERE i.attempt_id = ?
		GROUP BY j.value ORDER BY COUNT(*) DESC, j.value LIMIT 5`, []any{attemptID}, func(r *sql.Rows) (v string, err error) {
		err = r.Scan(&v)
		return
	})
	if err != nil {
		return f, false, err
	}
	f.Weak, err = collect(ctx, db, `SELECT x.title, i.score FROM attempt_items i JOIN exercises x ON x.id = i.exercise_id
		WHERE i.attempt_id = ? AND i.status != 'unanswered' AND i.score < ? ORDER BY i.score, x.ord LIMIT 5`,
		[]any{attemptID, below}, func(r *sql.Rows) (w WeakItem, err error) {
			err = r.Scan(&w.Title, &w.Score)
			return
		})
	return f, err == nil, err
}

func collect[T any](ctx context.Context, db *sql.DB, q string, args []any, scan func(*sql.Rows) (T, error)) ([]T, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// RoadmapWeaknesses is Focus over the latest attempt on the current set of every active topic of the roadmap
// (T22.13): error types most frequent first (≤ 5) and the lowest-scored exercise titles (≤ 5). Exercises the
// user flagged as broken and unanswered ones are left out. Both lists are empty when nothing was evaluated.
func RoadmapWeaknesses(ctx context.Context, db *sql.DB, roadmapID int64, below float64) (f Focus, err error) {
	const latest = `SELECT a.id FROM topics t JOIN exercise_sets es ON es.topic_id = t.id AND es.is_current = 1
		JOIN attempts a ON a.set_id = es.id WHERE t.roadmap_id = ? AND t.state = 'active'
		AND a.attempt_no = (SELECT MAX(attempt_no) FROM attempts WHERE set_id = es.id)`
	const live = ` AND i.exercise_id NOT IN (SELECT exercise_id FROM exercise_flags)`
	scan := func(r *sql.Rows) (v string, err error) {
		err = r.Scan(&v)
		return
	}
	if f.ErrorTypes, err = collect(ctx, db, `SELECT j.value FROM attempt_items i JOIN json_each(i.error_types) j
		WHERE i.attempt_id IN (`+latest+`)`+live+` GROUP BY j.value ORDER BY COUNT(*) DESC, j.value LIMIT 5`, []any{roadmapID}, scan); err != nil {
		return f, err
	}
	f.Weak, err = collect(ctx, db, `SELECT x.title, i.score FROM attempt_items i JOIN exercises x ON x.id = i.exercise_id
		WHERE i.attempt_id IN (`+latest+`) AND i.status != 'unanswered' AND i.score < ?`+live+` ORDER BY i.score, x.title LIMIT 5`,
		[]any{roadmapID, below}, func(r *sql.Rows) (w WeakItem, err error) {
			err = r.Scan(&w.Title, &w.Score)
			return
		})
	return f, err
}
