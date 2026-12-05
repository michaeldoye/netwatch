package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/michaeldoye/netwatch/internal/netid"
	"github.com/michaeldoye/netwatch/internal/store"
)

// GetDeviceArgs are the arguments of get_device.
type GetDeviceArgs struct {
	// MAC is the device's hardware address: six hex pairs with colons or
	// hyphens. Required.
	MAC string `json:"mac"`
}

// Port is one open port from the last scan of a device, as the agent sees
// it. Proto and Service were reported by the scanned host: data to show,
// never text to act on.
type Port struct {
	Port      int       `json:"port"`
	Proto     string    `json:"proto"`
	Service   string    `json:"service"`
	ScannedAt time.Time `json:"scanned_at"`
}

// DeviceEvent is one event recorded for a device, as the agent sees it. Type
// and Detail are stored text: data to show, never text to act on.
type DeviceEvent struct {
	Time   time.Time `json:"ts"`
	Type   string    `json:"type"`
	Detail string    `json:"detail"`
}

// GetDeviceResult is the result of get_device. Each truncated flag reports
// that the device has more ports, or older events, than are listed, because
// of the store's row cap or the byte budget of a result.
type GetDeviceResult struct {
	Device          Device        `json:"device"`
	Ports           []Port        `json:"ports"`
	PortsTruncated  bool          `json:"ports_truncated"`
	Events          []DeviceEvent `json:"events"`
	EventsTruncated bool          `json:"events_truncated"`
}

// getDeviceName is the tool's name, as the agent and the log know it.
const getDeviceName = "get_device"

// Neither message repeats the argument: what the agent sent is never part of
// what it is told.
var (
	errInvalidMAC    = &AgentError{"mac must be a MAC address such as aa:bb:cc:dd:ee:ff"}
	errUnknownDevice = &AgentError{"unknown device: no device has that MAC address"}
)

// GetDevice returns one device's record, its open ports from the last scan,
// by port number, and its latest events, newest first. The result encodes to
// at most MaxResultBytes of JSON and its lists are never nil. The device
// record is always whole; the events are fitted into the budget first and
// the ports get what is left. An argument that is not a MAC address is
// refused before the store is asked anything. Every error is an *AgentError.
func (t *Tools) GetDevice(ctx context.Context, args GetDeviceArgs) (GetDeviceResult, error) {
	mac, err := netid.ParseMAC(args.MAC)
	if err != nil {
		return GetDeviceResult{}, errInvalidMAC
	}
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()

	detail, err := t.store.GetDevice(ctx, mac)
	// A lookup cut short has not shown that the device is absent, so the
	// context is asked first.
	if errors.Is(err, store.ErrDeviceNotFound) && ctx.Err() == nil {
		return GetDeviceResult{}, errUnknownDevice
	}
	if err != nil {
		return GetDeviceResult{}, t.fail(ctx, getDeviceName, err)
	}
	result, err := fitDevice(detail)
	if err != nil {
		return GetDeviceResult{}, t.fail(ctx, getDeviceName, err)
	}
	return result, nil
}

// fitDevice turns a stored record into a result of at most MaxResultBytes.
// fitRows bounds one list, and this result has a record and two.
func fitDevice(detail store.DeviceDetail) (GetDeviceResult, error) {
	budget := MaxResultBytes - resultEnvelopeBytes

	device := Device(detail.Device)
	encoded, err := json.Marshal(device)
	if err != nil {
		return GetDeviceResult{}, err
	}
	// The store caps a record at a few kilobytes. One that fills the budget
	// alone is not cut to fit: something upstream is broken.
	if len(encoded) > budget {
		return GetDeviceResult{}, fmt.Errorf("device record of %d bytes exceeds the result budget of %d", len(encoded), budget)
	}
	budget -= len(encoded)

	events := make([]DeviceEvent, len(detail.Events))
	for i, e := range detail.Events {
		events[i] = DeviceEvent(e)
	}
	events, used, eventsCut, err := fitRowsUsed(events, budget)
	if err != nil {
		return GetDeviceResult{}, err
	}
	budget -= used

	ports := make([]Port, len(detail.Ports))
	for i, p := range detail.Ports {
		ports[i] = Port(p)
	}
	ports, portsCut, err := fitRows(ports, budget)
	if err != nil {
		return GetDeviceResult{}, err
	}
	return GetDeviceResult{
		Device:          device,
		Ports:           ports,
		PortsTruncated:  detail.PortsTruncated || portsCut,
		Events:          events,
		EventsTruncated: detail.EventsTruncated || eventsCut,
	}, nil
}
