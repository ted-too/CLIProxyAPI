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

// startableOutlooks is told when a session is sent to start a clock, and
// from then reports the credential as having nothing at stake.
type startableOutlooks struct {
	*fakeOutlooks
	started []string
}

func (s *startableOutlooks) NoteClockStart(auth *Auth, limitID string, _ time.Time) {
	s.started = append(s.started, auth.ID+"/"+limitID)
	s.set(auth.ID, ResetOutlook{Known: true, Basis: ResetBasisNoDeadline})
}

func TestSoonestResetSelectorStartsAnIdleClockWithOneSession(t *testing.T) {
	source := &startableOutlooks{fakeOutlooks: &fakeOutlooks{outlooks: map[string]ResetOutlook{
		"a": dated(10 * time.Hour),
		"b": {Known: true, Basis: ResetBasisUnstarted, BasisID: "weekly"},
		"c": {Known: true, Blocked: true, Basis: ResetBasisExhausted},
	}}}
	selector := &SoonestResetSelector{Source: source}
	auths := soonestTestAuths("a", "b", "c")
	// The idle clock comes before the deadline, and the source is told.
	if got := pickID(t, selector, cliproxyexecutor.Options{}, auths); got != "b" {
		t.Fatalf("pick = %q, want b", got)
	}
	if len(source.started) != 1 || source.started[0] != "b/weekly" {
		t.Fatalf("source told %v", source.started)
	}
	// The next session is ranked as usual.
	if got := pickID(t, selector, cliproxyexecutor.Options{}, auths); got != "a" {
		t.Fatalf("second pick = %q, want a", got)
	}
	if len(source.started) != 1 {
		t.Fatalf("a second session was sent to start the clock: %v", source.started)
	}
}

func TestSoonestResetSelectorServesAccountsOnPaceAfterTheRest(t *testing.T) {
	onPace := func(strain float64, in time.Duration) ResetOutlook {
		return ResetOutlook{Known: true, Deadline: time.Now().Add(in), Basis: ResetBasisOnPace, Strain: strain}
	}
	source := &fakeOutlooks{outlooks: map[string]ResetOutlook{
		"a": onPace(1.5, time.Hour),
		"b": dated(90 * time.Hour),
		"c": onPace(1.2, 50*time.Hour),
		"d": {Known: true, Basis: ResetBasisNoDeadline},
		"e": {Known: true, Blocked: true, Basis: ResetBasisNearLimit},
	}}
	selector := &SoonestResetSelector{Source: source}
	// The account that would be left with quota comes first, however much
	// sooner another one resets, then one with nothing at stake.
	if got := pickID(t, selector, cliproxyexecutor.Options{}, soonestTestAuths("a", "b", "c", "d", "e")); got != "b" {
		t.Fatalf("pick = %q, want b", got)
	}
	if got := pickID(t, selector, cliproxyexecutor.Options{}, soonestTestAuths("a", "c", "d", "e")); got != "d" {
		t.Fatalf("pick without b = %q, want d", got)
	}
	// Among accounts already on pace, the one least over, and all of them
	// before an account inside its reserve.
	if got := pickID(t, selector, cliproxyexecutor.Options{}, soonestTestAuths("a", "c", "e")); got != "c" {
		t.Fatalf("pick among accounts on pace = %q, want c", got)
	}
}

type fakeHistory map[string]string

func (f fakeHistory) LastCredential(sessionID string, _ time.Time) (string, bool) {
	authID, ok := f[sessionID]
	return authID, ok
}

func (f fakeHistory) ReleasedFrom(sessionID string) (string, bool) {
	authID, ok := f["released:"+sessionID]
	return authID, ok
}

func TestSoonestResetSelectorReturnsSessionToItsCredential(t *testing.T) {
	source := &fakeOutlooks{outlooks: map[string]ResetOutlook{"a": dated(10 * time.Hour), "b": dated(90 * time.Hour)}}
	session := func(id string) cliproxyexecutor.Options {
		headers := http.Header{}
		headers.Set("X-Session-ID", id)
		return cliproxyexecutor.Options{Headers: headers, Metadata: map[string]any{}}
	}
	auths := soonestTestAuths("a", "b")

	// Learn how the session is named, exactly as the usage records name it.
	probe := &probeHistory{}
	pickID(t, &SoonestResetSelector{Source: source, History: probe}, session("s1"), auths)
	if probe.seen == "" {
		t.Fatal("history was not asked about the session")
	}

	selector := &SoonestResetSelector{Source: source, History: fakeHistory{probe.seen: "b"}}
	// "a" ranks first, but this session's cache is on "b".
	if got := pickID(t, selector, session("s1"), auths); got != "b" {
		t.Fatalf("pick = %q, want b", got)
	}
	// Other sessions and requests without a session are ranked as usual.
	if got := pickID(t, selector, session("s2"), auths); got != "a" {
		t.Fatalf("unknown session pick = %q, want a", got)
	}
	if got := pickID(t, selector, cliproxyexecutor.Options{}, auths); got != "a" {
		t.Fatalf("no-session pick = %q, want a", got)
	}
	// Near its session limit the account still keeps its own conversation...
	source.set("b", ResetOutlook{Known: true, Blocked: true, Basis: ResetBasisNearLimit})
	if got := pickID(t, selector, session("s1"), auths); got != "b" {
		t.Fatalf("near-limit pick = %q, want b", got)
	}
	// ...but not once it is used up.
	source.set("b", ResetOutlook{Known: true, Blocked: true, Basis: ResetBasisExhausted})
	if got := pickID(t, selector, session("s1"), auths); got != "a" {
		t.Fatalf("exhausted pick = %q, want a", got)
	}
	// Nor while it keeps what it has left for work only it can serve.
	source.set("b", ResetOutlook{Known: true, Blocked: true, Basis: ResetBasisHeld})
	if got := pickID(t, selector, session("s1"), auths); got != "a" {
		t.Fatalf("held pick = %q, want a", got)
	}
	// A credential that is no longer a candidate is ignored.
	gone := &SoonestResetSelector{Source: source, History: fakeHistory{probe.seen: "removed"}}
	if got := pickID(t, gone, session("s1"), auths); got != "a" {
		t.Fatalf("missing-credential pick = %q, want a", got)
	}

	// A conversation its owner moved off the first credential in line goes
	// to another one, not back where it was...
	source.set("b", dated(90*time.Hour))
	moved := &SoonestResetSelector{Source: source, History: fakeHistory{"released:" + probe.seen: "a"}}
	if got := pickID(t, moved, session("s1"), auths); got != "b" {
		t.Fatalf("pick after a move off a = %q, want b", got)
	}
	// ...other conversations are ranked as usual...
	if got := pickID(t, moved, session("s2"), auths); got != "a" {
		t.Fatalf("another session after s1 moved = %q, want a", got)
	}
	// ...and with nothing to give anywhere else it stays where it was.
	source.set("b", ResetOutlook{Known: true, Blocked: true, Basis: ResetBasisExhausted})
	if got := pickID(t, moved, session("s1"), auths); got != "a" {
		t.Fatalf("pick with no room elsewhere = %q, want a", got)
	}
}

type probeHistory struct{ seen string }

func (p *probeHistory) LastCredential(sessionID string, _ time.Time) (string, bool) {
	p.seen = sessionID
	return "", false
}

func (p *probeHistory) ReleasedFrom(string) (string, bool) { return "", false }

type modelOutlooks map[string]map[string]ResetOutlook

func (m modelOutlooks) ResetOutlook(auth *Auth, model string, _ time.Time) ResetOutlook {
	return m[model][auth.ID]
}

func TestSoonestResetSelectorUsesRequestedModelWhenRoutedByProvider(t *testing.T) {
	// The same accounts rank differently per model family.
	source := modelOutlooks{
		"":              {"a": dated(10 * time.Hour), "b": dated(90 * time.Hour)},
		"claude-sonnet": {"a": {Known: true, Blocked: true, Basis: ResetBasisExhausted}, "b": dated(90 * time.Hour)},
	}
	selector := &SoonestResetSelector{Source: source}
	auths := soonestTestAuths("a", "b")
	if got := pickID(t, selector, cliproxyexecutor.Options{}, auths); got != "a" {
		t.Fatalf("no model pick = %q, want a", got)
	}
	requested := cliproxyexecutor.Options{Metadata: map[string]any{cliproxyexecutor.RequestedModelMetadataKey: "claude-sonnet"}}
	if got := pickID(t, selector, requested, auths); got != "b" {
		t.Fatalf("requested-model pick = %q, want b", got)
	}
}

func TestSoonestResetSelectorPrefersNearLimitOverExhausted(t *testing.T) {
	source := &fakeOutlooks{outlooks: map[string]ResetOutlook{
		"a": {Known: true, Blocked: true, Basis: ResetBasisExhausted},
		"b": {Known: true, Blocked: true, Basis: ResetBasisNearLimit},
		"c": {Known: true, Blocked: true, Basis: ResetBasisExhausted},
	}}
	selector := &SoonestResetSelector{Source: source}
	auths := soonestTestAuths("a", "b", "c")
	for i := 0; i < 4; i++ {
		if got := pickID(t, selector, cliproxyexecutor.Options{}, auths); got != "b" {
			t.Fatalf("pick %d = %q, want b", i, got)
		}
	}
}

func TestSoonestResetSelectorKeepsAHeldShareForLast(t *testing.T) {
	held := ResetOutlook{Known: true, Blocked: true, Basis: ResetBasisHeld}
	source := &fakeOutlooks{outlooks: map[string]ResetOutlook{
		"a": held,
		"b": {Known: true, Blocked: true, Basis: ResetBasisNearLimit},
		"c": {Known: true, Blocked: true, Basis: ResetBasisExhausted},
	}}
	selector := &SoonestResetSelector{Source: source}
	auths := soonestTestAuths("a", "b", "c")
	// A little room elsewhere beats the held share, and so does an account
	// only read as exhausted: the provider gets the last word on that.
	if got := pickID(t, selector, cliproxyexecutor.Options{}, auths); got != "b" {
		t.Fatalf("pick = %q, want the near-limit account", got)
	}
	if got := pickID(t, selector, cliproxyexecutor.Options{}, soonestTestAuths("a", "c")); got != "c" {
		t.Fatalf("pick = %q, want the exhausted account tried first", got)
	}
	// With only held accounts left there is nobody to keep the share from:
	// the request is served, whether one account is left or several.
	source.set("c", held)
	if got := pickID(t, selector, cliproxyexecutor.Options{}, soonestTestAuths("a")); got != "a" {
		t.Fatalf("pick with one held account left = %q", got)
	}
	if got := pickID(t, selector, cliproxyexecutor.Options{}, soonestTestAuths("a", "c")); got != "a" && got != "c" {
		t.Fatalf("pick with only held accounts left = %q", got)
	}
}
