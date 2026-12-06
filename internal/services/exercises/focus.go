package exercises

import (
	"context"
	"database/sql"
	"errors"
)

// Focus is what the topic's latest attempt got wrong (TDD §15.1); new exercises and drills aim at it.
type Focus struct {
	ErrorTypes []string   `json:"error_types"`    // most frequent first, at most 5
	Weak       []WeakItem `json:"weak_exercises"` // lowest score first, at most 5
}

type WeakItem struct {
	Title string `json:"title"`
	Score int    `json:"score"`
}

// Weaknesses reads the Focus of the latest attempt on the topic's current set; ok is false when there is
// none. Weak items scored under below; an unanswered item is unseen, not weak. Error types are counted as
// topics.Review counts them.
func Weaknesses(ctx context.Context, db *sql.DB, topicID int64, below float64) (f Focus, ok bool, err error) {
	var attemptID int64
	err = db.QueryRowContext(ctx, `SELECT a.id FROM exercise_sets es JOIN attempts a ON a.set_id = es.id
		WHERE es.topic_id = ? AND es.is_current = 1 ORDER BY a.attempt_no DESC LIMIT 1`, topicID).Scan(&attemptID)
	if errors.Is(err, sql.ErrNoRows) {
		return Focus{ErrorTypes: []string{}, Weak: []WeakItem{}}, false, nil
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
