-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors

BEGIN;

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

-- A Team change may reuse an update or arrive while a worker has an earlier one.
-- For entries predating this migration (NULL), the update still carries the answer.
-- Inserts and changes from earlier replicas need the worker to evaluate the condition.
ALTER TABLE team_destinations ADD COLUMN webhook_reach_checked boolean;
ALTER TABLE team_destinations ALTER COLUMN webhook_reach_checked SET DEFAULT false;

CREATE FUNCTION reset_team_webhook_condition() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    NEW.webhook_reach_checked := false;
    RETURN NEW;
END;
$$;

CREATE TRIGGER team_webhook_condition
    BEFORE UPDATE OF severity_condition ON team_destinations
    FOR EACH ROW WHEN (OLD.severity_condition IS DISTINCT FROM NEW.severity_condition)
    EXECUTE FUNCTION reset_team_webhook_condition();

COMMIT;
