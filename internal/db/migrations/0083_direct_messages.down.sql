-- SPDX-License-Identifier: AGPL-3.0-only
-- Copyright The Muster Authors
BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '5min';

DROP TABLE direct_messages;
DELETE FROM timeline_entries WHERE direct_page_id IS NOT NULL;
ALTER TABLE timeline_entries DROP COLUMN direct_page_id;
DELETE FROM pages WHERE kind = 'direct_message';
ALTER TABLE pages
    DROP COLUMN direct_connection_id,
    DROP CONSTRAINT pages_kind_v2_check,
    DROP CONSTRAINT pages_reason_v3_check,
    ADD CONSTRAINT pages_kind_check CHECK (kind IN ('mention', 'call')),
    ADD CONSTRAINT pages_reason_v2_check CHECK (reason IN (
        'no_root_message', 'no_account_link', 'not_delivered', 'call_refused', 'call_unknown', 'call_budget_used',
        'no_confirmed_contact', 'gateway_deleted', 'gateway_broken'));
ALTER TABLE page_users
    DROP CONSTRAINT page_users_reason_v3_check,
    ADD CONSTRAINT page_users_reason_v2_check CHECK (reason IN (
        'no_root_message', 'no_account_link', 'not_delivered', 'call_refused', 'call_unknown', 'call_budget_used',
        'no_confirmed_contact', 'gateway_deleted', 'gateway_broken'));
COMMIT;
