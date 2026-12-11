package managementv8

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/cachehealth"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/problems"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxysession "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/session"
)

const (
	defaultLiveMinutes  = 30
	maxLiveMinutes      = 24 * 60
	defaultProblemHours = 24
	maxProblemHours     = 7 * 24
	// failingWindow is how recent a failed try must be to count as failing now.
	failingWindow = 10 * time.Minute
)

// GetActivity returns what the hub is doing and what went wrong lately:
// the conversations that made a request recently, with the credential each
// is on and whether routing still holds it there, the recent problems
// (failed tries and conversations that changed credential), and "failing":
// by kind, the tries of the last ten minutes that were not seen to go
// through afterwards. It asks no provider.
//
// Query parameters:
//   - minutes: how recent a conversation's latest request must be (default
//     30, maximum 1440).
//   - hours: how far back problems go (default 24, maximum 168).
func (h *Handler) GetActivity(c *gin.Context) {
	minutes, okMinutes := boundedQuery(c, "minutes", defaultLiveMinutes, maxLiveMinutes)
	hours, okHours := boundedQuery(c, "hours", defaultProblemHours, maxProblemHours)
	if !okMinutes || !okHours {
		c.JSON(http.StatusBadRequest, gin.H{"error": "minutes and hours must be positive integers"})
		return
	}
	now := time.Now()
	live := cachehealth.Default().Live(now, time.Duration(minutes)*time.Minute)
	if h != nil && h.authManager != nil {
		for i := range live {
			if auth, status := h.authManager.LookupSessionAffinity(live[i].Provider, live[i].Model, live[i].SessionID); status == "bound" && auth != nil {
				live[i].Bound, live[i].BoundAuthIndex = true, strings.TrimSpace(auth.EnsureIndex())
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"generated_at":   now.UTC(),
		"window_minutes": minutes,
		"window_hours":   hours,
		"conversations":  live,
		"problems":       problems.Default().Recent(now, time.Duration(hours)*time.Hour),
		"failing":        problems.Default().Failing(now, failingWindow),
	})
}

// boundedQuery reads a positive integer query parameter, capped at max.
func boundedQuery(c *gin.Context, name string, fallback, max int) (int, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return fallback, true
	}
	parsed, errParse := strconv.Atoi(raw)
	if errParse != nil || parsed < 1 {
		return 0, false
	}
	if parsed > max {
		parsed = max
	}
	return parsed, true
}

// ReleaseConversation lets a conversation go from the credential it is on:
// its session-affinity binding is dropped and routing stops preferring the
// credential that served it last, so its next request is routed afresh. The
// request in flight, if any, is not touched. The next request sends its
// prompt uncached when it lands on a different credential.
//
// Antigravity conversations are refused: the router marks a conversation
// that changed Antigravity account as cross-account and then will not fail
// it over again, so a move could leave it stuck on an account that runs out.
//
// Body: {"session_id": "..."}.
func (h *Handler) ReleaseConversation(c *gin.Context) {
	if h == nil || h.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "core auth manager unavailable"})
		return
	}
	var body struct {
		SessionID string `json:"session_id"`
	}
	if errBind := c.ShouldBindJSON(&body); errBind != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	raw := strings.TrimSpace(body.SessionID)
	if raw == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "session_id is required"})
		return
	}
	provider, known := cachehealth.Default().ProviderOf(raw)
	if known && strings.EqualFold(provider, "antigravity") {
		c.JSON(http.StatusConflict, gin.H{"error": "Antigravity conversations stay on their account"})
		return
	}
	cachehealth.Default().Release(raw)
	// A conversation with no finished request yet is bound without being
	// known to the tracker; its binding is still dropped.
	var result coreauth.SessionAffinityInvalidationResult
	if sessionID := cliproxysession.NormalizeExplicitID(raw); sessionID != "" {
		result = h.authManager.InvalidateSessionAffinity(sessionID)
	}
	if !known && result.Removed+result.CacheRemoved+result.LCPRemoved == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such conversation"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"status":        "ok",
		"session_id":    raw,
		"removed":       result.Removed,
		"cache_removed": result.CacheRemoved,
		"lcp_removed":   result.LCPRemoved,
	})
}
