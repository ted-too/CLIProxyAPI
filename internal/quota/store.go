package quota

import (
	"context"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// Quota state is kept in the proxy's own KV store so a restart does not need
// a fresh round of upstream reads and does not forget each window's measured
// pace. Entries expire with the store's native TTL once they are too old to
// guide routing. With the KV store disabled the tracker works from memory.
const keyAuthPrefix = "quota:v1:auth:"

type persistedBurn struct {
	At       time.Time `json:"at"`
	Used     float64   `json:"used"`
	ResetsAt time.Time `json:"resets_at"`
	Edge     bool      `json:"edge,omitempty"`
	Rate     float64   `json:"rate"`
	RateAt   time.Time `json:"rate_at"`
}

type persistedAuth struct {
	Snapshot  Snapshot                 `json:"snapshot"`
	Attempted time.Time                `json:"attempted"`
	Burn      map[string]persistedBurn `json:"burn,omitempty"`
	Measure   *measure                 `json:"measure,omitempty"`
}

func authKey(authID string) string { return keyAuthPrefix + kvstore.HashKeyPart(authID) }

// persistLocked captures one credential's state for writing. Callers hold t.mu.
func (t *Tracker) persistLocked(authID string) (persistedAuth, bool) {
	snapshot, ok := t.snapshots[authID]
	if !ok || snapshot.CheckedAt.IsZero() {
		return persistedAuth{}, false
	}
	out := persistedAuth{Snapshot: snapshot, Attempted: t.attempted[authID], Burn: make(map[string]persistedBurn)}
	prefix := authID + "|"
	for key, state := range t.burn {
		if strings.HasPrefix(key, prefix) && state != nil {
			out.Burn[strings.TrimPrefix(key, prefix)] = persistedBurn{At: state.at, Used: state.used, ResetsAt: state.resetsAt, Edge: state.edge, Rate: state.rate, RateAt: state.rateAt}
		}
	}
	if m := t.measures[authID]; m != nil {
		copied := *m
		out.Measure = &copied
	}
	return out, true
}

// save writes one credential's state. It is called after each successful
// read, so writes are as rare as reads.
func (t *Tracker) save(ctx context.Context, authID string) {
	t.mu.RLock()
	state, ok := t.persistLocked(authID)
	t.mu.RUnlock()
	if ok {
		kvstore.KVSetJSONBestEffort(ctx, authKey(authID), state, maxDeadlineAge)
	}
}

// Flush writes every credential's state, including pace measured from live
// usage since the last read. It is called before the store closes.
func (t *Tracker) Flush(ctx context.Context) {
	if t == nil {
		return
	}
	t.mu.RLock()
	states := make(map[string]persistedAuth, len(t.snapshots))
	for authID := range t.snapshots {
		if state, ok := t.persistLocked(authID); ok {
			states[authID] = state
		}
	}
	t.mu.RUnlock()
	for authID, state := range states {
		kvstore.KVSetJSONBestEffort(ctx, authKey(authID), state, maxDeadlineAge)
	}
	t.flushHistory(ctx)
	t.flushHold(ctx)
	t.flushScopes(ctx)
}

// restore loads stored state for the given credentials. A restored
// credential counts as read at its stored time, so one read recently enough
// is not read again at startup.
func (t *Tracker) restore(ctx context.Context, auths []*coreauth.Auth) {
	now := t.now()
	for _, auth := range auths {
		if auth == nil {
			continue
		}
		var state persistedAuth
		if _, found := kvstore.KVGetJSONBestEffort(ctx, authKey(auth.ID), &state); !found {
			continue
		}
		if state.Snapshot.AuthID != auth.ID || state.Snapshot.CheckedAt.IsZero() || now.Sub(state.Snapshot.CheckedAt) > maxDeadlineAge {
			continue
		}
		t.mu.Lock()
		if _, held := t.snapshots[auth.ID]; !held {
			if state.Snapshot.Windows == nil {
				state.Snapshot.Windows = []Window{}
			}
			if state.Snapshot.BankedResets == nil {
				state.Snapshot.BankedResets = []BankedReset{}
			}
			t.snapshots[auth.ID] = state.Snapshot
			attempted := state.Attempted
			if attempted.Before(state.Snapshot.CheckedAt) {
				attempted = state.Snapshot.CheckedAt
			}
			t.attempted[auth.ID] = attempted
			if state.Measure != nil {
				t.measures[auth.ID] = state.Measure
			}
			for windowID, burn := range state.Burn {
				t.burn[auth.ID+"|"+windowID] = &burnState{at: burn.At, used: burn.Used, resetsAt: burn.ResetsAt, edge: burn.Edge, rate: burn.Rate, rateAt: burn.RateAt}
			}
		}
		t.mu.Unlock()
	}
}
