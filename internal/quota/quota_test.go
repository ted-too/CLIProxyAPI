package quota

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

var testNow = time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)

func at(raw string) *time.Time {
	parsed, errParse := time.Parse(time.RFC3339, raw)
	if errParse != nil {
		panic(errParse)
	}
	return &parsed
}

const claudeUsageFixture = `{
 "five_hour": {"utilization": 12.0, "resets_at": "2026-12-10T17:40:00.680478+00:00"},
 "seven_day": {"utilization": 42.0, "resets_at": "2026-12-15T21:00:00.680501+00:00"},
 "limits": [
  {"kind": "session", "group": "session", "percent": 12, "resets_at": "2026-12-10T17:40:00.680478+00:00", "percent_precise": 11.6},
  {"kind": "weekly_all", "group": "weekly", "percent": 42, "resets_at": "2026-12-15T21:00:00.680501+00:00", "percent_precise": 41.1},
  {"kind": "weekly_scoped", "group": "weekly", "percent": 83, "resets_at": "2026-12-15T21:00:00.680671+00:00", "scope": {"model": {"display_name": "Fable"}}, "percent_precise": 82.2}
 ],
 "cedar_ember": {
  "eligible": true,
  "grants": [
   {"id": "full-reset-nov", "label": "One full limit reset (November 2026)", "resets_left": 1, "ends_at": "2026-12-10T22:00:00+00:00",
    "clears": ["five_hour", "seven_day", "seven_day_overage_included"], "paused": false, "usable_now": true, "use_requires_limit": false, "type": "full", "gives_back_weekly": false},
   {"id": "launch-fable", "label": "New model launch: one Fable reset", "resets_left": 1, "ends_at": "2027-03-09T07:59:00+00:00",
    "clears": ["five_hour", "seven_day_overage_included"], "paused": false, "usable_now": true, "use_requires_limit": false, "type": "full", "gives_back_weekly": true}
  ],
  "next_grant_id": "full-reset-nov",
  "event_props": {"tier": "claude_max_5x"}
 }
}`

const antigravityQuotaFixture = `{
 "groups": [
  {"displayName": "Gemini Models", "buckets": [
   {"bucketId": "gemini-weekly", "window": "weekly", "resetTime": "2026-12-16T03:15:33Z", "remainingFraction": 0.08380985},
   {"bucketId": "gemini-5h", "window": "5h", "resetTime": "2026-12-10T14:48:51Z", "remainingFraction": 0.99425447}]},
  {"displayName": "Claude and GPT models", "buckets": [
   {"bucketId": "3p-weekly", "window": "weekly", "remainingFraction": 1},
   {"bucketId": "3p-5h", "window": "5h", "resetTime": "2026-12-10T14:48:55Z", "remainingFraction": 0}]}
 ],
 "bankedResets": [
  {"resetId": "banked-1", "displayLabel": "Weekly reset", "expireTime": "2026-12-20T00:00:00Z", "claimable": false,
   "ineligibleReason": "USAGE_BELOW_THRESHOLD", "remainingCount": 2, "bucketIds": ["gemini-weekly"]}
 ]
}`

func TestParseClaudeUsage(t *testing.T) {
	windows, resets, plan := parseClaudeUsage([]byte(claudeUsageFixture))
	if plan != "claude_max_5x" {
		t.Fatalf("plan %q", plan)
	}
	if len(windows) != 3 {
		t.Fatalf("windows %+v", windows)
	}
	session, weekly, scoped := windows[0], windows[1], windows[2]
	if session.ID != "five_hour" || session.Kind != KindSession || session.UsedPercent != 11.6 {
		t.Fatalf("session %+v", session)
	}
	if weekly.ID != "seven_day" || weekly.Kind != KindWeekly || weekly.UsedPercent != 41.1 || weekly.ResetsAt == nil {
		t.Fatalf("weekly %+v", weekly)
	}
	if scoped.ID != "seven_day_overage_included" || !scoped.AppliesTo("claude-fable-5-2") || scoped.AppliesTo("claude-opus-5-5") {
		t.Fatalf("scoped %+v", scoped)
	}
	if !weekly.AppliesTo("claude-opus-5-5") || !weekly.AppliesTo("") {
		t.Fatal("weekly limit must cover every model")
	}
	if len(resets) != 2 || resets[0].ID != "full-reset-nov" || resets[0].Count != 1 || !resets[0].Usable || len(resets[0].Clears) != 3 {
		t.Fatalf("resets %+v", resets)
	}
	if !resets[0].ExpiresAt.Equal(*at("2026-12-10T22:00:00Z")) {
		t.Fatalf("expiry %v", resets[0].ExpiresAt)
	}
}

func TestParseClaudeUsageWithoutGrantsWhenIneligible(t *testing.T) {
	_, resets, _ := parseClaudeUsage([]byte(`{"seven_day":{"utilization":45,"resets_at":"2026-12-14T07:00:00Z"},"cedar_ember":{"eligible":false,"ineligible_reason":"surface","grants":[]}}`))
	if len(resets) != 0 {
		t.Fatalf("resets %+v", resets)
	}
}

func TestParseAntigravityQuota(t *testing.T) {
	windows, resets := parseAntigravityQuota([]byte(antigravityQuotaFixture), testNow)
	if len(windows) != 4 {
		t.Fatalf("windows %+v", windows)
	}
	gemini, third := windows[0], windows[2]
	if gemini.ID != "gemini-weekly" || gemini.Kind != KindWeekly || gemini.UsedPercent < 91.6 || gemini.UsedPercent > 91.7 {
		t.Fatalf("gemini weekly %+v", gemini)
	}
	if !gemini.AppliesTo("gemini-4-hydrogen-low") || gemini.AppliesTo("claude-opus-5-5-high") {
		t.Fatal("gemini window scope")
	}
	if third.ID != "3p-weekly" || third.ResetsAt != nil || !third.AppliesTo("claude-opus-5-5-high") || third.AppliesTo("gemini-3-flash") {
		t.Fatalf("3p weekly %+v", third)
	}
	if windows[3].Kind != KindSession || windows[3].UsedPercent != 100 {
		t.Fatalf("3p session %+v", windows[3])
	}
	if len(resets) != 1 || resets[0].Count != 2 || resets[0].Usable || !resets[0].RequiresLimit || resets[0].Clears[0] != "gemini-weekly" {
		t.Fatalf("resets %+v", resets)
	}
	// The same summary nested under quotaSummary parses identically.
	nested, _ := parseAntigravityQuota([]byte(`{"quotaSummary":`+antigravityQuotaFixture+`}`), testNow)
	if len(nested) != 4 {
		t.Fatalf("nested windows %+v", nested)
	}

	// An account nobody has used reports every window as resetting a whole
	// window from the moment of the read. That is a clock that has not
	// started, not a deadline. A window with the same reset time and some use
	// has started, and so has an unused one that resets sooner.
	read := time.Date(2026, 12, 11, 10, 32, 52, 0, time.UTC)
	fresh, _ := parseAntigravityQuota([]byte(`{"groups":[{"displayName":"Gemini Models","buckets":[
	 {"bucketId":"gemini-weekly","window":"weekly","resetTime":"2026-12-18T10:32:53Z","remainingFraction":1},
	 {"bucketId":"gemini-5h","window":"5h","resetTime":"2026-12-11T15:32:53Z","remainingFraction":1},
	 {"bucketId":"used-weekly","window":"weekly","resetTime":"2026-12-18T10:32:53Z","remainingFraction":0.99},
	 {"bucketId":"idle-weekly","window":"weekly","resetTime":"2026-12-16T03:15:33Z","remainingFraction":1}]}]}`), read)
	if len(fresh) != 4 || fresh[0].ResetsAt != nil || fresh[1].ResetsAt != nil || fresh[2].ResetsAt == nil || fresh[3].ResetsAt == nil {
		t.Fatalf("windows of an unused account %+v", fresh)
	}
}

func snapshot(id string, windows []Window, resets ...BankedReset) Snapshot {
	return Snapshot{AuthID: id, AuthIndex: "idx-" + id, Provider: "claude", Label: id, CheckedAt: testNow, Windows: windows, BankedResets: resets}
}

func weekly(used float64, resets string) Window {
	return Window{ID: "seven_day", Kind: KindWeekly, Label: "Weekly limit", UsedPercent: used, ResetsAt: at(resets)}
}

func session(used float64, resets string) Window {
	return Window{ID: "five_hour", Kind: KindSession, Label: "5-hour limit", UsedPercent: used, ResetsAt: at(resets)}
}

func TestOutlookUsesEarliestWeeklyReset(t *testing.T) {
	out := outlookFor(snapshot("a", []Window{session(10, "2026-12-10T17:00:00Z"), weekly(40, "2026-12-14T07:00:00Z")}), "claude-opus-5-5", false, testNow)
	if !out.Known || out.Blocked || out.Basis != coreauth.ResetBasisWindowReset || !out.Deadline.Equal(*at("2026-12-14T07:00:00Z")) {
		t.Fatalf("outlook %+v", out)
	}
}

func TestOutlookBankedResetExpiryBeatsLaterWindowReset(t *testing.T) {
	reset := BankedReset{ID: "r1", Count: 1, Usable: true, Clears: []string{"seven_day"}, ExpiresAt: at("2026-12-11T09:00:00Z")}
	out := outlookFor(snapshot("a", []Window{weekly(40, "2026-12-14T07:00:00Z")}, reset), "claude-opus-5-5", false, testNow)
	if out.Basis != coreauth.ResetBasisBankedExpiry || out.BasisID != "r1" || !out.Deadline.Equal(*at("2026-12-11T09:00:00Z")) {
		t.Fatalf("outlook %+v", out)
	}
	// A reset expiring after the window resets does not move the deadline.
	reset.ExpiresAt = at("2027-03-09T00:00:00Z")
	out = outlookFor(snapshot("a", []Window{weekly(40, "2026-12-14T07:00:00Z")}, reset), "claude-opus-5-5", false, testNow)
	if out.Basis != coreauth.ResetBasisWindowReset {
		t.Fatalf("outlook %+v", out)
	}
	// A reset that does not refill this model's limits is ignored.
	reset.ExpiresAt, reset.Clears = at("2026-12-11T09:00:00Z"), []string{"seven_day_overage_included"}
	out = outlookFor(snapshot("a", []Window{weekly(40, "2026-12-14T07:00:00Z")}, reset), "claude-opus-5-5", false, testNow)
	if out.Basis != coreauth.ResetBasisWindowReset {
		t.Fatalf("outlook %+v", out)
	}
	// Spent resets are ignored.
	reset.Clears, reset.Count = []string{"seven_day"}, 0
	out = outlookFor(snapshot("a", []Window{weekly(40, "2026-12-14T07:00:00Z")}, reset), "claude-opus-5-5", false, testNow)
	if out.Basis != coreauth.ResetBasisWindowReset {
		t.Fatalf("outlook %+v", out)
	}
}

func TestOutlookScopedWindowOnlyCountsForItsModels(t *testing.T) {
	scoped := Window{ID: "seven_day_overage_included", Kind: KindWeekly, Models: []string{"fable"}, UsedPercent: 100, ResetsAt: at("2026-12-14T07:00:00Z")}
	s := snapshot("a", []Window{weekly(40, "2026-12-14T07:00:00Z"), scoped})
	if out := outlookFor(s, "claude-fable-5-2", false, testNow); !out.Blocked || out.Basis != coreauth.ResetBasisExhausted {
		t.Fatalf("fable outlook %+v", out)
	}
	if out := outlookFor(s, "claude-opus-5-5", false, testNow); out.Blocked {
		t.Fatalf("opus outlook %+v", out)
	}
}

func TestOutlookBlockedStaleAndUnstarted(t *testing.T) {
	if out := outlookFor(snapshot("a", []Window{session(96, "2026-12-10T17:00:00Z"), weekly(40, "2026-12-14T07:00:00Z")}), "m", false, testNow); !out.Blocked || out.Basis != coreauth.ResetBasisNearLimit {
		t.Fatalf("near limit %+v", out)
	}
	// A session window whose reset time has passed is no longer binding.
	if out := outlookFor(snapshot("a", []Window{session(100, "2026-12-10T13:00:00Z"), weekly(40, "2026-12-14T07:00:00Z")}), "m", false, testNow); out.Blocked {
		t.Fatalf("rolled-over session %+v", out)
	}
	// A full window stays full until it resets, however old the reading: an
	// account idle for hours must not look usable again just because nobody
	// has asked about it.
	stale := snapshot("a", []Window{session(40, "2026-12-10T17:00:00Z"), weekly(100, "2026-12-14T07:00:00Z")})
	stale.CheckedAt = testNow.Add(-6 * time.Hour)
	stale.UsageAt = stale.CheckedAt
	if out := outlookFor(stale, "m", false, testNow); !out.Blocked || out.Basis != coreauth.ResetBasisExhausted || out.BasisID != "seven_day" {
		t.Fatalf("stale full window %+v", out)
	}
	// Once that reset time passes the old reading is void.
	if out := outlookFor(stale, "m", false, at("2026-12-14T07:00:01Z").UTC()); out.Blocked {
		t.Fatalf("full window after its reset %+v", out)
	}
	// With no reset time nothing bounds the claim, so only a fresh reading blocks.
	unbounded := snapshot("a", []Window{{ID: "w", Kind: KindWeekly, UsedPercent: 100}})
	if out := outlookFor(unbounded, "m", false, testNow); !out.Blocked {
		t.Fatalf("fresh unbounded %+v", out)
	}
	unbounded.CheckedAt = testNow.Add(-staleAfter - time.Minute)
	unbounded.UsageAt = unbounded.CheckedAt
	if out := outlookFor(unbounded, "m", false, testNow); !out.Known || out.Blocked {
		t.Fatalf("stale unbounded %+v", out)
	}
	stale.CheckedAt = testNow.Add(-maxDeadlineAge - time.Minute)
	if out := outlookFor(stale, "m", false, testNow); out.Known {
		t.Fatalf("too old %+v", out)
	}
	// A long limit whose clock has not started is where a new session goes to
	// start it...
	unstarted := snapshot("a", []Window{{ID: "5h", Kind: KindSession}, {ID: "3p-weekly", Kind: KindWeekly}})
	if out := outlookFor(unstarted, "m", false, testNow); !out.Known || out.Blocked || out.Basis != coreauth.ResetBasisUnstarted || out.BasisID != "3p-weekly" {
		t.Fatalf("unstarted %+v", out)
	}
	// ...once. With a session on its way there the account has no deadline yet.
	unstarted.Windows[1].Starting = true
	if out := outlookFor(unstarted, "m", false, testNow); !out.Known || !out.Deadline.IsZero() || out.Basis != coreauth.ResetBasisNoDeadline {
		t.Fatalf("starting %+v", out)
	}
	// A session window that has not started is the resting state of every account.
	if out := outlookFor(snapshot("a", []Window{{ID: "5h", Kind: KindSession}, weekly(40, "2026-12-14T07:00:00Z")}), "m", false, testNow); out.Basis != coreauth.ResetBasisWindowReset {
		t.Fatalf("unstarted session window %+v", out)
	}
	// And a limit of the same account that is nearly used up still comes first.
	if out := outlookFor(snapshot("a", []Window{session(96, "2026-12-10T17:00:00Z"), {ID: "3p-weekly", Kind: KindWeekly}}), "m", false, testNow); !out.Blocked || out.Basis != coreauth.ResetBasisNearLimit {
		t.Fatalf("unstarted but near a limit %+v", out)
	}
}

func TestOneSessionStartsAnIdleClock(t *testing.T) {
	tracker := NewTracker()
	clock := testNow
	tracker.now = func() time.Time { return clock }
	fresh := &coreauth.Auth{ID: "fresh", Provider: "claude"}
	tracker.Put(snapshot("fresh", []Window{{ID: "seven_day", Kind: KindWeekly, Label: "Weekly limit"}}))
	tracker.Put(snapshot("busy", []Window{weekly(40, "2026-12-14T07:00:00Z")}))
	basis := func() string { return tracker.ResetOutlook(fresh, "m", clock).Basis }
	first := func() RankedAccount { return tracker.CachedReport("", clock).Routing[0].Order[0] }

	// The account nobody has used goes first, ahead of the one with a deadline.
	if got := basis(); got != coreauth.ResetBasisUnstarted {
		t.Fatalf("idle clock: basis %q", got)
	}
	if got := first(); got.AuthIndex != "idx-fresh" || got.Basis != coreauth.ResetBasisUnstarted {
		t.Fatalf("report order starts with %+v", got)
	}

	// One session is sent. Until the provider shows the clock the account is
	// ranked like any other with nothing at stake.
	tracker.NoteClockStart(fresh, "seven_day", clock)
	clock = clock.Add(time.Minute)
	if got := basis(); got != coreauth.ResetBasisNoDeadline {
		t.Fatalf("after a session was sent: basis %q", got)
	}
	if got := first(); got.AuthIndex != "idx-busy" {
		t.Fatalf("report order after a session was sent starts with %+v", got)
	}

	// If the clock has still not started well after, that session did not
	// count and another one is sent.
	clock = clock.Add(clockStartGrace)
	if got := basis(); got != coreauth.ResetBasisUnstarted {
		t.Fatalf("clock still idle after the grace: basis %q", got)
	}

	// Once the provider reports the clock the account has a deadline like the rest.
	tracker.NoteClockStart(fresh, "seven_day", clock)
	started := snapshot("fresh", []Window{weekly(1, "2026-12-17T14:00:00Z")})
	started.CheckedAt = clock
	tracker.Put(started)
	if got := basis(); got != coreauth.ResetBasisWindowReset {
		t.Fatalf("clock running: basis %q", got)
	}
}

func findRec(t *testing.T, report Report, account, reset string) Recommendation {
	t.Helper()
	for _, rec := range report.Recommendations {
		if rec.Label == account && rec.ResetID == reset {
			return rec
		}
	}
	t.Fatalf("no recommendation for %s/%s in %+v", account, reset, report.Recommendations)
	return Recommendation{}
}

func TestReportRanksAndRecommends(t *testing.T) {
	tracker := NewTracker()
	expiring := BankedReset{ID: "nov", Label: "Full reset", Count: 1, Usable: true, Clears: []string{"five_hour", "seven_day"}, ExpiresAt: at("2026-12-10T22:00:00Z")}
	distant := BankedReset{ID: "launch", Label: "Launch reset", Count: 1, Usable: true, Clears: []string{"seven_day"}, ExpiresAt: at("2027-03-09T00:00:00Z")}
	// "later" resets later but holds a reset expiring in 8 hours, so it goes first.
	tracker.Put(snapshot("sooner", []Window{weekly(45, "2026-12-14T07:00:00Z")}, distant))
	tracker.Put(snapshot("later", []Window{session(12, "2026-12-10T17:40:00Z"), weekly(42, "2026-12-15T21:00:00Z")}, expiring))
	tracker.Put(snapshot("spent", []Window{weekly(100, "2026-12-13T00:00:00Z")}))

	report := tracker.Report("claude-opus-5-5", testNow)
	if len(report.Routing) != 1 || report.Routing[0].Provider != "claude" {
		t.Fatalf("routing %+v", report.Routing)
	}
	order := report.Routing[0].Order
	if len(order) != 3 || order[0].Label != "later" || order[0].Basis != coreauth.ResetBasisBankedExpiry ||
		order[1].Label != "sooner" || order[1].Basis != coreauth.ResetBasisWindowReset ||
		order[2].Label != "spent" || !order[2].Blocked || order[2].Rank != 3 {
		t.Fatalf("order %+v", order)
	}

	rec := findRec(t, report, "later", "nov")
	if rec.Action != ActionRedeemBeforeExpiry || rec.Reason != "expiring" || rec.Urgency != "soon" || rec.RedeemBy == nil ||
		!rec.RedeemBy.Equal(at("2026-12-10T22:00:00Z").Add(-redeemMargin)) || len(rec.Refills) != 2 {
		t.Fatalf("expiring rec %+v", rec)
	}
	if report.Recommendations[0].ResetID != "nov" {
		t.Fatalf("expiring reset must sort first: %+v", report.Recommendations)
	}
	if rec = findRec(t, report, "sooner", "launch"); rec.Action != ActionHold || rec.Reason != "not_needed" || rec.Message == "" {
		t.Fatalf("hold rec %+v", rec)
	}

	// Inside the urgent window the same advice is flagged urgent.
	if rec = findRec(t, tracker.Report("", at("2026-12-10T18:00:00Z").UTC()), "later", "nov"); rec.Urgency != "urgent" {
		t.Fatalf("urgent rec %+v", rec)
	}
}

func TestReportRoutesEachModelFamily(t *testing.T) {
	group := func(prefix string, weeklyUsed float64, weeklyReset string) []Window {
		w := []Window{
			{ID: prefix + "-weekly", Kind: KindWeekly, UsedPercent: weeklyUsed, ResetsAt: at(weeklyReset)},
			{ID: prefix + "-5h", Kind: KindSession, UsedPercent: 0},
		}
		for i := range w {
			if prefix == "3p" {
				w[i].Models = []string{"claude", "gpt"}
			} else {
				w[i].ExceptModels = []string{"claude", "gpt"}
			}
		}
		return w
	}
	account := func(id string, windows ...[]Window) Snapshot {
		var all []Window
		for _, w := range windows {
			all = append(all, w...)
		}
		s := snapshot(id, all)
		s.Provider = "antigravity"
		return s
	}
	tracker := NewTracker()
	tracker.now = func() time.Time { return testNow }
	// "one" is out of its own models but untouched on the shared third-party
	// allowance; "two" is the other way round and nearly out there.
	tracker.Put(account("one", group("gemini", 100, "2026-12-13T23:00:00Z"), group("3p", 10, "2026-12-17T09:00:00Z")))
	tracker.Put(account("two", group("gemini", 50, "2026-12-16T03:00:00Z"), group("3p", 99, "2026-12-15T09:00:00Z")))

	report := tracker.Report("", testNow)
	if len(report.Routing) != 2 || len(report.Routing[0].Models) != 0 || strings.Join(report.Routing[1].Models, ",") != "claude,gpt" {
		t.Fatalf("routing %+v", report.Routing)
	}
	own, shared := report.Routing[0].Order, report.Routing[1].Order
	if own[0].Label != "two" || own[0].BasisID != "gemini-weekly" || own[1].Label != "one" || own[1].Basis != coreauth.ResetBasisExhausted {
		t.Fatalf("own-model order %+v", own)
	}
	if shared[0].Label != "one" || shared[0].BasisID != "3p-weekly" || shared[1].Label != "two" || shared[1].Basis != coreauth.ResetBasisNearLimit {
		t.Fatalf("third-party order %+v", shared)
	}
	// Asking for one model returns just the order that model gets.
	for model, first := range map[string]string{"gemini-4-hydrogen-low": "two", "claude-sonnet-5-5-low": "one", "gpt-oss-120b": "one"} {
		routing := tracker.Report(model, testNow).Routing
		if len(routing) != 1 || routing[0].Order[0].Label != first {
			t.Fatalf("%s routing %+v", model, routing)
		}
	}

	// Nearly out ranks ahead of fully out.
	tracker.Put(account("three", group("gemini", 99, "2026-12-12T00:00:00Z"), group("3p", 100, "2026-12-12T00:00:00Z")))
	own = tracker.Report("", testNow).Routing[0].Order
	if own[0].Label != "two" || own[1].Label != "three" || own[2].Label != "one" {
		t.Fatalf("order with a nearly full account %+v", own)
	}
}

func TestRecommendRedeemNowOnlyWhenEveryAccountIsOut(t *testing.T) {
	reset := BankedReset{ID: "r", Label: "Weekly reset", Count: 1, Usable: true, Clears: []string{"seven_day"}, ExpiresAt: at("2027-01-30T00:00:00Z")}
	tracker := NewTracker()
	tracker.Put(snapshot("a", []Window{weekly(100, "2026-12-14T07:00:00Z")}, reset))
	tracker.Put(snapshot("b", []Window{weekly(60, "2026-12-15T07:00:00Z")}))
	if rec := findRec(t, tracker.Report("", testNow), "a", "r"); rec.Action != ActionHold || rec.Reason != "other_accounts_available" {
		t.Fatalf("with a free peer: %+v", rec)
	}
	tracker.Put(snapshot("b", []Window{weekly(100, "2026-12-15T07:00:00Z")}))
	if rec := findRec(t, tracker.Report("", testNow), "a", "r"); rec.Action != ActionRedeemNow || rec.Reason != "all_accounts_exhausted" || rec.Urgency != "urgent" {
		t.Fatalf("all exhausted: %+v", rec)
	}
	// About to reset by itself: keep the banked reset.
	tracker.Put(snapshot("a", []Window{weekly(100, "2026-12-10T14:30:00Z")}, reset))
	if rec := findRec(t, tracker.Report("", testNow), "a", "r"); rec.Action != ActionHold || rec.Reason != "resets_soon" {
		t.Fatalf("resets soon: %+v", rec)
	}
}

func TestRecommendExpiringEdgeCases(t *testing.T) {
	tracker := NewTracker()
	unused := BankedReset{ID: "u", Count: 1, Usable: true, Clears: []string{"seven_day"}, ExpiresAt: at("2026-12-11T00:00:00Z")}
	tracker.Put(snapshot("fresh", []Window{weekly(0, "2026-12-17T00:00:00Z")}, unused))
	if rec := findRec(t, tracker.Report("", testNow), "fresh", "u"); rec.Action != ActionLetExpire || rec.Reason != "nothing_to_refill" {
		t.Fatalf("unused: %+v", rec)
	}
	gated := BankedReset{ID: "g", Count: 1, RequiresLimit: true, Clears: []string{"seven_day"}, ExpiresAt: at("2026-12-11T00:00:00Z")}
	tracker.Put(snapshot("gated", []Window{weekly(70, "2026-12-17T00:00:00Z")}, gated))
	if rec := findRec(t, tracker.Report("", testNow), "gated", "g"); rec.Action != ActionRedeemBeforeExpiry || rec.Reason != "expiring_requires_limit" {
		t.Fatalf("requires limit: %+v", rec)
	}
	blocked := BankedReset{ID: "x", Count: 1, UnavailableReason: "cooldown", Clears: []string{"seven_day"}, ExpiresAt: at("2026-12-11T00:00:00Z")}
	tracker.Put(snapshot("paused", []Window{weekly(70, "2026-12-17T00:00:00Z")}, blocked))
	if rec := findRec(t, tracker.Report("", testNow), "paused", "x"); rec.Action != ActionHold || rec.Reason != "not_usable" {
		t.Fatalf("not usable: %+v", rec)
	}
}

type fakeCreds struct {
	mu    sync.Mutex
	auths []*coreauth.Auth
	calls []*http.Request
}

func (f *fakeCreds) List() []*coreauth.Auth { return f.auths }

func (f *fakeCreds) NewHttpRequest(ctx context.Context, _ *coreauth.Auth, method, targetURL string, body []byte, headers http.Header) (*http.Request, error) {
	req, errNew := http.NewRequestWithContext(ctx, method, targetURL, strings.NewReader(string(body)))
	if errNew != nil {
		return nil, errNew
	}
	req.Header = headers.Clone()
	return req, nil
}

func (f *fakeCreds) HttpRequest(_ context.Context, auth *coreauth.Auth, req *http.Request) (*http.Response, error) {
	req.Header.Set("X-Test-Auth", auth.ID)
	f.mu.Lock()
	f.calls = append(f.calls, req)
	f.mu.Unlock()
	return http.DefaultClient.Do(req)
}

func TestTrackerRefreshesThroughSources(t *testing.T) {
	var gotUA, gotBeta, gotQuery, gotBody string
	var seen sync.Mutex
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Lock()
		defer seen.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/oauth/usage"):
			gotUA, gotBeta, gotQuery = r.Header.Get("User-Agent"), r.Header.Get("anthropic-beta"), r.URL.RawQuery
			if r.Header.Get("X-Test-Auth") == "claude-broken" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, claudeUsageFixture)
		case r.URL.Path == "/v1internal:retrieveUserQuotaSummary":
			body, _ := io.ReadAll(r.Body)
			gotBody = string(body)
			_, _ = io.WriteString(w, antigravityQuotaFixture)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	creds := &fakeCreds{auths: []*coreauth.Auth{
		{ID: "claude-ok", Provider: "claude", Label: "claude-ok"},
		{ID: "claude-broken", Provider: "claude", Label: "claude-broken"},
		{ID: "ag-1", Provider: "antigravity", Label: "ag-1", Metadata: map[string]any{"project_id": "proj-1"}},
		{ID: "off", Provider: "claude", Disabled: true},
		{ID: "codex-1", Provider: "codex"},
	}}
	tracker := NewTracker(ClaudeSource{BaseURL: upstream.URL}, AntigravitySource{BaseURL: upstream.URL})
	tracker.now = func() time.Time { return testNow }
	tracker.Bind(creds, func() *config.Config { return &config.Config{} })
	tracker.RefreshAll(context.Background(), true)

	if !strings.HasPrefix(gotUA, "claude-cli/") || !strings.HasSuffix(gotUA, "(external, cli)") || gotBeta != "oauth-2025-04-20" || !strings.Contains(gotQuery, "cedar_ember=1") {
		t.Fatalf("claude request ua=%q beta=%q query=%q", gotUA, gotBeta, gotQuery)
	}
	if gotBody != `{"project":"proj-1"}` {
		t.Fatalf("antigravity body %q", gotBody)
	}
	snapshots := tracker.Snapshots()
	if len(snapshots) != 3 {
		t.Fatalf("snapshots %+v", snapshots)
	}
	byID := map[string]Snapshot{}
	for _, s := range snapshots {
		byID[s.AuthID] = s
	}
	if s := byID["claude-ok"]; s.Error != "" || len(s.Windows) != 3 || len(s.BankedResets) != 2 || s.Plan != "claude_max_5x" || !s.CheckedAt.Equal(testNow) {
		t.Fatalf("claude-ok %+v", s)
	}
	if s := byID["claude-broken"]; s.Error == "" || !s.CheckedAt.IsZero() {
		t.Fatalf("claude-broken %+v", s)
	}
	if s := byID["ag-1"]; len(s.Windows) != 4 || len(s.BankedResets) != 1 {
		t.Fatalf("ag-1 %+v", s)
	}
	if out := tracker.ResetOutlook(creds.auths[1], "claude-opus-5-5", testNow); out.Known {
		t.Fatalf("failed credential must be unknown: %+v", out)
	}
	out := tracker.ResetOutlook(creds.auths[0], "claude-fable-5-2", testNow)
	if out.Basis != coreauth.ResetBasisBankedExpiry || out.BasisID != "full-reset-nov" {
		t.Fatalf("claude-ok outlook %+v", out)
	}

	// A removed credential drops out on the next refresh.
	creds.auths = creds.auths[:1]
	tracker.RefreshAll(context.Background(), true)
	if n := len(tracker.Snapshots()); n != 1 {
		t.Fatalf("snapshots after removal: %d", n)
	}
}

func TestTiedBankedExpiryFallsBackToNextDeadline(t *testing.T) {
	shared := func() BankedReset {
		return BankedReset{ID: "nov", Count: 1, Usable: true, Clears: []string{"seven_day"}, ExpiresAt: at("2026-12-10T22:00:00Z")}
	}
	tracker := NewTracker()
	tracker.Put(snapshot("a-later-week", []Window{weekly(42, "2026-12-15T21:00:00.680501Z")}, shared()))
	tracker.Put(snapshot("b-sooner-week", []Window{weekly(45, "2026-12-14T07:00:00.287571Z")}, shared()))
	order := tracker.Report("claude-opus-5-5", testNow).Routing[0].Order
	if order[0].Label != "b-sooner-week" || order[0].Basis != coreauth.ResetBasisBankedExpiry {
		t.Fatalf("order %+v", order)
	}
	out := outlookFor(snapshot("x", []Window{weekly(45, "2026-12-14T07:00:00Z")}, shared()), "m", false, testNow)
	if !out.Deadline.Equal(*at("2026-12-10T22:00:00Z")) || !out.Secondary.Equal(*at("2026-12-14T07:00:00Z")) {
		t.Fatalf("outlook %+v", out)
	}
}

type countingSource struct {
	mu    sync.Mutex
	calls int
	fail  bool
	done  chan struct{}
}

func (c *countingSource) Provider() string { return "claude" }

func (c *countingSource) Fetch(context.Context, Client, *coreauth.Auth, *config.Config) ([]Window, []BankedReset, string, error) {
	c.mu.Lock()
	c.calls++
	fail := c.fail
	c.mu.Unlock()
	defer func() { c.done <- struct{}{} }()
	if fail {
		return nil, nil, "", io.ErrUnexpectedEOF
	}
	return []Window{weekly(40, "2026-12-14T07:00:00Z")}, nil, "", nil
}

func (c *countingSource) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func (c *countingSource) await(t *testing.T) {
	t.Helper()
	select {
	case <-c.done:
	case <-time.After(3 * time.Second):
		t.Fatal("expected a quota read")
	}
}

func TestReadsAreDemandDrivenAndThrottled(t *testing.T) {
	source := &countingSource{done: make(chan struct{}, 16)}
	auth := &coreauth.Auth{ID: "claude-1", Provider: "claude"}
	creds := &fakeCreds{auths: []*coreauth.Auth{auth}}
	clock := testNow
	var clockMu sync.Mutex
	advance := func(d time.Duration) { clockMu.Lock(); clock = clock.Add(d); clockMu.Unlock() }
	tracker := NewTracker(source)
	tracker.now = func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return clock }
	tracker.Bind(creds, nil)

	// Start reads once and schedules nothing else.
	tracker.Start(context.Background())
	source.await(t)
	if source.count() != 1 {
		t.Fatalf("reads after start = %d", source.count())
	}

	// Fresh data: routing and reports ask for nothing.
	for i := 0; i < 5; i++ {
		tracker.ResetOutlook(auth, "m", tracker.now())
		tracker.Report("m", tracker.now())
	}
	if source.count() != 1 {
		t.Fatalf("reads while fresh = %d", source.count())
	}

	// Time passing alone reads nothing; the next new session triggers one read.
	advance(DefaultInterval + time.Minute)
	if source.count() != 1 {
		t.Fatalf("idle reads = %d", source.count())
	}
	if out := tracker.ResetOutlook(auth, "m", tracker.now()); !out.Known {
		t.Fatalf("pick must use the data it already has: %+v", out)
	}
	source.await(t)
	tracker.ResetOutlook(auth, "m", tracker.now())
	if source.count() != 2 {
		t.Fatalf("reads after one demand = %d", source.count())
	}

	// A report request is the other trigger.
	advance(DefaultInterval + time.Minute)
	tracker.Report("m", tracker.now())
	source.await(t)
	if source.count() != 3 {
		t.Fatalf("reads after report = %d", source.count())
	}

	// A failing provider is retried at most once per interval.
	source.mu.Lock()
	source.fail = true
	source.mu.Unlock()
	advance(DefaultInterval + time.Minute)
	tracker.ResetOutlook(auth, "m", tracker.now())
	source.await(t)
	for i := 0; i < 5; i++ {
		tracker.ResetOutlook(auth, "m", tracker.now())
		tracker.Report("m", tracker.now())
	}
	if source.count() != 4 {
		t.Fatalf("reads while failing = %d", source.count())
	}
}

func claudeAuthWithSignals(id string, observedAt time.Time, signals map[string]string) *coreauth.Auth {
	auth := &coreauth.Auth{ID: id, Provider: "claude", Label: id}
	auth.Quota.ObservedAt = observedAt
	auth.Quota.Signals = signals
	return auth
}

func TestClaudeObserveReadsResponseHeaders(t *testing.T) {
	observed := testNow.Add(2 * time.Minute)
	auth := claudeAuthWithSignals("c", observed, map[string]string{
		"Anthropic-Ratelimit-Unified-5h-Utilization":    "0.37",
		"Anthropic-Ratelimit-Unified-5h-Reset":          "1797356400",
		"Anthropic-Ratelimit-Unified-7d-Utilization":    "0.45",
		"Anthropic-Ratelimit-Unified-7d-Reset":          "1797231600",
		"Anthropic-Ratelimit-Unified-7d_oi-Utilization": "0.7",
		"Anthropic-Ratelimit-Unified-7d_oi-Reset":       "1797231600",
		"Anthropic-Ratelimit-Unified-Status":            "allowed",
	})
	windows, at := ClaudeSource{}.Observe(auth)
	if !at.Equal(observed) || len(windows) != 3 {
		t.Fatalf("observe = %+v at %v", windows, at)
	}
	if w := windows[0]; w.ID != "five_hour" || w.Kind != KindSession || w.UsedPercent != 37 || w.ResetsAt == nil || w.ResetsAt.Unix() != 1797356400 {
		t.Fatalf("session %+v", w)
	}
	if w := windows[2]; w.ID != "seven_day_overage_included" || w.UsedPercent != 70 {
		t.Fatalf("scoped %+v", w)
	}
	// An account whose plan has no 5-hour limit reports no 5h headers.
	noSession, _ := ClaudeSource{}.Observe(claudeAuthWithSignals("c", observed, map[string]string{
		"Anthropic-Ratelimit-Unified-7d-Utilization": "0.45", "Anthropic-Ratelimit-Unified-7d-Reset": "1797231600",
	}))
	if len(noSession) != 1 || noSession[0].Kind != KindWeekly {
		t.Fatalf("no-session account %+v", noSession)
	}
	if w, at := (ClaudeSource{}).Observe(&coreauth.Auth{ID: "empty"}); w != nil || !at.IsZero() {
		t.Fatalf("no signals: %+v %v", w, at)
	}
}

func TestViewOverlaysLiveUsageWithoutAnotherRead(t *testing.T) {
	tracker := NewTracker(ClaudeSource{})
	tracker.now = func() time.Time { return testNow.Add(3 * time.Minute) }
	scoped := Window{ID: "seven_day_overage_included", Kind: KindWeekly, Models: []string{"fable"}, UsedPercent: 60, ResetsAt: at("2026-12-14T07:00:00Z")}
	stored := snapshot("c", []Window{weekly(40, "2026-12-14T07:00:00Z"), scoped})
	stored.UsageAt = testNow
	tracker.Put(stored)

	auth := claudeAuthWithSignals("c", testNow.Add(2*time.Minute), map[string]string{
		"Anthropic-Ratelimit-Unified-5h-Utilization":    "0.97",
		"Anthropic-Ratelimit-Unified-5h-Reset":          "1797356400",
		"Anthropic-Ratelimit-Unified-7d-Utilization":    "0.46",
		"Anthropic-Ratelimit-Unified-7d_oi-Utilization": "0.71",
	})
	got, ok := tracker.view(auth, "c", tracker.now())
	if !ok || !got.UsageAt.Equal(testNow.Add(2*time.Minute)) || !got.CheckedAt.Equal(testNow) {
		t.Fatalf("view %+v", got)
	}
	if w, _ := got.window("seven_day"); w.UsedPercent != 46 || !w.ResetsAt.Equal(*at("2026-12-14T07:00:00Z")) {
		t.Fatalf("weekly %+v", w)
	}
	if w, _ := got.window("seven_day_overage_included"); w.UsedPercent != 71 || len(w.Models) != 1 {
		t.Fatalf("scoped must keep its model scope: %+v", w)
	}
	// The 5-hour window started after the last full read; the headers add it.
	if w, okWindow := got.window("five_hour"); !okWindow || w.UsedPercent != 97 || w.ReservePercent != minReservePercent {
		t.Fatalf("session %+v", w)
	}
	if out := tracker.ResetOutlook(auth, "claude-opus-5-5", tracker.now()); !out.Blocked || out.Basis != coreauth.ResetBasisNearLimit {
		t.Fatalf("outlook %+v", out)
	}
	// An older live report never overrides a newer read.
	stale := claudeAuthWithSignals("c", testNow.Add(-time.Hour), map[string]string{"Anthropic-Ratelimit-Unified-7d-Utilization": "0.01"})
	if again, _ := tracker.view(stale, "c", tracker.now()); again.windowUsed("seven_day") != 46 {
		t.Fatalf("stale overlay applied: %+v", again.Windows)
	}
	// A scoped window the read did not list cannot be scoped from headers alone.
	bare := NewTracker(ClaudeSource{})
	plain := snapshot("c", []Window{weekly(40, "2026-12-14T07:00:00Z")})
	bare.Put(plain)
	if v, _ := bare.view(auth, "c", testNow.Add(3*time.Minute)); len(v.Windows) != 2 {
		t.Fatalf("windows %+v", v.Windows)
	}
}

func (s Snapshot) windowUsed(id string) float64 {
	w, _ := s.window(id)
	return w.UsedPercent
}

// feed stores successive usage readings for one account and returns its view.
func feed(tracker *Tracker, id string, start time.Time, minutes int, used float64, extra ...Window) Snapshot {
	windows := append([]Window{{ID: "five_hour", Kind: KindSession, Label: "5-hour limit", UsedPercent: used, ResetsAt: at("2026-12-10T19:00:00Z")}}, extra...)
	s := snapshot(id, windows)
	s.CheckedAt = start.Add(time.Duration(minutes) * time.Minute)
	s.UsageAt = s.CheckedAt
	tracker.Put(s)
	view, _ := tracker.view(nil, id, s.CheckedAt)
	return view
}

func TestReserveFollowsMeasuredPaceNotPlanName(t *testing.T) {
	tracker := NewTracker()
	week := weekly(40, "2026-12-14T07:00:00Z")
	// The same ten minutes of work: the small plan's window fills four times as fast.
	feed(tracker, "small", testNow, 0, 49, week)
	feed(tracker, "small", testNow, 5, 50, week)
	small := feed(tracker, "small", testNow, 15, 70, week)
	feed(tracker, "large", testNow, 0, 49, week)
	feed(tracker, "large", testNow, 5, 50, week)
	large := feed(tracker, "large", testNow, 15, 55, week)

	smallWindow, _ := small.window("five_hour")
	largeWindow, _ := large.window("five_hour")
	if smallWindow.BurnPercentPerMinute != 2 || smallWindow.ReservePercent != 40 {
		t.Fatalf("small plan %+v", smallWindow)
	}
	if largeWindow.BurnPercentPerMinute != 0.5 || largeWindow.ReservePercent != 10 {
		t.Fatalf("large plan %+v", largeWindow)
	}
	now := testNow.Add(15 * time.Minute)
	// 70% used: the fast-filling account stops taking new sessions, the slow one does not.
	if out := outlookFor(small, "m", false, now); !out.Blocked || out.Basis != coreauth.ResetBasisNearLimit || out.BasisID != "five_hour" {
		t.Fatalf("small outlook %+v", out)
	}
	// The slow one reaches the same 70% at its own pace and still takes them.
	large70 := feed(tracker, "large", testNow, 45, 70, week)
	if out := outlookFor(large70, "m", false, testNow.Add(45*time.Minute)); out.Blocked {
		t.Fatalf("large outlook %+v", out)
	}
}

// weeklyOnly stores successive readings of an account whose only limit is weekly.
func weeklyOnly(tracker *Tracker, id string, minutes int, used float64) Snapshot {
	s := snapshot(id, []Window{weekly(used, "2026-12-14T07:00:00Z")})
	s.CheckedAt = testNow.Add(time.Duration(minutes) * time.Minute)
	s.UsageAt = s.CheckedAt
	tracker.Put(s)
	view, _ := tracker.view(nil, id, s.CheckedAt)
	return view
}

func TestWeeklyWindowKeepsAReserveToo(t *testing.T) {
	tracker := NewTracker()
	// With no measured pace a weekly window keeps its small floor.
	idle := weeklyOnly(tracker, "idle", 0, 97)
	if w, _ := idle.window("seven_day"); w.ReservePercent != minLongReservePercent {
		t.Fatalf("idle weekly window %+v", w)
	}
	if out := outlookFor(idle, "m", false, testNow); out.Blocked || out.Basis != coreauth.ResetBasisWindowReset {
		t.Fatalf("97%% used with a 2%% reserve %+v", out)
	}
	if out := outlookFor(weeklyOnly(tracker, "idle", 30, 98.5), "m", false, testNow.Add(30*time.Minute)); !out.Blocked || out.Basis != coreauth.ResetBasisNearLimit || out.BasisID != "seven_day" {
		t.Fatalf("98.5%% used %+v", out)
	}

	// A plan whose weekly allowance is small fills it fast, so it stops taking
	// new sessions with more left: here 0.3% a minute means 6% for 20 minutes.
	weeklyOnly(tracker, "small", 0, 80)
	weeklyOnly(tracker, "small", 10, 83)
	small := weeklyOnly(tracker, "small", 20, 86)
	w, _ := small.window("seven_day")
	if w.BurnPercentPerMinute != 0.3 || w.ReservePercent != 6 {
		t.Fatalf("small weekly window %+v", w)
	}
	now := testNow.Add(20 * time.Minute)
	if out := outlookFor(small, "m", false, now); out.Blocked {
		t.Fatalf("86%% used with a 6%% reserve %+v", out)
	}
	if out := outlookFor(weeklyOnly(tracker, "small", 30, 95), "m", false, testNow.Add(30*time.Minute)); !out.Blocked || out.Basis != coreauth.ResetBasisNearLimit {
		t.Fatalf("95%% used with a fast weekly pace %+v", out)
	}

	// A used-up window outranks a nearly full one as the reason.
	both := snapshot("both", []Window{session(97, "2026-12-10T17:00:00Z"), weekly(100, "2026-12-14T07:00:00Z")})
	if out := outlookFor(both, "m", false, testNow); out.Basis != coreauth.ResetBasisExhausted || out.BasisID != "seven_day" {
		t.Fatalf("near limit and exhausted %+v", out)
	}
}

func TestBurnPaceBoundsAndFades(t *testing.T) {
	if got := reserveFor(KindSession, 0, math.Inf(1)); got != minReservePercent {
		t.Fatalf("idle reserve %v", got)
	}
	if got := reserveFor(KindSession, 10, math.Inf(1)); got != maxReservePercent {
		t.Fatalf("capped reserve %v", got)
	}
	if got := reserveFor(KindWeekly, 10, math.Inf(1)); got != maxLongReservePercent {
		t.Fatalf("capped weekly reserve %v", got)
	}
	// Nothing is kept for work that falls after the refill: five minutes
	// before a reset the reserve is a quarter of what it was, and at the
	// reset it is gone.
	if got := reserveFor(KindSession, 0, 5); got != minReservePercent/4 {
		t.Fatalf("idle reserve five minutes before the reset %v", got)
	}
	if got := reserveFor(KindSession, 1, 5); got != 5 {
		t.Fatalf("reserve at one percent a minute, five minutes before the reset %v", got)
	}
	if got := reserveFor(KindSession, 1, 0); got != 0 {
		t.Fatalf("reserve at the reset %v", got)
	}
	state := &burnState{}
	resets := at("2026-12-10T19:00:00Z")
	state.observe(testNow, 9, resets)
	state.observe(testNow.Add(30*time.Second), 30, resets) // too close together to measure
	if state.edge || state.paceAt(testNow.Add(time.Minute)) != 0 {
		t.Fatalf("pace from a sub-minute sample: %+v", state)
	}
	// The first rise only marks where measuring starts.
	state.observe(testNow.Add(5*time.Minute), 10, resets)
	if !state.edge || state.paceAt(testNow.Add(5*time.Minute)) != 0 {
		t.Fatalf("pace from the first rise: %+v", state)
	}
	state.observe(testNow.Add(15*time.Minute), 30, resets)
	if pace := state.paceAt(testNow.Add(15 * time.Minute)); pace != 2 {
		t.Fatalf("pace %v", pace)
	}
	if pace := state.paceAt(testNow.Add(15*time.Minute + burnHalfLife)); pace < 0.99 || pace > 1.01 {
		t.Fatalf("pace after one half-life %v", pace)
	}
	// A quieter stretch does not erase the learned pace at once.
	state.observe(testNow.Add(25*time.Minute), 31, resets)
	if pace := state.paceAt(testNow.Add(25 * time.Minute)); pace < 1.9 {
		t.Fatalf("pace after a quiet stretch %v", pace)
	}
	// The window rolling over restarts the measurement but keeps the pace.
	next := at("2026-12-11T00:00:00Z")
	state.observe(testNow.Add(6*time.Hour), 2, next)
	if state.used != 2 || state.edge || state.paceAt(testNow.Add(6*time.Hour)) <= 0 {
		t.Fatalf("after rollover %+v", state)
	}
}

func TestWholePercentReadingsDoNotLookLikeBursts(t *testing.T) {
	// A provider that reports whole percents: 1% every 30 minutes, sampled
	// every minute. The step must not be read as 1% in one minute.
	state := &burnState{}
	resets := at("2026-12-14T07:00:00Z")
	for minute := 0; minute <= 95; minute++ {
		state.observe(testNow.Add(time.Duration(minute)*time.Minute), float64(10+(minute+10)/30), resets)
	}
	pace := state.paceAt(testNow.Add(95 * time.Minute))
	if pace < 0.03 || pace > 0.04 {
		t.Fatalf("pace %v, want about 1/30", pace)
	}
}

func TestLiveUsageStretchesFullReads(t *testing.T) {
	source := &countingSource{done: make(chan struct{}, 16)}
	live := &liveCountingSource{countingSource: source}
	clock := testNow
	var clockMu sync.Mutex
	now := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return clock }
	advance := func(d time.Duration) { clockMu.Lock(); clock = clock.Add(d); clockMu.Unlock() }
	auth := &coreauth.Auth{ID: "claude-1", Provider: "claude"}
	creds := &fakeCreds{auths: []*coreauth.Auth{auth}}
	tracker := NewTracker(live)
	tracker.now = now
	tracker.Bind(creds, nil)
	tracker.RefreshAll(context.Background(), true)
	<-source.done

	// Usage keeps arriving on ordinary responses: no full read for 30 minutes.
	for i := 0; i < 4; i++ {
		advance(DefaultInterval + time.Minute)
		auth.Quota.ObservedAt = now()
		auth.Quota.Signals = map[string]string{"x": "y"}
		tracker.ResetOutlook(auth, "m", now())
	}
	if source.count() != 1 {
		t.Fatalf("full reads while live = %d", source.count())
	}
	advance(DefaultInterval + time.Minute)
	auth.Quota.ObservedAt = now()
	tracker.ResetOutlook(auth, "m", now())
	source.await(t)
	if source.count() != 2 {
		t.Fatalf("full reads after the live interval = %d", source.count())
	}
}

type liveCountingSource struct{ *countingSource }

func (l *liveCountingSource) Observe(auth *coreauth.Auth) ([]Window, time.Time) {
	return nil, auth.Quota.ObservedAt
}

func TestStateSurvivesARestartWithoutNewReads(t *testing.T) {
	if errConfigure := kvstore.ConfigureLocal(true, filepath.Join(t.TempDir(), "kv.db")); errConfigure != nil {
		t.Fatalf("configure kv: %v", errConfigure)
	}
	t.Cleanup(func() { _ = kvstore.ShutdownLocal() })
	ctx := context.Background()
	auth := &coreauth.Auth{ID: "claude-1", Provider: "claude"}
	creds := &fakeCreds{auths: []*coreauth.Auth{auth}}
	clock := testNow
	var clockMu sync.Mutex
	now := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return clock }
	advance := func(d time.Duration) { clockMu.Lock(); clock = clock.Add(d); clockMu.Unlock() }

	source := &countingSource{done: make(chan struct{}, 16)}
	first := NewTracker(source)
	first.now = now
	first.Bind(creds, nil)
	first.RefreshAll(ctx, true)
	<-source.done
	// Some measured pace on a session window, learned from later usage.
	first.mu.Lock()
	first.burn["claude-1|five_hour"] = &burnState{at: testNow, used: 40, rate: 1.5, rateAt: testNow}
	first.mu.Unlock()
	first.Flush(ctx)

	// A new process two minutes later restores instead of reading.
	advance(2 * time.Minute)
	fresh := &countingSource{done: make(chan struct{}, 16)}
	second := NewTracker(fresh)
	second.now = now
	second.Bind(creds, nil)
	second.Start(ctx)
	if fresh.count() != 0 {
		t.Fatalf("reads at startup with fresh stored state = %d", fresh.count())
	}
	if out := second.ResetOutlook(auth, "m", now()); !out.Known || out.Basis != coreauth.ResetBasisWindowReset {
		t.Fatalf("restored outlook %+v", out)
	}
	second.mu.RLock()
	pace := second.burn["claude-1|five_hour"]
	second.mu.RUnlock()
	if pace == nil || pace.rate != 1.5 {
		t.Fatalf("restored pace %+v", pace)
	}

	// Stored state older than the read interval is refreshed at startup.
	advance(DefaultInterval)
	stale := &countingSource{done: make(chan struct{}, 16)}
	third := NewTracker(stale)
	third.now = now
	third.Bind(creds, nil)
	third.Start(ctx)
	stale.await(t)
	if stale.count() != 1 {
		t.Fatalf("reads at startup with old stored state = %d", stale.count())
	}
}
