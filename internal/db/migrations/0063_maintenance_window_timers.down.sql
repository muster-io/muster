-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0063_maintenance_window_timers.up.sql. The timers of the windows' starts and ends and the work rows of their
-- moments still waiting are lost: the windows stay, read planned, active or ended by the business clock, and no longer
-- start or end for their Alert Groups. The CHECKs of 0049 and 0041 are restored NOT VALID under their names first, so
-- that no timer or work row of the new kinds is written after the deletion of those rows, and validated in a second
-- transaction; the new CHECKs, indexes and columns are dropped in a third. Up again works.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE timers
    ADD CONSTRAINT timers_kind_v3_check CHECK (kind IN (
        'ack_timeout', 'reminder', 'snooze_end', 'reopen_window_end', 'grace_period_end', 'storm_calm_check',
        'escalation_step', 'notification_rule_action')) NOT VALID,
    ADD CONSTRAINT timers_subject_v3_check CHECK (
        (kind = 'storm_calm_check' AND storm_id IS NOT NULL AND alert_group_id IS NULL AND escalation_run_id IS NULL
            AND notification_rule_run_id IS NULL)
        OR (kind = 'escalation_step' AND escalation_run_id IS NOT NULL AND alert_group_id IS NULL
            AND storm_id IS NULL AND notification_rule_run_id IS NULL)
        OR (kind = 'notification_rule_action' AND notification_rule_run_id IS NOT NULL AND alert_group_id IS NULL
            AND storm_id IS NULL AND escalation_run_id IS NULL)
        OR (kind NOT IN ('storm_calm_check', 'escalation_step', 'notification_rule_action')
            AND alert_group_id IS NOT NULL AND storm_id IS NULL AND escalation_run_id IS NULL
            AND notification_rule_run_id IS NULL)) NOT VALID;

ALTER TABLE open_group_updates
    ADD CONSTRAINT open_group_updates_kind_v9_check
        CHECK (kind IN ('route_minimum_severity', 'destination_buttons', 'organization_buttons', 'team_evaluation',
                        'route_message_labels', 'organization_message_settings', 'team_name', 'team_destinations',
                        'route_message_settings', 'organization_links', 'user_name', 'account_links',
                        'service_account_name', 'destination_connection')) NOT VALID;

DELETE FROM timers WHERE kind IN ('maintenance_window_start', 'maintenance_window_end');
DELETE FROM open_group_updates WHERE kind IN ('maintenance_window_keep_back', 'maintenance_window_release');

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE timers VALIDATE CONSTRAINT timers_kind_v3_check;
ALTER TABLE timers VALIDATE CONSTRAINT timers_subject_v3_check;
ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_kind_v9_check;

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';

DROP INDEX open_group_updates_maintenance_window_key;
DROP INDEX timers_maintenance_window_key;

ALTER TABLE timers
    DROP CONSTRAINT timers_subject_v4_check,
    DROP CONSTRAINT timers_kind_v4_check,
    DROP COLUMN maintenance_window_id;

ALTER TABLE open_group_updates
    DROP CONSTRAINT open_group_updates_cause_check,
    DROP CONSTRAINT open_group_updates_maintenance_window_scope_check,
    DROP CONSTRAINT open_group_updates_kind_v10_check,
    DROP COLUMN affected_count,
    DROP COLUMN cause,
    DROP COLUMN maintenance_window_id;

COMMIT;
