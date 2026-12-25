-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE deliveries ADD COLUMN telegram_channel_chat_id bigint,
                       ADD COLUMN telegram_discussion_chat_id bigint,
                       ADD COLUMN telegram_thread_revision bigint NOT NULL DEFAULT 0;
ALTER TABLE thread_replies ADD COLUMN telegram_discussion_chat_id bigint;

-- A numeric permalink is stronger evidence than the current setting.
-- A username can be reassigned. A response may arrive after a save.
-- Pass no permalink for the independently addressed discussion group.
-- Timestamps cannot establish which address was committed at the
-- sender's snapshot. A legacy address needs an unchanged Destination.
CREATE FUNCTION telegram_chat_matches(original bigint, expected bigint, unchanged boolean,
                                      permalink text, post_id text) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
        WHEN expected IS NULL OR expected = 0 THEN false
        WHEN original IS NOT NULL THEN original = expected
        WHEN permalink ~ '^https://t[.]me/c/[0-9]+/[0-9]+$' THEN
            expected::text LIKE '-100%' AND post_id IS NOT NULL
            AND permalink = 'https://t.me/c/' || substr(expected::text, 5) || '/' || post_id
        ELSE unchanged
    END
$$;

-- The previous writer knows how to clear a post for a new Publication,
-- but it cannot clear the corresponding chat IDs.
CREATE FUNCTION reset_telegram_publication() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.telegram_thread_revision := 0;
    NEW.telegram_channel_chat_id := NULL;
    NEW.telegram_discussion_chat_id := NULL;
    RETURN NEW;
END;
$$;

CREATE TRIGGER reset_telegram_publication
BEFORE UPDATE OF message_id ON deliveries
FOR EACH ROW WHEN (NEW.message_id IS NULL AND
    (NEW.telegram_channel_chat_id IS NOT NULL OR NEW.telegram_discussion_chat_id IS NOT NULL
     OR NEW.telegram_thread_revision <> 0))
EXECUTE FUNCTION reset_telegram_publication();

-- UPDATE OF fires even if a copy in a different chat has the same
-- number. An old writer cannot advance the revision. Preserve the
-- history, but never interpret its new anchor as an original legacy
-- row. A current writer explicitly keeping a Thread during a Root edit
-- must also keep the distinction between legacy and invalidated rows.
CREATE FUNCTION guard_telegram_thread() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.telegram_thread_revision = OLD.telegram_thread_revision THEN
        NEW.telegram_discussion_chat_id := NULL;
        NEW.telegram_thread_revision := OLD.telegram_thread_revision + 1;
    ELSIF NEW.telegram_discussion_chat_id IS NULL THEN
        NEW.telegram_thread_revision := OLD.telegram_thread_revision;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER guard_telegram_thread
BEFORE UPDATE OF thread_anchor_id, thread_chain_last_id ON deliveries
FOR EACH ROW WHEN (NEW.message_id IS NOT NULL AND NEW.thread_state <> 'none')
EXECUTE FUNCTION guard_telegram_thread();

COMMIT;
