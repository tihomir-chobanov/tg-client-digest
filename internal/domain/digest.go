package domain

import (
	"context"
	"time"
)

type RunStatus string

const (
	RunStatusSuccess      RunStatus = "success"
	RunStatusPartialError RunStatus = "partial_error"
	RunStatusFailed       RunStatus = "failed"
)

type DigestRun struct {
	EmployeeID       int64
	FolderName       string
	ChatsChecked     int
	ChatsWithNewMsgs int
	Status           RunStatus
	ErrorMessage     string
}

type ChatDigestItem struct {
	Chat       FolderChat
	NewCount   int
	MaxMsgID   int
	Stage      Stage
	Summary    string
	LastActive *time.Time
}

type DigestReport struct {
	EmployeeID   int64
	EmployeeName string
	FolderName   string
	Items        []ChatDigestItem
	Run          DigestRun
}

type ChatReader interface {
	// ListFolderChats returns the chats contained in the named Telegram folder.
	ListFolderChats(ctx context.Context, folderName string) ([]FolderChat, error)
	// FetchNewMessages returns messages newer than afterMsgID for one chat.
	FetchNewMessages(ctx context.Context, chat FolderChat, afterMsgID int, initialLimit int) ([]Message, error)
}

type StateRepository interface {
	// GetChatState loads the saved state for one viewer, employee, and peer.
	GetChatState(ctx context.Context, viewerEmployeeID, employeeID int64, peerType PeerType, peerID int64) (*ChatState, error)
	// UpsertChatState inserts or updates a chat's saved digest state.
	UpsertChatState(ctx context.Context, state ChatState) error
	// UpdateChatTitle changes the saved title for one viewer's chat record.
	UpdateChatTitle(ctx context.Context, viewerEmployeeID, employeeID int64, peerType PeerType, peerID int64, title string) error
	// RecordDigestRun persists the outcome of a digest run.
	RecordDigestRun(ctx context.Context, run DigestRun) error
}

type Summarizer interface {
	// SummarizeChat classifies and summarizes the supplied chat messages.
	SummarizeChat(ctx context.Context, chat FolderChat, previousState *ChatState, messages []Message) (ChatSummaryResult, error)
}

type Notifier interface {
	// SendReport delivers an employee digest report to a Telegram chat.
	SendReport(ctx context.Context, chatID int64, report DigestReport) error
}
