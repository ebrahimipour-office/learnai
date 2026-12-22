package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"learninghub/internal/domain"
)

func newQuota(dir string, limit int64) *quota {
	return &quota{dir: dir, limit: func() int64 { return limit }}
}

func TestQuota(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a"), make([]byte, 100), 0o644)
	if err := newQuota(dir, 1000).admit(0); err != nil {
		t.Fatal(err)
	}
	if err := newQuota(dir, 50).admit(0); !errors.Is(err, domain.ErrQuota) || !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("want ErrQuota, got %v", err)
	}
	if err := newQuota(dir, 0).admit(1 << 40); err != nil {
		t.Fatalf("0 = no limit: %v", err)
	}
	if used, limit := newQuota(dir, 1000).usage(); used != 100 || limit != 1000 {
		t.Fatalf("usage = %d of %d", used, limit)
	}
}

// CR-97: admitted extra bytes count at once, inside the one-minute cache.
func TestQuotaCountsAdmittedBytes(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a"), make([]byte, 100), 0o644)
	admit := newQuota(dir, 1000).admit
	if err := admit(600); err != nil {
		t.Fatal(err)
	}
	if err := admit(600); !errors.Is(err, domain.ErrQuota) {
		t.Fatalf("second save past the limit: %v", err)
	}
	if err := admit(200); err != nil {
		t.Fatalf("a refused save must not count: %v", err)
	}
}
