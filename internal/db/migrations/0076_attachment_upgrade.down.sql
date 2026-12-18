-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE open_group_updates DROP COLUMN webhook_reach_checked;
ALTER TABLE attachment_drain DROP COLUMN registered;

COMMIT;
