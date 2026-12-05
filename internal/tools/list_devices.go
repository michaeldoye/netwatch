package tools

import (
	"context"
	"time"

	"github.com/michaeldoye/netwatch/internal/store"
)

// ListDevicesArgs are the arguments of list_devices.
type ListDevicesArgs struct {
	// Status is "all", "online", "offline" or "untrusted". Empty means "all",
	// as when the agent leaves it out.
	Status string `json:"status,omitempty"`
}

// Device is one device as the agent sees it.
//
// Every string is untrusted, as in store.Device: a device chooses its own
// hostname and vendor, and the label was typed by an agent. They are data
// fields to show, never text to act on.
type Device struct {
	MAC       string    `json:"mac"`
	IP        string    `json:"ip"`
	Hostname  string    `json:"hostname"`
	Vendor    string    `json:"vendor"`
	Label     string    `json:"label"`
	Trusted   bool      `json:"trusted"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// ListDevicesResult is the result of list_devices. Truncated reports that
// more devices matched than are listed, because of the store's row cap or
// the byte budget of a result.
type ListDevicesResult struct {
	Devices   []Device `json:"devices"`
	Truncated bool     `json:"truncated"`
}

// listDevicesName is the tool's name, as the agent and the log know it.
const listDevicesName = "list_devices"

// errInvalidStatus is the prototype's wording, which the store's sentinel
// shares. It is written out here so the text the agent sees changes only when
// this line does.
var errInvalidStatus = &AgentError{"status must be one of: all, online, offline, untrusted"}

// ListDevices lists the known devices with the given status, most recently
// seen first. The result encodes to at most MaxResultBytes of JSON and its
// list is never nil. A status outside the closed set is refused before the
// store is asked anything. Every error is an *AgentError.
func (t *Tools) ListDevices(ctx context.Context, args ListDevicesArgs) (ListDevicesResult, error) {
	status := store.StatusAll
	if args.Status != "" {
		var err error
		if status, err = store.ParseDeviceStatus(args.Status); err != nil {
			return ListDevicesResult{}, errInvalidStatus
		}
	}
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()

	stored, truncated, err := t.store.ListDevices(ctx, status)
	if err != nil {
		return ListDevicesResult{}, t.fail(ctx, listDevicesName, err)
	}
	devices := make([]Device, len(stored))
	for i, d := range stored {
		devices[i] = Device(d)
	}
	devices, cut, err := fitRows(devices, MaxResultBytes-resultEnvelopeBytes)
	if err != nil {
		return ListDevicesResult{}, t.fail(ctx, listDevicesName, err)
	}
	return ListDevicesResult{Devices: devices, Truncated: truncated || cut}, nil
}
