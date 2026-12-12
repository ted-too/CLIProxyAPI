package prices

import (
	"context"
	"fmt"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
)

// The owner's own prices. The list misses a model now and then, most often
// one that has just come out, and the owner may know what it costs. A price
// they give is used before the list's, for that model's name only. Nothing
// asks for one: a model with no price is counted and left unvalued.
const (
	keyOwn = "prices:v1:own"
	// maxRate is a thousand dollars a thousand tokens, far above any model.
	maxRate = 1.0
)

func (r Rates) valid() bool {
	for _, rate := range []float64{r.Input, r.Output, r.CacheRead, r.CacheWrite, r.CacheWriteLong} {
		if !(rate >= 0 && rate <= maxRate) {
			return false
		}
	}
	return true
}

// SetOwn records the owner's prices for a model, in dollars a token; nil
// takes them away again. They are kept in the KV store with no expiry.
func (b *Book) SetOwn(ctx context.Context, model string, rates *Rates) error {
	name := nameKey(model)
	if name == "" {
		return fmt.Errorf("model is required")
	}
	if rates != nil && !rates.valid() {
		return fmt.Errorf("a price must be between 0 and %g dollars a million tokens", maxRate*1e6)
	}
	b.mu.Lock()
	b.restoreLocked(ctx)
	if rates == nil {
		delete(b.own, name)
	} else {
		b.own[name] = *rates
	}
	stored := make(map[string]Rates, len(b.own))
	for held, value := range b.own {
		stored[held] = value
	}
	b.mu.Unlock()
	kvstore.KVSetJSONBestEffort(ctx, keyOwn, stored, 0)
	return nil
}

// Own returns the owner's prices by model name.
func (b *Book) Own(ctx context.Context) map[string]Rates {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.restoreLocked(ctx)
	own := make(map[string]Rates, len(b.own))
	for name, rates := range b.own {
		own[name] = rates
	}
	return own
}
