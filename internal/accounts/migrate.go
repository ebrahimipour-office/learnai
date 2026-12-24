package accounts

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
)

// migrations run in order; entry i sets user_version i+1. Never edit a released one: append.
// The first keeps IF NOT EXISTS: Phase 1 made these tables without setting a version.
// shortcut: foreign keys stay on, so rebuilding users would cascade-delete sessions and keys; copy
// store.migrateTo's foreign_keys=OFF handling before a migration needs that (ADD COLUMN does not).
var migrations = []string{`
CREATE TABLE IF NOT EXISTS users(id INTEGER PRIMARY KEY, email TEXT NOT NULL UNIQUE, pw TEXT NOT NULL DEFAULT '', disabled INTEGER NOT NULL DEFAULT 0, created INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS sessions(id_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, csrf TEXT NOT NULL, created INTEGER NOT NULL, last_seen INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS invites(token_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, expires INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS apikeys(user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, provider TEXT NOT NULL, last4 TEXT NOT NULL, ct BLOB NOT NULL, saved INTEGER NOT NULL, invalid INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS deleted(user_id INTEGER PRIMARY KEY, at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS quotas(user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE, mb INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS failures(kind TEXT NOT NULL, key TEXT NOT NULL, at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS failures_key ON failures(kind, key, at);`,

	// audit holds ids, not addresses: it outlives the accounts it names (T24.4).
	`ALTER TABLE users ADD COLUMN admin INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN seen INTEGER NOT NULL DEFAULT 0;
UPDATE users SET seen = COALESCE((SELECT MAX(last_seen) FROM sessions WHERE user_id = users.id), 0);
CREATE TABLE audit(id INTEGER PRIMARY KEY, at INTEGER NOT NULL, actor INTEGER NOT NULL, action TEXT NOT NULL, target INTEGER NOT NULL, link_shown INTEGER NOT NULL);`,

	// Views of a learner's work (T25.1): roadmap and topic ids in the target's own database, 0 = none.
	`ALTER TABLE audit ADD COLUMN course INTEGER NOT NULL DEFAULT 0;
ALTER TABLE audit ADD COLUMN topic INTEGER NOT NULL DEFAULT 0;
CREATE INDEX audit_page ON audit(actor, target, action, course, topic, at);`,
}

// SchemaVersion is the newest user_version this build creates.
func SchemaVersion() int { return len(migrations) }

// migrate brings accounts.db to the newest version, all pending steps in one transaction, after
// saving the old file as .app/backup/pre-migrate-accounts-v<old>.db (outside the daily pruning).
func (s *Store) migrate() error {
	v, err := version(s.db)
	if err != nil || v == len(migrations) {
		return err
	}
	var tables int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master`).Scan(&tables); err != nil {
		return err
	}
	if tables > 0 { // a new, empty file has nothing to save
		dir := filepath.Join(filepath.Dir(s.path), ".app", "backup")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := s.snapshot(filepath.Join(dir, fmt.Sprintf("pre-migrate-accounts-v%d.db", v))); err != nil {
			return err
		}
	}

	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// IMMEDIATE and a second version check: the server and a `hub user` command may open the file together.
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	defer conn.ExecContext(ctx, `ROLLBACK`) // fails harmlessly after COMMIT
	if v, err = version(conn); err != nil {
		return err
	}
	for ; v < len(migrations); v++ {
		if _, err := conn.ExecContext(ctx, migrations[v]); err != nil {
			return fmt.Errorf("migrating accounts.db to v%d: %w", v+1, err)
		}
	}
	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, v)); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `COMMIT`)
	return err
}

// version reads the schema version and refuses one this build does not know.
func version(q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (v int, err error) {
	if err = q.QueryRowContext(context.Background(), `PRAGMA user_version`).Scan(&v); err == nil && v > len(migrations) {
		err = fmt.Errorf("accounts.db schema v%d is newer than this hub (v%d)", v, len(migrations))
	}
	return v, err
}
