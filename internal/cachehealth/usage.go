package cachehealth

import (
	"context"
	"sort"
	"strings"
	"time"
)

// The day tallies the cache report reads also say how much was used. Usage
// gives them out whole, each way they are kept, so the tokens can be counted
// and priced by whoever asks.

const useKeyPrefix = "use:"

// useKey is the day-record key of one model's tally on one credential. Like
// modelKey, it is a key no credential can have.
func useKey(authID, model string) string {
	return useKeyPrefix + authID + "|" + model
}

// UsageTally is the tokens of one day for a credential, a model, or one
// model on one credential.
type UsageTally struct {
	AuthID    string
	AuthIndex string
	Provider  string
	Model     string
	Totals    Totals
	// Conversations is how many conversations began on the credential that
	// day. It is only counted on a credential's tally.
	Conversations int64
}

// UsageDay is one UTC day's tallies.
type UsageDay struct {
	Date     string
	Accounts []UsageTally
	Models   []UsageTally
	// AccountModels splits the day by model on each credential. It has
	// been kept since 2026-12-12: an older day has none, and the day it
	// began covers only part of that day's requests.
	AccountModels []UsageTally
}

// Usage returns the tallies of the last days UTC days ending today (at
// least 1, at most maxReportDays), oldest first, with a day for every date
// whether or not anything was used on it.
func (t *Tracker) Usage(ctx context.Context, now time.Time, days int) []UsageDay {
	if t == nil {
		return nil
	}
	dates, byDate, _ := t.loadRange(ctx, now, days)
	out := make([]UsageDay, 0, len(dates))
	for _, date := range dates {
		day := UsageDay{Date: date}
		for id, tally := range byDate[date] {
			if strings.HasPrefix(id, useKeyPrefix) {
				day.AccountModels = append(day.AccountModels, UsageTally{
					AuthID: tally.AuthID, AuthIndex: tally.AuthIndex, Provider: tally.Provider, Model: tally.Model, Totals: tally.Totals,
				})
				continue
			}
			if provider, model, isModel := splitModelKey(id); isModel {
				day.Models = append(day.Models, UsageTally{Provider: provider, Model: model, Totals: tally.Totals})
				continue
			}
			day.Accounts = append(day.Accounts, UsageTally{
				AuthID: id, AuthIndex: tally.AuthIndex, Provider: tally.Provider, Totals: tally.Totals, Conversations: tally.Started,
			})
		}
		for _, list := range [][]UsageTally{day.Accounts, day.Models, day.AccountModels} {
			sort.Slice(list, func(i, j int) bool {
				if list[i].Provider != list[j].Provider {
					return list[i].Provider < list[j].Provider
				}
				if list[i].AuthID != list[j].AuthID {
					return list[i].AuthID < list[j].AuthID
				}
				return list[i].Model < list[j].Model
			})
		}
		out = append(out, day)
	}
	return out
}

// loadRange returns the dates of the last days UTC days ending today and
// the tallies held for them, reading the days no longer in memory from the
// KV store. persisted reports whether there was a store to read.
func (t *Tracker) loadRange(ctx context.Context, now time.Time, days int) (dates []string, byDate map[string]map[string]dayAccount, persisted bool) {
	if days < 1 {
		days = 1
	}
	if days > maxReportDays {
		days = maxReportDays
	}
	dates = make([]string, 0, days)
	for i := days - 1; i >= 0; i-- {
		dates = append(dates, dateOf(now.AddDate(0, 0, -i)))
	}
	byDate = make(map[string]map[string]dayAccount, len(dates))
	var missing []string
	t.mu.Lock()
	for _, date := range dates {
		held, ok := t.days[date]
		if !ok {
			missing = append(missing, date)
			continue
		}
		copied := make(map[string]dayAccount, len(held))
		for id, day := range held {
			copied[id] = *day
		}
		byDate[date] = copied
	}
	t.mu.Unlock()
	persisted = loadDays(ctx, missing, byDate)
	return dates, byDate, persisted
}
