package accounts

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBackupDailyAndPrune(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dir := t.TempDir()
	d := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		if err := st.Backup(dir, 2, d.AddDate(0, 0, i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Backup(dir, 2, d.AddDate(0, 0, 3)); err != nil { // same day: no-op
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 2 || ents[0].Name() != "accounts-2026-12-03.db" || ents[1].Name() != "accounts-2026-12-04.db" {
		t.Fatalf("want the newest two backups, got %v", ents)
	}
}
