package main

import (
	"io/fs"
	"path/filepath"
	"sync"
	"time"

	"learninghub/internal/domain"
)

// quota is one user's storage: what dir holds against limit, in bytes (limit is asked each time, so the
// operator's change needs no restart; 0 = no limit). The size is cached for a minute and each admitted
// extra is added to it, so a burst of editor saves is counted (CR-97).
// shortcut: soft limit, jobs pass extra 0 (their output size is unknown) and can overshoot.
type quota struct {
	dir   string
	limit func() int64

	mu   sync.Mutex
	at   time.Time
	size int64
}

// admit refuses new work once dir would hold more than the limit with extra more.
func (q *quota) admit(extra int64) error {
	limit := q.limit()
	if limit <= 0 {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.measure()
	if q.size+extra > limit {
		return domain.ErrQuota
	}
	q.size += extra
	return nil
}

// usage is what the settings page shows (FR-29).
func (q *quota) usage() (used, limit int64) {
	limit = q.limit()
	q.mu.Lock()
	defer q.mu.Unlock()
	q.measure()
	return q.size, limit
}

// measure refreshes size once a minute; q.mu is held.
func (q *quota) measure() {
	if time.Since(q.at) <= time.Minute {
		return
	}
	q.size = 0
	_ = filepath.WalkDir(q.dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, e := d.Info(); e == nil {
				q.size += fi.Size()
			}
		}
		return nil
	})
	q.at = time.Now()
}
