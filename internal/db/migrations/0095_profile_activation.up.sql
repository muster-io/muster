-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- The old drain could miss the removal of a support-1 replica. Start a
-- fresh interval for every installed Organization, even one first created
-- by that release. Only future rows get the default. No application clock
-- is available during migration.
ALTER TABLE message_profile_upgrade ADD COLUMN writer_since timestamptz,
    ADD COLUMN claim_revision bigint NOT NULL DEFAULT 0;
ALTER TABLE message_profile_upgrade ALTER COLUMN writer_since SET DEFAULT '-infinity';

CREATE OR REPLACE FUNCTION guard_message_profile_write() RETURNS trigger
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
    IF current_phase = 'active' THEN
        IF current_setting('muster.message_profile_writer', true) IS DISTINCT FROM '2' THEN
            RAISE EXCEPTION 'message profiles require a current writer'
                USING ERRCODE = '23514', CONSTRAINT = 'message_profile_writer_check';
        END IF;
    ELSIF TG_TABLE_NAME IN ('deliveries', 'thread_replies') THEN
        -- Resolve and removal can retain the lease of an outstanding
        -- Publication on a row that the pending indexes no longer cover.
        -- Only this exceptional case needs a revision during backfill.
        IF (TG_OP <> 'INSERT' AND OLD.lease_until IS NOT NULL
                AND OLD.state <> 'pending' AND (TG_TABLE_NAME = 'deliveries' OR OLD.state <> 'collecting'))
           OR (TG_OP <> 'DELETE' AND NEW.lease_until IS NOT NULL
                AND NEW.state <> 'pending' AND (TG_TABLE_NAME = 'deliveries' OR NEW.state <> 'collecting')) THEN
            UPDATE message_profile_upgrade SET claim_revision = claim_revision + 1 WHERE org_id = tenant;
        END IF;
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

DROP TRIGGER message_profile_drain ON replicas;
CREATE TRIGGER message_profile_drain AFTER DELETE OR UPDATE OF message_profile_phase ON replicas
    FOR EACH ROW WHEN (OLD.message_profile_phase < 2)
    EXECUTE FUNCTION remember_message_profile_replica();

-- Insert and update already take KEY SHARE in guard_message_profile_replica.
-- Order removal of a supporting lease owner with the same phase lock.
CREATE FUNCTION track_profile_registration() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        PERFORM u.org_id FROM organizations o
        JOIN message_profile_upgrade u ON u.org_id = o.id
        ORDER BY o.id FOR KEY SHARE OF u;
    ELSIF NEW.message_profile_phase >= 2 THEN
        UPDATE message_profile_upgrade u SET writer_since = NEW.refreshed_at
        FROM organizations o
        WHERE u.org_id = o.id AND u.writer_since IS NULL AND u.phase = 'backfill';
    END IF;
    RETURN NULL;
END;
$$;
CREATE TRIGGER message_profile_registration_history AFTER INSERT OR UPDATE OF refreshed_at OR DELETE ON replicas
    FOR EACH ROW EXECUTE FUNCTION track_profile_registration();

-- The previous reader never applies these results in production. A stale
-- worker must not claim or discard them after the switch, even if it would
-- not have had to update the Route's projected warning.
CREATE TRIGGER profile_result_guard BEFORE INSERT OR UPDATE OR DELETE ON profile_template_results
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();
CREATE TRIGGER profile_result_guard BEFORE INSERT OR UPDATE OR DELETE ON profile_template_failures
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();
CREATE TRIGGER profile_result_guard BEFORE INSERT OR UPDATE OR DELETE ON profile_template_projections
    FOR EACH ROW EXECUTE FUNCTION guard_message_profile_write();

-- The only normal deletion is the retention cascade. The summary is then
-- already gone. Requeue any other gap during preparation so the final
-- check need only consult the dirty rows under the exclusive phase lock.
CREATE FUNCTION track_missing_presentation() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    current_phase text;
BEGIN
    IF NOT EXISTS (SELECT FROM alert_groups g
                   WHERE g.org_id = OLD.org_id AND g.id = OLD.alert_group_id) THEN
        RETURN NULL;
    END IF;
    SELECT phase INTO STRICT current_phase FROM message_profile_upgrade
    WHERE org_id = OLD.org_id FOR KEY SHARE;
    IF current_phase = 'active' THEN
        RAISE EXCEPTION 'cannot remove the presentation of a retained Alert Group'
            USING ERRCODE = '23514', CONSTRAINT = 'presentation_retention_check';
    END IF;
    INSERT INTO message_profile_dirty (org_id, source, source_id)
    VALUES (OLD.org_id, 'group', OLD.alert_group_id)
    ON CONFLICT (org_id, source, source_id) DO UPDATE
        SET revision = message_profile_dirty.revision + 1, after_group_id = 0;
    RETURN NULL;
END;
$$;
CREATE TRIGGER missing_presentation AFTER DELETE ON alert_group_presentations
    FOR EACH ROW EXECUTE FUNCTION track_missing_presentation();

COMMIT;
