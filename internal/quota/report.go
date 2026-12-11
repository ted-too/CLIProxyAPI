package quota

import (
	"fmt"
	"sort"
	"strings"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// Recommendation actions. The hub only advises; redeeming is up to the owner.
const (
	ActionRedeemNow          = "redeem_now"
	ActionRedeemBeforeExpiry = "redeem_before_expiry"
	ActionLetExpire          = "let_expire"
	ActionHold               = "hold"
)

const (
	// expiringWithin is when an unredeemed banked reset starts being flagged.
	expiringWithin = 48 * time.Hour
	// urgentWithin marks a flagged reset as urgent.
	urgentWithin = 6 * time.Hour
	// redeemMargin is how long before expiry to redeem, leaving time to retry.
	redeemMargin = 15 * time.Minute
	// resetsSoon is when waiting for the natural reset beats spending a banked one.
	resetsSoon = time.Hour
)

// RankedAccount is one credential's place in the routing order for a model.
type RankedAccount struct {
	Rank      int        `json:"rank"`
	AuthIndex string     `json:"auth_index"`
	Label     string     `json:"label"`
	Deadline  *time.Time `json:"deadline,omitempty"`
	// Basis is one of the coreauth.ResetBasis* values.
	Basis   string `json:"basis"`
	BasisID string `json:"basis_id,omitempty"`
	Blocked bool   `json:"blocked"`
}

// ProviderRouting is the order new sessions would try a provider's accounts
// for one group of models. A provider whose limits differ per model family
// (a separate allowance for some models) gets one entry per family.
type ProviderRouting struct {
	Provider string `json:"provider"`
	// Models lists the model-name fragments this order applies to. Empty
	// means every model no other entry of the provider names.
	Models []string        `json:"models,omitempty"`
	Order  []RankedAccount `json:"order"`
}

// Refill is what redeeming a banked reset would give back on one window.
type Refill struct {
	WindowID    string  `json:"window_id"`
	Label       string  `json:"label"`
	UsedPercent float64 `json:"used_percent"`
}

// Recommendation is advice about one banked reset.
type Recommendation struct {
	AuthIndex  string `json:"auth_index"`
	Provider   string `json:"provider"`
	Label      string `json:"label"`
	ResetID    string `json:"reset_id"`
	ResetLabel string `json:"reset_label"`
	Count      int    `json:"count"`
	Action     string `json:"action"`
	// Reason is a stable code; Message is the same advice as a sentence.
	Reason  string `json:"reason"`
	Message string `json:"message"`
	// Urgency is "urgent", "soon" or "none".
	Urgency   string     `json:"urgency"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// RedeemBy is the suggested latest moment to redeem.
	RedeemBy *time.Time `json:"redeem_by,omitempty"`
	Refills  []Refill   `json:"refills"`
}

// Report is the full quota picture served by the management API.
type Report struct {
	GeneratedAt time.Time `json:"generated_at"`
	Model       string    `json:"model"`
	// MinRefreshIntervalSeconds is the shortest gap between two reads of one
	// account. Reads only happen on demand.
	MinRefreshIntervalSeconds int               `json:"min_refresh_interval_seconds"`
	Accounts                  []Snapshot        `json:"accounts"`
	Routing                   []ProviderRouting `json:"routing"`
	Recommendations           []Recommendation  `json:"recommendations"`
}

// Report builds the quota picture. With a model the routing order is the one
// that model would get; without one there is an order per model family.
func (t *Tracker) Report(model string, now time.Time) Report {
	// Someone asking for the report is the other thing that asks for fresh
	// data: accounts read more than DefaultInterval ago are re-read in the
	// background and show up on the next request.
	t.RefreshDue()
	return t.CachedReport(model, now)
}

// CachedReport builds the same picture from what is already known, without
// asking any provider. A page that stays open uses it between the moments
// someone actually looks.
func (t *Tracker) CachedReport(model string, now time.Time) Report {
	snapshots := t.Snapshots()
	report := Report{
		GeneratedAt:               now.UTC(),
		Model:                     model,
		MinRefreshIntervalSeconds: int(DefaultInterval / time.Second),
		Accounts:                  snapshots,
		Routing:                   []ProviderRouting{},
		Recommendations:           []Recommendation{},
	}
	byProvider := make(map[string][]Snapshot)
	var providers []string
	for _, snapshot := range snapshots {
		if _, ok := byProvider[snapshot.Provider]; !ok {
			providers = append(providers, snapshot.Provider)
		}
		byProvider[snapshot.Provider] = append(byProvider[snapshot.Provider], snapshot)
	}
	for _, provider := range providers {
		group := byProvider[provider]
		elsewhere := func(s Snapshot, name string) bool { return t.servedElsewhere(s.AuthID, name) }
		if model == "" {
			// A family is a name fragment, not a model the registry knows. It
			// stands for work that can go elsewhere unless it names the very
			// models a share is being held for.
			elsewhere = func(s Snapshot, fragment string) bool { return !holdNames(s, fragment) }
		}
		report.Routing = append(report.Routing, ProviderRouting{Provider: provider, Order: rank(t.serving(group, model), model, elsewhere, now)})
		if model == "" {
			for _, family := range modelFamilies(group) {
				report.Routing = append(report.Routing, ProviderRouting{Provider: provider, Models: family, Order: rank(group, family[0], elsewhere, now)})
			}
		}
		for _, snapshot := range group {
			for _, reset := range snapshot.BankedResets {
				if reset.Count <= 0 {
					continue
				}
				report.Recommendations = append(report.Recommendations, recommend(snapshot, reset, group, now))
			}
		}
	}
	priority := map[string]int{ActionRedeemNow: 0, ActionRedeemBeforeExpiry: 1, ActionLetExpire: 2, ActionHold: 3}
	sort.SliceStable(report.Recommendations, func(i, j int) bool {
		a, b := report.Recommendations[i], report.Recommendations[j]
		if priority[a.Action] != priority[b.Action] {
			return priority[a.Action] < priority[b.Action]
		}
		switch {
		case a.ExpiresAt != nil && b.ExpiresAt != nil && !a.ExpiresAt.Equal(*b.ExpiresAt):
			return a.ExpiresAt.Before(*b.ExpiresAt)
		case a.ExpiresAt != nil && b.ExpiresAt == nil:
			return true
		}
		return false
	})
	return report
}

// modelFamilies returns the distinct model scopes among a provider's limit
// windows, in first-seen order. Any fragment of a scope selects its windows.
func modelFamilies(group []Snapshot) [][]string {
	var out [][]string
	seen := make(map[string]struct{})
	for _, snapshot := range group {
		for _, w := range snapshot.Windows {
			if len(w.Models) == 0 || w.Models[0] == "" {
				continue
			}
			key := strings.Join(w.Models, "\x00")
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, append([]string(nil), w.Models...))
		}
	}
	return out
}

// serving narrows a provider's accounts to those that can serve the model,
// so the order shown for a model only some accounts have lists only them.
// With no model, or when nobody is known to serve it, every account stays.
func (t *Tracker) serving(group []Snapshot, model string) []Snapshot {
	model = baseModel(model)
	t.mu.RLock()
	serves := t.serves
	t.mu.RUnlock()
	if model == "" || serves == nil {
		return group
	}
	var out []Snapshot
	for _, snapshot := range group {
		if serves(snapshot.AuthID, model) {
			out = append(out, snapshot)
		}
	}
	if len(out) == 0 {
		return group
	}
	return out
}

// holdNames reports whether a model-name fragment names a model the
// snapshot is holding a share for.
func holdNames(snapshot Snapshot, fragment string) bool {
	if fragment == "" {
		return false
	}
	for _, w := range snapshot.Windows {
		if w.Hold == nil {
			continue
		}
		for _, model := range w.Hold.Models {
			if strings.Contains(model, fragment) {
				return true
			}
		}
	}
	return false
}

// rank mirrors SoonestResetSelector: an account whose clock has not started,
// then dated accounts by deadline, then accounts with nothing at stake or no
// data, then those already on pace to use their quota up (least over first),
// then those near a limit, then exhausted ones, then those keeping what they
// have left for work only they can serve. elsewhere says whether another credential can serve the model.
func rank(group []Snapshot, model string, elsewhere func(Snapshot, string) bool, now time.Time) []RankedAccount {
	type entry struct {
		account RankedAccount
		class   int
		outlook coreauth.ResetOutlook
	}
	entries := make([]entry, 0, len(group))
	for _, snapshot := range group {
		outlook := outlookFor(snapshot, model, elsewhere(snapshot, model), now)
		e := entry{account: RankedAccount{AuthIndex: snapshot.AuthIndex, Label: snapshot.Label, Basis: outlook.Basis, BasisID: outlook.BasisID, Blocked: outlook.Blocked}, class: 1}
		switch {
		case outlook.Known && !outlook.Blocked && outlook.Basis == coreauth.ResetBasisUnstarted:
			e.class = -1
		case outlook.Known && outlook.Blocked && outlook.Basis == coreauth.ResetBasisHeld:
			e.class = 5
		case outlook.Known && outlook.Blocked && outlook.Basis == coreauth.ResetBasisNearLimit:
			e.class = 3
		case outlook.Known && outlook.Blocked:
			e.class = 4
		case outlook.Known && outlook.Basis == coreauth.ResetBasisOnPace:
			e.class, e.outlook = 2, outlook
		case outlook.Known && !outlook.Deadline.IsZero():
			e.class, e.outlook = 0, outlook
			deadline := outlook.Deadline.UTC()
			e.account.Deadline = &deadline
		}
		entries = append(entries, e)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].class != entries[j].class {
			return entries[i].class < entries[j].class
		}
		if entries[i].class == 0 {
			if less, decided := coreauth.EarlierResetOutlook(entries[i].outlook, entries[j].outlook); decided {
				return less
			}
		}
		if entries[i].class == 2 && entries[i].outlook.Strain != entries[j].outlook.Strain {
			return entries[i].outlook.Strain < entries[j].outlook.Strain
		}
		return entries[i].account.Label < entries[j].account.Label
	})
	out := make([]RankedAccount, 0, len(entries))
	for i, e := range entries {
		e.account.Rank = i + 1
		out = append(out, e.account)
	}
	return out
}

func recommend(snapshot Snapshot, reset BankedReset, peers []Snapshot, now time.Time) Recommendation {
	rec := Recommendation{
		AuthIndex:  snapshot.AuthIndex,
		Provider:   snapshot.Provider,
		Label:      snapshot.Label,
		ResetID:    reset.ID,
		ResetLabel: reset.Label,
		Count:      reset.Count,
		Action:     ActionHold,
		Reason:     "not_needed",
		Urgency:    "none",
		ExpiresAt:  reset.ExpiresAt,
		Refills:    []Refill{},
	}
	var exhausted *Window
	anyUsed := false
	for _, id := range reset.Clears {
		w, ok := snapshot.window(id)
		if !ok {
			continue
		}
		rec.Refills = append(rec.Refills, Refill{WindowID: w.ID, Label: w.Label, UsedPercent: w.UsedPercent})
		if w.UsedPercent > 0 {
			anyUsed = true
		}
		if w.UsedPercent >= 100 && (w.ResetsAt == nil || w.ResetsAt.After(now)) && exhausted == nil {
			blocked := w
			exhausted = &blocked
		}
	}

	if reset.ExpiresAt != nil && !reset.ExpiresAt.After(now) {
		rec.Action, rec.Reason, rec.Message = ActionLetExpire, "expired", "This reset has expired."
		return rec
	}
	if !reset.Usable && !reset.RequiresLimit {
		rec.Reason = "not_usable"
		rec.Message = "The provider is not accepting this reset right now."
		if reset.UnavailableReason != "" {
			rec.Message += " Reason: " + reset.UnavailableReason + "."
		}
		return rec
	}

	// An exhausted limit with nowhere else to go is the one case to spend early.
	if exhausted != nil {
		switch {
		case exhausted.ResetsAt != nil && exhausted.ResetsAt.Sub(now) <= resetsSoon:
			rec.Reason = "resets_soon"
			rec.Message = fmt.Sprintf("%s is used up but resets by itself in %s. Keep the reset.", exhausted.Label, roundDuration(exhausted.ResetsAt.Sub(now)))
		case peerHasRoom(peers, snapshot.AuthID, exhausted.ID, now):
			rec.Reason = "other_accounts_available"
			rec.Message = fmt.Sprintf("%s is used up on this account, but another %s account still has room. Keep the reset.", exhausted.Label, snapshot.Provider)
		default:
			rec.Action, rec.Reason, rec.Urgency = ActionRedeemNow, "all_accounts_exhausted", "urgent"
			rec.Message = fmt.Sprintf("%s is used up on every %s account. Redeeming now gets you working again.", exhausted.Label, snapshot.Provider)
			return rec
		}
	}

	if reset.ExpiresAt != nil && reset.ExpiresAt.Sub(now) <= expiringWithin {
		left := reset.ExpiresAt.Sub(now)
		redeemBy := reset.ExpiresAt.Add(-redeemMargin)
		if redeemBy.Before(now) {
			redeemBy = now
		}
		redeemBy = redeemBy.UTC()
		rec.RedeemBy = &redeemBy
		rec.Urgency = "soon"
		if left <= urgentWithin {
			rec.Urgency = "urgent"
		}
		switch {
		case !anyUsed && len(rec.Refills) > 0:
			rec.Action, rec.Reason, rec.Urgency, rec.RedeemBy = ActionLetExpire, "nothing_to_refill", "none", nil
			rec.Message = fmt.Sprintf("Expires in %s, but the limits it refills are unused, so redeeming gains nothing.", roundDuration(left))
		case reset.RequiresLimit && exhausted == nil:
			rec.Action, rec.Reason = ActionRedeemBeforeExpiry, "expiring_requires_limit"
			rec.Message = fmt.Sprintf("Expires in %s and can only be redeemed once a limit is hit. Use this account first and redeem as soon as it hits the limit.", roundDuration(left))
		default:
			rec.Action, rec.Reason = ActionRedeemBeforeExpiry, "expiring"
			rec.Message = fmt.Sprintf("Expires in %s. Use this account first, then redeem as late as you can before it expires to refill the most.", roundDuration(left))
		}
		return rec
	}

	if rec.Message == "" {
		rec.Message = "Keep it. No limit it refills is used up, and it is not close to expiring."
	}
	return rec
}

// peerHasRoom reports whether another account of the same provider can still
// serve the limit that is exhausted here.
func peerHasRoom(peers []Snapshot, selfID, windowID string, now time.Time) bool {
	for _, peer := range peers {
		if peer.AuthID == selfID || peer.CheckedAt.IsZero() || now.Sub(peer.CheckedAt) > staleAfter {
			continue
		}
		w, ok := peer.window(windowID)
		if !ok || w.UsedPercent < 100 || (w.ResetsAt != nil && !w.ResetsAt.After(now)) {
			return true
		}
	}
	return false
}

func roundDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "under a minute"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	}
}

var _ coreauth.ResetOutlookSource = (*Tracker)(nil)
