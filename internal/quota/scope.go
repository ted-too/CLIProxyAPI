package quota

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// A provider can count a model against a limit that is named after another
// one, and its usage report then names only the one. The responses say more:
// a provider that puts a limit's figures on a response only when that
// response's model draws on the limit tells, request by request, which
// models the limit covers. The proxy keeps the last response's figures per
// credential and model, so the tracker reads the answer there.
//
// Nothing here names a model. A model is learned from its own responses, and
// forgotten when a newer response of its own stops reporting the limit.
const (
	keyScopes = "quota:v1:scopes"
	// scopesTTL is how long what was learned is kept without being written
	// again. A restart after days of idling still knows it.
	scopesTTL = 30 * 24 * time.Hour
)

// ScopeObserver is implemented by sources whose provider reports, on each
// response, only the limits that response drew on.
type ScopeObserver interface {
	// ReportedWindows returns the IDs of the windows one response reported,
	// read from the signals kept for it.
	ReportedWindows(signals map[string]string) []string
}

// learnScopesLocked reads which scoped windows each model's latest response
// on this credential reported. Callers hold t.mu.
func (t *Tracker) learnScopesLocked(auth *coreauth.Auth, snapshot Snapshot) {
	observer, ok := t.sources[providerKey(auth)].(ScopeObserver)
	if !ok || len(auth.ModelStates) == 0 {
		return
	}
	var scoped []Window
	for _, w := range snapshot.Windows {
		if len(w.Models) > 0 {
			scoped = append(scoped, w)
		}
	}
	if len(scoped) == 0 {
		return
	}
	changed := false
	for name, state := range auth.ModelStates {
		model := strings.ToLower(baseModel(name))
		if state == nil || model == "" || state.Quota.ObservedAt.IsZero() || len(state.Quota.Signals) == 0 {
			continue
		}
		at := state.Quota.ObservedAt.UTC()
		reported := make(map[string]struct{})
		for _, id := range observer.ReportedWindows(state.Quota.Signals) {
			reported[id] = struct{}{}
		}
		for _, w := range scoped {
			// The window's own name already covers this model.
			if w.AppliesTo(model) {
				continue
			}
			seen, known := t.scopes[auth.ID][w.ID][model]
			if !at.After(seen) {
				continue
			}
			_, counts := reported[w.ID]
			switch {
			case counts:
				if t.scopes[auth.ID] == nil {
					t.scopes[auth.ID] = make(map[string]map[string]time.Time)
				}
				if t.scopes[auth.ID][w.ID] == nil {
					t.scopes[auth.ID][w.ID] = make(map[string]time.Time)
				}
				t.scopes[auth.ID][w.ID][model] = at
				if !known {
					changed = true
					log.Infof("quota: auth=%s counts %s against its %s", snapshot.AuthIndex, model, w.Label)
				}
			case known:
				delete(t.scopes[auth.ID][w.ID], model)
				changed = true
				log.Infof("quota: auth=%s no longer counts %s against its %s", snapshot.AuthIndex, model, w.Label)
			}
		}
	}
	if changed {
		t.scopesDirty = true
		go t.flushScopes(t.ctx)
	}
}

// alsoModelsLocked returns the models a window covers beyond those its name
// does. Callers hold t.mu.
func (t *Tracker) alsoModelsLocked(authID string, w Window) []string {
	learned := t.scopes[authID][w.ID]
	if len(w.Models) == 0 || len(learned) == 0 {
		return w.AlsoModels
	}
	out := append([]string(nil), w.AlsoModels...)
	for model := range learned {
		if !w.AppliesTo(model) {
			out = append(out, model)
		}
	}
	sort.Strings(out)
	return out
}

// flushScopes writes what was learned so a restart does not wait for each
// model's next response to know which limits it draws on.
func (t *Tracker) flushScopes(ctx context.Context) {
	t.mu.Lock()
	state := make(map[string]map[string]map[string]time.Time, len(t.scopes))
	for authID, windows := range t.scopes {
		for windowID, models := range windows {
			if len(models) == 0 {
				continue
			}
			if state[authID] == nil {
				state[authID] = make(map[string]map[string]time.Time, len(windows))
			}
			copied := make(map[string]time.Time, len(models))
			for model, at := range models {
				copied[model] = at
			}
			state[authID][windowID] = copied
		}
	}
	// An empty state is still written once something was unlearned.
	write := len(state) > 0 || t.scopesDirty
	t.scopesDirty = false
	t.mu.Unlock()
	if write {
		kvstore.KVSetJSONBestEffort(ctx, keyScopes, state, scopesTTL)
	}
}

// restoreScopes loads what was learned before the last shutdown.
func (t *Tracker) restoreScopes(ctx context.Context) {
	var state map[string]map[string]map[string]time.Time
	if _, found := kvstore.KVGetJSONBestEffort(ctx, keyScopes, &state); !found {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for authID, windows := range state {
		if _, held := t.scopes[authID]; !held && len(windows) > 0 {
			t.scopes[authID] = windows
		}
	}
}
