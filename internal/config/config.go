package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	TGAPIID      int
	TGAPIHash    string
	TGPhone      string
	TGFolderName string
	TGSession    string

	DBHost    string
	DBPort    string
	DBUser    string
	DBPass    string
	DBName    string
	DBSSLMode string

	LLMBaseURL        string
	LLMAPIKey         string
	LLMModel          string
	LLMMaxTokens      int
	LLMRequestDelayMs int
	LLMRetryDelayMs   int
	LLMConcurrency    int
	TGStepDelayMs     int

	TGBotToken string
}

// DatabaseURL builds a PostgreSQL connection URL from the configured database fields.
func (c *Config) DatabaseURL() string {
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(c.DBUser, c.DBPass),
		Host:   net.JoinHostPort(c.DBHost, c.DBPort),
		Path:   c.DBName,
	}
	q := u.Query()
	q.Set("sslmode", c.DBSSLMode)
	u.RawQuery = q.Encode()
	return u.String()
}

// positiveIntEnv reads a positive integer environment value or returns its fallback.
func positiveIntEnv(name string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", name, err)
	}
	if value <= 0 {
		return 0, fmt.Errorf("invalid %s: must be greater than 0", name)
	}
	return value, nil
}

// Load reads application settings from the environment and optional .env file.
func Load() (*Config, error) {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("load .env: %w", err)
	}

	rawID := strings.TrimSpace(os.Getenv("TG_API_ID"))
	if rawID == "" {
		return nil, errors.New("TG_API_ID is required")
	}
	apiID, err := strconv.Atoi(rawID)
	if err != nil {
		return nil, fmt.Errorf("invalid TG_API_ID: %w", err)
	}
	if apiID <= 0 {
		return nil, errors.New("invalid TG_API_ID: must be greater than 0")
	}

	apiHash := strings.TrimSpace(os.Getenv("TG_API_HASH"))
	if apiHash == "" {
		return nil, errors.New("TG_API_HASH is required")
	}

	phone := strings.TrimSpace(os.Getenv("TG_PHONE"))

	folder := strings.TrimSpace(os.Getenv("TG_FOLDER_NAME"))
	if folder == "" {
		folder = "Clients"
	}

	sessionPath := strings.TrimSpace(os.Getenv("TG_SESSION_PATH"))
	if sessionPath == "" {
		sessionPath = "session.json"
	}

	dbHost := strings.TrimSpace(os.Getenv("DB_HOST"))
	if dbHost == "" {
		dbHost = "127.0.0.1"
	}

	dbPort := strings.TrimSpace(os.Getenv("DB_PORT"))
	if dbPort == "" {
		dbPort = "5435"
	}

	dbUser := strings.TrimSpace(os.Getenv("DB_USER"))
	if dbUser == "" {
		return nil, errors.New("DB_USER is required")
	}

	dbPass := os.Getenv("DB_PASSWORD")

	dbName := strings.TrimSpace(os.Getenv("DB_NAME"))
	if dbName == "" {
		return nil, errors.New("DB_NAME is required")
	}

	dbSSLMode := strings.TrimSpace(os.Getenv("DB_SSLMODE"))
	if dbSSLMode == "" {
		dbSSLMode = "disable"
	}

	llmBaseURL := strings.TrimSpace(os.Getenv("LLM_BASE_URL"))
	if llmBaseURL == "" {
		llmBaseURL = "https://generativelanguage.googleapis.com/v1beta/openai"
	}

	llmAPIKey := strings.TrimSpace(os.Getenv("LLM_API_KEY"))

	llmModel := strings.TrimSpace(os.Getenv("LLM_MODEL"))
	if llmModel == "" {
		llmModel = "gemini-2.5-flash"
	}
	llmMaxTokens, err := positiveIntEnv("LLM_MAX_TOKENS", 400)
	if err != nil {
		return nil, err
	}
	llmRequestDelayMs, err := nonNegativeIntEnv("LLM_REQUEST_DELAY_MS", 0)
	if err != nil {
		return nil, err
	}
	tgStepDelayMs, err := nonNegativeIntEnv("TG_STEP_DELAY_MS", 300)
	if err != nil {
		return nil, err
	}
	llmRetryDelayMs, err := positiveIntEnv("LLM_RETRY_DELAY_MS", 15000)
	if err != nil {
		return nil, err
	}

	llmConcurrency, err := positiveIntEnv("LLM_CONCURRENCY", 4)
	if err != nil {
		return nil, err
	}

	tgBotToken := strings.TrimSpace(os.Getenv("TG_BOT_TOKEN"))

	return &Config{
		TGAPIID:           apiID,
		TGAPIHash:         apiHash,
		TGPhone:           phone,
		TGFolderName:      folder,
		TGSession:         sessionPath,
		DBHost:            dbHost,
		DBPort:            dbPort,
		DBUser:            dbUser,
		DBPass:            dbPass,
		DBName:            dbName,
		DBSSLMode:         dbSSLMode,
		LLMBaseURL:        llmBaseURL,
		LLMAPIKey:         llmAPIKey,
		LLMModel:          llmModel,
		LLMMaxTokens:      llmMaxTokens,
		LLMRequestDelayMs: llmRequestDelayMs,
		LLMRetryDelayMs:   llmRetryDelayMs,
		LLMConcurrency:    llmConcurrency,
		TGStepDelayMs:     tgStepDelayMs,
		TGBotToken:        tgBotToken,
	}, nil
}

// nonNegativeIntEnv reads a non-negative integer environment value or its fallback.
func nonNegativeIntEnv(name string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", name, err)
	}
	if value < 0 {
		return 0, fmt.Errorf("invalid %s: must not be negative", name)
	}
	return value, nil
}
