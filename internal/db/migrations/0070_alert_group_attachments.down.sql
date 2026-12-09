-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0070_alert_group_attachments.up.sql. Which Alert Groups are attached to which, and which resolved with their
-- main Alert Group, is lost: every Alert Group lives on its own with the status it has. Personal access tokens lose the
-- Permission alert-groups:attach; the Audit log entries of Attach and Detach stay. The Timeline entries, outgoing
-- webhook events and Thread replies of the five lifecycle events of Attach and Detach, which no earlier version knows,
-- are deleted, as 0065's down deletes those of the Maintenance windows. The CHECKs of 0065 and 0067 are restored NOT
-- VALID under their names first, so that no such row is written after the deletion, and validated in a second
-- transaction; the new CHECKs, the indexes, the foreign keys and the columns are dropped in a third. Up again works.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE timeline_entries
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

ALTER TABLE thread_replies
    ADD CONSTRAINT thread_replies_event_v3_check CHECK (event IN (
        'alerts_added', 'alert_replaced', 'urgency_raised', 'reopened', 'snooze_ended', 'resolved', 'takeover',
        'unacknowledged', 'ack_timeout', 'reminder', 'auto_unacknowledged', 'notices_missed', 'paged',
        'maintenance_ended')) NOT VALID;

DELETE FROM thread_replies WHERE event IN ('attached', 'detached');

DELETE FROM webhook_events
WHERE event IN ('attached', 'alert_group_attached', 'status_followed', 'detached', 'alert_group_detached');

DELETE FROM timeline_entries
WHERE event IN ('attached', 'alert_group_attached', 'status_followed', 'detached', 'alert_group_detached');

DELETE FROM api_token_permissions WHERE permission = 'alert-groups:attach';
DELETE FROM role_permissions WHERE permission = 'alert-groups:attach';
DELETE FROM permissions WHERE name = 'alert-groups:attach';

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_v5_check;
ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_kind_v5_check;
ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_event_v4_check;
ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_v4_check;
ALTER TABLE webhook_events VALIDATE CONSTRAINT webhook_events_event_v5_check;
ALTER TABLE thread_replies VALIDATE CONSTRAINT thread_replies_event_v3_check;

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';

DROP INDEX alert_groups_attached_to_idx;
DROP INDEX alert_groups_resolved_with_idx;

ALTER TABLE alert_groups
    DROP CONSTRAINT alert_groups_attached_to_check,
    DROP COLUMN attached_to_id,
    DROP COLUMN resolved_with_id;

ALTER TABLE timeline_entries
    DROP CONSTRAINT timeline_entries_event_v6_check,
    DROP CONSTRAINT timeline_entries_event_kind_v6_check,
    DROP CONSTRAINT timeline_entries_system_event_v5_check,
    DROP CONSTRAINT timeline_entries_system_v5_check,
    DROP COLUMN other_alert_group_id,
    DROP COLUMN caused_by_user_id,
    DROP COLUMN caused_by_service_account_id;

ALTER TABLE webhook_events DROP CONSTRAINT webhook_events_event_v6_check;

ALTER TABLE thread_replies DROP CONSTRAINT thread_replies_event_v4_check;

COMMIT;
