package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Limits on pruning. The reasons are in docs/decisions/0004-retention.md.
const (
	// MinRetention is the shortest period Prune accepts for any table, so a
	// zero or mistaken value cannot empty one.
	MinRetention = 24 * time.Hour

	// MaxPruneStep is the most history one Prune call removes from a table,
	// measured from that table's oldest row. The cutoff comes from a clock the
	// Pi takes from the network: if that clock leaps ahead, one call loses a
	// step of history, not all of it.
	MaxPruneStep = 7 * 24 * time.Hour

	// defaultPruneBatch caps the rows one DELETE removes, which bounds how
	// long a single statement holds the write lock.
	defaultPruneBatch = 5000

	// pruneBatchPause is the wait after a full batch. SQLite's busy handler
	// polls with sleeps of up to 100ms and has no queue, so without a pause
	// longer than that the next batch retakes the lock before a waiting
	// writer in the other process sees it free.
	pruneBatchPause = 200 * time.Millisecond

	// defaultPruneMaxBatches caps the batches per table in one call, so a
	// call is bounded however large the backlog. The next call carries on.
	defaultPruneMaxBatches = 100
)

// ErrInvalidRetention reports a retention period shorter than MinRetention.
var ErrInvalidRetention = errors.New("retention period is shorter than the minimum")

// Retention says how long each history table keeps its rows.
//
// Devices and ports are inventory, not history, and are never pruned. Nor is
// the actions table: it is the audit trail and is append-only.
type Retention struct {
	Events     time.Duration
	Checks     time.Duration
	DNSQueries time.Duration
}

// DefaultRetention returns the periods Netwatch uses unless told otherwise.
// DNS queries are by far the largest table and the most private, so they are
// kept the shortest time.
func DefaultRetention() Retention {
	const day = 24 * time.Hour
	return Retention{
		Events:     90 * day,
		Checks:     30 * day,
		DNSQueries: 14 * day,
	}
}

func (r Retention) validate() error {
	for _, d := range [...]time.Duration{r.Events, r.Checks, r.DNSQueries} {
		if d < MinRetention {
			return ErrInvalidRetention
		}
	}
	return nil
}

// Pruned counts the rows Prune removed from each table.
type Pruned struct {
	Events     int64
	Checks     int64
	DNSQueries int64
}

// Fixed statements per table: SQL is never built from strings. Each delete
// removes at most one batch of the oldest rows before the cutoff.
//
// The ts columns have integer affinity but no type check, so an adopted
// database can hold a REAL or TEXT timestamp. The CAST keeps such a row from
// failing the read: a REAL is then pruned like any number, and TEXT, which
// sorts above every number, is left alone.
const (
	oldestEvent = `SELECT CAST(ts AS INTEGER) FROM events ORDER BY ts LIMIT 1`
	pruneEvents = `DELETE FROM events WHERE rowid IN
		(SELECT rowid FROM events WHERE ts < ? ORDER BY ts LIMIT ?)`

	oldestCheck = `SELECT CAST(ts AS INTEGER) FROM checks ORDER BY ts LIMIT 1`
	pruneChecks = `DELETE FROM checks WHERE rowid IN
		(SELECT rowid FROM checks WHERE ts < ? ORDER BY ts LIMIT ?)`

	oldestDNSQuery  = `SELECT CAST(ts AS INTEGER) FROM dns_queries ORDER BY ts LIMIT 1`
	pruneDNSQueries = `DELETE FROM dns_queries WHERE rowid IN
		(SELECT rowid FROM dns_queries WHERE ts < ? ORDER BY ts LIMIT ?)`
)

// pruneStep is the work Prune does on one table.
type pruneStep struct {
	table  string
	oldest string // query for the table's oldest timestamp
	delete string // query that removes one batch before a cutoff
	keep   time.Duration
	count  *int64
}

// Prune deletes history older than keep allows, measured from the store's
// clock. A row exactly as old as its period is kept.
//
// One call is deliberately limited. It removes at most MaxPruneStep of
// history per table, counted from the table's oldest row, and a bounded
// number of batches, pausing after each full batch so other writers get the
// lock. A backlog therefore takes several calls to clear; call Prune
// regularly. Pruning frees pages for reuse but does not shrink the file.
//
// Each batch commits on its own, so Prune is safe to stop at any instant and
// resumes on the next call. It always returns what it removed, error or not.
// When ctx ends or the database is locked (ErrBusy) it stops there. Any other
// failure is confined to its table: Prune carries on with the rest, so one
// damaged table cannot stop the others being pruned, and returns the errors
// joined. A period under MinRetention is ErrInvalidRetention and removes
// nothing.
func (s *Store) Prune(ctx context.Context, keep Retention) (Pruned, error) {
	if err := keep.validate(); err != nil {
		return Pruned{}, fmt.Errorf("prune: %w", err)
	}
	now := s.clk.Now()
	var done Pruned
	// The largest table goes first, so a caller short of time frees the most
	// space.
	steps := [...]pruneStep{
		{"dns_queries", oldestDNSQuery, pruneDNSQueries, keep.DNSQueries, &done.DNSQueries},
		{"events", oldestEvent, pruneEvents, keep.Events, &done.Events},
		{"checks", oldestCheck, pruneChecks, keep.Checks, &done.Checks},
	}
	var errs []error
	for _, step := range steps {
		err := classify(s.pruneTable(ctx, step, now))
		if err == nil {
			continue
		}
		errs = append(errs, fmt.Errorf("prune %s: %w", step.table, err))
		// Neither of these is about one table: the rest would fail the same
		// way, each after its own busy timeout.
		if ctx.Err() != nil || errors.Is(err, ErrBusy) {
			break
		}
	}
	return done, errors.Join(errs...)
}

func (s *Store) pruneTable(ctx context.Context, step pruneStep, now time.Time) error {
	var oldest int64
	err := s.db.QueryRowContext(ctx, step.oldest).Scan(&oldest)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	cutoff := now.Add(-step.keep).Unix()
	if oldest >= cutoff {
		return nil
	}
	// oldest is below cutoff, so the sum is only used when it cannot have
	// overflowed past it.
	if limit := oldest + int64(MaxPruneStep/time.Second); limit > oldest {
		cutoff = min(cutoff, limit)
	}

	for batch := 1; ; batch++ {
		res, err := s.db.ExecContext(ctx, step.delete, cutoff, s.pruneBatch)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		*step.count += n
		// A batch that removes nothing always ends the loop, whatever the
		// batch size, so it cannot spin.
		if n == 0 || n < int64(s.pruneBatch) || batch >= s.pruneMaxBatches {
			return nil
		}
		if err := s.clk.Wait(ctx, pruneBatchPause); err != nil {
			return err
		}
	}
}
