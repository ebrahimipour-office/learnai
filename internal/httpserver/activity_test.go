package httpserver

import (
	"path/filepath"
	"testing"
	"time"

	"learninghub/internal/store"
)

// T24.10: events fall on the days of now's zone, and a day whose midnight does not exist (Cairo, 24 April
// 2026) keeps its cell.
func TestActivityGridZone(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{`PRAGMA foreign_keys = OFF`, // only the time matters here
		`INSERT INTO lesson_qa (topic_id, lesson_version_id, question, answer_md, job_id, created_at) VALUES (1, 1, 'q', 'a', 1, '2026-04-23T22:30:00.000Z')`} {
		if _, err := db.Writer().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	a := &app{settings: Settings{DB: db}}
	a.lang.Store("en")
	at := time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)
	for zone, day := range map[string]string{"UTC": "2026-04-23", "Africa/Cairo": "2026-04-24", "Asia/Tehran": "2026-04-24"} {
		loc, ok := loadZone(zone)
		if !ok {
			t.Fatal(zone)
		}
		grid, err := a.activityGrid(t.Context(), at.In(loc))
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, d := range grid {
			if !d.Future && seen[d.Label] {
				t.Errorf("%s: %q twice", zone, d.Label)
			}
			seen[d.Label] = true
		}
		if len(grid) != 84 || !seen[day+": 1"] {
			t.Errorf("%s: %d cells, want 84 with %q", zone, len(grid), day+": 1")
		}
	}
}
