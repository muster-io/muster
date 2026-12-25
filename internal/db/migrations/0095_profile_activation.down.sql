-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER missing_presentation ON alert_group_presentations;
DROP FUNCTION track_missing_presentation();
DROP TRIGGER profile_result_guard ON profile_template_projections;
DROP TRIGGER profile_result_guard ON profile_template_failures;
DROP TRIGGER profile_result_guard ON profile_template_results;

DROP TRIGGER message_profile_registration_history ON replicas;
DROP FUNCTION track_profile_registration();
DROP TRIGGER message_profile_drain ON replicas;
CREATE TRIGGER message_profile_drain AFTER DELETE OR UPDATE OF message_profile_phase ON replicas
    FOR EACH ROW WHEN (OLD.message_profile_phase = 0)
    EXECUTE FUNCTION remember_message_profile_replica();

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

ALTER TABLE message_profile_upgrade DROP COLUMN claim_revision, DROP COLUMN writer_since;

COMMIT;
