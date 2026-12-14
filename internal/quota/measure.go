package quota

import (
	"math"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

// Measured plan size: how many tokens it takes to move an account's weekly
// limit by one percent. It is what confirms or corrects the plan sizes the
// owner set: an account twice the size takes twice the tokens per percent.
//
// Tokens are counted as they pass through the proxy and credited each time
// the weekly reading rises. It is a rough estimate. Use of the account
// outside the proxy moves the limit without tokens being seen, which makes
// the account look smaller. Every model's tokens count the same, though
// providers charge models differently against a limit, so two accounts that
// carried different work can differ either way. What is measured belongs to
// the plan, not to the size the owner set, so setting a size leaves it alone.
// An account that reports a different plan starts over. Old evidence fades
// too, so a plan that changes under the same name shows within a few weeks.
const (
	// fadeMeasuredPercent is how much observed movement is kept at full
	// weight. Past it the totals are halved, which keeps their ratio and lets
	// what comes next count for more.
	fadeMeasuredPercent = 200.0
	// sameWeekMinutes is how far a weekly reset time may move between two
	// readings and still be the same week: full reads and response headers
	// report it at different precisions.
	sameWeekMinutes = 60
	// cacheReadWeight is what a token read from cache counts for against a
	// full-rate token. Providers bill cache reads at about a tenth.
	cacheReadWeight = 0.1
	// minMeasuredPercent is how much of a limit must have been observed
	// moving before the estimate is reported.
	minMeasuredPercent = 3.0
)

// measure accumulates one credential's tokens against its weekly limit.
type measure struct {
	// Pending is tokens seen since the last rise that was counted.
	Pending float64 `json:"pending"`
	// Tokens and Percent are the totals the estimate is their ratio of.
	Tokens  float64 `json:"tokens"`
	Percent float64 `json:"percent"`
	// LastUsed and ResetAt are the last reading taken into account.
	LastUsed float64 `json:"last_used"`
	ResetAt  int64   `json:"reset_at"`
	Seen     bool    `json:"seen"`
}

// Measured is the estimate reported with a credential.
type Measured struct {
	// TokensPerPercent is weighted tokens per one percent of the weekly limit.
	TokensPerPercent float64 `json:"tokens_per_percent"`
	// Percent is how much of the limit was observed moving.
	Percent float64 `json:"percent"`
}

// weightedTokens is a request's tokens with cache reads counted at their
// discount: uncached input, cache writes and output in full.
func weightedTokens(record usage.Record) float64 {
	detail := usage.EnsureTokenBreakdownForProvider(record.Detail, record.Provider, record.ExecutorType)
	in := detail.TokenBreakdown.Input
	return float64(in.UncachedTokens+in.CacheWriteTokens+detail.TokenBreakdown.Output.TotalTokens) + cacheReadWeight*float64(in.CacheReadTokens)
}

// measuredWindow is the limit an account is measured against: its weekly
// limit that covers the given model and is not scoped to named models.
func measuredWindow(snapshot Snapshot, model string) (Window, bool) {
	for _, w := range snapshot.Windows {
		if w.Kind == KindWeekly && len(w.Models) == 0 && w.AppliesTo(model) {
			return w, true
		}
	}
	return Window{}, false
}

// countTokensLocked adds a finished request's tokens to its credential's
// pending count. Callers hold t.mu.
func (t *Tracker) countTokensLocked(authID string, record usage.Record) {
	snapshot, ok := t.snapshots[authID]
	if !ok {
		return
	}
	if _, measured := measuredWindow(snapshot, record.Model); !measured {
		return
	}
	tokens := weightedTokens(record)
	if tokens <= 0 {
		return
	}
	m := t.measures[authID]
	if m == nil {
		m = &measure{}
		t.measures[authID] = m
	}
	m.Pending += tokens
}

// creditLocked takes a new reading into account: a rise inside the same week
// credits the pending tokens to it. Callers hold t.mu.
func (t *Tracker) creditLocked(snapshot Snapshot) {
	w, ok := measuredWindow(snapshot, "")
	if !ok {
		return
	}
	m := t.measures[snapshot.AuthID]
	if m == nil {
		m = &measure{}
		t.measures[snapshot.AuthID] = m
	}
	resetAt := int64(0)
	if w.ResetsAt != nil {
		resetAt = w.ResetsAt.Unix() / 60
	}
	switch {
	case !m.Seen || !sameWeek(resetAt, m.ResetAt) || w.UsedPercent < m.LastUsed-refillSlack:
		// The first reading, a new week, or a refill: start from here. Tokens
		// seen across the boundary cannot be assigned to either side.
		m.Pending = 0
		m.LastUsed, m.ResetAt, m.Seen = w.UsedPercent, resetAt, true
	case w.UsedPercent > m.LastUsed:
		// Tokens with no rise yet stay pending; a rise with no tokens (use
		// outside the proxy) still counts as percent moved.
		m.Tokens += m.Pending
		m.Percent += w.UsedPercent - m.LastUsed
		m.Pending = 0
		m.LastUsed = w.UsedPercent
		// A reading that does not say when the week ends does not unsay it.
		if resetAt != 0 {
			m.ResetAt = resetAt
		}
		if m.Percent > fadeMeasuredPercent {
			m.Tokens /= 2
			m.Percent /= 2
		}
	}
}

// sameWeek reports whether two reset times, in minutes, are one reset told
// twice. An unknown time on either side settles nothing, so it is the same.
func sameWeek(a, b int64) bool {
	if a == 0 || b == 0 {
		return true
	}
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff <= sameWeekMinutes
}

// measuredLocked returns the estimate once enough has been observed.
// Callers hold t.mu.
func (t *Tracker) measuredLocked(authID string) *Measured {
	m := t.measures[authID]
	if m == nil || m.Percent < minMeasuredPercent || m.Tokens <= 0 {
		return nil
	}
	return &Measured{TokensPerPercent: math.Round(m.Tokens / m.Percent), Percent: math.Round(m.Percent*10) / 10}
}
