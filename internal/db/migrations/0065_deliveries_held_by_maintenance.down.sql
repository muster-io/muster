-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0065_deliveries_held_by_maintenance.up.sql. A delivery held by a Maintenance window is due again — due at
-- 'infinity' while held, it is made due at its last change, which is past — and claimed among the other pending
-- deliveries, so an Alert Group kept back is published by an earlier version, which keeps nothing back. Up again
-- works: every delivery starts at false.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

UPDATE deliveries SET next_attempt_at = updated_at WHERE held_by_maintenance AND next_attempt_at = 'infinity';

CREATE INDEX deliveries_due_v2_idx ON deliveries (org_id, urgent DESC, configuration_only, next_attempt_at)
    WHERE state = 'pending';
DROP INDEX deliveries_due_v3_idx;

ALTER TABLE deliveries DROP COLUMN held_by_maintenance;

COMMIT;
