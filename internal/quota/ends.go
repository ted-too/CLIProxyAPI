package quota

import (
	"context"
	"fmt"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// An account that will not be renewed loses what it has left when it ends,
// not when its limit would next have reset. That only matters in its last
// window, where the end comes before the reset: there the end is the
// deadline, and routing drains the account ahead of ones that refill.
// Before the last window nothing changes, because what any account leaves
// unused is lost at its reset anyway.
//
// The end date comes from the owner, who may know they will cancel a trial,
// or from the provider when it says the subscription will not renew. The
// owner's word wins. Nothing is read from a plan's name.
const (
	keyEnds               = "quota:v1:ends"
	keySubscriptionPrefix = "quota:v1:subscription:"
	// subscriptionInterval is the shortest gap between two reads of one
	// account's subscription. It rides on the quota read, so it only
	// follows traffic.
	subscriptionInterval = 6 * time.Hour
	subscriptionTTL      = 30 * 24 * time.Hour
)

// Subscription is what a provider says about an account's billing.
type Subscription struct {
	// RenewsAt is the next renewal, when the subscription will renew.
	RenewsAt *time.Time `json:"renews_at,omitempty"`
	// EndsAt is when it stops, when the provider says it will not renew.
	EndsAt *time.Time `json:"ends_at,omitempty"`
	// FreeUntil is set while the current period costs nothing: the renewal
	// that follows is the first one paid for.
	FreeUntil *time.Time `json:"free_until,omitempty"`
}

func (s Subscription) empty() bool {
	return s.RenewsAt == nil && s.EndsAt == nil && s.FreeUntil == nil
}

// SubscriptionReader is implemented by sources whose provider says whether
// an account's subscription renews.
type SubscriptionReader interface {
	Subscription(ctx context.Context, client Client, auth *coreauth.Auth, cfg *config.Config) (Subscription, error)
}

// subscriptionRead is what one credential last reported.
type subscriptionRead struct {
	At           time.Time    `json:"at"`
	Subscription Subscription `json:"subscription"`
}

func subscriptionKey(authID string) string {
	return keySubscriptionPrefix + kvstore.HashKeyPart(authID)
}

// SetEnd records when the owner says the credential with the given auth
// index stops for good; nil clears it. It is kept in the KV store with no
// expiry.
func (t *Tracker) SetEnd(ctx context.Context, authIndex string, at *time.Time) error {
	t.mu.RLock()
	creds := t.creds
	t.mu.RUnlock()
	authID := ""
	if creds != nil {
		for _, auth := range creds.List() {
			if auth != nil && auth.EnsureIndex() == authIndex {
				authID = auth.ID
				break
			}
		}
	}
	if authID == "" {
		return fmt.Errorf("no credential with that auth index")
	}
	t.mu.Lock()
	if at == nil {
		delete(t.ends, authID)
	} else {
		t.ends[authID] = at.UTC()
	}
	stored := make(map[string]time.Time, len(t.ends))
	for id, value := range t.ends {
		stored[id] = value
	}
	t.mu.Unlock()
	kvstore.KVSetJSONBestEffort(ctx, keyEnds, stored, 0)
	return nil
}

// restoreEnds loads the end dates the owner set.
func (t *Tracker) restoreEnds(ctx context.Context) {
	var stored map[string]time.Time
	if _, found := kvstore.KVGetJSONBestEffort(ctx, keyEnds, &stored); !found {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, value := range stored {
		if _, held := t.ends[id]; !held && !value.IsZero() {
			t.ends[id] = value
		}
	}
}

// restoreSubscriptions loads what each credential last reported.
func (t *Tracker) restoreSubscriptions(ctx context.Context, auths []*coreauth.Auth) {
	for _, auth := range auths {
		if auth == nil {
			continue
		}
		var read subscriptionRead
		if _, found := kvstore.KVGetJSONBestEffort(ctx, subscriptionKey(auth.ID), &read); !found {
			continue
		}
		t.mu.Lock()
		if _, held := t.subscriptions[auth.ID]; !held {
			t.subscriptions[auth.ID] = read
			t.subscriptionAttempted[auth.ID] = read.At
		}
		t.mu.Unlock()
	}
}

// refreshSubscription reads a credential's subscription when the last
// attempt is older than subscriptionInterval.
func (t *Tracker) refreshSubscription(ctx context.Context, creds Credentials, source Source, auth *coreauth.Auth) {
	reader, ok := source.(SubscriptionReader)
	if !ok {
		return
	}
	now := t.now()
	var cfg *config.Config
	t.mu.Lock()
	if last, tried := t.subscriptionAttempted[auth.ID]; tried && now.Sub(last) < subscriptionInterval {
		t.mu.Unlock()
		return
	}
	t.subscriptionAttempted[auth.ID] = now
	if t.cfg != nil {
		cfg = t.cfg()
	}
	t.mu.Unlock()

	subscription, errRead := reader.Subscription(ctx, creds, auth, cfg)
	if errRead != nil {
		if ctx.Err() == nil {
			log.Warnf("quota: subscription read failed auth=%s provider=%s: %v", auth.EnsureIndex(), providerKey(auth), errRead)
		}
		// Keep the last answer, and try again once a quota read would be due.
		t.mu.Lock()
		t.subscriptionAttempted[auth.ID] = now.Add(DefaultInterval - subscriptionInterval)
		t.mu.Unlock()
		return
	}
	read := subscriptionRead{At: now.UTC(), Subscription: subscription}
	t.mu.Lock()
	t.subscriptions[auth.ID] = read
	t.mu.Unlock()
	kvstore.KVSetJSONBestEffort(ctx, subscriptionKey(auth.ID), read, subscriptionTTL)
}

// refreshAbout reads what changes rarely about a credential: its models and
// its subscription. Each keeps its own pace.
func (t *Tracker) refreshAbout(ctx context.Context, creds Credentials, source Source, auth *coreauth.Auth) {
	t.refreshModels(ctx, creds, source, auth)
	t.refreshSubscription(ctx, creds, source, auth)
}

// endLocked returns when a credential stops for good, and whether that is
// the owner's word. Callers hold t.mu.
func (t *Tracker) endLocked(authID string) (at *time.Time, set bool) {
	if owner, ok := t.ends[authID]; ok {
		return &owner, true
	}
	if reported := t.subscriptions[authID].Subscription.EndsAt; reported != nil {
		at := *reported
		return &at, false
	}
	return nil, false
}

// lostAt returns when what is left of a window is lost: its reset, or the
// account's end when that comes first.
func lostAt(w Window, ends *time.Time, now time.Time) *time.Time {
	if ends != nil && ends.After(now) && (w.ResetsAt == nil || ends.Before(*w.ResetsAt)) {
		return ends
	}
	return w.ResetsAt
}
