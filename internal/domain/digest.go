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
	FolderName string
	Items      []ChatDigestItem
	Run        DigestRun
}

type ChatReader interface {
	ListFolderChats(ctx context.Context, folderName string) ([]FolderChat, error)
	FetchNewMessages(ctx context.Context, chat FolderChat, afterMsgID int, initialLimit int) ([]Message, error)
}

type StateRepository interface {
	GetChatState(ctx context.Context, peerID int64) (*ChatState, error)
	UpsertChatState(ctx context.Context, state ChatState) error
	RecordDigestRun(ctx context.Context, run DigestRun) error
}

type Summarizer interface {
	SummarizeChat(ctx context.Context, chat FolderChat, previousState *ChatState, messages []Message) (ChatSummaryResult, error)
}

