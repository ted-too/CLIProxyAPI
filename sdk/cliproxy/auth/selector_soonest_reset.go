package auth

import (
	"context"
	"errors"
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
	// ResetBasisHeld marks a credential keeping what it has left for
	// conversations on models no other credential can serve.
	ResetBasisHeld = "held"
	// ResetBasisUnstarted marks a credential with a long limit whose clock
	// has not started. Nothing is lost by a set time yet, but every hour it
	// idles puts its next reset an hour further off, so one new session is
	// sent there first to start it.
	ResetBasisUnstarted = "unstarted"
	ResetBasisUnknown   = "unknown"
)

// refuseWhenOnlyHeld decides what happens to a request for a model other
// credentials can serve when the only credentials left are keeping their
// remaining quota for work only they can serve. True refuses it, with the
// time to come back: the held share is then really kept. False spends the
// held share on it, which turns the hold into a preference.
const refuseWhenOnlyHeld = true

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
	// RetryAt is when a credential blocked as ResetBasisHeld is expected to
	// take this work again. Zero when unknown.
	RetryAt time.Time
}

// ResetOutlookSource supplies quota outlooks to SoonestResetSelector.
type ResetOutlookSource interface {
	ResetOutlook(auth *Auth, model string, now time.Time) ResetOutlook
}

// ClockStarter is implemented by an outlook source that wants to be told
// when a session was sent to a credential to start a limit's clock. It can
// then stop reporting ResetBasisUnstarted for that limit, so that one
// session is sent and not every new one until the provider shows the clock.
type ClockStarter interface {
	NoteClockStart(auth *Auth, limitID string, now time.Time)
}

// SessionHistorySource reports which credential last served a session. It
// lets a cold pick put a conversation back where its prompt cache is after
// the in-memory affinity bindings were lost, for example across a restart.
type SessionHistorySource interface {
	// LastCredential returns the credential that most recently served the
	// session, if that was recent enough for its cache to still be warm.
	LastCredential(sessionID string, now time.Time) (authID string, ok bool)
	// ReleasedFrom returns the credential the session's owner just moved it
	// off, until the session has finished a request that began after that.
	ReleasedFrom(sessionID string) (authID string, ok bool)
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
	available = s.withoutReleased(limited, opts, available, now)
	if previous := s.previousCredential(limited, opts, available, now); previous != nil {
		return previous, nil
	}
	if s == nil || s.Source == nil {
		return s.rotateAmong(ctx, provider, model, opts, available)
	}

	var dated, undated, nearLimit, exhausted, held []*Auth
	var heldUntil time.Time
	var unstarted *Auth
	var unstartedLimit string
	deadlines := make(map[string]ResetOutlook, len(available))
	for _, candidate := range available {
		outlook := s.Source.ResetOutlook(candidate, limited, now)
		switch {
		case outlook.Known && !outlook.Blocked && outlook.Basis == ResetBasisUnstarted:
			if unstarted == nil || candidate.ID < unstarted.ID {
				unstarted, unstartedLimit = candidate, outlook.BasisID
			}
		case outlook.Known && outlook.Blocked && outlook.Basis == ResetBasisHeld:
			held = append(held, candidate)
			if heldUntil.IsZero() || (!outlook.RetryAt.IsZero() && outlook.RetryAt.Before(heldUntil)) {
				heldUntil = outlook.RetryAt
			}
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
	// A clock that has not started comes before any deadline: the session
	// that starts it costs nothing elsewhere, and the source is told so the
	// next one is ranked as usual.
	if unstarted != nil {
		if starter, ok := s.Source.(ClockStarter); ok {
			starter.NoteClockStart(unstarted, unstartedLimit, now)
		}
		return unstarted, nil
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
	// An account read as exhausted is still tried before a held share is
	// touched: the provider has the last word on whether it is, and a refusal
	// from it takes the account out of the next attempt.
	if len(exhausted) > 0 {
		return s.rotateAmong(ctx, provider, model, opts, exhausted)
	}
	if refuseWhenOnlyHeld {
		return nil, newHeldError(limited, provider, heldUntil.Sub(now))
	}
	return s.rotateAmong(ctx, provider, model, opts, held)
}

// heldRetryFloor is the shortest wait a refusal for a held share suggests.
const heldRetryFloor = time.Minute

// newHeldError refuses a request because every credential left is keeping
// its remaining quota for work only it can serve. To the client it is a
// cooldown: come back after the given wait.
func newHeldError(model, provider string, wait time.Duration) error {
	if wait < heldRetryFloor {
		wait = heldRetryFloor
	}
	if provider == "mixed" {
		provider = ""
	}
	return newModelCooldownErrorWithCause(model, provider, wait, errors.New("the remaining quota is held for conversations on models no other account can serve"))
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

// historySession is the session history is asked about: the one named in
// the request, when there is a history and a choice to make.
func (s *SoonestResetSelector) historySession(opts cliproxyexecutor.Options, available []*Auth) string {
	if s == nil || s.History == nil || len(available) < 2 {
		return ""
	}
	info, ok := cliproxysession.ExtractSessionInfo(opts.Headers, opts.OriginalRequest, opts.Metadata)
	if !ok || info.ClientType == "lcp" {
		return ""
	}
	return info.SessionID
}

// spent reports whether a credential has nothing to give the model: it is
// used up, or keeps what it has left for work only it can serve.
func (s *SoonestResetSelector) spent(candidate *Auth, model string, now time.Time) bool {
	if s == nil || s.Source == nil {
		return false
	}
	outlook := s.Source.ResetOutlook(candidate, model, now)
	return outlook.Known && outlook.Blocked && (outlook.Basis == ResetBasisExhausted || outlook.Basis == ResetBasisHeld)
}

// withoutReleased drops the credential the session's owner just moved it
// off, so a move goes somewhere else. The credential stays a candidate when
// none of the others has anything to give.
func (s *SoonestResetSelector) withoutReleased(model string, opts cliproxyexecutor.Options, available []*Auth, now time.Time) []*Auth {
	sessionID := s.historySession(opts, available)
	if sessionID == "" {
		return available
	}
	from, released := s.History.ReleasedFrom(sessionID)
	if !released {
		return available
	}
	rest := make([]*Auth, 0, len(available))
	room := false
	for _, candidate := range available {
		if candidate.ID == from {
			continue
		}
		rest = append(rest, candidate)
		room = room || !s.spent(candidate, model, now)
	}
	if !room || len(rest) == len(available) {
		return available
	}
	return rest
}

// previousCredential returns the candidate that last served this request's
// session, when history knows one and it can still take work.
func (s *SoonestResetSelector) previousCredential(model string, opts cliproxyexecutor.Options, available []*Auth, now time.Time) *Auth {
	sessionID := s.historySession(opts, available)
	if sessionID == "" {
		return nil
	}
	authID, known := s.History.LastCredential(sessionID, now)
	if !known {
		return nil
	}
	for _, candidate := range available {
		if candidate.ID != authID {
			continue
		}
		// An exhausted credential cannot take it back, and one keeping its
		// remaining quota for exclusive work should not.
		if s.spent(candidate, model, now) {
			return nil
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
