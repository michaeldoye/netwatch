package clock

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

// Both implementations must satisfy the interface the rest of the code takes.
var (
	_ Clock = System{}
	_ Clock = (*Fake)(nil)
)

var start = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

func TestSystemNow(t *testing.T) {
	t.Parallel()
	before := time.Now()
	got := System{}.Now()
	after := time.Now()
	if got.Before(before) || got.After(after) {
		t.Errorf("System.Now() = %v, want within [%v, %v]", got, before, after)
	}
}

func TestSystemWait(t *testing.T) {
	t.Parallel()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name string
		ctx  context.Context
		d    time.Duration
		want error
	}{
		{"short wait elapses", context.Background(), time.Nanosecond, nil},
		{"zero wait returns at once", context.Background(), 0, nil},
		{"negative wait returns at once", context.Background(), -time.Hour, nil},
		{"cancelled context ends a long wait", cancelled, time.Hour, context.Canceled},
		{"cancelled context wins over a zero wait", cancelled, 0, context.Canceled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := (System{}).Wait(tt.ctx, tt.d); !errors.Is(err, tt.want) {
				t.Errorf("System.Wait(%v) = %v, want %v", tt.d, err, tt.want)
			}
		})
	}
}

// endsAfterFirstCheck is a context that reads as live the first time Err is
// called and is cancelled from then on. It puts System.Wait past its opening
// check and into the wait itself with the context already done, with no
// goroutine and no race.
type endsAfterFirstCheck struct {
	context.Context
	cancel  context.CancelFunc
	checked bool
}

func (c *endsAfterFirstCheck) Err() error {
	if !c.checked {
		c.checked = true
		c.cancel()
		return nil
	}
	return c.Context.Err()
}

// A wait already in progress must end when the context does.
func TestSystemWaitStopsWhenContextEndsMidWait(t *testing.T) {
	t.Parallel()
	inner, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &endsAfterFirstCheck{Context: inner, cancel: cancel}

	// If Wait ignored the context here it would block for an hour and the
	// test binary's own timeout would report it.
	if err := (System{}).Wait(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("System.Wait with the context ending mid-wait = %v, want context.Canceled", err)
	}
}

func TestFakeNowAndAdvance(t *testing.T) {
	t.Parallel()
	f := NewFake(start)
	if got := f.Now(); !got.Equal(start) {
		t.Fatalf("Fake.Now() = %v, want the start time %v", got, start)
	}
	if got := f.Now(); !got.Equal(start) {
		t.Errorf("Fake.Now() moved on its own to %v, want %v", got, start)
	}
	f.Advance(90 * time.Second)
	if got, want := f.Now(), start.Add(90*time.Second); !got.Equal(want) {
		t.Errorf("after Advance(90s), Fake.Now() = %v, want %v", got, want)
	}
}

func TestFakeWaitAdvancesAndRecords(t *testing.T) {
	t.Parallel()
	f := NewFake(start)
	for _, d := range []time.Duration{time.Second, 0, 5 * time.Minute} {
		if err := f.Wait(context.Background(), d); err != nil {
			t.Fatalf("Fake.Wait(%v) = %v, want nil", d, err)
		}
	}
	if got, want := f.Now(), start.Add(time.Second+5*time.Minute); !got.Equal(want) {
		t.Errorf("after the waits, Fake.Now() = %v, want %v", got, want)
	}
	want := []time.Duration{time.Second, 0, 5 * time.Minute}
	if got := f.Waits(); !slices.Equal(got, want) {
		t.Errorf("Fake.Waits() = %v, want %v", got, want)
	}
}

func TestFakeWaitNeverGoesBackwards(t *testing.T) {
	t.Parallel()
	f := NewFake(start)
	if err := f.Wait(context.Background(), -time.Hour); err != nil {
		t.Fatalf("Fake.Wait(-1h) = %v, want nil", err)
	}
	if got := f.Now(); !got.Equal(start) {
		t.Errorf("after Wait(-1h), Fake.Now() = %v, want it unchanged at %v", got, start)
	}
}

func TestFakeWaitHonoursContext(t *testing.T) {
	t.Parallel()
	f := NewFake(start)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.Wait(ctx, time.Minute); !errors.Is(err, context.Canceled) {
		t.Errorf("Fake.Wait on a cancelled context = %v, want context.Canceled", err)
	}
	if got := f.Now(); !got.Equal(start) {
		t.Errorf("a refused wait moved the clock to %v, want %v", got, start)
	}
	if got := f.Waits(); len(got) != 0 {
		t.Errorf("a refused wait was recorded: Waits() = %v, want none", got)
	}
}

// Waits hands out a copy, so a test cannot corrupt the record.
func TestFakeWaitsReturnsACopy(t *testing.T) {
	t.Parallel()
	f := NewFake(start)
	if err := f.Wait(context.Background(), time.Second); err != nil {
		t.Fatalf("Fake.Wait(1s) = %v, want nil", err)
	}
	f.Waits()[0] = time.Hour
	if got := f.Waits()[0]; got != time.Second {
		t.Errorf("Waits()[0] = %v after the caller changed its copy, want 1s", got)
	}
}

func TestFakeIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()
	f := NewFake(start)
	const workers = 8
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f.Advance(time.Second)
			_ = f.Wait(context.Background(), time.Second)
			_ = f.Now()
			_ = f.Waits()
		}()
	}
	wg.Wait()
	if got, want := f.Now(), start.Add(2*workers*time.Second); !got.Equal(want) {
		t.Errorf("after %d workers, Fake.Now() = %v, want %v", workers, got, want)
	}
}
