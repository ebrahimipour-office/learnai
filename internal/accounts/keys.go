package accounts

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Per-user AI API keys (T23.4, FR-8..12): AES-256-GCM under a master key that lives outside the data
// folder (environment variable or a file). The user id is the GCM additional data, so a ciphertext
// copied to another user's row does not decrypt.

const Provider = "anthropic" // the only provider of step 1 (PRD question 1)

var (
	ErrNoMasterKey = errors.New("accounts: no master key (set LEARNINGHUB_MASTER_KEY or server.master_key_file)")
	ErrNoKey       = errors.New("accounts: no API key saved")
)

// APIKey is all a page may show about a saved key (FR-9).
type APIKey struct {
	Provider, Last4 string
	Saved           time.Time
	Invalid         bool // the provider rejected it (401/403); replace it
}

// ParseMasterKey reads 32 bytes written as base64.
func ParseMasterKey(s string) ([]byte, error) {
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(k) != 32 {
		return nil, errors.New("master key must be 32 bytes in base64 (try: openssl rand -base64 32)")
	}
	return k, nil
}

// LoadMasterKey takes the key from env, else from file; "" for both returns ErrNoMasterKey.
func LoadMasterKey(env, file string) ([]byte, error) {
	if env != "" {
		return ParseMasterKey(env)
	}
	if file == "" {
		return nil, ErrNoMasterKey
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	return ParseMasterKey(string(b))
}

// SetMasterKey enables the key store; without it every key operation fails with ErrNoMasterKey.
func (s *Store) SetMasterKey(k []byte) error {
	if len(k) != 32 {
		return errors.New("accounts: master key must be 32 bytes")
	}
	s.master = k
	return nil
}

func gcm(master []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(master)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func aad(userID int64) []byte { return binary.BigEndian.AppendUint64(nil, uint64(userID)) }

func seal(master []byte, userID int64, plain string) ([]byte, error) {
	g, err := gcm(master)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return g.Seal(nonce, nonce, []byte(plain), aad(userID)), nil
}

func unseal(master []byte, userID int64, ct []byte) (string, error) {
	g, err := gcm(master)
	if err != nil {
		return "", err
	}
	if len(ct) < g.NonceSize() {
		return "", errors.New("accounts: stored key is truncated")
	}
	p, err := g.Open(nil, ct[:g.NonceSize()], ct[g.NonceSize():], aad(userID))
	return string(p), err
}

// SaveKey stores key for the user, replacing any earlier one and clearing the invalid flag.
func (s *Store) SaveKey(userID int64, key string) error {
	if s.master == nil {
		return ErrNoMasterKey
	}
	key = strings.TrimSpace(key)
	ct, err := seal(s.master, userID, key)
	if err != nil {
		return err
	}
	last4 := key
	if len(last4) > 4 {
		last4 = last4[len(last4)-4:]
	}
	_, err = s.db.Exec(`INSERT INTO apikeys(user_id, provider, last4, ct, saved, invalid) VALUES(?,?,?,?,?,0)
		ON CONFLICT(user_id) DO UPDATE SET provider=excluded.provider, last4=excluded.last4, ct=excluded.ct, saved=excluded.saved, invalid=0`,
		userID, Provider, last4, ct, s.unix())
	return err
}

// KeyInfo describes the saved key; ok is false when there is none.
func (s *Store) KeyInfo(userID int64) (k APIKey, ok bool, err error) {
	var saved int64
	var inv int
	err = s.db.QueryRow(`SELECT provider, last4, saved, invalid FROM apikeys WHERE user_id = ?`, userID).Scan(&k.Provider, &k.Last4, &saved, &inv)
	if errors.Is(err, sql.ErrNoRows) {
		return k, false, nil
	}
	k.Saved, k.Invalid = time.Unix(saved, 0), inv != 0
	return k, err == nil, err
}

// Key decrypts the user's key; ErrNoKey when none is saved.
func (s *Store) Key(userID int64) (string, error) {
	if s.master == nil {
		return "", ErrNoMasterKey
	}
	var ct []byte
	err := s.db.QueryRow(`SELECT ct FROM apikeys WHERE user_id = ?`, userID).Scan(&ct)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoKey
	}
	if err != nil {
		return "", err
	}
	return unseal(s.master, userID, ct)
}

// MarkKeyInvalid records that the provider rejected the key (FR-12); first is false when that was already known.
func (s *Store) MarkKeyInvalid(userID int64) (first bool, err error) {
	res, err := s.db.Exec(`UPDATE apikeys SET invalid = 1 WHERE user_id = ? AND invalid = 0`, userID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) DeleteKey(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM apikeys WHERE user_id = ?`, userID)
	return err
}

// RotateMasterKey re-encrypts every stored key from the current master key to next, all or nothing.
func (s *Store) RotateMasterKey(next []byte) (int, error) {
	if s.master == nil {
		return 0, ErrNoMasterKey
	}
	if len(next) != 32 {
		return 0, errors.New("accounts: new master key must be 32 bytes")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	type row struct {
		id int64
		ct []byte
	}
	rs, err := tx.Query(`SELECT user_id, ct FROM apikeys`)
	if err != nil {
		return 0, err
	}
	var all []row
	for rs.Next() {
		var r row
		if err := rs.Scan(&r.id, &r.ct); err != nil {
			rs.Close()
			return 0, err
		}
		all = append(all, r)
	}
	rs.Close()
	for _, r := range all {
		p, err := unseal(s.master, r.id, r.ct)
		if err != nil {
			return 0, fmt.Errorf("user %d: key does not decrypt with the current master key: %w", r.id, err)
		}
		ct, err := seal(next, r.id, p)
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`UPDATE apikeys SET ct = ? WHERE user_id = ?`, ct, r.id); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.master = next
	return len(all), nil
}
