-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Adds routes.message_layout, the message layout of a Route's own (route.message_layout, C-38.FR-1, FR-2): the order of
-- the four movable blocks, the fields and the settings of the blocks and of the other links, as JSON. Null while the
-- Route follows Muster's default, which is never stored, so that it follows later releases; the application resolves
-- it on every read, as it computes routes.message_labels while that is null. The routes package checks a layout before
-- it stores one (C-38.FR-4); no CHECK reads the JSON.
-- Expand only, nothing is backfilled: every existing Route follows Muster's default. A replica without this migration
-- that still runs during a rolling update neither reads nor writes the column, so a Route it saves keeps the layout it
-- had, and it renders the layout of its own version. One transaction: a nullable column without a default is a change
-- of the catalog only, and no CHECK is replaced.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE routes ADD COLUMN IF NOT EXISTS message_layout jsonb;

COMMIT;
