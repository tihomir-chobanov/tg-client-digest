-- migrations/000001_init_schema.up.sql
CREATE TABLE IF NOT EXISTS client_chats (
    peer_id BIGINT PRIMARY KEY,
    peer_type TEXT NOT NULL,
    title TEXT NOT NULL,
    last_msg_id INT NOT NULL DEFAULT 0,
    stage TEXT NOT NULL DEFAULT 'new',
    last_summary TEXT NOT NULL DEFAULT '',
    last_activity_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_client_chats_stage ON client_chats (stage);
CREATE INDEX IF NOT EXISTS idx_client_chats_last_activity ON client_chats (last_activity_at DESC);

CREATE TABLE IF NOT EXISTS digest_runs (
    id BIGSERIAL PRIMARY KEY,
    folder_name TEXT NOT NULL,
    chats_checked INT NOT NULL DEFAULT 0,
    chats_with_new_msgs INT NOT NULL DEFAULT 0,
    status TEXT NOT NULL,
    error_message TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);