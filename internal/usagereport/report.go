// Package usagereport says how much the hub served and what that would have
// cost at list prices: in all, by day, by provider, by model and by account.
//
// The accounts are subscriptions, so nothing here was billed. The cost is
// what the same tokens would have cost bought by the token, which is what
// each subscription was worth.
package usagereport

import (
	"math"
	"sort"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/cachehealth"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/prices"
)

// daysPerMonth turns a monthly price into a daily one.
const daysPerMonth = 365.25 / 12

// Tokens are token counts by how they are charged.
type Tokens struct {
	// Input is the input sent uncached, at the full price.
	Input      int64 `json:"input"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
	Output     int64 `json:"output"`
	Total      int64 `json:"total"`
}

// Cost is the list price of Tokens in US dollars, split the same way.
type Cost struct {
	Input      float64 `json:"input"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
	Output     float64 `json:"output"`
	Total      float64 `json:"total"`
}

// Figures are what a set of requests used and what that would have cost.
type Figures struct {
	Requests int64  `json:"requests"`
	Tokens   Tokens `json:"tokens"`
	Cost     Cost   `json:"cost"`
	// CacheSavings is how much more the cache reads would have cost sent as
	// plain input.
	CacheSavings float64 `json:"cache_savings"`
	// UnpricedTokens are the tokens of models nobody has a price for. They
	// are counted in Tokens and add nothing to Cost.
	UnpricedTokens int64 `json:"unpriced_tokens,omitempty"`
	// EstimatedCost is the part of Cost.Total that is not from a model's own
	// prices: use with no model on record, valued at what its provider's
	// models cost on average.
	EstimatedCost float64 `json:"estimated_cost,omitempty"`
}

func (f *Figures) add(o Figures) {
	f.Requests += o.Requests
	f.Tokens.Input += o.Tokens.Input
	f.Tokens.CacheRead += o.Tokens.CacheRead
	f.Tokens.CacheWrite += o.Tokens.CacheWrite
	f.Tokens.Output += o.Tokens.Output
	f.Cost.Input += o.Cost.Input
	f.Cost.CacheRead += o.Cost.CacheRead
	f.Cost.CacheWrite += o.Cost.CacheWrite
	f.Cost.Output += o.Cost.Output
	f.CacheSavings += o.CacheSavings
	f.UnpricedTokens += o.UnpricedTokens
	f.EstimatedCost += o.EstimatedCost
}

// sum fills in the totals and rounds money to a millionth of a dollar.
func (f Figures) sum() Figures {
	f.Tokens.Total = f.Tokens.Input + f.Tokens.CacheRead + f.Tokens.CacheWrite + f.Tokens.Output
	f.Cost.Total = f.Cost.Input + f.Cost.CacheRead + f.Cost.CacheWrite + f.Cost.Output
	for _, value := range []*float64{&f.Cost.Input, &f.Cost.CacheRead, &f.Cost.CacheWrite, &f.Cost.Output, &f.Cost.Total, &f.CacheSavings, &f.EstimatedCost} {
		*value = math.Round(*value*1e6) / 1e6
	}
	return f
}

// DayFigures are one UTC day's figures.
type DayFigures struct {
	Date string `json:"date"`
	Figures
}

// Day is one UTC day across the hub.
type Day struct {
	Date string `json:"date"`
	Figures
	// Conversations is how many conversations began that day.
	Conversations int64 `json:"conversations"`
	// Providers splits the day by provider.
	Providers []Provider `json:"providers"`
}

// Provider is one provider's share.
type Provider struct {
	Provider string `json:"provider"`
	Figures
	Conversations int64 `json:"conversations"`
}

// Model is one model's share.
type Model struct {
	Provider string `json:"provider"`
	// Model is empty for use with no model on record.
	Model string `json:"model"`
	// Priced is false when neither the price list nor the owner names the
	// model.
	Priced bool `json:"priced"`
	// OwnPrice is the owner's price for the model, when that is the one it
	// is valued at.
	OwnPrice *PerMillion `json:"own_price,omitempty"`
	Figures
	// Days are the days it was used on, oldest first.
	Days []DayFigures `json:"days"`
}

// PerMillion are a model's prices in US dollars a million tokens.
type PerMillion struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
}

// Account is one credential's share.
type Account struct {
	AuthID    string `json:"auth_id"`
	AuthIndex string `json:"auth_index"`
	Provider  string `json:"provider"`
	Label     string `json:"label,omitempty"`
	Figures
	Conversations int64 `json:"conversations"`
	// Estimated is set when some of the cost is not from the account's own
	// models: tallies by model on each account began on 2026-12-12, and
	// what an account used before that is priced at the mix of models its
	// provider served that day. EstimatedCost is that part.
	Estimated bool `json:"estimated,omitempty"`
	// MonthlyCost is what the owner said the account costs a month, and
	// PlanCost that price over PlanDays. Both are absent until the owner
	// says.
	MonthlyCost *float64 `json:"monthly_cost,omitempty"`
	PlanCost    *float64 `json:"plan_cost,omitempty"`
	// PlanDays are the days the account is charged for when its price is
	// set against its use: from its first use in the range to the range's
	// end, leaving out days when none of its use could be priced. Those
	// days add nothing to its cost, so they are not held against it.
	PlanDays int `json:"plan_days"`
	// FirstDate is the first day in the range the account was used.
	FirstDate string       `json:"first_date"`
	Days      []DayFigures `json:"days"`
}

// Prices says where the prices came from.
type Prices struct {
	Source    string     `json:"source"`
	FetchedAt *time.Time `json:"fetched_at,omitempty"`
	// Error is why the latest read of the list failed. With no FetchedAt
	// there are no prices at all and every cost is zero.
	Error string `json:"error,omitempty"`
}

// Report is the usage of a range of UTC days.
type Report struct {
	GeneratedAt time.Time `json:"generated_at"`
	FromDate    string    `json:"from_date"`
	ToDate      string    `json:"to_date"`
	Prices      Prices    `json:"prices"`
	Total       Figures   `json:"total"`
	// Conversations is how many conversations began in the range.
	Conversations int64      `json:"conversations"`
	Days          []Day      `json:"days"`
	Providers     []Provider `json:"providers"`
	Models        []Model    `json:"models"`
	Accounts      []Account  `json:"accounts"`
}

// Inputs are what a report is built from.
type Inputs struct {
	Now time.Time
	// Days are the tallies, oldest first, one for every day of the range.
	Days   []cachehealth.UsageDay
	Prices prices.Table
	// LongWriteShare is the share of a model's cache writes that are kept
	// an hour or longer, 0 to 1. It prices the writes no lifetime was named
	// for. Nil prices them all as short.
	LongWriteShare func(provider, model string) float64
	// MonthlyCost is what the owner pays for a credential a month.
	MonthlyCost func(authID string) (float64, bool)
}

// Build prices the tallies and adds them up each way.
func Build(in Inputs) Report {
	report := Report{
		GeneratedAt: in.Now.UTC(),
		Prices:      Prices{Source: prices.SourceName, Error: in.Prices.Error},
		Days:        []Day{}, Providers: []Provider{}, Models: []Model{}, Accounts: []Account{},
	}
	if !in.Prices.FetchedAt.IsZero() {
		fetched := in.Prices.FetchedAt.UTC()
		report.Prices.FetchedAt = &fetched
	}
	if len(in.Days) > 0 {
		report.FromDate, report.ToDate = in.Days[0].Date, in.Days[len(in.Days)-1].Date
	}

	type modelKey struct{ provider, model string }
	providers := make(map[string]*Provider)
	models := make(map[modelKey]*Model)
	accounts := make(map[string]*Account)
	firstDay := make(map[string]int)
	// unpricedDays counts, for each account, the days none of its use had a price.
	unpricedDays := make(map[string]int)
	// Use with no model on record is valued at what its provider's models
	// cost on average over the range. With none of those it stays unpriced.
	average := in.average()
	value := func(provider, model string, t cachehealth.Totals) (Figures, bool) {
		if mix := average[provider]; model == "" && mix != nil {
			figures := atMix(t, mix)
			figures.Requests = t.Requests
			return figures, true
		}
		return in.price(provider, model, t)
	}

	for index, day := range in.Days {
		out := Day{Date: day.Date, Providers: []Provider{}}
		dayProviders := make(map[string]*Provider)
		// rest is what each model's tally holds beyond the tallies kept by
		// model on each account: the part no account can be given exactly.
		rest := make(map[modelKey]cachehealth.Totals, len(day.Models))
		for _, tally := range withUnrecorded(day) {
			key := modelKey{tally.Provider, tally.Model}
			figures, priced := value(tally.Provider, tally.Model, tally.Totals)
			report.Total.add(figures)
			out.Figures.add(figures)
			provider := providers[tally.Provider]
			if provider == nil {
				provider = &Provider{Provider: tally.Provider}
				providers[tally.Provider] = provider
			}
			provider.Figures.add(figures)
			dayProvider := dayProviders[tally.Provider]
			if dayProvider == nil {
				dayProvider = &Provider{Provider: tally.Provider}
				dayProviders[tally.Provider] = dayProvider
			}
			dayProvider.Figures.add(figures)
			model := models[key]
			if model == nil {
				model = &Model{Provider: tally.Provider, Model: tally.Model, Priced: priced, Days: []DayFigures{}}
				if own, set := in.Prices.Own(tally.Model); set {
					model.OwnPrice = &PerMillion{Input: perMillion(own.Input), Output: perMillion(own.Output),
						CacheRead: perMillion(own.CacheRead), CacheWrite: perMillion(own.CacheWrite)}
				}
				models[key] = model
			}
			model.Figures.add(figures)
			model.Days = append(model.Days, DayFigures{Date: day.Date, Figures: figures.sum()})
			rest[key] = tally.Totals
		}

		exact := make(map[string]*Figures)
		counted := make(map[string]cachehealth.Totals)
		for _, tally := range day.AccountModels {
			figures, _ := value(tally.Provider, tally.Model, tally.Totals)
			if exact[tally.AuthID] == nil {
				exact[tally.AuthID] = &Figures{}
			}
			exact[tally.AuthID].add(figures)
			counted[tally.AuthID] = plus(counted[tally.AuthID], tally.Totals)
			key := modelKey{tally.Provider, tally.Model}
			rest[key] = minus(rest[key], tally.Totals)
		}
		restOf := make(map[string]*Figures)
		for key, totals := range rest {
			figures, _ := value(key.provider, key.model, totals)
			if restOf[key.provider] == nil {
				restOf[key.provider] = &Figures{}
			}
			restOf[key.provider].add(figures)
		}

		for _, tally := range day.Accounts {
			account := accounts[tally.AuthID]
			if account == nil {
				account = &Account{AuthID: tally.AuthID, FirstDate: day.Date, Days: []DayFigures{}}
				accounts[tally.AuthID] = account
				firstDay[tally.AuthID] = index
			}
			account.AuthIndex, account.Provider = tally.AuthIndex, tally.Provider
			var figures Figures
			if own := exact[tally.AuthID]; own != nil {
				figures = *own
			}
			if left := minus(tally.Totals, counted[tally.AuthID]); tokensOf(left).Total > 0 {
				figures.add(atMix(left, restOf[tally.Provider]))
				account.Estimated = true
			}
			figures.Requests = tally.Totals.Requests
			if figures.UnpricedTokens > 0 && figures.Cost == (Cost{}) {
				unpricedDays[tally.AuthID]++
			}
			account.Figures.add(figures)
			account.Conversations += tally.Conversations
			account.Days = append(account.Days, DayFigures{Date: day.Date, Figures: figures.sum()})

			report.Conversations += tally.Conversations
			out.Conversations += tally.Conversations
			if provider := providers[tally.Provider]; provider != nil {
				provider.Conversations += tally.Conversations
			}
			if dayProvider := dayProviders[tally.Provider]; dayProvider != nil {
				dayProvider.Conversations += tally.Conversations
			}
		}

		for _, provider := range dayProviders {
			provider.Figures = provider.Figures.sum()
			out.Providers = append(out.Providers, *provider)
		}
		sort.Slice(out.Providers, func(i, j int) bool { return out.Providers[i].Provider < out.Providers[j].Provider })
		out.Figures = out.Figures.sum()
		report.Days = append(report.Days, out)
	}

	report.Total = report.Total.sum()
	for _, provider := range providers {
		provider.Figures = provider.Figures.sum()
		report.Providers = append(report.Providers, *provider)
	}
	for _, model := range models {
		model.Figures = model.Figures.sum()
		report.Models = append(report.Models, *model)
	}
	for id, account := range accounts {
		account.Figures = account.Figures.sum()
		account.PlanDays = len(in.Days) - firstDay[id] - unpricedDays[id]
		if in.MonthlyCost != nil {
			if monthly, set := in.MonthlyCost(id); set {
				plan := math.Round(monthly*float64(account.PlanDays)/daysPerMonth*100) / 100
				account.MonthlyCost, account.PlanCost = &monthly, &plan
			}
		}
		report.Accounts = append(report.Accounts, *account)
	}
	sort.Slice(report.Providers, func(i, j int) bool {
		a, b := report.Providers[i], report.Providers[j]
		return larger(a.Figures, b.Figures, a.Provider, b.Provider)
	})
	sort.Slice(report.Models, func(i, j int) bool {
		a, b := report.Models[i], report.Models[j]
		return larger(a.Figures, b.Figures, a.Provider+"/"+a.Model, b.Provider+"/"+b.Model)
	})
	sort.Slice(report.Accounts, func(i, j int) bool {
		a, b := report.Accounts[i], report.Accounts[j]
		return larger(a.Figures, b.Figures, a.AuthID, b.AuthID)
	})
	return report
}

// larger orders by cost, then tokens, then name, largest first.
func larger(a, b Figures, nameA, nameB string) bool {
	if a.Cost.Total != b.Cost.Total {
		return a.Cost.Total > b.Cost.Total
	}
	if a.Tokens.Total != b.Tokens.Total {
		return a.Tokens.Total > b.Tokens.Total
	}
	return nameA < nameB
}

func tokensOf(t cachehealth.Totals) Tokens {
	tokens := Tokens{Input: t.UncachedTokens, CacheRead: t.CacheReadTokens, CacheWrite: t.CacheWriteTokens, Output: t.OutputTokens}
	tokens.Total = tokens.Input + tokens.CacheRead + tokens.CacheWrite + tokens.Output
	return tokens
}

// price values one model's tally. It reports whether the list names the model.
func (in Inputs) price(provider, model string, t cachehealth.Totals) (Figures, bool) {
	figures := Figures{Requests: t.Requests, Tokens: tokensOf(t)}
	figures.Tokens.Total = 0
	rates, priced := in.Prices.Rates(model)
	if !priced {
		figures.UnpricedTokens = tokensOf(t).Total
		return figures, false
	}
	// Writes with a named lifetime are priced by it. The rest are split the
	// way the model's named writes have been.
	long := float64(t.CacheWriteLongTokens)
	if unnamed := t.CacheWriteTokens - t.CacheWriteClassedTokens; unnamed > 0 && in.LongWriteShare != nil {
		long += float64(unnamed) * math.Min(1, math.Max(0, in.LongWriteShare(provider, model)))
	}
	figures.Cost = Cost{
		Input:      float64(t.UncachedTokens) * rates.Input,
		CacheRead:  float64(t.CacheReadTokens) * rates.CacheRead,
		CacheWrite: (float64(t.CacheWriteTokens)-long)*rates.CacheWrite + long*rates.CacheWriteLong,
		Output:     float64(t.OutputTokens) * rates.Output,
	}
	figures.CacheSavings = float64(t.CacheReadTokens) * (rates.Input - rates.CacheRead)
	return figures, true
}

// perMillion turns a price a token into one a million tokens, without the
// noise the multiplying leaves.
func perMillion(rate float64) float64 { return math.Round(rate*1e12) / 1e6 }

// average is what each provider's priced models cost over the whole range,
// kind by kind.
func (in Inputs) average() map[string]*Figures {
	average := make(map[string]*Figures)
	for _, day := range in.Days {
		for _, tally := range day.Models {
			if tally.Model == "" {
				continue
			}
			figures, priced := in.price(tally.Provider, tally.Model, tally.Totals)
			if !priced {
				continue
			}
			if average[tally.Provider] == nil {
				average[tally.Provider] = &Figures{}
			}
			average[tally.Provider].add(figures)
		}
	}
	return average
}

// atMix values tokens at the average prices of mix, for use that was not
// tallied by model. All of what it comes to is an estimate.
func atMix(t cachehealth.Totals, mix *Figures) Figures {
	figures := Figures{Tokens: tokensOf(t)}
	figures.Tokens.Total = 0
	if mix == nil {
		return figures
	}
	each := func(tokens, mixTokens int64, mixCost float64) float64 {
		if mixTokens <= 0 {
			return 0
		}
		return float64(tokens) * mixCost / float64(mixTokens)
	}
	figures.Cost = Cost{
		Input:      each(t.UncachedTokens, mix.Tokens.Input, mix.Cost.Input),
		CacheRead:  each(t.CacheReadTokens, mix.Tokens.CacheRead, mix.Cost.CacheRead),
		CacheWrite: each(t.CacheWriteTokens, mix.Tokens.CacheWrite, mix.Cost.CacheWrite),
		Output:     each(t.OutputTokens, mix.Tokens.Output, mix.Cost.Output),
	}
	figures.EstimatedCost = figures.Cost.Input + figures.Cost.CacheRead + figures.Cost.CacheWrite + figures.Cost.Output
	figures.CacheSavings = each(t.CacheReadTokens, mix.Tokens.CacheRead, mix.CacheSavings)
	mixTokens := mix.Tokens.Input + mix.Tokens.CacheRead + mix.Tokens.CacheWrite + mix.Tokens.Output
	figures.UnpricedTokens = int64(each(tokensOf(t).Total, mixTokens, float64(mix.UnpricedTokens)))
	return figures
}

// withUnrecorded returns the day's tallies by model, with one more for each
// provider whose accounts used more than its models account for. Tallies by
// model began a day after tallies by account, so the first day has use with
// no model on record. It goes under an empty model name.
func withUnrecorded(day cachehealth.UsageDay) []cachehealth.UsageTally {
	used := make(map[string]cachehealth.Totals)
	for _, tally := range day.Accounts {
		used[tally.Provider] = plus(used[tally.Provider], tally.Totals)
	}
	recorded := make(map[string]cachehealth.Totals)
	for _, tally := range day.Models {
		recorded[tally.Provider] = plus(recorded[tally.Provider], tally.Totals)
	}
	models := append([]cachehealth.UsageTally(nil), day.Models...)
	for provider, totals := range used {
		left := minus(totals, recorded[provider])
		if tokensOf(left).Total == 0 {
			continue
		}
		merged := false
		for i := range models {
			if models[i].Provider == provider && models[i].Model == "" {
				models[i].Totals = plus(models[i].Totals, left)
				merged = true
			}
		}
		if !merged {
			models = append(models, cachehealth.UsageTally{Provider: provider, Totals: left})
		}
	}
	sort.SliceStable(models, func(i, j int) bool {
		if models[i].Provider != models[j].Provider {
			return models[i].Provider < models[j].Provider
		}
		return models[i].Model < models[j].Model
	})
	return models
}

func plus(a, b cachehealth.Totals) cachehealth.Totals {
	a.Requests += b.Requests
	a.UncachedTokens += b.UncachedTokens
	a.CacheReadTokens += b.CacheReadTokens
	a.CacheWriteTokens += b.CacheWriteTokens
	a.CacheWriteClassedTokens += b.CacheWriteClassedTokens
	a.CacheWriteLongTokens += b.CacheWriteLongTokens
	a.OutputTokens += b.OutputTokens
	return a
}

// minus takes b from a, stopping at zero.
func minus(a, b cachehealth.Totals) cachehealth.Totals {
	a.Requests = max(0, a.Requests-b.Requests)
	a.UncachedTokens = max(0, a.UncachedTokens-b.UncachedTokens)
	a.CacheReadTokens = max(0, a.CacheReadTokens-b.CacheReadTokens)
	a.CacheWriteTokens = max(0, a.CacheWriteTokens-b.CacheWriteTokens)
	a.CacheWriteClassedTokens = max(0, a.CacheWriteClassedTokens-b.CacheWriteClassedTokens)
	a.CacheWriteLongTokens = max(0, a.CacheWriteLongTokens-b.CacheWriteLongTokens)
	a.OutputTokens = max(0, a.OutputTokens-b.OutputTokens)
	return a
}
