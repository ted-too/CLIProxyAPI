package problems

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

var start = time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC)

func failed(session, auth, trace string, at time.Time, status int, body string) usage.Record {
	return usage.Record{
		Provider: "claude", AuthID: auth, AuthIndex: "idx-" + auth, Model: "claude-opus-5-5", SessionID: session,
		TraceID: trace, RequestedAt: at, Failed: true, Fail: usage.Failure{StatusCode: status, Body: body},
	}
}

func ok(session, auth, trace string, at time.Time) usage.Record {
	return usage.Record{
		Provider: "claude", AuthID: auth, AuthIndex: "idx-" + auth, Model: "claude-opus-5-5", SessionID: session,
		TraceID: trace, RequestedAt: at,
	}
}

func feed(t *Tracker, records ...usage.Record) {
	for _, record := range records {
		t.HandleUsage(context.Background(), record)
	}
}

func TestFailuresAreClassifiedAndTheProvidersWordsKept(t *testing.T) {
	cases := []struct {
		fail usage.Failure
		kind string
	}{
		{usage.Failure{StatusCode: 429}, KindRateLimited},
		{usage.Failure{StatusCode: 401}, KindAuth},
		{usage.Failure{StatusCode: 403}, KindAuth},
		{usage.Failure{StatusCode: 529}, KindOverloaded},
		{usage.Failure{StatusCode: 503}, KindOverloaded},
		{usage.Failure{StatusCode: 500}, KindUpstream},
		{usage.Failure{StatusCode: 400}, KindRequest},
		{usage.Failure{StatusCode: 0}, KindNetwork},
		{usage.Failure{StatusCode: 502, Code: usage.FailureStreamTruncatedCode}, KindTruncated},
		{usage.Failure{StatusCode: 429, Code: usage.FailureRequestScopedCode}, KindRequest},
	}
	for _, tc := range cases {
		if got := kindOf(tc.fail); got != tc.kind {
			t.Errorf("%+v: kind %q, want %q", tc.fail, got, tc.kind)
		}
	}
	if got := messageOf(`{"type":"error","error":{"type":"rate_limit_error","message":"This request would exceed\n your limit."}}`); got != "This request would exceed your limit." {
		t.Errorf("message %q", got)
	}
	if got := messageOf("<html>Bad Gateway</html>"); got != "<html>Bad Gateway</html>" {
		t.Errorf("plain body %q", got)
	}
	long := messageOf(strings.Repeat("é", 400))
	if len(long) > maxMessage+len("…") || !strings.HasSuffix(long, "…") || strings.ContainsRune(long, '\uFFFD') {
		t.Errorf("long message not cut cleanly: %d bytes", len(long))
	}
}

func TestTheSameTroubleIsOneLine(t *testing.T) {
	tracker := NewTracker()
	body := `{"error":{"message":"Overloaded"}}`
	feed(tracker,
		failed("s1", "a", "t1", start, 529, body),
		failed("s1", "a", "t2", start.Add(time.Minute), 529, body),
		failed("s1", "a", "t3", start.Add(2*time.Minute), 529, body),
		// A different account, and the same one long after, are their own lines.
		failed("s1", "b", "t4", start.Add(3*time.Minute), 529, body),
		failed("s1", "a", "t5", start.Add(30*time.Minute), 529, body),
	)
	events := tracker.Recent(start.Add(31*time.Minute), time.Hour)
	if len(events) != 3 {
		t.Fatalf("%d lines, want 3: %+v", len(events), events)
	}
	first := events[2]
	if first.Count != 3 || first.Kind != KindOverloaded || first.Message != "Overloaded" || !first.At.Equal(start) || !first.LastAt.Equal(start.Add(2*time.Minute)) {
		t.Fatalf("first line %+v", first)
	}
	if events[0].AuthIndex != "idx-a" || events[0].Count != 1 || events[1].AuthIndex != "idx-b" {
		t.Fatalf("newest first: %+v", events[:2])
	}
	if got := tracker.Recent(start.Add(31*time.Minute), 5*time.Minute); len(got) != 1 {
		t.Fatalf("the last five minutes hold %d lines", len(got))
	}
}

func TestATryThatWasRetriedAndWentThroughIsRecovered(t *testing.T) {
	tracker := NewTracker()
	feed(tracker,
		failed("s1", "a", "t1", start, 429, ""),
		failed("s1", "a", "t2", start.Add(time.Second), 429, ""),
		// The first request is retried on another account and succeeds.
		ok("s1", "b", "t1", start.Add(2*time.Second)),
	)
	events := tracker.Recent(start.Add(time.Minute), time.Hour)
	var limit, moved *Event
	for i := range events {
		switch events[i].Kind {
		case KindRateLimited:
			limit = &events[i]
		case KindMoved:
			moved = &events[i]
		}
	}
	if limit == nil || limit.Count != 2 || limit.Recovered != 1 {
		t.Fatalf("rate limit line %+v", limit)
	}
	// "a" never served the conversation, so going to "b" is not a move.
	if moved != nil {
		t.Fatalf("unexpected move %+v", moved)
	}
}

func TestAConversationChangingAccountIsAMoveWithItsCause(t *testing.T) {
	tracker := NewTracker()
	feed(tracker,
		ok("s1", "a", "t1", start),
		ok("s1", "a", "t2", start.Add(time.Minute)),
		failed("s1", "a", "t3", start.Add(2*time.Minute), 429, `{"error":{"message":"limit reached"}}`),
		ok("s1", "b", "t3", start.Add(2*time.Minute+time.Second)),
		// Another conversation moves with no failure seen.
		ok("s2", "a", "t4", start.Add(3*time.Minute)),
		ok("s2", "b", "t5", start.Add(4*time.Minute)),
		// Staying put is not a move.
		ok("s2", "b", "t6", start.Add(5*time.Minute)),
	)
	var moves []Event
	for _, e := range tracker.Recent(start.Add(6*time.Minute), time.Hour) {
		if e.Kind == KindMoved {
			moves = append(moves, e)
		}
	}
	if len(moves) != 2 {
		t.Fatalf("%d moves, want 2: %+v", len(moves), moves)
	}
	quiet, caused := moves[0], moves[1]
	if caused.SessionID != "s1" || caused.FromAuthIndex != "idx-a" || caused.AuthIndex != "idx-b" || caused.Cause != KindRateLimited || caused.Status != 429 || caused.Message != "limit reached" {
		t.Fatalf("caused move %+v", caused)
	}
	if quiet.SessionID != "s2" || quiet.Cause != "" || quiet.FromAuthIndex != "idx-a" {
		t.Fatalf("quiet move %+v", quiet)
	}
}

func TestTheListIsCappedAndSurvivesARestart(t *testing.T) {
	if errConfigure := kvstore.ConfigureLocal(true, filepath.Join(t.TempDir(), "kv.db")); errConfigure != nil {
		t.Fatalf("configure kv: %v", errConfigure)
	}
	t.Cleanup(func() { _ = kvstore.ShutdownLocal() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	first := NewTracker()
	first.now = func() time.Time { return start.Add(48 * time.Hour) }
	for i := 0; i < maxEvents+25; i++ {
		// Each on its own account, so none joins another.
		feed(first, failed("", "a"+string(rune('0'+i%10))+string(rune('a'+i/10)), "", start.Add(time.Duration(i)*time.Hour/20), 500, ""))
	}
	if got := len(first.Recent(first.now(), 30*24*time.Hour)); got != maxEvents {
		t.Fatalf("%d lines held, want %d", got, maxEvents)
	}
	if !first.Flush(ctx) {
		t.Fatal("flush did not reach the store")
	}

	second := NewTracker()
	second.now = first.now
	// Something that happens before the stored list is read stays the newest.
	feed(second, failed("s9", "z", "", start.Add(47*time.Hour), 401, ""))
	second.Start(ctx)
	events := second.Recent(second.now(), 30*24*time.Hour)
	if len(events) != maxEvents || events[0].AuthIndex != "idx-z" || events[0].Kind != KindAuth {
		t.Fatalf("after a restart: %d lines, newest %+v", len(events), events[0])
	}
}
