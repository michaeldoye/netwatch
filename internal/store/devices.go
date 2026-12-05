package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxDevices caps the rows ListDevices returns, as in the prototype.
	MaxDevices = 200

	// OnlineWindow is how recently a device must have been seen to count as
	// online, as in the prototype.
	OnlineWindow = 10 * time.Minute
)

// Byte caps on the text of a device as it leaves the store. The values in the
// database come from the network or from an adopted database, so they are
// capped again here whatever the writers did.
const (
	maxMACLen      = 17  // aa:bb:cc:dd:ee:ff
	maxIPLen       = 45  // the longest textual IPv6 address
	maxHostnameLen = 253 // the longest DNS name
	maxVendorLen   = 128
	maxLabelLen    = 320 // 80 characters of up to four bytes each
)

// ErrInvalidStatus reports a device status outside the closed set.
var ErrInvalidStatus = errors.New("status must be one of: all, online, offline, untrusted")

// DeviceStatus selects which devices ListDevices returns. The zero value is
// not a status.
type DeviceStatus uint8

// The device statuses, as in the prototype.
const (
	// StatusAll selects every device.
	StatusAll DeviceStatus = iota + 1
	// StatusOnline selects devices seen within OnlineWindow.
	StatusOnline
	// StatusOffline selects devices not seen within OnlineWindow.
	StatusOffline
	// StatusUntrusted selects devices nobody has marked as trusted.
	StatusUntrusted
)

// ParseDeviceStatus converts the exact text "all", "online", "offline" or
// "untrusted". Anything else is ErrInvalidStatus.
func ParseDeviceStatus(s string) (DeviceStatus, error) {
	switch s {
	case "all":
		return StatusAll, nil
	case "online":
		return StatusOnline, nil
	case "offline":
		return StatusOffline, nil
	case "untrusted":
		return StatusUntrusted, nil
	default:
		return 0, ErrInvalidStatus
	}
}

// String returns the text ParseDeviceStatus accepts, or "invalid".
func (s DeviceStatus) String() string {
	switch s {
	case StatusAll:
		return "all"
	case StatusOnline:
		return "online"
	case StatusOffline:
		return "offline"
	case StatusUntrusted:
		return "untrusted"
	default:
		return "invalid"
	}
}

// Device is one row of the inventory.
//
// Every string in it is untrusted: a device chooses its own hostname and
// vendor string, and the label was typed by an agent. They are data to show,
// never text to interpret. The store guarantees only that each is valid
// UTF-8, free of control and formatting characters, and capped in size. MAC
// and IP are the stored text, not validated identifiers: a malformed MAC in an
// adopted database is cut to the length of a real one, so it may match no row
// when looked up. A NULL column and an empty one both read as "". The times
// are whole seconds in UTC, clamped to the years 1970 to 9999.
type Device struct {
	MAC       string
	IP        string
	Hostname  string
	Vendor    string
	Label     string
	Trusted   bool
	FirstSeen time.Time
	LastSeen  time.Time
}

// The device queries. They are compile-time constants: the shared column list
// and ordering are joined by the compiler, and the only values that vary are
// bound as parameters.
//
// The casts and substr make any stored type readable and bound how much text
// is read from one row: the columns have a declared affinity but no type
// check, so an adopted database can hold anything.
const (
	selectDevices = `SELECT
	substr(CAST(mac AS TEXT), 1, 1024),
	substr(CAST(ip AS TEXT), 1, 1024),
	substr(CAST(hostname AS TEXT), 1, 1024),
	substr(CAST(vendor AS TEXT), 1, 1024),
	substr(CAST(label AS TEXT), 1, 1024),
	CAST(trusted AS INTEGER),
	CAST(first_seen AS INTEGER),
	CAST(last_seen AS INTEGER)
FROM devices `
	// Filters and ordering use the same casts as the columns returned, so a
	// row can never be listed under a status its own fields contradict.
	orderDevices = ` ORDER BY CAST(last_seen AS INTEGER) DESC, mac LIMIT ?`

	listAllDevices       = selectDevices + orderDevices
	listOnlineDevices    = selectDevices + `WHERE CAST(last_seen AS INTEGER) >= ?` + orderDevices
	listOfflineDevices   = selectDevices + `WHERE CAST(last_seen AS INTEGER) < ?` + orderDevices
	listUntrustedDevices = selectDevices + `WHERE CAST(trusted AS INTEGER) = 0` + orderDevices
)

// maxUnixTime is the last second of the year 9999, the latest time the
// standard encoders accept.
const maxUnixTime = 253402300799

// timeFromUnix converts a stored timestamp, clamped to the years 1970 to
// 9999 so one absurd value cannot make a whole result unencodable.
func timeFromUnix(sec int64) time.Time {
	return time.Unix(min(max(sec, 0), maxUnixTime), 0).UTC()
}

// ListDevices returns the devices with the given status, most recently seen
// first, at most MaxDevices of them. truncated reports that more matched than
// were returned: anything on the network can invent devices, so a caller must
// be able to tell a complete list from one the cap cut short. A device stamped
// ahead of the store's clock counts as online: after a power cut the Pi's
// clock can restart behind real time until the network corrects it. The list
// is never nil when err is nil. A status outside the closed set is
// ErrInvalidStatus.
func (s *Store) ListDevices(ctx context.Context, status DeviceStatus) (devices []Device, truncated bool, err error) {
	// One row past the cap is read only to learn whether the cap cut anything.
	const limit = MaxDevices + 1
	cutoff := s.clk.Now().Add(-OnlineWindow).Unix()
	var rows *sql.Rows
	switch status {
	case StatusAll:
		rows, err = s.db.QueryContext(ctx, listAllDevices, limit)
	case StatusOnline:
		rows, err = s.db.QueryContext(ctx, listOnlineDevices, cutoff, limit)
	case StatusOffline:
		rows, err = s.db.QueryContext(ctx, listOfflineDevices, cutoff, limit)
	case StatusUntrusted:
		rows, err = s.db.QueryContext(ctx, listUntrustedDevices, limit)
	default:
		return nil, false, fmt.Errorf("list devices: %w", ErrInvalidStatus)
	}
	if err != nil {
		return nil, false, fmt.Errorf("list devices: %w", classify(err))
	}
	defer rows.Close() //nolint:errcheck // read-only: rows.Err below reports any failure.

	devices = make([]Device, 0)
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, false, fmt.Errorf("list devices: %w", classify(err))
		}
		devices = append(devices, d)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("list devices: %w", classify(err))
	}
	if len(devices) > MaxDevices {
		return devices[:MaxDevices], true, nil
	}
	return devices, false, nil
}

// rowScanner is the part of *sql.Rows and *sql.Row that reads one row.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanDevice(row rowScanner) (Device, error) {
	var (
		mac, ip, hostname, vendor, label sql.NullString
		trusted, firstSeen, lastSeen     sql.NullInt64
	)
	if err := row.Scan(&mac, &ip, &hostname, &vendor, &label, &trusted, &firstSeen, &lastSeen); err != nil {
		return Device{}, err
	}
	return Device{
		MAC:       cleanText(mac.String, maxMACLen),
		IP:        cleanText(ip.String, maxIPLen),
		Hostname:  cleanText(hostname.String, maxHostnameLen),
		Vendor:    cleanText(vendor.String, maxVendorLen),
		Label:     cleanText(label.String, maxLabelLen),
		Trusted:   trusted.Int64 != 0,
		FirstSeen: timeFromUnix(firstSeen.Int64),
		LastSeen:  timeFromUnix(lastSeen.Int64),
	}, nil
}

// cleanText makes untrusted text safe to hand on as data: invalid UTF-8 and
// the characters unsafeRune names are dropped, every space character becomes
// a plain space, and the result is cut to at most limit bytes without
// splitting a character.
func cleanText(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unsafeRune(r):
			return -1
		case unicode.Is(unicode.Zs, r):
			return ' '
		default:
			return r
		}
	}, strings.ToValidUTF8(s, ""))
	if len(s) <= limit {
		return s
	}
	cut := max(limit, 0)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// blankRunes are letters and marks that render as nothing, so they pass
// unicode.IsGraphic yet can hide or pad text.
const blankRunes = "\u034f\u115f\u1160\u17b4\u17b5\u2800\u3164\uffa0"

// unsafeRune reports characters that have no place in a name or label and
// can disguise, hide or restructure text. That is everything that is not a
// letter, mark, number, punctuation, symbol or space (control characters
// including newlines and escape, formatting characters such as bidirectional
// overrides, zero-width spaces and tag characters, line and paragraph
// separators, private-use and unassigned code points), plus variation
// selectors and the blank letters, which can carry text a person cannot see.
// Combining marks are kept: many languages cannot be written without them.
func unsafeRune(r rune) bool {
	return !unicode.IsGraphic(r) || unicode.Is(unicode.Variation_Selector, r) ||
		strings.ContainsRune(blankRunes, r)
}
