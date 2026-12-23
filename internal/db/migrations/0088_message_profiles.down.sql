-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Discard Message profiles and their settings. The previous Route presentation is untouched.

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DELETE FROM api_token_permissions WHERE permission IN ('message-profiles:read', 'message-profiles:write');
DELETE FROM role_permissions WHERE permission IN ('message-profiles:read', 'message-profiles:write');
DELETE FROM permissions WHERE name IN ('message-profiles:read', 'message-profiles:write');

ALTER TABLE organizations
    DROP COLUMN default_message_profile_id,
    DROP COLUMN message_status_styles,
    DROP COLUMN message_label_exclusions;
DROP TABLE message_profiles;

COMMIT;
