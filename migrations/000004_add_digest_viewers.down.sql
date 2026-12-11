DROP INDEX IF EXISTS idx_client_chats_viewer_source;

ALTER TABLE client_chats DROP CONSTRAINT IF EXISTS fk_client_chats_viewer;
ALTER TABLE client_chats DROP CONSTRAINT IF EXISTS client_chats_pkey;
ALTER TABLE client_chats
    ADD CONSTRAINT client_chats_pkey PRIMARY KEY (employee_id, peer_id);
ALTER TABLE client_chats DROP COLUMN IF EXISTS viewer_employee_id;
