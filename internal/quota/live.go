package quota

import (
	"math"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const (
	// liveReadInterval replaces DefaultInterval while a provider is reporting
	// usage on ordinary responses: only banked resets still need a full read.
	liveReadInterval = 30 * time.Minute
	// reserveMinutes is how much work, at the account's recent pace, a window
	// must still have room for before the account takes a new session.
	reserveMinutes = 20.0
	// minReservePercent and maxReservePercent bound a session window's reserve.
	minReservePercent = 5.0
	maxReservePercent = 50.0
	// A long window holds far more work per percent, so its bounds are tighter.
	minLongReservePercent = 2.0
	maxLongReservePercent = 10.0
	// burnHalfLife is how quickly a measured pace fades once the account idles.
	burnHalfLife = 6 * time.Hour
	// minSampleGap is the shortest span a pace is measured over.
	minSampleGap = time.Minute
)

// burnState measures how fast one window fills. The pace stands in for plan
// size: the same work fills a small plan's window faster, so its reserve
// grows without the proxy knowing what the plan is called.
type burnState struct {
	at       time.Time
	used     float64
	resetsAt time.Time
	// edge is true once at/used mark a moment the reading rose.
	edge   bool
	rate   float64
	rateAt time.Time
}

// observe feeds one usage reading. A pace is only measured between two
// rises: providers may report whole percents, so a reading says "at least
// this much", and the first rise marks where a step began. Measuring from an
// arbitrary earlier sample would turn every step into a burst.
func (b *burnState) observe(at time.Time, used float64, resetsAt *time.Time) {
	period := time.Time{}
	if resetsAt != nil {
		period = resetsAt.Truncate(time.Minute)
	}
	if b.at.IsZero() || !period.Equal(b.resetsAt) || used < b.used {
		// First sample, or the window rolled over: restart the measurement
		// but keep the learned pace.
		b.at, b.used, b.resetsAt, b.edge = at, used, period, false
		return
	}
	gap := at.Sub(b.at)
	if used == b.used || gap < minSampleGap {
		return
	}
	if b.edge {
		pace := (used - b.used) / gap.Minutes()
		if current := b.paceAt(at); pace < current {
			pace = current
		}
		b.rate, b.rateAt = pace, at
	}
	b.at, b.used, b.edge = at, used, true
}

func (b *burnState) paceAt(now time.Time) float64 {
	if b == nil || b.rate <= 0 || b.rateAt.IsZero() {
		return 0
	}
	elapsed := now.Sub(b.rateAt)
	if elapsed <= 0 {
		return b.rate
	}
	return b.rate * math.Pow(0.5, float64(elapsed)/float64(burnHalfLife))
}

// reserveFloor is the smallest reserve a window of the given kind keeps.
func reserveFloor(kind string) float64 {
	if kind == KindSession {
		return minReservePercent
	}
	return minLongReservePercent
}

// reserveFor sizes a window's reserve from its pace, in percent per minute.
// left is how many minutes the window has until it resets: nothing needs
// keeping for work that will happen after the refill, so the reserve shrinks
// to nothing as the reset arrives.
func reserveFor(kind string, pace, left float64) float64 {
	ceiling := maxLongReservePercent
	if kind == KindSession {
		ceiling = maxReservePercent
	}
	minutes := math.Min(reserveMinutes, math.Max(0, left))
	return math.Min(ceiling, math.Max(reserveFloor(kind)*minutes/reserveMinutes, pace*minutes))
}

// minutesLeft is how long a window has until it resets; without a reset
// time, for ever.
func minutesLeft(w Window, now time.Time) float64 {
	if w.ResetsAt == nil {
		return math.Inf(1)
	}
	return w.ResetsAt.Sub(now).Minutes()
}

// view returns the credential's snapshot as routing and reports should see
// it: usage overlaid with the provider's latest live report when there is
// one, and each window annotated with its measured pace and reserve.
func (t *Tracker) view(auth *coreauth.Auth, authID string, now time.Time) (Snapshot, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	snapshot, ok := t.snapshots[authID]
	if !ok {
		return Snapshot{}, false
	}
	if auth != nil {
		if observer, okObserver := t.sources[providerKey(auth)].(LiveObserver); okObserver {
			if live, at := observer.Observe(auth); len(live) > 0 && at.After(snapshot.UsageAt) && at.After(snapshot.CheckedAt) {
				snapshot = overlay(snapshot, live, at)
				t.snapshots[authID] = snapshot
				t.recordLocked(snapshot)
			}
		}
		t.learnScopesLocked(auth, snapshot)
	}
	windows := make([]Window, len(snapshot.Windows))
	copy(windows, snapshot.Windows)
	held := t.heldWorkLocked(authID, now)
	snapshot.EndsAt, snapshot.EndsSet = t.endLocked(authID)
	if cost, set := t.costs[authID]; set {
		snapshot.MonthlyCost = &cost
	}
	if read, known := t.subscriptions[authID]; known && !read.Subscription.empty() {
		subscription := read.Subscription
		snapshot.Subscription = &subscription
	}
	for i := range windows {
		w := &windows[i]
		w.AlsoModels = t.alsoModelsLocked(authID, *w)
		w.Starting = t.startingLocked(authID, *w, now)
		key := authID + "|" + w.ID
		state := t.burn[key]
		if state == nil {
			state = &burnState{}
			t.burn[key] = state
		}
		if !snapshot.UsageAt.IsZero() {
			state.observe(snapshot.UsageAt, w.UsedPercent, w.ResetsAt)
		}
		pace := state.paceAt(now)
		if borrowPaceAcrossAccounts {
			if borrowed, from := t.borrowedPaceLocked(snapshot, w.ID, now); borrowed > pace {
				pace = borrowed
				w.PaceFrom = from
			}
		}
		w.BurnPercentPerMinute = math.Round(pace*10000) / 10000
		left := minutesLeft(*w, now)
		w.ReservePercent = math.Round(reserveFor(w.Kind, pace, left)*10) / 10
		w.Hold = held.holdOn(*w, pace, left)
		if w.Kind != KindSession {
			if perHour, known := t.dayPaceLocked(authID, *w, now); known {
				heading := math.Round(headingFor(*w, perHour, *lostAt(*w, snapshot.EndsAt, now), now)*10) / 10
				perHour = math.Round(perHour*1000) / 1000
				w.PacePercentPerHour, w.HeadingPercent = &perHour, &heading
			}
		}
	}
	snapshot.Windows = windows
	snapshot.Size = t.sizeLocked(authID)
	_, snapshot.SizeSet = t.sizes[authID]
	snapshot.Measured = t.measuredLocked(authID)
	return snapshot, true
}

// borrowPaceAcrossAccounts lets an account size its reserve from the pace
// measured on another account of the same provider, scaled by the plan sizes
// the owner set. The pace of work follows the person, not the account: an
// account that is new or has been idle would otherwise fall back to the fixed
// floor, which is little room on a small plan. It rests on the plan sizes
// being right, so it only applies between accounts the owner has sized; set
// this to false to go back to each account's own pace only.
const borrowPaceAcrossAccounts = true

// borrowedPaceLocked returns the fastest pace measured for the same window on
// another credential of the same provider, converted to this credential's
// scale, and that credential's auth index. Work that fills 1% of a 10x plan
// fills 2% of a 5x plan. Callers hold t.mu.
func (t *Tracker) borrowedPaceLocked(self Snapshot, windowID string, now time.Time) (float64, string) {
	// Only between accounts the owner has sized: an unsized account's default
	// of 1 is not a claim that it is as big as its neighbour.
	size, sized := t.sizes[self.AuthID]
	if !sized {
		return 0, ""
	}
	best, from := 0.0, ""
	for otherID, other := range t.snapshots {
		otherSize, otherSized := t.sizes[otherID]
		if otherID == self.AuthID || other.Provider != self.Provider || !otherSized {
			continue
		}
		state := t.burn[otherID+"|"+windowID]
		if state == nil {
			continue
		}
		if scaled := state.paceAt(now) * otherSize / size; scaled > best {
			best, from = scaled, other.AuthIndex
		}
	}
	return best, from
}

// overlay applies a live usage report to a snapshot. Known windows take the
// newer numbers. A window the full read did not list is added when it covers
// every model; a scoped one is skipped because the live report does not say
// which models it covers.
func overlay(snapshot Snapshot, live []Window, at time.Time) Snapshot {
	windows := make([]Window, len(snapshot.Windows))
	copy(windows, snapshot.Windows)
	for _, observed := range live {
		found := false
		for i := range windows {
			if windows[i].ID == observed.ID {
				// A live report may be rounded down to a whole percent. Inside the
				// same window, a figure under one percent lower than a finer
				// reading is that rounding, not usage going down.
				rounding := windows[i].UsedPercent-observed.UsedPercent > 0 && windows[i].UsedPercent-observed.UsedPercent < 1 &&
					(observed.ResetsAt == nil || (windows[i].ResetsAt != nil && windows[i].ResetsAt.Truncate(time.Minute).Equal(observed.ResetsAt.Truncate(time.Minute))))
				if !rounding {
					windows[i].UsedPercent = observed.UsedPercent
				}
				if observed.ResetsAt != nil {
					windows[i].ResetsAt = observed.ResetsAt
				}
				found = true
				break
			}
		}
		if !found && observed.Label != "" {
			windows = append(windows, observed)
		}
	}
	snapshot.Windows = windows
	snapshot.UsageAt = at
	return snapshot
}

// liveRecently reports whether the provider has reported this credential's
// usage on an ordinary response within DefaultInterval.
func (t *Tracker) liveRecently(auth *coreauth.Auth, now time.Time) bool {
	observer, ok := t.sources[providerKey(auth)].(LiveObserver)
	if !ok {
		return false
	}
	_, at := observer.Observe(auth)
	return !at.IsZero() && now.Sub(at) <= DefaultInterval
}
