package quota

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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

func TestACodexAccountIsReadLikeAnyOther(t *testing.T) {
	var path, accept string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, accept = r.URL.Path, r.Header.Get("Accept")
		_, _ = io.WriteString(w, codexUsageFixture)
	}))
	defer upstream.Close()

	creds := &fakeCreds{auths: []*coreauth.Auth{{ID: "codex-1", Provider: "codex", Label: "codex-1"}}}
	tracker := NewTracker(CodexSource{BaseURL: upstream.URL})
	tracker.now = func() time.Time { return testNow }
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
	if w := windows["primary"]; w.Kind != KindSession || w.Label != "5-hour limit" || w.UsedPercent != 42 || w.ResetsAt == nil || w.ResetsAt.Unix() != 1797050900 {
		t.Fatalf("primary window %+v", w)
	}
	if w := windows["secondary"]; w.Kind != KindWeekly || w.Label != "Weekly limit" || w.UsedPercent != 7 || w.ResetsAt == nil || w.ResetsAt.Unix() != 1797637700 {
		t.Fatalf("secondary window %+v", w)
	}
	// A model's own limit counts for that model only, and a window with no
	// reset time is given one from how long ChatGPT says is left.
	spark := windows["gpt-6-spark:primary"]
	if spark.Kind != KindWeekly || spark.Label != "GPT-6-Spark 1-day limit" || spark.ResetsAt == nil {
		t.Fatalf("model window %+v", spark)
	}
	if !spark.AppliesTo("gpt-6-spark") || spark.AppliesTo("gpt-6-astra") || !windows["primary"].AppliesTo("gpt-6-astra") {
		t.Fatalf("model window applies to the wrong models: %+v", spark)
	}
	resets := snapshots[0].BankedResets
	if len(resets) != 1 || resets[0].Count != 2 || resets[0].Usable || len(resets[0].Clears) != 2 {
		t.Fatalf("banked resets %+v", resets)
	}

	// Routing ranks it by those limits, as it does every provider's accounts.
	out := tracker.ResetOutlook(creds.auths[0], "gpt-6-astra", testNow)
	if !out.Known || out.Blocked || out.Deadline.Unix() != 1797637700 {
		t.Fatalf("outlook %+v", out)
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
	if w := windows[0]; w.ID != "primary" || w.Kind != KindSession || w.UsedPercent != 37 || w.ResetsAt == nil || !w.ResetsAt.Equal(observed.Add(10*time.Minute)) {
		t.Fatalf("primary %+v", w)
	}
	if w := windows[1]; w.ID != "secondary" || w.Kind != KindWeekly || w.UsedPercent != 45.5 || w.ResetsAt == nil || w.ResetsAt.Unix() != 1797637700 {
		t.Fatalf("secondary %+v", w)
	}
	if w, at := (CodexSource{}).Observe(&coreauth.Auth{ID: "empty"}); w != nil || !at.IsZero() {
		t.Fatalf("no signals: %+v %v", w, at)
	}
}
