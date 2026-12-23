-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TABLE alert_group_presentation_changes;
ALTER TABLE open_group_updates DROP COLUMN presentation_work;

COMMIT;
