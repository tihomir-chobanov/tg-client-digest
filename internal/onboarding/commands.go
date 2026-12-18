package onboarding

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

// handleHelp sends command guidance appropriate to the user's registered role.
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
	// Refresh the menu here too: roles are changed manually in the database.
	s.setChatMenu(ctx, chatID, employee.Role)
	switch employee.Role {
	case domain.RoleManager:
		s.reply(chatID, msgManagerHelp)
	case domain.RoleEmployee:
		s.reply(chatID, msgEmployeeHelp)
	default:
		s.reply(chatID, msgUnregisteredHelp)
	}
}

// handleEmployees sends managers the active non-manager employee list.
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

// handleNoReply refreshes chats and lists those waiting for our reply, within the requester's permitted scope.
func (s *Service) handleNoReply(ctx context.Context, chatID int64) {
	started := time.Now()
	async := false
	defer func() {
		if !async {
			logCommandOperationDuration(ctx, chatID, "/no_reply", started, 0, "completed")
		}
	}()

	requester, err := s.store.GetActiveEmployeeByChatID(ctx, chatID)
	if err != nil {
		slog.ErrorContext(ctx, "failed to load employee for check", "chat_id", chatID, "error", err)
		s.reply(chatID, msgFailed)
		return
	}
	if requester == nil {
		s.reply(chatID, msgNotRegistered)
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
		s.reply(chatID, msgNotRegistered)
		return
	}
	if len(employees) == 0 {
		s.reply(chatID, "✅ Нет активных сотрудников для проверки.")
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
			logCommandOperationDuration(ctx, chatID, "/no_reply", started, resultCount, outcome)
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

// handleReport sends a manager the full consolidated digest for all active employees, managers included.
func (s *Service) handleReport(ctx context.Context, chatID int64) {
	started := time.Now()
	async := false
	defer func() {
		if !async {
			logCommandOperationDuration(ctx, chatID, "/report", started, 0, "completed")
		}
	}()

	requester, err := s.store.GetActiveEmployeeByChatID(ctx, chatID)
	if err != nil {
		slog.ErrorContext(ctx, "failed to load employee for digest", "chat_id", chatID, "error", err)
		s.reply(chatID, msgFailed)
		return
	}
	if requester == nil || requester.Role != domain.RoleManager {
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
			logCommandOperationDuration(ctx, chatID, "/report", started, resultCount, outcome)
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

// logCommandOperationDuration records the elapsed time and outcome of a bot command.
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

// runDigestsParallel processes employee digests with bounded concurrency and stable result ordering.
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

// reserveDigestRuns atomically marks employee digests as running unless any is already active.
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

// releaseDigestRuns clears the running markers for the specified employees.
func (s *Service) releaseDigestRuns(employees []domain.Employee) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, employee := range employees {
		delete(s.digestRunning, employee.ID)
	}
}

// handleFreeText routes a non-command message to the login goroutine when it waits for a code or a password.
