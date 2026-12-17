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

func (s *Store) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
}

func (s *Store) GetChatState(ctx context.Context, viewerEmployeeID, employeeID, peerID int64) (*domain.ChatState, error) {
	const q = `
		SELECT viewer_employee_id, employee_id, peer_id, peer_type, title, last_msg_id, stage, last_summary, last_activity_at, waiting_since_at
		FROM client_chats
		WHERE viewer_employee_id = $1 AND employee_id = $2 AND peer_id = $3
	`

	var state domain.ChatState
	var stageStr string
	var lastActivity *time.Time
	var waitingSince *time.Time

	err := s.pool.QueryRow(ctx, q, viewerEmployeeID, employeeID, peerID).Scan(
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
		return nil, fmt.Errorf("get chat state (employee=%d, peer=%d): %w", employeeID, peerID, err)
	}

	state.Stage = domain.Stage(stageStr)
	state.LastActivityAt = lastActivity
	state.WaitingUsSince = waitingSince
	return &state, nil
}

func (s *Store) UpsertChatState(ctx context.Context, state domain.ChatState) error {
	const q = `
		INSERT INTO client_chats (
			viewer_employee_id, employee_id, peer_id, peer_type, title, last_msg_id, stage, last_summary, last_activity_at, waiting_since_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NOW())
		ON CONFLICT (viewer_employee_id, employee_id, peer_id) DO UPDATE SET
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
		return fmt.Errorf("upsert chat state (employee=%d, peer=%d): %w", state.EmployeeID, state.PeerID, err)
	}
	return nil
}

func (s *Store) UpdateChatTitle(ctx context.Context, viewerEmployeeID, employeeID, peerID int64, title string) error {
	const q = `
		UPDATE client_chats
		SET title = $1, updated_at = NOW()
		WHERE viewer_employee_id = $2
			AND employee_id = $3
			AND peer_id = $4
	`
	if _, err := s.pool.Exec(ctx, q, title, viewerEmployeeID, employeeID, peerID); err != nil {
		return fmt.Errorf("update chat title (employee=%d, peer=%d): %w", employeeID, peerID, err)
	}
	return nil
}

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

func (s *Store) ListWaitingUsChats(ctx context.Context, since time.Time, employeeIDs []int64, viewerID int64) ([]domain.WaitingUsChat, error) {
	const q = `
		SELECT DISTINCT ON (c.employee_id, c.peer_id)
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
		ORDER BY c.employee_id, c.peer_id, c.updated_at DESC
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
		var emp domain.Employee
		var roleStr string
		if err := rows.Scan(
			&emp.ID,
			&emp.FullName,
			&roleStr,
			&emp.TGChatID,
			&emp.FolderName,
			&emp.SessionPath,
			&emp.IsActive,
			&emp.CreatedAt,
			&emp.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan employee: %w", err)
		}
		emp.Role = domain.Role(roleStr)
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
		var emp domain.Employee
		var roleStr string
		if err := rows.Scan(
			&emp.ID,
			&emp.FullName,
			&roleStr,
			&emp.TGChatID,
			&emp.FolderName,
			&emp.SessionPath,
			&emp.IsActive,
			&emp.CreatedAt,
			&emp.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan non-manager employee: %w", err)
		}
		emp.Role = domain.Role(roleStr)
		list = append(list, emp)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate non-manager employees: %w", err)
	}
	return list, nil
}

func (s *Store) GetActiveEmployeeByChatID(ctx context.Context, chatID int64) (*domain.Employee, error) {
	const q = `
		SELECT id, full_name, role, telegram_chat_id, folder_name, session_path, is_active, created_at, updated_at
		FROM employees
		WHERE is_active = TRUE AND telegram_chat_id = $1
	`

	var emp domain.Employee
	var roleStr string
	err := s.pool.QueryRow(ctx, q, chatID).Scan(
		&emp.ID,
		&emp.FullName,
		&roleStr,
		&emp.TGChatID,
		&emp.FolderName,
		&emp.SessionPath,
		&emp.IsActive,
		&emp.CreatedAt,
		&emp.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get active employee by chat id %d: %w", chatID, err)
	}
	emp.Role = domain.Role(roleStr)
	return &emp, nil
}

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
		var emp domain.Employee
		var roleStr string
		if err := rows.Scan(
			&emp.ID,
			&emp.FullName,
			&roleStr,
			&emp.TGChatID,
			&emp.FolderName,
			&emp.SessionPath,
			&emp.IsActive,
			&emp.CreatedAt,
			&emp.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan manager: %w", err)
		}
		emp.Role = domain.Role(roleStr)
		managers = append(managers, emp)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate managers: %w", err)
	}
	return managers, nil
}
