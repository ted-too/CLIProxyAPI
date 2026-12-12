package quota

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// Accounts of one provider do not all have the same models: a provider can
// give a model to some accounts only. Each account says which models it has,
// so the proxy asks instead of being told. Model registration follows the
// answer, which is all routing needs: a request for a model only one account
// lists has one candidate.
const (
	keyModelsPrefix = "quota:v1:models:"
	// modelsInterval is the shortest gap between two reads of one account's
	// model list. It rides on the quota read, so it too only follows traffic.
	modelsInterval = 6 * time.Hour
	// modelsTTL is how long a stored list is kept. What an account has changes
	// rarely, so a restart after days of idling still knows it.
	modelsTTL = 30 * 24 * time.Hour
	// maxModelPages bounds a paginated model list.
	maxModelPages = 10
)

// Model is one model an account says it has, with what the provider reports
// about it. The extra fields describe a model the built-in catalogue does
// not know yet.
type Model struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name,omitempty"`
	// Created is a Unix time in seconds.
	Created         int64 `json:"created,omitempty"`
	ContextLength   int   `json:"context_length,omitempty"`
	MaxOutputTokens int   `json:"max_output_tokens,omitempty"`
	// EffortLevels are the reasoning levels the model accepts, lowest first.
	EffortLevels []string `json:"effort_levels,omitempty"`
	// AdaptiveThinking means the model sizes its own reasoning.
	AdaptiveThinking bool `json:"adaptive_thinking,omitempty"`
	// ThinkingOff means reasoning can be turned off.
	ThinkingOff bool `json:"thinking_off,omitempty"`
	Images      bool `json:"images,omitempty"`
	// FirstSeen is when the account began listing the model, as a Unix time
	// in seconds. It is 0 for a model that was on the first list ever read
	// from the account: how long that one has been there is not known.
	FirstSeen int64 `json:"first_seen,omitempty"`
}

// ModelLister is implemented by sources whose provider lets an account list
// its own models.
type ModelLister interface {
	Models(ctx context.Context, client Client, auth *coreauth.Auth, cfg *config.Config) ([]Model, error)
}

// modelList is what one credential last reported.
type modelList struct {
	At     time.Time `json:"at"`
	Models []Model   `json:"models"`
}

func modelsKey(authID string) string { return keyModelsPrefix + kvstore.HashKeyPart(authID) }

// OnModelsChanged registers fn to be called with a provider's name whenever
// one of its credentials reports a different set of models, and once per
// provider when stored lists are restored. It runs on its own goroutine.
func (t *Tracker) OnModelsChanged(fn func(provider string)) {
	t.mu.Lock()
	t.onModels = fn
	t.mu.Unlock()
}

// refreshModels reads a credential's model list when the last attempt is
// older than modelsInterval. It is called where quota reads are, so it
// follows the same demand: no traffic, no reads.
func (t *Tracker) refreshModels(ctx context.Context, creds Credentials, source Source, auth *coreauth.Auth) {
	lister, ok := source.(ModelLister)
	if !ok {
		return
	}
	now := t.now()
	var cfg *config.Config
	t.mu.Lock()
	if last, tried := t.modelsAttempted[auth.ID]; tried && now.Sub(last) < modelsInterval {
		t.mu.Unlock()
		return
	}
	t.modelsAttempted[auth.ID] = now
	if t.cfg != nil {
		cfg = t.cfg()
	}
	t.mu.Unlock()

	models, errList := lister.Models(ctx, creds, auth, cfg)
	if errList != nil || len(models) == 0 {
		if errList != nil && ctx.Err() == nil {
			log.Warnf("quota: model list failed auth=%s provider=%s: %v", auth.EnsureIndex(), providerKey(auth), errList)
		}
		// Keep the last list, and try again once a quota read would be due:
		// a provider that will not list models is not asked on every pass.
		t.mu.Lock()
		t.modelsAttempted[auth.ID] = now.Add(DefaultInterval - modelsInterval)
		t.mu.Unlock()
		return
	}
	list := modelList{At: now.UTC(), Models: models}
	t.mu.Lock()
	previous, had := t.models[auth.ID]
	if had {
		// A model that was not on the last list has just appeared.
		since := make(map[string]int64, len(previous.Models))
		for _, model := range previous.Models {
			since[strings.ToLower(model.ID)] = model.FirstSeen
		}
		for i := range list.Models {
			if seen, listed := since[strings.ToLower(list.Models[i].ID)]; listed {
				list.Models[i].FirstSeen = seen
			} else {
				list.Models[i].FirstSeen = now.Unix()
			}
		}
	}
	t.models[auth.ID] = list
	notify := t.onModels
	t.mu.Unlock()
	kvstore.KVSetJSONBestEffort(ctx, modelsKey(auth.ID), list, modelsTTL)
	if had && sameModelIDs(previous.Models, models) {
		return
	}
	log.Infof("quota: auth=%s provider=%s reports %d models", auth.EnsureIndex(), providerKey(auth), len(models))
	if notify != nil {
		go notify(providerKey(auth))
	}
}

// restoreModels loads the stored model lists and announces each provider
// that has one, so registration catches up with what was known before the
// restart.
func (t *Tracker) restoreModels(ctx context.Context, auths []*coreauth.Auth) {
	providers := make(map[string]struct{})
	for _, auth := range auths {
		if auth == nil {
			continue
		}
		var list modelList
		if _, found := kvstore.KVGetJSONBestEffort(ctx, modelsKey(auth.ID), &list); !found || len(list.Models) == 0 {
			continue
		}
		t.mu.Lock()
		if _, held := t.models[auth.ID]; !held {
			t.models[auth.ID] = list
			t.modelsAttempted[auth.ID] = list.At
			providers[providerKey(auth)] = struct{}{}
		}
		t.mu.Unlock()
	}
	t.mu.RLock()
	notify := t.onModels
	t.mu.RUnlock()
	if notify == nil {
		return
	}
	for provider := range providers {
		go notify(provider)
	}
}

// AccountModels returns what a credential says about its models: the list it
// reported, and the models it must not be given because another account of
// the same provider lists them and this one does not. known is false while
// the credential has not reported, and then nothing should be changed.
func (t *Tracker) AccountModels(auth *coreauth.Auth) (own []Model, withheld []string, known bool) {
	if t == nil || auth == nil {
		return nil, nil, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	list, ok := t.models[auth.ID]
	if !ok || len(list.Models) == 0 {
		return nil, nil, false
	}
	has := make(map[string]struct{}, len(list.Models))
	for _, model := range list.Models {
		has[strings.ToLower(model.ID)] = struct{}{}
	}
	seen := make(map[string]struct{})
	for otherID, other := range t.models {
		if otherID == auth.ID || t.peers[otherID] != providerKey(auth) {
			continue
		}
		for _, model := range other.Models {
			key := strings.ToLower(model.ID)
			if _, mine := has[key]; mine {
				continue
			}
			if _, dup := seen[key]; !dup {
				seen[key] = struct{}{}
				withheld = append(withheld, model.ID)
			}
		}
	}
	sort.Strings(withheld)
	return append([]Model(nil), list.Models...), withheld, true
}

// Reads reports what the tracker can read for a provider: its limits, and
// its accounts' own model lists.
func (t *Tracker) Reads(provider string) (limits, models bool) {
	if t == nil {
		return false, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	source, ok := t.sources[strings.ToLower(strings.TrimSpace(provider))]
	if !ok {
		return false, false
	}
	_, lists := source.(ModelLister)
	return true, lists
}

// ModelsReadAt returns when a credential last reported its models; the
// zero time when it never has.
func (t *Tracker) ModelsReadAt(auth *coreauth.Auth) time.Time {
	if t == nil || auth == nil {
		return time.Time{}
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.models[auth.ID].At
}

// modelsOf returns the model IDs a credential reported, and those among
// them that no other enabled credential can serve.
func (t *Tracker) modelsOf(authID string) (models, exclusive []string) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	for _, model := range t.models[authID].Models {
		models = append(models, model.ID)
		if t.exclusiveLocked(authID, model.ID) {
			exclusive = append(exclusive, model.ID)
		}
	}
	return models, exclusive
}

func sameModelIDs(a, b []Model) bool {
	if len(a) != len(b) {
		return false
	}
	ids := make(map[string]struct{}, len(a))
	for _, model := range a {
		ids[strings.ToLower(model.ID)] = struct{}{}
	}
	for _, model := range b {
		if _, ok := ids[strings.ToLower(model.ID)]; !ok {
			return false
		}
	}
	return true
}

// Models implements ModelLister with Anthropic's model list, which answers
// for the account the token belongs to.
func (s ClaudeSource) Models(ctx context.Context, client Client, auth *coreauth.Auth, cfg *config.Config) ([]Model, error) {
	base := strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	if base == "" {
		base = "https://api.anthropic.com"
	}
	headers := http.Header{}
	headers.Set("anthropic-beta", "oauth-2025-04-20")
	headers.Set("anthropic-version", "2023-06-01")
	headers.Set("User-Agent", "claude-cli/"+helps.DefaultClaudeVersion(cfg)+" (external, cli)")
	var out []Model
	after := ""
	for page := 0; page < maxModelPages; page++ {
		target := base + "/v1/models?limit=1000"
		if after != "" {
			target += "&after_id=" + url.QueryEscape(after)
		}
		data, errFetch := fetchJSON(ctx, client, auth, http.MethodGet, target, nil, headers)
		if errFetch != nil {
			return nil, errFetch
		}
		models, more, last := parseClaudeModels(data)
		out = append(out, models...)
		if !more || last == "" || last == after {
			break
		}
		after = last
	}
	return out, nil
}

// claudeEffortLevels is the order Anthropic's effort levels are listed in.
var claudeEffortLevels = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

func parseClaudeModels(data []byte) (models []Model, more bool, last string) {
	doc := ojson.NewDoc(data)
	doc.Get("data").ForEach(func(_, entry ojson.Result) bool {
		id := strings.TrimSpace(entry.Get("id").String())
		if id == "" {
			return true
		}
		model := Model{
			ID:               id,
			DisplayName:      strings.TrimSpace(entry.Get("display_name").String()),
			ContextLength:    int(entry.Get("max_input_tokens").Int()),
			MaxOutputTokens:  int(entry.Get("max_tokens").Int()),
			AdaptiveThinking: entry.Get("capabilities.thinking.types.adaptive.supported").Bool(),
			ThinkingOff:      entry.Get("capabilities.thinking.types.disabled.supported").Bool(),
			Images:           entry.Get("capabilities.image_input.supported").Bool(),
		}
		if created := parseTime(entry.Get("created_at").String()); created != nil {
			model.Created = created.Unix()
		}
		for _, level := range claudeEffortLevels {
			if entry.Get("capabilities.effort." + level + ".supported").Bool() {
				model.EffortLevels = append(model.EffortLevels, level)
			}
		}
		models = append(models, model)
		return true
	})
	return models, doc.Get("has_more").Bool(), strings.TrimSpace(doc.Get("last_id").String())
}
