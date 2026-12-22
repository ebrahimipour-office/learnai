package topics_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"learninghub/internal/fsx"
	"learninghub/internal/services/roadmaps"
	"learninghub/internal/services/topics"
	"learninghub/internal/store"
)

// T21.5: each save is a new notes-NNNN.md; a stale sha writes nothing; search finds the note.
func TestNotes(t *testing.T) {
	base := t.TempDir()
	db, err := store.Open(filepath.Join(base, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	root, err := fsx.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	ctx := context.Background()
	rs := roadmaps.NewService(db, root)
	draft, err := rs.CreateDraft(ctx, "go.md", []byte(md))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := rs.Confirm(ctx, draft); err != nil {
		t.Fatal(err)
	}
	s := topics.NewService(db, root)
	var id int64
	var dir string
	if err := db.Reader().QueryRow(`SELECT id, dir_name FROM topics WHERE title = 'گوروتین'`).Scan(&id, &dir); err != nil {
		t.Fatal(err)
	}
	n, err := s.Note(ctx, id)
	if err != nil || n.Rel != "" || n.SHA != fsx.HashBytes(nil) {
		t.Fatalf("empty note: %+v %v", n, err)
	}
	if err := s.SaveNote(ctx, id, "کانال‌ها بافر دارند", n.SHA); err != nil {
		t.Fatal(err)
	}
	first, _ := s.Note(ctx, id)
	if err := s.SaveNote(ctx, id, "کانال‌ها بافر دارند\nو select", first.SHA); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveNote(ctx, id, "stale", first.SHA); !errors.Is(err, topics.ErrNoteChanged) {
		t.Fatalf("stale sha: %v", err)
	}
	cur, _ := s.Note(ctx, id)
	if err := s.SaveNote(ctx, id, cur.Text, cur.SHA); err != nil { // same text: no new file
		t.Fatal(err)
	}
	notes := filepath.Join(base, "topics", dir, "notes")
	ents, _ := os.ReadDir(notes)
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, "|"); got != "notes-0001.md|notes-0002.md" {
		t.Fatalf("note files: %s", got)
	}
	if cur.N != 2 || cur.Text != "کانال‌ها بافر دارند\nو select" {
		t.Fatalf("current note: %+v", cur)
	}

	found := func() bool {
		t.Helper()
		tree, _, _ := list(t, s, topics.Filter{Query: "بافر"})
		return strings.Join(titles(tree), "|") == "گوروتین"
	}
	if !found() {
		t.Fatal("search does not find the note")
	}
	if _, err := db.Writer().Exec(`DELETE FROM note_fts`); err != nil { // as after a rebuild
		t.Fatal(err)
	}
	if found() {
		t.Fatal("search found the note without an index")
	}
	if k, err := topics.IndexNotes(ctx, db, root); err != nil || k != 1 || !found() {
		t.Fatalf("IndexNotes: %d %v", k, err)
	}
}

// CR-116: IndexNotes drops rows whose topic was deleted by an earlier merge.
func TestIndexNotesDropsOrphans(t *testing.T) {
	_, db := setup(t, md)
	if _, err := db.Writer().Exec(`INSERT INTO note_fts (rowid, body) VALUES (999, 'old')`); err != nil {
		t.Fatal(err)
	}
	root, err := fsx.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := topics.IndexNotes(context.Background(), db, root); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.Writer().QueryRow(`SELECT COUNT(*) FROM note_fts`).Scan(&n); err != nil || n != 0 {
		t.Errorf("orphan rows: %d %v", n, err)
	}
}
