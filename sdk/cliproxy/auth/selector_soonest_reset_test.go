package auth

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

type fakeOutlooks struct {
	mu       sync.Mutex
	outlooks map[string]ResetOutlook
}

func (f *fakeOutlooks) ResetOutlook(auth *Auth, _ string, _ time.Time) ResetOutlook {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.outlooks[auth.ID]
}

func (f *fakeOutlooks) set(id string, outlook ResetOutlook) {
	f.mu.Lock()
	f.outlooks[id] = outlook
	f.mu.Unlock()
}

func soonestTestAuths(ids ...string) []*Auth {
	out := make([]*Auth, 0, len(ids))
	for _, id := range ids {
		out = append(out, &Auth{ID: id, Provider: "claude", Status: StatusActive})
	}
	return out
}

func dated(in time.Duration) ResetOutlook {
	return ResetOutlook{Known: true, Deadline: time.Now().Add(in), Basis: ResetBasisWindowReset}
}

func pickID(t *testing.T, selector Selector, opts cliproxyexecutor.Options, auths []*Auth) string {
	t.Helper()
	picked, errPick := selector.Pick(context.Background(), "claude", "", opts, auths)
	if errPick != nil || picked == nil {
		t.Fatalf("Pick() = %v, %v", picked, errPick)
	}
	return picked.ID
}

func TestSoonestResetSelectorPicksEarliestDeadline(t *testing.T) {
	source := &fakeOutlooks{outlooks: map[string]ResetOutlook{
		"a": dated(96 * time.Hour),
		"b": dated(20 * time.Hour),
		"c": dated(48 * time.Hour),
	}}
	selector := &SoonestResetSelector{Source: source}
	auths := soonestTestAuths("a", "b", "c")
	for i := 0; i < 3; i++ {
		if got := pickID(t, selector, cliproxyexecutor.Options{}, auths); got != "b" {
			t.Fatalf("pick %d = %q, want b", i, got)
		}
	}
	// A banked reset about to expire pulls its account to the front.
	source.set("a", ResetOutlook{Known: true, Deadline: time.Now().Add(8 * time.Hour), Basis: ResetBasisBankedExpiry})
	if got := pickID(t, selector, cliproxyexecutor.Options{}, auths); got != "a" {
		t.Fatalf("pick = %q, want a", got)
	}
}

func TestSoonestResetSelectorOrdersClasses(t *testing.T) {
	source := &fakeOutlooks{outlooks: map[string]ResetOutlook{
		"a": {Known: true, Blocked: true, Basis: ResetBasisExhausted},
		"b": {Known: true, Basis: ResetBasisNoDeadline},
		"c": dated(72 * time.Hour),
	}}
	selector := &SoonestResetSelector{Source: source}
	auths := soonestTestAuths("a", "b", "c")
	if got := pickID(t, selector, cliproxyexecutor.Options{}, auths); got != "c" {
		t.Fatalf("dated credential must win, got %q", got)
	}
	source.set("c", ResetOutlook{Known: true, Blocked: true, Basis: ResetBasisNearLimit})
	if got := pickID(t, selector, cliproxyexecutor.Options{}, auths); got != "b" {
		t.Fatalf("undated credential must beat blocked ones, got %q", got)
	}
	// Everything blocked: still pick one so the upstream answer decides.
	source.set("b", ResetOutlook{Known: true, Blocked: true, Basis: ResetBasisExhausted})
	if got := pickID(t, selector, cliproxyexecutor.Options{}, auths); got == "" {
		t.Fatal("no pick when all blocked")
	}
}

func TestSoonestResetSelectorRotatesWithoutData(t *testing.T) {
	auths := soonestTestAuths("a", "b")
	for name, selector := range map[string]*SoonestResetSelector{
		"no source":    {},
		"unknown data": {Source: &fakeOutlooks{outlooks: map[string]ResetOutlook{}}},
	} {
		seen := map[string]int{}
		for i := 0; i < 6; i++ {
			seen[pickID(t, selector, cliproxyexecutor.Options{}, auths)]++
		}
		if seen["a"] != 3 || seen["b"] != 3 {
			t.Fatalf("%s: picks %+v, want an even rotation", name, seen)
		}
	}
}

func TestSoonestResetSelectorKeepsBoundSessions(t *testing.T) {
	source := &fakeOutlooks{outlooks: map[string]ResetOutlook{"a": dated(20 * time.Hour), "b": dated(90 * time.Hour)}}
	selector := NewSessionAffinitySelectorWithConfig(SessionAffinityConfig{Fallback: &SoonestResetSelector{Source: source}, TTL: time.Hour})
	t.Cleanup(selector.Stop)
	auths := soonestTestAuths("a", "b")
	session := func(id string) cliproxyexecutor.Options {
		headers := http.Header{}
		headers.Set("X-Session-ID", id)
		return cliproxyexecutor.Options{Headers: headers, Metadata: map[string]any{}}
	}
	if got := pickID(t, selector, session("s1"), auths); got != "a" {
		t.Fatalf("first pick = %q, want a", got)
	}
	// The ranking flips, but the running session stays where its cache is.
	source.set("b", dated(2*time.Hour))
	for i := 0; i < 3; i++ {
		if got := pickID(t, selector, session("s1"), auths); got != "a" {
			t.Fatalf("bound session moved to %q", got)
		}
	}
	if got := pickID(t, selector, session("s2"), auths); got != "b" {
		t.Fatalf("new session = %q, want b", got)
	}
	if got := SelectorStrategyName(selector); got != "soonest-reset" {
		t.Fatalf("strategy name %q", got)
	}
}

func TestSelectorStrategyName(t *testing.T) {
	cases := map[string]Selector{
		"round-robin":          &RoundRobinSelector{},
		"fill-first":           &FillFirstSelector{},
		"weighted-round-robin": &WeightedRoundRobinSelector{},
		"soonest-reset":        &SoonestResetSelector{},
	}
	for want, selector := range cases {
		if got := SelectorStrategyName(selector); got != want {
			t.Fatalf("SelectorStrategyName(%T) = %q, want %q", selector, got, want)
		}
	}
	if got := SelectorStrategyName(nil); got != "round-robin" {
		t.Fatalf("nil selector = %q", got)
	}
}

func TestSoonestResetSelectorBreaksTiesOnNextDeadline(t *testing.T) {
	shared := time.Now().Add(8 * time.Hour)
	source := &fakeOutlooks{outlooks: map[string]ResetOutlook{
		"a": {Known: true, Deadline: shared, Secondary: shared.Add(120 * time.Hour)},
		"b": {Known: true, Deadline: shared, Secondary: shared.Add(80 * time.Hour)},
		"c": {Known: true, Deadline: shared},
	}}
	selector := &SoonestResetSelector{Source: source}
	if got := pickID(t, selector, cliproxyexecutor.Options{}, soonestTestAuths("a", "b", "c")); got != "b" {
		t.Fatalf("pick = %q, want b", got)
	}
}
