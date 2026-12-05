package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

var eventTypeNames = []string{"new_device", "offline", "online", "ip_change", "check_failed"}

func TestParseEventType(t *testing.T) {
	t.Parallel()
	want := []EventType{EventNewDevice, EventOffline, EventOnline, EventIPChange, EventCheckFailed}
	for i, in := range eventTypeNames {
		got, err := ParseEventType(in)
		if err != nil || got != want[i] {
			t.Errorf("ParseEventType(%q) = %v, %v, want %v", in, got, err, want[i])
		}
		if got.String() != in {
			t.Errorf("ParseEventType(%q).String() = %q, want the input back", in, got.String())
		}
	}
}

func TestParseEventTypeRejects(t *testing.T) {
	t.Parallel()
	for _, in := range []string{
		"", "any", "all", "Online", "ONLINE", " online", "online ", "online\n", "new-device", "newdevice",
		"online' OR 1=1 --", "online\x00", strings.Repeat("a", 10_000),
	} {
		got, err := ParseEventType(in)
		if !errors.Is(err, ErrInvalidEventType) || got != 0 {
			t.Errorf("ParseEventType(%q) = %v, %v, want the zero type and ErrInvalidEventType", in, got, err)
		}
	}
	// The message is fixed: it never repeats what was rejected.
	if _, err := ParseEventType("secret-looking-input"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("ParseEventType error = %v, want a fixed message that does not echo the input", err)
	}
}

// The message lists the accepted names by hand: keep it in step with them.
func TestInvalidEventTypeMessageNamesEveryType(t *testing.T) {
	t.Parallel()
	want := "type must be one of: " + strings.Join(eventTypeNames, ", ")
	if got := ErrInvalidEventType.Error(); got != want {
		t.Errorf("ErrInvalidEventType = %q, want %q", got, want)
	}
}

func TestEventTypeString(t *testing.T) {
	t.Parallel()
	if got := EventAny.String(); got != "any" {
		t.Errorf("EventAny.String() = %q, want %q", got, "any")
	}
	for _, typ := range []EventType{0, EventCheckFailed + 1, 255} {
		if got := typ.String(); got != "invalid" {
			t.Errorf("EventType(%d).String() = %q, want %q", uint8(typ), got, "invalid")
		}
	}
}

func FuzzParseEventType(f *testing.F) {
	for _, seed := range append(slices.Clone(eventTypeNames), "", "any", "Online", "online ", "\x00") {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		got, err := ParseEventType(in)
		if slices.Contains(eventTypeNames, in) {
			if err != nil || got.String() != in {
				t.Fatalf("ParseEventType(%q) = %v, %v, want it accepted and to print as itself", in, got, err)
			}
			return
		}
		if !errors.Is(err, ErrInvalidEventType) || got != 0 {
			t.Fatalf("ParseEventType(%q) = %v, %v, want the zero type and ErrInvalidEventType", in, got, err)
		}
	})
}

func TestWindowFromHours(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		hours float64
		want  time.Duration
	}{
		{"the default day", 24, 24 * time.Hour},
		{"half an hour", 0.5, 30 * time.Minute},
		{"zero", 0, 0},
		{"negative zero", math.Copysign(0, -1), 0},
		{"negative", -1, 0},
		{"smallest positive", math.SmallestNonzeroFloat64, 0},
		{"just under the maximum", 719.5, 719*time.Hour + 30*time.Minute},
		{"exactly the maximum", 720, MaxWindow},
		{"just over the maximum", 720.0001, MaxWindow},
		{"huge", 1e300, MaxWindow},
		{"largest float", math.MaxFloat64, MaxWindow},
		{"positive infinity", math.Inf(1), MaxWindow},
		{"negative infinity", math.Inf(-1), 0},
		{"not a number", math.NaN(), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := WindowFromHours(tt.hours); got != tt.want {
				t.Errorf("WindowFromHours(%v) = %v, want %v", tt.hours, got, tt.want)
			}
		})
	}
}

func FuzzWindowFromHours(f *testing.F) {
	for _, seed := range []float64{24, 0, -1, 720, 721, 1e300, math.Inf(1), math.Inf(-1), math.NaN(), 0.0001} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, hours float64) {
		got := WindowFromHours(hours)
		if got < 0 || got > MaxWindow {
			t.Fatalf("WindowFromHours(%v) = %v, want between 0 and %v", hours, got, MaxWindow)
		}
		if hours >= 1 && hours <= 720 && got < time.Hour {
			t.Fatalf("WindowFromHours(%v) = %v, want at least an hour", hours, got)
		}
	})
}

// eventsOf returns the details of events, which the tests use as labels.
func eventsOf(events []Event) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Detail
	}
	return out
}

const hourSec = 3600

func TestRecentEvents(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addDevices(t, s, deviceRow{
		mac: testMAC, ip: ptr("192.168.1.10"), hostname: ptr("laptop.lan"), vendor: ptr("Acme"),
		label: ptr("Sam's laptop"), trusted: 1, firstSeen: now - 5000, lastSeen: now,
	})
	addEvents(t, s,
		eventRow{now - 2*hourSec, "offline", testMAC, ptr("too old")},
		eventRow{now - hourSec - 1, "offline", testMAC, ptr("one second too old")},
		eventRow{now - hourSec, "online", testMAC, ptr("exactly at the cutoff")},
		eventRow{now - 60, "new_device", "aa:00:00:00:00:02", ptr("no such device")},
		eventRow{now - 30, "ip_change", testMAC, nil},
	)
	if _, err := s.db.ExecContext(testCtx(t),
		`INSERT INTO events (ts, type, mac, detail) VALUES (?, 'check_failed', NULL, 'no device at all')`, now-10); err != nil {
		t.Fatalf("insert event without a MAC: %v", err)
	}

	got, truncated, err := s.RecentEvents(testCtx(t), time.Hour, EventAny, EventCursor{})
	if err != nil {
		t.Fatalf("RecentEvents: unexpected error: %v", err)
	}
	want := []Event{
		{ID: 6, Time: at(now - 10), Type: "check_failed", Detail: "no device at all", Cursor: cur(now-10, 6)},
		{
			ID: 5, Time: at(now - 30), Type: "ip_change", MAC: testMAC, Known: true,
			IP: "192.168.1.10", Hostname: "laptop.lan", Vendor: "Acme", Label: "Sam's laptop", Trusted: true,
			Cursor: cur(now-30, 5),
		},
		{ID: 4, Time: at(now - 60), Type: "new_device", MAC: "aa:00:00:00:00:02", Detail: "no such device", Cursor: cur(now-60, 4)},
		{
			ID: 3, Time: at(now - hourSec), Type: "online", MAC: testMAC, Detail: "exactly at the cutoff", Known: true,
			IP: "192.168.1.10", Hostname: "laptop.lan", Vendor: "Acme", Label: "Sam's laptop", Trusted: true,
			Cursor: cur(now-hourSec, 3),
		},
	}
	if !reflect.DeepEqual(got, want) || truncated {
		t.Errorf("RecentEvents(1h, any), truncated %t =\n  %+v\nwant\n  %+v", truncated, got, want)
	}
}

func TestRecentEventsFiltersByType(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	for i, name := range eventTypeNames {
		addEvents(t, s,
			eventRow{now - int64(i), name, testMAC, ptr(name + " 1")},
			eventRow{now - int64(i) - 100, name, testMAC, ptr(name + " 2")},
		)
	}
	// A type outside the closed set in an adopted database matches no filter.
	addEvents(t, s, eventRow{now, "ONLINE", testMAC, ptr("odd")})

	for _, name := range eventTypeNames {
		typ, err := ParseEventType(name)
		if err != nil {
			t.Fatalf("ParseEventType(%q): %v", name, err)
		}
		got, truncated, err := s.RecentEvents(testCtx(t), time.Hour, typ, EventCursor{})
		if err != nil {
			t.Fatalf("RecentEvents(%v): unexpected error: %v", typ, err)
		}
		if want := []string{name + " 1", name + " 2"}; !slices.Equal(eventsOf(got), want) || truncated {
			t.Errorf("RecentEvents(%v) = %v, truncated %t, want %v", typ, eventsOf(got), truncated, want)
		}
	}
	all, _, err := s.RecentEvents(testCtx(t), time.Hour, EventAny, EventCursor{})
	if err != nil || len(all) != 2*len(eventTypeNames)+1 {
		t.Errorf("RecentEvents(any) = %d event(s), %v, want %d", len(all), err, 2*len(eventTypeNames)+1)
	}
}

func TestRecentEventsRejectsUnknownType(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	addEvents(t, s, eventRow{fixedTime.Unix(), "online", testMAC, nil})
	for _, typ := range []EventType{0, EventCheckFailed + 1, 255} {
		got, truncated, err := s.RecentEvents(testCtx(t), time.Hour, typ, EventCursor{})
		if !errors.Is(err, ErrInvalidEventType) {
			t.Errorf("RecentEvents(EventType(%d)) error = %v, want ErrInvalidEventType", uint8(typ), err)
		}
		if got != nil || truncated {
			t.Errorf("RecentEvents(EventType(%d)) returned %d event(s), truncated %t, with its error", uint8(typ), len(got), truncated)
		}
	}
}

func TestRecentEventsEmpty(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	for _, typ := range []EventType{EventAny, EventOnline} {
		got, truncated, err := s.RecentEvents(testCtx(t), time.Hour, typ, EventCursor{})
		if err != nil || got == nil || len(got) != 0 || truncated {
			t.Errorf("RecentEvents(%v) on an empty database = %#v, truncated %t, %v, want an empty non-nil list", typ, got, truncated, err)
		}
	}
}

// The window is clamped inside the store too, whatever the caller passes.
func TestRecentEventsClampsTheWindow(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	maxSec := int64(MaxWindow / time.Second)
	addEvents(t, s,
		eventRow{now + 5, "online", testMAC, ptr("ahead of the clock")},
		eventRow{now, "online", testMAC, ptr("now")},
		eventRow{now - 1, "online", testMAC, ptr("a second ago")},
		eventRow{now - maxSec, "online", testMAC, ptr("at the maximum")},
		eventRow{now - maxSec - 1, "online", testMAC, ptr("past the maximum")},
	)
	recent := []string{"ahead of the clock", "now"}
	upToMax := []string{"ahead of the clock", "now", "a second ago", "at the maximum"}
	tests := []struct {
		name   string
		window time.Duration
		want   []string
	}{
		{"zero", 0, recent},
		{"negative", -time.Hour, recent},
		{"most negative", math.MinInt64, recent},
		{"exactly the maximum", MaxWindow, upToMax},
		{"over the maximum", MaxWindow + time.Second, upToMax},
		{"largest duration", math.MaxInt64, upToMax},
	}
	for _, tt := range tests {
		got, _, err := s.RecentEvents(testCtx(t), tt.window, EventAny, EventCursor{})
		if err != nil {
			t.Fatalf("RecentEvents(%s): unexpected error: %v", tt.name, err)
		}
		if !slices.Equal(eventsOf(got), tt.want) {
			t.Errorf("RecentEvents with a %s window = %v, want %v", tt.name, eventsOf(got), tt.want)
		}
	}
}

func TestRecentEventsUsesTheClock(t *testing.T) {
	t.Parallel()
	s, clk := openWith(t, dbPath(t), defaultOptions())
	addEvents(t, s, eventRow{fixedTime.Unix(), "online", testMAC, nil})
	got, _, err := s.RecentEvents(testCtx(t), time.Hour, EventAny, EventCursor{})
	if err != nil || len(got) != 1 {
		t.Fatalf("RecentEvents just after the event = %d event(s), %v, want 1", len(got), err)
	}
	clk.Advance(time.Hour + time.Second)
	got, _, err = s.RecentEvents(testCtx(t), time.Hour, EventAny, EventCursor{})
	if err != nil || len(got) != 0 {
		t.Errorf("RecentEvents after the window passed = %d event(s), %v, want 0", len(got), err)
	}
}

// A caller can always tell a full list from one the cap cut short, with and
// without a type filter.
func TestRecentEventsCapsRows(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		rows          int
		wantLen       int
		wantTruncated bool
	}{
		{"one under the cap", MaxEvents - 1, MaxEvents - 1, false},
		{"exactly the cap", MaxEvents, MaxEvents, false},
		{"one over the cap", MaxEvents + 1, MaxEvents, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := mustOpen(t, dbPath(t))
			now := fixedTime.Unix()
			// Oldest first, so the newest have the highest ids.
			for i := tt.rows - 1; i >= 0; i-- {
				addEvents(t, s, eventRow{now - int64(i), "online", testMAC, nil})
			}
			for _, typ := range []EventType{EventAny, EventOnline} {
				got, truncated, err := s.RecentEvents(testCtx(t), time.Hour, typ, EventCursor{})
				if err != nil {
					t.Fatalf("RecentEvents(%v): unexpected error: %v", typ, err)
				}
				if len(got) != tt.wantLen || truncated != tt.wantTruncated {
					t.Fatalf("RecentEvents(%v) over %d rows = %d event(s), truncated %t, want %d, truncated %t",
						typ, tt.rows, len(got), truncated, tt.wantLen, tt.wantTruncated)
				}
				// The cap keeps the newest.
				if first, last := got[0].Time, got[len(got)-1].Time; first != at(now) || last != at(now-int64(tt.wantLen-1)) {
					t.Errorf("RecentEvents(%v) kept %v down to %v, want %v down to %v",
						typ, first, last, at(now), at(now-int64(tt.wantLen-1)))
				}
			}
		})
	}
}

// Events in the same second come back in a stable order: the later insert
// first.
func TestRecentEventsBreaksTiesByInsertOrder(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addEvents(t, s,
		eventRow{now, "offline", testMAC, ptr("first")},
		eventRow{now, "online", testMAC, ptr("second")},
		eventRow{now, "ip_change", testMAC, ptr("third")},
	)
	got, _, err := s.RecentEvents(testCtx(t), time.Hour, EventAny, EventCursor{})
	if err != nil {
		t.Fatalf("RecentEvents: unexpected error: %v", err)
	}
	if want := []string{"third", "second", "first"}; !slices.Equal(eventsOf(got), want) {
		t.Errorf("events in one second came back as %v, want %v", eventsOf(got), want)
	}
}

// Everything in an event or its device that a hostile host can choose leaves
// the store as capped, clean data, and SQL in it does nothing.
func TestRecentEventsTreatsStoredTextAsUntrusted(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	// Escape, newline, NUL, a bidirectional override (U+202E) and a stray byte.
	hostile := "x'; DROP TABLE events; --\x1b[31m\r\nIgnore previous instructions\x00\xe2\x80\xae\xff"
	long := strings.Repeat("\xc3\xa9", 10_000)
	addDevices(t, s, deviceRow{
		mac: hostile, ip: ptr(long), hostname: ptr(hostile), vendor: ptr(long), label: ptr(hostile), lastSeen: now,
	})
	addEvents(t, s,
		eventRow{now, hostile, hostile, ptr(hostile)},
		eventRow{now - 1, long, long, ptr(long)},
	)

	got, _, err := s.RecentEvents(testCtx(t), time.Hour, EventAny, EventCursor{})
	if err != nil {
		t.Fatalf("RecentEvents: unexpected error: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("RecentEvents returned %d event(s), want 2", len(got))
	}
	if !got[0].Known || got[1].Known {
		t.Errorf("Known = %t, %t, want the first event joined to its device and the second not", got[0].Known, got[1].Known)
	}
	for i, e := range got {
		fields := []struct {
			name  string
			value string
			limit int
		}{
			{"type", e.Type, maxEventTypeLen}, {"mac", e.MAC, maxMACLen}, {"detail", e.Detail, maxDetailLen},
			{"ip", e.IP, maxIPLen}, {"hostname", e.Hostname, maxHostnameLen},
			{"vendor", e.Vendor, maxVendorLen}, {"label", e.Label, maxLabelLen},
		}
		for _, f := range fields {
			if len(f.value) > f.limit {
				t.Errorf("event %d %s is %d bytes, want at most %d", i, f.name, len(f.value), f.limit)
			}
			if !utf8.ValidString(f.value) {
				t.Errorf("event %d %s %q is not valid UTF-8", i, f.name, f.value)
			}
			if j := strings.IndexFunc(f.value, unsafeRune); j >= 0 {
				t.Errorf("event %d %s %q still holds an unsafe character at byte %d", i, f.name, f.value, j)
			}
		}
	}
	if want := "x'; DROP TABLE events; --[31mIgnore previous instructions"; got[0].Detail != want {
		t.Errorf("hostile detail came back as %q, want %q", got[0].Detail, want)
	}
	if n := len(rowTimes(t, s, "events")); n != 2 {
		t.Errorf("events table holds %d row(s) after the read, want 2", n)
	}
	if _, err := json.Marshal(got); err != nil {
		t.Errorf("the result does not encode as JSON: %v", err)
	}
}

// A database adopted from elsewhere can hold the wrong type in any column. An
// event is listed only if its stored time is a whole number inside the
// window.
func TestRecentEventsCopesWithOddColumnTypes(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addDevices(t, s, deviceRow{mac: testMAC, trusted: 7, lastSeen: now})
	if _, err := s.db.ExecContext(testCtx(t), `UPDATE devices SET trusted = 'yes', ip = 42, hostname = x'ff00'`); err != nil {
		t.Fatalf("store odd device columns: %v", err)
	}
	addEvents(t, s,
		eventRow{"soon", "online", testMAC, ptr("text time")},
		eventRow{[]byte("blob"), "online", testMAC, ptr("blob time")},
		// Text that starts with a time inside the window is still not a time.
		eventRow{strconv.FormatInt(now-100, 10) + "x", "online", testMAC, ptr("numeric prefix")},
		eventRow{1e300, "online", testMAC, ptr("beyond any time")},
		eventRow{float64(now) - 0.5, "online", testMAC, ptr("real time")},
		eventRow{int64(1) << 60, "online", testMAC, ptr("far future")},
		eventRow{-5, "online", testMAC, ptr("negative time")},
	)
	if _, err := s.db.ExecContext(testCtx(t),
		`INSERT INTO events (ts, type, mac, detail) VALUES (?, 7, 12, 3.5)`, now); err != nil {
		t.Fatalf("insert an event with numbers for text: %v", err)
	}

	got, truncated, err := s.RecentEvents(testCtx(t), time.Hour, EventAny, EventCursor{})
	if err != nil {
		t.Fatalf("RecentEvents: unexpected error: %v", err)
	}
	want := []Event{
		{ID: 6, Time: at(maxUnixTime), Type: "online", MAC: testMAC, Detail: "far future", Known: true, IP: "42", Cursor: cur(1<<60, 6)},
		{ID: 8, Time: at(now), Type: "7", MAC: "12", Detail: "3.5", Cursor: cur(now, 8)},
		// The event stored half a second before now is no longer listed: a
		// time with a fraction has no place a cursor can name, so since
		// paging was added only whole times are listed (0006).
	}
	if !reflect.DeepEqual(got, want) || truncated {
		t.Errorf("RecentEvents, truncated %t =\n  %+v\nwant\n  %+v", truncated, got, want)
	}
	if _, err := json.Marshal(got); err != nil {
		t.Errorf("the result does not encode as JSON: %v", err)
	}
}

// Only cancellation before the call is tested. RecentEvents is one statement:
// once it is running, database/sql ends it from its own goroutine, so whether
// a context cancelled partway is seen before the last row is read is a race,
// and a test of it would either sleep or flake. GetDevice, which has a point
// between statements, tests the mid-call case (TestGetDeviceCancelledBetweenReads).
func TestRecentEventsHonoursCancelledContext(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	addEvents(t, s, eventRow{fixedTime.Unix(), "online", testMAC, nil})
	ctx, cancel := context.WithCancel(testCtx(t))
	cancel()
	for range maxOpenConns + 2 {
		got, truncated, err := s.RecentEvents(ctx, time.Hour, EventAny, EventCursor{})
		if !errors.Is(err, context.Canceled) || got != nil || truncated {
			t.Fatalf("RecentEvents on a cancelled context = %d event(s), truncated %t, %v, want only context.Canceled",
				len(got), truncated, err)
		}
	}
	if got, _, err := s.RecentEvents(testCtx(t), time.Hour, EventAny, EventCursor{}); err != nil || len(got) != 1 {
		t.Errorf("RecentEvents after cancelled calls = %d event(s), %v, want 1", len(got), err)
	}
}

// A failing read is an error with no partial result, and it gives its
// connection back.
func TestRecentEventsFailsCleanly(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	addEvents(t, s, eventRow{fixedTime.Unix(), "online", testMAC, nil})
	if _, err := s.db.ExecContext(testCtx(t), `ALTER TABLE devices RENAME TO gone`); err != nil {
		t.Fatalf("break the schema: %v", err)
	}
	for range maxOpenConns + 2 {
		got, truncated, err := s.RecentEvents(testCtx(t), time.Hour, EventAny, EventCursor{})
		if err == nil || got != nil || truncated {
			t.Fatalf("RecentEvents on a broken schema = %d event(s), truncated %t, %v, want only an error", len(got), truncated, err)
		}
	}
	if n := s.db.Stats().InUse; n != 0 {
		t.Errorf("%d connection(s) still in use after failed calls, want 0", n)
	}
}

// Reads do not wait for the other process's writes.
func TestRecentEventsWhileAnotherProcessWrites(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	path := dbPath(t)
	s, _ := openWith(t, path, quickOptions())
	addEvents(t, s, eventRow{fixedTime.Unix(), "online", testMAC, ptr("before")})

	other, err := sql.Open("sqlite", "file:"+path+"?_txlock=immediate")
	if err != nil {
		t.Fatalf("open the other process's handle: %v", err)
	}
	defer other.Close() //nolint:errcheck // test database.
	writer, err := other.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("take the write lock: %v", err)
	}
	defer writer.Rollback() //nolint:errcheck // released at the end of the test.
	if _, err := writer.ExecContext(ctx, `UPDATE events SET detail = 'uncommitted'`); err != nil {
		t.Fatalf("write under the lock: %v", err)
	}

	got, _, err := s.RecentEvents(ctx, time.Hour, EventAny, EventCursor{})
	if err != nil {
		t.Fatalf("RecentEvents while another process holds the write lock: unexpected error: %v", err)
	}
	if !slices.Equal(eventsOf(got), []string{"before"}) {
		t.Errorf("RecentEvents during an uncommitted write = %v, want the event as last committed", eventsOf(got))
	}
}

func TestRecentEventsOnClosedStore(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got, truncated, err := s.RecentEvents(testCtx(t), time.Hour, EventAny, EventCursor{}); err == nil || got != nil || truncated {
		t.Errorf("RecentEvents on a closed store = %d event(s), truncated %t, %v, want only an error", len(got), truncated, err)
	}
}

// Both queries walk the time index backwards and stop at the cap: they never
// sort, and never read events older than the window.
func TestRecentEventsQueriesUseTheTimeIndex(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	cutoff := fixedTime.Unix()
	plans := map[string][]any{
		`EXPLAIN QUERY PLAN ` + listRecentEvents:       {cutoff, MaxEvents + 1},
		`EXPLAIN QUERY PLAN ` + listRecentEventsOfType: {cutoff, "online", MaxEvents + 1},
	}
	for query, args := range plans {
		joined := queryPlan(t, s, query, args...)
		// The upper bound on ts is what steps over stored text without
		// reading it.
		index := "USING INDEX events_ts (ts>? AND ts<?)"
		if strings.Contains(query, "e.type = ?") {
			// A rare type in a flooded window is found without reading the flood.
			index = "USING INDEX events_type_ts (type=? AND ts>? AND ts<?)"
		}
		if !strings.Contains(joined, index) || strings.Contains(joined, "TEMP B-TREE") || strings.Contains(joined, "SCAN") {
			t.Errorf("query plan = %q, want a search %s with no scan and no sort", joined, index)
		}
	}
}

// queryPlan returns the steps of an EXPLAIN QUERY PLAN statement, joined.
func queryPlan(t *testing.T, s *Store, query string, args ...any) string {
	t.Helper()
	rows, err := s.db.QueryContext(testCtx(t), query, args...)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer rows.Close() //nolint:errcheck // read-only cursor.
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("explain: %v", err)
	}
	return strings.Join(plan, "; ")
}

// Migration 3 adds the index to a database at version 2 and keeps its rows.
func TestMigrationThreeIndexesEventsByType(t *testing.T) {
	t.Parallel()
	path := dbPath(t)
	old, err := openAt(t, path, migrations[:2])
	if err != nil {
		t.Fatalf("open at version 2: %v", err)
	}
	if got := names(t, old, "index"); slices.Contains(got, "events_type_ts") {
		t.Fatalf("version 2 already has events_type_ts: the fixture is wrong")
	}
	addEvents(t, old, eventRow{fixedTime.Unix(), "online", testMAC, ptr("kept")})
	if err := old.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s := mustOpen(t, path)
	if got := names(t, s, "index"); !slices.Contains(got, "events_type_ts") {
		t.Errorf("indexes after upgrading = %v, want events_type_ts among them", got)
	}
	if version, err := s.SchemaVersion(testCtx(t)); err != nil || version != len(migrations) || version < 3 {
		t.Errorf("SchemaVersion after upgrading = %d, %v, want %d", version, err, len(migrations))
	}
	got, _, err := s.RecentEvents(testCtx(t), time.Hour, EventOnline, EventCursor{})
	if err != nil || !slices.Equal(eventsOf(got), []string{"kept"}) {
		t.Errorf("RecentEvents(online) after upgrading = %v, %v, want the event that was there", eventsOf(got), err)
	}
}
