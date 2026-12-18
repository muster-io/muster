-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- An earlier replica can deliver a rise through a critical entry after the webhook left
-- and was added back. It does not know to reactivate the pair. Use only a newly queued
-- rise and the entry that reaches the webhook under the same membership lock (C-26.FR-4).
CREATE FUNCTION remember_legacy_webhook_rise() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    UPDATE webhook_reach h SET active = true
    WHERE h.org_id = NEW.org_id AND h.alert_group_id = NEW.alert_group_id
      AND h.destination_id = NEW.destination_id AND NOT h.active
      AND EXISTS (
          SELECT 1 FROM alert_groups g
          JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
          WHERE g.org_id = h.org_id AND g.id = h.alert_group_id AND g.severity_level = 'critical'
            AND (EXISTS (
                    SELECT 1 FROM route_destinations rd
                    WHERE rd.org_id = g.org_id AND rd.route_id = g.route_id
                      AND rd.destination_id = h.destination_id AND rd.severity_condition = 'critical')
              OR (r.deliver_to_teams AND EXISTS (
                    SELECT 1 FROM alert_group_teams a
                    JOIN team_destinations td ON td.org_id = a.org_id AND td.team_id = a.team_id
                    WHERE a.org_id = g.org_id AND a.alert_group_id = g.id
                      AND td.destination_id = h.destination_id AND td.severity_condition = 'critical')))
      );
    RETURN NULL;
END;
$$;

CREATE TRIGGER webhook_events_legacy_rise
    AFTER INSERT ON webhook_events
    FOR EACH ROW WHEN (NEW.event IN ('urgency_raised', 'severity_raised')
                      AND current_setting('muster.attachment_writer', true) IS DISTINCT FROM 'on')
    EXECUTE FUNCTION remember_legacy_webhook_rise();

COMMIT;
