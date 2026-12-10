package managementv8

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/cachehealth"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

func TestGetCacheHealthServesReport(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now()
	// The default tracker is process-wide, so each run uses its own conversation.
	sessionID := "cache-endpoint-" + strconv.FormatInt(now.UnixNano(), 36)
	for i, tokens := range [][3]int64{{100, 0, 20000}, {100, 20000, 2000}} {
		cachehealth.Default().HandleUsage(t.Context(), usage.Record{
			Provider: "claude", AuthID: "cache-endpoint-auth", AuthIndex: "idx-cache", Model: "claude-opus-5-5",
			SessionID: sessionID, RequestedAt: now.Add(time.Duration(i-2) * time.Minute),
			Detail: usage.Detail{InputTokens: tokens[0], CacheReadTokens: tokens[1], CacheCreationTokens: tokens[2], OutputTokens: 10},
		})
	}
	handler := NewHandler(coreauth.NewManager(nil, nil, nil))
	router := gin.New()
	router.GET("/v8/management/observability/cache", handler.GetCacheHealth)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v8/management/observability/cache?limit=0", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s", w.Code, w.Body.String())
	}
	doc := ojson.NewDoc(w.Body.Bytes())
	found := false
	doc.Get("conversations").ForEach(func(_, conv ojson.Result) bool {
		if conv.Get("session_id").String() != sessionID {
			return true
		}
		found = true
		if conv.Get("verdict").String() != cachehealth.VerdictHealthy || conv.Get("total.cache_read_tokens").Int() != 20000 || conv.Get("total.hit_rate").Float() <= 0 {
			t.Fatalf("conversation: %s", conv.Raw)
		}
		return false
	})
	if !found {
		t.Fatalf("conversation missing: %s", w.Body.String())
	}
	if !doc.Get("accounts.0.last_hour.requests").Exists() || !doc.Get("accounts.0.days.0.date").Exists() || !doc.Get("findings").IsArray() || !doc.Get("from_date").Exists() {
		t.Fatalf("shape: %s", w.Body.String())
	}

	for _, query := range []string{"limit=x", "days=0", "days=abc"} {
		bad := httptest.NewRecorder()
		router.ServeHTTP(bad, httptest.NewRequest(http.MethodGet, "/v8/management/observability/cache?"+query, nil))
		if bad.Code != http.StatusBadRequest {
			t.Fatalf("%s: status %d", query, bad.Code)
		}
	}
}
