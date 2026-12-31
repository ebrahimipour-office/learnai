package lessons

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"

	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/store"
	"learninghub/internal/viz"
)

// ErrQuestionChanged: the lesson no longer has the question the form was made from.
var ErrQuestionChanged = errors.New("the question of the lesson has changed")

// QuestionID is one text of one question of a lesson version. An answer stays with the text it was given to.
type QuestionID struct{ Key, SHA256 string }

// Answers returns the last choice for every answered question of a lesson version.
func Answers(ctx context.Context, db *sql.DB, topicID, version int64) (map[QuestionID]int, error) {
	// With MAX, SQLite takes the other columns from the same row.
	rows, err := db.QueryContext(ctx, `SELECT a.block_key, a.spec_sha256, a.choice, MAX(a.id) FROM block_answers a
		JOIN lesson_versions v ON v.id = a.lesson_version_id WHERE v.topic_id = ? AND v.version = ? GROUP BY a.block_key, a.spec_sha256`, topicID, version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[QuestionID]int{}
	for rows.Next() {
		var q QuestionID
		var choice int
		var id int64
		if err := rows.Scan(&q.Key, &q.SHA256, &choice, &id); err != nil {
			return nil, err
		}
		out[q] = choice
	}
	return out, rows.Err()
}

// Answer records a choice for question q of a lesson version and returns the question. It changes no score.
// domain.ErrNotFound: no such version. domain.ErrInvalidInput: no such option.
func Answer(ctx context.Context, db *store.DB, root *fsx.Root, topicID, version int64, q QuestionID, choice int) (b viz.Block, err error) {
	err = db.WithTx(ctx, func(tx *sql.Tx) error {
		var versionID int64
		var rel string
		err := tx.QueryRowContext(ctx, `SELECT v.id, f.rel_path FROM lesson_versions v JOIN files f ON f.id = v.file_id
			WHERE v.topic_id = ? AND v.version = ?`, topicID, version).Scan(&versionID, &rel)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: lesson version %d of topic %d", domain.ErrNotFound, version, topicID)
		}
		if err != nil {
			return err
		}
		find := func() (spec string, err error) {
			err = tx.QueryRowContext(ctx, `SELECT spec FROM lesson_blocks WHERE lesson_version_id = ? AND key = ? AND kind = ? AND spec_sha256 = ?`,
				versionID, q.Key, viz.KindCheck, q.SHA256).Scan(&spec)
			return spec, err
		}
		spec, err := find()
		if errors.Is(err, sql.ErrNoRows) { // the page shows the file, which may have edits no sync has seen
			md, rerr := root.ReadFile(rel)
			if errors.Is(rerr, fs.ErrNotExist) {
				return ErrQuestionChanged
			}
			if rerr != nil {
				return rerr
			}
			if err := IndexBlocks(ctx, tx, versionID, md); err != nil {
				return err
			}
			if spec, err = find(); errors.Is(err, sql.ErrNoRows) {
				return ErrQuestionChanged
			}
		}
		if err != nil {
			return err
		}
		if b, err = viz.New(viz.KindCheck, []byte(spec)); err != nil {
			return err
		}
		if choice < 0 || choice >= len(b.Check.Options) {
			return fmt.Errorf("%w: option %d", domain.ErrInvalidInput, choice)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO block_answers (lesson_version_id, block_key, spec_sha256, choice, correct) VALUES (?, ?, ?, ?, ?)`,
			versionID, q.Key, q.SHA256, choice, b.Check.Options[choice].Correct)
		return err
	})
	return b, err
}
