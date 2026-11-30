-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Migration 0063 adds the moments of the Maintenance windows of C-34 (C-34.FR-1, FR-16): the timer kinds
-- maintenance_window_start and maintenance_window_end, whose subject is the window in timers.maintenance_window_id,
-- one per window and kind (timers_maintenance_window_key), which any replica claims on the business clock like every
-- timer; and the work rows those moments leave for the Alert Groups the window covers, open_group_updates of the kinds
-- maintenance_window_keep_back and maintenance_window_release, with the window in maintenance_window_id
-- (open_group_updates_maintenance_window_scope_check), the cause of a release row in cause — window_ended,
-- window_closed, window_changed or window_deleted, null for every other row (open_group_updates_cause_check) — and the
-- Alert Groups its batches changed in affected_count; one row waits per window, kind and cause
-- (open_group_updates_maintenance_window_key). Both new columns cascade from the window, so that the retention of
-- ended windows takes what is left of them.
-- Expand only: the new columns are nullable or have a default, an earlier binary writes neither the new timer kinds nor
-- the new work rows and never claims them, since a replica claims only the kinds it handles, and a row a newer replica
-- writes waits for one that knows its kind. The CHECKs of the timers and the kind CHECK of open_group_updates are
-- replaced by _v4 and _v10 CHECKs, added NOT VALID with the new ones and the foreign keys, validated in a second
-- transaction under a lock that lets writes through, and the old ones are dropped in a third, as 0049 and 0041 do;
-- the third also sets the timers of the windows an earlier edge build opened without them.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE timers
    ADD COLUMN maintenance_window_id bigint,
    ADD CONSTRAINT timers_maintenance_window_id_fkey FOREIGN KEY (maintenance_window_id)
        REFERENCES maintenance_windows (id) ON DELETE CASCADE NOT VALID,
    ADD CONSTRAINT timers_kind_v4_check CHECK (kind IN (
        'ack_timeout', 'reminder', 'snooze_end', 'reopen_window_end', 'grace_period_end', 'storm_calm_check',
        'escalation_step', 'notification_rule_action', 'maintenance_window_start', 'maintenance_window_end')) NOT VALID,
    ADD CONSTRAINT timers_subject_v4_check CHECK (
        (kind = 'storm_calm_check' AND storm_id IS NOT NULL AND alert_group_id IS NULL AND escalation_run_id IS NULL
            AND notification_rule_run_id IS NULL AND maintenance_window_id IS NULL)
        OR (kind = 'escalation_step' AND escalation_run_id IS NOT NULL AND alert_group_id IS NULL
            AND storm_id IS NULL AND notification_rule_run_id IS NULL AND maintenance_window_id IS NULL)
        OR (kind = 'notification_rule_action' AND notification_rule_run_id IS NOT NULL AND alert_group_id IS NULL
            AND storm_id IS NULL AND escalation_run_id IS NULL AND maintenance_window_id IS NULL)
        OR (kind IN ('maintenance_window_start', 'maintenance_window_end') AND maintenance_window_id IS NOT NULL
            AND alert_group_id IS NULL AND storm_id IS NULL AND escalation_run_id IS NULL
            AND notification_rule_run_id IS NULL)
        OR (kind NOT IN ('storm_calm_check', 'escalation_step', 'notification_rule_action', 'maintenance_window_start',
                         'maintenance_window_end')
            AND alert_group_id IS NOT NULL AND storm_id IS NULL AND escalation_run_id IS NULL
            AND notification_rule_run_id IS NULL AND maintenance_window_id IS NULL)) NOT VALID;

-- One timer per window and kind; it also serves the cascade of the deletion of a window. Only the timers of windows
-- name one (timers_subject_v4_check).
CREATE UNIQUE INDEX timers_maintenance_window_key ON timers (maintenance_window_id, kind)
    WHERE maintenance_window_id IS NOT NULL;

ALTER TABLE open_group_updates
    ADD COLUMN maintenance_window_id bigint,
    ADD COLUMN cause text,
    ADD COLUMN affected_count integer NOT NULL DEFAULT 0,
    ADD CONSTRAINT open_group_updates_maintenance_window_id_fkey FOREIGN KEY (maintenance_window_id)
        REFERENCES maintenance_windows (id) ON DELETE CASCADE NOT VALID,
    ADD CONSTRAINT open_group_updates_kind_v10_check
        CHECK (kind IN ('route_minimum_severity', 'destination_buttons', 'organization_buttons', 'team_evaluation',
                        'route_message_labels', 'organization_message_settings', 'team_name', 'team_destinations',
                        'route_message_settings', 'organization_links', 'user_name', 'account_links',
                        'service_account_name', 'destination_connection', 'maintenance_window_keep_back',
                        'maintenance_window_release')) NOT VALID,
    ADD CONSTRAINT open_group_updates_maintenance_window_scope_check
        CHECK ((kind IN ('maintenance_window_keep_back', 'maintenance_window_release'))
               = (maintenance_window_id IS NOT NULL)) NOT VALID,
    -- Never null: a release row has a cause, every other row none, and a cause is one of four.
    ADD CONSTRAINT open_group_updates_cause_check
        CHECK ((kind = 'maintenance_window_release') = (cause IS NOT NULL)
               AND (cause IS NULL OR cause IN ('window_ended', 'window_closed', 'window_changed', 'window_deleted')))
        NOT VALID;

-- One waiting row per window, kind and cause, so that a moment inserted twice inserts one row; it also serves the
-- cascade of the deletion of a window.
CREATE UNIQUE INDEX open_group_updates_maintenance_window_key
    ON open_group_updates (maintenance_window_id, kind, (coalesce(cause, '')))
    WHERE maintenance_window_id IS NOT NULL;

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE timers VALIDATE CONSTRAINT timers_maintenance_window_id_fkey;
ALTER TABLE timers VALIDATE CONSTRAINT timers_kind_v4_check;
ALTER TABLE timers VALIDATE CONSTRAINT timers_subject_v4_check;
ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_maintenance_window_id_fkey;
ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_kind_v10_check;
ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_maintenance_window_scope_check;
ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_cause_check;

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';

ALTER TABLE timers DROP CONSTRAINT timers_kind_v3_check;
ALTER TABLE timers DROP CONSTRAINT timers_subject_v3_check;
ALTER TABLE open_group_updates DROP CONSTRAINT open_group_updates_kind_v9_check;

-- A window opened by an edge build with 0062 and without this migration has no timers: each that is neither released
-- nor closed gets the timer of its start and of its end, as the code sets them, dated by the window's last change.
-- Their handlers read the window at the business clock when they fire: a start inserts nothing unless the window is
-- active then, and an end releases once it has ended. On an installation that upgrades from a release, 0062 has just
-- created maintenance_windows empty, and this inserts nothing.
INSERT INTO timers (org_id, maintenance_window_id, kind, deadline, created_at, updated_at)
SELECT w.org_id, w.id, k.kind, CASE k.kind WHEN 'maintenance_window_start' THEN w.starts_at ELSE w.ends_at END,
       w.updated_at, w.updated_at
FROM maintenance_windows w
CROSS JOIN (VALUES ('maintenance_window_start'), ('maintenance_window_end')) AS k (kind)
WHERE w.released_at IS NULL AND w.closed_at IS NULL
ON CONFLICT (maintenance_window_id, kind) WHERE maintenance_window_id IS NOT NULL DO NOTHING;

COMMIT;
