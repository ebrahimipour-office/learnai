package main

import (
	"io/fs"
	"path/filepath"
	"sync"
	"time"

	"learninghub/internal/domain"
)

// quota refuses new work once dir holds more than limit bytes. The size is cached for a minute.
// shortcut: soft limit, a burst inside the cache window can overshoot; not shown in settings yet.
func quota(dir string, limit int64) func() error {
	var mu sync.Mutex
	var at time.Time
	var size int64
	return func() error {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(at) > time.Minute {
			size = 0
			_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					if fi, e := d.Info(); e == nil {
						size += fi.Size()
					}
				}
				return nil
			})
			at = time.Now()
		}
		if size > limit {
			return domain.ErrQuota
		}
		return nil
	}
}
