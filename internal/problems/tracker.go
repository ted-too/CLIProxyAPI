// Package problems keeps a short list of what went wrong lately: upstream
// requests that failed, and conversations that changed credential. It is
// built from the usage records every request already produces, so it costs
// no extra call and no log has to be kept. The list is small and holds one
// line per kind of trouble, not one per request.
package problems

import (
	"context"
	"sort"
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
	// KindUnknownModel is a request for a model no credential offers. It is
	// refused before any provider is asked, so it has no credential.
	KindUnknownModel = "unknown_model"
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
	// statusClientClosed is the status given to a request whose client went
	// away before the answer.
	statusClientClosed = 499
	// maxPlainRun is the longest run of letters and digits a word of a
	// message may have before it is taken for a key. Host names, model
	// names and request ids are made of shorter runs.
	maxPlainRun = 24
	// maxTries caps the failed tries remembered for recovery and for saying
	// what is failing now.
	maxTries = 1000
	// maxModelName is how much of a requested model's name is kept.
	maxModelName = 64
	// maxServed caps the conversations remembered for spotting moves.
	maxServed = 2000
	// servedTTL is how long a conversation's last credential is remembered.
	servedTTL = 6 * time.Hour
)

// Event is one line of the list.
type Event struct {
	// ID names the line for as long as the process runs.
	ID uint64 `json:"id"`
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
}

// try is one failed try, remembered for recoverWindow: long enough to see
// whether its request went through after all, and to say what is failing
// now. Tries are not kept across a restart.
type try struct {
	at   time.Time
	kind string
	// trace is the inbound request it belonged to; scope is its conversation
	// and model. A later success of either means it recovered.
	trace, scope string
	// line is the Event it is counted on.
	line      uint64
	recovered bool
}

type served struct {
	authIndex string
	at        time.Time
}

// Tracker collects events. It implements usage.Plugin.
type Tracker struct {
	mu     sync.Mutex
	events []Event
	tries  []try
	nextID uint64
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
// shortened to maxMessage. An error can also be the proxy's own, made from a
// failed network call, so anything that looks like a secret or an address
// with a query is cut out before it is kept.
func messageOf(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	text := body
	switch {
	case strings.HasPrefix(body, "{"):
		doc := ojson.NewDocString(body)
		for _, path := range []string{"error.message", "message", "error.status", "error"} {
			if found := strings.TrimSpace(doc.Get(path).String()); found != "" && !strings.HasPrefix(found, "{") {
				text = found
				break
			}
		}
	case strings.HasPrefix(body, "<"):
		// A gateway's error page says nothing its status does not.
		return ""
	}
	fields := strings.Fields(text)
	for i, field := range fields {
		fields[i] = redact(field, i > 0 && strings.EqualFold(strings.Trim(fields[i-1], `:"'`), "bearer"))
	}
	text = strings.Join(fields, " ")
	if len(text) > maxMessage {
		cut := maxMessage
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + "…"
	}
	return text
}

// redact returns one word of a message with anything secret-looking cut:
// the sign-in and the query of an address, a token after "Bearer", the value
// of a key or token setting, a key by its prefix, an email's name, and any
// long unbroken run of key-like characters. Host names, model names and
// request ids are made of short runs and are left alone.
func redact(word string, afterBearer bool) string {
	const hidden = "[hidden]"
	if afterBearer {
		return hidden
	}
	if at := strings.Index(word, "://"); at >= 0 {
		rest := word[at+3:]
		if slash := strings.IndexAny(rest, "/?#"); slash < 0 || strings.LastIndex(rest[:slash], "@") >= 0 {
			host := rest
			if slash >= 0 {
				host = rest[:slash]
			}
			if user := strings.LastIndex(host, "@"); user >= 0 {
				rest = rest[user+1:]
			}
		}
		if query := strings.IndexAny(rest, "?#"); query >= 0 {
			rest = rest[:query] + "?…"
		}
		return word[:at+3] + rest
	}
	lower := strings.ToLower(word)
	for _, name := range []string{"key", "token", "secret", "password", "authorization"} {
		if at := strings.Index(lower, name); at >= 0 {
			if sep := strings.IndexAny(word[at+len(name):], "=:"); sep >= 0 && sep <= 2 && at+len(name)+sep+1 < len(word) {
				return word[:at+len(name)+sep+1] + hidden
			}
		}
	}
	bare := strings.Trim(word, `"'.,;:()[]{}<>`)
	for _, prefix := range []string{"sk-", "ya29.", "eyJ", "AIza", "ghp_"} {
		if strings.HasPrefix(bare, prefix) {
			return hidden
		}
	}
	if at := strings.Index(bare, "@"); at > 0 && strings.Contains(bare[at:], ".") {
		return "…" + bare[at:]
	}
	run := 0
	for _, r := range bare {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '+' || r == '=' {
			run++
			if run >= maxPlainRun {
				return hidden
			}
			continue
		}
		run = 0
	}
	return word
}

// HandleUsage implements usage.Plugin.
func (t *Tracker) HandleUsage(_ context.Context, record usage.Record) {
	if t == nil {
		return
	}
	began := record.RequestedAt
	if began.IsZero() {
		began = t.now()
	}
	at := began.Add(record.Latency)
	session := strings.TrimSpace(record.SessionID)
	model := strings.TrimSpace(record.Model)
	trace := strings.TrimSpace(record.TraceID)
	scope := ""
	if session != "" {
		scope = session + "|" + model
	}

	// A request the client gave up on (it closed the connection, as an
	// interrupted agent does) is not a problem.
	if record.Failed && (record.Fail.StatusCode == statusClientClosed || strings.Contains(record.Fail.Body, "context canceled")) {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneTriesLocked(at)
	if record.Failed {
		kind := kindOf(record.Fail)
		line := t.failedLocked(Event{
			At: at, LastAt: at, Kind: kind, Count: 1,
			Provider: record.Provider, Model: model, AuthIndex: record.AuthIndex, SessionID: session,
			Status: record.Fail.StatusCode, Message: messageOf(record.Fail.Body),
		})
		t.tries = append(t.tries, try{at: at, kind: kind, trace: trace, scope: scope, line: line})
		return
	}
	t.recoveredLocked(trace, scope, began)
	t.offeredLocked(model)
	if scope == "" || record.AuthIndex == "" {
		return
	}
	previous, known := t.served[scope]
	if known && previous.authIndex != record.AuthIndex && at.Sub(previous.at) <= servedTTL {
		moved := Event{
			At: at, LastAt: at, Kind: KindMoved, Count: 1,
			Provider: record.Provider, Model: model, AuthIndex: record.AuthIndex,
			FromAuthIndex: previous.authIndex, SessionID: session,
		}
		// The latest failure seen on the credential it left, if there was one.
		var cause *Event
		for i := range t.events {
			e := &t.events[i]
			if e.Kind == KindMoved || e.SessionID != session || e.AuthIndex != previous.authIndex || at.Sub(e.LastAt) > recoverWindow {
				continue
			}
			if cause == nil || e.LastAt.After(cause.LastAt) {
				cause = e
			}
		}
		if cause != nil {
			moved.Cause, moved.Status, moved.Message = cause.Kind, cause.Status, cause.Message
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
	t.served[scope] = served{authIndex: record.AuthIndex, at: at}
}

// NoteUnknownModel records a request for a model the proxy could not route:
// no credential offers it. That is what a client sees when a provider has
// given an account a model the proxy has not heard of yet, or when the
// client is set up with a name that was never right. The name is the
// client's own, so it is cleaned like a provider's message is.
func (t *Tracker) NoteUnknownModel(model string) {
	if t == nil {
		return
	}
	fields := strings.Fields(model)
	if len(fields) == 0 {
		return
	}
	model = redact(fields[0], false)
	if len(model) > maxModelName {
		cut := maxModelName
		for cut > 0 && !utf8.RuneStart(model[cut]) {
			cut--
		}
		model = model[:cut]
	}
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.failedLocked(Event{At: now, LastAt: now, Kind: KindUnknownModel, Count: 1, Model: model, Status: 400})
}

// offeredLocked marks requests for a model nobody offered as made good once
// a request for that model goes through: the model is offered now.
func (t *Tracker) offeredLocked(model string) {
	if model == "" {
		return
	}
	for i := range t.events {
		e := &t.events[i]
		if e.Kind == KindUnknownModel && e.Model == model && e.Recovered < e.Count {
			e.Recovered = e.Count
			t.seq++
		}
	}
}

// failedLocked counts a failed try, on the line it repeats when there is
// one, and returns that line's ID. Lines are not in order of when they last
// happened, because a repeat moves a line's time without moving the line, so
// every line is looked at.
func (t *Tracker) failedLocked(event Event) uint64 {
	var join *Event
	for i := range t.events {
		e := &t.events[i]
		if event.At.Sub(e.LastAt) > joinWindow || e.Kind != event.Kind || e.AuthIndex != event.AuthIndex ||
			e.Model != event.Model || e.Status != event.Status || e.Message != event.Message || e.SessionID != event.SessionID {
			continue
		}
		if join == nil || e.LastAt.After(join.LastAt) {
			join = e
		}
	}
	if join != nil {
		join.Count++
		if event.At.After(join.LastAt) {
			join.LastAt = event.At
		}
		if event.At.Before(join.At) {
			join.At = event.At
		}
		t.seq++
		return join.ID
	}
	return t.appendLocked(event)
}

func (t *Tracker) appendLocked(event Event) uint64 {
	t.nextID++
	event.ID = t.nextID
	t.events = append(t.events, event)
	if len(t.events) > maxEvents {
		t.events = append([]Event(nil), t.events[len(t.events)-maxEvents:]...)
	}
	t.seq++
	return event.ID
}

// pruneTriesLocked forgets tries too old to recover or to matter now.
func (t *Tracker) pruneTriesLocked(now time.Time) {
	keep := 0
	for keep < len(t.tries) && now.Sub(t.tries[keep].at) > recoverWindow {
		keep++
	}
	if over := len(t.tries) - keep - maxTries; over > 0 {
		keep += over
	}
	if keep > 0 {
		t.tries = append([]try(nil), t.tries[keep:]...)
	}
}

// recoveredLocked marks the failed tries a success makes good: those of the
// same inbound request, which the proxy retried itself, and those of the
// same conversation and model before this request began, which the client
// retried.
func (t *Tracker) recoveredLocked(trace, scope string, began time.Time) {
	for i := range t.tries {
		failed := &t.tries[i]
		if failed.recovered {
			continue
		}
		sameRequest := trace != "" && failed.trace == trace
		sameConversation := scope != "" && failed.scope == scope && !failed.at.After(began)
		if !sameRequest && !sameConversation {
			continue
		}
		failed.recovered = true
		for j := range t.events {
			if t.events[j].ID == failed.line {
				t.events[j].Recovered++
				t.seq++
				break
			}
		}
	}
}

// Failing returns, by kind, the tries that failed within window of now and
// have not been seen to recover. Failures of the request itself are left
// out: they say nothing about the hub or a credential.
func (t *Tracker) Failing(now time.Time, window time.Duration) map[string]int {
	out := map[string]int{}
	if t == nil {
		return out
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, failed := range t.tries {
		if failed.recovered || failed.kind == KindRequest || now.Sub(failed.at) > window {
			continue
		}
		out[failed.kind]++
	}
	return out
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
		e.At, e.LastAt = e.At.UTC(), e.LastAt.UTC()
		out = append(out, e)
	}
	// A repeat moves a line's time without moving the line.
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastAt.After(out[j].LastAt) })
	return out
}

var _ usage.Plugin = (*Tracker)(nil)
