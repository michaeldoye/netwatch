package tools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/michaeldoye/netwatch/internal/clock"
	"github.com/michaeldoye/netwatch/internal/store"
)

// cursorAt returns the store's cursor for a stored time and id.
func cursorAt(t testing.TB, ts, id int64) store.EventCursor {
	t.Helper()
	c, err := store.ParseEventCursor(strconv.FormatInt(ts, 10) + ":" + strconv.FormatInt(id, 10))
	if err != nil {
		t.Fatalf("ParseEventCursor(%d:%d): %v", ts, id, err)
	}
	return c
}

func TestRecentEventsPassesTheCursorToTheStore(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		args RecentEventsArgs
		want eventsCall
	}{
		{"absent", RecentEventsArgs{}, eventsCall{24 * time.Hour, store.EventAny, store.EventCursor{}}},
		{"alone", RecentEventsArgs{Before: "1796464800:42"}, eventsCall{24 * time.Hour, store.EventAny, cursorAt(t, 1796464800, 42)}},
		{"with hours and a type", RecentEventsArgs{Hours: 6, Type: "offline", Before: "1796464800:42"},
			eventsCall{6 * time.Hour, store.EventOffline, cursorAt(t, 1796464800, 42)}},
		{"zero is a position, not absence", RecentEventsArgs{Before: "0:0"}, eventsCall{24 * time.Hour, store.EventAny, cursorAt(t, 0, 0)}},
		{"negative numbers", RecentEventsArgs{Before: "-7:-9"}, eventsCall{24 * time.Hour, store.EventAny, cursorAt(t, -7, -9)}},
		{"the largest", RecentEventsArgs{Before: "9223372036854775807:9223372036854775807"},
			eventsCall{24 * time.Hour, store.EventAny, cursorAt(t, 1<<63-1, 1<<63-1)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeStore{}
			tl, _ := newTools(t, fake)
			if _, err := tl.RecentEvents(testCtx(t), tt.args); err != nil {
				t.Fatalf("RecentEvents(%+v): unexpected error: %v", tt.args, err)
			}
			if got := fake.eventsCalls(); !reflect.DeepEqual(got, []eventsCall{tt.want}) {
				t.Errorf("RecentEvents(%+v) asked the store for %v, want one call for %v", tt.args, got, tt.want)
			}
		})
	}
}

const invalidEventCursorMessage = "before must be the 'next' value of an earlier result, unchanged"

// The tool and the store describe the cursor in the same words.
func TestInvalidEventCursorMessageMatchesTheStore(t *testing.T) {
	t.Parallel()
	if got := store.ErrInvalidEventCursor.Error(); got != invalidEventCursorMessage {
		t.Errorf("store.ErrInvalidEventCursor says %q, the tool says %q: they describe one argument", got, invalidEventCursorMessage)
	}
}

func TestRecentEventsRejectsBadCursor(t *testing.T) {
	t.Parallel()
	tests := []string{
		":", "1", "1:", ":1", "1:2:3", " 1:2", "1:2 ", "1:2\n", "1:2\x00", "+1:2", "01:2", "1:02", "-0:1",
		"1.5:2", "1e3:2", "0x1f:2", "ts:id", "next", "null", "9223372036854775808:1", "1:-9223372036854775809",
		"1:2' OR '1'='1", "1:2; DROP TABLE events; --", "$(reboot)", "-oN:1", "../../etc/passwd", "http://example.com/:1",
		"\xff:1", "\xef\xbc\x91:2",
		strings.Repeat("9", 1<<16) + ":1",
	}
	for i, before := range tests {
		t.Run(fmt.Sprintf("case %d", i), func(t *testing.T) {
			t.Parallel()
			fake := &fakeStore{}
			tl, logs := newTools(t, fake)
			got, err := tl.RecentEvents(testCtx(t), RecentEventsArgs{Hours: 1, Before: before})
			var agentErr *AgentError
			if !errors.As(err, &agentErr) || err.Error() != invalidEventCursorMessage {
				t.Errorf("RecentEvents(before %.40q) error = %v, want an AgentError saying exactly %q", before, err, invalidEventCursorMessage)
			}
			if !reflect.DeepEqual(got, RecentEventsResult{}) {
				t.Errorf("RecentEvents(before %.40q) returned %+v with its error, want the zero value", before, got)
			}
			if calls := fake.eventsCalls(); len(calls) != 0 {
				t.Errorf("RecentEvents(before %.40q) reached the store with %v, want no call", before, calls)
			}
			// A refused argument is the agent's mistake, not a fault to log,
			// and the value is never written anywhere.
			if logs.String() != "" {
				t.Errorf("RecentEvents(before %.40q) logged %q, want nothing", before, logs.String())
			}
		})
	}
}

// Arguments are checked in a fixed order, so the message for two bad ones
// does not depend on anything else.
func TestRecentEventsChecksTypeBeforeCursor(t *testing.T) {
	t.Parallel()
	fake := &fakeStore{}
	tl, _ := newTools(t, fake)
	_, err := tl.RecentEvents(testCtx(t), RecentEventsArgs{Type: "nonsense", Before: "nonsense"})
	if err == nil || err.Error() != invalidEventTypeMessage || len(fake.eventsCalls()) != 0 {
		t.Errorf("RecentEvents with a bad type and a bad cursor = %v, want %q and no store call", err, invalidEventTypeMessage)
	}
}

// pagedEvents returns n small events, newest first, each with its cursor.
func pagedEvents(t testing.TB, n int) []store.Event {
	t.Helper()
	events := make([]store.Event, n)
	for i := range events {
		ts, id := fixedTime.Unix()-int64(i), int64(n-i)
		events[i] = store.Event{ID: id, Time: time.Unix(ts, 0).UTC(), Type: "online", Cursor: cursorAt(t, ts, id)}
	}
	return events
}

func TestRecentEventsNext(t *testing.T) {
	t.Parallel()
	t.Run("a complete list has none", func(t *testing.T) {
		t.Parallel()
		tl, _ := newTools(t, eventsReturning(pagedEvents(t, 3), false, nil))
		got, err := tl.RecentEvents(testCtx(t), RecentEventsArgs{})
		if err != nil || got.Truncated || got.Next != "" {
			t.Fatalf("RecentEvents = truncated %t, next %q, %v, want a complete list with no next", got.Truncated, got.Next, err)
		}
		// The key is left out, not sent empty.
		if encoded, err := json.Marshal(got); err != nil || strings.Contains(string(encoded), "next") {
			t.Errorf("the result encodes as %s, %v, want no next key", encoded, err)
		}
	})
	t.Run("the store's row cap", func(t *testing.T) {
		t.Parallel()
		events := pagedEvents(t, 3)
		tl, _ := newTools(t, eventsReturning(events, true, nil))
		got, err := tl.RecentEvents(testCtx(t), RecentEventsArgs{})
		want := strconv.FormatInt(fixedTime.Unix()-2, 10) + ":1"
		if err != nil || !got.Truncated || got.Next != want {
			t.Fatalf("RecentEvents = truncated %t, next %q, %v, want truncated with next %q, the last event listed", got.Truncated, got.Next, err, want)
		}
		encoded, err := json.Marshal(got)
		if suffix := `],"truncated":true,"next":"` + want + `"}`; err != nil || !strings.HasSuffix(string(encoded), suffix) {
			t.Errorf("the result encodes as %s, %v, want it to end %s", encoded, err, suffix)
		}
	})
	t.Run("the byte budget", func(t *testing.T) {
		t.Parallel()
		events := hostileEvents(store.MaxEvents)
		for i := range events {
			events[i].Cursor = cursorAt(t, 5000-int64(i), events[i].ID)
		}
		tl, _ := newTools(t, eventsReturning(events, false, nil))
		got, err := tl.RecentEvents(testCtx(t), RecentEventsArgs{})
		if err != nil || !got.Truncated || len(got.Events) == 0 || len(got.Events) >= len(events) {
			t.Fatalf("RecentEvents = %d event(s), truncated %t, %v, want a list cut by the byte budget", len(got.Events), got.Truncated, err)
		}
		// next is the last event listed, not the last the store returned.
		if want := events[len(got.Events)-1].Cursor.String(); got.Next != want {
			t.Errorf("next = %q, want %q, the cursor of event %d of %d", got.Next, want, len(got.Events), len(events))
		}
	})
	t.Run("a page asked for with a cursor", func(t *testing.T) {
		t.Parallel()
		events := pagedEvents(t, 2)
		tl, _ := newTools(t, eventsReturning(events, true, nil))
		got, err := tl.RecentEvents(testCtx(t), RecentEventsArgs{Before: "9999999999:5"})
		if want := events[1].Cursor.String(); err != nil || got.Next != want {
			t.Errorf("next = %q, %v, want %q: it comes from the events listed, not from the argument", got.Next, err, want)
		}
	})
}

// The budget holds with the longest next there is, wherever the cut lands.
func TestRecentEventsByteBudgetIncludesNext(t *testing.T) {
	t.Parallel()
	const longest = "-9223372036854775808:-9223372036854775808"
	lowest, err := store.ParseEventCursor(longest)
	if err != nil {
		t.Fatalf("ParseEventCursor(%q): %v", longest, err)
	}
	events := make([]store.Event, 4000)
	for i := range events {
		events[i] = store.Event{ID: int64(i), Time: fixedTime, Type: "online", Cursor: lowest}
	}
	for pad := 0; pad <= 160; pad += 7 {
		events[0].Detail = strings.Repeat("a", pad) // moves where the cut lands.
		tl, _ := newTools(t, eventsReturning(events, false, nil))
		got, err := tl.RecentEvents(testCtx(t), RecentEventsArgs{})
		if err != nil {
			t.Fatalf("RecentEvents: unexpected error: %v", err)
		}
		encoded, err := json.Marshal(got)
		if err != nil || len(encoded) > MaxResultBytes || got.Next != longest {
			t.Fatalf("with %d bytes of padding the result encodes to %d bytes, next %q, %v, want at most %d with next %q",
				pad, len(encoded), got.Next, err, MaxResultBytes, longest)
		}
	}
}

// The gap the cursor closes, end to end: against the real store, with far
// more than one page of newer events, the oldest event in the window is
// reached by passing each next back as before. Small events are cut by the
// store's row cap, hostile-sized ones by the byte budget; both page through,
// with and without a type filter, and no event is listed twice or missed.
func TestRecentEventsReachesTheOldestEventByFollowingNext(t *testing.T) {
	t.Parallel()
	const rows = 2*store.MaxEvents + 57
	for name, detail := range map[string]string{
		"cut by the row cap":     "flap",
		"cut by the byte budget": strings.Repeat("<", 512),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "netwatch.db")
			s, err := store.Open(testCtx(t), path, clock.NewFake(fixedTime))
			if err != nil {
				t.Fatalf("store.Open: %v", err)
			}
			t.Cleanup(func() {
				if err := s.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			})
			raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(10000)")
			if err != nil {
				t.Fatalf("open a second handle: %v", err)
			}
			defer raw.Close() //nolint:errcheck // test handle.
			tx, err := raw.BeginTx(testCtx(t), nil)
			if err != nil {
				t.Fatalf("begin: %v", err)
			}
			defer tx.Rollback() //nolint:errcheck // a no-op after Commit.
			const insertEv = `INSERT INTO events (ts, type, mac, detail) VALUES (?, ?, ?, ?)`
			now := fixedTime.Unix()
			// Id 1 is the event a flood must not hide: the oldest in the window.
			if _, err := tx.ExecContext(testCtx(t), insertEv, now-3000, "new_device", "aa:00:00:00:00:66", "the real newcomer"); err != nil {
				t.Fatalf("insert the oldest event: %v", err)
			}
			// Then the flood, newer, four events to a second so that pages end
			// inside a second, alternating between two types.
			var wantAll, wantOffline []int64
			for i := range int64(rows) {
				typ := "online"
				if i%2 == 1 {
					typ = "offline"
					wantOffline = append(wantOffline, i+2)
				}
				wantAll = append(wantAll, i+2)
				if _, err := tx.ExecContext(testCtx(t), insertEv, now-1000+i/4, typ, "aa:00:00:00:00:01", detail); err != nil {
					t.Fatalf("insert flood event %d: %v", i, err)
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatalf("commit: %v", err)
			}
			// Newest first: the highest id first, and the newcomer last.
			slices.Reverse(wantAll)
			slices.Reverse(wantOffline)
			wantAll = append(wantAll, 1)

			tl, _ := newTools(t, s)
			tests := []struct {
				typ      string
				want     []int64
				wantLast string
			}{
				{"", wantAll, "new_device"},
				{"offline", wantOffline, "offline"},
				{"new_device", []int64{1}, "new_device"},
			}
			for _, tt := range tests {
				var (
					ids   []int64
					last  Event
					pages int
					args  = RecentEventsArgs{Hours: 1, Type: tt.typ}
				)
				for {
					pages++
					if pages > 100 {
						t.Fatalf("type %q: still truncated after %d pages: next does not advance", tt.typ, pages)
					}
					got, err := tl.RecentEvents(testCtx(t), args)
					if err != nil {
						t.Fatalf("type %q page %d (before %q): unexpected error: %v", tt.typ, pages, args.Before, err)
					}
					if encoded, err := json.Marshal(got); err != nil || len(encoded) > MaxResultBytes {
						t.Fatalf("type %q page %d encodes to %d bytes, %v, want at most %d", tt.typ, pages, len(encoded), err, MaxResultBytes)
					}
					for _, e := range got.Events {
						ids = append(ids, e.ID)
						last = e
					}
					if got.Truncated != (got.Next != "") {
						t.Fatalf("type %q page %d: truncated %t with next %q, want next exactly when truncated", tt.typ, pages, got.Truncated, got.Next)
					}
					if !got.Truncated {
						break
					}
					if len(got.Events) == 0 {
						t.Fatalf("type %q page %d is truncated but lists nothing", tt.typ, pages)
					}
					args.Before = got.Next
				}
				if !slices.Equal(ids, tt.want) {
					t.Errorf("type %q: %d pages listed %d event(s), want %d, each once and newest first\n got  %v\n want %v",
						tt.typ, pages, len(ids), len(tt.want), ids, tt.want)
				}
				if last.Type != tt.wantLast {
					t.Errorf("type %q: the last event reached is %+v, want one of type %s", tt.typ, last, tt.wantLast)
				}
				if tt.typ == "" && (last.ID != 1 || last.Detail != "the real newcomer") {
					t.Errorf("the oldest event reached is %+v, want the newcomer with id 1", last)
				}
				if len(tt.want) > store.MaxEvents && pages < 2 {
					t.Errorf("type %q: %d events came in %d page(s): the fixture did not page", tt.typ, len(tt.want), pages)
				}
			}
		})
	}
}

func FuzzRecentEventsBefore(f *testing.F) {
	for _, seed := range []string{
		"", "0:0", "1796464800:42", "-5:7", "9223372036854775807:9223372036854775807",
		"-9223372036854775808:-9223372036854775808", "01:2", "+1:2", "1:2 ", " 1:2", "1:2:3", "-0:0", ":",
		"9223372036854775808:0", "1:2' OR 1=1 --", "\x00", "\xff", "next",
	} {
		f.Add(seed)
	}
	// More hostile rows than the byte budget holds, so every accepted call
	// must also produce a next.
	hostile := hostileEvents(40)
	for i := range hostile {
		hostile[i].Cursor = cursorAt(f, -int64(i), hostile[i].ID)
	}
	f.Fuzz(func(t *testing.T, before string) {
		fake := eventsReturning(hostile, false, nil)
		tl, err := New(Config{Store: fake, Log: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		got, err := tl.RecentEvents(context.Background(), RecentEventsArgs{Before: before})
		if encoded, encErr := json.Marshal(got); encErr != nil || len(encoded) > MaxResultBytes {
			t.Fatalf("RecentEvents(before %q) encodes to %d bytes, %v, want at most %d", before, len(encoded), encErr, MaxResultBytes)
		}
		calls := fake.eventsCalls()
		if err != nil {
			// Refused: the fixed message, nothing returned, the store not asked.
			if err.Error() != invalidEventCursorMessage || len(calls) != 0 || !reflect.DeepEqual(got, RecentEventsResult{}) {
				t.Fatalf("RecentEvents(before %q) = %+v, %v with store calls %v, want the fixed refusal alone", before, got, err, calls)
			}
			return
		}
		// Accepted: the store was asked once, for exactly the position
		// written, and that position has no other spelling.
		if len(calls) != 1 || calls[0].before.String() != before || calls[0].before.IsZero() != (before == "") {
			t.Fatalf("RecentEvents(before %q) asked the store %v, want one call for that position", before, calls)
		}
		// The next handed out is itself an acceptable before.
		if !got.Truncated || got.Next == "" {
			t.Fatalf("RecentEvents(before %q) = truncated %t, next %q, want a cut list with a next", before, got.Truncated, got.Next)
		}
		if _, err := store.ParseEventCursor(got.Next); err != nil {
			t.Fatalf("RecentEvents(before %q) handed out next %q, which is not a cursor: %v", before, got.Next, err)
		}
	})
}

// A cut list with nothing in it would be a dead end: truncated, and no next
// to continue from. The store's caps make it impossible (one event is about
// 8 KB of a 256 KiB budget), so if it ever happens a cap was broken, and the
// agent is told of a fault rather than handed a list it cannot continue.
func TestRecentEventsNeverReturnsACutListWithNothingInIt(t *testing.T) {
	t.Parallel()
	tooBig := store.Event{ID: 1, Time: fixedTime, Type: "online", Detail: strings.Repeat("a", MaxResultBytes)}
	for name, fake := range map[string]*fakeStore{
		"the store says truncated and returns nothing": eventsReturning([]store.Event{}, true, nil),
		"the first event alone is over the budget":     eventsReturning([]store.Event{tooBig}, false, nil),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tl, logs := newTools(t, fake)
			got, err := tl.RecentEvents(testCtx(t), RecentEventsArgs{})
			var agentErr *AgentError
			if !errors.As(err, &agentErr) || err.Error() != "internal error" || !reflect.DeepEqual(got, RecentEventsResult{}) {
				t.Errorf("RecentEvents = %d event(s), truncated %t, %v, want only the internal-error message", len(got.Events), got.Truncated, err)
			}
			if out := logs.String(); !strings.Contains(out, "level=ERROR") || !strings.Contains(out, "tool=recent_events") || strings.Contains(out, "aaaa") {
				t.Errorf("log = %.200q, want the fault logged at ERROR against tool=recent_events, without the event's text", out)
			}
		})
	}
}
