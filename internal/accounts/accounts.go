// Package accounts is the server edition's user store (T23.2, PRD FR-1..FR-7): users with argon2id
// passwords, hashed-ID sessions, one-time invite links and login throttling, all in accounts.db.
package accounts

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
	_ "modernc.org/sqlite"
)

var (
	ErrBadLogin  = errors.New("wrong email or password") // never says which of the two
	ErrThrottled = errors.New("too many failed sign-ins; try again later")
	ErrInvite    = errors.New("invite link is invalid, used or expired")
	ErrPassword  = errors.New("password must be at least 10 characters")
	ErrEmail     = errors.New("invalid email address")
	ErrExists    = errors.New("user already exists")
	ErrNoUser    = errors.New("no such user")
)

const (
	MinPassword = 10
	IdleExpiry  = 14 * 24 * time.Hour
	AbsExpiry   = 30 * 24 * time.Hour
	InviteTTL   = 7 * 24 * time.Hour
	failWindow  = 15 * time.Minute
	emailFails  = 5
	ipFails     = 20
)

type Store struct {
	db   *sql.DB
	path string
	Now  func() time.Time // a test clock

	master []byte // AES-256 key of the stored API keys; nil = key store off (keys.go)
}

type User struct {
	ID          int64
	Email       string
	Disabled    bool
	HasPassword bool
	Created     time.Time
}

// Session is what a valid cookie resolves to; CSRF is bound to the session (FR-7).
type Session struct {
	UserID int64
	CSRF   string
}

func Open(path string) (*Store, error) {
	// Emails, password hashes and CSRF tokens: owner only (CR-111). SQLite gives -wal and -shm the mode of the main file.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	for _, p := range []string{path, path + "-wal", path + "-shm"} { // files made before the fix
		if err := os.Chmod(p, 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS users(id INTEGER PRIMARY KEY, email TEXT NOT NULL UNIQUE, pw TEXT NOT NULL DEFAULT '', disabled INTEGER NOT NULL DEFAULT 0, created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS sessions(id_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, csrf TEXT NOT NULL, created INTEGER NOT NULL, last_seen INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS invites(token_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, expires INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS apikeys(user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, provider TEXT NOT NULL, last4 TEXT NOT NULL, ct BLOB NOT NULL, saved INTEGER NOT NULL, invalid INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS deleted(user_id INTEGER PRIMARY KEY, at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS quotas(user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, mb INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS failures(kind TEXT NOT NULL, key TEXT NOT NULL, at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS failures_key ON failures(kind, key, at);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, path: path, Now: time.Now}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func token() string {
	b := make([]byte, 32) // 256 bits
	if _, err := rand.Read(b); err != nil {
		panic(err) // the OS entropy source failing is not recoverable
	}
	return hex.EncodeToString(b)
}

func hashID(t string) string { h := sha256.Sum256([]byte(t)); return hex.EncodeToString(h[:]) }

// hashSlots bounds the memory of parallel sign-ins: each hash takes 64 MiB (CR-106).
var hashSlots = make(chan struct{}, 4)

func passwordKey(pw string, salt []byte) []byte {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	return argon2.IDKey([]byte(pw), salt, 1, 64*1024, 4, 32)
}

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		panic(err)
	}
	return encode(salt, passwordKey(pw, salt))
}

func encode(salt, key []byte) string {
	e := base64.RawStdEncoding
	return e.EncodeToString(salt) + "$" + e.EncodeToString(key)
}

func checkPassword(stored, pw string) bool {
	salt, key, ok := strings.Cut(stored, "$")
	if !ok {
		return false
	}
	s, err1 := base64.RawStdEncoding.DecodeString(salt)
	k, err2 := base64.RawStdEncoding.DecodeString(key)
	if err1 != nil || err2 != nil {
		return false
	}
	return subtle.ConstantTimeCompare(k, passwordKey(pw, s)) == 1
}

var dummyHash = hashPassword("dummy") // an unknown email costs the same time as a wrong password

func normEmail(e string) (string, error) {
	a, err := mail.ParseAddress(strings.TrimSpace(e))
	if err != nil || a.Name != "" {
		return "", ErrEmail
	}
	return strings.ToLower(a.Address), nil
}

func (s *Store) unix() int64 { return s.Now().Unix() }

// AddUser creates a user with no password and returns the invite token that sets it. The new id is
// above both every live id and floor, the highest users/<id> folder still on disk: a deleted user's
// id is not handed out again while their data may remain (CR-95), nor any id recorded in deleted (CR-104).
func (s *Store) AddUser(email string, floor int64) (string, error) {
	e, err := normEmail(email)
	if err != nil {
		return "", err
	}
	res, err := s.db.Exec(`INSERT INTO users(id, email, created) VALUES(MAX((SELECT COALESCE(MAX(id), 0) FROM users), (SELECT COALESCE(MAX(user_id), 0) FROM deleted), ?) + 1, ?, ?)`, floor, e, s.unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return "", ErrExists
		}
		return "", err
	}
	id, _ := res.LastInsertId()
	return s.invite(id)
}

// invite returns a new link and ends the user's earlier ones (CR-105).
func (s *Store) invite(userID int64) (string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM invites WHERE user_id = ?`, userID); err != nil {
		return "", err
	}
	t := token()
	if _, err := tx.Exec(`INSERT INTO invites(token_hash, user_id, expires) VALUES(?, ?, ?)`, hashID(t), userID, s.Now().Add(InviteTTL).Unix()); err != nil {
		return "", err
	}
	return t, tx.Commit()
}

func (s *Store) userID(email string) (int64, error) {
	e, err := normEmail(email)
	if err != nil {
		return 0, err
	}
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM users WHERE email = ?`, e).Scan(&id); errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNoUser
	} else if err != nil {
		return 0, err
	}
	return id, nil
}

// ResetPassword clears the password, ends every session and returns a fresh invite token.
func (s *Store) ResetPassword(email string) (string, error) {
	id, err := s.userID(email)
	if err != nil {
		return "", err
	}
	if _, err := s.db.Exec(`UPDATE users SET pw = '' WHERE id = ?`, id); err != nil {
		return "", err
	}
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
		return "", err
	}
	return s.invite(id)
}

// SetDisabled ends all of the user's sessions when disabling.
func (s *Store) SetDisabled(email string, disabled bool) error {
	id, err := s.userID(email)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE users SET disabled = ? WHERE id = ?`, disabled, id); err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, id)
	return err
}

// SetQuota sets the user's own storage limit in MB; 0 goes back to server.disk_quota_mb.
func (s *Store) SetQuota(email string, mb int64) error {
	id, err := s.userID(email)
	if err != nil {
		return err
	}
	if mb == 0 {
		_, err = s.db.Exec(`DELETE FROM quotas WHERE user_id = ?`, id)
	} else {
		_, err = s.db.Exec(`INSERT INTO quotas(user_id, mb) VALUES(?, ?) ON CONFLICT(user_id) DO UPDATE SET mb = excluded.mb`, id, mb)
	}
	return err
}

// Quota is the user's own storage limit in MB, else fallback.
func (s *Store) Quota(userID, fallback int64) int64 {
	var mb int64
	if err := s.db.QueryRow(`SELECT mb FROM quotas WHERE user_id = ?`, userID).Scan(&mb); err == nil {
		return mb
	} else if !errors.Is(err, sql.ErrNoRows) {
		slog.Error("reading storage quota", "user", userID, "error", err)
	}
	return fallback
}

// Delete removes the account row (sessions and invites cascade), records the deletion for good and returns the id;
// the server removes the user's files because of that record.
func (s *Store) Delete(email string) (int64, error) {
	id, err := s.userID(email)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM users WHERE id = ?`, id); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO deleted(user_id, at) VALUES(?, ?)`, id, s.unix()); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// Deleted is the set of ids that were deleted and are not in use.
func (s *Store) Deleted() (map[int64]bool, error) {
	rows, err := s.db.Query(`SELECT user_id FROM deleted WHERE user_id NOT IN (SELECT id FROM users)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (s *Store) List() ([]User, error) {
	rows, err := s.db.Query(`SELECT id, email, disabled, pw != '', created FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		var c int64
		if err := rows.Scan(&u.ID, &u.Email, &u.Disabled, &u.HasPassword, &c); err != nil {
			return nil, err
		}
		u.Created = time.Unix(c, 0)
		out = append(out, u)
	}
	return out, rows.Err()
}

// InviteValid reports whether t can still be redeemed (for showing the set-password form).
func (s *Store) InviteValid(t string) bool {
	var n int
	return s.db.QueryRow(`SELECT 1 FROM invites WHERE token_hash = ? AND expires > ?`, hashID(t), s.unix()).Scan(&n) == nil
}

// RedeemInvite sets the password once; every link of the user dies and the user's other sessions end.
func (s *Store) RedeemInvite(t, pw string) error {
	if len(pw) < MinPassword {
		return ErrPassword
	}
	h := hashID(t)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.QueryRow(`DELETE FROM invites WHERE token_hash = ? AND expires > ? RETURNING user_id`, h, s.unix()).Scan(&id); errors.Is(err, sql.ErrNoRows) {
		return ErrInvite
	} else if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM invites WHERE user_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE users SET pw = ? WHERE id = ?`, hashPassword(pw), id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

type limit struct {
	kind, key string
	max       int
}

// reserve counts an attempt as failed before its password is hashed, so parallel guesses cannot all pass the
// check (CR-106). It returns the failure rows, which a successful attempt deletes, or ErrThrottled.
func (s *Store) reserve(limits ...limit) (rows []int64, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Writing first takes the write lock, so another process cannot change the counts in between.
	if _, err := tx.Exec(`DELETE FROM failures WHERE at <= ?`, s.Now().Add(-failWindow).Unix()); err != nil {
		return nil, err
	}
	for _, l := range limits {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM failures WHERE kind = ? AND key = ?`, l.kind, l.key).Scan(&n); err != nil {
			return nil, err
		}
		if n >= l.max {
			return nil, ErrThrottled
		}
		res, err := tx.Exec(`INSERT INTO failures(kind, key, at) VALUES(?, ?, ?)`, l.kind, l.key, s.unix())
		if err != nil {
			return nil, err
		}
		id, _ := res.LastInsertId()
		rows = append(rows, id)
	}
	return rows, tx.Commit()
}

// Login checks the password and starts a session; the throttle counts per email and per IP (FR-5).
func (s *Store) Login(email, pw, ip string) (sessionToken string, sess Session, err error) {
	e, perr := normEmail(email)
	if perr != nil {
		e = strings.ToLower(strings.TrimSpace(email))
	}
	reserved, err := s.reserve(limit{"ip", ip, ipFails}, limit{"email", e, emailFails})
	if err != nil {
		return "", Session{}, err
	}
	var id int64
	var stored string
	var disabled bool
	qerr := s.db.QueryRow(`SELECT id, pw, disabled FROM users WHERE email = ?`, e).Scan(&id, &stored, &disabled)
	if qerr != nil || stored == "" {
		stored = dummyHash
	}
	ok := checkPassword(stored, pw)
	if qerr != nil || !ok || disabled {
		return "", Session{}, ErrBadLogin
	}
	_, _ = s.db.Exec(`DELETE FROM failures WHERE rowid = ? OR kind = 'email' AND key = ?`, reserved[0], e)
	return s.newSession(id)
}

func (s *Store) newSession(userID int64) (string, Session, error) {
	t, csrf, now := token(), token(), s.unix()
	_, err := s.db.Exec(`INSERT INTO sessions(id_hash, user_id, csrf, created, last_seen) VALUES(?, ?, ?, ?, ?)`, hashID(t), userID, csrf, now, now)
	return t, Session{UserID: userID, CSRF: csrf}, err
}

// Lookup resolves a cookie value; expired sessions and disabled users resolve to nothing.
func (s *Store) Lookup(t string) (Session, bool) {
	var sess Session
	var created, seen int64
	var disabled bool
	err := s.db.QueryRow(`SELECT s.user_id, s.csrf, s.created, s.last_seen, u.disabled FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id_hash = ?`, hashID(t)).
		Scan(&sess.UserID, &sess.CSRF, &created, &seen, &disabled)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Error("session lookup", "error", err) // T23.8: a DB error, not a missing session, also sends the user to /login
	}
	if err != nil || disabled {
		return Session{}, false
	}
	now := s.Now()
	if now.Sub(time.Unix(seen, 0)) > IdleExpiry || now.Sub(time.Unix(created, 0)) > AbsExpiry {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE id_hash = ?`, hashID(t))
		return Session{}, false
	}
	_, _ = s.db.Exec(`UPDATE sessions SET last_seen = ? WHERE id_hash = ?`, now.Unix(), hashID(t))
	return sess, true
}

func (s *Store) Logout(t string) {
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE id_hash = ?`, hashID(t))
}

// ChangePassword ends every session of the user (FR-3) and returns a fresh one for the caller (FR-2: rotation).
// Wrong current passwords count like failed logins, per user (CR-101).
func (s *Store) ChangePassword(userID int64, current, pw string) (string, Session, error) {
	if len(pw) < MinPassword {
		return "", Session{}, ErrPassword
	}
	uk := strconv.FormatInt(userID, 10)
	if _, err := s.reserve(limit{"pw", uk, emailFails}); err != nil {
		return "", Session{}, err
	}
	var stored string
	if err := s.db.QueryRow(`SELECT pw FROM users WHERE id = ?`, userID).Scan(&stored); err != nil {
		return "", Session{}, ErrNoUser
	}
	if !checkPassword(stored, current) {
		return "", Session{}, ErrBadLogin
	}
	_, _ = s.db.Exec(`DELETE FROM failures WHERE kind = 'pw' AND key = ?`, uk)
	if _, err := s.db.Exec(`UPDATE users SET pw = ? WHERE id = ?`, hashPassword(pw), userID); err != nil {
		return "", Session{}, err
	}
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return "", Session{}, err
	}
	return s.newSession(userID)
}

func (u User) String() string { return fmt.Sprintf("%d\t%s", u.ID, u.Email) }
