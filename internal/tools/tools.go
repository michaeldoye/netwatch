// Package tools holds the logic of the MCP tools: one file per tool, each a
// method that turns validated arguments into a bounded result over the store.
// It knows nothing of the MCP SDK or of HTTP; internal/mcpserver decodes the
// arguments, calls a method here and encodes what comes back.
//
// The caller is an AI agent that hostile data may be steering. The rules
// every tool keeps are in docs/decisions/0006-tool-layer.md.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"
	"unicode/utf8"

	"github.com/michaeldoye/netwatch/internal/netid"
	"github.com/michaeldoye/netwatch/internal/store"
)

const (
	// DefaultTimeout is how long one tool call may take unless configured.
	DefaultTimeout = 15 * time.Second

	// MaxTimeout is the longest configurable timeout: beyond it a call that
	// hangs would hold a database connection for as good as ever.
	MaxTimeout = 2 * time.Minute

	// MaxResultBytes is the most a tool result may come to once encoded as
	// JSON. The store caps rows and the bytes of each string, but JSON writes
	// some characters as six bytes, so a full list of hostile rows is several
	// times the size of an honest one.
	MaxResultBytes = 256 << 10

	// resultEnvelopeBytes is the part of MaxResultBytes kept back for
	// everything in a result other than its rows: braces, field names, flags.
	resultEnvelopeBytes = 256

	// maxLoggedErrorBytes caps the text of an internal error in the log. A
	// later tool's error may carry text from the network, such as the output
	// of a scanner.
	maxLoggedErrorBytes = 512
)

// Store is what the tools read from. *store.Store provides it.
type Store interface {
	ListDevices(ctx context.Context, status store.DeviceStatus) (devices []store.Device, truncated bool, err error)
	GetDevice(ctx context.Context, mac netid.MAC) (store.DeviceDetail, error)
	RecentEvents(ctx context.Context, window time.Duration, typ store.EventType, before store.EventCursor) (events []store.Event, truncated bool, err error)
}

// Config is what the tools are built from.
type Config struct {
	// Store is read by every tool. Required.
	Store Store
	// Log receives one line for each call that fails. Required.
	Log *slog.Logger
	// Timeout is how long one call may take, whatever the caller's context
	// allows. Zero means DefaultTimeout; it may not exceed MaxTimeout.
	Timeout time.Duration
}

// Tools runs the MCP tools. Its methods are safe for concurrent use.
type Tools struct {
	store   Store
	log     *slog.Logger
	timeout time.Duration
}

// New returns the tools, or an error if the configuration is incomplete or
// out of range.
func New(cfg Config) (*Tools, error) {
	if cfg.Timeout == 0 {
		cfg.Timeout = DefaultTimeout
	}
	switch {
	case cfg.Store == nil:
		return nil, errors.New("tools: a store is required")
	case cfg.Log == nil:
		return nil, errors.New("tools: a logger is required")
	case cfg.Timeout < 0 || cfg.Timeout > MaxTimeout:
		return nil, errors.New("tools: the timeout must be positive and at most MaxTimeout")
	}
	return &Tools{store: cfg.Store, log: cfg.Log, timeout: cfg.Timeout}, nil
}

// AgentError is an error whose text was written for the agent: a fixed,
// deliberate message that holds nothing internal and nothing the caller sent.
// Every error a tool returns is one. Whatever caused it has been logged and
// is not wrapped, so it cannot be reached through the error.
type AgentError struct {
	message string
}

// Error returns the message for the agent.
func (e *AgentError) Error() string { return e.message }

// The failures every tool can report.
var (
	errBusy      = &AgentError{"the database is busy, try again in a moment"}
	errTimeout   = &AgentError{"the request took too long and was stopped"}
	errCancelled = &AgentError{"the request was cancelled"}
	errInternal  = &AgentError{"internal error"}
)

// fail turns the error of a failed call into the one the agent sees, and
// logs what really happened, once. ctx is the context the call ran under,
// with the tool's own deadline.
//
// Whether the call was cancelled or ran out of time is read from that
// context, never from the error: an error that merely wraps a context error
// (from a step with its own deadline, say) is an internal failure, and a
// driver that reports an interrupted query in its own words is still a
// timeout. A cancelled call is logged too, at a lower level, because an
// acting tool that is abandoned partway must leave a trace. Nothing is
// retried: a busy database is reported.
func (t *Tools) fail(ctx context.Context, tool string, err error) *AgentError {
	shown, level := errInternal, slog.LevelError
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		shown, level = errCancelled, slog.LevelInfo
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		shown = errTimeout
	case errors.Is(err, store.ErrBusy):
		shown = errBusy
	}
	t.log.Log(ctx, level, "tool call failed",
		slog.String("tool", tool), slog.String("outcome", shown.message), slog.String("error", capped(err.Error(), maxLoggedErrorBytes)))
	return shown
}

// defaultHours is how far back a history tool looks when the agent does not
// say, as in the prototype.
const defaultHours = 24

// lookBack converts the hours argument of a history tool to the window the
// store is asked for. Zero is the argument left out and means defaultHours;
// every other value is clamped by the store, so none is refused.
func lookBack(hours float64) time.Duration {
	if hours == 0 {
		hours = defaultHours
	}
	return store.WindowFromHours(hours)
}

// capped cuts s to at most limit bytes without splitting a character.
func capped(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// fitRows returns the longest prefix of rows that encodes as JSON, with the
// commas between them, in at most budget bytes, and whether any row was cut.
// The brackets of the array are not counted: they are part of the envelope.
// The rows kept are never nil when err is nil, so they encode as an array.
func fitRows[T any](rows []T, budget int) (kept []T, cut bool, err error) {
	kept, _, cut, err = fitRowsUsed(rows, budget)
	return kept, cut, err
}

// fitRowsUsed is fitRows for a result with more than one list: it also
// reports how many bytes of the budget the rows kept take, so the caller can
// give the rest to the next list.
func fitRowsUsed[T any](rows []T, budget int) (kept []T, used int, cut bool, err error) {
	if rows == nil {
		rows = []T{}
	}
	for i := range rows {
		encoded, err := json.Marshal(rows[i])
		if err != nil {
			return nil, 0, false, err
		}
		size := len(encoded)
		if i > 0 {
			size++ // the comma before this row.
		}
		if used+size > budget {
			return rows[:i], used, true, nil
		}
		used += size
	}
	return rows, used, false, nil
}
