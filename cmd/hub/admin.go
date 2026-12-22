package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"learninghub/internal/httpserver"
	"learninghub/internal/jobs"
	"learninghub/internal/store"
)

// The manager is httpserver.AdminSource: numbers only, never a user's content (T24.4, D12).

// UserNumbers reads the user's folder without opening their tenant, which would start their jobs.
// shortcut: walks the whole folder on every view of /admin, cache it if the page gets slow (S17 measures 200 users).
func (m *manager) UserNumbers(ctx context.Context, id int64) (n httpserver.UserNumbers, err error) {
	q := &quota{dir: m.dir(id), limit: func() int64 { return m.sm.Accounts.Quota(id, m.cfg.Server.DiskQuotaMB) << 20 }}
	n.Used, n.Limit = q.usage()
	cfg := m.cfg
	cfg.BaseDir = m.dir(id)
	if _, err := os.Stat(dbFile(cfg)); errors.Is(err, fs.ErrNotExist) {
		return n, nil // never signed in
	}
	db, err := store.OpenReadOnly(dbFile(cfg))
	if err != nil {
		return n, err
	}
	defer db.Close()
	n.Load, err = jobs.LoadOf(ctx, db.Reader(), time.Now())
	return n, err
}

func (m *manager) ServerStatus() (s httpserver.ServerStatus) {
	if free, err := freeBytes(m.cfg.BaseDir); err == nil {
		s.FreeDisk = int64(free) &^ (1<<20 - 1) // whole MB for display
	}
	m.mu.Lock()
	s.OpenUsers = len(m.ts)
	m.mu.Unlock()
	files, _ := filepath.Glob(filepath.Join(m.cfg.BaseDir, ".app", "backup", "accounts-*.db"))
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && fi.ModTime().After(s.LastBackup) {
			s.LastBackup = fi.ModTime()
		}
	}
	return s
}

func (m *manager) IDFloor() int64 { return highestUserDir(m.cfg.BaseDir) }
