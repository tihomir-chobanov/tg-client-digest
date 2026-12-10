CREATE TABLE IF NOT EXISTS employee_invites (
    token TEXT PRIMARY KEY,
    full_name TEXT NOT NULL,
    folder_name TEXT NOT NULL DEFAULT 'Clients',
    created_by BIGINT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_employee_invites_expires ON employee_invites (expires_at);