package topics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"learninghub/internal/domain"
)

// Batch is what one batch job request covers (T17.3, TDD §15.3).
type Batch struct {
	Roadmap, Group string  // titles; Group is "" for the whole roadmap
	IDs            []int64 // eligible free topics in roadmap order
	Skipped        int     // would be eligible but archived or with a queued/running job
}

// batchNeeds is the content condition per kind: lesson ⇒ no current lesson; exercises ⇒ a lesson and no current set.
var batchNeeds = map[domain.JobKind]string{
	domain.JobKindLesson: `NOT EXISTS (SELECT 1 FROM lesson_versions l WHERE l.topic_id = t.id AND l.is_current = 1)`,
	domain.JobKindExercises: `EXISTS (SELECT 1 FROM lesson_versions l WHERE l.topic_id = t.id AND l.is_current = 1)
		AND NOT EXISTS (SELECT 1 FROM exercise_sets s WHERE s.topic_id = t.id AND s.is_current = 1)`,
}

// BatchTopics lists roadmapID's topics a kind job would be queued for; groupID > 0 limits it to that
// group and its subgroups. An unknown roadmap, or a group of another roadmap, is domain.ErrNotFound.
func (s *Service) BatchTopics(ctx context.Context, roadmapID, groupID int64, kind domain.JobKind) (Batch, error) {
	var b Batch
	need, ok := batchNeeds[kind]
	if !ok {
		return b, fmt.Errorf("%w: batch kind %q", domain.ErrInvalidState, kind)
	}
	db := s.db.Reader()
	err := db.QueryRowContext(ctx, `SELECT title FROM roadmaps WHERE id = ?`, roadmapID).Scan(&b.Roadmap)
	if err == nil && groupID > 0 {
		err = db.QueryRowContext(ctx, `SELECT title FROM groups WHERE id = ? AND roadmap_id = ?`, groupID, roadmapID).Scan(&b.Group)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return b, domain.ErrNotFound
	}
	if err != nil {
		return b, err
	}
	rows, err := db.QueryContext(ctx, `WITH RECURSIVE sub(id) AS (
		  SELECT id FROM groups WHERE id = ?1
		  UNION ALL SELECT g.id FROM groups g JOIN sub ON g.parent_id = sub.id)
		SELECT t.id, t.state = 'active'
		       AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.topic_id = t.id AND j.status IN ('queued','running'))
		FROM topics t
		WHERE t.roadmap_id = ?2 AND (?1 = 0 OR t.group_id IN (SELECT id FROM sub)) AND `+need+`
		ORDER BY t.ord`, groupID, roadmapID)
	if err != nil {
		return b, fmt.Errorf("listing batch topics: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var free bool
		if err := rows.Scan(&id, &free); err != nil {
			return b, err
		}
		if free {
			b.IDs = append(b.IDs, id)
		} else {
			b.Skipped++
		}
	}
	return b, rows.Err()
}

// BatchQueued returns the still-queued jobs of batch (its first job's id) on roadmapID's topics.
// The first job gets its "batch" key just after it is queued; j.id also matches batches queued before CR-67.
func (s *Service) BatchQueued(ctx context.Context, roadmapID, batch int64) ([]int64, error) {
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT j.id FROM jobs j JOIN topics t ON t.id = j.topic_id
		WHERE t.roadmap_id = ? AND j.status = 'queued' AND (j.id = ?2 OR json_extract(j.params, '$.batch') = ?2)
		ORDER BY j.id`, roadmapID, batch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
