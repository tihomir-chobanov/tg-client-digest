package scheduler

import (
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
