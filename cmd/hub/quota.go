package main

import (
	"io/fs"
	"path/filepath"
	"sync"
	"time"

	"learninghub/internal/domain"
)

// quota refuses new work once dir would hold more than limit bytes with extra more. The size is cached for
// a minute and each admitted extra is added to it, so a burst of editor saves is counted (CR-97).
// shortcut: soft limit, jobs pass extra 0 (their output size is unknown) and can overshoot; not shown in settings yet.
func quota(dir string, limit int64) func(extra int64) error {
	var mu sync.Mutex
	var at time.Time
	var size int64
	return func(extra int64) error {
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
		if size+extra > limit {
			return domain.ErrQuota
		}
		size += extra
		return nil
	}
}
