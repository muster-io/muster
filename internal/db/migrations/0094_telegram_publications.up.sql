-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE deliveries ADD COLUMN telegram_channel_chat_id bigint,
                       ADD COLUMN telegram_discussion_chat_id bigint;
ALTER TABLE thread_replies ADD COLUMN telegram_discussion_chat_id bigint;

-- A numeric permalink is stronger evidence than the current setting.
-- A username can be reassigned. A response may arrive after a save.
-- Pass no permalink for the independently addressed discussion group.
CREATE FUNCTION telegram_chat_matches(original bigint, expected bigint, revision bigint,
                                      modified timestamptz, started timestamptz,
                                      permalink text, post_id text) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
        WHEN expected IS NULL OR expected = 0 THEN false
        WHEN original IS NOT NULL THEN original = expected
        WHEN permalink ~ '^https://t[.]me/c/[0-9]+/[0-9]+$' THEN
            expected::text LIKE '-100%' AND post_id IS NOT NULL
            AND permalink = 'https://t.me/c/' || substr(expected::text, 5) || '/' || post_id
        ELSE revision = 1 OR coalesce(modified < started, false)
    END
$$;

-- The previous writer knows how to clear a post for a new Publication,
-- but it cannot clear the corresponding chat IDs.
CREATE FUNCTION reset_telegram_publication() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.telegram_channel_chat_id := NULL;
    NEW.telegram_discussion_chat_id := NULL;
    RETURN NEW;
END;
$$;

CREATE TRIGGER reset_telegram_publication
BEFORE UPDATE OF message_id ON deliveries
FOR EACH ROW WHEN (NEW.message_id IS NULL AND
    (OLD.telegram_channel_chat_id IS NOT NULL OR OLD.telegram_discussion_chat_id IS NOT NULL))
EXECUTE FUNCTION reset_telegram_publication();

COMMIT;
