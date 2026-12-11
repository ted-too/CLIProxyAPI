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
// question is how long a prompt stays cached, and the answer differs by
// model and even by conversation: one model of a provider drops a prompt
// within minutes while its sibling keeps one for half an hour, and some
// clients ask for an hour where others take the default five minutes.
//
// Two things answer it. A provider that names the lifetime it writes with
// has said it outright, so a conversation is given the lifetime most of its
// own writes were made with. For the rest, every provider reports whether a
// turn read its prompt from cache, and counting that against how long the
// conversation had been quiet gives the lifetime as it is in practice. That
// is learned per model from ordinary traffic, with no probing, and it
// follows the provider if the lifetime changes.
const (
	keyLifetimes = "cachehealth:v2:lifetimes"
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
	time.Minute, 2 * time.Minute, 3 * time.Minute, 5 * time.Minute, 10 * time.Minute, 20 * time.Minute,
	30 * time.Minute, 45 * time.Minute, time.Hour, 2 * time.Hour, 6 * time.Hour,
}

// gapTally counts the turns that came back after a pause of some length:
// those that read their previous prompt from cache, and those that did not.
type gapTally struct {
	Warm int64 `json:"warm"`
	Cold int64 `json:"cold"`
}

func (g gapTally) speaks() bool { return g.Warm+g.Cold >= minGapSamples }

func (g gapTally) share() float64 { return float64(g.Warm) / float64(g.Warm+g.Cold) }

// lifeKey names what a lifetime is learned for: caches are per model.
type lifeKey struct{ provider, model string }

// lifetimeEvidence is what one model's traffic has shown.
type lifetimeEvidence struct {
	Provider string     `json:"provider"`
	Model    string     `json:"model"`
	Gaps     []gapTally `json:"gaps"`
	// Written is cache-write tokens by the lifetime, in seconds, the
	// provider said it wrote them with, for providers that say.
	Written map[int64]int64 `json:"written,omitempty"`
}

// GapReport is one pause length in a model's evidence.
type GapReport struct {
	// UpToSeconds is the longest pause counted here; 0 means any longer one.
	UpToSeconds int64 `json:"up_to_seconds"`
	Warm        int64 `json:"warm"`
	Cold        int64 `json:"cold"`
}

// LifetimeReport is how long one model's prompts stay cached, as learned.
type LifetimeReport struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Seconds is the pause past which a conversation comes back cold. Known
	// is false until traffic has shown both a pause that stays warm and a
	// longer one that does not; conversations are then kept for warmWindow.
	Seconds int64       `json:"seconds"`
	Known   bool        `json:"known"`
	Gaps    []GapReport `json:"gaps"`
	// WrittenSeconds is cache-write tokens by the lifetime the provider
	// reported, in seconds. Where it is given, each conversation goes by its
	// own writes and Seconds is only what the pauses showed.
	WrittenSeconds map[int64]int64 `json:"written_seconds,omitempty"`
}

func (t *Tracker) evidenceLocked(provider, model string) *lifetimeEvidence {
	key := lifeKey{provider, model}
	ev := t.lifetimes[key]
	if ev == nil {
		ev = &lifetimeEvidence{Provider: provider, Model: model}
		t.lifetimes[key] = ev
	}
	if len(ev.Gaps) != len(gapBounds)+1 {
		gaps := make([]gapTally, len(gapBounds)+1)
		copy(gaps, ev.Gaps)
		ev.Gaps = gaps
	}
	return ev
}

// noteGapLocked counts one turn that came back after gap. Callers hold t.mu.
func (t *Tracker) noteGapLocked(provider, model string, gap time.Duration, warm bool) {
	if provider == "" || gap < 0 {
		return
	}
	ev := t.evidenceLocked(provider, model)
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

// writtenBy returns a request's cache writes by the lifetime, in seconds,
// the provider named for them. It is empty for a provider that names none.
func writtenBy(detail usage.Detail) map[int64]int64 {
	var written map[int64]int64
	for _, class := range []struct {
		tokens *int64
		life   time.Duration
	}{
		{detail.CacheCreation5mTokens, 5 * time.Minute},
		{detail.CacheCreation30mTokens, 30 * time.Minute},
		{detail.CacheCreation1hTokens, time.Hour},
		{detail.CacheCreation12hTokens, 12 * time.Hour},
	} {
		if class.tokens == nil || *class.tokens <= 0 {
			continue
		}
		if written == nil {
			written = make(map[int64]int64)
		}
		written[int64(class.life/time.Second)] += *class.tokens
	}
	return written
}

// noteWrittenLocked counts a request's cache writes under its model, and
// under its conversation when it has one. Callers hold t.mu.
func (t *Tracker) noteWrittenLocked(provider, model string, st *stream, written map[int64]int64) {
	if len(written) == 0 || provider == "" {
		return
	}
	ev := t.evidenceLocked(provider, model)
	if ev.Written == nil {
		ev.Written = make(map[int64]int64)
	}
	if st != nil && st.Written == nil {
		st.Written = make(map[int64]int64)
	}
	for life, tokens := range written {
		ev.Written[life] += tokens
		if st != nil {
			st.Written[life] += tokens
		}
	}
	t.dirtyLifetimes = true
}

// writtenLifetime reads a conversation's own cache writes: the longest
// lifetime that at least half of them were made with. A turn counts as warm
// when it reads half its previous prompt from cache, so that is how long
// the conversation stays warm.
func writtenLifetime(written map[int64]int64) (time.Duration, bool) {
	var total int64
	lives := make([]int64, 0, len(written))
	for life, tokens := range written {
		total += tokens
		lives = append(lives, life)
	}
	if total <= 0 {
		return 0, false
	}
	sort.Slice(lives, func(i, j int) bool { return lives[i] > lives[j] })
	var atLeast int64
	for _, life := range lives {
		atLeast += written[life]
		if atLeast*2 >= total {
			return time.Duration(life) * time.Second, true
		}
	}
	return 0, false
}

// lifetimeOf reads a model's evidence: the pause past which turns come back
// cold. It is the upper end of the shortest pause length shown cold, so a
// pause between the last one seen warm and the first one seen cold still
// counts as warm: sending a conversation back to a cold cache costs
// nothing, and sending it away from a warm one costs its whole prompt.
//
// A pause length only counts as cold when the longer ones are cold with it.
// Where they are not, the model's conversations do not share one lifetime
// and the pauses cannot say which a conversation has. And it is known only
// once a shorter pause has been seen to stay warm, which is what shows the
// provider reports cache reads at all.
func lifetimeOf(ev *lifetimeEvidence) (time.Duration, bool) {
	if ev == nil {
		return 0, false
	}
	// longer[i] is every turn that paused at least as long as tally i.
	longer := make([]gapTally, len(ev.Gaps))
	var sum gapTally
	for i := len(ev.Gaps) - 1; i >= 0; i-- {
		sum.Warm, sum.Cold = sum.Warm+ev.Gaps[i].Warm, sum.Cold+ev.Gaps[i].Cold
		longer[i] = sum
	}
	seenWarm := false
	for i, tally := range ev.Gaps {
		if !tally.speaks() {
			continue
		}
		switch {
		case tally.share() >= warmShare:
			seenWarm = true
		case tally.share() <= coldShare && longer[i].share() <= coldShare:
			if !seenWarm {
				return 0, false
			}
			return gapBounds[min(i, len(gapBounds)-1)], true
		}
	}
	return 0, false
}

// windowLocked is how long after its last request one model's stream of a
// conversation can still find its prompt in cache: the lifetime its own
// writes were made with, else what the model's traffic has shown, else
// warmWindow. known is false for the last. Callers hold t.mu.
func (t *Tracker) windowLocked(provider, model string, st *stream) (window time.Duration, known bool) {
	if st != nil {
		if life, named := writtenLifetime(st.Written); named {
			return life, true
		}
	}
	if life, learned := lifetimeOf(t.lifetimes[lifeKey{provider, model}]); learned {
		return life, true
	}
	return warmWindow, false
}

// Lifetimes reports what has been learned, by provider and model.
func (t *Tracker) Lifetimes() []LifetimeReport {
	out := []LifetimeReport{}
	if t == nil {
		return out
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, ev := range t.lifetimes {
		life, known := lifetimeOf(ev)
		report := LifetimeReport{Provider: ev.Provider, Model: ev.Model, Seconds: int64(life / time.Second), Known: known, Gaps: []GapReport{}}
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
	sort.Slice(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Model < out[j].Model
	})
	return out
}

// flushLifetimes writes the evidence when it has changed.
func (t *Tracker) flushLifetimes(ctx context.Context) {
	t.mu.Lock()
	if !t.dirtyLifetimes {
		t.mu.Unlock()
		return
	}
	state := make([]lifetimeEvidence, 0, len(t.lifetimes))
	for _, ev := range t.lifetimes {
		copied := lifetimeEvidence{Provider: ev.Provider, Model: ev.Model, Gaps: append([]gapTally(nil), ev.Gaps...)}
		if len(ev.Written) > 0 {
			copied.Written = make(map[int64]int64, len(ev.Written))
			for life, tokens := range ev.Written {
				copied.Written[life] = tokens
			}
		}
		state = append(state, copied)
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
	var state []lifetimeEvidence
	if _, found := kvstore.KVGetJSONBestEffort(ctx, keyLifetimes, &state); !found {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, ev := range state {
		key := lifeKey{ev.Provider, ev.Model}
		if _, held := t.lifetimes[key]; !held && ev.Provider != "" {
			copied := ev
			t.lifetimes[key] = &copied
		}
	}
}
