package quota

import (
	"context"
	"io"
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
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

const (
	testOpus   = "claude-opus-5-5"
	testMythos = "claude-mythos-5-2"
)

func claudeModelEntry(id, name string) string {
	return `{"type":"model","id":"` + id + `","display_name":"` + name + `","created_at":"2026-11-09T18:30:00Z","max_input_tokens":1000000,"max_tokens":128000,
 "capabilities":{"effort":{"supported":true,"low":{"supported":true},"medium":{"supported":true},"high":{"supported":true},"xhigh":{"supported":false}},
  "image_input":{"supported":true},"thinking":{"supported":true,"types":{"adaptive":{"supported":true},"disabled":{"supported":false}}}}}`
}

// claudeUpstream answers the usage read for every account and lists models
// per account: "wide" has one model more than "narrow", served on a second
// page, and "mute" cannot list its models at all.
func claudeUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/oauth/usage"):
			_, _ = io.WriteString(w, claudeUsageFixture)
		case r.URL.Path == "/v1/models":
			if r.Header.Get("anthropic-beta") != "oauth-2025-04-20" || !strings.HasPrefix(r.Header.Get("User-Agent"), "claude-cli/") {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			opus := claudeModelEntry(testOpus, "Claude Opus 5.5")
			switch account := r.Header.Get("X-Test-Auth"); {
			case account == "mute":
				w.WriteHeader(http.StatusForbidden)
			case account == "wide" && r.URL.Query().Get("after_id") == "":
				_, _ = io.WriteString(w, `{"data":[`+opus+`],"has_more":true,"last_id":"`+testOpus+`"}`)
			case account == "wide":
				_, _ = io.WriteString(w, `{"data":[`+claudeModelEntry(testMythos, "Claude Mythos 5.2")+`],"has_more":false,"last_id":"`+testMythos+`"}`)
			default:
				_, _ = io.WriteString(w, `{"data":[`+opus+`],"has_more":false,"last_id":"`+testOpus+`"}`)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

func TestAccountsReportTheirOwnModels(t *testing.T) {
	upstream := claudeUpstream(t)
	wide := &coreauth.Auth{ID: "wide", Provider: "claude"}
	narrow := &coreauth.Auth{ID: "narrow", Provider: "claude"}
	mute := &coreauth.Auth{ID: "mute", Provider: "claude"}
	creds := &fakeCreds{auths: []*coreauth.Auth{wide, narrow, mute}}
	tracker := NewTracker(ClaudeSource{BaseURL: upstream.URL})
	tracker.now = func() time.Time { return testNow }
	tracker.Bind(creds, func() *config.Config { return &config.Config{} })
	announced := make(chan string, 8)
	tracker.OnModelsChanged(func(provider string) { announced <- provider })
	tracker.RefreshAll(context.Background(), true)

	select {
	case provider := <-announced:
		if provider != "claude" {
			t.Fatalf("announced %q", provider)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a first model list must be announced")
	}

	own, withheld, known := tracker.AccountModels(wide)
	if !known || len(own) != 2 || len(withheld) != 0 {
		t.Fatalf("wide: own=%+v withheld=%v known=%v", own, withheld, known)
	}
	mythos := own[1]
	if mythos.ID != testMythos || mythos.DisplayName != "Claude Mythos 5.2" || mythos.ContextLength != 1000000 || mythos.MaxOutputTokens != 128000 ||
		strings.Join(mythos.EffortLevels, ",") != "low,medium,high" || !mythos.AdaptiveThinking || mythos.ThinkingOff || !mythos.Images || mythos.Created == 0 {
		t.Fatalf("what the provider said about the model was not kept: %+v", mythos)
	}
	// The account that does not list a model its sibling lists must not be given it.
	if own, withheld, known = tracker.AccountModels(narrow); !known || len(own) != 1 || len(withheld) != 1 || withheld[0] != testMythos {
		t.Fatalf("narrow: own=%+v withheld=%v known=%v", own, withheld, known)
	}
	// An account that cannot list its models is left as the catalogue has it.
	if _, _, known = tracker.AccountModels(mute); known {
		t.Fatal("an account with no list must be unknown")
	}

	// A second pass inside the interval asks nobody again, not even the
	// account whose list failed.
	before := len(creds.calls)
	tracker.RefreshAll(context.Background(), true)
	for _, call := range creds.calls[before:] {
		if call.URL.Path == "/v1/models" {
			t.Fatalf("model list of %s re-read inside the interval", call.Header.Get("X-Test-Auth"))
		}
	}

	// Once the wider account is disabled it withholds nothing.
	wide.Disabled = true
	tracker.RefreshAll(context.Background(), true)
	if _, withheld, _ = tracker.AccountModels(narrow); len(withheld) != 0 {
		t.Fatalf("a disabled account still withholds %v", withheld)
	}
}

// holdFixture is two accounts of one provider where only "only" can serve
// testMythos; both serve testOpus.
type holdFixture struct {
	tracker  *Tracker
	only     *coreauth.Auth
	other    *coreauth.Auth
	clock    time.Time
	mu       sync.Mutex
	released []string
	// both makes the exclusive model available on the other account too.
	both bool
}

func newHoldFixture(t *testing.T) *holdFixture {
	t.Helper()
	f := &holdFixture{
		only:  &coreauth.Auth{ID: "only", Provider: "claude"},
		other: &coreauth.Auth{ID: "other", Provider: "claude"},
		clock: testNow,
	}
	f.tracker = NewTracker()
	f.tracker.now = func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.clock }
	f.tracker.Bind(&fakeCreds{auths: []*coreauth.Auth{f.only, f.other}}, nil)
	f.tracker.BindRouting(func(authID, model string) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch model {
		case testOpus, "claude-fable-5-2":
			return true
		case testMythos:
			return authID == "only" || f.both
		}
		return false
	}, func(sessionID string) {
		f.mu.Lock()
		f.released = append(f.released, sessionID)
		f.mu.Unlock()
	})
	return f
}

func (f *holdFixture) advance(d time.Duration) {
	f.mu.Lock()
	f.clock = f.clock.Add(d)
	f.mu.Unlock()
}

func (f *holdFixture) now() time.Time { return f.tracker.now() }

// usage stores a reading of the exclusive account's limits as of now.
func (f *holdFixture) usage(sessionUsed, weeklyUsed float64) {
	s := snapshot("only", []Window{
		session(sessionUsed, "2026-12-10T19:00:00Z"),
		weekly(weeklyUsed, "2026-12-14T07:00:00Z"),
		{ID: "seven_day_overage_included", Kind: KindWeekly, Label: "Weekly Fable limit", Models: []string{"fable"}, UsedPercent: 90, ResetsAt: at("2026-12-14T07:00:00Z")},
	})
	s.CheckedAt, s.UsageAt = f.now(), f.now()
	f.tracker.Put(s)
	// Every pick and every finished request looks at the account; this is
	// that look, which is also what measures its pace.
	f.tracker.view(nil, "only", f.now())
}

func (f *holdFixture) finish(model, session string, uncached int64) {
	f.tracker.HandleUsage(context.Background(), usage.Record{
		AuthID: "only", Provider: "claude", Model: model, SessionID: session,
		Detail: usage.Detail{InputTokens: uncached},
	})
}

func (f *holdFixture) outlook(model string) coreauth.ResetOutlook {
	return f.tracker.ResetOutlook(f.only, model, f.now())
}

func TestAShareIsHeldForLiveConversationsOnlyThisAccountCanServe(t *testing.T) {
	f := newHoldFixture(t)
	// 92% of the session window used: outside the ordinary 5% reserve.
	f.usage(92, 40)
	if out := f.outlook(testOpus); out.Blocked {
		t.Fatalf("nothing is held before any exclusive conversation: %+v", out)
	}

	f.finish(testMythos, "mythos-thread", 1000)
	out := f.outlook(testOpus)
	if !out.Blocked || out.Basis != coreauth.ResetBasisHeld || out.BasisID != "five_hour" {
		t.Fatalf("work another account can serve must be kept out of the held share: %+v", out)
	}
	// The exclusive model itself, and any model with nowhere else to go, is not kept out.
	if out = f.outlook(testMythos + "(high)"); out.Blocked {
		t.Fatalf("the hold must not block the work it is for: %+v", out)
	}
	if out = f.outlook("a-name-nobody-registered"); out.Blocked {
		t.Fatalf("a model no other account is known to serve must not be turned away: %+v", out)
	}
	// A limit the exclusive model does not draw on carries no hold.
	if out = f.outlook("claude-fable-5-2"); out.Basis != coreauth.ResetBasisHeld || out.BasisID != "five_hour" {
		t.Fatalf("fable outlook %+v", out)
	}
	report := f.tracker.CachedReport("", f.now())
	for _, account := range report.Accounts {
		for _, w := range account.Windows {
			switch {
			case account.AuthID != "only" || w.ID == "seven_day_overage_included":
				if w.Hold != nil {
					t.Fatalf("%s/%s must carry no hold: %+v", account.AuthID, w.ID, w.Hold)
				}
			case w.Hold == nil || w.Hold.Conversations != 1 || len(w.Hold.Models) != 1 || w.Hold.Models[0] != testMythos:
				t.Fatalf("%s/%s hold %+v", account.AuthID, w.ID, w.Hold)
			case w.ID == "five_hour" && w.Hold.Percent != minHoldPercent, w.ID == "seven_day" && w.Hold.Percent != minLongHoldPercent:
				t.Fatalf("%s hold with no measured pace = %v", w.ID, w.Hold.Percent)
			}
		}
	}
	if order := report.Routing[0].Order; len(order) != 1 || order[0].Basis != coreauth.ResetBasisHeld || !order[0].Blocked {
		t.Fatalf("the report must show the account as held: %+v", order)
	}
	// Asked about one model, the report lists the accounts that can serve it:
	// both for the shared model, one for the exclusive model.
	other := snapshot("other", []Window{weekly(10, "2026-12-15T07:00:00Z")})
	other.CheckedAt, other.UsageAt = f.now(), f.now()
	f.tracker.Put(other)
	shared := f.tracker.CachedReport(testOpus, f.now()).Routing[0].Order
	if len(shared) != 2 || shared[0].AuthIndex != "idx-other" || shared[1].Basis != coreauth.ResetBasisHeld {
		t.Fatalf("order for a model both accounts serve: %+v", shared)
	}
	if only := f.tracker.CachedReport(testMythos, f.now()).Routing[0].Order; len(only) != 1 || only[0].AuthIndex != "idx-only" || only[0].Blocked {
		t.Fatalf("order for a model one account serves: %+v", only)
	}

	// With room left outside the held share the account takes other work again.
	f.usage(60, 40)
	if out = f.outlook(testOpus); out.Blocked {
		t.Fatalf("60%% used is outside a 10%% hold: %+v", out)
	}

	// The hold lapses once the conversation has been quiet long enough.
	f.usage(92, 40)
	f.advance(holdLiveFor + time.Minute)
	f.usage(92, 40)
	if out = f.outlook(testOpus); out.Blocked {
		t.Fatalf("a quiet conversation must stop holding quota: %+v", out)
	}

	// And it ends at once when another account can serve the model too.
	f.finish(testMythos, "mythos-thread", 1000)
	if out = f.outlook(testOpus); out.Basis != coreauth.ResetBasisHeld {
		t.Fatalf("hold not re-established: %+v", out)
	}
	f.mu.Lock()
	f.both = true
	f.mu.Unlock()
	f.finish(testMythos, "mythos-thread", 1000)
	if out = f.outlook(testOpus); out.Blocked {
		t.Fatalf("a model two accounts serve holds nothing: %+v", out)
	}
}

func TestHeldShareShrinksTowardsAReset(t *testing.T) {
	// One percent a minute of exclusive work: an hour's worth is capped at
	// half a session window, and nothing is kept for the hour after a refill.
	for left, want := range map[float64]float64{600: maxHoldPercent, 30: 30, 6: 6, 0: 0} {
		if got := holdFor(KindSession, 1, left); got != want {
			t.Fatalf("hold with %v minutes to the reset = %v, want %v", left, got, want)
		}
	}
	if got := holdFor(KindSession, 0, 30); got != minHoldPercent/2 {
		t.Fatalf("idle hold half an hour before the reset = %v", got)
	}
}

func TestHeldShareFollowsThePaceOfTheExclusiveWork(t *testing.T) {
	f := newHoldFixture(t)
	// The session window fills at half a percent a minute.
	f.usage(49, 40)
	f.advance(5 * time.Minute)
	f.usage(50, 40)
	f.advance(10 * time.Minute)
	f.usage(55, 40)

	held := func() float64 {
		view, _ := f.tracker.view(nil, "only", f.now())
		w, _ := view.window("five_hour")
		if w.Hold == nil {
			t.Fatalf("no hold on the session window: %+v", w)
		}
		return w.Hold.Percent
	}
	// All of the account's recent work was exclusive: an hour of it is 30%.
	f.finish(testMythos, "mythos-thread", 1000)
	if got := held(); got != 30 {
		t.Fatalf("hold with only exclusive work = %v, want 30", got)
	}
	// Half of it was work another account can serve: the exclusive half needs 15%.
	f.finish(testOpus, "opus-thread", 1000)
	if got := held(); got != 15 {
		t.Fatalf("hold with half exclusive work = %v, want 15", got)
	}
}

func TestBoundConversationsLeaveAHeldAccount(t *testing.T) {
	f := newHoldFixture(t)
	f.usage(92, 40)
	f.finish(testOpus, "opus-before", 1000)
	f.finish(testMythos, "mythos-thread", 1000)
	f.finish(testOpus, "opus-thread", 1000)
	f.mu.Lock()
	released := strings.Join(f.released, ",")
	f.mu.Unlock()
	// Not the exclusive conversation, and not one that finished before there
	// was anything to hold for.
	if released != "opus-thread" {
		t.Fatalf("released %q, want only the conversation another account can serve", released)
	}
	f.usage(60, 40)
	f.finish(testOpus, "opus-with-room", 1000)
	// Nor is one let go when the other account has nothing left to take it
	// with: it would only come back.
	spent := snapshot("other", []Window{weekly(100, "2026-12-15T07:00:00Z")})
	spent.CheckedAt, spent.UsageAt = f.now(), f.now()
	f.tracker.Put(spent)
	f.usage(92, 40)
	f.finish(testOpus, "opus-nowhere-to-go", 1000)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.released) != 1 {
		t.Fatalf("a conversation was let go with room on its account or none elsewhere: %v", f.released)
	}
}

func TestModelListsAndHoldsSurviveARestart(t *testing.T) {
	if errConfigure := kvstore.ConfigureLocal(true, filepath.Join(t.TempDir(), "kv.db")); errConfigure != nil {
		t.Fatalf("configure kv: %v", errConfigure)
	}
	t.Cleanup(func() { _ = kvstore.ShutdownLocal() })
	ctx := context.Background()
	upstream := claudeUpstream(t)
	wide := &coreauth.Auth{ID: "wide", Provider: "claude"}
	narrow := &coreauth.Auth{ID: "narrow", Provider: "claude"}
	creds := &fakeCreds{auths: []*coreauth.Auth{wide, narrow}}
	serves := func(authID, model string) bool { return model != testMythos || authID == "wide" }

	first := NewTracker(ClaudeSource{BaseURL: upstream.URL})
	first.now = func() time.Time { return testNow }
	first.Bind(creds, nil)
	first.BindRouting(serves, nil)
	first.RefreshAll(ctx, true)
	first.HandleUsage(ctx, usage.Record{AuthID: "wide", Provider: "claude", Model: testMythos, SessionID: "mythos-thread", Detail: usage.Detail{InputTokens: 1000}})
	first.Flush(ctx)

	// The new process is told at once which provider to register again, and
	// knows the lists and the live conversation without asking anyone.
	before := len(creds.calls)
	second := NewTracker(ClaudeSource{BaseURL: upstream.URL})
	second.now = func() time.Time { return testNow.Add(2 * time.Minute) }
	second.Bind(creds, nil)
	second.BindRouting(serves, nil)
	announced := make(chan string, 8)
	second.OnModelsChanged(func(provider string) { announced <- provider })
	second.Start(ctx)
	select {
	case provider := <-announced:
		if provider != "claude" {
			t.Fatalf("announced %q", provider)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("restored model lists must be announced")
	}
	if _, withheld, known := second.AccountModels(narrow); !known || len(withheld) != 1 || withheld[0] != testMythos {
		t.Fatalf("restored lists: withheld=%v known=%v", withheld, known)
	}
	for _, call := range creds.calls[before:] {
		if call.URL.Path == "/v1/models" {
			t.Fatalf("a stored model list was read again at startup: %s for %s", call.URL, call.Header.Get("X-Test-Auth"))
		}
	}
	view, _ := second.view(nil, "wide", second.now())
	if w, _ := view.window("five_hour"); w.Hold == nil || w.Hold.Conversations != 1 {
		t.Fatalf("the live conversation was forgotten across the restart: %+v", w)
	}
}
