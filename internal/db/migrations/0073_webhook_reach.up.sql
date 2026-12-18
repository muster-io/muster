-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- An event can be the only record that an Alert Group reached a Destination (C-15.FR-2, C-26.FR-4),
-- even in the mode both while a Maintenance window delays its first Root message (C-34.FR-12).

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

CREATE TABLE webhook_reach (
    org_id         bigint NOT NULL REFERENCES organizations (id),
    alert_group_id bigint NOT NULL REFERENCES alert_groups (id) ON DELETE CASCADE,
    destination_id bigint NOT NULL REFERENCES destinations (id) ON DELETE CASCADE,
    -- The cascade of a summary row looks up the Alert Group by id alone.
    PRIMARY KEY (alert_group_id, org_id, destination_id)
);

-- Keep only the ids, once per pair in a retention batch. A statement trigger covers an earlier Leader's
-- DELETE during a rolling update too. The join excludes events deleted by the cascade of their Alert Group.
-- Until retention removes an event, ListGroupDestinations reads it directly, including one queued before
-- this migration. No backfill or extra write on ingestion is needed.
CREATE FUNCTION keep_webhook_reach() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO webhook_reach (org_id, alert_group_id, destination_id)
    SELECT DISTINCT e.org_id, e.alert_group_id, e.destination_id
    FROM removed_events e
    JOIN alert_groups g ON g.org_id = e.org_id AND g.id = e.alert_group_id
    WHERE e.event <> 'escalation_webhook'
    ON CONFLICT DO NOTHING;
    RETURN NULL;
END;
$$;

CREATE TRIGGER webhook_events_keep_reach
    AFTER DELETE ON webhook_events
    REFERENCING OLD TABLE AS removed_events
    FOR EACH STATEMENT EXECUTE FUNCTION keep_webhook_reach();

COMMIT;
