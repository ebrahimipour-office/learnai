package topics_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

// T20.4: every grade logs one row in the same transaction; 3 known + 1 unknown = 75%.
func TestCardReviewsLogAndStats(t *testing.T) {
	s, db := setup(t, md)
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	w := db.Writer()
	var a int64
	if err := w.QueryRow(`SELECT id FROM topics WHERE title = ?`, "نوع‌ها").Scan(&a); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Exec(`INSERT INTO jobs (id, kind, scope_key, topic_id, adapter, status) VALUES (900, 'flashcards', 'x', ?, 'fake', 'succeeded')`, a); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Exec(`INSERT INTO files (id, topic_id, rel_path, kind, sha256, size_bytes) VALUES (900, ?, 'topics/x/a', 'lesson', 's', 1)`, a); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Exec(`INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current, model) VALUES (900, ?, 1, 900, '[]', 1, 'm')`, a); err != nil {
		t.Fatal(err)
	}
	for id := 1; id <= 4; id++ {
		if _, err := w.Exec(`INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, due_at, job_id) VALUES (?, ?, 900, 'f', 'b', '2026-01-01T00:00:00.000Z', 900)`, id, a); err != nil {
			t.Fatal(err)
		}
	}
	for id, grade := range []int{3, 3, 3, 1} {
		if err := s.GradeCard(ctx, a, int64(id+1), 1, grade, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.GradeCard(ctx, a, 1, 1, 3, now); err != nil { // double-click: card left box 1, no-op, no row
		t.Fatal(err)
	}
	if err := s.GradeCard(ctx, a+999, 1, 2, 3, now); err == nil { // wrong topic: error, no row
		t.Fatal("want ErrNotFound")
	}
	st, err := s.CardStats(ctx, now.AddDate(0, 0, -30))
	if err != nil || len(st) != 2 || st[0].Reviews != 4 || st[0].Known != 3 || st[1].Box != 1 {
		t.Fatalf("stats = %+v, %v", st, err)
	}
	if st, _ := s.CardStats(ctx, now.Add(time.Hour)); st != nil {
		t.Errorf("nothing since later: %+v", st)
	}
}

// T22.11: Again brings the card back in 10 minutes; repeat grades keep the FSRS date and stay out of the stats.
func TestRelearn(t *testing.T) {
	s, db := setup(t, md)
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	w := db.Writer()
	var a int64
	if err := w.QueryRow(`SELECT id FROM topics WHERE title = ?`, "نوع‌ها").Scan(&a); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO jobs (id, kind, scope_key, topic_id, adapter, status) VALUES (900, 'flashcards', 'x', %d, 'fake', 'succeeded')`,
		`INSERT INTO files (id, topic_id, rel_path, kind, sha256, size_bytes) VALUES (900, %d, 'topics/x/a', 'lesson', 's', 1)`,
		`INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current, model) VALUES (900, %d, 1, 900, '[]', 1, 'm')`,
		`INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, due_at, job_id) VALUES (1, %d, 900, 'f', 'b', '2026-01-01T00:00:00.000Z', 900)`,
	} {
		if _, err := w.Exec(fmt.Sprintf(q, a)); err != nil {
			t.Fatal(err)
		}
	}
	grade := func(g int, at time.Time) {
		t.Helper()
		if err := s.GradeCard(ctx, a, 1, 1, g, at); err != nil {
			t.Fatal(err)
		}
	}
	grade(1, now)
	var due string
	var stab float64
	w.QueryRow(`SELECT due_at, stability FROM flashcards WHERE id = 1`).Scan(&due, &stab)
	if it, c, _ := s.NextDue(ctx, now.Add(9*time.Minute), false); it != nil || c.Waiting.IsZero() || c.AllCards != 1 {
		t.Fatalf("not due yet: %+v %+v", it, c)
	}
	if it, _, _ := s.NextDue(ctx, now.Add(10*time.Minute), false); it == nil {
		t.Fatal("due at 10:10")
	}
	grade(1, now.Add(10*time.Minute)) // still forgotten: back in 10 minutes, stability untouched
	grade(1, now.Add(20*time.Minute))
	grade(3, now.Add(30*time.Minute)) // ends the relearning
	var due2 string
	var stab2 float64
	var rl sql.NullString
	w.QueryRow(`SELECT due_at, stability, relearn_at FROM flashcards WHERE id = 1`).Scan(&due2, &stab2, &rl)
	if due2 != due || stab2 != stab || rl.Valid {
		t.Errorf("after relearn: due %s→%s stability %v→%v relearn %v", due, due2, stab, stab2, rl)
	}
	if st, _ := s.CardStats(ctx, now.Add(-time.Hour)); st[0].Reviews != 1 || st[0].Known != 0 {
		t.Errorf("stats count only the first grade: %+v", st)
	}
}

// CR-85: the same form posted twice (two tabs) logs one review even when the box does not change;
// the next real review still counts.
func TestGradeTwiceOneReview(t *testing.T) {
	s, db := setup(t, md)
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	w := db.Writer()
	var a int64
	if err := w.QueryRow(`SELECT id FROM topics WHERE title = ?`, "نوع‌ها").Scan(&a); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO jobs (id, kind, scope_key, topic_id, adapter, status) VALUES (900, 'flashcards', 'x', %d, 'fake', 'succeeded')`,
		`INSERT INTO files (id, topic_id, rel_path, kind, sha256, size_bytes) VALUES (900, %d, 'topics/x/a', 'lesson', 's', 1)`,
		`INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current, model) VALUES (900, %d, 1, 900, '[]', 1, 'm')`,
		`INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, due_at, job_id) VALUES (1, %d, 900, 'f', 'b', '2026-01-01T00:00:00.000Z', 900)`,
		`INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, box, due_at, job_id) VALUES (2, %d, 900, 'f', 'b', 5, '2026-01-01T00:00:00.000Z', 900)`,
	} {
		if _, err := w.Exec(fmt.Sprintf(q, a)); err != nil {
			t.Fatal(err)
		}
	}
	reviews := func(card int) (n int) {
		w.QueryRow(`SELECT COUNT(*) FROM card_reviews WHERE card_id = ?`, card).Scan(&n)
		return n
	}
	for _, c := range []struct{ card, box, grade int }{{1, 1, 1}, {2, 5, 3}} { // Again in box 1, Good in box 5
		for range 2 {
			if err := s.GradeCard(ctx, a, int64(c.card), c.box, c.grade, now.Add(800*time.Millisecond)); err != nil {
				t.Fatal(err)
			}
		}
		if n := reviews(c.card); n != 1 {
			t.Errorf("card %d: %d reviews after a repeated post, want 1", c.card, n)
		}
	}
	if err := s.GradeCard(ctx, a, 1, 1, 3, now.Add(11*time.Minute)); err != nil || reviews(1) != 2 { // the relearn step
		t.Errorf("next real review: %d reviews (%v), want 2", reviews(1), err)
	}
}
