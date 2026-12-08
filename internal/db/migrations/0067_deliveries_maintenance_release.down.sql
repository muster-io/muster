-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0067_deliveries_maintenance_release.up.sql. The Thread replies of maintenance_ended, which no earlier version
-- knows, are deleted first, under thread_replies_event_v2_check of 0049 restored NOT VALID, so that no such reply is
-- written after the deletion, and validated in a second transaction; the CHECKs of 0067 and its columns are dropped in a
-- third, with alert_groups.created_kept_back. The mark of the Root messages published after a Maintenance window and
-- the reason of the deliveries withheld because their Alert Group resolved in one are lost: an earlier version shows
-- them as published and withheld; so is which Alert Groups were created kept back, which then count toward a Storm of
-- their Route once released, as before 0067. Up again works.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE thread_replies
    ADD CONSTRAINT thread_replies_event_v2_check CHECK (event IN (
        'alerts_added', 'alert_replaced', 'urgency_raised', 'reopened', 'snooze_ended', 'resolved', 'takeover',
        'unacknowledged', 'ack_timeout', 'reminder', 'auto_unacknowledged', 'notices_missed', 'paged')) NOT VALID;

DELETE FROM thread_replies WHERE event = 'maintenance_ended';

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE thread_replies VALIDATE CONSTRAINT thread_replies_event_v2_check;

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';

ALTER TABLE thread_replies DROP CONSTRAINT thread_replies_event_v3_check;

ALTER TABLE deliveries
    DROP CONSTRAINT deliveries_withheld_reason_check,
    DROP COLUMN withheld_reason,
    DROP COLUMN published_after_maintenance_at;

ALTER TABLE alert_groups DROP COLUMN created_kept_back;

COMMIT;
