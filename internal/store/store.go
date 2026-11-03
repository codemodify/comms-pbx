// Package store keeps pbxd's configuration and history in SQLite: one
// file, the single source of truth, changed live (design D9). It speaks
// pbxapi's types and errors so the service above it stays thin.
//
// It stands on goframework.io's data-sql (goframework-gaps.md #8): the
// database opened by URL, the schema in migrations/ applied in order, each
// change one transaction on the one writer, retried when the database
// asks, and readers beside it. The driver is modernc.org/sqlite (pure Go),
// the program's to bring (design D10's exception).
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/codemodify/comms-pbx/pbxapi"
	datasql "goframework.io/data-sql"
	randomx "goframework.io/xtend-random"

	_ "modernc.org/sqlite" // the driver data-sql opens
)

// Store is pbxd's database.
type Store struct {
	db *datasql.DB
}

//go:embed migrations
var migrationFiles embed.FS

// Open opens (making it if needed) the database at path and brings its
// schema up to date. ":memory:" is a database for tests.
func Open(ctx context.Context, path string) (*Store, error) {
	url := "sqlite::memory:"
	if path != ":memory:" {
		// the file holds password hashes and tokens' digests: its owner's
		// only, made so before SQLite makes it (its -wal and -shm files
		// take its mode)
		file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return nil, err
		}
		file.Close()
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		url = "sqlite:" + filepath.ToSlash(absolute)
	}
	db, err := datasql.Open(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("store %s: %w", path, err)
	}
	migrations, err := datasql.ReadMigrations(migrationFiles, "migrations")
	if err == nil {
		// a database made before data-sql kept its version in user_version
		_, err = db.Migrate(ctx, migrations, datasql.Baseline(func(ctx context.Context, tx *datasql.Tx) (int64, error) {
			var version int64
			err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
			return version, err
		}))
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("store %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (thisRef *Store) Close() error { return thisRef.db.Close() }

// tx runs work in a write transaction, again from its start when the
// database asks.
func (thisRef *Store) tx(ctx context.Context, work func(ctx context.Context, tx *datasql.Tx) error) error {
	return thisRef.db.Update(ctx, work)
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

// translate gives the database's errors pbxapi's meaning.
func translate(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return pbxapi.ErrNotFound
	}
	switch datasql.KindOf(err) {
	case datasql.Unique:
		return fmt.Errorf("%w: %v", pbxapi.ErrExists, err)
	case datasql.ForeignKey:
		return fmt.Errorf("%w: %v", pbxapi.ErrNotFound, err)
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
