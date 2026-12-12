package usagereport

import (
	"math"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/cachehealth"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/prices"
)

// Round prices: a dollar a million tokens is 1e-06.
var table = prices.NewTable(map[string]prices.Rates{
	"big":   {Input: 10e-06, Output: 50e-06, CacheRead: 1e-06, CacheWrite: 12e-06, CacheWriteLong: 20e-06},
	"small": {Input: 1e-06, Output: 5e-06, CacheRead: 0.1e-06, CacheWrite: 1e-06, CacheWriteLong: 1e-06},
}, time.Date(2026, 12, 12, 6, 0, 0, 0, time.UTC))

func near(got, want float64) bool { return math.Abs(got-want) < 1e-6 }

func TestBuildPricesWhatWasUsed(t *testing.T) {
	million := int64(1_000_000)
	big := cachehealth.Totals{Requests: 10, UncachedTokens: million, CacheReadTokens: 100 * million, CacheWriteTokens: 4 * million,
		CacheWriteClassedTokens: 2 * million, CacheWriteLongTokens: million, OutputTokens: 2 * million}
	small := cachehealth.Totals{Requests: 4, UncachedTokens: 3 * million, OutputTokens: million}
	odd := cachehealth.Totals{Requests: 1, UncachedTokens: 500, OutputTokens: 500}
	both := cachehealth.Totals{Requests: 15, UncachedTokens: 4*million + 500, CacheReadTokens: 100 * million, CacheWriteTokens: 4 * million,
		CacheWriteClassedTokens: 2 * million, CacheWriteLongTokens: million, OutputTokens: 3*million + 500}
	monthly := 304.375

	report := Build(Inputs{
		Now:    time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC),
		Prices: table,
		Days: []cachehealth.UsageDay{
			{Date: "2026-12-10"},
			{Date: "2026-12-11",
				Accounts: []cachehealth.UsageTally{{AuthID: "one", AuthIndex: "idx-one", Provider: "claude", Totals: both, Conversations: 3}},
				Models: []cachehealth.UsageTally{
					{Provider: "claude", Model: "big-high", Totals: big},
					{Provider: "claude", Model: "small", Totals: small},
					{Provider: "claude", Model: "odd", Totals: odd},
				},
				AccountModels: []cachehealth.UsageTally{
					{AuthID: "one", AuthIndex: "idx-one", Provider: "claude", Model: "big-high", Totals: big},
					{AuthID: "one", AuthIndex: "idx-one", Provider: "claude", Model: "small", Totals: small},
					{AuthID: "one", AuthIndex: "idx-one", Provider: "claude", Model: "odd", Totals: odd},
				}},
			{Date: "2026-12-12"},
		},
		// Half of this model's writes with a named lifetime were long ones.
		LongWriteShare: func(_, model string) float64 {
			if model == "big-high" {
				return 0.5
			}
			return 0
		},
		MonthlyCost: func(authID string) (float64, bool) { return monthly, authID == "one" },
	})

	if report.FromDate != "2026-12-10" || report.ToDate != "2026-12-12" || len(report.Days) != 3 || report.Conversations != 3 {
		t.Fatalf("range %s to %s, %d days, %d conversations", report.FromDate, report.ToDate, len(report.Days), report.Conversations)
	}
	if report.Prices.Source != "litellm" || report.Prices.FetchedAt == nil {
		t.Fatalf("prices %+v", report.Prices)
	}

	// The big model: $10 of input, $100 of cache reads, $100 of output.
	// Its 4M of cache writes: 1M named long and 1M named short, and the 2M
	// with no lifetime split evenly, so 2M at $20 and 2M at $12.
	var bigModel, oddModel Model
	for _, model := range report.Models {
		switch model.Model {
		case "big-high":
			bigModel = model
		case "odd":
			oddModel = model
		}
	}
	if cost := bigModel.Cost; !bigModel.Priced || !near(cost.Input, 10) || !near(cost.CacheRead, 100) || !near(cost.CacheWrite, 64) || !near(cost.Output, 100) || !near(cost.Total, 274) {
		t.Fatalf("big model %+v", bigModel)
	}
	// Reading 100M from cache at $1 rather than $10 saved $900.
	if !near(bigModel.CacheSavings, 900) || bigModel.Tokens.Total != 107*million || len(bigModel.Days) != 1 || bigModel.Days[0].Date != "2026-12-11" {
		t.Fatalf("big model %+v", bigModel)
	}
	// A model with no price is counted and costs nothing.
	if oddModel.Priced || oddModel.Cost.Total != 0 || oddModel.UnpricedTokens != 1000 || oddModel.Tokens.Total != 1000 {
		t.Fatalf("unpriced model %+v", oddModel)
	}
	// Models come dearest first.
	if report.Models[0].Model != "big-high" || report.Models[1].Model != "small" || report.Models[2].Model != "odd" {
		t.Fatalf("model order %+v", report.Models)
	}

	// $274 for big and $8 for small ($3 of input, $5 of output).
	if total := report.Total; !near(total.Cost.Total, 282) || total.Requests != 15 || total.Tokens.Total != 111*million+1000 || total.UnpricedTokens != 1000 {
		t.Fatalf("total %+v", total)
	}
	if day := report.Days[1]; !near(day.Cost.Total, 282) || day.Conversations != 3 || len(day.Providers) != 1 || !near(day.Providers[0].Cost.Total, 282) {
		t.Fatalf("day %+v", day)
	}
	if empty := report.Days[0]; empty.Cost.Total != 0 || len(empty.Providers) != 0 {
		t.Fatalf("a day nothing was used %+v", empty)
	}
	if len(report.Providers) != 1 || report.Providers[0].Provider != "claude" || !near(report.Providers[0].Cost.Total, 282) || report.Providers[0].Conversations != 3 {
		t.Fatalf("providers %+v", report.Providers)
	}

	// The account served all of it, tallied by model, so its cost is exact.
	// It was first used on the second of three days: a month's price over
	// the two days since is its plan cost.
	if len(report.Accounts) != 1 {
		t.Fatalf("accounts %+v", report.Accounts)
	}
	account := report.Accounts[0]
	if account.AuthIndex != "idx-one" || !near(account.Cost.Total, 282) || account.Estimated || account.Requests != 15 || account.FirstDate != "2026-12-11" {
		t.Fatalf("account %+v", account)
	}
	if account.PlanDays != 2 || account.MonthlyCost == nil || *account.MonthlyCost != monthly || account.PlanCost == nil || *account.PlanCost != 20 {
		t.Fatalf("account's price %v plan cost %v", account.MonthlyCost, account.PlanCost)
	}
}

func TestAnAccountNotTalliedByModelIsPricedAtItsProvidersMix(t *testing.T) {
	million := int64(1_000_000)
	// Two accounts shared a day that has no tallies by model on each
	// account. The provider served 3M of input on the big model and 1M on
	// the small one: $31 for 4M. One account sent 3M of it and the other 1M.
	report := Build(Inputs{
		Prices: table,
		Days: []cachehealth.UsageDay{{Date: "2026-12-08",
			Accounts: []cachehealth.UsageTally{
				{AuthID: "heavy", AuthIndex: "idx-heavy", Provider: "claude", Totals: cachehealth.Totals{Requests: 3, UncachedTokens: 3 * million}},
				{AuthID: "light", AuthIndex: "idx-light", Provider: "claude", Totals: cachehealth.Totals{Requests: 1, UncachedTokens: million}},
			},
			Models: []cachehealth.UsageTally{
				{Provider: "claude", Model: "big", Totals: cachehealth.Totals{Requests: 3, UncachedTokens: 3 * million}},
				{Provider: "claude", Model: "small", Totals: cachehealth.Totals{Requests: 1, UncachedTokens: million}},
			},
		}},
	})
	if len(report.Accounts) != 2 {
		t.Fatalf("accounts %+v", report.Accounts)
	}
	heavy, light := report.Accounts[0], report.Accounts[1]
	if heavy.AuthID != "heavy" || !heavy.Estimated || !near(heavy.Cost.Total, 23.25) || !light.Estimated || !near(light.Cost.Total, 7.75) {
		t.Fatalf("heavy %+v light %+v", heavy, light)
	}
	// The owner has not said what either costs.
	if heavy.MonthlyCost != nil || heavy.PlanCost != nil {
		t.Fatalf("a price nobody set: %+v", heavy)
	}
	if !near(report.Total.Cost.Total, 31) {
		t.Fatalf("total %+v", report.Total)
	}
}

func TestUseWithNoModelOnRecordIsCountedAndNotPriced(t *testing.T) {
	million := int64(1_000_000)
	// The account used 5M that day and only 2M of it was tallied by model.
	report := Build(Inputs{
		Prices: table,
		Days: []cachehealth.UsageDay{{Date: "2026-12-10",
			Accounts: []cachehealth.UsageTally{
				{AuthID: "one", AuthIndex: "idx-one", Provider: "claude", Totals: cachehealth.Totals{Requests: 5, UncachedTokens: 5 * million}},
			},
			Models: []cachehealth.UsageTally{
				{Provider: "claude", Model: "small", Totals: cachehealth.Totals{Requests: 2, UncachedTokens: 2 * million}},
			},
		}},
	})
	// The other 3M are in the totals, under no model, at no cost.
	if total := report.Total; total.Tokens.Total != 5*million || total.Requests != 5 || !near(total.Cost.Total, 2) || total.UnpricedTokens != 3*million {
		t.Fatalf("total %+v", total)
	}
	if len(report.Models) != 2 || report.Models[1].Model != "" || report.Models[1].Priced || report.Models[1].Tokens.Total != 3*million || report.Models[1].Cost.Total != 0 {
		t.Fatalf("models %+v", report.Models)
	}
	if day := report.Days[0]; day.Tokens.Total != 5*million || day.UnpricedTokens != 3*million {
		t.Fatalf("day %+v", day)
	}
	// The account's cost is what could be priced, and it says how much could not.
	account := report.Accounts[0]
	if account.Tokens.Total != 5*million || !near(account.Cost.Total, 2) || account.UnpricedTokens != 3*million || !account.Estimated {
		t.Fatalf("account %+v", account)
	}
}

func TestADayThatCouldNotBePricedIsNotHeldAgainstAnAccount(t *testing.T) {
	million := int64(1_000_000)
	use := cachehealth.Totals{Requests: 1, UncachedTokens: million}
	byAccount := []cachehealth.UsageTally{{AuthID: "one", AuthIndex: "idx-one", Provider: "claude", Totals: use}}
	// Three days of use. On the first, no model was recorded, so none of it has a price.
	report := Build(Inputs{
		Prices: table,
		Days: []cachehealth.UsageDay{
			{Date: "2026-12-10", Accounts: byAccount},
			{Date: "2026-12-11", Accounts: byAccount, Models: []cachehealth.UsageTally{{Provider: "claude", Model: "small", Totals: use}}},
			{Date: "2026-12-12", Accounts: byAccount, Models: []cachehealth.UsageTally{{Provider: "claude", Model: "small", Totals: use}}},
		},
		MonthlyCost: func(string) (float64, bool) { return 304.375, true },
	})
	account := report.Accounts[0]
	// Its price is set against the two days its use could be valued.
	if account.FirstDate != "2026-12-10" || account.PlanDays != 2 || account.PlanCost == nil || *account.PlanCost != 20 || !near(account.Cost.Total, 2) {
		t.Fatalf("account %+v plan cost %v", account, account.PlanCost)
	}
}
