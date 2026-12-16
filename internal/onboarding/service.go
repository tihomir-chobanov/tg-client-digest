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
	"log/slog"
	"os"
	"path/filepath"
	"sort"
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
	digestRunTimeout  = 10 * time.Minute
	digestWorkers     = 3
)

// Store is the persistence port required by the onboarding service.
type Store interface {
	IsActiveManager(ctx context.Context, chatID int64) (bool, error)
	GetActiveEmployeeByChatID(ctx context.Context, chatID int64) (*domain.Employee, error)
	ListActiveEmployees(ctx context.Context) ([]domain.Employee, error)
	ListActiveNonManagers(ctx context.Context) ([]domain.Employee, error)
	ListWaitingUsChats(ctx context.Context, since time.Time, employeeIDs []int64, viewerID int64) ([]domain.WaitingUsChat, error)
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
	case "/check":
		s.handleCheck(ctx, chatID)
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
		slog.ErrorContext(ctx, "failed to load employee for help", "chat_id", chatID, "error", err)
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
	manager, err := s.store.GetActiveEmployeeByChatID(ctx, chatID)
	if err != nil {
		slog.ErrorContext(ctx, "failed to load manager for check", "chat_id", chatID, "error", err)
		s.reply(chatID, msgFailed)
		return
	}
	if manager == nil || manager.Role != domain.RoleManager {
		s.reply(chatID, msgManagersOnly)
		return
	}

	employees, err := s.store.ListActiveNonManagers(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "failed to list active non-managers", "chat_id", chatID, "error", err)
		s.reply(chatID, msgFailed)
		return
	}
	s.reply(chatID, formatEmployeesList(employees))
}

func (s *Service) handleCheck(ctx context.Context, chatID int64) {
	started := time.Now()
	async := false
	defer func() {
		if !async {
			logCommandOperationDuration(ctx, chatID, "/check", started, 0, "completed")
		}
	}()

	requester, err := s.store.GetActiveEmployeeByChatID(ctx, chatID)
	if err != nil {
		slog.ErrorContext(ctx, "failed to load employee for check", "chat_id", chatID, "error", err)
		s.reply(chatID, msgFailed)
		return
	}
	if requester == nil {
		s.reply(chatID, msgDigestForbidden)
		return
	}

	if s.runDigest == nil {
		s.reply(chatID, msgDigestUnavailable)
		return
	}

	var employees []domain.Employee
	switch requester.Role {
	case domain.RoleManager:
		employees, err = s.store.ListActiveNonManagers(ctx)
		if err != nil {
			slog.ErrorContext(ctx, "failed to list employees for waiting-us check", "chat_id", chatID, "error", err)
			s.reply(chatID, msgFailed)
			return
		}
	case domain.RoleEmployee:
		employees = []domain.Employee{*requester}
	default:
		s.reply(chatID, msgDigestForbidden)
		return
	}
	if len(employees) == 0 {
		s.reply(chatID, "✅ <b>waiting_us за последние 2 дня:</b> нет активных сотрудников.")
		return
	}
	if !s.reserveDigestRuns(employees) {
		s.reply(chatID, msgDigestBusy)
		return
	}

	s.reply(chatID, "Проверяю актуальное состояние чатов за последние 2 дня...")
	async = true
	go func() {
		defer s.releaseDigestRuns(employees)
		resultCount := 0
		outcome := "completed"
		defer func() {
			logCommandOperationDuration(ctx, chatID, "/check", started, resultCount, outcome)
		}()

		// Manager checks use the manager's viewer cursor, not employees' personal cursors.
		viewerID := requester.ID
		s.runDigestsParallel(ctx, employees, viewerID, "waiting-us check")
		if ctx.Err() != nil {
			outcome = "cancelled"
			return
		}

		since := time.Now().Add(-48 * time.Hour)
		employeeIDs := make([]int64, 0, len(employees))
		for _, employee := range employees {
			employeeIDs = append(employeeIDs, employee.ID)
		}
		chats, err := s.store.ListWaitingUsChats(ctx, since, employeeIDs, viewerID)
		if err != nil {
			outcome = "failed"
			slog.ErrorContext(ctx, "failed to list waiting-us chats", "chat_id", chatID, "error", err)
			s.reply(chatID, msgFailed)
			return
		}
		resultCount = len(chats)
		s.replyLong(chatID, formatWaitingUsChats(chats, time.Now()))
	}()
}

// handleDigest is deprecated; access remains manager-only.
func (s *Service) handleDigest(ctx context.Context, chatID int64) {
	started := time.Now()
	async := false
	defer func() {
		if !async {
			logCommandOperationDuration(ctx, chatID, "/go", started, 0, "completed")
		}
	}()

	requester, err := s.store.GetActiveEmployeeByChatID(ctx, chatID)
	if err != nil {
		slog.ErrorContext(ctx, "failed to load employee for digest", "chat_id", chatID, "error", err)
		s.reply(chatID, msgFailed)
		return
	}
	if requester == nil {
		s.reply(chatID, msgDigestForbidden)
		return
	}
	if requester.Role != domain.RoleManager {
		s.reply(chatID, msgManagersOnly)
		return
	}
	if s.runDigest == nil || s.digestSender == nil {
		s.reply(chatID, msgDigestUnavailable)
		return
	}

	employees, err := s.store.ListActiveEmployees(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "failed to list employees for manager digest", "chat_id", chatID, "error", err)
		s.reply(chatID, msgFailed)
		return
	}
	if len(employees) == 0 {
		s.reply(chatID, msgDigestFailed)
		return
	}

	if !s.reserveDigestRuns(employees) {
		s.reply(chatID, msgDigestBusy)
		return
	}
	s.reply(chatID, msgDigestStarting)

	async = true
	go func() {
		defer s.releaseDigestRuns(employees)
		resultCount := 0
		outcome := "completed"
		defer func() {
			logCommandOperationDuration(ctx, chatID, "/go", started, resultCount, outcome)
		}()

		reports := s.runDigestsParallel(ctx, employees, requester.ID, "manager digest")
		resultCount = len(reports)
		if ctx.Err() != nil {
			outcome = "cancelled"
			return
		}
		if len(reports) == 0 {
			outcome = "failed"
			s.reply(chatID, msgDigestFailed)
			return
		}

		sendCtx, cancel := context.WithTimeout(context.Background(), digestSendTimeout)
		defer cancel()
		var sendErr error
		sendErr = s.digestSender.SendManagerDigest(sendCtx, chatID, reports)
		if sendErr != nil {
			outcome = "failed"
			slog.ErrorContext(sendCtx, "failed to send requested digest", "chat_id", chatID, "error", sendErr)
			s.reply(chatID, msgDigestFailed)
		}
	}()
}

func logCommandOperationDuration(
	ctx context.Context,
	chatID int64,
	command string,
	started time.Time,
	resultCount int,
	outcome string,
) {
	slog.InfoContext(ctx, "bot command operation completed",
		"chat_id", chatID,
		"command", command,
		"duration", time.Since(started).Round(time.Millisecond),
		"result_count", resultCount,
		"outcome", outcome,
	)
}

func (s *Service) runDigestsParallel(
	ctx context.Context,
	employees []domain.Employee,
	viewerID int64,
	purpose string,
) []domain.DigestReport {
	type result struct {
		index  int
		report *domain.DigestReport
	}

	jobs := make(chan int)
	results := make(chan result, len(employees))
	workers := min(digestWorkers, len(employees))
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				employee := employees[index]
				runCtx, cancelRun := context.WithTimeout(ctx, digestRunTimeout)
				started := time.Now()
				slog.InfoContext(runCtx, "employee digest run started",
					"purpose", purpose,
					"employee_id", employee.ID,
					"employee_name", employee.FullName,
					"timeout", digestRunTimeout,
				)
				report, runErr := s.runDigest(runCtx, employee, viewerID)
				cancelRun()
				if runErr != nil {
					if errors.Is(runErr, context.DeadlineExceeded) {
						slog.ErrorContext(ctx, "employee digest run timed out",
							"purpose", purpose,
							"employee_id", employee.ID,
							"employee_name", employee.FullName,
							"timeout", digestRunTimeout,
						)
					} else {
						slog.ErrorContext(ctx, "employee digest run failed",
							"purpose", purpose,
							"employee_id", employee.ID,
							"employee_name", employee.FullName,
							"error", runErr,
						)
					}
				}
				slog.InfoContext(ctx, "employee digest run finished",
					"purpose", purpose,
					"employee_id", employee.ID,
					"employee_name", employee.FullName,
					"has_report", report != nil,
					"duration", time.Since(started).Round(time.Second),
				)
				results <- result{index: index, report: report}
			}
		}()
	}

	go func() {
		defer close(jobs)
		for i := range employees {
			select {
			case jobs <- i:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		wg.Wait()
		close(results)
	}()

	ordered := make([]*domain.DigestReport, len(employees))
	for result := range results {
		ordered[result.index] = result.report
	}
	reports := make([]domain.DigestReport, 0, len(employees))
	for _, report := range ordered {
		if report != nil {
			reports = append(reports, *report)
		}
	}
	return reports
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
	st := s.currentStep(chatID)
	switch st {
	case stepAwaitCode:
		digits := onlyDigits(text)
		if len(digits) < 5 || len(digits) > 6 {
			slog.Info("login code rejected: bad format", "chat_id", chatID, "digits_len", len(digits))
			s.reply(chatID, msgBadCodeFormat)
			return
		}
		if s.deliverInput(chatID, stepAwaitCode, digits) {
			slog.Info("login code received", "chat_id", chatID, "digits_len", len(digits))
			s.deleteMessage(chatID, messageID)
			return
		}
		slog.Warn("login code not delivered: channel busy or step changed", "chat_id", chatID)
	case stepAwaitPassword:
		if text != "" && s.deliverInput(chatID, stepAwaitPassword, text) {
			slog.Info("2FA password received", "chat_id", chatID)
			s.deleteMessage(chatID, messageID)
			return
		}
		slog.Warn("2FA password not delivered: empty or step changed", "chat_id", chatID)
	default:
		if st != stepNone {
			slog.Info("free text received during non-input step", "chat_id", chatID, "step", int(st))
		}
	}
	s.reply(chatID, msgUnknown)
}

func (s *Service) handleInvite(ctx context.Context, chatID int64, args string) {
	isManager, err := s.store.IsActiveManager(ctx, chatID)
	if err != nil {
		slog.ErrorContext(ctx, "failed to check manager", "chat_id", chatID, "error", err)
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
		slog.ErrorContext(ctx, "failed to generate invite token", "error", err)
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
		slog.ErrorContext(ctx, "failed to create invite", "chat_id", chatID, "error", err)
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
		slog.ErrorContext(ctx, "failed to get invite", "chat_id", chatID, "error", err)
		s.reply(chatID, msgFailed)
		return
	}
	if inv == nil {
		s.reply(chatID, msgInviteInvalid)
		return
	}

	s.mu.Lock()
	if old := s.pending[chatID]; old != nil && old.cancel != nil {
		slog.Info("canceling previous pending onboarding on new /start", "chat_id", chatID)
		old.cancel()
	}
	s.pending[chatID] = &pending{
		invite: *inv,
		step:   stepAwaitConsent,
		input:  make(chan string, 1),
		tmpPath: filepath.Join(
			s.sessionsDir,
			fmt.Sprintf("emp_%d.pending_%d.json", chatID, time.Now().UnixNano()),
		),
	}
	s.mu.Unlock()

	slog.Info("invite accepted, awaiting consent", "chat_id", chatID, "full_name", inv.FullName, "folder", inv.FolderName)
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

	slog.Info("consent confirmed, awaiting phone", "chat_id", chatID)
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
		slog.Warn("shared contact rejected: not sender account", "chat_id", chatID, "from_id", fromID, "contact_user_id", c.UserID)
		s.reply(chatID, msgContactNotYours)
		return
	}
	p.step = stepLoggingIn
	loginCtx, cancel := context.WithTimeout(ctx, loginTimeout)
	p.cancel = cancel
	s.mu.Unlock()

	phone := "+" + onlyDigits(c.PhoneNumber)
	slog.Info("starting MTProto code login", "chat_id", chatID, "from_id", fromID, "phone_len", len(phone), "timeout", loginTimeout)
	s.replyMarkup(chatID, msgStarting, botapi.ReplyKeyboardRemove{RemoveKeyboard: true})
	go s.runLogin(loginCtx, chatID, phone, p)
}

func (s *Service) handleCancel(chatID int64) {
	s.mu.Lock()
	p := s.pending[chatID]
	delete(s.pending, chatID)
	s.mu.Unlock()

	if p != nil && p.cancel != nil {
		slog.Info("onboarding canceled by user", "chat_id", chatID)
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
		slog.Warn("waiting for user input aborted", "chat_id", chatID, "step", int(st), "error", ctx.Err())
		return "", ctx.Err()
	}
}

func (s *Service) runLogin(ctx context.Context, chatID int64, phone string, p *pending) {
	defer s.finish(chatID, p)

	tmpPath := p.tmpPath
	if tmpPath == "" {
		tmpPath = filepath.Join(s.sessionsDir, fmt.Sprintf("emp_%d.pending.json", chatID))
	}
	finalPath := filepath.Join(s.sessionsDir, fmt.Sprintf("emp_%d.json", chatID))
	_ = os.Remove(tmpPath)
	defer func() { _ = os.Remove(tmpPath) }() // no-op after a successful rename

	hooks := tgclient.CodeLoginHooks{
		AskCode: func(ctx context.Context, retry bool) (string, error) {
			prompt := msgAskCode
			if retry {
				prompt = msgWrongCode
			}
			deadline, hasDeadline := ctx.Deadline()
			slog.Info("waiting for login code", "chat_id", chatID, "retry", retry, "has_deadline", hasDeadline, "remaining", time.Until(deadline))
			return s.ask(ctx, chatID, p, stepAwaitCode, prompt)
		},
		AskPassword: func(ctx context.Context, retry bool) (string, error) {
			prompt := msgAskPassword
			if retry {
				prompt = msgWrongPassword
			}
			deadline, hasDeadline := ctx.Deadline()
			slog.Info("waiting for 2FA password", "chat_id", chatID, "retry", retry, "has_deadline", hasDeadline, "remaining", time.Until(deadline))
			return s.ask(ctx, chatID, p, stepAwaitPassword, prompt)
		},
	}

	userID, err := tgclient.LoginWithCode(ctx, s.apiID, s.apiHash, tmpPath, phone, hooks)
	if err != nil {
		slog.ErrorContext(ctx, "code login failed", "chat_id", chatID, "user_id", userID, "error", err)
		if errors.Is(err, context.DeadlineExceeded) {
			s.reply(chatID, msgTimeout)
		} else if !errors.Is(err, context.Canceled) {
			s.reply(chatID, msgFailed)
		}
		return
	}

	// The logged-in account must be the same user who is chatting with the bot.
	if userID <= 0 {
		slog.ErrorContext(ctx, "login completed without a valid user ID", "chat_id", chatID, "user_id", userID)
		s.reply(chatID, msgFailed)
		return
	}
	if userID != chatID {
		slog.Warn("logged in as a different user, refusing", "chat_id", chatID, "logged_in_user_id", userID)
		s.reply(chatID, msgWrongAccount)
		return
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		slog.ErrorContext(ctx, "failed to save login session", "chat_id", chatID, "tmp_path", tmpPath, "final_path", finalPath, "error", err)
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
		slog.ErrorContext(dbCtx, "failed to complete registration", "chat_id", chatID, "error", err)
		_ = os.Remove(finalPath)
		s.reply(chatID, msgFailed)
		return
	}

	s.reply(chatID, msgSuccess)
	s.reply(p.invite.CreatedBy, fmt.Sprintf(msgManagerNotified, html.EscapeString(p.invite.FullName), empID))
	slog.Info("registered employee", "employee_id", empID, "chat_id", chatID)
}

// reply sends a message with its own short timeout, independent of the login context.
func (s *Service) reply(chatID int64, htmlText string) {
	s.replyMarkup(chatID, htmlText, nil)
}

func (s *Service) replyMarkup(chatID int64, htmlText string, markup any) {
	ctx, cancel := context.WithTimeout(context.Background(), replyTimeout)
	defer cancel()
	if _, err := s.bot.SendMessageMarkup(ctx, chatID, htmlText, markup); err != nil {
		slog.ErrorContext(ctx, "failed to send Telegram message", "chat_id", chatID, "error", err)
	}
}

func (s *Service) deleteMessage(chatID int64, messageID int) {
	ctx, cancel := context.WithTimeout(context.Background(), replyTimeout)
	defer cancel()
	if err := s.bot.DeleteMessage(ctx, chatID, messageID); err != nil {
		slog.ErrorContext(ctx, "failed to delete Telegram message", "chat_id", chatID, "error", err)
	}
}

func telegramFullName(user *botapi.User) string {
	if user == nil {
		return ""
	}
	fullName := strings.TrimSpace(strings.TrimSpace(user.FirstName) + " " + strings.TrimSpace(user.LastName))
	if fullName != "" {
		return fullName
	}
	return strings.TrimSpace(user.Username)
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

func formatWaitingUsChats(chats []domain.WaitingUsChat, now time.Time) string {
	if len(chats) == 0 {
		return "✅ <b>waiting_us за последние 2 дня:</b> нет чатов, ожидающих ответ с нашей стороны."
	}

	sorted := append([]domain.WaitingUsChat(nil), chats...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].WaitingSince.Before(sorted[j].WaitingSince)
	})

	var b strings.Builder
	fmt.Fprintf(&b, "🔥 <b>Нужен ответ с нашей стороны:</b> <b>%d</b> за последние 2 дня", len(sorted))
	for i, chat := range sorted {
		waiting := now.Sub(chat.WaitingSince)
		if waiting < 0 {
			waiting = 0
		}
		fmt.Fprintf(
			&b,
			"\n%d. <b>%s</b> — %s\n   ⏱ Ожидаем ответ: <b>%s</b>",
			i+1,
			html.EscapeString(chatTitleOrUnknown(chat.ChatTitle)),
			html.EscapeString(chatEmployeeName(chat.EmployeeName)),
			formatWaitingDuration(waiting),
		)
	}
	return b.String()
}

func chatTitleOrUnknown(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "Без названия"
	}
	return title
}

func chatEmployeeName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "Сотрудник"
	}
	return name
}

func formatWaitingDuration(delay time.Duration) string {
	if delay < time.Minute {
		return "менее минуты"
	}
	minutes := int(delay / time.Minute)
	days := minutes / (60 * 24)
	hours := (minutes / 60) % 24
	mins := minutes % 60

	parts := make([]string, 0, 3)
	if days > 0 {
		parts = append(parts, fmt.Sprintf("%d д", days))
	}
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%d ч", hours))
	}
	if mins > 0 && days == 0 {
		parts = append(parts, fmt.Sprintf("%d мин", mins))
	}
	if len(parts) == 0 {
		return "менее минуты"
	}
	return strings.Join(parts, " ")
}

func newToken() (string, error) {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// replyLong splits a long HTML message on line boundaries to stay under Telegram's 4096-char limit.
func (s *Service) replyLong(chatID int64, htmlText string) {
	const limit = 3900
	for len(htmlText) > limit {
		cut := strings.LastIndex(htmlText[:limit], "\n")
		if cut <= 0 {
			cut = limit
		}
		s.reply(chatID, htmlText[:cut])
		htmlText = strings.TrimLeft(htmlText[cut:], "\n")
	}
	if htmlText != "" {
		s.reply(chatID, htmlText)
	}
}
