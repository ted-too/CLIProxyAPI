package quota

import (
	"testing"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestWorkGoesWhereQuotaWouldBeLeft(t *testing.T) {
	tracker := NewTracker()
	clock := testNow
	tracker.now = func() time.Time { return clock }
	// "soon" loses its unused quota in two days, "later" in five.
	read := func(soon, later float64, resets ...BankedReset) {
		for _, account := range []Snapshot{
			snapshot("soon", []Window{weekly(soon, "2026-12-12T14:00:00Z")}, resets...),
			snapshot("later", []Window{weekly(later, "2026-12-15T14:00:00Z")}),
		} {
			account.CheckedAt, account.UsageAt = clock, clock
			tracker.Put(account)
		}
	}
	order := func() []RankedAccount { return tracker.CachedReport("", clock).Routing[0].Order }
	basis := func(id string) string {
		return tracker.ResetOutlook(&coreauth.Auth{ID: id, Provider: "claude"}, "m", clock).Basis
	}

	// With nothing known about pace the earliest reset is served first.
	read(40, 10)
	clock = clock.Add(30 * time.Minute)
	read(42, 10)
	if got := order(); got[0].AuthIndex != "idx-soon" || got[0].Basis != coreauth.ResetBasisWindowReset {
		t.Fatalf("before any pace is known: %+v", got)
	}

	// Three hours on, "soon" has been filling at five percent an hour: with
	// 45 hours to go that uses it up many times over. It needs no more work,
	// so the next session goes to the account that would be left with quota.
	clock = clock.Add(150 * time.Minute)
	read(55, 10.5)
	if got := order(); got[0].AuthIndex != "idx-later" || got[0].Basis != coreauth.ResetBasisWindowReset ||
		got[1].AuthIndex != "idx-soon" || got[1].Basis != coreauth.ResetBasisOnPace || got[1].Blocked {
		t.Fatalf("one account on pace: %+v", got)
	}
	view, _ := tracker.view(nil, "soon", clock)
	if w, _ := view.window("seven_day"); w.PacePercentPerHour == nil || *w.PacePercentPerHour != 5 || w.HeadingPercent == nil || *w.HeadingPercent != 280 {
		t.Fatalf("pace and heading of the busy window: %+v", w)
	}

	// Once both are on pace the one that is less over takes the session.
	clock = clock.Add(3 * time.Hour)
	read(58, 70)
	if got := order(); got[0].AuthIndex != "idx-soon" || got[0].Basis != coreauth.ResetBasisOnPace || got[1].Basis != coreauth.ResetBasisOnPace {
		t.Fatalf("both on pace: %+v", got)
	}

	// A banked reset about to lapse is drained whatever the pace: what it
	// would refill is lost otherwise.
	lapsing := BankedReset{ID: "banked", Clears: []string{"seven_day"}, Count: 1, Usable: true, ExpiresAt: at("2026-12-11T02:00:00Z")}
	read(58, 70, lapsing)
	if got := basis("soon"); got != coreauth.ResetBasisBankedExpiry {
		t.Fatalf("on pace with a banked reset lapsing: basis %q", got)
	}

	// A day and more of standing still, and the account is behind again.
	read(58, 70)
	clock = clock.Add(26 * time.Hour)
	read(58, 99)
	if got := basis("soon"); got != coreauth.ResetBasisWindowReset {
		t.Fatalf("after a day idle: basis %q", got)
	}
}

func TestARedeemedResetDoesNotHideHowFastAWindowFills(t *testing.T) {
	tracker := NewTracker()
	clock := testNow
	tracker.now = func() time.Time { return clock }
	read := func(used float64) {
		account := snapshot("one", []Window{weekly(used, "2026-12-15T14:00:00Z")})
		account.CheckedAt, account.UsageAt = clock, clock
		tracker.Put(account)
	}
	// The week fills from 14% to 60% in twenty hours. A live estimate of
	// 40.4% is put right to 40% on the way, which gives nothing back.
	read(14)
	clock = clock.Add(10 * time.Hour)
	read(40.4)
	clock = clock.Add(5 * time.Minute)
	read(40)
	clock = clock.Add(10*time.Hour - 5*time.Minute)
	read(60)
	// The owner redeems a banked reset: usage falls to 10% and the week
	// still ends when it did. Four hours on it stands at 17%.
	clock = clock.Add(3 * time.Minute)
	read(10)
	clock = clock.Add(4*time.Hour - 3*time.Minute)
	read(17)

	// Over the day it filled by 46 points and then 7 more, not by the 3
	// between the readings a day apart: it is still on pace to run out.
	view, _ := tracker.view(nil, "one", clock)
	w, _ := view.window("seven_day")
	if w.PacePercentPerHour == nil || *w.PacePercentPerHour != 2.208 || w.HeadingPercent == nil || *w.HeadingPercent < 100 {
		t.Fatalf("pace %v heading %v after a redeemed reset", w.PacePercentPerHour, w.HeadingPercent)
	}
}
