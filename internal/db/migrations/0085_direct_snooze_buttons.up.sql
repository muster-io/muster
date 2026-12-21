-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- A signed Snooze names an index. Freeze the first keyboard across retries.
-- An earlier replica recording a send cannot confirm that it used these durations.
ALTER TABLE direct_messages
    ADD COLUMN snooze_button_seconds bigint[],
    ADD COLUMN snooze_buttons_confirmed boolean NOT NULL DEFAULT false;

-- During an upgrade a new dispatcher can record the first change while
-- an earlier sender is in HTTP. That sender releases the lease without
-- touching the provisional edit. Complete just that old settlement here.
CREATE FUNCTION settle_earlier_direct_send() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.state = 'sent' AND NEW.account_link_id IS NOT NULL THEN
        NEW.edit_state := 'due';
        NEW.edit_next_attempt_at := NEW.sent_at;
        -- A replica that saw the provisional change may already be asleep.
        PERFORM pg_notify('muster_delivery', '');
    ELSE
        NEW.edit_status := NULL;
        NEW.edit_actor_user_id := NULL;
        NEW.edit_actor_service_account_id := NULL;
        NEW.edit_at := NULL;
        NEW.edit_until := NULL;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER direct_messages_settle_earlier_send
    BEFORE UPDATE OF state, lease_owner ON direct_messages
    FOR EACH ROW WHEN (OLD.state = 'sending' AND OLD.lease_owner IS NOT NULL
        AND OLD.edit_state = 'none' AND OLD.edit_status IS NOT NULL
        AND NEW.state IN ('sent', 'not_delivered', 'dropped', 'waiting')
        AND NEW.lease_owner IS NULL AND NEW.lease_until IS NULL
        AND NEW.edit_state = 'none' AND NEW.edit_status = OLD.edit_status
        AND NEW.edit_at = OLD.edit_at AND NEW.edit_until IS NOT DISTINCT FROM OLD.edit_until
        AND NEW.edit_actor_user_id IS NOT DISTINCT FROM OLD.edit_actor_user_id
        AND NEW.edit_actor_service_account_id IS NOT DISTINCT FROM OLD.edit_actor_service_account_id)
    EXECUTE FUNCTION settle_earlier_direct_send();

COMMIT;
