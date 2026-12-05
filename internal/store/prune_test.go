package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/michaeldoye/netwatch/internal/clock"
)

const (
	day    = 24 * time.Hour
	daySec = int64(86400)
)

// historyTables are the tables Prune trims, in the order it trims them.
var historyTables = []string{"dns_queries", "events", "checks"}

// Fixed statements per table: tests follow the same rule as the store and
// never build SQL from strings.
var (
	insertRow = map[string]string{
		"events":      `INSERT INTO events (ts, type) VALUES (?, 'new_device')`,
		"checks":      `INSERT INTO checks (ts, target, ok) VALUES (?, 'router', 1)`,
		"dns_queries": `INSERT INTO dns_queries (ts, domain) VALUES (?, 'example.com')`,
		"actions":     `INSERT INTO actions (ts, action) VALUES (?, 'rescan')`,
	}
	selectTimes = map[string]string{
		"events":      `SELECT ts FROM events ORDER BY ts`,
		"checks":      `SELECT ts FROM checks ORDER BY ts`,
		"dns_queries": `SELECT ts FROM dns_queries ORDER BY ts`,
		"actions":     `SELECT ts FROM actions ORDER BY ts`,
	}
)

func addRows(t *testing.T, s *Store, table string, times ...int64) {
	t.Helper()
	query, ok := insertRow[table]
	if !ok {
		t.Fatalf("addRows: no insert statement for table %q", table)
	}
	for _, ts := range times {
		if _, err := s.db.ExecContext(testCtx(t), query, ts); err != nil {
			t.Fatalf("insert into %s: %v", table, err)
		}
	}
}

func rowTimes(t *testing.T, s *Store, table string) []int64 {
	t.Helper()
	query, ok := selectTimes[table]
	if !ok {
		t.Fatalf("rowTimes: no select statement for table %q", table)
	}
	rows, err := s.db.QueryContext(testCtx(t), query)
	if err != nil {
		t.Fatalf("read %s: %v", table, err)
	}
	defer rows.Close() //nolint:errcheck // read-only test query.
	var out []int64
	for rows.Next() {
		var ts int64
		if err := rows.Scan(&ts); err != nil {
			t.Fatalf("scan %s: %v", table, err)
		}
		out = append(out, ts)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read %s: %v", table, err)
	}
	return out
}

// removed returns the number Prune reported for one table.
func removed(t *testing.T, p Pruned, table string) int64 {
	t.Helper()
	switch table {
	case "events":
		return p.Events
	case "checks":
		return p.Checks
	case "dns_queries":
		return p.DNSQueries
	default:
		t.Fatalf("removed: Prune does not report on table %q", table)
		return 0
	}
}

// keepFor returns a retention that keeps every table for d.
func keepFor(d time.Duration) Retention {
	return Retention{Events: d, Checks: d, DNSQueries: d}
}

// openWith opens a store with its own fake clock and the given options.
func openWith(t *testing.T, path string, opts options) (*Store, *clock.Fake) {
	t.Helper()
	clk := fixedClock()
	s, err := open(testCtx(t), path, clk, opts)
	if err != nil {
		t.Fatalf("open(%q): unexpected error: %v", path, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, clk
}

func TestPruneRemovesOnlyOldRows(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	// A different period per table proves each table uses its own cutoff.
	keep := Retention{Events: 90 * day, Checks: 30 * day, DNSQueries: 14 * day}
	cutoffs := map[string]int64{
		"events":      now - 90*daySec,
		"checks":      now - 30*daySec,
		"dns_queries": now - 14*daySec,
	}
	for _, table := range historyTables {
		c := cutoffs[table]
		addRows(t, s, table, c-2*daySec, c-daySec, c-1, c, c+1, now, now+3600)
	}
	// Inventory is not history: old devices and ports stay.
	if _, err := s.db.ExecContext(testCtx(t),
		`INSERT INTO devices (mac, first_seen, last_seen) VALUES ('aa:bb:cc:dd:ee:ff', 0, 0)`); err != nil {
		t.Fatalf("insert device: %v", err)
	}
	if _, err := s.db.ExecContext(testCtx(t),
		`INSERT INTO ports (mac, port, proto, scanned_at) VALUES ('aa:bb:cc:dd:ee:ff', 22, 'tcp', 0)`); err != nil {
		t.Fatalf("insert port: %v", err)
	}

	got, err := s.Prune(testCtx(t), keep)
	if err != nil {
		t.Fatalf("Prune: unexpected error: %v", err)
	}
	for _, table := range historyTables {
		c := cutoffs[table]
		if n := removed(t, got, table); n != 3 {
			t.Errorf("Prune reported %d row(s) removed from %s, want 3", n, table)
		}
		// The row exactly at the cutoff is kept, and so is one from the future.
		want := []int64{c, c + 1, now, now + 3600}
		if left := rowTimes(t, s, table); !slices.Equal(left, want) {
			t.Errorf("%s after Prune holds ts %v, want %v", table, left, want)
		}
	}
	var devices, ports int
	if err := s.db.QueryRowContext(testCtx(t),
		`SELECT (SELECT count(*) FROM devices), (SELECT count(*) FROM ports)`).Scan(&devices, &ports); err != nil {
		t.Fatalf("count inventory: %v", err)
	}
	if devices != 1 || ports != 1 {
		t.Errorf("after Prune there are %d device(s) and %d port(s), want 1 and 1", devices, ports)
	}

	// Pruning again finds nothing: it is idempotent.
	again, err := s.Prune(testCtx(t), keep)
	if err != nil {
		t.Fatalf("second Prune: unexpected error: %v", err)
	}
	if again != (Pruned{}) {
		t.Errorf("second Prune removed %+v, want nothing", again)
	}
}

// The audit table is append-only. No retention period, and no clock, makes
// Prune touch it.
func TestPruneNeverTouchesTheAuditTable(t *testing.T) {
	t.Parallel()
	s, clk := openWith(t, dbPath(t), defaultOptions())
	want := []int64{0, 1, fixedTime.Unix() - 400*daySec, fixedTime.Unix()}
	addRows(t, s, "actions", want...)
	addRows(t, s, "events", 0)

	clk.Advance(10 * 365 * day)
	for range 3 {
		if _, err := s.Prune(testCtx(t), keepFor(MinRetention)); err != nil {
			t.Fatalf("Prune: unexpected error: %v", err)
		}
	}
	if left := rowTimes(t, s, "events"); len(left) != 0 {
		t.Fatalf("events still holds %v: the test did not exercise Prune", left)
	}
	if left := rowTimes(t, s, "actions"); !slices.Equal(left, want) {
		t.Errorf("actions after Prune holds ts %v, want all of %v", left, want)
	}
}

func TestPruneOnEmptyDatabase(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	got, err := s.Prune(testCtx(t), DefaultRetention())
	if err != nil {
		t.Fatalf("Prune on an empty database: unexpected error: %v", err)
	}
	if got != (Pruned{}) {
		t.Errorf("Prune on an empty database removed %+v, want nothing", got)
	}
}

func TestDefaultRetention(t *testing.T) {
	t.Parallel()
	want := Retention{Events: 90 * day, Checks: 30 * day, DNSQueries: 14 * day}
	if got := DefaultRetention(); got != want {
		t.Errorf("DefaultRetention() = %+v, want %+v", got, want)
	}
}

// The cutoff comes from the injected clock, read when Prune runs.
func TestPruneUsesTheClock(t *testing.T) {
	t.Parallel()
	s, clk := openWith(t, dbPath(t), defaultOptions())
	addRows(t, s, "events", fixedTime.Unix())

	if got, err := s.Prune(testCtx(t), keepFor(2*day)); err != nil || got.Events != 0 {
		t.Fatalf("Prune at the row's own time = %+v, %v, want nothing removed", got, err)
	}
	clk.Advance(2*day + time.Second)
	got, err := s.Prune(testCtx(t), keepFor(2*day))
	if err != nil {
		t.Fatalf("Prune after the clock moved: unexpected error: %v", err)
	}
	if got.Events != 1 {
		t.Errorf("Prune after the clock moved past the period removed %d event(s), want 1", got.Events)
	}
}

// One call removes at most MaxPruneStep of history beyond a table's oldest
// row, so a long backlog goes a step at a time.
func TestPruneTakesOneStepPerCall(t *testing.T) {
	t.Parallel()
	step := int64(MaxPruneStep / time.Second)
	cutoff := fixedTime.Unix() - 90*daySec
	oldest := cutoff - 20*daySec

	for _, table := range historyTables {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			s := mustOpen(t, dbPath(t))
			addRows(t, s, table, oldest, oldest+step-1, oldest+step, oldest+2*step, cutoff+1)

			calls := []struct {
				wantRemoved int64
				wantLeft    []int64
			}{
				// The row exactly one step after the oldest is kept.
				{2, []int64{oldest + step, oldest + 2*step, cutoff + 1}},
				{1, []int64{oldest + 2*step, cutoff + 1}},
				// The last step is cut short by the retention period itself.
				{1, []int64{cutoff + 1}},
				{0, []int64{cutoff + 1}},
			}
			for i, call := range calls {
				got, err := s.Prune(testCtx(t), keepFor(90*day))
				if err != nil {
					t.Fatalf("Prune call %d: unexpected error: %v", i+1, err)
				}
				if n := removed(t, got, table); n != call.wantRemoved {
					t.Errorf("Prune call %d removed %d row(s) from %s, want %d", i+1, n, table, call.wantRemoved)
				}
				if left := rowTimes(t, s, table); !slices.Equal(left, call.wantLeft) {
					t.Errorf("%s after Prune call %d holds ts %v, want %v", table, i+1, left, call.wantLeft)
				}
			}
		})
	}
}

// The Pi has no hardware clock and takes its time from the network. A clock
// that leaps a year ahead must not erase all history in one go.
func TestPruneSurvivesAClockThatJumpsAhead(t *testing.T) {
	t.Parallel()
	s, clk := openWith(t, dbPath(t), defaultOptions())
	now := fixedTime.Unix()
	recent := []int64{now - 30*daySec, now - 20*daySec, now - 10*daySec, now - daySec, now}
	for _, table := range historyTables {
		addRows(t, s, table, recent...)
	}

	clk.Advance(366 * day)
	got, err := s.Prune(testCtx(t), keepFor(MinRetention))
	if err != nil {
		t.Fatalf("Prune after the clock jumped: unexpected error: %v", err)
	}
	if want := (Pruned{Events: 1, Checks: 1, DNSQueries: 1}); got != want {
		t.Errorf("Prune after a one-year clock jump removed %+v, want only the oldest step %+v", got, want)
	}
	for _, table := range historyTables {
		if left := rowTimes(t, s, table); !slices.Equal(left, recent[1:]) {
			t.Errorf("%s after the jump holds ts %v, want %v", table, left, recent[1:])
		}
	}
}

// The ts columns have integer affinity only, so a database adopted from
// elsewhere can hold a REAL or a TEXT timestamp. Such a row must not stop
// pruning, of its own table or of the others.
func TestPruneCopesWithNonIntegerTimestamps(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		odd         []any // timestamps inserted into events besides the integer rows
		integers    []int64
		wantRemoved int64
		wantLeft    int // rows left in events
	}{
		{"a REAL below the integers", []any{1000.5}, []int64{2000, fixedTime.Unix()}, 2, 1},
		{"a TEXT timestamp", []any{"abc"}, []int64{2000, fixedTime.Unix()}, 1, 2},
		{"REAL and TEXT together", []any{1000.5, "abc", ""}, []int64{2000, fixedTime.Unix()}, 2, 3},
		{"only a REAL", []any{1000.5}, nil, 1, 0},
		{"only TEXT", []any{"abc"}, nil, 0, 1},
		{"a REAL beyond any integer", []any{1e300}, []int64{2000}, 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := mustOpen(t, dbPath(t))
			for _, ts := range tt.odd {
				if _, err := s.db.ExecContext(testCtx(t),
					`INSERT INTO events (ts, type) VALUES (?, 'odd')`, ts); err != nil {
					t.Fatalf("insert the odd timestamp %v: %v", ts, err)
				}
			}
			addRows(t, s, "events", tt.integers...)
			addRows(t, s, "checks", 0)

			got, err := s.Prune(testCtx(t), DefaultRetention())
			if err != nil {
				t.Fatalf("Prune: unexpected error: %v", err)
			}
			if got.Events != tt.wantRemoved {
				t.Errorf("Prune removed %d event(s), want %d", got.Events, tt.wantRemoved)
			}
			var left int
			if err := s.db.QueryRowContext(testCtx(t), `SELECT count(*) FROM events`).Scan(&left); err != nil {
				t.Fatalf("count events: %v", err)
			}
			if left != tt.wantLeft {
				t.Errorf("events holds %d row(s) after Prune, want %d", left, tt.wantLeft)
			}
			if got.Checks != 1 {
				t.Errorf("Prune removed %d check(s), want 1: an odd timestamp in events must not stop the other tables", got.Checks)
			}
		})
	}
}

// A zero or tiny period would wipe a table.
func TestPruneRejectsUnsafeRetention(t *testing.T) {
	t.Parallel()
	ok := DefaultRetention()
	with := func(change func(*Retention)) Retention {
		r := ok
		change(&r)
		return r
	}
	tests := []struct {
		name string
		keep Retention
	}{
		{"zero value", Retention{}},
		{"zero events", with(func(r *Retention) { r.Events = 0 })},
		{"zero checks", with(func(r *Retention) { r.Checks = 0 })},
		{"zero DNS queries", with(func(r *Retention) { r.DNSQueries = 0 })},
		{"negative events", with(func(r *Retention) { r.Events = -90 * day })},
		{"negative checks", with(func(r *Retention) { r.Checks = -time.Second })},
		{"events just under the minimum", with(func(r *Retention) { r.Events = MinRetention - time.Second })},
		{"checks just under the minimum", with(func(r *Retention) { r.Checks = MinRetention - time.Nanosecond })},
		{"DNS queries just under the minimum", with(func(r *Retention) { r.DNSQueries = MinRetention - time.Second })},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := mustOpen(t, dbPath(t))
			for _, table := range historyTables {
				addRows(t, s, table, 0)
			}
			got, err := s.Prune(testCtx(t), tt.keep)
			if !errors.Is(err, ErrInvalidRetention) {
				t.Fatalf("Prune(%+v) error = %v, want ErrInvalidRetention", tt.keep, err)
			}
			if got != (Pruned{}) {
				t.Errorf("Prune(%+v) removed %+v before refusing, want nothing", tt.keep, got)
			}
			for _, table := range historyTables {
				if left := rowTimes(t, s, table); len(left) != 1 {
					t.Errorf("a refused Prune left %d row(s) in %s, want 1", len(left), table)
				}
			}
		})
	}
}

func TestPruneAcceptsTheMinimumRetention(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	old := fixedTime.Add(-MinRetention).Unix() - 1
	for _, table := range historyTables {
		addRows(t, s, table, old, old+1)
	}
	got, err := s.Prune(testCtx(t), keepFor(MinRetention))
	if err != nil {
		t.Fatalf("Prune at the minimum retention: unexpected error: %v", err)
	}
	if want := (Pruned{Events: 1, Checks: 1, DNSQueries: 1}); got != want {
		t.Errorf("Prune at the minimum retention removed %+v, want %+v", got, want)
	}
}

// A backlog larger than one batch is cleared batch by batch, with a pause
// after every full batch so the other process can take the write lock.
func TestPruneClearsABacklogInBatches(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		rows      int64
		wantWaits int // per table
	}{
		{"less than one batch", 7, 0},
		{"two full batches and a short one", 25, 2},
		// The batch after the last full one finds nothing and ends the loop.
		{"an exact multiple of the batch", 20, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			opts := defaultOptions()
			opts.pruneBatch = 10
			s, clk := openWith(t, dbPath(t), opts)
			for _, table := range historyTables {
				for i := range tt.rows {
					addRows(t, s, table, i)
				}
				addRows(t, s, table, fixedTime.Unix())
			}

			got, err := s.Prune(testCtx(t), DefaultRetention())
			if err != nil {
				t.Fatalf("Prune: unexpected error: %v", err)
			}
			if want := (Pruned{Events: tt.rows, Checks: tt.rows, DNSQueries: tt.rows}); got != want {
				t.Errorf("Prune removed %+v, want %+v", got, want)
			}
			for _, table := range historyTables {
				if left := rowTimes(t, s, table); !slices.Equal(left, []int64{fixedTime.Unix()}) {
					t.Errorf("%s after Prune holds ts %v, want only the recent row", table, left)
				}
			}
			waits := clk.Waits()
			if want := tt.wantWaits * len(historyTables); len(waits) != want {
				t.Errorf("Prune paused %d time(s), want %d: once after each full batch", len(waits), want)
			}
			for i, d := range waits {
				if d != pruneBatchPause {
					t.Errorf("pause %d = %v, want %v", i, d, pruneBatchPause)
				}
			}
		})
	}
}

// One call is bounded in batches per table. What is left goes on later calls.
func TestPruneStopsAtTheBatchCapAndResumes(t *testing.T) {
	t.Parallel()
	opts := defaultOptions()
	opts.pruneBatch = 10
	opts.pruneMaxBatches = 2
	s, clk := openWith(t, dbPath(t), opts)
	for i := range int64(45) {
		addRows(t, s, "events", i)
	}

	for i, want := range []int64{20, 20, 5, 0} {
		got, err := s.Prune(testCtx(t), DefaultRetention())
		if err != nil {
			t.Fatalf("Prune call %d: unexpected error: %v", i+1, err)
		}
		if got.Events != want {
			t.Errorf("Prune call %d removed %d event(s), want %d", i+1, got.Events, want)
		}
	}
	if left := rowTimes(t, s, "events"); len(left) != 0 {
		t.Errorf("events holds %d row(s) after the backlog was worked through, want 0", len(left))
	}
	// A call that stops at the cap does not pause after its last batch, so
	// each of the two capped calls paused once and the others not at all.
	if waits := clk.Waits(); len(waits) != 2 {
		t.Errorf("Prune paused %d time(s) over the four calls, want 2", len(waits))
	}
}

// Each batch commits on its own, so a failure partway keeps the progress made
// and reports it. The trigger makes the second batch fail. A failure that
// belongs to one table does not stop the tables after it.
func TestPruneKeepsProgressWhenALaterBatchFails(t *testing.T) {
	t.Parallel()
	opts := defaultOptions()
	opts.pruneBatch = 10
	s, _ := openWith(t, dbPath(t), opts)
	for i := range int64(25) {
		addRows(t, s, "events", i)
	}
	addRows(t, s, "checks", 0)
	if _, err := s.db.ExecContext(testCtx(t), `
CREATE TRIGGER stop_second_batch BEFORE DELETE ON events
WHEN (SELECT count(*) FROM events) <= 15
BEGIN SELECT RAISE(ABORT, 'second batch refused'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	got, err := s.Prune(testCtx(t), DefaultRetention())
	if err == nil {
		t.Fatal("Prune with a failing batch: want an error, got nil")
	}
	if got.Events != 10 {
		t.Errorf("Prune reported %d event(s) removed before the failure, want the first batch of 10", got.Events)
	}
	if left := rowTimes(t, s, "events"); len(left) != 15 {
		t.Errorf("events holds %d row(s) after the failure, want 15: the first batch gone, the second rolled back", len(left))
	}
	if errors.Is(err, ErrBusy) || errors.Is(err, context.Canceled) {
		t.Errorf("Prune error = %v, want the trigger's own failure", err)
	}
	// checks comes after events and must still be pruned.
	if got.Checks != 1 || len(rowTimes(t, s, "checks")) != 0 {
		t.Errorf("Prune removed %d check(s) after events failed, want 1: one broken table must not stop the rest", got.Checks)
	}
}

// The lock being taken by another process partway through is not a fault of
// one table. Prune stops, keeps the batch it had committed, and does not sit
// through a busy timeout for every remaining table.
func TestPruneStopsWhenTheDatabaseBecomesBusyMidRun(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	path := dbPath(t)

	other, err := sql.Open("sqlite", "file:"+path+"?_txlock=immediate")
	if err != nil {
		t.Fatalf("open the other process's handle: %v", err)
	}
	defer other.Close() //nolint:errcheck // test database.
	var holder *sql.Tx
	// The other process takes the write lock during the first pause.
	clk := scriptedClock{wait: func(context.Context, time.Duration) error {
		var err error
		holder, err = other.BeginTx(ctx, nil)
		return err
	}}
	opts := quickOptions()
	opts.pruneBatch = 10
	s, err := open(ctx, path, clk, opts)
	if err != nil {
		t.Fatalf("open: unexpected error: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for i := range int64(25) {
		addRows(t, s, "events", i)
	}
	addRows(t, s, "checks", 0)

	got, err := s.Prune(ctx, DefaultRetention())
	if holder == nil {
		t.Fatal("the other process never took the lock: Prune did not pause after its first batch")
	}
	defer holder.Rollback() //nolint:errcheck // released at the end of the test.
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("Prune with the lock taken mid-run error = %v, want ErrBusy", err)
	}
	if want := (Pruned{Events: 10}); got != want {
		t.Errorf("Prune reported %+v, want %+v: the batch committed before the lock was taken", got, want)
	}
	if err := holder.Rollback(); err != nil {
		t.Fatalf("release the write lock: %v", err)
	}
	if left := rowTimes(t, s, "checks"); len(left) != 1 {
		t.Errorf("checks holds %d row(s), want 1: Prune must stop at ErrBusy", len(left))
	}
}

// A clock that goes backwards makes rows look younger. Nothing is removed.
func TestPruneRemovesNothingWhenTheClockGoesBack(t *testing.T) {
	t.Parallel()
	s, clk := openWith(t, dbPath(t), defaultOptions())
	now := fixedTime.Unix()
	for _, table := range historyTables {
		addRows(t, s, table, now-100*daySec, now)
	}
	clk.Advance(-10 * 365 * day)

	got, err := s.Prune(testCtx(t), DefaultRetention())
	if err != nil {
		t.Fatalf("Prune after the clock went back: unexpected error: %v", err)
	}
	if got != (Pruned{}) {
		t.Errorf("Prune after the clock went back removed %+v, want nothing", got)
	}
}

func TestPruneHonoursCancelledContext(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	for _, table := range historyTables {
		addRows(t, s, table, 0)
	}
	ctx, cancel := context.WithCancel(testCtx(t))
	cancel()

	got, err := s.Prune(ctx, DefaultRetention())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Prune on a cancelled context error = %v, want context.Canceled", err)
	}
	if got != (Pruned{}) {
		t.Errorf("Prune on a cancelled context removed %+v, want nothing", got)
	}
	for _, table := range historyTables {
		if left := rowTimes(t, s, table); len(left) != 1 {
			t.Errorf("a cancelled Prune left %d row(s) in %s, want 1", len(left), table)
		}
	}
}

// A context that ends between batches stops Prune there: the batch already
// committed stays removed and is reported, and nothing further is touched.
func TestPruneStopsWhenContextEndsBetweenBatches(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(testCtx(t))
	defer cancel()
	clk := scriptedClock{wait: func(ctx context.Context, _ time.Duration) error {
		cancel()
		return ctx.Err()
	}}
	opts := defaultOptions()
	opts.pruneBatch = 10
	s, err := open(testCtx(t), dbPath(t), clk, opts)
	if err != nil {
		t.Fatalf("open: unexpected error: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for i := range int64(25) {
		addRows(t, s, "events", i)
	}
	addRows(t, s, "checks", 0)

	got, err := s.Prune(ctx, DefaultRetention())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Prune with the context ending mid-run error = %v, want context.Canceled", err)
	}
	if want := (Pruned{Events: 10}); got != want {
		t.Errorf("Prune reported %+v, want %+v: the one batch committed before the context ended", got, want)
	}
	if left := rowTimes(t, s, "events"); len(left) != 15 {
		t.Errorf("events holds %d row(s), want 15", len(left))
	}
	if left := rowTimes(t, s, "checks"); len(left) != 1 {
		t.Errorf("checks holds %d row(s), want 1: Prune must not go on after the context ended", len(left))
	}
}

// Another process holding the write lock past the busy timeout gives ErrBusy
// and removes nothing. Prune works once the lock is released.
func TestPruneWhileLockedFailsCleanly(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	path := dbPath(t)
	s, _ := openWith(t, path, quickOptions())
	addRows(t, s, "events", 0)

	other, err := sql.Open("sqlite", "file:"+path+"?_txlock=immediate")
	if err != nil {
		t.Fatalf("open the other process's handle: %v", err)
	}
	defer other.Close() //nolint:errcheck // test database.
	holder, err := other.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("take the write lock: %v", err)
	}

	got, err := s.Prune(ctx, DefaultRetention())
	if !errors.Is(err, ErrBusy) {
		t.Errorf("Prune while locked error = %v, want ErrBusy", err)
	}
	if got != (Pruned{}) {
		t.Errorf("Prune while locked removed %+v, want nothing", got)
	}
	if err := holder.Rollback(); err != nil {
		t.Fatalf("release the write lock: %v", err)
	}

	got, err = s.Prune(ctx, DefaultRetention())
	if err != nil {
		t.Fatalf("Prune after the lock was released: unexpected error: %v", err)
	}
	if got.Events != 1 {
		t.Errorf("Prune after the lock was released removed %d event(s), want 1", got.Events)
	}
}

func TestPruneOnClosedStore(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	got, err := s.Prune(testCtx(t), DefaultRetention())
	if err == nil {
		t.Fatal("Prune on a closed store: want an error, got nil")
	}
	if got != (Pruned{}) {
		t.Errorf("Prune on a closed store removed %+v, want nothing", got)
	}
}
