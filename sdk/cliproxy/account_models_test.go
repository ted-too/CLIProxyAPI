package cliproxy

import (
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
)

func TestRegistrationFollowsWhatTheAccountReports(t *testing.T) {
	catalogue := []*ModelInfo{
		{ID: "claude-opus-5-5", Object: "model", OwnedBy: "anthropic", Type: "claude"},
		{ID: "claude-next-1", Object: "model", OwnedBy: "anthropic", Type: "claude"},
		{ID: "claude-3-5-haiku-20241022", Object: "model", OwnedBy: "anthropic", Type: "claude"},
	}
	own := []quota.Model{
		{ID: "claude-opus-5-5"},
		{ID: "claude-mythos-5-2", DisplayName: "Claude Mythos 5.2", ContextLength: 1000000, MaxOutputTokens: 128000,
			EffortLevels: []string{"low", "high"}, AdaptiveThinking: true, Images: true},
	}
	// A sibling lists claude-next-1 and this account does not.
	got := mergeAccountModels(catalogue, own, []string{"Claude-Next-1"}, "claude")

	ids := make([]string, 0, len(got))
	byID := map[string]*ModelInfo{}
	for _, model := range got {
		ids = append(ids, model.ID)
		byID[model.ID] = model
	}
	// The catalogue model nobody lists stays; the sibling's model goes; the
	// model the catalogue never heard of is added.
	if strings.Join(ids, ",") != "claude-opus-5-5,claude-3-5-haiku-20241022,claude-mythos-5-2" {
		t.Fatalf("registered %v", ids)
	}
	mythos := byID["claude-mythos-5-2"]
	if mythos.Type != "claude" || mythos.OwnedBy != "anthropic" || mythos.DisplayName != "Claude Mythos 5.2" ||
		mythos.ContextLength != 1000000 || mythos.MaxCompletionTokens != 128000 ||
		strings.Join(mythos.SupportedInputModalities, ",") != "text,image" {
		t.Fatalf("reported model described as %+v", mythos)
	}
	want := registry.ThinkingSupport{DynamicAllowed: true, Levels: []string{"low", "high"}}
	if mythos.Thinking == nil || mythos.Thinking.ZeroAllowed != want.ZeroAllowed || mythos.Thinking.DynamicAllowed != want.DynamicAllowed ||
		strings.Join(mythos.Thinking.Levels, ",") != strings.Join(want.Levels, ",") {
		t.Fatalf("reported model reasoning %+v", mythos.Thinking)
	}
}
