ALTER TABLE client_chats
    ADD COLUMN IF NOT EXISTS viewer_employee_id BIGINT;

UPDATE client_chats
SET viewer_employee_id = employee_id
WHERE viewer_employee_id IS NULL;

ALTER TABLE client_chats
    ALTER COLUMN viewer_employee_id SET NOT NULL;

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
    ADD CONSTRAINT client_chats_pkey PRIMARY KEY (viewer_employee_id, employee_id, peer_id);

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'fk_client_chats_viewer'
          AND conrelid = 'client_chats'::regclass
    ) THEN
        ALTER TABLE client_chats
            ADD CONSTRAINT fk_client_chats_viewer
            FOREIGN KEY (viewer_employee_id) REFERENCES employees(id) ON DELETE CASCADE;
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_client_chats_viewer_source
    ON client_chats (viewer_employee_id, employee_id, peer_id);
