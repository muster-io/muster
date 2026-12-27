-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

-- Expand only. The editor gate, the C-44 writer and all existing queues
-- stay unchanged. No server can claim this work through a delivery scan.
BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

CREATE TABLE message_test_sessions (
    id                     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id                 bigint NOT NULL REFERENCES organizations (id),
    public_id              text NOT NULL CHECK (public_id ~ '^MS[0-9A-HJKMNP-TV-Z]{12}$'),
    actor_kind             text NOT NULL CHECK (actor_kind IN ('user', 'service_account')),
    actor_id               bigint NOT NULL CHECK (actor_id > 0),
    editor_id              text NOT NULL CHECK (editor_id ~ '^[a-zA-Z0-9_-]{1,128}$'),
    destination_id         bigint NOT NULL REFERENCES destinations (id),
    destination_public_id  text NOT NULL CHECK (destination_public_id ~ '^DS[0-9A-HJKMNP-TV-Z]{12}$'),
    destination_version    bigint NOT NULL CHECK (destination_version > 0),
    connection_id          bigint NOT NULL REFERENCES connections (id),
    connection_version     bigint NOT NULL CHECK (connection_version > 0),
    channel                text NOT NULL CHECK (channel IN ('mattermost', 'telegram', 'slack', 'bridge')),
    team_id                text NOT NULL,
    chat_id                text NOT NULL CHECK (chat_id <> ''),
    discussion_chat_id     text NOT NULL,
    binding_key_id         text NOT NULL CHECK (binding_key_id <> ''),
    binding_digest         bytea NOT NULL CHECK (octet_length(binding_digest) = 32),
    source_access          jsonb NOT NULL CHECK (jsonb_typeof(source_access) = 'object'),
    root_generation        bigint NOT NULL DEFAULT 0 CHECK (root_generation >= 0),
    root_revision          bigint NOT NULL DEFAULT 0 CHECK (root_revision >= root_generation),
    created_at             timestamptz NOT NULL,
    last_activity_at       timestamptz NOT NULL CHECK (last_activity_at >= created_at),
    CHECK ((channel IN ('mattermost', 'slack')) = (team_id <> '')),
    CHECK ((channel = 'telegram') = (discussion_chat_id <> '') AND discussion_chat_id <> chat_id),
    CHECK (root_generation > 0 OR root_revision = 0),
    UNIQUE (org_id, public_id),
    UNIQUE (org_id, id)
);
CREATE INDEX message_test_sessions_idle_idx ON message_test_sessions (org_id, last_activity_at, id);

-- The two immutable chats live on the session. Each known address selects
-- one of them. A Telegram copy gets its own row only after association.
-- Keep the original Thread reference on replies, even after a new root.
CREATE TABLE message_test_posts (
    id                   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id               bigint NOT NULL REFERENCES organizations (id),
    session_id           bigint NOT NULL,
    root_generation      bigint NOT NULL CHECK (root_generation > 0),
    slot                 text NOT NULL CHECK (slot IN (
        'root', 'discussion_copy', 'alerts_added', 'alert_replaced', 'ack_timeout', 'unacknowledged',
        'notices_missed', 'maintenance_ended', 'reminder', 'attached', 'detached', 'reopened', 'takeover',
        'snooze_ended', 'urgency_raised', 'resolved', 'unclaimed', 'auto_unacknowledged', 'paged', 'republication')),
    revision             bigint NOT NULL CHECK (revision > 0),
    is_current           boolean NOT NULL,
    in_discussion        boolean NOT NULL,
    message_id           text NOT NULL CHECK (char_length(message_id) BETWEEN 1 AND 512),
    thread_ref           text,
    published_at         timestamptz NOT NULL,
    removal_state        text NOT NULL DEFAULT 'pending' CHECK (removal_state IN (
        'pending', 'removed', 'absent', 'removed_or_absent', 'unsupported', 'inaccessible', 'unknown', 'retryable')),
    removal_checked_at   timestamptz,
    CHECK ((removal_state = 'pending') = (removal_checked_at IS NULL)),
    CHECK (slot <> 'root' OR NOT in_discussion),
    CHECK (slot <> 'discussion_copy' OR in_discussion),
    FOREIGN KEY (org_id, session_id) REFERENCES message_test_sessions (org_id, id) ON DELETE CASCADE,
    UNIQUE (org_id, session_id, id),
    UNIQUE (org_id, session_id, in_discussion, message_id)
);
CREATE UNIQUE INDEX message_test_posts_current_idx ON message_test_posts (org_id, session_id, slot)
    WHERE is_current;
CREATE UNIQUE INDEX message_test_posts_root_idx ON message_test_posts (org_id, session_id, root_generation, slot)
    WHERE slot IN ('root', 'discussion_copy');

-- The actor and original target are fixed by the parent session. Keep a
-- request digest for key reuse and a separate digest for confirmation of
-- the very same content with a different intent and key. No draft is saved.
CREATE TABLE message_test_operations (
    id                      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id                  bigint NOT NULL REFERENCES organizations (id),
    session_id              bigint NOT NULL,
    public_id               text NOT NULL CHECK (public_id ~ '^MT[0-9A-HJKMNP-TV-Z]{12}$'),
    operation_key           text NOT NULL CHECK (operation_key ~ '^[a-zA-Z0-9_-]{1,128}$'),
    request_digest          bytea NOT NULL CHECK (octet_length(request_digest) = 32),
    content_digest          bytea NOT NULL CHECK (octet_length(content_digest) = 32),
    -- The actor, token metadata, Transport and source address at acceptance.
    -- Recovery needs no current credential and stores no token value.
    audit_context           jsonb NOT NULL CHECK (jsonb_typeof(audit_context) = 'object'),
    source_access           jsonb NOT NULL CHECK (jsonb_typeof(source_access) = 'object'),
    intent                  text NOT NULL CHECK (intent IN ('create', 'update', 'replace', 'remove')),
    slot                    text NOT NULL CHECK (slot IN (
        'root', 'discussion_copy', 'alerts_added', 'alert_replaced', 'ack_timeout', 'unacknowledged',
        'notices_missed', 'maintenance_ended', 'reminder', 'attached', 'detached', 'reopened', 'takeover',
        'snooze_ended', 'urgency_raised', 'resolved', 'unclaimed', 'auto_unacknowledged', 'paged', 'republication')),
    root_generation         bigint NOT NULL CHECK (root_generation >= 0),
    slot_revision           bigint NOT NULL CHECK (slot_revision >= 0),
    replaces_operation_id   bigint,
    post_id                 bigint,
    state                   text NOT NULL DEFAULT 'accepted'
        CHECK (state IN ('accepted', 'started', 'succeeded', 'failed', 'unknown')),
    accepted_at             timestamptz NOT NULL,
    started_at              timestamptz,
    started_by              text CHECK (started_by <> ''),
    claim_until             timestamptz,
    finished_at             timestamptz,
    reason                  text NOT NULL DEFAULT '' CHECK (reason IN (
        '', 'unsupported', 'edit_window_closed', 'gone', 'target_changed', 'access_denied',
        'unavailable', 'rate_limited', 'refused', 'outcome_unknown')),
    CHECK (slot = 'root' OR root_generation > 0),
    CHECK (slot <> 'discussion_copy' OR intent = 'remove'),
    CHECK (intent <> 'create' OR slot_revision = 0),
    CHECK (intent NOT IN ('update', 'remove') OR (slot_revision > 0 AND post_id IS NOT NULL)),
    CHECK ((intent = 'replace') = (replaces_operation_id IS NOT NULL)),
    CHECK (replaces_operation_id < id),
    CHECK (num_nonnulls(started_at, started_by, claim_until) IN (0, 3)),
    CHECK (state = 'failed' OR (state = 'accepted') = (started_at IS NULL)),
    CHECK ((state IN ('accepted', 'started')) = (finished_at IS NULL)),
    CHECK ((state IN ('failed', 'unknown')) = (reason <> '')),
    CHECK ((state = 'unknown') = (reason = 'outcome_unknown')),
    CHECK (state <> 'succeeded' OR post_id IS NOT NULL),
    FOREIGN KEY (org_id, session_id) REFERENCES message_test_sessions (org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, session_id, post_id) REFERENCES message_test_posts (org_id, session_id, id),
    UNIQUE (org_id, public_id),
    UNIQUE (org_id, session_id, id),
    UNIQUE (org_id, session_id, operation_key),
    UNIQUE (org_id, session_id, replaces_operation_id),
    FOREIGN KEY (org_id, session_id, replaces_operation_id) REFERENCES message_test_operations (org_id, session_id, id)
);
CREATE UNIQUE INDEX message_test_operations_pending_idx ON message_test_operations (org_id, session_id, slot)
    WHERE state IN ('accepted', 'started');
CREATE INDEX message_test_operations_slot_idx ON message_test_operations (org_id, session_id, slot, id DESC);
CREATE INDEX message_test_operations_post_idx ON message_test_operations (org_id, session_id, post_id)
    WHERE post_id IS NOT NULL;

COMMIT;
