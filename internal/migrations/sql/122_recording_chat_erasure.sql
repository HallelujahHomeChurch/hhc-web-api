-- Official church messages can outlive the operator's account. Erasure removes
-- the account and its client-generated idempotency key together.
ALTER TABLE hhc_web.recording_chat_message
 ALTER COLUMN account_id DROP NOT NULL,
 ALTER COLUMN client_message_id DROP NOT NULL,
 ADD CHECK ((account_id IS NOT NULL AND client_message_id IS NOT NULL) OR
            (author_kind = 'official' AND account_id IS NULL AND client_message_id IS NULL));
