-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Adds users.theme, the theme of the web UI a User chose in their profile (C-39.FR-1, FR-2): system, which follows
-- the browser's prefers-color-scheme, light or dark. Every User reads system until they choose, the Users of an
-- identity provider included; nothing is backfilled. It is the person's preference alone: no Organization setting and
-- no Admin operation sets it, and a Service account, which is not in this table, has none.
-- Expand only: a replica without this migration that still runs during a rolling update neither reads nor writes the
-- column, so that a profile it saves keeps the theme already there, and a User it creates reads system. One
-- transaction: a NOT NULL column with a constant default is a change of the catalog, and its CHECK reads the rows of
-- users, a table of people, under the lock of the ALTER.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE users
    ADD COLUMN theme text NOT NULL DEFAULT 'system'
        CONSTRAINT users_theme_check CHECK (theme IN ('system', 'light', 'dark'));

COMMIT;
