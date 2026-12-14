package quota

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	// DefaultInterval is the shortest gap between two reads of one
	// credential's quota. Reads are demand-driven: nothing is fetched while
	// the proxy is idle.
	DefaultInterval = 5 * time.Minute
	// staleAfter is how long usage percentages are trusted for a window with
	// no reset time. A window that has one is bounded by it instead.
	staleAfter = 3 * DefaultInterval
	// maxDeadlineAge is how long reset times and banked-reset expiries keep
	// guiding routing. They are absolute timestamps, so they stay valid long
	// after the usage numbers have gone stale.
	maxDeadlineAge = 24 * time.Hour
	// startupWait bounds how long Start waits for the first refresh.
	startupWait = 8 * time.Second
)

// Credentials is the part of the auth manager the tracker needs.
type Credentials interface {
	Client
	List() []*coreauth.Auth
}

// Tracker reads quota sources on demand and answers routing and reporting
// questions. A credential is re-read only when something needs its data: a
// new session being routed, or a quota report being requested. An idle proxy
// makes no upstream calls.
type Tracker struct {
	mu        sync.RWMutex
	snapshots map[string]Snapshot
	sources   map[string]Source
	inflight  map[string]bool
	attempted map[string]time.Time
	burn      map[string]*burnState
	// sizes holds the owner-set plan size of each credential; see sizes.go.
	sizes map[string]float64
	// measures counts tokens against each credential\'s weekly limit; see measure.go.
	measures map[string]*measure
	// history holds recent days of usage readings; see history.go.
	history      map[string]dayHistory
	historyLast  map[string]HistoryPoint
	historyDirty map[string]bool
	// models holds the model list each credential reported; see models.go.
	models          map[string]modelList
	modelsAttempted map[string]time.Time
	// ends are the end dates the owner set, and subscriptions what each
	// provider last said about renewal; see ends.go.
	ends                  map[string]time.Time
	subscriptions         map[string]subscriptionRead
	subscriptionAttempted map[string]time.Time
	// costs are what the owner pays for each credential a month; see costs.go.
	costs    map[string]float64
	onModels func(provider string)
	// peers maps every enabled credential to its provider.
	peers map[string]string
	// live, mix, serves and release back the hold for work only one account
	// can do; see hold.go.
	live    map[string]map[string]map[string]time.Time
	mix     map[string]*workMix
	serves  func(authID, model string) bool
	release func(sessionID string)
	// clockSent is when a session was last sent to a credential to start a
	// window's clock, by credential and window; see start.go.
	clockSent map[string]time.Time
	// scopes holds, per credential and window, the models seen drawing on a
	// limit its name does not cover; see scope.go.
	scopes      map[string]map[string]map[string]time.Time
	scopesDirty bool
	ctx         context.Context
	creds       Credentials
	cfg         func() *config.Config
	now         func() time.Time
	startOnce   sync.Once
}

// NewTracker builds a tracker with the given sources.
func NewTracker(sources ...Source) *Tracker {
	t := &Tracker{
		snapshots:             make(map[string]Snapshot),
		sources:               make(map[string]Source),
		inflight:              make(map[string]bool),
		attempted:             make(map[string]time.Time),
		burn:                  make(map[string]*burnState),
		sizes:                 make(map[string]float64),
		measures:              make(map[string]*measure),
		history:               make(map[string]dayHistory),
		historyLast:           make(map[string]HistoryPoint),
		historyDirty:          make(map[string]bool),
		models:                make(map[string]modelList),
		modelsAttempted:       make(map[string]time.Time),
		ends:                  make(map[string]time.Time),
		subscriptions:         make(map[string]subscriptionRead),
		subscriptionAttempted: make(map[string]time.Time),
		costs:                 make(map[string]float64),
		peers:                 make(map[string]string),
		live:                  make(map[string]map[string]map[string]time.Time),
		mix:                   make(map[string]*workMix),
		scopes:                make(map[string]map[string]map[string]time.Time),
		clockSent:             make(map[string]time.Time),
		ctx:                   context.Background(),
		now:                   time.Now,
	}
	for _, source := range sources {
		if source != nil {
			t.sources[strings.ToLower(source.Provider())] = source
		}
	}
	return t
}

var defaultTracker = NewTracker(ClaudeSource{}, AntigravitySource{}, CodexSource{})

// Default returns the process-wide tracker.
func Default() *Tracker { return defaultTracker }

// Bind attaches the credential store and config accessor.
func (t *Tracker) Bind(creds Credentials, cfg func() *config.Config) {
	t.mu.Lock()
	t.creds, t.cfg = creds, cfg
	t.mu.Unlock()
}

// Start restores stored state, reads the credentials that state does not
// cover, and keeps ctx for later demand-driven reads. A restart shortly after
// a read therefore makes no upstream call at all. It returns once those
// first reads have finished or startupWait has passed, whichever comes
// first, so the first sessions after a restart are not bound to a credential
// before any quota data exists. The reads themselves are never cut short.
// Calling it more than once is safe.
func (t *Tracker) Start(ctx context.Context) {
	t.startOnce.Do(func() {
		t.mu.Lock()
		t.ctx = ctx
		t.mu.Unlock()
		t.mu.RLock()
		creds := t.creds
		t.mu.RUnlock()
		if creds != nil {
			auths := creds.List()
			t.notePeers(auths)
			t.restore(ctx, auths)
			t.restoreModels(ctx, auths)
			t.restoreSubscriptions(ctx, auths)
		}
		t.restoreHold(ctx)
		t.restoreScopes(ctx)
		t.restoreSizes(ctx)
		t.restoreEnds(ctx)
		t.restoreCosts(ctx)
		t.startHistory(ctx)
		first := make(chan struct{})
		go func() {
			t.refreshAll(ctx, true, true)
			close(first)
		}()
		wait := time.NewTimer(startupWait)
		defer wait.Stop()
		select {
		case <-first:
		case <-wait.C:
			log.Warnf("quota: first read still running after %s; routing starts without quota data", startupWait)
		case <-ctx.Done():
		}
	})
}

// RefreshAll re-reads every supported credential now. With wait it returns
// once the reads finish; otherwise they continue in the background.
func (t *Tracker) RefreshAll(ctx context.Context, wait bool) {
	t.refreshAll(ctx, wait, false)
}

// RefreshDue re-reads, in the background, the credentials whose last read is
// older than DefaultInterval.
func (t *Tracker) RefreshDue() {
	t.mu.RLock()
	ctx := t.ctx
	t.mu.RUnlock()
	t.refreshAll(ctx, false, true)
}

func (t *Tracker) refreshAll(ctx context.Context, wait, onlyDue bool) {
	t.mu.RLock()
	creds := t.creds
	t.mu.RUnlock()
	if creds == nil {
		return
	}
	live := make(map[string]struct{})
	var wg sync.WaitGroup
	auths := creds.List()
	t.notePeers(auths)
	for _, auth := range auths {
		if auth == nil || auth.Disabled || auth.Status == coreauth.StatusDisabled {
			continue
		}
		source, ok := t.sources[providerKey(auth)]
		if !ok {
			continue
		}
		live[auth.ID] = struct{}{}
		if !t.begin(auth, onlyDue) {
			// Its limits are fresh enough, but its model list may not be:
			// a list is kept far longer than a quota reading.
			wg.Add(1)
			go func(auth *coreauth.Auth, source Source) {
				defer wg.Done()
				t.refreshAbout(ctx, creds, source, auth)
			}(auth, source)
			continue
		}
		wg.Add(1)
		go func(auth *coreauth.Auth, source Source) {
			defer wg.Done()
			defer t.end(auth.ID)
			t.refresh(ctx, creds, source, auth)
		}(auth, source)
	}
	t.mu.Lock()
	for id := range t.snapshots {
		if _, ok := live[id]; !ok {
			delete(t.snapshots, id)
			delete(t.attempted, id)
			for key := range t.burn {
				if strings.HasPrefix(key, id+"|") {
					delete(t.burn, key)
				}
			}
		}
	}
	t.mu.Unlock()
	if wait {
		wg.Wait()
	}
}

// begin claims a read for auth. With onlyDue it declines while the last
// attempt, successful or not, is too recent, so a failing provider is not
// retried on every request. "Too recent" is DefaultInterval, or
// liveReadInterval while the provider is reporting usage on its ordinary
// responses and a full read would only re-check banked resets.
func (t *Tracker) begin(auth *coreauth.Auth, onlyDue bool) bool {
	now := t.now()
	gap := DefaultInterval
	if onlyDue && t.liveRecently(auth, now) {
		gap = liveReadInterval
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.inflight[auth.ID] {
		return false
	}
	if last, ok := t.attempted[auth.ID]; onlyDue && ok && now.Sub(last) < gap {
		return false
	}
	t.inflight[auth.ID] = true
	t.attempted[auth.ID] = now
	return true
}

// refreshIfDue starts a background read of one credential when its data is
// older than DefaultInterval.
func (t *Tracker) refreshIfDue(auth *coreauth.Auth) {
	t.mu.RLock()
	creds, ctx := t.creds, t.ctx
	t.mu.RUnlock()
	source, ok := t.sources[providerKey(auth)]
	if creds == nil || !ok || auth.Disabled || auth.Status == coreauth.StatusDisabled || !t.begin(auth, true) {
		return
	}
	go func() {
		defer t.end(auth.ID)
		t.refresh(ctx, creds, source, auth)
	}()
}

func (t *Tracker) end(authID string) {
	t.mu.Lock()
	delete(t.inflight, authID)
	t.mu.Unlock()
}

func (t *Tracker) refresh(ctx context.Context, creds Credentials, source Source, auth *coreauth.Auth) {
	var cfg *config.Config
	t.mu.RLock()
	if t.cfg != nil {
		cfg = t.cfg()
	}
	t.mu.RUnlock()

	windows, resets, plan, errFetch := source.Fetch(ctx, creds, auth, cfg)
	now := t.now().UTC()
	t.refreshAbout(ctx, creds, source, auth)

	t.mu.Lock()
	defer t.mu.Unlock()
	snapshot := t.snapshots[auth.ID]
	snapshot.AuthID = auth.ID
	snapshot.AuthIndex = auth.EnsureIndex()
	snapshot.Provider = providerKey(auth)
	snapshot.Label = accountLabel(auth)
	if errFetch != nil {
		// Keep the last good data; staleness is judged from CheckedAt.
		snapshot.Error = errFetch.Error()
		snapshot.Action = nil
		var fixable *ActionError
		if errors.As(errFetch, &fixable) {
			snapshot.Action = &Action{Kind: fixable.Kind, Message: fixable.Message, URL: fixable.URL}
		}
		// A credential that has never been read still reports lists, not null.
		if snapshot.Windows == nil {
			snapshot.Windows = []Window{}
		}
		if snapshot.BankedResets == nil {
			snapshot.BankedResets = []BankedReset{}
		}
		t.snapshots[auth.ID] = snapshot
		if ctx.Err() == nil {
			log.Warnf("quota: refresh failed auth=%s provider=%s: %v", snapshot.AuthIndex, snapshot.Provider, errFetch)
		}
		return
	}
	snapshot.Error = ""
	snapshot.Action = nil
	snapshot.CheckedAt = now
	snapshot.UsageAt = now
	if snapshot.Plan != "" && plan != "" && plan != snapshot.Plan {
		// What a percent took on the plan before says nothing about this one.
		delete(t.measures, auth.ID)
	}
	snapshot.Plan = plan
	snapshot.Windows = windows
	snapshot.BankedResets = resets
	if snapshot.Windows == nil {
		snapshot.Windows = []Window{}
	}
	if snapshot.BankedResets == nil {
		snapshot.BankedResets = []BankedReset{}
	}
	t.snapshots[auth.ID] = snapshot
	t.recordLocked(snapshot)
	go t.save(ctx, auth.ID)
}

// Put stores a snapshot directly (tests and custom feeders).
func (t *Tracker) Put(snapshot Snapshot) {
	t.mu.Lock()
	t.snapshots[snapshot.AuthID] = snapshot
	t.recordLocked(snapshot)
	t.mu.Unlock()
}

// Snapshots returns every snapshot ordered by provider, then label.
func (t *Tracker) Snapshots() []Snapshot {
	t.mu.RLock()
	creds := t.creds
	ids := make([]string, 0, len(t.snapshots))
	for id := range t.snapshots {
		ids = append(ids, id)
	}
	t.mu.RUnlock()
	auths := make(map[string]*coreauth.Auth)
	if creds != nil {
		for _, auth := range creds.List() {
			if auth != nil {
				auths[auth.ID] = auth
			}
		}
	}
	now := t.now()
	out := make([]Snapshot, 0, len(ids))
	for _, id := range ids {
		if snapshot, ok := t.view(auths[id], id, now); ok {
			snapshot.Models, snapshot.ExclusiveModels = t.modelsOf(id)
			out = append(out, snapshot)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		if out[i].Label != out[j].Label {
			return out[i].Label < out[j].Label
		}
		return out[i].AuthID < out[j].AuthID
	})
	return out
}

// ResetOutlook implements coreauth.ResetOutlookSource.
func (t *Tracker) ResetOutlook(auth *coreauth.Auth, model string, now time.Time) coreauth.ResetOutlook {
	if t == nil || auth == nil {
		return coreauth.ResetOutlook{Basis: coreauth.ResetBasisUnknown}
	}
	// Routing a new session is one of the two things that asks for fresh data.
	// The read runs in the background; this pick uses what is already known.
	t.refreshIfDue(auth)
	snapshot, ok := t.view(auth, auth.ID, now)
	if !ok {
		return coreauth.ResetOutlook{Basis: coreauth.ResetBasisUnknown}
	}
	return outlookFor(snapshot, model, t.servedElsewhere(auth.ID, model), now)
}

// outlookFor is the whole routing rule: the earliest moment unused quota for
// the model would be lost, whether to a window reset or to a banked reset
// expiring unredeemed. elsewhere says another credential can serve the
// model: only then does a share held for exclusive work keep it out.
func outlookFor(snapshot Snapshot, model string, elsewhere bool, now time.Time) coreauth.ResetOutlook {
	if snapshot.CheckedAt.IsZero() || now.Sub(snapshot.CheckedAt) > maxDeadlineAge {
		return coreauth.ResetOutlook{Basis: coreauth.ResetBasisUnknown}
	}
	// Reset times stay valid as the snapshot ages; how full a window is does not.
	usageAt := snapshot.UsageAt
	if usageAt.Before(snapshot.CheckedAt) {
		usageAt = snapshot.CheckedAt
	}
	usageFresh := now.Sub(usageAt) <= staleAfter
	relevant := make(map[string]struct{})
	out := coreauth.ResetOutlook{Known: true, Basis: coreauth.ResetBasisNoDeadline}
	// consider keeps the two earliest distinct deadlines.
	consider := func(at time.Time, basis, id string) {
		switch {
		case out.Deadline.IsZero() || at.Before(out.Deadline):
			if !out.Deadline.IsZero() {
				out.Secondary = out.Deadline
			}
			out.Deadline, out.Basis, out.BasisID = at, basis, id
		case at.After(out.Deadline) && (out.Secondary.IsZero() || at.Before(out.Secondary)):
			out.Secondary = at
		}
	}
	nearLimit, held, unstarted, strained := "", "", "", ""
	strain := 0.0
	for _, w := range snapshot.Windows {
		if !w.AppliesTo(model) {
			continue
		}
		relevant[w.ID] = struct{}{}
		if w.ResetsAt != nil && !w.ResetsAt.After(now) {
			// The window rolled over since the last read; its numbers are void.
			continue
		}
		// Usage only grows inside a window, so one seen full or inside its
		// reserve stays that way until it resets, however old the reading.
		// Without a reset time nothing bounds the claim, so it must be fresh.
		if usageFresh || w.ResetsAt != nil {
			if w.UsedPercent >= 100 {
				return coreauth.ResetOutlook{Known: true, Blocked: true, Basis: coreauth.ResetBasisExhausted, BasisID: w.ID}
			}
			// The reserve follows the window's measured pace, so an account
			// that fills fast (a small plan) stops taking new sessions earlier.
			// It applies to every kind of window: whichever limit is closest
			// to running out is the one that would cut a new session short.
			// A snapshot that was never annotated has no reserve of its own.
			reserve := w.ReservePercent
			if reserve <= 0 && minutesLeft(w, now) >= reserveMinutes {
				reserve = reserveFloor(w.Kind)
			}
			if nearLimit == "" && w.UsedPercent >= 100-reserve {
				nearLimit = w.ID
			}
			// What is left of this window is kept for conversations no other
			// account can take; this model can go to one that can.
			if elsewhere && held == "" && w.Hold != nil && w.UsedPercent >= 100-w.Hold.Percent {
				held = w.ID
			}
		}
		if w.Kind == KindSession {
			// A session window refills on its own within hours; nothing is lost.
			continue
		}
		if w.ResetsAt != nil {
			consider(w.ResetsAt.Truncate(time.Second), coreauth.ResetBasisWindowReset, w.ID)
			// The work already on the account uses this window up (pace.go).
			if w.HeadingPercent != nil && *w.HeadingPercent >= 100 && *w.HeadingPercent/100 > strain {
				strain, strained = *w.HeadingPercent/100, w.ID
			}
		} else if unstarted == "" && !w.Starting && w.UsedPercent <= 0 {
			// Nothing used and no reset time: its clock has not started.
			unstarted = w.ID
		}
	}
	if held != "" {
		return coreauth.ResetOutlook{Known: true, Blocked: true, Basis: coreauth.ResetBasisHeld, BasisID: held}
	}
	if nearLimit != "" {
		return coreauth.ResetOutlook{Known: true, Blocked: true, Basis: coreauth.ResetBasisNearLimit, BasisID: nearLimit}
	}
	// A long limit whose clock has not started: one session goes there to
	// start it, ahead of any deadline (start.go).
	if unstarted != "" {
		return coreauth.ResetOutlook{Known: true, Basis: coreauth.ResetBasisUnstarted, BasisID: unstarted}
	}
	for _, reset := range snapshot.BankedResets {
		if reset.Count <= 0 || reset.ExpiresAt == nil || !reset.ExpiresAt.After(now) || !(reset.Usable || reset.RequiresLimit) {
			continue
		}
		clearsRelevant := false
		for _, id := range reset.Clears {
			if _, ok := relevant[id]; ok {
				clearsRelevant = true
				break
			}
		}
		if clearsRelevant {
			consider(reset.ExpiresAt.Truncate(time.Second), coreauth.ResetBasisBankedExpiry, reset.ID)
		}
	}
	// The account itself stops before its limit would next reset: what is
	// left is lost then (ends.go).
	if snapshot.EndsAt != nil && snapshot.EndsAt.After(now) {
		consider(snapshot.EndsAt.Truncate(time.Second), coreauth.ResetBasisAccountEnds, "")
	}
	// A banked reset about to lapse is drained for whatever its pace: the
	// refill it buys is lost otherwise.
	if strained != "" && out.Basis != coreauth.ResetBasisBankedExpiry {
		out.Basis, out.BasisID, out.Strain = coreauth.ResetBasisOnPace, strained, strain
	}
	return out
}

func providerKey(auth *coreauth.Auth) string {
	if auth == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(auth.Provider))
}

func accountLabel(auth *coreauth.Auth) string {
	if auth == nil {
		return ""
	}
	if _, value := auth.AccountInfo(); strings.TrimSpace(value) != "" {
		return strings.TrimSpace(value)
	}
	if label := strings.TrimSpace(auth.Label); label != "" {
		return label
	}
	return auth.ID
}
