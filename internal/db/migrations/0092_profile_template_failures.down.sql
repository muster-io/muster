-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- Leave the compatible Route summary in place for the previous reader.
DROP TRIGGER reset_profile_template_projection ON routes;
DROP FUNCTION forget_profile_template_projection();
ALTER TABLE routes DROP COLUMN template_error_generation;
DROP TABLE profile_template_projections;
DROP TABLE profile_template_failures;
DROP TABLE profile_template_results;
DROP SEQUENCE profile_template_attempt;

COMMIT;
