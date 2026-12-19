package topics

import (
	"context"
	"database/sql"
	"errors"
	"learninghub/internal/services/lessons"
	"strconv"

	"learninghub/internal/domain"
)

// Panel is one topic with its lesson versions (topic panel, T3.8).
type Panel struct {
	ID                    int64
	Title, Group, Roadmap string
	Status, State, Origin string
	Busy                  bool            // has a queued or running job of any kind: every action button is disabled
	Lessons               []LessonVersion // newest first
	Source                *Source         // chapter source text (§12.9); nil = topic has none
	Ancestors             []Ref           // tree rule: root first, ending at the parent (§13.6)
	Children              []Ref           // tree rule: direct sub-records in document order
	Prev, Next            *Ref            // T9.9: neighbouring active topics of the roadmap in tree order; nil at the ends
}

// Ref links to another topic.
type Ref struct {
	ID       int64
	Title    string
	Archived bool
}

// Source is a chapter's source.md and its line range in the roadmap revision.
type Source struct {
	FileID     int64
	RelPath    string
	Start, End int64
}

type LessonVersion struct {
	Version   int64
	RelPath   string // lesson.md for the current version, lesson/history/... for older ones
	Current   bool
	Model     string
	CreatedAt string
	Note      string // learner note that steered this version (T20.3); "" = none
}

// Scope is the job scope key of a topic.
func Scope(id int64) string { return "topic:" + strconv.FormatInt(id, 10) }

// Panel returns topic id or domain.ErrNotFound.
func (s *Service) Panel(ctx context.Context, id int64) (*Panel, error) {
	p := &Panel{ID: id}
	var srcID sql.NullInt64
	var roadmapID int64
	var ord float64
	src := Source{}
	err := s.db.Reader().QueryRowContext(ctx, `
		SELECT t.title, COALESCE(g.title, ''), r.title, t.status, t.state, t.origin,
		       EXISTS (SELECT 1 FROM jobs j WHERE j.topic_id = t.id AND j.status IN ('queued','running')),
		       f.id, COALESCE(f.rel_path, ''), COALESCE(t.source_start_line, 0), COALESCE(t.source_end_line, 0),
		       t.roadmap_id, t.ord
		FROM topics t JOIN roadmaps r ON r.id = t.roadmap_id LEFT JOIN groups g ON g.id = t.group_id
		LEFT JOIN files f ON f.id = t.source_file_id
		WHERE t.id = ?`, id).Scan(&p.Title, &p.Group, &p.Roadmap, &p.Status, &p.State, &p.Origin, &p.Busy,
		&srcID, &src.RelPath, &src.Start, &src.End, &roadmapID, &ord)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if srcID.Valid {
		src.FileID = srcID.Int64
		p.Source = &src
	}
	if err := s.refs(ctx, &p.Ancestors, `
		WITH RECURSIVE up(id, depth) AS (
		  SELECT parent_id, 1 FROM topics WHERE id = ? AND parent_id IS NOT NULL
		  UNION ALL SELECT t.parent_id, up.depth + 1 FROM topics t JOIN up ON t.id = up.id
		  WHERE t.parent_id IS NOT NULL AND up.depth < 64)
		SELECT t.id, t.title, t.state = 'archived' FROM up JOIN topics t ON t.id = up.id ORDER BY up.depth DESC`, id); err != nil {
		return nil, err
	}
	if err := s.refs(ctx, &p.Children, `
		SELECT id, title, state = 'archived' FROM topics WHERE parent_id = ? ORDER BY ord`, id); err != nil {
		return nil, err
	}
	// ord is the roadmap-wide document order (parents precede children), the order topics.List uses.
	if p.Prev, err = s.neighbour(ctx, `SELECT id, title FROM topics WHERE roadmap_id = ? AND state = 'active' AND ord < ?
		ORDER BY ord DESC LIMIT 1`, roadmapID, ord); err != nil {
		return nil, err
	}
	if p.Next, err = s.neighbour(ctx, `SELECT id, title FROM topics WHERE roadmap_id = ? AND state = 'active' AND ord > ?
		ORDER BY ord LIMIT 1`, roadmapID, ord); err != nil {
		return nil, err
	}
	return p, s.lessons(ctx, p)
}

// JobPanel is the part of Panel the polled job card shows (ID, Title, Busy, Lessons), in two queries (T13.10).
func (s *Service) JobPanel(ctx context.Context, id int64) (*Panel, error) {
	p := &Panel{ID: id}
	err := s.db.Reader().QueryRowContext(ctx, `
		SELECT t.title, EXISTS (SELECT 1 FROM jobs j WHERE j.topic_id = t.id AND j.status IN ('queued','running'))
		FROM topics t WHERE t.id = ?`, id).Scan(&p.Title, &p.Busy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return p, s.lessons(ctx, p)
}

func (s *Service) lessons(ctx context.Context, p *Panel) error {
	rows, err := s.db.Reader().QueryContext(ctx, `
		SELECT v.version, f.rel_path, v.is_current, COALESCE(v.model, ''), v.created_at, COALESCE(json_extract(j.params, '$.note'), '')
		FROM lesson_versions v JOIN files f ON f.id = v.file_id LEFT JOIN jobs j ON j.id = v.job_id
		WHERE v.topic_id = ? ORDER BY v.version DESC`, p.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var v LessonVersion
		if err := rows.Scan(&v.Version, &v.RelPath, &v.Current, &v.Model, &v.CreatedAt, &v.Note); err != nil {
			return err
		}
		p.Lessons = append(p.Lessons, v)
	}
	return rows.Err()
}

func (s *Service) refs(ctx context.Context, dst *[]Ref, query string, id int64) error {
	rows, err := s.db.Reader().QueryContext(ctx, query, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r Ref
		if err := rows.Scan(&r.ID, &r.Title, &r.Archived); err != nil {
			return err
		}
		*dst = append(*dst, r)
	}
	return rows.Err()
}

// neighbour returns the one topic query finds, or nil when there is none.
func (s *Service) neighbour(ctx context.Context, query string, args ...any) (*Ref, error) {
	r := &Ref{}
	err := s.db.Reader().QueryRowContext(ctx, query, args...).Scan(&r.ID, &r.Title)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// SetArchived archives or restores topic id by hand (T9.12). Only topics.state changes: no file is
// touched. A topic with a queued or running job gives domain.ErrScopeBusy; an unknown id ErrNotFound.
func (s *Service) SetArchived(ctx context.Context, id int64, archived bool) error {
	state := "active"
	if archived {
		state = "archived"
	}
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var busy bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM jobs WHERE topic_id = ? AND status IN ('queued','running'))
			FROM topics WHERE id = ?`, id, id).Scan(&busy)
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrNotFound
		}
		if err != nil {
			return err
		}
		if busy {
			return domain.ErrScopeBusy
		}
		_, err = tx.ExecContext(ctx, `UPDATE topics SET state = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')
			WHERE id = ? AND state <> ?`, state, id, state)
		return err
	})
}

// LessonChildren counts the active sub-topics of id that have a current lesson (mixed practice, T21.4).
func (s *Service) LessonChildren(ctx context.Context, id int64) (n int, err error) {
	err = s.db.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM topics t WHERE t.parent_id = ? AND t.state = 'active'
		AND EXISTS (SELECT 1 FROM lesson_versions v WHERE v.topic_id = t.id AND v.is_current = 1)`, id).Scan(&n)
	return n, err
}

// GoTopic tells whether the topic, or with children one of its active sub-topics, has a current exercise
// with a .go answer file (F-26): output drills and chapter projects only build and run Go.
func (s *Service) GoTopic(ctx context.Context, id int64, children bool) (ok bool, err error) {
	err = s.db.Reader().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM exercise_sets es
		JOIN exercises e ON e.set_id = es.id JOIN files f ON f.id = e.answer_file_id
		WHERE es.is_current = 1 AND f.rel_path LIKE '%.go'
		AND (es.topic_id = ?1 OR (?2 AND es.topic_id IN (SELECT id FROM topics WHERE parent_id = ?1 AND state = 'active'))))`,
		id, children).Scan(&ok)
	return ok, err
}

// HasLessonHistory tells whether a lesson of the topic could be told anything about the learner (T22.13);
// the "use my results" checkbox is hidden when not.
func (s *Service) HasLessonHistory(ctx context.Context, id int64) (bool, error) {
	var rm int64
	if err := s.db.Reader().QueryRowContext(ctx, `SELECT roadmap_id FROM topics WHERE id = ?`, id).Scan(&rm); err != nil {
		return false, err
	}
	known, hard, err := lessons.History(ctx, s.db.Reader(), rm, id)
	return len(known)+len(hard) > 0, err
}
