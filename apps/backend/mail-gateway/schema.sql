-- The outbox is the service's request interface: a requester inserts a row in
-- its own transaction, so a mail exists exactly when the change that asked for
-- it was committed.
CREATE SCHEMA IF NOT EXISTS mail;

CREATE TABLE IF NOT EXISTS mail.outbox (
    -- The idempotency key. It also becomes the Message-ID header, hence the
    -- restricted alphabet.
    message_id          text        PRIMARY KEY CHECK (message_id ~ '^[A-Za-z0-9._-]{1,128}$'),
    recipient           text        NOT NULL,
    template_id         text        NOT NULL,
    locale              text        NOT NULL DEFAULT 'en',
    -- May hold a live single-use link, so it is emptied once the mail is sent.
    data                jsonb       NOT NULL DEFAULT '{}',
    status              text        NOT NULL DEFAULT 'pending'
                        CHECK (status IN ('pending', 'sending', 'sent', 'failed', 'unknown')),
    attempts            integer     NOT NULL DEFAULT 0,
    next_attempt_at     timestamptz NOT NULL DEFAULT now(),
    deferred_until      timestamptz,
    claim_token         text,
    lease_until         timestamptz,
    last_error          text,
    provider_message_id text,
    -- The link's expiresInMinutes counts from here.
    created_at          timestamptz NOT NULL DEFAULT now(),
    sent_at             timestamptz
);

CREATE INDEX IF NOT EXISTS outbox_due ON mail.outbox (next_attempt_at, created_at) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS outbox_leases ON mail.outbox (lease_until) WHERE status = 'sending';
CREATE INDEX IF NOT EXISTS outbox_provider_message_id ON mail.outbox (provider_message_id);

CREATE TABLE IF NOT EXISTS mail.budget (
    period text    PRIMARY KEY,
    used   integer NOT NULL CHECK (used >= 0)
);
