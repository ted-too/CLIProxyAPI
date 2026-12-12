package quota

import (
	"context"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestTheOwnerSaysWhatAnAccountCosts(t *testing.T) {
	ctx := context.Background()
	auth := &coreauth.Auth{ID: "paid", Provider: "claude"}
	tracker := NewTracker()
	tracker.Bind(&fakeCreds{auths: []*coreauth.Auth{auth}}, func() *config.Config { return &config.Config{} })
	tracker.Put(snapshot("paid", []Window{weekly(20, "2026-12-15T14:00:00Z")}))
	reported := func() *float64 {
		for _, s := range tracker.Snapshots() {
			if s.AuthID == "paid" {
				return s.MonthlyCost
			}
		}
		t.Fatal("the account is not reported")
		return nil
	}

	if got := reported(); got != nil {
		t.Fatalf("a cost nobody set: %v", *got)
	}
	if _, set := tracker.MonthlyCost("paid"); set {
		t.Fatal("a cost nobody set")
	}

	cost := 200.0
	if errSet := tracker.SetMonthlyCost(ctx, auth.EnsureIndex(), &cost); errSet != nil {
		t.Fatal(errSet)
	}
	if got, set := tracker.MonthlyCost("paid"); !set || got != 200 || reported() == nil || *reported() != 200 {
		t.Fatalf("after setting 200: %v %v", got, set)
	}

	// Free is a price too, and not the same as nothing said.
	free := 0.0
	if errSet := tracker.SetMonthlyCost(ctx, auth.EnsureIndex(), &free); errSet != nil {
		t.Fatal(errSet)
	}
	if got, set := tracker.MonthlyCost("paid"); !set || got != 0 || reported() == nil {
		t.Fatalf("after setting free: %v %v", got, set)
	}

	negative := -1.0
	if errSet := tracker.SetMonthlyCost(ctx, auth.EnsureIndex(), &negative); errSet == nil {
		t.Fatal("a negative cost was taken")
	}
	if errSet := tracker.SetMonthlyCost(ctx, "no-such-index", &cost); errSet == nil {
		t.Fatal("a cost was set on an account that is not there")
	}

	if errSet := tracker.SetMonthlyCost(ctx, auth.EnsureIndex(), nil); errSet != nil {
		t.Fatal(errSet)
	}
	if _, set := tracker.MonthlyCost("paid"); set || reported() != nil {
		t.Fatal("the cost was not cleared")
	}
}
