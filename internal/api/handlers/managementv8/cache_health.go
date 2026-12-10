package managementv8

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/cachehealth"
)

const defaultCacheConversations = 50

// GetCacheHealth returns prompt-cache tallies per credential and per
// conversation since the proxy started: how much input was read from cache,
// written to it, or sent uncached; which conversations changed account and
// what that cost; and findings where a conversation keeps rewriting its cache.
//
// Query parameters:
//   - limit: how many of the most recently active conversations to return
//     (default 50, 0 for all).
//
// The tallies are held in memory and start again when the proxy restarts.
func (h *Handler) GetCacheHealth(c *gin.Context) {
	limit := defaultCacheConversations
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		parsed, errParse := strconv.Atoi(raw)
		if errParse != nil || parsed < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "limit must be a non-negative integer"})
			return
		}
		limit = parsed
	}
	report := cachehealth.Default().Report(time.Now(), limit)
	if h != nil && h.authManager != nil {
		labels := make(map[string]string)
		for _, auth := range h.authManager.List() {
			if auth == nil {
				continue
			}
			if _, value := auth.AccountInfo(); strings.TrimSpace(value) != "" {
				labels[auth.ID] = strings.TrimSpace(value)
			} else if label := strings.TrimSpace(auth.Label); label != "" {
				labels[auth.ID] = label
			}
		}
		for i := range report.Accounts {
			report.Accounts[i].Label = labels[report.Accounts[i].AuthID]
		}
	}
	c.JSON(http.StatusOK, report)
}
