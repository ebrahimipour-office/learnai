package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"learninghub/internal/domain"
)

func TestQuota(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a"), make([]byte, 100), 0o644)
	if err := quota(dir, 1000)(0); err != nil {
		t.Fatal(err)
	}
	if err := quota(dir, 50)(0); !errors.Is(err, domain.ErrQuota) || !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("want ErrQuota, got %v", err)
	}
}

// CR-97: admitted extra bytes count at once, inside the one-minute cache.
func TestQuotaCountsAdmittedBytes(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a"), make([]byte, 100), 0o644)
	admit := quota(dir, 1000)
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
