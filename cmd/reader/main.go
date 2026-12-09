package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/config"
	"github.com/tihomir-chobanov/tg-client-digest/internal/digest"
	"github.com/tihomir-chobanov/tg-client-digest/internal/store"
	"github.com/tihomir-chobanov/tg-client-digest/internal/tgclient"
)

func main() {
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

	tgClient := tgclient.New(cfg.TGAPIID, cfg.TGAPIHash, cfg.TGPhone, cfg.TGSession)

	svc := digest.NewService(tgClient, db, nil, digest.Options{
		FolderName:         cfg.TGFolderName,
		InitialMessagePool: 10,
		StepDelay:          150 * time.Millisecond,
	})

	report, err := svc.Run(ctx)
	if err != nil {
		log.Fatalf("digest run error: %v", err)
	}

	fmt.Printf(
		"Folder %q: checked=%d, chats_with_new_msgs=%d, status=%s\n\n",
		report.FolderName,
		report.Run.ChatsChecked,
		report.Run.ChatsWithNewMsgs,
		report.Run.Status,
	)

	for _, item := range report.Items {
		fmt.Printf(
			"- %s (%s, ID: %d): +%d new msgs, last_msg_id=%d\n",
			item.Chat.Title,
			item.Chat.PeerType,
			item.Chat.PeerID,
			item.NewCount,
			item.MaxMsgID,
		)
	}
}
