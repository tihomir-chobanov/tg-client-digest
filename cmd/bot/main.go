package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/tihomir-chobanov/tg-client-digest/internal/botapi"
	"github.com/tihomir-chobanov/tg-client-digest/internal/config"
	"github.com/tihomir-chobanov/tg-client-digest/internal/onboarding"
	"github.com/tihomir-chobanov/tg-client-digest/internal/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config error: %v", err)
	}
	if cfg.TGBotToken == "" {
		log.Fatal("TG_BOT_TOKEN is required")
	}

	sessionsDir := strings.TrimSpace(os.Getenv("SESSIONS_DIR"))
	if sessionsDir == "" {
		sessionsDir = "sessions"
	}
	if err := os.MkdirAll(sessionsDir, 0o700); err != nil {
		log.Fatalf("create sessions dir: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := store.New(ctx, cfg.DatabaseURL())
	if err != nil {
		log.Fatalf("database init error: %v", err)
	}
	defer db.Close()

	if err := db.RunMigrations(ctx); err != nil {
		log.Fatalf("run migrations error: %v", err)
	}

	bot := botapi.New(cfg.TGBotToken)
	svc := onboarding.New(bot, db, cfg.TGAPIID, cfg.TGAPIHash, sessionsDir)

	if err := svc.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatalf("onboarding bot stopped: %v", err)
	}
}