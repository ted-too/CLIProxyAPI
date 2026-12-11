package managementv8

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/cachehealth"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/problems"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/quota"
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
	for i := range live {
		live[i].MoveTo, live[i].Fixed = quota.Default().MoveTarget(live[i].Provider, live[i].Model, currentAccount(live[i]), now)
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

// currentAccount is the credential a conversation is on: the one routing
// holds it on when that is known, else the one that served it last.
func currentAccount(conversation cachehealth.LiveConversation) string {
	if conversation.BoundAuthIndex != "" {
		return conversation.BoundAuthIndex
	}
	return conversation.AuthIndex
}

// fixedMessages say why a conversation cannot be moved, by quota.Fixed* code.
var fixedMessages = map[string]string{
	quota.FixedOnlyAccount: "no other account can serve this conversation's model",
	quota.FixedNoRoom:      "no other account has quota left for this conversation",
}

// ReleaseConversation moves a conversation off the credential it is on: its
// session-affinity binding is dropped and its next request is routed to
// another credential, the first in routing order that can take it. The
// request in flight, if any, is not touched. The next request sends its
// prompt uncached, and an Antigravity conversation also loses the thought
// signatures its earlier accounts produced.
//
// A conversation that has nowhere to go is refused with 409 and a "reason":
// "only_account" when no other account can serve its model, "no_room" when
// none of those has quota left for it. The activity report says the same
// beforehand, as "fixed".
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
	conversation, known := cachehealth.Default().Conversation(raw)
	moveTo := ""
	if known {
		if auth, status := h.authManager.LookupSessionAffinity(conversation.Provider, conversation.Model, conversation.SessionID); status == "bound" && auth != nil {
			conversation.BoundAuthIndex = strings.TrimSpace(auth.EnsureIndex())
		}
		var fixed string
		if moveTo, fixed = quota.Default().MoveTarget(conversation.Provider, conversation.Model, currentAccount(conversation), time.Now()); fixed != "" {
			c.JSON(http.StatusConflict, gin.H{"error": fixedMessages[fixed], "reason": fixed})
			return
		}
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
		"move_to":       moveTo,
		"removed":       result.Removed,
		"cache_removed": result.CacheRemoved,
		"lcp_removed":   result.LCPRemoved,
	})
}
