-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Adds pages.outside_working_hours, whether a Page was made outside the Working hours of its run's chain — those of
-- the owning Team the chain had when the run started, else the Organization's (C-25.FR-9, P-73) — with the Working
-- hours of that moment, so that a later change of them changes no past count (C-40.FR-6, AC-4). It is not the skip
-- reason outside_working_hours of a step limited to Working hours: a step skipped makes no Page. groups writes it with
-- every Page, true or false. Nothing is backfilled: a Page made before this migration keeps null, which the dashboard
-- counts as inside Working hours, and the earliest Page with a value is the moment from which the count holds.
-- Expand only: a replica without this migration that still runs during a rolling update neither reads nor writes the
-- column, and its Pages keep null. One transaction: a nullable column without a default is a change of the catalog
-- only, and no CHECK is replaced.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE pages ADD COLUMN outside_working_hours boolean;

COMMIT;
