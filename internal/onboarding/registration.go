package onboarding

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tihomir-chobanov/tg-client-digest/internal/botapi"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
	"github.com/tihomir-chobanov/tg-client-digest/internal/tgclient"
)

// handleFreeText routes login codes or 2FA passwords to the active login flow.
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

// handleInvite validates a manager's request and creates a time-limited employee invite.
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

// handleStart validates an invite and begins the employee consent flow.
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

// handleCancel cancels and removes any pending onboarding flow for the user.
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

// currentStep returns the current onboarding step for the user's chat.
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

// setStep updates the pending onboarding flow's current step.
func (s *Service) setStep(p *pending, st step) {
	s.mu.Lock()
	p.step = st
	s.mu.Unlock()
}

// finish removes the matching pending flow and cancels its context.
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

// runLogin completes Telegram authorization and persists the employee registration.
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

	s.setChatMenu(dbCtx, chatID, domain.RoleEmployee)
	s.reply(chatID, msgSuccess)
	s.reply(p.invite.CreatedBy, fmt.Sprintf(msgManagerNotified, html.EscapeString(p.invite.FullName), empID))
	slog.Info("registered employee", "employee_id", empID, "chat_id", chatID)
}

// reply sends a message with its own short timeout, independent of the login context.
