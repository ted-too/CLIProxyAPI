package quota

import (
	"math"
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
const (
	// paceHorizon is the span the pace is measured over.
	paceHorizon = 24 * time.Hour
	// paceMinSpan is the shortest span a pace is trusted over, for a window
	// that started, or was first read, less than paceHorizon ago.
	paceMinSpan = time.Hour
	// samePeriodSlack is how far two readings' reset times may differ and
	// still belong to one period of a window.
	samePeriodSlack = 2 * time.Minute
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
	// The reading that stood at the start of the span, else the earliest one
	// of this period inside it.
	var before, first *HistoryPoint
	for day := now.Add(-paceHorizon - 24*time.Hour); !day.After(now.Add(24 * time.Hour)); day = day.Add(24 * time.Hour) {
		points := t.history[historyDate(day)][authID][w.ID]
		for i := range points {
			p := &points[i]
			if p.T > now.Unix() || p.Reset == 0 || math.Abs(float64(p.Reset-reset)) > samePeriodSlack.Seconds() {
				continue
			}
			switch {
			case p.T <= target && (before == nil || p.T > before.T):
				before = p
			case p.T > target && (first == nil || p.T < first.T):
				first = p
			}
		}
	}
	from, span := before, paceHorizon
	if from == nil {
		if first == nil {
			return 0, false
		}
		from, span = first, now.Sub(time.Unix(first.T, 0))
		if span < paceMinSpan {
			return 0, false
		}
	}
	return math.Max(0, w.UsedPercent-from.Used) / span.Hours(), true
}

// headingFor returns where a window's usage will stand when what is left of
// it is lost, if it keeps its pace, in percent. That is at its reset, or
// when the account ends if that comes first. It can pass 100: that window
// runs dry first.
func headingFor(w Window, perHour float64, until, now time.Time) float64 {
	return w.UsedPercent + perHour*until.Sub(now).Hours()
}
