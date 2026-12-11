package quota

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

const testScoped = "seven_day_overage_included"

// claudeResponse is the limit figures one Claude response carried. Only a
// response for a model that draws on the scoped limit reports it.
func claudeResponse(at time.Time, scoped bool) *coreauth.ModelState {
	signals := map[string]string{
		"Anthropic-Ratelimit-Unified-5h-Utilization": "0.1",
		"Anthropic-Ratelimit-Unified-7d-Utilization": "0.2",
	}
	if scoped {
		signals["Anthropic-Ratelimit-Unified-7d_oi-Utilization"] = "1.0"
	}
	return &coreauth.ModelState{Quota: coreauth.QuotaState{ObservedAt: at, Signals: signals}}
}

func TestALimitCoversTheModelsWhoseResponsesReportIt(t *testing.T) {
	if errConfigure := kvstore.ConfigureLocal(true, filepath.Join(t.TempDir(), "kv.db")); errConfigure != nil {
		t.Fatalf("configure kv: %v", errConfigure)
	}
	t.Cleanup(func() { _ = kvstore.ShutdownLocal() })
	ctx := context.Background()
	upstream := claudeUpstream(t)
	only := &coreauth.Auth{ID: "only", Provider: "claude"}
	other := &coreauth.Auth{ID: "other", Provider: "claude"}
	creds := &fakeCreds{auths: []*coreauth.Auth{only, other}}
	serves := func(authID, model string) bool { return model != testMythos || authID == "only" }
	// limits stores the account's limits with the given share of the scoped
	// one used. The provider names that limit after one model family only.
	limits := func(tracker *Tracker, scopedUsed float64) {
		s := snapshot("only", []Window{
			session(10, "2026-12-10T19:00:00Z"),
			weekly(20, "2026-12-14T07:00:00Z"),
			{ID: testScoped, Kind: KindWeekly, Label: "Weekly Fable limit", Models: []string{"fable"}, UsedPercent: scopedUsed, ResetsAt: at("2026-12-14T07:00:00Z")},
		})
		s.CheckedAt, s.UsageAt = tracker.now(), tracker.now()
		tracker.Put(s)
	}

	first := NewTracker(ClaudeSource{BaseURL: upstream.URL})
	first.now = func() time.Time { return testNow }
	first.Bind(creds, nil)
	first.BindRouting(serves, nil)
	first.RefreshAll(ctx, true)
	limits(first, 100)

	// Until a response says otherwise, the limit covers what its name says.
	if out := first.ResetOutlook(only, testMythos, testNow); out.Blocked {
		t.Fatalf("a model the limit does not name was kept out before anything reported it: %+v", out)
	}

	only.ModelStates = map[string]*coreauth.ModelState{
		testOpus:   claudeResponse(testNow, false),
		testMythos: claudeResponse(testNow, true),
	}
	out := first.ResetOutlook(only, testMythos+"(high)", testNow)
	if !out.Blocked || out.Basis != coreauth.ResetBasisExhausted || out.BasisID != testScoped {
		t.Fatalf("a model whose responses report the full limit must be out with it: %+v", out)
	}
	if out = first.ResetOutlook(only, testOpus, testNow); out.Blocked {
		t.Fatalf("a model whose responses do not report the limit is not bound by it: %+v", out)
	}

	// A conversation on the exclusive model holds a share of that limit too,
	// so the models it is named after go to the other account.
	limits(first, 97.5)
	first.HandleUsage(ctx, usage.Record{AuthID: "only", Provider: "claude", Model: testMythos, SessionID: "mythos-thread", Detail: usage.Detail{InputTokens: 1000}})
	if out = first.ResetOutlook(only, "claude-fable-5-2", testNow); out.Basis != coreauth.ResetBasisHeld || out.BasisID != testScoped {
		t.Fatalf("the limit's own models must be kept out of the share held on it: %+v", out)
	}
	if out = first.ResetOutlook(only, testOpus, testNow); out.Blocked {
		t.Fatalf("a model that does not draw on the held limit: %+v", out)
	}
	first.Flush(ctx)

	// A restart knows it without waiting for the model's next response.
	later := testNow.Add(2 * time.Minute)
	second := NewTracker(ClaudeSource{BaseURL: upstream.URL})
	second.now = func() time.Time { return later }
	only.ModelStates = nil
	second.Bind(creds, nil)
	second.BindRouting(serves, nil)
	second.Start(ctx)
	view, _ := second.view(only, "only", later)
	if w, _ := view.window(testScoped); len(w.AlsoModels) != 1 || w.AlsoModels[0] != testMythos || len(w.Models) != 1 {
		t.Fatalf("what the responses reported was forgotten across the restart: %+v", w)
	}

	// A newer response of the same model that no longer reports the limit
	// takes the model back out.
	only.ModelStates = map[string]*coreauth.ModelState{testMythos: claudeResponse(later, false)}
	view, _ = second.view(only, "only", later)
	if w, _ := view.window(testScoped); len(w.AlsoModels) != 0 {
		t.Fatalf("a model that stopped reporting the limit is still counted against it: %+v", w)
	}
}
