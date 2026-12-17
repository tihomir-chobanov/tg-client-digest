ALTER TABLE client_chats
    DROP CONSTRAINT IF EXISTS client_chats_pkey;

ALTER TABLE client_chats
    ADD CONSTRAINT client_chats_pkey
    PRIMARY KEY (viewer_employee_id, employee_id, peer_type, peer_id);
