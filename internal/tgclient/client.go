package tgclient

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

type ChatPreview struct {
	Title    string
	PeerID   int64
	Messages []string
}

type peerEntry struct {
	peerType   domain.PeerType
	accessHash int64
}

type Client struct {
	apiID       int
	apiHash     string
	phone       string
	sessionPath string

	mu    sync.RWMutex
	peers map[int64]peerEntry
}

func New(apiID int, apiHash, phone, sessionPath string) *Client {
	return &Client{
		apiID:       apiID,
		apiHash:     apiHash,
		phone:       phone,
		sessionPath: sessionPath,
		peers:       make(map[int64]peerEntry),
	}
}

// withAuth runs a Telegram API call inside an authenticated client session.
func (c *Client) withAuth(ctx context.Context, fn func(ctx context.Context, api *tg.Client) error) error {
	client := telegram.NewClient(c.apiID, c.apiHash, telegram.Options{
		SessionStorage: &telegram.FileSessionStorage{
			Path: c.sessionPath,
		},
	})

	return client.Run(ctx, func(ctx context.Context) error {
		flow := auth.NewFlow(
			terminalAuth{phone: c.phone},
			auth.SendCodeOptions{},
		)
		if err := client.Auth().IfNecessary(ctx, flow); err != nil {
			return fmt.Errorf("auth failed: %w", err)
		}
		return fn(ctx, client.API())
	})
}

func (c *Client) cachePeer(peerType domain.PeerType, id, accessHash int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.peers == nil {
		c.peers = make(map[int64]peerEntry)
	}
	c.peers[id] = peerEntry{
		peerType:   peerType,
		accessHash: accessHash,
	}
}

func (c *Client) resolveInputPeer(chat domain.FolderChat) (tg.InputPeerClass, error) {
	switch chat.PeerType {
	case domain.PeerTypeChat:
		return &tg.InputPeerChat{ChatID: chat.PeerID}, nil

	case domain.PeerTypeUser:
		c.mu.RLock()
		entry, ok := c.peers[chat.PeerID]
		c.mu.RUnlock()
		if !ok || entry.accessHash == 0 {
			return nil, fmt.Errorf("missing access_hash for user %d", chat.PeerID)
		}
		return &tg.InputPeerUser{
			UserID:     chat.PeerID,
			AccessHash: entry.accessHash,
		}, nil

	case domain.PeerTypeChannel:
		c.mu.RLock()
		entry, ok := c.peers[chat.PeerID]
		c.mu.RUnlock()
		if !ok || entry.accessHash == 0 {
			return nil, fmt.Errorf("missing access_hash for channel %d", chat.PeerID)
		}
		return &tg.InputPeerChannel{
			ChannelID:  chat.PeerID,
			AccessHash: entry.accessHash,
		}, nil

	default:
		return nil, fmt.Errorf("unsupported peer type %q for chat %d", chat.PeerType, chat.PeerID)
	}
}

// ListFolderChats returns all chats in the target Telegram folder and caches peer access hashes.
func (c *Client) ListFolderChats(ctx context.Context, folderName string) ([]domain.FolderChat, error) {
	var chatsOut []domain.FolderChat

	err := c.withAuth(ctx, func(ctx context.Context, api *tg.Client) error {
		filtersRes, err := api.MessagesGetDialogFilters(ctx)
		if err != nil {
			return fmt.Errorf("get dialog filters: %w", err)
		}

		var targetFilter *tg.DialogFilter
		var availableTitles []string
		normalizedTarget := normalizeFolderName(folderName)

		for _, f := range filtersRes.Filters {
			switch v := f.(type) {
			case *tg.DialogFilter:
				title := strings.TrimSpace(v.Title.Text)
				if title != "" {
					availableTitles = append(availableTitles, title)
				}
				if normalizeFolderName(title) == normalizedTarget {
					targetFilter = v
				}
			case *tg.DialogFilterChatlist:
				title := strings.TrimSpace(v.Title.Text)
				if title != "" {
					availableTitles = append(availableTitles, title+" (chatlist)")
				}
			}
		}

		if targetFilter == nil {
			return fmt.Errorf(
				"folder %q not found in Telegram chat folders (found: %v)",
				folderName,
				availableTitles,
			)
		}

		dialogPeers := make([]tg.InputDialogPeerClass, 0, len(targetFilter.IncludePeers))
		for _, peer := range targetFilter.IncludePeers {
			dialogPeers = append(dialogPeers, &tg.InputDialogPeer{Peer: peer})
		}

		dialogsRes, err := api.MessagesGetPeerDialogs(ctx, dialogPeers)
		if err != nil {
			return fmt.Errorf("get peer dialogs: %w", err)
		}

		usersByID := make(map[int64]*tg.User, len(dialogsRes.Users))
		for _, u := range dialogsRes.Users {
			user, ok := u.(*tg.User)
			if !ok {
				continue
			}
			usersByID[user.ID] = user
			c.cachePeer(domain.PeerTypeUser, user.ID, user.AccessHash)
		}

		chatsByID := make(map[int64]string, len(dialogsRes.Chats))
		for _, ch := range dialogsRes.Chats {
			switch v := ch.(type) {
			case *tg.Chat:
				chatsByID[v.ID] = v.Title
				c.cachePeer(domain.PeerTypeChat, v.ID, 0)
			case *tg.Channel:
				chatsByID[v.ID] = v.Title
				c.cachePeer(domain.PeerTypeChannel, v.ID, v.AccessHash)
			}
		}

		seen := make(map[string]struct{}, len(targetFilter.IncludePeers))
		for _, peer := range targetFilter.IncludePeers {
			fc, ok := toDomainFolderChat(peer, usersByID, chatsByID)
			if !ok {
				continue
			}
			key := fmt.Sprintf("%s:%d", fc.PeerType, fc.PeerID)
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			chatsOut = append(chatsOut, fc)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return chatsOut, nil
}

// FetchNewMessages retrieves messages for a single chat after afterMsgID in chronological order.
// When afterMsgID is 0, initialLimit caps how many recent messages are loaded on first scan.
func (c *Client) FetchNewMessages(
	ctx context.Context,
	chat domain.FolderChat,
	afterMsgID int,
	initialLimit int,
) ([]domain.Message, error) {
	inputPeer, err := c.resolveInputPeer(chat)
	if err != nil {
		return nil, fmt.Errorf("resolve input peer for %d: %w", chat.PeerID, err)
	}

	limit := 50
	if afterMsgID == 0 && initialLimit > 0 {
		limit = initialLimit
	}

	req := &tg.MessagesGetHistoryRequest{
		Peer:  inputPeer,
		MinID: afterMsgID,
		Limit: limit,
	}

	var rawMessages []tg.MessageClass
	err = c.withAuth(ctx, func(ctx context.Context, api *tg.Client) error {
		res, err := api.MessagesGetHistory(ctx, req)
		if err != nil {
			return err
		}

		switch v := res.(type) {
		case *tg.MessagesMessages:
			rawMessages = v.Messages
		case *tg.MessagesMessagesSlice:
			rawMessages = v.Messages
		case *tg.MessagesChannelMessages:
			rawMessages = v.Messages
		default:
			return fmt.Errorf("unexpected messages history response type %T", res)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("get history for chat %d: %w", chat.PeerID, err)
	}

	// Telegram returns messages newest-first; reverse to chronological order.
	result := make([]domain.Message, 0, len(rawMessages))
	for i := len(rawMessages) - 1; i >= 0; i-- {
		msg, ok := rawMessages[i].(*tg.Message)
		if !ok {
			continue
		}
		if afterMsgID > 0 && msg.ID <= afterMsgID {
			continue
		}

		var senderID int64
		if msg.FromID != nil {
			switch p := msg.FromID.(type) {
			case *tg.PeerUser:
				senderID = p.UserID
			case *tg.PeerChannel:
				senderID = p.ChannelID
			}
		}

		result = append(result, domain.Message{
			ID:        msg.ID,
			SenderID:  senderID,
			Outgoing:  msg.Out,
			Text:      msg.Message,
			Timestamp: time.Unix(int64(msg.Date), 0).UTC(),
		})
	}

	return result, nil
}

func toDomainFolderChat(
	peer tg.InputPeerClass,
	users map[int64]*tg.User,
	chats map[int64]string,
) (domain.FolderChat, bool) {
	switch p := peer.(type) {
	case *tg.InputPeerUser:
		title := fmt.Sprintf("User %d", p.UserID)
		if u, ok := users[p.UserID]; ok {
			full := strings.TrimSpace(u.FirstName + " " + u.LastName)
			if full != "" {
				title = full
			} else if u.Username != "" {
				title = "@" + u.Username
			}
		}
		return domain.FolderChat{
			PeerID:   p.UserID,
			PeerType: domain.PeerTypeUser,
			Title:    title,
		}, true

	case *tg.InputPeerChat:
		title := chats[p.ChatID]
		if title == "" {
			title = fmt.Sprintf("Chat %d", p.ChatID)
		}
		return domain.FolderChat{
			PeerID:   p.ChatID,
			PeerType: domain.PeerTypeChat,
			Title:    title,
		}, true

	case *tg.InputPeerChannel:
		title := chats[p.ChannelID]
		if title == "" {
			title = fmt.Sprintf("Channel %d", p.ChannelID)
		}
		return domain.FolderChat{
			PeerID:   p.ChannelID,
			PeerType: domain.PeerTypeChannel,
			Title:    title,
		}, true

	default:
		return domain.FolderChat{}, false
	}
}

func normalizeFolderName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if unicode.IsSpace(r) {
			continue
		}
		switch r {
		case 'с':
			r = 'c'
		case 'а':
			r = 'a'
		case 'е':
			r = 'e'
		case 'о':
			r = 'o'
		case 'р':
			r = 'p'
		case 'х':
			r = 'x'
		}
		b.WriteRune(r)
	}
	return b.String()
}