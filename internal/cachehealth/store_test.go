package cachehealth

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
)

func useLocalKV(t *testing.T) {
	t.Helper()
	if errConfigure := kvstore.ConfigureLocal(true, filepath.Join(t.TempDir(), "kv.db")); errConfigure != nil {
		t.Fatalf("configure kv: %v", errConfigure)
	}
	t.Cleanup(func() {
		if errShutdown := kvstore.ShutdownLocal(); errShutdown != nil {
			t.Errorf("shutdown kv: %v", errShutdown)
		}
	})
}

func trackerAt(now time.Time) *Tracker {
	tracker := NewTracker()
	tracker.now = func() time.Time { return now }
	return tracker
}

func TestTalliesSurviveARestartThroughTheKVStore(t *testing.T) {
	useLocalKV(t)
	ctx := context.Background()
	today := start.Add(10 * time.Hour) // 2026-12-11 12:00 UTC

	first := trackerAt(today)
	feedAll(first,
		claudeTurn("old", "a", "claude-opus-5-5", today.AddDate(0, 0, -3), 100, 0, 9000),
		claudeTurn("s1", "a", "claude-opus-5-5", today.Add(-2*time.Minute), 100, 0, 50000),
		claudeTurn("s1", "a", "claude-opus-5-5", today.Add(-time.Minute), 100, 50000, 2000),
	)
	if !first.Flush(ctx) {
		t.Fatal("Flush() reported no store")
	}
	// Stored days that are no longer current leave memory, and nothing is dirty.
	if _, held := first.days["2026-12-08"]; held || len(first.dirtyDays) != 0 || first.dirtySessions {
		t.Fatalf("after flush days=%v dirty=%v", first.days, first.dirtyDays)
	}
	// A second flush with nothing changed writes nothing and still succeeds.
	if !first.Flush(ctx) {
		t.Fatal("idle Flush() reported no store")
	}

	// A new process: restore, then the conversation carries on.
	second := trackerAt(today)
	second.restore(ctx)
	feedAll(second,
		// It landed on another account after the restart: a move, with its cost.
		claudeTurn("s1", "b", "claude-opus-5-5", today, 100, 0, 54000),
	)
	report := second.Report(ctx, today, 0, 7)
	if !report.Persisted || report.FromDate != "2026-12-05" || report.ToDate != "2026-12-11" {
		t.Fatalf("report window %+v", report)
	}
	conv := conversation(t, report, "s1")
	if conv.Total.Requests != 3 || conv.Moves != 1 || conv.Cold.AccountChanged != 1 || conv.ResentTokens != 54100 || conv.Verdict != VerdictMoved {
		t.Fatalf("restored conversation %+v", conv)
	}
	if report.Total.Requests != 4 || report.Moves != 1 || report.ResentTokens != 54100 {
		t.Fatalf("report totals %+v moves=%d resent=%d", report.Total, report.Moves, report.ResentTokens)
	}
	var a, b AccountReport
	for _, acct := range report.Accounts {
		switch acct.AuthID {
		case "a":
			a = acct
		case "b":
			b = acct
		}
	}
	// Account a: one request three days ago (read back from the store) and two today.
	if a.Total.Requests != 3 || len(a.Days) != 2 || a.Days[0].Date != "2026-12-08" || a.Days[0].CacheWriteTokens != 9000 || a.Days[1].Requests != 2 {
		t.Fatalf("account a %+v", a)
	}
	if b.Total.Requests != 1 || len(b.Days) != 1 || b.Days[0].Moves != 1 || b.Days[0].ResentTokens != 54100 || b.AuthIndex != "idx-b" {
		t.Fatalf("account b %+v", b)
	}
	// A one-day report leaves the older day out.
	if narrow := second.Report(ctx, today, 0, 1); narrow.Total.Requests != 3 || narrow.FromDate != "2026-12-11" {
		t.Fatalf("one-day report %+v", narrow.Total)
	}
}

func TestWithoutAKVStoreTalliesStayInMemory(t *testing.T) {
	if errShutdown := kvstore.ShutdownLocal(); errShutdown != nil {
		t.Fatalf("shutdown kv: %v", errShutdown)
	}
	ctx := context.Background()
	tracker := trackerAt(start)
	feedAll(tracker, claudeTurn("s1", "a", "claude-opus-5-5", start, 100, 0, 20000))
	if tracker.Flush(ctx) {
		t.Fatal("Flush() claimed a store")
	}
	if len(tracker.dirtyDays) != 1 || !tracker.dirtySessions {
		t.Fatal("unsaved tallies must stay marked as changed")
	}
	report := tracker.Report(ctx, start, 0, 7)
	if report.Persisted || report.Total.Requests != 1 || len(report.Conversations) != 1 {
		t.Fatalf("report %+v", report)
	}
}

func TestFlushCapsPersistedConversations(t *testing.T) {
	useLocalKV(t)
	ctx := context.Background()
	tracker := trackerAt(start.Add(time.Hour))
	for i := 0; i < persistedConversations+25; i++ {
		feedAll(tracker, claudeTurn(sessionName(i), "a", "m", start.Add(time.Duration(i)*time.Second), 100, 0, 5000))
	}
	tracker.Flush(ctx)
	restored := trackerAt(start.Add(time.Hour))
	restored.restore(ctx)
	if n := len(restored.sessions); n != persistedConversations {
		t.Fatalf("restored conversations = %d", n)
	}
	if _, ok := restored.sessions[sessionName(0)]; ok {
		t.Fatal("the oldest conversation should not have been persisted")
	}
	if _, ok := restored.sessions[sessionName(persistedConversations+24)]; !ok {
		t.Fatal("the newest conversation is missing")
	}
}

func sessionName(i int) string { return "conv-" + time.Duration(i).String() }

func TestLastCredentialSurvivesARestart(t *testing.T) {
	useLocalKV(t)
	ctx := context.Background()
	now := start.Add(10 * time.Hour)
	first := trackerAt(now)
	feedAll(first,
		claudeTurn("s1", "a", "claude-opus-5-5", now.Add(-20*time.Minute), 100, 0, 50000),
		// A later side request on another model, served by the same account.
		claudeTurn("s1", "a", "claude-haiku-5-5", now.Add(-10*time.Minute), 5000, 0, 0),
		claudeTurn("quiet", "b", "claude-opus-5-5", now.Add(-2*time.Hour), 100, 0, 50000),
	)
	if authID, ok := first.LastCredential("s1", now); !ok || authID != "a" {
		t.Fatalf("live LastCredential = %q, %v", authID, ok)
	}
	first.Flush(ctx)

	second := trackerAt(now)
	second.restore(ctx)
	if authID, ok := second.LastCredential("s1", now); !ok || authID != "a" {
		t.Fatalf("restored LastCredential = %q, %v", authID, ok)
	}
	// Quiet for longer than a cache can stay warm: rank it afresh.
	if _, ok := second.LastCredential("quiet", now); ok {
		t.Fatal("a conversation idle for two hours must not be pinned")
	}
	if _, ok := second.LastCredential("unknown", now); ok {
		t.Fatal("unknown conversation")
	}
	if _, ok := second.LastCredential("s1", now.Add(warmWindow)); ok {
		t.Fatal("the warm window must expire")
	}
}
