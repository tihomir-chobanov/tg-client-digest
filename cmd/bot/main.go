package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/botapi"
	"github.com/tihomir-chobanov/tg-client-digest/internal/config"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
	"github.com/tihomir-chobanov/tg-client-digest/internal/notifier"
	"github.com/tihomir-chobanov/tg-client-digest/internal/onboarding"
	"github.com/tihomir-chobanov/tg-client-digest/internal/reader"
	"github.com/tihomir-chobanov/tg-client-digest/internal/scheduler"
	"github.com/tihomir-chobanov/tg-client-digest/internal/store"
	"github.com/tihomir-chobanov/tg-client-digest/internal/summarizer"
)

// main loads configuration, wires application services, and runs the Telegram bot.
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
	var sum domain.Summarizer
	if cfg.LLMAPIKey != "" {
		sum = summarizer.NewOpenAICompat(
			cfg.LLMBaseURL,
			cfg.LLMAPIKey,
			cfg.LLMModel,
			summarizer.Options{
				MaxTokens:  cfg.LLMMaxTokens,
				RetryDelay: time.Duration(cfg.LLMRetryDelayMs) * time.Millisecond,
			},
		)
	}
	digestSender := notifier.NewTelegramBot(cfg.TGBotToken)
	runDigest := func(ctx context.Context, employee domain.Employee, viewerEmployeeID int64) (*domain.DigestReport, error) {
		return reader.RunEmployee(ctx, cfg, db, sum, employee, viewerEmployeeID)
	}
	svc := onboarding.New(bot, db, cfg.TGAPIID, cfg.TGAPIHash, sessionsDir, runDigest, digestSender)

	// Deprecated until explicitly enabled. Set SCHEDULER_ENABLED=true to restart the
	// scheduled 09:00 manager digest logic without changing the /no_reply command.
	if strings.EqualFold(strings.TrimSpace(os.Getenv("SCHEDULER_ENABLED")), "true") {
		almaty, err := time.LoadLocation("Asia/Almaty")
		if err != nil {
			log.Fatalf("load Almaty timezone: %v", err)
		}
		go func() {
			err := scheduler.Run(ctx, almaty, scheduler.WeekdaysOnly, func(runCtx context.Context) error {
				employees, err := db.ListActiveEmployees(runCtx)
				if err != nil {
					return err
				}
				managers, err := db.ListManagers(runCtx)
				if err != nil {
					return err
				}
				for _, manager := range managers {
					reports := make([]domain.DigestReport, 0, len(employees))
					for _, employee := range employees {
						report, runErr := reader.RunEmployee(runCtx, cfg, db, sum, employee, manager.ID)
						if runErr != nil {
							log.Printf("scheduled employee %d (%s): digest run error: %v", employee.ID, employee.FullName, runErr)
						}
						if report != nil {
							reports = append(reports, *report)
						}
					}
					if manager.TGChatID == nil || *manager.TGChatID == 0 {
						continue
					}
					sendCtx, cancel := context.WithTimeout(runCtx, 2*time.Minute)
					sendErr := digestSender.SendManagerDigest(sendCtx, *manager.TGChatID, reports)
					cancel()
					if sendErr != nil {
						log.Printf("scheduled manager %d (%s): send digest error: %v", manager.ID, manager.FullName, sendErr)
					}
				}
				return nil
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("scheduled manager digest stopped: %v", err)
			}
		}()
	} else {
		log.Printf("scheduled manager digest disabled")
	}

	if err := svc.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatalf("onboarding bot stopped: %v", err)
	}
}
