// Package problems keeps a short list of what went wrong lately: upstream
// requests that failed, and conversations that changed credential. It is
// built from the usage records every request already produces, so it costs
// no extra call and no log has to be kept. The list is small and holds one
// line per kind of trouble, not one per request.
package problems

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

// Kinds of event.
const (
	// KindRateLimited is a 429: the credential's limit was hit.
	KindRateLimited = "rate_limited"
	// KindAuth is a 401 or 403: the provider refused the credential.
	KindAuth = "auth"
	// KindOverloaded is a 503 or 529: the provider had no capacity.
	KindOverloaded = "overloaded"
	// KindUpstream is any other 5xx from the provider.
	KindUpstream = "upstream"
	// KindRequest is a failure of the request itself, such as a 400: no
	// other credential would have done better.
	KindRequest = "request"
	// KindTruncated is a stream that ended without its last frame.
	KindTruncated = "truncated"
	// KindNetwork is a request that got no answer.
	KindNetwork = "network"
	// KindMoved is a conversation that changed credential.
	KindMoved = "moved"
)

const (
	// maxEvents caps the list; the oldest are dropped.
	maxEvents = 400
	// maxAge is how long an event is kept.
	maxAge = 7 * 24 * time.Hour
	// joinWindow is how long after an event the same trouble is added to it
	// instead of making a new line.
	joinWindow = 10 * time.Minute
	// recoverWindow is how far back a success looks for failed tries of the
	// same request, and a move looks for the failure that caused it.
	recoverWindow = 15 * time.Minute
	// maxMessage is how much of a provider's error text is kept.
	maxMessage = 240
	// maxServed caps the conversations remembered for spotting moves.
	maxServed = 2000
	// servedTTL is how long a conversation's last credential is remembered.
	servedTTL = 6 * time.Hour
)

// Event is one line of the list.
type Event struct {
	// At is when it first happened and LastAt when it last did.
	At     time.Time `json:"at"`
	LastAt time.Time `json:"last_at"`
	Kind   string    `json:"kind"`
	// Count is how many times it happened between At and LastAt.
	Count int `json:"count"`
	// Recovered is how many of those were tries of a request that then went
	// through, on this credential or another.
	Recovered int    `json:"recovered"`
	Provider  string `json:"provider"`
	Model     string `json:"model,omitempty"`
	// AuthIndex is the credential it happened on; for a move, the one the
	// conversation went to.
	AuthIndex string `json:"auth_index"`
	// FromAuthIndex is the credential a moved conversation left.
	FromAuthIndex string `json:"from_auth_index,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	// Status is the provider's HTTP status, 0 when there was none.
	Status int `json:"status,omitempty"`
	// Message is the provider's own words, shortened. For a move it is the
	// failure that came before it, when there was one.
	Message string `json:"message,omitempty"`
	// Cause is, for a move, the kind of failure that came before it on the
	// credential it left; empty when none was seen.
	Cause string `json:"cause,omitempty"`

	// traces are the inbound requests whose tries are counted here and have
	// not been seen to succeed. They are not kept across a restart.
	traces []string
}

type served struct {
	authIndex string
	at        time.Time
}

// Tracker collects events. It implements usage.Plugin.
type Tracker struct {
	mu     sync.Mutex
	events []Event
	// served is the credential that last answered each conversation, per model.
	served map[string]served
	// seq counts changes to events and flushed is its value at the last
	// write, so a change made during a write is not taken as written.
	seq, flushed uint64
	now          func() time.Time
	startOnce    sync.Once
}

// NewTracker builds an empty tracker.
func NewTracker() *Tracker {
	return &Tracker{served: make(map[string]served), now: time.Now}
}

var defaultTracker = NewTracker()

// Default returns the process-wide tracker.
func Default() *Tracker { return defaultTracker }

// kindOf classifies a failed try.
func kindOf(fail usage.Failure) string {
	switch {
	case fail.Code == usage.FailureStreamTruncatedCode:
		return KindTruncated
	case fail.Code == usage.FailureRequestScopedCode:
		return KindRequest
	case fail.StatusCode == 429:
		return KindRateLimited
	case fail.StatusCode == 401 || fail.StatusCode == 403:
		return KindAuth
	case fail.StatusCode == 503 || fail.StatusCode == 529:
		return KindOverloaded
	case fail.StatusCode >= 500:
		return KindUpstream
	case fail.StatusCode == 0 || fail.StatusCode == 408:
		return KindNetwork
	default:
		return KindRequest
	}
}

// messageOf returns the provider's own explanation from an error body,
// shortened to maxMessage.
func messageOf(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	text := body
	if strings.HasPrefix(body, "{") {
		doc := ojson.NewDocString(body)
		for _, path := range []string{"error.message", "message", "error.status", "error"} {
			if found := strings.TrimSpace(doc.Get(path).String()); found != "" && !strings.HasPrefix(found, "{") {
				text = found
				break
			}
		}
	}
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > maxMessage {
		cut := maxMessage
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + "…"
	}
	return text
}

// HandleUsage implements usage.Plugin.
func (t *Tracker) HandleUsage(_ context.Context, record usage.Record) {
	if t == nil {
		return
	}
	at := t.now()
	if !record.RequestedAt.IsZero() {
		at = record.RequestedAt.Add(record.Latency)
	}
	session := strings.TrimSpace(record.SessionID)
	model := strings.TrimSpace(record.Model)
	trace := strings.TrimSpace(record.TraceID)

	t.mu.Lock()
	defer t.mu.Unlock()
	if record.Failed {
		t.failedLocked(Event{
			At: at, LastAt: at, Kind: kindOf(record.Fail), Count: 1,
			Provider: record.Provider, Model: model, AuthIndex: record.AuthIndex, SessionID: session,
			Status: record.Fail.StatusCode, Message: messageOf(record.Fail.Body),
		}, trace)
		return
	}
	if trace != "" {
		t.recoveredLocked(trace, at)
	}
	if session == "" || record.AuthIndex == "" {
		return
	}
	key := session + "|" + model
	previous, known := t.served[key]
	if known && previous.authIndex != record.AuthIndex && at.Sub(previous.at) <= servedTTL {
		moved := Event{
			At: at, LastAt: at, Kind: KindMoved, Count: 1,
			Provider: record.Provider, Model: model, AuthIndex: record.AuthIndex,
			FromAuthIndex: previous.authIndex, SessionID: session,
		}
		// The failure that pushed it off, if one was seen on the credential it left.
		for i := len(t.events) - 1; i >= 0; i-- {
			e := t.events[i]
			if at.Sub(e.LastAt) > recoverWindow {
				break
			}
			if e.Kind != KindMoved && e.SessionID == session && e.AuthIndex == previous.authIndex {
				moved.Cause, moved.Status, moved.Message = e.Kind, e.Status, e.Message
				break
			}
		}
		t.appendLocked(moved)
	}
	if !known && len(t.served) >= maxServed {
		for id, entry := range t.served {
			if at.Sub(entry.at) > servedTTL {
				delete(t.served, id)
			}
		}
		if len(t.served) >= maxServed {
			// Still full of live conversations: start again sooner than grow.
			t.served = make(map[string]served)
		}
	}
	t.served[key] = served{authIndex: record.AuthIndex, at: at}
}

// failedLocked adds a failed try, to the line it repeats when there is one.
func (t *Tracker) failedLocked(event Event, trace string) {
	for i := len(t.events) - 1; i >= 0; i-- {
		e := &t.events[i]
		if event.At.Sub(e.LastAt) > joinWindow {
			break
		}
		if e.Kind == event.Kind && e.AuthIndex == event.AuthIndex && e.Model == event.Model &&
			e.Status == event.Status && e.Message == event.Message && e.SessionID == event.SessionID {
			e.Count++
			e.LastAt = event.At
			if trace != "" {
				e.traces = append(e.traces, trace)
			}
			t.seq++
			return
		}
	}
	if trace != "" {
		event.traces = []string{trace}
	}
	t.appendLocked(event)
}

func (t *Tracker) appendLocked(event Event) {
	t.events = append(t.events, event)
	if len(t.events) > maxEvents {
		t.events = append([]Event(nil), t.events[len(t.events)-maxEvents:]...)
	}
	t.seq++
}

// recoveredLocked marks the failed tries of a request that has now succeeded.
func (t *Tracker) recoveredLocked(trace string, at time.Time) {
	for i := len(t.events) - 1; i >= 0; i-- {
		e := &t.events[i]
		if at.Sub(e.LastAt) > recoverWindow {
			break
		}
		kept := e.traces[:0]
		for _, id := range e.traces {
			if id == trace {
				e.Recovered++
				t.seq++
				continue
			}
			kept = append(kept, id)
		}
		e.traces = kept
	}
}

// Recent returns the events that last happened within since of now, newest
// first.
func (t *Tracker) Recent(now time.Time, since time.Duration) []Event {
	out := []Event{}
	if t == nil {
		return out
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := len(t.events) - 1; i >= 0; i-- {
		e := t.events[i]
		if now.Sub(e.LastAt) > since {
			continue
		}
		e.At, e.LastAt, e.traces = e.At.UTC(), e.LastAt.UTC(), nil
		out = append(out, e)
	}
	return out
}

var _ usage.Plugin = (*Tracker)(nil)
