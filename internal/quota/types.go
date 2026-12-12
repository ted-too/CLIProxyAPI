// Package quota keeps a provider-agnostic view of each credential's limits:
// how much of every limit window is used, when it resets, and which banked
// resets the account holds. Routing uses it to burn quota that would be lost
// soonest, and the management API serves it together with advice on when a
// banked reset is worth redeeming. The package never redeems anything.
package quota

import (
	"strings"
	"time"
)

// Window kinds.
const (
	// KindSession is a short rolling limit (for example a 5-hour window).
	KindSession = "session"
	// KindWeekly is a long limit whose unused share is lost at reset.
	KindWeekly = "weekly"
)

// Window is one limit on a credential.
type Window struct {
	// ID is stable per provider; banked resets refer to windows by ID.
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
	// Models restricts the window to models whose ID contains one of these
	// lowercase fragments. Empty means every model.
	Models []string `json:"models,omitempty"`
	// ExceptModels excludes models whose ID contains one of these fragments.
	ExceptModels []string `json:"except_models,omitempty"`
	// AlsoModels are models outside Models that the provider counts against
	// this window all the same. They are read from the responses themselves;
	// see scope.go.
	AlsoModels []string `json:"also_models,omitempty"`
	// UsedPercent is 0-100.
	UsedPercent float64 `json:"used_percent"`
	// ResetsAt is nil while the window has not started.
	ResetsAt *time.Time `json:"resets_at,omitempty"`
	// BurnPercentPerMinute is how fast this window has recently been filling.
	// It is measured, not looked up from a plan name, so a smaller plan shows
	// a higher rate for the same work on any provider.
	BurnPercentPerMinute float64 `json:"burn_percent_per_minute,omitempty"`
	// ReservePercent is the share of the window kept free: new sessions avoid
	// the account once less than this is left.
	ReservePercent float64 `json:"reserve_percent,omitempty"`
	// PaceFrom is the auth index of the credential whose measured pace this
	// window's reserve was sized from, when it was not its own.
	PaceFrom string `json:"pace_from,omitempty"`
	// Hold is set while part of the window is kept for conversations on
	// models no other account can serve.
	Hold *Hold `json:"hold,omitempty"`
	// Starting is set once a new session has been sent to the account to
	// start this window's clock, until the provider shows the clock.
	Starting bool `json:"starting,omitempty"`
	// PacePercentPerHour is how fast a long window filled over the last day,
	// and HeadingPercent where its usage will stand at its reset if that
	// goes on. A heading of 100 or more means the work already on the
	// account uses the window up, so new sessions go elsewhere first. Both
	// are absent until the window has been watched long enough; see pace.go.
	PacePercentPerHour *float64 `json:"pace_percent_per_hour,omitempty"`
	HeadingPercent     *float64 `json:"heading_percent,omitempty"`
}

// Hold is the share of a window an account keeps for work only it can do.
// Requests for models another account can serve are routed away from the
// account once less than Percent of the window is left.
type Hold struct {
	Percent float64 `json:"percent"`
	// Models are the exclusive models with a live conversation.
	Models        []string `json:"models"`
	Conversations int      `json:"conversations"`
	// Until is when the hold lapses if those conversations stay quiet.
	Until time.Time `json:"until"`
}

// AppliesTo reports whether the window limits the given model. An empty model
// matches only windows that cover every model.
func (w Window) AppliesTo(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	for _, fragment := range w.ExceptModels {
		if fragment != "" && strings.Contains(model, fragment) {
			return false
		}
	}
	if len(w.Models) == 0 {
		return true
	}
	for _, fragment := range w.Models {
		if fragment != "" && strings.Contains(model, fragment) {
			return true
		}
	}
	for _, also := range w.AlsoModels {
		if also != "" && strings.Contains(model, also) {
			return true
		}
	}
	return false
}

// BankedReset is a stored limit reset the account owner can redeem.
type BankedReset struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Clears lists the window IDs the reset refills.
	Clears []string `json:"clears"`
	// Count is how many redemptions are left.
	Count     int        `json:"count"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// Usable is false while the provider would refuse a redemption.
	Usable bool `json:"usable"`
	// RequiresLimit means the provider only accepts it once a limit is hit.
	RequiresLimit     bool   `json:"requires_limit"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
}

// Snapshot is the last known quota state of one credential.
type Snapshot struct {
	AuthID    string `json:"auth_id"`
	AuthIndex string `json:"auth_index"`
	Provider  string `json:"provider"`
	Label     string `json:"label"`
	Plan      string `json:"plan,omitempty"`
	// Size is the owner-set plan size, for adding accounts up in one unit: 5 for
	// a "5x" plan, 1 when unset.
	Size float64 `json:"size"`
	// SizeSet is whether the owner set Size. Routing only uses sizes that
	// were set, so a front end can tell "1" from "nobody said".
	SizeSet bool `json:"size_set"`
	// Measured is how many tokens one percent of the weekly limit has taken,
	// once enough has been observed. It checks Size against what happened.
	Measured *Measured `json:"measured,omitempty"`
	// CheckedAt is the last full read (limits and banked resets).
	CheckedAt time.Time `json:"checked_at"`
	// UsageAt is when the usage percentages were last known: the last full
	// read, or a later ordinary response for providers that report usage on
	// every reply.
	UsageAt time.Time `json:"usage_at"`
	Error   string    `json:"error,omitempty"`
	// Action is what the owner can do about Error, when the provider said.
	Action       *Action       `json:"action,omitempty"`
	Windows      []Window      `json:"windows"`
	BankedResets []BankedReset `json:"banked_resets"`
	// Models are the model IDs the account itself reports, when its provider
	// lets it. ExclusiveModels are those no other credential can serve.
	Models          []string `json:"models,omitempty"`
	ExclusiveModels []string `json:"exclusive_models,omitempty"`
	// EndsAt is when the account stops for good: the owner's word, else the
	// provider's when it says the subscription will not renew. EndsSet is
	// whether the owner set it. What is left when it ends is lost, so in its
	// last window the end is the routing deadline (ends.go).
	EndsAt  *time.Time `json:"ends_at,omitempty"`
	EndsSet bool       `json:"ends_set,omitempty"`
	// Subscription is what the provider says about the account's billing,
	// when it says anything.
	Subscription *Subscription `json:"subscription,omitempty"`
	// MonthlyCost is what the owner said the account costs a month, in US
	// dollars. Zero is a free account; absent, the owner has not said.
	MonthlyCost *float64 `json:"monthly_cost,omitempty"`
}

// Action is a fix only the account owner can make, such as verifying the
// account with the provider.
type Action struct {
	Kind string `json:"kind"`
	// Message is the provider's own wording.
	Message string `json:"message"`
	URL     string `json:"url,omitempty"`
}

func (s Snapshot) window(id string) (Window, bool) {
	for _, w := range s.Windows {
		if w.ID == id {
			return w, true
		}
	}
	return Window{}, false
}

func parseTime(raw string) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, errParse := time.Parse(layout, raw); errParse == nil {
			utc := parsed.UTC()
			return &utc
		}
	}
	return nil
}

func clampPercent(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}
