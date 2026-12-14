package quota

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// codexUsageFixture is a ChatGPT usage answer as a Plus account gave it on
// 2026-12-12, with a model's own limit and a banked reset added.
const codexUsageFixture = `{
  "plan_type": "plus",
  "rate_limit": {
    "allowed": true,
    "limit_reached": false,
    "primary_window": {"used_percent": 42, "limit_window_seconds": 18000, "reset_after_seconds": 17740, "reset_at": 1797050900},
    "secondary_window": {"used_percent": 7, "limit_window_seconds": 604800, "reset_after_seconds": 604540, "reset_at": 1797637700}
  },
  "code_review_rate_limit": null,
  "additional_rate_limits": [
    {"limit_name": "GPT-6-Spark", "rate_limit": {"primary_window": {"used_percent": 90, "limit_window_seconds": 86400, "reset_after_seconds": 600}}}
  ],
  "credits": {"has_credits": false, "unlimited": false, "balance": "0"},
  "rate_limit_reset_credits": {"available_count": 2, "applicable_available_count": 0}
}`

// codexModelsFixture is ChatGPT's Codex model list, cut down to what is read.
const codexModelsFixture = `{"models": [
  {"slug": "gpt-6.3-astra", "display_name": "GPT-6.3-Astra", "context_window": 272000, "minimal_client_version": "0.177.0",
   "supported_reasoning_levels": [{"effort": "low"}, {"effort": "medium"}, {"effort": "high"}], "input_modalities": ["text", "image", "audio"]},
  {"slug": "gpt-6-luna", "display_name": "GPT-6-Luna", "context_window": 272000, "input_modalities": ["text"]}
]}`

func TestACodexAccountIsReadLikeAnyOther(t *testing.T) {
	var path, accept, askedAs string
	listed := codexModelsFixture
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/backend-api/codex/models" {
			askedAs = r.URL.Query().Get("client_version")
			_, _ = io.WriteString(w, listed)
			return
		}
		if r.URL.Path != "/backend-api/wham/usage" {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		path, accept = r.URL.Path, r.Header.Get("Accept")
		_, _ = io.WriteString(w, codexUsageFixture)
	}))
	defer upstream.Close()

	creds := &fakeCreds{auths: []*coreauth.Auth{{ID: "codex-1", Provider: "codex", Label: "codex-1"}}}
	tracker := NewTracker(CodexSource{BaseURL: upstream.URL})
	now := testNow
	tracker.now = func() time.Time { return now }
	tracker.Bind(creds, func() *config.Config { return &config.Config{} })
	tracker.RefreshAll(context.Background(), true)

	if path != "/backend-api/wham/usage" || accept != "application/json" {
		t.Fatalf("usage request path=%q accept=%q", path, accept)
	}
	snapshots := tracker.Snapshots()
	if len(snapshots) != 1 || snapshots[0].Error != "" || snapshots[0].Plan != "plus" {
		t.Fatalf("snapshots %+v", snapshots)
	}
	windows := map[string]Window{}
	for _, w := range snapshots[0].Windows {
		windows[w.ID] = w
	}
	// A window is what its reported length makes it, whichever slot it is in.
	if w := windows["5h"]; w.Kind != KindSession || w.Label != "5-hour limit" || w.UsedPercent != 42 || w.ResetsAt == nil || w.ResetsAt.Unix() != 1797050900 {
		t.Fatalf("5-hour window %+v", w)
	}
	if w := windows["7d"]; w.Kind != KindWeekly || w.Label != "Weekly limit" || w.UsedPercent != 7 || w.ResetsAt == nil || w.ResetsAt.Unix() != 1797637700 {
		t.Fatalf("weekly window %+v", w)
	}
	// A model's own limit counts for that model only, and a window with no
	// reset time is given one from how long ChatGPT says is left.
	spark := windows["gpt-6-spark:1d"]
	if spark.Kind != KindWeekly || spark.Label != "GPT-6-Spark 1-day limit" || spark.ResetsAt == nil {
		t.Fatalf("model window %+v", spark)
	}
	if !spark.AppliesTo("gpt-6-spark") || spark.AppliesTo("gpt-6-astra") || !windows["5h"].AppliesTo("gpt-6-astra") {
		t.Fatalf("model window applies to the wrong models: %+v", spark)
	}
	resets := snapshots[0].BankedResets
	if len(resets) != 1 || resets[0].Count != 2 || resets[0].Usable || len(resets[0].Clears) != 2 {
		t.Fatalf("banked resets %+v", resets)
	}

	// The account says which models it has. ChatGPT only lists what the
	// asking client version can use, so it is asked as the newest.
	models, _, known := tracker.AccountModels(creds.auths[0])
	if !known || len(models) != 2 || askedAs != "999.0.0" {
		t.Fatalf("models %+v known=%v asked as %q", models, known, askedAs)
	}
	if m := models[0]; m.ID != "gpt-6.3-astra" || m.DisplayName != "GPT-6.3-Astra" || m.ContextLength != 272000 || !m.Images || strings.Join(m.EffortLevels, ",") != "low,medium,high" {
		t.Fatalf("model %+v", m)
	}
	if models[1].Images {
		t.Fatalf("a text-only model was given images: %+v", models[1])
	}
	// Nothing on the first list is dated: how long it has been there is not
	// known. A model that appears on a later list is dated from then.
	if models[0].FirstSeen != 0 || models[1].FirstSeen != 0 {
		t.Fatalf("models on the first list were dated: %+v", models)
	}
	listed = `{"models": [{"slug": "gpt-6.3-astra"}, {"slug": "gpt-6-luna"}, {"slug": "gpt-7"}]}`
	now = testNow.Add(7 * time.Hour)
	tracker.RefreshAll(context.Background(), true)
	models, _, _ = tracker.AccountModels(creds.auths[0])
	if len(models) != 3 || models[0].FirstSeen != 0 || models[2].ID != "gpt-7" || models[2].FirstSeen != now.Unix() {
		t.Fatalf("models after one appeared: %+v", models)
	}

	// Routing ranks it by those limits, as it does every provider's accounts.
	out := tracker.ResetOutlook(creds.auths[0], "gpt-6-astra", testNow)
	if !out.Known || out.Blocked || out.Deadline.Unix() != 1797637700 {
		t.Fatalf("outlook %+v", out)
	}
}

// codexWeeklyOnlyFixture is the shape of a usage answer from a plan with a
// weekly limit alone: the limit sits in the first slot and the second is empty.
const codexWeeklyOnlyFixture = `{
  "plan_type": "prolite",
  "rate_limit": {
    "primary_window": {"used_percent": 1, "limit_window_seconds": 604800, "reset_at": 1797845580},
    "secondary_window": null
  }
}`

func TestACodexLimitKeepsItsHistoryWhenThePlanMovesItToAnotherSlot(t *testing.T) {
	answer := codexUsageFixture
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/backend-api/wham/usage" {
			_, _ = io.WriteString(w, answer)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer upstream.Close()

	auth := &coreauth.Auth{ID: "codex-1", Provider: "codex", Label: "codex-1"}
	tracker := NewTracker(CodexSource{BaseURL: upstream.URL})
	now := testNow
	tracker.now = func() time.Time { return now }
	tracker.Bind(&fakeCreds{auths: []*coreauth.Auth{auth}}, func() *config.Config { return &config.Config{} })
	tracker.RefreshAll(context.Background(), true)

	// The account moves to a plan that has no 5-hour limit, and its weekly
	// limit is now reported where the 5-hour one was.
	answer = codexWeeklyOnlyFixture
	now = testNow.Add(time.Hour)
	tracker.RefreshAll(context.Background(), true)

	snapshots := tracker.Snapshots()
	if len(snapshots) != 1 || len(snapshots[0].Windows) != 1 || snapshots[0].Windows[0].ID != "7d" || snapshots[0].Windows[0].Kind != KindWeekly {
		t.Fatalf("windows after the plan changed %+v", snapshots)
	}
	report := tracker.History(context.Background(), 1, now)
	week := historyOf(t, report, "codex-1", "7d")
	if len(week) != 2 || week[0].Used != 7 || week[1].Used != 1 {
		t.Fatalf("weekly history %+v", week)
	}
	// The 5-hour limit's readings stay its own: none of the week's joins them.
	if short := historyOf(t, report, "codex-1", "5h"); len(short) != 1 || short[0].Used != 42 {
		t.Fatalf("5-hour history %+v", short)
	}

	// A response header names the limit the same way the full read does.
	auth.Quota.ObservedAt = now
	auth.Quota.Signals = map[string]string{
		"X-Codex-Primary-Used-Percent":   "2",
		"X-Codex-Primary-Window-Minutes": "10080",
		"X-Codex-Primary-Reset-At":       "1797845580",
	}
	if windows, _ := (CodexSource{}).Observe(auth); len(windows) != 1 || windows[0].ID != "7d" {
		t.Fatalf("observed %+v", windows)
	}
}

func TestCodexObserveReadsResponseHeaders(t *testing.T) {
	observed := testNow.Add(2 * time.Minute)
	auth := &coreauth.Auth{ID: "c", Provider: "codex"}
	auth.Quota.ObservedAt = observed
	auth.Quota.Signals = map[string]string{
		"X-Codex-Plan-Type":                     "plus",
		"X-Codex-Primary-Used-Percent":          "37",
		"X-Codex-Primary-Window-Minutes":        "300",
		"X-Codex-Primary-Reset-After-Seconds":   "600",
		"X-Codex-Secondary-Used-Percent":        "45.5",
		"X-Codex-Secondary-Window-Minutes":      "10080",
		"X-Codex-Secondary-Reset-At":            "1797637700",
		"X-Codex-Secondary-Reset-After-Seconds": "1",
	}
	windows, at := CodexSource{}.Observe(auth)
	if !at.Equal(observed) || len(windows) != 2 {
		t.Fatalf("observe = %+v at %v", windows, at)
	}
	// Time left is counted from when the response was seen.
	if w := windows[0]; w.ID != "5h" || w.Kind != KindSession || w.UsedPercent != 37 || w.ResetsAt == nil || !w.ResetsAt.Equal(observed.Add(10*time.Minute)) {
		t.Fatalf("5-hour window %+v", w)
	}
	if w := windows[1]; w.ID != "7d" || w.Kind != KindWeekly || w.UsedPercent != 45.5 || w.ResetsAt == nil || w.ResetsAt.Unix() != 1797637700 {
		t.Fatalf("weekly window %+v", w)
	}
	if w, at := (CodexSource{}).Observe(&coreauth.Auth{ID: "empty"}); w != nil || !at.IsZero() {
		t.Fatalf("no signals: %+v %v", w, at)
	}
}
