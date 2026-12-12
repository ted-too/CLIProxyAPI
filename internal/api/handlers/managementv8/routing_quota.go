package managementv8

import (
	"net/http"
	"strconv"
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
//   - model: return only the routing order this model gets. Without it there
//     is one order per model family.
//   - refresh: "all" (or "true") re-reads every credential before answering;
//     "none" answers from what is already known and asks no provider; the
//     default, "due", re-reads in the background the credentials last read
//     more than min_refresh_interval_seconds ago, which then appear on the
//     next request.
//
// Quota is read on demand; an idle proxy makes no upstream calls.
//
// The endpoint is read-only: the proxy never redeems a banked reset.
func (h *Handler) GetRoutingQuota(c *gin.Context) {
	tracker := quota.Default()
	model := strings.TrimSpace(c.Query("model"))
	var report quota.Report
	switch strings.ToLower(strings.TrimSpace(c.Query("refresh"))) {
	case "all", "true", "1":
		tracker.RefreshAll(c.Request.Context(), true)
		report = tracker.CachedReport(model, time.Now())
	case "none", "false", "0":
		report = tracker.CachedReport(model, time.Now())
	default:
		report = tracker.Report(model, time.Now())
	}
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

// GetRoutingQuotaHistory returns how each credential's limit windows filled
// over time, as the readings the proxy already took. It asks no provider.
//
// Query parameters:
//   - days: how many days back, default 14, at most quota.MaxHistoryDays.
func (h *Handler) GetRoutingQuotaHistory(c *gin.Context) {
	days := 14
	if raw := strings.TrimSpace(c.Query("days")); raw != "" {
		if parsed, errParse := strconv.Atoi(raw); errParse == nil && parsed > 0 {
			days = parsed
		}
	}
	c.JSON(http.StatusOK, quota.Default().History(c.Request.Context(), days, time.Now()))
}

// PutRoutingQuotaSize sets the plan size of one credential: how much allowance
// its limits hold relative to a base plan (5 for a "5x" plan). The owner sets
// it; it is never read from a provider's plan name. Routing does not use it.
//
// Body: {"auth_index": "...", "size": 5}
func (h *Handler) PutRoutingQuotaSize(c *gin.Context) {
	var body struct {
		AuthIndex string  `json:"auth_index"`
		Size      float64 `json:"size"`
	}
	if errBind := c.ShouldBindJSON(&body); errBind != nil || strings.TrimSpace(body.AuthIndex) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "auth_index and size are required"})
		return
	}
	if errSet := quota.Default().SetSize(c.Request.Context(), strings.TrimSpace(body.AuthIndex), body.Size); errSet != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": errSet.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// PutRoutingQuotaEnd records when the owner says an account stops for good,
// such as a trial they will not keep. Routing then treats that as the
// deadline for what the account has left, once it comes before the
// account's next reset.
//
// Body: {"auth_index": "...", "ends_at": "2027-01-11T00:00:00Z"}; a null or
// missing ends_at clears it.
func (h *Handler) PutRoutingQuotaEnd(c *gin.Context) {
	var body struct {
		AuthIndex string     `json:"auth_index"`
		EndsAt    *time.Time `json:"ends_at"`
	}
	if errBind := c.ShouldBindJSON(&body); errBind != nil || strings.TrimSpace(body.AuthIndex) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "auth_index is required, and ends_at must be a time or null"})
		return
	}
	if errSet := quota.Default().SetEnd(c.Request.Context(), strings.TrimSpace(body.AuthIndex), body.EndsAt); errSet != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": errSet.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// PutRoutingQuotaCost records what the owner pays for an account each month,
// in US dollars. The usage report sets it against what the account's use
// would have cost at list prices. Routing does not use it.
//
// Body: {"auth_index": "...", "monthly_cost": 200}; zero is a free account,
// and a null or missing monthly_cost clears it.
func (h *Handler) PutRoutingQuotaCost(c *gin.Context) {
	var body struct {
		AuthIndex   string   `json:"auth_index"`
		MonthlyCost *float64 `json:"monthly_cost"`
	}
	if errBind := c.ShouldBindJSON(&body); errBind != nil || strings.TrimSpace(body.AuthIndex) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "auth_index is required, and monthly_cost must be a number or null"})
		return
	}
	if errSet := quota.Default().SetMonthlyCost(c.Request.Context(), strings.TrimSpace(body.AuthIndex), body.MonthlyCost); errSet != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": errSet.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
