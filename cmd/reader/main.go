package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/config"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
	"github.com/tihomir-chobanov/tg-client-digest/internal/notifier"
	"github.com/tihomir-chobanov/tg-client-digest/internal/reader"
	"github.com/tihomir-chobanov/tg-client-digest/internal/store"
	"github.com/tihomir-chobanov/tg-client-digest/internal/summarizer"
)

// parseAudience converts the CLI audience value into notification flags.
func parseAudience(audience string) (sendToEmployees, sendToManagers bool, err error) {
	switch strings.ToLower(strings.TrimSpace(audience)) {
	case "all":
		return true, true, nil
	case "managers":
		return false, true, nil
	case "employees":
		return true, false, nil
	default:
		return false, false, fmt.Errorf("invalid -audience %q: use all, managers or employees", audience)
	}
}

// main runs digest processing for active employees and optionally sends reports.
func main() {
	jsonOut := flag.Bool("json", false, "print digest reports as JSON")
	notifyOut := flag.Bool("notify", true, "send digest reports via Telegram bot when configured")
	audience := flag.String("audience", "all", "who receives Telegram reports: all | managers | employees")
	flag.Parse()

	sendToEmployees, sendToManagers, err := parseAudience(*audience)
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	db, err := store.New(ctx, cfg.DatabaseURL())
	if err != nil {
		log.Fatalf("database init error: %v", err)
	}
	defer db.Close()

	if err := db.RunMigrations(ctx); err != nil {
		log.Fatalf("run migrations error: %v", err)
	}

	employees, err := db.ListActiveEmployees(ctx)
	if err != nil {
		log.Fatalf("list active employees: %v", err)
	}
	if len(employees) == 0 {
		log.Fatal("no active employees found")
	}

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

	var botNotifier *notifier.TelegramBot
	if *notifyOut && cfg.TGBotToken != "" {
		botNotifier = notifier.NewTelegramBot(cfg.TGBotToken)
	}

	var allReports []domain.DigestReport

	for _, emp := range employees {
		report, err := reader.RunEmployee(ctx, cfg, db, sum, emp)
		if err != nil {
			log.Printf("employee %d (%s): digest run error: %v", emp.ID, emp.FullName, err)
			if report != nil {
				allReports = append(allReports, *report)
			}
			continue
		}

		allReports = append(allReports, *report)

		if !*jsonOut {
			fmt.Printf(
				"Employee %q (ID: %d), Folder %q: checked=%d, chats_with_new_msgs=%d, status=%s\n",
				emp.FullName,
				emp.ID,
				report.FolderName,
				report.Run.ChatsChecked,
				report.Run.ChatsWithNewMsgs,
				report.Run.Status,
			)

			for _, item := range report.Items {
				fmt.Printf(
					"  - %s (%s, ID: %d): +%d new msgs, last_msg_id=%d, stage=%s\n    Summary: %s\n",
					item.Chat.Title,
					item.Chat.PeerType,
					item.Chat.PeerID,
					item.NewCount,
					item.MaxMsgID,
					item.Stage,
					item.Summary,
				)
			}
			fmt.Println()
		}

		// Avoid sending a duplicate personal digest to managers (they receive the consolidated report).
		isManager := emp.Role == domain.RoleManager

		if botNotifier != nil && sendToEmployees && !isManager && emp.TGChatID != nil && *emp.TGChatID != 0 {
			if sendErr := botNotifier.SendReport(ctx, *emp.TGChatID, *report); sendErr != nil {
				log.Printf("employee %d (%s): send personal report error: %v", emp.ID, emp.FullName, sendErr)
			}
		}
	}

	// Send consolidated report to all active managers.
	if botNotifier != nil && sendToManagers && len(allReports) > 0 {
		managers, err := db.ListManagers(ctx)
		if err != nil {
			log.Printf("list managers error: %v", err)
		} else {
			for _, mgr := range managers {
				if mgr.TGChatID == nil || *mgr.TGChatID == 0 {
					continue
				}
				if sendErr := botNotifier.SendManagerDigest(ctx, *mgr.TGChatID, allReports); sendErr != nil {
					log.Printf("manager %d (%s): send manager digest error: %v", mgr.ID, mgr.FullName, sendErr)
				}
			}
		}
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(allReports); err != nil {
			log.Fatalf("encode json reports: %v", err)
		}
	}
}
