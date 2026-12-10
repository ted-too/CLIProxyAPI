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
	OutputTokens     int64 `json:"output_tokens"`
	// HitRate is cache-read tokens as a share of all input tokens, 0-1.
	HitRate float64 `json:"hit_rate"`
}

func (t *Totals) add(o Totals) {
	t.Requests += o.Requests
	t.InputTokens += o.InputTokens
	t.UncachedTokens += o.UncachedTokens
	t.CacheReadTokens += o.CacheReadTokens
	t.CacheWriteTokens += o.CacheWriteTokens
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

// AccountReport is the cache tally for one credential.
type AccountReport struct {
	AuthID    string `json:"auth_id"`
	AuthIndex string `json:"auth_index"`
	Provider  string `json:"provider"`
	Label     string `json:"label,omitempty"`
	Total     Totals `json:"total"`
	LastHour  Totals `json:"last_hour"`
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
	GeneratedAt   time.Time            `json:"generated_at"`
	Since         time.Time            `json:"since"`
	Total         Totals               `json:"total"`
	Moves         int64                `json:"moves"`
	ResentTokens  int64                `json:"resent_tokens"`
	Accounts      []AccountReport      `json:"accounts"`
	Conversations []ConversationReport `json:"conversations"`
	Findings      []Finding            `json:"findings"`
}

type bucket struct {
	minute int64
	totals Totals
}

type account struct {
	authID, authIndex, provider string
	total                       Totals
	buckets                     [hourBuckets]bucket
}

// stream is one model's requests within a conversation. Caches are per
// model, so a side request on another model must not look like a cold turn.
type stream struct {
	lastAuth  string
	lastAt    time.Time
	lastInput int64
	requests  int64
}

type session struct {
	id, provider string
	models       map[string]*stream
	accounts     []string
	startedAt    time.Time
	lastAt       time.Time
	moves        int64
	resent       int64
	compactions  int64
	cold         ColdRequests
	total        Totals
}

// Tracker aggregates usage records. It implements usage.Plugin.
type Tracker struct {
	mu       sync.Mutex
	accounts map[string]*account
	sessions map[string]*session
	total    Totals
	moves    int64
	resent   int64
	since    time.Time
	now      func() time.Time
}

// NewTracker builds an empty tracker.
func NewTracker() *Tracker {
	return &Tracker{
		accounts: make(map[string]*account),
		sessions: make(map[string]*session),
		since:    time.Now().UTC(),
		now:      time.Now,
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

	t.mu.Lock()
	defer t.mu.Unlock()
	t.total.add(one)

	acct := t.accounts[record.AuthID]
	if acct == nil {
		acct = &account{authID: record.AuthID}
		t.accounts[record.AuthID] = acct
	}
	acct.authIndex, acct.provider = record.AuthIndex, record.Provider
	acct.total.add(one)
	minute := at.Unix() / 60
	slot := &acct.buckets[minute%hourBuckets]
	if slot.minute != minute {
		*slot = bucket{minute: minute}
	}
	slot.totals.add(one)

	sessionID := strings.TrimSpace(record.SessionID)
	if sessionID == "" {
		return
	}
	s := t.sessions[sessionID]
	if s == nil {
		t.evictLocked(at)
		s = &session{id: sessionID, provider: record.Provider, models: make(map[string]*stream), startedAt: at}
		t.sessions[sessionID] = s
	}
	s.total.add(one)
	s.lastAt = at
	if !contains(s.accounts, record.AuthIndex) {
		s.accounts = append(s.accounts, record.AuthIndex)
	}

	model := strings.TrimSpace(record.Model)
	st := s.models[model]
	if st == nil {
		st = &stream{}
		s.models[model] = st
	}
	if st.requests > 0 {
		moved := st.lastAuth != record.AuthID
		if moved {
			s.moves++
			t.moves++
		}
		switch {
		case st.lastInput < minCacheableTokens:
			// The previous prompt was too small to have been cached.
		case in.TotalTokens < st.lastInput/2:
			// The conversation was compacted; a smaller prompt is a new prefix.
			s.compactions++
		case in.CacheReadTokens < st.lastInput/2:
			// Most of the previous prompt should have come from cache and did not.
			switch {
			case moved:
				s.cold.AccountChanged++
				s.resent += in.TotalTokens - in.CacheReadTokens
				t.resent += in.TotalTokens - in.CacheReadTokens
			case at.Sub(st.lastAt) > idleGap:
				s.cold.IdleGap++
			default:
				s.cold.Unexplained++
			}
		}
	}
	st.lastAuth, st.lastAt, st.lastInput = record.AuthID, at, in.TotalTokens
	st.requests++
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
		if now.Sub(s.lastAt) > sessionTTL {
			delete(t.sessions, id)
			continue
		}
		if oldestID == "" || s.lastAt.Before(oldest) {
			oldestID, oldest = id, s.lastAt
		}
	}
	if len(t.sessions) >= maxSessions && oldestID != "" {
		delete(t.sessions, oldestID)
	}
}

// Report builds the cache-health picture with the limit most recently active
// conversations (all of them when limit is not positive).
func (t *Tracker) Report(now time.Time, limit int) Report {
	t.mu.Lock()
	defer t.mu.Unlock()
	report := Report{
		GeneratedAt:   now.UTC(),
		Since:         t.since,
		Total:         t.total.withRate(),
		Moves:         t.moves,
		ResentTokens:  t.resent,
		Accounts:      []AccountReport{},
		Conversations: []ConversationReport{},
		Findings:      []Finding{},
	}
	currentMinute := now.Unix() / 60
	for _, acct := range t.accounts {
		var hour Totals
		for _, b := range acct.buckets {
			if b.minute > currentMinute-hourBuckets && b.minute <= currentMinute {
				hour.add(b.totals)
			}
		}
		report.Accounts = append(report.Accounts, AccountReport{
			AuthID: acct.authID, AuthIndex: acct.authIndex, Provider: acct.provider,
			Total: acct.total.withRate(), LastHour: hour.withRate(),
		})
	}
	sort.Slice(report.Accounts, func(i, j int) bool {
		if report.Accounts[i].Provider != report.Accounts[j].Provider {
			return report.Accounts[i].Provider < report.Accounts[j].Provider
		}
		return report.Accounts[i].AuthID < report.Accounts[j].AuthID
	})

	sessions := make([]*session, 0, len(t.sessions))
	for _, s := range t.sessions {
		sessions = append(sessions, s)
	}
	sort.Slice(sessions, func(i, j int) bool {
		if !sessions[i].lastAt.Equal(sessions[j].lastAt) {
			return sessions[i].lastAt.After(sessions[j].lastAt)
		}
		return sessions[i].id < sessions[j].id
	})
	for i, s := range sessions {
		conv := ConversationReport{
			SessionID: s.id, Provider: s.provider, StartedAt: s.startedAt.UTC(), LastAt: s.lastAt.UTC(),
			Accounts: append([]string(nil), s.accounts...), Moves: s.moves, ResentTokens: s.resent,
			Compactions: s.compactions, Cold: s.cold, Total: s.total.withRate(),
			CacheReporting: reporting(s.total), Verdict: VerdictHealthy,
		}
		for model := range s.models {
			conv.Models = append(conv.Models, model)
		}
		sort.Strings(conv.Models)
		switch {
		// Only a provider that reports cache writes can show a rewrite.
		case conv.CacheReporting == ReportingReadWrite && s.cold.Unexplained >= 2:
			conv.Verdict = VerdictRewriting
			report.Findings = append(report.Findings, Finding{
				Severity: "warning", Code: "cache_rewriting", SessionID: s.id,
				Message: "This conversation kept writing its prompt to cache instead of reading it, on the same account and without long pauses. Session affinity or caching is not holding for it.",
			})
		case s.moves > 0:
			conv.Verdict = VerdictMoved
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
