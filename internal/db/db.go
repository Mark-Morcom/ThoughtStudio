// Package db owns the SQLite connection, pragmas, migrations and backups.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// migration is a single versioned schema step. Applied in order inside a tx.
type migration struct {
	version int
	name    string
	sql     string
}

// proceduralMigrations run Go code instead of static SQL — for migrations
// that must generate values procedurally (UUID remapping cannot be expressed
// as static SQL). The function receives a transaction with foreign-key
// enforcement already disabled on the pinned connection; enforcement is
// restored after commit.
var proceduralMigrations = map[int]func(tx *sql.Tx) error{14: migrateUUIDIdentity}

var migrations = []migration{
	{1, "initial schema", `
CREATE TABLE lists (
    id          INTEGER PRIMARY KEY,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    sort_order  INTEGER NOT NULL DEFAULT 0,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    deleted_at  INTEGER
);
CREATE INDEX idx_lists_active ON lists(sort_order) WHERE deleted_at IS NULL;

CREATE TABLE tasks (
    id           INTEGER PRIMARY KEY,
    list_id      INTEGER NOT NULL REFERENCES lists(id),
    parent_id    INTEGER REFERENCES tasks(id),
    title        TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    due_date     TEXT,               -- 'YYYY-MM-DD' or NULL; never required
    priority     INTEGER NOT NULL DEFAULT 1,  -- 0=low 1=normal 2=high
    sort_order   INTEGER NOT NULL DEFAULT 0,
    completed_at INTEGER,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    deleted_at   INTEGER
);
CREATE INDEX idx_tasks_list   ON tasks(list_id, sort_order)  WHERE deleted_at IS NULL;
CREATE INDEX idx_tasks_parent ON tasks(parent_id, sort_order) WHERE deleted_at IS NULL;
CREATE INDEX idx_tasks_due    ON tasks(due_date) WHERE deleted_at IS NULL AND completed_at IS NULL;
`},
	{2, "cognitive support", `
ALTER TABLE tasks ADD COLUMN is_focus INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tasks ADD COLUMN last_opened_at INTEGER;
CREATE INDEX idx_tasks_focus ON tasks(is_focus) WHERE deleted_at IS NULL AND completed_at IS NULL;

CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);
`},
	{3, "kanban milestones", `
CREATE TABLE milestones (
    id         INTEGER PRIMARY KEY,
    name       TEXT NOT NULL,
    sort_order INTEGER NOT NULL DEFAULT 0,
    is_done    INTEGER NOT NULL DEFAULT 0,
    is_wip     INTEGER NOT NULL DEFAULT 0
);
INSERT INTO milestones(id, name, sort_order, is_done, is_wip) VALUES
    (1, 'To Do',       0, 0, 0),
    (2, 'In Progress', 1, 0, 1),
    (3, 'Done',        2, 1, 0);

ALTER TABLE tasks ADD COLUMN milestone_id INTEGER NOT NULL DEFAULT 1;
UPDATE tasks SET milestone_id=3 WHERE completed_at IS NOT NULL;
`},
	{4, "dates dependencies gantt", `
ALTER TABLE tasks ADD COLUMN start_date TEXT;   -- 'YYYY-MM-DD' or 'YYYY-MM-DD HH:MM', local
ALTER TABLE tasks ADD COLUMN finish_date TEXT;  -- same; user's planned completion
ALTER TABLE tasks ADD COLUMN is_milestone INTEGER NOT NULL DEFAULT 0; -- Gantt milestone marker

CREATE TABLE task_deps (
    task_id    INTEGER NOT NULL REFERENCES tasks(id),
    depends_on INTEGER NOT NULL REFERENCES tasks(id),
    created_at INTEGER NOT NULL,
    PRIMARY KEY (task_id, depends_on)
);
CREATE INDEX idx_deps_on ON task_deps(depends_on);
`},
	{5, "rename gantt milestone", `
ALTER TABLE tasks RENAME COLUMN is_milestone TO is_gantt_milestone;
`},
	{6, "task event log", `
CREATE TABLE task_events (
    id        INTEGER PRIMARY KEY,
    task_id   INTEGER NOT NULL REFERENCES tasks(id),
    kind      TEXT NOT NULL,    -- created | moved | completed | reopened | opened
    detail    TEXT NOT NULL DEFAULT '', -- for 'moved': milestone id as text
    at        INTEGER NOT NULL
);
CREATE INDEX idx_events_task ON task_events(task_id, at);
`},
	{7, "workspace shell sessions", `
CREATE TABLE workspaces (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    scope_mode TEXT NOT NULL DEFAULT 'all' CHECK(scope_mode IN ('all','selected')),
    sort_order INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE workspace_sessions (
    workspace_id TEXT PRIMARY KEY REFERENCES workspaces(id),
    payload TEXT NOT NULL DEFAULT '',
    revision INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT 0
);
INSERT INTO workspaces(id,name) VALUES('everything','Everything');
INSERT INTO workspace_sessions(workspace_id) VALUES('everything');
`},
	{8, "named environment session recovery", `
CREATE UNIQUE INDEX workspaces_name_unique ON workspaces(name COLLATE NOCASE);
CREATE TABLE workspace_session_history (
    workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    revision INTEGER NOT NULL,
    payload TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY(workspace_id,revision)
);
`},
	{9, "organisational scope references", `
ALTER TABLE workspaces ADD COLUMN scope_revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workspaces ADD COLUMN capture_list_id INTEGER REFERENCES lists(id);
ALTER TABLE workspaces ADD COLUMN capture_parent_id INTEGER REFERENCES tasks(id);
CREATE TABLE workspace_lists (
    workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    list_id INTEGER NOT NULL REFERENCES lists(id) ON DELETE CASCADE,
    PRIMARY KEY(workspace_id,list_id)
);
CREATE TABLE workspace_roots (
    workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    PRIMARY KEY(workspace_id,task_id)
);
`},
	{10, "experience presentation sessions", `
CREATE TABLE experience_sessions (
    experience TEXT PRIMARY KEY,
    payload TEXT NOT NULL DEFAULT '',
    revision INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE experience_session_history (
    experience TEXT NOT NULL,
    revision INTEGER NOT NULL,
    payload TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY(experience,revision)
);
INSERT INTO experience_sessions(experience) VALUES('focus'),('guided'),('studio');
`},
	{11, "focus session recording", `
ALTER TABLE milestones ADD COLUMN is_recorded INTEGER NOT NULL DEFAULT 0;
UPDATE milestones SET is_recorded=1 WHERE is_wip=1;
CREATE TABLE focus_sessions (
    id         INTEGER PRIMARY KEY,
    task_id    INTEGER NOT NULL REFERENCES tasks(id),
    started_at INTEGER NOT NULL,
    last_beat  INTEGER NOT NULL,
    ended_at   INTEGER NOT NULL DEFAULT 0   -- 0 = still open
);
CREATE INDEX idx_focus_sessions_task ON focus_sessions(task_id, started_at);
`},
	{12, "events", `
CREATE TABLE events (
    id             INTEGER PRIMARY KEY,
    environment_id TEXT NOT NULL,
    title          TEXT NOT NULL,
    notes          TEXT NOT NULL DEFAULT '',
    day            TEXT NOT NULL,          -- 'YYYY-MM-DD' first/current occurrence
    end_day        TEXT,                   -- multi-day span end, NULL = single day
    start_min      INTEGER,                -- minutes since midnight, NULL = all-day
    end_min        INTEGER,
    recurrence     TEXT NOT NULL DEFAULT '',  -- '', 'daily', 'weekdays', 'weekly'
    until          TEXT,                   -- recurrence end date, NULL = forever
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL,
    deleted_at     INTEGER
);
CREATE INDEX idx_events_env ON events(environment_id, day) WHERE deleted_at IS NULL;
`},
	{14, "sync-ready uuid identity", ``},
	{15, "tombstone completeness", `
ALTER TABLE milestones ADD COLUMN deleted_at INTEGER;
ALTER TABLE task_deps ADD COLUMN deleted_at INTEGER;
ALTER TABLE workspaces ADD COLUMN deleted_at INTEGER;
ALTER TABLE workspace_lists ADD COLUMN deleted_at INTEGER;
ALTER TABLE workspace_roots ADD COLUMN deleted_at INTEGER;

-- Tombstoned workspaces release their names: deletion must not permanently
-- reserve what sync may later resurrect or the user recreate.
DROP INDEX workspaces_name_unique;
CREATE UNIQUE INDEX workspaces_name_unique ON workspaces(name COLLATE NOCASE) WHERE deleted_at IS NULL;

CREATE INDEX idx_milestones_active ON milestones(sort_order) WHERE deleted_at IS NULL;
`},
	{16, "completion archive lifecycle", `
-- Completion lifecycle: archived_at records explicit archival; archive_pinned
-- exempts a completed task from automatic (derived) archival. Automatic
-- archival itself is computed from completed_at + the retention setting, so
-- no background sweep is needed.
ALTER TABLE tasks ADD COLUMN archived_at INTEGER;
ALTER TABLE tasks ADD COLUMN archive_pinned INTEGER NOT NULL DEFAULT 0;
`},
}

// DB wraps the sql.DB and serialises operations that swap the connection
// (restore). All callers should use the accessor to fetch the live handle.
type DB struct {
	mu   sync.RWMutex
	db   *sql.DB
	path string
}

// Open opens (creating if needed) the database at path, applies pragmas and
// runs pending migrations. A safety backup is made before migrating an
// existing database.
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	existed := fileExists(path)

	d, err := connect(path)
	if err != nil {
		return nil, err
	}
	w := &DB{db: d, path: path}

	current, err := schemaVersion(d)
	if err != nil {
		d.Close()
		return nil, err
	}
	if existed && current < migrations[len(migrations)-1].version {
		if err := w.backupToLocked(path + ".pre-migration-backup"); err != nil { // required safety copy
			d.Close()
			return nil, fmt.Errorf("pre-migration safety backup failed: %w", err)
		}
	}
	if err := w.migrate(); err != nil {
		d.Close()
		return nil, err
	}
	return w, nil
}

func connect(path string) (*sql.DB, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)", path)
	d, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite is happiest with a single writer; serialize the pool.
	d.SetMaxOpenConns(1)
	if err := d.Ping(); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// DB returns the live *sql.DB. Safe for concurrent use.
func (w *DB) DB() *sql.DB {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.db
}

// Tx runs fn inside a transaction on the live handle.
func (w *DB) Tx(ctx context.Context, fn func(*sql.Tx) error) error {
	w.mu.RLock()
	d := w.db
	w.mu.RUnlock()
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func schemaVersion(d *sql.DB) (int, error) {
	var exists int
	if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='schema_migrations'`).Scan(&exists); err != nil {
		return 0, err
	}
	if exists == 0 {
		return 0, nil
	}
	var current int
	if err := d.QueryRow(`SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&current); err != nil {
		return 0, err
	}
	if current > migrations[len(migrations)-1].version {
		return 0, fmt.Errorf("database schema %d is newer than supported schema %d", current, migrations[len(migrations)-1].version)
	}
	return current, nil
}

func (w *DB) migrate() error {
	d := w.db
	if _, err := d.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations(
		version INTEGER PRIMARY KEY,
		name TEXT NOT NULL,
		applied_at INTEGER NOT NULL)`); err != nil {
		return err
	}
	current, err := schemaVersion(d)
	if err != nil {
		return err
	}
	for _, m := range migrations {
		if m.version <= current {
			continue
		}
		// Pin one connection: foreign-key enforcement is a per-connection
		// setting and cannot change inside a transaction, so procedural
		// migrations that rebuild tables need it disabled before Begin.
		conn, err := d.Conn(context.Background())
		if err != nil {
			return err
		}
		if _, isProcedural := proceduralMigrations[m.version]; isProcedural {
			if _, err := conn.ExecContext(context.Background(), `PRAGMA foreign_keys=OFF`); err != nil {
				conn.Close()
				return err
			}
		}
		tx, err := conn.BeginTx(context.Background(), nil)
		if err != nil {
			conn.Close()
			return err
		}
		if fn, isProcedural := proceduralMigrations[m.version]; isProcedural {
			err = fn(tx)
		} else {
			_, err = tx.Exec(m.sql)
		}
		if err != nil {
			tx.Rollback()
			conn.Close()
			return fmt.Errorf("migration %d (%s): %w", m.version, m.name, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version,name,applied_at) VALUES(?,?,?)`,
			m.version, m.name, time.Now().Unix()); err != nil {
			tx.Rollback()
			conn.Close()
			return err
		}
		if err := tx.Commit(); err != nil {
			conn.Close()
			return err
		}
		if _, isProcedural := proceduralMigrations[m.version]; isProcedural {
			conn.ExecContext(context.Background(), `PRAGMA foreign_keys=ON`)
		}
		conn.Close()
	}
	return nil
}

// BackupTo writes a consistent backup of the live database to dest using
// VACUUM INTO (safe against concurrent reads, produces a portable file).
func (w *DB) BackupTo(dest string) error {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.backupToLocked(dest)
}

func (w *DB) backupToLocked(dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp := dest + ".tmp"
	os.Remove(tmp)
	if _, err := w.db.Exec(`VACUUM INTO ?`, tmp); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dest)
}

// Validate checks a database file can be opened and passes integrity_check.
func Validate(path string) error {
	d, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer d.Close()
	var res string
	if err := d.QueryRow(`PRAGMA integrity_check`).Scan(&res); err != nil {
		return fmt.Errorf("integrity check failed: %w", err)
	}
	if res != "ok" {
		return fmt.Errorf("integrity check failed: %s", res)
	}
	// Must at least contain our tables.
	var n int
	if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('lists','tasks','schema_migrations')`).Scan(&n); err != nil {
		return err
	}
	if n < 3 {
		return errors.New("not a thoughtcompass database (missing tables)")
	}
	_, err = schemaVersion(d)
	return err
}

// Restore replaces the live database with the validated file at src.
// A safety backup of the current database is taken first.
func (w *DB) Restore(src string) error {
	if err := Validate(src); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	tmp, err := os.CreateTemp(filepath.Dir(w.path), ".thoughtcompass-restore-*.db")
	if err != nil {
		return err
	}
	stagedPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		os.Remove(stagedPath)
		return err
	}
	defer func() {
		os.Remove(stagedPath)
		os.Remove(stagedPath + "-wal")
		os.Remove(stagedPath + "-shm")
	}()
	source, err := sql.Open("sqlite", "file:"+src+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	_, snapshotErr := source.Exec(`VACUUM INTO ?`, stagedPath)
	closeErr := source.Close()
	if err := errors.Join(snapshotErr, closeErr); err != nil {
		return fmt.Errorf("prepare restore snapshot: %w", err)
	}
	if err := Validate(stagedPath); err != nil {
		return err
	}
	staged, err := connect(stagedPath)
	if err != nil {
		return err
	}
	candidate := &DB{db: staged, path: stagedPath}
	migrationErr := candidate.migrate()
	closeErr = staged.Close()
	if err := errors.Join(migrationErr, closeErr); err != nil {
		return fmt.Errorf("prepare restored database: %w", err)
	}

	safety := w.path + ".pre-restore-backup"
	if err := w.backupToLocked(safety); err != nil {
		return fmt.Errorf("safety backup failed: %w", err)
	}

	if err := w.db.Close(); err != nil {
		w.db, closeErr = connect(w.path)
		return fmt.Errorf("close before restore (safety backup at %s): %w", safety, errors.Join(err, closeErr))
	}
	// Remove stale WAL/SHM from the replaced file's lineage.
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(w.path + suffix); err != nil && !os.IsNotExist(err) {
			w.db, closeErr = connect(w.path)
			return fmt.Errorf("prepare restore destination: %w", errors.Join(err, closeErr))
		}
	}
	if err := os.Rename(stagedPath, w.path); err != nil {
		w.db, closeErr = connect(w.path)
		return fmt.Errorf("install restored database (safety backup at %s): %w", safety, errors.Join(err, closeErr))
	}
	d, err := connect(w.path)
	if err != nil {
		if rollbackErr := copyFile(safety, w.path); rollbackErr != nil {
			return fmt.Errorf("restore reopen and rollback failed (safety backup at %s): %w", safety, errors.Join(err, rollbackErr))
		}
		w.db, closeErr = connect(w.path)
		return fmt.Errorf("restore failed; recovered safety backup at %s: %w", safety, errors.Join(err, closeErr))
	}
	// Open focus sessions cannot survive a database swap meaningfully —
	// their heartbeat continuity belongs to the replaced lineage. Close
	// whatever the restored file still claims is open. Harmless on
	// pre-focus backups: the table check no-ops.
	if _, err := d.Exec(`UPDATE focus_sessions SET ended_at=last_beat WHERE ended_at=0`); err != nil {
		// Older backups predate the table — that is not a failure.
		d.Exec(`SELECT 1 FROM sqlite_master WHERE name='focus_sessions'`)
	}
	w.db = d
	return nil
}

// Path returns the database file path.
func (w *DB) Path() string { return w.path }

func (w *DB) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.db.Close()
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".restore-tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
