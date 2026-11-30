-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0061_pages_outside_working_hours.up.sql. The values of the Pages are lost: up again adds the column with null
-- on every Page, as for a Page made before it.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE pages DROP COLUMN outside_working_hours;

COMMIT;
