package scheduler

import (
	"context"
	"log/slog"
	"time"
)

const (
	DefaultHour   = 9
	DefaultMinute = 0
)

// WeekdaysOnly controls whether scheduled manager reports skip weekends.
const WeekdaysOnly = true

// NextRun returns the next 09:00 local-time run.
// Almaty is supplied as Asia/Almaty so both server and daylight-saving time
// offsets are handled in the application's timezone instead of the VPS timezone.
func NextRun(now time.Time, location *time.Location, weekdaysOnly bool) time.Time {
	localNow := now.In(location)
	candidate := time.Date(
		localNow.Year(),
		localNow.Month(),
		localNow.Day(),
		DefaultHour,
		DefaultMinute,
		0,
		0,
		location,
	)
	if !candidate.After(localNow) {
		candidate = candidate.AddDate(0, 0, 1)
	}

	for weekdaysOnly {
		switch candidate.Weekday() {
		case time.Saturday, time.Sunday:
			candidate = candidate.AddDate(0, 0, 1)
			continue
		default:
			return candidate
		}
	}
	return candidate
}

// Run waits for 09:00 in the configured timezone and invokes runDigest once per
// scheduled day. Cancellation stops the scheduler and its timer.
func Run(ctx context.Context, location *time.Location, weekdaysOnly bool, runDigest func(context.Context) error) error {
	for {
		next := NextRun(time.Now(), location, weekdaysOnly)
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return ctx.Err()
		case <-timer.C:
		}

		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Keep the scheduler alive after a failed delivery or digest run.
		runScheduledDigest(ctx, runDigest)
	}
}

// runScheduledDigest logs a scheduled digest error without stopping future runs.
func runScheduledDigest(ctx context.Context, runDigest func(context.Context) error) {
	if err := runDigest(ctx); err != nil {
		slog.ErrorContext(ctx, "scheduled manager digest failed", "error", err)
	}
}
