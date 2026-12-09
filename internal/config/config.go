package config

import (
	"errors"
	"fmt"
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
}

func (c *Config) DatabaseURL() string {
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(c.DBUser, c.DBPass),
		Host:   fmt.Sprintf("%s:%s", c.DBHost, c.DBPort),
		Path:   c.DBName,
	}
	q := u.Query()
	q.Set("sslmode", c.DBSSLMode)
	u.RawQuery = q.Encode()
	return u.String()
}

func Load() (*Config, error) {
	// Load local .env file if present; ignore error when relying on system env vars
	_ = godotenv.Load()

	rawID := strings.TrimSpace(os.Getenv("TG_API_ID"))
	if rawID == "" {
		return nil, errors.New("TG_API_ID is required")
	}
	apiID, err := strconv.Atoi(rawID)
	if err != nil {
		return nil, fmt.Errorf("invalid TG_API_ID: %w", err)
	}

	apiHash := strings.TrimSpace(os.Getenv("TG_API_HASH"))
	if apiHash == "" {
		return nil, errors.New("TG_API_HASH is required")
	}

	phone := strings.TrimSpace(os.Getenv("TG_PHONE"))
	if phone == "" {
		return nil, errors.New("TG_PHONE is required")
	}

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

	return &Config{
		TGAPIID:      apiID,
		TGAPIHash:    apiHash,
		TGPhone:      phone,
		TGFolderName: folder,
		TGSession:    sessionPath,
		DBHost:       dbHost,
		DBPort:       dbPort,
		DBUser:       dbUser,
		DBPass:       dbPass,
		DBName:       dbName,
		DBSSLMode:    dbSSLMode,
	}, nil
}