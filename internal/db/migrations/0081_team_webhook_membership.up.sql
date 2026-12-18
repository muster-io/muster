-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- At commit a Route save has applied all entry changes and a joining Team has its final
-- Alert Group Severity. Either operation on an earlier replica can restore a removed
-- webhook. A join evaluates only the new Team, never a fall into another Team's condition.
CREATE FUNCTION sync_team_webhook_membership() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    changed_route bigint;
    joined_group bigint;
    joined_team bigint;
BEGIN
    IF TG_TABLE_NAME = 'routes' THEN
        changed_route := NEW.id;
    ELSE
        joined_group := NEW.alert_group_id;
        joined_team := NEW.team_id;
        -- New Alert Groups and those without a removal need no reconciliation.
        IF NOT EXISTS (SELECT 1 FROM webhook_reach h
                       WHERE h.org_id = NEW.org_id AND h.alert_group_id = joined_group AND NOT h.active) THEN
            RETURN NULL;
        END IF;
    END IF;

    UPDATE webhook_reach h SET active = r.deliver_to_teams
    FROM alert_groups g
    JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
    JOIN alert_group_teams a ON a.org_id = g.org_id AND a.alert_group_id = g.id
    JOIN team_destinations td ON td.org_id = a.org_id AND td.team_id = a.team_id
    WHERE h.org_id = NEW.org_id AND g.org_id = NEW.org_id
      AND h.alert_group_id = g.id AND h.destination_id = td.destination_id
      AND h.active <> r.deliver_to_teams
      AND (g.route_id = changed_route OR (g.id = joined_group AND a.team_id = joined_team AND r.deliver_to_teams))
      AND ((r.deliver_to_teams AND g.status <> 'resolved'
            AND (td.severity_condition = 'any' OR (td.severity_condition = 'critical') = (g.severity_level = 'critical')))
        OR (NOT r.deliver_to_teams AND NOT EXISTS (
            SELECT 1 FROM route_destinations rd
            WHERE rd.org_id = g.org_id AND rd.route_id = g.route_id AND rd.destination_id = h.destination_id)));
    RETURN NULL;
END;
$$;

CREATE CONSTRAINT TRIGGER route_team_webhook_membership
    AFTER UPDATE OF deliver_to_teams ON routes
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN (OLD.deliver_to_teams IS DISTINCT FROM NEW.deliver_to_teams)
    EXECUTE FUNCTION sync_team_webhook_membership();

CREATE CONSTRAINT TRIGGER joined_team_webhook_membership
    AFTER INSERT ON alert_group_teams
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION sync_team_webhook_membership();

COMMIT;
