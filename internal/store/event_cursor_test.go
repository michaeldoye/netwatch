package store

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// cur builds the cursor that sits at an event with this stored time and id.
func cur(ts, id int64) EventCursor { return EventCursor{ts: ts, id: id, set: true} }

func TestParseEventCursor(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in   string
		want EventCursor
	}{
		{"0:0", cur(0, 0)},
		{"1796464800:42", cur(1796464800, 42)},
		{"-5:7", cur(-5, 7)},
		{"7:-5", cur(7, -5)},
		{"9223372036854775807:9223372036854775807", cur(math.MaxInt64, math.MaxInt64)},
		{"-9223372036854775808:-9223372036854775808", cur(math.MinInt64, math.MinInt64)},
	}
	for _, tt := range tests {
		got, err := ParseEventCursor(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("ParseEventCursor(%q) = %+v, %v, want %+v", tt.in, got, err, tt.want)
			continue
		}
		if got.String() != tt.in || got.IsZero() {
			t.Errorf("ParseEventCursor(%q) prints as %q, zero %t, want itself and not zero", tt.in, got.String(), got.IsZero())
		}
	}
}

func TestParseEventCursorRejects(t *testing.T) {
	t.Parallel()
	for _, in := range []string{
		"", ":", "1", "1:", ":1", "1:2:3", "1::2", "1;2", "1,2", "1 2",
		" 1:2", "1:2 ", "1 :2", "1: 2", "1:2\n", "1:2\x00", "\t1:2",
		"+1:2", "1:+2", "01:2", "1:02", "00:0", "-0:1", "1:-0", "--1:2", "-:1", "1:-",
		"1.0:2", "1e3:2", "0x10:2", "1_000:2", "a:b", "ts:id", "NaN:1", "1:Inf",
		"9223372036854775808:1", "1:9223372036854775808",
		"-9223372036854775809:1", "1:-9223372036854775809",
		"99999999999999999999999999:1",
		"\xef\xbc\x91:2",     // a full-width digit one
		"\xd9\xa1:\xd9\xa2",  // Arabic-Indic digits
		"1\xef\xbc\x9a2",     // a full-width colon
		"1:2' OR 1=1 --",     // SQL
		"1:2; DROP TABLE x;", // more SQL
		strings.Repeat("1", 10_000) + ":1",
		"1:" + strings.Repeat("1", 10_000),
		strings.Repeat(":", 10_000),
	} {
		got, err := ParseEventCursor(in)
		if !errors.Is(err, ErrInvalidEventCursor) || got != (EventCursor{}) {
			t.Errorf("ParseEventCursor(%.40q) = %+v, %v, want the zero cursor and ErrInvalidEventCursor", in, got, err)
		}
	}
	// The message is fixed: it never repeats what was rejected.
	const fixed = "before must be the 'next' value of an earlier result, unchanged"
	if _, err := ParseEventCursor("secret-looking:input"); err == nil || err.Error() != fixed {
		t.Errorf("ParseEventCursor error = %v, want exactly %q", err, fixed)
	}
}

// The zero cursor is "no cursor": it prints as nothing, and nothing parses
// to it.
func TestZeroEventCursor(t *testing.T) {
	t.Parallel()
	var zero EventCursor
	if !zero.IsZero() || zero.String() != "" {
		t.Errorf("the zero cursor: IsZero %t, prints as %q, want true and nothing", zero.IsZero(), zero.String())
	}
	if c := cur(0, 0); c.IsZero() || c.String() != "0:0" {
		t.Errorf("the cursor at 0:0: IsZero %t, prints as %q, want false and 0:0", c.IsZero(), c.String())
	}
}

func FuzzParseEventCursor(f *testing.F) {
	for _, seed := range []string{
		"", "0:0", "1796464800:42", "-5:7", "01:2", "+1:2", "1:2 ", "1:2:3", "-0:0", ":",
		"9223372036854775807:9223372036854775807", "9223372036854775808:0", "\x00",
	} {
		f.Add(seed, int64(0), int64(0))
	}
	f.Add("1:1", int64(math.MinInt64), int64(math.MaxInt64))
	f.Fuzz(func(t *testing.T, in string, ts, id int64) {
		got, err := ParseEventCursor(in)
		switch {
		case err == nil:
			// An accepted cursor has exactly one spelling, and it is short.
			if got.IsZero() || got.String() != in || len(in) > maxEventCursorLen {
				t.Fatalf("ParseEventCursor(%q) accepted it as %+v, which prints as %q", in, got, got.String())
			}
		case !errors.Is(err, ErrInvalidEventCursor) || got != (EventCursor{}):
			t.Fatalf("ParseEventCursor(%q) = %+v, %v, want the zero cursor and ErrInvalidEventCursor", in, got, err)
		}

		// Every position the store can hand out is accepted back unchanged.
		handed := cur(ts, id)
		back, err := ParseEventCursor(handed.String())
		if err != nil || back != handed || len(handed.String()) > maxEventCursorLen {
			t.Fatalf("the cursor at %d, %d prints as %q and parses back as %+v, %v", ts, id, handed.String(), back, err)
		}
		want := strconv.FormatInt(ts, 10) + ":" + strconv.FormatInt(id, 10)
		if handed.String() != want {
			t.Fatalf("the cursor at %d, %d prints as %q, want %q", ts, id, handed.String(), want)
		}
	})
}

// allPages follows the cursor through the last hour, from the newest event until a page says it is
// the last, and returns every event seen and the number of pages.
func allPages(t *testing.T, s *Store, typ EventType) (events []Event, pages int) {
	t.Helper()
	var before EventCursor
	for pages = 1; ; pages++ {
		if pages > 50 {
			t.Fatalf("RecentEvents(%v) was still truncated after %d pages: the cursor does not advance", typ, pages)
		}
		got, truncated, err := s.RecentEvents(testCtx(t), time.Hour, typ, before)
		if err != nil {
			t.Fatalf("RecentEvents(%v) page %d: unexpected error: %v", typ, pages, err)
		}
		events = append(events, got...)
		if !truncated {
			return events, pages
		}
		if len(got) != MaxEvents {
			t.Fatalf("RecentEvents(%v) page %d was truncated with %d event(s), want %d", typ, pages, len(got), MaxEvents)
		}
		before = got[len(got)-1].Cursor
	}
}

func idsOf(events []Event) []int64 {
	out := make([]int64, len(events))
	for i, e := range events {
		out[i] = e.ID
	}
	return out
}

// The gap the cursor closes: with more than MaxEvents newer events, the
// oldest event in the window is still reached, once and in order, with and
// without a type filter. Several events share each second, so page ends fall
// inside a second, and ids do not rise with time, so the order is proved to
// be by time and then id.
func TestRecentEventsCursorReachesEveryEvent(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	const rows = 2*MaxEvents + 57

	type key struct{ ts, id int64 }
	var all, online []key
	// Even seconds are inserted first and odd seconds after, three events to
	// a second: the newest event does not have the highest id.
	var id int64
	for _, parity := range []int64{0, 1} {
		for i := range int64(rows) {
			sec := i / 3
			if sec%2 != parity {
				continue
			}
			id++
			typ := "offline"
			if i%2 == 0 {
				typ = "online"
				online = append(online, key{now - sec, id})
			}
			all = append(all, key{now - sec, id})
			addEvents(t, s, eventRow{now - sec, typ, testMAC, nil})
		}
	}
	// One event just outside the window must never be reached.
	addEvents(t, s, eventRow{now - hourSec - 1, "online", testMAC, ptr("outside")})

	newestFirst := func(keys []key) []int64 {
		slices.SortFunc(keys, func(a, b key) int {
			return cmp.Or(cmp.Compare(b.ts, a.ts), cmp.Compare(b.id, a.id))
		})
		ids := make([]int64, len(keys))
		for i, k := range keys {
			ids[i] = k.id
		}
		return ids
	}
	tests := []struct {
		typ       EventType
		want      []int64
		wantPages int
	}{
		{EventAny, newestFirst(all), 3},
		{EventOnline, newestFirst(online), 2},
	}
	for _, tt := range tests {
		got, pages := allPages(t, s, tt.typ)
		if !slices.Equal(idsOf(got), tt.want) {
			t.Errorf("RecentEvents(%v) over %d pages gave %d event(s) with ids\n  %v\nwant %d with ids\n  %v",
				tt.typ, pages, len(got), idsOf(got), len(tt.want), tt.want)
		}
		if pages != tt.wantPages {
			t.Errorf("RecentEvents(%v) took %d pages for %d events, want %d", tt.typ, pages, len(tt.want), tt.wantPages)
		}
	}
}

// Every event carries the cursor that continues after it, built from the
// stored integers.
func TestRecentEventsSetsEachEventsCursor(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addEvents(t, s,
		eventRow{now - 5, "online", testMAC, nil},
		eventRow{now, "offline", testMAC, nil},
	)
	got, _, err := s.RecentEvents(testCtx(t), time.Hour, EventAny, EventCursor{})
	if err != nil || len(got) != 2 {
		t.Fatalf("RecentEvents = %d event(s), %v, want 2", len(got), err)
	}
	if got[0].Cursor != cur(now, 2) || got[1].Cursor != cur(now-5, 1) {
		t.Errorf("cursors = %v and %v, want %v and %v", got[0].Cursor, got[1].Cursor, cur(now, 2), cur(now-5, 1))
	}
}

func TestRecentEventsCursorBounds(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addEvents(t, s,
		eventRow{now - 2*hourSec, "online", testMAC, ptr("outside the window")}, // id 1
		eventRow{now - 100, "online", testMAC, ptr("old")},                      // id 2
		eventRow{now - 50, "offline", testMAC, ptr("tie one")},                  // id 3
		eventRow{now - 50, "online", testMAC, ptr("tie two")},                   // id 4
		eventRow{now - 50, "online", testMAC, ptr("tie three")},                 // id 5
		eventRow{now, "online", testMAC, ptr("new")},                            // id 6
		eventRow{now + 500, "online", testMAC, ptr("ahead of the clock")},       // id 7
	)
	tests := []struct {
		name   string
		before EventCursor
		typ    EventType
		want   []string
	}{
		{"no cursor", EventCursor{}, EventAny, []string{"ahead of the clock", "new", "tie three", "tie two", "tie one", "old"}},
		{"far in the future is no restriction", cur(math.MaxInt64, math.MaxInt64), EventAny, []string{"ahead of the clock", "new", "tie three", "tie two", "tie one", "old"}},
		{"the event at the cursor is left out", cur(now+500, 7), EventAny, []string{"new", "tie three", "tie two", "tie one", "old"}},
		{"a higher id in the same second is still listed", cur(now, 7), EventAny, []string{"new", "tie three", "tie two", "tie one", "old"}},
		{"between two seconds", cur(now-1, 0), EventAny, []string{"tie three", "tie two", "tie one", "old"}},
		{"above every id in a second", cur(now-50, math.MaxInt64), EventAny, []string{"tie three", "tie two", "tie one", "old"}},
		{"inside a second", cur(now-50, 5), EventAny, []string{"tie two", "tie one", "old"}},
		{"inside a second, lower", cur(now-50, 4), EventAny, []string{"tie one", "old"}},
		{"at the lowest id of a second", cur(now-50, 3), EventAny, []string{"old"}},
		{"below every id in a second", cur(now-50, math.MinInt64), EventAny, []string{"old"}},
		{"a position no event holds", cur(now-75, 999), EventAny, []string{"old"}},
		{"at the oldest event in the window", cur(now-100, 2), EventAny, []string{}},
		{"the cursor never widens the window", cur(now-hourSec, 0), EventAny, []string{}},
		{"before the window", cur(now-3*hourSec, 5), EventAny, []string{}},
		{"a negative time", cur(-1, -1), EventAny, []string{}},
		{"the lowest position", cur(math.MinInt64, math.MinInt64), EventAny, []string{}},
		{"with a type filter", cur(now-50, 5), EventOnline, []string{"tie two", "old"}},
		{"with a type filter, at the cursor's own type", cur(now-50, 4), EventOnline, []string{"old"}},
		{"with a type filter and no match", cur(now-50, 3), EventOffline, []string{}},
	}
	for _, tt := range tests {
		got, truncated, err := s.RecentEvents(testCtx(t), time.Hour, tt.typ, tt.before)
		if err != nil {
			t.Errorf("RecentEvents(%s): unexpected error: %v", tt.name, err)
			continue
		}
		if got == nil || !slices.Equal(eventsOf(got), tt.want) || truncated {
			t.Errorf("RecentEvents(%s, before %v) = %v (nil %t), truncated %t, want %v",
				tt.name, tt.before, eventsOf(got), got == nil, truncated, tt.want)
		}
	}
}

// The time an event shows is clamped to the year 9999, but its cursor is
// not: events stamped beyond that are paged through like any others, and
// the cursor of one does not skip the rest.
func TestRecentEventsCursorUsesTheStoredTimeNotTheTimeShown(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	const beyond = int64(maxUnixTime) + 1000
	addEvents(t, s,
		eventRow{beyond, "online", testMAC, ptr("beyond")},
		eventRow{beyond + 10, "online", testMAC, ptr("further")},
		eventRow{int64(math.MaxInt64), "online", testMAC, ptr("the last second there is")},
	)
	first, _, err := s.RecentEvents(testCtx(t), time.Hour, EventAny, EventCursor{})
	if err != nil || len(first) != 3 {
		t.Fatalf("RecentEvents = %d event(s), %v, want 3", len(first), err)
	}
	if first[0].Cursor != cur(math.MaxInt64, 3) || first[0].Time != at(maxUnixTime) {
		t.Errorf("the newest event has cursor %v and time %v, want %v and the clamped %v",
			first[0].Cursor, first[0].Time, cur(math.MaxInt64, 3), at(maxUnixTime))
	}
	want := [][]string{{"further", "beyond"}, {"beyond"}, {}}
	for i, e := range first {
		got, _, err := s.RecentEvents(testCtx(t), time.Hour, EventAny, e.Cursor)
		if err != nil || !slices.Equal(eventsOf(got), want[i]) {
			t.Errorf("RecentEvents before %v = %v, %v, want %v", e.Cursor, eventsOf(got), err, want[i])
		}
	}
}

// A stored time that is not a number is never listed, with a cursor as
// without one.
func TestRecentEventsCursorStepsOverStoredText(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addEvents(t, s,
		eventRow{"not a time", "online", testMAC, ptr("text")},
		eventRow{[]byte{0xff}, "online", testMAC, ptr("blob")},
		eventRow{now, "online", testMAC, ptr("real")},
	)
	got, _, err := s.RecentEvents(testCtx(t), time.Hour, EventAny, cur(math.MaxInt64, math.MaxInt64))
	if err != nil || !slices.Equal(eventsOf(got), []string{"real"}) {
		t.Errorf("RecentEvents before the last position = %v, %v, want only the event with a real time", eventsOf(got), err)
	}
}

// A page costs no more than the first: the same index, walked backwards from
// the cursor's second, with no sort.
func TestRecentEventsCursorQueriesUseTheTimeIndex(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	cutoff := fixedTime.Unix()
	c := cur(cutoff+100, 5)
	plans := map[string][]any{
		`EXPLAIN QUERY PLAN ` + listRecentEventsBefore:       {cutoff, c.ts, c.ts, c.id, MaxEvents + 1},
		`EXPLAIN QUERY PLAN ` + listRecentEventsOfTypeBefore: {cutoff, c.ts, "online", c.ts, c.id, MaxEvents + 1},
	}
	for query, args := range plans {
		joined := queryPlan(t, s, query, args...)
		index := "USING INDEX events_ts (ts>? AND ts<?)"
		if strings.Contains(query, "e.type = ?") {
			index = "USING INDEX events_type_ts (type=? AND ts>? AND ts<?)"
		}
		if !strings.Contains(joined, index) || strings.Contains(joined, "TEMP B-TREE") || strings.Contains(joined, "SCAN") {
			t.Errorf("query plan = %q, want a search %s with no scan and no sort", joined, index)
		}
	}
}

// A cursor holds whole seconds, so a stored time with a fraction (possible
// only in an adopted database) has no position a cursor can name: following
// one past such a row would skip its neighbours. Such events are therefore
// not listed at all, on the first page or any other, and the events with
// whole times around them are each reached once.
func TestRecentEventsPagingIsNotDisturbedByFractionalTimes(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	var want []int64
	var id int64
	// Oldest first. In every second: a whole time, three fractions above it,
	// then another whole time, so fractions sit between events that tie.
	const seconds = MaxEvents + 30
	for sec := int64(seconds); sec > 0; sec-- {
		base := now - sec
		for _, ts := range []any{base, float64(base) + 0.9, float64(base) + 0.5, float64(base) + 0.2, base} {
			id++
			detail := "fraction"
			if _, whole := ts.(int64); whole {
				detail = "whole"
				want = append(want, id)
			}
			addEvents(t, s, eventRow{ts, "online", testMAC, ptr(detail)})
		}
	}
	// Whole times, newest first: within a second the higher id first.
	slices.Reverse(want)

	for _, typ := range []EventType{EventAny, EventOnline} {
		got, pages := allPages(t, s, typ)
		if !slices.Equal(idsOf(got), want) {
			t.Errorf("RecentEvents(%v) over %d pages listed %d event(s), want the %d with whole times, each once\n got  %v\n want %v",
				typ, pages, len(got), len(want), idsOf(got), want)
		}
		if pages != 3 {
			t.Errorf("RecentEvents(%v) took %d pages, want 3: the fixture must page", typ, pages)
		}
		for _, e := range got {
			if e.Detail != "whole" {
				t.Fatalf("RecentEvents(%v) listed event %d, whose stored time has a fraction", typ, e.ID)
			}
		}
	}
}

// A flood stamped with one second is the worst case for a page: the events
// of that second already listed are stepped over again. Every event is still
// reached once, in id order, and the events behind the flood are reached too.
func TestRecentEventsPagesThroughAFloodInOneSecond(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	const flood = 25*MaxEvents + 13
	addEvents(t, s, eventRow{now - 10, "new_device", testMAC, ptr("behind the flood")})
	tx, err := s.db.BeginTx(testCtx(t), nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit.
	for range flood {
		if _, err := tx.ExecContext(testCtx(t),
			`INSERT INTO events (ts, type, mac, detail) VALUES (?, 'online', ?, NULL)`, now, testMAC); err != nil {
			t.Fatalf("insert flood: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	got, pages := allPages(t, s, EventAny)
	if len(got) != flood+1 || pages != 26 {
		t.Fatalf("RecentEvents listed %d event(s) in %d pages, want %d in 26", len(got), pages, flood+1)
	}
	for i, e := range got {
		if want := int64(flood + 1 - i); e.ID != want {
			t.Fatalf("event %d has id %d, want %d: each event once, highest id first", i, e.ID, want)
		}
	}
	if last := got[len(got)-1]; last.Detail != "behind the flood" {
		t.Errorf("the last event reached is %+v, want the one behind the flood", last)
	}

	// The same walk with a type filter, over the other index: the flood
	// alone, since the event behind it is of another type.
	got, pages = allPages(t, s, EventOnline)
	if len(got) != flood || pages != 26 {
		t.Fatalf("RecentEvents(online) listed %d event(s) in %d pages, want %d in 26", len(got), pages, flood)
	}
	for i, e := range got {
		if want := int64(flood + 1 - i); e.ID != want {
			t.Fatalf("online event %d has id %d, want %d: each event once, highest id first", i, e.ID, want)
		}
	}
}
