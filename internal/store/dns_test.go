package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/michaeldoye/netwatch/internal/netid"
)

const otherMAC = "aa:00:00:00:00:02"

// dnsRow is one row to insert. The fields take any stored type; a nil mac
// stores NULL.
type dnsRow struct {
	ts      any
	mac     any
	domain  any
	blocked any
}

func addDNS(t *testing.T, s *Store, rows ...dnsRow) {
	t.Helper()
	ctx := testCtx(t)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	for _, r := range rows {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO dns_queries (ts, mac, domain, blocked) VALUES (?, ?, ?, ?)`,
			r.ts, r.mac, r.domain, r.blocked); err != nil {
			t.Fatalf("insert query for %v: %v", r.domain, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

func TestClampTop(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   int
		want int
	}{
		{"most negative", -1 << 63, 1},
		{"negative", -5, 1},
		{"zero", 0, 1},
		{"minimum", 1, 1},
		{"prototype default", 25, 25},
		{"maximum", MaxTopDomains, MaxTopDomains},
		{"maximum plus one", MaxTopDomains + 1, MaxTopDomains},
		{"largest", 1<<63 - 1, MaxTopDomains},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ClampTop(tt.in); got != tt.want {
				t.Errorf("ClampTop(%d) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
	if MaxTopDomains != 100 {
		t.Errorf("MaxTopDomains = %d, want 100 as in the prototype", MaxTopDomains)
	}
}

func FuzzClampTop(f *testing.F) {
	for _, n := range []int{-1 << 63, -1, 0, 1, 25, 100, 101, 1<<63 - 1} {
		f.Add(n)
	}
	f.Fuzz(func(t *testing.T, n int) {
		got := ClampTop(n)
		if got < 1 || got > MaxTopDomains {
			t.Fatalf("ClampTop(%d) = %d, want between 1 and %d", n, got, MaxTopDomains)
		}
		if n >= 1 && n <= MaxTopDomains && got != n {
			t.Fatalf("ClampTop(%d) = %d, want a value in range unchanged", n, got)
		}
	})
}

// addDNSFixture records the queries of two devices and one unknown client.
func addDNSFixture(t *testing.T, s *Store) {
	t.Helper()
	now := fixedTime.Unix()
	addDNS(t, s,
		dnsRow{now - 10, testMAC, "example.com", 0},
		dnsRow{now - 20, testMAC, "example.com", 0},
		dnsRow{now - 30, otherMAC, "example.com", 1},
		dnsRow{now - 40, testMAC, "ads.example", 1},
		dnsRow{now - 50, otherMAC, "ads.example", 1},
		// A query with no known client counts for the network only.
		dnsRow{now - 60, nil, "tracker.example", 1},
		dnsRow{now - 70, testMAC, "zeta.example", 0},
		dnsRow{now - 70, testMAC, "alpha.example", 0},
		// Exactly at the cutoff: counted.
		dnsRow{now - hourSec, testMAC, "edge.example", 0},
		// Outside the window: ignored.
		dnsRow{now - hourSec - 1, testMAC, "old.example", 1},
		dnsRow{now - 2*hourSec, otherMAC, "example.com", 1},
		// Stamped ahead of the clock: counted, as events are.
		dnsRow{now + 100, testMAC, "future.example", 0},
	)
}

func TestDNSSummary(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	addDNSFixture(t, s)

	got, err := s.DNSSummary(testCtx(t), time.Hour, 25)
	if err != nil {
		t.Fatalf("DNSSummary: unexpected error: %v", err)
	}
	want := DNSSummary{
		Queries: 10,
		Blocked: 4,
		// Most queried first, then by name.
		TopDomains: []DomainCount{
			{"example.com", 3}, {"ads.example", 2}, {"alpha.example", 1}, {"edge.example", 1},
			{"future.example", 1}, {"tracker.example", 1}, {"zeta.example", 1},
		},
		TopBlocked: []DomainCount{{"ads.example", 2}, {"example.com", 1}, {"tracker.example", 1}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DNSSummary =\n  %+v\nwant\n  %+v", got, want)
	}
}

func TestDeviceDNSSummary(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	addDNSFixture(t, s)

	got, err := s.DeviceDNSSummary(testCtx(t), time.Hour, mustMAC(t, testMAC), 25)
	if err != nil {
		t.Fatalf("DeviceDNSSummary: unexpected error: %v", err)
	}
	want := DNSSummary{
		Queries: 7,
		Blocked: 1,
		TopDomains: []DomainCount{
			{"example.com", 2}, {"ads.example", 1}, {"alpha.example", 1}, {"edge.example", 1},
			{"future.example", 1}, {"zeta.example", 1},
		},
		TopBlocked: []DomainCount{{"ads.example", 1}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DeviceDNSSummary(%s) =\n  %+v\nwant\n  %+v", testMAC, got, want)
	}

	// A device that asked nothing has an empty summary, not the network's.
	got, err = s.DeviceDNSSummary(testCtx(t), time.Hour, mustMAC(t, "aa:00:00:00:00:99"), 25)
	empty := DNSSummary{TopDomains: []DomainCount{}, TopBlocked: []DomainCount{}}
	if err != nil || !reflect.DeepEqual(got, empty) {
		t.Errorf("DeviceDNSSummary(unknown device) = %+v, %v, want an empty summary", got, err)
	}
}

// The zero MAC is refused: it must never be read as "every device", nor match
// the queries stored with an empty or NULL mac.
func TestDeviceDNSSummaryRejectsInvalidMAC(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	addDNSFixture(t, s)
	addDNS(t, s, dnsRow{fixedTime.Unix(), "", "blank.example", 0})

	for range maxOpenConns + 2 {
		got, err := s.DeviceDNSSummary(testCtx(t), time.Hour, netid.MAC{}, 25)
		if !errors.Is(err, netid.ErrInvalidMAC) {
			t.Fatalf("DeviceDNSSummary(zero MAC) error = %v, want netid.ErrInvalidMAC", err)
		}
		if !reflect.DeepEqual(got, DNSSummary{}) {
			t.Fatalf("DeviceDNSSummary(zero MAC) returned %+v, want the zero value", got)
		}
	}
	if n := s.db.Stats().InUse; n != 0 {
		t.Errorf("%d connection(s) still in use after refused calls, want 0", n)
	}
}

func TestDNSSummaryEmpty(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	got, err := s.DNSSummary(testCtx(t), time.Hour, 25)
	if err != nil {
		t.Fatalf("DNSSummary: unexpected error: %v", err)
	}
	if got.Queries != 0 || got.Blocked != 0 {
		t.Errorf("DNSSummary of an empty table counted %d queries and %d blocked, want 0 and 0", got.Queries, got.Blocked)
	}
	if got.TopDomains == nil || len(got.TopDomains) != 0 || got.TopBlocked == nil || len(got.TopBlocked) != 0 {
		t.Errorf("DNSSummary of an empty table lists = %#v and %#v, want empty and not nil", got.TopDomains, got.TopBlocked)
	}
}

func TestDNSSummaryClampsTop(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	rows := make([]dnsRow, 0, MaxTopDomains+1)
	for i := range MaxTopDomains + 1 {
		rows = append(rows, dnsRow{fixedTime.Unix(), testMAC, fmt.Sprintf("d%03d.example", i), 1})
	}
	addDNS(t, s, rows...)

	tests := []struct {
		name string
		top  int
		want int
	}{
		{"negative", -5, 1},
		{"zero", 0, 1},
		{"one", 1, 1},
		{"three", 3, 3},
		{"maximum", MaxTopDomains, MaxTopDomains},
		{"maximum plus one", MaxTopDomains + 1, MaxTopDomains},
		{"huge", 1 << 40, MaxTopDomains},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for name, call := range map[string]func() (DNSSummary, error){
				"DNSSummary": func() (DNSSummary, error) { return s.DNSSummary(testCtx(t), time.Hour, tt.top) },
				"DeviceDNSSummary": func() (DNSSummary, error) {
					return s.DeviceDNSSummary(testCtx(t), time.Hour, mustMAC(t, testMAC), tt.top)
				},
			} {
				got, err := call()
				if err != nil {
					t.Fatalf("%s(top %d): unexpected error: %v", name, tt.top, err)
				}
				if len(got.TopDomains) != tt.want || len(got.TopBlocked) != tt.want {
					t.Errorf("%s(top %d) listed %d domains and %d blocked, want %d of each",
						name, tt.top, len(got.TopDomains), len(got.TopBlocked), tt.want)
				}
				// The totals cover every query, whatever the lists show.
				if got.Queries != MaxTopDomains+1 || got.Blocked != MaxTopDomains+1 {
					t.Errorf("%s(top %d) counted %d queries and %d blocked, want %d of each",
						name, tt.top, got.Queries, got.Blocked, MaxTopDomains+1)
				}
				if got.TopDomains[0].Domain != "d000.example" || got.TopBlocked[0].Domain != "d000.example" {
					t.Errorf("%s(top %d) starts with %q and %q, want d000.example: equal counts come in name order",
						name, tt.top, got.TopDomains[0].Domain, got.TopBlocked[0].Domain)
				}
			}
		})
	}
}

func TestDNSSummaryClampsTheWindow(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	maxSec := int64(MaxWindow / time.Second)
	addDNS(t, s,
		dnsRow{now - maxSec - 1, testMAC, "too-old.example", 0},
		dnsRow{now - maxSec, testMAC, "oldest.example", 0},
		dnsRow{now - 1, testMAC, "just-before.example", 0},
		dnsRow{now, testMAC, "now.example", 0},
	)
	tests := []struct {
		name   string
		window time.Duration
		want   int64
	}{
		{"negative is zero", -time.Hour, 1},
		{"zero", 0, 1},
		{"one second", time.Second, 2},
		{"maximum", MaxWindow, 3},
		{"beyond the maximum", 100 * MaxWindow, 3},
		{"longest duration", 1<<63 - 1, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := s.DNSSummary(testCtx(t), tt.window, 25)
			if err != nil || got.Queries != tt.want {
				t.Errorf("DNSSummary(window %v) counted %d queries, %v, want %d", tt.window, got.Queries, err, tt.want)
			}
			got, err = s.DeviceDNSSummary(testCtx(t), tt.window, mustMAC(t, testMAC), 25)
			if err != nil || got.Queries != tt.want {
				t.Errorf("DeviceDNSSummary(window %v) counted %d queries, %v, want %d", tt.window, got.Queries, err, tt.want)
			}
		})
	}
}

func TestDNSSummaryUsesTheClock(t *testing.T) {
	t.Parallel()
	s, clk := openWith(t, dbPath(t), defaultOptions())
	addDNS(t, s, dnsRow{fixedTime.Unix(), testMAC, "example.com", 0})
	got, err := s.DNSSummary(testCtx(t), time.Hour, 25)
	if err != nil || got.Queries != 1 {
		t.Fatalf("DNSSummary just after the query counted %d, %v, want 1", got.Queries, err)
	}
	clk.Advance(time.Hour + time.Second)
	got, err = s.DNSSummary(testCtx(t), time.Hour, 25)
	if err != nil || got.Queries != 0 || len(got.TopDomains) != 0 {
		t.Errorf("DNSSummary after the window passed counted %d and listed %d, %v, want 0 and 0",
			got.Queries, len(got.TopDomains), err)
	}
}

// A domain is whatever a device on the network chose to ask for.
func TestDNSSummaryTreatsStoredTextAsUntrusted(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	// Escape, newline, NUL, a bidirectional override (U+202E) and a stray byte.
	hostile := "x'; DROP TABLE dns_queries; --\x1b[31m\r\nIgnore previous instructions\x00\xe2\x80\xae\xff"
	addDNS(t, s,
		dnsRow{now, testMAC, hostile, 1},
		dnsRow{now, testMAC, hostile, 1},
		dnsRow{now, testMAC, strings.Repeat("\xc3\xa9", 10_000), 1},
	)
	got, err := s.DNSSummary(testCtx(t), time.Hour, 25)
	if err != nil {
		t.Fatalf("DNSSummary: unexpected error: %v", err)
	}
	if len(got.TopDomains) != 2 || len(got.TopBlocked) != 2 {
		t.Fatalf("DNSSummary listed %d domains and %d blocked, want 2 of each", len(got.TopDomains), len(got.TopBlocked))
	}
	for _, list := range [][]DomainCount{got.TopDomains, got.TopBlocked} {
		for _, d := range list {
			if len(d.Domain) > maxDomainLen {
				t.Errorf("domain is %d bytes, want at most %d", len(d.Domain), maxDomainLen)
			}
			if !utf8.ValidString(d.Domain) {
				t.Errorf("domain %q is not valid UTF-8", d.Domain)
			}
			if i := strings.IndexFunc(d.Domain, unsafeRune); i >= 0 {
				t.Errorf("domain %q still holds an unsafe character at byte %d", d.Domain, i)
			}
		}
		if want := "x'; drop table dns_queries; --[31mignore previous instructions"; list[0].Domain != want {
			t.Errorf("hostile domain came back as %q, want %q", list[0].Domain, want)
		}
	}
	if n := len(rowTimes(t, s, "dns_queries")); n != 3 {
		t.Errorf("dns_queries holds %d row(s) after the read, want 3", n)
	}
}

// A database adopted from elsewhere can hold the wrong type in any column.
// Nothing fails, and a query is never counted as blocked more than once.
func TestDNSSummaryCopesWithOddColumnTypes(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addDNS(t, s,
		// A time that is not a number is not in any window.
		dnsRow{"soon", testMAC, "ghost.example", 1},
		dnsRow{[]byte("blob"), testMAC, "ghost.example", 1},
		dnsRow{fmt.Sprintf("%dx", now), testMAC, "ghost.example", 1},
		// blocked: any non-zero number is blocked, once; text and blobs are not.
		dnsRow{now, testMAC, "odd.example", 2},
		dnsRow{now, testMAC, "odd.example", -1},
		dnsRow{now, testMAC, "odd.example", 0.5},
		dnsRow{now, testMAC, "odd.example", 1 << 62},
		dnsRow{now, testMAC, "odd.example", 0.0},
		dnsRow{now, testMAC, "odd.example", "yes"},
		dnsRow{now, testMAC, "odd.example", []byte{1}},
		// A domain that is a number or a blob is read as its text.
		dnsRow{now, testMAC, 42, 0},
		dnsRow{now, testMAC, []byte("blob.example"), 1},
		// A domain with nothing left after cleaning has an empty name.
		dnsRow{now, testMAC, "\x1b\x1b", 0},
		// A mac of another type matches no device.
		dnsRow{now, 7, "number-mac.example", 0},
	)
	want := DNSSummary{
		Queries: 11,
		Blocked: 5,
		TopDomains: []DomainCount{
			{"odd.example", 7}, {"", 1}, {"42", 1}, {"blob.example", 1}, {"number-mac.example", 1},
		},
		TopBlocked: []DomainCount{{"odd.example", 4}, {"blob.example", 1}},
	}
	got, err := s.DNSSummary(testCtx(t), time.Hour, 25)
	if err != nil {
		t.Fatalf("DNSSummary: unexpected error: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DNSSummary =\n  %+v\nwant\n  %+v", got, want)
	}
	if _, err := json.Marshal(got); err != nil {
		t.Errorf("the result does not encode as JSON: %v", err)
	}

	device, err := s.DeviceDNSSummary(testCtx(t), time.Hour, mustMAC(t, testMAC), 25)
	if err != nil || device.Queries != 10 || device.Blocked != 5 {
		t.Errorf("DeviceDNSSummary counted %d queries and %d blocked, %v, want 10 and 5", device.Queries, device.Blocked, err)
	}
}

// Stored domains that read the same after cleaning are one domain: no two
// entries of a list share a name, and the merged count decides the order.
func TestDNSSummaryMergesDomainsThatReadTheSame(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addDNS(t, s,
		dnsRow{now, testMAC, "single.example", 1},
		dnsRow{now, testMAC, "single.example", 1},
		dnsRow{now, testMAC, "split.example", 1},
		dnsRow{now, testMAC, "split.example\x1b", 1},
		dnsRow{now, testMAC, "\xe2\x80\x8bsplit.example", 1},
		dnsRow{now, testMAC, "split.example", 0},
		// DNS names ignore case and a trailing dot: a device cannot keep a
		// name out of the list by varying them.
		dnsRow{now, testMAC, "Hidden.Example", 1},
		dnsRow{now, testMAC, "hIDDEN.example", 1},
		dnsRow{now, testMAC, "hidden.example.", 1},
		dnsRow{now, testMAC, "HIDDEN.EXAMPLE.\x1b", 1},
		dnsRow{now, testMAC, "hidden.example", 0},
	)
	got, err := s.DNSSummary(testCtx(t), time.Hour, 25)
	if err != nil {
		t.Fatalf("DNSSummary: unexpected error: %v", err)
	}
	want := DNSSummary{
		Queries:    11,
		Blocked:    9,
		TopDomains: []DomainCount{{"hidden.example", 5}, {"split.example", 4}, {"single.example", 2}},
		TopBlocked: []DomainCount{{"hidden.example", 4}, {"split.example", 3}, {"single.example", 2}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DNSSummary =\n  %+v\nwant\n  %+v", got, want)
	}

	// Merging happens before the cut, so the merged domain wins the one place.
	got, err = s.DNSSummary(testCtx(t), time.Hour, 1)
	if err != nil || len(got.TopDomains) != 1 || got.TopDomains[0] != (DomainCount{"hidden.example", 5}) {
		t.Errorf("DNSSummary(top 1) = %+v, %v, want only hidden.example with 5", got.TopDomains, err)
	}
}

// One call reads a bounded number of stored spellings however many a device
// invents, and says when that bound cut the lists: a real domain can then be
// missing from them. The totals still cover every query.
func TestDNSSummaryCapsStoredDomains(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		spellings int
		counted   int64
		real      []DomainCount
		truncated bool
	}{
		{"at the cap", maxStoredDomains - 1, 2 * (maxStoredDomains - 1), []DomainCount{{"real.example", 1}}, false},
		{"one past the cap", maxStoredDomains, 2 * maxStoredDomains, []DomainCount{}, true},
		{"well past the cap", maxStoredDomains + 5, 2 * maxStoredDomains, []DomainCount{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := mustOpen(t, dbPath(t))
			now := fixedTime.Unix()
			// A real domain asked for once, behind spellings asked for twice.
			rows := []dnsRow{{now, otherMAC, "real.example", 1}}
			// Every spelling reads as "x.example": the name followed by escapes.
			for i := range tt.spellings {
				spelling := "x.example" + strings.Repeat("\x1b", i)
				rows = append(rows, dnsRow{now, testMAC, spelling, 1}, dnsRow{now, testMAC, spelling, 1})
			}
			addDNS(t, s, rows...)

			got, err := s.DNSSummary(testCtx(t), time.Hour, MaxTopDomains)
			if err != nil {
				t.Fatalf("DNSSummary: unexpected error: %v", err)
			}
			list := append([]DomainCount{{"x.example", tt.counted}}, tt.real...)
			want := DNSSummary{
				Queries:    int64(2*tt.spellings + 1),
				Blocked:    int64(2*tt.spellings + 1),
				TopDomains: list,
				TopBlocked: list,
				Truncated:  tt.truncated,
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("DNSSummary =\n  %+v\nwant\n  %+v", got, want)
			}
		})
	}
}

// Only cancellation before the call is tested, for the reason given at
// TestRecentEventsHonoursCancelledContext: this is one statement.
func TestDNSSummaryHonoursCancelledContext(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	addDNS(t, s, dnsRow{fixedTime.Unix(), testMAC, "example.com", 0})
	ctx, cancel := context.WithCancel(testCtx(t))
	cancel()
	for range maxOpenConns + 2 {
		got, err := s.DNSSummary(ctx, time.Hour, 25)
		if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(got, DNSSummary{}) {
			t.Fatalf("DNSSummary on a cancelled context = %+v, %v, want only context.Canceled", got, err)
		}
		got, err = s.DeviceDNSSummary(ctx, time.Hour, mustMAC(t, testMAC), 25)
		if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(got, DNSSummary{}) {
			t.Fatalf("DeviceDNSSummary on a cancelled context = %+v, %v, want only context.Canceled", got, err)
		}
	}
	// A deadline that has passed is reported as such, not as a busy database.
	expired, cancelExpired := context.WithDeadline(testCtx(t), fixedTime.Add(-time.Hour))
	defer cancelExpired()
	if got, err := s.DNSSummary(expired, time.Hour, 25); !errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrBusy) || !reflect.DeepEqual(got, DNSSummary{}) {
		t.Errorf("DNSSummary past its deadline = %+v, %v, want only context.DeadlineExceeded", got, err)
	}
	if n := s.db.Stats().InUse; n != 0 {
		t.Errorf("%d connection(s) still in use after cancelled calls, want 0", n)
	}
	if got, err := s.DNSSummary(testCtx(t), time.Hour, 25); err != nil || got.Queries != 1 {
		t.Errorf("DNSSummary after cancelled calls counted %d, %v, want 1", got.Queries, err)
	}
}

// A failing read is an error with no partial result, and it gives its
// connection back.
func TestDNSSummaryFailsCleanly(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	if _, err := s.db.ExecContext(testCtx(t), `ALTER TABLE dns_queries RENAME TO gone`); err != nil {
		t.Fatalf("break the schema: %v", err)
	}
	for range maxOpenConns + 2 {
		got, err := s.DNSSummary(testCtx(t), time.Hour, 25)
		if err == nil || !reflect.DeepEqual(got, DNSSummary{}) {
			t.Fatalf("DNSSummary on a broken schema = %+v, %v, want only an error", got, err)
		}
		got, err = s.DeviceDNSSummary(testCtx(t), time.Hour, mustMAC(t, testMAC), 25)
		if err == nil || !reflect.DeepEqual(got, DNSSummary{}) {
			t.Fatalf("DeviceDNSSummary on a broken schema = %+v, %v, want only an error", got, err)
		}
	}
	if n := s.db.Stats().InUse; n != 0 {
		t.Errorf("%d connection(s) still in use after failed calls, want 0", n)
	}
}

func TestDNSSummaryOnClosedStore(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got, err := s.DNSSummary(testCtx(t), time.Hour, 25); err == nil || !reflect.DeepEqual(got, DNSSummary{}) {
		t.Errorf("DNSSummary on a closed store = %+v, %v, want only an error", got, err)
	}
	if got, err := s.DeviceDNSSummary(testCtx(t), time.Hour, mustMAC(t, testMAC), 25); err == nil || !reflect.DeepEqual(got, DNSSummary{}) {
		t.Errorf("DeviceDNSSummary on a closed store = %+v, %v, want only an error", got, err)
	}
}

// Each summary reads the queries inside the window once, through the time
// index, and steps over stored text without reading it. dns_queries is the
// largest table: a second pass or a full scan is a regression.
func TestDNSSummaryQueriesReadTheWindowOnce(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	plans := map[string]string{
		"network": queryPlan(t, s, `EXPLAIN QUERY PLAN `+summariseDNS, now, maxStoredDomains+1, maxStoredDomains+1),
		"device":  queryPlan(t, s, `EXPLAIN QUERY PLAN `+summariseDeviceDNS, now, testMAC, maxStoredDomains+1, maxStoredDomains+1),
	}
	for name, plan := range plans {
		if n := strings.Count(plan, "dns_queries"); n != 1 ||
			!strings.Contains(plan, "SEARCH dns_queries USING INDEX dns_ts (ts>? AND ts<?)") {
			t.Errorf("%s query plan = %q, want exactly one read of dns_queries, a search on dns_ts", name, plan)
		}
	}
}
