-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER team_webhook_condition ON team_destinations;
DROP FUNCTION reset_team_webhook_condition();
ALTER TABLE team_destinations DROP COLUMN webhook_reach_checked;

COMMIT;
