package cachehealth

import (
	"context"
	"sort"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
)

// Tallies are kept in the proxy's own KV store (local bbolt, or Home KV), the
// same place thought signatures and model catalogs live. Retention is the
// store's native TTL: a day's tally simply expires. When the KV store is
// disabled the tracker works from memory alone.
const (
	keyDayPrefix     = "cachehealth:v1:day:"
	keyConversations = "cachehealth:v1:conversations"
	// dayTTL is how long a day's tally is kept.
	dayTTL = 90 * 24 * time.Hour
	// conversationsTTL is how long conversation state survives a stopped proxy.
	conversationsTTL = 7 * 24 * time.Hour
	// maxReportDays is the longest history a report can ask for.
	maxReportDays = 90
	// flushInterval is how often changed tallies are written. Summaries, not
	// requests, are stored, so each flush is a couple of small values.
	flushInterval = 15 * time.Minute
	// persistedConversations caps the conversation state written per flush.
	persistedConversations = 200
	// daysInMemory is how many recent days are held after a flush.
	daysInMemory = 2
)

// Start restores persisted state and writes changes back every flushInterval
// until ctx ends. Flush is also called on shutdown, before the store closes.
// Calling Start more than once is safe.
func (t *Tracker) Start(ctx context.Context) {
	t.startOnce.Do(func() {
		t.restore(ctx)
		t.restoreLifetimes(ctx)
		go func() {
			ticker := time.NewTicker(flushInterval)
			defer ticker.Stop()
			lapse := time.NewTicker(lapseInterval)
			defer lapse.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					t.Flush(ctx)
				case <-lapse.C:
					t.ReleaseLapsed(t.now())
				}
			}
		}()
	})
}

// restore loads the days still held in memory after a flush and the
// conversation state, so tallies and cold-turn classification carry on.
func (t *Tracker) restore(ctx context.Context) {
	now := t.now()
	var dates []string
	for i := daysInMemory - 1; i >= 0; i-- {
		dates = append(dates, dateOf(now.AddDate(0, 0, -i)))
	}
	loaded := make(map[string]map[string]dayAccount)
	loadDays(ctx, dates, loaded)
	var sessions []session
	kvstore.KVGetJSONBestEffort(ctx, keyConversations, &sessions)

	t.mu.Lock()
	defer t.mu.Unlock()
	for date, accounts := range loaded {
		if _, held := t.days[date]; held {
			continue
		}
		restored := make(map[string]*dayAccount, len(accounts))
		for id, day := range accounts {
			copied := day
			restored[id] = &copied
		}
		t.days[date] = restored
	}
	for i := range sessions {
		s := sessions[i]
		if s.ID == "" || now.Sub(s.LastAt) > sessionTTL {
			continue
		}
		if _, held := t.sessions[s.ID]; held {
			continue
		}
		if s.Models == nil {
			s.Models = make(map[string]*stream)
		}
		t.sessions[s.ID] = &s
	}
}

// Flush writes changed tallies to the KV store. It reports whether a store
// was available.
func (t *Tracker) Flush(ctx context.Context) bool {
	if t == nil {
		return false
	}
	t.flushLifetimes(ctx)
	t.mu.Lock()
	days := make(map[string]map[string]dayAccount, len(t.dirtyDays))
	for date := range t.dirtyDays {
		copied := make(map[string]dayAccount, len(t.days[date]))
		for id, day := range t.days[date] {
			copied[id] = *day
		}
		days[date] = copied
	}
	var sessions []session
	writeSessions := t.dirtySessions
	if writeSessions {
		sessions = make([]session, 0, len(t.sessions))
		for _, s := range t.sessions {
			sessions = append(sessions, *s)
		}
	}
	t.mu.Unlock()
	if len(days) == 0 && !writeSessions {
		_, kvMode, _ := kvstore.CurrentKVClient()
		return kvMode
	}

	stored := true
	for date, accounts := range days {
		if !kvstore.KVSetJSONBestEffort(ctx, keyDayPrefix+date, accounts, dayTTL) {
			stored = false
		}
	}
	if writeSessions {
		sort.Slice(sessions, func(i, j int) bool { return sessions[i].LastAt.After(sessions[j].LastAt) })
		if len(sessions) > persistedConversations {
			sessions = sessions[:persistedConversations]
		}
		if !kvstore.KVSetJSONBestEffort(ctx, keyConversations, sessions, conversationsTTL) {
			stored = false
		}
	}
	if !stored {
		// Nothing was lost: the tallies stay in memory and stay marked changed.
		return false
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	for date := range days {
		delete(t.dirtyDays, date)
	}
	if writeSessions {
		t.dirtySessions = false
	}
	// Days that are stored and no longer current are dropped from memory.
	oldest := dateOf(t.now().AddDate(0, 0, -(daysInMemory - 1)))
	for date := range t.days {
		if date < oldest && !t.dirtyDays[date] {
			delete(t.days, date)
		}
	}
	return true
}

// loadDays reads the given days from the KV store into out, skipping days
// already present. It reports whether a store was available.
func loadDays(ctx context.Context, dates []string, out map[string]map[string]dayAccount) bool {
	_, kvMode, errClient := kvstore.CurrentKVClient()
	if !kvMode || errClient != nil {
		return false
	}
	for _, date := range dates {
		if _, ok := out[date]; ok {
			continue
		}
		var accounts map[string]dayAccount
		if _, found := kvstore.KVGetJSONBestEffort(ctx, keyDayPrefix+date, &accounts); found && len(accounts) > 0 {
			out[date] = accounts
		}
	}
	return true
}
