package rebuild_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"learninghub/internal/fsx"
	"learninghub/internal/services/rebuild"
	"learninghub/internal/services/topics"
	"learninghub/internal/store"
)

// CR-79: check flags (also on a carried score) and the latest broken marks survive a rebuild, so mastery does too.
func TestRebuildKeepsFlagsAndBroken(t *testing.T) {
	key := keyOf(t, "HTTP")
	manifest := fmt.Sprintf(`{"schema_version":1,"topic":{"stable_key":%q,"title":"HTTP"},
		"set":{"version":1,"rubric_version":1,"created_at":"2026-11-01T10:00:00Z","generator":{"adapter":"agy","model":"m1","skill":"exercises","skill_version":"1"}},
		"exercises":[
		 {"id":"q01","order":1,"title":"One","type":"coding","difficulty":"easy","weight":1,"answer":{"slug":"one","ext":".go","file_name":"q01-one.go"}},
		 {"id":"q02","order":2,"title":"Two","type":"conceptual","difficulty":"easy","weight":1,"answer":{"slug":"two","ext":".md","file_name":"q02-two.md"}}]}`, key)
	sha := fsx.HashString("x")
	// q01 is checked in attempt 1 and carried over in attempt 2; the broken mark moves from q01 to q02.
	result := func(no int, q01, q02 string) string {
		return fmt.Sprintf(`{"schema_version":1,"topic":{"stable_key":%q,"title":"HTTP"},"set_version":1,"attempt_no":%d,"mode":"full",
		"rubric_version":1,"started_at":"2026-11-02T10:00:00Z","finished_at":"2026-11-02T10:05:00Z",
		"evaluator":{"adapter":"agy","model":"m1","skill":"evaluate","skill_version":"2"},
		"items":[{"exercise_id":"q01","weight":1,"score":95,"answer_sha256":%q,%s},{"exercise_id":"q02","weight":1,"score":95,"answer_sha256":%q,"status":"evaluated","report_file":"q02-report.md","criteria_scores":[{"criterion_id":"c1","awarded":95,"max":100}]%s}],
		"aggregate":{"weighted_score":95,"answered_count":1,"total_count":1,"partial":false,
		 "formula":"sum(weight_i*score_i)/sum(weight_i); unanswered=0","computed_by":"app"}}`, key, no, sha, q01, sha, q02)
	}
	for _, c := range []struct {
		checks, flags string
		mastered      int
	}{
		{`"compile":{"status":"failed"}`, `["compile_failed"]`, 0},
		{`"compile":{"status":"ok"},"tests":{"status":"failed"}`, `["tests_failed"]`, 0},
		{`"compile":{"status":"ok"},"tests":{"status":"skipped"}`, `[]`, 1},
	} {
		t.Run(c.flags, func(t *testing.T) {
			base := t.TempDir()
			root, err := fsx.OpenRoot(base)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			for rel, body := range map[string]string{
				"roadmaps/go/rev-001.md":                          roadmapMD,
				"topics/02-http/exercises/v1/exercises.md":        "## [q01] One\n\n## [q02] Two\n",
				"topics/02-http/exercises/v1/manifest.json":       manifest,
				"topics/02-http/.internal/rubric-v1.json":         "{}",
				"topics/02-http/answers/v1/q01-one.go":            "x",
				"topics/02-http/answers/v1/q02-two.md":            "x",
				"topics/02-http/reports/v1/attempt-1/summary.md":  "s\n",
				"topics/02-http/reports/v1/attempt-1/result.json": result(1, `"status":"evaluated","report_file":"q01-report.md","criteria_scores":[{"criterion_id":"c1","awarded":95,"max":100}],"excluded":true,`+c.checks, ""),
				"topics/02-http/reports/v1/attempt-2/summary.md":  "s\n",
				"topics/02-http/reports/v1/attempt-2/result.json": result(2, `"status":"carried_over","carried_from_attempt":1`, `,"excluded":true`),
			} {
				if err := root.MkdirAll(filepath.ToSlash(filepath.Dir(rel)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := root.WriteNew(rel, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			db, err := store.Open(filepath.Join(base, "app.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			rep, err := rebuild.Run(context.Background(), db, root)
			if err != nil || rep.Attempts != 2 {
				t.Fatalf("report %+v, %v", rep, err)
			}
			var flags, broken string
			var score float64
			if err := db.Writer().QueryRow(`SELECT (SELECT group_concat(i.flags, '|') FROM attempt_items i JOIN exercises e ON e.id = i.exercise_id WHERE e.ex_id = 'q01'),
				(SELECT group_concat(e.ex_id) FROM exercise_flags f JOIN exercises e ON e.id = f.exercise_id),
				(SELECT topic_score FROM attempts WHERE attempt_no = 2)`).Scan(&flags, &broken, &score); err != nil {
				t.Fatal(err)
			}
			if flags != c.flags+"|"+c.flags || broken != "q02" || score != 95 {
				t.Errorf("flags %s broken %s score %v, want %s twice, q02, 95", flags, broken, score, c.flags)
			}
			tree, _, _, err := topics.NewService(db, root).List(context.Background(), topics.Filter{MasteryAt: 85})
			if err != nil || len(tree) != 1 || tree[0].MasteredN != c.mastered {
				t.Errorf("mastered: %+v (%v), want %d", tree, err, c.mastered)
			}
		})
	}
}
