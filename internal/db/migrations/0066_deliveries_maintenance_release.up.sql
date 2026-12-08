-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Migration 0066 adds what the release of an Alert Group that no Maintenance window keeps back any more records on its
-- deliveries (C-34.FR-17 to FR-19): deliveries.published_after_maintenance_at, the end of the window that released an
-- Alert Group never published before, which the mark "Published after a Maintenance window that ended at {time}" of
-- its Root message shows, '-infinity' when no window's end released it and the mark names no time, null for every
-- other delivery; and deliveries.withheld_reason, why a withheld delivery was never published, 'resolved_in_maintenance'
-- for one whose Alert Group resolved while a window kept it back, null for every other delivery, under
-- deliveries_withheld_reason_check. The Thread replies gain the event maintenance_ended, the one Loud reply of the end
-- in the Destinations of an Alert Group published before the window, through thread_replies_event_v3_check in place of
-- thread_replies_event_v2_check of 0049.
-- Expand only: a replica of an earlier version that still runs during a rolling update neither reads nor writes the
-- new columns, which are nullable, and every Thread reply it writes satisfies the widened CHECK. The first transaction
-- adds the columns and the new CHECKs NOT VALID, which scans nothing under the lock of the tables; the second validates
-- them under a lock that lets writes through, and the third drops the CHECK the new one replaces, as 0049 and 0064 do.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE deliveries
    ADD COLUMN published_after_maintenance_at timestamptz,
    ADD COLUMN withheld_reason text,
    ADD CONSTRAINT deliveries_withheld_reason_check CHECK (withheld_reason IN ('resolved_in_maintenance')) NOT VALID;

ALTER TABLE thread_replies
    ADD CONSTRAINT thread_replies_event_v3_check CHECK (event IN (
        'alerts_added', 'alert_replaced', 'urgency_raised', 'reopened', 'snooze_ended', 'resolved', 'takeover',
        'unacknowledged', 'ack_timeout', 'reminder', 'auto_unacknowledged', 'notices_missed', 'paged',
        'maintenance_ended')) NOT VALID;

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE deliveries VALIDATE CONSTRAINT deliveries_withheld_reason_check;
ALTER TABLE thread_replies VALIDATE CONSTRAINT thread_replies_event_v3_check;

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';

ALTER TABLE thread_replies DROP CONSTRAINT thread_replies_event_v2_check;

COMMIT;
