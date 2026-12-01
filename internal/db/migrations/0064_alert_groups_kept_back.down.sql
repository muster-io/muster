-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0064_alert_groups_kept_back.up.sql. Which Alert Groups were kept back, and by which windows, is lost: every
-- Alert Group is delivered as before. The Timeline entries and the outgoing webhook events of maintenance_started and
-- maintenance_ended, which no earlier version knows, are deleted, as 0034's down deletes those of the kind escalation.
-- The CHECKs of 0034 and 0032 are restored NOT VALID under their names first, so that no such row is written after the
-- deletion, and validated in a second transaction; the new CHECKs, the index, the table and the columns are dropped in
-- a third. Up again works.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE timeline_entries
    ADD CONSTRAINT timeline_entries_event_v4_check CHECK (event IN (
        'created', 'alerts_added', 'alert_replaced', 'alert_resolved', 'alert_continued', 'annotations_changed',
        'severity_raised', 'urgency_raised', 'reopened', 'snooze_ended', 'resolved', 'moved_to_default_route',
        'acknowledged', 'takeover', 'unacknowledged', 'unresolved', 'snoozed', 'unsnoozed', 'ack_timeout', 'unclaimed',
        'reminder', 'reminder_answered', 'auto_unacknowledged', 'notices_missed', 'team_joined',
        'unknown_team_value', 'destination_joined', 'paged', 'page_not_delivered', 'escalation_step_skipped',
        'assignees_changed', 'escalation_webhook')) NOT VALID,
    ADD CONSTRAINT timeline_entries_event_kind_v4_check CHECK (
        (event IS NULL AND kind = 'system')
        OR (kind = 'status' AND event IN ('created', 'urgency_raised', 'reopened', 'snooze_ended', 'resolved',
                                          'acknowledged', 'takeover', 'unacknowledged', 'unresolved', 'snoozed',
                                          'unsnoozed', 'auto_unacknowledged'))
        OR (kind = 'alerts' AND event IN ('alerts_added', 'alert_replaced', 'alert_resolved', 'alert_continued',
                                          'annotations_changed', 'severity_raised', 'team_joined'))
        OR (kind = 'timers' AND event IN ('ack_timeout', 'unclaimed', 'reminder', 'reminder_answered', 'notices_missed'))
        OR (kind = 'system' AND event IN ('moved_to_default_route', 'unknown_team_value', 'destination_joined'))
        OR (kind = 'escalation' AND event IN ('paged', 'page_not_delivered', 'escalation_step_skipped',
                                              'assignees_changed', 'escalation_webhook')))
        NOT VALID,
    ADD CONSTRAINT timeline_entries_system_event_v3_check CHECK (system_event IN (
        'moved_to_default_route', 'muster_unavailable', 'fallback_template_used', 'template_value_missing',
        'unknown_team_value', 'destination_joined')) NOT VALID,
    ADD CONSTRAINT timeline_entries_system_v3_check CHECK (
        (kind = 'system') = (system_event IS NOT NULL)
        AND (system_event IS NOT DISTINCT FROM 'moved_to_default_route')
            = (event IS NOT DISTINCT FROM 'moved_to_default_route')
        AND (system_event IS NOT DISTINCT FROM 'unknown_team_value')
            = (event IS NOT DISTINCT FROM 'unknown_team_value')
        AND (system_event IS NOT DISTINCT FROM 'destination_joined')
            = (event IS NOT DISTINCT FROM 'destination_joined')) NOT VALID;

ALTER TABLE webhook_events
    ADD CONSTRAINT webhook_events_event_v4_check CHECK (event IN (
        'created', 'alerts_added', 'alert_replaced', 'alert_resolved', 'alert_continued', 'annotations_changed',
        'severity_raised', 'urgency_raised', 'reopened', 'snooze_ended', 'resolved', 'moved_to_default_route',
        'acknowledged', 'takeover', 'unacknowledged', 'unresolved', 'snoozed', 'unsnoozed', 'note_added', 'ack_timeout',
        'unclaimed', 'reminder', 'reminder_answered', 'auto_unacknowledged', 'notices_missed', 'team_joined',
        'unknown_team_value', 'destination_joined', 'paged', 'page_not_delivered', 'escalation_step_skipped',
        'assignees_changed', 'escalation_webhook')) NOT VALID;

DELETE FROM webhook_events WHERE event IN ('maintenance_started', 'maintenance_ended');

DELETE FROM timeline_entries WHERE system_event IN ('maintenance_started', 'maintenance_ended');

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_v4_check;
ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_kind_v4_check;
ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_event_v3_check;
ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_v3_check;
ALTER TABLE webhook_events VALIDATE CONSTRAINT webhook_events_event_v4_check;

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';

DROP INDEX alert_groups_kept_back_idx;

DROP TABLE alert_group_maintenance_windows;

ALTER TABLE timeline_entries
    DROP CONSTRAINT timeline_entries_event_v5_check,
    DROP CONSTRAINT timeline_entries_event_kind_v5_check,
    DROP CONSTRAINT timeline_entries_system_event_v4_check,
    DROP CONSTRAINT timeline_entries_system_v4_check,
    DROP COLUMN maintenance_window_id,
    DROP COLUMN cause;

ALTER TABLE webhook_events DROP CONSTRAINT webhook_events_event_v5_check;

ALTER TABLE alert_groups DROP COLUMN kept_back;

COMMIT;
