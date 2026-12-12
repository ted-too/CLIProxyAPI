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
	if got := messageOf("<html>Bad Gateway</html>"); got != "" {
		t.Errorf("an error page is not a message: %q", got)
	}
	if got := messageOf("upstream connect error"); got != "upstream connect error" {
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
		// A request of another conversation fails the same way, with no session to tell by.
		failed("", "a", "t2", start.Add(time.Second), 429, ""),
		// The first request is retried on another account and succeeds.
		ok("s1", "b", "t1", start.Add(2*time.Second)),
	)
	events := tracker.Recent(start.Add(time.Minute), time.Hour)
	var limit, moved *Event
	for i := range events {
		switch events[i].Kind {
		case KindRateLimited:
			if events[i].SessionID == "" {
				continue
			}
			limit = &events[i]
		case KindMoved:
			moved = &events[i]
		}
	}
	if limit == nil || limit.SessionID != "s1" || limit.Count != 1 || limit.Recovered != 1 {
		t.Fatalf("rate limit line %+v", limit)
	}
	if got := tracker.Failing(start.Add(time.Minute), 10*time.Minute); got[KindRateLimited] != 1 {
		t.Fatalf("the try that never came back is still failing: %+v", got)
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

func TestMessagesAreKeptFreeOfSecrets(t *testing.T) {
	cases := map[string]string{
		`Post "https://api.example.com/v1/messages?key=abc123&beta=true": dial tcp: i/o timeout`: `Post "https://api.example.com/v1/messages?… dial tcp: i/o timeout`,
		`invalid x-api-key sk-ant-REDACTME123 given`:                                             `invalid x-api-key [hidden] given`,
		`Authorization: Bearer abc.def.ghi rejected`:                                             `Authorization: Bearer [hidden] rejected`,
		`account someone@example.com is not allowed`:                                             `account …@example.com is not allowed`,
		`token 0123456789abcdef0123456789abcdef0123 expired`:                                     `token [hidden] expired`,
		`{"error":{"message":"Your credit balance is too low to access the API."}}`:              `Your credit balance is too low to access the API.`,
		`Get "https://user:hunter2@proxy.example.com/v1?x=1": EOF`:                               `Get "https://proxy.example.com/v1?… EOF`,
		`bad api_key=abc123 and "access_token":"zzz" here`:                                       `bad api_key=[hidden] and "access_token":[hidden] here`,
		// Host names, model names and request ids are not secrets.
		`dial tcp: lookup generativelanguage.googleapis.com: no such host`:                                `dial tcp: lookup generativelanguage.googleapis.com: no such host`,
		`model gemini-2.5-flash-preview-09-2025 not found (request 0b6a3c2e-7d1f-4e55-9a10-3f2c8d7e6b5a)`: `model gemini-2.5-flash-preview-09-2025 not found (request 0b6a3c2e-7d1f-4e55-9a10-3f2c8d7e6b5a)`,
	}
	for body, want := range cases {
		if got := messageOf(body); got != want {
			t.Errorf("messageOf(%q)\n got %q\nwant %q", body, got, want)
		}
	}
}

func TestAClientsOwnRetryThatGoesThroughIsRecovery(t *testing.T) {
	tracker := NewTracker()
	feed(tracker,
		// The client is refused twice and tries again as new requests.
		failed("s1", "a", "t1", start, 529, ""),
		failed("s1", "a", "t2", start.Add(5*time.Second), 529, ""),
		// Another conversation fails at the same time and never comes back.
		failed("s2", "a", "t3", start.Add(6*time.Second), 529, ""),
		ok("s1", "a", "t4", start.Add(10*time.Second)),
	)
	now := start.Add(time.Minute)
	var first, second *Event
	events := tracker.Recent(now, time.Hour)
	for i := range events {
		switch events[i].SessionID {
		case "s1":
			first = &events[i]
		case "s2":
			second = &events[i]
		}
	}
	if first == nil || first.Count != 2 || first.Recovered != 2 {
		t.Fatalf("the conversation that came back: %+v", first)
	}
	if second == nil || second.Recovered != 0 {
		t.Fatalf("the conversation that did not: %+v", second)
	}
	if got := tracker.Failing(now, 10*time.Minute); len(got) != 1 || got[KindOverloaded] != 1 {
		t.Fatalf("failing now %+v", got)
	}
	// What failed long ago is not failing now, however long its line has grown.
	if got := tracker.Failing(start.Add(12*time.Minute), 10*time.Minute); len(got) != 0 {
		t.Fatalf("failing after it went quiet %+v", got)
	}
}

func TestALineThatKeepsGrowingDoesNotHideOlderOnes(t *testing.T) {
	tracker := NewTracker()
	// A rate-limit line is joined every few minutes while a one-off error
	// after it grows old. Lines are then out of order by when they last
	// happened, which must not stop a repeat from joining or a success from
	// making good.
	feed(tracker,
		failed("s1", "a", "t1", start, 429, ""),
		failed("s2", "b", "t2", start.Add(time.Minute), 500, ""),
	)
	for i := 1; i <= 4; i++ {
		feed(tracker, failed("s1", "a", "tx", start.Add(time.Duration(i)*6*time.Minute), 429, ""))
	}
	feed(tracker, ok("s1", "a", "tx", start.Add(25*time.Minute)))
	events := tracker.Recent(start.Add(26*time.Minute), time.Hour)
	if len(events) != 2 {
		t.Fatalf("%d lines, want 2: %+v", len(events), events)
	}
	limit := events[0]
	// The first try is too old to be made good by a success 25 minutes on.
	if limit.Kind != KindRateLimited || limit.Count != 5 || limit.Recovered != 3 {
		t.Fatalf("rate limit line %+v", limit)
	}
}

func TestARequestTheClientGaveUpOnIsNotAProblem(t *testing.T) {
	tracker := NewTracker()
	feed(tracker,
		failed("s1", "a", "t1", start, 499, "context canceled"),
		failed("s1", "a", "t2", start.Add(time.Second), 0, `Post "https://api.example.com/v1/messages": context canceled`),
	)
	if events := tracker.Recent(start.Add(time.Minute), time.Hour); len(events) != 0 {
		t.Fatalf("listed %+v", events)
	}
	if got := tracker.Failing(start.Add(time.Minute), 10*time.Minute); len(got) != 0 {
		t.Fatalf("failing %+v", got)
	}
}

func TestARequestForAModelNobodyOffersIsKept(t *testing.T) {
	tracker := NewTracker()
	now := start
	tracker.now = func() time.Time { return now }
	tracker.NoteUnknownModel("gpt-6.3-astra")
	now = start.Add(time.Minute)
	tracker.NoteUnknownModel(" gpt-6.3-astra ")
	// The name is the client's own: a key pasted where a model belongs is
	// not kept, and neither is anything after the first word.
	tracker.NoteUnknownModel("sk-ant-REDACTED more words")
	tracker.NoteUnknownModel("")

	events := tracker.Recent(now, time.Hour)
	if len(events) != 2 {
		t.Fatalf("events %+v, want one line per model", events)
	}
	var asked Event
	for _, event := range events {
		if strings.Contains(event.Model, "abcdefghijklmnopqrstuvwxyz") || strings.Contains(event.Model, " ") {
			t.Fatalf("a key was kept as a model name: %q", event.Model)
		}
		if event.Model == "gpt-6.3-astra" {
			asked = event
		}
	}
	if asked.Kind != KindUnknownModel || asked.Count != 2 || asked.Recovered != 0 || asked.AuthIndex != "" || asked.Status != 400 {
		t.Fatalf("line for the model %+v", asked)
	}

	// Once a request for the model goes through, it is offered.
	served := ok("s", "a", "t", start.Add(2*time.Minute))
	served.Model = "gpt-6.3-astra"
	feed(tracker, served)
	for _, event := range tracker.Recent(start.Add(3*time.Minute), time.Hour) {
		if event.Model == "gpt-6.3-astra" && event.Recovered != event.Count {
			t.Fatalf("a model that is served now still reads as not offered: %+v", event)
		}
	}
}
