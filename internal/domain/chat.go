package domain

import (
	"context"
	"time"
)

type PeerType string

const (
	PeerTypeUser    PeerType = "user"
	PeerTypeChat    PeerType = "chat"
	PeerTypeChannel PeerType = "channel"
)

type Stage string

const (
	StageNew           Stage = "new"
	StageWaitingClient Stage = "waiting_client"
	StageWaitingUs     Stage = "waiting_us"
	StageInNegotiation Stage = "in_negotiation"
	StageOnHold        Stage = "on_hold"
	StageClosed        Stage = "closed"
)

type FolderChat struct {
	PeerID        int64
	PeerType      PeerType
	Title         string
	TitleResolved bool
	TopMessageID  int
}

type FolderChatMessages struct {
	Chat     FolderChat
	Messages []Message
}

type Message struct {
	ID        int
	SenderID  int64
	Outgoing  bool
	Text      string
	Timestamp time.Time
}

type ChatState struct {
	ViewerEmployeeID int64
	EmployeeID       int64
	PeerID           int64
	PeerType         PeerType
	Title            string
	LastMsgID        int
	Stage            Stage
	LastSummary      string
	LastActivityAt   *time.Time
	WaitingUsSince   *time.Time
	UpdatedAt        time.Time
}

type WaitingUsChat struct {
	EmployeeName string
	ChatTitle    string
	WaitingSince time.Time
	LastSummary  string
}

type ChatSummaryResult struct {
	Stage   Stage  `json:"stage"`
	Summary string `json:"summary"`
}

// BatchChatReader is an optional port for reading a folder and its new messages
// within a single underlying session for a given employee.
type BatchChatReader interface {
	// FetchFolderActivity reads folder chats and their new messages in one session.
	FetchFolderActivity(
		ctx context.Context,
		folderName string,
		initialLimit int,
		stepDelay time.Duration,
		afterMsgIDForChat func(ctx context.Context, chat FolderChat) (int, error),
	) ([]FolderChatMessages, error)
}
