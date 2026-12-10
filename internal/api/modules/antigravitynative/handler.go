// Package antigravitynative exposes a pass-through for the Antigravity agent's
// native Cloud Code protocol (/v1internal:*). The real Antigravity client is
// pointed here with CLOUD_CODE_URL=https://<hub>/ag/<api-key>; each request is
// forwarded unchanged except for the credential and project, which come from
// the hub's pooled Antigravity accounts.
//
// Generation requests go through the same machinery as every other provider:
// the configured routing strategy and session affinity pick the credential,
// results feed the shared cooldown state, and usage is published to the
// shared usage pipeline. Only the transport is a pass-through.
package antigravitynative

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/antigravity"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/cache"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/clienterror"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	log "github.com/sirupsen/logrus"
)

const (
	// DefaultUpstream is the Cloud Code endpoint the Antigravity client uses.
	DefaultUpstream = "https://daily-cloudcode-pa.googleapis.com"

	providerAntigravity = "antigravity"
	// A 429 asking the client to wait at least this long is treated as quota
	// exhaustion rather than a transient rate limit.
	quotaRetryThreshold = time.Minute
	maxRequestBody      = 64 << 20
	maxErrorBody        = 4 << 20
	maxScanLine         = 16 << 20
)

// signatureScoper is implemented by the Antigravity executor.
type signatureScoper interface {
	SignatureOwnershipScope(auth *coreauth.Auth) string
}

// Handler serves /ag/:key/*rest.
type Handler struct {
	base     *handlers.BaseAPIHandler
	manager  *coreauth.Manager
	cfg      func() *config.Config
	upstream string
}

// NewHandler builds a handler that forwards to DefaultUpstream.
func NewHandler(base *handlers.BaseAPIHandler, cfg func() *config.Config) *Handler {
	h := &Handler{base: base, cfg: cfg, upstream: DefaultUpstream}
	if base != nil {
		h.manager = base.AuthManager
	}
	return h
}

// HandlerType identifies the inbound protocol for the shared request context.
func (h *Handler) HandlerType() string { return providerAntigravity }

// Models is unused: the client fetches its catalog through the pass-through.
func (h *Handler) Models() []map[string]any { return nil }

// KeyFromPath moves the access key from the URL path into X-Goog-Api-Key so
// the standard access middleware can validate it. The client's own Google
// bearer token is dropped; it is never forwarded upstream.
func KeyFromPath(c *gin.Context) {
	c.Request.Header.Del("Authorization")
	c.Request.Header.Set("X-Goog-Api-Key", c.Param("key"))
	c.Next()
}

type requestInfo struct {
	method     string
	model      string
	stream     bool
	hasProject bool
}

type bufferedResponse struct {
	status int
	header http.Header
	body   []byte
}

// Handle forwards one native request.
func (h *Handler) Handle(c *gin.Context) {
	rest := c.Param("rest")
	if !strings.HasPrefix(rest, "/v1internal:") {
		c.JSON(http.StatusNotFound, gin.H{"error": "only /v1internal:* is supported"})
		return
	}
	if h == nil || h.manager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "auth manager unavailable"})
		return
	}
	if h.manager.HomeEnabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Antigravity native endpoints are unavailable while Home mode is enabled"})
		return
	}
	body, errRead := io.ReadAll(io.LimitReader(c.Request.Body, maxRequestBody+1))
	if errRead != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "read body: " + errRead.Error()})
		return
	}
	if len(body) > maxRequestBody {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
		return
	}

	headers := c.Request.Header.Clone()
	headers.Del("Authorization")
	headers.Del("X-Goog-Api-Key")

	// Same request context the built-in protocol handlers use, so usage
	// records, request logs and session metadata are populated identically.
	ctx, cancel := h.base.GetContextWithCancel(h, c, context.Background())
	defer cancel()
	ctx = handlers.EnrichContextWithSessionHierarchy(ctx, headers, body, nil)
	ctx = helps.WithAntigravityNativeUserAgent(ctx, c.Request.UserAgent())
	if h.cfg != nil {
		if cfg := h.cfg(); cfg != nil && coreauth.RequestScopedErrorConfigFromContext(ctx) == nil {
			ctx = coreauth.WithRequestScopedErrorConfig(ctx, cfg)
		}
	}

	info := parseRequest(strings.TrimPrefix(rest, "/v1internal:"), body)
	target := h.upstream + rest
	if q := c.Request.URL.RawQuery; q != "" {
		target += "?" + q
	}
	if info.isGeneration() {
		h.generate(c, ctx, target, headers, body, info)
		return
	}
	h.control(c, ctx, target, headers, body, info)
}

func (i requestInfo) isGeneration() bool {
	return i.model != "" && (i.method == "generateContent" || i.method == "streamGenerateContent")
}

// control forwards account-level calls (loadCodeAssist, quota, model list...).
// They carry no conversation, so they bypass the scheduler and always use the
// same credential; otherwise the client would see a different account's
// profile on every call and the routing counters would be skewed.
func (h *Handler) control(c *gin.Context, ctx context.Context, target string, headers http.Header, body []byte, info requestInfo) {
	var last *bufferedResponse
	var lastErr error
	for _, auth := range h.controlAuths() {
		out := h.prepareBody(ctx, body, info, auth, false)
		req, errNew := h.manager.NewHttpRequest(ctx, auth, c.Request.Method, target, out, headers)
		if errNew != nil {
			lastErr = errNew
			continue
		}
		resp, errDo := h.manager.HttpRequest(ctx, auth, req)
		if errDo != nil {
			if ctx.Err() != nil {
				return
			}
			lastErr = errDo
			continue
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			last = readBuffered(resp)
			continue
		}
		h.stream(c, resp, nil)
		return
	}
	h.writeFinal(c, last, lastErr)
}

// controlAuths lists usable Antigravity credentials in a stable order.
func (h *Handler) controlAuths() []*coreauth.Auth {
	var out []*coreauth.Auth
	for _, a := range h.manager.List() {
		if a == nil || a.Disabled || a.Status == coreauth.StatusDisabled || !strings.EqualFold(strings.TrimSpace(a.Provider), providerAntigravity) {
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// generate forwards a model request using the shared scheduler.
func (h *Handler) generate(c *gin.Context, ctx context.Context, target string, headers http.Header, body []byte, info requestInfo) {
	opts := coreexecutor.Options{
		Stream:          info.stream,
		Alt:             c.Query("alt"),
		Headers:         headers,
		Query:           c.Request.URL.Query(),
		OriginalRequest: body,
		SourceFormat:    sdktranslator.FormatAntigravity,
		Metadata: map[string]any{
			coreexecutor.RequestPathMetadataKey: c.FullPath(),
			// Quota-aware routing reads this when the model is not registered.
			coreexecutor.RequestedModelMetadataKey: info.model,
		},
	}
	// Models the registry does not list are scheduled by provider only.
	routeModel := info.model
	if !h.modelRegistered(routeModel) {
		routeModel = ""
	}

	maxCreds := h.manager.MaxRetryCredentials()
	tried := make(map[string]struct{})
	var last *bufferedResponse
	var lastErr error
	for attempt := 0; maxCreds <= 0 || attempt < maxCreds; attempt++ {
		selected, errSelect := h.manager.SelectAuthExcluding(ctx, providerAntigravity, routeModel, opts, tried)
		if errSelect != nil || selected == nil {
			if last == nil && lastErr == nil {
				lastErr = errSelect
			}
			break
		}
		tried[selected.ID] = struct{}{}
		logging.SetGinCPATraceID(c, selected.EnsureIndex())

		done, resp, errAttempt := h.attempt(c, ctx, target, headers, body, info, routeModel, opts, selected, len(tried) > 1)
		if done {
			return
		}
		last, lastErr = resp, errAttempt
	}
	h.writeFinal(c, last, lastErr)
}

// attempt sends the request with one credential. It reports done when a
// response was written to the client; otherwise the caller moves on to the
// next credential.
func (h *Handler) attempt(c *gin.Context, ctx context.Context, target string, headers http.Header, body []byte, info requestInfo, routeModel string, opts coreexecutor.Options, selected *coreauth.Auth, failover bool) (bool, *bufferedResponse, error) {
	alreadyRefreshed := false
	for {
		out := h.prepareBody(ctx, body, info, selected, failover)
		req, errNew := h.manager.NewHttpRequest(ctx, selected, c.Request.Method, target, out, headers)
		if errNew != nil {
			return false, nil, errNew
		}
		reporter := h.newReporter(ctx, info.model, selected)
		reporter.SetStream(info.stream)
		reporter.StartResponseTTFT()
		seq := h.manager.NextExecutionSeq()

		resp, errDo := h.manager.HttpRequest(ctx, selected, req)
		if errDo != nil {
			if errCtx := ctx.Err(); errCtx != nil {
				return true, nil, errCtx
			}
			reporter.PublishFailure(ctx, errDo)
			h.markError(ctx, selected, info.model, routeModel, opts, errDo, seq)
			return false, nil, errDo
		}

		if resp.StatusCode < http.StatusBadRequest {
			h.markSuccess(ctx, selected, info.model, routeModel, opts, seq, h.stream(c, resp, &streamObserver{
				ctx:      ctx,
				reporter: reporter,
				scope:    h.scope(selected),
				stream:   info.stream,
			}))
			return true, nil, nil
		}

		failed := readBuffered(resp)
		statusErr := &coreauth.Error{HTTPStatus: failed.status, Message: string(failed.body)}
		reporter.PublishFailure(ctx, statusErr)

		switch {
		case failed.status == http.StatusUnauthorized && !alreadyRefreshed:
			if refreshed, ok := h.manager.RefreshAfterUnauthorized(ctx, selected, statusErr, false, c.Request.Header); ok && refreshed != nil {
				selected = refreshed
				alreadyRefreshed = true
				continue
			}
			h.markHTTPFailure(ctx, selected, info.model, routeModel, opts, failed, nil, seq)
			return false, failed, nil
		case failed.status == http.StatusUnauthorized, failed.status == http.StatusForbidden, failed.status == http.StatusPaymentRequired:
			h.markHTTPFailure(ctx, selected, info.model, routeModel, opts, failed, nil, seq)
			return false, failed, nil
		case failed.status == http.StatusTooManyRequests:
			if wait, exhausted := quotaExhausted(failed); exhausted {
				log.Infof("antigravity-native: quota exhausted auth=%s model=%s retry_after=%s", selected.EnsureIndex(), info.model, wait.Round(time.Second))
				h.markHTTPFailure(ctx, selected, info.model, routeModel, opts, failed, &wait, seq)
				return false, failed, nil
			}
		}
		// Short rate limits, capacity errors and request errors go back to the
		// client untouched: it retries on its own and the session stays put.
		writeBuffered(c, failed)
		return true, nil, nil
	}
}

// newReporter attributes usage to the Antigravity executor, like requests the
// executor serves itself.
func (h *Handler) newReporter(ctx context.Context, model string, selected *coreauth.Auth) *helps.UsageReporter {
	if exec, ok := h.manager.Executor(providerAntigravity); ok && exec != nil {
		return helps.NewExecutorUsageReporter(ctx, exec, model, selected)
	}
	return helps.NewUsageReporter(ctx, providerAntigravity, model, selected)
}

func (h *Handler) modelRegistered(model string) bool {
	reg := registry.GetGlobalRegistry()
	if reg == nil || model == "" {
		return false
	}
	for _, a := range h.controlAuths() {
		if reg.ClientSupportsModel(a.ID, model) {
			return true
		}
	}
	return false
}

func (h *Handler) scope(auth *coreauth.Auth) string {
	exec, ok := h.manager.Executor(providerAntigravity)
	if !ok || exec == nil {
		return ""
	}
	if scoper, okScoper := exec.(signatureScoper); okScoper {
		return scoper.SignatureOwnershipScope(auth)
	}
	return ""
}

// prepareBody swaps in the chosen account's project and, when the history
// carries thought signatures produced by a different pooled account, runs
// the shared cross-account signature scrubber.
func (h *Handler) prepareBody(ctx context.Context, body []byte, info requestInfo, selected *coreauth.Auth, failover bool) []byte {
	project := projectID(selected)
	setProject := info.hasProject && project != ""
	scrub := info.isGeneration() && bytes.Contains(body, []byte("ignature")) && (failover || h.hasForeignSignature(ctx, body, selected))
	if !setProject && !scrub {
		return body
	}
	doc := ojson.NewDoc(body)
	if scrub {
		log.Infof("antigravity-native: scrubbing cross-account thought signatures auth=%s model=%s", selected.EnsureIndex(), info.model)
		helps.ScrubForeignAntigravityThoughtSignaturesForScopeDoc(ctx, doc, h.scope(selected), info.model, true)
	}
	if setProject {
		if errSet := doc.Set("project", project); errSet != nil {
			log.Debugf("antigravity-native: set project: %v", errSet)
		}
	}
	return doc.Bytes()
}

// hasForeignSignature reports whether any thought signature in the request
// history is recorded as produced by another pooled Antigravity account.
func (h *Handler) hasForeignSignature(ctx context.Context, body []byte, selected *coreauth.Auth) bool {
	var others []string
	for _, a := range h.controlAuths() {
		if a.ID == selected.ID {
			continue
		}
		if scope := h.scope(a); scope != "" {
			others = append(others, scope)
		}
	}
	if len(others) == 0 {
		return false
	}
	foreign := false
	ojson.NewDoc(body).Get("request.contents").ForEach(func(_, content ojson.Result) bool {
		content.Get("parts").ForEach(func(_, part ojson.Result) bool {
			for _, key := range []string{"thoughtSignature", "thought_signature"} {
				sig := part.Get(key).String()
				if sig == "" {
					continue
				}
				for _, scope := range others {
					if cache.HasAntigravityCredentialSignatureContext(ctx, scope, sig) {
						foreign = true
						return false
					}
				}
			}
			return true
		})
		return !foreign
	})
	return foreign
}

func accessToken(auth *coreauth.Auth) string {
	if auth == nil || auth.Metadata == nil {
		return ""
	}
	token, _ := auth.Metadata["access_token"].(string)
	return strings.TrimSpace(token)
}

func (h *Handler) baseResult(selected *coreauth.Auth, model, routeModel string, opts coreexecutor.Options, seq uint64) coreauth.Result {
	return coreauth.Result{
		AuthID:            selected.ID,
		Provider:          providerAntigravity,
		Model:             model,
		RouteModel:        routeModel,
		Options:           opts,
		AccessToken:       accessToken(selected),
		CredentialVersion: selected.CredentialVersion,
		RegistrationEpoch: selected.RegistrationEpoch,
		ExecutionSeq:      seq,
	}
}

func (h *Handler) markSuccess(ctx context.Context, selected *coreauth.Auth, model, routeModel string, opts coreexecutor.Options, seq uint64, completed bool) {
	result := h.baseResult(selected, model, routeModel, opts, seq)
	result.Success = true
	result.CompletedResponse = completed
	h.manager.MarkResult(ctx, result)
}

func (h *Handler) markHTTPFailure(ctx context.Context, selected *coreauth.Auth, model, routeModel string, opts coreexecutor.Options, failed *bufferedResponse, retryAfter *time.Duration, seq uint64) {
	logging.SetResponseHeaders(ctx, failed.header.Clone())
	rawErr := &coreauth.Error{HTTPStatus: failed.status, Message: string(failed.body)}
	result := h.baseResult(selected, model, routeModel, opts, seq)
	result.RetryAfter = retryAfter
	result.Error = &coreauth.Error{HTTPStatus: failed.status, Message: string(failed.body)}
	h.manager.ApplyRequestScopedErrorResult(ctx, selected, rawErr, &result)
	h.manager.MarkResult(ctx, result)
}

func (h *Handler) markError(ctx context.Context, selected *coreauth.Auth, model, routeModel string, opts coreexecutor.Options, err error, seq uint64) {
	result := h.baseResult(selected, model, routeModel, opts, seq)
	result.Error = coreauth.ResultErrorFromError(err)
	h.manager.ApplyRequestScopedErrorResult(ctx, selected, err, &result)
	h.manager.MarkResult(ctx, result)
}

// streamObserver watches a successful response as it is relayed.
type streamObserver struct {
	ctx      context.Context
	reporter *helps.UsageReporter
	scope    string
	stream   bool

	pending  []byte
	whole    []byte
	detail   usage.Detail
	hasUsage bool
	sawError bool
}

func (o *streamObserver) observe(chunk []byte) {
	if !o.stream {
		if len(o.whole)+len(chunk) <= maxScanLine {
			o.whole = append(o.whole, chunk...)
		}
		return
	}
	o.pending = append(o.pending, chunk...)
	for {
		i := bytes.IndexByte(o.pending, '\n')
		if i < 0 {
			if len(o.pending) > maxScanLine {
				o.pending = o.pending[:0]
			}
			return
		}
		o.line(bytes.TrimSpace(o.pending[:i]))
		o.pending = o.pending[i+1:]
	}
}

func (o *streamObserver) line(line []byte) {
	if !bytes.HasPrefix(line, []byte("data:")) {
		return
	}
	payload := bytes.TrimSpace(line[len("data:"):])
	if len(payload) == 0 || payload[0] != '{' {
		return
	}
	if detail, ok := helps.ParseAntigravityStreamUsage(payload); ok {
		o.detail, o.hasUsage = detail, true
	}
	if bytes.Contains(payload, []byte(`"error"`)) && ojson.NewDoc(payload).Get("error").Exists() {
		o.sawError = true
	}
	helps.RecordAntigravityResponseThoughtSignaturesForScope(o.ctx, o.scope, payload)
}

// finish publishes usage and reports whether the response completed.
func (o *streamObserver) finish(readErr error) bool {
	if o.stream {
		if rest := bytes.TrimSpace(o.pending); len(rest) > 0 {
			o.line(rest)
		}
	} else if len(o.whole) > 0 {
		o.detail, o.hasUsage = helps.ParseAntigravityUsage(o.whole), true
		helps.RecordAntigravityResponseThoughtSignaturesForScope(o.ctx, o.scope, o.whole)
	}
	if readErr != nil && !o.hasUsage {
		o.reporter.PublishFailure(o.ctx, readErr)
		return false
	}
	o.reporter.Publish(o.ctx, o.detail)
	return readErr == nil && o.hasUsage && !o.sawError
}

// stream relays the upstream response and reports whether it completed.
func (h *Handler) stream(c *gin.Context, resp *http.Response, obs *streamObserver) bool {
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Debugf("antigravity-native: close upstream body: %v", errClose)
		}
	}()
	copyHeaders(c.Writer.Header(), resp.Header)
	c.Status(resp.StatusCode)
	c.Writer.WriteHeaderNow()
	buf := make([]byte, 32<<10)
	first := true
	var readErr error
	for {
		n, errRead := resp.Body.Read(buf)
		if n > 0 {
			if obs != nil {
				if first {
					obs.reporter.MarkFirstResponseByte()
					first = false
				}
				obs.observe(buf[:n])
			}
			if _, errWrite := c.Writer.Write(buf[:n]); errWrite != nil {
				readErr = errWrite
				break
			}
			c.Writer.Flush()
		}
		if errRead != nil {
			if !errors.Is(errRead, io.EOF) {
				readErr = errRead
			}
			break
		}
	}
	if obs == nil {
		return readErr == nil
	}
	return obs.finish(readErr)
}

func readBuffered(resp *http.Response) *bufferedResponse {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if errClose := resp.Body.Close(); errClose != nil {
		log.Debugf("antigravity-native: close upstream body: %v", errClose)
	}
	return &bufferedResponse{status: resp.StatusCode, header: resp.Header.Clone(), body: body}
}

func writeBuffered(c *gin.Context, resp *bufferedResponse) {
	copyHeaders(c.Writer.Header(), resp.header)
	c.Data(resp.status, c.Writer.Header().Get("Content-Type"), resp.body)
}

func (h *Handler) writeFinal(c *gin.Context, last *bufferedResponse, lastErr error) {
	if last != nil {
		writeBuffered(c, last)
		return
	}
	status := http.StatusServiceUnavailable
	message := "no Antigravity account available on the hub"
	if lastErr != nil {
		status = clienterror.HTTPStatusFromErrorOr(lastErr, http.StatusBadGateway)
		message = lastErr.Error()
		for _, value := range coreauth.SafeResponseHeaders(lastErr).Values("Retry-After") {
			c.Writer.Header().Add("Retry-After", value)
		}
	}
	c.JSON(status, gin.H{"error": gin.H{"code": status, "message": message, "status": googleStatus(status)}})
}

func googleStatus(status int) string {
	switch status {
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	default:
		return "UNAVAILABLE"
	}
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

func parseRequest(method string, body []byte) requestInfo {
	info := requestInfo{method: method, stream: method == "streamGenerateContent"}
	if len(bytes.TrimSpace(body)) == 0 {
		return info
	}
	doc := ojson.NewDoc(body)
	info.model = strings.TrimSpace(doc.Get("model").String())
	info.hasProject = doc.Get("project").Exists()
	return info
}

// quotaExhausted reports whether a 429 means the account's quota is used up
// (as opposed to a short rate limit), and how long to cool down.
func quotaExhausted(failed *bufferedResponse) (time.Duration, bool) {
	var wait time.Duration
	if delay := helps.MaxRetryDelayWithHeaders(failed.header, failed.body, time.Now()); delay != nil {
		wait = *delay
	}
	exhausted := wait >= quotaRetryThreshold
	if !exhausted {
		ojson.NewDoc(failed.body).Get("error.details").ForEach(func(_, d ojson.Result) bool {
			if d.Get("reason").String() == "QUOTA_EXHAUSTED" {
				exhausted = true
				return false
			}
			return true
		})
	}
	if !exhausted {
		return 0, false
	}
	if wait <= 0 {
		wait = time.Hour
	}
	return wait, true
}

func projectID(auth *coreauth.Auth) string {
	if auth == nil || auth.Metadata == nil {
		return ""
	}
	pid, _ := auth.Metadata["project_id"].(string)
	return antigravity.NormalizeQuotaProjectID(pid)
}
