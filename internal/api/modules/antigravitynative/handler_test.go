package antigravitynative

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/cache"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/redisqueue"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

const (
	testModel = "gemini-test-pro"
	tokenA    = "token-account-a"
	tokenB    = "token-account-b"
)

var testSignature = strings.Repeat("QUJDREVGR0hJSktMTU5PUA", 12)

type upstreamCall struct {
	path  string
	query string
	token string
	ua    string
	body  string
}

type fakeUpstream struct {
	mu      sync.Mutex
	calls   []upstreamCall
	respond func(call upstreamCall) (int, string, string)
	server  *httptest.Server
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	f := &fakeUpstream{}
	f.respond = func(upstreamCall) (int, string, string) { return 200, "application/json", `{"ok":true}` }
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		call := upstreamCall{
			path:  r.URL.Path,
			query: r.URL.RawQuery,
			token: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
			ua:    r.Header.Get("User-Agent"),
			body:  string(b),
		}
		f.mu.Lock()
		f.calls = append(f.calls, call)
		respond := f.respond
		f.mu.Unlock()
		status, contentType, body := respond(call)
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeUpstream) setRespond(fn func(call upstreamCall) (int, string, string)) {
	f.mu.Lock()
	f.respond = fn
	f.mu.Unlock()
}

func (f *fakeUpstream) all() []upstreamCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]upstreamCall(nil), f.calls...)
}

func (f *fakeUpstream) last(t *testing.T) upstreamCall {
	t.Helper()
	calls := f.all()
	if len(calls) == 0 {
		t.Fatal("no upstream calls")
	}
	return calls[len(calls)-1]
}

type usageSink struct {
	mu      sync.Mutex
	records []usage.Record
}

func (s *usageSink) HandleUsage(_ context.Context, record usage.Record) {
	if record.Provider != providerAntigravity {
		return
	}
	s.mu.Lock()
	s.records = append(s.records, record)
	s.mu.Unlock()
}

func (s *usageSink) wait(t *testing.T, n int) []usage.Record {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.mu.Lock()
		got := append([]usage.Record(nil), s.records...)
		s.mu.Unlock()
		if len(got) >= n || time.Now().After(deadline) {
			if len(got) < n {
				t.Fatalf("usage records = %d, want %d", len(got), n)
			}
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var (
	sinkOnce   sync.Once
	sharedSink = &usageSink{}
)

func testSink() *usageSink {
	sinkOnce.Do(func() {
		usage.DefaultManager().Start(context.Background())
		usage.RegisterPlugin(sharedSink)
	})
	sharedSink.mu.Lock()
	sharedSink.records = nil
	sharedSink.mu.Unlock()
	return sharedSink
}

type fixture struct {
	manager  *coreauth.Manager
	handler  *Handler
	upstream *fakeUpstream
	router   *gin.Engine
	sink     *usageSink
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cache.ClearAntigravityCredentialSignatures()
	cfg := &config.Config{}
	selector := coreauth.NewSessionAffinitySelectorWithConfig(coreauth.SessionAffinityConfig{
		Fallback: &coreauth.RoundRobinSelector{},
		TTL:      time.Hour,
		RebindOn: "any",
	})
	t.Cleanup(selector.Stop)
	manager := coreauth.NewManager(nil, selector, nil)
	manager.RegisterExecutor(executor.NewAntigravityExecutor(cfg))

	for _, cred := range []struct{ id, token, project string }{
		{"antigravity-a.json", tokenA, "proj-a"},
		{"antigravity-b.json", tokenB, "proj-b"},
	} {
		auth := &coreauth.Auth{
			ID:       cred.id,
			Provider: providerAntigravity,
			Status:   coreauth.StatusActive,
			Metadata: map[string]any{
				"access_token":  cred.token,
				"refresh_token": "refresh-" + cred.id,
				"project_id":    cred.project,
				"expired":       time.Now().Add(6 * time.Hour).Format(time.RFC3339),
			},
		}
		registry.GetGlobalRegistry().RegisterClient(auth.ID, providerAntigravity, []*registry.ModelInfo{{ID: testModel}})
		id := auth.ID
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(id) })
		if _, errReg := manager.Register(context.Background(), auth); errReg != nil {
			t.Fatalf("register %s: %v", auth.ID, errReg)
		}
	}

	upstream := newFakeUpstream(t)
	handler := NewHandler(handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, manager), func() *config.Config { return cfg })
	handler.upstream = upstream.server.URL
	router := gin.New()
	router.Any("/ag/:key/*rest", KeyFromPath, handler.Handle)
	return &fixture{manager: manager, handler: handler, upstream: upstream, router: router, sink: testSink()}
}

func (f *fixture) do(method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer client-google-token")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "antigravity/cli/1.5.27 (aidev_client; os_type=darwin)")
	f.router.ServeHTTP(w, req)
	return w
}

func chatBody(conv, contents string) string {
	return `{"model":"` + testModel + `","project":"client-proj","request":{"contents":` + contents +
		`,"labels":{"cascade_id":"` + conv + `","root_cascade_id":"` + conv + `"}},"requestId":"agent/` + conv + `/1","requestType":"agent","userAgent":"antigravity"}`
}

func sseOK(signature string) string {
	part := `{"text":"hello"}`
	if signature != "" {
		part = `{"text":"hello","thoughtSignature":"` + signature + `"}`
	}
	return `data: {"response":{"candidates":[{"content":{"role":"model","parts":[` + part + `]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":11,"candidatesTokenCount":7,"totalTokenCount":18}}}` + "\n\n"
}

func tokenProject(token string) string {
	if token == tokenA {
		return "proj-a"
	}
	return "proj-b"
}

const userTurn = `[{"role":"user","parts":[{"text":"hi"}]}]`

func TestGenerationUsesSchedulerAffinityAndPublishesUsage(t *testing.T) {
	f := newFixture(t)
	f.upstream.setRespond(func(upstreamCall) (int, string, string) { return 200, "text/event-stream", sseOK("") })

	w := f.do(http.MethodPost, "/ag/k/v1internal:streamGenerateContent?alt=sse", chatBody("conv-1", userTurn))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"hello"`) {
		t.Fatalf("status %d body %q", w.Code, w.Body.String())
	}
	first := f.upstream.last(t)
	if first.path != "/v1internal:streamGenerateContent" || first.query != "alt=sse" {
		t.Fatalf("upstream url %s?%s", first.path, first.query)
	}
	if first.token != tokenA && first.token != tokenB {
		t.Fatalf("upstream token %q is not a pooled credential", first.token)
	}
	if got := ojson.NewDocString(first.body).Get("project").String(); got != tokenProject(first.token) {
		t.Fatalf("project %q for token %q", got, first.token)
	}
	if first.ua != "antigravity/cli/1.5.27 (aidev_client; os_type=darwin)" {
		t.Fatalf("the client's own user agent must reach upstream, got %q", first.ua)
	}
	if got := ojson.NewDocString(first.body).Get("requestId").String(); got != "agent/conv-1/1" {
		t.Fatalf("requestId changed: %q", got)
	}

	// Same conversation stays on the same credential.
	for i := 0; i < 3; i++ {
		f.do(http.MethodPost, "/ag/k/v1internal:streamGenerateContent?alt=sse", chatBody("conv-1", userTurn))
		if got := f.upstream.last(t).token; got != first.token {
			t.Fatalf("turn %d moved from %q to %q", i, first.token, got)
		}
	}

	// A new conversation follows the round-robin strategy to the other one.
	f.do(http.MethodPost, "/ag/k/v1internal:streamGenerateContent?alt=sse", chatBody("conv-2", userTurn))
	if got := f.upstream.last(t).token; got == first.token {
		t.Fatalf("round-robin kept new conversation on %q", got)
	}

	records := f.sink.wait(t, 5)
	rec := records[0]
	if rec.Model != testModel || rec.Failed || !rec.Stream || rec.AuthID == "" {
		t.Fatalf("usage record %+v", rec)
	}
	if rec.Detail.InputTokens != 11 || rec.Detail.OutputTokens != 7 || rec.Detail.TotalTokens != 18 {
		t.Fatalf("usage detail %+v", rec.Detail)
	}
}

func TestQuotaExhaustedFailsOverCoolsDownAndScrubs(t *testing.T) {
	f := newFixture(t)
	f.upstream.setRespond(func(upstreamCall) (int, string, string) { return 200, "text/event-stream", sseOK(testSignature) })
	f.do(http.MethodPost, "/ag/k/v1internal:streamGenerateContent?alt=sse", chatBody("conv-1", userTurn))
	bound := f.upstream.last(t).token

	history := `[{"role":"user","parts":[{"text":"hi"}]},{"role":"model","parts":[{"text":"hello","thoughtSignature":"` + testSignature + `"}]},{"role":"user","parts":[{"text":"again"}]}]`

	// Same account: its own signature is forwarded untouched.
	f.do(http.MethodPost, "/ag/k/v1internal:streamGenerateContent?alt=sse", chatBody("conv-1", history))
	if call := f.upstream.last(t); call.token != bound || !strings.Contains(call.body, testSignature) {
		t.Fatalf("own signature altered or moved: token=%q", call.token)
	}

	f.upstream.setRespond(func(call upstreamCall) (int, string, string) {
		if call.token == bound {
			return 429, "application/json", `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","metadata":{"quotaResetDelay":"2h0m0s"}},{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"7200s"}]}}`
		}
		return 200, "text/event-stream", sseOK("")
	})
	before := len(f.upstream.all())
	w := f.do(http.MethodPost, "/ag/k/v1internal:streamGenerateContent?alt=sse", chatBody("conv-1", history))
	if w.Code != 200 {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	calls := f.upstream.all()[before:]
	if len(calls) != 2 || calls[0].token != bound || calls[1].token == bound {
		t.Fatalf("failover calls %+v", calls)
	}
	if strings.Contains(calls[1].body, testSignature) {
		t.Fatal("foreign thought signature was forwarded to the failover account")
	}
	if got := ojson.NewDocString(calls[1].body).Get("project").String(); got != tokenProject(calls[1].token) {
		t.Fatalf("failover project %q", got)
	}

	// The exhausted account is cooling down in the shared state: the same
	// conversation and brand new ones skip it without another upstream 429.
	for _, conv := range []string{"conv-1", "conv-3", "conv-4"} {
		before = len(f.upstream.all())
		f.do(http.MethodPost, "/ag/k/v1internal:streamGenerateContent?alt=sse", chatBody(conv, history))
		calls = f.upstream.all()[before:]
		if len(calls) != 1 || calls[0].token == bound {
			t.Fatalf("%s: calls %+v", conv, calls)
		}
		if strings.Contains(calls[0].body, testSignature) {
			t.Fatalf("%s: foreign signature forwarded after the move", conv)
		}
	}
}

func TestTransientRateLimitPassesThroughWithoutCooldown(t *testing.T) {
	f := newFixture(t)
	f.upstream.setRespond(func(upstreamCall) (int, string, string) {
		return 429, "application/json", `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"slow down","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"2s"}]}}`
	})
	w := f.do(http.MethodPost, "/ag/k/v1internal:streamGenerateContent?alt=sse", chatBody("conv-1", userTurn))
	if w.Code != 429 || !strings.Contains(w.Body.String(), "slow down") {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	if n := len(f.upstream.all()); n != 1 {
		t.Fatalf("upstream calls %d, want 1", n)
	}
	bound := f.upstream.last(t).token

	f.upstream.setRespond(func(upstreamCall) (int, string, string) { return 200, "text/event-stream", sseOK("") })
	f.do(http.MethodPost, "/ag/k/v1internal:streamGenerateContent?alt=sse", chatBody("conv-1", userTurn))
	if got := f.upstream.last(t).token; got != bound {
		t.Fatalf("retry after transient 429 moved from %q to %q", bound, got)
	}
}

func TestAllAccountsExhaustedReturnsUpstream429(t *testing.T) {
	f := newFixture(t)
	f.upstream.setRespond(func(upstreamCall) (int, string, string) {
		return 429, "application/json", `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"reason":"QUOTA_EXHAUSTED"}]}}`
	})
	w := f.do(http.MethodPost, "/ag/k/v1internal:generateContent", chatBody("conv-1", userTurn))
	if w.Code != 429 || len(f.upstream.all()) != 2 {
		t.Fatalf("status %d calls %d", w.Code, len(f.upstream.all()))
	}
	// Nothing is left to try, so the hub answers without calling upstream.
	w = f.do(http.MethodPost, "/ag/k/v1internal:generateContent", chatBody("conv-2", userTurn))
	if w.Code < 400 || len(f.upstream.all()) != 2 {
		t.Fatalf("status %d calls %d", w.Code, len(f.upstream.all()))
	}
}

func TestControlCallsUseStableCredentialAndSkipUsage(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 4; i++ {
		w := f.do(http.MethodPost, "/ag/k/v1internal:retrieveUserQuotaSummary", `{"project":"client-proj"}`)
		if w.Code != 200 {
			t.Fatalf("status %d", w.Code)
		}
		call := f.upstream.last(t)
		if call.token != tokenA {
			t.Fatalf("control call %d used %q", i, call.token)
		}
		if call.ua != "antigravity/cli/1.5.27 (aidev_client; os_type=darwin)" {
			t.Fatalf("control call user agent %q", call.ua)
		}
		if got := ojson.NewDocString(call.body).Get("project").String(); got != "proj-a" {
			t.Fatalf("project %q", got)
		}
	}
	w := f.do(http.MethodPost, "/ag/k/v1internal:loadCodeAssist", `{"metadata":{"ideType":"ANTIGRAVITY"}}`)
	if w.Code != 200 || f.upstream.last(t).body != `{"metadata":{"ideType":"ANTIGRAVITY"}}` {
		t.Fatalf("body without project was rewritten: %q", f.upstream.last(t).body)
	}
	time.Sleep(50 * time.Millisecond)
	f.sink.mu.Lock()
	n := len(f.sink.records)
	f.sink.mu.Unlock()
	if n != 0 {
		t.Fatalf("control calls published %d usage records", n)
	}
}

func TestRejectsNonV1Internal(t *testing.T) {
	f := newFixture(t)
	if w := f.do(http.MethodGet, "/ag/k/v1/models", ""); w.Code != http.StatusNotFound {
		t.Fatalf("status %d", w.Code)
	}
}

func TestKeyFromPathDropsClientToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var auth, key string
	r.Any("/ag/:key/*rest", KeyFromPath, func(c *gin.Context) {
		auth, key = c.GetHeader("Authorization"), c.GetHeader("X-Goog-Api-Key")
	})
	req := httptest.NewRequest(http.MethodPost, "/ag/secret/v1internal:x", nil)
	req.Header.Set("Authorization", "Bearer google")
	r.ServeHTTP(httptest.NewRecorder(), req)
	if auth != "" || key != "secret" {
		t.Fatalf("auth=%q key=%q", auth, key)
	}
}

func TestGenerationReachesStatisticsQueue(t *testing.T) {
	f := newFixture(t)
	redisqueue.SetEnabled(true)
	redisqueue.SetUsageStatisticsEnabled(true)
	t.Cleanup(func() {
		redisqueue.SetUsageStatisticsEnabled(false)
		redisqueue.SetEnabled(false)
	})
	redisqueue.PopOldest(1000)
	f.upstream.setRespond(func(upstreamCall) (int, string, string) { return 200, "text/event-stream", sseOK("") })
	f.do(http.MethodPost, "/ag/secret-key/v1internal:streamGenerateContent?alt=sse", chatBody("0b0f4f0e-2f9e-4d6c-9c53-0d0d5f3a7c11", userTurn))
	f.sink.wait(t, 1)

	var item []byte
	deadline := time.Now().Add(3 * time.Second)
	for item == nil && time.Now().Before(deadline) {
		for _, candidate := range redisqueue.PopOldest(10) {
			if strings.Contains(string(candidate), providerAntigravity) {
				item = candidate
			}
		}
		if item == nil {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if item == nil {
		t.Fatal("no antigravity record reached the statistics queue")
	}
	doc := ojson.NewDoc(item)
	t.Logf("queue record: %s", item)
	if got := doc.Get("provider").String(); got != providerAntigravity {
		t.Fatalf("provider %q", got)
	}
	if got := doc.Get("model").String(); got != testModel {
		t.Fatalf("model %q", got)
	}
	if got := doc.Get("endpoint").String(); got != "POST /ag/:key/*rest" {
		t.Fatalf("endpoint %q", got)
	}
	if strings.Contains(string(item), "secret-key") {
		t.Fatal("access key leaked into the statistics record")
	}
	if got := doc.Get("tokens.input_tokens").Int(); got != 11 {
		t.Fatalf("input tokens %d", got)
	}
	if got := doc.Get("executor_type").String(); got == "" || got == "unknown" {
		t.Fatalf("executor_type %q", got)
	}
	if doc.Get("failed").Bool() {
		t.Fatal("record marked failed")
	}
}

// familyOutlooks blocks one credential for third-party models only.
type familyOutlooks struct{ blockedForClaude string }

func (f familyOutlooks) ResetOutlook(auth *coreauth.Auth, model string, _ time.Time) coreauth.ResetOutlook {
	if strings.Contains(model, "claude") && auth.ID == f.blockedForClaude {
		return coreauth.ResetOutlook{Known: true, Blocked: true, Basis: coreauth.ResetBasisExhausted}
	}
	return coreauth.ResetOutlook{Known: true, Basis: coreauth.ResetBasisNoDeadline}
}

func TestUnregisteredModelStillRoutesByItsOwnLimits(t *testing.T) {
	f := newFixture(t)
	f.manager.SetSelector(&coreauth.SoonestResetSelector{Source: familyOutlooks{blockedForClaude: "antigravity-a.json"}})
	f.upstream.setRespond(func(upstreamCall) (int, string, string) { return 200, "text/event-stream", sseOK("") })

	// The registry does not know this model, so it is scheduled by provider
	// only; the limits consulted must still be the ones for the model asked for.
	for i := 0; i < 4; i++ {
		body := strings.Replace(chatBody("conv-family-"+string(rune('a'+i)), userTurn), testModel, "claude-not-registered", 1)
		if w := f.do(http.MethodPost, "/ag/k/v1internal:streamGenerateContent?alt=sse", body); w.Code != 200 {
			t.Fatalf("status %d body %q", w.Code, w.Body.String())
		}
		if got := f.upstream.last(t).token; got != tokenB {
			t.Fatalf("request %d went to the account that is out of third-party quota", i)
		}
	}
}
