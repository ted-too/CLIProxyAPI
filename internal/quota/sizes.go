package quota

import (
	"context"
	"fmt"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
)

// Plan sizes say how much allowance one account's limits hold relative to
// another's: a "5x" plan is 5, a "10x" plan is 10, a base plan is 1. They are
// set by the owner, never read from a provider's plan name, because providers
// rename plans and their names are not kept up to date. They let a pool of
// accounts be added up in one unit, and routing uses them in one place: an
// account can size its reserve from a sized sibling's pace (see
// borrowPaceAcrossAccounts).
const (
	keySizes = "quota:v1:sizes"
	// DefaultSize is the size of an account nobody has sized.
	DefaultSize = 1.0
	minSize     = 0.1
	maxSize     = 100.0
)

// SetSize records the plan size of the credential with the given auth index.
// It is kept in the KV store with no expiry.
func (t *Tracker) SetSize(ctx context.Context, authIndex string, size float64) error {
	if size < minSize || size > maxSize {
		return fmt.Errorf("size must be between %g and %g", minSize, maxSize)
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
	if previous, sized := t.sizes[authID]; sized && previous != size {
		// A different plan takes a different number of tokens per percent;
		// what was measured on the old one would only pull the figure off.
		delete(t.measures, authID)
	}
	t.sizes[authID] = size
	stored := make(map[string]float64, len(t.sizes))
	for id, value := range t.sizes {
		stored[id] = value
	}
	t.mu.Unlock()
	kvstore.KVSetJSONBestEffort(ctx, keySizes, stored, 0)
	return nil
}

// restoreSizes loads the stored plan sizes.
func (t *Tracker) restoreSizes(ctx context.Context) {
	var stored map[string]float64
	if _, found := kvstore.KVGetJSONBestEffort(ctx, keySizes, &stored); !found {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, value := range stored {
		if _, held := t.sizes[id]; !held && value >= minSize && value <= maxSize {
			t.sizes[id] = value
		}
	}
}

// sizeLocked returns the plan size of a credential. Callers hold t.mu.
func (t *Tracker) sizeLocked(authID string) float64 {
	if size, ok := t.sizes[authID]; ok {
		return size
	}
	return DefaultSize
}
