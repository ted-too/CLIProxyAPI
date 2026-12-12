// Package cachehealth keeps a running tally of prompt-cache behaviour per
// credential and per conversation, from the usage records every executor
// already publishes. It answers the question session affinity exists for:
// are conversations reading their cache, or paying to write it again?
//
// It is provider-agnostic. It only relies on the canonical token breakdown,
// and it draws conclusions about rewrites only for providers that report
// cache writes.
package cachehealth

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

const (
	// minCacheableTokens is the prompt size below which a provider may not
	// cache at all, so a missing cache read proves nothing.
	minCacheableTokens = 4096
	// idleGap is the shortest provider cache lifetime. A cold request after a
	// longer pause is expected, not a fault.
	idleGap = 5 * time.Minute
	// maxSessions bounds memory; the least recently active conversation is
	// dropped first.
	maxSessions = 2000
	// sessionTTL drops conversations that have been quiet this long.
	sessionTTL = 24 * time.Hour
	// hourBuckets is the length of the per-credential rolling window.
	hourBuckets = 60
)

// Conversation verdicts.
const (
	VerdictHealthy   = "healthy"
	VerdictMoved     = "moved"
	VerdictRewriting = "rewriting"
)

// Cache reporting levels, by what the provider's usage figures contain.
const (
	ReportingReadWrite = "read_write"
	ReportingReadOnly  = "read_only"
	ReportingNone      = "none"
)

// Totals are token counts for a set of requests.
type Totals struct {
	Requests         int64 `json:"requests"`
	InputTokens      int64 `json:"input_tokens"`
	UncachedTokens   int64 `json:"uncached_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
	// CacheWriteClassedTokens are the cache writes the provider named a
	// lifetime for, and CacheWriteLongTokens those of them kept an hour or
	// longer, which providers charge more for. Both are part of
	// CacheWriteTokens.
	CacheWriteClassedTokens int64 `json:"cache_write_classed_tokens,omitempty"`
	CacheWriteLongTokens    int64 `json:"cache_write_long_tokens,omitempty"`
	OutputTokens            int64 `json:"output_tokens"`
	// HitRate is cache-read tokens as a share of all input tokens, 0-1.
	HitRate float64 `json:"hit_rate"`
}

func (t *Totals) add(o Totals) {
	t.Requests += o.Requests
	t.InputTokens += o.InputTokens
	t.UncachedTokens += o.UncachedTokens
	t.CacheReadTokens += o.CacheReadTokens
	t.CacheWriteTokens += o.CacheWriteTokens
	t.CacheWriteClassedTokens += o.CacheWriteClassedTokens
	t.CacheWriteLongTokens += o.CacheWriteLongTokens
	t.OutputTokens += o.OutputTokens
}

func (t Totals) withRate() Totals {
	t.HitRate = 0
	if t.InputTokens > 0 {
		t.HitRate = float64(int64(float64(t.CacheReadTokens)/float64(t.InputTokens)*1000+0.5)) / 1000
	}
	return t
}

// ColdRequests counts requests that should have read a cached prefix and did
// not, by the most likely reason.
type ColdRequests struct {
	// AccountChanged: the conversation was served by a different credential
	// than its previous request. Caches are per account, so this is the cost
	// of a failover.
	AccountChanged int64 `json:"account_changed"`
	// IdleGap: the conversation had been quiet for longer than the shortest
	// cache lifetime.
	IdleGap int64 `json:"idle_gap"`
	// Unexplained: same credential, no long pause, and still no cache read.
	// Repeated, it means affinity or caching is not holding.
	Unexplained int64 `json:"unexplained"`
}

// DayTotals is one credential's tally for one UTC day.
type DayTotals struct {
	Date string `json:"date"`
	Totals
	// Moves counts conversations that arrived on this credential from another.
	Moves int64 `json:"moves"`
	// ResentTokens is the input those arrivals had to send uncached.
	ResentTokens int64 `json:"resent_tokens"`
}

// AccountReport is the cache tally for one credential.
type AccountReport struct {
	AuthID    string `json:"auth_id"`
	AuthIndex string `json:"auth_index"`
	Provider  string `json:"provider"`
	Label     string `json:"label,omitempty"`
	// Total covers the reported days.
	Total Totals `json:"total"`
	// LastHour is kept in memory only and starts again with the proxy.
	LastHour Totals `json:"last_hour"`
	// Days lists each reported day that had traffic, oldest first.
	Days []DayTotals `json:"days"`
}

// ConversationReport is the cache tally for one conversation.
type ConversationReport struct {
	SessionID string    `json:"session_id"`
	Provider  string    `json:"provider"`
	Models    []string  `json:"models"`
	StartedAt time.Time `json:"started_at"`
	LastAt    time.Time `json:"last_at"`
	// Accounts lists the credentials that served it, in order of first use.
	Accounts []string `json:"accounts"`
	// Moves is how many times it changed credential.
	Moves int64 `json:"moves"`
	// ResentTokens is the input that had to be sent uncached because of moves.
	ResentTokens   int64        `json:"resent_tokens"`
	Compactions    int64        `json:"compactions"`
	Cold           ColdRequests `json:"cold_requests"`
	CacheReporting string       `json:"cache_reporting"`
	Verdict        string       `json:"verdict"`
	Total          Totals       `json:"total"`
}

// Finding is something worth a person's attention.
type Finding struct {
	// Severity is "warning" or "info".
	Severity  string `json:"severity"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	SessionID string `json:"session_id,omitempty"`
	AuthIndex string `json:"auth_index,omitempty"`
}

// Report is the full cache-health picture.
type Report struct {
	GeneratedAt time.Time `json:"generated_at"`
	// FromDate and ToDate bound the reported UTC days, inclusive.
	FromDate string `json:"from_date"`
	ToDate   string `json:"to_date"`
	// Persisted is false when no KV store is available and the tallies only
	// live in memory.
	Persisted    bool            `json:"persisted"`
	Total        Totals          `json:"total"`
	Moves        int64           `json:"moves"`
	ResentTokens int64           `json:"resent_tokens"`
	Accounts     []AccountReport `json:"accounts"`
	// Models is the same tally per model, largest input first.
	Models        []ModelReport        `json:"models"`
	Conversations []ConversationReport `json:"conversations"`
	Findings      []Finding            `json:"findings"`
	// CacheLifetimes is how long each provider keeps a prompt cached, as
	// learned from its traffic.
	CacheLifetimes []LifetimeReport `json:"cache_lifetimes"`
}

type bucket struct {
	minute int64
	totals Totals
}

type account struct {
	authID, authIndex, provider string
	buckets                     [hourBuckets]bucket
}

// dayAccount is one persisted tally for one day: a credential's, a model's
// (modelKey), or one model's on one credential (useKey).
type dayAccount struct {
	AuthIndex    string `json:"auth_index"`
	Provider     string `json:"provider"`
	Totals       Totals `json:"totals"`
	Moves        int64  `json:"moves"`
	ResentTokens int64  `json:"resent_tokens"`
	// Started counts the conversations that began on the credential that
	// day, leaving out the ones another conversation spawned.
	Started int64 `json:"started,omitempty"`
	// AuthID and Model are set on a tally kept under a useKey.
	AuthID string `json:"auth_id,omitempty"`
	Model  string `json:"model,omitempty"`
}

// stream is one model's requests within a conversation. Caches are per
// model, so a side request on another model must not look like a cold turn.
type stream struct {
	LastAuth  string    `json:"last_auth"`
	LastAt    time.Time `json:"last_at"`
	LastInput int64     `json:"last_input"`
	Requests  int64     `json:"requests"`
	// LastAuthIndex is LastAuth's index, the name the management API uses.
	LastAuthIndex string `json:"last_auth_index,omitempty"`
	// Written is what the stream has written to cache since it last started
	// a new prefix, in tokens by the lifetime in seconds the provider named.
	// It is empty for a provider that names none.
	Written map[int64]int64 `json:"written,omitempty"`
}

// session is a conversation's running state. It is persisted as is, so
// classification carries on across a restart.
type session struct {
	ID          string             `json:"id"`
	Provider    string             `json:"provider"`
	Models      map[string]*stream `json:"models"`
	Accounts    []string           `json:"accounts"`
	StartedAt   time.Time          `json:"started_at"`
	LastAt      time.Time          `json:"last_at"`
	Moves       int64              `json:"moves"`
	Resent      int64              `json:"resent"`
	Compactions int64              `json:"compactions"`
	Cold        ColdRequests       `json:"cold"`
	Total       Totals             `json:"total"`
	// LastAuthIndex and LastModel are the credential and model of its latest
	// request.
	LastAuthIndex string `json:"last_auth_index,omitempty"`
	LastModel     string `json:"last_model,omitempty"`
	// ReleasedAt is when the owner last let the conversation go from its
	// credential. Requests that began before it say nothing about where the
	// conversation belongs now, including one that was still running at the
	// time and finished after.
	ReleasedAt time.Time `json:"released_at"`
	// ReleasedFrom is the credential it was on when it was let go. Until a
	// request that began after the release has finished, routing sends it
	// somewhere else.
	ReleasedFrom string `json:"released_from,omitempty"`
	// FreedAt is when routing last let it go because its cache had lapsed;
	// see lapse.go.
	FreedAt time.Time `json:"freed_at"`
	// Parent is the conversation this one was started from, such as the one
	// an agent's subagent belongs to; empty for a conversation of its own.
	Parent string `json:"parent,omitempty"`
}

// Tracker aggregates usage records. It implements usage.Plugin.
type Tracker struct {
	mu       sync.Mutex
	accounts map[string]*account
	sessions map[string]*session
	// days holds recent days in memory: date -> auth ID -> tally. Older days
	// live only in the KV store.
	days          map[string]map[string]*dayAccount
	dirtyDays     map[string]bool
	dirtySessions bool
	// lifetimes is what each model's traffic has shown about how long its
	// prompts stay cached; see lifetime.go.
	lifetimes      map[lifeKey]*lifetimeEvidence
	dirtyLifetimes bool
	// dropBinding lets a conversation go from its credential; see lapse.go.
	dropBinding func(sessionID string)
	now         func() time.Time
	startOnce   sync.Once
}

// NewTracker builds an empty tracker.
func NewTracker() *Tracker {
	return &Tracker{
		accounts:  make(map[string]*account),
		sessions:  make(map[string]*session),
		days:      make(map[string]map[string]*dayAccount),
		dirtyDays: make(map[string]bool),
		lifetimes: make(map[lifeKey]*lifetimeEvidence),
		now:       time.Now,
	}
}

var defaultTracker = NewTracker()

// Default returns the process-wide tracker.
func Default() *Tracker { return defaultTracker }

// HandleUsage implements usage.Plugin.
func (t *Tracker) HandleUsage(_ context.Context, record usage.Record) {
	if t == nil || record.Failed || strings.TrimSpace(record.AuthID) == "" {
		return
	}
	detail := usage.EnsureTokenBreakdownForProvider(record.Detail, record.Provider, record.ExecutorType)
	in := detail.TokenBreakdown.Input
	if in.TotalTokens <= 0 {
		return
	}
	at := record.RequestedAt
	if at.IsZero() {
		at = t.now()
	}
	one := Totals{
		Requests:         1,
		InputTokens:      in.TotalTokens,
		UncachedTokens:   in.UncachedTokens,
		CacheReadTokens:  in.CacheReadTokens,
		CacheWriteTokens: in.CacheWriteTokens,
		OutputTokens:     detail.TokenBreakdown.Output.TotalTokens,
	}
	written := writtenBy(detail)
	for life, tokens := range written {
		one.CacheWriteClassedTokens += tokens
		if life >= int64(time.Hour/time.Second) {
			one.CacheWriteLongTokens += tokens
		}
	}
	one.CacheWriteClassedTokens = min(one.CacheWriteClassedTokens, one.CacheWriteTokens)
	one.CacheWriteLongTokens = min(one.CacheWriteLongTokens, one.CacheWriteClassedTokens)

	t.mu.Lock()
	defer t.mu.Unlock()

	model := strings.TrimSpace(record.Model)
	acct := t.accounts[record.AuthID]
	if acct == nil {
		acct = &account{authID: record.AuthID}
		t.accounts[record.AuthID] = acct
	}
	acct.authIndex, acct.provider = record.AuthIndex, record.Provider
	date := dateOf(at)
	day := t.dayLocked(date, record.AuthID)
	day.AuthIndex, day.Provider = record.AuthIndex, record.Provider
	day.Totals.add(one)
	// Per-model totals ride in the same day record, under a key no credential
	// can have, so they are stored and expire with it.
	// A request with no model named is tallied under an empty name, so the
	// models add up to the total.
	byModel := t.dayLocked(date, modelKey(record.Provider, model))
	byModel.Provider = record.Provider
	byModel.Totals.add(one)
	// And once more by model on this credential: what an account's use
	// would have cost depends on which models it served.
	both := t.dayLocked(date, useKey(record.AuthID, model))
	both.AuthID, both.AuthIndex, both.Provider, both.Model = record.AuthID, record.AuthIndex, record.Provider, model
	both.Totals.add(one)
	t.dirtyDays[date] = true
	minute := at.Unix() / 60
	slot := &acct.buckets[minute%hourBuckets]
	if slot.minute != minute {
		*slot = bucket{minute: minute}
	}
	slot.totals.add(one)

	sessionID := strings.TrimSpace(record.SessionID)
	if sessionID == "" {
		t.noteWrittenLocked(record.Provider, model, nil, written)
		return
	}
	parent := strings.TrimSpace(record.ParentSessionID)
	if parent == sessionID {
		parent = ""
	}
	s := t.sessions[sessionID]
	if s == nil {
		t.evictLocked(at)
		s = &session{ID: sessionID, Provider: record.Provider, Models: make(map[string]*stream), StartedAt: at}
		t.sessions[sessionID] = s
		if parent == "" {
			day.Started++
		}
	}
	t.dirtySessions = true
	if parent != "" {
		s.Parent = parent
	}
	s.Total.add(one)
	// Records arrive as requests finish, not as they begin: one that began
	// before the latest known request must not turn the clock back.
	if !at.Before(s.LastAt) {
		s.LastAt = at
		s.LastAuthIndex, s.LastModel = record.AuthIndex, model
	}
	if !contains(s.Accounts, record.AuthIndex) {
		s.Accounts = append(s.Accounts, record.AuthIndex)
	}

	st := s.Models[model]
	if st == nil {
		st = &stream{}
		s.Models[model] = st
	}
	if st.Requests > 0 && at.Before(st.LastAt) {
		// A request that began before this model's latest one and finished
		// after it. It is counted, but it says nothing about where the
		// conversation is now or what its next prompt should find in cache.
		st.Requests++
		t.noteWrittenLocked(record.Provider, model, st, written)
		return
	}
	if st.Requests > 0 {
		moved := st.LastAuth != record.AuthID
		if moved {
			s.Moves++
			day.Moves++
		}
		// A turn on the same account, with a prompt that could have been
		// cached and was not rewritten, shows how long the cache lasts.
		if !moved && st.LastInput >= minCacheableTokens && in.TotalTokens >= st.LastInput/2 {
			t.noteGapLocked(record.Provider, model, at.Sub(st.LastAt), in.CacheReadTokens >= st.LastInput/2)
		}
		switch {
		case st.LastInput < minCacheableTokens:
			// The previous prompt was too small to have been cached.
		case in.TotalTokens < st.LastInput/2:
			// The conversation was compacted; a smaller prompt is a new prefix,
			// and what was written for the old one is no longer in it.
			s.Compactions++
			st.Written = nil
		case in.CacheReadTokens < st.LastInput/2:
			// Most of the previous prompt should have come from cache and did not.
			switch {
			case moved:
				s.Cold.AccountChanged++
				s.Resent += in.TotalTokens - in.CacheReadTokens
				day.ResentTokens += in.TotalTokens - in.CacheReadTokens
			case at.Sub(st.LastAt) > idleGap:
				s.Cold.IdleGap++
			default:
				s.Cold.Unexplained++
			}
		}
	}
	t.noteWrittenLocked(record.Provider, model, st, written)
	st.LastAuth, st.LastAt, st.LastInput = record.AuthID, at, in.TotalTokens
	st.LastAuthIndex = record.AuthIndex
	st.Requests++
}

// warmWindow is how long after its last request a conversation's cache is
// taken to be warm on the credential that served it, until its writes or
// its model's traffic have shown how long it really lasts (lifetime.go).
const warmWindow = time.Hour

// LastCredential implements auth.SessionHistorySource: the credential that
// most recently served the conversation, if its cache there can still be
// warm.
// Conversation state is restored from the KV store, so this still answers
// after a restart, when the in-memory affinity bindings are gone.
func (t *Tracker) LastCredential(sessionID string, now time.Time) (string, bool) {
	if t == nil || sessionID == "" {
		return "", false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sessions[sessionID]
	if s == nil {
		return "", false
	}
	var latest *stream
	var latestModel string
	for model, st := range s.Models {
		// A request that began before the conversation was released is no
		// reason to send it back.
		if st != nil && st.LastAt.After(s.ReleasedAt) && (latest == nil || st.LastAt.After(latest.LastAt)) {
			latest, latestModel = st, model
		}
	}
	if latest == nil || latest.LastAuth == "" {
		return "", false
	}
	if window, _ := t.windowLocked(s.Provider, latestModel, latest); now.Sub(latest.LastAt) > window {
		return "", false
	}
	return latest.LastAuth, true
}

// Release makes routing forget which credential served a conversation, for
// every request that began before now. It returns the conversation's
// provider, and whether the conversation is known.
func (t *Tracker) Release(sessionID string) (provider string, known bool) {
	if t == nil || sessionID == "" {
		return "", false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sessions[sessionID]
	if s == nil {
		return "", false
	}
	// The credential of the model that carries it, as the report shows it.
	var main *stream
	for _, st := range s.Models {
		if st != nil && (main == nil || st.Requests > main.Requests || (st.Requests == main.Requests && st.LastAt.After(main.LastAt))) {
			main = st
		}
	}
	if main != nil {
		s.ReleasedFrom = main.LastAuth
	}
	s.ReleasedAt = t.now()
	t.dirtySessions = true
	return s.Provider, true
}

// ReleasedFrom implements auth.SessionHistorySource: the credential a
// conversation was let go from, while it has not yet finished a request that
// began after the release. That is what makes a move a move: the pick that
// follows goes to another credential when one can take it.
func (t *Tracker) ReleasedFrom(sessionID string) (string, bool) {
	if t == nil || sessionID == "" {
		return "", false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sessions[sessionID]
	if s == nil || s.ReleasedFrom == "" || s.ReleasedAt.IsZero() {
		return "", false
	}
	for _, st := range s.Models {
		if st != nil && st.LastAt.After(s.ReleasedAt) {
			return "", false
		}
	}
	return s.ReleasedFrom, true
}

// Conversation returns one known conversation as the activity report shows it.
func (t *Tracker) Conversation(sessionID string) (LiveConversation, bool) {
	if t == nil || sessionID == "" {
		return LiveConversation{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sessions[sessionID]
	if s == nil {
		return LiveConversation{}, false
	}
	return t.liveOfLocked(s), true
}

// ProviderOf returns the provider of a known conversation.
func (t *Tracker) ProviderOf(sessionID string) (string, bool) {
	if t == nil || sessionID == "" {
		return "", false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sessions[sessionID]
	if s == nil {
		return "", false
	}
	return s.Provider, true
}

// LiveConversation is a conversation that made a request recently.
type LiveConversation struct {
	SessionID string `json:"session_id"`
	Provider  string `json:"provider"`
	// Model is the model that carries the conversation: the one with the
	// most requests, so a client's small side calls on another model do not
	// stand for it. AuthIndex is the credential that last served that model.
	Model     string `json:"model"`
	AuthIndex string `json:"auth_index"`
	// PromptTokens is the size of that model's latest prompt: what a move to
	// another credential sends again uncached.
	PromptTokens int64 `json:"prompt_tokens"`
	// CacheSeconds is how long that prompt stays cached after a request,
	// when that is known. A conversation quiet for longer is routed afresh
	// by its next request.
	CacheSeconds int64 `json:"cache_seconds,omitempty"`
	// ParentSessionID is the conversation this one was started from, when it
	// is a side conversation such as a subagent's.
	ParentSessionID string `json:"parent_session_id,omitempty"`
	// Bound is set when the router's lookup finds the credential routing
	// holds it on, and BoundAuthIndex is that credential: where its next
	// request goes. Both are filled in by the management handler. The lookup
	// does not see bindings made under a client scope, so false means
	// unknown, not free.
	Bound          bool   `json:"bound"`
	BoundAuthIndex string `json:"bound_auth_index,omitempty"`
	// MoveTo is the credential a move would send it to, and Fixed is why it
	// cannot be moved when it cannot: "only_account" when no other account
	// can serve its model, "no_room" when none of those has quota left for
	// it. Both are filled in by the management handler.
	MoveTo    string    `json:"move_to,omitempty"`
	Fixed     string    `json:"fixed,omitempty"`
	StartedAt time.Time `json:"started_at"`
	LastAt    time.Time `json:"last_at"`
	Moves     int64     `json:"moves"`
	// ResentTokens is the input sent uncached because of those moves.
	ResentTokens int64 `json:"resent_tokens"`
	// Verdict is how its cache is doing, as in the cache report: healthy,
	// moved or rewriting. Cold counts the turns that should have read their
	// previous prompt from cache and did not, by cause.
	Verdict string       `json:"verdict"`
	Cold    ColdRequests `json:"cold_requests"`
	Total   Totals       `json:"total"`
}

// verdictOf says how a conversation's cache is doing. Only a provider that
// reports cache writes can show a rewrite.
func verdictOf(s *session) string {
	switch {
	case reporting(s.Total) == ReportingReadWrite && rewriting(s.Cold.Unexplained, s.Total.Requests):
		return VerdictRewriting
	case s.Moves > 0:
		return VerdictMoved
	default:
		return VerdictHealthy
	}
}

// Live returns the conversations whose latest request was within window of
// now, most recent first. Only finished requests are seen, so a conversation
// in the middle of one long answer shows the time of the request before it.
func (t *Tracker) Live(now time.Time, window time.Duration) []LiveConversation {
	out := []LiveConversation{}
	if t == nil {
		return out
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range t.sessions {
		if now.Sub(s.LastAt) > window {
			continue
		}
		out = append(out, t.liveOfLocked(s))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastAt.Equal(out[j].LastAt) {
			return out[i].LastAt.After(out[j].LastAt)
		}
		return out[i].SessionID < out[j].SessionID
	})
	return out
}

// liveOfLocked describes a conversation by the model that carries it.
// Callers hold t.mu.
func (t *Tracker) liveOfLocked(s *session) LiveConversation {
	live := LiveConversation{
		SessionID: s.ID, Provider: s.Provider, Model: s.LastModel, AuthIndex: s.LastAuthIndex,
		ParentSessionID: s.Parent, ResentTokens: s.Resent, Verdict: verdictOf(s), Cold: s.Cold,
		StartedAt: s.StartedAt.UTC(), LastAt: s.LastAt.UTC(), Moves: s.Moves, Total: s.Total.withRate(),
	}
	var main *stream
	for model, st := range s.Models {
		if st == nil {
			continue
		}
		if main == nil || st.Requests > main.Requests || (st.Requests == main.Requests && st.LastAt.After(main.LastAt)) {
			main, live.Model = st, model
		}
	}
	if main != nil {
		live.PromptTokens = main.LastInput
		live.CacheSeconds = t.cacheSecondsLocked(s.Provider, live.Model, main)
		// State saved before the index was kept per model has none.
		if main.LastAuthIndex != "" {
			live.AuthIndex = main.LastAuthIndex
		}
	}
	if live.AuthIndex == "" && len(s.Accounts) > 0 {
		live.AuthIndex = s.Accounts[len(s.Accounts)-1]
	}
	return live
}

func dateOf(at time.Time) string { return at.UTC().Format("2006-01-02") }

func (t *Tracker) dayLocked(date, authID string) *dayAccount {
	accounts := t.days[date]
	if accounts == nil {
		accounts = make(map[string]*dayAccount)
		t.days[date] = accounts
	}
	day := accounts[authID]
	if day == nil {
		day = &dayAccount{}
		accounts[authID] = day
	}
	return day
}

// evictLocked drops quiet conversations, then the least recently active one
// if the table is still full.
func (t *Tracker) evictLocked(now time.Time) {
	if len(t.sessions) < maxSessions {
		return
	}
	var oldestID string
	var oldest time.Time
	for id, s := range t.sessions {
		if now.Sub(s.LastAt) > sessionTTL {
			delete(t.sessions, id)
			continue
		}
		if oldestID == "" || s.LastAt.Before(oldest) {
			oldestID, oldest = id, s.LastAt
		}
	}
	if len(t.sessions) >= maxSessions && oldestID != "" {
		delete(t.sessions, oldestID)
	}
}

// Report builds the cache-health picture for the last days UTC days ending
// today (at least 1, at most maxReportDays), with the limit most recently
// active conversations (all held ones when limit is not positive). Days no
// longer in memory are read from the KV store.
func (t *Tracker) Report(ctx context.Context, now time.Time, limit, days int) Report {
	dates, byDate, persisted := t.loadRange(ctx, now, days)

	t.mu.Lock()
	hours := make(map[string]Totals, len(t.accounts))
	identity := make(map[string]account, len(t.accounts))
	currentMinute := now.Unix() / 60
	for id, acct := range t.accounts {
		var hour Totals
		for _, b := range acct.buckets {
			if b.minute > currentMinute-hourBuckets && b.minute <= currentMinute {
				hour.add(b.totals)
			}
		}
		hours[id] = hour
		identity[id] = account{authID: acct.authID, authIndex: acct.authIndex, provider: acct.provider}
	}
	sessions := make([]session, 0, len(t.sessions))
	for _, s := range t.sessions {
		sessions = append(sessions, *s)
	}
	t.mu.Unlock()

	report := Report{
		GeneratedAt:   now.UTC(),
		FromDate:      dates[0],
		ToDate:        dates[len(dates)-1],
		Persisted:     persisted,
		Accounts:      []AccountReport{},
		Models:        []ModelReport{},
		Conversations: []ConversationReport{},
		Findings:      []Finding{},

		CacheLifetimes: t.Lifetimes(),
	}
	accounts := make(map[string]*AccountReport)
	models := make(map[string]*ModelReport)
	for _, date := range dates {
		for id, day := range byDate[date] {
			if strings.HasPrefix(id, useKeyPrefix) {
				continue
			}
			if provider, model, isModel := splitModelKey(id); isModel {
				entry := models[id]
				if entry == nil {
					entry = &ModelReport{Provider: provider, Model: model}
					models[id] = entry
				}
				entry.Total.add(day.Totals)
				continue
			}
			acct := accounts[id]
			if acct == nil {
				acct = &AccountReport{AuthID: id, Days: []DayTotals{}}
				accounts[id] = acct
			}
			acct.AuthIndex, acct.Provider = day.AuthIndex, day.Provider
			acct.Total.add(day.Totals)
			acct.Days = append(acct.Days, DayTotals{Date: date, Totals: day.Totals.withRate(), Moves: day.Moves, ResentTokens: day.ResentTokens})
			report.Total.add(day.Totals)
			report.Moves += day.Moves
			report.ResentTokens += day.ResentTokens
		}
	}
	for id, acct := range accounts {
		acct.Total = acct.Total.withRate()
		acct.LastHour = hours[id].withRate()
		if known, ok := identity[id]; ok && acct.AuthIndex == "" {
			acct.AuthIndex, acct.Provider = known.authIndex, known.provider
		}
		report.Accounts = append(report.Accounts, *acct)
	}
	report.Total = report.Total.withRate()
	for _, entry := range models {
		entry.Total = entry.Total.withRate()
		report.Models = append(report.Models, *entry)
	}
	sort.Slice(report.Models, func(i, j int) bool {
		if report.Models[i].Total.InputTokens != report.Models[j].Total.InputTokens {
			return report.Models[i].Total.InputTokens > report.Models[j].Total.InputTokens
		}
		return report.Models[i].Model < report.Models[j].Model
	})
	sort.Slice(report.Accounts, func(i, j int) bool {
		if report.Accounts[i].Provider != report.Accounts[j].Provider {
			return report.Accounts[i].Provider < report.Accounts[j].Provider
		}
		return report.Accounts[i].AuthID < report.Accounts[j].AuthID
	})

	sort.Slice(sessions, func(i, j int) bool {
		if !sessions[i].LastAt.Equal(sessions[j].LastAt) {
			return sessions[i].LastAt.After(sessions[j].LastAt)
		}
		return sessions[i].ID < sessions[j].ID
	})
	for i, s := range sessions {
		conv := ConversationReport{
			SessionID: s.ID, Provider: s.Provider, StartedAt: s.StartedAt.UTC(), LastAt: s.LastAt.UTC(),
			Accounts: append([]string(nil), s.Accounts...), Moves: s.Moves, ResentTokens: s.Resent,
			Compactions: s.Compactions, Cold: s.Cold, Total: s.Total.withRate(),
			CacheReporting: reporting(s.Total), Verdict: VerdictHealthy,
		}
		for model := range s.Models {
			conv.Models = append(conv.Models, model)
		}
		sort.Strings(conv.Models)
		conv.Verdict = verdictOf(&s)
		if conv.Verdict == VerdictRewriting {
			report.Findings = append(report.Findings, Finding{
				Severity: "warning", Code: "cache_rewriting", SessionID: s.ID,
				Message: "This conversation kept writing its prompt to cache instead of reading it, on the same account and without long pauses. Session affinity or caching is not holding for it.",
			})
		}
		if limit <= 0 || i < limit {
			report.Conversations = append(report.Conversations, conv)
		}
	}
	for _, acct := range report.Accounts {
		if reporting(acct.LastHour) == ReportingReadWrite && acct.LastHour.Requests >= 20 && acct.LastHour.CacheWriteTokens > acct.LastHour.CacheReadTokens {
			report.Findings = append(report.Findings, Finding{
				Severity: "info", Code: "writes_exceed_reads", AuthIndex: acct.AuthIndex,
				Message: "In the last hour this account wrote more tokens to cache than it read back. That is normal for many short conversations and a warning sign for a few long ones.",
			})
		}
	}
	return report
}

func reporting(t Totals) string {
	switch {
	case t.CacheWriteTokens > 0:
		return ReportingReadWrite
	case t.CacheReadTokens > 0:
		return ReportingReadOnly
	default:
		return ReportingNone
	}
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// rewriting reports whether unexplained cold turns are a pattern rather than
// an occasional miss: at least two, and at least one request in ten. A long
// conversation that reads nearly everything from cache has a few cold turns
// without anything being wrong.
func rewriting(unexplained, requests int64) bool {
	return unexplained >= 2 && unexplained*10 >= requests
}

// ModelReport is one model's tally over the reported days.
type ModelReport struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Total    Totals `json:"total"`
}

const modelKeyPrefix = "model:"

func modelKey(provider, model string) string {
	return modelKeyPrefix + provider + "|" + model
}

func splitModelKey(key string) (provider, model string, ok bool) {
	rest, found := strings.CutPrefix(key, modelKeyPrefix)
	if !found {
		return "", "", false
	}
	provider, model, _ = strings.Cut(rest, "|")
	return provider, model, true
}
