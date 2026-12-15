ALTER TABLE client_chats
    ADD COLUMN IF NOT EXISTS waiting_since_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_client_chats_waiting_us
    ON client_chats (stage, waiting_since_at DESC);
