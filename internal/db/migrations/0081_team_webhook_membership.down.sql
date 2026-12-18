-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TRIGGER joined_team_webhook_membership ON alert_group_teams;
DROP TRIGGER route_team_webhook_membership ON routes;
DROP FUNCTION sync_team_webhook_membership();

COMMIT;
