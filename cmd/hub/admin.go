package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"learninghub/internal/fsx"
	"learninghub/internal/httpserver"
	"learninghub/internal/jobs"
	"learninghub/internal/store"
)

// The manager is httpserver.AdminSource. Nothing here opens a tenant, which would start the user's jobs.

// UserNumbers reads the user's folder. The storage number can be a minute old, as on the user's settings page.
// shortcut: the first view of /admin in a minute walks every folder, one by one (S17 measures 200 users).
func (m *manager) UserNumbers(ctx context.Context, id int64) (n httpserver.UserNumbers, err error) {
	m.mu.Lock()
	q := m.sizes[id]
	if q == nil {
		q = &quota{dir: m.dir(id), limit: func() int64 { return m.sm.Accounts.Quota(id, m.cfg.Server.DiskQuotaMB) << 20 }}
		m.sizes[id] = q
	}
	m.mu.Unlock()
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

// OpenView opens the user's data for one admin request, read-only (T25.2, FR-78). Like get it waits until
// a backup or an import is done with the folder, and it holds m.mu so that none starts halfway.
func (m *manager) OpenView(_ context.Context, id int64) (*httpserver.LearnerView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for m.busy[id] {
		m.backed.Wait()
	}
	cfg := m.cfg
	cfg.BaseDir = m.dir(id)
	if _, err := os.Stat(dbFile(cfg)); errors.Is(err, fs.ErrNotExist) {
		return nil, httpserver.ErrNoData
	}
	db, err := store.OpenReadOnly(dbFile(cfg))
	if err != nil {
		return nil, err
	}
	v, err := db.UserVersion()
	if err == nil && v != store.SchemaVersion() {
		err = fmt.Errorf("database schema is v%d, this hub reads v%d", v, store.SchemaVersion())
	}
	var root *fsx.Root
	if err == nil {
		root, err = fsx.OpenRoot(cfg.BaseDir)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return &httpserver.LearnerView{DB: db, Root: root}, nil
}

// migrateClosed brings the database of a user whose tenant stays closed to this build's schema, so that
// OpenView can read it. It starts no job.
func (m *manager) migrateClosed(id int64) error {
	cfg := m.cfg
	cfg.BaseDir = m.dir(id)
	if _, err := os.Stat(dbFile(cfg)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	db, err := store.Open(dbFile(cfg))
	if err != nil {
		return err
	}
	return db.Close()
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
