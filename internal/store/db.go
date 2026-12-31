package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// DB encapsulates the single-writer SQLite connection pool and schema migrations (D2, Section 4.1).
type DB struct {
	writer *sql.DB
	reader *sql.DB // T10.5: read-only pool so page reads do not queue behind the single writer
	path   string
	mu     sync.Mutex
}

// dsn formats an absolute database path into a valid SQLite URI DSN with required settings.
// It escapes '%', '#', and '?' in the path (CR-14) so SQLite's URI parser does not treat them
// as percent-decoding, fragment delimiters, or query parameter starts.
func dsn(absPath string) string {
	escaped := strings.NewReplacer("%", "%25", "#", "%23", "?", "%3f").Replace(filepath.ToSlash(absPath))
	return fmt.Sprintf("file:%s?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate", escaped)
}

func dsnReadOnly(absPath string) string {
	escaped := strings.NewReplacer("%", "%25", "#", "%23", "?", "%3f").Replace(filepath.ToSlash(absPath))
	return fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(5000)", escaped)
}

// Open initializes the SQLite database at dbPath, applies PRAGMAs, and runs all pending migrations.
func Open(dbPath string) (*DB, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, fmt.Errorf("resolving db path: %w", err)
	}

	db, err := sql.Open("sqlite", dsn(absPath))
	if err != nil {
		return nil, fmt.Errorf("opening sqlite database: %w", err)
	}

	// Single writer connection pool guarantees zero SQLITE_BUSY errors on writes (Section 2.2, 4.1)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	// Explicitly enforce PRAGMAs
	pragmas := []string{
		"PRAGMA foreign_keys = ON;",
		"PRAGMA journal_mode = WAL;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA synchronous = NORMAL;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			db.Close()
			return nil, fmt.Errorf("executing pragma %q: %w", p, err)
		}
	}

	s := &DB{
		writer: db,
		path:   absPath,
	}

	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("running database migrations: %w", err)
	}

	// Opened after migrate so the file and WAL exist; WAL lets these read while the writer writes.
	if s.reader, err = sql.Open("sqlite", dsnReadOnly(absPath)); err != nil {
		db.Close()
		return nil, fmt.Errorf("opening read-only pool: %w", err)
	}
	s.reader.SetMaxOpenConns(4)
	s.reader.SetMaxIdleConns(4)
	return s, nil
}

// OpenReadOnly opens an existing SQLite database in read-only mode (mode=ro) without applying migrations.
func OpenReadOnly(dbPath string) (*DB, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, fmt.Errorf("resolving db path: %w", err)
	}

	db, err := sql.Open("sqlite", dsnReadOnly(absPath))
	if err != nil {
		return nil, fmt.Errorf("opening read-only sqlite database: %w", err)
	}

	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("verifying read-only db connection: %w", err)
	}

	return &DB{
		writer: db,
		reader: db,
		path:   absPath,
	}, nil
}

// FileVersion reads the user_version of an existing SQLite file and leaves no new file beside it.
func FileVersion(dbPath string) (v int, err error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return 0, err
	}
	d := dsnReadOnly(absPath)
	// Even a read-only connection makes -wal and -shm for a WAL database. Without a -wal nothing is
	// pending, so the main file alone is complete and can be read as immutable.
	if _, err := os.Stat(absPath + "-wal"); errors.Is(err, os.ErrNotExist) {
		d += "&immutable=1"
	}
	db, err := sql.Open("sqlite", d)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	err = db.QueryRow(`PRAGMA user_version`).Scan(&v)
	return v, err
}

// Close closes the database connection.
func (d *DB) Close() error {
	if d.reader != nil && d.reader != d.writer {
		d.reader.Close()
	}
	return d.writer.Close()
}

// Writer returns the underlying sql.DB instance.
func (d *DB) Writer() *sql.DB {
	return d.writer
}

// Reader returns the read-only pool. It sees every committed write but never an open
// transaction's, so reads that must agree with a write in progress stay on Writer().
func (d *DB) Reader() *sql.DB {
	return d.reader
}

// Path returns the absolute path to the database file.
func (d *DB) Path() string {
	return d.path
}

// UserVersion retrieves the current PRAGMA user_version.
func (d *DB) UserVersion() (int, error) {
	var version int
	err := d.writer.QueryRow("PRAGMA user_version;").Scan(&version)
	if err != nil {
		return 0, err
	}
	return version, nil
}

// WithTx runs fn within an immediate transaction (Section 4.1).
func (d *DB) WithTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	tx, err := d.writer.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return fmt.Errorf("beginning transaction: %w", err)
	}

	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()

	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}

	return tx.Commit()
}

// migrations run in order; file i sets user_version i+1.
var migrations = []string{"0001_init.sql", "0002_eval_guards.sql", "0003_chapters.sql", "0004_suggestion_keys.sql", "0005_topic_tree.sql", "0006_jobs_scope_index.sql", "0007_lesson_fts.sql", "0008_topic_last_opened.sql", "0009_files_observed_size.sql", "0010_jobs_auto_retry.sql", "0011_lesson_qa.sql", "0012_flashcards.sql", "0013_indexes.sql", "0014_lesson_fts_fold.sql", "0015_lesson_fts_nospace.sql", "0016_drills.sql", "0017_hint_reveals.sql", "0018_qa_report_item.sql", "0019_projects.sql", "0020_project_evaluations.sql", "0021_card_retire.sql", "0022_card_reviews.sql", "0023_card_source.sql", "0024_fsrs.sql", "0025_exercise_flags.sql", "0026_attempt_criteria.sql", "0027_notes_fts.sql", "0028_recall.sql", "0029_roadmap_target.sql", "0030_relearn.sql", "0031_lesson_blocks.sql", "0032_block_answers.sql"}

// SchemaVersion is the newest user_version this build creates.
func SchemaVersion() int { return len(migrations) }

// migrate applies all pending embedded migrations.
func (d *DB) migrate() error {
	if err := d.backupBeforeMigrate(); err != nil {
		return err
	}
	return d.migrateTo(len(migrations))
}

// backupBeforeMigrate copies an existing older-schema database to <db dir>/.app/backup/pre-migrate-v<old>.db
// before any migration rebuilds a table (T13.3). The name is outside the daily backups' pattern, so
// their retention never removes it. Plain os is used: the store owns the db path and runs before any fsx.Root.
func (d *DB) backupBeforeMigrate() error {
	v, err := d.UserVersion()
	if err != nil {
		return fmt.Errorf("reading user_version: %w", err)
	}
	if v == 0 || v >= len(migrations) {
		return nil // new database, current, or too new (migrateTo rejects that)
	}
	dir := filepath.Join(filepath.Dir(d.path), ".app", "backup")
	final := filepath.Join(dir, fmt.Sprintf("pre-migrate-v%d.db", v))
	if _, err := os.Lstat(final); err == nil {
		return nil // an earlier, interrupted start already saved this version
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := final + ".tmp"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, err := d.writer.Exec(`VACUUM INTO ?`, tmp); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("backing up before migration: %w", err)
	}
	if err := QuickCheck(tmp); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("backup before migration failed its integrity check: %w", err)
	}
	return os.Rename(tmp, final)
}

// QuickCheck opens the SQLite file at path read-only and runs PRAGMA quick_check; nil means it reported "ok".
func QuickCheck(path string) error {
	db, err := sql.Open("sqlite", dsnReadOnly(path))
	if err != nil {
		return err
	}
	defer db.Close()
	var res string
	if err := db.QueryRow("PRAGMA quick_check;").Scan(&res); err != nil {
		return fmt.Errorf("quick_check %s: %w", filepath.Base(path), err)
	}
	if res != "ok" {
		return fmt.Errorf("quick_check %s: %s", filepath.Base(path), res)
	}
	return nil
}

// migrateTo applies pending migrations up to version target. Each file runs in its own transaction on
// one dedicated connection with foreign_keys OFF (the PRAGMA is a no-op inside a transaction), so a
// file may rebuild a referenced table (design §12.6); foreign_key_check must be empty before commit.
func (d *DB) migrateTo(target int) (retErr error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ctx := context.Background()
	conn, err := d.writer.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	var current int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version;").Scan(&current); err != nil {
		return fmt.Errorf("reading user_version: %w", err)
	}
	if current > target {
		return fmt.Errorf("database schema v%d is newer than this hub (v%d)", current, target)
	}
	if current == target {
		return nil
	}
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF;"); err != nil {
		return err
	}
	// Restored even on failure: the pool reuses this connection for every later query.
	// Check the error so the connection never silently runs without FK enforcement (CR-I7).
	defer func() {
		if _, fkErr := conn.ExecContext(ctx, "PRAGMA foreign_keys = ON;"); fkErr != nil && retErr == nil {
			retErr = fmt.Errorf("re-enabling foreign keys: %w", fkErr)
		}
	}()

	for v := current + 1; v <= target; v++ {
		name := migrations[v-1]
		sqlContent, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("reading migration %s: %w", name, err)
		}
		if err := applyMigration(ctx, conn, name, string(sqlContent), v); err != nil {
			return err
		}
	}
	return nil
}

func applyMigration(ctx context.Context, conn *sql.Conn, name, content string, v int) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("beginning %s: %w", name, err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, content); err != nil {
		return fmt.Errorf("executing %s: %w", name, err)
	}
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check;")
	if err != nil {
		return fmt.Errorf("checking foreign keys after %s: %w", name, err)
	}
	broken := rows.Next()
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("checking foreign keys after %s: %w", name, err)
	}
	rows.Close()
	if broken {
		return fmt.Errorf("executing %s: foreign_key_check reports broken references", name)
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d;", v)); err != nil {
		return fmt.Errorf("updating user_version: %w", err)
	}
	return tx.Commit()
}
