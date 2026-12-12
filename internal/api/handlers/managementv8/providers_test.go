package managementv8

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestGetProvidersSaysWhatEachProviderOffers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	manager := coreauth.NewManager(nil, nil, nil)
	register := func(id, provider string, models ...string) string {
		auth, errRegister := manager.Register(t.Context(), &coreauth.Auth{ID: id, Provider: provider})
		if errRegister != nil {
			t.Fatalf("register %s: %v", id, errRegister)
		}
		infos := make([]*registry.ModelInfo, 0, len(models))
		for _, model := range models {
			infos = append(infos, &registry.ModelInfo{ID: model, ContextLength: 272000})
		}
		registry.GetGlobalRegistry().RegisterClient(id, provider, infos)
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(id) })
		return auth.EnsureIndex()
	}
	first := register("providers-test-codex-1", "codex", "gpt-6-astra", "providers-test-model")
	second := register("providers-test-codex-2", "codex", "gpt-6-astra")
	register("providers-test-other", "providers-test-unread", "some-model")
	if _, errRegister := manager.Register(t.Context(), &coreauth.Auth{ID: "providers-test-off", Provider: "codex", Disabled: true}); errRegister != nil {
		t.Fatal(errRegister)
	}

	router := gin.New()
	router.GET("/v8/management/providers", NewHandler(manager).GetProviders)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v8/management/providers", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	providers := map[string]ojson.Result{}
	ojson.NewDoc(w.Body.Bytes()).Get("providers").ForEach(func(_, provider ojson.Result) bool {
		providers[provider.Get("provider").String()] = provider
		return true
	})

	codex := providers["codex"]
	if codex.Get("accounts").Int() != 2 || !codex.Get("reads_limits").Bool() || !codex.Get("lists_models").Bool() {
		t.Fatalf("codex: %s", codex.Raw)
	}
	// Neither account has given its own list yet.
	if codex.Get("models_unread.#").Int() != 2 || codex.Get("models_read_at").Exists() {
		t.Fatalf("codex model lists: %s", codex.Raw)
	}
	models := map[string]ojson.Result{}
	codex.Get("models").ForEach(func(_, model ojson.Result) bool {
		models[model.Get("id").String()] = model
		return true
	})
	// A model says which accounts serve it and whether the catalogue has it.
	shared, own := models["gpt-6-astra"], models["providers-test-model"]
	if shared.Get("accounts.#").Int() != 2 || !shared.Get("in_catalogue").Bool() || shared.Get("context_length").Int() != 272000 {
		t.Fatalf("shared model: %s", shared.Raw)
	}
	if own.Get("accounts.#").Int() != 1 || own.Get("accounts.0").String() != first || own.Get("in_catalogue").Bool() {
		t.Fatalf("model of one account (%s, not %s): %s", first, second, own.Raw)
	}
	// A provider the hub has no reader for is still listed, as unreadable.
	other := providers["providers-test-unread"]
	if other.Get("accounts").Int() != 1 || other.Get("reads_limits").Bool() || other.Get("lists_models").Bool() || other.Get("models.#").Int() != 1 {
		t.Fatalf("provider with no reader: %s", other.Raw)
	}
}
