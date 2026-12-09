package topics_test

import (
	"context"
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
	for id, knew := range []bool{true, true, true, false} {
		if err := s.GradeCard(ctx, a, int64(id+1), 1, knew, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.GradeCard(ctx, a, 1, 1, true, now); err != nil { // double-click: card left box 1, no-op, no row
		t.Fatal(err)
	}
	if err := s.GradeCard(ctx, a+999, 1, 2, true, now); err == nil { // wrong topic: error, no row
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
