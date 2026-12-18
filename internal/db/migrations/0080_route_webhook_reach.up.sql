-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- An earlier replica may change a Route without maintaining webhook_reach. At commit the
-- Route membership hook has already taken the shared Team locks for the open Alert Groups.
-- Reconcile only existing pairs for this entry, including a pair restored on a rise by 0079.
CREATE FUNCTION sync_route_webhook_reach() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM destinations d
        WHERE d.org_id = coalesce(NEW.org_id, OLD.org_id)
          AND d.id = coalesce(NEW.destination_id, OLD.destination_id)
          AND d.type = 'webhook' AND d.deleted_at IS NULL
    ) THEN
        RETURN NULL;
    END IF;
    IF TG_OP = 'DELETE' THEN
        UPDATE webhook_reach h SET active = false
        FROM alert_groups g
        JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id
        WHERE h.org_id = OLD.org_id AND h.destination_id = OLD.destination_id AND h.active
          AND g.org_id = OLD.org_id AND g.route_id = OLD.route_id AND g.id = h.alert_group_id
          AND NOT EXISTS (SELECT 1 FROM route_destinations rd
                          WHERE rd.org_id = g.org_id AND rd.route_id = g.route_id AND rd.destination_id = h.destination_id)
          AND (NOT r.deliver_to_teams OR NOT EXISTS (
              SELECT 1 FROM alert_group_teams a
              JOIN team_destinations td ON td.org_id = a.org_id AND td.team_id = a.team_id
              WHERE a.org_id = g.org_id AND a.alert_group_id = g.id AND td.destination_id = h.destination_id));
    ELSE
        -- A changed condition can add open Alert Groups, never remove one (C-26.FR-6).
        UPDATE webhook_reach h SET active = true
        FROM alert_groups g
        JOIN route_destinations rd ON rd.org_id = g.org_id AND rd.route_id = g.route_id
        WHERE h.org_id = NEW.org_id AND h.destination_id = NEW.destination_id AND NOT h.active
          AND g.org_id = NEW.org_id AND g.route_id = NEW.route_id AND g.id = h.alert_group_id
          AND g.status <> 'resolved' AND rd.destination_id = NEW.destination_id
          AND (rd.severity_condition = 'any' OR (rd.severity_condition = 'critical') = (g.severity_level = 'critical'));
    END IF;
    RETURN NULL;
END;
$$;

CREATE CONSTRAINT TRIGGER route_webhook_reach
    AFTER INSERT OR UPDATE OF severity_condition OR DELETE ON route_destinations
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION sync_route_webhook_reach();

COMMIT;
