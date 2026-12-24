package topics_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"learninghub/internal/services/topics"
)

func TestCourses(t *testing.T) {
	s, db := setup(t, md, "# Rust\n## Ownership\n", "# Zig\n## Comptime\n")
	ctx := context.Background()
	exec := func(q string) {
		t.Helper()
		if _, err := db.Writer().Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	courses := func() []topics.Course {
		t.Helper()
		cs, err := s.Courses(ctx, 0)
		if err != nil || len(cs) != 3 {
			t.Fatalf("courses: %v %+v", err, cs)
		}
		return cs
	}
	exec(`UPDATE roadmaps SET created_at = '2026-01-0' || id || 'T00:00:00.000Z'`)
	if cs := courses(); cs[0].ID != 3 || cs[2].ID != 1 || !cs[0].Last.IsZero() || cs[2].Total != 3 || !cs[2].Created.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("without activity: newest import first, got %+v", cs)
	}

	// Every kind of event counts (FR-69). The rows they hang on do not matter here.
	exec(`PRAGMA foreign_keys = OFF`)
	exec(`INSERT INTO flashcards (id, topic_id, lesson_version_id, front, back, job_id) VALUES (1, 1, 1, 'f', 'b', 1)`)
	exec(`INSERT INTO projects (id, topic_id, version, spec_file, job_id) VALUES (1, 1, 1, 1, 1)`)
	for i, q := range []string{
		`UPDATE topics SET last_opened_at = '%s' WHERE id = 1`,
		`INSERT INTO lesson_versions (topic_id, version, file_id, keywords, is_current, created_at) VALUES (1, 1, 1, '[]', 1, '%s')`,
		`INSERT INTO exercise_sets (id, topic_id, version, exercises_file, manifest_file, rubric_file, is_current, created_at) VALUES (1, 1, 1, 1, 1, 1, 1, '%s')`,
		`INSERT INTO attempts (set_id, attempt_no, mode, rubric_version, topic_score, answered_count, total_count, is_partial, result_file, summary_file, started_at, finished_at) VALUES (1, 1, 'full', 1, 50, 1, 1, 0, 1, 1, 'x', '%s')`,
		`INSERT INTO card_reviews (card_id, knew, box_before, box_after, reviewed_at) VALUES (1, 1, 1, 2, '%s')`,
		`INSERT INTO lesson_qa (topic_id, lesson_version_id, question, answer_md, job_id, created_at) VALUES (1, 1, 'q', 'a', 1, '%s')`,
		`INSERT INTO recall_attempts (topic_id, lesson_version_id, file_id, covered, total, job_id, created_at) VALUES (1, 1, 1, 1, 1, 1, '%s')`,
		`INSERT INTO project_evaluations (project_id, attempt, score, report_file, job_id, created_at) VALUES (1, 1, 50, 1, 1, '%s')`,
	} {
		at := time.Date(2026, 2, 1+i, 3, 4, 5, 6e6, time.UTC)
		exec(fmt.Sprintf(q, at.Format("2006-01-02T15:04:05.000Z")))
		st, err := s.TopicStats(ctx, 1)
		if err != nil || len(st) != 3 || !st[1].Last.Equal(at) || !st[2].Last.IsZero() {
			t.Fatalf("event %d: %v %+v", i, err, st[1])
		}
		if cs := courses(); cs[0].ID != 1 || !cs[0].Last.Equal(at) {
			t.Fatalf("event %d: the active course is not first: %+v", i, cs[0])
		}
	}

	// A new set starts without a score, but earlier attempts still count.
	exec(`UPDATE exercise_sets SET is_current = 0`)
	exec(`INSERT INTO exercise_sets (id, topic_id, version, exercises_file, manifest_file, rubric_file, is_current) VALUES (2, 1, 2, 1, 1, 1, 1)`)
	exec(`INSERT INTO exercises (set_id, ex_id, ord, title, type, difficulty, weight, answer_file_id, template_sha256) VALUES
		(1, 'q01', 1, 'old', 'coding', 'easy', 1, 900, 'old'), (2, 'q01', 1, 'new', 'coding', 'easy', 1, 900, 'new')`)
	exec(`INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (900, 1, 'answer', 'a/q01.go', 'x', 1)`)
	st, err := s.TopicStats(ctx, 1)
	if err != nil || !st[1].Lesson || st[2].Lesson || st[1].Attempts != 1 || len(st[1].Answers) != 1 || st[1].Answers[0].TemplateSHA != "new" || st[1].Answers[0].AnswerRel != "a/q01.go" {
		t.Errorf("stats: %v %+v", err, st[1])
	}
	if st, _ := s.TopicStats(ctx, 2); len(st) != 1 {
		t.Errorf("topics of another course: %+v", st)
	}

	// Archived topics are listed but not counted.
	exec(`UPDATE topics SET state = 'archived' WHERE id = 1`)
	if c := courses()[0]; c.ID != 1 || c.Total != 2 || c.WithLesson != 0 || len(titles(c.Items)) != 3 {
		t.Errorf("archived topic: total %d, with lesson %d, listed %v", c.Total, c.WithLesson, titles(c.Items))
	}

	for id, want := range map[int64]bool{1: true, 3: true, 4: false} {
		if ok, err := s.HasCourse(ctx, id); err != nil || ok != want {
			t.Errorf("HasCourse(%d) = %v, %v", id, ok, err)
		}
	}
}
