-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- C-14.FR-7, C-43.FR-11. The hold survives the Page, the Destination and the replica that saw the answer.
CREATE TABLE telegram_chat_holds (
    org_id        bigint NOT NULL REFERENCES organizations (id),
    connection_id bigint NOT NULL REFERENCES connections (id) ON DELETE CASCADE,
    chat_id       text NOT NULL CHECK (chat_id <> ''),
    held_until    timestamptz NOT NULL, -- business clock
    limited_at    timestamptz NOT NULL, -- real clock
    -- Keep overlapping answers paired with their own deadlines. Only simultaneous
    -- answers for the same chat share a row, with the longer deadline.
    PRIMARY KEY (org_id, connection_id, chat_id, limited_at)
);
CREATE INDEX telegram_chat_holds_window ON telegram_chat_holds (org_id, connection_id, limited_at);
CREATE INDEX telegram_chat_holds_expiry ON telegram_chat_holds (org_id, limited_at);

COMMIT;
