package domain

import "testing"

// TestDigestStageValues verifies the stable stage identifiers consumed by
// summarization and Telegram report formatting.
func TestDigestStageValues(t *testing.T) {
	tests := map[Stage]string{
		StageNew:           "new",
		StageWaitingClient: "waiting_client",
		StageWaitingUs:     "waiting_us",
		StageInNegotiation: "in_negotiation",
		StageOnHold:        "on_hold",
		StageClosed:        "closed",
	}
	for got, want := range tests {
		if string(got) != want {
			t.Fatalf("stage = %q, want %q", got, want)
		}
	}
}
