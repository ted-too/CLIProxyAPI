// Package antigravitynative exposes a pass-through for the Antigravity agent's
// native Cloud Code protocol (/v1internal:*). The real Antigravity client is
// pointed here with CLOUD_CODE_URL=https://<hub>/ag/<api-key>; each request is
// forwarded unchanged except for the credential and project, which come from
// the hub's pooled Antigravity accounts.
//
// Each conversation stays on one account. When an account's quota for a model
// runs out, that account is cooled down for the model and the conversation
// moves to the next account with quota left.
package antigravitynative

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/antigravity"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	// DefaultUpstream is the Cloud Code endpoint the Antigravity client uses.
	DefaultUpstream = "https://daily-cloudcode-pa.googleapis.com"

	providerAntigravity  = "antigravity"
	skipSignature        = "skip_thought_signature_validator"
	bindingTTL           = 24 * time.Hour
	defaultQuotaCooldown = time.Hour
	// A 429 asking the client to wait at least this long is treated as quota
	// exhaustion rather than a transient rate limit.
	quotaRetryThreshold = time.Minute
	maxRequestBody      = 64 << 20
)

// AuthSource is the subset of the auth manager this handler needs.
type AuthSource interface {
	List() []*coreauth.Auth
	HttpRequest(ctx context.Context, auth *coreauth.Auth, req *http.Request) (*http.Response, error)
}

type binding struct {
	authID string
	// scrubBefore is the number of request.contents entries that predate the
	// current account. Their thought signatures belong to another account.
	scrubBefore int
	lastSeen    time.Time
}

// Handler serves /ag/:key/*rest.
type Handler struct {
	src      AuthSource
	upstream string
	now      func() time.Time

	mu       sync.Mutex
	bindings map[string]*binding
	cooldown map[string]time.Time // authID + "|" + model -> until
}

// NewHandler builds a handler that forwards to DefaultUpstream.
func NewHandler(src AuthSource) *Handler {
	return &Handler{
		src:      src,
		upstream: DefaultUpstream,
		now:      time.Now,
		bindings: make(map[string]*binding),
		cooldown: make(map[string]time.Time),
	}
}

// KeyFromPath moves the access key from the URL path into X-Goog-Api-Key so
// the standard access middleware can validate it. The client's own Google
// bearer token is dropped; it is never forwarded upstream.
func KeyFromPath(c *gin.Context) {
	c.Request.Header.Del("Authorization")
	c.Request.Header.Set("X-Goog-Api-Key", c.Param("key"))
	c.Next()
}

// Handle forwards one native request.
func (h *Handler) Handle(c *gin.Context) {
	rest := c.Param("rest")
	if !strings.HasPrefix(rest, "/v1internal:") {
		c.JSON(http.StatusNotFound, gin.H{"error": "only /v1internal:* is supported"})
		return
	}
	body, errRead := io.ReadAll(io.LimitReader(c.Request.Body, maxRequestBody))
	if errRead != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "read body: " + errRead.Error()})
		return
	}
	reqInfo := parseRequest(body)
	target := h.upstream + rest
	if q := c.Request.URL.RawQuery; q != "" {
		target += "?" + q
	}

	tried := make(map[string]bool)
	var lastStatus int
	var lastHeader http.Header
	var lastBody []byte
	for {
		auth, scrubBefore, ok := h.pick(reqInfo, tried)
		if !ok {
			break
		}
		tried[auth.ID] = true
		out := rewriteBody(body, reqInfo, projectID(auth), scrubBefore)

		req, errNew := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, target, bytes.NewReader(out))
		if errNew != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": errNew.Error()})
			return
		}
		req.Header = c.Request.Header.Clone()
		req.Header.Del("X-Goog-Api-Key")
		resp, errDo := h.src.HttpRequest(c.Request.Context(), auth, req)
		if errDo != nil {
			log.Warnf("antigravity-native: %s via %s failed: %v", rest, authLabel(auth), errDo)
			lastStatus, lastHeader, lastBody = http.StatusBadGateway, nil, []byte(fmt.Sprintf(`{"error":{"code":502,"message":%q}}`, errDo.Error()))
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			respBody, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if wait, exhausted := quotaExhausted(respBody); exhausted {
				h.markExhausted(auth.ID, reqInfo.model, wait)
				log.Infof("antigravity-native: %s quota exhausted for model=%s, cooling %s", authLabel(auth), reqInfo.model, wait.Round(time.Second))
				lastStatus, lastHeader, lastBody = resp.StatusCode, resp.Header, respBody
				continue
			}
			// Transient rate limit: let the client retry on the same account.
			writeBuffered(c, resp.StatusCode, resp.Header, respBody)
			return
		}
		h.stream(c, resp)
		return
	}
	if lastStatus == 0 {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": 503, "message": "no Antigravity account available on the hub", "status": "UNAVAILABLE"}})
		return
	}
	writeBuffered(c, lastStatus, lastHeader, lastBody)
}

// pick returns the account for this request. Conversations keep their bound
// account while it has quota; otherwise the first eligible account is used.
func (h *Handler) pick(info requestInfo, tried map[string]bool) (*coreauth.Auth, int, bool) {
	auths := h.eligible()
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	h.pruneLocked(now)

	var bound *binding
	if info.conversation != "" {
		bound = h.bindings[info.conversation]
	}
	if bound != nil && !tried[bound.authID] && !h.coolingLocked(bound.authID, info.model, now) {
		for _, a := range auths {
			if a.ID == bound.authID {
				bound.lastSeen = now
				return a, bound.scrubBefore, true
			}
		}
	}
	for _, a := range auths {
		if tried[a.ID] || h.coolingLocked(a.ID, info.model, now) {
			continue
		}
		scrubBefore := 0
		if info.conversation != "" {
			if bound != nil && bound.authID != a.ID {
				// Moving an existing conversation: everything already in the
				// history carries the previous account's signatures.
				scrubBefore = info.contents
				log.Infof("antigravity-native: conversation %s moved to %s", short(info.conversation), authLabel(a))
			} else if bound == nil {
				log.Infof("antigravity-native: conversation %s bound to %s model=%s", short(info.conversation), authLabel(a), info.model)
			}
			if bound != nil && bound.authID == a.ID {
				scrubBefore = bound.scrubBefore
			}
			h.bindings[info.conversation] = &binding{authID: a.ID, scrubBefore: scrubBefore, lastSeen: now}
		}
		return a, scrubBefore, true
	}
	return nil, 0, false
}

func (h *Handler) eligible() []*coreauth.Auth {
	var out []*coreauth.Auth
	for _, a := range h.src.List() {
		if a == nil || a.Disabled || !strings.EqualFold(a.Provider, providerAntigravity) {
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (h *Handler) markExhausted(authID, model string, wait time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cooldown[authID+"|"+model] = h.now().Add(wait)
}

func (h *Handler) coolingLocked(authID, model string, now time.Time) bool {
	until, ok := h.cooldown[authID+"|"+model]
	return ok && now.Before(until)
}

func (h *Handler) pruneLocked(now time.Time) {
	for k, b := range h.bindings {
		if now.Sub(b.lastSeen) > bindingTTL {
			delete(h.bindings, k)
		}
	}
	for k, until := range h.cooldown {
		if !now.Before(until) {
			delete(h.cooldown, k)
		}
	}
}

func (h *Handler) stream(c *gin.Context, resp *http.Response) {
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Debugf("antigravity-native: close upstream body: %v", errClose)
		}
	}()
	copyHeaders(c.Writer.Header(), resp.Header)
	c.Status(resp.StatusCode)
	c.Writer.WriteHeaderNow()
	buf := make([]byte, 32<<10)
	for {
		n, errRead := resp.Body.Read(buf)
		if n > 0 {
			if _, errWrite := c.Writer.Write(buf[:n]); errWrite != nil {
				return
			}
			c.Writer.Flush()
		}
		if errRead != nil {
			return
		}
	}
}

func writeBuffered(c *gin.Context, status int, header http.Header, body []byte) {
	copyHeaders(c.Writer.Header(), header)
	c.Data(status, c.Writer.Header().Get("Content-Type"), body)
}

// copyHeaders copies end-to-end response headers. Length and encoding are
// dropped because the upstream body may have been transparently decompressed.
func copyHeaders(dst, src http.Header) {
	for k, vs := range src {
		switch http.CanonicalHeaderKey(k) {
		case "Content-Length", "Content-Encoding", "Connection", "Transfer-Encoding", "Keep-Alive", "Alt-Svc":
			continue
		}
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}

type requestInfo struct {
	model        string
	conversation string
	contents     int
	hasProject   bool
}

func parseRequest(body []byte) requestInfo {
	if len(bytes.TrimSpace(body)) == 0 {
		return requestInfo{}
	}
	doc := ojson.NewDoc(body)
	info := requestInfo{
		model:      doc.Get("model").String(),
		hasProject: doc.Get("project").Exists(),
	}
	info.conversation = doc.Get("request.labels.root_cascade_id").String()
	if info.conversation == "" {
		info.conversation = doc.Get("request.sessionId").String()
	}
	info.contents = len(doc.Get("request.contents").Array())
	return info
}

// rewriteBody swaps in the chosen account's project and replaces thought
// signatures that belong to a previous account.
func rewriteBody(body []byte, info requestInfo, project string, scrubBefore int) []byte {
	if !info.hasProject && scrubBefore == 0 {
		return body
	}
	doc := ojson.NewDoc(body)
	if info.hasProject && project != "" {
		if errSet := doc.Set("project", project); errSet != nil {
			log.Debugf("antigravity-native: set project: %v", errSet)
		}
	}
	if scrubBefore > 0 {
		doc.Get("request.contents").ForEach(func(ci, content ojson.Result) bool {
			idx := int(ci.Int())
			if idx >= scrubBefore {
				return false
			}
			content.Get("parts").ForEach(func(pi, part ojson.Result) bool {
				if part.Get("thoughtSignature").Exists() {
					path := fmt.Sprintf("request.contents.%d.parts.%d.thoughtSignature", idx, pi.Int())
					if errSet := doc.Set(path, skipSignature); errSet != nil {
						log.Debugf("antigravity-native: scrub signature: %v", errSet)
					}
				}
				return true
			})
			return true
		})
	}
	return doc.Bytes()
}

// quotaExhausted reports whether a 429 body means the account's quota is used
// up (as opposed to a short rate limit), and how long to cool down.
func quotaExhausted(body []byte) (time.Duration, bool) {
	doc := ojson.NewDoc(body)
	var reason string
	var wait time.Duration
	doc.Get("error.details").ForEach(func(_, d ojson.Result) bool {
		if r := d.Get("reason").String(); r != "" {
			reason = r
		}
		for _, key := range []string{"metadata.quotaResetDelay", "retryDelay"} {
			if v := d.Get(key).String(); v != "" {
				if parsed, errParse := time.ParseDuration(v); errParse == nil && parsed > wait {
					wait = parsed
				}
			}
		}
		return true
	})
	if reason == "QUOTA_EXHAUSTED" || wait >= quotaRetryThreshold {
		if wait <= 0 {
			wait = defaultQuotaCooldown
		}
		return wait, true
	}
	return 0, false
}

func projectID(auth *coreauth.Auth) string {
	if auth == nil || auth.Metadata == nil {
		return ""
	}
	pid, _ := auth.Metadata["project_id"].(string)
	return antigravity.NormalizeQuotaProjectID(pid)
}

func authLabel(auth *coreauth.Auth) string {
	if auth == nil {
		return "<nil>"
	}
	return "auth=" + short(auth.ID)
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12] + "..."
	}
	return s
}
