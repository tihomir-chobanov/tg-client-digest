// Package onboarding implements self-service employee registration through a Telegram bot:
// manager invite -> employee consent -> phone + login code -> employee row in the database.
package onboarding

import (
	"context"
	"fmt"
	"github.com/tihomir-chobanov/tg-client-digest/internal/botapi"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
	"log"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const (
	loginTimeout      = 5 * time.Minute
	inviteTTL         = 24 * time.Hour
	pollSeconds       = 30
	defaultFolder     = "Clients"
	maxNameRunes      = 100
	replyTimeout      = 10 * time.Second
	digestSendTimeout = 2 * time.Minute
	digestRunTimeout  = 10 * time.Minute
	digestWorkers     = 3
)

// Store is the persistence port required by the onboarding service.
type Store interface {
	// IsActiveManager reports whether a Telegram chat belongs to an active manager.
	IsActiveManager(ctx context.Context, chatID int64) (bool, error)
	// GetActiveEmployeeByChatID finds an active employee by Telegram chat ID.
	GetActiveEmployeeByChatID(ctx context.Context, chatID int64) (*domain.Employee, error)
	// ListActiveEmployees returns all active employees.
	ListActiveEmployees(ctx context.Context) ([]domain.Employee, error)
	// ListActiveNonManagers returns active employees who are not managers.
	ListActiveNonManagers(ctx context.Context) ([]domain.Employee, error)
	// ListWaitingUsChats finds recent chats awaiting replies for selected employees and viewer.
	ListWaitingUsChats(ctx context.Context, since time.Time, employeeIDs []int64, viewerID int64) ([]domain.WaitingUsChat, error)
	// CreateInvite stores a new employee registration invite.
	CreateInvite(ctx context.Context, inv domain.Invite) error
	// GetValidInvite loads an invite that is still available for registration.
	GetValidInvite(ctx context.Context, token string) (*domain.Invite, error)
	// CompleteRegistration consumes an invite and stores the registered employee.
	CompleteRegistration(ctx context.Context, token string, emp domain.Employee) (int64, error)
}

type DigestRunner func(context.Context, domain.Employee, int64) (*domain.DigestReport, error)

type DigestSender interface {
	// SendReport delivers an individual employee digest.
	SendReport(ctx context.Context, chatID int64, report domain.DigestReport) error
	// SendManagerDigest delivers a consolidated digest to a manager.
	SendManagerDigest(ctx context.Context, chatID int64, reports []domain.DigestReport) error
}

type step int

const (
	stepNone step = iota
	stepAwaitConsent
	stepAwaitPhone
	stepLoggingIn
	stepAwaitCode
	stepAwaitPassword
)

type pending struct {
	invite  domain.Invite
	step    step
	cancel  context.CancelFunc
	input   chan string // login code or 2FA password, depending on the step
	tmpPath string
}

type Service struct {
	bot          *botapi.Client
	store        Store
	apiID        int
	apiHash      string
	sessionsDir  string
	runDigest    DigestRunner
	digestSender DigestSender

	username string

	mu            sync.Mutex
	pending       map[int64]*pending
	digestRunning map[int64]struct{}
}

// New constructs the onboarding service and initializes its in-memory state.
func New(
	bot *botapi.Client,
	store Store,
	apiID int,
	apiHash, sessionsDir string,
	runDigest DigestRunner,
	digestSender DigestSender,
) *Service {
	return &Service{
		bot:           bot,
		store:         store,
		apiID:         apiID,
		apiHash:       apiHash,
		sessionsDir:   sessionsDir,
		runDigest:     runDigest,
		digestSender:  digestSender,
		pending:       make(map[int64]*pending),
		digestRunning: make(map[int64]struct{}),
	}
}

// Run polls Telegram for messages until ctx is cancelled.
func (s *Service) Run(ctx context.Context) error {
	me, err := s.bot.GetMe(ctx)
	if err != nil {
		return fmt.Errorf("bot getMe: %w", err)
	}
	s.username = me.Username
	log.Printf("onboarding bot @%s started", me.Username)
	go s.syncCommandMenus(ctx)

	offset := 0
	for ctx.Err() == nil {
		updates, err := s.bot.GetUpdates(ctx, offset, pollSeconds)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			slog.ErrorContext(ctx, "Telegram getUpdates failed", "error", err)
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
			continue
		}
		for _, u := range updates {
			offset = u.UpdateID + 1
			if u.Message != nil {
				s.handleMessage(ctx, *u.Message)
			}
		}
	}
	return ctx.Err()
}

// handleMessage dispatches a private Telegram message to its command or onboarding handler.
func (s *Service) handleMessage(ctx context.Context, m botapi.Message) {
	if m.Chat.Type != "private" || m.From == nil {
		return
	}
	chatID := m.Chat.ID

	if m.Contact != nil {
		s.handleContact(ctx, chatID, m.From.ID, *m.Contact)
		return
	}

	text := strings.TrimSpace(m.Text)
	cmd, args := splitCommand(text)
	if cmd != "" {
		fullName := telegramFullName(m.From)
		employee, err := s.store.GetActiveEmployeeByChatID(ctx, chatID)
		if err != nil {
			slog.ErrorContext(ctx, "failed to resolve full name for command log", "chat_id", chatID, "error", err)
		} else if employee != nil && strings.TrimSpace(employee.FullName) != "" {
			fullName = strings.TrimSpace(employee.FullName)
		}
		slog.InfoContext(
			ctx,
			"bot command received",
			"chat_id", chatID,
			"user_id", m.From.ID,
			"full_name", fullName,
			"command", cmd,
		)
	}

	switch cmd {
	case "/invite":
		s.handleInvite(ctx, chatID, args)
	case "/no_reply":
		s.handleNoReply(ctx, chatID)
	case "/employees":
		s.handleEmployees(ctx, chatID)
	case "/report":
		s.handleReport(ctx, chatID)
	case "/help":
		s.handleHelp(ctx, chatID)
	case "/start":
		s.handleStart(ctx, chatID, args)
	case "/confirm":
		s.handleConfirm(chatID)
	case "/cancel":
		s.handleCancel(chatID)
	default:
		s.handleFreeText(chatID, m.MessageID, text)
	}
}
