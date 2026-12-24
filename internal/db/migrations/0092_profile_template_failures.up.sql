-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- The installed Route fields keep the oldest active cause. Their old check
-- and values stay readable throughout expansion. A pre-existing warning has
-- no known Alert Group or channel and is reconciled on the next live render.
CREATE SEQUENCE profile_template_attempt AS bigint;

-- A null generation with an existing warning denotes generation zero.
-- Configuration writes leave this value and the Route's ETag independent.
ALTER TABLE routes ADD COLUMN template_error_generation bigint;

-- A warning installed by an earlier writer has no known group or slot.
-- Keep that warning intact while individual causes accumulate behind it.
CREATE TABLE profile_template_projections (
    org_id bigint NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    route_id bigint NOT NULL REFERENCES routes (id) ON DELETE CASCADE,
    PRIMARY KEY (org_id, route_id)
);

-- The preceding binary cannot maintain this marker. Remove it on a write
-- by either version. Only a newly installed profile projection marks its
-- own warning again, in a later statement of the same transaction.
CREATE FUNCTION forget_profile_template_projection() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM profile_template_projections
    WHERE org_id = NEW.org_id AND route_id = NEW.id;
    IF NEW.template_error_since IS NULL OR NEW.deleted_at IS NOT NULL THEN
        NEW.template_error_generation := NULL;
    ELSE
        NEW.template_error_generation := nextval('profile_template_attempt');
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER reset_profile_template_projection
    BEFORE UPDATE OF template_error, template_error_since, template_error_template, deleted_at ON routes
    FOR EACH ROW EXECUTE FUNCTION forget_profile_template_projection();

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
    observed_generation bigint CHECK (observed_generation >= 0),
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
