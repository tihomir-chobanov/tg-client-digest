package summarizer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

type Client struct {
	baseURL    string
	apiKey     string
	model      string
	httpClient *http.Client
}

func NewOpenAICompat(baseURL, apiKey, model string) *Client {
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:  strings.TrimSpace(apiKey),
		model:   strings.TrimSpace(model),
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

type chatCompletionRequest struct {
	Model          string          `json:"model"`
	Messages       []chatMessage   `json:"messages"`
	Temperature    float64         `json:"temperature"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
}

type responseFormat struct {
	Type string `json:"type"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatCompletionResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error,omitempty"`
}

const systemPrompt = `Ты — аналитик клиентских переписок в Telegram. Твоя задача — проанализировать новые сообщения в чате с учетом предыдущего контекста и вернуть результат строго в формате JSON без markdown-обертки.

Правила:
1. Язык поля "summary": строго русский.
2. Поле "summary": краткое, конкретное резюме (2–4 предложения) — о чем договорились, какие вопросы открыты и какой следующий шаг.
3. Строго различай направление сообщений:
   - "[Входящее / клиент]" — сообщение написал клиент (входящее для нас).
   - "[Исходящее / мы]" — сообщение отправили мы (исходящее от нашей стороны).
   Никогда не приписывай входящее сообщение ("[Входящее / клиент]") нашей стороне и не выдавай исходящее ("[Исходящее / мы]") за реплику клиента.
4. Если есть "Предыдущее резюме" и новые сообщения короткие или содержат только медиафайл/вложение (например, "[фото]", "[документ/файл]", "[медиа / вложение без текста]"), сохрани суть предыдущего контекста и аккуратно дополни её тем, что произошло в новых сообщениях, не стирая прошлый смысл.
5. Поле "stage": выбери ровно одно из допустимых значений:
  - "new" — первичный контакт, приветствие, еще нет предметного обсуждения;
  - "waiting_client" — последнее слово/вопрос за нами, ждем ответа или материалов от клиента;
  - "waiting_us" — клиент задал вопрос, прислал запрос или ждет нашего ответа/действия;
  - "in_negotiation" — активное обсуждение условий, сроков, стоимости, деталей задачи;
  - "on_hold" — диалог поставлен на паузу по инициативе клиента или перенесен на более поздний срок;
  - "closed" — вопрос полностью закрыт, сделка завершена или клиент отказался.

Формат ответа (только валидный JSON):
{
  "stage": "waiting_us",
  "summary": "Краткое резюме переписки на русском языке."
}`

func (c *Client) SummarizeChat(
	ctx context.Context,
	chat domain.FolderChat,
	previousState *domain.ChatState,
	messages []domain.Message,
) (domain.ChatSummaryResult, error) {
	if len(messages) == 0 {
		if previousState != nil {
			return domain.ChatSummaryResult{
				Stage:   previousState.Stage,
				Summary: previousState.LastSummary,
			}, nil
		}
		return domain.ChatSummaryResult{Stage: domain.StageNew}, nil
	}

	userPrompt := buildUserPrompt(chat, previousState, messages)

	reqBody := chatCompletionRequest{
		Model: c.model,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
		Temperature: 0.2,
		ResponseFormat: &responseFormat{
			Type: "json_object",
		},
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return domain.ChatSummaryResult{}, fmt.Errorf("marshal llm request: %w", err)
	}

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		c.baseURL+"/chat/completions",
		bytes.NewReader(payload),
	)
	if err != nil {
		return domain.ChatSummaryResult{}, fmt.Errorf("create llm http request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return domain.ChatSummaryResult{}, fmt.Errorf("call llm api: %w", err)
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return domain.ChatSummaryResult{}, fmt.Errorf("read llm response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return domain.ChatSummaryResult{}, fmt.Errorf("llm api status %d: %s", resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}

	var apiResp chatCompletionResponse
	if err := json.Unmarshal(rawBody, &apiResp); err != nil {
		return domain.ChatSummaryResult{}, fmt.Errorf("decode llm envelope: %w", err)
	}
	if apiResp.Error != nil {
		return domain.ChatSummaryResult{}, fmt.Errorf("llm api error: %s", apiResp.Error.Message)
	}
	if len(apiResp.Choices) == 0 {
		return domain.ChatSummaryResult{}, fmt.Errorf("llm api returned empty choices")
	}

	content := cleanJSONFence(apiResp.Choices[0].Message.Content)

	var parsed domain.ChatSummaryResult
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		return domain.ChatSummaryResult{}, fmt.Errorf("parse summary json (%q): %w", content, err)
	}

	parsed.Summary = strings.TrimSpace(parsed.Summary)
	parsed.Stage = normalizeStage(parsed.Stage, previousState)

	return parsed, nil
}

func buildUserPrompt(chat domain.FolderChat, prev *domain.ChatState, messages []domain.Message) string {
	var b strings.Builder

	fmt.Fprintf(&b, "Чат: %s (тип: %s, ID: %d)\n", chat.Title, chat.PeerType, chat.PeerID)
	if prev != nil {
		if prev.Stage != "" {
			fmt.Fprintf(&b, "Предыдущий этап: %s\n", prev.Stage)
		}
		if strings.TrimSpace(prev.LastSummary) != "" {
			fmt.Fprintf(&b, "Предыдущее резюме: %s\n", prev.LastSummary)
		}
	}

	b.WriteString("\nНовые сообщения (в хронологическом порядке):\n")
	for _, m := range messages {
		txt := strings.TrimSpace(m.Text)
		if txt == "" {
			txt = "[медиа / вложение без текста]"
		}
		direction := "Входящее / клиент"
		if m.Outgoing {
			direction = "Исходящее / мы"
		}
		fmt.Fprintf(&b, "- [%s | %s]: %s\n", m.Timestamp.Format("2006-01-02 15:04"), direction, txt)
	}

	return b.String()
}

func cleanJSONFence(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}

func normalizeStage(stage domain.Stage, prev *domain.ChatState) domain.Stage {
	switch domain.Stage(strings.ToLower(strings.TrimSpace(string(stage)))) {
	case domain.StageNew:
		return domain.StageNew
	case domain.StageWaitingClient:
		return domain.StageWaitingClient
	case domain.StageWaitingUs:
		return domain.StageWaitingUs
	case domain.StageInNegotiation:
		return domain.StageInNegotiation
	case domain.StageOnHold:
		return domain.StageOnHold
	case domain.StageClosed:
		return domain.StageClosed
	default:
		if prev != nil && prev.Stage != "" {
			return prev.Stage
		}
		return domain.StageNew
	}
}