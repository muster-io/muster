-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0058_pages_destination_types.up.sql. Only the stored types are lost: "How it went" and the Timeline derive
-- them from the Thread replies again, so a Page whose replies the retention deleted reads without them. Up again fills
-- the column of the Pages that still have their replies.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE pages DROP COLUMN destination_types;

COMMIT;
