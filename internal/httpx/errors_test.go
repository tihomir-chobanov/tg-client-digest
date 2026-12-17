package httpx

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

// TestWithoutURLRedactsSensitiveURL checks URL secrets are removed while the cause is preserved.
func TestWithoutURLRedactsSensitiveURL(t *testing.T) {
	err := fmt.Errorf("request failed: %w", &url.Error{
		Op:  "Post",
		URL: "https://api.telegram.org/bot123456:secret/sendMessage",
		Err: errors.New("connection refused"),
	})

	got := WithoutURL(err)
	if strings.Contains(got.Error(), "secret") {
		t.Fatalf("sanitized error contains token: %q", got)
	}
	if !strings.Contains(got.Error(), "connection refused") {
		t.Fatalf("sanitized error lost underlying cause: %q", got)
	}
}
