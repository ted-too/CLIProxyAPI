package quota

import (
	"math"
	"sort"
	"time"
)

// Sending every new session to the account whose quota is lost soonest is
// right while that account would otherwise end its week with quota left.
// It stops being right once the work already on the account will use the
// quota up by itself: every session added after that only brings the day it
// runs dry forward, and then its conversations all have to move at once,
// while another account sits on quota it will lose.
//
// So each long window is given a heading: where its usage will stand at its
// reset if it goes on filling as it did over the last day. A window heading
// past 100% is on pace: it needs no more work. New sessions go to the
// accounts that are not on pace, earliest reset first, and only when every
// account is on pace to the one that is least over.
//
// The pace is the window's own readings, a day apart. A day evens out the
// hours someone is asleep, which a shorter span would read as an account
// falling behind every night and racing ahead every afternoon. It counts
// what the provider counted, so use outside the proxy is in it, and it needs
// no plan size: every account is steered by its own percent.
//
// A banked reset redeemed inside the span takes usage back down while the
// window's reset time stays where it was. What was given back was still
// used, so the pace counts it: the readings a day apart would otherwise say
// a window that filled by half had hardly moved.
const (
	// paceHorizon is the span the pace is measured over.
	paceHorizon = 24 * time.Hour
	// paceMinSpan is the shortest span a pace is trusted over, for a window
	// that started, or was first read, less than paceHorizon ago.
	paceMinSpan = time.Hour
	// samePeriodSlack is how far two readings' reset times may differ and
	// still belong to one period of a window.
	samePeriodSlack = 2 * time.Minute
	// refillSlack is how far a reading may fall below the one before it, in
	// percent, and still be the same usage read again: a live estimate put
	// right by the provider's own figure. A larger fall inside one period is
	// usage given back.
	refillSlack = 1.0
)

// dayPaceLocked returns how fast a window has been filling, in percent per
// hour, over the last paceHorizon of its current period. known is false when
// the window has not been watched long enough to say. Callers hold t.mu.
func (t *Tracker) dayPaceLocked(authID string, w Window, now time.Time) (perHour float64, known bool) {
	if w.ResetsAt == nil || !w.ResetsAt.After(now) {
		return 0, false
	}
	reset := w.ResetsAt.Truncate(time.Minute).Unix()
	target := now.Add(-paceHorizon).Unix()
	// This period's readings up to now, oldest first.
	var period []HistoryPoint
	for day := now.Add(-paceHorizon - 24*time.Hour); !day.After(now.Add(24 * time.Hour)); day = day.Add(24 * time.Hour) {
		for _, p := range t.history[historyDate(day)][authID][w.ID] {
			if p.T > now.Unix() || p.Reset == 0 || math.Abs(float64(p.Reset-reset)) > samePeriodSlack.Seconds() {
				continue
			}
			period = append(period, p)
		}
	}
	if len(period) == 0 {
		return 0, false
	}
	sort.SliceStable(period, func(i, j int) bool { return period[i].T < period[j].T })
	// The reading that stood at the start of the span, else the earliest one
	// of this period inside it.
	start, span := 0, paceHorizon
	for i := range period {
		if period[i].T <= target {
			start = i
		}
	}
	if period[start].T > target {
		span = now.Sub(time.Unix(period[start].T, 0))
		if span < paceMinSpan {
			return 0, false
		}
	}
	// How far usage rose since then, with what was given back on the way.
	filled := w.UsedPercent - period[start].Used
	last := period[start].Used
	for _, p := range append(period[start+1:], HistoryPoint{Used: w.UsedPercent}) {
		if p.Used < last-refillSlack {
			filled += last - p.Used
		}
		last = p.Used
	}
	return math.Max(0, filled) / span.Hours(), true
}

// headingFor returns where a window's usage will stand when what is left of
// it is lost, if it keeps its pace, in percent. That is at its reset, or
// when the account ends if that comes first. It can pass 100: that window
// runs dry first.
func headingFor(w Window, perHour float64, until, now time.Time) float64 {
	return w.UsedPercent + perHour*until.Sub(now).Hours()
}
