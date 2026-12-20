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
	if err := quota(dir, 1000)(); err != nil {
		t.Fatal(err)
	}
	if err := quota(dir, 50)(); !errors.Is(err, domain.ErrQuota) || !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("want ErrQuota, got %v", err)
	}
}
