package summarizer

import (
	"testing"

	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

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
