package quota

import (
	"context"
	"fmt"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
)

// What the owner pays for an account each month, in US dollars. Only the
// owner knows it: no provider reports a price, and none is taken from a
// plan's name. Routing does not use it. It is there to be set against what
// the account's use would have cost at list prices.
const (
	keyCosts       = "quota:v1:costs"
	maxMonthlyCost = 100000.0
)

// SetMonthlyCost records what the credential with the given auth index
// costs a month; nil clears it, and zero says it is free. It is kept in the
// KV store with no expiry.
func (t *Tracker) SetMonthlyCost(ctx context.Context, authIndex string, cost *float64) error {
	if cost != nil && (*cost < 0 || *cost > maxMonthlyCost) {
		return fmt.Errorf("monthly cost must be between 0 and %g", maxMonthlyCost)
	}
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
	if cost == nil {
		delete(t.costs, authID)
	} else {
		t.costs[authID] = *cost
	}
	stored := make(map[string]float64, len(t.costs))
	for id, value := range t.costs {
		stored[id] = value
	}
	t.mu.Unlock()
	kvstore.KVSetJSONBestEffort(ctx, keyCosts, stored, 0)
	return nil
}

// MonthlyCost returns what the owner said the credential costs a month.
func (t *Tracker) MonthlyCost(authID string) (float64, bool) {
	if t == nil {
		return 0, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	cost, set := t.costs[authID]
	return cost, set
}

// restoreCosts loads the monthly costs the owner set.
func (t *Tracker) restoreCosts(ctx context.Context) {
	var stored map[string]float64
	if _, found := kvstore.KVGetJSONBestEffort(ctx, keyCosts, &stored); !found {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, value := range stored {
		if _, held := t.costs[id]; !held && value >= 0 && value <= maxMonthlyCost {
			t.costs[id] = value
		}
	}
}
