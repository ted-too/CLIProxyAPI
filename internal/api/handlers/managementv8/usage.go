package managementv8

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/cachehealth"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/prices"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/usagereport"
)

// GetUsage returns how many tokens the hub served and what they would have
// cost at list prices: in all, by day, by provider, by model and by account,
// with what the owner pays for each account beside what its use was worth.
//
// Query parameters:
//   - days: how many UTC days to cover, ending today (default 7, maximum 90).
//
// It asks no provider. The price list is LiteLLM's published one, read at
// most once a day and only when this is asked for.
func (h *Handler) GetUsage(c *gin.Context) {
	days := defaultCacheDays
	if raw := strings.TrimSpace(c.Query("days")); raw != "" {
		parsed, errParse := strconv.Atoi(raw)
		if errParse != nil || parsed < 1 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "days must be a positive integer"})
			return
		}
		days = parsed
	}
	now := time.Now()
	tracker := cachehealth.Default()
	tallies := tracker.Usage(c.Request.Context(), now, days)
	seen := make(map[string]bool)
	var models []string
	for _, day := range tallies {
		for _, tally := range day.Models {
			if !seen[tally.Model] {
				seen[tally.Model] = true
				models = append(models, tally.Model)
			}
		}
	}
	// How a model's cache writes have split between short and long, from
	// the writes its provider named a lifetime for.
	type writes struct{ long, all int64 }
	split := make(map[[2]string]writes)
	for _, lifetime := range tracker.Lifetimes() {
		var w writes
		for seconds, tokens := range lifetime.WrittenSeconds {
			w.all += tokens
			if seconds >= int64(time.Hour/time.Second) {
				w.long += tokens
			}
		}
		split[[2]string{lifetime.Provider, lifetime.Model}] = w
	}
	report := usagereport.Build(usagereport.Inputs{
		Now:    now,
		Days:   tallies,
		Prices: prices.Default().Table(c.Request.Context(), models),
		LongWriteShare: func(provider, model string) float64 {
			if w := split[[2]string{provider, model}]; w.all > 0 {
				return float64(w.long) / float64(w.all)
			}
			return 0
		},
		MonthlyCost: quota.Default().MonthlyCost,
	})
	labels := h.accountLabels()
	for i := range report.Accounts {
		report.Accounts[i].Label = labels[report.Accounts[i].AuthID]
	}
	c.JSON(http.StatusOK, report)
}

// accountLabels names each credential by its account, else its label.
func (h *Handler) accountLabels() map[string]string {
	labels := make(map[string]string)
	if h == nil || h.authManager == nil {
		return labels
	}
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
	return labels
}
