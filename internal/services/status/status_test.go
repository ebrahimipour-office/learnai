package status_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"learninghub/internal/services/status"
	"learninghub/internal/store"
)

// TestRecompute walks one topic through every status (§15.6, T17.7): each step changes the
// records, Recompute must report exactly one change to the wanted status, and a second call none.
func TestRecompute(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Writer().Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	recompute := func() int64 {
		t.Helper()
		var n int64
		if err := db.WithTx(context.Background(), func(tx *sql.Tx) (err error) {
			n, err = status.Recompute(context.Background(), tx)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}

	exec(`INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'go', 'Go', '{}')`)
	// starts in the wrong status so the first step must change it
	exec(`INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name, status)
		VALUES (1, 1, 'k', 'T', 't', 1, 't', '01-t', 'evaluated')`)
	for i, kind := range []string{"lesson", "exercises_md", "manifest", "rubric", "answer", "result", "summary"} {
		exec(`INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (?, 1, ?, ?, 'tpl', 1)`, i+1, kind, kind)
	}

	steps := []struct {
		name, change, want string
	}{
		{"no lesson", ``, "created"},
		{"current lesson", `INSERT INTO lesson_versions (topic_id, version, file_id, keywords, is_current) VALUES (1, 1, 1, '[]', 1)`, "content_ready"},
		{"lesson file missing", `UPDATE files SET presence = 'missing' WHERE id = 1`, "created"},
		{"lesson file back", `UPDATE files SET presence = 'present' WHERE id = 1`, "content_ready"},
		{"current set, answer equals template", `INSERT INTO exercise_sets (id, topic_id, version, exercises_file, manifest_file, rubric_file, is_current) VALUES (1, 1, 1, 2, 3, 4, 1);
			INSERT INTO exercises (set_id, ex_id, ord, title, type, difficulty, weight, answer_file_id, template_sha256) VALUES (1, 'q01', 1, 'One', 'coding', 'easy', 1, 5, 'tpl')`, "exercises_ready"},
		{"observed answer edited", `UPDATE files SET observed_sha256 = 'edited' WHERE id = 5`, "answered"},
		{"observed equals template beats a stale sha256", `UPDATE files SET observed_sha256 = 'tpl', sha256 = 'old' WHERE id = 5`, "exercises_ready"},
		{"edited answer", `UPDATE files SET observed_sha256 = 'edited' WHERE id = 5`, "answered"},
		{"answer file missing", `UPDATE files SET presence = 'missing' WHERE id = 5`, "exercises_ready"},
		{"attempt on current set", `INSERT INTO attempts (set_id, attempt_no, mode, rubric_version, topic_score, answered_count, total_count, is_partial,
			result_file, summary_file, started_at, finished_at) VALUES (1, 1, 'full', 1, 50, 0, 1, 0, 6, 7, 'x', 'x')`, "evaluated"},
		{"exercises file missing", `UPDATE files SET presence = 'missing' WHERE id = 2`, "content_ready"},
		{"exercises back, lesson file missing, no sub-topics: created", `UPDATE files SET presence = 'present' WHERE id = 2; UPDATE files SET presence = 'missing' WHERE id = 1`, "created"},
		{"chapter with a sub-topic keeps its mixed set's status", `INSERT INTO topics (id, roadmap_id, parent_id, stable_key, title, title_norm, ord, slug, dir_name, status)
			VALUES (2, 1, 1, 'c', 'C', 'c', 2, 'c', '01-t/c', 'created')`, "evaluated"},
	}
	for _, s := range steps {
		if s.change != "" {
			exec(s.change)
		}
		if n := recompute(); n != 1 {
			t.Errorf("%s: changed %d topics, want 1", s.name, n)
		}
		var got string
		if err := db.Reader().QueryRow(`SELECT status FROM topics WHERE id = 1`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != s.want {
			t.Errorf("%s: status %q, want %q", s.name, got, s.want)
		}
		if n := recompute(); n != 0 {
			t.Errorf("%s: second call changed %d topics, want 0", s.name, n)
		}
	}
}
