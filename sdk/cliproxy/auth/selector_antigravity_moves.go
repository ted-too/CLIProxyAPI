package auth

// Homelab: upstream moves an Antigravity conversation off a resting account
// once. That move marks the binding cross-account, and the next time the
// conversation finds its account unavailable the selector answers with an
// error instead of picking another, so it waits for that account to refill
// while others have room.
//
// MoveAntigravityConversationsAgain lifts that. A conversation that has
// already moved follows the rebind rule every other conversation follows
// (routing.session-affinity-rebind-on): it stays on its account while that
// account can serve it and moves when it cannot. Each move still strips the
// thought signatures the earlier accounts produced, as the first one does.
//
// Set it to false to go back to upstream's single move.
const MoveAntigravityConversationsAgain = true

// pinsMovedAntigravity reports whether a conversation that has changed
// Antigravity account must stay on the account it moved to even when that
// account is unavailable.
func (s *SessionAffinitySelector) pinsMovedAntigravity() bool {
	return s == nil || !s.antigravityRepeatFailover
}
