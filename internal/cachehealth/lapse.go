package cachehealth

import (
	"sort"
	"time"
)

// Routing keeps a conversation on its account for as long as the session
// affinity setting says, which is one length for every provider and model.
// A conversation whose cache is known to have gone sooner than that gains
// nothing from the rest of the wait: it would send its whole prompt
// uncached wherever it went. So it is let go as soon as its cache has
// lapsed, and its next request is routed like a new conversation's, to the
// account that should take work now. That may well be the account it was
// on; nothing steers it away.
//
// Only a known lifetime frees a conversation. Where nothing is known the
// session affinity setting decides, as before.

// lapseInterval is how often quiet conversations are checked.
const lapseInterval = 30 * time.Second

// OnLapse sets what drops a conversation's binding to its credential. It
// is called with no lock held.
func (t *Tracker) OnLapse(drop func(sessionID string)) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.dropBinding = drop
	t.mu.Unlock()
}

// ReleaseLapsed lets go every conversation whose cache has lapsed since its
// last request, once per pause, and returns them. It runs every
// lapseInterval once the tracker is started.
func (t *Tracker) ReleaseLapsed(now time.Time) []string {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	drop := t.dropBinding
	var lapsed []string
	if drop != nil {
		for id, s := range t.sessions {
			if t.lapsedLocked(s, now) {
				s.FreedAt = now
				t.dirtySessions = true
				lapsed = append(lapsed, id)
			}
		}
	}
	t.mu.Unlock()
	sort.Strings(lapsed)
	for _, id := range lapsed {
		drop(id)
	}
	return lapsed
}

// lapsedLocked reports whether a conversation's cache is known to be gone
// and it has not been let go since its last request. Callers hold t.mu.
func (t *Tracker) lapsedLocked(s *session, now time.Time) bool {
	if s == nil || !s.FreedAt.Before(s.LastAt) {
		return false
	}
	anyKnown := false
	for model, st := range s.Models {
		// A prompt too small to be cached holds the conversation nowhere.
		if st == nil || st.LastInput < minCacheableTokens {
			continue
		}
		window, known := t.windowLocked(s.Provider, model, st)
		if now.Sub(st.LastAt) <= window {
			return false
		}
		anyKnown = anyKnown || known
	}
	return anyKnown
}

// cacheSecondsLocked is the known cache lifetime of the model that carries
// a conversation, in seconds; 0 when it is not known. Callers hold t.mu.
func (t *Tracker) cacheSecondsLocked(provider, model string, st *stream) int64 {
	window, known := t.windowLocked(provider, model, st)
	if !known {
		return 0
	}
	return int64(window / time.Second)
}
