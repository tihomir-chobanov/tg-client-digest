CREATE TABLE IF NOT EXISTS employees (
    id BIGSERIAL PRIMARY KEY,
    full_name TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'employee' CHECK (role IN ('employee', 'manager')),
    telegram_chat_id BIGINT UNIQUE,
    folder_name TEXT NOT NULL DEFAULT 'Clients',
    session_path TEXT NOT NULL,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_employees_role_active ON employees (role, is_active);

-- Creates a default manager employee if none exists
INSERT INTO employees (full_name, role, folder_name, session_path, is_active)
SELECT 'Default Manager', 'manager', 'Clients', 'session.json', TRUE
WHERE NOT EXISTS (SELECT 1 FROM employees);

-- Adds employee_id column to client_chats
ALTER TABLE client_chats
    ADD COLUMN IF NOT EXISTS employee_id BIGINT;

UPDATE client_chats
SET employee_id = (SELECT id FROM employees ORDER BY id ASC LIMIT 1)
WHERE employee_id IS NULL;

ALTER TABLE client_chats
    ALTER COLUMN employee_id SET NOT NULL;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'client_chats_pkey'
          AND conrelid = 'client_chats'::regclass
    ) THEN
        ALTER TABLE client_chats DROP CONSTRAINT client_chats_pkey;
    END IF;
END $$;

ALTER TABLE client_chats
    ADD CONSTRAINT client_chats_pkey PRIMARY KEY (employee_id, peer_id);

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'fk_client_chats_employee'
          AND conrelid = 'client_chats'::regclass
    ) THEN
        ALTER TABLE client_chats
            ADD CONSTRAINT fk_client_chats_employee
            FOREIGN KEY (employee_id) REFERENCES employees(id) ON DELETE CASCADE;
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_client_chats_employee_stage
    ON client_chats (employee_id, stage);

-- Adds employee_id column to digest_runs (nullable, for general/systematic run entries when needed)
ALTER TABLE digest_runs
    ADD COLUMN IF NOT EXISTS employee_id BIGINT;

UPDATE digest_runs
SET employee_id = (SELECT id FROM employees ORDER BY id ASC LIMIT 1)
WHERE employee_id IS NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'fk_digest_runs_employee'
          AND conrelid = 'digest_runs'::regclass
    ) THEN
        ALTER TABLE digest_runs
            ADD CONSTRAINT fk_digest_runs_employee
            FOREIGN KEY (employee_id) REFERENCES employees(id) ON DELETE SET NULL;
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_digest_runs_employee_created
    ON digest_runs (employee_id, created_at DESC);