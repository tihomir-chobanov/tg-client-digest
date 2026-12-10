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
	"github.com/tihomir-chobanov/tg-client-digest/internal/digest"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
	"github.com/tihomir-chobanov/tg-client-digest/internal/notifier"
	"github.com/tihomir-chobanov/tg-client-digest/internal/store"
	"github.com/tihomir-chobanov/tg-client-digest/internal/summarizer"
	"github.com/tihomir-chobanov/tg-client-digest/internal/tgclient"
)

func main() {
	jsonOut := flag.Bool("json", false, "print digest reports as JSON")
	notifyOut := flag.Bool("notify", true, "send digest reports via Telegram bot when configured")
	audience := flag.String("audience", "all", "who receives Telegram reports: all | managers | employees")
	flag.Parse()

	var sendToEmployees, sendToManagers bool
	switch strings.ToLower(strings.TrimSpace(*audience)) {
	case "all":
		sendToEmployees, sendToManagers = true, true
	case "managers":
		sendToManagers = true
	case "employees":
		sendToEmployees = true
	default:
		log.Fatalf("invalid -audience %q: use all, managers or employees", *audience)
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
		sum = summarizer.NewOpenAICompat(cfg.LLMBaseURL, cfg.LLMAPIKey, cfg.LLMModel)
	}

	var botNotifier *notifier.TelegramBot
	if *notifyOut && cfg.TGBotToken != "" {
		botNotifier = notifier.NewTelegramBot(cfg.TGBotToken)
	}

	var allReports []domain.DigestReport

	for _, emp := range employees {
		folderName := strings.TrimSpace(emp.FolderName)
		if folderName == "" {
			folderName = cfg.TGFolderName
		}

		sessionPath := strings.TrimSpace(emp.SessionPath)
		if sessionPath == "" {
			sessionPath = cfg.TGSession
		}

		tgClient := tgclient.New(cfg.TGAPIID, cfg.TGAPIHash, cfg.TGPhone, sessionPath)

		svc := digest.NewService(tgClient, db, sum, digest.Options{
			FolderName:         folderName,
			InitialMessagePool: 10,
			StepDelay:          150 * time.Millisecond,
		})

		report, err := svc.Run(ctx, emp.ID)
		if err != nil {
			log.Printf("employee %d (%s): digest run error: %v", emp.ID, emp.FullName, err)
			if report != nil {
				report.EmployeeID = emp.ID
				report.EmployeeName = emp.FullName
				allReports = append(allReports, *report)
			}
			continue
		}

		report.EmployeeID = emp.ID
		report.EmployeeName = emp.FullName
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