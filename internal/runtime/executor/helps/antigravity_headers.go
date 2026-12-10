package helps

import (
	"context"
	"net/http"
	"strings"
)

// AntigravityHeaderValueIgnoreCase returns the first non-empty trimmed header value
// matching name case-insensitively.
func AntigravityHeaderValueIgnoreCase(headers http.Header, name string) string {
	if len(headers) == 0 {
		return ""
	}
	if val := strings.TrimSpace(headers.Get(name)); val != "" {
		return val
	}
	for key, values := range headers {
		if !strings.EqualFold(key, name) {
			continue
		}
		for _, raw := range values {
			if val := strings.TrimSpace(raw); val != "" {
				return val
			}
		}
	}
	return ""
}

// ForwardAntigravityNativeHeaders forwards allow-listed native Antigravity request
// headers from src into dst, ignoring values that contain CR/LF characters.
func ForwardAntigravityNativeHeaders(dst, src http.Header) {
	if dst == nil || len(src) == 0 {
		return
	}
	for _, name := range []string{"X-Goog-Request-Reason", "X-Vertex-AI-LLM-Shared-Request-Type"} {
		val := AntigravityHeaderValueIgnoreCase(src, name)
		if val != "" && !strings.ContainsAny(val, "\r\n") {
			dst.Set(name, val)
		}
	}
}

type antigravityNativeUserAgentKey struct{}

// WithAntigravityNativeUserAgent marks a request as coming from the real
// Antigravity client, whose own User-Agent should reach upstream unchanged.
// The native pass-through sets it so the header matches the request body the
// same client built. Anything that is not an Antigravity client label, or
// that carries control characters, is ignored.
func WithAntigravityNativeUserAgent(ctx context.Context, userAgent string) context.Context {
	userAgent = strings.TrimSpace(userAgent)
	if ctx == nil || !strings.HasPrefix(strings.ToLower(userAgent), "antigravity/") || strings.ContainsAny(userAgent, "\r\n") {
		return ctx
	}
	return context.WithValue(ctx, antigravityNativeUserAgentKey{}, userAgent)
}

// AntigravityNativeUserAgent returns the client User-Agent set by
// WithAntigravityNativeUserAgent, or "".
func AntigravityNativeUserAgent(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	userAgent, _ := ctx.Value(antigravityNativeUserAgentKey{}).(string)
	return userAgent
}
