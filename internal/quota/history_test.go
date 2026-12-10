package quota

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

// reading stores one usage reading for an account as a full read would.
func reading(tracker *Tracker, id string, at time.Time, windows ...Window) {
	s := snapshot(id, windows)
	s.CheckedAt, s.UsageAt = at, at
	tracker.mu.Lock()
	tracker.snapshots[id] = s
	tracker.recordLocked(s)
	tracker.mu.Unlock()
}

func historyOf(t *testing.T, report HistoryReport, label, window string) []HistoryPoint {
	t.Helper()
	for _, account := range report.Accounts {
		if account.Label != label {
			continue
		}
		for _, w := range account.Windows {
			if w.ID == window {
				return w.Points
			}
		}
	}
	t.Fatalf("no history for %s/%s in %+v", label, window, report.Accounts)
	return nil
}

func TestHistoryRecordsOnlyChanges(t *testing.T) {
	tracker := NewTracker()
	tracker.now = func() time.Time { return testNow.Add(2 * time.Hour) }
	week := "2026-12-14T07:00:00Z"
	reading(tracker, "a", testNow, weekly(40, week), Window{ID: "3p-5h", Kind: KindSession, ResetsAt: at("2026-12-10T19:00:00Z")})
	// The same numbers again, and an unused window whose reset time moved.
	reading(tracker, "a", testNow.Add(5*time.Minute), weekly(40, week), Window{ID: "3p-5h", Kind: KindSession, ResetsAt: at("2026-12-10T19:05:00Z")})
	reading(tracker, "a", testNow.Add(10*time.Minute), weekly(41.5, week), Window{ID: "3p-5h", Kind: KindSession, ResetsAt: at("2026-12-10T19:10:00Z")})
	// The window rolling over is a change even though the number is the same.
	reading(tracker, "a", testNow.Add(20*time.Minute), weekly(41.5, "2026-12-21T07:00:00Z"), Window{ID: "3p-5h", Kind: KindSession})

	report := tracker.History(context.Background(), 2, tracker.now())
	points := historyOf(t, report, "a", "seven_day")
	if len(points) != 3 || points[0].Used != 40 || points[1].Used != 41.5 || points[1].T != testNow.Add(10*time.Minute).Unix() ||
		points[2].Reset != at("2026-12-21T07:00:00Z").Unix() {
		t.Fatalf("weekly points %+v", points)
	}
	if idle := historyOf(t, report, "a", "3p-5h"); len(idle) != 1 {
		t.Fatalf("an idle window must keep one point, got %+v", idle)
	}
	if window := report.Accounts[0].Windows; window[1].ID != "seven_day" || window[1].Kind != KindWeekly || window[1].Label == "" {
		t.Fatalf("window details %+v", window)
	}
}

func TestHistorySurvivesARestart(t *testing.T) {
	if errConfigure := kvstore.ConfigureLocal(true, filepath.Join(t.TempDir(), "kv.db")); errConfigure != nil {
		t.Fatalf("configure kv: %v", errConfigure)
	}
	t.Cleanup(func() { _ = kvstore.ShutdownLocal() })
	ctx := context.Background()
	clock := testNow
	var clockMu sync.Mutex
	now := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return clock }
	week := "2026-12-14T07:00:00Z"

	first := NewTracker()
	first.now = now
	reading(first, "a", testNow.Add(-26*time.Hour), weekly(10, week))
	reading(first, "a", testNow, weekly(40, week))
	first.Flush(ctx)

	second := NewTracker()
	second.now = now
	second.Start(ctx)
	// The restored tracker knows the last reading, so repeating it adds nothing.
	reading(second, "a", testNow.Add(time.Minute), weekly(40, week))
	reading(second, "a", testNow.Add(2*time.Minute), weekly(42, week))
	report := second.History(ctx, 3, now())
	if !report.Persisted {
		t.Fatal("history must report the store as available")
	}
	points := historyOf(t, report, "a", "seven_day")
	if len(points) != 3 || points[0].Used != 10 || points[1].Used != 40 || points[2].Used != 42 {
		t.Fatalf("points across a restart %+v", points)
	}
	// A shorter span leaves the older day out.
	if points = historyOf(t, second.History(ctx, 1, now()), "a", "seven_day"); len(points) != 2 {
		t.Fatalf("one-day history %+v", points)
	}
}

func TestFinishedRequestsDriveReadsAndCachedReportDoesNot(t *testing.T) {
	source := &countingSource{done: make(chan struct{}, 16)}
	clock := testNow
	var clockMu sync.Mutex
	now := func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return clock }
	advance := func(d time.Duration) { clockMu.Lock(); clock = clock.Add(d); clockMu.Unlock() }
	auth := &coreauth.Auth{ID: "claude-1", Provider: "claude"}
	tracker := NewTracker(source)
	tracker.now = now
	tracker.Bind(&fakeCreds{auths: []*coreauth.Auth{auth}}, nil)

	// A page that only shows what is known asks no provider, however often.
	for i := 0; i < 3; i++ {
		tracker.CachedReport("", now())
	}
	if source.count() != 0 {
		t.Fatalf("cached report caused %d reads", source.count())
	}

	// A finished request reads the account it used, then not again until due.
	tracker.HandleUsage(context.Background(), usage.Record{AuthID: "claude-1"})
	source.await(t)
	tracker.HandleUsage(context.Background(), usage.Record{AuthID: "claude-1"})
	tracker.HandleUsage(context.Background(), usage.Record{AuthID: "someone-else"})
	advance(DefaultInterval - time.Second)
	tracker.HandleUsage(context.Background(), usage.Record{AuthID: "claude-1"})
	if source.count() != 1 {
		t.Fatalf("reads inside the interval = %d", source.count())
	}
	advance(2 * time.Second)
	tracker.HandleUsage(context.Background(), usage.Record{AuthID: "claude-1"})
	source.await(t)
	if source.count() != 2 {
		t.Fatalf("reads after the interval = %d", source.count())
	}
	if points := historyOf(t, tracker.History(context.Background(), 1, now()), "claude-1", "seven_day"); len(points) != 1 {
		t.Fatalf("two identical reads must leave one point, got %+v", points)
	}
}
