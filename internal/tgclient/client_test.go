package tgclient

import (
	"context"
	"errors"
	"testing"

	"github.com/gotd/td/tg"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

func TestValidateLoginResult(t *testing.T) {
	if got, err := validateLoginResult(context.Background(), 9123608007); err != nil || got != 9123608007 {
		t.Fatalf("validateLoginResult(valid) = (%d, %v)", got, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := validateLoginResult(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("validateLoginResult(canceled) error = %v, want context.Canceled", err)
	}

	if _, err := validateLoginResult(context.Background(), 0); err == nil {
		t.Fatal("validateLoginResult(0) unexpectedly succeeded")
	}
}

// TestNormalizeFolderName verifies folder names are trimmed, case-insensitive,
// and tolerant of Cyrillic-to-Latin homograph variants.
func TestNormalizeFolderName(t *testing.T) {
	tests := map[string]string{
		" Clients ": "clients",
		"Сlients":   "clients",
		"Клиенты":   "клиeнты",
	}
	for input, want := range tests {
		if got := normalizeFolderName(input); got != want {
			t.Fatalf("normalizeFolderName(%q) = %q, want %q", input, got, want)
		}
	}
}

// TestToDomainFolderChat verifies Telegram peer conversion and access-hash
// independent chat titles for private chats and channels.
func TestToDomainFolderChat(t *testing.T) {
	users := map[int64]*tg.User{
		42: {ID: 42, FirstName: "Ivan", LastName: "Petrov"},
	}
	chats := map[int64]string{77: "Support Group"}

	privateChat, ok := toDomainFolderChat(&tg.InputPeerUser{UserID: 42}, users, chats)
	if !ok || privateChat.PeerID != 42 || privateChat.Title != "Ivan Petrov" || privateChat.PeerType != domain.PeerTypeUser {
		t.Fatalf("private chat conversion: %+v, ok=%v", privateChat, ok)
	}

	groupChat, ok := toDomainFolderChat(&tg.InputPeerChat{ChatID: 77}, users, chats)
	if !ok || groupChat.PeerID != 77 || groupChat.Title != "Support Group" || groupChat.PeerType != domain.PeerTypeChat || !groupChat.TitleResolved {
		t.Fatalf("group chat conversion: %+v, ok=%v", groupChat, ok)
	}

	fallbackChat, ok := toDomainFolderChat(&tg.InputPeerChat{ChatID: 78}, users, chats)
	if !ok || fallbackChat.Title != "Chat 78" || fallbackChat.TitleResolved {
		t.Fatalf("fallback group chat conversion: %+v, ok=%v", fallbackChat, ok)
	}
}
