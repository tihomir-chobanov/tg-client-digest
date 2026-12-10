package domain

import "time"

// Invite is a one-time, time-limited registration link created by a manager.
type Invite struct {
	Token      string
	FullName   string
	FolderName string
	CreatedBy  int64 // manager's Telegram chat ID
	ExpiresAt  time.Time
}