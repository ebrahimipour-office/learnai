package topics_test

import (
	"context"
	"testing"
	"time"
)

// T18.3: /review takes cards first, then drills; oldest due first; only active topics and current lessons.
func TestNextDue(t *testing.T) {
	s, db := setup(t, md)
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	w := db.Writer()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := w.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	topic := func(title string) (id int64) {
		t.Helper()
		if err := w.QueryRow(`SELECT id FROM topics WHERE title = ?`, title).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ts := func(d time.Duration) string { return now.Add(d).Format("2006-01-02T15:04:05.000Z") }
	a, b, c := topic("نوع‌ها"), topic("کتابخانه استاندارد"), topic("گوروتین")
	exec(`INSERT INTO jobs (id, kind, scope_key, topic_id, adapter, status) VALUES (900, 'flashcards', 'x', ?, 'fake', 'succeeded')`, a)
	for i, x := range []struct {
		topic   int64
		version int
		current int
	}{{a, 1, 0}, {a, 2, 1}, {b, 1, 1}, {c, 1, 1}} {
		id := 900 + i
		exec(`INSERT INTO files (id, topic_id, rel_path, kind, sha256, size_bytes) VALUES (?, ?, ?, 'lesson', 's', 1)`, id, x.topic, "topics/x/"+string(rune('a'+i)))
		exec(`INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current, model) VALUES (?, ?, ?, ?, '[]', ?, 'm')`, id, x.topic, x.version, id, x.current)
	}
	card := func(id, topicID, version int64, due string) {
		exec(`INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, due_at, job_id) VALUES (?, ?, ?, 'f', 'b', ?, 900)`, id, topicID, version, due)
	}
	card(1, a, 900, ts(-5*time.Hour)) // old lesson version, retired: out
	exec(`UPDATE flashcards SET retired_at = ? WHERE id = 1`, ts(0))
	card(2, a, 901, ts(-time.Hour))
	card(6, a, 900, ts(-30*time.Minute)) // old version, not retired: stays due, labelled v1
	card(3, b, 902, ts(-2*time.Hour))    // oldest current card
	card(4, b, 902, ts(time.Hour))       // not due
	card(5, c, 903, ts(-9*time.Hour))    // archived topic: out
	drill := func(id, topicID int64, due string) {
		exec(`INSERT INTO drills (id, topic_id, lesson_version_id, concept, program, kind, expected, explanation_md, due_at, job_id)
			VALUES (?, ?, 901, 'c', 'p', 'output', 'x', 'e', ?, 900)`, id, topicID, due)
	}
	drill(1, a, ts(-time.Hour))
	drill(2, b, ts(-3*time.Hour)) // oldest drill
	drill(3, c, ts(-9*time.Hour)) // archived
	exec(`UPDATE topics SET state = 'archived' WHERE id = ?`, c)

	if d, err := s.Deck(ctx, a, now); err != nil || len(d.Due) != 2 || d.Due[1].From != 1 {
		t.Fatalf("old-version card must stay due, labelled v1: %+v %v", d, err)
	}
	it, n, err := s.NextDue(ctx, now, true)
	if err != nil || it == nil || it.Kind != "drill" || it.Drill.ID != 2 || n.Cards != 3 || n.Drills != 2 {
		t.Fatalf("first: %+v %+v %v, want drill 2: 3 cards fit 3 per drill (T22.12)", it, n, err)
	}
	for id := 10; id < 14; id++ { // 7 cards > 3 x 2 drills: a card first again
		card(int64(id), b, 902, ts(-time.Duration(id)*time.Minute))
	}
	if it, n, err = s.NextDue(ctx, now, true); err != nil || it == nil || it.Kind != "card" || it.Card.ID != 3 || it.TopicID != b || it.TopicTitle != "کتابخانه استاندارد" || n.Cards != 7 {
		t.Fatalf("7 cards: %+v %+v %v, want card 3 of b", it, n, err)
	}
	exec(`DELETE FROM flashcards WHERE id >= 10`)
	exec(`UPDATE flashcards SET due_at = ? WHERE id IN (2, 3, 6)`, ts(time.Hour))
	if it, n, err = s.NextDue(ctx, now, true); err != nil || it == nil || it.Kind != "drill" || it.Drill.ID != 2 || it.TopicID != b || n.Cards != 0 || n.Drills != 2 {
		t.Fatalf("after cards: %+v %+v %v, want drill 2", it, n, err)
	}
	if it, n, err = s.NextDue(ctx, now, false); err != nil || it != nil || n.Drills != 0 {
		t.Fatalf("drills off: %+v %+v %v, want nothing", it, n, err)
	}

	// T20.2: the old-version card 6 is still in the deck, labelled v1; retiring hides it, keeps the row.
	d, err := s.Deck(ctx, a, now)
	if err != nil || d.Total != 2 || d.Current != 1 {
		t.Fatalf("deck before retire: %+v %v", d, err)
	}
	if err := s.RetireCards(ctx, a, now); err != nil {
		t.Fatal(err)
	}
	var rows int
	if d, _ = s.Deck(ctx, a, now); d.Total != 1 {
		t.Fatalf("deck after retire: %+v", d)
	}
	if _ = w.QueryRow(`SELECT COUNT(*) FROM flashcards WHERE topic_id = ?`, a).Scan(&rows); rows != 3 {
		t.Fatalf("rows kept = %d, want 3", rows)
	}
}
