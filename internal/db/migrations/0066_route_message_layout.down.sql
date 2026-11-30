-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0066_route_message_layout.up.sql. The layouts of the Routes' own are lost: up again adds the column with null
-- on every Route, which then follows Muster's default.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE routes DROP COLUMN IF EXISTS message_layout;

COMMIT;
