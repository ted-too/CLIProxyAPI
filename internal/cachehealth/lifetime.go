package cachehealth

import (
	"context"
	"sort"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

// A conversation is worth keeping on its account while its prompt is still
// in the provider's cache there. Once the cache has lapsed, sending it back
// buys nothing and it can go wherever routing would put a new one. So the
// question is how long a provider keeps a prompt cached, and providers
// differ: some say what lifetime they wrote with, some say nothing.
//
// What every provider does report is whether a turn read its prompt from
// cache. Counting that against how long the conversation had been quiet
// gives the lifetime as it is in practice: the pause up to which turns still
// come back warm. It is learned per provider from ordinary traffic, with no
// probing, and it follows the provider if the lifetime changes.
const (
	keyLifetimes = "cachehealth:v1:lifetimes"
	lifetimesTTL = 30 * 24 * time.Hour
	// minGapSamples is how many turns a pause length needs before it says
	// anything.
	minGapSamples = 5
	// warmShare and coldShare are the shares of warm turns at which a pause
	// length counts as inside the lifetime, and as past it.
	warmShare, coldShare = 0.7, 0.3
	// maxGapSamples bounds a tally; past it both sides are halved, so old
	// behaviour fades.
	maxGapSamples = 400
)

// gapBounds are the upper ends of the pause lengths turns are counted
// under. A last, open-ended tally takes anything longer.
var gapBounds = []time.Duration{
	time.Minute, 3 * time.Minute, 5 * time.Minute, 10 * time.Minute, 20 * time.Minute,
	30 * time.Minute, 45 * time.Minute, time.Hour, 2 * time.Hour, 6 * time.Hour,
}

// gapTally counts the turns that came back after a pause of some length:
// those that read their previous prompt from cache, and those that did not.
type gapTally struct {
	Warm int64 `json:"warm"`
	Cold int64 `json:"cold"`
}

// lifetimeEvidence is what one provider's traffic has shown.
type lifetimeEvidence struct {
	Gaps []gapTally `json:"gaps"`
	// Written is cache-write tokens by the lifetime, in seconds, the
	// provider said it wrote them with, for providers that say.
	Written map[int64]int64 `json:"written,omitempty"`
}

// GapReport is one pause length in a provider's evidence.
type GapReport struct {
	// UpToSeconds is the longest pause counted here; 0 means any longer one.
	UpToSeconds int64 `json:"up_to_seconds"`
	Warm        int64 `json:"warm"`
	Cold        int64 `json:"cold"`
}

// LifetimeReport is how long one provider keeps a prompt cached, as learned.
type LifetimeReport struct {
	Provider string `json:"provider"`
	// Seconds is the pause up to which a conversation still comes back warm.
	// Known is false until traffic has shown both a pause that stays warm
	// and a longer one that does not.
	Seconds int64       `json:"seconds"`
	Known   bool        `json:"known"`
	Gaps    []GapReport `json:"gaps"`
	// WrittenSeconds is cache-write tokens by the lifetime the provider
	// reported, in seconds.
	WrittenSeconds map[int64]int64 `json:"written_seconds,omitempty"`
}

func (t *Tracker) evidenceLocked(provider string) *lifetimeEvidence {
	ev := t.lifetimes[provider]
	if ev == nil {
		ev = &lifetimeEvidence{}
		t.lifetimes[provider] = ev
	}
	if len(ev.Gaps) != len(gapBounds)+1 {
		gaps := make([]gapTally, len(gapBounds)+1)
		copy(gaps, ev.Gaps)
		ev.Gaps = gaps
	}
	return ev
}

// noteGapLocked counts one turn that came back after gap. Callers hold t.mu.
func (t *Tracker) noteGapLocked(provider string, gap time.Duration, warm bool) {
	if provider == "" || gap < 0 {
		return
	}
	ev := t.evidenceLocked(provider)
	tally := &ev.Gaps[sort.Search(len(gapBounds), func(i int) bool { return gap <= gapBounds[i] })]
	if warm {
		tally.Warm++
	} else {
		tally.Cold++
	}
	if tally.Warm+tally.Cold > maxGapSamples {
		tally.Warm, tally.Cold = tally.Warm/2, tally.Cold/2
	}
	t.dirtyLifetimes = true
}

// noteWrittenLocked counts cache writes by the lifetime the provider named.
// Callers hold t.mu.
func (t *Tracker) noteWrittenLocked(provider string, detail usage.Detail) {
	for _, class := range []struct {
		tokens *int64
		life   time.Duration
	}{
		{detail.CacheCreation5mTokens, 5 * time.Minute},
		{detail.CacheCreation30mTokens, 30 * time.Minute},
		{detail.CacheCreation1hTokens, time.Hour},
		{detail.CacheCreation12hTokens, 12 * time.Hour},
	} {
		if class.tokens == nil || *class.tokens <= 0 || provider == "" {
			continue
		}
		ev := t.evidenceLocked(provider)
		if ev.Written == nil {
			ev.Written = make(map[int64]int64)
		}
		ev.Written[int64(class.life/time.Second)] += *class.tokens
		t.dirtyLifetimes = true
	}
}

// lifetimeOf reads a provider's evidence: the longest pause that still comes
// back warm, known once a longer pause has been seen to come back cold.
func lifetimeOf(ev *lifetimeEvidence) (time.Duration, bool) {
	if ev == nil {
		return 0, false
	}
	var warmUpTo time.Duration
	for i, tally := range ev.Gaps {
		samples := tally.Warm + tally.Cold
		if samples < minGapSamples {
			continue
		}
		share := float64(tally.Warm) / float64(samples)
		switch {
		case share >= warmShare && i < len(gapBounds):
			warmUpTo = gapBounds[i]
		case share <= coldShare:
			return warmUpTo, warmUpTo > 0
		}
	}
	return 0, false
}

// warmWindowLocked is how long after its last request a conversation of the
// provider can still find its prompt in cache: what traffic has shown, or
// warmWindow until it has shown anything. Callers hold t.mu.
func (t *Tracker) warmWindowLocked(provider string) time.Duration {
	if life, known := lifetimeOf(t.lifetimes[provider]); known {
		return life
	}
	return warmWindow
}

// Lifetimes reports what has been learned, by provider.
func (t *Tracker) Lifetimes() []LifetimeReport {
	out := []LifetimeReport{}
	if t == nil {
		return out
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for provider, ev := range t.lifetimes {
		life, known := lifetimeOf(ev)
		report := LifetimeReport{Provider: provider, Seconds: int64(life / time.Second), Known: known, Gaps: []GapReport{}}
		for i, tally := range ev.Gaps {
			if tally.Warm+tally.Cold == 0 {
				continue
			}
			gap := GapReport{Warm: tally.Warm, Cold: tally.Cold}
			if i < len(gapBounds) {
				gap.UpToSeconds = int64(gapBounds[i] / time.Second)
			}
			report.Gaps = append(report.Gaps, gap)
		}
		if len(ev.Written) > 0 {
			report.WrittenSeconds = make(map[int64]int64, len(ev.Written))
			for life, tokens := range ev.Written {
				report.WrittenSeconds[life] = tokens
			}
		}
		out = append(out, report)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Provider < out[j].Provider })
	return out
}

// flushLifetimes writes the evidence when it has changed.
func (t *Tracker) flushLifetimes(ctx context.Context) {
	t.mu.Lock()
	if !t.dirtyLifetimes {
		t.mu.Unlock()
		return
	}
	state := make(map[string]lifetimeEvidence, len(t.lifetimes))
	for provider, ev := range t.lifetimes {
		copied := lifetimeEvidence{Gaps: append([]gapTally(nil), ev.Gaps...)}
		if len(ev.Written) > 0 {
			copied.Written = make(map[int64]int64, len(ev.Written))
			for life, tokens := range ev.Written {
				copied.Written[life] = tokens
			}
		}
		state[provider] = copied
	}
	t.dirtyLifetimes = false
	t.mu.Unlock()
	if !kvstore.KVSetJSONBestEffort(ctx, keyLifetimes, state, lifetimesTTL) {
		t.mu.Lock()
		t.dirtyLifetimes = true
		t.mu.Unlock()
	}
}

// restoreLifetimes loads the evidence gathered before the last shutdown.
func (t *Tracker) restoreLifetimes(ctx context.Context) {
	var state map[string]lifetimeEvidence
	if _, found := kvstore.KVGetJSONBestEffort(ctx, keyLifetimes, &state); !found {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for provider, ev := range state {
		if _, held := t.lifetimes[provider]; !held {
			copied := ev
			t.lifetimes[provider] = &copied
		}
	}
}
