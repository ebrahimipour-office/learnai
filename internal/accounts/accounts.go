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
	ResetTTL    = time.Hour
	failWindow  = 15 * time.Minute
	resetWindow = time.Hour
	emailFails  = 5
	ipFails     = 20
	emailResets = 3
	ipResets    = 20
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
	Admin       bool
	Created     time.Time
	Seen        time.Time // last signed-in request; zero = never
	Key         string    // state of the saved API key: none, valid or invalid
}

// Status is active, invited (no password yet) or disabled.
func (u User) Status() string {
	switch {
	case u.Disabled:
		return "disabled"
	case !u.HasPassword:
		return "invited"
	}
	return "active"
}

// Session is what a valid cookie resolves to; CSRF is bound to the session (FR-7).
type Session struct {
	UserID int64
	CSRF   string
	Admin  bool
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
	s := &Store{db: db, path: path, Now: time.Now}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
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

func (s *Store) inTx(fn func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// AddUser creates a user with no password and returns the invite token that sets it. The new id is
// above both every live id and floor, the highest users/<id> folder still on disk: a deleted user's
// id is not handed out again while their data may remain (CR-95), nor any id recorded in deleted (CR-104).
func (s *Store) AddUser(email string, floor int64) (t string, err error) {
	err = s.inTx(func(tx *sql.Tx) error {
		_, t, err = s.addUser(tx, email, floor)
		return err
	})
	return t, err
}

func (s *Store) addUser(tx *sql.Tx, email string, floor int64) (id int64, t string, err error) {
	e, err := normEmail(email)
	if err != nil {
		return 0, "", err
	}
	res, err := tx.Exec(`INSERT INTO users(id, email, created) VALUES(MAX((SELECT COALESCE(MAX(id), 0) FROM users), (SELECT COALESCE(MAX(user_id), 0) FROM deleted), ?) + 1, ?, ?)`, floor, e, s.unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return 0, "", ErrExists
		}
		return 0, "", err
	}
	id, _ = res.LastInsertId()
	t, err = s.invite(tx, id)
	return id, t, err
}

// invite returns a new link and ends the user's earlier ones (CR-105).
func (s *Store) invite(tx *sql.Tx, userID int64) (string, error) {
	if _, err := tx.Exec(`DELETE FROM invites WHERE user_id = ?`, userID); err != nil {
		return "", err
	}
	return s.link(tx, userID, InviteTTL)
}

// link stores a new one-time link that sets the user's password.
func (s *Store) link(tx *sql.Tx, userID int64, ttl time.Duration) (string, error) {
	t := token()
	_, err := tx.Exec(`INSERT INTO invites(token_hash, user_id, expires) VALUES(?, ?, ?)`, hashID(t), userID, s.Now().Add(ttl).Unix())
	return t, err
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
func (s *Store) ResetPassword(email string) (t string, err error) {
	id, err := s.userID(email)
	if err != nil {
		return "", err
	}
	err = s.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE users SET pw = '' WHERE id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
			return err
		}
		t, err = s.invite(tx, id)
		return err
	})
	return t, err
}

// SetDisabled ends all of the user's sessions when disabling.
func (s *Store) SetDisabled(email string, disabled bool) error {
	id, err := s.userID(email)
	if err != nil {
		return err
	}
	return s.inTx(func(tx *sql.Tx) error { return setDisabled(tx, id, disabled) })
}

func setDisabled(tx *sql.Tx, id int64, disabled bool) error {
	if _, err := tx.Exec(`UPDATE users SET disabled = ? WHERE id = ?`, disabled, id); err != nil {
		return err
	}
	if !disabled {
		return nil
	}
	_, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, id)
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
	return id, s.deleteID(id)
}

func (s *Store) deleteID(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM users WHERE id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO deleted(user_id, at) VALUES(?, ?)`, id, s.unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// CloseAccount deletes the user's own account after checking the password (FR-40) and returns its email address.
func (s *Store) CloseAccount(userID int64, pw string) (email string, err error) {
	if err := s.confirm(userID, pw); err != nil {
		return "", err
	}
	if email, err = s.Email(userID); err != nil {
		return "", err
	}
	return email, s.deleteID(userID)
}

// Email is where notices to the user go; a disabled user gets none (ErrNoUser).
func (s *Store) Email(userID int64) (email string, err error) {
	err = s.db.QueryRow(`SELECT email FROM users WHERE id = ? AND disabled = 0`, userID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNoUser
	}
	return email, err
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
	rows, err := s.db.Query(`SELECT id, email, disabled, pw != '', admin, created, seen,
		CASE k.invalid WHEN 0 THEN 'valid' WHEN 1 THEN 'invalid' ELSE 'none' END
		FROM users LEFT JOIN apikeys k ON k.user_id = users.id ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		var c, seen int64
		if err := rows.Scan(&u.ID, &u.Email, &u.Disabled, &u.HasPassword, &u.Admin, &c, &seen, &u.Key); err != nil {
			return nil, err
		}
		u.Created = time.Unix(c, 0)
		if seen > 0 {
			u.Seen = time.Unix(seen, 0)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// AllowReset counts a "forgot password" request, for a known or unknown address alike (FR-37), or returns ErrThrottled.
func (s *Store) AllowReset(email, ip string) error {
	_, err := s.reserve(limit{"reset-ip", ip, ipResets}, limit{"reset", loginKey(email), emailResets})
	return err
}

// StartReset returns a link token valid for ResetTTL, redeemed like an invite. Unlike ResetPassword it leaves the
// password, sessions and earlier links alone: anyone can ask for it (FR-36). ErrNoUser for unknown and disabled users.
func (s *Store) StartReset(email string) (userID int64, t string, err error) {
	err = s.db.QueryRow(`SELECT id FROM users WHERE email = ? AND disabled = 0`, loginKey(email)).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", ErrNoUser
	} else if err != nil {
		return 0, "", err
	}
	if _, err := s.db.Exec(`DELETE FROM invites WHERE expires <= ?`, s.unix()); err != nil {
		return 0, "", err
	}
	err = s.inTx(func(tx *sql.Tx) error {
		t, err = s.link(tx, userID, ResetTTL)
		return err
	})
	return userID, t, err
}

// InviteUser is the user whose password t can still set; ok is false for a used, expired or unknown link.
func (s *Store) InviteUser(t string) (id int64, ok bool) {
	err := s.db.QueryRow(`SELECT user_id FROM invites WHERE token_hash = ? AND expires > ?`, hashID(t), s.unix()).Scan(&id)
	return id, err == nil
}

// RedeemInvite sets the password once; every link of the user dies, the user's other sessions end and the failed
// sign-ins that led to a reset no longer block the new password.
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
	if _, err := tx.Exec(`DELETE FROM failures WHERE kind = 'email' AND key = (SELECT email FROM users WHERE id = ?)`, id); err != nil {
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
	if _, err := tx.Exec(`DELETE FROM failures WHERE at <= CASE WHEN kind LIKE 'reset%' THEN ? ELSE ? END`, s.Now().Add(-resetWindow).Unix(), s.Now().Add(-failWindow).Unix()); err != nil {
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

// loginKey is email as stored, or a best effort for input that is not an address, so it is still throttled.
func loginKey(email string) string {
	if e, err := normEmail(email); err == nil {
		return e
	}
	return strings.ToLower(strings.TrimSpace(email))
}

// Login checks the password and starts a session; the throttle counts per email and per IP (FR-5).
func (s *Store) Login(email, pw, ip string) (sessionToken string, sess Session, err error) {
	e := loginKey(email)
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
	err := s.db.QueryRow(`SELECT s.user_id, s.csrf, s.created, s.last_seen, u.disabled, u.admin FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id_hash = ?`, hashID(t)).
		Scan(&sess.UserID, &sess.CSRF, &created, &seen, &disabled, &sess.Admin)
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
	_, _ = s.db.Exec(`UPDATE users SET seen = ? WHERE id = ? AND seen < ?`, now.Unix(), sess.UserID, now.Unix()) // outlives the session (FR-44)
	return sess, true
}

func (s *Store) Logout(t string) {
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE id_hash = ?`, hashID(t))
}

// LogoutOthers ends every session of the user except the one of cookie value t (FR-39).
func (s *Store) LogoutOthers(userID int64, t string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ? AND id_hash != ?`, userID, hashID(t))
	return err
}

type SessionInfo struct {
	Created, LastSeen time.Time
	Current           bool
}

// Sessions lists the user's live sessions, last used first; t is the caller's cookie value.
func (s *Store) Sessions(userID int64, t string) ([]SessionInfo, error) {
	rows, err := s.db.Query(`SELECT created, last_seen, id_hash = ? FROM sessions WHERE user_id = ? AND last_seen >= ? AND created >= ? ORDER BY last_seen DESC, created DESC`,
		hashID(t), userID, s.Now().Add(-IdleExpiry).Unix(), s.Now().Add(-AbsExpiry).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionInfo
	for rows.Next() {
		var i SessionInfo
		var created, seen int64
		if err := rows.Scan(&created, &seen, &i.Current); err != nil {
			return nil, err
		}
		i.Created, i.LastSeen = time.Unix(created, 0), time.Unix(seen, 0)
		out = append(out, i)
	}
	return out, rows.Err()
}

// confirm checks the signed-in user's password. Wrong ones count like failed logins, per user (CR-101).
func (s *Store) confirm(userID int64, pw string) error {
	uk := strconv.FormatInt(userID, 10)
	if _, err := s.reserve(limit{"pw", uk, emailFails}); err != nil {
		return err
	}
	var stored string
	if err := s.db.QueryRow(`SELECT pw FROM users WHERE id = ?`, userID).Scan(&stored); err != nil {
		return ErrNoUser
	}
	if !checkPassword(stored, pw) {
		return ErrBadLogin
	}
	_, _ = s.db.Exec(`DELETE FROM failures WHERE kind = 'pw' AND key = ?`, uk)
	return nil
}

// ChangePassword ends every session and open link of the user (FR-3) and returns a fresh session for the caller (FR-2: rotation).
func (s *Store) ChangePassword(userID int64, current, pw string) (string, Session, error) {
	if len(pw) < MinPassword {
		return "", Session{}, ErrPassword
	}
	if err := s.confirm(userID, current); err != nil {
		return "", Session{}, err
	}
	if _, err := s.db.Exec(`UPDATE users SET pw = ? WHERE id = ?`, hashPassword(pw), userID); err != nil {
		return "", Session{}, err
	}
	for _, q := range []string{`DELETE FROM sessions WHERE user_id = ?`, `DELETE FROM invites WHERE user_id = ?`} {
		if _, err := s.db.Exec(q, userID); err != nil {
			return "", Session{}, err
		}
	}
	return s.newSession(userID)
}

func (u User) String() string { return fmt.Sprintf("%d\t%s", u.ID, u.Email) }
