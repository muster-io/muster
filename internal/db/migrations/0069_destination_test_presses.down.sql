-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0069_destination_test_presses.up.sql. The presses of the runs going on are lost; the runs stay.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TABLE destination_test_presses;

COMMIT;
