package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/michaeldoye/netwatch/internal/netid"
)

const (
	// MaxDevicePorts caps the ports GetDevice returns. The prototype had no
	// cap; the fixed scan profile probes 100 ports, so a real result fits.
	MaxDevicePorts = 200

	// MaxDeviceEvents is how many of a device's latest events GetDevice
	// returns, as in the prototype.
	MaxDeviceEvents = 20
)

// Byte caps on the text of ports and events as it leaves the store.
const (
	maxProtoLen     = 16
	maxServiceLen   = 128
	maxEventTypeLen = 64
	maxDetailLen    = 512
)

// ErrDeviceNotFound reports that no device has the given MAC.
var ErrDeviceNotFound = errors.New("unknown device")

// Port is one open port found by the last scan of a device. Proto and Service
// are untrusted text reported by the scanned host, cleaned and capped like
// the strings of a Device. Port is always 1 to 65535: a stored row with any
// other port number is not a port and is left out.
type Port struct {
	Port      int
	Proto     string
	Service   string
	ScannedAt time.Time
}

// DeviceEvent is one event recorded for a device. Type and Detail are stored
// text, cleaned and capped like the strings of a Device: data to show, never
// text to interpret.
type DeviceEvent struct {
	Time   time.Time
	Type   string
	Detail string
}

// DeviceDetail is everything known about one device.
type DeviceDetail struct {
	Device Device
	// Ports are ordered by number, then protocol, at most MaxDevicePorts.
	Ports []Port
	// PortsTruncated reports that the device has more ports than Ports holds.
	PortsTruncated bool
	// Events are the newest first, at most MaxDeviceEvents.
	Events []DeviceEvent
	// EventsTruncated reports that the device has older events than Events
	// holds, so a burst of events cannot hide the rest without a sign.
	EventsTruncated bool
}

// The detail queries are compile-time constants, with the same casts and
// bounds on stored text as the device list.
const (
	getDevice = selectDevices + `WHERE mac = ? LIMIT 1`

	listDevicePorts = `SELECT
	CAST(port AS INTEGER),
	substr(CAST(proto AS TEXT), 1, 1024),
	substr(CAST(service AS TEXT), 1, 1024),
	CAST(scanned_at AS INTEGER)
FROM ports WHERE mac = ? AND CAST(port AS INTEGER) BETWEEN 1 AND 65535
ORDER BY CAST(port AS INTEGER), CAST(proto AS TEXT) LIMIT ?`

	// id breaks ties within a second, so the order is stable. The search uses
	// the events_mac_ts index, so only this device's events are sorted.
	listDeviceEvents = `SELECT
	CAST(ts AS INTEGER),
	substr(CAST(type AS TEXT), 1, 1024),
	substr(CAST(detail AS TEXT), 1, 4096)
FROM events WHERE mac = ?
ORDER BY CAST(ts AS INTEGER) DESC, id DESC LIMIT ?`
)

// GetDevice returns the device with the given MAC, its open ports from the
// last scan and its latest events. The three are read from one snapshot of
// the database. Ports and Events are never nil when err is nil.
//
// An invalid MAC is netid.ErrInvalidMAC and is never looked up. A MAC with no
// device is ErrDeviceNotFound, even if stray ports or events name it.
func (s *Store) GetDevice(ctx context.Context, mac netid.MAC) (DeviceDetail, error) {
	if !mac.IsValid() {
		return DeviceDetail{}, fmt.Errorf("get device: %w", netid.ErrInvalidMAC)
	}
	detail, err := s.getDevice(ctx, mac.String())
	if err != nil {
		return DeviceDetail{}, fmt.Errorf("get device: %w", classify(err))
	}
	return detail, nil
}

func (s *Store) getDevice(ctx context.Context, mac string) (DeviceDetail, error) {
	// Read-only, so the transaction takes a snapshot and not the write lock.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return DeviceDetail{}, err
	}
	defer tx.Rollback() //nolint:errcheck // read-only: there is nothing to lose.

	var detail DeviceDetail
	detail.Device, err = scanDevice(tx.QueryRowContext(ctx, getDevice, mac))
	if errors.Is(err, sql.ErrNoRows) {
		return DeviceDetail{}, ErrDeviceNotFound
	}
	if err != nil {
		return DeviceDetail{}, err
	}
	if s.afterDeviceRow != nil {
		s.afterDeviceRow()
	}
	// One row past each cap is read only to learn whether the cap cut any.
	detail.Ports, err = collect(ctx, tx, scanPort, listDevicePorts, mac, MaxDevicePorts+1)
	if err != nil {
		return DeviceDetail{}, err
	}
	if len(detail.Ports) > MaxDevicePorts {
		detail.Ports, detail.PortsTruncated = detail.Ports[:MaxDevicePorts], true
	}
	detail.Events, err = collect(ctx, tx, scanDeviceEvent, listDeviceEvents, mac, MaxDeviceEvents+1)
	if err != nil {
		return DeviceDetail{}, err
	}
	if len(detail.Events) > MaxDeviceEvents {
		detail.Events, detail.EventsTruncated = detail.Events[:MaxDeviceEvents], true
	}
	return detail, nil
}

// queryer is the part of *sql.DB and *sql.Tx that runs a query.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// collect runs a query and scans every row. The result is never nil when the
// error is nil.
func collect[T any](ctx context.Context, q queryer, scan func(rowScanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // read-only: rows.Err below reports any failure.

	out := make([]T, 0)
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func scanPort(row rowScanner) (Port, error) {
	var (
		port, scannedAt sql.NullInt64
		proto, service  sql.NullString
	)
	if err := row.Scan(&port, &proto, &service, &scannedAt); err != nil {
		return Port{}, err
	}
	return Port{
		Port:      int(port.Int64), // the query admits only 1 to 65535.
		Proto:     cleanText(proto.String, maxProtoLen),
		Service:   cleanText(service.String, maxServiceLen),
		ScannedAt: timeFromUnix(scannedAt.Int64),
	}, nil
}

func scanDeviceEvent(row rowScanner) (DeviceEvent, error) {
	var (
		ts          sql.NullInt64
		typ, detail sql.NullString
	)
	if err := row.Scan(&ts, &typ, &detail); err != nil {
		return DeviceEvent{}, err
	}
	return DeviceEvent{
		Time:   timeFromUnix(ts.Int64),
		Type:   cleanText(typ.String, maxEventTypeLen),
		Detail: cleanText(detail.String, maxDetailLen),
	}, nil
}
