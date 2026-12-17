package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

type Store struct {
	pool *pgxpool.Pool
}

type rowScanner interface {
	// Scan copies the current database row into the provided destinations.
	Scan(dest ...any) error
}

// scanEmployee maps one database row into an employee domain value.
func scanEmployee(row rowScanner) (domain.Employee, error) {
	var employee domain.Employee
	var role string
	if err := row.Scan(
		&employee.ID,
		&employee.FullName,
		&role,
		&employee.TGChatID,
		&employee.FolderName,
		&employee.SessionPath,
		&employee.IsActive,
		&employee.CreatedAt,
		&employee.UpdatedAt,
	); err != nil {
		return domain.Employee{}, err
	}
	employee.Role = domain.Role(role)
	return employee, nil
}

// New opens and verifies a PostgreSQL connection pool.
func New(ctx context.Context, databaseURL string) (*Store, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("create pgx pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Close releases the PostgreSQL connection pool.
func (s *Store) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
}

// GetChatState loads the saved digest state for a viewer and Telegram peer.
func (s *Store) GetChatState(ctx context.Context, viewerEmployeeID, employeeID int64, peerType domain.PeerType, peerID int64) (*domain.ChatState, error) {
	const q = `
		SELECT viewer_employee_id, employee_id, peer_id, peer_type, title, last_msg_id, stage, last_summary, last_activity_at, waiting_since_at
		FROM client_chats
		WHERE viewer_employee_id = $1 AND employee_id = $2 AND peer_type = $3 AND peer_id = $4
	`

	var state domain.ChatState
	var stageStr string
	var lastActivity *time.Time
	var waitingSince *time.Time

	err := s.pool.QueryRow(ctx, q, viewerEmployeeID, employeeID, peerType, peerID).Scan(
		&state.ViewerEmployeeID,
		&state.EmployeeID,
		&state.PeerID,
		&state.PeerType,
		&state.Title,
		&state.LastMsgID,
		&stageStr,
		&state.LastSummary,
		&lastActivity,
		&waitingSince,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get chat state (employee=%d, peer_type=%s, peer=%d): %w", employeeID, peerType, peerID, err)
	}

	state.Stage = domain.Stage(stageStr)
	state.LastActivityAt = lastActivity
	state.WaitingUsSince = waitingSince
	return &state, nil
}

// UpsertChatState inserts or updates the saved digest state for a chat.
func (s *Store) UpsertChatState(ctx context.Context, state domain.ChatState) error {
	const q = `
		INSERT INTO client_chats (
			viewer_employee_id, employee_id, peer_id, peer_type, title, last_msg_id, stage, last_summary, last_activity_at, waiting_since_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NOW())
		ON CONFLICT (viewer_employee_id, employee_id, peer_type, peer_id) DO UPDATE SET
			peer_type = EXCLUDED.peer_type,
			title = EXCLUDED.title,
			last_msg_id = GREATEST(client_chats.last_msg_id, EXCLUDED.last_msg_id),
			stage = CASE
				WHEN EXCLUDED.stage <> '' THEN EXCLUDED.stage
				ELSE client_chats.stage
			END,
			last_summary = CASE
				WHEN EXCLUDED.last_summary <> '' THEN EXCLUDED.last_summary
				ELSE client_chats.last_summary
			END,
			last_activity_at = COALESCE(EXCLUDED.last_activity_at, client_chats.last_activity_at),
			waiting_since_at = EXCLUDED.waiting_since_at,
			updated_at = NOW()
	`

	_, err := s.pool.Exec(
		ctx,
		q,
		state.ViewerEmployeeID,
		state.EmployeeID,
		state.PeerID,
		state.PeerType,
		state.Title,
		state.LastMsgID,
		string(state.Stage),
		state.LastSummary,
		state.LastActivityAt,
		state.WaitingUsSince,
	)
	if err != nil {
		return fmt.Errorf("upsert chat state (employee=%d, peer_type=%s, peer=%d): %w", state.EmployeeID, state.PeerType, state.PeerID, err)
	}
	return nil
}

// UpdateChatTitle refreshes the stored title for a viewer's chat record.
func (s *Store) UpdateChatTitle(ctx context.Context, viewerEmployeeID, employeeID int64, peerType domain.PeerType, peerID int64, title string) error {
	const q = `
		UPDATE client_chats
		SET title = $1, updated_at = NOW()
		WHERE viewer_employee_id = $2
			AND employee_id = $3
			AND peer_type = $4
			AND peer_id = $5
	`
	if _, err := s.pool.Exec(ctx, q, title, viewerEmployeeID, employeeID, peerType, peerID); err != nil {
		return fmt.Errorf("update chat title (employee=%d, peer_type=%s, peer=%d): %w", employeeID, peerType, peerID, err)
	}
	return nil
}

// RecordDigestRun stores the outcome and counters for a completed digest run.
func (s *Store) RecordDigestRun(ctx context.Context, run domain.DigestRun) error {
	const q = `
		INSERT INTO digest_runs (
			employee_id, folder_name, chats_checked, chats_with_new_msgs, status, error_message
		)
		VALUES ($1, $2, $3, $4, $5, $6)
	`

	_, err := s.pool.Exec(
		ctx,
		q,
		run.EmployeeID,
		run.FolderName,
		run.ChatsChecked,
		run.ChatsWithNewMsgs,
		string(run.Status),
		run.ErrorMessage,
	)
	if err != nil {
		return fmt.Errorf("record digest run: %w", err)
	}
	return nil
}

// ListWaitingUsChats finds recent chats that are waiting for an employee reply.
func (s *Store) ListWaitingUsChats(ctx context.Context, since time.Time, employeeIDs []int64, viewerID int64) ([]domain.WaitingUsChat, error) {
	const q = `
		SELECT DISTINCT ON (c.employee_id, c.peer_type, c.peer_id)
			e.full_name,
			c.title,
			COALESCE(c.waiting_since_at, c.last_activity_at),
			c.last_summary
		FROM client_chats c
		JOIN employees e ON e.id = c.employee_id
		WHERE c.stage = 'waiting_us'
			AND e.is_active = TRUE
			AND COALESCE(c.waiting_since_at, c.last_activity_at) >= $1
			AND (cardinality($2::bigint[]) = 0 OR c.employee_id = ANY($2::bigint[]))
			AND c.viewer_employee_id = $3
		ORDER BY c.employee_id, c.peer_type, c.peer_id, c.updated_at DESC
	`

	rows, err := s.pool.Query(ctx, q, since, employeeIDs, viewerID)
	if err != nil {
		return nil, fmt.Errorf("list waiting-us chats: %w", err)
	}
	defer rows.Close()

	var chats []domain.WaitingUsChat
	for rows.Next() {
		var chat domain.WaitingUsChat
		var waitingSince *time.Time
		if err := rows.Scan(
			&chat.EmployeeName,
			&chat.ChatTitle,
			&waitingSince,
			&chat.LastSummary,
		); err != nil {
			return nil, fmt.Errorf("scan waiting-us chat: %w", err)
		}
		if waitingSince == nil {
			continue
		}
		chat.WaitingSince = *waitingSince
		chats = append(chats, chat)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate waiting-us chats: %w", err)
	}
	return chats, nil
}

// ListActiveEmployees returns all active employees ordered by database ID.
func (s *Store) ListActiveEmployees(ctx context.Context) ([]domain.Employee, error) {
	const q = `
		SELECT id, full_name, role, telegram_chat_id, folder_name, session_path, is_active, created_at, updated_at
		FROM employees
		WHERE is_active = TRUE
		ORDER BY id ASC
	`

	rows, err := s.pool.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list active employees: %w", err)
	}
	defer rows.Close()

	var list []domain.Employee
	for rows.Next() {
		emp, err := scanEmployee(rows)
		if err != nil {
			return nil, fmt.Errorf("scan employee: %w", err)
		}
		list = append(list, emp)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate employees: %w", err)
	}
	return list, nil
}

// ListActiveNonManagers returns active employees whose role is employee.
func (s *Store) ListActiveNonManagers(ctx context.Context) ([]domain.Employee, error) {
	const q = `
		SELECT id, full_name, role, telegram_chat_id, folder_name, session_path, is_active, created_at, updated_at
		FROM employees
		WHERE is_active = TRUE AND role = 'employee'
		ORDER BY full_name ASC, id ASC
	`

	rows, err := s.pool.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list active non-managers: %w", err)
	}
	defer rows.Close()

	var list []domain.Employee
	for rows.Next() {
		emp, err := scanEmployee(rows)
		if err != nil {
			return nil, fmt.Errorf("scan non-manager employee: %w", err)
		}
		list = append(list, emp)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate non-manager employees: %w", err)
	}
	return list, nil
}

// GetActiveEmployeeByChatID finds an active employee by their Telegram chat ID.
func (s *Store) GetActiveEmployeeByChatID(ctx context.Context, chatID int64) (*domain.Employee, error) {
	const q = `
		SELECT id, full_name, role, telegram_chat_id, folder_name, session_path, is_active, created_at, updated_at
		FROM employees
		WHERE is_active = TRUE AND telegram_chat_id = $1
	`

	emp, err := scanEmployee(s.pool.QueryRow(ctx, q, chatID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get active employee by chat id %d: %w", chatID, err)
	}
	return &emp, nil
}

// ListManagers returns active managers with a registered Telegram chat ID.
func (s *Store) ListManagers(ctx context.Context) ([]domain.Employee, error) {
	const q = `
		SELECT id, full_name, role, telegram_chat_id, folder_name, session_path, is_active, created_at, updated_at
		FROM employees
		WHERE is_active = TRUE AND role = 'manager' AND telegram_chat_id IS NOT NULL
		ORDER BY id ASC
	`

	rows, err := s.pool.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list managers: %w", err)
	}
	defer rows.Close()

	var managers []domain.Employee
	for rows.Next() {
		emp, err := scanEmployee(rows)
		if err != nil {
			return nil, fmt.Errorf("scan manager: %w", err)
		}
		managers = append(managers, emp)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate managers: %w", err)
	}
	return managers, nil
}
