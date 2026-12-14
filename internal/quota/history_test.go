package quota

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

// reading stores one usage reading for an account as a full read would.
func reading(tracker *Tracker, id string, at time.Time, windows ...Window) {
	s := snapshot(id, windows)
	s.CheckedAt, s.UsageAt = at, at
	tracker.mu.Lock()
	tracker.snapshots[id] = s
	tracker.recordLocked(s)
	tracker.mu.Unlock()
}

func historyOf(t *testing.T, report HistoryReport, label, window string) []HistoryPoint {
	t.Helper()
	for _, account := range report.Accounts {
		if account.Label != label {
			continue
		}
		for _, w := range account.Windows {
			if w.ID == window {
				return w.Points
			}
		}
	}
	t.Fatalf("no history for %s/%s in %+v", label, window, report.Accounts)
	return nil
}

func TestHistoryRecordsOnlyChanges(t *testing.T) {
	tracker := NewTracker()
	tracker.now = func() time.Time { return testNow.Add(2 * time.Hour) }
	week := "2026-12-14T07:00:00Z"
	reading(tracker, "a", testNow, weekly(40, week), Window{ID: "3p-5h", Kind: KindSession, ResetsAt: at("2026-12-10T19:00:00Z")})
	// The same numbers again, and an unused window whose reset time moved.
	reading(tracker, "a", testNow.Add(5*time.Minute), weekly(40, week), Window{ID: "3p-5h", Kind: KindSession, ResetsAt: at("2026-12-10T19:05:00Z")})
	reading(tracker, "a", testNow.Add(10*time.Minute), weekly(41.5, week), Window{ID: "3p-5h", Kind: KindSession, ResetsAt: at("2026-12-10T19:10:00Z")})
	// The window rolling over is a change even though the number is the same.
	reading(tracker, "a", testNow.Add(20*time.Minute), weekly(41.5, "2026-12-21T07:00:00Z"), Window{ID: "3p-5h", Kind: KindSession})

	report := tracker.History(context.Background(), 2, tracker.now())
	points := historyOf(t, report, "a", "seven_day")
	if len(points) != 3 || points[0].Used != 40 || points[1].Used != 41.5 || points[1].T != testNow.Add(10*time.Minute).Unix() ||
		points[2].Reset != at("2026-12-21T07:00:00Z").Unix() {
		t.Fatalf("weekly points %+v", points)
	}
	if idle := historyOf(t, report, "a", "3p-5h"); len(idle) != 1 {
		t.Fatalf("an idle window must keep one point, got %+v", idle)
	}
	if window := report.Accounts[0].Windows; window[1].ID != "seven_day" || window[1].Kind != KindWeekly || window[1].Label == "" {
		t.Fatalf("window details %+v", window)
	}
}

func TestHistoryKeepsScoreOfFinishedWeeks(t *testing.T) {
	tracker := NewTracker()
	end := at("2026-12-10T16:00:00Z")
	tracker.now = func() time.Time { return end.Add(3 * time.Hour) }
	// A week read at 60% and then 72% before its reset, and the new week
	// after it. A session window is not scored: it refills within hours.
	reading(tracker, "a", testNow, weekly(60, "2026-12-10T16:00:00Z"), session(10, "2026-12-10T15:00:00Z"))
	reading(tracker, "a", testNow.Add(time.Hour), weekly(72, "2026-12-10T16:00:00Z"), session(40, "2026-12-10T15:00:00Z"))
	reading(tracker, "a", end.Add(time.Hour), weekly(3, "2026-12-17T16:00:00Z"), session(5, "2026-12-10T21:00:00Z"))
	reading(tracker, "a", end.Add(2*time.Hour), weekly(9, "2026-12-17T16:00:00Z"), session(20, "2026-12-10T21:00:00Z"))

	for _, w := range tracker.History(context.Background(), 2, tracker.now()).Accounts[0].Windows {
		switch {
		case w.ID == "five_hour" && len(w.Ended) != 0:
			t.Fatalf("a session window was scored: %+v", w.Ended)
		case w.ID == "seven_day" && (len(w.Ended) != 1 || w.Ended[0].T != end.Unix() || w.Ended[0].Used != 72):
			t.Fatalf("finished weeks %+v, want one that ended at 72%% used", w.Ended)
		}
	}
}

func TestHistorySurvivesARestart(t *testing.T) {
	if errConfigure := kvstore.ConfigureLocal(true, filepath.Join(t.TempDir(), "kv.db")); errConfigure != nil {
		t.Fatalf("configure kv: %v", errConfigure)
	}
	t.Cleanup(func() { _ = kvstore.ShutdownLocal() })
	ctx := context.Background()
	clock := testNow
	var clockMu sync.Mutex
	now := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return clock }
	week := "2026-12-14T07:00:00Z"

	first := NewTracker()
	first.now = now
	reading(first, "a", testNow.Add(-26*time.Hour), weekly(10, week))
	reading(first, "a", testNow, weekly(40, week))
	first.Flush(ctx)

	second := NewTracker()
	second.now = now
	second.Start(ctx)
	// The restored tracker knows the last reading, so repeating it adds nothing.
	reading(second, "a", testNow.Add(time.Minute), weekly(40, week))
	reading(second, "a", testNow.Add(2*time.Minute), weekly(42, week))
	report := second.History(ctx, 3, now())
	if !report.Persisted {
		t.Fatal("history must report the store as available")
	}
	points := historyOf(t, report, "a", "seven_day")
	if len(points) != 3 || points[0].Used != 10 || points[1].Used != 40 || points[2].Used != 42 {
		t.Fatalf("points across a restart %+v", points)
	}
	// A shorter span leaves the older day out.
	if points = historyOf(t, second.History(ctx, 1, now()), "a", "seven_day"); len(points) != 2 {
		t.Fatalf("one-day history %+v", points)
	}
}

func TestFinishedRequestsDriveReadsAndCachedReportDoesNot(t *testing.T) {
	source := &countingSource{done: make(chan struct{}, 16)}
	clock := testNow
	var clockMu sync.Mutex
	now := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return clock }
	advance := func(d time.Duration) { clockMu.Lock(); clock = clock.Add(d); clockMu.Unlock() }
	auth := &coreauth.Auth{ID: "claude-1", Provider: "claude"}
	tracker := NewTracker(source)
	tracker.now = now
	tracker.Bind(&fakeCreds{auths: []*coreauth.Auth{auth}}, nil)

	// A page that only shows what is known asks no provider, however often.
	for i := 0; i < 3; i++ {
		tracker.CachedReport("", now())
	}
	if source.count() != 0 {
		t.Fatalf("cached report caused %d reads", source.count())
	}

	// A finished request reads the account it used, then not again until due.
	tracker.HandleUsage(context.Background(), usage.Record{AuthID: "claude-1"})
	source.await(t)
	tracker.HandleUsage(context.Background(), usage.Record{AuthID: "claude-1"})
	tracker.HandleUsage(context.Background(), usage.Record{AuthID: "someone-else"})
	advance(DefaultInterval - time.Second)
	tracker.HandleUsage(context.Background(), usage.Record{AuthID: "claude-1"})
	if source.count() != 1 {
		t.Fatalf("reads inside the interval = %d", source.count())
	}
	advance(2 * time.Second)
	tracker.HandleUsage(context.Background(), usage.Record{AuthID: "claude-1"})
	source.await(t)
	if source.count() != 2 {
		t.Fatalf("reads after the interval = %d", source.count())
	}
	if points := historyOf(t, tracker.History(context.Background(), 1, now()), "claude-1", "seven_day"); len(points) != 1 {
		t.Fatalf("two identical reads must leave one point, got %+v", points)
	}
}

func quotaHost(t *testing.T, status int, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

const verifyRefusal = `{"error":{"code":403,"message":"Verify your account to continue.","status":"PERMISSION_DENIED","details":[
 {"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"VALIDATION_REQUIRED","metadata":{"validation_url":"%s"}}]}}`

func TestAntigravityTriesEachHostAndKeepsWhatAnswers(t *testing.T) {
	auth := &coreauth.Auth{ID: "ag", Provider: "antigravity", Metadata: map[string]any{"project_id": "proj-1"}}
	creds := &fakeCreds{}
	refused := quotaHost(t, 403, fmt.Sprintf(verifyRefusal, "https://accounts.google.com/v3/signin/continue?x=1"))
	partial := quotaHost(t, 200, `{"groups":[{"displayName":"Claude and GPT models","buckets":[{"bucketId":"3p-weekly","window":"weekly","remainingFraction":0.5}]}]}`)
	full := quotaHost(t, 200, `{"groups":[{"displayName":"Gemini Models","buckets":[{"bucketId":"gemini-weekly","window":"weekly","remainingFraction":0.25}]},
 {"displayName":"Claude and GPT models","buckets":[{"bucketId":"3p-weekly","window":"weekly","remainingFraction":0.9}]}]}`)
	never := quotaHost(t, 500, `{}`)

	// The first host refuses, the second knows only one allowance, the third
	// completes the picture; a host after that is not asked.
	windows, _, _, errFetch := AntigravitySource{Hosts: []string{refused, partial, full, never}}.Fetch(context.Background(), creds, auth, nil)
	if errFetch != nil {
		t.Fatalf("fetch: %v", errFetch)
	}
	if len(windows) != 2 || windows[0].ID != "3p-weekly" || windows[0].UsedPercent != 50 || windows[1].ID != "gemini-weekly" || windows[1].UsedPercent != 75 {
		t.Fatalf("windows %+v", windows)
	}

	// Every host refusing surfaces what the owner can do about it.
	_, _, _, errFetch = AntigravitySource{Hosts: []string{refused, refused}}.Fetch(context.Background(), creds, auth, nil)
	var action *ActionError
	if !errors.As(errFetch, &action) || action.Kind != ActionVerifyAccount || action.URL != "https://accounts.google.com/v3/signin/continue?x=1" || action.Message != "Verify your account to continue." {
		t.Fatalf("action error %#v (%v)", action, errFetch)
	}
	// A link that is not Google Accounts is never passed on.
	elsewhere := quotaHost(t, 403, fmt.Sprintf(verifyRefusal, "https://accounts.google.com.evil.example/continue"))
	_, _, _, errFetch = AntigravitySource{Hosts: []string{elsewhere}}.Fetch(context.Background(), creds, auth, nil)
	if !errors.As(errFetch, &action) || action.URL != "" {
		t.Fatalf("untrusted link kept: %#v", action)
	}

	// The tracker carries the fix into the snapshot and clears it once a read works.
	source := AntigravitySource{Hosts: []string{refused}}
	tracker := NewTracker(source)
	tracker.Bind(&fakeCreds{auths: []*coreauth.Auth{auth}}, nil)
	tracker.RefreshAll(context.Background(), true)
	snapshots := tracker.Snapshots()
	if len(snapshots) != 1 || snapshots[0].Action == nil || snapshots[0].Action.Kind != ActionVerifyAccount || snapshots[0].Windows == nil {
		t.Fatalf("snapshot %+v", snapshots)
	}
	working := NewTracker(AntigravitySource{Hosts: []string{refused, full}})
	working.Bind(&fakeCreds{auths: []*coreauth.Auth{auth}}, nil)
	working.RefreshAll(context.Background(), true)
	if got := working.Snapshots(); len(got) != 1 || got[0].Action != nil || got[0].Error != "" || len(got[0].Windows) != 2 {
		t.Fatalf("working snapshot %+v", got)
	}
}

func TestLiveWholePercentsDoNotUndoAFinerReading(t *testing.T) {
	reset := at("2026-12-14T07:00:00Z")
	stored := snapshot("a", []Window{{ID: "seven_day", Kind: KindWeekly, UsedPercent: 4.4, ResetsAt: reset}})
	live := func(used float64, resetsAt *time.Time) Snapshot {
		return overlay(stored, []Window{{ID: "seven_day", Kind: KindWeekly, UsedPercent: used, ResetsAt: resetsAt}}, testNow)
	}
	// 4 is 4.4 rounded down: the finer figure stands.
	if got := live(4, reset).Windows[0].UsedPercent; got != 4.4 {
		t.Fatalf("rounded-down live figure replaced a finer one: %v", got)
	}
	// Real movement either way is taken: more use, or a banked reset redeemed.
	if got := live(5, reset).Windows[0].UsedPercent; got != 5 {
		t.Fatalf("higher live figure not taken: %v", got)
	}
	if got := live(0, reset).Windows[0].UsedPercent; got != 0 {
		t.Fatalf("a refill inside the window not taken: %v", got)
	}
	// A new window starts from whatever the provider says.
	if got := live(4, at("2026-12-21T07:00:00Z")).Windows[0].UsedPercent; got != 4 {
		t.Fatalf("figure for a new window not taken: %v", got)
	}
}

func TestPlanSizesAreSetByTheOwnerAndSurviveARestart(t *testing.T) {
	if errConfigure := kvstore.ConfigureLocal(true, filepath.Join(t.TempDir(), "kv.db")); errConfigure != nil {
		t.Fatalf("configure kv: %v", errConfigure)
	}
	t.Cleanup(func() { _ = kvstore.ShutdownLocal() })
	ctx := context.Background()
	big := &coreauth.Auth{ID: "claude-big", Provider: "claude"}
	small := &coreauth.Auth{ID: "claude-small", Provider: "claude"}
	creds := &fakeCreds{auths: []*coreauth.Auth{big, small}}

	first := NewTracker()
	first.Bind(creds, nil)
	reading(first, big.ID, testNow, weekly(10, "2026-12-14T07:00:00Z"))
	reading(first, small.ID, testNow, weekly(10, "2026-12-14T07:00:00Z"))
	if errSet := first.SetSize(ctx, big.EnsureIndex(), 10); errSet != nil {
		t.Fatalf("set size: %v", errSet)
	}
	if errSet := first.SetSize(ctx, big.EnsureIndex(), 0); errSet == nil {
		t.Fatal("a size of zero must be refused")
	}
	if errSet := first.SetSize(ctx, "no-such-index", 5); errSet == nil {
		t.Fatal("an unknown credential must be refused")
	}
	sizes := map[string]float64{}
	for _, s := range first.Snapshots() {
		sizes[s.AuthID] = s.Size
	}
	if sizes[big.ID] != 10 || sizes[small.ID] != DefaultSize {
		t.Fatalf("sizes %+v", sizes)
	}
	for _, s := range first.Snapshots() {
		if s.SizeSet != (s.AuthID == big.ID) {
			t.Fatalf("%s: size set = %v", s.AuthID, s.SizeSet)
		}
	}

	second := NewTracker()
	second.Bind(creds, nil)
	second.Start(ctx)
	reading(second, big.ID, testNow, weekly(10, "2026-12-14T07:00:00Z"))
	if got := second.Snapshots(); len(got) == 0 || got[0].Size != 10 {
		t.Fatalf("size after a restart %+v", got)
	}
}

func TestReserveBorrowsPaceFromASiblingScaledByPlanSize(t *testing.T) {
	tracker := NewTracker()
	week := weekly(40, "2026-12-14T07:00:00Z")
	tracker.sizes["big"], tracker.sizes["small"] = 10, 5

	// The 10x account has been working: its 5-hour window fills 0.5% a minute.
	feed(tracker, "big", testNow, 0, 9, week)
	feed(tracker, "big", testNow, 5, 10, week)
	big := feed(tracker, "big", testNow, 25, 20, week)
	if w, _ := big.window("five_hour"); w.BurnPercentPerMinute != 0.5 || w.ReservePercent != 10 || w.PaceFrom != "" {
		t.Fatalf("big %+v", w)
	}

	// The 5x account has only just been read. The same work fills it twice as
	// fast, so it starts with twice the reserve instead of the floor.
	small := feed(tracker, "small", testNow, 25, 30, week)
	w, _ := small.window("five_hour")
	if w.BurnPercentPerMinute != 1 || w.ReservePercent != 20 || w.PaceFrom != "idx-big" {
		t.Fatalf("small %+v", w)
	}
	now := testNow.Add(25 * time.Minute)
	// 82% used is inside a 20% reserve but would not be inside the 5% floor.
	tight := feed(tracker, "small", testNow, 26, 82, week)
	if out := outlookFor(tight, "m", false, now.Add(time.Minute)); !out.Blocked || out.Basis != coreauth.ResetBasisNearLimit {
		t.Fatalf("small plan near its borrowed reserve %+v", out)
	}

	// An account's own faster pace still wins over a borrowed one.
	feed(tracker, "small", testNow, 30, 90, week)
	own := feed(tracker, "small", testNow, 34, 98, week)
	if w, _ = own.window("five_hour"); w.BurnPercentPerMinute != 2 || w.PaceFrom != "" {
		t.Fatalf("own pace %+v", w)
	}

	// An account nobody has sized neither lends nor borrows.
	unsized := feed(tracker, "unsized", testNow, 34, 30, week)
	if w, _ = unsized.window("five_hour"); w.PaceFrom != "" || w.ReservePercent != minReservePercent {
		t.Fatalf("unsized %+v", w)
	}

	// Another provider's pace is never borrowed.
	other := snapshot("gemini", []Window{{ID: "five_hour", Kind: KindSession, UsedPercent: 10, ResetsAt: at("2026-12-10T19:00:00Z")}})
	other.Provider, other.UsageAt = "antigravity", testNow
	tracker.Put(other)
	tracker.sizes["gemini"] = 5
	view, _ := tracker.view(nil, "gemini", now)
	if w, _ = view.window("five_hour"); w.PaceFrom != "" || w.ReservePercent != minReservePercent {
		t.Fatalf("other provider %+v", w)
	}
}

func tokens(authID, model string, uncached, cacheRead, output int64) usage.Record {
	return usage.Record{
		AuthID: authID, Provider: "claude", Model: model,
		Detail: usage.Detail{InputTokens: uncached, CacheReadTokens: cacheRead, OutputTokens: output},
	}
}

func TestTokensPerPercentIsMeasuredFromWhatPassesThrough(t *testing.T) {
	tracker := NewTracker()
	week := "2026-12-14T07:00:00Z"
	read := func(minutes int, used float64) {
		reading(tracker, "a", testNow.Add(time.Duration(minutes)*time.Minute), weekly(used, week))
	}
	spend := func(record usage.Record) {
		tracker.mu.Lock()
		tracker.countTokensLocked("a", record)
		tracker.mu.Unlock()
	}
	measured := func() *Measured {
		tracker.mu.Lock()
		defer tracker.mu.Unlock()
		return tracker.measuredLocked("a")
	}

	read(0, 10)
	// 1M full-rate tokens and 10M read from cache count as 2M.
	spend(tokens("a", "claude-opus-5-5", 900_000, 10_000_000, 100_000))
	read(10, 12)
	if measured() != nil {
		t.Fatalf("an estimate from 2%% of movement is too early: %+v", measured())
	}
	spend(tokens("a", "claude-opus-5-5", 2_000_000, 0, 0))
	read(20, 14)
	got := measured()
	if got == nil || got.TokensPerPercent != 1_000_000 || got.Percent != 4 {
		t.Fatalf("measured %+v", got)
	}

	// The same reset told a few seconds apart, as a full read and a response
	// header do, is not a new week: the tokens and the rise still count.
	spend(tokens("a", "claude-opus-5-5", 2_000_000, 0, 0))
	reading(tracker, "a", testNow.Add(25*time.Minute), weekly(16, "2026-12-14T07:00:59Z"))
	if got = measured(); got == nil || got.TokensPerPercent != 1_000_000 || got.Percent != 6 {
		t.Fatalf("after a reset time that moved by seconds %+v", got)
	}

	// A new week starts the count again without losing what was learned.
	spend(tokens("a", "claude-opus-5-5", 5_000_000, 0, 0))
	reading(tracker, "a", testNow.Add(30*time.Minute), weekly(1, "2026-12-21T07:00:00Z"))
	if got = measured(); got == nil || got.TokensPerPercent != 1_000_000 {
		t.Fatalf("after a reset %+v", got)
	}
}

func TestSettingAPlanSizeKeepsWhatWasMeasured(t *testing.T) {
	ctx := context.Background()
	auth := &coreauth.Auth{ID: "a", Provider: "claude"}
	tracker := NewTracker()
	tracker.Bind(&fakeCreds{auths: []*coreauth.Auth{auth}}, nil)
	week := "2026-12-14T07:00:00Z"
	measured := func() *Measured {
		tracker.mu.Lock()
		defer tracker.mu.Unlock()
		return tracker.measuredLocked("a")
	}
	spend := func(n int64) {
		tracker.mu.Lock()
		tracker.countTokensLocked("a", tokens("a", "claude-opus-5-5", n, 0, 0))
		tracker.mu.Unlock()
	}
	reading(tracker, "a", testNow, weekly(10, week))
	spend(4_000_000)
	reading(tracker, "a", testNow.Add(10*time.Minute), weekly(14, week))
	// What a percent takes belongs to the plan, not to the label the owner
	// gives it: correcting the size must not throw the evidence away.
	for _, size := range []float64{5, 10} {
		if errSet := tracker.SetSize(ctx, auth.EnsureIndex(), size); errSet != nil {
			t.Fatalf("set size: %v", errSet)
		}
		if got := measured(); got == nil || got.TokensPerPercent != 1_000_000 {
			t.Fatalf("after size %g: %+v", size, got)
		}
	}

	// A rise read without a reset time does not forget when the week ends, so
	// the next week is still seen as a new one and nothing is credited across.
	spend(1_000_000)
	reading(tracker, "a", testNow.Add(20*time.Minute), Window{ID: "seven_day", Kind: KindWeekly, UsedPercent: 15})
	spend(50_000_000)
	reading(tracker, "a", testNow.Add(30*time.Minute), weekly(20, "2026-12-21T07:00:00Z"))
	if got := measured(); got == nil || got.TokensPerPercent != 1_000_000 || got.Percent != 5 {
		t.Fatalf("across a week boundary: %+v", got)
	}
}

// planSource answers every read with one weekly window and the plan it is
// set to.
type planSource struct {
	plan string
	used float64
}

func (*planSource) Provider() string { return "claude" }

func (p *planSource) Fetch(context.Context, Client, *coreauth.Auth, *config.Config) ([]Window, []BankedReset, string, error) {
	return []Window{weekly(p.used, "2026-12-14T07:00:00Z")}, nil, p.plan, nil
}

func TestAChangedPlanStartsItsMeasuredSizeOver(t *testing.T) {
	ctx := context.Background()
	auth := &coreauth.Auth{ID: "a", Provider: "claude"}
	source := &planSource{plan: "small", used: 10}
	tracker := NewTracker(source)
	tracker.Bind(&fakeCreds{auths: []*coreauth.Auth{auth}}, nil)
	measured := func() *Measured {
		tracker.mu.Lock()
		defer tracker.mu.Unlock()
		return tracker.measuredLocked("a")
	}
	tracker.RefreshAll(ctx, true)
	tracker.mu.Lock()
	tracker.countTokensLocked("a", tokens("a", "claude-opus-5-5", 4_000_000, 0, 0))
	tracker.mu.Unlock()
	source.used = 14
	tracker.RefreshAll(ctx, true)
	if got := measured(); got == nil || got.TokensPerPercent != 1_000_000 {
		t.Fatalf("on the first plan: %+v", got)
	}

	// A read that says the same plan keeps the evidence. One that says another
	// plan drops it: a percent of the new plan is a different amount of work.
	tracker.RefreshAll(ctx, true)
	if got := measured(); got == nil {
		t.Fatal("the same plan read again lost what was measured")
	}
	source.plan = "large"
	tracker.RefreshAll(ctx, true)
	if got := measured(); got != nil {
		t.Fatalf("after the plan changed: %+v", got)
	}
}

func TestOldMeasurementsFade(t *testing.T) {
	m := &measure{Seen: true, LastUsed: 10, Tokens: 199e6, Percent: 199, Pending: 3e6}
	tracker := NewTracker()
	tracker.measures["a"] = m
	tracker.mu.Lock()
	tracker.creditLocked(Snapshot{AuthID: "a", Windows: []Window{{ID: "seven_day", Kind: KindWeekly, UsedPercent: 13}}})
	tracker.mu.Unlock()
	if m.Percent != 101 || m.Tokens != 101e6 {
		t.Fatalf("faded to %+v", m)
	}
}
