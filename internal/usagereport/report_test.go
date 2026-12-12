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

func TestUseWithNoModelOnRecordIsValuedAtItsProvidersAverage(t *testing.T) {
	million := int64(1_000_000)
	// On the first day nothing was tallied by model. On the second, Claude
	// served 1M of input on the big model and 3M on the small one, $13 for
	// 4M, and 1M of output on the small one for $5.
	report := Build(Inputs{
		Prices: table,
		Days: []cachehealth.UsageDay{
			{Date: "2026-12-10", Accounts: []cachehealth.UsageTally{
				{AuthID: "one", AuthIndex: "idx-one", Provider: "claude", Totals: cachehealth.Totals{Requests: 5, UncachedTokens: 8 * million, OutputTokens: 2 * million}},
				{AuthID: "other", AuthIndex: "idx-other", Provider: "codex", Totals: cachehealth.Totals{Requests: 1, UncachedTokens: million}},
			}},
			{Date: "2026-12-11",
				Accounts: []cachehealth.UsageTally{
					{AuthID: "one", AuthIndex: "idx-one", Provider: "claude", Totals: cachehealth.Totals{Requests: 4, UncachedTokens: 4 * million, OutputTokens: million}},
				},
				Models: []cachehealth.UsageTally{
					{Provider: "claude", Model: "big", Totals: cachehealth.Totals{Requests: 1, UncachedTokens: million}},
					{Provider: "claude", Model: "small", Totals: cachehealth.Totals{Requests: 3, UncachedTokens: 3 * million, OutputTokens: million}},
				}},
		},
		MonthlyCost: func(string) (float64, bool) { return 304.375, true },
	})

	// The first day's 8M of input at $3.25 a million and 2M of output at $5
	// come to $36, all of it an estimate. The second day's $18 is not.
	var unrecorded, unpriced Model
	for _, model := range report.Models {
		if model.Model == "" && model.Provider == "claude" {
			unrecorded = model
		}
		if model.Model == "" && model.Provider == "codex" {
			unpriced = model
		}
	}
	if !unrecorded.Priced || !near(unrecorded.Cost.Input, 26) || !near(unrecorded.Cost.Output, 10) || !near(unrecorded.EstimatedCost, 36) || unrecorded.UnpricedTokens != 0 || unrecorded.Requests != 5 {
		t.Fatalf("use with no model on record %+v", unrecorded)
	}
	if day := report.Days[0]; !near(day.Cost.Total, 36) || !near(day.EstimatedCost, 36) || day.Tokens.Total != 11*million {
		t.Fatalf("first day %+v", day)
	}
	if day := report.Days[1]; !near(day.Cost.Total, 18) || day.EstimatedCost != 0 {
		t.Fatalf("second day %+v", day)
	}
	// A provider with no priced use in the range has no average to go by:
	// its use is counted and costs nothing.
	if unpriced.Priced || unpriced.Cost.Total != 0 || unpriced.UnpricedTokens != million {
		t.Fatalf("use no average covers %+v", unpriced)
	}
	if total := report.Total; !near(total.Cost.Total, 54) || !near(total.EstimatedCost, 36) || total.UnpricedTokens != million || total.Requests != 10 {
		t.Fatalf("total %+v", total)
	}
	// The account is charged for both days: both could be valued.
	var account Account
	for _, candidate := range report.Accounts {
		if candidate.AuthID == "one" {
			account = candidate
		}
	}
	if !near(account.Cost.Total, 54) || !account.Estimated || account.PlanDays != 2 || account.UnpricedTokens != 0 {
		t.Fatalf("account %+v", account)
	}
}

func TestADayThatCouldNotBePricedIsNotHeldAgainstAnAccount(t *testing.T) {
	million := int64(1_000_000)
	use := cachehealth.Totals{Requests: 1, UncachedTokens: million}
	byAccount := []cachehealth.UsageTally{{AuthID: "one", AuthIndex: "idx-one", Provider: "claude", Totals: use}}
	// Three days of use. The first day's was all on a model nobody has a price for.
	report := Build(Inputs{
		Prices: table,
		Days: []cachehealth.UsageDay{
			{Date: "2026-12-10", Accounts: byAccount, Models: []cachehealth.UsageTally{{Provider: "claude", Model: "odd", Totals: use}}},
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

func TestTheOwnersPriceForAModelIsUsedBeforeTheLists(t *testing.T) {
	million := int64(1_000_000)
	use := cachehealth.Totals{Requests: 1, UncachedTokens: million, CacheReadTokens: 10 * million, OutputTokens: million}
	// The owner priced a model the list does not have, and one it does.
	own := table.WithOwn(map[string]prices.Rates{
		"odd":   {Input: 2e-06, Output: 8e-06, CacheRead: 0.5e-06, CacheWrite: 2e-06, CacheWriteLong: 2e-06},
		"small": {Input: 3e-06, Output: 3e-06, CacheRead: 3e-06, CacheWrite: 3e-06, CacheWriteLong: 3e-06},
	})
	report := Build(Inputs{
		Prices: own,
		Days: []cachehealth.UsageDay{{Date: "2026-12-12", Models: []cachehealth.UsageTally{
			{Provider: "codex", Model: "odd-high", Totals: use},
			{Provider: "claude", Model: "small", Totals: use},
			{Provider: "claude", Model: "big", Totals: use},
		}}},
	})
	found := make(map[string]Model)
	for _, model := range report.Models {
		found[model.Model] = model
	}
	// $2 of input, $5 of cache reads and $8 of output, and the report says whose price that is.
	odd := found["odd-high"]
	if !odd.Priced || !near(odd.Cost.Total, 15) || odd.UnpricedTokens != 0 || odd.OwnPrice == nil ||
		*odd.OwnPrice != (PerMillion{Input: 2, Output: 8, CacheRead: 0.5, CacheWrite: 2}) {
		t.Fatalf("a model only the owner priced %+v %+v", odd, odd.OwnPrice)
	}
	if small := found["small"]; !near(small.Cost.Total, 36) || small.OwnPrice == nil {
		t.Fatalf("a model both priced %+v", small)
	}
	if big := found["big"]; big.OwnPrice != nil || !near(big.Cost.Total, 70) {
		t.Fatalf("a model only the list priced %+v", big)
	}
}
