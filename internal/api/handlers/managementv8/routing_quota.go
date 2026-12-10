package managementv8

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/quota"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// GetRoutingQuota returns every credential's limit windows and banked resets,
// the order new sessions would try them in, and advice on each banked reset.
//
// Query parameters:
//   - model: compute the routing order for this model's limits. Empty means
//     limits that cover every model.
//   - refresh: "true" re-reads every credential's quota before answering.
//
// Quota is read on demand. Without refresh, accounts last read more than
// min_refresh_interval_seconds ago are re-read in the background and appear
// on the next request; an idle proxy makes no upstream calls.
//
// The endpoint is read-only: the proxy never redeems a banked reset.
func (h *Handler) GetRoutingQuota(c *gin.Context) {
	tracker := quota.Default()
	if refresh := strings.ToLower(strings.TrimSpace(c.Query("refresh"))); refresh == "true" || refresh == "1" {
		tracker.RefreshAll(c.Request.Context(), true)
	}
	report := tracker.Report(strings.TrimSpace(c.Query("model")), time.Now())
	strategy := ""
	if h != nil && h.authManager != nil {
		strategy = coreauth.SelectorStrategyName(h.authManager.Selector())
	}
	c.JSON(http.StatusOK, gin.H{
		"generated_at":                 report.GeneratedAt,
		"model":                        report.Model,
		"strategy":                     strategy,
		"min_refresh_interval_seconds": report.MinRefreshIntervalSeconds,
		"accounts":                     report.Accounts,
		"routing":                      report.Routing,
		"recommendations":              report.Recommendations,
	})
}
