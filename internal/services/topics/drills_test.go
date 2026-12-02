package topics_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"learninghub/internal/services/topics"
)

func TestDiffLine(t *testing.T) {
	for _, c := range []struct {
		pred, real string
		want       int
	}{
		{"a\nb\n", "a\nb\n", 0},
		{"a  \r\nb\r\n\r\n\n", "a\nb\n", 0}, // CRLF, trailing spaces and blank lines
		{"a\nc", "a\nb\n", 2},
		{"a", "a\nb", 2},
		{"a\nb\nc", "a\nb", 3},
		{" a", "a", 1}, // leading space counts
		{"", "a", 1},
	} {
		if got := topics.DiffLine(c.pred, c.real); got != c.want {
			t.Errorf("DiffLine(%q, %q) = %d, want %d", c.pred, c.real, got, c.want)
		}
	}
}

// T16.6: due drills are counted per active topic; calibration groups a topic's answers by confidence,
// flags «زیاد» right under 60%, and is nil without answers (section hidden).
func TestDueDrillsAndCalibration(t *testing.T) {
	s, db := setup(t, md)
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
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
	a, b, c := topic("نوع‌ها"), topic("کتابخانه استاندارد"), topic("گوروتین")
	exec(`INSERT INTO files (id, topic_id, rel_path, kind, sha256, size_bytes) VALUES (900, ?, 'topics/x/lesson.md', 'lesson', 's', 1)`, a)
	exec(`INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current, model) VALUES (900, ?, 1, 900, '[]', 1, 'm')`, a)
	exec(`INSERT INTO jobs (id, kind, scope_key, topic_id, adapter, status) VALUES (900, 'drills', ?, ?, 'fake', 'succeeded')`, topics.Scope(a), a)
	drillID := 0
	drill := func(topicID int64, due time.Time, answers ...[3]int) { // answers: confidence, n, correct
		t.Helper()
		drillID++
		exec(`INSERT INTO drills (id, topic_id, lesson_version_id, concept, program, kind, expected, explanation_md, due_at, job_id)
			VALUES (?, ?, 900, 'c', 'p', 'output', 'x', 'e', ?, 900)`, drillID, topicID, due.Format("2006-01-02T15:04:05.000Z"))
		for _, x := range answers {
			for i := range x[1] {
				exec(`INSERT INTO drill_answers (drill_id, choice, confidence, correct) VALUES (?, 'output', ?, ?)`, drillID, x[0], i < x[2])
			}
		}
	}
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	drill(a, past, [3]int{1, 1, 1}, [3]int{3, 2, 1})
	drill(a, past, [3]int{3, 1, 0})
	drill(a, future)
	drill(b, now, [3]int{3, 5, 3}) // due exactly now; 60% is not overconfident
	drill(c, past)
	exec(`UPDATE topics SET state = 'archived' WHERE id = ?`, c)

	due, err := s.DueDrills(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []topics.DueTopic{{a, "نوع‌ها", 2}, {b, "کتابخانه استاندارد", 1}}; !reflect.DeepEqual(due, want) {
		t.Errorf("DueDrills = %+v, want %+v (archived topic and future drill left out)", due, want)
	}

	ds, err := s.Drills(ctx, a, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []topics.Calibration{{1, 1, 1, 100}, {3, 3, 1, 33}}; ds.Total != 3 || len(ds.Due) != 2 || !reflect.DeepEqual(ds.Calibration, want) || !ds.Overconfident {
		t.Errorf("topic a: %+v, want 3 drills, 2 due, calibration %+v and overconfident", ds, want)
	}
	if ds, err = s.Drills(ctx, b, now); err != nil || ds.Overconfident || !reflect.DeepEqual(ds.Calibration, []topics.Calibration{{3, 5, 3, 60}}) {
		t.Errorf("topic b: %+v %v, want 60%% at «زیاد» and not overconfident", ds, err)
	}
	if ds, err = s.Drills(ctx, c, now); err != nil || ds.Calibration != nil || ds.Overconfident {
		t.Errorf("no answers: %+v %v, want no calibration", ds, err)
	}
}
