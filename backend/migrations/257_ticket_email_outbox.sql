SET LOCAL lock_timeout = '5s';

-- Dedicated ticket email outbox (replaces the upstream settings-table reuse).
CREATE TABLE IF NOT EXISTS ticket_email_outbox (
    id BIGSERIAL PRIMARY KEY,
    ticket_id BIGINT NOT NULL REFERENCES support_tickets(id) ON DELETE CASCADE,
    message_id BIGINT NOT NULL REFERENCES support_ticket_messages(id) ON DELETE CASCADE,
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    locked_until TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT ticket_email_outbox_message_unique UNIQUE (message_id)
);

CREATE INDEX IF NOT EXISTS idx_ticket_email_outbox_due
    ON ticket_email_outbox (next_attempt_at, id)
    WHERE locked_until IS NULL;

CREATE INDEX IF NOT EXISTS idx_ticket_email_outbox_locked_until
    ON ticket_email_outbox (locked_until)
    WHERE locked_until IS NOT NULL;
