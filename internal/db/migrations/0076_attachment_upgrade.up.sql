-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- A deletion may have created the row before the first upgraded replica registers.
ALTER TABLE attachment_drain ADD COLUMN registered boolean NOT NULL DEFAULT false;

-- A pending Team change from an older replica still needs its webhook conditions checked.
ALTER TABLE open_group_updates ADD COLUMN webhook_reach_checked boolean NOT NULL DEFAULT false;

COMMIT;
