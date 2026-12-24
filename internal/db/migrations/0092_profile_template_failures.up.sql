-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- The installed Route fields keep the oldest active cause. Their old check
-- and values stay readable throughout expansion. A pre-existing warning has
-- no known Alert Group or channel and is reconciled on the next live render.
CREATE SEQUENCE profile_template_attempt AS bigint;

-- A delivery only appends its outcomes. Do not couple its commit or group
-- retention to a worker holding this row. Missing pins retire their work.
CREATE TABLE profile_template_results (
    org_id bigint NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    attempt bigint NOT NULL CHECK (attempt > 0),
    alert_group_id bigint NOT NULL,
    route_id bigint NOT NULL,
    profile_id text NOT NULL,
    content_revision bigint NOT NULL,
    legacy boolean NOT NULL,
    revision bigint NOT NULL CHECK (revision >= 0),
    document_hash bytea NOT NULL CHECK (octet_length(document_hash) = 32),
    rendered_at timestamptz NOT NULL,
    outcomes jsonb NOT NULL CHECK (jsonb_typeof(outcomes) = 'array'),
    PRIMARY KEY (org_id, attempt)
);
CREATE INDEX profile_template_result_order ON profile_template_results (org_id, alert_group_id, attempt);

-- A successful attempt also fences delayed results for the same part. The
-- base identity and overlay revision advance in place for unchanged parts.
CREATE TABLE profile_template_failures (
    org_id bigint NOT NULL,
    alert_group_id bigint NOT NULL,
    route_id bigint NOT NULL,
    profile_id text NOT NULL,
    content_revision bigint NOT NULL,
    legacy boolean NOT NULL,
    revision bigint NOT NULL CHECK (revision >= 0),
    channel text NOT NULL CHECK (channel IN ('mattermost','telegram','slack','bridge')),
    block_id text NOT NULL,
    slot text NOT NULL CHECK (slot IN ('root_message','heading','summary','description','custom_text',
        'line','thread_line','ack_timeout_notice','profile')),
    source_hash bytea NOT NULL,
    attempt bigint NOT NULL CHECK (attempt > 0),
    since timestamptz,
    diagnostic text NOT NULL DEFAULT '',
    PRIMARY KEY (org_id, alert_group_id, channel, block_id, slot),
    FOREIGN KEY (org_id, alert_group_id)
        REFERENCES alert_group_presentations (org_id, alert_group_id) ON DELETE CASCADE,
    CHECK ((since IS NULL) = (diagnostic = ''))
);
CREATE INDEX profile_template_active ON profile_template_failures
    (org_id, route_id, since, alert_group_id, channel, block_id, slot) WHERE since IS NOT NULL;

COMMIT;
