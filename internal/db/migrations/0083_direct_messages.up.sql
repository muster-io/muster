-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Pages by direct message (C-43.FR-5, FR-8, FR-9, FR-17, FR-24). Earlier replicas
-- can still write every Page they know, including during validation.

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

CREATE TABLE direct_messages (
    id                            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id                        bigint NOT NULL REFERENCES organizations (id),
    public_id                     text NOT NULL CHECK (public_id ~ '^DM[0-9A-HJKMNP-TV-Z]{12}$'),
    page_id                       bigint NOT NULL UNIQUE REFERENCES pages (id) ON DELETE CASCADE,
    alert_group_id                bigint NOT NULL REFERENCES alert_groups (id) ON DELETE CASCADE,
    user_id                       bigint NOT NULL REFERENCES users (id),
    account_link_id               bigint REFERENCES account_links (id) ON DELETE SET NULL,
    connection_id                 bigint NOT NULL REFERENCES connections (id),
    escalation_run_id             bigint REFERENCES escalation_runs (id) ON DELETE SET NULL,
    notification_rule_run_id      bigint REFERENCES notification_rule_runs (id) ON DELETE SET NULL,
    critical                      boolean NOT NULL,
    state                         text NOT NULL CHECK (state IN ('waiting', 'sending', 'sent', 'not_delivered', 'dropped')),
    reason                        text,
    ended_at                      timestamptz,
    chat_id                       text,
    message_id                    text,
    next_attempt_at               timestamptz NOT NULL,
    lease_until                   timestamptz,
    lease_owner                   text,
    attempts                      integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    first_failed_at               timestamptz,
    last_error_class              text,
    last_error                    text,
    created_at                    timestamptz NOT NULL,
    sent_at                       timestamptz,
    edit_state                    text NOT NULL DEFAULT 'none' CHECK (edit_state IN ('none', 'due', 'edited', 'failed')),
    edit_status                   text CHECK (edit_status IN ('acknowledged', 'snoozed', 'resolved')),
    edit_actor_user_id            bigint REFERENCES users (id),
    edit_actor_service_account_id bigint REFERENCES service_accounts (id),
    edit_at                       timestamptz,
    edit_until                    timestamptz,
    edit_next_attempt_at          timestamptz,
    edit_attempts                  integer NOT NULL DEFAULT 0 CHECK (edit_attempts >= 0),
    edit_first_failed_at          timestamptz,
    edit_error                     text,
    UNIQUE (org_id, public_id),
    CONSTRAINT direct_messages_reason_check CHECK (
        (state = 'not_delivered') = (reason IS NOT NULL) AND reason IN (
            'no_account_link', 'account_link_deleted', 'connection_deleted', 'direct_messages_disabled',
            'bot_blocked', 'account_unavailable', 'direct_messages_not_accepted',
            'direct_refused', 'direct_unknown', 'direct_budget_used')),
    CONSTRAINT direct_messages_ended_check CHECK (
        (state IN ('waiting', 'sending')) = (ended_at IS NULL)),
    CONSTRAINT direct_messages_sent_check CHECK (
        (state = 'sent') = (sent_at IS NOT NULL)
        AND (state = 'sent') = (chat_id IS NOT NULL)
        AND (state = 'sent') = (message_id IS NOT NULL)),
    CONSTRAINT direct_messages_lease_check CHECK (
        (lease_until IS NULL) = (lease_owner IS NULL) AND lease_owner <> ''
        AND (lease_until IS NULL OR state IN ('waiting', 'sending') OR edit_state = 'due')),
    -- Capture the first change during an attempt, before a successful send can make the edit due.
    -- An indefinite Snooze has no edit_until.
    CONSTRAINT direct_messages_edit_check CHECK (
        ((edit_status IS NULL AND edit_at IS NULL AND edit_actor_user_id IS NULL
            AND edit_actor_service_account_id IS NULL AND edit_until IS NULL AND edit_state = 'none')
         OR (edit_status IS NOT NULL AND edit_at IS NOT NULL
            AND (edit_actor_user_id IS NULL OR edit_actor_service_account_id IS NULL)
            AND (edit_until IS NULL OR edit_status = 'snoozed')
            AND ((edit_state = 'none' AND state IN ('waiting', 'sending') AND lease_until IS NOT NULL)
                 OR (edit_state <> 'none' AND state = 'sent'))))
        AND (edit_state = 'due') = (edit_next_attempt_at IS NOT NULL)
        AND (edit_state = 'failed') = (edit_error IS NOT NULL))
);

CREATE INDEX direct_messages_due_idx ON direct_messages (org_id, next_attempt_at)
    WHERE state IN ('waiting', 'sending');
CREATE INDEX direct_messages_edit_due_idx ON direct_messages (org_id, edit_next_attempt_at)
    WHERE edit_state = 'due';
CREATE INDEX direct_messages_person_idx ON direct_messages (org_id, connection_id, user_id, sent_at);
-- A claimant must first reclaim an expired lease. It installs a fresh owner per attempt.
CREATE UNIQUE INDEX direct_messages_lease_key ON direct_messages (org_id, connection_id, user_id)
    WHERE lease_until IS NOT NULL;
CREATE INDEX direct_messages_group_idx ON direct_messages (alert_group_id);
CREATE INDEX direct_messages_link_idx ON direct_messages (account_link_id) WHERE account_link_id IS NOT NULL;
CREATE INDEX direct_messages_run_idx ON direct_messages (escalation_run_id) WHERE escalation_run_id IS NOT NULL;
CREATE INDEX direct_messages_rule_run_idx ON direct_messages (notification_rule_run_id)
    WHERE notification_rule_run_id IS NOT NULL;

-- Like escalation_run_id on this partitioned table, an exact internal reference without a foreign key.
ALTER TABLE timeline_entries ADD COLUMN direct_page_id bigint;

ALTER TABLE pages
    ADD COLUMN direct_connection_id bigint,
    ADD CONSTRAINT pages_direct_connection_id_fkey FOREIGN KEY (direct_connection_id)
        REFERENCES connections (id) NOT VALID,
    ADD CONSTRAINT pages_direct_check CHECK ((kind = 'direct_message') = (direct_connection_id IS NOT NULL)) NOT VALID,
    ADD CONSTRAINT pages_kind_v2_check CHECK (kind IN ('mention', 'call', 'direct_message')) NOT VALID,
    ADD CONSTRAINT pages_reason_v3_check CHECK (reason IN (
        'no_root_message', 'no_account_link', 'not_delivered', 'call_refused', 'call_unknown', 'call_budget_used',
        'no_confirmed_contact', 'gateway_deleted', 'gateway_broken',
        'account_link_deleted', 'connection_deleted', 'direct_messages_disabled', 'bot_blocked', 'account_unavailable',
        'direct_messages_not_accepted', 'direct_refused', 'direct_unknown', 'direct_budget_used')) NOT VALID;
ALTER TABLE page_users
    ADD CONSTRAINT page_users_reason_v3_check CHECK (reason IN (
        'no_root_message', 'no_account_link', 'not_delivered', 'call_refused', 'call_unknown', 'call_budget_used',
        'no_confirmed_contact', 'gateway_deleted', 'gateway_broken',
        'account_link_deleted', 'connection_deleted', 'direct_messages_disabled', 'bot_blocked', 'account_unavailable',
        'direct_messages_not_accepted', 'direct_refused', 'direct_unknown', 'direct_budget_used')) NOT VALID;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';
ALTER TABLE pages VALIDATE CONSTRAINT pages_direct_connection_id_fkey;
ALTER TABLE pages VALIDATE CONSTRAINT pages_direct_check;
ALTER TABLE pages VALIDATE CONSTRAINT pages_kind_v2_check;
ALTER TABLE pages VALIDATE CONSTRAINT pages_reason_v3_check;
ALTER TABLE page_users VALIDATE CONSTRAINT page_users_reason_v3_check;
COMMIT;

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';
ALTER TABLE pages DROP CONSTRAINT pages_kind_check, DROP CONSTRAINT pages_reason_v2_check;
ALTER TABLE page_users DROP CONSTRAINT page_users_reason_v2_check;
COMMIT;
