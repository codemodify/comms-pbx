// Package store keeps pbxd's configuration and history in SQLite: one
// file, the single source of truth, changed live (design D9). It speaks
// pbxapi's types and errors so the service above it stays thin.
//
// The driver is modernc.org/sqlite (pure Go) until goframework.io has a
// database module (goframework-gaps.md #8; design D10's exception). Every
// change is one transaction; one connection serialises writers, which is
// plenty for configuration.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
	randomx "goframework.io/xtend-random"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Store is pbxd's database.
type Store struct {
	db *sql.DB
}

// Open opens (making it if needed) the database at path and brings its
// schema up to date. ":memory:" is a database for tests.
func Open(ctx context.Context, path string) (*Store, error) {
	// the file holds password hashes and tokens' digests: its owner's only,
	// made so before SQLite makes it (its -wal and -shm files take its mode)
	if path != ":memory:" {
		file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return nil, err
		}
		file.Close()
	}
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetConnMaxIdleTime(0)
	db.SetConnMaxLifetime(0)
	store := &Store{db: db}
	if err := store.migrate(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("store %s: %w", path, err)
	}
	return store, nil
}

// Close closes the database.
func (thisRef *Store) Close() error { return thisRef.db.Close() }

// migrations are the schema's steps; a database at user_version n has had
// the first n. Steps are only ever appended.
var migrations = []string{
	`CREATE TABLE tenants (
		id       TEXT PRIMARY KEY,
		slug     TEXT NOT NULL UNIQUE,
		name     TEXT NOT NULL,
		disabled INTEGER NOT NULL DEFAULT 0,
		created  INTEGER NOT NULL
	);
	CREATE TABLE users (
		id           TEXT PRIMARY KEY,
		tenant_id    TEXT REFERENCES tenants(id) ON DELETE CASCADE,
		username     TEXT NOT NULL,
		display_name TEXT NOT NULL DEFAULT '',
		email        TEXT NOT NULL DEFAULT '',
		role         TEXT NOT NULL,
		password     TEXT NOT NULL,
		disabled     INTEGER NOT NULL DEFAULT 0,
		created      INTEGER NOT NULL
	);
	CREATE UNIQUE INDEX users_login ON users (COALESCE(tenant_id, ''), username);
	CREATE TABLE sessions (
		id      TEXT PRIMARY KEY,
		digest  TEXT NOT NULL UNIQUE,
		user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		client  TEXT NOT NULL DEFAULT '',
		created INTEGER NOT NULL,
		expires INTEGER NOT NULL
	);
	CREATE INDEX sessions_user ON sessions (user_id);
	CREATE TABLE audit (
		id        INTEGER PRIMARY KEY AUTOINCREMENT,
		at        INTEGER NOT NULL,
		actor     TEXT NOT NULL,
		tenant_id TEXT,
		action    TEXT NOT NULL,
		object    TEXT NOT NULL,
		detail    TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX audit_tenant ON audit (tenant_id, id);`,

	// the PBX's objects (pbxapi.Object, kept whole as JSON in data), the
	// names they claim, and the objects they point at
	`CREATE TABLE objects (
		id        TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
		kind      TEXT NOT NULL,
		name      TEXT NOT NULL,
		number    TEXT NOT NULL DEFAULT '',
		disabled  INTEGER NOT NULL DEFAULT 0,
		data      TEXT NOT NULL,
		created   INTEGER NOT NULL,
		updated   INTEGER NOT NULL
	);
	CREATE INDEX objects_tenant ON objects (tenant_id, kind, name);
	CREATE TABLE claims (
		scope     TEXT NOT NULL,
		key       TEXT NOT NULL,
		object_id TEXT NOT NULL REFERENCES objects(id) ON DELETE CASCADE,
		PRIMARY KEY (scope, key)
	);
	CREATE INDEX claims_object ON claims (object_id);
	CREATE TABLE refs (
		from_id TEXT NOT NULL REFERENCES objects(id) ON DELETE CASCADE,
		to_id   TEXT NOT NULL REFERENCES objects(id),
		PRIMARY KEY (from_id, to_id)
	);
	CREATE INDEX refs_to ON refs (to_id);`,

	// call detail records and their events
	`CREATE TABLE calls (
		id           TEXT PRIMARY KEY,
		tenant_id    TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
		direction    TEXT NOT NULL,
		from_number  TEXT NOT NULL DEFAULT '',
		to_number    TEXT NOT NULL DEFAULT '',
		extension_id TEXT NOT NULL DEFAULT '',
		answered_by  TEXT NOT NULL DEFAULT '',
		started      INTEGER NOT NULL,
		answered     INTEGER NOT NULL DEFAULT 0,
		ended        INTEGER NOT NULL DEFAULT 0,
		end_how      TEXT NOT NULL DEFAULT '',
		end_detail   TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX calls_tenant ON calls (tenant_id, started);
	CREATE INDEX calls_extension ON calls (extension_id, started);
	CREATE INDEX calls_answered_by ON calls (answered_by, started);
	CREATE TABLE call_events (
		call_id   TEXT NOT NULL REFERENCES calls(id) ON DELETE CASCADE,
		seq       INTEGER NOT NULL,
		at        INTEGER NOT NULL,
		kind      TEXT NOT NULL,
		object_id TEXT NOT NULL DEFAULT '',
		name      TEXT NOT NULL DEFAULT '',
		detail    TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (call_id, seq)
	);`,
}

func (thisRef *Store) migrate(ctx context.Context) error {
	var version int
	if err := thisRef.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("the database's schema is version %d, newer than this pbxd's %d", version, len(migrations))
	}
	for ; version < len(migrations); version++ {
		err := thisRef.tx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, migrations[version]); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version+1))
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %d: %w", version+1, err)
		}
	}
	return nil
}

func (thisRef *Store) tx(ctx context.Context, work func(*sql.Tx) error) error {
	tx, err := thisRef.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := work(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// NewID is a new object's ID: time-sortable, 26 characters.
func NewID() string { return randomx.SortableID() }

func millis(t time.Time) int64 { return t.UnixMilli() }

func fromMillis(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// translate gives SQLite's errors pbxapi's meaning.
func translate(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return pbxapi.ErrNotFound
	}
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return fmt.Errorf("%w: %v", pbxapi.ErrExists, err)
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
			return fmt.Errorf("%w: %v", pbxapi.ErrNotFound, err)
		}
	}
	return err
}

// affected turns an UPDATE or DELETE that touched no row into ErrNotFound.
func affected(result sql.Result, err error) error {
	if err != nil {
		return translate(err)
	}
	if n, err := result.RowsAffected(); err == nil && n == 0 {
		return pbxapi.ErrNotFound
	}
	return nil
}
