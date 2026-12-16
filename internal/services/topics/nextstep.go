package topics

import (
	"context"
	"database/sql"
	"errors"
)

// Step kinds of an evaluated topic (T22.9).
const (
	StepNext    = "next"    // mastered: go to the next chapter
	StepEnd     = "end"     // mastered, no chapter left
	StepPartial = "partial" // latest attempt answered only part: back to the answers tab
	StepFix     = "fix"     // below mastery, or compile/tests failed: read the report, cards, focused set
)

// Step is the one suggestion shown for an evaluated topic. Next is the following chapter (nil at the end);
// under StepFix it is the "go on anyway" link.
type Step struct {
	ID   int64
	Kind string
	Next *Ref
}

// NextStep decides from the latest attempt on the current set, with the same rule as masteredSQL, so the
// roadmap count, the topic page and /topics cannot disagree. Read-only; no job is started.
func (s *Service) NextStep(ctx context.Context, id int64, masteryAt float64) (*Step, error) {
	var score float64
	var partial, flagged bool
	err := s.db.Reader().QueryRowContext(ctx, latestAttempt+`
		SELECT topic_score, is_partial, flagged FROM latest WHERE topic_id = ? AND rn = 1`, id).Scan(&score, &partial, &flagged)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	st := &Step{ID: id, Kind: StepNext}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// no attempt on the current set (status said evaluated): nothing to fix
	case partial:
		st.Kind = StepPartial
	case score < masteryAt || flagged:
		st.Kind = StepFix
	}
	if st.Kind == StepPartial {
		return st, nil
	}
	if st.Next, err = s.neighbour(ctx, `SELECT n.id, n.title FROM topics t JOIN topics n ON n.roadmap_id = t.roadmap_id
		AND n.state = 'active' AND n.ord > t.ord WHERE t.id = ? ORDER BY n.ord LIMIT 1`, id); err != nil {
		return nil, err
	}
	if st.Next == nil && st.Kind == StepNext {
		st.Kind = StepEnd
	}
	return st, nil
}
