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

func TestAnAccountThatEndsIsDrainedBeforeOnesThatRefill(t *testing.T) {
	ctx := context.Background()
	trial := &coreauth.Auth{ID: "trial", Provider: "claude"}
	tracker := NewTracker()
	clock := testNow
	tracker.now = func() time.Time { return clock }
	tracker.Bind(&fakeCreds{auths: []*coreauth.Auth{trial}}, func() *config.Config { return &config.Config{} })
	// The trial's week resets in five days; the kept account's in three.
	tracker.Put(snapshot("trial", []Window{weekly(20, "2026-12-15T14:00:00Z")}))
	tracker.Put(snapshot("kept", []Window{weekly(20, "2026-12-13T14:00:00Z")}))
	outlook := func() coreauth.ResetOutlook { return tracker.ResetOutlook(trial, "m", clock) }
	first := func() string { return tracker.CachedReport("", clock).Routing[0].Order[0].AuthIndex }

	if got := outlook(); got.Basis != coreauth.ResetBasisWindowReset || first() != "idx-kept" {
		t.Fatalf("with nothing said about the trial: %+v, first %s", got, first())
	}

	// The owner says the trial stops in two days: what it has left is lost
	// then, before the kept account's reset, so it goes first.
	ends := testNow.Add(48 * time.Hour)
	if errSet := tracker.SetEnd(ctx, trial.EnsureIndex(), &ends); errSet != nil {
		t.Fatal(errSet)
	}
	if got := outlook(); got.Basis != coreauth.ResetBasisAccountEnds || !got.Deadline.Equal(ends) {
		t.Fatalf("an account ending before its reset: %+v", got)
	}
	if got := first(); got != "idx-trial" {
		t.Fatalf("the ending account is not drained first: %s", got)
	}
	var reported Snapshot
	for _, s := range tracker.Snapshots() {
		if s.AuthID == "trial" {
			reported = s
		}
	}
	if reported.EndsAt == nil || !reported.EndsAt.Equal(ends) || !reported.EndsSet {
		t.Fatalf("the report does not carry the end: %+v", reported)
	}

	// An end after the next reset changes nothing yet: the week is lost at
	// its reset either way.
	later := testNow.Add(20 * 24 * time.Hour)
	if errSet := tracker.SetEnd(ctx, trial.EnsureIndex(), &later); errSet != nil {
		t.Fatal(errSet)
	}
	if got := outlook(); got.Basis != coreauth.ResetBasisWindowReset || first() != "idx-kept" {
		t.Fatalf("an end after the reset: %+v, first %s", got, first())
	}

	// Cleared, and it is an ordinary account again. An unknown account is refused.
	if errSet := tracker.SetEnd(ctx, trial.EnsureIndex(), &ends); errSet != nil {
		t.Fatal(errSet)
	}
	if errSet := tracker.SetEnd(ctx, trial.EnsureIndex(), nil); errSet != nil {
		t.Fatal(errSet)
	}
	if got := outlook(); got.Basis != coreauth.ResetBasisWindowReset {
		t.Fatalf("after the end was cleared: %+v", got)
	}
	if errSet := tracker.SetEnd(ctx, "nobody", &ends); errSet == nil {
		t.Fatal("an end was set on an account that does not exist")
	}
}

// codexSubscription is ChatGPT's account check, cut down to what is read:
// a free first month that renews, or the same once cancelled.
func codexSubscription(cancelled bool) string {
	cancels, willRenew := "null", "true"
	if cancelled {
		cancels, willRenew = `"2027-01-11T23:48:12+00:00"`, "false"
	}
	return `{"accounts": {
	  "other": {"entitlement": {"has_active_subscription": false}},
	  "paid": {
	    "entitlement": {"has_active_subscription": true, "expires_at": "2027-01-12T05:48:12+00:00", "renews_at": "2027-01-11T23:48:12+00:00",
	      "cancels_at": ` + cancels + `,
	      "discount": {"discount_type": "percentage", "amount": 100.0, "discount_expires_at": "2027-01-11T23:48:12+00:00"}},
	    "last_active_subscription": {"will_renew": ` + willRenew + `}
	  }}}`
}

func TestCodexSaysWhetherTheSubscriptionRenews(t *testing.T) {
	cancelled := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/backend-api/accounts/check/v4-2023-04-27":
			_, _ = io.WriteString(w, codexSubscription(cancelled))
		case "/backend-api/codex/models":
			_, _ = io.WriteString(w, codexModelsFixture)
		default:
			_, _ = io.WriteString(w, codexUsageFixture)
		}
	}))
	defer upstream.Close()

	auth := &coreauth.Auth{ID: "codex-1", Provider: "codex", Label: "codex-1"}
	tracker := NewTracker(CodexSource{BaseURL: upstream.URL})
	now := testNow
	tracker.now = func() time.Time { return now }
	tracker.Bind(&fakeCreds{auths: []*coreauth.Auth{auth}}, func() *config.Config { return &config.Config{} })
	read := func() Snapshot {
		tracker.RefreshAll(context.Background(), true)
		snapshots := tracker.Snapshots()
		if len(snapshots) != 1 {
			t.Fatalf("snapshots %+v", snapshots)
		}
		return snapshots[0]
	}
	renewal := time.Date(2027, 1, 11, 23, 48, 12, 0, time.UTC)

	// A free month that will renew: nothing ends, and the renewal that
	// follows is the first one paid for.
	got := read()
	if got.EndsAt != nil || got.Subscription == nil || got.Subscription.RenewsAt == nil || !got.Subscription.RenewsAt.Equal(renewal) ||
		got.Subscription.FreeUntil == nil || !got.Subscription.FreeUntil.Equal(renewal) {
		t.Fatalf("a renewing subscription: ends %v, %+v", got.EndsAt, got.Subscription)
	}

	// Cancelled: it ends when ChatGPT says, without the owner saying so.
	cancelled = true
	now = testNow.Add(7 * time.Hour)
	got = read()
	if got.EndsAt == nil || !got.EndsAt.Equal(renewal) || got.EndsSet || got.Subscription.RenewsAt != nil {
		t.Fatalf("a cancelled subscription: ends %v set %v, %+v", got.EndsAt, got.EndsSet, got.Subscription)
	}

	// The owner's date wins over the provider's.
	sooner := testNow.Add(72 * time.Hour)
	if errSet := tracker.SetEnd(context.Background(), auth.EnsureIndex(), &sooner); errSet != nil {
		t.Fatal(errSet)
	}
	if got = read(); got.EndsAt == nil || !got.EndsAt.Equal(sooner) || !got.EndsSet {
		t.Fatalf("the owner's end date: %v set %v", got.EndsAt, got.EndsSet)
	}
}
