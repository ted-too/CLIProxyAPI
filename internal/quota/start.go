package quota

import (
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// A long limit starts counting down at its first use. Until then nothing is
// lost by a set time, so an account that has never been used, or whose week
// has just rolled over, ranks behind every account with a deadline and can
// sit untouched for days. Each of those days puts its next reset a day
// further off.
//
// So one new session is sent to such an account to start the clock. The
// selector says when it has sent one (NoteClockStart), and from then the
// window counts as starting: the account is ranked as usual again, and the
// provider's next report shows the clock. If it still shows none after
// clockStartGrace, the session did not count against the limit and another
// one is sent.
//
// Session windows are left out: they refill within hours on their own.
const clockStartGrace = 15 * time.Minute

// NoteClockStart implements auth.ClockStarter.
func (t *Tracker) NoteClockStart(auth *coreauth.Auth, limitID string, now time.Time) {
	if t == nil || auth == nil || limitID == "" {
		return
	}
	t.mu.Lock()
	t.clockSent[auth.ID+"|"+limitID] = now
	t.mu.Unlock()
	log.Infof("quota: a new session goes to auth=%s to start the clock of its %s", auth.EnsureIndex(), limitID)
}

// startingLocked reports whether a session was sent to start the window's
// clock recently enough that the provider may not have shown it yet.
// Callers hold t.mu.
func (t *Tracker) startingLocked(authID string, w Window, now time.Time) bool {
	key := authID + "|" + w.ID
	sent, ok := t.clockSent[key]
	if !ok {
		return false
	}
	if w.ResetsAt != nil || now.Sub(sent) > clockStartGrace {
		delete(t.clockSent, key)
		return false
	}
	return true
}
