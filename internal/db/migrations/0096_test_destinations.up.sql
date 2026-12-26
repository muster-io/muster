-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE destinations
    ADD COLUMN is_test boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT destinations_test_messenger_check
        CHECK (NOT is_test OR type IN ('mattermost', 'telegram', 'slack', 'bridge')) NOT VALID;

-- Even an Organization with no Destinations may have lost a registration
-- just before expansion. Its first supporting replica starts a full drain.
-- Only Organizations created after expansion get the expired cutoff.
ALTER TABLE message_profile_upgrade
    ADD COLUMN editor_ready boolean NOT NULL DEFAULT false,
    ADD COLUMN editor_since timestamptz,
    ADD COLUMN editor_legacy_at timestamptz NOT NULL DEFAULT '-infinity',
    ADD CONSTRAINT editor_ready_check
        CHECK (NOT editor_ready OR (phase = 'active' AND editor_since IS NOT NULL));
ALTER TABLE message_profile_upgrade ALTER COLUMN editor_since SET DEFAULT '-infinity';

-- In the active phase 0095 no longer tracks leases retained outside the
-- pending indexes. Invalidate an editor eligibility scan on a new or
-- changed such claim. Removing a claim can only postpone an attempt.
-- Do not upgrade the phase lock of an ordinary writer: presentation
-- changes take NO KEY UPDATE on the phase before locking queue rows.
ALTER TABLE message_profile_drain
    ADD COLUMN editor_claim_revision bigint NOT NULL DEFAULT 0;

CREATE FUNCTION track_editor_claim() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT FROM message_profile_upgrade u
               WHERE u.org_id = NEW.org_id AND u.phase = 'active' AND NOT u.editor_ready) THEN
        UPDATE message_profile_drain
        SET editor_claim_revision = editor_claim_revision + 1 WHERE singleton;
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER editor_retained_claim AFTER INSERT OR UPDATE OF state, lease_owner, lease_until ON deliveries
    FOR EACH ROW WHEN (NEW.lease_until IS NOT NULL AND NEW.state <> 'pending')
    EXECUTE FUNCTION track_editor_claim();
CREATE TRIGGER editor_retained_claim AFTER INSERT OR UPDATE OF state, lease_owner, lease_until ON thread_replies
    FOR EACH ROW WHEN (NEW.lease_until IS NOT NULL AND NEW.state NOT IN ('pending', 'collecting'))
    EXECUTE FUNCTION track_editor_claim();

-- The 0090 registration guard and 0095 removal trigger already take KEY
-- SHARE on the phase rows in Organization order. Record the actual result
-- of an upsert, including one from the previous binary. A returning reader
-- that lacks editor support closes the gate in its registration transaction.
CREATE FUNCTION track_editor_registration() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    legacy_at timestamptz;
    supported_at timestamptz;
    incompatible boolean := false;
    organization_id bigint;
BEGIN
    IF TG_OP <> 'INSERT' AND OLD.message_profile_phase < 3 THEN
        legacy_at := OLD.refreshed_at;
    END IF;
    IF TG_OP <> 'DELETE' THEN
        IF NEW.message_profile_phase >= 3 THEN
            supported_at := NEW.refreshed_at;
        ELSE
            incompatible := true;
            legacy_at := greatest(legacy_at, NEW.refreshed_at);
        END IF;
    END IF;
    FOR organization_id IN
        SELECT u.org_id FROM organizations o JOIN message_profile_upgrade u ON u.org_id = o.id
        WHERE incompatible OR u.editor_legacy_at < legacy_at
           OR (u.editor_since IS NULL AND supported_at IS NOT NULL)
        ORDER BY o.id FOR NO KEY UPDATE OF u
    LOOP
        UPDATE message_profile_upgrade u
        SET editor_ready = u.editor_ready AND NOT incompatible,
            editor_since = coalesce(u.editor_since, supported_at),
            editor_legacy_at = greatest(u.editor_legacy_at, legacy_at)
        WHERE u.org_id = organization_id;
    END LOOP;
    RETURN NULL;
END;
$$;

CREATE TRIGGER replica_editor_history AFTER INSERT OR UPDATE OR DELETE ON replicas
    FOR EACH ROW EXECUTE FUNCTION track_editor_registration();

COMMIT;

-- Release the expansion locks before scanning stored Destinations.
BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';
ALTER TABLE destinations VALIDATE CONSTRAINT destinations_test_messenger_check;
COMMIT;
