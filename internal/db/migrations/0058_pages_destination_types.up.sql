-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Adds pages.destination_types, the types of the Destinations a Page by Mention writes its Thread replies in, each
-- once in alphabetical order (C-32.FR-8, FR-18, FR-19), which groups writes with the Page: empty for a call, which
-- writes no Thread reply, and for a Page that found no Destination (no_root_message). "How it went" and the Timeline
-- read them from there, and derive them from the Thread replies, as before, only for a Page whose column is null: one
-- written before this migration, or by a replica without it. Thread replies are deleted retention.alert_details after
-- they were created, while their Alert Group may stay open, so a Page that keeps its types no longer loses them then.
-- The second transaction fills the column of the Pages written before, from the Thread replies they still have: all of
-- a Page's replies are written in the transaction that writes the Page, at one time, so a Page has all of them or, once
-- the retention deleted them, none, and keeps null, which reads as empty either way. A Page with a reply still pending
-- past the retention and others deleted reads its pending one alone, as before.
-- Expand only: a replica without this migration that still runs during a rolling update neither reads nor writes the
-- column, and its Pages keep null, so they are read as before. The column is added in a transaction of its own, a
-- change of the catalog only, so that the lock it takes on pages is not held while the second one fills the column,
-- which takes only the locks of the rows it updates, as other writes do. Both run again: the column is added if it does
-- not exist and only null columns are filled, so once a failed fill left the schema dirty at 58 with the column, the
-- whole file runs again after the dirty flag is cleared.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE pages ADD COLUMN IF NOT EXISTS destination_types text[];

COMMIT;

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

UPDATE pages p
SET destination_types = x.types
FROM (
    SELECT r.org_id, r.page_id, array_agg(DISTINCT d.type ORDER BY d.type) AS types
    FROM thread_replies r
    JOIN destinations d ON d.org_id = r.org_id AND d.id = r.destination_id
    WHERE r.page_id IS NOT NULL
    GROUP BY r.org_id, r.page_id
) x
WHERE p.destination_types IS NULL AND p.org_id = x.org_id AND p.id = x.page_id;

COMMIT;
