-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Migration 0064 adds the state "kept back" of an Alert Group (C-34.FR-6 to FR-9, FR-13, FR-21): alert_groups.kept_back,
-- false for every existing Alert Group; alert_group_maintenance_windows, the Maintenance windows that keep each one
-- back, so that its read and the cause of its release name them, cascading from the Alert Group and from the window, so
-- that neither retention ever fails on a row left behind; and alert_groups_kept_back_idx, the open Alert Groups kept
-- back by Route. The Timeline gains the lifecycle events maintenance_started and maintenance_ended, of the kind system
-- with the system_event of the same name, through _v5 CHECKs of its events and of the pairs of event and kind and _v4
-- CHECKs of its system entries, and the columns maintenance_window_id, the window an entry names (no foreign key, as
-- the actor columns have none: the Timeline outlives the window), and cause, the cause of a maintenance_ended, whose
-- values the API's MaintenanceEndedCause defines without a CHECK here; webhook_events_event_v5_check adds the two
-- events for outgoing webhooks in events mode.
-- Expand only: a replica of an earlier version that still runs during a rolling update neither reads nor writes the new
-- table and columns, which have defaults or are nullable, and every row it writes satisfies the widened CHECKs. The
-- first transaction adds the columns, the table and the new CHECKs, NOT VALID; timeline_entries is partitioned, so each
-- CHECK is added to the parent, which adds it to every partition. The index is built in a transaction of its own, which
-- holds the lock of alert_groups while it reads the table, under a lock_timeout of 5 seconds and a statement_timeout of
-- 5 minutes, as 0053 to 0055 do, so that on a busy alert_groups the migration fails fast instead of holding the
-- Snapshots behind its lock. The third transaction validates the new CHECKs under a lock that lets writes through, and
-- the fourth drops the CHECKs they replace, as 0034 and 0063 do.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE alert_groups ADD COLUMN kept_back boolean NOT NULL DEFAULT false;

CREATE TABLE alert_group_maintenance_windows (
    org_id                bigint NOT NULL REFERENCES organizations (id),
    alert_group_id        bigint NOT NULL REFERENCES alert_groups (id) ON DELETE CASCADE,
    maintenance_window_id bigint NOT NULL REFERENCES maintenance_windows (id) ON DELETE CASCADE,
    PRIMARY KEY (alert_group_id, maintenance_window_id)
);

-- The Alert Groups a window keeps back: its kept_back_count, the release of its end, and the cascade of its deletion.
CREATE INDEX alert_group_maintenance_windows_window_idx
    ON alert_group_maintenance_windows (maintenance_window_id, alert_group_id);

ALTER TABLE timeline_entries
    ADD COLUMN maintenance_window_id bigint,  -- maintenance_windows.id of maintenance_started and maintenance_ended
    ADD COLUMN cause text,                    -- the cause of a maintenance_ended (MaintenanceEndedCause)
    ADD CONSTRAINT timeline_entries_event_v5_check CHECK (event IN (
        'created', 'alerts_added', 'alert_replaced', 'alert_resolved', 'alert_continued', 'annotations_changed',
        'severity_raised', 'urgency_raised', 'reopened', 'snooze_ended', 'resolved', 'moved_to_default_route',
        'acknowledged', 'takeover', 'unacknowledged', 'unresolved', 'snoozed', 'unsnoozed', 'ack_timeout', 'unclaimed',
        'reminder', 'reminder_answered', 'auto_unacknowledged', 'notices_missed', 'team_joined',
        'unknown_team_value', 'destination_joined', 'paged', 'page_not_delivered', 'escalation_step_skipped',
        'assignees_changed', 'escalation_webhook', 'maintenance_started', 'maintenance_ended')) NOT VALID,
    ADD CONSTRAINT timeline_entries_event_kind_v5_check CHECK (
        (event IS NULL AND kind = 'system')
        OR (kind = 'status' AND event IN ('created', 'urgency_raised', 'reopened', 'snooze_ended', 'resolved',
                                          'acknowledged', 'takeover', 'unacknowledged', 'unresolved', 'snoozed',
                                          'unsnoozed', 'auto_unacknowledged'))
        OR (kind = 'alerts' AND event IN ('alerts_added', 'alert_replaced', 'alert_resolved', 'alert_continued',
                                          'annotations_changed', 'severity_raised', 'team_joined'))
        OR (kind = 'timers' AND event IN ('ack_timeout', 'unclaimed', 'reminder', 'reminder_answered', 'notices_missed'))
        OR (kind = 'system' AND event IN ('moved_to_default_route', 'unknown_team_value', 'destination_joined',
                                          'maintenance_started', 'maintenance_ended'))
        OR (kind = 'escalation' AND event IN ('paged', 'page_not_delivered', 'escalation_step_skipped',
                                              'assignees_changed', 'escalation_webhook')))
        NOT VALID,
    ADD CONSTRAINT timeline_entries_system_event_v4_check CHECK (system_event IN (
        'moved_to_default_route', 'muster_unavailable', 'fallback_template_used', 'template_value_missing',
        'unknown_team_value', 'destination_joined', 'maintenance_started', 'maintenance_ended')) NOT VALID,
    ADD CONSTRAINT timeline_entries_system_v4_check CHECK (
        (kind = 'system') = (system_event IS NOT NULL)
        AND (system_event IS NOT DISTINCT FROM 'moved_to_default_route')
            = (event IS NOT DISTINCT FROM 'moved_to_default_route')
        AND (system_event IS NOT DISTINCT FROM 'unknown_team_value')
            = (event IS NOT DISTINCT FROM 'unknown_team_value')
        AND (system_event IS NOT DISTINCT FROM 'destination_joined')
            = (event IS NOT DISTINCT FROM 'destination_joined')
        AND (system_event IS NOT DISTINCT FROM 'maintenance_started')
            = (event IS NOT DISTINCT FROM 'maintenance_started')
        AND (system_event IS NOT DISTINCT FROM 'maintenance_ended')
            = (event IS NOT DISTINCT FROM 'maintenance_ended')) NOT VALID;

ALTER TABLE webhook_events
    ADD CONSTRAINT webhook_events_event_v5_check CHECK (event IN (
        'created', 'alerts_added', 'alert_replaced', 'alert_resolved', 'alert_continued', 'annotations_changed',
        'severity_raised', 'urgency_raised', 'reopened', 'snooze_ended', 'resolved', 'moved_to_default_route',
        'acknowledged', 'takeover', 'unacknowledged', 'unresolved', 'snoozed', 'unsnoozed', 'note_added', 'ack_timeout',
        'unclaimed', 'reminder', 'reminder_answered', 'auto_unacknowledged', 'notices_missed', 'team_joined',
        'unknown_team_value', 'destination_joined', 'paged', 'page_not_delivered', 'escalation_step_skipped',
        'assignees_changed', 'escalation_webhook', 'maintenance_started', 'maintenance_ended')) NOT VALID;

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- The open Alert Groups kept back, by Route: the filter kept_back of the list and the walks of a Route's.
CREATE INDEX alert_groups_kept_back_idx ON alert_groups (org_id, route_id, id)
    WHERE kept_back AND status <> 'resolved';

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_v5_check;
ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_kind_v5_check;
ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_event_v4_check;
ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_v4_check;
ALTER TABLE webhook_events VALIDATE CONSTRAINT webhook_events_event_v5_check;

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';

ALTER TABLE timeline_entries
    DROP CONSTRAINT timeline_entries_event_v4_check,
    DROP CONSTRAINT timeline_entries_event_kind_v4_check,
    DROP CONSTRAINT timeline_entries_system_event_v3_check,
    DROP CONSTRAINT timeline_entries_system_v3_check;

ALTER TABLE webhook_events DROP CONSTRAINT webhook_events_event_v4_check;

COMMIT;
