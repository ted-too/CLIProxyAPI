package cachehealth

import (
	"context"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

func TestUsageGivesEachDayByAccountByModelAndByBoth(t *testing.T) {
	tracker := NewTracker()
	hourLong, short := int64(9000), int64(1000)
	// A turn whose cache writes the provider named lifetimes for.
	named := claudeTurn("s1", "a", "claude-opus-5-5", start, 100, 0, 10000)
	named.Detail.CacheCreation1hTokens, named.Detail.CacheCreation5mTokens = &hourLong, &short
	// A side conversation: it is not counted as one that began.
	side := claudeTurn("s1-side", "a", "claude-haiku-5-5", start.Add(2*time.Minute), 50, 0, 0)
	side.ParentSessionID = "s1"
	feedAll(tracker,
		named,
		claudeTurn("s1", "a", "claude-opus-5-5", start.Add(time.Minute), 100, 10000, 2000),
		side,
		claudeTurn("s2", "b", "claude-opus-5-5", start.Add(3*time.Minute), 300, 0, 0),
		usage.Record{Provider: "claude", AuthID: "b", AuthIndex: "idx-b", Model: "claude-opus-5-5", RequestedAt: start.Add(4 * time.Minute),
			Detail: usage.Detail{InputTokens: 40, OutputTokens: 500}},
	)

	days := tracker.Usage(context.Background(), start.Add(time.Hour), 3)
	// A day for every date asked for, oldest first, used or not.
	if len(days) != 3 || days[0].Date != "2026-12-09" || days[2].Date != "2026-12-11" || len(days[0].Accounts)+len(days[1].Models) != 0 {
		t.Fatalf("days %+v", days)
	}
	day := days[2]

	if len(day.Accounts) != 2 || day.Accounts[0].AuthID != "a" || day.Accounts[0].AuthIndex != "idx-a" || day.Accounts[1].AuthID != "b" {
		t.Fatalf("accounts %+v", day.Accounts)
	}
	// One conversation began on each account: the side conversation and
	// the request with no conversation are not counted.
	if day.Accounts[0].Conversations != 1 || day.Accounts[1].Conversations != 1 {
		t.Fatalf("conversations %+v", day.Accounts)
	}
	a := day.Accounts[0].Totals
	if a.Requests != 3 || a.UncachedTokens != 250 || a.CacheReadTokens != 10000 || a.CacheWriteTokens != 12000 || a.OutputTokens != 1500 {
		t.Fatalf("account a %+v", a)
	}
	// Of the 12,000 written, the provider named a lifetime for 10,000, and
	// 9,000 of those were kept an hour.
	if a.CacheWriteClassedTokens != 10000 || a.CacheWriteLongTokens != 9000 {
		t.Fatalf("account a's cache writes by lifetime %+v", a)
	}

	if len(day.Models) != 2 || day.Models[0].Model != "claude-haiku-5-5" || day.Models[1].Model != "claude-opus-5-5" || day.Models[1].Totals.Requests != 4 {
		t.Fatalf("models %+v", day.Models)
	}

	// Each model on each account, which is what an account's cost needs.
	type pair struct{ auth, model string }
	requests := map[pair]int64{}
	for _, tally := range day.AccountModels {
		if tally.Provider != "claude" || tally.AuthIndex != "idx-"+tally.AuthID {
			t.Fatalf("tally %+v", tally)
		}
		requests[pair{tally.AuthID, tally.Model}] = tally.Totals.Requests
	}
	if len(requests) != 3 || requests[pair{"a", "claude-opus-5-5"}] != 2 || requests[pair{"a", "claude-haiku-5-5"}] != 1 || requests[pair{"b", "claude-opus-5-5"}] != 2 {
		t.Fatalf("by account and model %+v", requests)
	}

	// The cache report still lists two accounts and two models, no more.
	report := tracker.Report(context.Background(), start.Add(time.Hour), 0, 3)
	if len(report.Accounts) != 2 || len(report.Models) != 2 || report.Total.Requests != 5 {
		t.Fatalf("cache report accounts=%d models=%d total=%+v", len(report.Accounts), len(report.Models), report.Total)
	}
}
