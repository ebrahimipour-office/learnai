// Package topics serves the topic list (R2.4, T2.6).
package topics

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/jobs"
	"learninghub/internal/roadmap"
	"learninghub/internal/services/lessons"
	"learninghub/internal/store"
)

// Filter narrows the list. Empty fields match everything.
type Filter struct {
	Query     string  // matched against titles and lesson text after lessons.SearchFold
	Status    string  // topics.status
	Archived  bool    // also list archived topics (T9.12); hidden by default
	MasteryAt float64 // config review.mastery_at; 0 = 85 (T20.5)
}

// Node is a roadmap, a group or a topic. A topic's Items are its tree-rule children (§13.6).
type Node struct {
	Kind  string // "roadmap" | "group" | "topic"
	ID    int64
	Title string
	Items []*Node

	// Topic fields
	Status, State, Origin string
	Score                 sql.NullFloat64 // latest attempt of the current exercise set
	Partial               bool
	Mastered              bool   // T20.5: latest attempt is full, unflagged and at or above the threshold
	Busy                  bool   // has a queued or running job
	Missing               int    // registered files last seen missing by sync
	InLesson              bool   // the query matched only the current lesson's text (T9.15)
	Query                 string // the search that listed it, carried to the topic page for highlighting (T10.16)

	// Roadmap fields (T9.8): over all active topics of the roadmap, whatever the filter
	Done, Total int             // evaluated / all active topics
	MasteredN   int             // of Total (T20.5)
	Avg         sql.NullFloat64 // mean latest score of the topics that have one
	NextID      int64           // first active topic in roadmap order with work under way, else the first not started (T10.4); 0 = all done
	NextTitle   string

	// Target and pace (T21.9); Target "" = no date set, and nothing else here is shown.
	Target        string  // YYYY-MM-DD, local calendar date
	Left          int     // Total - MasteredN
	Overdue       bool    // Target is before today and topics are left
	NeedPerWeek   float64 // topics to master per week to finish by Target
	RecentPerWeek float64 // topics mastered per week over the last 4 weeks
}

// latestAttempt ranks each topic's attempts on its current exercise set, newest first (rn = 1).
const latestAttempt = `
		WITH latest AS (
		  SELECT s.topic_id, a.topic_score, a.is_partial, a.finished_at,
		         EXISTS (SELECT 1 FROM attempt_items i, json_each(i.flags) f WHERE i.attempt_id = a.id AND f.value IN ('compile_failed', 'tests_failed')) AS flagged,
		         ROW_NUMBER() OVER (PARTITION BY s.topic_id ORDER BY a.attempt_no DESC) AS rn
		  FROM attempts a JOIN exercise_sets s ON s.id = a.set_id AND s.is_current = 1)`

// masteredSQL is true for a topic whose latest attempt (alias l) is full, unflagged and scores at least ? (T20.5).
const masteredSQL = `COALESCE(l.topic_score >= ? AND NOT l.is_partial AND NOT l.flagged, 0)`

type Service struct {
	db   *store.DB
	root *fsx.Root // topics/ folders, for NextTopicSeq on suggestion accept
	// Retention is the FSRS target recall (config review.retention); 0 = DefaultRetention.
	Retention float64
	// Zone is where a day starts, for the pace to a target date; nil = the machine's zone (T24.10).
	Zone    func() *time.Location
	notesMu sync.Mutex // one note save at a time: the sha check and the next file number (T21.5)
}

func (s *Service) retention() float64 { return cmp.Or(s.Retention, DefaultRetention) }

func (s *Service) now() time.Time {
	if s.Zone == nil {
		return time.Now()
	}
	return time.Now().In(s.Zone())
}

func NewService(db *store.DB, root *fsx.Root) *Service { return &Service{db: db, root: root} }

// List returns roadmaps → groups → topics in import order, keeping only branches with a matching
// topic. total is the number of topics before filtering, so the page can tell "no match" from "empty".
func (s *Service) List(ctx context.Context, f Filter) (tree []*Node, matched, total int, err error) {
	q := roadmap.Normalize(f.Query)
	mastery := cmp.Or(f.MasteryAt, 85)
	if err = s.db.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM topics`).Scan(&total); err != nil {
		return nil, 0, 0, err
	}

	type group struct {
		parent sql.NullInt64
		title  string
		node   *Node
	}
	groups := map[int64]*group{}
	grows, err := s.db.Reader().QueryContext(ctx, `SELECT id, parent_id, title FROM groups`)
	if err != nil {
		return nil, 0, 0, err
	}
	for grows.Next() {
		var id int64
		g := &group{}
		if err := grows.Scan(&id, &g.parent, &g.title); err != nil {
			grows.Close()
			return nil, 0, 0, err
		}
		groups[id] = g
	}
	grows.Close()
	if err := grows.Err(); err != nil {
		return nil, 0, 0, err
	}

	// lq is the spacing- and diacritic-insensitive form matched against titles and lesson text.
	lq := lessons.SearchFold(q)
	if lq == "" { // a query of only diacritics would otherwise match everything
		lq = q
	}
	var matchingGroups map[int64]bool
	if q != "" {
		matchingGroups = make(map[int64]bool)
		for id, g := range groups {
			if strings.Contains(lessons.SearchFold(g.title), lq) {
				matchingGroups[id] = true
			}
		}
		changed := true
		for changed {
			changed = false
			for id, g := range groups {
				if !matchingGroups[id] && g.parent.Valid && matchingGroups[g.parent.Int64] {
					matchingGroups[id] = true
					changed = true
				}
			}
		}
	}

	baseQuery := latestAttempt + `
		SELECT r.id, r.title, t.id, t.group_id, t.parent_id, t.title, t.status, t.state, t.origin, l.topic_score, COALESCE(l.is_partial, 0), COALESCE(l.flagged, 0),
		       IN_LESSON,
		       EXISTS (SELECT 1 FROM jobs j WHERE j.topic_id = t.id AND j.status IN ('queued','running')),
		       (SELECT COUNT(*) FROM files f WHERE f.topic_id = t.id AND f.presence = 'missing')
		FROM topics t
		JOIN roadmaps r ON r.id = t.roadmap_id
		LEFT JOIN latest l ON l.topic_id = t.id AND l.rn = 1
		WHERE `

	var whereClauses []string
	var args []any

	inLesson := "0"
	var selArgs []any
	if q != "" {
		// Trigram MATCH needs 3+ characters; a shorter query scans the stored text instead.
		lessonCond := `lesson_fts MATCH ?`
		lessonArg := `"` + strings.ReplaceAll(lq, `"`, `""`) + `"`
		if utf8.RuneCountInString(lq) < 3 {
			lessonCond, lessonArg = `instr(body, ?) > 0`, lq
		}
		// T21.5: the learner's notes are searched with the lesson and share its label.
		inLessonSQL := "t.id IN (SELECT rowid FROM lesson_fts WHERE " + lessonCond + " UNION SELECT rowid FROM note_fts WHERE " + strings.Replace(lessonCond, "lesson_fts", "note_fts", 1) + ")"
		match := []string{"instr(search_fold(t.title_norm), ?) > 0"}
		args = append(args, lq)
		if len(matchingGroups) > 0 {
			placeholders := make([]string, 0, len(matchingGroups))
			for gid := range matchingGroups {
				placeholders = append(placeholders, "?")
				args = append(args, gid)
			}
			match = append(match, fmt.Sprintf("COALESCE(t.group_id IN (%s), 0)", strings.Join(placeholders, ",")))
		}
		match = append(match, inLessonSQL)
		args = append(args, lessonArg, lessonArg)
		whereClauses = append(whereClauses, "("+strings.Join(match, " OR ")+")")
		// A topic found by title or group is not labelled, even if its lesson matches too.
		inLesson = "(NOT (" + strings.Join(match[:len(match)-1], " OR ") + ") AND " + inLessonSQL + ")"
		selArgs = append([]any(nil), args...) // the select column repeats the WHERE match's arguments
	}
	if !f.Archived {
		whereClauses = append(whereClauses, "t.state = 'active'")
	}
	if f.Status != "" {
		whereClauses = append(whereClauses, "t.status = ?")
		args = append(args, f.Status)
	}

	if len(whereClauses) == 0 {
		baseQuery += "1=1 "
	} else {
		baseQuery += strings.Join(whereClauses, " AND ") + " "
	}
	baseQuery += "ORDER BY r.id, t.ord"

	rows, err := s.db.Reader().QueryContext(ctx, strings.Replace(baseQuery, "IN_LESSON", inLesson, 1), append(selArgs, args...)...)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("listing topics: %w", err)
	}
	defer rows.Close()

	roadmaps := map[int64]*Node{}
	// itemsOf creates a group's node (and its ancestors) at its first matching topic, so sibling
	// order follows the topics' document order, as in the import preview.
	var itemsOf func(rm *Node, gid sql.NullInt64) *[]*Node
	itemsOf = func(rm *Node, gid sql.NullInt64) *[]*Node {
		g, ok := groups[gid.Int64]
		if !gid.Valid || !ok {
			return &rm.Items
		}
		if g.node == nil {
			g.node = &Node{Kind: "group", ID: gid.Int64, Title: g.title}
			parent := itemsOf(rm, g.parent)
			*parent = append(*parent, g.node)
		}
		return &g.node.Items
	}
	shown := map[int64]*Node{} // parents precede children in ord; a filtered-out parent leaves the child under its group
	for rows.Next() {
		var rid int64
		var rtitle string
		var gid, pid sql.NullInt64
		var flagged bool
		t := &Node{Kind: "topic", Query: f.Query}
		if err := rows.Scan(&rid, &rtitle, &t.ID, &gid, &pid, &t.Title, &t.Status, &t.State, &t.Origin, &t.Score, &t.Partial, &flagged, &t.InLesson, &t.Busy, &t.Missing); err != nil {
			return nil, 0, 0, err
		}
		t.Mastered = t.Score.Valid && t.Score.Float64 >= mastery && !t.Partial && !flagged
		rm := roadmaps[rid]
		if rm == nil {
			rm = &Node{Kind: "roadmap", ID: rid, Title: rtitle}
			roadmaps[rid] = rm
			tree = append(tree, rm)
		}
		items := itemsOf(rm, gid)
		if p := shown[pid.Int64]; pid.Valid && p != nil {
			items = &p.Items
		}
		*items = append(*items, t)
		shown[t.ID] = t
		matched++
	}
	if err := rows.Err(); err != nil {
		return nil, 0, 0, err
	}
	return tree, matched, total, s.progress(ctx, roadmaps, mastery, s.now())
}

// progress fills the roadmap nodes' T9.8 fields. It ignores the filter on purpose: the bar shows how
// far the whole roadmap is, so a search does not make it look finished.
func (s *Service) progress(ctx context.Context, roadmaps map[int64]*Node, mastery float64, now time.Time) error {
	if len(roadmaps) == 0 {
		return nil
	}
	today := jobs.DayStart(now)
	rows, err := s.db.Reader().QueryContext(ctx, latestAttempt+`,
		next AS (
		  SELECT t.roadmap_id, t.id, t.title, ROW_NUMBER() OVER (PARTITION BY t.roadmap_id ORDER BY t.status = 'created', t.ord) AS rn
		  FROM topics t LEFT JOIN latest l ON l.topic_id = t.id AND l.rn = 1
		  WHERE t.state = 'active' AND NOT `+masteredSQL+`)
		SELECT t.roadmap_id, COUNT(*), SUM(t.status = 'evaluated'), SUM(`+masteredSQL+`), AVG(l.topic_score), COALESCE(n.id, 0), COALESCE(n.title, ''),
		       COALESCE(r.target_date, ''), SUM(`+masteredSQL+` AND l.finished_at >= ?)
		FROM topics t
		JOIN roadmaps r ON r.id = t.roadmap_id
		LEFT JOIN latest l ON l.topic_id = t.id AND l.rn = 1
		LEFT JOIN next n ON n.roadmap_id = t.roadmap_id AND n.rn = 1
		WHERE t.state = 'active'
		GROUP BY t.roadmap_id`, mastery, mastery, mastery, today.AddDate(0, 0, -paceDays).UTC().Format("2006-01-02T15:04:05.000Z"))
	if err != nil {
		return fmt.Errorf("roadmap progress: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var rid int64
		var recent int
		var p Node
		if err := rows.Scan(&rid, &p.Total, &p.Done, &p.MasteredN, &p.Avg, &p.NextID, &p.NextTitle, &p.Target, &recent); err != nil {
			return err
		}
		if rm := roadmaps[rid]; rm != nil {
			rm.Total, rm.Done, rm.MasteredN, rm.Avg, rm.NextID, rm.NextTitle = p.Total, p.Done, p.MasteredN, p.Avg, p.NextID, p.NextTitle
			rm.setPace(p.Target, recent, today)
		}
	}
	return rows.Err()
}

// paceDays is the window of the "last 4 weeks" pace (T21.9).
const paceDays = 28

// setPace fills the T21.9 fields from the stored target date and the topics mastered in the last
// paceDays; an unparsable stored date counts as none. A target of today still counts as one day left.
func (n *Node) setPace(target string, recent int, today time.Time) {
	d, err := time.ParseInLocation(time.DateOnly, target, today.Location())
	if err != nil {
		return
	}
	n.Target, n.Left = target, n.Total-n.MasteredN
	n.RecentPerWeek = float64(recent) * 7 / paceDays
	days := int(math.Round(d.Sub(today).Hours()/24)) + 1 // rounded: a DST day is 23 or 25 hours
	switch {
	case n.Left == 0:
	case days < 1:
		n.Overdue = true
	default:
		n.NeedPerWeek = float64(n.Left) * 7 / float64(days)
	}
}

// SetTarget stores a roadmap's target date (YYYY-MM-DD) or clears it (""); a missing roadmap ⇒ domain.ErrNotFound.
func (s *Service) SetTarget(ctx context.Context, roadmapID int64, date string) error {
	res, err := s.db.Writer().ExecContext(ctx, `UPDATE roadmaps SET target_date = NULLIF(?, '') WHERE id = ?`, date, roadmapID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}
