package summarizer

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

// TestOpenAICompatRequestUsesMaxTokens verifies the configured token limit is serialized.
func TestOpenAICompatRequestUsesMaxTokens(t *testing.T) {
	client := NewOpenAICompat("https://example.com", "key", "model", Options{
		MaxTokens:  240,
		RetryDelay: 500 * time.Millisecond,
	})
	payload, err := json.Marshal(chatCompletionRequest{
		Model:     client.model,
		MaxTokens: client.maxTokens,
	})
	if err != nil {
		t.Fatal(err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["max_tokens"] != float64(240) {
		t.Fatalf("max_tokens = %v, want 240", decoded["max_tokens"])
	}
}

// TestParseRetryAfter verifies numeric and empty retry-delay headers.
func TestParseRetryAfter(t *testing.T) {
	if got := parseRetryAfter("5"); got != 5*time.Second {
		t.Fatalf("parseRetryAfter(5) = %v, want 5s", got)
	}
	if got := parseRetryAfter(""); got != 0 {
		t.Fatalf("parseRetryAfter(empty) = %v, want 0", got)
	}
}

// TestNormalizeStage verifies that recognized stages are preserved and unknown
// stages fall back safely to the previous stage or the new-dialog stage.
func TestNormalizeStage(t *testing.T) {
	tests := []struct {
		name string
		in   domain.Stage
		prev *domain.ChatState
		want domain.Stage
	}{
		{name: "known closed stage", in: domain.StageClosed, want: domain.StageClosed},
		{name: "unknown uses previous stage", in: "unexpected", prev: &domain.ChatState{Stage: domain.StageWaitingUs}, want: domain.StageWaitingUs},
		{name: "unknown without previous uses new", in: "unexpected", want: domain.StageNew},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeStage(tt.in, tt.prev); got != tt.want {
				t.Fatalf("normalizeStage(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
