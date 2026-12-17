package config

import (
	"strings"
	"testing"
)

// TestPositiveIntEnv checks valid, invalid, and fallback environment values.
func TestPositiveIntEnv(t *testing.T) {
	t.Setenv("TEST_POSITIVE_INT", "420")
	got, err := positiveIntEnv("TEST_POSITIVE_INT", 300)
	if err != nil || got != 420 {
		t.Fatalf("positiveIntEnv() = (%d, %v), want (420, nil)", got, err)
	}

	t.Setenv("TEST_POSITIVE_INT", "0")
	if _, err := positiveIntEnv("TEST_POSITIVE_INT", 300); err == nil {
		t.Fatal("positiveIntEnv accepted zero")
	}

	t.Setenv("TEST_POSITIVE_INT", "")
	if got, err := positiveIntEnv("TEST_POSITIVE_INT", 300); err != nil || got != 300 {
		t.Fatalf("positiveIntEnv(default) = (%d, %v), want (300, nil)", got, err)
	}
}

// TestLoadDoesNotRequireFallbackPhone confirms TG_PHONE is optional during configuration loading.
func TestLoadDoesNotRequireFallbackPhone(t *testing.T) {
	for _, name := range []string{
		"TG_API_ID", "TG_API_HASH", "TG_PHONE", "TG_FOLDER_NAME", "TG_SESSION_PATH",
		"DB_HOST", "DB_PORT", "DB_USER", "DB_PASSWORD", "DB_NAME", "DB_SSLMODE",
		"LLM_BASE_URL", "LLM_API_KEY", "LLM_MODEL", "LLM_MAX_TOKENS",
		"LLM_REQUEST_DELAY_MS", "LLM_RETRY_DELAY_MS", "LLM_CONCURRENCY",
		"TG_STEP_DELAY_MS", "TG_BOT_TOKEN",
	} {
		t.Setenv(name, "")
	}
	t.Setenv("TG_API_ID", "1")
	t.Setenv("TG_API_HASH", "test-hash")
	t.Setenv("DB_USER", "test-user")
	t.Setenv("DB_NAME", "test-db")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load without TG_PHONE: %v", err)
	}
	if cfg.TGPhone != "" {
		t.Fatalf("TGPhone = %q, want empty optional fallback", cfg.TGPhone)
	}
}

// TestDatabaseURL verifies required PostgreSQL URL fields and SSL mode encoding.
func TestDatabaseURL(t *testing.T) {
	cfg := &Config{
		DBHost:    "127.0.0.1",
		DBPort:    "5435",
		DBUser:    "digest",
		DBPass:    "secret",
		DBName:    "digest db",
		DBSSLMode: "disable",
	}

	got := cfg.DatabaseURL()
	for _, required := range []string{"postgres://", "127.0.0.1:5435", "sslmode=disable", "digest%20db"} {
		if !strings.Contains(got, required) {
			t.Fatalf("DatabaseURL() = %q, missing %q", got, required)
		}
	}

	cfg.DBHost = "::1"
	got = cfg.DatabaseURL()
	if !strings.Contains(got, "[::1]:5435") {
		t.Fatalf("DatabaseURL() = %q, want bracketed IPv6 host", got)
	}
}
