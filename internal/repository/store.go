// Package repository stores projects and tasks in SQLite.
package repository

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/golang-migrate/migrate/v4"
	sqlitemigrate "github.com/golang-migrate/migrate/v4/database/sqlite"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	_ "modernc.org/sqlite" // registers the "sqlite" database/sql driver

	"github.com/byte4cat/ndo/internal/domain"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// busyTimeoutMillis is how long a statement waits for another process's
// write lock. Several agents and a person may write at once; each write is a
// few milliseconds, so ten seconds only runs out if something is stuck.
const busyTimeoutMillis = 10_000

// Store is an open ndo database.
type Store struct {
	db *sql.DB
}

// Open opens the database at path, creating it and its folder when missing,
// and brings its schema up to date. Several processes may call Open on the
// same new path at the same time.
func Open(ctx context.Context, path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create database folder for %s: %w", path, err)
	}

	// golang-migrate's SQLite lock only covers one process, so creating the
	// schema is serialised across processes with a lock file.
	unlock, err := lockFile(path + ".lock")
	if err != nil {
		return nil, err
	}
	defer unlock()

	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	if err := db.PingContext(ctx); err != nil {
		closeQuietly(db)
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	if err := migrateUp(db); err != nil {
		closeQuietly(db)
		return nil, fmt.Errorf("migrate database %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

// OpenReadOnly opens the existing database at path without changing it: it
// creates no folder or lock and runs no migration, and every write fails.
// It returns ErrNotFound when the database does not exist. Shell completion
// uses it, which must neither create a database nor wait for a writer.
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("open database %s: %w", path, domain.ErrNotFound)
		}
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	db, err := sql.Open("sqlite", readOnlyDSN(path))
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	if err := db.PingContext(ctx); err != nil {
		closeQuietly(db)
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("close database: %w", err)
	}
	return nil
}

// dsn builds the modernc.org/sqlite connection string. Every transaction
// starts with BEGIN IMMEDIATE so that two processes never both read and then
// try to upgrade to a write lock (which SQLite resolves with SQLITE_BUSY
// instead of waiting).
func dsn(path string) string {
	params := []string{
		fmt.Sprintf("_busy_timeout=%d", busyTimeoutMillis),
		"_txlock=immediate",
		"_pragma=journal_mode(WAL)",
		"_pragma=foreign_keys(1)",
		"_pragma=synchronous(NORMAL)",
	}
	return path + "?" + strings.Join(params, "&")
}

// readOnlyDSN is a SQLite URI (modernc.org/sqlite passes "file:" names to
// SQLite whole) that opens path read-only; query_only also refuses writes
// the read-only mode would let through, such as to temporary tables.
func readOnlyDSN(path string) string {
	params := []string{
		"mode=ro",
		fmt.Sprintf("_busy_timeout=%d", busyTimeoutMillis),
		"_pragma=query_only(1)",
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: strings.Join(params, "&")}
	return u.String()
}

func migrateUp(db *sql.DB) error {
	source, err := iofs.New(migrationFiles, "migrations")
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	driver, err := sqlitemigrate.WithInstance(db, &sqlitemigrate.Config{})
	if err != nil {
		return fmt.Errorf("prepare migrations: %w", err)
	}
	m, err := migrate.NewWithInstance("iofs", source, "sqlite", driver)
	if err != nil {
		return fmt.Errorf("prepare migrations: %w", err)
	}
	// m.Close is not called: it would close db, which the Store keeps using.
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// lockFile takes an exclusive lock on path, waiting for other processes.
func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		closeQuietly(f)
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() {
		// Closing the file releases the lock; a close error cannot leave it held.
		closeQuietly(f)
	}, nil
}

type closer interface{ Close() error }

// closeQuietly closes a resource on a path that already returns another
// error, or where nothing was written; its close error adds nothing.
func closeQuietly(c closer) {
	_ = c.Close()
}

type txKey struct{}

// querier is what *sql.DB and *sql.Tx have in common.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// conn returns the transaction carried by ctx, or the database.
func conn(ctx context.Context, db *sql.DB) querier {
	if tx, ok := ctx.Value(txKey{}).(*sql.Tx); ok {
		return tx
	}
	return db
}

type transactor struct {
	db *sql.DB
}

// NewTransactor returns the Transactor of the store.
func NewTransactor(s *Store) domain.Transactor {
	return &transactor{db: s.db}
}

// WithinTx implements domain.Transactor.
func (t *transactor) WithinTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(txKey{}).(*sql.Tx); ok {
		return fn(ctx)
	}
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := fn(context.WithValue(ctx, txKey{}, tx)); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return errors.Join(err, fmt.Errorf("roll back transaction: %w", rbErr))
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

type backupper struct {
	db *sql.DB
}

// NewBackupper returns the Backupper of the store.
func NewBackupper(s *Store) domain.Backupper {
	return &backupper{db: s.db}
}

// Backup implements domain.Backupper.
func (b *backupper) Backup(ctx context.Context, path string) error {
	// VACUUM INTO refuses an existing file too, but checking first gives a
	// clear error instead of SQLite's message.
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("back up to %s: %w", path, domain.ErrAlreadyExists)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("back up to %s: %w", path, err)
	}
	// VACUUM INTO reads one snapshot, so the copy is consistent even while
	// other processes write (a plain file copy can miss the WAL).
	if _, err := b.db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		return fmt.Errorf("back up to %s: %w", path, err)
	}
	return nil
}

// Times are stored as RFC 3339 text in UTC with a fixed number of fraction
// digits, so that text order is time order.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

func formatTime(t time.Time) string { return t.UTC().Format(timeLayout) }

func formatOptionalTime(t time.Time) sql.NullString {
	if t.IsZero() {
		return sql.NullString{}
	}
	return sql.NullString{String: formatTime(t), Valid: true}
}

func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(timeLayout, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse stored time %q: %w", s, err)
	}
	return t, nil
}

func parseOptionalTime(s sql.NullString) (time.Time, error) {
	if !s.Valid {
		return time.Time{}, nil
	}
	return parseTime(s.String)
}

func nullString(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

// escapeLike escapes the LIKE wildcards in a prefix; queries use ESCAPE '\'.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
