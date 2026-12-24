package fsx

import (
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// CR-133: a virus scanner or indexer holds a fresh file open for a moment. Replacing or moving that
// file must wait for it, not fail with "Access is denied".
func TestRenameWaitsForABusyFile(t *testing.T) {
	r, err := OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	hold := func(name string) {
		t.Helper()
		p, err := windows.UTF16PtrFromString(r.BaseDir() + `\` + name)
		if err != nil {
			t.Fatal(err)
		}
		// no FILE_SHARE_DELETE, as scanners do
		h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(150*time.Millisecond, func() { windows.CloseHandle(h) })
	}
	if err := r.WriteNew("f.md", []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	hold("f.md")
	if err := r.WriteAtomic("f.md", []byte("two"), 0o644); err != nil {
		t.Fatalf("replacing a busy file: %v", err)
	}
	hold("f.md")
	if err := r.Rename("f.md", "g.md"); err != nil {
		t.Fatalf("moving a busy file: %v", err)
	}
	if b, _ := r.ReadFile("g.md"); string(b) != "two" {
		t.Fatalf("content = %q", b)
	}
}
