package topics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"learninghub/internal/domain"
)

// dbTime is the format of the DB's strftime('%Y-%m-%dT%H:%M:%fZ'), so due_at compares as text.
const dbTime = "2006-01-02T15:04:05.000Z"

// MaxBox is the last Leitner box.
const MaxBox = 5

// NextBox is the Leitner step (T11.3): known ⇒ one box up (capped at MaxBox), unknown ⇒ box 1.
// Box b is due again after 2^(b-1) days: 1, 2, 4, 8, 16.
func NextBox(box int, knew bool) (int, time.Duration) {
	if knew {
		box = min(box+1, MaxBox)
	} else {
		box = 1
	}
	return box, time.Duration(1<<(box-1)) * 24 * time.Hour
}

// Flashcard is one review card of the current lesson; Front and Back are raw Markdown.
type Flashcard struct {
	ID          int64
	Front, Back string
	Box         int
}

// Deck is the lesson tab's card section.
type Deck struct {
	Keywords int         // keywords of the current lesson; 0 = cards cannot be built
	Total    int         // cards of the current lesson version
	Due      []Flashcard // due at now, oldest due first
}

// Deck returns the cards of the topic's current lesson version. Cards of older versions stay in the
// table but are not shown.
func (s *Service) Deck(ctx context.Context, topicID int64, now time.Time) (*Deck, error) {
	d := &Deck{}
	var vid int64
	err := s.db.Reader().QueryRowContext(ctx, `SELECT id, COALESCE(json_array_length(keywords), 0) FROM lesson_versions
		WHERE topic_id = ? AND is_current = 1`, topicID).Scan(&vid, &d.Keywords)
	if errors.Is(err, sql.ErrNoRows) {
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT id, front, back, box, due_at <= ? FROM flashcards
		WHERE lesson_version_id = ? ORDER BY due_at, id`, now.UTC().Format(dbTime), vid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Flashcard
		var due bool
		if err := rows.Scan(&c.ID, &c.Front, &c.Back, &c.Box, &due); err != nil {
			return nil, err
		}
		d.Total++
		if due {
			d.Due = append(d.Due, c)
		}
	}
	return d, rows.Err()
}

// GradeCard moves a due-or-not card of the topic's current lesson to its next Leitner box.
// A card of another topic or an older lesson version is domain.ErrNotFound. seenBox is the box the
// page showed: a card no longer in it was already graded (a double-click), so this grade is a no-op.
func (s *Service) GradeCard(ctx context.Context, topicID, cardID int64, seenBox int, knew bool, now time.Time) error {
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var box int
		err := tx.QueryRowContext(ctx, `SELECT f.box FROM flashcards f JOIN lesson_versions lv ON lv.id = f.lesson_version_id AND lv.is_current = 1
			WHERE f.id = ? AND f.topic_id = ?`, cardID, topicID).Scan(&box)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: card %d", domain.ErrNotFound, cardID)
		}
		if err != nil {
			return err
		}
		if box != seenBox {
			return nil
		}
		box, wait := NextBox(box, knew)
		_, err = tx.ExecContext(ctx, `UPDATE flashcards SET box = ?, due_at = ? WHERE id = ?`, box, now.Add(wait).UTC().Format(dbTime), cardID)
		return err
	})
}

// DueTopic is an active topic with due cards of its current lesson, for «برای مرور» on /topics.
type DueTopic struct {
	ID    int64
	Title string
	N     int
}

// DueCards lists active topics with cards due at now, most due first.
func (s *Service) DueCards(ctx context.Context, now time.Time) ([]DueTopic, error) {
	return s.dueTopics(ctx, `SELECT t.id, t.title, COUNT(*)`+dueCardsFrom+` GROUP BY t.id ORDER BY COUNT(*) DESC, t.id`, now)
}

// dueCardsFrom selects the cards due at ? of active topics' current lessons (DueCards, NextDue).
const dueCardsFrom = ` FROM flashcards f
	JOIN lesson_versions lv ON lv.id = f.lesson_version_id AND lv.is_current = 1
	JOIN topics t ON t.id = f.topic_id AND t.state = 'active'
	WHERE f.due_at <= ?`

// dueDrillsFrom selects the drills due at ? of active topics (DueDrills, NextDue).
const dueDrillsFrom = ` FROM drills d JOIN topics t ON t.id = d.topic_id AND t.state = 'active' WHERE d.due_at <= ?`

// DueItem is the next thing to review on /review (T18.3): a card or a drill, of one topic.
type DueItem struct {
	Kind       string // "card" or "drill"
	TopicID    int64
	TopicTitle string
	Card       *Flashcard
	Drill      *Drill
}

// DueCounts is how many cards and drills are due, the current item included.
type DueCounts struct{ Cards, Drills int }

// NextDue returns the next due item of every active topic: cards first (they are quick), then drills
// (only with drillsOn, i.e. run_tests); oldest due first, then id. nil = nothing due.
func (s *Service) NextDue(ctx context.Context, now time.Time, drillsOn bool) (*DueItem, DueCounts, error) {
	at, db := now.UTC().Format(dbTime), s.db.Reader()
	var c DueCounts
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*)`+dueCardsFrom, at).Scan(&c.Cards); err != nil {
		return nil, c, err
	}
	if drillsOn {
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*)`+dueDrillsFrom, at).Scan(&c.Drills); err != nil {
			return nil, c, err
		}
	}
	it := &DueItem{}
	var err error
	switch {
	case c.Cards > 0:
		it.Kind, it.Card = "card", &Flashcard{}
		err = db.QueryRowContext(ctx, `SELECT t.id, t.title, f.id, f.front, f.back, f.box`+dueCardsFrom+` ORDER BY f.due_at, f.id LIMIT 1`, at).
			Scan(&it.TopicID, &it.TopicTitle, &it.Card.ID, &it.Card.Front, &it.Card.Back, &it.Card.Box)
	case c.Drills > 0:
		it.Kind, it.Drill = "drill", &Drill{}
		err = db.QueryRowContext(ctx, `SELECT t.id, t.title, d.id, d.concept, d.program, d.box`+dueDrillsFrom+` ORDER BY d.due_at, d.id LIMIT 1`, at).
			Scan(&it.TopicID, &it.TopicTitle, &it.Drill.ID, &it.Drill.Concept, &it.Drill.Program, &it.Drill.Box)
	default:
		return nil, c, nil
	}
	if errors.Is(err, sql.ErrNoRows) { // graded between the count and the pick
		return nil, c, nil
	}
	if err != nil {
		return nil, c, err
	}
	return it, c, nil
}

// dueTopics scans (id, title, count) rows of a query taking now as its only argument.
func (s *Service) dueTopics(ctx context.Context, q string, now time.Time) ([]DueTopic, error) {
	rows, err := s.db.Reader().QueryContext(ctx, q, now.UTC().Format(dbTime))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DueTopic
	for rows.Next() {
		var d DueTopic
		if err := rows.Scan(&d.ID, &d.Title, &d.N); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
