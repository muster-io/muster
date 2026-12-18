-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- A removed Destination may still have pending events. Neither those events nor their
-- eventual deletion must make it a recipient again. Pairs already reached stay active.
ALTER TABLE webhook_reach ADD COLUMN active boolean NOT NULL DEFAULT true;

-- SaveGroup always writes event_seq, even when a Command such as Add Note leaves the
-- status unchanged. An earlier replica must not overwrite the linked Root message or
-- queue a new event with no attachment. Check under the same row lock as SaveGroup.
CREATE FUNCTION check_attachment_writer() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.attached_to_id IS NOT NULL OR OLD.resolved_with_id IS NOT NULL OR EXISTS (
        SELECT 1 FROM alert_groups a WHERE a.org_id = OLD.org_id AND a.attached_to_id = OLD.id
    ) THEN
        RAISE EXCEPTION 'this alert group requires a writer that supports attachments'
            USING ERRCODE = '23514', CONSTRAINT = 'alert_groups_attachment_writer_check';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER alert_groups_attachment_writer_check
    BEFORE UPDATE OF event_seq ON alert_groups
    FOR EACH ROW
    WHEN (current_setting('muster.attachment_writer', true) IS DISTINCT FROM 'on')
    EXECUTE FUNCTION check_attachment_writer();

COMMIT;
