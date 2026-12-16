package topics_test

import (
	"context"
	"testing"

	"learninghub/internal/services/topics"
)

// T22.9: the next step follows the latest attempt of the current set.
func TestNextStep(t *testing.T) {
	s, db := setup(t, md)
	ctx := context.Background()
	w := db.Writer()
	ins := func(q string, args ...any) int64 {
		t.Helper()
		res, err := w.Exec(q, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	var first, last int64
	w.QueryRow(`SELECT id FROM topics WHERE state='active' ORDER BY ord LIMIT 1`).Scan(&first)
	w.QueryRow(`SELECT id FROM topics WHERE state='active' ORDER BY ord DESC LIMIT 1`).Scan(&last)
	ins(`INSERT INTO files (id, topic_id, rel_path, kind, sha256, size_bytes) VALUES (900, ?, 'topics/x/f.md', 'exercises_md', 's', 1)`, first)

	if st, err := s.NextStep(ctx, first, 85); err != nil || st.Kind != topics.StepNext || st.Next == nil {
		t.Fatalf("no attempt: %+v %v", st, err)
	}
	set := ins(`INSERT INTO exercise_sets (topic_id, version, is_current, exercises_file, rubric_file, manifest_file) VALUES (?, 1, 1, 900, 900, 900)`, first)
	no := 0
	// attempt records one attempt; flag is an attempt_items flag ("" = none).
	attempt := func(score float64, partial int, flag string) {
		no++
		a := ins(`INSERT INTO attempts (set_id, attempt_no, mode, rubric_version, started_at, finished_at, topic_score,
			answered_count, total_count, is_partial, result_file, summary_file) VALUES (?, ?, 'full', 1, 'x', 'x', ?, 1, 1, ?, 900, 900)`, set, no, score, partial)
		ex := ins(`INSERT INTO exercises (set_id, ex_id, ord, title, type, difficulty, weight, answer_file_id, template_sha256, external_deps)
			VALUES (?, ?, ?, 'ت', 'coding', 'easy', 1, 900, 's', '[]')`, set, "q"+string(rune('a'+no)), no)
		flags := "[]"
		if flag != "" {
			flags = `["` + flag + `"]`
		}
		ins(`INSERT INTO attempt_items (attempt_id, exercise_id, status, score, flags) VALUES (?, ?, 'evaluated', 50, ?)`, a, ex, flags)
	}
	for _, c := range []struct {
		score   float64
		partial int
		flag    string
		want    string
	}{
		{50, 0, "", topics.StepFix},
		{90, 0, "tests_failed", topics.StepFix},
		{90, 1, "", topics.StepPartial},
		{90, 0, "", topics.StepNext},
	} {
		attempt(c.score, c.partial, c.flag)
		st, err := s.NextStep(ctx, first, 85)
		if err != nil || st.Kind != c.want {
			t.Fatalf("score %v partial %d flag %q: got %+v %v, want %s", c.score, c.partial, c.flag, st, err, c.want)
		}
	}
	if st, err := s.NextStep(ctx, last, 85); err != nil || st.Kind != topics.StepEnd || st.Next != nil {
		t.Fatalf("last chapter: %+v %v", st, err)
	}
}
