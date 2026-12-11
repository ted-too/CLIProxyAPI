package cachehealth

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

var start = time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC)

// claudeTurn builds a Claude usage record. Claude reports uncached input,
// cache reads and cache writes as separate, non-overlapping counts.
func claudeTurn(session, auth, model string, at time.Time, uncached, read, write int64) usage.Record {
	return usage.Record{
		Provider: "claude", AuthID: auth, AuthIndex: "idx-" + auth, Model: model, SessionID: session, RequestedAt: at,
		Detail: usage.Detail{InputTokens: uncached, CacheReadTokens: read, CacheCreationTokens: write, OutputTokens: 500},
	}
}

func feedAll(t *Tracker, records ...usage.Record) {
	for _, record := range records {
		t.HandleUsage(context.Background(), record)
	}
}

func conversation(t *testing.T, report Report, id string) ConversationReport {
	t.Helper()
	for _, conv := range report.Conversations {
		if conv.SessionID == id {
			return conv
		}
	}
	t.Fatalf("conversation %q not in report", id)
	return ConversationReport{}
}

func TestHealthyConversationReadsItsCache(t *testing.T) {
	tracker := NewTracker()
	feedAll(tracker,
		claudeTurn("s1", "a", "claude-opus-5-5", start, 100, 0, 20000),
		claudeTurn("s1", "a", "claude-opus-5-5", start.Add(time.Minute), 100, 20000, 3000),
		claudeTurn("s1", "a", "claude-opus-5-5", start.Add(2*time.Minute), 100, 23000, 2000),
	)
	report := tracker.Report(context.Background(), start.Add(3*time.Minute), 0, 2)
	conv := conversation(t, report, "s1")
	if conv.Verdict != VerdictHealthy || conv.Moves != 0 || conv.Cold != (ColdRequests{}) || conv.CacheReporting != ReportingReadWrite {
		t.Fatalf("conversation %+v", conv)
	}
	if conv.Total.Requests != 3 || conv.Total.InputTokens != 68300 || conv.Total.CacheReadTokens != 43000 || conv.Total.CacheWriteTokens != 25000 || conv.Total.UncachedTokens != 300 {
		t.Fatalf("totals %+v", conv.Total)
	}
	if conv.Total.HitRate != 0.63 {
		t.Fatalf("hit rate %v", conv.Total.HitRate)
	}
	if len(report.Accounts) != 1 || report.Accounts[0].AuthIndex != "idx-a" || report.Accounts[0].LastHour.Requests != 3 || report.Accounts[0].Total.CacheReadTokens != 43000 {
		t.Fatalf("accounts %+v", report.Accounts)
	}
	if len(report.Findings) != 0 || report.Moves != 0 {
		t.Fatalf("findings %+v moves %d", report.Findings, report.Moves)
	}
}

func TestAccountMoveIsCountedWithItsCost(t *testing.T) {
	tracker := NewTracker()
	feedAll(tracker,
		claudeTurn("s1", "a", "claude-opus-5-5", start, 100, 0, 50000),
		claudeTurn("s1", "a", "claude-opus-5-5", start.Add(time.Minute), 100, 50000, 2000),
		// The account ran out; the next turn lands on another one and reads nothing.
		claudeTurn("s1", "b", "claude-opus-5-5", start.Add(2*time.Minute), 100, 0, 54000),
		claudeTurn("s1", "b", "claude-opus-5-5", start.Add(3*time.Minute), 100, 54000, 1000),
	)
	report := tracker.Report(context.Background(), start.Add(4*time.Minute), 0, 2)
	conv := conversation(t, report, "s1")
	if conv.Verdict != VerdictMoved || conv.Moves != 1 || conv.Cold.AccountChanged != 1 || conv.Cold.Unexplained != 0 || conv.ResentTokens != 54100 {
		t.Fatalf("conversation %+v", conv)
	}
	if len(conv.Accounts) != 2 || conv.Accounts[0] != "idx-a" || conv.Accounts[1] != "idx-b" {
		t.Fatalf("accounts %+v", conv.Accounts)
	}
	if report.Moves != 1 || report.ResentTokens != 54100 || len(report.Findings) != 0 {
		t.Fatalf("report moves=%d resent=%d findings=%+v", report.Moves, report.ResentTokens, report.Findings)
	}
}

func TestRepeatedUnexplainedColdTurnsRaiseAWarning(t *testing.T) {
	tracker := NewTracker()
	feedAll(tracker, claudeTurn("s1", "a", "claude-opus-5-5", start, 100, 0, 30000))
	for i := 1; i <= 3; i++ {
		// Same account, a minute apart, and the whole prompt is written again.
		feedAll(tracker, claudeTurn("s1", "a", "claude-opus-5-5", start.Add(time.Duration(i)*time.Minute), 100, 0, 30000+int64(i)*2000))
	}
	report := tracker.Report(context.Background(), start.Add(5*time.Minute), 0, 2)
	conv := conversation(t, report, "s1")
	if conv.Verdict != VerdictRewriting || conv.Cold.Unexplained != 3 {
		t.Fatalf("conversation %+v", conv)
	}
	// The live list gives the same verdict as the report.
	if live := tracker.Live(start.Add(5*time.Minute), time.Hour); len(live) != 1 || live[0].Verdict != VerdictRewriting || live[0].Cold.Unexplained != 3 {
		t.Fatalf("live %+v", live)
	}
	if len(report.Findings) != 1 || report.Findings[0].Code != "cache_rewriting" || report.Findings[0].SessionID != "s1" || report.Findings[0].Severity != "warning" {
		t.Fatalf("findings %+v", report.Findings)
	}
}

func TestExpectedColdTurnsAreNotFaults(t *testing.T) {
	tracker := NewTracker()
	feedAll(tracker,
		claudeTurn("idle", "a", "claude-opus-5-5", start, 100, 0, 30000),
		// Back after an hour: the provider's cache has expired.
		claudeTurn("idle", "a", "claude-opus-5-5", start.Add(time.Hour), 100, 0, 31000),
		claudeTurn("idle", "a", "claude-opus-5-5", start.Add(time.Hour+3*time.Hour), 100, 0, 32000),

		claudeTurn("compact", "a", "claude-opus-5-5", start, 100, 0, 150000),
		// Compaction replaced the history with a summary a quarter the size.
		claudeTurn("compact", "a", "claude-opus-5-5", start.Add(time.Minute), 100, 0, 30000),

		claudeTurn("side", "a", "claude-opus-5-5", start, 100, 0, 30000),
		// A side request on another model has its own cache.
		claudeTurn("side", "a", "claude-haiku-5-5", start.Add(10*time.Second), 6000, 0, 0),
		claudeTurn("side", "a", "claude-opus-5-5", start.Add(time.Minute), 100, 30000, 1000),

		claudeTurn("tiny", "a", "claude-opus-5-5", start, 900, 0, 0),
		claudeTurn("tiny", "a", "claude-opus-5-5", start.Add(time.Minute), 1200, 0, 0),
	)
	report := tracker.Report(context.Background(), start.Add(5*time.Hour), 0, 2)
	if conv := conversation(t, report, "idle"); conv.Verdict != VerdictHealthy || conv.Cold.IdleGap != 2 || conv.Cold.Unexplained != 0 {
		t.Fatalf("idle %+v", conv)
	}
	if conv := conversation(t, report, "compact"); conv.Compactions != 1 || conv.Cold != (ColdRequests{}) {
		t.Fatalf("compact %+v", conv)
	}
	if conv := conversation(t, report, "side"); conv.Cold != (ColdRequests{}) || len(conv.Models) != 2 || conv.Moves != 0 {
		t.Fatalf("side %+v", conv)
	}
	if conv := conversation(t, report, "tiny"); conv.Cold != (ColdRequests{}) || conv.CacheReporting != ReportingNone {
		t.Fatalf("tiny %+v", conv)
	}
	if len(report.Findings) != 0 {
		t.Fatalf("findings %+v", report.Findings)
	}
}

func TestProvidersWithoutCacheWritesGetNoRewriteVerdict(t *testing.T) {
	tracker := NewTracker()
	// Built with the executor's own parser, so the test follows real
	// Gemini-family accounting: the prompt count includes the cached part
	// and no cache write is ever reported.
	turn := func(i int, cached int64) usage.Record {
		payload := fmt.Sprintf(`{"response":{"usageMetadata":{"promptTokenCount":40000,"cachedContentTokenCount":%d,"candidatesTokenCount":300,"totalTokenCount":40300}}}`, cached)
		return usage.Record{
			Provider: "antigravity", AuthID: "g", AuthIndex: "idx-g", Model: "gemini-4-hydrogen-low", SessionID: "gem",
			RequestedAt: start.Add(time.Duration(i) * time.Minute),
			Detail:      helps.ParseAntigravityUsage([]byte(payload)),
		}
	}
	feedAll(tracker, turn(0, 0), turn(1, 0), turn(2, 0), turn(3, 30000))
	conv := conversation(t, tracker.Report(context.Background(), start.Add(4*time.Minute), 0, 2), "gem")
	if conv.Verdict != VerdictHealthy || conv.CacheReporting != ReportingReadOnly || conv.Total.CacheReadTokens != 30000 || conv.Total.InputTokens != 160000 {
		t.Fatalf("conversation %+v", conv)
	}
}

func TestSkipsFailuresAndRollsTheHourWindow(t *testing.T) {
	tracker := NewTracker()
	failed := claudeTurn("s1", "a", "claude-opus-5-5", start, 100, 0, 30000)
	failed.Failed = true
	noSession := claudeTurn("", "a", "claude-opus-5-5", start, 100, 0, 30000)
	feedAll(tracker, failed, noSession, claudeTurn("s2", "a", "claude-opus-5-5", start.Add(90*time.Minute), 100, 0, 10000))
	report := tracker.Report(context.Background(), start.Add(91*time.Minute), 0, 2)
	if len(report.Conversations) != 1 || report.Total.Requests != 2 {
		t.Fatalf("report %+v", report)
	}
	if acct := report.Accounts[0]; acct.Total.Requests != 2 || acct.LastHour.Requests != 1 || acct.LastHour.CacheWriteTokens != 10000 {
		t.Fatalf("account %+v", acct)
	}
	// limit keeps the most recently active conversations.
	for i := 0; i < 5; i++ {
		feedAll(tracker, claudeTurn(fmt.Sprintf("n%d", i), "a", "m", start.Add(time.Duration(100+i)*time.Minute), 100, 0, 5000))
	}
	limited := tracker.Report(context.Background(), start.Add(2*time.Hour), 2, 2)
	if len(limited.Conversations) != 2 || limited.Conversations[0].SessionID != "n4" || limited.Conversations[1].SessionID != "n3" {
		t.Fatalf("limited %+v", limited.Conversations)
	}
}

func TestSessionTableIsBounded(t *testing.T) {
	tracker := NewTracker()
	for i := 0; i < maxSessions+50; i++ {
		feedAll(tracker, claudeTurn(fmt.Sprintf("s%05d", i), "a", "m", start.Add(time.Duration(i)*time.Second), 100, 0, 5000))
	}
	if n := len(tracker.sessions); n > maxSessions {
		t.Fatalf("sessions %d", n)
	}
	if _, ok := tracker.sessions["s00000"]; ok {
		t.Fatal("oldest conversation was not evicted")
	}
}

func TestAFewColdTurnsInALongConversationAreNotARewrite(t *testing.T) {
	for _, tc := range []struct {
		unexplained, requests int64
		want                  bool
	}{
		{1, 2, false},   // one miss is never a pattern
		{2, 4, true},    // half the conversation missed
		{3, 30, true},   // one in ten
		{4, 142, false}, // a long conversation reading nearly everything from cache
		{15, 142, true}, // the same conversation missing often
	} {
		if got := rewriting(tc.unexplained, tc.requests); got != tc.want {
			t.Fatalf("rewriting(%d, %d) = %v, want %v", tc.unexplained, tc.requests, got, tc.want)
		}
	}
}

func TestUsageIsAlsoTalliedPerModel(t *testing.T) {
	tracker := NewTracker()
	feedAll(tracker,
		claudeTurn("s1", "a", "claude-opus-5-5", start, 100, 0, 30000),
		claudeTurn("s1", "a", "claude-opus-5-5", start.Add(time.Minute), 100, 30000, 2000),
		claudeTurn("s2", "b", "claude-fable-5-2", start.Add(2*time.Minute), 500, 0, 4000),
	)
	report := tracker.Report(context.Background(), start.Add(5*time.Minute), 0, 2)
	if len(report.Models) != 2 || report.Models[0].Model != "claude-opus-5-5" || report.Models[0].Total.Requests != 2 || report.Models[1].Model != "claude-fable-5-2" {
		t.Fatalf("models %+v", report.Models)
	}
	if report.Models[0].Provider != "claude" || report.Models[0].Total.HitRate <= 0 {
		t.Fatalf("model entry %+v", report.Models[0])
	}
	// Model entries share the day record with accounts but are not accounts.
	if len(report.Accounts) != 2 || report.Total.Requests != 3 {
		t.Fatalf("accounts %d total %+v", len(report.Accounts), report.Total)
	}
}

func TestLiveConversationsAndRelease(t *testing.T) {
	tracker := NewTracker()
	feedAll(tracker,
		claudeTurn("old", "a", "claude-opus-5-5", start, 100, 0, 20000),
		claudeTurn("s1", "a", "claude-opus-5-5", start.Add(50*time.Minute), 100, 0, 20000),
		claudeTurn("s1", "b", "claude-haiku-5-5", start.Add(55*time.Minute), 100, 0, 20000),
		claudeTurn("s2", "a", "claude-opus-5-5", start.Add(58*time.Minute), 100, 20000, 0),
	)
	now := start.Add(time.Hour)
	live := tracker.Live(now, 30*time.Minute)
	if len(live) != 2 || live[0].SessionID != "s2" || live[1].SessionID != "s1" {
		t.Fatalf("live %+v", live)
	}
	// One request each: the later model stands for the conversation.
	if live[1].AuthIndex != "idx-b" || live[1].Model != "claude-haiku-5-5" || live[1].Total.Requests != 2 || live[1].PromptTokens != 20100 {
		t.Fatalf("latest request of s1 %+v", live[1])
	}

	// Routing prefers the credential that served a conversation last, until
	// the owner lets it go; its next request makes it stick again.
	if authID, ok := tracker.LastCredential("s2", now); !ok || authID != "a" {
		t.Fatalf("last credential %q %v", authID, ok)
	}
	tracker.now = func() time.Time { return now }
	if provider, known := tracker.Release("s2"); !known || provider != "claude" {
		t.Fatalf("release of s2: %q %v", provider, known)
	}
	if _, known := tracker.Release("nobody"); known {
		t.Fatal("release must not know a stranger")
	}
	if _, ok := tracker.LastCredential("s2", now); ok {
		t.Fatal("a released conversation must not be held to its last credential")
	}
	// It is to go somewhere other than where it was.
	if from, ok := tracker.ReleasedFrom("s2"); !ok || from != "a" {
		t.Fatalf("released from %q %v, want a", from, ok)
	}
	if _, ok := tracker.ReleasedFrom("s1"); ok {
		t.Fatal("a conversation nobody released is not to be sent away")
	}
	// A request that was already running when it was released, and a side
	// call on another model that began before, finish afterwards. Neither
	// may send the conversation back.
	feedAll(tracker,
		claudeTurn("s2", "a", "claude-opus-5-5", now.Add(-time.Second), 100, 20000, 0),
		claudeTurn("s2", "a", "claude-haiku-5-5", now.Add(-2*time.Second), 100, 0, 0),
	)
	if authID, ok := tracker.LastCredential("s2", now.Add(time.Second)); ok {
		t.Fatalf("a request from before the release sent it back to %q", authID)
	}
	if from, ok := tracker.ReleasedFrom("s2"); !ok || from != "a" {
		t.Fatalf("a request from before the release ended the move: %q %v", from, ok)
	}
	feedAll(tracker, claudeTurn("s2", "b", "claude-opus-5-5", now.Add(time.Minute), 100, 0, 20000))
	if authID, ok := tracker.LastCredential("s2", now.Add(2*time.Minute)); !ok || authID != "b" {
		t.Fatalf("after its next request: %q %v", authID, ok)
	}
	// Having moved, it may be routed anywhere again, back included.
	if from, ok := tracker.ReleasedFrom("s2"); ok {
		t.Fatalf("still kept away from %q after it moved", from)
	}
	// A request that began before the release and finishes last of all does
	// not turn the clock back: the conversation stays where it went, and the
	// late arrival is not a move.
	before := tracker.Report(context.Background(), now.Add(2*time.Minute), 0, 2)
	feedAll(tracker, claudeTurn("s2", "a", "claude-opus-5-5", now.Add(-3*time.Second), 100, 20000, 0))
	if authID, ok := tracker.LastCredential("s2", now.Add(2*time.Minute)); !ok || authID != "b" {
		t.Fatalf("after a late finisher: %q %v", authID, ok)
	}
	after := tracker.Report(context.Background(), now.Add(2*time.Minute), 0, 2)
	if got, want := conversation(t, after, "s2").Moves, conversation(t, before, "s2").Moves; got != want {
		t.Fatalf("a late finisher counted as a move: %d, was %d", got, want)
	}

	// The model with the most requests stands for a conversation, not a
	// side call that happened to come last.
	feedAll(tracker, claudeTurn("s2", "c", "claude-haiku-5-5", now.Add(3*time.Minute), 50, 0, 0))
	for _, conv := range tracker.Live(now.Add(4*time.Minute), 30*time.Minute) {
		if conv.SessionID == "s2" && (conv.Model != "claude-opus-5-5" || conv.AuthIndex != "idx-b") {
			t.Fatalf("main model of s2 %+v", conv)
		}
	}
}

func TestASideConversationNamesItsParent(t *testing.T) {
	tracker := NewTracker()
	main := claudeTurn("claude:s1", "a", "claude-fable-5-2", start, 100, 0, 20000)
	side := claudeTurn("claude:s1:agent:x9", "a", "claude-opus-5-5", start.Add(time.Minute), 100, 0, 20000)
	side.ParentSessionID = "claude:s1"
	feedAll(tracker, main, side)
	parents := map[string]string{}
	for _, conv := range tracker.Live(start.Add(2*time.Minute), time.Hour) {
		parents[conv.SessionID] = conv.ParentSessionID
	}
	if len(parents) != 2 || parents["claude:s1"] != "" || parents["claude:s1:agent:x9"] != "claude:s1" {
		t.Fatalf("parents %+v", parents)
	}
}
