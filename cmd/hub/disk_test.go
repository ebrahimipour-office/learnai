package main

import "testing"

// CR-136: Windows reported 4 EB free, so a full disk went unnoticed.
func TestFreeBytes(t *testing.T) {
	free, err := freeBytes(t.TempDir())
	if err != nil || free == 0 || free >= 1<<60 {
		t.Fatalf("free = %d, %v", free, err)
	}
	if _, err := freeBytes(t.TempDir() + "/missing/folder"); err == nil {
		t.Fatal("no error for a folder that does not exist")
	}
}
