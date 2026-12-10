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
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

type call struct {
	authID string
	url    string
	body   string
}

type fakeSource struct {
	mu    sync.Mutex
	auths []*coreauth.Auth
	calls []call
	// respond returns status and body for a call to the given auth.
	respond func(authID string) (int, string)
}

func (f *fakeSource) List() []*coreauth.Auth { return f.auths }

func (f *fakeSource) HttpRequest(_ context.Context, auth *coreauth.Auth, req *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(req.Body)
	f.mu.Lock()
	f.calls = append(f.calls, call{authID: auth.ID, url: req.URL.String(), body: string(b)})
	f.mu.Unlock()
	status, body := f.respond(auth.ID)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func newFake() *fakeSource {
	return &fakeSource{
		auths: []*coreauth.Auth{
			{ID: "a-account", Provider: "antigravity", Metadata: map[string]any{"project_id": "proj-a"}},
			{ID: "b-account", Provider: "antigravity", Metadata: map[string]any{"project_id": "proj-b"}},
			{ID: "c-claude", Provider: "claude"},
		},
		respond: func(string) (int, string) { return 200, `{"ok":true}` },
	}
}

func serve(h *Handler, method, path, body string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Any("/ag/:key/*rest", KeyFromPath, h.Handle)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer client-google-token")
	r.ServeHTTP(w, req)
	return w
}

func chatBody(conv string, contents string) string {
	return `{"model":"gemini-pro","project":"client-proj","request":{"contents":` + contents +
		`,"labels":{"root_cascade_id":"` + conv + `"},"sessionId":"s1"},"requestType":"agent"}`
}

func TestForwardsWithAccountProjectAndQuery(t *testing.T) {
	f := newFake()
	h := NewHandler(f)
	w := serve(h, http.MethodPost, "/ag/k/v1internal:streamGenerateContent?alt=sse", chatBody("c1", `[{"role":"user","parts":[{"text":"hi"}]}]`))
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	if len(f.calls) != 1 {
		t.Fatalf("calls %d", len(f.calls))
	}
	c := f.calls[0]
	if c.authID != "a-account" {
		t.Fatalf("auth %s", c.authID)
	}
	if c.url != DefaultUpstream+"/v1internal:streamGenerateContent?alt=sse" {
		t.Fatalf("url %s", c.url)
	}
	if got := ojson.NewDocString(c.body).Get("project").String(); got != "proj-a" {
		t.Fatalf("project %q", got)
	}
}

func TestRejectsNonV1Internal(t *testing.T) {
	h := NewHandler(newFake())
	if w := serve(h, http.MethodGet, "/ag/k/v1/models", ""); w.Code != http.StatusNotFound {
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

func TestConversationStaysOnAccount(t *testing.T) {
	f := newFake()
	h := NewHandler(f)
	serve(h, http.MethodPost, "/ag/k/v1internal:generateContent", chatBody("c1", `[]`))
	// Make a-account cool for another model only; c1 must stay on a.
	h.markExhausted("a-account", "other-model", time.Hour)
	serve(h, http.MethodPost, "/ag/k/v1internal:generateContent", chatBody("c1", `[]`))
	for _, c := range f.calls {
		if c.authID != "a-account" {
			t.Fatalf("call went to %s", c.authID)
		}
	}
}

func TestQuotaExhaustedMovesConversationAndScrubs(t *testing.T) {
	f := newFake()
	h := NewHandler(f)
	history := `[{"role":"user","parts":[{"text":"q"}]},{"role":"model","parts":[{"text":"t","thought":true,"thoughtSignature":"SIG_A"},{"text":"a"}]},{"role":"user","parts":[{"text":"q2"}]}]`
	serve(h, http.MethodPost, "/ag/k/v1internal:generateContent", chatBody("c1", `[]`))

	f.respond = func(id string) (int, string) {
		if id == "a-account" {
			return 429, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","metadata":{"quotaResetDelay":"2h0m0s"}}]}}`
		}
		return 200, `{"ok":true}`
	}
	w := serve(h, http.MethodPost, "/ag/k/v1internal:generateContent", chatBody("c1", history))
	if w.Code != 200 {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	last := f.calls[len(f.calls)-1]
	if last.authID != "b-account" {
		t.Fatalf("retry went to %s", last.authID)
	}
	doc := ojson.NewDocString(last.body)
	if got := doc.Get("request.contents.1.parts.0.thoughtSignature").String(); got != skipSignature {
		t.Fatalf("signature not scrubbed: %q", got)
	}
	if got := doc.Get("project").String(); got != "proj-b" {
		t.Fatalf("project %q", got)
	}

	// Next turn: b's own new signature (index 3) must be kept, old one scrubbed.
	f.respond = func(string) (int, string) { return 200, `{"ok":true}` }
	next := `[{"role":"user","parts":[{"text":"q"}]},{"role":"model","parts":[{"text":"t","thought":true,"thoughtSignature":"SIG_A"}]},{"role":"user","parts":[{"text":"q2"}]},{"role":"model","parts":[{"text":"t2","thought":true,"thoughtSignature":"SIG_B"}]},{"role":"user","parts":[{"text":"q3"}]}]`
	serve(h, http.MethodPost, "/ag/k/v1internal:generateContent", chatBody("c1", next))
	last = f.calls[len(f.calls)-1]
	doc = ojson.NewDocString(last.body)
	if last.authID != "b-account" {
		t.Fatalf("next turn went to %s", last.authID)
	}
	if got := doc.Get("request.contents.1.parts.0.thoughtSignature").String(); got != skipSignature {
		t.Fatalf("old signature: %q", got)
	}
	if got := doc.Get("request.contents.3.parts.0.thoughtSignature").String(); got != "SIG_B" {
		t.Fatalf("own signature changed: %q", got)
	}

	// A new conversation for the same model skips the exhausted account.
	serve(h, http.MethodPost, "/ag/k/v1internal:generateContent", chatBody("c2", `[]`))
	if got := f.calls[len(f.calls)-1].authID; got != "b-account" {
		t.Fatalf("new conversation went to %s", got)
	}
}

func TestTransientRateLimitPassesThrough(t *testing.T) {
	f := newFake()
	f.respond = func(string) (int, string) {
		return 429, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"2s"}]}}`
	}
	h := NewHandler(f)
	w := serve(h, http.MethodPost, "/ag/k/v1internal:generateContent", chatBody("c1", `[]`))
	if w.Code != 429 || len(f.calls) != 1 {
		t.Fatalf("status %d calls %d", w.Code, len(f.calls))
	}
}

func TestAllExhaustedReturnsLast429(t *testing.T) {
	f := newFake()
	f.respond = func(string) (int, string) {
		return 429, `{"error":{"code":429,"details":[{"reason":"QUOTA_EXHAUSTED"}]}}`
	}
	h := NewHandler(f)
	w := serve(h, http.MethodPost, "/ag/k/v1internal:generateContent", chatBody("c1", `[]`))
	if w.Code != 429 || len(f.calls) != 2 {
		t.Fatalf("status %d calls %d", w.Code, len(f.calls))
	}
}
