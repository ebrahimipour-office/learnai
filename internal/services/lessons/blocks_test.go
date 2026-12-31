package lessons_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"learninghub/internal/ai/fake"
	"learninghub/internal/config"
	"learninghub/internal/jobs"
	"learninghub/internal/services/drills"
	"learninghub/internal/services/exercises"
	"learninghub/internal/services/flashcards"
	"learninghub/internal/services/lessons"
	"learninghub/internal/services/projects"
	"learninghub/internal/services/qa"
	"learninghub/internal/services/recall"
	"learninghub/internal/viz"
)

func block(t *testing.T) viz.Block {
	t.Helper()
	spec, err := os.ReadFile("../../viz/testdata/goroutine.json")
	if err != nil {
		t.Fatal(err)
	}
	b, err := viz.New(viz.KindDiagram, spec)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// blocks lists the rows of topic 2 as "v<version> <ord> <key>".
func (e *env) blocks() string {
	e.t.Helper()
	var s string
	if err := e.db.Writer().QueryRow(`SELECT COALESCE(group_concat(x), '') FROM (SELECT 'v' || v.version || ' ' || b.ord || ' ' || b.key AS x
		FROM lesson_blocks b JOIN lesson_versions v ON v.id = b.lesson_version_id WHERE v.topic_id = 2 ORDER BY v.version, b.ord)`).Scan(&s); err != nil {
		e.t.Fatal(err)
	}
	return s
}

func withKey(b viz.Block, key string) string {
	return strings.Replace(b.Fence(), `"id":"d1"`, `"id":"`+key+`"`, 1)
}

// T27.3: the rows are the drawable pictures of the file, in order; indexing again replaces them.
func TestIndexBlocks(t *testing.T) {
	e := setup(t)
	b := block(t)
	broken := strings.Replace(withKey(b, "bad"), `"to":"dead"`, `"to":"nowhere"`, 1)
	md := "# v1\n\n" + b.Fence() + "\n" + broken + "\n" + withKey(b, "d2") + "\n" + b.Fence()
	if st, code := e.run(output(md, "a"), `{}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	if got := e.blocks(); got != "v1 1 d1,v1 3 d2" {
		t.Fatalf("blocks = %q, want the two that can be drawn", got)
	}
	if n := e.count(`SELECT COUNT(*) FROM lesson_blocks WHERE key = 'd1' AND kind = 'diagram' AND title = ? AND alt_text = ? AND spec = ? AND spec_sha256 = ?`,
		b.Title, b.Text, string(b.Spec), b.SHA256); n != 1 {
		t.Error("the row differs from the block")
	}
	// Search finds the words of a picture, not the names of its JSON fields.
	for q, want := range map[string]int{lessons.SearchFold("زمان‌بند آن را Running"): 1, "nodes": 0, "lh-diagram": 0} {
		if n := e.count(`SELECT COUNT(*) FROM lesson_fts WHERE lesson_fts MATCH ?`, `"`+q+`"`); n != want {
			t.Errorf("search %q: %d hits, want %d", q, n, want)
		}
	}

	// An edit no sync has seen goes to history with the old version, and so do its pictures.
	if err := e.root.WriteAtomic(lessonRel, []byte("# edited\n\n"+withKey(b, "mine")), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, code := e.run(output("# v2\n\n"+withKey(b, "d9"), "a"), `{"confirm_regenerate":true}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	if got := e.blocks(); got != "v1 1 mine,v2 1 d9" {
		t.Errorf("blocks after regenerating = %q", got)
	}

	var v2 int64
	if err := e.db.Writer().QueryRow(`SELECT id FROM lesson_versions WHERE topic_id = 2 AND version = 2`).Scan(&v2); err != nil {
		t.Fatal(err)
	}
	if err := e.db.WithTx(context.Background(), func(tx *sql.Tx) error {
		return lessons.IndexBlocks(context.Background(), tx, v2, []byte("# no pictures\n"))
	}); err != nil {
		t.Fatal(err)
	}
	if got := e.blocks(); got != "v1 1 mine" {
		t.Errorf("blocks after removing them = %q", got)
	}
}

// T27.3: no AI job is sent the JSON of a picture; every job that gets a lesson gets the picture's text.
func TestAIInputsHavePlainPictures(t *testing.T) {
	e := setup(t)
	b := block(t)
	if st, code := e.run(output("# HTTP\n\n"+b.Fence()+"\nپایان", "goroutine"), `{}`); st != "succeeded" {
		t.Fatalf("status %s (%s)", st, code)
	}
	// Topic 1 is a chapter with the lessons of topics 2 and 3 under it, and has a lesson of its own.
	md := e.read(lessonRel)
	for _, x := range []struct {
		topic int
		dir   string
	}{{1, "01-intro"}, {3, "03-routing"}} {
		rel := "topics/" + x.dir + "/lesson/lesson.md"
		if err := e.root.MkdirAll("topics/"+x.dir+"/lesson", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := e.root.WriteNew(rel, []byte(md), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.Writer().Exec(`INSERT INTO files (id, topic_id, kind, rel_path, sha256, size_bytes) VALUES (?, ?, 'lesson', ?, 'x', 1)`, 100+x.topic, x.topic, rel); err != nil {
			t.Fatal(err)
		}
		if _, err := e.db.Writer().Exec(`INSERT INTO lesson_versions (topic_id, version, file_id, keywords, is_current) VALUES (?, 1, ?, '[{"term":"a"}]', 1)`, x.topic, 100+x.topic); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.db.Writer().Exec(`UPDATE topics SET parent_id = 1 WHERE id IN (2, 3)`); err != nil {
		t.Fatal(err)
	}

	const big = 200 << 10
	ex := config.DefaultConfig(t.TempDir()).Exercises
	for i, c := range []struct {
		name, params, file string
		topic              int64
		handle             func(*fake.Adapter) jobs.Handler
	}{
		{"lesson again", `{"confirm_regenerate":true,"note":"simpler"}`, "previous_lesson.md", 2, func(a *fake.Adapter) jobs.Handler {
			return (&lessons.Service{DB: e.db, Root: e.root, Adapter: a, Timeout: time.Minute, Stall: time.Minute, MaxSource: big}).Handle
		}},
		{"exercises", `{}`, "lesson.md", 2, func(a *fake.Adapter) jobs.Handler {
			return (&exercises.Service{DB: e.db, Root: e.root, Adapter: a, Timeout: time.Minute, Stall: time.Minute, MaxSource: big, Config: ex}).Handle
		}},
		{"mixed exercises", `{"mixed":true}`, "lesson.md", 1, func(a *fake.Adapter) jobs.Handler {
			return (&exercises.Service{DB: e.db, Root: e.root, Adapter: a, Timeout: time.Minute, Stall: time.Minute, MaxSource: big, Config: ex}).Handle
		}},
		{"question", `{"question":"why?"}`, "lesson.md", 2, func(a *fake.Adapter) jobs.Handler {
			return (&qa.Service{DB: e.db, Root: e.root, Adapter: a, Timeout: time.Minute, Stall: time.Minute, MaxSource: big}).Handle
		}},
		{"cards", `{}`, "lesson.md", 2, func(a *fake.Adapter) jobs.Handler {
			return (&flashcards.Service{DB: e.db, Root: e.root, Adapter: a, Timeout: time.Minute, Stall: time.Minute, MaxSource: big}).Handle
		}},
		{"recall", `{"text":"` + strings.Repeat("what I remember ", 20) + `"}`, "lesson.md", 2, func(a *fake.Adapter) jobs.Handler {
			return (&recall.Service{DB: e.db, Root: e.root, Adapter: a, Timeout: time.Minute, Stall: time.Minute, MaxSource: big}).Handle
		}},
		{"drills", `{}`, "lesson.md", 2, func(a *fake.Adapter) jobs.Handler {
			return (&drills.Service{DB: e.db, Root: e.root, Adapter: a, Timeout: time.Minute, Stall: time.Minute, MaxSource: big, RunTests: true}).Handle
		}},
		{"project", `{}`, "lesson.md", 1, func(a *fake.Adapter) jobs.Handler {
			return (&projects.Service{DB: e.db, Root: e.root, Adapter: a, Timeout: time.Minute, Stall: time.Minute, MaxSource: big}).Handle
		}},
	} {
		// The output is refused, so nothing is committed: only what was sent matters here.
		ad := &fake.Adapter{Scenario: fake.InvalidJSON}
		err := c.handle(ad)(context.Background(), jobs.Job{ID: int64(500 + i), TopicID: c.topic, Params: json.RawMessage(c.params)})
		if len(ad.Inputs()) == 0 {
			t.Errorf("%s: the AI was not called: %v", c.name, err)
			continue
		}
		for _, in := range ad.Inputs() {
			if !strings.Contains(in[c.file], b.Plain()) {
				t.Errorf("%s: %s lacks the picture's text:\n%s", c.name, c.file, in[c.file])
			}
			if all := fmt.Sprint(in); strings.Contains(all, "lh-") || strings.Contains(all, `"nodes"`) {
				t.Errorf("%s: the JSON of a picture was sent", c.name)
			}
		}
	}
}
