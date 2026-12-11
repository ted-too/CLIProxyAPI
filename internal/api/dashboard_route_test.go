package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDashboardPathsServeTheControlPanel(t *testing.T) {
	staticDir := t.TempDir()
	t.Setenv("MANAGEMENT_STATIC_PATH", staticDir)
	if err := os.WriteFile(filepath.Join(staticDir, "management.html"), []byte("<html>dashboard app</html>"), 0o600); err != nil {
		t.Fatalf("failed to write management asset: %v", err)
	}
	server := newTestServer(t)

	// The page routes itself, so any path under /dashboard gets the same file.
	for _, path := range []string{"/dashboard", "/dashboard/", "/dashboard/cache", "/dashboard/accounts?focus=abc", "/management.html"} {
		rr := httptest.NewRecorder()
		server.engine.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "dashboard app") {
			t.Fatalf("GET %s = %d %q", path, rr.Code, rr.Body.String())
		}
		if got := rr.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
			t.Fatalf("GET %s content type %q", path, got)
		}
	}
}
