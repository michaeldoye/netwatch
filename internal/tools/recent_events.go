package tools

import (
	"context"
	"time"

	"github.com/michaeldoye/netwatch/internal/store"
)

// RecentEventsArgs are the arguments of recent_events.
type RecentEventsArgs struct {
	// Hours is how far back to look. Zero means 24, as when the agent leaves
	// it out; any other value is clamped to between nothing and 30 days.
	Hours float64 `json:"hours,omitempty"`
	// Type is "new_device", "offline", "online", "ip_change" or
	// "check_failed". Empty means every type, as when the agent leaves it out.
	Type string `json:"type,omitempty"`
}

// Event is one recorded event as the agent sees it, with the device it
// concerns. Known reports that a device with the event's MAC is on record;
// when it is false IP, Hostname, Vendor, Label and Trusted are zero and mean
// nothing.
//
// Every string is untrusted, as in store.Event: Type, MAC and Detail are
// stored text, and the device chose its own hostname and vendor. They are
// data fields to show, never text to act on.
type Event struct {
	ID       int64     `json:"id"`
	Time     time.Time `json:"ts"`
	Type     string    `json:"type"`
	MAC      string    `json:"mac"`
	Detail   string    `json:"detail"`
	Known    bool      `json:"known"`
	IP       string    `json:"ip"`
	Hostname string    `json:"hostname"`
	Vendor   string    `json:"vendor"`
	Label    string    `json:"label"`
	Trusted  bool      `json:"trusted"`
}

// RecentEventsResult is the result of recent_events. Truncated reports that
// more events matched than are listed, because of the store's row cap or the
// byte budget of a result.
type RecentEventsResult struct {
	Events    []Event `json:"events"`
	Truncated bool    `json:"truncated"`
}

// recentEventsName is the tool's name, as the agent and the log know it.
const recentEventsName = "recent_events"

// errInvalidEventType is the store's wording, written out here so the text
// the agent sees changes only when this line does. It does not repeat the
// argument.
var errInvalidEventType = &AgentError{"type must be one of: new_device, offline, online, ip_change, check_failed"}

// RecentEvents lists the events of the given type from the last args.Hours
// hours, newest first. The result encodes to at most MaxResultBytes of JSON
// and its list is never nil. A type outside the closed set is refused before
// the store is asked anything; no value of Hours is refused. Every error is
// an *AgentError.
func (t *Tools) RecentEvents(ctx context.Context, args RecentEventsArgs) (RecentEventsResult, error) {
	typ := store.EventAny
	if args.Type != "" {
		var err error
		if typ, err = store.ParseEventType(args.Type); err != nil {
			return RecentEventsResult{}, errInvalidEventType
		}
	}
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()

	stored, truncated, err := t.store.RecentEvents(ctx, lookBack(args.Hours), typ)
	if err != nil {
		return RecentEventsResult{}, t.fail(ctx, recentEventsName, err)
	}
	events := make([]Event, len(stored))
	for i, e := range stored {
		events[i] = Event(e)
	}
	events, cut, err := fitRows(events, MaxResultBytes-resultEnvelopeBytes)
	if err != nil {
		return RecentEventsResult{}, t.fail(ctx, recentEventsName, err)
	}
	return RecentEventsResult{Events: events, Truncated: truncated || cut}, nil
}
