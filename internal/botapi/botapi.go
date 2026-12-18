// Package botapi is a minimal Telegram Bot API client (long polling, send/edit/delete messages).
package botapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/httpx"
)

const apiBase = "https://api.telegram.org"

type Client struct {
	token string
	http  *http.Client
}

// New creates a Telegram Bot API client for the supplied bot token.
func New(token string) *Client {
	return &Client{
		token: strings.TrimSpace(token),
		// Must be longer than the long-polling timeout used in GetUpdates.
		http: &http.Client{Timeout: 45 * time.Second},
	}
}

type Contact struct {
	PhoneNumber string `json:"phone_number"`
	UserID      int64  `json:"user_id"`
}

type KeyboardButton struct {
	Text           string `json:"text"`
	RequestContact bool   `json:"request_contact,omitempty"`
}

type ReplyKeyboardMarkup struct {
	Keyboard        [][]KeyboardButton `json:"keyboard"`
	ResizeKeyboard  bool               `json:"resize_keyboard"`
	OneTimeKeyboard bool               `json:"one_time_keyboard"`
}

type ReplyKeyboardRemove struct {
	RemoveKeyboard bool `json:"remove_keyboard"`
}

type User struct {
	ID        int64  `json:"id"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type Message struct {
	MessageID int      `json:"message_id"`
	From      *User    `json:"from"`
	Chat      Chat     `json:"chat"`
	Text      string   `json:"text"`
	Contact   *Contact `json:"contact"`
}

type Update struct {
	UpdateID int      `json:"update_id"`
	Message  *Message `json:"message"`
}

type envelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
}

// call sends a JSON request to a Bot API method and decodes its result.
func (c *Client) call(ctx context.Context, method string, params, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("%s: marshal params: %w", method, err)
	}

	endpoint := fmt.Sprintf("%s/bot%s/%s", apiBase, c.token, method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%s: build request", method)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", method, httpx.WithoutURL(err))
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("%s: read response: %w", method, err)
	}

	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("%s: decode response (status %d): %w", method, resp.StatusCode, err)
	}
	if !env.OK {
		return fmt.Errorf("%s: %s", method, env.Description)
	}
	if out != nil {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("%s: decode result: %w", method, err)
		}
	}
	return nil
}

// GetMe returns the Telegram account associated with this bot token.
func (c *Client) GetMe(ctx context.Context) (*User, error) {
	var u User
	if err := c.call(ctx, "getMe", struct{}{}, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// GetUpdates performs long polling for new private messages.
func (c *Client) GetUpdates(ctx context.Context, offset, timeoutSec int) ([]Update, error) {
	var updates []Update
	err := c.call(ctx, "getUpdates", map[string]any{
		"offset":          offset,
		"timeout":         timeoutSec,
		"allowed_updates": []string{"message"},
	}, &updates)
	return updates, err
}

// SendMessage sends an HTML-formatted message and returns its message ID.
func (c *Client) SendMessage(ctx context.Context, chatID int64, htmlText string) (int, error) {
	return c.SendMessageMarkup(ctx, chatID, htmlText, nil)
}

// SendMessageMarkup is SendMessage with an optional reply markup (keyboard).
func (c *Client) SendMessageMarkup(ctx context.Context, chatID int64, htmlText string, markup any) (int, error) {
	params := map[string]any{
		"chat_id":                  chatID,
		"text":                     htmlText,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	if markup != nil {
		params["reply_markup"] = markup
	}
	var m Message
	if err := c.call(ctx, "sendMessage", params, &m); err != nil {
		return 0, err
	}
	return m.MessageID, nil
}

// EditMessageText updates an existing HTML-formatted Telegram message.
func (c *Client) EditMessageText(ctx context.Context, chatID int64, messageID int, htmlText string) error {
	return c.call(ctx, "editMessageText", map[string]any{
		"chat_id":                  chatID,
		"message_id":               messageID,
		"text":                     htmlText,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}, nil)
}

// BotCommand is one entry of the bot's command menu.
type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// BotCommandScopeDefault applies a command menu to every chat without a narrower scope.
type BotCommandScopeDefault struct {
	Type string `json:"type"`
}

// BotCommandScopeChat applies a command menu to one chat.
type BotCommandScopeChat struct {
	Type   string `json:"type"`
	ChatID int64  `json:"chat_id"`
}

// ScopeDefault returns the default command scope.
func ScopeDefault() BotCommandScopeDefault {
	return BotCommandScopeDefault{Type: "default"}
}

// ScopeChat returns the command scope for a single chat.
func ScopeChat(chatID int64) BotCommandScopeChat {
	return BotCommandScopeChat{Type: "chat", ChatID: chatID}
}

// SetMyCommands replaces the command menu shown for the given scope.
func (c *Client) SetMyCommands(ctx context.Context, commands []BotCommand, scope any) error {
	return c.call(ctx, "setMyCommands", map[string]any{
		"commands": commands,
		"scope":    scope,
	}, nil)
}

// DeleteMessage removes a message from a Telegram chat.
func (c *Client) DeleteMessage(ctx context.Context, chatID int64, messageID int) error {
	return c.call(ctx, "deleteMessage", map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
	}, nil)
}
