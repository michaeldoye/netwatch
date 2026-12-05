package store

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"
	"time"
)

const (
	// MaxTargets caps the rows UptimeSummary returns. The prototype had no
	// cap; targets come from configuration, so a real result is far smaller.
	MaxTargets = 200

	maxTargetLen = 253 // the longest DNS name
)

// TargetUptime summarises the checks of one target over a window.
//
// Target is stored text, cleaned and capped like the strings of a Device.
// Stored targets that read the same after cleaning are summarised as one, so
// no two rows of a result share a name. UptimePercent is rounded to two
// places. AvgLatencyMs is the mean latency of the successful checks that
// recorded one, rounded to one place, and means something only when
// LatencyKnown is true. LastFailure is the time of the latest failed check,
// or the zero time if none failed.
type TargetUptime struct {
	Target        string
	Checks        int64
	UptimePercent float64
	LatencyKnown  bool
	AvgLatencyMs  float64
	LastFailure   time.Time
}

// summariseUptime is a compile-time constant. It returns sums per stored
// target, which UptimeSummary merges by cleaned name.
//
// A check is up when ok is a number other than zero, as in the prototype; a
// NULL, text or blob ok is down, so every check is one or the other. Only a
// latency from zero to an hour is summed, so one stored infinity cannot
// produce a figure that is absurd or cannot be encoded; stored text and
// blobs sort above every number, so the same range leaves them out. The
// upper bound on ts ends the index range before stored text, as in the event
// queries. The worst targets come first so that the limit keeps them.
const summariseUptime = `SELECT
	substr(CAST(target AS TEXT), 1, 1024),
	COUNT(*),
	SUM(typeof(ok) IN ('integer', 'real') AND ok != 0),
	SUM(CASE WHEN typeof(ok) IN ('integer', 'real') AND ok != 0 AND latency_ms BETWEEN 0 AND 3600000
		THEN latency_ms END),
	COUNT(CASE WHEN typeof(ok) IN ('integer', 'real') AND ok != 0 AND latency_ms BETWEEN 0 AND 3600000
		THEN 1 END),
	MAX(CASE WHEN NOT (typeof(ok) IN ('integer', 'real') AND ok != 0) THEN CAST(ts AS INTEGER) END)
FROM checks
WHERE ts >= ? AND ts <= 9223372036854775807
GROUP BY target
ORDER BY 1.0 * SUM(typeof(ok) IN ('integer', 'real') AND ok != 0) / COUNT(*)
LIMIT ?`

// maxStoredTargets caps the stored spellings of targets one call reads
// before merging them by name.
const maxStoredTargets = 1000

// targetSums are the raw figures for one target.
type targetSums struct {
	checks, up   int64
	latencySum   float64
	latencyCount int64
	failed       bool
	lastFailure  int64
}

func (t targetSums) ratio() float64 {
	if t.checks <= 0 { // cannot happen for a grouped row; guards the division.
		return 0
	}
	return float64(t.up) / float64(t.checks)
}

// UptimeSummary returns availability and latency per target over the checks
// recorded within window of the store's clock, worst uptime first and by
// name within equal uptime, at most MaxTargets of them. truncated reports
// that more targets matched than were returned, or more stored spellings
// than one call reads, in which case the figures may be incomplete. The
// window is clamped to between zero and MaxWindow. The list is never nil
// when err is nil.
//
// The query reads and sorts every check in the window, so its cost grows
// with the window and the number of targets (not with the table), and it
// holds a connection and a read snapshot while it runs. The store sets no
// deadline of its own: the caller must pass a context that has one.
func (s *Store) UptimeSummary(ctx context.Context, window time.Duration) (targets []TargetUptime, truncated bool, err error) {
	// One row past the cap is read only to learn whether the cap cut anything.
	stored, err := collect(ctx, s.db, scanTargetSums, summariseUptime, s.cutoff(window), maxStoredTargets+1)
	if err != nil {
		return nil, false, fmt.Errorf("uptime summary: %w", classify(err))
	}
	if len(stored) > maxStoredTargets {
		stored, truncated = stored[:maxStoredTargets], true
	}

	merged := make(map[string]targetSums, len(stored))
	for _, row := range stored {
		sum := merged[row.name]
		sum.checks += row.checks
		sum.up += row.up
		sum.latencySum += row.latencySum
		sum.latencyCount += row.latencyCount
		if row.failed && (!sum.failed || row.lastFailure > sum.lastFailure) {
			sum.failed, sum.lastFailure = true, row.lastFailure
		}
		merged[row.name] = sum
	}
	names := make([]string, 0, len(merged))
	for name := range merged {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(merged[a].ratio(), merged[b].ratio()), cmp.Compare(a, b))
	})
	if len(names) > MaxTargets {
		names, truncated = names[:MaxTargets], true
	}

	targets = make([]TargetUptime, 0, len(names))
	for _, name := range names {
		sum := merged[name]
		t := TargetUptime{
			Target:        name,
			Checks:        sum.checks,
			UptimePercent: roundTo(100*sum.ratio(), 2),
			LatencyKnown:  sum.latencyCount > 0,
		}
		if sum.latencyCount > 0 {
			t.AvgLatencyMs = roundTo(sum.latencySum/float64(sum.latencyCount), 1)
		}
		if sum.failed {
			t.LastFailure = timeFromUnix(sum.lastFailure)
		}
		targets = append(targets, t)
	}
	return targets, truncated, nil
}

// storedTarget is the figures for one stored spelling of a target, under its
// cleaned name.
type storedTarget struct {
	name string
	targetSums
}

func scanTargetSums(row rowScanner) (storedTarget, error) {
	var (
		target                           sql.NullString
		checks, up, latencyCount, failed sql.NullInt64
		latencySum                       sql.NullFloat64
	)
	if err := row.Scan(&target, &checks, &up, &latencySum, &latencyCount, &failed); err != nil {
		return storedTarget{}, err
	}
	return storedTarget{
		name: cleanText(target.String, maxTargetLen),
		targetSums: targetSums{
			checks:       checks.Int64,
			up:           up.Int64,
			latencySum:   latencySum.Float64,
			latencyCount: latencyCount.Int64,
			failed:       failed.Valid,
			lastFailure:  failed.Int64,
		},
	}, nil
}

// roundTo rounds a finite value to the given number of decimal places.
func roundTo(v float64, places int) float64 {
	scale := math.Pow10(places)
	return math.Round(v*scale) / scale
}
