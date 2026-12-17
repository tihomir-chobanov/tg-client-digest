package tgclient

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

const maxFloodWaitRetries = 3

type ChatPreview struct {
	Title    string
	PeerID   int64
	Messages []string
}

type peerKey struct {
	peerType domain.PeerType
	id       int64
}

type peerEntry struct {
	accessHash int64
}

type Client struct {
	apiID       int
	apiHash     string
	phone       string
	sessionPath string

	mu    sync.RWMutex
	peers map[peerKey]peerEntry
}

// New creates an MTProto client configuration for one Telegram account.
func New(apiID int, apiHash, phone, sessionPath string) *Client {
	return &Client{
		apiID:       apiID,
		apiHash:     apiHash,
		phone:       phone,
		sessionPath: sessionPath,
		peers:       make(map[peerKey]peerEntry),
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

// cachePeer stores the access hash needed to address a Telegram peer.
func (c *Client) cachePeer(peerType domain.PeerType, id, accessHash int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.peers == nil {
		c.peers = make(map[peerKey]peerEntry)
	}
	c.peers[peerKey{peerType: peerType, id: id}] = peerEntry{
		accessHash: accessHash,
	}
}

// getHistoryWithFloodRetry fetches chat history and honors Telegram flood-wait delays.
func (c *Client) getHistoryWithFloodRetry(
	ctx context.Context,
	api *tg.Client,
	req *tg.MessagesGetHistoryRequest,
) (tg.MessagesMessagesClass, error) {
	var lastErr error
	for attempt := 0; attempt <= maxFloodWaitRetries; attempt++ {
		result, err := api.MessagesGetHistory(ctx, req)
		if err == nil {
			return result, nil
		}

		lastErr = err
		if wait, ok := tgerr.AsFloodWait(err); ok {
			slog.InfoContext(
				ctx,
				"Telegram history request hit FLOOD_WAIT",
				"requested_wait", wait,
				"retry", attempt+1,
				"max_retries", maxFloodWaitRetries,
			)
		}
		waited, waitErr := tgerr.FloodWait(ctx, err)
		if waited {
			continue
		}
		if waitErr != nil {
			return nil, waitErr
		}
		return nil, err
	}
	return nil, lastErr
}

// resolveInputPeer builds a Telegram input peer using the cached access hash when required.
func (c *Client) resolveInputPeer(chat domain.FolderChat) (tg.InputPeerClass, error) {
	switch chat.PeerType {
	case domain.PeerTypeChat:
		return &tg.InputPeerChat{ChatID: chat.PeerID}, nil

	case domain.PeerTypeUser:
		c.mu.RLock()
		entry, ok := c.peers[peerKey{peerType: domain.PeerTypeUser, id: chat.PeerID}]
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
		entry, ok := c.peers[peerKey{peerType: domain.PeerTypeChannel, id: chat.PeerID}]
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

// Login ensures an authenticated session is stored at c.sessionPath.
func (c *Client) Login(ctx context.Context) error {
	return c.withAuth(ctx, func(_ context.Context, _ *tg.Client) error {
		return nil
	})
}

// ListFolderChats returns all chats in the target Telegram folder and caches peer access hashes.
func (c *Client) ListFolderChats(ctx context.Context, folderName string) ([]domain.FolderChat, error) {
	var chatsOut []domain.FolderChat
	err := c.withAuth(ctx, func(ctx context.Context, api *tg.Client) error {
		var err error
		chatsOut, err = c.listFolderChatsWithAPI(ctx, api, folderName)
		return err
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
	var msgs []domain.Message
	err := c.withAuth(ctx, func(ctx context.Context, api *tg.Client) error {
		var err error
		msgs, err = c.fetchNewMessagesWithAPI(ctx, api, chat, afterMsgID, initialLimit)
		return err
	})
	if err != nil {
		return nil, err
	}
	return msgs, nil
}

// FetchFolderActivity opens a single MTProto connection for the client session,
// resolves the target folder, and fetches new messages for each chat.
func (c *Client) FetchFolderActivity(
	ctx context.Context,
	folderName string,
	initialLimit int,
	stepDelay time.Duration,
	afterMsgIDForChat func(ctx context.Context, chat domain.FolderChat) (int, error),
) ([]domain.FolderChatMessages, error) {
	var results []domain.FolderChatMessages

	err := c.withAuth(ctx, func(ctx context.Context, api *tg.Client) error {
		chats, err := c.listFolderChatsWithAPI(ctx, api, folderName)
		if err != nil {
			return err
		}

		results = make([]domain.FolderChatMessages, 0, len(chats))
		for i, chat := range chats {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.InfoContext(
				ctx,
				"Telegram history chat started",
				"folder_name", folderName,
				"chat_index", i+1,
				"chat_count", len(chats),
				"peer_id", chat.PeerID,
				"peer_type", chat.PeerType,
				"title", chat.Title,
			)
			if chat.PeerType == domain.PeerTypeUser {
				c.mu.RLock()
				entry, ok := c.peers[peerKey{peerType: domain.PeerTypeUser, id: chat.PeerID}]
				c.mu.RUnlock()
				if !ok || entry.accessHash == 0 {
					slog.WarnContext(
						ctx,
						"skipping unavailable Telegram chat",
						"peer_id", chat.PeerID,
						"peer_type", chat.PeerType,
						"title", chat.Title,
						"reason", "missing access_hash",
					)
					continue
				}
			}
			if i > 0 && stepDelay > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(stepDelay):
				}
			}

			afterMsgID := 0
			if afterMsgIDForChat != nil {
				afterMsgID, err = afterMsgIDForChat(ctx, chat)
				if err != nil {
					return fmt.Errorf("load cursor for chat %d: %w", chat.PeerID, err)
				}
			}

			msgs, err := c.fetchNewMessagesWithAPI(ctx, api, chat, afterMsgID, initialLimit)
			if err != nil {
				return err
			}

			slog.InfoContext(
				ctx,
				"Telegram history chat finished",
				"folder_name", folderName,
				"chat_index", i+1,
				"chat_count", len(chats),
				"peer_id", chat.PeerID,
				"messages", len(msgs),
			)
			results = append(results, domain.FolderChatMessages{
				Chat:     chat,
				Messages: msgs,
			})
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return results, nil
}

// listFolderChatsWithAPI resolves the folder's chats and caches their peer access hashes.
func (c *Client) listFolderChatsWithAPI(
	ctx context.Context,
	api *tg.Client,
	folderName string,
) ([]domain.FolderChat, error) {
	filtersRes, err := api.MessagesGetDialogFilters(ctx)
	if err != nil {
		return nil, fmt.Errorf("get dialog filters: %w", err)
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
		return nil, fmt.Errorf(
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
		return nil, fmt.Errorf("get peer dialogs: %w", err)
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
	if err := c.resolveMissingBasicChatTitles(ctx, api, targetFilter.IncludePeers, chatsByID); err != nil {
		slog.WarnContext(ctx, "failed to resolve some Telegram group titles",
			"folder_name", folderName,
			"error", err,
		)
	}

	// Latest message id per dialog, used to skip history requests for chats with nothing new.
	topByKey := make(map[string]int, len(dialogsRes.Dialogs))
	for _, d := range dialogsRes.Dialogs {
		dialog, ok := d.(*tg.Dialog)
		if !ok {
			continue
		}
		switch p := dialog.Peer.(type) {
		case *tg.PeerUser:
			topByKey[fmt.Sprintf("%s:%d", domain.PeerTypeUser, p.UserID)] = dialog.TopMessage
		case *tg.PeerChat:
			topByKey[fmt.Sprintf("%s:%d", domain.PeerTypeChat, p.ChatID)] = dialog.TopMessage
		case *tg.PeerChannel:
			topByKey[fmt.Sprintf("%s:%d", domain.PeerTypeChannel, p.ChannelID)] = dialog.TopMessage
		}
	}

	seen := make(map[string]struct{}, len(targetFilter.IncludePeers))
	chatsOut := make([]domain.FolderChat, 0, len(targetFilter.IncludePeers))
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
		fc.TopMessageID = topByKey[key]
		chatsOut = append(chatsOut, fc)
	}

	// Per-chat lines are noisy (one per chat on every run), so keep them at debug level.
	for _, chat := range chatsOut {
		slog.DebugContext(
			ctx,
			"Telegram folder chat",
			"folder_name", folderName,
			"peer_id", chat.PeerID,
			"peer_type", chat.PeerType,
			"title", chat.Title,
			"top_message_id", chat.TopMessageID,
		)
	}
	slog.InfoContext(
		ctx,
		"Telegram folder chat list resolved",
		"folder_name", folderName,
		"chat_count", len(chatsOut),
	)

	return chatsOut, nil
}

// resolveMissingBasicChatTitles fetches titles for basic groups omitted from dialog results.
func (c *Client) resolveMissingBasicChatTitles(
	ctx context.Context,
	api *tg.Client,
	peers []tg.InputPeerClass,
	chatsByID map[int64]string,
) error {
	const batchSize = 100
	ids := make([]int64, 0)
	seen := make(map[int64]struct{})
	for _, peer := range peers {
		group, ok := peer.(*tg.InputPeerChat)
		if !ok || strings.TrimSpace(chatsByID[group.ChatID]) != "" {
			continue
		}
		if _, exists := seen[group.ChatID]; exists {
			continue
		}
		seen[group.ChatID] = struct{}{}
		ids = append(ids, group.ChatID)
	}

	for start := 0; start < len(ids); start += batchSize {
		end := min(start+batchSize, len(ids))
		result, err := api.MessagesGetChats(ctx, ids[start:end])
		if err != nil {
			return fmt.Errorf("get missing group titles: %w", err)
		}
		for _, chat := range result.GetChats() {
			switch value := chat.(type) {
			case *tg.Chat:
				if title := strings.TrimSpace(value.Title); title != "" {
					chatsByID[value.ID] = value.Title
				}
			case *tg.ChatForbidden:
				if title := strings.TrimSpace(value.Title); title != "" {
					chatsByID[value.ID] = value.Title
				}
			}
		}
	}
	return nil
}

// fetchNewMessagesWithAPI retrieves messages newer than the saved message ID for one chat.
func (c *Client) fetchNewMessagesWithAPI(
	ctx context.Context,
	api *tg.Client,
	chat domain.FolderChat,
	afterMsgID int,
	initialLimit int,
) ([]domain.Message, error) {
	if chat.PeerType == domain.PeerTypeUser {
		c.mu.RLock()
		entry, ok := c.peers[peerKey{peerType: domain.PeerTypeUser, id: chat.PeerID}]
		c.mu.RUnlock()
		if !ok || entry.accessHash == 0 {
			users, err := api.UsersGetUsers(ctx, []tg.InputUserClass{
				&tg.InputUser{UserID: chat.PeerID, AccessHash: 0},
			})
			if err != nil {
				return nil, fmt.Errorf("resolve access_hash for user %d: %w", chat.PeerID, err)
			}
			for _, userClass := range users {
				user, ok := userClass.(*tg.User)
				if ok && user.ID == chat.PeerID && user.AccessHash != 0 {
					c.cachePeer(domain.PeerTypeUser, user.ID, user.AccessHash)
					break
				}
			}
		}
	}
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

	res, err := c.getHistoryWithFloodRetry(ctx, api, req)
	if err != nil {
		return nil, fmt.Errorf("get history for chat %d: %w", chat.PeerID, err)
	}

	var rawMessages []tg.MessageClass
	switch v := res.(type) {
	case *tg.MessagesMessages:
		rawMessages = v.Messages
	case *tg.MessagesMessagesSlice:
		rawMessages = v.Messages
	case *tg.MessagesChannelMessages:
		rawMessages = v.Messages
	default:
		return nil, fmt.Errorf("unexpected messages history response type %T", res)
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

		text := strings.TrimSpace(msg.Message)
		if text == "" && msg.Media != nil {
			switch msg.Media.(type) {
			case *tg.MessageMediaPhoto:
				text = "[фото]"
			case *tg.MessageMediaDocument:
				text = "[документ/файл]"
			default:
				text = "[медиафайл]"
			}
		}

		result = append(result, domain.Message{
			ID:        msg.ID,
			SenderID:  senderID,
			Outgoing:  msg.Out,
			Text:      text,
			Timestamp: time.Unix(int64(msg.Date), 0).UTC(),
		})
	}

	return result, nil
}

// toDomainFolderChat converts a Telegram peer into the application's chat representation.
func toDomainFolderChat(
	peer tg.InputPeerClass,
	users map[int64]*tg.User,
	chats map[int64]string,
) (domain.FolderChat, bool) {
	switch p := peer.(type) {
	case *tg.InputPeerUser:
		title := fmt.Sprintf("User %d", p.UserID)
		titleResolved := false
		if u, ok := users[p.UserID]; ok {
			full := strings.TrimSpace(u.FirstName + " " + u.LastName)
			if full != "" {
				title = full
				titleResolved = true
			} else if u.Username != "" {
				title = "@" + u.Username
				titleResolved = true
			}
		}
		return domain.FolderChat{
			PeerID:        p.UserID,
			PeerType:      domain.PeerTypeUser,
			Title:         title,
			TitleResolved: titleResolved,
		}, true

	case *tg.InputPeerChat:
		title := chats[p.ChatID]
		titleResolved := strings.TrimSpace(title) != ""
		if title == "" {
			title = fmt.Sprintf("Chat %d", p.ChatID)
		}
		return domain.FolderChat{
			PeerID:        p.ChatID,
			PeerType:      domain.PeerTypeChat,
			Title:         title,
			TitleResolved: titleResolved,
		}, true

	case *tg.InputPeerChannel:
		title := chats[p.ChannelID]
		titleResolved := strings.TrimSpace(title) != ""
		if title == "" {
			title = fmt.Sprintf("Channel %d", p.ChannelID)
		}
		return domain.FolderChat{
			PeerID:        p.ChannelID,
			PeerType:      domain.PeerTypeChannel,
			Title:         title,
			TitleResolved: titleResolved,
		}, true

	default:
		return domain.FolderChat{}, false
	}
}

// normalizeFolderName compares folder names while ignoring spacing and common Cyrillic lookalikes.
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
