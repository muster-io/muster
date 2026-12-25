-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- Support 0 is the preceding binary. Support 1 can prepare presentations.
-- Publishing the active phase requires a later reader and writer (support 2).
ALTER TABLE replicas ADD COLUMN message_profile_phase integer NOT NULL DEFAULT 0;
CREATE TABLE message_profile_drain (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    registered boolean NOT NULL DEFAULT false,
    refreshed_at timestamptz NOT NULL
);

CREATE TABLE message_profile_upgrade (
    org_id bigint PRIMARY KEY REFERENCES organizations (id) ON DELETE CASCADE,
    -- Even with zero summaries an earlier replica may be creating its first one.
    preexisting boolean NOT NULL DEFAULT false,
    phase text NOT NULL DEFAULT 'backfill' CHECK (phase IN ('backfill', 'active')),
    -- A phase change must conflict with KEY SHARE, even on an ordinary UPDATE.
    UNIQUE (org_id, phase)
);

-- One resumable sweep per changed source. Restart only its cursor when another
-- writer commits. There is no scan of Alert Groups in a configuration write.
CREATE TABLE message_profile_dirty (
    org_id bigint NOT NULL REFERENCES message_profile_upgrade (org_id) ON DELETE CASCADE,
    source text NOT NULL CHECK (source IN ('organization', 'route', 'group')),
    source_id bigint NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    after_group_id bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (org_id, source, source_id)
);

-- Retention of the summary is the only cascade. No reference to live profiles,
-- history, Routes, Destinations or Link rules can invalidate a saved document.
CREATE TABLE alert_group_presentations (
    org_id bigint NOT NULL REFERENCES organizations (id),
    alert_group_id bigint NOT NULL REFERENCES alert_groups (id) ON DELETE CASCADE,
    legacy boolean NOT NULL,
    route_id bigint NOT NULL,
    route_revision bigint NOT NULL,
    organization_revision bigint NOT NULL,
    profile_id text NOT NULL,
    profile_revision bigint NOT NULL,
    content_revision bigint NOT NULL,
    format_version bigint NOT NULL,
    document jsonb NOT NULL CHECK (jsonb_typeof(document) = 'object'
        AND document ? 'channels' AND document -> 'channels' ?& ARRAY['mattermost','telegram','slack','bridge']),
    PRIMARY KEY (org_id, alert_group_id)
);
CREATE INDEX alert_group_presentations_retention ON alert_group_presentations (alert_group_id);

CREATE FUNCTION guard_message_profile_write() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    tenant bigint;
    current_phase text;
BEGIN
    IF TG_TABLE_NAME = 'organizations' THEN
        tenant := OLD.id;
    ELSIF TG_OP = 'DELETE' THEN
        tenant := OLD.org_id;
    ELSE
        tenant := NEW.org_id;
    END IF;
    -- Never infer completion from a disappearing registration. The lock
    -- survives to transaction end. A first write after a switch sees the
    -- committed phase even if its statement started before the switch.
    SELECT phase INTO STRICT current_phase FROM message_profile_upgrade
    WHERE org_id = tenant FOR KEY SHARE;
    IF current_phase = 'active' AND current_setting('muster.message_profile_writer', true) IS DISTINCT FROM '2' THEN
        RAISE EXCEPTION 'message profiles require a current writer'
            USING ERRCODE = '23514', CONSTRAINT = 'message_profile_writer_check';
    END IF;
    IF TG_TABLE_NAME = 'alert_group_presentations' THEN
        IF NOT EXISTS (SELECT FROM alert_groups g WHERE g.org_id = tenant AND g.id = NEW.alert_group_id) THEN
            RAISE EXCEPTION 'presentation outside Alert Group scope'
                USING ERRCODE = '23503', CONSTRAINT = 'presentation_group_scope';
        END IF;
    END IF;
    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END;
$$;

CREATE FUNCTION track_message_profile_source() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    tenant bigint;
    kind text := 'organization';
    target bigint;
BEGIN
    IF TG_TABLE_NAME = 'organizations' THEN
        tenant := NEW.id;
        IF TG_OP = 'INSERT' THEN
            INSERT INTO message_profile_upgrade (org_id) VALUES (tenant);
            RETURN NULL;
        END IF;
    ELSIF TG_OP = 'DELETE' THEN
        tenant := OLD.org_id;
    ELSE
        tenant := NEW.org_id;
    END IF;
    IF NOT EXISTS (SELECT FROM message_profile_upgrade WHERE org_id = tenant AND phase = 'backfill') THEN
        RETURN NULL;
    END IF;
    IF TG_TABLE_NAME = 'alert_groups' THEN
        -- Include new writers too. A sweep for a concurrent source edit
        -- can finish while a provisional creation is still invisible.
        -- PresentationGroups skips documents that are already final.
        IF TG_OP = 'UPDATE' AND OLD.route_id = NEW.route_id THEN RETURN NULL; END IF;
        kind := 'group';
        target := NEW.id;
    ELSIF TG_TABLE_NAME = 'routes' THEN
        kind := 'route';
        target := CASE WHEN TG_OP = 'DELETE' THEN OLD.id ELSE NEW.id END;
    ELSE
        target := tenant;
    END IF;
    INSERT INTO message_profile_dirty (org_id, source, source_id) VALUES (tenant, kind, target)
    ON CONFLICT (org_id, source, source_id) DO UPDATE
        SET revision = message_profile_dirty.revision + 1, after_group_id = 0;
    RETURN NULL;
END;
$$;

CREATE TRIGGER message_profile_guard BEFORE UPDATE OR DELETE ON organizations
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();
CREATE TRIGGER message_profile_track AFTER INSERT OR UPDATE OF
    time_zone, workday_start, week_start, severity_label, team_label, instance_labels, message_status_styles,
    message_label_exclusions, default_message_profile_id ON organizations
    FOR EACH ROW EXECUTE FUNCTION track_message_profile_source();

-- Only transition metadata for existing installations. No product defaults
-- or presentations are created by the migration.
INSERT INTO message_profile_upgrade (org_id, preexisting) SELECT id, true FROM organizations;
INSERT INTO message_profile_dirty (org_id, source, source_id) SELECT id, 'organization', id FROM organizations;

CREATE TRIGGER message_profile_guard BEFORE INSERT OR UPDATE OR DELETE ON alert_groups
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();
CREATE TRIGGER message_profile_track AFTER INSERT OR UPDATE OF route_id ON alert_groups
    FOR EACH ROW EXECUTE FUNCTION track_message_profile_source();
CREATE TRIGGER message_profile_guard BEFORE INSERT OR UPDATE ON alert_group_presentations
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();
CREATE TRIGGER message_profile_guard BEFORE INSERT OR UPDATE OR DELETE ON routes
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();
CREATE TRIGGER message_profile_track AFTER INSERT OR UPDATE OF
    deleted_at, message_labels, message_layout, language, snooze_durations_seconds, group_key, template_root_message,
    template_line, template_ack_timeout_notice, message_profile_id, message_overrides OR DELETE ON routes
    FOR EACH ROW EXECUTE FUNCTION track_message_profile_source();
CREATE TRIGGER message_profile_guard BEFORE INSERT OR UPDATE OR DELETE ON message_profiles
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();
CREATE TRIGGER message_profile_track AFTER INSERT OR UPDATE OR DELETE ON message_profiles
    FOR EACH ROW EXECUTE FUNCTION track_message_profile_source();
CREATE TRIGGER message_profile_guard BEFORE INSERT OR UPDATE OR DELETE ON link_rules
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();
CREATE TRIGGER message_profile_track AFTER INSERT OR UPDATE OR DELETE ON link_rules
    FOR EACH ROW EXECUTE FUNCTION track_message_profile_source();

-- Include changes of Desired state and release or renewal of a claim, not just
-- the initial claim. No trigger enqueues delivery or rewrites an old payload.
CREATE TRIGGER message_profile_guard BEFORE INSERT OR UPDATE OR DELETE ON deliveries
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();
CREATE TRIGGER message_profile_guard BEFORE INSERT OR UPDATE OR DELETE ON thread_replies
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();
CREATE TRIGGER message_profile_guard BEFORE INSERT OR UPDATE OR DELETE ON open_group_updates
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();
CREATE TRIGGER message_profile_guard BEFORE INSERT OR UPDATE OR DELETE ON timers
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();
CREATE TRIGGER message_profile_guard BEFORE INSERT OR UPDATE OR DELETE ON ingest_claims
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();

CREATE FUNCTION guard_message_profile_replica() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    current_phase text;
BEGIN
    FOR current_phase IN SELECT u.phase FROM organizations o
        JOIN message_profile_upgrade u ON u.org_id = o.id ORDER BY o.id FOR KEY SHARE OF u
    LOOP
        IF current_phase = 'active' AND NEW.message_profile_phase < 2 THEN
            RAISE EXCEPTION 'message profiles require a current replica'
                USING ERRCODE = '23514', CONSTRAINT = 'message_profile_replica_check';
        END IF;
    END LOOP;
    RETURN NEW;
END;
$$;
CREATE TRIGGER message_profile_registration BEFORE INSERT OR UPDATE ON replicas
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_replica();

CREATE FUNCTION remember_message_profile_replica() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO message_profile_drain (refreshed_at) VALUES (OLD.refreshed_at)
    ON CONFLICT (singleton) DO UPDATE SET refreshed_at = EXCLUDED.refreshed_at
    WHERE message_profile_drain.refreshed_at < EXCLUDED.refreshed_at;
    RETURN NULL;
END;
$$;
CREATE TRIGGER message_profile_drain AFTER DELETE OR UPDATE OF message_profile_phase ON replicas
    FOR EACH ROW WHEN (OLD.message_profile_phase = 0)
    EXECUTE FUNCTION remember_message_profile_replica();

COMMIT;
