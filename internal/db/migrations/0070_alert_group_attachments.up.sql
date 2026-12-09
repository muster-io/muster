-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Migration 0070 adds Attach and Detach (C-37.FR-1 to FR-4, FR-15, FR-16): alert_groups.attached_to_id, the main Alert
-- Group an Alert Group is attached to, never itself (alert_groups_attached_to_check), and alert_groups.resolved_with_id,
-- the main Alert Group that resolved it with itself (C-37.FR-6, FR-14), both null for every existing Alert Group and
-- both SET NULL when the Alert Group they name is deleted, as firing_again_after_id since 0003, so that summary
-- retention deletes either one; timeline_entries.other_alert_group_id, the other Alert Group of the lifecycle events of
-- Attach and Detach (no foreign key, as maintenance_window_id has none: the Timeline outlives the summary row), and
-- timeline_entries.caused_by_user_id or caused_by_service_account_id, the person whose Command on the main Alert Group
-- an attached one followed (C-37.FR-5, FR-6), without a foreign key, as actor_user_id and actor_service_account_id; the
-- Permission alert-groups:attach for Admins and Responders; and the five lifecycle events attached, status_followed and
-- detached of the kind status, alert_group_attached and alert_group_detached of the kind system with the system_event of
-- the same name, through _v6 CHECKs of the Timeline's events and of the pairs of event and kind, _v5 CHECKs of its
-- system entries, webhook_events_event_v6_check for outgoing webhooks in events mode, and thread_replies_event_v4_check
-- with attached and detached, the two of them with a Thread reply.
-- Expand only: a replica of an earlier version that still runs during a rolling update neither reads nor writes the new
-- columns, which are nullable, its SaveGroup leaves them as they are, and every row it writes satisfies the widened
-- CHECKs. The first transaction adds the columns, the foreign keys and the new CHECKs NOT VALID, a change of the catalog
-- only, under the lock of the tables in the order in which the dispatcher writes them, alert_groups, timeline_entries,
-- webhook_events and thread_replies; timeline_entries is partitioned, so each CHECK is added to the parent, which adds
-- it to every partition. The indexes are built in a transaction of their own, which holds the lock of alert_groups while
-- it reads the table, under a lock_timeout of 5 seconds and a statement_timeout of 5 minutes, as 0053 to 0055 and 0065
-- do, so that on a busy alert_groups the migration fails fast instead of holding the Snapshots behind its lock; both are
-- partial and small: alert_groups_attached_to_idx holds the attached Alert Groups, which the limit and the count of a
-- main Alert Group read, and alert_groups_resolved_with_idx those resolved with their main Alert Group, which the SET
-- NULL of its deletion reads, as alert_groups_firing_again_idx serves firing_again_after_id. The third transaction
-- validates the foreign keys and the CHECKs under a lock that lets writes through, and the fourth drops the CHECKs the
-- new ones replace, as 0065 and 0067 do.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE alert_groups
    ADD COLUMN attached_to_id bigint,
    ADD COLUMN resolved_with_id bigint,
    ADD CONSTRAINT alert_groups_attached_to_id_fkey FOREIGN KEY (attached_to_id)
        REFERENCES alert_groups (id) ON DELETE SET NULL NOT VALID,
    ADD CONSTRAINT alert_groups_resolved_with_id_fkey FOREIGN KEY (resolved_with_id)
        REFERENCES alert_groups (id) ON DELETE SET NULL NOT VALID,
    ADD CONSTRAINT alert_groups_attached_to_check CHECK (attached_to_id <> id) NOT VALID;

ALTER TABLE timeline_entries
    ADD COLUMN other_alert_group_id bigint,  -- alert_groups.id of the other Alert Group of Attach and Detach
    ADD COLUMN caused_by_user_id bigint,             -- users.id behind a status_followed, as actor_user_id
    ADD COLUMN caused_by_service_account_id bigint,  -- service_accounts.id behind it, as actor_service_account_id
    ADD CONSTRAINT timeline_entries_event_v6_check CHECK (event IN (
        'created', 'alerts_added', 'alert_replaced', 'alert_resolved', 'alert_continued', 'annotations_changed',
        'severity_raised', 'urgency_raised', 'reopened', 'snooze_ended', 'resolved', 'moved_to_default_route',
        'acknowledged', 'takeover', 'unacknowledged', 'unresolved', 'snoozed', 'unsnoozed', 'ack_timeout', 'unclaimed',
        'reminder', 'reminder_answered', 'auto_unacknowledged', 'notices_missed', 'team_joined',
        'unknown_team_value', 'destination_joined', 'paged', 'page_not_delivered', 'escalation_step_skipped',
        'assignees_changed', 'escalation_webhook', 'maintenance_started', 'maintenance_ended', 'attached',
        'alert_group_attached', 'status_followed', 'detached', 'alert_group_detached')) NOT VALID,
    ADD CONSTRAINT timeline_entries_event_kind_v6_check CHECK (
        (event IS NULL AND kind = 'system')
        OR (kind = 'status' AND event IN ('created', 'urgency_raised', 'reopened', 'snooze_ended', 'resolved',
                                          'acknowledged', 'takeover', 'unacknowledged', 'unresolved', 'snoozed',
                                          'unsnoozed', 'auto_unacknowledged', 'attached', 'status_followed',
                                          'detached'))
        OR (kind = 'alerts' AND event IN ('alerts_added', 'alert_replaced', 'alert_resolved', 'alert_continued',
                                          'annotations_changed', 'severity_raised', 'team_joined'))
        OR (kind = 'timers' AND event IN ('ack_timeout', 'unclaimed', 'reminder', 'reminder_answered', 'notices_missed'))
        OR (kind = 'system' AND event IN ('moved_to_default_route', 'unknown_team_value', 'destination_joined',
                                          'maintenance_started', 'maintenance_ended', 'alert_group_attached',
                                          'alert_group_detached'))
        OR (kind = 'escalation' AND event IN ('paged', 'page_not_delivered', 'escalation_step_skipped',
                                              'assignees_changed', 'escalation_webhook')))
        NOT VALID,
    ADD CONSTRAINT timeline_entries_system_event_v5_check CHECK (system_event IN (
        'moved_to_default_route', 'muster_unavailable', 'fallback_template_used', 'template_value_missing',
        'unknown_team_value', 'destination_joined', 'maintenance_started', 'maintenance_ended', 'alert_group_attached',
        'alert_group_detached')) NOT VALID,
    ADD CONSTRAINT timeline_entries_system_v5_check CHECK (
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
            = (event IS NOT DISTINCT FROM 'maintenance_ended')
        AND (system_event IS NOT DISTINCT FROM 'alert_group_attached')
            = (event IS NOT DISTINCT FROM 'alert_group_attached')
        AND (system_event IS NOT DISTINCT FROM 'alert_group_detached')
            = (event IS NOT DISTINCT FROM 'alert_group_detached')) NOT VALID;

ALTER TABLE webhook_events
    ADD CONSTRAINT webhook_events_event_v6_check CHECK (event IN (
        'created', 'alerts_added', 'alert_replaced', 'alert_resolved', 'alert_continued', 'annotations_changed',
        'severity_raised', 'urgency_raised', 'reopened', 'snooze_ended', 'resolved', 'moved_to_default_route',
        'acknowledged', 'takeover', 'unacknowledged', 'unresolved', 'snoozed', 'unsnoozed', 'note_added', 'ack_timeout',
        'unclaimed', 'reminder', 'reminder_answered', 'auto_unacknowledged', 'notices_missed', 'team_joined',
        'unknown_team_value', 'destination_joined', 'paged', 'page_not_delivered', 'escalation_step_skipped',
        'assignees_changed', 'escalation_webhook', 'maintenance_started', 'maintenance_ended', 'attached',
        'alert_group_attached', 'status_followed', 'detached', 'alert_group_detached')) NOT VALID;

ALTER TABLE thread_replies
    ADD CONSTRAINT thread_replies_event_v4_check CHECK (event IN (
        'alerts_added', 'alert_replaced', 'urgency_raised', 'reopened', 'snooze_ended', 'resolved', 'takeover',
        'unacknowledged', 'ack_timeout', 'reminder', 'auto_unacknowledged', 'notices_missed', 'paged',
        'maintenance_ended', 'attached', 'detached')) NOT VALID;

INSERT INTO permissions (name) VALUES ('alert-groups:attach');

INSERT INTO role_permissions (role, permission) VALUES
    ('admin', 'alert-groups:attach'),
    ('responder', 'alert-groups:attach');

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- The Alert Groups attached to a main Alert Group: its limit and attached_count, and the list's filter attached_to.
CREATE INDEX alert_groups_attached_to_idx ON alert_groups (org_id, attached_to_id) WHERE attached_to_id IS NOT NULL;

-- The Alert Groups resolved with a main Alert Group: the SET NULL of its deletion by summary retention.
CREATE INDEX alert_groups_resolved_with_idx ON alert_groups (resolved_with_id) WHERE resolved_with_id IS NOT NULL;

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE alert_groups VALIDATE CONSTRAINT alert_groups_attached_to_id_fkey;
ALTER TABLE alert_groups VALIDATE CONSTRAINT alert_groups_resolved_with_id_fkey;
ALTER TABLE alert_groups VALIDATE CONSTRAINT alert_groups_attached_to_check;
ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_v6_check;
ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_kind_v6_check;
ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_event_v5_check;
ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_v5_check;
ALTER TABLE webhook_events VALIDATE CONSTRAINT webhook_events_event_v6_check;
ALTER TABLE thread_replies VALIDATE CONSTRAINT thread_replies_event_v4_check;

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';

ALTER TABLE timeline_entries
    DROP CONSTRAINT timeline_entries_event_v5_check,
    DROP CONSTRAINT timeline_entries_event_kind_v5_check,
    DROP CONSTRAINT timeline_entries_system_event_v4_check,
    DROP CONSTRAINT timeline_entries_system_v4_check;

ALTER TABLE webhook_events DROP CONSTRAINT webhook_events_event_v5_check;

ALTER TABLE thread_replies DROP CONSTRAINT thread_replies_event_v3_check;

COMMIT;
