package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/tihomir-chobanov/tg-client-digest/internal/domain"
)

// IsActiveManager reports whether the Telegram chat belongs to an active manager.
func (s *Store) IsActiveManager(ctx context.Context, chatID int64) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM employees
			WHERE telegram_chat_id = $1 AND role = 'manager' AND is_active = TRUE
		)`, chatID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check manager: %w", err)
	}
	return ok, nil
}

// CreateInvite stores a new registration invite.
func (s *Store) CreateInvite(ctx context.Context, inv domain.Invite) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO employee_invites (token, full_name, folder_name, created_by, expires_at)
		VALUES ($1, $2, $3, $4, $5)`,
		inv.Token, inv.FullName, inv.FolderName, inv.CreatedBy, inv.ExpiresAt,
	)
	if err != nil {
		return fmt.Errorf("create invite: %w", err)
	}
	return nil
}

// GetValidInvite returns the invite, or nil when it does not exist, is expired or was already used.
func (s *Store) GetValidInvite(ctx context.Context, token string) (*domain.Invite, error) {
	var inv domain.Invite
	err := s.pool.QueryRow(ctx, `
		SELECT token, full_name, folder_name, created_by, expires_at
		FROM employee_invites
		WHERE token = $1 AND used_at IS NULL AND expires_at > NOW()`, token,
	).Scan(&inv.Token, &inv.FullName, &inv.FolderName, &inv.CreatedBy, &inv.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get invite: %w", err)
	}
	return &inv, nil
}

// CompleteRegistration atomically consumes the invite and creates (or re-activates) the employee.
func (s *Store) CompleteRegistration(ctx context.Context, token string, emp domain.Employee) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin registration tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE employee_invites SET used_at = NOW()
		WHERE token = $1 AND used_at IS NULL AND expires_at > NOW()`, token)
	if err != nil {
		return 0, fmt.Errorf("consume invite: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return 0, errors.New("invite is no longer valid")
	}

	var id int64
	err = tx.QueryRow(ctx, `
		INSERT INTO employees (full_name, role, telegram_chat_id, folder_name, session_path, is_active)
		VALUES ($1, 'employee', $2, $3, $4, TRUE)
		ON CONFLICT (telegram_chat_id) DO UPDATE SET
			full_name = EXCLUDED.full_name,
			folder_name = EXCLUDED.folder_name,
			session_path = EXCLUDED.session_path,
			is_active = TRUE,
			updated_at = NOW()
		RETURNING id`,
		emp.FullName, emp.TGChatID, emp.FolderName, emp.SessionPath,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("upsert employee: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit registration: %w", err)
	}
	return id, nil
}