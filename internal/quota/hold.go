package quota

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	log "github.com/sirupsen/logrus"
)

// A model that only one account can serve has nowhere else to go when that
// account runs out. While a conversation on such a model is live, the
// account keeps a share of every limit that model draws on, and work that
// another account can serve is routed away once the account is inside that
// share: new sessions are not placed on it, and conversations already bound
// to it are let go so their next request lands elsewhere.
//
// Nothing here names a model or a plan. "Only one account" is read from the
// model registry, which follows what each account reports (models.go).
const (
	keyHold = "quota:v1:hold"
	// holdLiveFor is how long after its last request a conversation still
	// counts as live. A thread waiting on its owner is not finished.
	holdLiveFor = 30 * time.Minute
	// holdMinutes is how much exclusive work, at its recent pace, a window
	// keeps room for.
	holdMinutes = 60.0
	// minHoldPercent and maxHoldPercent bound the hold on a session window.
	minHoldPercent = 10.0
	maxHoldPercent = 50.0
	// A long window holds far more work per percent, so its bounds are tighter.
	minLongHoldPercent = 3.0
	maxLongHoldPercent = 15.0
	// mixHalfLife is how quickly the split between exclusive and other work
	// on an account follows a change in what it is serving.
	mixHalfLife = time.Hour
)

// workMix is the recent weighted tokens an account served, and how much of
// that was for models only it can serve. The ratio turns a window's measured
// pace into the pace of the exclusive work alone.
type workMix struct {
	At        time.Time `json:"at"`
	Exclusive float64   `json:"exclusive"`
	Total     float64   `json:"total"`
}

func (m *workMix) add(at time.Time, tokens float64, exclusive bool) {
	if elapsed := at.Sub(m.At); !m.At.IsZero() && elapsed > 0 {
		fade := math.Pow(0.5, float64(elapsed)/float64(mixHalfLife))
		m.Exclusive *= fade
		m.Total *= fade
	}
	m.At = at
	m.Total += tokens
	if exclusive {
		m.Exclusive += tokens
	}
}

// share is the part of the account's recent work that was exclusive. With
// nothing measured the whole pace is assumed to be.
func (m *workMix) share() float64 {
	if m == nil || m.Total <= 0 {
		return 1
	}
	return math.Min(1, m.Exclusive/m.Total)
}

// persistedHold is the hold state kept across a restart.
type persistedHold struct {
	Live map[string]map[string]map[string]time.Time `json:"live"`
	Mix  map[string]*workMix                        `json:"mix"`
}

// BindRouting gives the tracker what it needs to tell exclusive work from
// work that can go elsewhere, and to let a conversation go. serves reports
// whether a credential has a model registered; release drops a
// conversation's binding so its next request is routed afresh. Either may be
// nil, which turns the matching behaviour off.
func (t *Tracker) BindRouting(serves func(authID, model string) bool, release func(sessionID string)) {
	t.mu.Lock()
	t.serves, t.release = serves, release
	t.mu.Unlock()
}

// notePeers records which credentials are enabled. When that changes for a
// provider whose accounts report their models, its registration is redone:
// a disabled account no longer withholds anything from the others.
func (t *Tracker) notePeers(auths []*coreauth.Auth) {
	peers := make(map[string]string, len(auths))
	for _, auth := range auths {
		if auth == nil || auth.Disabled || auth.Status == coreauth.StatusDisabled {
			continue
		}
		peers[auth.ID] = providerKey(auth)
	}
	t.mu.Lock()
	changed := make(map[string]struct{})
	for id, provider := range peers {
		if _, had := t.peers[id]; !had {
			changed[provider] = struct{}{}
		}
	}
	for id, provider := range t.peers {
		if _, still := peers[id]; !still {
			changed[provider] = struct{}{}
		}
	}
	first := len(t.peers) == 0
	t.peers = peers
	notify := t.onModels
	var providers []string
	if !first && notify != nil {
		for provider := range changed {
			for id, list := range t.models {
				if peers[id] == provider && len(list.Models) > 0 {
					providers = append(providers, provider)
					break
				}
			}
		}
	}
	t.mu.Unlock()
	for _, provider := range providers {
		go notify(provider)
	}
}

// baseModel is a requested model without its reasoning suffix.
func baseModel(model string) string {
	model = strings.TrimSpace(model)
	if open := strings.LastIndex(model, "("); open > 0 && strings.HasSuffix(model, ")") {
		model = strings.TrimSpace(model[:open])
	}
	return model
}

// servedElsewhere reports whether an enabled credential other than authID
// can serve the model. A model nobody is known to serve is not: a name the
// registry does not recognise must never be turned away on a guess.
func (t *Tracker) servedElsewhere(authID, model string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.servedElsewhereLocked(authID, model)
}

func (t *Tracker) servedElsewhereLocked(authID, model string) bool {
	model = baseModel(model)
	if t.serves == nil || model == "" {
		return false
	}
	for other := range t.peers {
		if other != authID && t.serves(other, model) {
			return true
		}
	}
	return false
}

// exclusiveLocked reports whether authID is the only enabled credential that
// can serve the model. Callers hold t.mu.
func (t *Tracker) exclusiveLocked(authID, model string) bool {
	model = baseModel(model)
	if t.serves == nil || model == "" || !t.serves(authID, model) {
		return false
	}
	return !t.servedElsewhereLocked(authID, model)
}

// noteWork takes a finished request into account: which conversations are
// live on models only this credential can serve, and how the credential's
// recent work splits between those and everything else.
func (t *Tracker) noteWork(auth *coreauth.Auth, record usage.Record) {
	now := t.now()
	model := strings.ToLower(baseModel(record.Model))
	session := strings.TrimSpace(record.SessionID)
	t.mu.Lock()
	defer t.mu.Unlock()
	exclusive := t.exclusiveLocked(auth.ID, model)
	if tokens := weightedTokens(record); tokens > 0 && !record.Failed {
		mix := t.mix[auth.ID]
		if mix == nil {
			mix = &workMix{}
			t.mix[auth.ID] = mix
		}
		mix.add(now, tokens, exclusive)
	}
	switch {
	case exclusive && session != "":
		models := t.live[auth.ID]
		if models == nil {
			models = make(map[string]map[string]time.Time)
			t.live[auth.ID] = models
		}
		if models[model] == nil {
			models[model] = make(map[string]time.Time)
		}
		models[model][session] = now
	case !exclusive && model != "":
		// Another account can serve it now, so nothing is held for it.
		delete(t.live[auth.ID], model)
	}
	t.pruneLiveLocked(now)
}

// pruneLiveLocked drops conversations that have been quiet for holdLiveFor.
// Callers hold t.mu.
func (t *Tracker) pruneLiveLocked(now time.Time) {
	for authID, models := range t.live {
		for model, sessions := range models {
			for session, last := range sessions {
				if now.Sub(last) > holdLiveFor {
					delete(sessions, session)
				}
			}
			if len(sessions) == 0 {
				delete(models, model)
			}
		}
		if len(models) == 0 {
			delete(t.live, authID)
		}
	}
}

// heldWork is the live exclusive work on one credential.
type heldWork struct {
	// sessions counts live conversations per exclusive model.
	sessions map[string]int
	// until is when the last of them stops counting as live.
	until time.Time
	// share is the part of the credential's recent work that was exclusive.
	share float64
}

// heldWorkLocked returns the live exclusive work on a credential, or nil.
// Callers hold t.mu.
func (t *Tracker) heldWorkLocked(authID string, now time.Time) *heldWork {
	models := t.live[authID]
	if len(models) == 0 {
		return nil
	}
	out := &heldWork{sessions: make(map[string]int), share: t.mix[authID].share()}
	for model, sessions := range models {
		// Another account may have gained the model since the conversation's
		// last request; then there is nothing to hold for.
		if t.servedElsewhereLocked(authID, model) {
			continue
		}
		for _, last := range sessions {
			if now.Sub(last) > holdLiveFor {
				continue
			}
			out.sessions[model]++
			if until := last.Add(holdLiveFor); until.After(out.until) {
				out.until = until
			}
		}
	}
	if len(out.sessions) == 0 {
		return nil
	}
	return out
}

// holdFor sizes the share of a window kept for exclusive work filling it at
// the given pace, in percent per minute. left is how many minutes the window
// has until it resets: work done after the refill needs nothing kept, so the
// share shrinks to nothing as the reset arrives.
func holdFor(kind string, pace, left float64) float64 {
	floor, ceiling := minLongHoldPercent, maxLongHoldPercent
	if kind == KindSession {
		floor, ceiling = minHoldPercent, maxHoldPercent
	}
	minutes := math.Min(holdMinutes, math.Max(0, left))
	return math.Min(ceiling, math.Max(floor*minutes/holdMinutes, pace*minutes))
}

// holdOn returns the hold a window carries for the given exclusive work: nil
// when none of that work draws on the window.
func (h *heldWork) holdOn(w Window, pace, left float64) *Hold {
	if h == nil {
		return nil
	}
	hold := &Hold{Until: h.until.UTC()}
	for model, count := range h.sessions {
		if w.AppliesTo(model) {
			hold.Models = append(hold.Models, model)
			hold.Conversations += count
		}
	}
	if len(hold.Models) == 0 {
		return nil
	}
	sort.Strings(hold.Models)
	hold.Percent = math.Round(holdFor(w.Kind, pace*h.share, left)*10) / 10
	return hold
}

// moveIfHeld lets a conversation go when the request it just finished was
// for a model another account can serve, on a credential that is inside the
// share it keeps for exclusive work. Its next request is routed afresh and
// lands where there is room.
func (t *Tracker) moveIfHeld(auth *coreauth.Auth, record usage.Record) {
	session := strings.TrimSpace(record.SessionID)
	if session == "" {
		return
	}
	t.mu.RLock()
	release := t.release
	t.mu.RUnlock()
	if release == nil {
		return
	}
	now := t.now()
	snapshot, ok := t.view(auth, auth.ID, now)
	if !ok {
		return
	}
	outlook := outlookFor(snapshot, record.Model, t.servedElsewhere(auth.ID, record.Model), now)
	if outlook.Basis != coreauth.ResetBasisHeld {
		return
	}
	// With no other account able to take it the conversation stays: it
	// would only come back, having lost its place.
	if to, _ := t.MoveTarget(providerKey(auth), record.Model, snapshot.AuthIndex, now); to == "" {
		return
	}
	log.Infof("quota: letting a %s conversation go from auth=%s: its %s is held for work only it can serve", record.Model, snapshot.AuthIndex, outlook.BasisID)
	release(session)
}

// flushHold writes the hold state so a restart does not forget which
// conversations a share is being kept for.
func (t *Tracker) flushHold(ctx context.Context) {
	now := t.now()
	t.mu.Lock()
	t.pruneLiveLocked(now)
	state := persistedHold{Live: make(map[string]map[string]map[string]time.Time, len(t.live)), Mix: make(map[string]*workMix, len(t.mix))}
	for authID, models := range t.live {
		state.Live[authID] = make(map[string]map[string]time.Time, len(models))
		for model, sessions := range models {
			copied := make(map[string]time.Time, len(sessions))
			for session, last := range sessions {
				copied[session] = last
			}
			state.Live[authID][model] = copied
		}
	}
	for authID, mix := range t.mix {
		copied := *mix
		state.Mix[authID] = &copied
	}
	t.mu.Unlock()
	if len(state.Live) == 0 {
		return
	}
	kvstore.KVSetJSONBestEffort(ctx, keyHold, state, holdLiveFor)
}

// restoreHold loads the hold state written before the last shutdown.
func (t *Tracker) restoreHold(ctx context.Context) {
	var state persistedHold
	if _, found := kvstore.KVGetJSONBestEffort(ctx, keyHold, &state); !found {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for authID, models := range state.Live {
		if _, held := t.live[authID]; !held && len(models) > 0 {
			t.live[authID] = models
		}
	}
	for authID, mix := range state.Mix {
		if _, held := t.mix[authID]; !held && mix != nil {
			t.mix[authID] = mix
		}
	}
	t.pruneLiveLocked(t.now())
}
