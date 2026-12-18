-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER team_webhook_reach ON team_destinations;
DROP FUNCTION sync_team_webhook_reach();

COMMIT;
