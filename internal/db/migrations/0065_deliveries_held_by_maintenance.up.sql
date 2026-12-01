-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Migration 0065 adds deliveries.held_by_maintenance (C-34.FR-11): a delivery whose Root message is not published yet
-- and whose Alert Group a Maintenance window keeps back is pending and held, as a Storm's held ones are, so that only
-- the release publishes it; the Alert Group's own kept_back decides, the column keeps the queue. Every existing
-- delivery starts at false. deliveries_due_v2_idx, the claim of due deliveries, is replaced by deliveries_due_v3_idx,
-- which leaves the held deliveries out, so that a window that holds many Alert Groups costs the claims nothing; the
-- claims repeat NOT held_by_maintenance, a constant condition, so that custom and generic plans both use it.
-- Expand only: the column has a default. A replica of an earlier version that still runs during a rolling update
-- neither reads nor writes the column and keeps nothing back: it may claim and publish a held delivery, as it publishes
-- every Alert Group that a window keeps back, and claims through the new index only where its own conditions imply the
-- predicate, so it may read the due pending deliveries through another index or a bitmap scan and sort them, as 0038
-- notes for deliveries_due_v2_idx. The index is built in a transaction of its own, which holds the lock of deliveries
-- while it reads the table, under a lock_timeout of 5 seconds and a statement_timeout of 5 minutes, as 0053 to 0055
-- do, so that on a busy deliveries the migration fails fast instead of holding delivery behind its lock.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE deliveries ADD COLUMN held_by_maintenance boolean NOT NULL DEFAULT false;

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- Reconciliation claim: due work that no Maintenance window holds, Urgent first, then the edits that a change of
-- configuration alone made last.
CREATE INDEX deliveries_due_v3_idx ON deliveries (org_id, urgent DESC, configuration_only, next_attempt_at)
    WHERE state = 'pending' AND NOT held_by_maintenance;
DROP INDEX deliveries_due_v2_idx;

COMMIT;
