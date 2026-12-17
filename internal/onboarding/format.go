package onboarding

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"html"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/botapi"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

// reply sends a plain HTML-formatted message to a Telegram chat.
func (s *Service) reply(chatID int64, htmlText string) {
	s.replyMarkup(chatID, htmlText, nil)
}

// replyMarkup sends a Telegram message with optional reply markup.
func (s *Service) replyMarkup(chatID int64, htmlText string, markup any) {
	ctx, cancel := context.WithTimeout(context.Background(), replyTimeout)
	defer cancel()
	if _, err := s.bot.SendMessageMarkup(ctx, chatID, htmlText, markup); err != nil {
		slog.ErrorContext(ctx, "failed to send Telegram message", "chat_id", chatID, "error", err)
	}
}

// deleteMessage removes a message from a Telegram chat.
func (s *Service) deleteMessage(chatID int64, messageID int) {
	ctx, cancel := context.WithTimeout(context.Background(), replyTimeout)
	defer cancel()
	if err := s.bot.DeleteMessage(ctx, chatID, messageID); err != nil {
		slog.ErrorContext(ctx, "failed to delete Telegram message", "chat_id", chatID, "error", err)
	}
}

// telegramFullName returns a user's display name, falling back to their username.
func telegramFullName(user *botapi.User) string {
	if user == nil {
		return ""
	}
	fullName := strings.TrimSpace(strings.TrimSpace(user.FirstName) + " " + strings.TrimSpace(user.LastName))
	if fullName != "" {
		return fullName
	}
	return strings.TrimSpace(user.Username)
}

// splitCommand splits "/cmd@bot args" into ("/cmd", "args"); non-commands return an empty command.
func splitCommand(text string) (cmd, args string) {
	if !strings.HasPrefix(text, "/") {
		return "", text
	}
	first, rest, _ := strings.Cut(text, " ")
	if i := strings.Index(first, "@"); i >= 0 {
		first = first[:i]
	}
	return strings.ToLower(first), strings.TrimSpace(rest)
}

// parseInviteArgs parses "Full Name | Folder", using the default folder when omitted.
func parseInviteArgs(args string) (name, folder string) {
	name, folder, _ = strings.Cut(args, "|")
	name = strings.TrimSpace(name)
	folder = strings.TrimSpace(folder)
	if folder == "" {
		folder = defaultFolder
	}
	return name, folder
}

// onlyDigits removes every character except ASCII digits.
func onlyDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// formatEmployeesList renders the active employee count and names as Telegram HTML.
func formatEmployeesList(employees []domain.Employee) string {
	if len(employees) == 0 {
		return "👥 <b>Активные сотрудники:</b> <b>0</b>\nСписок пуст."
	}

	var b strings.Builder
	fmt.Fprintf(&b, "👥 <b>Активные сотрудники:</b> <b>%d</b>", len(employees))
	for i, employee := range employees {
		name := strings.TrimSpace(employee.FullName)
		if name == "" {
			name = fmt.Sprintf("Сотрудник #%d", employee.ID)
		}
		fmt.Fprintf(&b, "\n%d. %s", i+1, html.EscapeString(name))
	}
	return b.String()
}

// formatWaitingUsChats renders waiting-for-reply chats sorted by oldest wait first.
func formatWaitingUsChats(chats []domain.WaitingUsChat, now time.Time) string {
	if len(chats) == 0 {
		return "✅ <b>waiting_us за последние 2 дня:</b> нет чатов, ожидающих ответ с нашей стороны."
	}

	sorted := append([]domain.WaitingUsChat(nil), chats...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].WaitingSince.Before(sorted[j].WaitingSince)
	})

	var b strings.Builder
	fmt.Fprintf(&b, "🔥 <b>Нужен ответ с нашей стороны:</b> <b>%d</b> за последние 2 дня", len(sorted))
	for i, chat := range sorted {
		waiting := now.Sub(chat.WaitingSince)
		if waiting < 0 {
			waiting = 0
		}
		fmt.Fprintf(
			&b,
			"\n%d. <b>%s</b> — %s\n   ⏱ Ожидаем ответ: <b>%s</b>",
			i+1,
			html.EscapeString(chatTitleOrUnknown(chat.ChatTitle)),
			html.EscapeString(chatEmployeeName(chat.EmployeeName)),
			formatWaitingDuration(waiting),
		)
	}
	return b.String()
}

// chatTitleOrUnknown returns a trimmed chat title or a fallback label.
func chatTitleOrUnknown(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "Без названия"
	}
	return title
}

// chatEmployeeName returns a trimmed employee name or a fallback label.
func chatEmployeeName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "Сотрудник"
	}
	return name
}

// formatWaitingDuration formats a waiting time as days, hours, and minutes.
func formatWaitingDuration(delay time.Duration) string {
	if delay < time.Minute {
		return "менее минуты"
	}
	minutes := int(delay / time.Minute)
	days := minutes / (60 * 24)
	hours := (minutes / 60) % 24
	mins := minutes % 60

	parts := make([]string, 0, 3)
	if days > 0 {
		parts = append(parts, fmt.Sprintf("%d д", days))
	}
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%d ч", hours))
	}
	if mins > 0 && days == 0 {
		parts = append(parts, fmt.Sprintf("%d мин", mins))
	}
	if len(parts) == 0 {
		return "менее минуты"
	}
	return strings.Join(parts, " ")
}

// newToken generates a cryptographically secure URL-safe token.
func newToken() (string, error) {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// replyLong splits a long HTML message on line boundaries to stay under Telegram's 4096-char limit.
func (s *Service) replyLong(chatID int64, htmlText string) {
	const limit = 3900
	for len(htmlText) > limit {
		cut := strings.LastIndex(htmlText[:limit], "\n")
		if cut <= 0 {
			cut = limit
		}
		s.reply(chatID, htmlText[:cut])
		htmlText = strings.TrimLeft(htmlText[cut:], "\n")
	}
	if htmlText != "" {
		s.reply(chatID, htmlText)
	}
}
