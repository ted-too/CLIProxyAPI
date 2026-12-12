package managementv8

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
)

// ProviderModel is one model the hub offers through a provider's accounts.
type ProviderModel struct {
	ID            string   `json:"id"`
	DisplayName   string   `json:"display_name,omitempty"`
	ContextLength int      `json:"context_length,omitempty"`
	Reasoning     []string `json:"reasoning,omitempty"`
	// Created is a Unix time in seconds, when the provider or the catalogue
	// gives one.
	Created int64 `json:"created,omitempty"`
	// Accounts are the auth indexes of the accounts that serve it.
	Accounts []string `json:"accounts"`
	// Reported is set when an account listed the model itself. InCatalogue
	// is set when the hub's built-in catalogue has it. A model that is
	// reported and not in the catalogue is one the provider added since the
	// catalogue was cut; one in the catalogue that no account reports is
	// offered on the catalogue's word alone.
	Reported    bool `json:"reported"`
	InCatalogue bool `json:"in_catalogue"`
	// FirstSeen is when its accounts began listing it, as a Unix time in
	// seconds: the earliest of them. It is absent when any of them had it on
	// the first list the hub ever read, because then it is not new.
	FirstSeen int64 `json:"first_seen,omitempty"`
}

// ProviderReport is what the hub can do with one provider.
type ProviderReport struct {
	Provider string `json:"provider"`
	// Accounts is how many enabled accounts it has.
	Accounts int `json:"accounts"`
	// ReadsLimits is whether the hub can read the provider's limits at all,
	// and ListsModels whether its accounts can say which models they have.
	ReadsLimits bool `json:"reads_limits"`
	ListsModels bool `json:"lists_models"`
	// ModelsReadAt is the oldest of its accounts' model lists, and
	// ModelsUnread the auth indexes of accounts that have not given one.
	// Both are only set for a provider that lists models.
	ModelsReadAt *time.Time      `json:"models_read_at,omitempty"`
	ModelsUnread []string        `json:"models_unread,omitempty"`
	Models       []ProviderModel `json:"models"`
}

// GetProviders returns, for every provider with an enabled account, what
// the hub can read from it and the models it offers through it: which
// accounts serve each model, and whether the model is known from the
// account's own list, from the built-in catalogue, or both. It asks no
// provider.
func (h *Handler) GetProviders(c *gin.Context) {
	reports := map[string]*ProviderReport{}
	models := map[string]map[string]*ProviderModel{}
	if h != nil && h.authManager != nil {
		for _, auth := range h.authManager.List() {
			if auth == nil || auth.Disabled {
				continue
			}
			provider := strings.ToLower(strings.TrimSpace(auth.Provider))
			if provider == "" {
				continue
			}
			report := reports[provider]
			if report == nil {
				report = &ProviderReport{Provider: provider, Models: []ProviderModel{}}
				report.ReadsLimits, report.ListsModels = quota.Default().Reads(provider)
				reports[provider], models[provider] = report, map[string]*ProviderModel{}
			}
			report.Accounts++
			index := auth.EnsureIndex()

			// The models the account lists itself, with when each appeared.
			reported := map[string]int64{}
			if report.ListsModels {
				own, _, known := quota.Default().AccountModels(auth)
				for _, model := range own {
					reported[strings.ToLower(model.ID)] = model.FirstSeen
				}
				if at := quota.Default().ModelsReadAt(auth); known && !at.IsZero() {
					if at = at.UTC(); report.ModelsReadAt == nil || at.Before(*report.ModelsReadAt) {
						report.ModelsReadAt = &at
					}
				} else {
					report.ModelsUnread = append(report.ModelsUnread, index)
				}
			}
			for _, info := range registry.GetGlobalRegistry().GetModelsForClient(auth.ID) {
				if info == nil || strings.TrimSpace(info.ID) == "" {
					continue
				}
				model := models[provider][info.ID]
				if model == nil {
					model = &ProviderModel{
						ID: info.ID, DisplayName: info.DisplayName, ContextLength: info.ContextLength, Created: info.Created,
						Accounts:    []string{},
						InCatalogue: registry.LookupStaticModelInfoByChannel(info.ID, provider) != nil,
					}
					if info.Thinking != nil {
						model.Reasoning = append([]string(nil), info.Thinking.Levels...)
					}
					models[provider][info.ID] = model
				}
				model.Accounts = append(model.Accounts, index)
				if seen, listed := reported[strings.ToLower(info.ID)]; listed {
					switch {
					case !model.Reported:
						model.FirstSeen = seen
					case seen == 0 || model.FirstSeen == 0:
						model.FirstSeen = 0
					case seen < model.FirstSeen:
						model.FirstSeen = seen
					}
					model.Reported = true
				}
			}
		}
	}
	out := make([]ProviderReport, 0, len(reports))
	for provider, report := range reports {
		for _, model := range models[provider] {
			sort.Strings(model.Accounts)
			report.Models = append(report.Models, *model)
		}
		// What an account reports beyond the catalogue first, then newest.
		sort.Slice(report.Models, func(i, j int) bool {
			a, b := report.Models[i], report.Models[j]
			if beyondA, beyondB := a.Reported && !a.InCatalogue, b.Reported && !b.InCatalogue; beyondA != beyondB {
				return beyondA
			}
			if a.Created != b.Created {
				return a.Created > b.Created
			}
			return a.ID < b.ID
		})
		sort.Strings(report.ModelsUnread)
		out = append(out, *report)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Provider < out[j].Provider })
	c.JSON(http.StatusOK, gin.H{"generated_at": time.Now().UTC(), "providers": out})
}
