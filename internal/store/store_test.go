package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/michaeldoye/netwatch/internal/clock"
)

// prototypeSchema is the schema reference/netwatch_mcp.py creates, verbatim.
// A database made by the prototype has these tables and no schema_version.
const prototypeSchema = `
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
`

var fixedTime = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

// fixedClock returns a clock that reads fixedTime and never blocks.
func fixedClock() *clock.Fake { return clock.NewFake(fixedTime) }

// scriptedClock is a clock whose behaviour a test supplies. A function left
// nil behaves like the fixed clock: the time is fixedTime and a wait returns
// at once.
type scriptedClock struct {
	now  func() time.Time
	wait func(context.Context, time.Duration) error
}

func (c scriptedClock) Now() time.Time {
	if c.now == nil {
		return fixedTime
	}
	return c.now()
}

func (c scriptedClock) Wait(ctx context.Context, d time.Duration) error {
	if c.wait == nil {
		return ctx.Err()
	}
	return c.wait(ctx, d)
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func dbPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "netwatch.db")
}

func mustOpen(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(testCtx(t), path, fixedClock())
	if err != nil {
		t.Fatalf("Open(%q): unexpected error: %v", path, err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

// names returns the names of schema objects of one type, sorted.
func names(t *testing.T, s *Store, kind string) []string {
	t.Helper()
	rows, err := s.db.QueryContext(testCtx(t),
		`SELECT name FROM sqlite_master WHERE type = ? AND name NOT LIKE 'sqlite_%' ORDER BY name`, kind)
	if err != nil {
		t.Fatalf("list %s: %v", kind, err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor in a test helper.
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatalf("scan %s name: %v", kind, err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list %s: %v", kind, err)
	}
	return out
}

func TestOpenCreatesSchema(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))

	wantTables := []string{"actions", "checks", "devices", "dns_queries", "events", "ports", "schema_version"}
	if got := names(t, s, "table"); !slices.Equal(got, wantTables) {
		t.Errorf("tables = %v, want %v", got, wantTables)
	}
	wantIndexes := []string{"checks_ts", "dns_ts", "events_mac_ts", "events_ts", "events_type_ts"}
	if got := names(t, s, "index"); !slices.Equal(got, wantIndexes) {
		t.Errorf("indexes = %v, want %v", got, wantIndexes)
	}

	version, err := s.SchemaVersion(testCtx(t))
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if version != len(migrations) || version < 1 {
		t.Errorf("SchemaVersion = %d, want %d", version, len(migrations))
	}
}

// The prototype's columns are the contract between collector and server.
func TestSchemaMatchesPrototype(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)

	proto, err := sql.Open("sqlite", "file:"+dbPath(t))
	if err != nil {
		t.Fatalf("open prototype database: %v", err)
	}
	defer proto.Close() //nolint:errcheck // test database.
	if _, err := proto.ExecContext(ctx, prototypeSchema); err != nil {
		t.Fatalf("create prototype schema: %v", err)
	}
	s := mustOpen(t, dbPath(t))

	columns := func(db *sql.DB, table string) []string {
		rows, err := db.QueryContext(ctx,
			`SELECT name || ' ' || type || ' notnull=' || "notnull" || ' pk=' || pk || ' default=' || coalesce(dflt_value, '')
			   FROM pragma_table_info(?) ORDER BY cid`, table)
		if err != nil {
			t.Fatalf("table_info(%s): %v", table, err)
		}
		defer rows.Close() //nolint:errcheck // read-only cursor.
		var out []string
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				t.Fatalf("scan column of %s: %v", table, err)
			}
			out = append(out, c)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("table_info(%s): %v", table, err)
		}
		return out
	}
	for _, table := range []string{"devices", "events", "checks", "dns_queries", "ports", "actions"} {
		want, got := columns(proto, table), columns(s.db, table)
		if len(want) == 0 {
			t.Fatalf("prototype table %s has no columns: the fixture is broken", table)
		}
		if !slices.Equal(got, want) {
			t.Errorf("table %s columns:\n got %v\nwant %v", table, got, want)
		}
	}
}

// Every pooled connection must carry the pragmas, not only the first.
func TestPragmasOnEveryConnection(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	s := mustOpen(t, dbPath(t))

	var conns []*sql.Conn
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	for i := range maxOpenConns {
		c, err := s.db.Conn(ctx)
		if err != nil {
			t.Fatalf("connection %d: %v", i, err)
		}
		conns = append(conns, c)

		var mode string
		if err := c.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
			t.Fatalf("connection %d: journal_mode: %v", i, err)
		}
		if mode != "wal" {
			t.Errorf("connection %d: journal_mode = %q, want wal", i, mode)
		}
		var busy int64
		if err := c.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&busy); err != nil {
			t.Fatalf("connection %d: busy_timeout: %v", i, err)
		}
		if want := defaultBusyTimeout.Milliseconds(); busy != want {
			t.Errorf("connection %d: busy_timeout = %d ms, want %d", i, busy, want)
		}
		var fk int
		if err := c.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
			t.Fatalf("connection %d: foreign_keys: %v", i, err)
		}
		if fk != 1 {
			t.Errorf("connection %d: foreign_keys = %d, want 1", i, fk)
		}
	}
}

func TestOpenTwiceKeepsDataAndVersion(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	path := dbPath(t)

	first, err := Open(ctx, path, fixedClock())
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if _, err := first.db.ExecContext(ctx,
		`INSERT INTO devices (mac, first_seen, last_seen) VALUES (?, ?, ?)`, "aa:bb:cc:dd:ee:ff", 1, 2); err != nil {
		t.Fatalf("insert device: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}

	second := mustOpen(t, path)
	var devices, versions int
	if err := second.db.QueryRowContext(ctx, `SELECT count(*) FROM devices`).Scan(&devices); err != nil {
		t.Fatalf("count devices: %v", err)
	}
	if devices != 1 {
		t.Errorf("devices after reopening = %d, want 1", devices)
	}
	if err := second.db.QueryRowContext(ctx, `SELECT count(*) FROM schema_version`).Scan(&versions); err != nil {
		t.Fatalf("count schema_version: %v", err)
	}
	if versions != len(migrations) {
		t.Errorf("schema_version rows after reopening = %d, want %d: a migration ran twice", versions, len(migrations))
	}
}

func TestMigrationRecordsInjectedTime(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	var appliedAt int64
	if err := s.db.QueryRowContext(testCtx(t),
		`SELECT applied_at FROM schema_version WHERE version = 1`).Scan(&appliedAt); err != nil {
		t.Fatalf("read applied_at: %v", err)
	}
	if want := fixedTime.Unix(); appliedAt != want {
		t.Errorf("applied_at = %d, want the injected clock's %d", appliedAt, want)
	}
}

// A database created by the Python prototype has the tables but no
// schema_version. It must be adopted with its data intact.
func TestAdoptsPrototypeDatabase(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	path := dbPath(t)

	proto, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open prototype database: %v", err)
	}
	if _, err := proto.ExecContext(ctx, prototypeSchema); err != nil {
		t.Fatalf("create prototype schema: %v", err)
	}
	if _, err := proto.ExecContext(ctx,
		`INSERT INTO events (ts, type, mac, detail) VALUES (?, ?, ?, ?)`, 100, "new_device", "aa:bb:cc:dd:ee:ff", "x"); err != nil {
		t.Fatalf("insert prototype event: %v", err)
	}
	if err := proto.Close(); err != nil {
		t.Fatalf("close prototype database: %v", err)
	}

	s := mustOpen(t, path)
	version, err := s.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if version != len(migrations) {
		t.Errorf("SchemaVersion = %d, want %d", version, len(migrations))
	}
	var detail string
	if err := s.db.QueryRowContext(ctx, `SELECT detail FROM events WHERE ts = 100`).Scan(&detail); err != nil {
		t.Fatalf("read prototype event: %v", err)
	}
	if detail != "x" {
		t.Errorf("prototype event detail = %q, want %q", detail, "x")
	}
}

func openAt(t *testing.T, path string, ms []string) (*Store, error) {
	t.Helper()
	opts := defaultOptions()
	opts.migrations = ms
	return open(testCtx(t), path, fixedClock(), opts)
}

func TestMigratesFromPreviousVersion(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	path := dbPath(t)

	old, err := openAt(t, path, migrations)
	if err != nil {
		t.Fatalf("open at the current version: %v", err)
	}
	if _, err := old.db.ExecContext(ctx,
		`INSERT INTO devices (mac, first_seen, last_seen) VALUES (?, ?, ?)`, "aa:bb:cc:dd:ee:ff", 1, 2); err != nil {
		t.Fatalf("insert device: %v", err)
	}
	if err := old.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	next := append(slices.Clone(migrations), `ALTER TABLE devices ADD COLUMN note TEXT`)
	upgraded, err := openAt(t, path, next)
	if err != nil {
		t.Fatalf("open with one more migration: %v", err)
	}
	defer upgraded.Close() //nolint:errcheck // test database.

	version, err := upgraded.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if version != len(next) {
		t.Errorf("SchemaVersion = %d, want %d", version, len(next))
	}
	var mac string
	var note sql.NullString
	if err := upgraded.db.QueryRowContext(ctx, `SELECT mac, note FROM devices`).Scan(&mac, &note); err != nil {
		t.Fatalf("read migrated device: %v", err)
	}
	if mac != "aa:bb:cc:dd:ee:ff" || note.Valid {
		t.Errorf("migrated device = (%q, %v), want the old row with a NULL note", mac, note)
	}
}

// A migration that fails part-way must leave nothing behind: the process can
// be killed at any instant.
func TestFailedMigrationRollsBack(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	path := dbPath(t)

	broken := append(slices.Clone(migrations),
		`CREATE TABLE half_done (a INTEGER); INSERT INTO no_such_table VALUES (1)`)
	if s, err := openAt(t, path, broken); err == nil {
		_ = s.Close()
		t.Fatal("open with a failing migration: want an error, got nil")
	}

	s := mustOpen(t, path)
	version, err := s.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if version != len(migrations) {
		t.Errorf("SchemaVersion after a failed migration = %d, want %d", version, len(migrations))
	}
	if slices.Contains(names(t, s, "table"), "half_done") {
		t.Error("table half_done survived a failed migration: the migration was not atomic")
	}
}

func TestRefusesNewerSchema(t *testing.T) {
	t.Parallel()
	path := dbPath(t)

	newer := append(slices.Clone(migrations), `CREATE TABLE from_the_future (a INTEGER)`)
	s, err := openAt(t, path, newer)
	if err != nil {
		t.Fatalf("open with a newer schema: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	old, err := Open(testCtx(t), path, fixedClock())
	if err == nil {
		_ = old.Close()
		t.Fatal("Open on a database newer than the binary: want an error, got nil")
	}
	if !errors.Is(err, ErrSchemaTooNew) {
		t.Errorf("Open error = %v, want ErrSchemaTooNew", err)
	}
}

// The collector and the server may start at the same moment on a new file.
func TestConcurrentFirstOpen(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	path := dbPath(t)

	const openers = 4
	stores := make([]*Store, openers)
	errs := make([]error, openers)
	var wg sync.WaitGroup
	for i := range openers {
		wg.Go(func() {
			stores[i], errs[i] = Open(ctx, path, fixedClock())
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("opener %d: %v", i, err)
		}
		defer stores[i].Close() //nolint:errcheck // test database.
	}

	var rows int
	if err := stores[0].db.QueryRowContext(ctx, `SELECT count(*) FROM schema_version`).Scan(&rows); err != nil {
		t.Fatalf("count schema_version: %v", err)
	}
	if rows != len(migrations) {
		t.Errorf("schema_version rows = %d, want %d: concurrent openers applied a migration twice", rows, len(migrations))
	}
}

// Write transactions take the write lock when they begin, so two writers
// cannot both read and then deadlock on upgrade.
func TestWriteTransactionsLockImmediately(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	path := dbPath(t)

	s, err := open(ctx, path, fixedClock(), quickOptions())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close() //nolint:errcheck // test database.

	holder, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin the first transaction: %v", err)
	}
	defer holder.Rollback() //nolint:errcheck // released at the end of the test.

	second, err := s.db.BeginTx(ctx, nil)
	if err == nil {
		_ = second.Rollback()
		t.Fatal("a second write transaction began while the first held the lock: transactions are not BEGIN IMMEDIATE")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "busy") && !strings.Contains(strings.ToLower(err.Error()), "locked") {
		t.Errorf("second BeginTx error = %v, want a busy or locked error", err)
	}
}

func TestOpenRejectsUnsafePaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tests := []struct {
		name string
		path string
	}{
		{"empty", ""},
		{"blank", "   "},
		{"DSN parameters", filepath.Join(dir, "a.db?_pragma=journal_mode(OFF)")},
		{"fragment", filepath.Join(dir, "a#b.db")},
		{"percent escape", filepath.Join(dir, "a%00b.db")},
		{"file URI", "file:" + filepath.Join(dir, "a.db")},
		{"in-memory", ":memory:"},
		{"NUL byte", filepath.Join(dir, "a\x00b.db")},
		{"newline", filepath.Join(dir, "a\nb.db")},
		{"DEL byte", filepath.Join(dir, "a\x7fb.db")},
		{"embedded in-memory marker", filepath.Join(dir, "x:memory:y.db")},
		{"leading double slash", "/" + filepath.Join(dir, "a.db")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, err := Open(testCtx(t), tt.path, fixedClock())
			if err == nil {
				_ = s.Close()
				t.Fatalf("Open(%q): want an error, got nil", tt.path)
			}
			if !errors.Is(err, ErrInvalidPath) {
				t.Errorf("Open(%q) error = %v, want ErrInvalidPath", tt.path, err)
			}
		})
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read temp dir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("rejected paths left %d file(s) behind, want none", len(entries))
	}
}

func TestOpenFailsCleanly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	notADB := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(notADB, []byte(strings.Repeat("this is not a database\n", 100)), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	tests := []struct {
		name string
		path string
	}{
		{"path is a directory", dir},
		{"parent directory does not exist", filepath.Join(dir, "missing", "netwatch.db")},
		{"file is not a database", notADB},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, err := Open(testCtx(t), tt.path, fixedClock())
			if err == nil {
				_ = s.Close()
				t.Fatalf("Open(%q): want an error, got nil", tt.path)
			}
		})
	}
}

func TestOpenRequiresClock(t *testing.T) {
	t.Parallel()
	s, err := Open(testCtx(t), dbPath(t), nil)
	if err == nil {
		_ = s.Close()
		t.Fatal("Open with a nil clock: want an error, got nil")
	}
}

func TestOpenHonoursCancelledContext(t *testing.T) {
	t.Parallel()
	path := dbPath(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	s, err := Open(ctx, path, fixedClock())
	if err == nil {
		_ = s.Close()
		t.Fatal("Open with a cancelled context: want an error, got nil")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Open error = %v, want context.Canceled", err)
	}
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("a cancelled Open left a file behind (stat error: %v)", statErr)
	}
}

// The database holds the network inventory and DNS history.
func TestNewDatabaseIsOwnerOnly(t *testing.T) {
	t.Parallel()
	path := dbPath(t)
	s := mustOpen(t, path)
	if _, err := s.db.ExecContext(testCtx(t),
		`INSERT INTO devices (mac, first_seen, last_seen) VALUES (?, ?, ?)`, "aa:bb:cc:dd:ee:ff", 1, 2); err != nil {
		t.Fatalf("insert device: %v", err)
	}
	matches, err := filepath.Glob(path + "*")
	if err != nil || len(matches) == 0 {
		t.Fatalf("glob database files: %v (found %d)", err, len(matches))
	}
	for _, f := range matches {
		info, err := os.Stat(f)
		if err != nil {
			t.Fatalf("stat %s: %v", f, err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("%s has mode %o, want 600", filepath.Base(f), perm)
		}
	}
}

func TestCloseIsIdempotentAndFinal(t *testing.T) {
	t.Parallel()
	s, err := Open(testCtx(t), dbPath(t), fixedClock())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Errorf("second Close: %v, want nil", err)
	}
	if _, err := s.SchemaVersion(testCtx(t)); err == nil {
		t.Error("SchemaVersion after Close: want an error, got nil")
	}
}

// modes returns the permission bits of the database file and its sidecars.
func modes(t *testing.T, path string) map[string]os.FileMode {
	t.Helper()
	matches, err := filepath.Glob(path + "*")
	if err != nil {
		t.Fatalf("glob database files: %v", err)
	}
	out := make(map[string]os.FileMode, len(matches))
	for _, f := range matches {
		info, err := os.Stat(f)
		if err != nil {
			t.Fatalf("stat %s: %v", f, err)
		}
		out[filepath.Base(f)] = info.Mode().Perm()
	}
	return out
}

// A database the prototype created is world-readable. Adopting it must also
// lock it down, sidecars included.
func TestExistingLooseDatabaseIsTightened(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	path := dbPath(t)

	proto, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatalf("open prototype database: %v", err)
	}
	if _, err := proto.ExecContext(ctx, prototypeSchema); err != nil {
		t.Fatalf("create prototype schema: %v", err)
	}
	if err := proto.Close(); err != nil {
		t.Fatalf("close prototype database: %v", err)
	}
	// Leave loose files behind, as a crashed prototype would: the main file
	// keeps its contents, and the sidecars are created empty if absent.
	for _, f := range []string{path, path + "-wal", path + "-shm"} {
		h, err := os.OpenFile(f, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // fixture path under t.TempDir.
		if err != nil {
			t.Fatalf("create %s: %v", f, err)
		}
		if err := h.Chmod(0o666); err != nil {
			t.Fatalf("chmod %s: %v", f, err)
		}
		if err := h.Close(); err != nil {
			t.Fatalf("close %s: %v", f, err)
		}
	}

	s := mustOpen(t, path)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO devices (mac, first_seen, last_seen) VALUES (?, ?, ?)`, "aa:bb:cc:dd:ee:ff", 1, 2); err != nil {
		t.Fatalf("insert device: %v", err)
	}
	got := modes(t, path)
	if len(got) == 0 {
		t.Fatal("no database files found")
	}
	for name, perm := range got {
		if perm != 0o600 {
			t.Errorf("%s has mode %o after Open, want 600", name, perm)
		}
	}
}

// A symlink in the data directory must not redirect the audit log elsewhere.
func TestOpenRefusesSymlink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "elsewhere.db")
	link := filepath.Join(dir, "netwatch.db")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	s, err := Open(testCtx(t), link, fixedClock())
	if err == nil {
		_ = s.Close()
		t.Fatal("Open through a symlink: want an error, got nil")
	}
	if _, statErr := os.Stat(target); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("Open through a symlink created the target (stat error: %v)", statErr)
	}
}

// Another process holding the write lock for longer than the busy timeout
// gives a clear error and no partial schema.
func TestOpenWhileLockedFailsCleanly(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	path := dbPath(t)

	other, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_txlock=immediate")
	if err != nil {
		t.Fatalf("open the other process's handle: %v", err)
	}
	defer other.Close() //nolint:errcheck // test database.
	holder, err := other.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("take the write lock: %v", err)
	}

	s, err := open(ctx, path, fixedClock(), quickOptions())
	if err == nil {
		_ = s.Close()
		t.Fatal("open while another process holds the write lock: want an error, got nil")
	}
	if !errors.Is(err, ErrBusy) {
		t.Errorf("open error = %v, want ErrBusy", err)
	}

	if err := holder.Rollback(); err != nil {
		t.Fatalf("release the write lock: %v", err)
	}
	var tables int
	if err := other.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master`).Scan(&tables); err != nil {
		t.Fatalf("count schema objects: %v", err)
	}
	if tables != 0 {
		t.Errorf("a failed open left %d schema object(s) behind, want none", tables)
	}

	// Once the lock is released the same file opens normally.
	mustOpen(t, path)
}

// Cancellation in the middle of a migration rolls everything back.
func TestCancelDuringMigrationRollsBack(t *testing.T) {
	t.Parallel()
	path := dbPath(t)
	ctx, cancel := context.WithCancel(testCtx(t))
	// The clock is read after the migration's statements ran and before the
	// version row is written: cancelling here is cancelling mid-migration.
	cancelling := scriptedClock{now: func() time.Time {
		cancel()
		return fixedTime
	}}

	s, err := Open(ctx, path, cancelling)
	if err == nil {
		_ = s.Close()
		t.Fatal("Open cancelled mid-migration: want an error, got nil")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Open error = %v, want context.Canceled", err)
	}

	// database/sql rolls a cancelled transaction back on its own goroutine, so
	// the lock can outlive Open's return by a moment. Every real user of the
	// file has a busy timeout; the inspection handle needs one too.
	raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("inspect database: %v", err)
	}
	var objects int
	if err := raw.QueryRowContext(testCtx(t), `SELECT count(*) FROM sqlite_master`).Scan(&objects); err != nil {
		t.Fatalf("count schema objects: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close inspection handle: %v", err)
	}
	if objects != 0 {
		t.Errorf("a cancelled migration left %d schema object(s) behind, want none", objects)
	}

	reopened := mustOpen(t, path)
	version, err := reopened.SchemaVersion(testCtx(t))
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if version != len(migrations) {
		t.Errorf("SchemaVersion after reopening = %d, want %d", version, len(migrations))
	}
}

// schema_version must run 1..n with no gaps, or migrations were skipped.
func TestRefusesGappedSchemaVersion(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	path := dbPath(t)

	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open raw database: %v", err)
	}
	if _, err := raw.ExecContext(ctx,
		`CREATE TABLE schema_version (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL);
		 INSERT INTO schema_version (version, applied_at) VALUES (3, 0)`); err != nil {
		t.Fatalf("write a gapped schema_version: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw database: %v", err)
	}

	three := []string{`CREATE TABLE a (x)`, `CREATE TABLE b (x)`, `CREATE TABLE c (x)`}
	s, err := openAt(t, path, three)
	if err == nil {
		_ = s.Close()
		t.Fatal("open with schema_version {3}: want an error, got nil")
	}
	if !errors.Is(err, ErrSchemaCorrupt) {
		t.Errorf("open error = %v, want ErrSchemaCorrupt", err)
	}
}

func FuzzValidatePath(f *testing.F) {
	for _, seed := range []string{
		"netwatch.db", "/var/lib/netwatch/netwatch.db", "a b/c.db", "", "  ", "//host/x.db",
		":memory:", "file:x.db", "x.db?_pragma=journal_mode(OFF)", "a#b", "a%00b", "a\x00b", "a\nb", "a\x7fb",
		"amp&_pragma=journal_mode(DELETE)/x.db",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, path string) {
		err := validatePath(path)
		if err != nil {
			if !errors.Is(err, ErrInvalidPath) {
				t.Fatalf("validatePath(%q) = %v, want ErrInvalidPath", path, err)
			}
			return
		}
		// An accepted path must be inert inside "file:<path>?<parameters>".
		if strings.TrimSpace(path) == "" {
			t.Fatalf("validatePath accepted a blank path %q", path)
		}
		if strings.ContainsAny(path, "?#%") || strings.HasPrefix(path, "file:") ||
			strings.HasPrefix(path, "//") || strings.Contains(path, ":memory:") {
			t.Fatalf("validatePath accepted %q, which SQLite could read as URI syntax", path)
		}
		for i := 0; i < len(path); i++ {
			if path[i] < ' ' || path[i] == 0x7f {
				t.Fatalf("validatePath accepted control byte 0x%02x in %q", path[i], path)
			}
		}
	})
}

// quickOptions gives up on a lock quickly.
func quickOptions() options {
	opts := defaultOptions()
	opts.busyTimeout = 20 * time.Millisecond
	return opts
}

func TestRetryBusy(t *testing.T) {
	t.Parallel()
	busy := fmt.Errorf("%w: locked", ErrBusy)
	broken := errors.New("disk on fire")

	tests := []struct {
		name      string
		failures  int   // how many times fn fails before succeeding
		failWith  error // the error fn fails with
		wantCalls int
		wantWaits int
		wantErr   error
	}{
		{"succeeds first time", 0, busy, 1, 0, nil},
		{"succeeds after one busy", 1, busy, 2, 1, nil},
		{"succeeds on the last attempt", maxOpenAttempts - 1, busy, maxOpenAttempts, maxOpenAttempts - 1, nil},
		{"gives up after the last attempt", maxOpenAttempts, busy, maxOpenAttempts, maxOpenAttempts - 1, ErrBusy},
		{"does not retry other errors", 1, broken, 1, 0, broken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			clk := fixedClock()
			opts := defaultOptions()
			opts.jitter = func(limit time.Duration) time.Duration { return limit }

			calls := 0
			err := retryBusy(context.Background(), clk, opts, func() error {
				calls++
				if calls <= tt.failures {
					return tt.failWith
				}
				return nil
			})
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("retryBusy error = %v, want %v", err, tt.wantErr)
			}
			if calls != tt.wantCalls {
				t.Errorf("fn called %d time(s), want %d", calls, tt.wantCalls)
			}
			waits := clk.Waits()
			if len(waits) != tt.wantWaits {
				t.Fatalf("waited %d time(s), want %d", len(waits), tt.wantWaits)
			}
			for i, d := range waits {
				if d <= 0 || d > maxRetryWait {
					t.Errorf("wait %d = %v, want within (0, %v]", i, d, maxRetryWait)
				}
				if i > 0 && d < waits[i-1] {
					t.Errorf("wait %d = %v is shorter than the one before (%v): backoff must not shrink", i, d, waits[i-1])
				}
			}
		})
	}
}

func TestRetryBusyStopsWhenContextEnds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// clk builds the clock; cancel ends the context retryBusy runs under.
		clk func(cancel context.CancelFunc) clock.Clock
		// cancelFirst ends the context before retryBusy is called.
		cancelFirst bool
	}{
		{
			name:        "already ended before the first attempt",
			clk:         func(context.CancelFunc) clock.Clock { return fixedClock() },
			cancelFirst: true,
		},
		{
			name: "ends during the backoff",
			clk: func(cancel context.CancelFunc) clock.Clock {
				return scriptedClock{wait: func(ctx context.Context, _ time.Duration) error {
					cancel()
					return ctx.Err()
				}}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			clk := tt.clk(cancel)
			if tt.cancelFirst {
				cancel()
			}

			calls := 0
			err := retryBusy(ctx, clk, defaultOptions(), func() error {
				calls++
				return fmt.Errorf("%w: locked", ErrBusy)
			})
			if !errors.Is(err, context.Canceled) {
				t.Errorf("retryBusy error = %v, want it to wrap context.Canceled", err)
			}
			if !errors.Is(err, ErrBusy) {
				t.Errorf("retryBusy error = %v, want it to keep the last attempt's ErrBusy", err)
			}
			if calls != 1 {
				t.Errorf("fn called %d time(s) after the context ended, want 1", calls)
			}
		})
	}
}

// A deadline shorter than the busy timeout wins while another process holds
// the write lock.
func TestOpenStopsAtDeadlineWhileLocked(t *testing.T) {
	t.Parallel()
	path := dbPath(t)
	mustOpen(t, path) // an existing WAL database

	other, err := sql.Open("sqlite", "file:"+path+"?_txlock=immediate")
	if err != nil {
		t.Fatalf("open the other process's handle: %v", err)
	}
	defer other.Close() //nolint:errcheck // test database.
	holder, err := other.BeginTx(testCtx(t), nil)
	if err != nil {
		t.Fatalf("take the write lock: %v", err)
	}
	defer holder.Rollback() //nolint:errcheck // released at the end of the test.

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	begun := time.Now()
	// The real clock: this is the test that proves Open's retry wait is wired
	// to the caller's context end to end.
	s, err := Open(ctx, path, clock.System{})
	elapsed := time.Since(begun)
	if err == nil {
		_ = s.Close()
		t.Fatal("Open while locked with a short deadline: want an error, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Open error = %v, want context.DeadlineExceeded", err)
	}
	if limit := defaultBusyTimeout / 2; elapsed > limit {
		t.Errorf("Open took %v, want it to stop near the 100ms deadline (well under %v)", elapsed, limit)
	}
}

const helperReady = "ready\n"

// TestHelperOpen is not a test. TestConcurrentFirstOpenAcrossProcesses runs
// this binary again with NETWATCH_STORE_HELPER_PATH set, so that real,
// separate processes race to create the same database.
func TestHelperOpen(t *testing.T) {
	path := os.Getenv("NETWATCH_STORE_HELPER_PATH")
	if path == "" {
		return
	}
	// Tell the parent this process is up, then wait for it to close stdin, so
	// every helper calls Open at the same moment.
	if _, err := os.Stderr.WriteString(helperReady); err != nil {
		t.Fatalf("helper: report ready: %v", err)
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatalf("helper: wait for the start signal: %v", err)
	}
	s, err := Open(testCtx(t), path, fixedClock())
	if err != nil {
		t.Fatalf("helper Open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("helper Close: %v", err)
	}
}

// Switching a new file to WAL does not wait on the busy timeout, so two
// processes starting together collide unless Open retries.
func TestConcurrentFirstOpenAcrossProcesses(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	const rounds, processes = 5, 3
	for round := range rounds {
		path := filepath.Join(t.TempDir(), "netwatch.db")
		cmds := make([]*exec.Cmd, processes)
		outputs := make([]*strings.Builder, processes)
		stdouts := make([]*strings.Builder, processes)
		ready := make([]io.Reader, processes)
		starters := make([]io.WriteCloser, processes)
		for i := range cmds {
			cmd := exec.CommandContext(testCtx(t), exe, "-test.run=^TestHelperOpen$", "-test.count=1") //nolint:gosec // re-runs this test binary with fixed arguments.
			cmd.Env = append(os.Environ(), "NETWATCH_STORE_HELPER_PATH="+path)
			outputs[i] = &strings.Builder{}
			// go test reports failures on stdout. It gets its own buffer: the
			// stderr buffer below is written by another goroutine.
			stdouts[i] = &strings.Builder{}
			cmd.Stdout = stdouts[i]
			stderr, err := cmd.StderrPipe()
			if err != nil {
				t.Fatalf("round %d: stderr pipe for opener %d: %v", round, i, err)
			}
			ready[i] = stderr
			starter, err := cmd.StdinPipe()
			if err != nil {
				t.Fatalf("round %d: stdin pipe for opener %d: %v", round, i, err)
			}
			starters[i] = starter
			cmds[i] = cmd
		}
		for i, cmd := range cmds {
			if err := cmd.Start(); err != nil {
				t.Fatalf("round %d: start opener %d: %v", round, i, err)
			}
		}
		var drained sync.WaitGroup
		for i, r := range ready {
			line := make([]byte, len(helperReady))
			if _, err := io.ReadFull(r, line); err != nil || string(line) != helperReady {
				t.Fatalf("round %d: opener %d did not report ready: %q, %v", round, i, line, err)
			}
			// Keep draining so the helper never blocks on a full pipe.
			drained.Go(func() { _, _ = io.Copy(outputs[i], r) })
		}
		// Every helper is running and blocked on stdin: release them at once.
		for i, starter := range starters {
			if err := starter.Close(); err != nil {
				t.Fatalf("round %d: signal opener %d: %v", round, i, err)
			}
		}
		// The pipes must be read to the end before Wait closes them.
		drained.Wait()
		for i, cmd := range cmds {
			if err := cmd.Wait(); err != nil {
				t.Errorf("round %d: opener %d failed: %v\n%s%s", round, i, err, stdouts[i], outputs[i])
			}
		}
		if t.Failed() {
			return
		}
		s := mustOpen(t, path)
		var rows int
		if err := s.db.QueryRowContext(testCtx(t), `SELECT count(*) FROM schema_version`).Scan(&rows); err != nil {
			t.Fatalf("round %d: count schema_version: %v", round, err)
		}
		if rows != len(migrations) {
			t.Fatalf("round %d: schema_version rows = %d, want %d", round, rows, len(migrations))
		}
	}
}
