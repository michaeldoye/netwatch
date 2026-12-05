// Package clock is the only place Netwatch reads the time or waits for it to
// pass. Everything else takes a Clock, so tests control time and never sleep.
// The linter enforces this: see forbidigo in .golangci.yml.
package clock

import (
	"context"
	"sync"
	"time"
)

// Clock tells the time and waits.
type Clock interface {
	// Now returns the current time.
	Now() time.Time
	// Wait blocks for d, or until ctx ends if that is sooner, in which case
	// it returns the context's error. A context that has already ended always
	// wins, even over a wait of zero.
	Wait(ctx context.Context, d time.Duration) error
}

// System is the real clock.
type System struct{}

// Now returns the wall-clock time.
func (System) Now() time.Time {
	return time.Now()
}

// Wait blocks for d or until ctx ends.
func (System) Wait(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Fake is a clock for tests. Time moves only when told to: by Advance, or by
// Wait, which returns at once after moving the clock forward by the wait. It
// is safe for concurrent use.
//
// Because Wait never blocks, a Fake cannot model a wait that is interrupted
// partway, and moving it does not move a context's deadline. A test that
// needs either supplies its own Clock.
type Fake struct {
	mu    sync.Mutex
	now   time.Time
	waits []time.Duration
}

// NewFake returns a fake clock that reads start.
func NewFake(start time.Time) *Fake {
	return &Fake{now: start}
}

// Now returns the fake time.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// Advance moves the clock by d.
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// Wait records d and moves the clock forward by it without blocking. If ctx
// has ended it returns the context's error and changes nothing.
func (f *Fake) Wait(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.waits = append(f.waits, d)
	if d > 0 {
		f.now = f.now.Add(d)
	}
	return nil
}

// Waits returns the durations passed to Wait so far, in order.
func (f *Fake) Waits() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Duration(nil), f.waits...)
}
