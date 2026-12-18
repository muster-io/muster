-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- A replica can finish a Command after removing its record, or after its last refresh expires.
-- An earlier version knows nothing about attachments. Do not let it change just one side.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- Following updates the main Alert Group and its attached Alert Groups in the same transaction,
-- one at a time. Check their final rows, not the intermediate values in the trigger queue.
-- SaveGroup already holds the row lock that serializes changes to either side with Attach and Detach.
CREATE FUNCTION check_attachment_state() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM alert_groups a
        JOIN alert_groups m ON m.org_id = a.org_id AND m.id = a.attached_to_id
        WHERE a.org_id = NEW.org_id AND a.attached_to_id IS NOT NULL
          AND (a.attached_to_id = NEW.id OR a.id = NEW.id)
          AND (m.status = 'resolved'
               OR (a.status, a.owner_user_id, a.snooze_until, a.snooze_no_end)
                  IS DISTINCT FROM (m.status, m.owner_user_id, m.snooze_until, m.snooze_no_end))
    ) THEN
        RAISE EXCEPTION 'an attached alert group must follow its main alert group'
            USING ERRCODE = '23514', CONSTRAINT = 'alert_groups_attachment_state_check';
    END IF;
    RETURN NULL;
END;
$$;

CREATE CONSTRAINT TRIGGER alert_groups_attachment_state_check
    AFTER UPDATE OF status, owner_user_id, snooze_until, snooze_no_end, attached_to_id ON alert_groups
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW
    WHEN (OLD.status IS DISTINCT FROM NEW.status
          OR OLD.owner_user_id IS DISTINCT FROM NEW.owner_user_id
          OR OLD.snooze_until IS DISTINCT FROM NEW.snooze_until
          OR OLD.snooze_no_end IS DISTINCT FROM NEW.snooze_no_end
          OR OLD.attached_to_id IS DISTINCT FROM NEW.attached_to_id)
    EXECUTE FUNCTION check_attachment_state();

COMMIT;
