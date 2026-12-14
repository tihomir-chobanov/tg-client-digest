// Package onboarding implements self-service employee registration through a Telegram bot:
// manager invite -> employee consent -> phone + login code -> employee row in the database.
package onboarding

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tihomir-chobanov/tg-client-digest/internal/botapi"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
	"github.com/tihomir-chobanov/tg-client-digest/internal/tgclient"
)

const (
	loginTimeout      = 5 * time.Minute
	inviteTTL         = 24 * time.Hour
	pollSeconds       = 30
	defaultFolder     = "Clients"
	maxNameRunes      = 100
	replyTimeout      = 10 * time.Second
	digestSendTimeout = 2 * time.Minute
)

// Store is the persistence port required by the onboarding service.
type Store interface {
	IsActiveManager(ctx context.Context, chatID int64) (bool, error)
	GetActiveEmployeeByChatID(ctx context.Context, chatID int64) (*domain.Employee, error)
	ListActiveEmployees(ctx context.Context) ([]domain.Employee, error)
	ListActiveNonManagers(ctx context.Context) ([]domain.Employee, error)
	CreateInvite(ctx context.Context, inv domain.Invite) error
	GetValidInvite(ctx context.Context, token string) (*domain.Invite, error)
	CompleteRegistration(ctx context.Context, token string, emp domain.Employee) (int64, error)
}

type DigestRunner func(context.Context, domain.Employee, int64) (*domain.DigestReport, error)

type DigestSender interface {
	SendReport(ctx context.Context, chatID int64, report domain.DigestReport) error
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
	invite domain.Invite
	step   step
	cancel context.CancelFunc
	input  chan string // login code or 2FA password, depending on the step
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

	offset := 0
	for ctx.Err() == nil {
		updates, err := s.bot.GetUpdates(ctx, offset, pollSeconds)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			log.Printf("getUpdates: %v", err)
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

	switch cmd {
	case "/invite":
		s.handleInvite(ctx, chatID, args)
	case "/employees":
		s.handleEmployees(ctx, chatID)
	case "/go":
		s.handleDigest(ctx, chatID)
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

func (s *Service) handleHelp(ctx context.Context, chatID int64) {
	employee, err := s.store.GetActiveEmployeeByChatID(ctx, chatID)
	if err != nil {
		log.Printf("chat %d: load employee for help: %v", chatID, err)
		s.reply(chatID, msgFailed)
		return
	}
	if employee == nil {
		s.reply(chatID, msgUnregisteredHelp)
		return
	}
	switch employee.Role {
	case domain.RoleManager:
		s.reply(chatID, msgManagerHelp)
	case domain.RoleEmployee:
		s.reply(chatID, msgEmployeeHelp)
	default:
		s.reply(chatID, msgDigestForbidden)
	}
}

func (s *Service) handleEmployees(ctx context.Context, chatID int64) {
	isManager, err := s.store.IsActiveManager(ctx, chatID)
	if err != nil {
		log.Printf("chat %d: manager check for employees: %v", chatID, err)
		s.reply(chatID, msgFailed)
		return
	}
	if !isManager {
		s.reply(chatID, msgManagersOnly)
		return
	}

	employees, err := s.store.ListActiveNonManagers(ctx)
	if err != nil {
		log.Printf("chat %d: list active non-managers: %v", chatID, err)
		s.reply(chatID, msgFailed)
		return
	}
	s.reply(chatID, formatEmployeesList(employees))
}

func (s *Service) handleDigest(ctx context.Context, chatID int64) {
	if s.runDigest == nil || s.digestSender == nil {
		s.reply(chatID, msgDigestUnavailable)
		return
	}

	requester, err := s.store.GetActiveEmployeeByChatID(ctx, chatID)
	if err != nil {
		log.Printf("chat %d: load employee for digest: %v", chatID, err)
		s.reply(chatID, msgFailed)
		return
	}
	if requester == nil {
		s.reply(chatID, msgDigestForbidden)
		return
	}

	activeEmployees := []domain.Employee{*requester}
	if requester.Role == domain.RoleManager {
		activeEmployees, err = s.store.ListActiveEmployees(ctx)
		if err != nil {
			log.Printf("chat %d: list employees for manager digest: %v", chatID, err)
			s.reply(chatID, msgFailed)
			return
		}
	} else if requester.Role != domain.RoleEmployee {
		s.reply(chatID, msgDigestForbidden)
		return
	}
	employees := selectDigestEmployees(*requester, activeEmployees)
	if len(employees) == 0 {
		s.reply(chatID, msgDigestFailed)
		return
	}

	if !s.reserveDigestRuns(employees) {
		s.reply(chatID, msgDigestBusy)
		return
	}
	s.reply(chatID, msgDigestStarting)

	go func() {
		defer s.releaseDigestRuns(employees)
		reports := make([]domain.DigestReport, 0, len(employees))
		for _, employee := range employees {
			if ctx.Err() != nil {
				break
			}
			report, runErr := s.runDigest(ctx, employee, requester.ID)
			if runErr != nil {
				log.Printf("employee %d (%s): bot digest run error: %v", employee.ID, employee.FullName, runErr)
			}
			if report != nil {
				reports = append(reports, *report)
			}
		}
		if ctx.Err() != nil {
			return
		}
		if len(reports) == 0 {
			s.reply(chatID, msgDigestFailed)
			return
		}

		sendCtx, cancel := context.WithTimeout(context.Background(), digestSendTimeout)
		defer cancel()
		var sendErr error
		if requester.Role == domain.RoleManager {
			sendErr = s.digestSender.SendManagerDigest(sendCtx, chatID, reports)
		} else {
			sendErr = s.digestSender.SendReport(sendCtx, chatID, reports[0])
		}
		if sendErr != nil {
			log.Printf("chat %d: send requested digest: %v", chatID, sendErr)
			s.reply(chatID, msgDigestFailed)
		}
	}()
}

func selectDigestEmployees(requester domain.Employee, activeEmployees []domain.Employee) []domain.Employee {
	if requester.Role == domain.RoleManager {
		return activeEmployees
	}
	if requester.Role == domain.RoleEmployee {
		return []domain.Employee{requester}
	}
	return nil
}

func (s *Service) reserveDigestRuns(employees []domain.Employee) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, employee := range employees {
		if _, running := s.digestRunning[employee.ID]; running {
			return false
		}
	}
	for _, employee := range employees {
		s.digestRunning[employee.ID] = struct{}{}
	}
	return true
}

func (s *Service) releaseDigestRuns(employees []domain.Employee) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, employee := range employees {
		delete(s.digestRunning, employee.ID)
	}
}

// handleFreeText routes a non-command message to the login goroutine when it waits for a code or a password.
func (s *Service) handleFreeText(chatID int64, messageID int, text string) {
	// Never log message text: it may contain a login code or a 2FA password.
	switch s.currentStep(chatID) {
	case stepAwaitCode:
		digits := onlyDigits(text)
		if len(digits) < 5 || len(digits) > 6 {
			s.reply(chatID, msgBadCodeFormat)
			return
		}
		if s.deliverInput(chatID, stepAwaitCode, digits) {
			s.deleteMessage(chatID, messageID)
			return
		}
	case stepAwaitPassword:
		if text != "" && s.deliverInput(chatID, stepAwaitPassword, text) {
			s.deleteMessage(chatID, messageID)
			return
		}
	}
	s.reply(chatID, msgUnknown)
}

func (s *Service) handleInvite(ctx context.Context, chatID int64, args string) {
	isManager, err := s.store.IsActiveManager(ctx, chatID)
	if err != nil {
		log.Printf("chat %d: manager check: %v", chatID, err)
		s.reply(chatID, msgFailed)
		return
	}
	if !isManager {
		s.reply(chatID, msgManagersOnly)
		return
	}

	name, folder := parseInviteArgs(args)
	if name == "" || utf8.RuneCountInString(name) > maxNameRunes || utf8.RuneCountInString(folder) > maxNameRunes {
		s.reply(chatID, msgInviteUsage)
		return
	}

	token, err := newToken()
	if err != nil {
		log.Printf("generate invite token: %v", err)
		s.reply(chatID, msgFailed)
		return
	}
	inv := domain.Invite{
		Token:      token,
		FullName:   name,
		FolderName: folder,
		CreatedBy:  chatID,
		ExpiresAt:  time.Now().Add(inviteTTL),
	}
	if err := s.store.CreateInvite(ctx, inv); err != nil {
		log.Printf("chat %d: create invite: %v", chatID, err)
		s.reply(chatID, msgFailed)
		return
	}

	link := fmt.Sprintf("https://t.me/%s?start=%s", s.username, token)
	s.reply(chatID, fmt.Sprintf(msgInviteCreated, html.EscapeString(name), html.EscapeString(folder), link))
}

func (s *Service) handleStart(ctx context.Context, chatID int64, token string) {
	token = strings.TrimSpace(token)
	if token == "" {
		s.reply(chatID, fmt.Sprintf(msgNeedInvite, chatID))
		return
	}

	inv, err := s.store.GetValidInvite(ctx, token)
	if err != nil {
		log.Printf("chat %d: get invite: %v", chatID, err)
		s.reply(chatID, msgFailed)
		return
	}
	if inv == nil {
		s.reply(chatID, msgInviteInvalid)
		return
	}

	s.mu.Lock()
	if old := s.pending[chatID]; old != nil && old.cancel != nil {
		old.cancel()
	}
	s.pending[chatID] = &pending{
		invite: *inv,
		step:   stepAwaitConsent,
		input:  make(chan string, 1),
	}
	s.mu.Unlock()

	s.reply(chatID, fmt.Sprintf(msgConsent, html.EscapeString(inv.FullName), html.EscapeString(inv.FolderName)))
}

// handleConfirm records the employee's consent and asks for their phone number.
func (s *Service) handleConfirm(chatID int64) {
	s.mu.Lock()
	p := s.pending[chatID]
	if p == nil || p.step != stepAwaitConsent {
		s.mu.Unlock()
		s.reply(chatID, msgNothingPending)
		return
	}
	p.step = stepAwaitPhone
	s.mu.Unlock()

	keyboard := botapi.ReplyKeyboardMarkup{
		Keyboard:        [][]botapi.KeyboardButton{{{Text: msgPhoneButton, RequestContact: true}}},
		ResizeKeyboard:  true,
		OneTimeKeyboard: true,
	}
	s.replyMarkup(chatID, msgAskPhone, keyboard)
}

// handleContact starts the login once the employee shared their own phone number.
func (s *Service) handleContact(ctx context.Context, chatID, fromID int64, c botapi.Contact) {
	s.mu.Lock()
	p := s.pending[chatID]
	if p == nil || p.step != stepAwaitPhone {
		s.mu.Unlock()
		s.reply(chatID, msgUnknown)
		return
	}
	// The shared contact must be the sender's own account, not someone else's.
	if c.UserID == 0 || c.UserID != fromID {
		s.mu.Unlock()
		s.reply(chatID, msgContactNotYours)
		return
	}
	p.step = stepLoggingIn
	loginCtx, cancel := context.WithTimeout(ctx, loginTimeout)
	p.cancel = cancel
	s.mu.Unlock()

	phone := "+" + onlyDigits(c.PhoneNumber)
	s.replyMarkup(chatID, msgStarting, botapi.ReplyKeyboardRemove{RemoveKeyboard: true})
	go s.runLogin(loginCtx, chatID, phone, p)
}

func (s *Service) handleCancel(chatID int64) {
	s.mu.Lock()
	p := s.pending[chatID]
	delete(s.pending, chatID)
	s.mu.Unlock()

	if p != nil && p.cancel != nil {
		p.cancel()
	}
	s.replyMarkup(chatID, msgCancelled, botapi.ReplyKeyboardRemove{RemoveKeyboard: true})
}

func (s *Service) currentStep(chatID int64) step {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.pending[chatID]; p != nil {
		return p.step
	}
	return stepNone
}

// deliverInput hands text to the login goroutine when it is waiting in the wanted step.
func (s *Service) deliverInput(chatID int64, want step, text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.pending[chatID]
	if p == nil || p.step != want {
		return false
	}
	select {
	case p.input <- text:
		p.step = stepLoggingIn
		return true
	default:
		return false
	}
}

func (s *Service) setStep(p *pending, st step) {
	s.mu.Lock()
	p.step = st
	s.mu.Unlock()
}

func (s *Service) finish(chatID int64, p *pending) {
	s.mu.Lock()
	if s.pending[chatID] == p {
		delete(s.pending, chatID)
	}
	s.mu.Unlock()
	if p.cancel != nil {
		p.cancel()
	}
}

// ask prompts the employee and waits for the next input delivered by handleFreeText.
func (s *Service) ask(ctx context.Context, chatID int64, p *pending, st step, prompt string) (string, error) {
	s.setStep(p, st)
	s.reply(chatID, prompt)
	select {
	case v := <-p.input:
		return v, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (s *Service) runLogin(ctx context.Context, chatID int64, phone string, p *pending) {
	defer s.finish(chatID, p)

	tmpPath := filepath.Join(s.sessionsDir, fmt.Sprintf("emp_%d.pending.json", chatID))
	finalPath := filepath.Join(s.sessionsDir, fmt.Sprintf("emp_%d.json", chatID))
	_ = os.Remove(tmpPath)
	defer func() { _ = os.Remove(tmpPath) }() // no-op after a successful rename

	hooks := tgclient.CodeLoginHooks{
		AskCode: func(ctx context.Context, retry bool) (string, error) {
			prompt := msgAskCode
			if retry {
				prompt = msgWrongCode
			}
			return s.ask(ctx, chatID, p, stepAwaitCode, prompt)
		},
		AskPassword: func(ctx context.Context, retry bool) (string, error) {
			prompt := msgAskPassword
			if retry {
				prompt = msgWrongPassword
			}
			return s.ask(ctx, chatID, p, stepAwaitPassword, prompt)
		},
	}

	userID, err := tgclient.LoginWithCode(ctx, s.apiID, s.apiHash, tmpPath, phone, hooks)
	if err != nil {
		log.Printf("chat %d: code login failed: %v", chatID, err)
		if errors.Is(err, context.DeadlineExceeded) {
			s.reply(chatID, msgTimeout)
		} else if !errors.Is(err, context.Canceled) {
			s.reply(chatID, msgFailed)
		}
		return
	}

	// The logged-in account must be the same user who is chatting with the bot.
	if userID != chatID {
		log.Printf("chat %d: logged in as a different user (%d), refusing", chatID, userID)
		s.reply(chatID, msgWrongAccount)
		return
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		log.Printf("chat %d: save session: %v", chatID, err)
		s.reply(chatID, msgFailed)
		return
	}

	dbCtx, cancel := context.WithTimeout(context.Background(), replyTimeout)
	defer cancel()
	emp := domain.Employee{
		FullName:    p.invite.FullName,
		Role:        domain.RoleEmployee,
		TGChatID:    &chatID,
		FolderName:  p.invite.FolderName,
		SessionPath: filepath.ToSlash(finalPath),
		IsActive:    true,
	}
	empID, err := s.store.CompleteRegistration(dbCtx, p.invite.Token, emp)
	if err != nil {
		log.Printf("chat %d: complete registration: %v", chatID, err)
		_ = os.Remove(finalPath)
		s.reply(chatID, msgFailed)
		return
	}

	s.reply(chatID, msgSuccess)
	s.reply(p.invite.CreatedBy, fmt.Sprintf(msgManagerNotified, html.EscapeString(p.invite.FullName), empID))
	log.Printf("registered employee %d (chat %d)", empID, chatID)
}

// reply sends a message with its own short timeout, independent of the login context.
func (s *Service) reply(chatID int64, htmlText string) {
	s.replyMarkup(chatID, htmlText, nil)
}

func (s *Service) replyMarkup(chatID int64, htmlText string, markup any) {
	ctx, cancel := context.WithTimeout(context.Background(), replyTimeout)
	defer cancel()
	if _, err := s.bot.SendMessageMarkup(ctx, chatID, htmlText, markup); err != nil {
		log.Printf("chat %d: send message: %v", chatID, err)
	}
}

func (s *Service) deleteMessage(chatID int64, messageID int) {
	ctx, cancel := context.WithTimeout(context.Background(), replyTimeout)
	defer cancel()
	if err := s.bot.DeleteMessage(ctx, chatID, messageID); err != nil {
		log.Printf("chat %d: delete message: %v", chatID, err)
	}
}

// splitCommand splits "/cmd@bot args" into ("/cmd", "args"). Non-commands return an empty command.
func splitCommand(text string) (cmd, args string) {
	if !strings.HasPrefix(text, "/") {
		return "", text
	}
	first, rest, _ := strings.Cut(text, " ")
	if i := strings.Index(first, "@"); i >= 0 {
		first = first[:i]
	}
	return strings.ToLower(first), strings.TrimSpace(rest)
}

// parseInviteArgs parses "Full Name | Folder".
func parseInviteArgs(args string) (name, folder string) {
	name, folder, _ = strings.Cut(args, "|")
	name = strings.TrimSpace(name)
	folder = strings.TrimSpace(folder)
	if folder == "" {
		folder = defaultFolder
	}
	return name, folder
}

// onlyDigits keeps ASCII digits only (used for login codes and phone numbers).
func onlyDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func formatEmployeesList(employees []domain.Employee) string {
	if len(employees) == 0 {
		return "👥 <b>Активные сотрудники:</b> <b>0</b>\nСписок пуст."
	}

	var b strings.Builder
	fmt.Fprintf(&b, "👥 <b>Активные сотрудники:</b> <b>%d</b>", len(employees))
	for i, employee := range employees {
		name := strings.TrimSpace(employee.FullName)
		if name == "" {
			name = fmt.Sprintf("Сотрудник #%d", employee.ID)
		}
		fmt.Fprintf(&b, "\n%d. %s", i+1, html.EscapeString(name))
	}
	return b.String()
}

func newToken() (string, error) {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
