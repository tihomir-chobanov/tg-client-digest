package config

import (
	"strings"
	"testing"
)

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
}
