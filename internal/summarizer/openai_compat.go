package summarizer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	baseURL    string
	apiKey     string
	model      string
	maxTokens  int
	retryDelay time.Duration
	httpClient *http.Client
}

type Options struct {
	MaxTokens  int
	RetryDelay time.Duration
}

// NewOpenAICompat creates a client for an OpenAI-compatible chat completions API.
func NewOpenAICompat(baseURL, apiKey, model string, opts Options) *Client {
	maxTokens := opts.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 300
	}
	retryDelay := opts.RetryDelay
	if retryDelay <= 0 {
		retryDelay = 15 * time.Second
	}
	return &Client{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:     strings.TrimSpace(apiKey),
		model:      strings.TrimSpace(model),
		maxTokens:  maxTokens,
		retryDelay: retryDelay,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

type chatCompletionRequest struct {
	Model          string          `json:"model"`
	Messages       []chatMessage   `json:"messages"`
	Temperature    float64         `json:"temperature"`
	MaxTokens      int             `json:"max_tokens,omitempty"`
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
2. Поле "summary": краткое, конкретное резюме (1–2 коротких предложения) — о чем договорились, какие вопросы открыты и какой следующий шаг.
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

// SummarizeChat requests a structured summary and stage for the supplied chat messages.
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
		MaxTokens:   c.maxTokens,
		ResponseFormat: &responseFormat{
			Type: "json_object",
		},
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return domain.ChatSummaryResult{}, fmt.Errorf("marshal llm request: %w", err)
	}

	slog.InfoContext(ctx, "LLM summarization started",
		"chat_id", chat.PeerID,
		"chat_title", chat.Title,
		"messages", len(messages),
		"max_tokens", c.maxTokens,
	)
	rawBody, err := c.postWithRetry(ctx, payload)
	if err != nil {
		return domain.ChatSummaryResult{}, err
	}
	slog.InfoContext(ctx, "LLM summarization finished",
		"chat_id", chat.PeerID,
		"chat_title", chat.Title,
	)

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

// buildUserPrompt formats chat metadata, previous context, and new messages for the model.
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

// cleanJSONFence removes optional Markdown code fences around a model's JSON response.
func cleanJSONFence(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}

// normalizeStage validates a model-provided stage and falls back to prior state or new.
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

const maxLLMAttempts = 3

// postWithRetry retries transient failures (network errors, per-minute 429 and 5xx)
// with a short backoff, but stops immediately on daily quota limits (RPD/TPD).
func (c *Client) postWithRetry(ctx context.Context, payload []byte) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < maxLLMAttempts; attempt++ {
		raw, status, retryAfter, err := c.post(ctx, payload)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = err
			if attempt+1 < maxLLMAttempts {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(c.retryDelay):
				}
			}
			continue
		}
		if status >= 200 && status < 300 {
			return raw, nil
		}

		errDetail := truncate(strings.TrimSpace(string(raw)), 300)
		lastErr = fmt.Errorf("llm api status %d: %s", status, errDetail)

		if status == http.StatusTooManyRequests && isDailyQuotaExhausted(string(raw)) {
			slog.WarnContext(ctx, "LLM daily rate limit reached, skipping retries",
				"status", status,
				"detail", errDetail,
			)
			return nil, fmt.Errorf("%w: %v", domain.ErrLLMQuotaExceeded, lastErr)
		}

		if !isRetryableStatus(status) {
			return nil, lastErr
		}

		slog.WarnContext(ctx, "LLM request retryable failure",
			"status", status,
			"attempt", attempt+1,
			"max_attempts", maxLLMAttempts,
			"retry_after", retryAfter,
			"detail", errDetail,
		)

		if retryAfter > 0 && attempt+1 < maxLLMAttempts {
			sleepFor := retryAfter
			if sleepFor > 30*time.Second {
				sleepFor = 30 * time.Second
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(sleepFor):
			}
		} else if attempt+1 < maxLLMAttempts {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(c.retryDelay):
			}
		}
	}
	return nil, lastErr
}

// post sends one chat-completions request and returns its body and retry metadata.
func (c *Client) post(ctx context.Context, payload []byte) ([]byte, int, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("create llm http request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("call llm api: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("read llm response: %w", err)
	}
	return raw, resp.StatusCode, parseRetryAfter(resp.Header.Get("Retry-After")), nil
}

// parseRetryAfter converts a Retry-After header into a delay.
func parseRetryAfter(val string) time.Duration {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0
	}
	if secs, err := strconv.ParseFloat(val, 64); err == nil && secs > 0 {
		return time.Duration(secs * float64(time.Second))
	}
	if t, err := http.ParseTime(val); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// isDailyQuotaExhausted detects provider error text indicating a daily quota limit.
func isDailyQuotaExhausted(body string) bool {
	lower := strings.ToLower(body)
	return strings.Contains(lower, "requests per day") ||
		strings.Contains(lower, "tokens per day") ||
		strings.Contains(lower, "(rpd)") ||
		strings.Contains(lower, "(tpd)") ||
		strings.Contains(lower, "per day") ||
		strings.Contains(lower, "insufficient_quota") ||
		strings.Contains(lower, "credit_balance_exhausted")
}

// isRetryableStatus reports whether an HTTP status is treated as transient.
func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// truncate limits a string to n Unicode characters and appends an ellipsis when shortened.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
