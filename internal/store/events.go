package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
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
WHERE e.ts >= ? AND e.ts <= 9223372036854775807`
	orderEvents = ` ORDER BY e.ts DESC, e.id DESC LIMIT ?`

	listRecentEvents       = selectEvents + orderEvents
	listRecentEventsOfType = selectEvents + ` AND e.type = ?` + orderEvents
)

// RecentEvents returns the events of the given type recorded within window
// of the store's clock, newest first, at most MaxEvents of them. EventAny
// selects every type. truncated reports that more matched than were returned.
// The window is clamped to between zero and MaxWindow; an event stamped
// exactly at its start is included, as are events stamped ahead of the clock.
// The list is never nil when err is nil. A type outside the closed set is
// ErrInvalidEventType.
func (s *Store) RecentEvents(ctx context.Context, window time.Duration, typ EventType) (events []Event, truncated bool, err error) {
	// One row past the cap is read only to learn whether the cap cut anything.
	const limit = MaxEvents + 1
	cutoff := s.cutoff(window)
	switch typ {
	case EventAny:
		events, err = collect(ctx, s.db, scanEvent, listRecentEvents, cutoff, limit)
	case EventNewDevice, EventOffline, EventOnline, EventIPChange, EventCheckFailed:
		events, err = collect(ctx, s.db, scanEvent, listRecentEventsOfType, cutoff, typ.String(), limit)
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
	}, nil
}
