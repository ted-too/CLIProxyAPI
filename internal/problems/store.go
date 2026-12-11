package problems

import (
	"context"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
)

// The list is kept in the proxy's own KV store, like the cache tallies and
// quota history, as one small value that expires by the store's TTL. When
// the KV store is off it lives in memory and starts empty after a restart.
const (
	keyEvents = "problems:v1:events"
	// flushInterval is how often a changed list is written.
	flushInterval = 5 * time.Minute
)

// Start restores the stored list and writes changes back every flushInterval
// until ctx ends. Flush is also called on shutdown, before the store closes.
// Calling Start more than once is safe.
func (t *Tracker) Start(ctx context.Context) {
	if t == nil {
		return
	}
	t.startOnce.Do(func() {
		var stored []Event
		if _, found := kvstore.KVGetJSONBestEffort(ctx, keyEvents, &stored); found {
			now := t.now()
			t.mu.Lock()
			// What happened since the start is newer than anything stored.
			restored := make([]Event, 0, len(stored)+len(t.events))
			for _, e := range stored {
				if now.Sub(e.LastAt) <= maxAge {
					// IDs name lines within one run of the process.
					t.nextID++
					e.ID = t.nextID
					restored = append(restored, e)
				}
			}
			t.events = append(restored, t.events...)
			if len(t.events) > maxEvents {
				t.events = append([]Event(nil), t.events[len(t.events)-maxEvents:]...)
			}
			t.mu.Unlock()
		}
		go func() {
			ticker := time.NewTicker(flushInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					t.Flush(ctx)
				}
			}
		}()
	})
}

// Flush writes the list to the KV store if it changed. It reports whether a
// store took it, or would have.
func (t *Tracker) Flush(ctx context.Context) bool {
	if t == nil {
		return false
	}
	now := t.now()
	t.mu.Lock()
	if t.seq == t.flushed {
		t.mu.Unlock()
		_, kvMode, _ := kvstore.CurrentKVClient()
		return kvMode
	}
	events := make([]Event, 0, len(t.events))
	for _, e := range t.events {
		if now.Sub(e.LastAt) <= maxAge {
			events = append(events, e)
		}
	}
	seq := t.seq
	t.mu.Unlock()
	if !kvstore.KVSetJSONBestEffort(ctx, keyEvents, events, maxAge) {
		// Nothing was lost: the list stays in memory and stays marked changed.
		return false
	}
	t.mu.Lock()
	t.flushed = seq
	t.mu.Unlock()
	return true
}
