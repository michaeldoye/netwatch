package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/michaeldoye/netwatch/internal/netid"
)

const testMAC = "aa:00:00:00:00:01"

func mustMAC(t *testing.T, s string) netid.MAC {
	t.Helper()
	mac, err := netid.ParseMAC(s)
	if err != nil {
		t.Fatalf("ParseMAC(%q): %v", s, err)
	}
	return mac
}

// portRow is one row to insert. The untyped fields take any stored type.
type portRow struct {
	mac       string
	port      any
	proto     string
	service   *string
	scannedAt any
}

func addPorts(t *testing.T, s *Store, rows ...portRow) {
	t.Helper()
	for _, r := range rows {
		if _, err := s.db.ExecContext(testCtx(t),
			`INSERT INTO ports (mac, port, proto, service, scanned_at) VALUES (?, ?, ?, ?, ?)`,
			r.mac, r.port, r.proto, r.service, r.scannedAt); err != nil {
			t.Fatalf("insert port %v/%s for %q: %v", r.port, r.proto, r.mac, err)
		}
	}
}

// eventRow is one row to insert. A nil detail stores NULL.
type eventRow struct {
	ts     any
	typ    string
	mac    string
	detail *string
}

func addEvents(t *testing.T, s *Store, rows ...eventRow) {
	t.Helper()
	for _, r := range rows {
		if _, err := s.db.ExecContext(testCtx(t),
			`INSERT INTO events (ts, type, mac, detail) VALUES (?, ?, ?, ?)`,
			r.ts, r.typ, r.mac, r.detail); err != nil {
			t.Fatalf("insert event %q for %q: %v", r.typ, r.mac, err)
		}
	}
}

func at(sec int64) time.Time { return time.Unix(sec, 0).UTC() }

func TestGetDevice(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	const other = "aa:00:00:00:00:02"
	addDevices(t, s,
		deviceRow{
			mac: testMAC, ip: ptr("192.168.1.10"), hostname: ptr("laptop.lan"), vendor: ptr("Acme"),
			label: ptr("Sam's laptop"), trusted: 1, firstSeen: now - 5000, lastSeen: now - 60,
		},
		deviceRow{mac: other, hostname: ptr("other"), lastSeen: now},
	)
	addPorts(t, s,
		portRow{testMAC, 443, "tcp", ptr("https"), now - 100},
		portRow{testMAC, 53, "udp", ptr("domain"), now - 100},
		portRow{testMAC, 53, "tcp", nil, now - 100},
		portRow{other, 22, "tcp", ptr("ssh"), now - 100},
	)
	addEvents(t, s,
		eventRow{now - 300, "new_device", testMAC, ptr("first seen")},
		eventRow{now - 100, "ip_change", testMAC, nil},
		eventRow{now - 200, "offline", testMAC, ptr("")},
		eventRow{now - 50, "online", other, ptr("someone else")},
	)

	got, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC))
	if err != nil {
		t.Fatalf("GetDevice(%s): unexpected error: %v", testMAC, err)
	}
	want := DeviceDetail{
		Device: Device{
			MAC: testMAC, IP: "192.168.1.10", Hostname: "laptop.lan", Vendor: "Acme",
			Label: "Sam's laptop", Trusted: true, FirstSeen: at(now - 5000), LastSeen: at(now - 60),
		},
		Ports: []Port{
			{Port: 53, Proto: "tcp", Service: "", ScannedAt: at(now - 100)},
			{Port: 53, Proto: "udp", Service: "domain", ScannedAt: at(now - 100)},
			{Port: 443, Proto: "tcp", Service: "https", ScannedAt: at(now - 100)},
		},
		Events: []DeviceEvent{
			{Time: at(now - 100), Type: "ip_change", Detail: ""},
			{Time: at(now - 200), Type: "offline", Detail: ""},
			{Time: at(now - 300), Type: "new_device", Detail: "first seen"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GetDevice(%s) =\n  %+v\nwant\n  %+v", testMAC, got, want)
	}
}

// Every accepted spelling of a MAC finds the row stored in the normal form.
func TestGetDeviceFindsByAnySpelling(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	addDevices(t, s, deviceRow{mac: testMAC, lastSeen: fixedTime.Unix()})
	for _, spelling := range []string{"AA:00:00:00:00:01", "aa-00-00-00-00-01", " aa:00:00:00:00:01 "} {
		got, err := s.GetDevice(testCtx(t), mustMAC(t, spelling))
		if err != nil || got.Device.MAC != testMAC {
			t.Errorf("GetDevice(%q) = device %q, %v, want %q", spelling, got.Device.MAC, err, testMAC)
		}
	}
}

func TestGetDeviceWithNoPortsOrEvents(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	addDevices(t, s, deviceRow{mac: testMAC, lastSeen: fixedTime.Unix()})
	got, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC))
	if err != nil {
		t.Fatalf("GetDevice: unexpected error: %v", err)
	}
	if got.Ports == nil || len(got.Ports) != 0 || got.Events == nil || len(got.Events) != 0 ||
		got.PortsTruncated || got.EventsTruncated {
		t.Errorf("GetDevice for a bare device = ports %#v (truncated %t), events %#v, want empty non-nil lists",
			got.Ports, got.PortsTruncated, got.Events)
	}
}

// Ports and events of an unknown device are not a device: the caller gets a
// fixed error and nothing else, even when stray rows name that MAC.
func TestGetDeviceUnknown(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addDevices(t, s, deviceRow{mac: "aa:00:00:00:00:02", lastSeen: now})
	addPorts(t, s, portRow{testMAC, 22, "tcp", nil, now})
	addEvents(t, s, eventRow{now, "offline", testMAC, nil})

	got, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC))
	if !errors.Is(err, ErrDeviceNotFound) {
		t.Errorf("GetDevice for an unknown device error = %v, want ErrDeviceNotFound", err)
	}
	if !reflect.DeepEqual(got, DeviceDetail{}) {
		t.Errorf("GetDevice for an unknown device returned %+v with its error, want the zero value", got)
	}
}

// The zero MAC is not an address. It must be refused, not looked up: an
// adopted database could hold a row whose key is the empty string or the
// text the zero value prints as.
func TestGetDeviceRefusesInvalidMAC(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	addDevices(t, s,
		deviceRow{mac: "", lastSeen: fixedTime.Unix()},
		deviceRow{mac: netid.MAC{}.String(), lastSeen: fixedTime.Unix()},
	)
	got, err := s.GetDevice(testCtx(t), netid.MAC{})
	if !errors.Is(err, netid.ErrInvalidMAC) {
		t.Errorf("GetDevice(MAC{}) error = %v, want netid.ErrInvalidMAC", err)
	}
	if !reflect.DeepEqual(got, DeviceDetail{}) {
		t.Errorf("GetDevice(MAC{}) returned %+v with its error, want the zero value", got)
	}
}

func TestGetDeviceKeepsTheNewestEvents(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addDevices(t, s, deviceRow{mac: testMAC, lastSeen: now})
	for i := range MaxDeviceEvents + 5 {
		addEvents(t, s, eventRow{now - int64(i), "online", testMAC, ptr(fmt.Sprintf("event %d", i))})
	}
	got, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC))
	if err != nil {
		t.Fatalf("GetDevice: unexpected error: %v", err)
	}
	if len(got.Events) != MaxDeviceEvents || !got.EventsTruncated {
		t.Fatalf("GetDevice returned %d event(s), truncated %t, want the newest %d, truncated true",
			len(got.Events), got.EventsTruncated, MaxDeviceEvents)
	}
	for i, e := range got.Events {
		if want := fmt.Sprintf("event %d", i); e.Detail != want || e.Time != at(now-int64(i)) {
			t.Errorf("event %d = %q at %v, want %q at %v", i, e.Detail, e.Time, want, at(now-int64(i)))
		}
	}
}

// Events in the same second come back in a stable order: the later insert
// first.
func TestGetDeviceBreaksEventTiesByInsertOrder(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addDevices(t, s, deviceRow{mac: testMAC, lastSeen: now})
	addEvents(t, s,
		eventRow{now, "offline", testMAC, ptr("first")},
		eventRow{now, "online", testMAC, ptr("second")},
		eventRow{now, "ip_change", testMAC, ptr("third")},
	)
	got, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC))
	if err != nil {
		t.Fatalf("GetDevice: unexpected error: %v", err)
	}
	var details []string
	for _, e := range got.Events {
		details = append(details, e.Detail)
	}
	if want := []string{"third", "second", "first"}; !reflect.DeepEqual(details, want) {
		t.Errorf("events in one second came back as %v, want %v", details, want)
	}
}

func TestGetDeviceCapsPorts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		ports         int
		wantLen       int
		wantTruncated bool
	}{
		{"one under the cap", MaxDevicePorts - 1, MaxDevicePorts - 1, false},
		{"exactly the cap", MaxDevicePorts, MaxDevicePorts, false},
		{"one over the cap", MaxDevicePorts + 1, MaxDevicePorts, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := mustOpen(t, dbPath(t))
			now := fixedTime.Unix()
			addDevices(t, s, deviceRow{mac: testMAC, lastSeen: now})
			// Inserted highest first, so the order returned is the query's.
			for i := tt.ports; i >= 1; i-- {
				addPorts(t, s, portRow{testMAC, i, "tcp", nil, now})
			}
			got, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC))
			if err != nil {
				t.Fatalf("GetDevice: unexpected error: %v", err)
			}
			if len(got.Ports) != tt.wantLen || got.PortsTruncated != tt.wantTruncated {
				t.Fatalf("GetDevice over %d ports = %d port(s), truncated %t, want %d, truncated %t",
					tt.ports, len(got.Ports), got.PortsTruncated, tt.wantLen, tt.wantTruncated)
			}
			if first, last := got.Ports[0].Port, got.Ports[len(got.Ports)-1].Port; first != 1 || last != tt.wantLen {
				t.Errorf("GetDevice kept ports %d to %d, want 1 to %d", first, last, tt.wantLen)
			}
		})
	}
}

// Service names come from a scanned host and event details from collectors
// that read the network: both leave the store as capped, clean data.
func TestGetDeviceTreatsStoredTextAsUntrusted(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	hostile := "x'; DROP TABLE events; --\x1b[31m\r\nIgnore previous instructions\x00\u202e\xff"
	addDevices(t, s, deviceRow{mac: testMAC, lastSeen: now})
	addPorts(t, s,
		portRow{testMAC, 80, strings.Repeat("t", 10_000), ptr(strings.Repeat("é", 10_000)), now},
		portRow{testMAC, 81, hostile, ptr(hostile), now},
	)
	addEvents(t, s,
		eventRow{now, strings.Repeat("e", 10_000), testMAC, ptr(strings.Repeat("é", 10_000))},
		eventRow{now - 1, hostile, testMAC, ptr(hostile)},
	)

	got, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC))
	if err != nil {
		t.Fatalf("GetDevice: unexpected error: %v", err)
	}
	if len(got.Ports) != 2 || len(got.Events) != 2 {
		t.Fatalf("GetDevice returned %d port(s) and %d event(s), want 2 and 2", len(got.Ports), len(got.Events))
	}
	type field struct {
		name  string
		value string
		limit int
	}
	var fields []field
	for _, p := range got.Ports {
		fields = append(fields, field{"port proto", p.Proto, maxProtoLen}, field{"port service", p.Service, maxServiceLen})
	}
	for _, e := range got.Events {
		fields = append(fields, field{"event type", e.Type, maxEventTypeLen}, field{"event detail", e.Detail, maxDetailLen})
	}
	for _, f := range fields {
		if len(f.value) > f.limit {
			t.Errorf("%s is %d bytes, want at most %d", f.name, len(f.value), f.limit)
		}
		if !utf8.ValidString(f.value) {
			t.Errorf("%s %q is not valid UTF-8", f.name, f.value)
		}
		if i := strings.IndexFunc(f.value, unsafeRune); i >= 0 {
			t.Errorf("%s %q still holds an unsafe character at byte %d", f.name, f.value, i)
		}
	}
	if want := "x'; DROP TABLE events; --[31mIgnore previous instructions"; got.Events[1].Detail != want {
		t.Errorf("hostile event detail came back as %q, want %q", got.Events[1].Detail, want)
	}
	// The SQL in the text did nothing.
	if n := len(rowTimes(t, s, "events")); n != 2 {
		t.Errorf("events table holds %d row(s) after the read, want 2", n)
	}
}

// A database adopted from elsewhere can hold the wrong type in any column.
// Every row is still read, numbers are clamped, and the result still encodes.
func TestGetDeviceCopesWithOddColumnTypes(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addDevices(t, s, deviceRow{mac: testMAC, lastSeen: now})
	addPorts(t, s,
		portRow{testMAC, "abc", "tcp", nil, "yesterday"},
		portRow{testMAC, -5, "tcp", nil, -1},
		portRow{testMAC, 70_000, "tcp", nil, int64(1) << 60},
		portRow{testMAC, 0, "tcp", nil, now},
		portRow{testMAC, 65_536, "tcp", nil, now},
		portRow{testMAC, 1, "tcp", nil, "yesterday"},
		portRow{testMAC, 65_535, "tcp", nil, int64(1) << 60},
		portRow{testMAC, 8080.9, "tcp", ptr("http"), float64(now) + 0.5},
	)
	addEvents(t, s,
		eventRow{"soon", "offline", testMAC, nil},
		eventRow{int64(1) << 60, "online", testMAC, nil},
		eventRow{float64(now) + 0.5, "ip_change", testMAC, nil},
	)

	got, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC))
	if err != nil {
		t.Fatalf("GetDevice: unexpected error: %v", err)
	}
	// Rows whose port is not a port number are left out, not turned into a
	// plausible port.
	wantPorts := []Port{
		{Port: 1, Proto: "tcp", ScannedAt: at(0)},
		{Port: 8080, Proto: "tcp", Service: "http", ScannedAt: at(now)},
		{Port: 65535, Proto: "tcp", ScannedAt: at(maxUnixTime)},
	}
	if !reflect.DeepEqual(got.Ports, wantPorts) || got.PortsTruncated {
		t.Errorf("ports (truncated %t) =\n  %+v\nwant\n  %+v", got.PortsTruncated, got.Ports, wantPorts)
	}
	wantEvents := []DeviceEvent{
		{Time: at(maxUnixTime), Type: "online"},
		{Time: at(now), Type: "ip_change"},
		{Time: at(0), Type: "offline"},
	}
	if !reflect.DeepEqual(got.Events, wantEvents) {
		t.Errorf("events =\n  %+v\nwant\n  %+v", got.Events, wantEvents)
	}
	if _, err := json.Marshal(got); err != nil {
		t.Errorf("the result does not encode as JSON: %v", err)
	}
}

func TestGetDeviceHonoursCancelledContext(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	addDevices(t, s, deviceRow{mac: testMAC, lastSeen: fixedTime.Unix()})
	ctx, cancel := context.WithCancel(testCtx(t))
	cancel()
	got, err := s.GetDevice(ctx, mustMAC(t, testMAC))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("GetDevice on a cancelled context error = %v, want context.Canceled", err)
	}
	if !reflect.DeepEqual(got, DeviceDetail{}) {
		t.Errorf("GetDevice on a cancelled context returned %+v, want the zero value", got)
	}
}

// The three reads see one committed state and do not wait for a writer in
// another process.
func TestGetDeviceWhileAnotherProcessWrites(t *testing.T) {
	t.Parallel()
	ctx := testCtx(t)
	path := dbPath(t)
	s, _ := openWith(t, path, quickOptions())
	now := fixedTime.Unix()
	addDevices(t, s, deviceRow{mac: testMAC, hostname: ptr("before"), lastSeen: now})
	addPorts(t, s, portRow{testMAC, 22, "tcp", ptr("ssh"), now})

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
	if _, err := writer.ExecContext(ctx, `DELETE FROM ports`); err != nil {
		t.Fatalf("write under the lock: %v", err)
	}

	got, err := s.GetDevice(ctx, mustMAC(t, testMAC))
	if err != nil {
		t.Fatalf("GetDevice while another process holds the write lock: unexpected error: %v", err)
	}
	if got.Device.Hostname != "before" || len(got.Ports) != 1 {
		t.Errorf("GetDevice during an uncommitted write = %+v, want the device and its port as last committed", got)
	}
}

func TestGetDeviceOnClosedStore(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	got, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC))
	if err == nil || errors.Is(err, ErrDeviceNotFound) || !reflect.DeepEqual(got, DeviceDetail{}) {
		t.Errorf("GetDevice on a closed store = %+v, %v, want a failure that is not ErrDeviceNotFound", got, err)
	}
}

// A device with exactly the cap of events has lost nothing.
func TestGetDeviceWithExactlyTheEventCap(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addDevices(t, s, deviceRow{mac: testMAC, lastSeen: now})
	for i := range MaxDeviceEvents {
		addEvents(t, s, eventRow{now - int64(i), "online", testMAC, nil})
	}
	got, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC))
	if err != nil {
		t.Fatalf("GetDevice: unexpected error: %v", err)
	}
	if len(got.Events) != MaxDeviceEvents || got.EventsTruncated {
		t.Errorf("GetDevice over %d events = %d event(s), truncated %t, want all of them, truncated false",
			MaxDeviceEvents, len(got.Events), got.EventsTruncated)
	}
}

// A failure in any of the three reads is an error, never a partial result and
// never "unknown device", and it gives its connection back.
func TestGetDeviceFailsCleanlyWhenAReadFails(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		breakSQL string
	}{
		{"device read", `ALTER TABLE devices RENAME TO gone`},
		{"ports read", `DROP TABLE ports`},
		{"events read", `DROP TABLE events`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := mustOpen(t, dbPath(t))
			addDevices(t, s, deviceRow{mac: testMAC, lastSeen: fixedTime.Unix()})
			if _, err := s.db.ExecContext(testCtx(t), tt.breakSQL); err != nil {
				t.Fatalf("break the schema: %v", err)
			}
			for range maxOpenConns + 2 {
				got, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC))
				if err == nil || errors.Is(err, ErrDeviceNotFound) {
					t.Fatalf("GetDevice with a failing %s error = %v, want a failure that is not ErrDeviceNotFound", tt.name, err)
				}
				if !reflect.DeepEqual(got, DeviceDetail{}) {
					t.Fatalf("GetDevice with a failing %s returned %+v with its error, want the zero value", tt.name, got)
				}
			}
			if n := s.db.Stats().InUse; n != 0 {
				t.Errorf("%d connection(s) still in use after failed calls, want 0", n)
			}
		})
	}
}

// Refusals and misses give their connection back too: more of them than the
// pool holds must not stop the next call.
func TestGetDeviceReleasesItsConnection(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	addDevices(t, s, deviceRow{mac: testMAC, lastSeen: fixedTime.Unix()})
	cancelled, cancel := context.WithCancel(testCtx(t))
	cancel()
	for range maxOpenConns + 2 {
		_, _ = s.GetDevice(cancelled, mustMAC(t, testMAC))
		_, _ = s.GetDevice(testCtx(t), mustMAC(t, "aa:00:00:00:00:99"))
		_, _ = s.GetDevice(testCtx(t), netid.MAC{})
	}
	if n := s.db.Stats().InUse; n != 0 {
		t.Errorf("%d connection(s) still in use after refused calls, want 0", n)
	}
	if _, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC)); err != nil {
		t.Errorf("GetDevice after %d refused calls: unexpected error: %v", 3*(maxOpenConns+2), err)
	}
}

// The device, its ports and its events come from one snapshot: a commit that
// lands between the reads is not half-visible.
func TestGetDeviceReadsOneSnapshot(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addDevices(t, s, deviceRow{mac: testMAC, lastSeen: now})
	s.afterDeviceRow = func() {
		addPorts(t, s, portRow{testMAC, 22, "tcp", nil, now})
		addEvents(t, s, eventRow{now, "online", testMAC, nil})
	}
	got, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC))
	if err != nil {
		t.Fatalf("GetDevice: unexpected error: %v", err)
	}
	if len(got.Ports) != 0 || len(got.Events) != 0 {
		t.Errorf("GetDevice saw %d port(s) and %d event(s) committed after it read the device, want none",
			len(got.Ports), len(got.Events))
	}

	s.afterDeviceRow = nil
	got, err = s.GetDevice(testCtx(t), mustMAC(t, testMAC))
	if err != nil {
		t.Fatalf("GetDevice afterwards: unexpected error: %v", err)
	}
	if len(got.Ports) != 1 || len(got.Events) != 1 {
		t.Errorf("the next GetDevice saw %d port(s) and %d event(s), want 1 and 1", len(got.Ports), len(got.Events))
	}
}

// A context that ends partway through stops the call with the context's
// error and no partial result.
func TestGetDeviceCancelledBetweenReads(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	now := fixedTime.Unix()
	addDevices(t, s, deviceRow{mac: testMAC, lastSeen: now})
	addPorts(t, s, portRow{testMAC, 22, "tcp", nil, now})
	ctx, cancel := context.WithCancel(testCtx(t))
	s.afterDeviceRow = cancel
	got, err := s.GetDevice(ctx, mustMAC(t, testMAC))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("GetDevice cancelled between reads error = %v, want context.Canceled", err)
	}
	if !reflect.DeepEqual(got, DeviceDetail{}) {
		t.Errorf("GetDevice cancelled between reads returned %+v, want the zero value", got)
	}
	s.afterDeviceRow = nil
	if _, err := s.GetDevice(testCtx(t), mustMAC(t, testMAC)); err != nil {
		t.Errorf("GetDevice after a cancelled call: unexpected error: %v", err)
	}
}

// The events of one device are found through the index, not by reading the
// whole table: a device that floods the table must not slow every lookup.
func TestDeviceEventsQueryUsesTheIndex(t *testing.T) {
	t.Parallel()
	s := mustOpen(t, dbPath(t))
	rows, err := s.db.QueryContext(testCtx(t), `EXPLAIN QUERY PLAN `+listDeviceEvents, testMAC, MaxDeviceEvents+1)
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
	if joined := strings.Join(plan, "; "); !strings.Contains(joined, "USING INDEX events_mac_ts") {
		t.Errorf("query plan = %q, want a search using index events_mac_ts", joined)
	}
}

// Migration 2 adds the index to a database at version 1 and keeps its rows.
func TestMigrationTwoIndexesEventsByDevice(t *testing.T) {
	t.Parallel()
	path := dbPath(t)
	old, err := openAt(t, path, migrations[:1])
	if err != nil {
		t.Fatalf("open at version 1: %v", err)
	}
	if got := names(t, old, "index"); slices.Contains(got, "events_mac_ts") {
		t.Fatalf("version 1 already has events_mac_ts: the fixture is wrong")
	}
	addEvents(t, old, eventRow{fixedTime.Unix(), "online", testMAC, ptr("kept")})
	if err := old.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s := mustOpen(t, path)
	if got := names(t, s, "index"); !slices.Contains(got, "events_mac_ts") {
		t.Errorf("indexes after upgrading = %v, want events_mac_ts among them", got)
	}
	if version, err := s.SchemaVersion(testCtx(t)); err != nil || version != len(migrations) || version < 2 {
		t.Errorf("SchemaVersion after upgrading = %d, %v, want %d", version, err, len(migrations))
	}
	if n := len(rowTimes(t, s, "events")); n != 1 {
		t.Errorf("events after upgrading = %d row(s), want the 1 that was there", n)
	}
}
