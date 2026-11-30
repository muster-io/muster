-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
-- Reverts 0062_maintenance_windows.up.sql. The Maintenance windows are lost; Personal access tokens lose the
-- Permissions maintenance:read and maintenance:write. The Audit log entries about windows stay.

BEGIN;

SET LOCAL lock_timeout = '5s';

DELETE FROM api_token_permissions WHERE permission IN ('maintenance:read', 'maintenance:write');
DELETE FROM role_permissions WHERE permission IN ('maintenance:read', 'maintenance:write');
DELETE FROM permissions WHERE name IN ('maintenance:read', 'maintenance:write');

DROP TABLE maintenance_windows;

COMMIT;
