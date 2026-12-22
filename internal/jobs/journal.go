package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"strings"

	"learninghub/internal/fsx"
)

// JournalEntry is one file a commit writes (CR-03). RestoreFrom names the copy of the previous
// content when the commit overwrites a file that already has a files row (lesson regeneration);
// it must come before the entry for that copy in the journal.
type JournalEntry struct {
	RelPath     string `json:"rel_path"`
	SHA256      string `json:"sha256"`
	RestoreFrom string `json:"restore_from,omitempty"`
}

// replayJournals undoes the disk half of commits whose DB transaction never landed: written files
// with no files row are removed, an overwritten file is restored from its copy. A file whose
// content differs from the journal is never touched; it is noted on the job instead.
func (r *Runner) replayJournals(ctx context.Context) error {
	rows, err := r.db.Writer().QueryContext(ctx,
		`SELECT id, commit_journal FROM jobs WHERE commit_journal IS NOT NULL AND status != 'succeeded'
		ORDER BY id DESC`) // newest first: a later commit is undone before the one it overwrote
	if err != nil {
		return err
	}
	type pending struct {
		id      int64
		journal string
	}
	var todo []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.journal); err != nil {
			rows.Close()
			return err
		}
		todo = append(todo, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, p := range todo {
		// One bad journal must not keep the app from starting; it stays set and is retried next start.
		if err := r.replayJournal(ctx, p.id, p.journal); err != nil {
			slog.Error("Replaying commit journal failed", "job", p.id, "error", err)
		}
	}
	return nil
}

func (r *Runner) replayJournal(ctx context.Context, id int64, journal string) error {
	var entries []JournalEntry
	if err := json.Unmarshal([]byte(journal), &entries); err != nil {
		return err
	}
	hashes := map[string]string{}
	for _, e := range entries {
		hashes[e.RelPath] = e.SHA256
	}
	var kept []string
	for _, e := range entries {
		var ok bool
		var err error
		if e.RestoreFrom != "" {
			var recovered string
			if recovered, ok, err = r.restoreEntry(ctx, id, e, hashes[e.RestoreFrom]); recovered != "" {
				kept = append(kept, recovered)
			}
		} else {
			ok, err = r.replayEntry(ctx, e)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", e.RelPath, err)
		}
		if !ok {
			kept = append(kept, e.RelPath)
			slog.Warn("Journal file differs from the commit; kept", "job", id, "path", e.RelPath)
		}
	}
	note := ""
	if len(kept) > 0 {
		note = " — فایل تغییرکرده نگه داشته شد: " + strings.Join(kept, ", ")
	}
	_, err := r.db.Writer().ExecContext(ctx, `UPDATE jobs SET commit_journal = NULL,
		error_message = CASE WHEN ?1 = '' THEN error_message ELSE COALESCE(error_message, '') || ?1 END WHERE id = ?2`,
		note, id)
	return err
}

// replayEntry reconciles one new file; false means it was left in place because its content changed.
func (r *Runner) replayEntry(ctx context.Context, e JournalEntry) (bool, error) {
	disk, _, err := r.Files.HashFile(e.RelPath)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil // never written, or already undone
	}
	if err != nil {
		return false, err
	}
	switch _, recorded, err := r.fileRow(ctx, e.RelPath); {
	case err != nil:
		return false, err
	case recorded:
		return true, nil // committed
	case disk != e.SHA256:
		return false, nil
	}
	return true, r.Files.Remove(e.RelPath)
}

// restoreEntry puts back the content that a commit overwrote. want is the journaled hash of the copy:
// the learner may have edited the file, so its files row can hold an older hash (CR-114). When the file
// cannot be restored (false), the copy may be the only one of that edit: it is renamed to recovered,
// because the next commit writes its own copy under the old name.
func (r *Runner) restoreEntry(ctx context.Context, job int64, e JournalEntry, want string) (recovered string, ok bool, err error) {
	// The copy's row lands in the same transaction as everything else.
	if _, committed, err := r.fileRow(ctx, e.RestoreFrom); err != nil || committed {
		return "", err == nil, err
	}
	if want == "" {
		if want, _, err = r.fileRow(ctx, e.RelPath); err != nil {
			return "", false, err
		}
	}
	disk, _, err := r.Files.HashFile(e.RelPath)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return "", false, err
	}
	if !missing && disk == want {
		return "", true, nil // never overwritten, or already restored
	}
	prev, err := r.Files.ReadFile(e.RestoreFrom)
	if errors.Is(err, fs.ErrNotExist) {
		return "", missing, nil
	}
	if err != nil {
		return "", false, err
	}
	if (missing || disk == e.SHA256) && fsx.HashBytes(prev) == want {
		return "", true, r.Files.WriteAtomic(e.RelPath, prev, 0o644)
	}
	ext := path.Ext(e.RestoreFrom)
	stem := fmt.Sprintf("%s.recovered-%d", strings.TrimSuffix(e.RestoreFrom, ext), job)
	recovered = stem + ext
	for n := 2; r.Files.Exists(recovered); n++ {
		recovered = fmt.Sprintf("%s-%d%s", stem, n, ext)
	}
	if err := r.Files.Rename(e.RestoreFrom, recovered); err != nil {
		return "", false, err
	}
	return recovered, false, nil
}

// fileRow returns the recorded hash of rel and whether it has a files row.
func (r *Runner) fileRow(ctx context.Context, rel string) (sha string, ok bool, err error) {
	err = r.db.Writer().QueryRowContext(ctx, `SELECT sha256 FROM files WHERE rel_path = ?`, rel).Scan(&sha)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return sha, err == nil, err
}
