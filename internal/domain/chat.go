package domain

import "time"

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
	PeerID   int64
	PeerType PeerType
	Title    string
}

type Message struct {
	ID        int
	SenderID  int64
	Outgoing  bool
	Text      string
	Timestamp time.Time
}

type ChatState struct {
	PeerID         int64
	PeerType       PeerType
	Title          string
	LastMsgID      int
	Stage          Stage
	LastSummary    string
	LastActivityAt *time.Time
	UpdatedAt      time.Time
}

type ChatSummaryResult struct {
	Stage   Stage
	Summary string
}