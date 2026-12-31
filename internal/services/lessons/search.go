package lessons

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io/fs"
	"strings"
	"unicode"

	"learninghub/internal/fsx"
	"learninghub/internal/roadmap"
	"learninghub/internal/store"
	"learninghub/internal/viz"

	"modernc.org/sqlite"
)

// search_fold(text) lets SQL compare stored titles (title_norm) with a SearchFold query.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("search_fold", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		s, _ := args[0].(string)
		return SearchFold(s), nil
	})
}

// SearchFold is roadmap.Normalize plus dropping combining marks (Arabic harakat, tanwin, U+0670)
// and all whitespace, so "مثلا" finds "مثلاً" and "میشود", "می شود" and "می‌شود" are one word.
// Not folded into Normalize: stable keys depend on it (T13.14, T14.1).
func SearchFold(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, roadmap.Normalize(s))
}

// IndexText makes md the searchable text of topicID's current lesson (T9.15), its pictures as their text.
func IndexText(ctx context.Context, tx *sql.Tx, topicID int64, md []byte) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM lesson_fts WHERE rowid = ?`, topicID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO lesson_fts (rowid, body) VALUES (?, ?)`, topicID, SearchFold(string(viz.Plain(md))))
	return err
}

// IndexBlocks makes the lesson_blocks rows of versionID the pictures of its file md. A block that cannot be
// drawn gets no row and is not an error: the page shows its text.
func IndexBlocks(ctx context.Context, tx *sql.Tx, versionID int64, md []byte) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM lesson_blocks WHERE lesson_version_id = ?`, versionID); err != nil {
		return err
	}
	for i, b := range viz.Find(md) {
		if b.Err != nil {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO lesson_blocks (lesson_version_id, key, kind, ord, title, alt_text, spec, spec_sha256)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, versionID, b.Key, b.Kind, i+1, b.Title, b.Text, string(b.Spec), b.SHA256); err != nil {
			return err
		}
	}
	return nil
}

// IndexMissing indexes the current lessons that have no search text yet: those committed before
// migration 0007. A lesson file that is gone is skipped; sync reports it.
func IndexMissing(ctx context.Context, db *store.DB, root *fsx.Root) (int, error) {
	rows, err := db.Writer().QueryContext(ctx, `SELECT v.topic_id, f.rel_path FROM lesson_versions v JOIN files f ON f.id = v.file_id
		WHERE v.is_current = 1 AND v.topic_id NOT IN (SELECT rowid FROM lesson_fts)`)
	if err != nil {
		return 0, err
	}
	type lesson struct {
		topic int64
		rel   string
	}
	var todo []lesson
	for rows.Next() {
		var l lesson
		if err := rows.Scan(&l.topic, &l.rel); err != nil {
			rows.Close()
			return 0, err
		}
		todo = append(todo, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, l := range todo {
		md, err := root.ReadFile(l.rel)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return n, err
		}
		if err := db.WithTx(ctx, func(tx *sql.Tx) error { return IndexText(ctx, tx, l.topic, md) }); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
