-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0060_user_theme.up.sql. The theme each User chose is lost, and every User follows the system again after up.
-- Up again works.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE users DROP COLUMN theme;

COMMIT;
