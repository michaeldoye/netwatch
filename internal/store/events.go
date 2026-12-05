package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxEvents caps the rows RecentEvents returns, as in the prototype.
	MaxEvents = 200

	// MaxWindow is the longest look-back any history query accepts, as in
	// the prototype's since: 30 days.
	MaxWindow = 30 * 24 * time.Hour
)

// ErrInvalidEventType reports an event type outside the closed set.
var ErrInvalidEventType = errors.New(
	"type must be one of: new_device, offline, online, ip_change, check_failed")

// EventType selects which events RecentEvents returns. The zero value is not
// a type.
type EventType uint8

// The event types, as in the prototype.
const (
	// EventAny selects events of every type. It is what a caller passes when
	// no type was asked for; ParseEventType never returns it.
	EventAny EventType = iota + 1
	// EventNewDevice is a device seen for the first time.
	EventNewDevice
	// EventOffline is a device that stopped answering.
	EventOffline
	// EventOnline is a device that answered again.
	EventOnline
	// EventIPChange is a device that changed address.
	EventIPChange
	// EventCheckFailed is a failed ping or HTTP check.
	EventCheckFailed
)

// ParseEventType converts the exact text "new_device", "offline", "online",
// "ip_change" or "check_failed". Anything else is ErrInvalidEventType.
func ParseEventType(s string) (EventType, error) {
	switch s {
	case "new_device":
		return EventNewDevice, nil
	case "offline":
		return EventOffline, nil
	case "online":
		return EventOnline, nil
	case "ip_change":
		return EventIPChange, nil
	case "check_failed":
		return EventCheckFailed, nil
	default:
		return 0, ErrInvalidEventType
	}
}

// String returns the text ParseEventType accepts, "any" for EventAny, or
// "invalid".
func (t EventType) String() string {
	switch t {
	case EventAny:
		return "any"
	case EventNewDevice:
		return "new_device"
	case EventOffline:
		return "offline"
	case EventOnline:
		return "online"
	case EventIPChange:
		return "ip_change"
	case EventCheckFailed:
		return "check_failed"
	default:
		return "invalid"
	}
}

// ErrInvalidEventCursor reports text that is not a cursor. The wording is for
// the agent, which only ever holds a cursor that a result gave it.
var ErrInvalidEventCursor = errors.New(
	"before must be the 'next' value of an earlier result, unchanged")

// maxEventCursorLen is the longest text a cursor prints as: two 64-bit
// integers with their signs, and the colon between them.
const maxEventCursorLen = 41

// EventCursor is a position in the order RecentEvents lists events in:
// newest first, and within a second the highest id first. It is the stored
// time and id of one event, though no event need hold that position. The
// zero value is "no cursor", the position before the newest event.
type EventCursor struct {
	ts, id int64
	set    bool
}

// ParseEventCursor converts the text String gives, "<ts>:<id>": two base-10
// 64-bit integers, each written the one way strconv.FormatInt writes it.
// There is no other spelling: no plus sign, leading zero, minus zero or
// space. Anything else, the empty string included, is ErrInvalidEventCursor.
func ParseEventCursor(s string) (EventCursor, error) {
	if len(s) > maxEventCursorLen {
		return EventCursor{}, ErrInvalidEventCursor
	}
	tsText, idText, found := strings.Cut(s, ":")
	if !found {
		return EventCursor{}, ErrInvalidEventCursor
	}
	ts, ok := parseCanonicalInt(tsText)
	if !ok {
		return EventCursor{}, ErrInvalidEventCursor
	}
	id, ok := parseCanonicalInt(idText)
	if !ok {
		return EventCursor{}, ErrInvalidEventCursor
	}
	return EventCursor{ts: ts, id: id, set: true}, nil
}

// parseCanonicalInt accepts a 64-bit integer only in the form
// strconv.FormatInt prints it in.
func parseCanonicalInt(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != s {
		return 0, false
	}
	return n, true
}

// IsZero reports whether c is the zero value, "no cursor".
func (c EventCursor) IsZero() bool { return !c.set }

// String returns the text ParseEventCursor accepts, or nothing for the zero
// value.
func (c EventCursor) String() string {
	if !c.set {
		return ""
	}
	return strconv.FormatInt(c.ts, 10) + ":" + strconv.FormatInt(c.id, 10)
}

// WindowFromHours converts a look-back in hours, as a tool receives it, to a
// duration between zero and MaxWindow. It never fails: like the prototype's
// since it clamps, and a value that is not a number counts as zero.
func WindowFromHours(hours float64) time.Duration {
	if math.IsNaN(hours) || hours <= 0 {
		return 0
	}
	if hours >= MaxWindow.Hours() {
		return MaxWindow
	}
	return time.Duration(hours * float64(time.Hour))
}

// cutoff returns the oldest timestamp inside a look-back window that ends at
// the store's clock. The window is clamped here as well, so no caller can
// ask for more than MaxWindow.
func (s *Store) cutoff(window time.Duration) int64 {
	return s.clk.Now().Add(-min(max(window, 0), MaxWindow)).Unix()
}

// Event is one recorded event with the device it concerns, if that device is
// known.
//
// Every string is untrusted, exactly as in Device: cleaned, capped data to
// show, never text to interpret. Type is the stored text, which in an adopted
// database need not be one of the closed set. MAC is the stored text and is
// empty for an event about no device. Known reports that a device with that
// MAC exists; IP, Hostname, Vendor, Label and Trusted are its fields and are
// zero when Known is false.
//
// Cursor is the event's own position: passed to RecentEvents it continues
// the list after this event. It holds the stored time, which Time need not:
// Time is clamped to the years 1970 to 9999.
type Event struct {
	ID       int64
	Time     time.Time
	Type     string
	MAC      string
	Detail   string
	Known    bool
	IP       string
	Hostname string
	Vendor   string
	Label    string
	Trusted  bool
	Cursor   EventCursor
}

// The event queries are compile-time constants.
//
// The raw comparison on ts lets SQLite walk an index backwards and stop at
// the limit, so the cost does not grow with the table: events_ts for every
// type, events_type_ts for one.
//
// The upper bound is the largest integer. SQLite sorts stored text and blobs
// above every number, so without it a ts that is not a number would always
// count as recent, come first, and read as 1970. With it the index range ends
// before such rows and they are never read: an event is listed only if its
// stored time is a number, and the order is the order of the times shown. id
// breaks ties within a second.
//
// Only a whole number of seconds is listed. A stored time with a fraction,
// which an adopted database can hold, sorts between two seconds, and a
// cursor, which holds whole seconds, could not name its place: following one
// past such a row would skip its neighbours. The test is on the index's own
// column, so those rows are stepped over without reading the table.
//
// A query that continues from a cursor keeps that index range and lowers its
// top to the cursor's second: text and blobs stay above it. Within that
// second the events at or above the cursor's id are stepped over one at a
// time, so a page costs the limit plus the events that share one second.
// The id is trusted to be the rowid, as the schema declares it: a whole
// number, unique and never null. An events table of another shape is not
// supported.
const (
	selectEvents = `SELECT
	CAST(e.id AS INTEGER),
	CAST(e.ts AS INTEGER),
	substr(CAST(e.type AS TEXT), 1, 1024),
	substr(CAST(e.mac AS TEXT), 1, 1024),
	substr(CAST(e.detail AS TEXT), 1, 4096),
	d.mac IS NOT NULL,
	substr(CAST(d.ip AS TEXT), 1, 1024),
	substr(CAST(d.hostname AS TEXT), 1, 1024),
	substr(CAST(d.vendor AS TEXT), 1, 1024),
	substr(CAST(d.label AS TEXT), 1, 1024),
	CAST(d.trusted AS INTEGER)
FROM events e LEFT JOIN devices d ON d.mac = e.mac
WHERE typeof(e.ts) = 'integer' AND e.ts >= ? AND e.ts <= `
	maxEventTS  = `9223372036854775807`
	ofEventType = ` AND e.type = ?`
	beforeEvent = ` AND (e.ts < ? OR e.id < ?)`
	orderEvents = ` ORDER BY e.ts DESC, e.id DESC LIMIT ?`

	listRecentEvents             = selectEvents + maxEventTS + orderEvents
	listRecentEventsOfType       = selectEvents + maxEventTS + ofEventType + orderEvents
	listRecentEventsBefore       = selectEvents + `?` + beforeEvent + orderEvents
	listRecentEventsOfTypeBefore = selectEvents + `?` + ofEventType + beforeEvent + orderEvents
)

// RecentEvents returns the events of the given type recorded within window
// of the store's clock, newest first, at most MaxEvents of them. EventAny
// selects every type. truncated reports that more matched than were returned.
// A before that is not the zero value continues an earlier list: only events
// strictly after that position are returned, so passing the Cursor of the
// last event of a truncated list gives the next ones, and following it to
// the end reaches every event in the window once. The window is applied to
// every call, whatever the cursor says.
// The window is clamped to between zero and MaxWindow; an event stamped
// exactly at its start is included, as are events stamped ahead of the clock.
// An event whose stored time is not a whole number is never listed.
// The list is never nil when err is nil. A type outside the closed set is
// ErrInvalidEventType.
func (s *Store) RecentEvents(ctx context.Context, window time.Duration, typ EventType, before EventCursor) (events []Event, truncated bool, err error) {
	// One row past the cap is read only to learn whether the cap cut anything.
	const limit = MaxEvents + 1
	cutoff := s.cutoff(window)
	paged := !before.IsZero()
	switch typ {
	case EventAny:
		if paged {
			events, err = collect(ctx, s.db, scanEvent, listRecentEventsBefore,
				cutoff, before.ts, before.ts, before.id, limit)
		} else {
			events, err = collect(ctx, s.db, scanEvent, listRecentEvents, cutoff, limit)
		}
	case EventNewDevice, EventOffline, EventOnline, EventIPChange, EventCheckFailed:
		if paged {
			events, err = collect(ctx, s.db, scanEvent, listRecentEventsOfTypeBefore,
				cutoff, before.ts, typ.String(), before.ts, before.id, limit)
		} else {
			events, err = collect(ctx, s.db, scanEvent, listRecentEventsOfType, cutoff, typ.String(), limit)
		}
	default:
		return nil, false, fmt.Errorf("recent events: %w", ErrInvalidEventType)
	}
	if err != nil {
		return nil, false, fmt.Errorf("recent events: %w", classify(err))
	}
	if len(events) > MaxEvents {
		return events[:MaxEvents], true, nil
	}
	return events, false, nil
}

func scanEvent(row rowScanner) (Event, error) {
	var (
		id, ts, known, trusted                        sql.NullInt64
		typ, mac, detail, ip, hostname, vendor, label sql.NullString
	)
	if err := row.Scan(&id, &ts, &typ, &mac, &detail, &known, &ip, &hostname, &vendor, &label, &trusted); err != nil {
		return Event{}, err
	}
	return Event{
		ID:       id.Int64,
		Time:     timeFromUnix(ts.Int64),
		Type:     cleanText(typ.String, maxEventTypeLen),
		MAC:      cleanText(mac.String, maxMACLen),
		Detail:   cleanText(detail.String, maxDetailLen),
		Known:    known.Int64 != 0,
		IP:       cleanText(ip.String, maxIPLen),
		Hostname: cleanText(hostname.String, maxHostnameLen),
		Vendor:   cleanText(vendor.String, maxVendorLen),
		Label:    cleanText(label.String, maxLabelLen),
		Trusted:  trusted.Int64 != 0,
		Cursor:   EventCursor{ts: ts.Int64, id: id.Int64, set: true},
	}, nil
}
