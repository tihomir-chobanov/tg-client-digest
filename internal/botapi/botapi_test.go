package botapi

import (
	"testing"
	"time"
)

// TestNewBotAPIClient verifies constructor state used by long polling and
// Telegram Bot API HTTP requests.
func TestNewBotAPIClient(t *testing.T) {
	client := New(" test-token ")
	if client.token != "test-token" {
		t.Fatalf("token = %q, want test-token", client.token)
	}
	if client.http == nil {
		t.Fatal("HTTP client is nil")
	}
	if client.http.Timeout <= 0 || client.http.Timeout > 45*time.Second {
		t.Fatalf("unexpected HTTP timeout: %v", client.http.Timeout)
	}
}
