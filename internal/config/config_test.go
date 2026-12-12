package config

import (
	"strings"
	"testing"
)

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
