package domain

import "errors"

// ErrLLMQuotaExceeded signals that the provider's daily quota is exhausted,
// so further LLM calls in this run are pointless.
var ErrLLMQuotaExceeded = errors.New("llm daily quota exceeded")