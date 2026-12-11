package quota

import (
	"testing"
	"time"
)

func TestAMoveGoesToTheNextAccountThatCanTakeIt(t *testing.T) {
	f := newHoldFixture(t)
	f.usage(40, 40)
	other := func(weeklyUsed float64) {
		s := snapshot("other", []Window{weekly(weeklyUsed, "2026-12-15T07:00:00Z")})
		s.CheckedAt, s.UsageAt = f.now(), f.now()
		f.tracker.Put(s)
	}
	only, elsewhere := f.only.EnsureIndex(), f.other.EnsureIndex()
	target := func(model, from string) (string, string) {
		return f.tracker.MoveTarget("claude", model, from, f.now())
	}

	// Before the other account has been read nothing is known against it.
	if to, fixed := target(testOpus, only); to != elsewhere || fixed != "" {
		t.Fatalf("unread account: to=%q fixed=%q", to, fixed)
	}
	other(10)
	if to, fixed := target(testOpus+"(high)", only); to != elsewhere || fixed != "" {
		t.Fatalf("a model both serve: to=%q fixed=%q", to, fixed)
	}
	// The model only one account has cannot leave it.
	if to, fixed := target(testMythos, only); to != "" || fixed != FixedOnlyAccount {
		t.Fatalf("a model one account serves: to=%q fixed=%q", to, fixed)
	}
	// A model the registry does not list is routed by provider, so every
	// account is taken to serve it.
	if to, fixed := target("a-name-nobody-registered", only); to != elsewhere || fixed != "" {
		t.Fatalf("unlisted model: to=%q fixed=%q", to, fixed)
	}

	// Inside its ordinary reserve the other account still takes a move...
	other(99)
	if to, fixed := target(testOpus, only); to != elsewhere || fixed != "" {
		t.Fatalf("near its limit: to=%q fixed=%q", to, fixed)
	}
	// ...used up, it does not...
	other(100)
	if to, fixed := target(testOpus, only); to != "" || fixed != FixedNoRoom {
		t.Fatalf("used up: to=%q fixed=%q", to, fixed)
	}
	// ...and neither does an account keeping what it has left for work only
	// it can serve.
	f.usage(92, 40)
	f.finish(testMythos, "mythos-thread", 1000)
	if to, fixed := target(testOpus, elsewhere); to != "" || fixed != FixedNoRoom {
		t.Fatalf("onto a held account: to=%q fixed=%q", to, fixed)
	}
	f.advance(holdLiveFor + time.Minute)
	f.usage(92, 40)
	if to, fixed := target(testOpus, elsewhere); to != only || fixed != "" {
		t.Fatalf("once the hold lapsed: to=%q fixed=%q", to, fixed)
	}

	// A paused account is nowhere to go.
	other(10)
	f.other.Disabled = true
	if to, fixed := target(testOpus, only); to != "" || fixed != FixedOnlyAccount {
		t.Fatalf("other account paused: to=%q fixed=%q", to, fixed)
	}
}
