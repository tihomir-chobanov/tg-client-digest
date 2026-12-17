package notifier

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
	"github.com/tihomir-chobanov/tg-client-digest/internal/httpx"
)

const (
	defaultTelegramAPIBase = "https://api.telegram.org"
	maxTelegramMessageLen  = 4000 // Telegram API limit is 4096, but we leave some margin for safety
)

type TelegramBot struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

// NewTelegramBot creates a Telegram notifier configured with the supplied bot token.
func NewTelegramBot(token string) *TelegramBot {
	return &TelegramBot{
		baseURL: defaultTelegramAPIBase,
		token:   strings.TrimSpace(token),
		httpClient: &http.Client{
			Timeout: 15 * time.Second,
		},
	}
}

type sendMessageRequest struct {
	ChatID                int64  `json:"chat_id"`
	Text                  string `json:"text"`
	ParseMode             string `json:"parse_mode,omitempty"`
	DisableWebPagePreview bool   `json:"disable_web_page_preview"`
}

type sendMessageResponse struct {
	OK          bool   `json:"ok"`
	Description string `json:"description,omitempty"`
}

// SendReport formats and sends one employee digest to a Telegram chat.
func (b *TelegramBot) SendReport(ctx context.Context, chatID int64, report domain.DigestReport) error {
	if chatID == 0 {
		return fmt.Errorf("telegram notifier: target chat_id is 0")
	}

	chunks := formatReportChunks(report, maxTelegramMessageLen)
	for i, chunk := range chunks {
		if err := b.sendHTML(ctx, chatID, chunk); err != nil {
			return fmt.Errorf("send digest chunk %d/%d: %w", i+1, len(chunks), err)
		}
	}
	return nil
}

// sendHTML sends one HTML-formatted message through the Telegram Bot API.
func (b *TelegramBot) sendHTML(ctx context.Context, chatID int64, text string) error {
	bodyBytes, err := json.Marshal(sendMessageRequest{
		ChatID:                chatID,
		Text:                  text,
		ParseMode:             "HTML",
		DisableWebPagePreview: true,
	})
	if err != nil {
		return fmt.Errorf("marshal request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", b.baseURL, b.token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("create http request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("execute http request: %w", httpx.WithoutURL(err))
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}

	var apiResp sendMessageResponse
	if err := json.Unmarshal(raw, &apiResp); err != nil {
		return fmt.Errorf("decode telegram response (status %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !apiResp.OK {
		return fmt.Errorf("telegram bot api status %d: %s", resp.StatusCode, apiResp.Description)
	}

	return nil
}

// formatReportChunks formats an employee report and splits it into Telegram-sized messages.
func formatReportChunks(report domain.DigestReport, maxLen int) []string {
	var header strings.Builder
	fmt.Fprintf(
		&header,
		"📋 <b>Дайджест папки «%s»</b>\nПроверено чатов: <b>%d</b> · С новыми сообщениями: <b>%d</b> · Статус: <code>%s</code>",
		html.EscapeString(report.FolderName),
		report.Run.ChatsChecked,
		report.Run.ChatsWithNewMsgs,
		html.EscapeString(string(report.Run.Status)),
	)
	if strings.TrimSpace(report.Run.ErrorMessage) != "" {
		fmt.Fprintf(&header, "\n⚠️ <i>Ошибка: %s</i>", html.EscapeString(report.Run.ErrorMessage))
	}

	if len(report.Items) == 0 {
		if strings.TrimSpace(report.Run.ErrorMessage) != "" {
			return []string{header.String()}
		}
		return []string{fmt.Sprintf(
			"ℹ️ Папка «%s»: новых сообщений нет (см. предыдущий отчёт).",
			html.EscapeString(report.FolderName),
		)}
	}

	blocks := make([]string, 0, len(report.Items))
	for _, item := range report.Items {
		var itemBuf strings.Builder
		fmt.Fprintf(
			&itemBuf,
			"👤 <b>%s</b> (+%d сообщ.)\nЭтап: %s\n",
			html.EscapeString(item.Chat.Title),
			item.NewCount,
			stageLabelRu(item.Stage),
		)
		if summary := strings.TrimSpace(item.Summary); summary != "" {
			fmt.Fprintf(&itemBuf, "📝 %s", html.EscapeString(summary))
		} else {
			itemBuf.WriteString("📝 <i>Резюме не сформировано</i>")
		}
		blocks = append(blocks, itemBuf.String())
	}

	return chunkBlocks(header.String(), blocks, maxLen)
}

// stageLabelRu returns the Russian display label for a digest stage.
func stageLabelRu(stage domain.Stage) string {
	switch stage {
	case domain.StageNew:
		return "🆕 Новый диалог (<code>new</code>)"
	case domain.StageWaitingClient:
		return "⏳ Ждём клиента (<code>waiting_client</code>)"
	case domain.StageWaitingUs:
		return "🔥 Нужен наш ответ (<code>waiting_us</code>)"
	case domain.StageInNegotiation:
		return "🤝 В переговорах (<code>in_negotiation</code>)"
	case domain.StageOnHold:
		return "⏸ На паузе (<code>on_hold</code>)"
	case domain.StageClosed:
		return "✅ Закрыт (<code>closed</code>)"
	default:
		return fmt.Sprintf("<code>%s</code>", html.EscapeString(string(stage)))
	}
}

// SendManagerDigest formats and sends a consolidated digest to a manager.
func (b *TelegramBot) SendManagerDigest(ctx context.Context, chatID int64, reports []domain.DigestReport) error {
	if chatID == 0 {
		return fmt.Errorf("telegram notifier: target manager chat_id is 0")
	}

	chunks := formatManagerChunks(reports, maxTelegramMessageLen)
	for i, chunk := range chunks {
		if err := b.sendHTML(ctx, chatID, chunk); err != nil {
			return fmt.Errorf("send manager digest chunk %d/%d: %w", i+1, len(chunks), err)
		}
	}
	return nil
}

// hasManagerReportError reports whether any employee report contains an error.
func hasManagerReportError(reports []domain.DigestReport) bool {
	for _, r := range reports {
		if strings.TrimSpace(r.Run.ErrorMessage) != "" {
			return true
		}
	}
	return false
}

// formatManagerChunks formats consolidated employee reports into Telegram-sized messages.
func formatManagerChunks(reports []domain.DigestReport, maxLen int) []string {
	var totalChats, totalNew int
	for _, r := range reports {
		totalChats += r.Run.ChatsChecked
		totalNew += r.Run.ChatsWithNewMsgs
	}

	if len(reports) == 0 {
		return []string{"ℹ️ Нет активных сотрудников или данных для отчёта (см. предыдущий отчёт)."}
	}

	if totalNew == 0 && !hasManagerReportError(reports) {
		return []string{"ℹ️ Новых сообщений нет (см. предыдущий отчёт)."}
	}

	header := fmt.Sprintf(
		"👔 <b>Сводный отчёт менеджера</b>\nСотрудников: <b>%d</b> · Проверено чатов: <b>%d</b> · Новых активностей: <b>%d</b>",
		len(reports),
		totalChats,
		totalNew,
	)

	blocks := make([]string, 0, len(reports))
	for _, rep := range reports {
		empTitle := strings.TrimSpace(rep.EmployeeName)
		if empTitle == "" {
			empTitle = fmt.Sprintf("Сотрудник #%d", rep.EmployeeID)
		}

		var b strings.Builder
		fmt.Fprintf(
			&b,
			"━━━━━━━━━━━━━━━\n🧑‍💼 <b>%s</b> (папка «%s»)\nЧатов: <b>%d</b> · С новыми: <b>%d</b> · Статус: <code>%s</code>",
			html.EscapeString(empTitle),
			html.EscapeString(rep.FolderName),
			rep.Run.ChatsChecked,
			rep.Run.ChatsWithNewMsgs,
			html.EscapeString(string(rep.Run.Status)),
		)
		if strings.TrimSpace(rep.Run.ErrorMessage) != "" {
			fmt.Fprintf(&b, "\n⚠️ <i>%s</i>", html.EscapeString(rep.Run.ErrorMessage))
		}

		for _, item := range rep.Items {
			fmt.Fprintf(
				&b,
				"\n• <b>%s</b> (+%d) — %s",
				html.EscapeString(item.Chat.Title),
				item.NewCount,
				stageLabelRu(item.Stage),
			)
			if s := strings.TrimSpace(item.Summary); s != "" {
				fmt.Fprintf(&b, "\n  <i>%s</i>", html.EscapeString(s))
			}
		}

		if len(rep.Items) == 0 && strings.TrimSpace(rep.Run.ErrorMessage) == "" {
			b.WriteString("\n<i>Новых сообщений нет.</i>")
		}

		blocks = append(blocks, b.String())
	}

	return chunkBlocks(header, blocks, maxLen)
}

// chunkBlocks combines report blocks without exceeding the Telegram message limit.
func chunkBlocks(header string, blocks []string, maxLen int) []string {
	chunks := make([]string, 0, len(blocks))
	current := header
	for _, block := range blocks {
		candidate := current + "\n\n" + block
		if utf8.RuneCountInString(candidate) <= maxLen {
			current = candidate
			continue
		}
		chunks = append(chunks, current)
		current = block
	}
	if strings.TrimSpace(current) != "" {
		chunks = append(chunks, current)
	}
	return chunks
}
