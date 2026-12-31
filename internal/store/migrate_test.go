package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// openAt opens a fresh database migrated only up to version v.
func openAt(t *testing.T, v int) *DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "m.db")
	w, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		t.Fatal(err)
	}
	w.SetMaxOpenConns(1)
	d := &DB{writer: w, path: path}
	t.Cleanup(func() { w.Close() })
	if err := d.migrateTo(v); err != nil {
		t.Fatalf("migrate to %d: %v", v, err)
	}
	return d
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func TestMigrate0003KeepsDataAndReferences(t *testing.T) {
	d := openAt(t, 2)
	w := d.writer
	mustExec(t, w, `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'r', 'R', '{}')`)
	mustExec(t, w, `INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES (7, 1, 'k', 'T', 't', 1, 't', '01-t')`)
	mustExec(t, w, `INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes, immutable) VALUES (40, 7, 'lesson', 'topics/01-t/lesson.md', 'h', 3, 0)`)
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (90, 'lesson', 'topic:7', 7, 'failed')`)
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status, retry_of) VALUES (91, 'lesson', 'topic:7', 7, 'running', 90)`)
	mustExec(t, w, `INSERT INTO job_steps (job_id, step_key, status) VALUES (91, 'lesson', 'running')`)
	mustExec(t, w, `INSERT INTO lesson_versions (topic_id, version, file_id, keywords, is_current, job_id) VALUES (7, 1, 40, '[]', 1, 91)`)

	if err := d.migrateTo(3); err != nil {
		t.Fatalf("migrate to 3: %v", err)
	}
	if v, _ := d.UserVersion(); v != 3 {
		t.Fatalf("user_version = %d, want 3", v)
	}
	var fk int
	if err := w.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys = %d (%v), want 1 after migration", fk, err)
	}

	// ids and references survive the table rebuilds
	var rel, step string
	var retry int64
	if err := w.QueryRow(`SELECT f.rel_path, j.retry_of, s.step_key FROM lesson_versions l
		JOIN files f ON f.id = l.file_id JOIN jobs j ON j.id = l.job_id JOIN job_steps s ON s.job_id = j.id`).Scan(&rel, &retry, &step); err != nil {
		t.Fatal(err)
	}
	if rel != "topics/01-t/lesson.md" || retry != 90 || step != "lesson" {
		t.Fatalf("got %q %d %q", rel, retry, step)
	}

	// new columns and CHECK values
	mustExec(t, w, `UPDATE import_drafts SET title = 'x' WHERE 0`)
	mustExec(t, w, `INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (41, 7, 'source', 'topics/01-t/source.md', 'h', 1)`)
	mustExec(t, w, `UPDATE topics SET source_start_line = 3, source_end_line = 9, source_sha256 = 'h', source_file_id = 41 WHERE id = 7`)
	mustExec(t, w, `INSERT INTO jobs (kind, scope_key, roadmap_id, status) VALUES ('chapter_detect', 'draft:abc', 1, 'queued')`)

	// the rebuilt tables keep their guards
	if _, err := w.Exec(`INSERT INTO jobs (kind, scope_key, topic_id, status) VALUES ('exercises', 'topic:7', 7, 'queued')`); err == nil ||
		!strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("second active job in one scope: err = %v, want UNIQUE violation", err)
	}
	if _, err := w.Exec(`INSERT INTO files (topic_id, kind, rel_path, sha256, size_bytes) VALUES (999, 'source', 'x', 'h', 1)`); err == nil {
		t.Fatal("file for a missing topic was accepted: foreign keys are off")
	}
	if _, err := w.Exec(`INSERT INTO files (topic_id, kind, rel_path, sha256, size_bytes) VALUES (7, 'bogus', 'y', 'h', 1)`); err == nil {
		t.Fatal("unknown files.kind was accepted")
	}
}

func TestMigrateRollsBackOnBrokenReference(t *testing.T) {
	d := openAt(t, 2)
	// a dangling reference can only exist with foreign keys off; the check must stop the next migration
	mustExec(t, d.writer, `PRAGMA foreign_keys = OFF`)
	mustExec(t, d.writer, `INSERT INTO files (topic_id, kind, rel_path, sha256, size_bytes) VALUES (999, 'lesson', 'x', 'h', 1)`)
	mustExec(t, d.writer, `PRAGMA foreign_keys = ON`)
	if err := d.migrateTo(3); err == nil || !strings.Contains(err.Error(), "foreign_key_check") {
		t.Fatalf("err = %v, want foreign_key_check failure", err)
	}
	if v, _ := d.UserVersion(); v != 2 {
		t.Fatalf("user_version = %d, want 2 after rollback", v)
	}
	var n int
	if err := d.writer.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('import_drafts') WHERE name = 'title'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("title column present after rollback (n=%d, %v)", n, err)
	}
}

// CR-01: old 'suggestion-N' keys become 16 hex; other keys are untouched.
func TestMigrate0004RewritesSuggestionKeys(t *testing.T) {
	d := openAt(t, 3)
	w := d.writer
	mustExec(t, w, `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'r', 'R', '{}')`)
	mustExec(t, w, `INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name, origin) VALUES
		(7, 1, 'a3f9c2d41b7e8f06', 'T', 't', 1, 't', '01-t', 'roadmap'),
		(8, 1, 'suggestion-7', 'S', 's', 2, 's', '02-s', 'suggested'),
		(9, 1, 'suggestion-12', 'S2', 's2', 3, 's2', '03-s2', 'suggested')`)
	if err := d.migrateTo(4); err != nil {
		t.Fatalf("migrate to 4: %v", err)
	}
	for id, want := range map[int]string{7: "a3f9c2d41b7e8f06", 8: "0000000000000008", 9: "0000000000000009"} {
		var got string
		if err := w.QueryRow(`SELECT stable_key FROM topics WHERE id = ?`, id).Scan(&got); err != nil || got != want {
			t.Errorf("topic %d: stable_key = %q (%v), want %q", id, got, err, want)
		}
	}
}

// T8.3: 0005 adds topics.parent_id (NULL for existing rows) with an index; existing rows are kept.
func TestMigrate0005AddsTopicParent(t *testing.T) {
	d := openAt(t, 4)
	w := d.writer
	mustExec(t, w, `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'r', 'R', '{"kind":"deepest"}')`)
	mustExec(t, w, `INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name, source_start_line, source_end_line)
		VALUES (1, 1, 'a3f9c2d41b7e8f06', 'A', 'a', 1, 'a', '01-a', 3, 9), (2, 1, 'b3f9c2d41b7e8f06', 'B', 'b', 2, 'b', '02-b', NULL, NULL)`)
	if err := d.migrateTo(5); err != nil {
		t.Fatalf("migrate to 5: %v", err)
	}
	var n, nullParents, idx int
	w.QueryRow(`SELECT COUNT(*), SUM(parent_id IS NULL) FROM topics WHERE source_end_line = 9 OR source_end_line IS NULL`).Scan(&n, &nullParents)
	w.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_topics_parent'`).Scan(&idx)
	if n != 2 || nullParents != 2 || idx != 1 {
		t.Fatalf("rows %d, null parents %d, index %d", n, nullParents, idx)
	}
	mustExec(t, w, `UPDATE topics SET parent_id = 1 WHERE id = 2`)
	if _, err := w.Exec(`UPDATE topics SET parent_id = 99 WHERE id = 2`); err == nil {
		t.Error("parent_id must reference topics(id)")
	}
}

// CR-39: migrateTo must refuse when current user_version > target.
func TestMigrateRefusesNewerVersion(t *testing.T) {
	d := openAt(t, 2)
	mustExec(t, d.writer, `PRAGMA user_version = 99`)
	if err := d.migrateTo(3); err == nil || !strings.Contains(err.Error(), "database schema v99 is newer than this hub (v3)") {
		t.Fatalf("err = %v, want newer schema error", err)
	}
}

// T10.21: 0011 rebuilds jobs for kind 'qa'; rows, references, T10.8 columns and indexes survive.
func TestMigrate0011LessonQA(t *testing.T) {
	d := openAt(t, 10)
	w := d.writer
	mustExec(t, w, `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'r', 'R', '{}')`)
	mustExec(t, w, `INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES (7, 1, 'k', 'T', 't', 1, 't', '01-t')`)
	mustExec(t, w, `INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (40, 7, 'lesson', 'topics/01-t/lesson/lesson.md', 'h', 3)`)
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status, auto_attempt, not_before) VALUES (90, 'lesson', 'topic:7', 7, 'succeeded', 2, 'nb')`)
	mustExec(t, w, `INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current, job_id) VALUES (5, 7, 1, 40, '[]', 1, 90)`)
	if err := d.migrateTo(11); err != nil {
		t.Fatalf("migrate to 11: %v", err)
	}
	var attempt int
	var nb string
	if err := w.QueryRow(`SELECT j.auto_attempt, j.not_before FROM lesson_versions l JOIN jobs j ON j.id = l.job_id`).Scan(&attempt, &nb); err != nil || attempt != 2 || nb != "nb" {
		t.Fatalf("job row: %d %q %v", attempt, nb, err)
	}
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (91, 'qa', 'topic:7', 7, 'running')`)
	mustExec(t, w, `INSERT INTO lesson_qa (topic_id, lesson_version_id, question, answer_md, job_id) VALUES (7, 5, 'q', 'a', 91)`)
	if _, err := w.Exec(`INSERT INTO jobs (kind, scope_key, topic_id, status) VALUES ('lesson', 'topic:7', 7, 'queued')`); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Errorf("one active job per scope must hold after the rebuild: %v", err)
	}
	if _, err := w.Exec(`INSERT INTO jobs (kind, scope_key, status) VALUES ('bogus', 'x', 'queued')`); err == nil {
		t.Error("kind CHECK must still reject unknown kinds")
	}
	var n int
	if err := w.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name IN ('uq_jobs_active_scope','idx_jobs_queue','idx_jobs_topic','idx_jobs_scope')`).Scan(&n); err != nil || n != 4 {
		t.Errorf("jobs indexes = %d (%v), want 4", n, err)
	}
}

// T11.3: 0012 rebuilds jobs for kind 'flashcards'; rows and indexes survive; flashcards boxes are 1..5.
func TestMigrate0012Flashcards(t *testing.T) {
	d := openAt(t, 11)
	w := d.writer
	mustExec(t, w, `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'r', 'R', '{}')`)
	mustExec(t, w, `INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES (7, 1, 'k', 'T', 't', 1, 't', '01-t')`)
	mustExec(t, w, `INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (40, 7, 'lesson', 'topics/01-t/lesson/lesson.md', 'h', 3)`)
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (90, 'qa', 'topic:7', 7, 'succeeded')`)
	mustExec(t, w, `INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current, job_id) VALUES (5, 7, 1, 40, '[]', 1, 90)`)
	if err := d.migrateTo(12); err != nil {
		t.Fatalf("migrate to 12: %v", err)
	}
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (91, 'flashcards', 'topic:7', 7, 'running')`)
	mustExec(t, w, `INSERT INTO flashcards (topic_id, lesson_version_id, front, back, job_id) VALUES (7, 5, 'f', 'b', 91)`)
	if _, err := w.Exec(`INSERT INTO flashcards (topic_id, lesson_version_id, front, back, box, job_id) VALUES (7, 5, 'f', 'b', 6, 91)`); err == nil {
		t.Error("box 6 must be rejected")
	}
	if _, err := w.Exec(`INSERT INTO jobs (kind, scope_key, topic_id, status) VALUES ('lesson', 'topic:7', 7, 'queued')`); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Errorf("one active job per scope must hold after the rebuild: %v", err)
	}
	var n int
	if err := w.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name IN ('uq_jobs_active_scope','idx_jobs_queue','idx_jobs_topic','idx_jobs_scope')`).Scan(&n); err != nil || n != 4 {
		t.Errorf("jobs indexes = %d (%v), want 4", n, err)
	}
}

// T13.3: opening an older-schema database first saves it as .app/backup/pre-migrate-v<old>.db.
func TestOpenBacksUpBeforeMigrate(t *testing.T) {
	old := len(migrations) - 1
	d := openAt(t, old)
	mustExec(t, d.writer, `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'r', 'Old', '{}')`)
	d.writer.Close()

	db, err := Open(d.path)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	bak := filepath.Join(filepath.Dir(d.path), ".app", "backup", fmt.Sprintf("pre-migrate-v%d.db", old))
	if err := QuickCheck(bak); err != nil {
		t.Fatalf("pre-migrate backup: %v", err)
	}
	b, err := OpenReadOnly(bak)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var title string
	if v, _ := b.UserVersion(); v != old {
		t.Fatalf("backup user_version = %d, want %d", v, old)
	}
	if err := b.Writer().QueryRow(`SELECT title FROM roadmaps WHERE id = 1`).Scan(&title); err != nil || title != "Old" {
		t.Fatalf("backup row: %q %v", title, err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(bak), "*.tmp")); len(left) != 0 {
		t.Fatalf("temp left: %v", left)
	}

	// A new database and a current one make no backup.
	fresh := filepath.Join(t.TempDir(), "app.db")
	for range 2 {
		db, err := Open(fresh)
		if err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(fresh), ".app")); !os.IsNotExist(err) {
		t.Fatalf("fresh database got a backup dir: %v", err)
	}
}

// T13.9: the per-exercise "latest evaluated answer" subquery and the rubric lookup use indexes, not scans.
func TestMigrate0013IndexesUsed(t *testing.T) {
	d := openAt(t, 13)
	for q, want := range map[string]string{
		`SELECT 1 FROM attempt_items i WHERE i.exercise_id = 1 AND i.status = 'evaluated'`: "idx_attempt_items_exercise",
		`SELECT 1 FROM exercise_sets x WHERE x.rubric_file = 1`:                            "idx_exercise_sets_rubric",
		`SELECT kind, COUNT(*) FROM jobs WHERE finished_at >= '2026' GROUP BY kind`:        "idx_jobs_finished",
	} {
		rows, err := d.writer.Query("EXPLAIN QUERY PLAN " + q)
		if err != nil {
			t.Fatal(err)
		}
		var plan strings.Builder
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			plan.WriteString(detail + "\n")
		}
		rows.Close()
		if !strings.Contains(plan.String(), want) {
			t.Errorf("%s\nplan:\n%s\nwant %s", q, plan.String(), want)
		}
	}
}

// T16.2: 0016 rebuilds jobs for kind 'drills'; old rows, all five jobs indexes and FK integrity survive;
// drills/drill_answers enforce their kind, box, choice and confidence ranges.
func TestMigrate0016Drills(t *testing.T) {
	d := openAt(t, 15)
	w := d.writer
	mustExec(t, w, `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'r', 'R', '{}')`)
	mustExec(t, w, `INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES (7, 1, 'k', 'T', 't', 1, 't', '01-t')`)
	mustExec(t, w, `INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (40, 7, 'lesson', 'topics/01-t/lesson/lesson.md', 'h', 3)`)
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status, finished_at) VALUES (90, 'flashcards', 'topic:7', 7, 'succeeded', '2026-12-01T00:00:00.000Z')`)
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (91, 'qa', 'topic:7', 7, 'running')`)
	mustExec(t, w, `INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current, job_id) VALUES (5, 7, 1, 40, '[]', 1, 90)`)
	mustExec(t, w, `INSERT INTO flashcards (topic_id, lesson_version_id, front, back, job_id) VALUES (7, 5, 'f', 'b', 90)`)
	if err := d.migrateTo(16); err != nil {
		t.Fatalf("migrate to 16: %v", err)
	}

	var n int
	if err := w.QueryRow(`SELECT COUNT(*) FROM jobs WHERE id IN (90, 91)`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("old jobs = %d (%v), want 2", n, err)
	}
	if _, err := w.Exec(`INSERT INTO jobs (kind, scope_key, topic_id, status) VALUES ('drills', 'topic:7', 7, 'queued')`); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Errorf("one active job per scope must hold after the rebuild: %v", err)
	}
	mustExec(t, w, `UPDATE jobs SET status = 'succeeded' WHERE id = 91`)
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (92, 'drills', 'topic:7', 7, 'running')`)
	if err := w.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'jobs' AND name IN ('uq_jobs_active_scope','idx_jobs_queue','idx_jobs_topic','idx_jobs_scope','idx_jobs_finished')`).Scan(&n); err != nil || n != 5 {
		t.Errorf("jobs indexes = %d (%v), want 5", n, err)
	}
	rows, err := w.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Error("foreign_key_check is not clean after 0016")
	}
	rows.Close()

	mustExec(t, w, `INSERT INTO drills (id, topic_id, lesson_version_id, concept, program, kind, expected, explanation_md, job_id) VALUES (1, 7, 5, 'c', 'package main', 'output', 'hi', 'e', 92)`)
	mustExec(t, w, `INSERT INTO drill_answers (drill_id, prediction, choice, confidence, correct) VALUES (1, 'hi', 'output', 3, 1)`)
	for _, bad := range []string{
		`INSERT INTO drills (topic_id, lesson_version_id, concept, program, kind, expected, explanation_md, job_id) VALUES (7, 5, 'c', 'p', 'rejected', '', 'e', 92)`,
		`INSERT INTO drills (topic_id, lesson_version_id, concept, program, kind, expected, explanation_md, box, job_id) VALUES (7, 5, 'c', 'p', 'output', '', 'e', 6, 92)`,
		`INSERT INTO drill_answers (drill_id, choice, confidence, correct) VALUES (1, 'timeout', 2, 0)`,
		`INSERT INTO drill_answers (drill_id, choice, confidence, correct) VALUES (1, 'output', 4, 0)`,
		`INSERT INTO drill_answers (drill_id, choice, confidence, correct) VALUES (1, 'output', 0, 0)`,
		`INSERT INTO drill_answers (drill_id, choice, confidence, correct) VALUES (99, 'output', 2, 0)`,
	} {
		if _, err := w.Exec(bad); err == nil {
			t.Errorf("must be rejected: %s", bad)
		}
	}
}

// T17.5: hint_reveals keeps one row per (exercise, level), level 1..3, and references a real exercise.
func TestMigrate0017HintReveals(t *testing.T) {
	d := openAt(t, 16)
	w := d.writer
	mustExec(t, w, `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'r', 'R', '{}')`)
	mustExec(t, w, `INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES (7, 1, 'k', 'T', 't', 1, 't', '01-t')`)
	for i, k := range []string{"exercises_md", "manifest", "rubric", "answer"} {
		mustExec(t, w, fmt.Sprintf(`INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (%d, 7, '%s', 'f%d', 'h', 1)`, 40+i, k, i))
	}
	mustExec(t, w, `INSERT INTO exercise_sets (id, topic_id, version, exercises_file, manifest_file, rubric_file, is_current) VALUES (3, 7, 1, 40, 41, 42, 1)`)
	mustExec(t, w, `INSERT INTO exercises (id, set_id, ex_id, ord, title, type, difficulty, weight, answer_file_id, template_sha256) VALUES (9, 3, 'q01', 1, 'E', 'coding', 'easy', 1, 43, 't')`)
	if err := d.migrateTo(17); err != nil {
		t.Fatalf("migrate to 17: %v", err)
	}
	mustExec(t, w, `INSERT INTO hint_reveals (exercise_id, level) VALUES (9, 1)`)
	mustExec(t, w, `INSERT INTO hint_reveals (exercise_id, level) VALUES (9, 3)`)
	rows, err := w.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Error("foreign_key_check is not clean after 0017")
	}
	rows.Close()
	for _, bad := range []string{
		`INSERT INTO hint_reveals (exercise_id, level) VALUES (9, 0)`,
		`INSERT INTO hint_reveals (exercise_id, level) VALUES (9, 4)`,
		`INSERT INTO hint_reveals (exercise_id, level) VALUES (9, 1)`,
		`INSERT INTO hint_reveals (exercise_id, level) VALUES (99, 2)`,
	} {
		if _, err := w.Exec(bad); err == nil {
			t.Errorf("must be rejected: %s", bad)
		}
	}
}

// T18.4: lesson_qa.attempt_item_id ties a question to one exercise report; old questions stay lesson questions (NULL).
func TestMigrate0018QAReportItem(t *testing.T) {
	d := openAt(t, 17)
	w := d.writer
	mustExec(t, w, `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'r', 'R', '{}')`)
	mustExec(t, w, `INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES (7, 1, 'k', 'T', 't', 1, 't', '01-t')`)
	for i, k := range []string{"lesson", "exercises_md", "manifest", "rubric", "answer", "result", "summary", "report"} {
		mustExec(t, w, fmt.Sprintf(`INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (%d, 7, '%s', 'f%d', 'h', 1)`, 40+i, k, i))
	}
	mustExec(t, w, `INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current) VALUES (5, 7, 1, 40, '[]', 1)`)
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (1, 'qa', 'topic:7', 7, 'succeeded'), (2, 'qa', 'topic:7', 7, 'succeeded')`)
	mustExec(t, w, `INSERT INTO lesson_qa (id, topic_id, lesson_version_id, question, answer_md, job_id) VALUES (1, 7, 5, 'q', 'a', 1)`)
	mustExec(t, w, `INSERT INTO exercise_sets (id, topic_id, version, exercises_file, manifest_file, rubric_file, is_current) VALUES (3, 7, 1, 41, 42, 43, 1)`)
	mustExec(t, w, `INSERT INTO exercises (id, set_id, ex_id, ord, title, type, difficulty, weight, answer_file_id, template_sha256) VALUES (9, 3, 'q01', 1, 'E', 'coding', 'easy', 1, 44, 't')`)
	mustExec(t, w, `INSERT INTO attempts (id, set_id, attempt_no, mode, rubric_version, topic_score, answered_count, total_count, is_partial, result_file, summary_file, started_at, finished_at)
		VALUES (2, 3, 1, 'full', 1, 50, 1, 1, 0, 45, 46, 'x', 'x')`)
	mustExec(t, w, `INSERT INTO attempt_items (id, attempt_id, exercise_id, status, score, report_file) VALUES (8, 2, 9, 'evaluated', 50, 47)`)
	if err := d.migrateTo(18); err != nil {
		t.Fatalf("migrate to 18: %v", err)
	}
	var n int
	if err := w.QueryRow(`SELECT COUNT(*) FROM lesson_qa WHERE id = 1 AND attempt_item_id IS NULL`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("old question = %d (%v), want a lesson question", n, err)
	}
	mustExec(t, w, `INSERT INTO lesson_qa (topic_id, lesson_version_id, question, answer_md, job_id, attempt_item_id) VALUES (7, 5, 'q', 'a', 2, 8)`)
	rows, err := w.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Error("foreign_key_check is not clean after 0018")
	}
	rows.Close()
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (3, 'qa', 'topic:7', 7, 'succeeded')`)
	if _, err := w.Exec(`INSERT INTO lesson_qa (topic_id, lesson_version_id, question, answer_md, job_id, attempt_item_id) VALUES (7, 5, 'q', 'a', 3, 99)`); err == nil {
		t.Error("a missing attempt item must be rejected")
	}
}

// T19.2: 0019 rebuilds jobs for kind 'project'; old rows and the five jobs indexes survive; projects
// keeps one row per topic version.
func TestMigrate0019Projects(t *testing.T) {
	d := openAt(t, 18)
	w := d.writer
	mustExec(t, w, `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'r', 'R', '{}')`)
	mustExec(t, w, `INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES (7, 1, 'k', 'T', 't', 1, 't', '01-t')`)
	mustExec(t, w, `INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (40, 7, 'rubric', 'topics/01-t/.internal/project-v1.json', 'h', 3)`)
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (90, 'drills', 'topic:7', 7, 'succeeded')`)
	if err := d.migrateTo(19); err != nil {
		t.Fatalf("migrate to 19: %v", err)
	}
	var n int
	if err := w.QueryRow(`SELECT COUNT(*) FROM jobs WHERE id = 90`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("old jobs = %d (%v), want 1", n, err)
	}
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (91, 'project', 'topic:7', 7, 'running')`)
	if err := w.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'jobs' AND name IN ('uq_jobs_active_scope','idx_jobs_queue','idx_jobs_topic','idx_jobs_scope','idx_jobs_finished')`).Scan(&n); err != nil || n != 5 {
		t.Errorf("jobs indexes = %d (%v), want 5", n, err)
	}
	mustExec(t, w, `INSERT INTO projects (topic_id, version, spec_file, job_id) VALUES (7, 1, 40, 91)`)
	for _, bad := range []string{
		`INSERT INTO projects (topic_id, version, spec_file, job_id) VALUES (7, 1, 40, 91)`,
		`INSERT INTO projects (topic_id, version, spec_file, job_id) VALUES (7, 0, 40, 91)`,
	} {
		if _, err := w.Exec(bad); err == nil {
			t.Errorf("must be rejected: %s", bad)
		}
	}
}

// T19.3: 0020 adds jobs kind 'project_evaluate' and project_evaluations, one row per attempt; tests
// counts are both set or both NULL ("no tests") and passed never exceeds total.
func TestMigrate0020ProjectEvaluations(t *testing.T) {
	d := openAt(t, 19)
	w := d.writer
	mustExec(t, w, `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'r', 'R', '{}')`)
	mustExec(t, w, `INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES (7, 1, 'k', 'T', 't', 1, 't', '01-t')`)
	mustExec(t, w, `INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (40, 7, 'rubric', 'a', 'h', 3), (41, 7, 'report', 'b', 'h', 3)`)
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (90, 'project', 'topic:7', 7, 'succeeded')`)
	mustExec(t, w, `INSERT INTO projects (id, topic_id, version, spec_file, job_id) VALUES (5, 7, 1, 40, 90)`)
	if err := d.migrateTo(20); err != nil {
		t.Fatalf("migrate to 20: %v", err)
	}
	var n int
	if err := w.QueryRow(`SELECT COUNT(*) FROM jobs WHERE id = 90`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("old jobs = %d (%v), want 1", n, err)
	}
	mustExec(t, w, `INSERT INTO jobs (id, kind, scope_key, topic_id, status) VALUES (91, 'project_evaluate', 'topic:7', 7, 'running')`)
	if err := w.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'jobs' AND name IN ('uq_jobs_active_scope','idx_jobs_queue','idx_jobs_topic','idx_jobs_scope','idx_jobs_finished')`).Scan(&n); err != nil || n != 5 {
		t.Errorf("jobs indexes = %d (%v), want 5", n, err)
	}
	mustExec(t, w, `INSERT INTO project_evaluations (project_id, attempt, score, tests_passed, tests_total, report_file, job_id) VALUES (5, 1, 70, 2, 3, 41, 91)`)
	mustExec(t, w, `INSERT INTO project_evaluations (project_id, attempt, score, report_file, job_id) VALUES (5, 2, 80, 41, 91)`)
	for _, bad := range []string{
		`INSERT INTO project_evaluations (project_id, attempt, score, report_file, job_id) VALUES (5, 1, 70, 41, 91)`,
		`INSERT INTO project_evaluations (project_id, attempt, score, tests_passed, tests_total, report_file, job_id) VALUES (5, 3, 70, 4, 3, 41, 91)`,
		`INSERT INTO project_evaluations (project_id, attempt, score, tests_passed, report_file, job_id) VALUES (5, 3, 70, 1, 41, 91)`,
		`INSERT INTO project_evaluations (project_id, attempt, score, report_file, job_id) VALUES (5, 3, 101, 41, 91)`,
	} {
		if _, err := w.Exec(bad); err == nil {
			t.Errorf("must be rejected: %s", bad)
		}
	}
}

// T27.3: 0031 adds lesson_blocks, one row per key of a lesson version, with all five kinds from the start.
func TestMigrate0031LessonBlocks(t *testing.T) {
	d := openAt(t, 30)
	w := d.writer
	mustExec(t, w, `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'r', 'R', '{}')`)
	mustExec(t, w, `INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES (7, 1, 'k', 'T', 't', 1, 't', '01-t')`)
	mustExec(t, w, `INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (40, 7, 'lesson', 'a', 'h', 3)`)
	mustExec(t, w, `INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current) VALUES (5, 7, 1, 40, '[]', 1)`)
	if err := d.migrateTo(31); err != nil {
		t.Fatalf("migrate to 31: %v", err)
	}
	const ins = `INSERT INTO lesson_blocks (lesson_version_id, key, kind, ord, title, alt_text, spec, spec_sha256) VALUES (?, ?, ?, 1, 't', 'a', '{}', 'h')`
	for _, kind := range []string{"diagram", "sequence", "trace", "explore", "check"} {
		mustExec(t, w, ins, 5, kind, kind)
	}
	for _, bad := range [][]any{{5, "diagram", "diagram"}, {5, "x", "video"}, {6, "d1", "diagram"}} {
		if _, err := w.Exec(ins, bad...); err == nil {
			t.Errorf("must be rejected: %v", bad)
		}
	}
	var n int
	if err := w.QueryRow(`SELECT COUNT(*) FROM lesson_versions`).Scan(&n); err != nil || n != 1 {
		t.Errorf("lesson versions = %d (%v), want 1", n, err)
	}
}

// T27.7: 0032 adds block_answers; an answer needs a lesson version, not a lesson_blocks row, which come and go.
func TestMigrate0032BlockAnswers(t *testing.T) {
	d := openAt(t, 31)
	w := d.writer
	mustExec(t, w, `INSERT INTO roadmaps (id, slug, title, select_rule) VALUES (1, 'r', 'R', '{}')`)
	mustExec(t, w, `INSERT INTO topics (id, roadmap_id, stable_key, title, title_norm, ord, slug, dir_name) VALUES (7, 1, 'k', 'T', 't', 1, 't', '01-t')`)
	mustExec(t, w, `INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (40, 7, 'lesson', 'a', 'h', 3)`)
	mustExec(t, w, `INSERT INTO lesson_versions (id, topic_id, version, file_id, keywords, is_current) VALUES (5, 7, 1, 40, '[]', 1)`)
	mustExec(t, w, `INSERT INTO lesson_blocks (lesson_version_id, key, kind, ord, title, alt_text, spec, spec_sha256) VALUES (5, 'c1', 'check', 1, '', 'a', '{}', 'h')`)
	if err := d.migrateTo(32); err != nil {
		t.Fatalf("migrate to 32: %v", err)
	}
	const ins = `INSERT INTO block_answers (lesson_version_id, block_key, spec_sha256, choice, correct) VALUES (?, 'c1', 'h', ?, ?)`
	mustExec(t, w, ins, 5, 0, 1)
	mustExec(t, w, ins, 5, 0, 1) // the same form again
	for _, bad := range [][]any{{6, 0, 1}, {5, -1, 0}, {5, 0, 2}} {
		if _, err := w.Exec(ins, bad...); err == nil {
			t.Errorf("must be rejected: %v", bad)
		}
	}
	mustExec(t, w, `DELETE FROM lesson_blocks`)
	var n int
	if err := w.QueryRow(`SELECT COUNT(*) FROM block_answers WHERE created_at LIKE '20%Z'`).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d answers (%v), want 2", n, err)
	}
}
