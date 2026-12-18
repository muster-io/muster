-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- An earlier replica deletes its record before it finishes HTTP requests, including
-- changes to Route entries that can publish a Root message without calling SaveGroup.
-- Keep just the most recent real-clock refresh. Removing a record must neither shorten
-- nor restart the period in which that replica blocks Attach.
CREATE TABLE attachment_drain (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    refreshed_at timestamptz NOT NULL
);

CREATE FUNCTION remember_attachment_drain() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO attachment_drain (refreshed_at) VALUES (OLD.refreshed_at)
    ON CONFLICT (singleton) DO UPDATE SET refreshed_at = EXCLUDED.refreshed_at
    WHERE attachment_drain.refreshed_at < EXCLUDED.refreshed_at;
    RETURN NULL;
END;
$$;

CREATE TRIGGER replicas_attachment_drain
    AFTER DELETE ON replicas
    FOR EACH ROW WHEN (NOT OLD.supports_attachments)
    EXECUTE FUNCTION remember_attachment_drain();

COMMIT;
