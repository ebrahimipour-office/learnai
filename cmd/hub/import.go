package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"learninghub/internal/domain"
	"learninghub/internal/fsx"
	"learninghub/internal/httpserver"
	"learninghub/internal/services/archive"
	"learninghub/internal/store"
	"learninghub/skills"
)

const (
	maxImportBytes   = 200 << 20 // separate from normal 64 KB / 1 MB limits (FR-58)
	importDiskMargin = 100 << 20 // leave the same 100 MB floor /healthz checks
)

// importLimit is the ZIP upload limit for userID: separate from the normal body cap and never above quota (FR-58).
func (m *manager) importLimit(userID int64) int64 {
	if q := m.sm.Accounts.Quota(userID, m.cfg.Server.DiskQuotaMB) << 20; q > 0 && q < maxImportBytes {
		return q
	}
	return maxImportBytes
}

// importBackup unpacks an uploaded local backup ZIP into a sibling folder, validates and sanitizes it,
// installs the server's own skills, and atomically swaps it into users/<userID> while the user's jobs
// and database are closed (FR-57..FR-61, AC-18, AC-19).
// swapped reports whether the live tenant was already closed; on error with swapped=false, the live account is untouched.
func (m *manager) importBackup(ctx context.Context, userID int64, r io.Reader) (swapped bool, err error) {
	free, err := freeBytes(m.cfg.BaseDir)
	if err != nil {
		return false, err
	}
	if free <= importDiskMargin {
		return false, httpserver.ErrNoDisk
	}
	maxUnpacked := int64(min(free-importDiskMargin, uint64(math.MaxInt64)))
	if q := m.sm.Accounts.Quota(userID, m.cfg.Server.DiskQuotaMB) << 20; q > 0 && q < maxUnpacked {
		maxUnpacked = q
	}
	limit := m.importLimit(userID)

	m.mu.Lock()
	t := m.ts[userID]
	m.mu.Unlock()
	if t != nil {
		if err := ensureEmpty(ctx, t.db); err != nil {
			return false, err
		}
	}

	usersDir := filepath.Join(m.cfg.BaseDir, "users")
	if err := os.MkdirAll(usersDir, 0o700); err != nil {
		return false, err
	}
	tag := fmt.Sprintf("%d-%d", userID, time.Now().UnixNano())
	zipPath := filepath.Join(usersDir, ".import-"+tag+".zip")
	defer os.Remove(zipPath)
	zf, err := os.OpenFile(zipPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false, err
	}
	n, err := io.Copy(zf, io.LimitReader(r, limit+1))
	if cerr := zf.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	if n > limit {
		return false, archive.ErrTooLarge
	}

	stage := filepath.Join(usersDir, ".import-"+tag)
	defer os.RemoveAll(stage)
	if err := archive.RestoreWith(zipPath, stage, archive.RestoreOptions{
		MaxUnpacked: maxUnpacked,
		SkipSkills:  true,
		Untrusted:   true,
	}); err != nil {
		return false, err
	}

	// Migrate and install server skills in stage while live is still untouched (FR-59, FR-61).
	db, err := store.Open(filepath.Join(stage, archive.DBName))
	if err != nil {
		return false, fmt.Errorf("migrating imported database: %w", err)
	}
	if err := db.Close(); err != nil {
		return false, err
	}
	root, err := fsx.OpenRoot(stage)
	if err != nil {
		return false, err
	}
	_, err = skills.Install(root)
	root.Close()
	if err != nil {
		return false, fmt.Errorf("installing server skills: %w", err)
	}

	// Close the live tenant only after every check passed and no job or other request is using it.
	m.mu.Lock()
	if m.busy[userID] {
		m.mu.Unlock()
		return false, domain.ErrScopeBusy
	}
	t = m.ts[userID]
	if t == nil {
		m.busy[userID] = true
		m.mu.Unlock()
	} else {
		m.mu.Unlock()
		err = t.runner.WithIdle(ctx, func() error {
			if err := ensureEmpty(ctx, t.db); err != nil {
				return err
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.busy[userID] || t.inflight.Load() > 1 {
				return domain.ErrScopeBusy
			}
			m.busy[userID] = true
			delete(m.ts, userID)
			return nil
		})
		if err != nil {
			return false, err
		}
		t.close()
	}
	defer func() {
		m.mu.Lock()
		delete(m.busy, userID)
		m.backed.Broadcast()
		m.mu.Unlock()
	}()

	live := m.dir(userID)
	old := filepath.Join(usersDir, ".old-"+tag)
	if _, err := os.Stat(live); err == nil {
		if err := fsx.RetryBusy(func() error { return os.Rename(live, old) }); err != nil {
			return true, err
		}
		if err := fsx.RetryBusy(func() error { return os.Rename(stage, live) }); err != nil {
			if rerr := fsx.RetryBusy(func() error { return os.Rename(old, live) }); rerr != nil {
				slog.Error("Rolling back imported user folder failed", "user", userID, "error", rerr)
			}
			return true, err
		}
		if err := os.RemoveAll(old); err != nil {
			slog.Warn("Removing replaced user folder failed", "user", userID, "error", err)
		}
		return true, nil
	}
	if err := fsx.RetryBusy(func() error { return os.Rename(stage, live) }); err != nil {
		return true, err
	}
	return true, nil
}

func ensureEmpty(ctx context.Context, db *store.DB) error {
	var n int
	if err := db.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM topics`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return httpserver.ErrAccountNotEmpty
	}
	return nil
}

// recoverImports cleans up an import interrupted by a crash (AC-19): removes .import-* staging
// files/folders, restores .old-<id>-* back to <id> if the swap crashed between the two renames,
// and removes .old-* folders whose swap already completed.
func recoverImports(base string) {
	usersDir := filepath.Join(base, "users")
	ents, err := os.ReadDir(usersDir)
	if err != nil {
		return
	}
	for _, e := range ents {
		name := e.Name()
		if strings.HasPrefix(name, ".import-") {
			_ = os.RemoveAll(filepath.Join(usersDir, name))
			continue
		}
		if !strings.HasPrefix(name, ".old-") {
			continue
		}
		idText, _, ok := strings.Cut(strings.TrimPrefix(name, ".old-"), "-")
		if !ok {
			continue
		}
		id, err := strconv.ParseInt(idText, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		old := filepath.Join(usersDir, name)
		live := filepath.Join(usersDir, strconv.FormatInt(id, 10))
		if _, err := os.Lstat(live); os.IsNotExist(err) {
			if err := fsx.RetryBusy(func() error { return os.Rename(old, live) }); err != nil {
				slog.Error("Restoring user folder after interrupted import failed", "user", id, "error", err)
			} else {
				slog.Warn("Restored user folder after interrupted import", "user", id)
			}
			continue
		}
		_ = os.RemoveAll(old)
	}
}
