package auth

import (
	"context"
	"sort"
	"strings"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	cliproxysession "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/session"
)

// Reset outlook bases explain why a credential was ranked where it was.
const (
	ResetBasisWindowReset  = "window_reset"
	ResetBasisBankedExpiry = "banked_reset_expiry"
	ResetBasisNoDeadline   = "no_deadline"
	ResetBasisExhausted    = "exhausted"
	ResetBasisNearLimit    = "near_limit"
	ResetBasisUnknown      = "unknown"
)

// ResetOutlook describes when a credential's unused quota for a model would
// be lost. It is provider-agnostic: any provider that can report limit
// windows and banked resets can feed it.
type ResetOutlook struct {
	// Known is false when no fresh quota data exists for the credential.
	Known bool
	// Deadline is the earliest moment unused quota would be lost: a limit
	// window resetting, or a banked reset expiring. Zero means nothing is at
	// stake yet (for example a window that has not started).
	Deadline time.Time
	// Secondary is the next deadline after Deadline, used to order credentials
	// whose first deadlines coincide (for example banked resets granted to
	// every account with the same expiry). Zero means there is none.
	Secondary time.Time
	// Blocked marks a credential that is exhausted or about to be, so new
	// sessions should avoid it while another credential has room.
	Blocked bool
	// Basis is one of the ResetBasis* constants.
	Basis string
	// BasisID names the window or banked reset behind Basis.
	BasisID string
}

// ResetOutlookSource supplies quota outlooks to SoonestResetSelector.
type ResetOutlookSource interface {
	ResetOutlook(auth *Auth, model string, now time.Time) ResetOutlook
}

// SessionHistorySource reports which credential last served a session. It
// lets a cold pick put a conversation back where its prompt cache is after
// the in-memory affinity bindings were lost, for example across a restart.
type SessionHistorySource interface {
	// LastCredential returns the credential that most recently served the
	// session, if that was recent enough for its cache to still be warm.
	LastCredential(sessionID string, now time.Time) (authID string, ok bool)
}

// SoonestResetSelector sends new sessions to the credential whose unused
// quota would be lost soonest, so allowance is burned before it resets.
// A banked reset that is about to expire counts as a deadline too: the
// credential is drained first, then the reset is redeemed before it lapses.
//
// It is meant to run as the fallback of SessionAffinitySelector, so bound
// sessions keep their credential and only cold picks are ranked.
type SoonestResetSelector struct {
	// Source provides quota outlooks. Without one the selector behaves like
	// round-robin.
	Source ResetOutlookSource
	// History, when set, is consulted before ranking: a session seen recently
	// goes back to the credential that served it, unless that credential is
	// exhausted or no longer a candidate.
	History SessionHistorySource

	rotate RoundRobinSelector
}

// Pick ranks the available credentials by reset outlook.
func (s *SoonestResetSelector) Pick(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, auths []*Auth) (*Auth, error) {
	if isAntigravityPromptCacheKeepalive(provider, auths, opts) {
		return nil, unboundKeepaliveError()
	}
	now := time.Now()
	available, err := getSelectorAvailableAuths(ctx, auths, provider, model, now)
	if err != nil {
		return nil, err
	}
	available = preferCodexWebsocketAuths(ctx, provider, available)
	limited := outlookModel(model, opts)
	if previous := s.previousCredential(limited, opts, available, now); previous != nil {
		return previous, nil
	}
	if s == nil || s.Source == nil || len(available) == 1 {
		return s.rotateAmong(ctx, provider, model, opts, available)
	}

	var dated, undated, nearLimit, exhausted []*Auth
	deadlines := make(map[string]ResetOutlook, len(available))
	for _, candidate := range available {
		outlook := s.Source.ResetOutlook(candidate, limited, now)
		switch {
		case outlook.Known && outlook.Blocked && outlook.Basis == ResetBasisNearLimit:
			nearLimit = append(nearLimit, candidate)
		case outlook.Known && outlook.Blocked:
			exhausted = append(exhausted, candidate)
		case outlook.Known && !outlook.Deadline.IsZero():
			deadlines[candidate.ID] = outlook
			dated = append(dated, candidate)
		default:
			undated = append(undated, candidate)
		}
	}
	if len(dated) > 0 {
		sort.SliceStable(dated, func(i, j int) bool {
			oi, oj := deadlines[dated[i].ID], deadlines[dated[j].ID]
			if less, decided := EarlierResetOutlook(oi, oj); decided {
				return less
			}
			return dated[i].ID < dated[j].ID
		})
		return dated[0], nil
	}
	if len(undated) > 0 {
		return s.rotateAmong(ctx, provider, model, opts, undated)
	}
	// Nothing has comfortable room: an account with a little left beats one
	// with none.
	if len(nearLimit) > 0 {
		return s.rotateAmong(ctx, provider, model, opts, nearLimit)
	}
	return s.rotateAmong(ctx, provider, model, opts, exhausted)
}

// outlookModel is the model whose limits decide the pick. A request routed
// by provider only still names the model the client asked for, and limits
// can differ per model family on one account.
func outlookModel(model string, opts cliproxyexecutor.Options) string {
	if model = strings.TrimSpace(model); model != "" {
		return model
	}
	requested, _ := opts.Metadata[cliproxyexecutor.RequestedModelMetadataKey].(string)
	return strings.TrimSpace(requested)
}

// previousCredential returns the candidate that last served this request's
// session, when history knows one and it can still take work.
func (s *SoonestResetSelector) previousCredential(model string, opts cliproxyexecutor.Options, available []*Auth, now time.Time) *Auth {
	if s == nil || s.History == nil || len(available) < 2 {
		return nil
	}
	info, ok := cliproxysession.ExtractSessionInfo(opts.Headers, opts.OriginalRequest, opts.Metadata)
	if !ok || info.SessionID == "" || info.ClientType == "lcp" {
		return nil
	}
	authID, known := s.History.LastCredential(info.SessionID, now)
	if !known {
		return nil
	}
	for _, candidate := range available {
		if candidate.ID != authID {
			continue
		}
		if s.Source != nil {
			if outlook := s.Source.ResetOutlook(candidate, model, now); outlook.Known && outlook.Blocked && outlook.Basis == ResetBasisExhausted {
				return nil
			}
		}
		return candidate
	}
	return nil
}

// EarlierResetOutlook orders two dated outlooks: by Deadline, then by
// Secondary, where having no later deadline sorts last. decided is false
// when they are equal on both.
func EarlierResetOutlook(a, b ResetOutlook) (less, decided bool) {
	if !a.Deadline.Equal(b.Deadline) {
		return a.Deadline.Before(b.Deadline), true
	}
	switch {
	case a.Secondary.Equal(b.Secondary):
		return false, false
	case a.Secondary.IsZero():
		return false, true
	case b.Secondary.IsZero():
		return true, true
	default:
		return a.Secondary.Before(b.Secondary), true
	}
}

// rotateAmong spreads picks evenly when reset data cannot rank candidates.
func (s *SoonestResetSelector) rotateAmong(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, candidates []*Auth) (*Auth, error) {
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	if s == nil {
		return candidates[0], nil
	}
	return s.rotate.Pick(ctx, provider, model, opts, candidates)
}

// SelectorStrategyName names the routing strategy behind selector, looking
// through session affinity to the strategy that makes cold picks.
func SelectorStrategyName(selector Selector) string {
	if affinity, ok := selector.(*SessionAffinitySelector); ok && affinity != nil {
		selector = affinity.fallback
	}
	switch selector.(type) {
	case *SoonestResetSelector:
		return "soonest-reset"
	case *FillFirstSelector:
		return "fill-first"
	case *WeightedRoundRobinSelector:
		return "weighted-round-robin"
	case nil, *RoundRobinSelector:
		return "round-robin"
	default:
		return "custom"
	}
}
