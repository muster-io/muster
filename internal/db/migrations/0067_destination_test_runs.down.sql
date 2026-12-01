-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0067_destination_test_runs.up.sql. The runs going on are lost; their Test messages stay in the messengers.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TABLE destination_test_runs;

COMMIT;
