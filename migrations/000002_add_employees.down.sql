DROP INDEX IF EXISTS idx_digest_runs_employee_created;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'fk_digest_runs_employee'
          AND conrelid = 'digest_runs'::regclass
    ) THEN
        ALTER TABLE digest_runs DROP CONSTRAINT fk_digest_runs_employee;
    END IF;
END $$;

ALTER TABLE digest_runs
    DROP COLUMN IF EXISTS employee_id;

DROP INDEX IF EXISTS idx_client_chats_employee_stage;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'fk_client_chats_employee'
          AND conrelid = 'client_chats'::regclass
    ) THEN
        ALTER TABLE client_chats DROP CONSTRAINT fk_client_chats_employee;
    END IF;
END $$;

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
    DROP COLUMN IF EXISTS employee_id;

ALTER TABLE client_chats
    ADD CONSTRAINT client_chats_pkey PRIMARY KEY (peer_id);

DROP INDEX IF EXISTS idx_employees_role_active;
DROP TABLE IF EXISTS employees;