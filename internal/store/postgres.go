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

func New(ctx context.Context, connString string) (*Store, error) {
	pool, err := pgxpool.New(ctx, connString)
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

// GetChatState loads the persisted state for a chat peer, or returns nil if not found yet.
func (s *Store) GetChatState(ctx context.Context, peerID int64) (*domain.ChatState, error) {
	query := `
	SELECT peer_id, peer_type, title, last_msg_id, stage, last_summary, last_activity_at, updated_at
	FROM client_chats
	WHERE peer_id = $1`

	var (
		peerType   string
		stage      string
		lastActive *time.Time
		updatedAt  time.Time
		st         domain.ChatState
	)

	err := s.pool.QueryRow(ctx, query, peerID).Scan(
		&st.PeerID,
		&peerType,
		&st.Title,
		&st.LastMsgID,
		&stage,
		&st.LastSummary,
		&lastActive,
		&updatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get chat state for peer %d: %w", peerID, err)
	}

	st.PeerType = domain.PeerType(peerType)
	st.Stage = domain.Stage(stage)
	st.LastActivityAt = lastActive
	st.UpdatedAt = updatedAt

	return &st, nil
}

// UpsertChatState inserts or updates chat state while advancing last_msg_id monotonically.
func (s *Store) UpsertChatState(ctx context.Context, state domain.ChatState) error {
	query := `
	INSERT INTO client_chats (
		peer_id, peer_type, title, last_msg_id, stage, last_summary, last_activity_at, updated_at
	)
	VALUES ($1, $2, $3, $4, $5, $6, $7, NOW())
	ON CONFLICT (peer_id) DO UPDATE SET
		peer_type = EXCLUDED.peer_type,
		title = EXCLUDED.title,
		last_msg_id = GREATEST(client_chats.last_msg_id, EXCLUDED.last_msg_id),
		stage = CASE WHEN EXCLUDED.stage <> '' THEN EXCLUDED.stage ELSE client_chats.stage END,
		last_summary = CASE WHEN EXCLUDED.last_summary <> '' THEN EXCLUDED.last_summary ELSE client_chats.last_summary END,
		last_activity_at = COALESCE(EXCLUDED.last_activity_at, client_chats.last_activity_at),
		updated_at = NOW()`

	_, err := s.pool.Exec(
		ctx,
		query,
		state.PeerID,
		string(state.PeerType),
		state.Title,
		state.LastMsgID,
		string(state.Stage),
		state.LastSummary,
		state.LastActivityAt,
	)
	if err != nil {
		return fmt.Errorf("upsert chat state for peer %d: %w", state.PeerID, err)
	}
	return nil
}

// RecordDigestRun persists summary metrics for a single digest execution.
func (s *Store) RecordDigestRun(ctx context.Context, run domain.DigestRun) error {
	query := `
	INSERT INTO digest_runs (
		folder_name, chats_checked, chats_with_new_msgs, status, error_message
	)
	VALUES ($1, $2, $3, $4, $5)`

	_, err := s.pool.Exec(
		ctx,
		query,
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