package tools

import (
	"context"
	"errors"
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
	// Before is the Next of an earlier result: the list continues after that
	// position. Empty means start from the newest, as when the agent leaves
	// it out.
	Before string `json:"before,omitempty"`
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
// byte budget of a result. Next is then the position of the last event
// listed, to pass back as Before for the ones after it; it is left out of a
// complete list. It is made of two stored integers and no stored text.
type RecentEventsResult struct {
	Events    []Event `json:"events"`
	Truncated bool    `json:"truncated"`
	Next      string  `json:"next,omitempty"`
}

// recentEventsName is the tool's name, as the agent and the log know it.
const recentEventsName = "recent_events"

// errInvalidEventType is the store's wording, written out here so the text
// the agent sees changes only when this line does. It does not repeat the
// argument.
var errInvalidEventType = &AgentError{"type must be one of: new_device, offline, online, ip_change, check_failed"}

// errInvalidEventCursor is the store's wording too, and does not repeat the
// argument either. The agent never writes a cursor of its own, so the
// message says where one comes from, not what one looks like.
var errInvalidEventCursor = &AgentError{"before must be the 'next' value of an earlier result, unchanged"}

// errCutToNothing is logged, never returned: a list was cut and no event of
// it fitted, which the store's caps rule out.
var errCutToNothing = errors.New("recent events: the list was cut but no event fits the result")

// RecentEvents lists the events of the given type from the last args.Hours
// hours, newest first. The result encodes to at most MaxResultBytes of JSON
// and its list is never nil. A type outside the closed set is refused before
// the store is asked anything, and so is a Before that is not a cursor; no
// value of Hours is refused. A list that was cut carries Next, and passing
// each Next back as Before, with the same Hours and Type, reaches every
// event in the window. A cut list always has at least one event and a Next:
// one that could not is an internal error. Every error is an *AgentError.
func (t *Tools) RecentEvents(ctx context.Context, args RecentEventsArgs) (RecentEventsResult, error) {
	typ := store.EventAny
	if args.Type != "" {
		var err error
		if typ, err = store.ParseEventType(args.Type); err != nil {
			return RecentEventsResult{}, errInvalidEventType
		}
	}
	var before store.EventCursor
	if args.Before != "" {
		var err error
		if before, err = store.ParseEventCursor(args.Before); err != nil {
			return RecentEventsResult{}, errInvalidEventCursor
		}
	}
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()

	stored, truncated, err := t.store.RecentEvents(ctx, lookBack(args.Hours), typ, before)
	if err != nil {
		return RecentEventsResult{}, t.fail(ctx, recentEventsName, err)
	}
	events := make([]Event, len(stored))
	for i, e := range stored {
		events[i] = Event{
			ID: e.ID, Time: e.Time, Type: e.Type, MAC: e.MAC, Detail: e.Detail, Known: e.Known,
			IP: e.IP, Hostname: e.Hostname, Vendor: e.Vendor, Label: e.Label, Trusted: e.Trusted,
		}
	}
	events, cut, err := fitRows(events, MaxResultBytes-resultEnvelopeBytes)
	if err != nil {
		return RecentEventsResult{}, t.fail(ctx, recentEventsName, err)
	}
	if !truncated && !cut {
		return RecentEventsResult{Events: events}, nil
	}
	if len(events) == 0 {
		// Cut, with nothing to continue from: the store broke a cap. A list
		// the agent could not page past would hide every event behind it.
		return RecentEventsResult{}, t.fail(ctx, recentEventsName, errCutToNothing)
	}
	// Next is the last event listed, which the byte budget may have moved
	// up from the last one the store returned.
	return RecentEventsResult{Events: events, Truncated: true, Next: stored[len(events)-1].Cursor.String()}, nil
}
