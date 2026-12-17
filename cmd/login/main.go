package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/tihomir-chobanov/tg-client-digest/internal/config"
	"github.com/tihomir-chobanov/tg-client-digest/internal/tgclient"
)

// main authenticates a Telegram account and saves its MTProto session.
func main() {
	phone := flag.String("phone", "", "Telegram phone number in international format, e.g. +77001234567")
	sessionFile := flag.String("session", "sessions/emp_2.json", "path to output session file")
	flag.Parse()

	if strings.TrimSpace(*phone) == "" {
		log.Fatal("missing -phone flag")
	}

	if err := os.MkdirAll("sessions", 0o700); err != nil {
		log.Fatalf("create sessions dir: %v", err)
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := tgclient.New(cfg.TGAPIID, cfg.TGAPIHash, strings.TrimSpace(*phone), *sessionFile)
	if err := client.Login(ctx); err != nil {
		log.Fatalf("login failed: %v", err)
	}

	fmt.Printf("Session saved successfully to %s\n", *sessionFile)
}
