package rebuild_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"learninghub/internal/fsx"
	"learninghub/internal/roadmap"
	"learninghub/internal/services/rebuild"
	"learninghub/internal/services/roadmaps"
	"learninghub/internal/store"
)

const chaptersMD = "# Go\n\n## Basics\n\n### Types\n\n### Loops\n\n## Concurrency\n\n### Goroutines\n"

// topicRows is every topic as roadmap, key, title, state, ord, group key, source range, folder, origin and parent key.
func topicRows(t *testing.T, db *store.DB) (string, string) {
	t.Helper()
	rows, err := db.Writer().Query(`SELECT r.slug, t.stable_key, t.title, t.state, t.ord, COALESCE(g.stable_key, ''),
		COALESCE(t.source_start_line, 0), COALESCE(t.source_end_line, 0), t.dir_name, t.origin, COALESCE(p.stable_key, '')
		FROM topics t JOIN roadmaps r ON r.id = t.roadmap_id LEFT JOIN groups g ON g.id = t.group_id
		LEFT JOIN topics p ON p.id = t.parent_id ORDER BY t.dir_name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var slug, key, title, state, group, dir, origin, parent string
		var ord float64
		var start, end int
		if err := rows.Scan(&slug, &key, &title, &state, &ord, &group, &start, &end, &dir, &origin, &parent); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s %s %q %s %v %s %d-%d %s %s ^%s", slug, key, title, state, ord, group, start, end, dir, origin, parent))
	}
	var rule string
	db.Writer().QueryRow(`SELECT select_rule FROM roadmaps`).Scan(&rule)
	return strings.Join(out, "\n"), rule
}

// CR-19: a level-rule import with an excluded topic, re-imported with a chapters rule, rebuilds to the same topics.
func TestRebuildKeepsSelectionRule(t *testing.T) {
	base := t.TempDir()
	dbPath := filepath.Join(base, "app.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ctx := context.Background()
	s := roadmaps.NewService(db, root)

	confirm := func(rid int64, c roadmaps.Choice) {
		t.Helper()
		var id string
		var err error
		if rid == 0 {
			id, err = s.CreateDraft(ctx, "go.md", []byte(chaptersMD))
		} else {
			id, err = s.CreateReimport(ctx, rid, "go.md", []byte(chaptersMD))
		}
		if err != nil {
			t.Fatal(err)
		}
		d, err := s.Draft(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetChoice(ctx, d, c); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.Confirm(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	level := roadmap.Rule{Kind: roadmap.RuleLevel, Level: 2}
	sel, err := roadmap.Select(roadmap.Parse([]byte(chaptersMD)), level)
	if err != nil || len(sel.Topics) != 2 {
		t.Fatalf("level 2: %v %v", sel, err)
	}
	confirm(0, roadmaps.Choice{Rule: level, Excluded: []string{sel.Topics[1].StableKey}}) // Concurrency never recorded
	var rid int64
	db.Writer().QueryRow(`SELECT id FROM roadmaps`).Scan(&rid)
	confirm(rid, roadmaps.Choice{Rule: roadmap.Rule{Kind: roadmap.RuleChapters, Chapters: []roadmap.Chapter{
		{Line: 5, EndLine: 8, Title: "Types and loops"}, {Line: 11, EndLine: 11, Title: "Goroutines"}}}})

	wantTopics, wantRule := topicRows(t, db)
	if !strings.Contains(wantTopics, "archived") || !strings.Contains(wantRule, "chapters") {
		t.Fatalf("setup: %s\n%s", wantTopics, wantRule)
	}
	db.Close()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		os.Remove(dbPath + suffix)
	}

	db, err = store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rep, err := rebuild.Run(ctx, db, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Warnings) != 0 {
		t.Errorf("warnings: %v", rep.Warnings)
	}
	gotTopics, gotRule := topicRows(t, db)
	if gotTopics != wantTopics || gotRule != wantRule {
		t.Errorf("after rebuild:\n%s\n%s\nwant:\n%s\n%s", gotTopics, gotRule, wantTopics, wantRule)
	}
}

// T8.3: a tree import (one parent unticked) rebuilds with the same parent_id links.
func TestRebuildKeepsTreeParents(t *testing.T) {
	base := t.TempDir()
	dbPath := filepath.Join(base, "app.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ctx := context.Background()
	s := roadmaps.NewService(db, root)
	tree := roadmap.Rule{Kind: roadmap.RuleTree}
	sel, err := roadmap.Select(roadmap.Parse([]byte(chaptersMD)), tree)
	if err != nil || len(sel.Topics) != 5 || sel.Topics[3].Title != "Concurrency" {
		t.Fatalf("tree: %+v %v", sel, err)
	}
	id, _ := s.CreateDraft(ctx, "go.md", []byte(chaptersMD))
	d, _ := s.Draft(ctx, id)
	if err := s.SetChoice(ctx, d, roadmaps.Choice{Rule: tree, Excluded: []string{sel.Topics[3].StableKey}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Confirm(ctx, id); err != nil {
		t.Fatal(err)
	}
	wantTopics, wantRule := topicRows(t, db)
	if strings.Count(wantTopics, "^"+sel.Topics[0].StableKey) != 2 {
		t.Fatalf("setup: Types and Loops must hang from Basics:\n%s", wantTopics)
	}
	db.Close()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		os.Remove(dbPath + suffix)
	}
	db, err = store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := rebuild.Run(ctx, db, root); err != nil {
		t.Fatal(err)
	}
	if gotTopics, gotRule := topicRows(t, db); gotTopics != wantTopics || gotRule != wantRule {
		t.Errorf("after rebuild:\n%s\n%s\nwant:\n%s\n%s", gotTopics, gotRule, wantTopics, wantRule)
	}
}

// CR-118: a topic renamed twice through links stays one topic in its old folder, with the sets of every key.
func TestRebuildKeepsLinkedRenames(t *testing.T) {
	base := t.TempDir()
	dbPath := filepath.Join(base, "app.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ctx := context.Background()
	s := roadmaps.NewService(db, root)
	src := func(names ...string) []byte {
		return []byte("# Go\n\n## Basics\n\n### " + strings.Join(names, "\n\n### ") + "\n")
	}
	id, err := s.CreateDraft(ctx, "go.md", src("Types", "Loops", "Maps"))
	if err != nil {
		t.Fatal(err)
	}
	rid, _, err := s.Confirm(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	rename := func(content []byte, links map[string]string) { // links: new title -> old title
		t.Helper()
		id, err := s.CreateReimport(ctx, rid, "go.md", content)
		if err != nil {
			t.Fatal(err)
		}
		d, err := s.Draft(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		diff, err := s.Diff(ctx, d)
		if err != nil {
			t.Fatal(err)
		}
		keys := map[string]string{}
		for _, n := range diff.New {
			for _, g := range diff.Gone {
				if links[n.Title] == g.Title {
					keys[n.Key] = g.Key
				}
			}
		}
		if len(keys) != len(links) {
			t.Fatalf("setup: links %v of %+v", keys, diff)
		}
		if _, _, err := s.ConfirmLinked(ctx, id, keys); err != nil {
			t.Fatal(err)
		}
	}
	addSet := func(v int) { // a set under the key the topic has now
		t.Helper()
		var key string
		if err := db.Writer().QueryRow(`SELECT stable_key FROM topics WHERE dir_name = '02-loops'`).Scan(&key); err != nil {
			t.Fatal(err)
		}
		m := fmt.Sprintf(`{"schema_version":1,"topic":{"stable_key":%q,"title":"x"},
			"set":{"version":%d,"rubric_version":1,"created_at":"2026-11-01T10:00:00Z","generator":{"adapter":"agy","model":"m1","skill":"exercises","skill_version":"1"}},
			"exercises":[{"id":"q01","order":1,"title":"One","type":"coding","difficulty":"easy","weight":1,"answer":{"slug":"one","ext":".go","file_name":"q01-one.go"}}]}`, key, v)
		res := fmt.Sprintf(`{"schema_version":1,"topic":{"stable_key":%q,"title":"x"},"set_version":%d,"attempt_no":1,"mode":"full",
			"rubric_version":1,"started_at":"2026-11-02T10:00:00Z","finished_at":"2026-11-02T10:05:00Z",
			"evaluator":{"adapter":"agy","model":"m1","skill":"evaluate","skill_version":"2"},
			"items":[{"exercise_id":"q01","weight":1,"status":"unanswered","score":0}],
			"aggregate":{"weighted_score":0,"answered_count":0,"total_count":1,"partial":true,
			 "formula":"sum(weight_i*score_i)/sum(weight_i); unanswered=0","computed_by":"app"}}`, key, v)
		for rel, body := range map[string]string{
			fmt.Sprintf("topics/02-loops/exercises/v%d/manifest.json", v):       m,
			fmt.Sprintf("topics/02-loops/reports/v%d/attempt-1/result.json", v): res,
		} {
			if err := root.WriteNew(rel, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := root.WriteNew("topics/01-types/lesson/lesson.md", []byte("# Types\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	addSet(1)
	// Types has only a lesson: its folder is found by the old title's slug. Maps gets no files at all.
	rename(src("Type", "Loop", "Map"), map[string]string{"Type": "Types", "Loop": "Loops", "Map": "Maps"})
	addSet(2)
	rename(src("Type", "Looping", "Map"), map[string]string{"Looping": "Loop"})
	addSet(3)

	wantTopics, _ := topicRows(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Join(base, "topics", "03-maps"))
	for _, suffix := range []string{"", "-wal", "-shm"} {
		os.Remove(dbPath + suffix)
	}
	db, err = store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rep, err := rebuild.Run(ctx, db, root)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := topicRows(t, db)
	// Without its folder, Map is inserted once, under a folder named after its new title.
	if want := strings.Replace(wantTopics, "03-maps", "03-map", 1); got != want {
		t.Errorf("after rebuild:\n%s\nwant:\n%s", got, want)
	}
	if rep.Sets != 3 || rep.Attempts != 3 {
		t.Errorf("sets %d attempts %d, want 3 and 3; warnings: %v", rep.Sets, rep.Attempts, rep.Warnings)
	}
}
