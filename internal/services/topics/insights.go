package topics

import (
	"context"
	"time"
)

// CategoryShare is the points earned in one rubric category.
type CategoryShare struct {
	Category     string // correctness | completeness | concept | code_quality | reasoning
	Awarded, Max int
}

// WeekErrors counts error types reported in one week; Ago 0 is the 7 days up to now.
type WeekErrors struct {
	Ago    int
	Errors []ErrorCount
}

// Insights is the /insights page (T21.3).
type Insights struct {
	Categories []CategoryShare // weakest first
	Weeks      []WeekErrors    // Ago 0..11, newest first
}

// InsightWeeks is how many weeks of error types /insights shows.
const InsightWeeks = 12

// Insights aggregates, over active topics: points per rubric category from each exercise's latest
// evaluated item of the current set (a carried-over item points at that same evaluation, so nothing is
// counted twice; exercises flagged broken are left out), and error types per week from every
// evaluated item of the last 12 weeks.
func (s *Service) Insights(ctx context.Context, now time.Time) (*Insights, error) {
	out := &Insights{}
	rows, err := s.db.Reader().QueryContext(ctx, `
		WITH latest AS (
			SELECT i.id, ROW_NUMBER() OVER (PARTITION BY i.exercise_id ORDER BY a.attempt_no DESC) AS rn
			FROM attempt_items i JOIN attempts a ON a.id = i.attempt_id
			JOIN exercises e ON e.id = i.exercise_id JOIN exercise_sets es ON es.id = e.set_id AND es.is_current = 1
			JOIN topics t ON t.id = es.topic_id AND t.state = 'active'
			WHERE i.status = 'evaluated' AND e.id NOT IN (SELECT exercise_id FROM exercise_flags))
		SELECT c.category, SUM(c.awarded), SUM(c.max) FROM latest l JOIN attempt_criteria c ON c.attempt_item_id = l.id
		WHERE l.rn = 1 GROUP BY c.category ORDER BY CAST(SUM(c.awarded) AS REAL) / SUM(c.max), c.category`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var c CategoryShare
		if err := rows.Scan(&c.Category, &c.Awarded, &c.Max); err != nil {
			rows.Close()
			return nil, err
		}
		out.Categories = append(out.Categories, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for ago := 0; ago < InsightWeeks; ago++ {
		out.Weeks = append(out.Weeks, WeekErrors{Ago: ago})
	}
	rows, err = s.db.Reader().QueryContext(ctx, `
		SELECT CAST((julianday(?) - julianday(a.finished_at)) / 7 AS INTEGER) AS ago, j.value, COUNT(*)
		FROM attempt_items i JOIN attempts a ON a.id = i.attempt_id
		JOIN exercises e ON e.id = i.exercise_id JOIN exercise_sets es ON es.id = e.set_id
		JOIN topics t ON t.id = es.topic_id AND t.state = 'active', json_each(i.error_types) j
		WHERE i.status = 'evaluated' AND ago >= 0 AND ago < ?
		GROUP BY ago, j.value ORDER BY ago, COUNT(*) DESC, j.value`, now.UTC().Format(dbTime), InsightWeeks)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ago int
		var e ErrorCount
		if err := rows.Scan(&ago, &e.Type, &e.N); err != nil {
			return nil, err
		}
		out.Weeks[ago].Errors = append(out.Weeks[ago].Errors, e)
	}
	return out, rows.Err()
}
