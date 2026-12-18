-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- Both versions hold the Team membership lock when they change its entries. An earlier replica
-- can reuse a queued update or write while another worker holds one. Evaluate each condition here,
-- before a later fall can appear to add a webhook and before the next event (C-26.FR-4, C-15.FR-2).
CREATE FUNCTION sync_team_webhook_reach() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        -- Events already queued or pruned must not restore a webhook that lost its last entry.
        -- Include resolved Alert Groups, which can still receive a Note or be unresolved.
        INSERT INTO webhook_reach (org_id, alert_group_id, destination_id, active)
        SELECT g.org_id, g.id, OLD.destination_id, false
        FROM alert_group_teams t
        JOIN alert_groups g ON g.org_id = t.org_id AND g.id = t.alert_group_id
        JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id AND r.deliver_to_teams
        JOIN destinations d ON d.org_id = t.org_id AND d.id = OLD.destination_id
        LEFT JOIN webhook_reach h ON h.org_id = g.org_id AND h.alert_group_id = g.id AND h.destination_id = d.id
        WHERE t.org_id = OLD.org_id AND t.team_id = OLD.team_id AND d.type = 'webhook' AND d.deleted_at IS NULL
          AND coalesce(h.active, EXISTS (SELECT 1 FROM webhook_events e
                                        WHERE e.org_id = g.org_id AND e.alert_group_id = g.id AND e.destination_id = d.id
                                          AND e.event <> 'escalation_webhook')
                              OR EXISTS (SELECT 1 FROM deliveries x
                                         WHERE x.org_id = g.org_id AND x.alert_group_id = g.id AND x.destination_id = d.id))
          AND NOT EXISTS (SELECT 1 FROM route_destinations rd
                          WHERE rd.org_id = g.org_id AND rd.route_id = g.route_id AND rd.destination_id = d.id)
          AND NOT EXISTS (SELECT 1 FROM alert_group_teams a
                          JOIN team_destinations td ON td.org_id = a.org_id AND td.team_id = a.team_id
                          WHERE a.org_id = g.org_id AND a.alert_group_id = g.id AND td.destination_id = d.id)
        ORDER BY g.id
        ON CONFLICT (alert_group_id, org_id, destination_id) DO UPDATE SET active = false
        WHERE webhook_reach.org_id = OLD.org_id AND webhook_reach.active;
        RETURN NULL;
    END IF;

    IF TG_OP = 'UPDATE' AND OLD.severity_condition = NEW.severity_condition THEN
        RETURN NULL;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM destinations d
                   WHERE d.org_id = NEW.org_id AND d.id = NEW.destination_id AND d.type = 'webhook' AND d.deleted_at IS NULL) THEN
        RETURN NULL;
    END IF;

    -- An unmet condition never removes a recipient reached through an earlier condition or another entry.
    INSERT INTO webhook_reach (org_id, alert_group_id, destination_id, active)
    SELECT g.org_id, g.id, NEW.destination_id, true
    FROM alert_group_teams t
    JOIN alert_groups g ON g.org_id = t.org_id AND g.id = t.alert_group_id
    JOIN routes r ON r.org_id = g.org_id AND r.id = g.route_id AND r.deliver_to_teams
    WHERE t.org_id = NEW.org_id AND t.team_id = NEW.team_id AND g.status <> 'resolved'
      AND (NEW.severity_condition = 'any' OR (NEW.severity_condition = 'critical') = (g.severity_level = 'critical'))
    ORDER BY g.id
    ON CONFLICT (alert_group_id, org_id, destination_id) DO UPDATE SET active = true
    WHERE webhook_reach.org_id = NEW.org_id AND NOT webhook_reach.active;

    -- Also mark the check when no group matched. Updating the flag does not fire the condition triggers.
    UPDATE team_destinations SET webhook_reach_checked = true
    WHERE org_id = NEW.org_id AND team_id = NEW.team_id AND destination_id = NEW.destination_id
      AND webhook_reach_checked IS NOT TRUE;
    RETURN NULL;
END;
$$;

CREATE TRIGGER team_webhook_reach
    AFTER INSERT OR UPDATE OF severity_condition OR DELETE ON team_destinations
    FOR EACH ROW EXECUTE FUNCTION sync_team_webhook_reach();

COMMIT;
