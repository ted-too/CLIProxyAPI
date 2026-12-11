package cliproxy

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/cachehealth"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxysession "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/session"
	log "github.com/sirupsen/logrus"
)

// applyAccountModels makes a credential's registration follow what the
// account itself reports. A model it lists that the catalogue lacks is
// added, described by what the provider said about it. A catalogue model it
// does not list is dropped when another account of the provider does list
// it: that model belongs to the other account. Catalogue models nobody lists
// are left alone, and so is a credential that has not reported.
//
// This is what sends a model only one account has to that account: it is
// the only credential registered for it, so every strategy sees one
// candidate.
func applyAccountModels(a *coreauth.Auth, models []*ModelInfo) []*ModelInfo {
	own, withheld, known := quota.Default().AccountModels(a)
	if !known {
		return models
	}
	return mergeAccountModels(models, own, withheld, a.Provider)
}

// mergeAccountModels is the rule applyAccountModels applies: catalogue
// models minus the withheld ones, plus what the account reported beyond the
// catalogue.
func mergeAccountModels(models []*ModelInfo, own []quota.Model, withheld []string, provider string) []*ModelInfo {
	drop := make(map[string]struct{}, len(withheld))
	for _, id := range withheld {
		drop[strings.ToLower(id)] = struct{}{}
	}
	have := make(map[string]struct{}, len(models))
	out := make([]*ModelInfo, 0, len(models)+len(own))
	var template *ModelInfo
	for _, model := range models {
		if model == nil {
			continue
		}
		if template == nil {
			template = model
		}
		key := strings.ToLower(model.ID)
		if _, gone := drop[key]; gone {
			continue
		}
		have[key] = struct{}{}
		out = append(out, model)
	}
	for _, reported := range own {
		if _, listed := have[strings.ToLower(reported.ID)]; listed {
			continue
		}
		out = append(out, reportedModelInfo(reported, template, provider))
	}
	return out
}

// reportedModelInfo describes a model the catalogue does not know from what
// its provider reported. template is any catalogue model of the same
// provider; it supplies what a provider never says about itself.
func reportedModelInfo(reported quota.Model, template *ModelInfo, provider string) *ModelInfo {
	info := &ModelInfo{
		ID:                        reported.ID,
		Object:                    "model",
		Created:                   reported.Created,
		OwnedBy:                   strings.ToLower(strings.TrimSpace(provider)),
		Type:                      strings.ToLower(strings.TrimSpace(provider)),
		DisplayName:               reported.DisplayName,
		ContextLength:             reported.ContextLength,
		MaxCompletionTokens:       reported.MaxOutputTokens,
		SupportedInputModalities:  []string{"text"},
		SupportedOutputModalities: []string{"text"},
	}
	if template != nil {
		info.Object, info.OwnedBy, info.Type = template.Object, template.OwnedBy, template.Type
	}
	if reported.Images {
		info.SupportedInputModalities = append(info.SupportedInputModalities, "image")
	}
	if len(reported.EffortLevels) > 0 || reported.AdaptiveThinking {
		info.Thinking = &registry.ThinkingSupport{
			ZeroAllowed:    reported.ThinkingOff,
			DynamicAllowed: reported.AdaptiveThinking,
			Levels:         append([]string(nil), reported.EffortLevels...),
		}
	}
	return info
}

// bindQuotaRouting connects the quota tracker to the two things it cannot
// reach itself: the model registry, to tell which models only one credential
// can serve, and conversation bindings, to let one go.
func (s *Service) bindQuotaRouting() {
	quota.Default().OnModelsChanged(s.reregisterProviderModels)
	quota.Default().BindRouting(registry.GetGlobalRegistry().ClientSupportsModel, s.releaseConversation)
	cachehealth.Default().OnLapse(s.freeConversation)
}

// reregisterProviderModels redoes model registration for every credential of
// a provider, after one of them reported a different set of models. What one
// account lists decides what its siblings are given.
func (s *Service) reregisterProviderModels(provider string) {
	if s == nil || s.coreManager == nil {
		return
	}
	for _, auth := range s.coreManager.List() {
		if auth == nil || auth.Disabled || !strings.EqualFold(strings.TrimSpace(auth.Provider), provider) {
			continue
		}
		s.refreshModelRegistrationForAuth(auth)
	}
	log.Infof("model registration redone for %s from the model lists its accounts report", provider)
}

// freeConversation drops the binding of a conversation whose cache has
// lapsed. Unlike a release it steers the conversation nowhere: its next
// request is routed like a new conversation's, back to the same credential
// if that is where new work goes.
func (s *Service) freeConversation(sessionID string) {
	if s == nil || s.coreManager == nil {
		return
	}
	normalized := cliproxysession.NormalizeExplicitID(sessionID)
	if normalized == "" {
		return
	}
	if result := s.coreManager.InvalidateSessionAffinity(normalized); result.Removed > 0 {
		// The same eight characters the dashboard shows for it.
		log.Infof("cache: a conversation quiet past its cache lifetime is routed afresh by its next request (session=%.8s)", normalized[strings.LastIndex(normalized, ":")+1:])
	}
}

// releaseConversation drops a conversation's binding to its credential, as
// the management release endpoint does, so its next request is routed afresh.
func (s *Service) releaseConversation(sessionID string) {
	if s == nil || s.coreManager == nil {
		return
	}
	cachehealth.Default().Release(sessionID)
	if normalized := cliproxysession.NormalizeExplicitID(sessionID); normalized != "" {
		s.coreManager.InvalidateSessionAffinity(normalized)
	}
}
