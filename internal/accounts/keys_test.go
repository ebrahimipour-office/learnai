package accounts

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

func mk(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func TestKeysEncryptedPerUserAndRotate(t *testing.T) {
	s, _ := open(t)
	if err := s.SaveKey(1, "sk-ant-aaaa"); !errors.Is(err, ErrNoMasterKey) {
		t.Fatalf("no master key: %v", err)
	}
	s.SetMasterKey(mk(1))
	newUser(t, s, "a@x.org", "password-one")
	newUser(t, s, "b@x.org", "password-two")
	if err := s.SaveKey(1, " sk-ant-SECRET1234 "); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveKey(2, "sk-ant-OTHER5678"); err != nil {
		t.Fatal(err)
	}
	if k, err := s.Key(1); err != nil || k != "sk-ant-SECRET1234" {
		t.Fatalf("Key(1) = %q, %v", k, err)
	}
	info, ok, _ := s.KeyInfo(1)
	if !ok || info.Last4 != "1234" || info.Invalid {
		t.Errorf("info %+v", info)
	}
	// A ciphertext moved to another user's row must not decrypt (AAD = user id).
	s.db.Exec(`UPDATE apikeys SET ct = (SELECT ct FROM apikeys WHERE user_id = 1) WHERE user_id = 2`)
	if _, err := s.Key(2); err == nil {
		t.Error("ciphertext of user 1 decrypted for user 2")
	}
	s.SaveKey(2, "sk-ant-OTHER5678")

	s.MarkKeyInvalid(1)
	if info, _, _ := s.KeyInfo(1); !info.Invalid {
		t.Error("not marked invalid")
	}
	if n, err := s.RotateMasterKey(mk(2)); err != nil || n != 2 {
		t.Fatalf("rotate: %d, %v", n, err)
	}
	if k, _ := s.Key(2); k != "sk-ant-OTHER5678" {
		t.Errorf("after rotation: %q", k)
	}
	old := &Store{db: s.db, master: mk(1)}
	if _, err := old.Key(1); err == nil {
		t.Error("old master key still decrypts")
	}
	// AC-3: the key is not in the file in plain text.
	s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	for _, f := range []string{s.path, s.path + "-wal"} {
		if b, _ := os.ReadFile(f); strings.Contains(string(b), "SECRET1234") {
			t.Errorf("plain key in %s", f)
		}
	}
	s.DeleteKey(1)
	if _, err := s.Key(1); !errors.Is(err, ErrNoKey) {
		t.Errorf("after delete: %v", err)
	}
}
