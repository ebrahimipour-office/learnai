package topics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strconv"

	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/services/lessons"
	"learninghub/internal/store"
)

// NoteMax bounds one saved note (T21.5).
const NoteMax = 64 << 10

// ErrNoteChanged means the note on disk is not the one the form was loaded with.
var ErrNoteChanged = errors.New("note changed since the page was loaded")

var noteRe = regexp.MustCompile(`^notes-(\d{4,})\.md$`)

// Note is the learner's own text for a topic: the newest topics/<dir>/notes/notes-NNNN.md (T21.5).
// Rel "" = no note yet; SHA is then the hash of no bytes, as for profile.md.
type Note struct {
	Rel, Text, SHA string
	N              int
}

// LatestNote reads the newest note of the topic folder dir; files are never rewritten, so the
// highest number is current.
func LatestNote(root *fsx.Root, dir string) (Note, error) {
	nd := path.Join("topics", dir, "notes")
	ents, err := fs.ReadDir(root.FS(), nd)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Note{}, err
	}
	var n Note
	for _, e := range ents {
		if m := noteRe.FindStringSubmatch(e.Name()); m != nil && e.Type().IsRegular() {
			if k, _ := strconv.Atoi(m[1]); k > n.N {
				n.N, n.Rel = k, path.Join(nd, e.Name())
			}
		}
	}
	var b []byte
	if n.Rel != "" {
		if b, err = root.ReadFile(n.Rel); err != nil {
			return Note{}, err
		}
	}
	n.Text, n.SHA = string(b), fsx.HashBytes(b)
	return n, nil
}

func (s *Service) dirName(ctx context.Context, topicID int64) (string, error) {
	var dir string
	err := s.db.Reader().QueryRowContext(ctx, `SELECT dir_name FROM topics WHERE id = ?`, topicID).Scan(&dir)
	if errors.Is(err, sql.ErrNoRows) {
		return "", domain.ErrNotFound
	}
	return dir, err
}

// Note returns the topic's current note.
func (s *Service) Note(ctx context.Context, topicID int64) (Note, error) {
	dir, err := s.dirName(ctx, topicID)
	if err != nil {
		return Note{}, err
	}
	return LatestNote(s.root, dir)
}

// SaveNote writes text as the next notes-NNNN.md with WriteNew, when sha is still the current
// note's hash (else ErrNoteChanged), and makes it the topic's searchable note text.
// The same text as now writes nothing.
func (s *Service) SaveNote(ctx context.Context, topicID int64, text, sha string) error {
	dir, err := s.dirName(ctx, topicID)
	if err != nil {
		return err
	}
	s.notesMu.Lock()
	defer s.notesMu.Unlock()
	cur, err := LatestNote(s.root, dir)
	if err != nil {
		return err
	}
	if sha != cur.SHA {
		return ErrNoteChanged
	}
	if text == cur.Text {
		return nil
	}
	for n := cur.N + 1; ; n++ { // a file a user dropped in with a higher number is never overwritten
		err = s.root.WriteNew(path.Join("topics", dir, "notes", fmt.Sprintf("notes-%04d.md", n)), []byte(text), 0o644)
		if !errors.Is(err, fsx.ErrFileExists) {
			break
		}
	}
	if err != nil {
		return err
	}
	return s.db.WithTx(ctx, func(tx *sql.Tx) error { return indexNote(ctx, tx, topicID, text) })
}

func indexNote(ctx context.Context, tx *sql.Tx, topicID int64, text string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM note_fts WHERE rowid = ?`, topicID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO note_fts (rowid, body) VALUES (?, ?)`, topicID, lessons.SearchFold(text))
	return err
}

// IndexNotes indexes the notes of topics that have none in note_fts: after a rebuild, or notes
// written before the index existed. It first drops the notes of topics that are gone (CR-116). Run at startup.
func IndexNotes(ctx context.Context, db *store.DB, root *fsx.Root) (int, error) {
	if _, err := db.Writer().ExecContext(ctx, `DELETE FROM note_fts WHERE rowid NOT IN (SELECT id FROM topics)`); err != nil {
		return 0, err
	}
	rows, err := db.Writer().QueryContext(ctx, `SELECT id, dir_name FROM topics WHERE id NOT IN (SELECT rowid FROM note_fts)`)
	if err != nil {
		return 0, err
	}
	type topic struct {
		id  int64
		dir string
	}
	var todo []topic
	for rows.Next() {
		var t topic
		if err := rows.Scan(&t.id, &t.dir); err != nil {
			rows.Close()
			return 0, err
		}
		todo = append(todo, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, t := range todo {
		note, err := LatestNote(root, t.dir)
		if err != nil {
			return n, err
		}
		if note.Rel == "" {
			continue
		}
		if err := db.WithTx(ctx, func(tx *sql.Tx) error { return indexNote(ctx, tx, t.id, note.Text) }); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
