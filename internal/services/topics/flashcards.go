package topics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"learninghub/internal/services/flashcards"
	"time"

	"learninghub/internal/domain"
)

// dbTime is the format of the DB's strftime('%Y-%m-%dT%H:%M:%fZ'), so due_at compares as text.
const dbTime = "2006-01-02T15:04:05.000Z"

// RelearnStep is how long after Again a card comes back (T22.11).
const RelearnStep = 10 * time.Minute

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

// Flashcard is one review card; Front and Back are raw Markdown.
type Flashcard struct {
	ID          int64
	Front, Back string
	Box         int
	From        int // lesson version the card came from when it is not the current one; 0 = current
}

// fromVersion is the SQL for Flashcard.From; lv is the card's lesson_versions row.
const fromVersion = `CASE WHEN lv.is_current = 1 THEN 0 ELSE lv.version END`

// Deck is the lesson tab's card section.
type Deck struct {
	Keywords int         // keywords of the current lesson; 0 = cards cannot be built
	Total    int         // cards not retired, of any lesson version
	Current  int         // of those, cards of the current lesson version
	Due      []Flashcard // due at now, oldest due first
}

// Deck returns the topic's cards that are not retired, of any lesson version (T20.2).
func (s *Service) Deck(ctx context.Context, topicID int64, now time.Time) (*Deck, error) {
	d := &Deck{}
	err := s.db.Reader().QueryRowContext(ctx, `SELECT COALESCE(json_array_length(keywords), 0) FROM lesson_versions
		WHERE topic_id = ? AND is_current = 1`, topicID).Scan(&d.Keywords)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT f.id, f.front, f.back, f.box, `+fromVersion+`, COALESCE(f.relearn_at, f.due_at) <= ?
		FROM flashcards f JOIN lesson_versions lv ON lv.id = f.lesson_version_id
		WHERE f.topic_id = ? AND f.retired_at IS NULL ORDER BY COALESCE(f.relearn_at, f.due_at), f.id`, now.UTC().Format(dbTime), topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Flashcard
		var due bool
		if err := rows.Scan(&c.ID, &c.Front, &c.Back, &c.Box, &c.From, &due); err != nil {
			return nil, err
		}
		d.Total++
		if c.From == 0 {
			d.Current++
		}
		if due {
			d.Due = append(d.Due, c)
		}
	}
	return d, rows.Err()
}

// GradeCard schedules a due card of the topic with an FSRS grade (1 Again … 4 Easy, T21.1) and
// still moves its Leitner box (kept for stats). A card of another topic or a retired one is
// domain.ErrNotFound. A card no longer due, or no longer in seenBox (the box the page showed), was
// already graded (a double-click or a second tab, CR-85), so this grade is a no-op.
func (s *Service) GradeCard(ctx context.Context, topicID, cardID int64, seenBox, grade int, now time.Time) error {
	if grade < 1 || grade > 4 {
		return fmt.Errorf("%w: grade %d", domain.ErrInvalidInput, grade)
	}
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		var box int
		var stab, diff sql.NullFloat64
		var last, relearn sql.NullString
		var due bool
		err := tx.QueryRowContext(ctx, `SELECT box, stability, difficulty, last_review_at, relearn_at, COALESCE(relearn_at, due_at) <= ?
			FROM flashcards WHERE id = ? AND topic_id = ? AND retired_at IS NULL`,
			now.UTC().Format(dbTime), cardID, topicID).Scan(&box, &stab, &diff, &last, &relearn, &due)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: card %d", domain.ErrNotFound, cardID)
		}
		if err != nil {
			return err
		}
		if !due || box != seenBox {
			return nil
		}
		at := now.UTC().Format(dbTime)
		if relearn.Valid { // T22.11: a repeat step; FSRS state and due date stay those of the first grade
			next := any(nil) // Hard or better ends the relearning
			if grade == 1 {
				next = now.Add(RelearnStep).UTC().Format(dbTime)
			}
			if _, err = tx.ExecContext(ctx, `UPDATE flashcards SET relearn_at = ? WHERE id = ?`, next, cardID); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO card_reviews (card_id, knew, grade, box_before, box_after, reviewed_at, relearn) VALUES (?, ?, ?, ?, ?, ?, 1)`,
				cardID, grade > 1, grade, box, box, at)
			return err
		}
		after, _ := NextBox(box, grade > 1)
		st, d, wait := Schedule(stab, diff, last, grade, now, s.retention())
		var again any // Again: the card comes back in this session
		if grade == 1 {
			again = now.Add(RelearnStep).UTC().Format(dbTime)
		}
		if _, err = tx.ExecContext(ctx, `UPDATE flashcards SET box = ?, due_at = ?, stability = ?, difficulty = ?, last_review_at = ?, relearn_at = ? WHERE id = ?`,
			after, now.Add(wait).UTC().Format(dbTime), st, d, at, again, cardID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO card_reviews (card_id, knew, grade, box_before, box_after, reviewed_at) VALUES (?, ?, ?, ?, ?, ?)`,
			cardID, grade > 1, grade, box, after, at)
		return err
	})
}

// CardStat is the review count and recalled count for one box (Box 0 = all boxes, in CardStats' first row).
type CardStat struct{ Box, Reviews, Known int }

// CardStats counts card reviews since the given time: the first row is the total (Box 0), then one row per box, by box before the grade.
func (s *Service) CardStats(ctx context.Context, since time.Time) ([]CardStat, error) {
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT box_before, COUNT(*), SUM(knew) FROM card_reviews WHERE relearn = 0 AND reviewed_at >= ? GROUP BY box_before ORDER BY box_before`,
		since.UTC().Format(dbTime))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CardStat{{}}
	for rows.Next() {
		var c CardStat
		if err := rows.Scan(&c.Box, &c.Reviews, &c.Known); err != nil {
			return nil, err
		}
		out[0].Reviews += c.Reviews
		out[0].Known += c.Known
		out = append(out, c)
	}
	if out[0].Reviews == 0 {
		return nil, rows.Err()
	}
	return out, rows.Err()
}

// RetireCards hides the topic's cards and drills of older lesson versions from review (T20.2); rows are kept.
func (s *Service) RetireCards(ctx context.Context, topicID int64, now time.Time) error {
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for _, tbl := range []string{"flashcards", "drills"} {
			keep := ""
			if tbl == "flashcards" {
				keep = " AND source = 'lesson'" // T20.8: mistake cards come from the learner's errors, not lesson text
			}
			if _, err := tx.ExecContext(ctx, `UPDATE `+tbl+` SET retired_at = ? WHERE topic_id = ? AND retired_at IS NULL`+keep+`
				AND lesson_version_id IN (SELECT id FROM lesson_versions WHERE topic_id = ? AND is_current = 0)`,
				now.UTC().Format(dbTime), topicID, topicID); err != nil {
				return err
			}
		}
		return nil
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

// dueCardsFrom selects the cards due at ? of active topics that are not retired (DueCards, NextDue).
const dueCardsFrom = ` FROM flashcards f
	JOIN lesson_versions lv ON lv.id = f.lesson_version_id
	JOIN topics t ON t.id = f.topic_id AND t.state = 'active'
	WHERE f.retired_at IS NULL AND COALESCE(f.relearn_at, f.due_at) <= ?`

// dueDrillsFrom selects the drills due at ? of active topics (DueDrills, NextDue).
const dueDrillsFrom = ` FROM drills d JOIN topics t ON t.id = d.topic_id AND t.state = 'active' WHERE d.retired_at IS NULL AND d.due_at <= ?`

// DueItem is the next thing to review on /review (T18.3): a card or a drill, of one topic.
type DueItem struct {
	Kind       string // "card" or "drill"
	TopicID    int64
	TopicTitle string
	Card       *Flashcard
	Drill      *Drill
}

// DueCounts is how many cards and drills are due, the current item included.
type DueCounts struct {
	Cards, Drills int
	AllCards      int       // cards not retired of active topics, due or not
	Waiting       time.Time // when the first card still relearning is due; zero = none
}

// CardsPerDrill caps the cards between two drills in a review session (T22.12).
const CardsPerDrill = 3

// SessionDone counts the items graded since the time: card grades (not repeats) and drill answers.
func (s *Service) SessionDone(ctx context.Context, since time.Time) (n int, err error) {
	at := since.UTC().Format(dbTime)
	err = s.db.Reader().QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM card_reviews WHERE relearn = 0 AND reviewed_at >= ?) + (SELECT COUNT(*) FROM drill_answers WHERE created_at >= ?)`, at, at).Scan(&n)
	return n, err
}

// NextDue returns the next due item of every active topic, oldest due first, then id (only with drillsOn,
// i.e. run_tests, drills come at all). A drill is due next once the cards left fit CardsPerDrill per drill
// left, so no more than three cards come between two drills; the order depends only on what is due, not on
// the page load. nil = nothing due.
func (s *Service) NextDue(ctx context.Context, now time.Time, drillsOn bool) (*DueItem, DueCounts, error) {
	at, db := now.UTC().Format(dbTime), s.db.Reader()
	var c DueCounts
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*)`+dueCardsFrom, at).Scan(&c.Cards); err != nil {
		return nil, c, err
	}
	if c.Cards == 0 {
		var w sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*), MIN(f.relearn_at) FROM flashcards f JOIN topics t ON t.id = f.topic_id AND t.state = 'active'
			WHERE f.retired_at IS NULL`).Scan(&c.AllCards, &w); err != nil {
			return nil, c, err
		}
		c.Waiting, _ = time.Parse(dbTime, w.String)
	}
	if drillsOn {
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*)`+dueDrillsFrom, at).Scan(&c.Drills); err != nil {
			return nil, c, err
		}
	}
	it := &DueItem{}
	var err error
	switch {
	case c.Cards > 0 && c.Cards > CardsPerDrill*c.Drills:
		it.Kind, it.Card = "card", &Flashcard{}
		err = db.QueryRowContext(ctx, `SELECT t.id, t.title, f.id, f.front, f.back, f.box, `+fromVersion+dueCardsFrom+` ORDER BY COALESCE(f.relearn_at, f.due_at), f.id LIMIT 1`, at).
			Scan(&it.TopicID, &it.TopicTitle, &it.Card.ID, &it.Card.Front, &it.Card.Back, &it.Card.Box, &it.Card.From)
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

// Mistakes checks that an attempt of the topic has a weak evaluated item to make cards from (T20.8):
// domain.ErrNotFound for another topic's attempt, domain.ErrInvalidInput for none.
func (s *Service) Mistakes(ctx context.Context, topicID, attemptID int64, below float64) error {
	_, err := flashcards.Mistakes(ctx, s.db.Reader(), topicID, attemptID, below)
	return err
}
