package managementv8

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/quota"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestGetRoutingQuotaServesReport(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now().UTC()
	reset := now.Add(72 * time.Hour)
	expires := now.Add(5 * time.Hour)
	quota.Default().Put(quota.Snapshot{
		AuthID: "quota-endpoint-test", AuthIndex: "idx-test", Provider: "claude", Label: "tester", CheckedAt: now,
		Windows:      []quota.Window{{ID: "seven_day", Kind: quota.KindWeekly, Label: "Weekly limit", UsedPercent: 40, ResetsAt: &reset}},
		BankedResets: []quota.BankedReset{{ID: "grant-1", Label: "Full reset", Count: 1, Usable: true, Clears: []string{"seven_day"}, ExpiresAt: &expires}},
	})
	t.Cleanup(func() { quota.Default().RefreshAll(t.Context(), true) })

	selector := coreauth.NewSessionAffinitySelector(&coreauth.SoonestResetSelector{Source: quota.Default()})
	t.Cleanup(selector.Stop)
	handler := NewHandler(coreauth.NewManager(nil, selector, nil))
	router := gin.New()
	router.GET("/v8/management/routing/quota", handler.GetRoutingQuota)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v8/management/routing/quota?model=claude-opus-5-5", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	doc := ojson.NewDoc(w.Body.Bytes())
	if got := doc.Get("strategy").String(); got != "soonest-reset" {
		t.Fatalf("strategy %q", got)
	}
	if got := doc.Get("model").String(); got != "claude-opus-5-5" {
		t.Fatalf("model %q", got)
	}
	if got := doc.Get("accounts.0.windows.0.id").String(); got != "seven_day" {
		t.Fatalf("accounts: %s", w.Body.String())
	}
	if got := doc.Get("routing.0.order.0.basis").String(); got != coreauth.ResetBasisBankedExpiry {
		t.Fatalf("routing basis %q in %s", got, w.Body.String())
	}
	rec := doc.Get("recommendations.0")
	if rec.Get("action").String() != quota.ActionRedeemBeforeExpiry || rec.Get("urgency").String() != "urgent" || rec.Get("message").String() == "" || !rec.Get("redeem_by").Exists() {
		t.Fatalf("recommendation: %s", rec.Raw)
	}
}

func TestGetRoutingQuotaHistoryServesReadings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now().UTC()
	reset := now.Add(72 * time.Hour)
	put := func(at time.Time, used float64) {
		quota.Default().Put(quota.Snapshot{
			AuthID: "quota-history-endpoint-test", AuthIndex: "idx-history", Provider: "claude", Label: "history tester", CheckedAt: at, UsageAt: at,
			Windows: []quota.Window{{ID: "seven_day", Kind: quota.KindWeekly, Label: "Weekly limit", UsedPercent: used, ResetsAt: &reset}},
		})
	}
	put(now.Add(-time.Hour), 40)
	put(now, 45)
	t.Cleanup(func() { quota.Default().RefreshAll(t.Context(), true) })

	handler := NewHandler(coreauth.NewManager(nil, nil, nil))
	router := gin.New()
	router.GET("/v8/management/routing/quota/history", handler.GetRoutingQuotaHistory)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v8/management/routing/quota/history?days=2", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	var found bool
	ojson.NewDoc(w.Body.Bytes()).Get("accounts").ForEach(func(_, account ojson.Result) bool {
		if account.Get("auth_index").String() != "idx-history" {
			return true
		}
		found = true
		window := account.Get("windows.0")
		if window.Get("id").String() != "seven_day" || window.Get("kind").String() != quota.KindWeekly ||
			window.Get("points.#").Int() != 2 || window.Get("points.1.u").Float() != 45 || window.Get("points.1.r").Int() != reset.Truncate(time.Minute).Unix() {
			t.Fatalf("history window: %s", window.Raw)
		}
		return false
	})
	if !found {
		t.Fatalf("account missing from %s", w.Body.String())
	}
}
