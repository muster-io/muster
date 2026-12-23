-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- C-44.FR-4. A previous writer can still create or edit a Route, including
-- the Default route. No backfill, delivery or change to the old columns.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE routes
    ADD COLUMN message_profile_id bigint,
    ADD COLUMN message_overrides jsonb,
    ADD CONSTRAINT routes_message_profile_fk FOREIGN KEY (org_id, message_profile_id)
        REFERENCES message_profiles (org_id, id) NOT VALID,
    ADD CONSTRAINT routes_message_overrides_check CHECK (jsonb_typeof(message_overrides) = 'object') NOT VALID;

COMMIT;

-- Release the expansion lock before scanning existing Routes.
BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

ALTER TABLE routes VALIDATE CONSTRAINT routes_message_profile_fk;
ALTER TABLE routes VALIDATE CONSTRAINT routes_message_overrides_check;

COMMIT;
