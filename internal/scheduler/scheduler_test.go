package scheduler

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// TestNextRunAtAlmatyTime verifies 09:00 scheduling before and after the target.
func TestNextRunAtAlmatyTime(t *testing.T) {
	location, err := time.LoadLocation("Asia/Almaty")
	if err != nil {
		t.Fatalf("load Almaty timezone: %v", err)
	}

	before := time.Date(2026, time.December, 12, 8, 0, 0, 0, location)
	got := NextRun(before, location, false)
	want := time.Date(2026, time.December, 12, 9, 0, 0, 0, location)
	if !got.Equal(want) {
		t.Fatalf("NextRun before 09:00 = %v, want %v", got, want)
	}

	after := time.Date(2026, time.December, 12, 9, 30, 0, 0, location)
	got = NextRun(after, location, false)
	want = time.Date(2026, time.December, 13, 9, 0, 0, 0, location)
	if !got.Equal(want) {
		t.Fatalf("NextRun after 09:00 = %v, want %v", got, want)
	}
}

// TestNextRunWeekdaysOnly verifies Saturday and Sunday are skipped.
func TestNextRunWeekdaysOnly(t *testing.T) {
	location, err := time.LoadLocation("Asia/Almaty")
	if err != nil {
		t.Fatalf("load Almaty timezone: %v", err)
	}
	saturday := time.Date(2026, time.December, 12, 10, 0, 0, 0, location)
	got := NextRun(saturday, location, true)
	want := time.Date(2026, time.December, 14, 9, 0, 0, 0, location)
	if !got.Equal(want) {
		t.Fatalf("NextRun weekday-only = %v, want %v", got, want)
	}
}

// TestRunScheduledDigestLogsFailure verifies failed scheduled work is reported to the logger.
func TestRunScheduledDigestLogsFailure(t *testing.T) {
	var output bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
	defer slog.SetDefault(previousLogger)

	runScheduledDigest(context.Background(), func(context.Context) error {
		return errors.New("database unavailable")
	})

	if !strings.Contains(output.String(), "scheduled manager digest failed") ||
		!strings.Contains(output.String(), "database unavailable") {
		t.Fatalf("scheduled digest failure was not logged: %q", output.String())
	}
}
