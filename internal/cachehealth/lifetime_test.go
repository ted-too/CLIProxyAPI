package cachehealth

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

func TestCacheLifetimeIsLearnedFromHowTurnsComeBack(t *testing.T) {
	useLocalKV(t)
	ctx := context.Background()
	tracker := NewTracker()
	// comesBack feeds conversations that pause for gap between two turns and
	// then read their prompt from cache, or do not.
	conversations := 0
	comesBack := func(gap time.Duration, warm bool) {
		for i := 0; i < minGapSamples; i++ {
			conversations++
			id := fmt.Sprintf("c%d", conversations)
			read := int64(0)
			if warm {
				read = 20000
			}
			feedAll(tracker,
				claudeTurn(id, "a", "claude-opus-5-5", start, 100, 0, 20000),
				claudeTurn(id, "a", "claude-opus-5-5", start.Add(gap), 20100-read, read, 0),
			)
		}
	}
	quiet := func(pause time.Duration) bool {
		feedAll(tracker, claudeTurn("probe", "a", "claude-opus-5-5", start.Add(3*time.Hour), 100, 0, 20000))
		_, back := tracker.LastCredential("probe", start.Add(3*time.Hour+pause))
		return back
	}

	// Until traffic shows otherwise a conversation is sent back for an hour.
	comesBack(2*time.Minute, true)
	comesBack(8*time.Minute, true)
	if !quiet(30 * time.Minute) {
		t.Fatal("with nothing learned, a conversation quiet for half an hour goes back to its account")
	}

	// Pauses of 25 minutes come back cold: the cache lasts the ten minutes
	// that were seen to work, and a conversation quiet for longer is free.
	comesBack(25*time.Minute, false)
	if quiet(30 * time.Minute) {
		t.Fatal("a conversation quiet past the learned lifetime was still sent back")
	}
	if !quiet(4 * time.Minute) {
		t.Fatal("a conversation quiet for less than the learned lifetime was not sent back")
	}

	// A provider that names the lifetime it writes with has that counted too.
	hour := int64(5000)
	record := claudeTurn("named", "a", "claude-opus-5-5", start, 100, 0, 5000)
	record.Detail.CacheCreation1hTokens = &hour
	tracker.HandleUsage(ctx, record)
	tracker.Flush(ctx)

	restarted := NewTracker()
	restarted.Start(ctx)
	lifetimes := restarted.Report(ctx, start.Add(4*time.Hour), 0, 1).CacheLifetimes
	if len(lifetimes) != 1 || lifetimes[0].Provider != "claude" || !lifetimes[0].Known || lifetimes[0].Seconds != 600 || lifetimes[0].WrittenSeconds[3600] != 5000 {
		t.Fatalf("lifetimes after a restart: %+v", lifetimes)
	}
	// A provider nobody has seen go cold stays unknown.
	feedAll(restarted,
		usage.Record{Provider: "antigravity", AuthID: "g", AuthIndex: "idx-g", Model: "gemini", SessionID: "g1", RequestedAt: start, Detail: usage.Detail{InputTokens: 20000, OutputTokens: 5}},
		usage.Record{Provider: "antigravity", AuthID: "g", AuthIndex: "idx-g", Model: "gemini", SessionID: "g1", RequestedAt: start.Add(time.Minute), Detail: usage.Detail{InputTokens: 100, CacheReadTokens: 20000, OutputTokens: 5}},
	)
	for _, lifetime := range restarted.Lifetimes() {
		if lifetime.Provider == "antigravity" && lifetime.Known {
			t.Fatalf("a lifetime was claimed from one warm turn: %+v", lifetime)
		}
	}
}
