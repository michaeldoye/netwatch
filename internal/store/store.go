// Package store owns the SQLite database shared by the collector and the MCP
// server: opening it safely, its schema, and (in later slices) every query.
//
// Transactions: the database is opened with _txlock=immediate, so a default
// transaction takes the write lock when it begins and waits for any other
// writer. A transaction that only reads must be started with
// sql.TxOptions{ReadOnly: true}, or it will queue behind writers for nothing.
// Single queries outside a transaction are never blocked by a writer.
//
// The schema is the contract between the two binaries. It matches the Python
// prototype's, so a database the prototype created is adopted as it is.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/michaeldoye/netwatch/internal/clock"

	_ "modernc.org/sqlite" // registers the "sqlite" database/sql driver
)

// Errors callers can branch on.
var (
	// ErrInvalidPath means the database path could be read as something other
	// than a plain file: a SQLite URI, a parameter list or an in-memory database.
	ErrInvalidPath = errors.New("database path must be a plain file path")
	// ErrSchemaTooNew means the database was written by a newer Netwatch. The
	// binary refuses to run against a schema it does not know.
	ErrSchemaTooNew = errors.New("database schema is newer than this binary")
	// ErrSchemaCorrupt means schema_version does not run 1..n without gaps, so
	// which migrations were applied cannot be trusted.
	ErrSchemaCorrupt = errors.New("database schema_version is inconsistent")
	// ErrBusy means another process held the database lock for longer than the
	// busy timeout. The operation changed nothing and can be retried.
	ErrBusy = errors.New("database is locked by another process")
)

// SQLite primary result codes for a lock held elsewhere.
const (
	sqliteBusy   = 5
	sqliteLocked = 6
)

const (
	// defaultBusyTimeout is how long a connection waits for another process's
	// write lock. The collector and the server share one file.
	defaultBusyTimeout = 10 * time.Second
	// maxOpenConns bounds the pool. WAL allows concurrent readers and SQLite
	// allows one writer, so a few connections are plenty.
	maxOpenConns = 4
	// dbFileMode keeps the inventory and DNS history private to the service
	// user. SQLite creates the WAL and shared-memory files with the mode of the
	// main file, so the main file is fixed before SQLite opens it.
	dbFileMode = 0o600
)

// migrations are applied in order, each exactly once, and never edited after
// release: a change to the schema is a new entry. The index plus one is the
// schema version.
var migrations = []string{
	// 1: the prototype's schema. IF NOT EXISTS adopts a database the Python
	// prototype already created.
	`
CREATE TABLE IF NOT EXISTS devices (
    mac        TEXT PRIMARY KEY,
    ip         TEXT,
    hostname   TEXT,
    vendor     TEXT,
    label      TEXT,
    trusted    INTEGER NOT NULL DEFAULT 0,
    first_seen INTEGER NOT NULL,
    last_seen  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS events (
    id     INTEGER PRIMARY KEY AUTOINCREMENT,
    ts     INTEGER NOT NULL,
    type   TEXT NOT NULL,
    mac    TEXT,
    detail TEXT
);
CREATE INDEX IF NOT EXISTS events_ts ON events (ts);
CREATE TABLE IF NOT EXISTS checks (
    ts         INTEGER NOT NULL,
    target     TEXT NOT NULL,
    ok         INTEGER NOT NULL,
    latency_ms REAL
);
CREATE INDEX IF NOT EXISTS checks_ts ON checks (ts);
CREATE TABLE IF NOT EXISTS dns_queries (
    ts      INTEGER NOT NULL,
    mac     TEXT,
    domain  TEXT NOT NULL,
    blocked INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS dns_ts ON dns_queries (ts);
CREATE TABLE IF NOT EXISTS ports (
    mac        TEXT NOT NULL,
    port       INTEGER NOT NULL,
    proto      TEXT NOT NULL,
    service    TEXT,
    scanned_at INTEGER NOT NULL,
    PRIMARY KEY (mac, port, proto)
);
CREATE TABLE IF NOT EXISTS actions (
    ts     INTEGER NOT NULL,
    action TEXT NOT NULL,
    target TEXT,
    detail TEXT
);
`,
	// 2: finds one device's events without reading the whole table. A device
	// that floods events must not slow every lookup of every other device.
	`CREATE INDEX IF NOT EXISTS events_mac_ts ON events (mac, ts)`,
	// 3: finds recent events of one type without reading every event in the
	// window. A flood of one type must not slow a search for a rare one.
	`CREATE INDEX IF NOT EXISTS events_type_ts ON events (type, ts)`,
}

// Store is an open Netwatch database. Create one with Open and release it
// with Close.
type Store struct {
	db              *sql.DB
	clk             clock.Clock
	pruneBatch      int
	pruneMaxBatches int
	// afterDeviceRow, when set, runs inside GetDevice between reading the
	// device and reading its ports. It is nil outside tests, which use it to
	// act at that instant.
	afterDeviceRow func()
}

type options struct {
	busyTimeout time.Duration
	migrations  []string
	pruneBatch  int
	// pruneMaxBatches caps the batches Prune runs per table in one call.
	pruneMaxBatches int
	jitter          func(time.Duration) time.Duration
}

func defaultOptions() options {
	return options{
		busyTimeout:     defaultBusyTimeout,
		migrations:      migrations,
		pruneBatch:      defaultPruneBatch,
		pruneMaxBatches: defaultPruneMaxBatches,
		jitter:          randomUpTo,
	}
}

// Retry bounds for Open. Switching a new file to WAL does not wait on the busy
// timeout: when two processes create the database at the same instant, one
// gets SQLITE_BUSY at once. That clears as soon as the other finishes: in
// testing every collision succeeded on the second attempt.
//
// A BUSY that comes back only after the full busy timeout is retried as well,
// so against a writer that never lets go Open gives up after at most
// maxOpenAttempts busy timeouts, or when ctx ends if that is sooner.
const (
	maxOpenAttempts  = 3
	firstRetryWait   = 10 * time.Millisecond
	maxRetryWait     = time.Second
	retryWaitFactor  = 2
	retryJitterShare = 2 // jitter is up to half of the base wait
)

// retryBusy runs fn until it succeeds, fails with something other than
// ErrBusy, runs out of attempts, or the context ends. Waits grow
// exponentially with jitter and are capped.
func retryBusy(ctx context.Context, clk clock.Clock, opts options, fn func() error) error {
	base := firstRetryWait
	var err error
	for attempt := 1; ; attempt++ {
		if err = fn(); err == nil || !errors.Is(err, ErrBusy) || attempt == maxOpenAttempts {
			return err
		}
		wait := min(base+opts.jitter(base/retryJitterShare), maxRetryWait)
		if waitErr := clk.Wait(ctx, wait); waitErr != nil {
			return fmt.Errorf("%w (last attempt: %w)", waitErr, err)
		}
		base = min(base*retryWaitFactor, maxRetryWait)
	}
}

// randomUpTo returns a random duration in [0, limit].
func randomUpTo(limit time.Duration) time.Duration {
	if limit <= 0 {
		return 0
	}
	return rand.N(limit + 1) // #nosec G404 -- retry jitter, not a security decision.
}

// Open opens the database at path, creating it if needed, and brings its
// schema up to date. clk supplies the time recorded against each migration and
// the waits between retries. It must not be nil: Open rejects a nil interface,
// and a nil pointer inside one is a programming error that panics on first use.
//
// The connection always uses WAL, a busy timeout and foreign keys, and write
// transactions take their lock when they begin. Open is safe to call from the
// collector and the server at the same moment: a collision while creating a
// new file is retried a bounded number of times. If another process holds the
// write lock throughout, Open returns ErrBusy after at most three busy
// timeouts.
//
// Open stops when ctx ends, with one exception. The driver sets up each new
// connection without a context, so if another process holds an exclusive lock
// on a database that is not yet in WAL mode, Open can block for up to the busy
// timeout (10 seconds) before it notices ctx.
func Open(ctx context.Context, path string, clk clock.Clock) (*Store, error) {
	return open(ctx, path, clk, defaultOptions())
}

func open(ctx context.Context, path string, clk clock.Clock, opts options) (*Store, error) {
	if clk == nil {
		return nil, errors.New("open store: a clock is required")
	}
	if err := validatePath(path); err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	if err := ensureFile(path); err != nil {
		// The os error already names the path.
		return nil, fmt.Errorf("open store: %w", err)
	}

	// The DSN is built here and nowhere else, from a path already checked to
	// contain nothing SQLite would read as URI syntax. The driver applies
	// busy_timeout before the other pragmas whatever their order here, so
	// switching a new file to WAL waits for a concurrent opener.
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(%d)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate",
		path, opts.busyTimeout.Milliseconds())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open store %q: %w", path, err)
	}
	db.SetMaxOpenConns(maxOpenConns)
	db.SetMaxIdleConns(maxOpenConns)

	s := &Store{db: db, clk: clk, pruneBatch: opts.pruneBatch, pruneMaxBatches: opts.pruneMaxBatches}
	// Each attempt is self-contained: a connection whose setup failed is
	// discarded by the driver, and migrate re-reads the version inside its own
	// transaction, so a retry can never apply a migration twice.
	err = retryBusy(ctx, clk, opts, func() error {
		return classify(s.prepare(ctx, opts.migrations))
	})
	if err != nil {
		// The setup error is the one worth reporting.
		_ = db.Close()
		return nil, fmt.Errorf("open store %q: %w", path, err)
	}
	return s, nil
}

// classify marks an error caused by another process's lock with ErrBusy, so
// callers can tell "try again" from "broken".
func classify(err error) error {
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		// The low byte is the primary code; the rest is the extended code.
		if primary := coded.Code() & 0xff; primary == sqliteBusy || primary == sqliteLocked {
			return fmt.Errorf("%w: %w", ErrBusy, err)
		}
	}
	return err
}

// validatePath refuses anything SQLite could read as more than a file name.
// internal/config applies the same rule; the store does not rely on that.
func validatePath(path string) error {
	if strings.TrimSpace(path) == "" {
		return ErrInvalidPath
	}
	for i := 0; i < len(path); i++ {
		if path[i] < ' ' || path[i] == 0x7f {
			return ErrInvalidPath
		}
	}
	if strings.ContainsAny(path, "?#%") || strings.HasPrefix(path, "file:") || strings.Contains(path, ":memory:") {
		return ErrInvalidPath
	}
	// After "file:" a leading "//" would be read as a URI authority, so SQLite
	// and the operating system could disagree about which file is meant.
	if strings.HasPrefix(path, "//") {
		return ErrInvalidPath
	}
	return nil
}

// ensureFile makes sure the database is a regular file that only its owner
// can read, creating it if it does not exist. Without this SQLite would create
// it with the process umask, and a database made by the prototype would keep
// the world-readable mode it was created with.
//
// A symbolic link is refused: anyone able to write the data directory could
// otherwise point the audit log and rate-limit state somewhere else.
func ensureFile(path string) (err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, dbFileMode) // #nosec G304 -- the path is the operator's validated configuration, not request input.
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}()
	if err := tighten(f); err != nil {
		return err
	}
	// Sidecars left by an earlier process keep their old mode until fixed.
	for _, suffix := range []string{"-wal", "-shm"} {
		side, err := os.OpenFile(path+suffix, os.O_RDWR|syscall.O_NOFOLLOW, 0) // #nosec G304 -- derived from the validated database path.
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		tightenErr := tighten(side)
		if closeErr := side.Close(); tightenErr == nil {
			tightenErr = closeErr
		}
		if tightenErr != nil {
			return tightenErr
		}
	}
	return nil
}

// tighten requires f to be a regular file and sets its mode to owner-only.
func tighten(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", f.Name())
	}
	if info.Mode().Perm() == dbFileMode {
		return nil
	}
	return f.Chmod(dbFileMode)
}

// prepare checks the connection really is in WAL mode and applies migrations.
func (s *Store) prepare(ctx context.Context, ms []string) error {
	var mode string
	if err := s.db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
		return fmt.Errorf("check journal mode: %w", err)
	}
	if mode != "wal" {
		return fmt.Errorf("journal mode is %q, want wal", mode)
	}
	return s.migrate(ctx, ms)
}

// migrate applies every pending migration in one transaction, so a crash or a
// failure leaves the schema exactly as it was. The transaction takes the write
// lock when it begins, so two processes starting together cannot both apply
// the same migration: the second waits, then finds nothing to do.
func (s *Store) migrate(ctx context.Context, ms []string) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration: %w", err)
	}
	defer func() {
		if err != nil {
			// The migration error is the one worth reporting.
			_ = tx.Rollback()
		}
	}()

	if _, err = tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS schema_version (
    version    INTEGER PRIMARY KEY,
    applied_at INTEGER NOT NULL
)`); err != nil {
		return fmt.Errorf("create schema_version: %w", err)
	}

	var current, applied int
	if err = tx.QueryRowContext(ctx,
		`SELECT coalesce(max(version), 0), count(*) FROM schema_version`).Scan(&current, &applied); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	// version is the primary key, so 1..n without gaps means count equals max.
	if applied != current {
		return fmt.Errorf("%w: highest version is %d but %d migration(s) are recorded", ErrSchemaCorrupt, current, applied)
	}
	if current > len(ms) {
		return fmt.Errorf("%w: database is at version %d, this binary knows %d", ErrSchemaTooNew, current, len(ms))
	}

	for version := current + 1; version <= len(ms); version++ {
		if _, err = tx.ExecContext(ctx, ms[version-1]); err != nil {
			return fmt.Errorf("apply migration %d: %w", version, err)
		}
		if _, err = tx.ExecContext(ctx,
			`INSERT INTO schema_version (version, applied_at) VALUES (?, ?)`, version, s.clk.Now().Unix()); err != nil {
			return fmt.Errorf("record migration %d: %w", version, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit migrations: %w", err)
	}
	return nil
}

// SchemaVersion returns the version of the schema in the database.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var version int
	if err := s.db.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM schema_version`).Scan(&version); err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return version, nil
}

// Close releases the database. It is safe to call more than once. It does not
// wait for or interrupt work in flight, so shutdown must stop every user of
// the store first and close it last.
func (s *Store) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("close store: %w", err)
	}
	return nil
}
