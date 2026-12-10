package helps

import (
	"context"
	"testing"
)

func TestAntigravityNativeUserAgentOnlyAcceptsClientLabels(t *testing.T) {
	ctx := context.Background()
	if got := AntigravityNativeUserAgent(WithAntigravityNativeUserAgent(ctx, " antigravity/cli/1.5.27 (aidev_client) ")); got != "antigravity/cli/1.5.27 (aidev_client)" {
		t.Fatalf("client label = %q", got)
	}
	for _, rejected := range []string{"", "curl/8.7.1", "Mozilla/5.0", "antigravity/1.0\r\nX-Injected: 1"} {
		if got := AntigravityNativeUserAgent(WithAntigravityNativeUserAgent(ctx, rejected)); got != "" {
			t.Fatalf("%q was accepted as %q", rejected, got)
		}
	}
	if got := AntigravityNativeUserAgent(ctx); got != "" {
		t.Fatalf("unset = %q", got)
	}
}
