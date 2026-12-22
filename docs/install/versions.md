# Requirements and tested versions

What Muster needs, which versions it was checked against, how its own versions are numbered, and how to verify that a
release you download is the one the project built. "Tested" means different things for different rows, so each row says
which.

- **CI** means an automated job that runs on the project's pull requests or nightly, and fails the build.
- **Development stand** means a person ran the behaviour against a real server of that version and recorded what it did,
  but no job repeats it. These facts are the ground the messenger and Alertmanager features rest on; the fake servers
  that CI uses imitate them.

## Requirements

**PostgreSQL**
:   14 or newer, directly or or through a pooler whose session connection is session-capable. Nothing else
    stateful: no Redis, no queue. See [The database](database.md).

**Where Muster runs**
:   Binaries and container images for Linux; binaries also for macOS; both on amd64 and arm64. The container image is
    `linux/amd64` and `linux/arm64`. The [Quick start](../quick-start.md) needs Docker with the Compose plugin.

**Kubernetes**
:   1.30 or newer, for the [Helm chart](helm.md).

**A browser**
:   For the web UI, one that keeps a `Secure` cookie: over HTTPS, or on `localhost`. See
    [Sign-in needs HTTPS or localhost](../sign-in/index.md#sign-in-needs-https-or-localhost).

## Tested versions

PostgreSQL
:   14 and 17 in **CI**: `make test-integration` runs the integration tests on both, in containers, on every pull
    request. The compose example and the development database run PostgreSQL 17.

Kubernetes and Helm
:   Kubernetes 1.33.0 in **CI**: `make helm-check` lints the chart, renders it with the values files of the repository
    and validates the result strictly against the schemas of 1.33.0. Helm v4.3.0 does the rendering, and also packages
    the chart for a release. Nothing is run in a cluster by CI, and other versions from 1.30 are not checked.

Alertmanager
:   v0.34.1 on a **development stand**, with Prometheus v3.15.0 and vmalert v1.153.0: how it repeats, groups, restarts
    and truncates is measured there. Other versions of Alertmanager send the same webhook; if one behaves differently,
    the [Snapshot semantics](../concepts/snapshot-semantics.md) page and the Heartbeat are how you notice.

Grafana
:   OSS 13.2.4 on a **development stand**, as one instance on SQLite and as a pair of replicas on PostgreSQL 17, through
    the webhook contact point of its built-in Alertmanager. See [Connect Grafana](../integrations/grafana.md).

Mattermost
:   11.2.2, a test server on the **development stand**, through REST API v4 with a bot account. CI runs the same
    behaviour against a fake Mattermost server. See [Mattermost](../messengers/mattermost.md).

Slack
:   Slack's cloud Web API and Socket Mode, on a **development stand**: a free workspace with a test app and a test
    channel. CI runs against a fake. See [Slack](../messengers/slack.md).

Telegram
:   The cloud Bot API 10.3, on a **development stand**, with a test bot and a test channel. CI runs against a fake. See
    [Telegram](../messengers/telegram.md).

The web UI
:   Its component tests and its end-to-end tests run in Chromium in **CI**. Other browsers are not tested.

## Version numbers

Muster's versions are `0.N.x`, and 1.0 is a long way off.

- **`0.N` is layer N of the [roadmap](https://github.com/muster-io/muster#roadmap).** L1, Alert Groups in messengers,
  is `0.1.x`; L2, on-call, is `0.2.x`; L3 will be `0.3.x`, and so on. Layer N+1 starts with the release `0.(N+1).0`,
  which the maintainers set with release-please's `release-as`.
- **`0.N.x` releases bring fixes and small changes**, and nothing that breaks an installation: settings, the API under
  `/api/v1` and the database keep working without a change on your side.
- **Breaking changes come only with the next layer's minor version**, and its release notes say what to change before
  you upgrade. See [Upgrades](../operations/upgrades.md) for how to upgrade.

## Upgrade notes

After a recovery from a failed migration below, run [`muster doctor`](../operations/cli.md#muster-doctor): its `schema`
line is `WARN` while migrations remain, `OK` once `muster migrate` or a replica's start has applied them, and `FAIL`
while the schema is still dirty.

0.2.4
:   Migration 0068 adds the step-by-step tests of Destinations, one row per test going on, which a test deletes when
    it ends or an hour after its last step. It is expand only: the table is new and empty, and a 0.2.3 replica that
    still runs during a rolling update neither reads nor writes it. It runs in one transaction under a `lock_timeout`
    of 5 seconds and a `statement_timeout` of 5 minutes; a failure leaves nothing of it, but the schema recorded as
    dirty at version 68. To recover, with the same database role as Muster, run
    `UPDATE schema_migrations SET version = 67, dirty = false;` and start the replica again, or run `muster migrate`.

    Migration 0069 adds the presses on the Test messages of those tests that reached Muster, which go with their test.
    It is expand only too, runs under the same timeouts, and a failure leaves the schema dirty at version 69: recover
    with `UPDATE schema_migrations SET version = 68, dirty = false;` the same way.

    Migration 0070 adds Attach and Detach: the main Alert Group an Alert Group is attached to and the one it resolved
    with, none after the upgrade, the other Alert Group of their Timeline entries and the person whose Command an
    attached Alert Group followed, and the Permission
    `alert-groups:attach`, which Admins and Responders get. Roles get it at once; a Personal access token keeps the
    Permissions it was issued with, so issue a new one to attach. It is expand only: a 0.2.3 replica that still runs
    during a rolling update neither reads nor writes the new columns, and every row it writes satisfies the widened
    CHECKs. It runs in four transactions under a `lock_timeout` of 5 seconds: the first adds the columns, the foreign
    keys and the new CHECKs, the second builds two small partial indexes on `alert_groups` under a `statement_timeout`
    of 5 minutes, the third validates the foreign keys and the CHECKs, the fourth drops the CHECKs they replace. A
    failure leaves the schema recorded as dirty at version 70. Stop the replicas and any migration process before
    recovering. Use the same database role as Muster.

    1. In `psql`, confirm that the version is 70 and dirty, then check whether the first transaction took effect.

        ```sql
        SELECT version, dirty FROM schema_migrations;
        ```

        ```sql
        SELECT count(*) FROM information_schema.columns
         WHERE table_schema = current_schema() AND table_name = 'alert_groups' AND column_name = 'attached_to_id';
        ```

    2. If the count is 0, transaction one rolled back. Restore the version that includes the Destination tests.

        ```sql
        UPDATE schema_migrations SET version = 69, dirty = false WHERE version = 70 AND dirty;
        ```

    3. If the count is 1, run the following as a script with `psql -X -v ON_ERROR_STOP=1 -f recovery.sql`.
       If a statement fails, stop, correct the error and repeat from step 1. The last transaction clears the dirty
       mark only after the constraints have been validated and the old ones dropped.

        ```sql
        BEGIN;
        SET LOCAL lock_timeout = '5s';
        SET LOCAL statement_timeout = '5min';
        CREATE INDEX IF NOT EXISTS alert_groups_attached_to_idx
            ON alert_groups (org_id, attached_to_id) WHERE attached_to_id IS NOT NULL;
        CREATE INDEX IF NOT EXISTS alert_groups_resolved_with_idx
            ON alert_groups (resolved_with_id) WHERE resolved_with_id IS NOT NULL;
        COMMIT;

        BEGIN;
        SET LOCAL lock_timeout = '5s';
        SET LOCAL statement_timeout = '5min';
        ALTER TABLE alert_groups VALIDATE CONSTRAINT alert_groups_attached_to_id_fkey;
        ALTER TABLE alert_groups VALIDATE CONSTRAINT alert_groups_resolved_with_id_fkey;
        ALTER TABLE alert_groups VALIDATE CONSTRAINT alert_groups_attached_to_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_v6_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_kind_v6_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_event_v5_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_v5_check;
        ALTER TABLE webhook_events VALIDATE CONSTRAINT webhook_events_event_v6_check;
        ALTER TABLE thread_replies VALIDATE CONSTRAINT thread_replies_event_v4_check;
        COMMIT;

        BEGIN;
        SET LOCAL lock_timeout = '5s';
        SET LOCAL statement_timeout = '5min';
        ALTER TABLE timeline_entries DROP CONSTRAINT IF EXISTS timeline_entries_event_v5_check,
            DROP CONSTRAINT IF EXISTS timeline_entries_event_kind_v5_check,
            DROP CONSTRAINT IF EXISTS timeline_entries_system_event_v4_check,
            DROP CONSTRAINT IF EXISTS timeline_entries_system_v4_check;
        ALTER TABLE webhook_events DROP CONSTRAINT IF EXISTS webhook_events_event_v5_check;
        ALTER TABLE thread_replies DROP CONSTRAINT IF EXISTS thread_replies_event_v3_check;
        UPDATE schema_migrations SET dirty = false WHERE version = 70 AND dirty;
        COMMIT;
        ```

    4. Start the 0.2.4 replica again, or run `muster migrate`.

    Migration 0071 lets each replica record whether it can handle attachments. During a rolling update, a 0.2.3
    replica could resolve a main Alert Group and leave its attached Alert Groups open. During the update, 0.2.4
    returns `409` `attachment_upgrade_in_progress` for Attach, including bulk Attach, without changing any
    Alert Group. Other Commands and ingestion continue. Migration 0075 keeps the time of the last refresh by an
    older replica, even after it takes itself off the list of live replicas. This lets it finish requests such as
    Route changes before the first Attach. An older replica might have removed its record before migration
    0075. On an installation with Alert Groups, the first 0.2.4 replica therefore also allows two minutes for
    those requests from its own start. Retry two minutes after the upgrade finishes. Later restarts of 0.2.4
    do not start a new wait.

    Migration 0072 checks the status, Owner and Snooze end of both sides of an attachment at commit. An older
    replica may still be finishing a request after its record has gone. If it changes just one side, the transaction
    rolls back. An HTTP Command on that replica can return `500`. Check the Alert Group and retry the Command on
    an upgraded replica if still needed.

    Migration 0073 keeps the ids of the Alert Group and Destination when retention removes outgoing webhook events.
    A webhook in mode `events` or `both` can then keep receiving the Alert Group's events. An unconditional
    Route or Team entry restores delivery even when retention removed the events before the upgrade. For a
    conditional entry, Muster cannot recover earlier eligibility if those events were its only record.

    Migration 0074 marks a webhook that loses its last Route or Team entry inactive for the Alert Group. It also
    protects the Alert Group if an older replica finishes a Command such as Add Note that leaves the status
    unchanged. If it returns `500`, check for the Note and retry on the upgraded replica if needed.

    Migration 0076 records the first registration separately from earlier replicas leaving. A change of a
    Team's Destinations also records whether the save checked the webhook conditions. A worker can still
    process changes queued by 0.2.3.

    Migration 0077 also records the check on the Team entry. If the condition changes while an update is
    waiting or a worker holds its lease, the worker reads the result for the current entry.

    Migration 0078 checks the condition in the same transaction on both 0.2.3 and 0.2.4. The 0.2.4 worker
    respects this check even if Severity falls before it runs. A 0.2.3 worker still tests the current level
    when it runs and can publish a Root message after a fall. To avoid this, change Team webhook entries
    after all replicas have upgraded.

    Migration 0079 keeps an outgoing webhook eligible for subsequent events if an earlier replica queues
    a rise to critical after the webhook was removed and added back with the critical condition.

    Migration 0080 checks existing webhook recipients again at commit when either version changes a Route
    entry. Removing the last entry stops new events. Returning with an unmet condition does not resume them.

    Migration 0081 checks existing pairs when a Team joins an Alert Group or delivery to its Teams
    changes on the Route. A matching Team entry can restore the webhook even on an earlier replica.

    Migration 0082 adds the Organization's direct messages setting, on by default, and records which Bridge bot
    received an Account link token. Existing links have no record of an inbound message. This migration only adds
    columns and triggers. **Wait for every replica to upgrade** before changing the setting or adding a direct
    message to a Notification rule. An earlier replica ignores the setting and can skip the action. The default
    rules stay unchanged.

    Migrations 0071 to 0082 each run in a single transaction with a `lock_timeout` of 5 seconds and a
    `statement_timeout` of 5 minutes. If the version is dirty, stop the replicas and any migration process.
    Use the same database role and schema as Muster. Check `SELECT version, dirty FROM schema_migrations;`
    and inspect only the objects of the dirty version in `psql` against its migration file.

    - **71**. Check `\d replicas` for `supports_attachments` of type boolean, not null, default false.
    - **72**. Check `\df+ check_attachment_state` and `\d alert_groups` for the function and the constraint
      trigger `alert_groups_attachment_state_check`, deferrable and initially deferred.
    - **73**. Check `\d webhook_reach`, `\df+ keep_webhook_reach` and `\d webhook_events` for the table with
      its keys, the function and the statement trigger `webhook_events_keep_reach`.
    - **74**. Check `\d webhook_reach` for `active` of type boolean, not null, default true. Check
      `\df+ check_attachment_writer` and `\d alert_groups` for the function and the trigger
      `alert_groups_attachment_writer_check`.
    - **75**. Check `\d attachment_drain`, `\df+ remember_attachment_drain` and `\d replicas` for the table,
      the function and the trigger `replicas_attachment_drain`.
    - **76**. Check `\d attachment_drain` for `registered` and `\d open_group_updates` for `webhook_reach_checked`.
      Both columns have type `boolean`, `NOT NULL` and default `false`.
    - **77**. Check `\d team_destinations` for the nullable boolean `webhook_reach_checked` with default
      `false` and the trigger `team_webhook_condition`. Check `\df+ reset_team_webhook_condition` for its function.
    - **78**. Check `\d team_destinations` for the trigger `team_webhook_reach` and
      `\df+ sync_team_webhook_reach` for its function.
    - **79**. Check `\d webhook_events` for the trigger `webhook_events_legacy_rise` and
      `\df+ remember_legacy_webhook_rise` for its function.
    - **80**. Check `\d route_destinations` for the trigger `route_webhook_reach` with
      `DEFERRABLE INITIALLY DEFERRED` and `\df+ sync_route_webhook_reach` for its function.
    - **81**. Check `\d routes` for `route_team_webhook_membership` and `\d alert_group_teams` for
      `joined_team_webhook_membership`, both `DEFERRABLE INITIALLY DEFERRED`. Check
      `\df+ sync_team_webhook_membership` for their function.
    - **82**. Check `\d organizations` for `direct_messages` (boolean, default true) and `\d connections` for
      `bridge_bot_version` (bigint, default 1), both non-null. Check the nullable bigint columns
      `account_link_requests.bridge_bot_version` and `account_links.bridge_inbound_bot_version`. Check the triggers
      `connections_change_bridge_bot` and `account_links_clear_bridge_inbound_bot` and their functions
      `change_bridge_bot` and `clear_bridge_inbound_bot`.

    If **none** of that migration's objects exist, correct the cause of the failure and roll the version back one.
    If **all** exist and match the migration, the transaction committed before the flag cleared. Keep the version.
    If the objects are incomplete or differ, stop and investigate before changing the version. For example, for
    dirty version 71, run **only one** of the following statements. Substitute 72 to 82 for 71 in the condition
    when recovering those versions.

    If no objects exist, run

    ```sql
    UPDATE schema_migrations SET version = version - 1, dirty = false WHERE version = 71 AND dirty;
    ```

    If all objects match, run

    ```sql
    UPDATE schema_migrations SET dirty = false WHERE version = 71 AND dirty;
    ```

    Confirm one row changed before running `muster migrate`.

    Migration 0083 adds Pages by direct message. The rollout limits under migration 0085 apply.
    Earlier replicas can still write Pages but cannot stop or queue direct messages. The migration has three
    transactions, each with a 5 second lock timeout and a 5 minute statement timeout.

    For dirty version 83 stop the replicas and the migration process. Check `\d direct_messages`,
    `\d pages`, `\d page_users` and `\d timeline_entries` against `0083_direct_messages.up.sql`.
    If none of the new objects exist, correct the failure and use the rollback statement above for version 83.
    If the first transaction committed, the new table and indexes, `direct_connection_id`, `direct_page_id`
    and new constraints exist. If any new constraints are marked `NOT VALID`, run the second transaction
    of the migration to validate them. If the old `pages_kind_check`, `pages_reason_v2_check` and
    `page_users_reason_v2_check` still exist, run the third transaction to remove them. Investigate any other
    combination before proceeding. Once all changes match the completed migration, clear the dirty flag for
    version 83 as above. Run `muster migrate` and confirm version 87 is clean before restarting.

    Migration 0084 adds `telegram_chat_holds` for Telegram rate limits in one transaction. A running replica on
    schema 83 can continue to write Pages while upgrading. It cannot observe these chat holds.
    If version 84 is dirty, stop the replicas and check the
    table and its indexes against `0084_telegram_chat_holds.up.sql`. If the transaction rolled back, correct the
    failure and use the rollback statement above for version 84. If it committed, clear the dirty flag for
    version 84. Run `muster migrate` and confirm a clean version 87 before restarting.

    Migration 0085 adds `snooze_button_seconds` and `snooze_buttons_confirmed` to `direct_messages` in one
    transaction with a 5 second lock timeout and a 5 minute statement timeout. A running replica on schema 84
    can still send a Page. The `direct_messages_settle_earlier_send` trigger handles an Alert Group changing
    while that replica sends, scheduling the edit only on delivery with the original link still present.
    Once all replicas have upgraded, Acknowledge works on those earlier messages.
    Snooze needs a message sent by an upgraded replica so Muster can check the duration shown on the button.

    **Do not add the Direct message action to Notification rules on intermediate builds.** Wait for
    the release with the complete direct message capability (C-43). Upgrade the database to schema
    87 or later and run that release or a later one on every replica before adding the action.

    Schema 85 cannot detect a replacement bot on the same Connection. The later migration 0087
    lets upgraded senders record the bot revision for each new direct message. It cannot recover
    that revision for messages sent by earlier replicas. **Do not replace the bot on a Connection
    with direct messages that lack a recorded bot revision**, even after upgrading.

    If version 85 is dirty, stop the replicas and the migration process. Check the two columns and trigger
    with `\d direct_messages` and the function with `\sf settle_earlier_direct_send` against
    `0085_direct_snooze_buttons.up.sql`. If all four objects are absent, correct the failure and use the
    rollback statement above for version 85. If all four match the migration, clear the dirty flag for version 85.
    Investigate any other combination before proceeding. Run `muster migrate` and confirm version 87 is
    clean before restarting.

    Migration 0086 adds the nullable `bridge_bot_version` to `direct_messages` in one transaction with a
    5 second lock timeout and a 5 minute statement timeout. Earlier replicas leave the column null.
    Finish upgrading all replicas before enabling Pages through a Bridge. A replacement bot cannot
    retry or edit a Page sent through the previous bot or accept its buttons.

    If version 86 is dirty, stop the replicas and the migration process. Check `\d direct_messages`
    against `0086_direct_bridge_bot.up.sql`. If the column is absent, correct the failure and use the
    rollback statement above for version 86. If the column matches, clear the dirty flag for version 86.
    Investigate any other result before proceeding. Run `muster migrate` and confirm version 87 is clean
    before restarting.

    Migration 0087 records unreachable Account links in one transaction with a 5 second lock timeout and a
    5 minute statement timeout. A running replica on schema 86 can still relink an account and clear the mark.
    Only upgraded senders record reachability and the versions needed for a button press to clear the mark.
    A Bridge replay can clear a mark only if the sender recorded the refusal version before the first offer
    and no later refusal has changed it.

    If version 87 is dirty, stop the replicas and the migration process. Check `\d account_links` for the four
    columns, constraint and trigger, `\sf relink_direct_messages` for its function, `\d connections` for
    `direct_bot_version` and its trigger, `\sf change_direct_bot` for its function and `\d direct_messages` for
    the three new version columns against `0087_account_links_direct_unreachable.up.sql`. If all additions are absent,
    correct the failure and use the rollback statement above for version 87. If all match, clear the dirty
    flag for version 87. Investigate any other result before proceeding. Run `muster migrate` and confirm
    version 87 is clean before restarting.

    A 0.2.3 replica that starts after these migrations refuses schema 87 with `schema_too_new`, so going back to 0.2.3
    needs the database backup taken before the upgrade, as [Upgrades](../operations/upgrades.md) describes.

0.2.3
:   Migration 0063 adds the Maintenance windows of Integrations, Routes and Teams, none after the upgrade, and the
    Permissions `maintenance:read`, which every Role gets, and `maintenance:write`, which Admins and Responders get.
    Roles get them at once; a Personal access token keeps the Permissions it was issued with, so issue a new one to
    reach the windows. It is expand only: a 0.2.2 replica that still runs during a rolling update neither reads nor
    writes the table. It runs in one transaction under a `lock_timeout` of 5 seconds and a `statement_timeout` of 5
    minutes; a failure leaves nothing of it, but the schema recorded as dirty at version 63. To recover, with the same
    database role as Muster, run `UPDATE schema_migrations SET version = 62, dirty = false;` and start the replica
    again, or run `muster migrate`.

    Migration 0064 adds the start and the end of each Maintenance window as timers that any replica fires, and the
    work rows they leave for the window's Alert Groups, none after the upgrade; windows opened on an earlier `edge`
    image get the timers of their start and their end, unless they were closed early or already released. It is
    expand only: a 0.2.2 replica that still runs during a rolling update neither writes nor claims them, as it claims
    only the kinds it knows. It runs in three transactions under a `lock_timeout` of 5 seconds: the first adds the
    columns, the unique indexes and the new CHECKs of `timers` and `open_group_updates`, the second validates them,
    the third drops the CHECKs they replace. The first builds a unique index on `timers` while it holds the table's
    lock, for at most its `statement_timeout` of 5 minutes, so an installation with a large `timers` table can expect
    its timers to pause briefly while it runs. A failure leaves the schema recorded as dirty at version 64. To
    recover, with the same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.columns
         WHERE table_schema = current_schema() AND table_name = 'timers' AND column_name = 'maintenance_window_id';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 63, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE timers VALIDATE CONSTRAINT timers_maintenance_window_id_fkey;
        ALTER TABLE timers VALIDATE CONSTRAINT timers_kind_v4_check;
        ALTER TABLE timers VALIDATE CONSTRAINT timers_subject_v4_check;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_maintenance_window_id_fkey;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_kind_v10_check;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_maintenance_window_scope_check;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_cause_check;
        ALTER TABLE timers DROP CONSTRAINT IF EXISTS timers_kind_v3_check;
        ALTER TABLE timers DROP CONSTRAINT IF EXISTS timers_subject_v3_check;
        ALTER TABLE open_group_updates DROP CONSTRAINT IF EXISTS open_group_updates_kind_v9_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.3 replica again, or run `muster migrate`.

    Migration 0065 records which Alert Groups Maintenance windows keep back, and by which windows: none after the
    upgrade, as every existing Alert Group reads not kept back. The Timeline gains the lifecycle events
    `maintenance_started` and `maintenance_ended`, and outgoing webhooks in events mode may receive them. It is expand
    only: a 0.2.2 replica that still runs during a rolling update neither reads nor writes the new column and table,
    and delivers every Alert Group as before. It runs in four transactions, each under a `lock_timeout` of 5 seconds
    and the first three also under a `statement_timeout` of 5 minutes: the first adds the column, the table and the new
    CHECKs of the Timeline and of the outgoing webhook events, the second builds an index of `alert_groups` while it
    holds the table's lock, so an installation with many Alert Groups can expect their processing to pause briefly
    while it runs, the third validates the CHECKs and the fourth drops those they replace. A failure leaves the schema
    recorded as dirty at version 65. To recover, with the same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.columns
         WHERE table_schema = current_schema() AND table_name = 'alert_groups' AND column_name = 'kept_back';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 64, dirty = false;`.
    3. If it returns 1, finish the other transactions and clear the mark:

        ```sql
        CREATE INDEX IF NOT EXISTS alert_groups_kept_back_idx ON alert_groups (org_id, route_id, id)
            WHERE kept_back AND status <> 'resolved';
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_v5_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_kind_v5_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_event_v4_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_v4_check;
        ALTER TABLE webhook_events VALIDATE CONSTRAINT webhook_events_event_v5_check;
        ALTER TABLE timeline_entries DROP CONSTRAINT IF EXISTS timeline_entries_event_v4_check;
        ALTER TABLE timeline_entries DROP CONSTRAINT IF EXISTS timeline_entries_event_kind_v4_check;
        ALTER TABLE timeline_entries DROP CONSTRAINT IF EXISTS timeline_entries_system_event_v3_check;
        ALTER TABLE timeline_entries DROP CONSTRAINT IF EXISTS timeline_entries_system_v3_check;
        ALTER TABLE webhook_events DROP CONSTRAINT IF EXISTS webhook_events_event_v4_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.3 replica again, or run `muster migrate`.

    Migration 0066 lets a Maintenance window hold the Publication of an Alert Group it keeps back, none after the
    upgrade, as every existing delivery reads not held, and replaces the index the delivery worker claims due
    deliveries through by one that leaves the held ones out. It is expand only: a 0.2.2 replica that still runs during a
    rolling update neither reads nor writes the new column and keeps nothing back, so it may publish an Alert Group
    that a window keeps back, and it may claim its due deliveries more slowly until it stops. It runs in two
    transactions, each under a `lock_timeout` of 5 seconds and a `statement_timeout` of 5 minutes: the first adds the
    column, the second builds the new index of `deliveries` while it holds the table's lock, so an installation with
    many deliveries can expect delivery to pause briefly while it runs, and drops the index it replaces. A failure
    leaves the schema recorded as dirty at version 66. To recover, with the same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.columns
         WHERE table_schema = current_schema() AND table_name = 'deliveries' AND column_name = 'held_by_maintenance';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 65, dirty = false;`.
    3. If it returns 1, finish the second transaction and clear the mark:

        ```sql
        CREATE INDEX IF NOT EXISTS deliveries_due_v3_idx
            ON deliveries (org_id, urgent DESC, configuration_only, next_attempt_at)
            WHERE state = 'pending' AND NOT held_by_maintenance;
        DROP INDEX IF EXISTS deliveries_due_v2_idx;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.3 replica again, or run `muster migrate`.

    Migration 0067 records what the release of an Alert Group that no Maintenance window keeps back any more does to
    its deliveries: the mark "Published after a Maintenance window" of its Root messages and the reason "resolved
    during a Maintenance window" of a delivery never posted, none after the upgrade, marks the Alert Groups created
    while a window kept them back, which count toward no Storm even once released, and lets a Thread reply say that
    the window ended. It is expand only: a 0.2.2 replica that still runs during a rolling update neither reads nor
    writes the new columns. It runs in three transactions under a `lock_timeout` of 5 seconds: the first adds the
    columns and the new CHECKs, the second validates them, the third drops the CHECK of the Thread replies they
    replace. A failure leaves the schema recorded as dirty at version 67. To recover, with the same database role as
    Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.columns
         WHERE table_schema = current_schema() AND table_name = 'deliveries' AND column_name = 'withheld_reason';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 66, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE deliveries VALIDATE CONSTRAINT deliveries_withheld_reason_check;
        ALTER TABLE thread_replies VALIDATE CONSTRAINT thread_replies_event_v3_check;
        ALTER TABLE thread_replies DROP CONSTRAINT IF EXISTS thread_replies_event_v2_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.3 replica again, or run `muster migrate`.

    A 0.2.2 replica that starts after these migrations refuses schema 67 with `schema_too_new`, so going back to
    0.2.2 needs the database backup taken before the upgrade, as [Upgrades](../operations/upgrades.md) describes.

0.2.2
:   Migration 0062 adds the message layout of a Route's own, `routes.message_layout`, null on every existing Route,
    which then follows Muster's default layout as before. It is expand only: a 0.2.1 replica that still runs during a
    rolling update neither reads nor writes the column, and the Root messages it renders keep the default layout.

0.2.1
:   Migration 0058 keeps with each Page the types of the Destinations of its Thread replies, which "How it went" and
    the Timeline name, for example in "no linked Mattermost or Telegram account". Thread replies are deleted
    `retention.alert_details` after they were written, also while their Alert Group stays open, and the Pages of 0.2.0
    lost their types then. The migration fills the types of the earlier Pages from the Thread replies they still have,
    in a transaction of its own after the one that adds the column, which locks only the Pages it updates; a Page
    whose replies were deleted already keeps none. It is expand only: a 0.2.0 replica that still runs during a rolling
    update neither reads nor writes the column, and the Pages it makes read as on 0.2.0. Each transaction runs under a
    `lock_timeout` of 5 seconds and a `statement_timeout` of 5 minutes. A 0.2.0 replica that starts after the
    migration refuses schema 58 with `schema_too_new`, so going back to 0.2.0 needs the database backup taken before
    the upgrade, as [Upgrades](../operations/upgrades.md) describes.

    Migration 0060 adds the theme of the web UI to each User's profile; every existing User reads `system`, which
    follows the browser as before. It is expand only: a 0.2.0 replica that still runs during a rolling update neither
    reads nor writes the column, and a profile it saves keeps the theme already there.

    Migration 0061 records on each Page whether it was made outside the Working hours of its Escalation chain. It is
    expand only and fills nothing: the Pages made before the upgrade, or by a 0.2.0 replica that still runs during a
    rolling update, keep no value, are never classified and count as inside Working hours.

0.2.0
:   **0.1.x can crash-loop on a Route with a line template.** On 0.1.4 and earlier, Muster panics when it re-renders
    the Root message of an Alert Group that has no Alerts to list on a Route with a
    [line template](../configure/messages-and-templates.md#what-you-can-change-and-what-you-cannot), for example at
    the end of a Grace period after a person resolved an Alert Group whose Alerts still fired. The timer fires again
    at every start, so the replica crash-loops. 0.2.0 fixes it: upgrade. Until you can, remove the line template from
    such Routes.

    The `route.urgent` setting of a Route and the Organization's "critical is Urgent"
    (`organization.critical_is_urgent`) no longer act: an Alert Group is Urgent exactly when its Severity level is
    critical, and a Route raises the level of its Alert Groups with its
    [Minimum severity](../concepts/routes-and-group-keys.md#minimum-severity).

    - Routes marked urgent got the Minimum severity critical, which also makes their Alert Groups critical, also for
      Severity conditions.
    - An Organization that had turned "critical is Urgent" off now sees its critical Alert Groups as Urgent: a rise to
      critical ends their Snoozes and, where `route.urgent_rise_removes_ack` is on, their acknowledgements.
    - Migration 0021 computes the Severity level and the urgency of the open Alert Groups and of their deliveries once,
      by the new rule: without lifecycle events or Mentions, without ending a Snooze or an acknowledgement, and without
      publishing anywhere new.
    - Urgency is read from the Severity level of every Alert Group, resolved ones included, while migration 0021
      computes the level only of the open ones. A resolved Alert Group whose Route was marked urgent now reads
      `urgent: false` unless its level is critical, and a resolved critical one of an Organization that had turned
      "critical is Urgent" off now reads `urgent: true`, so the `urgent` filter and the statistics over a period before
      the upgrade give other results than on 0.1.
    - `urgent` in the input of a Route and `critical_is_urgent` in the input of the Organization are optional. A Route
      request with `urgent: true` and no `minimum_severity`, as a 0.1 client sends it, sets the Minimum severity
      critical; `urgent: false`, `urgent` beside `minimum_severity`, and `critical_is_urgent` change nothing. Reads keep
      both until 0.3.0 removes them: `urgent` is `true` exactly when the Minimum severity is critical, and
      `critical_is_urgent` is always `true`.
    - Migration 0022 adds [Teams](../concepts/teams.md) and the Organization's Working hours: Monday to Friday, from
      the start of the working day to its end, `18:00`. The end must be later than the start on the same day, so an
      Organization whose working day started at 18:00 or later gets the end `23:59` — and one that started at 23:59,
      the latest time with no later end, the start `23:58`. Check the Organization's settings after the upgrade if
      yours did.
    - Migration 0023 adds the [button sets](../concepts/statuses-and-commands.md#button-sets): the Organization's
      shows every button, and every Destination follows it, so the Root messages show the buttons they showed before.
    - Migration 0024 adds the [Team label and Team matchers](../concepts/teams.md#which-alerts-belong-to-a-team). The
      Team label is `team` by default, and no Team exists after the upgrade: each Alert Group whose Alerts start
      firing with the label `team` after the upgrade records one Quiet `unknown_team_value` per value in its
      Timeline, and outgoing webhooks in events mode receive one extra event for each. Create the Teams, or change the
      Team label, to avoid it.
    - Migration 0025 adds [Schedules](../concepts/schedules.md) and the Permissions `schedules:read`,
      `schedules:write` and `schedule-overrides:write`. Roles get them at once; a Personal access token keeps the
      Permissions it was issued with, so issue a new one to reach Schedules with a token.
    - Migration 0026 adds the personal [iCal feeds](../concepts/schedules.md#ical-feed); no User has one after the
      upgrade.
    - Migration 0027 adds the [evaluation of the open Alert Groups](../concepts/teams.md#values-without-a-team) when
      a Team or the Team label is saved: creating a Team for a value of the Team label, or changing a Team's slug or
      Team matchers, or the Team label, adds the Team to the open Alert Groups whose firing Alerts it now picks, with a
      Quiet `team_joined`. It only adds, so the Alert Groups of Alerts that fired before the upgrade get their Teams
      the first time a Team is created, its slug or Team matchers change, or the Team label changes.
    - Migration 0028 adds the [gap alert](../concepts/schedules.md#gaps-and-the-internal-alert) of each Schedule,
      `by_default`: the main Schedule of each Team raises the Internal alert `MusterScheduleGap` for a gap now or within
      7 days.

    - **The Root messages have a new layout** for every Route, in Mattermost, Slack, Telegram and the body of a bridge:
      the title with the status as a word, the fields Severity, Route, Teams and Started, the summary and the
      description, one line of [Labels in the message](../configure/messages-and-templates.md#labels-in-the-message),
      the Alerts by the label that tells them apart, then the notices, the footer, the buttons and the links. The
      label sections and the expandable quote of 0.1 are gone; every other label stays on the Alert Group page. An
      open Alert Group's message changes to the new layout at its next edit. A Route with its own Root message
      template keeps its body, now under the title, the fields and the links; its built-in source, which "Custom"
      fills the editor with, changed too.
    - Migration 0029 adds "Labels in the message" of a Route, `routes.message_labels`, computed by default from the
      Group key without `alertname` and the severity label, then the Team label and `namespace`, and the description
      of an Alert Group, `alert_groups.description`, set once like its summary. An Alert Group created before the
      upgrade, or by a 0.1 replica during it, has none until a new Alert with a description joins it on 0.2.0, which
      sets it; until then its Root messages show no description.
    - Migration 0030 adds the claim of every entry of the Role mapping, with
      [subtrees](../sign-in/oidc-gitlab.md#3-map-groups-to-roles), and the
      [identity provider entries of Teams](../concepts/teams.md#membership-from-the-identity-provider). The Role mapping
      reads as before: every entry reads the groups claim, and an entry ending in `/*` now matches its subtree.
    - Migration 0031 lets a change of the Organization's severity label, Team label, Instance labels, time zone, start
      of the working day or first day of the week, and a rename of a Team, reach the open Alert Groups: their Root
      messages are edited once, Quietly, to show the new labels, start time, Snooze presets or name, instead of at each
      Alert Group's next change.
    - Migration 0032 adds the [Severity conditions](../concepts/routing-to-teams.md#severity-conditions) of the
      Destinations of Routes and Teams, "Also to the Teams from the label" of a Route, off, and the Destinations of the
      Teams, none. Every Destination of a Route has the condition `any`, so a Route delivers as before. Routes take and
      read `destination_entries`; `destination_ids` stays, derived from `destination_entries`, until 0.3.0 removes it: a
      request with only `destination_ids` keeps the condition of each Destination it keeps and gives a new one `any`.
      Outgoing webhooks in events mode may receive the new event `destination_joined`.
    - Migration 0033 adds the [contacts at Notification gateways](../messengers/notification-gateways.md#contact-for-calls-and-sms)
      and their confirmation codes; no data is migrated. It is expand only: a 0.1 replica, or one of a development image without it,
      reads and writes nothing of the new tables.
    - Migration 0034 adds the queue of calls through Notification gateways, the Timeline kind `escalation` with its
      events, the Mention `paged` and the Transport `gateway`; no data is migrated. It is expand only: a 0.1 replica,
      or one of a development image without it, writes none of the new tables and columns, and every row it writes
      satisfies the widened CHECKs. Outgoing webhooks in events mode may receive the new event `page_not_delivered`.
    - Migration 0035 keeps the signed action data of a call through a Notification gateway, with the id of the key that
      signed it, from its first attempt; no data is migrated. It is expand only: a 0.1 replica, or one of a development
      image without it, writes neither column and signs each attempt of a call with the active key, as before.
    - Migration 0036 adds the [Broken state of Notification gateways](../operations/runbooks/MusterNotificationGatewayBroken.md)
      to the Connections; no data is migrated, and no gateway starts Broken. It is expand only: a 0.1 replica, or one of
      a development image without it, writes none of the new columns; one of such an image sends the calls of a Broken
      gateway, which then fail and end Not delivered as before.
    - Migration 0037 adds the [Notification rules](../concepts/notification-rules.md): the Organization's default
      rules, which every existing Organization takes — normal a Mention, important a Mention, a wait of 5 minutes and a
      Mention — and the rules of each User, none at first, so that every User follows the Organization's. It is expand
      only: a 0.1 replica, or one of a development image without it, reads and writes nothing of either, and an
      Organization it creates gets the default rules.
    - Migration 0038 marks the edits of open Root messages that a change of configuration alone made — a new button
      set, new message settings, a renamed Team, the re-render after a key rotation — so that delivery sends them
      after the Publications of new Alert Groups and the edits of Root messages that Alerts and Commands made, of the
      same urgency, and those of Alert Groups that are not Urgent also after the Thread replies and the events of
      outgoing webhooks; no data is migrated, and a re-render still pending at the upgrade keeps its place. It is expand
      only: a 0.1 replica, or one of a development image without it, claims in its own order and never writes the mark,
      so an edit, a final edit or a republication it queues for a Root message whose re-render a 0.2.0 replica queued
      — still pending, or already delivered by the older replica — waits behind the work that goes before
      configuration edits of its urgency until it is delivered; a delivery by a 0.2.0 replica clears the mark.
    - Migration 0039 lets a change of a Route's language, Snooze durations, Root message template or line template,
      and a change of a Link rule or a Lookup table, reach the open Alert Groups: their Root messages are edited once,
      Quietly, to show the new texts, Snooze buttons, body or links, instead of at each Alert Group's next change; no
      data is migrated.
    - Migration 0040 does the same for the user a footer names: a new display name of a User, a new, changed or
      removed Account link of a User, and a new name of a Service account edit, once and Quietly, the open Root
      messages whose footer names them as the Owner or as who snoozed; no data is migrated. Whether a Root message
      needs an edit is now decided by the footer of its Destination's identity space alone, so after the upgrade an
      open Root message whose footer names a User with an Account link in any other identity space — a User with only
      a Telegram link, for a Mattermost Destination — gets one Quiet edit, with no visible change, at its next
      re-render.
    - Migration 0041 does the same for a Destination moved to a Mattermost, Slack or Bridge Connection of another
      identity space: each open Root message whose footer then reads otherwise — a User with an Account link in
      either Connection — is edited once, Quietly, at the re-render of the move, so that the footer names the user as
      the new Connection's messenger knows them; the others are not edited. No data is migrated. Such an edit goes
      through the new Connection to a message published through the old one, as any edit after a move always did, now
      at the move instead of at the Alert Group's next change: a message the new Connection cannot find (a 404, as
      from another Mattermost server) is published again once, Quietly, as a deleted Root message is, and a Mention
      in its footer may notify; a message the new Connection may not edit (a 403, as from another Connection of the same
      Mattermost server) makes the Destination Broken. A repair of a Root message that a send after a move may have
      shown wrong stores a repair hash in `deliveries.desired_hash`; a replica without 0041, during a rolling update,
      takes it as a changed Desired state and edits each such Root message once more, Quietly, with no visible change.
    - Migration 0042 adds the [Team mentions](../concepts/teams.md#team-mentions), none after the upgrade, and what the
      check of a Connection finds of its groups: whether a Slack bot token has `usergroups:read` and whether a
      Mattermost bot may read the groups, unknown until the Connection's next check. It is expand only: a 0.1 replica,
      or one of a development image without it, reads and writes neither; a Team or a Connection it deletes keeps its
      Team mentions, which no read shows and the Team's next save of its Team mentions replaces, and a new bot token or
      server URL it saves keeps what the last check found of the old bot's groups until the Connection is checked again
      on 0.2.0.
    - Migration 0043 turns the Mention settings of every Destination into
      [Mention entries](../concepts/mentions.md#upgrading-from-01) with the same effect: each target chosen for a kind
      of Loud event becomes one entry for those kinds, and an entry for `new_alert_group` also applies to the start of
      a Storm, as the Storm summary of 0.1 mentioned. A Destination that mentioned nobody has no entries, and a
      Destination of a Team gets the entry "Team {Team}", Telegram excepted. Until 0.3.0 the API still returns the
      Mention settings as the deprecated field `mentions`, computed from the entries — the same Users and groups for
      each kind, listed in the order of the first kind that lists each — and a request with `mentions` and without
      `mention_entries` is still converted, replacing only the entries that 0.1 could express; 0.3.0 removes the
      field. The migration keeps `destinations.mentions` as it found it and 0.2.0 no longer writes it,
      except that a Destination created on 0.2.0 stores nobody there. It is expand only, and its down migration drops
      the entries and restores the settings as the column kept them.
    - Migration 0044 adds what the Destination check of a Telegram Destination sees of the members of its discussion
      group, for the warnings about [unreachable On-calls](../concepts/schedules.md#unreachable-on-calls): nothing is
      known after the upgrade, so no On-call is warned about a discussion group until each Telegram Destination is
      saved or checked again. It is expand only: a 0.1 replica, or one of a development image without it, reads and
      writes neither column, and a check it runs leaves what the last check on 0.2.0 saw. A Telegram Destination that
      such a replica moves to another channel or discussion group during a rolling update keeps the absences seen in
      the old group until its next check: select **Check** on it once every replica runs 0.2.0.
    - Migration 0045 records who made the first acknowledgement of each Alert Group, for the statistics by people.
      For the Alert Groups acknowledged before its fill starts it fills it from the earliest `acknowledged` entry of
      their Timeline, but only where the Timeline is still whole, its `created` entry kept (`retention.alert_details`);
      the older Alert Groups name nobody, and the statistics by people count them in the row "Unknown". It is expand
      only: a 0.1 replica neither reads nor writes the column and leaves it as it is. The fill sees the Alert Groups
      as they were when it started: a first acknowledgement that a 0.1 replica records before then is filled with the
      others; one it records after the fill started, while the rollout lasts, names nobody and counts as "Unknown"
      too. A change that a 0.1 replica makes to an Alert Group the fill is writing waits until the fill commits; should
      the two ever deadlock, PostgreSQL ends one of them, and a failed fill is recovered as described below. Their time
      to acknowledge is kept as before.
    - Migration 0046 adds the [Escalation chains](../concepts/escalation-chains.md), their steps and the chains that
      Routes and Teams name, none after the upgrade, and the Permissions `escalation-chains:read`, which every Role
      gets, and `escalation-chains:write`, which Admins get. Roles get them at once; a Personal access token keeps the
      Permissions it was issued with, so issue a new one to reach the Escalation chains. It is expand only: a replica
      without it reads and writes none of them.
    - Migration 0047 adds the runs of the Escalation chains on Alert Groups, the steps they made and skipped, and the
      timers of their steps, which name the run rather than the Alert Group, none after the upgrade: chains start at
      the next point that starts them, such as a first Publication or an Unacknowledge, never on the upgrade. It is
      expand only: a replica without it never claims the timers of runs, as it claims only the kinds it knows, and
      keeps setting the ack timeout, Reminder and Snooze timers of Alert Groups as before, and never marks the release
      of a held Alert Group by a raised Minimum severity, whose first Publication then starts chains. Such a replica
      starts no
      chain on the Alert Groups it changes, and a chain whose Alert Group it acknowledges, snoozes or resolves stops at
      its next step, without making it; let the rollout finish before relying on chains.
    - Migration 0048 adds the delivery events of [undelivered Mentions](../concepts/mentions.md#undelivered-mentions),
      `mention_not_delivered` and `mention_delivered`, and an index on them, none after the upgrade: the warnings of
      the Destinations start with the next Loud message that leaves someone out. It is expand only: a replica without
      it records neither, so the Loud messages it delivers during the rollout warn of nothing and clear no warning,
      its Destination reads have no `mention_warnings`, and its Timeline lists both kinds, `mention_delivered`
      included, as delivery events of a kind it does not know, which its web UI shows as "Delivery event in
      {Destination}".
    - Migration 0049 adds the [Pages by Mention](../concepts/escalation-chains.md#where-chains-page) of the Escalation
      chains, the people they name, the runs of the Notification rules and the timers of their waits, which name the
      rule run rather than the Alert Group, and the Thread replies of Pages, none after the upgrade: the chains Page
      from their next step on. It is expand only: a replica without it makes no Page — its steps that Page are made
      without a Thread reply, as before — never claims the timers of rule runs, and stops no rule run when it
      acknowledges, snoozes or resolves an Alert Group, whose rule runs then stop at their next action, without making
      it; let the rollout finish before relying on Pages.
    - Migration 0050 adds the [Assignees](../concepts/escalation-chains.md#assignees) of Alert Groups, the Assignees
      after each change in the Timeline, and the run step of each Page and run of a Notification rule, none after the
      upgrade: an Alert Group gets Assignees from the next delivered Page. It is expand only: a replica without it makes
      no Assignee and never clears them when it acknowledges, snoozes or resolves an Alert Group — the reads show only
      the Assignees of firing Alert Groups, so such rows never show — and its Pages and rule runs carry no run step, so
      a reach by them only adds to a chain without Assignees; let the rollout finish before relying on Assignees.
    - Migration 0051 adds the Pages through [Notification gateways](../messengers/notification-gateways.md): the Page,
      the run of the chain and the rule run that queued each Alert Group of a call, and the gateway and the call of a
      Page of the kind call, none after the upgrade. It is expand only: a 0.1 replica, or one of a development image
      without it, writes none of the new columns, so the calls it queues have no stop check of a chain or a rule, and a
      call it sends ends without settling its Pages, which stay pending and make no Assignee. Its delivery worker also
      settles the Pages of the calls of a 0.2.0 replica as Pages by Mention within a round: it ends them
      `not_delivered`, records a wrong `page_not_delivered`, and an accepted call then makes no Assignee. Do not rely on
      Pages through gateways until every replica runs 0.2.0.
    - Migrations 0052 to 0055 add one index each, on `thread_replies` (the Page replies still to be sent),
      `alert_groups` (the open Alert Groups and those in their Grace period) and twice on `deliveries` (the pending
      deliveries of Alert Groups, and those no worker has to send, by their last change), which the delivery worker, the
      walks of a change of configuration and the retention of deliveries read. They are expand only and a replica
      without them works as before, only slower on a large database. Each builds its index inside a transaction, so
      while it builds, writes to that table wait: ingestion and Alert Group changes for `alert_groups` and `deliveries`,
      Thread replies for `thread_replies`. Each runs under a `lock_timeout` of 5 seconds and a `statement_timeout` of
      5 minutes.
    - Migration 0056 adds `managed_by`, the name of the tool that keeps an object as code, such as the Terraform
      provider, to Integrations, Routes, Teams, Schedules, Escalation chains, Lookup tables, Link rules, Connections,
      Destinations, the Organization's settings, the Outbound address policy and the OIDC settings, null on every
      object after the upgrade. It is a mark only and changes nothing else. It is expand only: a replica without it
      neither reads nor writes the mark, and keeps it on the objects it saves.
    - Migration 0057 adds to Connections the count of the saves that changed only the mark, 0 after the upgrade. Such a
      save gives the Connection a new ETag without a new configuration version, so its Slack socket does not reconnect
      and its Telegram or Bridge poller does not start again. It is expand only: a replica without it saves the mark
      as any change and gives the ETag of the version alone, so during the rollout a tool that read a Connection on one
      kind of replica after a save of its mark alone may get `412` on the other; it reads the Connection again. A
      replica without it also lets such a tool's stale ETag pass: its ETag is the version, which a save of the mark
      alone does not move, so a tag read on it before such a save still passes on it after.

    **Breaking changes in 0.2.0.** Five changes can break an installation or a client that worked on 0.1; check them
    before you upgrade:

    - **The Route profile id `on_call` is now `paging`.** A client that types the enum of `listRouteProfiles` or looks
      up `on_call` must use `paging`. Nothing stored changes. See "The Route profile On-call is now Paging" below.
    - **A Helm `image.repository` without a registry host is prefixed with `ghcr.io`.** A path such as `myorg/muster`
      that you pulled from Docker Hub now points at `ghcr.io/myorg/muster`: set `image.registry: docker.io` or write
      the full path; a local image for kind or minikube needs `image.registry: ""`. See "Helm chart" below.
    - **A Role mapping entry that ends in `/*` is a subtree.** `platform/*` matched only that exact group name on 0.1;
      it now matches `platform` and every group below it, so it can give a Role to people it did not before. Review
      each entry that ends in `/*` before the upgrade. An entry with `*` anywhere else is refused with `422` when you
      save the OIDC settings. See "Role mapping entries with `*`" below.
    - **A Bridge push secret has at least 24 bytes.** Saving a Bridge Connection in push mode with a `push_secret`
      whose key is shorter is refused with `422` `invalid_format` at `/push_secret`, and `muster bridge check` refuses
      such a `--push-secret-file`. A shorter push secret saved on 0.1 keeps working and is warned about: the
      Connection lists `push_secret_too_short`, and `muster doctor` prints a `WARN` line. Save a new one in Muster and
      in the bridge ([the push secret](../messengers/bridge.md#create-the-connection)).
    - **Marking a Route urgent and "critical is Urgent" stop acting.** An Alert Group is Urgent exactly when its
      Severity level is critical, and a Route raises the level with its Minimum severity. Routes marked urgent got the
      Minimum severity critical; an Organization that had turned "critical is Urgent" off now has Urgent critical Alert
      Groups, and no setting keeps the old behaviour. Check the Minimum severity of your Routes after the upgrade. A
      client that sends `urgent` or `critical_is_urgent` keeps working, as the notes above describe.

    **Slack apps get an optional scope.** Team mentions in Slack need the bot scope `usergroups:read`, which the
    [manifest](../messengers/slack.md#create-the-app-from-a-manifest) now has. A Slack app installed before 0.2.0 keeps
    working without it, without Team mentions. To add it, add the scope to the app and reinstall the app in the
    workspace, as Slack asks: the reinstall keeps the bot token, so the Connection needs no change; check it again and
    it records the scope
    ([Add usergroups:read to an installed app](../messengers/slack.md#add-usergroupsread-to-an-installed-app)).

    **Mattermost buttons posted before the upgrade are refreshed at their first press.** They carry no callback
    secret, which 0.2.0 checks on every press
    ([How Muster knows a press came from Mattermost](../messengers/mattermost.md#how-muster-knows-a-press-came-from-mattermost)).
    The first press on such a Root message changes nothing: the person reads "These buttons are out of date and are
    being updated; nothing was changed. Press again in a moment.", and Muster edits the Root message, Quietly, so that
    the next press works. The buttons of older Thread replies, such as a Reminder's, stay refused. During the rollout,
    a 0.1 replica still accepts presses without a secret.

    **The compose example gives PostgreSQL more memory.** Its `postgres` service has `mem_limit: 768m`, up from `160m`,
    and `maintenance_work_mem=32MB`: the connections of 0.2.0 cache larger plans, and at 160 MiB the kernel killed an
    `ANALYZE` of `alert_groups`. If you keep the compose file of 0.1 and change only `MUSTER_IMAGE`, take these values
    into it before you upgrade, or size the service as [The compose example](database.md#the-compose-example) says.

    **Retention removes the deliveries of old Alert Groups.** The Leader's Alert Group retention now also removes the
    delivery state of each Destination of the Alert Groups resolved more than `retention.alert_details` ago, as
    [Retention](../configure/organization.md#retention) says; 0.1 kept those rows until the summary row of the Alert
    Group went (`retention.alert_group_summaries`). Its first run after the upgrade removes what 0.1 left, in batches
    of 5,000, and counts the rows in `details` of
    [`alert_groups_purged`](../reference/log-events.md#alert_groups_purged).

    **The Terraform provider needs 0.2.0.** The Terraform provider for Muster, released on its own, supports Muster
    0.2.0 and newer, which carry the `managed_by` mark of migration 0056; against 0.1.x it stops and names both
    versions.

    **The Route for Muster's own alerts groups by more labels.** An installation that accepted the suggestion "Send
    Muster's own alerts to a Destination" in 0.1 has a Route "Muster internal alerts" whose Group key is `alertname`,
    `integration`, `destination` and `route`. Add to it the labels that 0.2.0 suggests after `route` — `schedule`, then
    `connection` — so that each Schedule's gaps get an Alert Group of their own, which belongs to that Schedule's Team,
    and each Broken Notification gateway one of its own; without them, the gaps of every Schedule share one Alert
    Group, which collects the Teams of all of them, and so do the Broken gateways. When the Routes
    can deliver to the Teams of their Alert Groups, the suggestion turns that on too, so that each gap reaches its own
    Team; turn it on for a Route accepted before.

    **Helm chart.** `ingress.app.annotations` and `ingress.ingest.annotations` set the annotations of one Ingress, over
    the shared `ingress.annotations`, so an installation that turned the chart's Ingress off to get different annotations
    can turn it on again. The image is now `image.registry` and `image.repository`, with `global.imageRegistry` over
    the registry. An `image.repository` with the full path keeps working, but it ignores both registry values; move its
    host to `image.registry` to use `global.imageRegistry`. A host without a dot or a colon, such as `registry/muster`,
    now counts as a path under `image.registry`.

    - An `image.repository` without a registry host, such as the Docker Hub path `myorg/muster` or a bare local
      `muster` for kind or minikube, is now prefixed with `ghcr.io`. To keep pulling it from Docker Hub, set
      `image.registry: docker.io`; or write the full path, such as `docker.io/myorg/muster`. A local image for kind or
      minikube needs `image.registry: ""`.
    - A `global.imageRegistry` inherited from an umbrella chart now applies to Muster. To keep pulling Muster from
      GitHub, set `image.repository` to the full `ghcr.io/muster-io/muster`, which ignores both registry values.
    - `httpRoute.app.annotations` and `httpRoute.ingest.annotations` set the annotations of one HTTPRoute, over the
      shared `httpRoute.annotations`, as the Ingress ones do.
    - Three alert rules are new and on by default, so an installation that renders the rules gets them on upgrade:
      `MusterIngestSnapshotFailed` (`alerting.rules.MusterIngestSnapshotFailed.enabled`), `MusterScheduleGap`
      (`alerting.rules.MusterScheduleGap.enabled`) and `MusterNotificationGatewayBroken`
      (`alerting.rules.MusterNotificationGatewayBroken.enabled`). Set the key to `false` to leave one out.

    **The Route profile On-call is now Paging.** `route-profiles` (`listRouteProfiles`) returns the id `paging`, named
    Paging, instead of `on_call`, which breaks clients that type the enum of the profile ids or look up `on_call`;
    during a rolling update a 0.1 replica still answers `on_call`, and a page of the 0.1 web UI names both profiles
    Informational, and its first card fills in the Paging values, so reload the web UI after the rollout. Profiles only
    fill in a new Route and are not stored, so nothing stored changes.

    **Rolling upgrade from 0.1.** Every migration of 0.2.0 applies when the first 0.2.0 replica starts, while 0.1
    replicas still run until the rollout ends. A 0.1 replica keeps running on the new schema, but one that starts or
    restarts after the first 0.2.0 replica has migrated (after a crash or an OOM kill, on a node drain, a scale-up or
    `docker compose restart`) exits with `schema_too_new` and does not come back, so the capacity drops to the 0.2.0
    replicas: finish the rollout promptly. A 0.1 replica ignores the Minimum severity: it stores a lower Severity level
    on the Alert Groups it changes, with `urgent` true, since 0.2.0 writes `routes.urgent`. Until a later change of
    their Alerts or of the Route's Minimum severity computes the level again, the API and the list show such an Alert
    Group as not Urgent, while its messages and outgoing webhooks treat it as Urgent. Do not edit Routes or "critical is
    Urgent" until every replica runs 0.2.0: a 0.1 replica writes `routes.urgent` and the switch, which 0.2.0 reads
    differently. A 0.1 replica also does not know the end of the working day: its `updateOrganization` that sets the
    start of the working day at or after the end fails the CHECK of migration 0022 with `500` until the rollout ends;
    save the settings again on a 0.2.0 replica. Do not change button sets until every replica runs 0.2.0: a 0.1 replica
    does not know them and renders every button on the messages it touches. A 0.1 replica gives the Alerts it
    processes no Teams, and the events-mode webhook bodies it sends lack `alert_group.teams`: create Teams only after
    every replica runs 0.2.0. A 0.1 replica does not serve the iCal feeds: it answers a link of a feed with the page
    of the web UI, and a User it deletes keeps the row of their feed, whose link then answers `404` as the feed of a
    deleted User does. Issue iCal links only after every replica runs 0.2.0. Neither a 0.1 replica nor one of a
    development image without migration 0027 writes the evaluation of the open Alert Groups, and neither claims one: a
    Team or a Team label saved on such a replica during the rollout is not evaluated, so save it again once every
    replica runs this version, which evaluates it. The open Alert Groups whose Alerts a 0.1 replica took in get their
    Teams the first time a Team is created, its slug or Team matchers change, or the Team label changes after the
    rollout. Migration 0028 adds a column with a default to the Schedules, which 0.1 replicas do not use. A 0.1 replica
    renders the layout of 0.1 on the messages it edits, which a 0.2.0 replica renders again at their next change; do not
    set "Labels in the message" until every replica runs 0.2.0, since a 0.1 replica ignores them. The other way round, a
    Root message that a 0.2.0 replica rendered and a 0.1 replica delivers shows only its title, summary, notices,
    footer, buttons and links — no fields, key labels, description or Alerts, which 0.1 does not know — and stays so
    until the next change of its Alert Group, since its Desired state, and so its hash, is the one 0.2.0 stored. Keep
    the overlap of the two versions short. An Alert Group that a 0.1 replica creates during the rollout has no
    description, which 0.1 does not write, until a new Alert with a description joins it on 0.2.0. A 0.1 replica reads
    the Role mapping against the groups claim alone, so 0.2.0 shows it only the entries it reads the same way — the
    groups claim and an exact group: while the rollout lasts, a sign-in on a 0.1 replica ignores the entries of another
    claim, such as GitLab's role claims, and the subtrees `a/b/*`, which may refuse it or give a lower Role, never a
    higher one, and it changes no Team membership. Do not save the OIDC settings until every replica runs 0.2.0: a save
    on a 0.1 replica keeps only the entries it knows, so the entries of another claim and the subtrees are lost; that
    mapping applies from then on, and the lost entries must be added again on a 0.2.0 replica after the rollout.
    Neither a 0.1 replica nor one of a development image without migration 0031 writes the re-render of the open Root
    messages after a change of the severity label, the Team label, the Instance labels, the time zone, the start of the
    working day or the first day of the week, or a rename of a Team, and neither claims one: such a change saved on one
    of them reaches the open Root messages only at each Alert Group's next change, so make it after every replica runs
    this version. The same holds for a change of a Route's language, Snooze durations or templates, or of a Link rule
    or a Lookup table, saved on a 0.1 replica or on one of a development image without migration 0039, and for a
    rename of a User or a Service account or a change of an Account link made on one without migration 0040, and for a
    change of a Destination's Connection saved on one without migration 0041. A 0.1 replica mentions by the Mention
    settings of 0.1, which migration 0043 keeps, and ignores the Mention entries until it stops: a change of the
    Mentions saved during the rollout reaches the messages that a 0.1 replica sends only after the rollout, and a
    Destination created during it mentions nobody there. A change of the Mentions saved through the API of a 0.1
    replica writes only the column, which 0.2.0 never reads, and is lost. Change the Mentions after every replica runs
    0.2.0. An Alert Group that a 0.1 replica counts against a Storm during the rollout is not recorded among the Alert
    Groups of the Storm, so its Teams add no Mentions to the first publication of the Storm's summary. A 0.1
    replica ignores Severity conditions and Team Destinations: until the rollout ends, the Alert Groups it changes go to every
    Destination of their Route, whatever its condition, and not to the Destinations of their Teams, and it records no
    `destination_joined`. Set Severity conditions, the Destinations of Teams and "Also
    to the Teams from the label" after every replica runs 0.2.0.

    **Role mapping entries with `*`.** From 0.2.0 an entry of the Role mapping that ends in `/*`, which 0.1 matched as
    that exact group name, is a subtree: `platform/*` matches `platform` and every group below it. An entry with `*`
    anywhere else still matches only that exact group name, but saving the OIDC settings is refused with `422`
    `invalid_format` at that entry until it is changed or removed.

    **Migrations that wait for locks.** A transaction of a migration that gives up on a lock timeout or ends on a
    deadlock runs again twice, after one second and then after two, each retry logged as `migration_retried` (see
    [Upgrades](../operations/upgrades.md#migrations)); the transactions of the migration that committed before it stay
    applied. The failures that the notes below describe are those of the third attempt.

    Run the upgrade at a quiet time: migration 0021 computes the open Alert Groups again under locks of a few seconds,
    and migration 0022 adds columns to Routes, Destinations and the Organization; each gives up after 5 seconds of
    waiting for a lock (`lock_timeout`) or on a deadlock with the running replicas, and the 0.2.0 replica then refuses
    to start with `schema_dirty`. The changes of 0021 are one transaction, so a failure leaves the schema as 0.1.4 left
    it, recorded as dirty at version 21. To recover, with the same database role as Muster:

    1. Check whether the migration took effect:

        ```sql
        SELECT count(*) FROM information_schema.columns
         WHERE table_schema = current_schema() AND table_name = 'routes' AND column_name = 'minimum_severity';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 20, dirty = false;`. If it
       returns 1, the migration committed and only its record failed: `UPDATE schema_migrations SET dirty = false;`.
    3. Start the 0.2.0 replica again, or run `muster migrate`, at a quieter time; it applies migration 0021 again.

    Migration 0022 runs in two transactions: the first adds the Teams and the Working hours, the second validates the
    CHECKs of the Working hours. A failure leaves the schema recorded as dirty at version 22. To recover, with the same
    database role as Muster:

    1. Check whether the first transaction took effect: `SELECT to_regclass('teams');`
    2. If it returns NULL, clear the failed attempt: `UPDATE schema_migrations SET version = 21, dirty = false;`.
    3. If it returns `teams`, finish the second transaction and clear the mark:

        ```sql
        ALTER TABLE organizations VALIDATE CONSTRAINT organizations_working_days_check;
        ALTER TABLE organizations VALIDATE CONSTRAINT organizations_workday_end_check;
        ALTER TABLE organizations VALIDATE CONSTRAINT organizations_workday_order_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Migration 0023 runs in three transactions: the first adds the button sets, the second validates their CHECKs and
    foreign key, the third drops the old CHECK of the kinds of `open_group_updates`. A failure leaves the schema
    recorded as dirty at version 23. To recover, with the same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.columns
         WHERE table_schema = current_schema() AND table_name = 'organizations' AND column_name = 'buttons';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 22, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE organizations VALIDATE CONSTRAINT organizations_buttons_check;
        ALTER TABLE destinations VALIDATE CONSTRAINT destinations_buttons_check;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_destination_id_fkey;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_kind_v2_check;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_destination_scope_check;
        ALTER TABLE open_group_updates DROP CONSTRAINT IF EXISTS open_group_updates_kind_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Migration 0024 adds the Team label, Team matchers and the Teams of Alerts and Alert Groups, in three transactions:
    the first adds the columns and tables and the new CHECKs of the Timeline and of `webhook_events`, the second
    validates them, the third drops the old CHECKs. A failure leaves the schema recorded as dirty at version 24. To
    recover, with the same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.columns
         WHERE table_schema = current_schema() AND table_name = 'organizations' AND column_name = 'team_label';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 23, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE organizations VALIDATE CONSTRAINT organizations_team_label_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_team_rule_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_v2_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_kind_v2_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_event_v2_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_v2_check;
        ALTER TABLE webhook_events VALIDATE CONSTRAINT webhook_events_event_v2_check;
        ALTER TABLE timeline_entries DROP CONSTRAINT IF EXISTS timeline_entries_event_check;
        ALTER TABLE timeline_entries DROP CONSTRAINT IF EXISTS timeline_entries_event_kind_check;
        ALTER TABLE timeline_entries DROP CONSTRAINT IF EXISTS timeline_entries_system_event_check;
        ALTER TABLE timeline_entries DROP CONSTRAINT IF EXISTS timeline_entries_system_check;
        ALTER TABLE webhook_events DROP CONSTRAINT IF EXISTS webhook_events_event_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Migration 0025 adds the Schedules in one transaction: a failure leaves nothing of it, but the schema recorded as
    dirty at version 25. To recover, with the same database role as Muster, run
    `UPDATE schema_migrations SET version = 24, dirty = false;` and start the 0.2.0 replica again, or run
    `muster migrate`.

    Migration 0026 adds the iCal feeds in one transaction: a failure leaves nothing of it, but the schema recorded as
    dirty at version 26. To recover, with the same database role as Muster, run
    `UPDATE schema_migrations SET version = 25, dirty = false;` and start the 0.2.0 replica again, or run
    `muster migrate`.

    Migration 0027 runs in three transactions: the first adds `open_group_updates.team_id` and the new CHECK of the
    kinds of `open_group_updates`, the second validates them, the third drops the old CHECK. A failure leaves the
    schema recorded as dirty at version 27. To recover, with the same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.columns
         WHERE table_schema = current_schema() AND table_name = 'open_group_updates' AND column_name = 'team_id';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 26, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_team_id_fkey;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_kind_v3_check;
        ALTER TABLE open_group_updates DROP CONSTRAINT IF EXISTS open_group_updates_kind_v2_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Migration 0028 adds the gap alert of the Schedules in one transaction: a failure leaves nothing of it, but the
    schema recorded as dirty at version 28. To recover, with the same database role as Muster, run
    `UPDATE schema_migrations SET version = 27, dirty = false;` and start the 0.2.0 replica again, or run
    `muster migrate`.

    Migration 0029 adds "Labels in the message" and the description of Alert Groups in three transactions: the first
    adds the columns and the new CHECKs of `open_group_updates`, the second validates them, the third drops the CHECK
    of the kinds of 0027. A failure leaves the schema recorded as dirty at version 29. To recover, with the same
    database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.columns
         WHERE table_schema = current_schema() AND table_name = 'routes' AND column_name = 'message_labels';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 28, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_kind_v4_check;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_route_scope_check;
        ALTER TABLE open_group_updates DROP CONSTRAINT IF EXISTS open_group_updates_kind_v3_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Migration 0030 adds the claims of the Role mapping and the identity provider entries of Teams in two
    transactions: the first adds the columns and the table and fills the Role mapping, the second validates the new
    CHECKs. A failure leaves the schema recorded as dirty at version 30. To recover, with the same database role as
    Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.columns
         WHERE table_schema = current_schema() AND table_name = 'oidc_settings' AND column_name = 'role_mappings';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 29, dirty = false;`.
    3. If it returns 1, finish the second transaction and clear the mark:

        ```sql
        ALTER TABLE oidc_settings VALIDATE CONSTRAINT oidc_settings_role_mappings_check;
        ALTER TABLE oidc_settings VALIDATE CONSTRAINT oidc_settings_claims_seen_check;
        ALTER TABLE team_users VALIDATE CONSTRAINT team_users_source_check;
        ALTER TABLE team_users VALIDATE CONSTRAINT team_users_idp_matches_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Migration 0031 lets a change of the Organization's message settings or a rename of a Team re-render the open
    Root messages in three transactions: the first adds the new CHECK of the kinds of `open_group_updates`, the second
    validates it, the third drops the CHECK of 0029. A failure leaves the schema recorded as dirty at version 31. To
    recover, with the same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM pg_constraint
         WHERE conrelid = 'open_group_updates'::regclass AND conname = 'open_group_updates_kind_v5_check';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 30, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_kind_v5_check;
        ALTER TABLE open_group_updates DROP CONSTRAINT IF EXISTS open_group_updates_kind_v4_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Migration 0032 adds the Severity conditions, the Destinations of Teams and `destination_joined` in three
    transactions: the first adds the columns, the table and the new CHECKs, the second validates them, the third drops
    the CHECKs they replace. A failure leaves the schema recorded as dirty at version 32. To recover, with the same
    database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.tables
         WHERE table_schema = current_schema() AND table_name = 'team_destinations';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 31, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE route_destinations VALIDATE CONSTRAINT route_destinations_severity_condition_check;
        ALTER TABLE deliveries VALIDATE CONSTRAINT deliveries_entries_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_v3_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_kind_v3_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_event_v3_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_system_v3_check;
        ALTER TABLE webhook_events VALIDATE CONSTRAINT webhook_events_event_v3_check;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_kind_v6_check;
        ALTER TABLE timeline_entries
            DROP CONSTRAINT IF EXISTS timeline_entries_event_v2_check,
            DROP CONSTRAINT IF EXISTS timeline_entries_event_kind_v2_check,
            DROP CONSTRAINT IF EXISTS timeline_entries_system_event_v2_check,
            DROP CONSTRAINT IF EXISTS timeline_entries_system_v2_check;
        ALTER TABLE webhook_events DROP CONSTRAINT IF EXISTS webhook_events_event_v2_check;
        ALTER TABLE open_group_updates DROP CONSTRAINT IF EXISTS open_group_updates_kind_v5_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Migration 0033 adds the contacts at Notification gateways in one transaction: a failure leaves nothing of it, but
    the schema recorded as dirty at version 33. To recover, with the same database role as Muster, run
    `UPDATE schema_migrations SET version = 32, dirty = false;` and start the 0.2.0 replica again, or run
    `muster migrate`.

    Migration 0034 adds the queue of calls through Notification gateways and the kind `escalation` of the Timeline in
    three transactions: the first adds the tables, the columns and the new CHECKs, the second validates them, the third
    drops the CHECKs they replace. A failure leaves the schema recorded as dirty at version 34. To recover, with the
    same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.tables
         WHERE table_schema = current_schema() AND table_name = 'gateway_calls';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 33, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_kind_v4_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_v4_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_event_kind_v4_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_mentions_v4_check;
        ALTER TABLE timeline_entries VALIDATE CONSTRAINT timeline_entries_transport_v4_check;
        ALTER TABLE audit_log VALIDATE CONSTRAINT audit_log_transport_v4_check;
        ALTER TABLE webhook_events VALIDATE CONSTRAINT webhook_events_event_v4_check;
        ALTER TABLE timeline_entries
            DROP CONSTRAINT IF EXISTS timeline_entries_kind_check,
            DROP CONSTRAINT IF EXISTS timeline_entries_event_v3_check,
            DROP CONSTRAINT IF EXISTS timeline_entries_event_kind_v3_check,
            DROP CONSTRAINT IF EXISTS timeline_entries_mentions_check,
            DROP CONSTRAINT IF EXISTS timeline_entries_transport_v3_check;
        ALTER TABLE audit_log DROP CONSTRAINT IF EXISTS audit_log_transport_v3_check;
        ALTER TABLE webhook_events DROP CONSTRAINT IF EXISTS webhook_events_event_v3_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Migration 0035 adds the action data and the key id of calls in one transaction: a failure leaves nothing of it, but
    the schema recorded as dirty at version 35. To recover, with the same database role as Muster, run
    `UPDATE schema_migrations SET version = 34, dirty = false;` and start the 0.2.0 replica again, or run
    `muster migrate`.

    Migration 0036 adds the Broken state of Notification gateways to the Connections in one transaction: a failure
    leaves nothing of it, but the schema recorded as dirty at version 36. To recover, with the same database role as
    Muster, run `UPDATE schema_migrations SET version = 35, dirty = false;` and start the 0.2.0 replica again, or run
    `muster migrate`. Going back below 0036 forgets which gateways are Broken, and an open
    `MusterNotificationGatewayBroken` stays open while a version before 0036 runs; once 0036 is back, the Leader
    resolves it within 15 seconds, as it resolves every `MusterNotificationGatewayBroken` of a gateway that is not Broken,
    and a gateway whose calls still fail becomes Broken again with its next failed call.

    Migration 0037 adds the Notification rules in one transaction: a failure leaves nothing of it, but the schema
    recorded as dirty at version 37. To recover, with the same database role as Muster, run
    `UPDATE schema_migrations SET version = 36, dirty = false;` and start the 0.2.0 replica again, or run
    `muster migrate`. Going back below 0037 loses every User's own Notification rules and the Organization's default
    rules; once 0037 is back, every User follows the Organization's rules, which are the defaults again.

    Migration 0038 adds the mark of configuration edits and its claim index to the deliveries in one transaction: a
    failure leaves nothing of it, but the schema recorded as dirty at version 38. To recover, with the same database
    role as Muster, run `UPDATE schema_migrations SET version = 37, dirty = false;` and start the 0.2.0 replica again,
    or run `muster migrate`. Going back below 0038 loses no delivery: the pending edits of a re-render are sent again
    in the order of urgency and due time alone.

    Migration 0039 lets a change of a Route's language, Snooze durations or templates, or of a Link rule or a Lookup
    table, re-render the open Root messages in three transactions: the first adds the new CHECKs of
    `open_group_updates`, the second validates them, the third drops the kind CHECK of 0032. A failure leaves the schema
    recorded as dirty at version 39. To recover, with the same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM pg_constraint
         WHERE conrelid = 'open_group_updates'::regclass AND conname = 'open_group_updates_kind_v7_check';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 38, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_kind_v7_check;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_route_settings_scope_check;
        ALTER TABLE open_group_updates DROP CONSTRAINT IF EXISTS open_group_updates_kind_v6_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Going back below 0039 deletes the re-renders of these kinds still to do, whose Root messages then catch up at each
    Alert Group's next change; a replica of a version without 0039 neither writes nor claims them.

    Migration 0040 lets a rename of a User or a Service account, or a change of an Account link, re-render the open
    Root messages whose footer names them, in four transactions: the first adds two indexes on the Alert Groups, the
    second the new columns, foreign keys and CHECKs of `open_group_updates`, the third validates them, the fourth drops
    the kind CHECK of 0039. The indexes are built inside a transaction, so on a large `alert_groups` table the writes
    to it, ingestion included, wait while the build runs. A failure leaves the schema recorded as dirty at version 40.
    To recover, with the same database role as Muster:

    1. Check how far it got:

        ```sql
        SELECT (SELECT count(*) FROM pg_indexes
                 WHERE indexname IN ('alert_groups_snoozed_by_user_idx',
                                     'alert_groups_snoozed_by_service_account_idx')) AS indexes,
               (SELECT count(*) FROM pg_constraint
                 WHERE conrelid = 'open_group_updates'::regclass
                   AND conname = 'open_group_updates_kind_v8_check') AS checks;
        ```

    2. If `checks` is 0, drop what the first transaction made and clear the failed attempt:

        ```sql
        DROP INDEX IF EXISTS alert_groups_snoozed_by_user_idx;
        DROP INDEX IF EXISTS alert_groups_snoozed_by_service_account_idx;
        UPDATE schema_migrations SET version = 39, dirty = false;
        ```

    3. If `checks` is 1, finish the third and the fourth transactions and clear the mark:

        ```sql
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_user_id_fkey;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_service_account_id_fkey;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_kind_v8_check;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_user_scope_check;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_service_account_scope_check;
        ALTER TABLE open_group_updates DROP CONSTRAINT IF EXISTS open_group_updates_kind_v7_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Going back below 0040 deletes the re-renders of these kinds still to do, whose Root messages then catch up at each
    Alert Group's next change; a replica of a version without 0040 neither writes nor claims them.

    Migration 0041 lets a change of a Destination's Connection re-render its open Root messages in three transactions:
    the first adds the new CHECKs of `open_group_updates`, the second validates them, the third drops the kind CHECK of
    0040. A failure leaves the schema recorded as dirty at version 41. To recover, with the same database role as
    Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM pg_constraint
         WHERE conrelid = 'open_group_updates'::regclass AND conname = 'open_group_updates_kind_v9_check';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 40, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_kind_v9_check;
        ALTER TABLE open_group_updates VALIDATE CONSTRAINT open_group_updates_destination_connection_scope_check;
        ALTER TABLE open_group_updates DROP CONSTRAINT IF EXISTS open_group_updates_kind_v8_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Going back below 0041 deletes the re-renders of this kind still to do, whose Root messages then catch up at each
    Alert Group's next change; a replica of a version without 0041 neither writes nor claims them.

    Migration 0042 adds the Team mentions and the groups a check of a Connection finds in one transaction: a failure
    leaves nothing of it, but the schema recorded as dirty at version 42. To recover, with the same database role as
    Muster, run `UPDATE schema_migrations SET version = 41, dirty = false;` and start the 0.2.0 replica again, or run
    `muster migrate`. Going back below 0042 loses every Team mention and what the checks found of the groups; once 0042
    is back, each Connection's next check finds the groups again, and the Team mentions are entered again.

    Migration 0043 adds the Mention entries, the Alert Groups each Storm counts and the new Mention of the delivery
    events in three transactions: the first creates the tables, fills the entries from the Mention settings and adds
    the new CHECK of `delivery_events`, `NOT VALID`; the second validates it; the third drops the CHECK it replaces. A
    failure leaves the schema recorded as dirty at version 43. To recover, with the same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.tables
         WHERE table_schema = current_schema() AND table_name = 'mention_entries';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 42, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE delivery_events VALIDATE CONSTRAINT delivery_events_mentions_v2_check;
        ALTER TABLE delivery_events DROP CONSTRAINT IF EXISTS delivery_events_mentions_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Going back below 0043 drops every Mention entry and the Alert Groups the Storms count, and turns the Mention
    `storm_started` of the delivery events back into `new_alert_group`; the Mention settings are read again as the
    column `destinations.mentions` kept them, so a change of the Mention entries made on 0.2.0 is lost.

    Migration 0044 adds the two columns of what a Telegram Destination's check saw of its discussion group in one
    transaction: a failure leaves nothing of it, but the schema recorded as dirty at version 44. To recover, with the
    same database role as Muster, run `UPDATE schema_migrations SET version = 43, dirty = false;` and start the 0.2.0
    replica again, or run `muster migrate`. Going back below 0044 loses what the checks saw, and with it the warnings
    `not_in_discussion_group`; once 0044 is back, each Telegram Destination's next check finds them again.

    Migration 0045 runs in three transactions: the first adds `alert_groups.first_acknowledged_by_user_id` with its
    foreign key and `alert_groups_first_acknowledged_by_check`, both `NOT VALID`; the second validates them; the third
    fills the column in one `UPDATE`. The fill reads the `created` entries of the Timeline that is kept and, for each
    acknowledged Alert Group among them, its earliest `acknowledged` entry on `timeline_entries_group_idx`, and writes
    only the Alert Groups acknowledged within `retention.alert_details`. On a test machine (8 vCPU, PostgreSQL 17) it
    took 7 seconds for 200,000 Alert Groups, of which it filled 76,000, and 40 seconds for 1,000,000 Alert Groups with
    3.3 million kept Timeline entries, of which it filled 380,000: about 100 seconds per million filled Alert Groups,
    nearly all of it writing the rows. It runs under `statement_timeout = '5min'`, so an installation with more than
    about 3 million acknowledged Alert Groups in its kept Timeline may reach the timeout. Before the upgrade, this
    counts at most the Alert Groups the fill writes, to predict its duration at about 100 seconds per million:

    ```sql
    SELECT count(*) FROM alert_groups g
     WHERE g.first_acknowledged_at IS NOT NULL
       AND EXISTS (SELECT 1 FROM timeline_entries c
                    WHERE c.org_id = g.org_id AND c.alert_group_id = g.id AND c.event = 'created');
    ```

    A failure leaves the schema recorded as dirty at version 45. To recover, with the same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.columns
         WHERE table_schema = current_schema() AND table_name = 'alert_groups'
           AND column_name = 'first_acknowledged_by_user_id';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 44, dirty = false;`.
    3. If it returns 1, finish the second transaction, run the third without its timeout and clear the mark; the
       `UPDATE` skips the Alert Groups already filled, so it can run again after an interruption:

        ```sql
        ALTER TABLE alert_groups VALIDATE CONSTRAINT alert_groups_first_acknowledged_by_user_id_fkey;
        ALTER TABLE alert_groups VALIDATE CONSTRAINT alert_groups_first_acknowledged_by_check;
        SET statement_timeout = 0;
        UPDATE alert_groups g
        SET first_acknowledged_by_user_id = f.actor_user_id
        FROM (
            SELECT s.org_id, s.id, a.actor_user_id
            FROM alert_groups s
            CROSS JOIN LATERAL (
                SELECT e.actor_user_id
                FROM timeline_entries e
                WHERE e.org_id = s.org_id AND e.alert_group_id = s.id AND e.event = 'acknowledged'
                ORDER BY e.at, e.id
                LIMIT 1
            ) a
            WHERE s.first_acknowledged_at IS NOT NULL AND s.first_acknowledged_by_user_id IS NULL
              AND EXISTS (SELECT 1
                          FROM timeline_entries c
                          WHERE c.org_id = s.org_id AND c.alert_group_id = s.id AND c.event = 'created')
        ) f
        WHERE g.org_id = f.org_id AND g.id = f.id AND f.actor_user_id IS NOT NULL;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Going back below 0045 loses who made each first acknowledgement; once 0045 is back, it is filled again from the
    Timeline that is still whole, and the Alert Groups acknowledged since then whose Timeline was removed count as
    "Unknown".

    Migration 0046 adds the Escalation chains and their Permissions in one transaction: a failure leaves nothing of it,
    but the schema recorded as dirty at version 46. To recover, with the same database role as Muster, run
    `UPDATE schema_migrations SET version = 45, dirty = false;` and start the 0.2.0 replica again, or run
    `muster migrate`. Going back below 0046 loses every Escalation chain with its steps and the chains that Routes and
    Teams name, and Personal access tokens lose the Permissions `escalation-chains:read` and `escalation-chains:write`;
    the Audit log keeps its entries about chains.

    Migration 0047 adds the runs of the chains in three transactions: the first adds the tables, the columns and the
    new CHECKs of the timers, `NOT VALID`; the second validates them; the third drops the CHECKs they replace. Each
    gives up after 5 seconds of waiting for a lock (`lock_timeout`), and PostgreSQL may end the first on a deadlock
    with the running replicas, which change the timers, Alert Groups, deliveries and Timeline it alters; run the
    upgrade at a quiet time. Any such failure leaves the schema recorded as dirty at version 47, and the 0.2.0 replica
    refuses to start with `schema_dirty`. To recover, with the same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.tables
         WHERE table_schema = current_schema() AND table_name = 'escalation_runs';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 46, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE timers VALIDATE CONSTRAINT timers_kind_v2_check;
        ALTER TABLE timers VALIDATE CONSTRAINT timers_subject_v2_check;
        ALTER TABLE timers
            DROP CONSTRAINT IF EXISTS timers_kind_check,
            DROP CONSTRAINT IF EXISTS timers_subject_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Going back below 0047 deletes the timers of runs and loses every run with its steps, and the escalation entries of
    the Timeline lose the chain and the step they named; the Alert Groups keep the ack timeout as the chains left it,
    stopped where a chain had started, until they next become firing.

    Migration 0048 runs in four transactions: the first adds the new kind CHECK of `delivery_events`, `NOT VALID`, and
    the index on the partitioned table alone, invalid; the second validates the CHECK; the third drops the CHECK it
    replaces; the fourth builds the index on each partition, oldest first, and attaches it, skipping a partition whose
    detach by retention was left unfinished, which a later run of retention finalizes. Each gives up after 5
    seconds of waiting for a lock (`lock_timeout`); the fourth holds back the delivery events of the current month
    while it scans that partition, so run the upgrade at a quiet time. Any such failure leaves the schema recorded as
    dirty at version 48, and the 0.2.0 replica refuses to start with `schema_dirty`. To recover, with the same
    database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM pg_class WHERE relname = 'delivery_events_mentions_idx';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 47, dirty = false;`.
    3. If it returns 1, drop what the attempt added and clear it, so that the next start runs 0048 again:

        ```sql
        DROP INDEX delivery_events_mentions_idx;
        ALTER TABLE delivery_events
            ADD CONSTRAINT delivery_events_kind_v2_check CHECK (kind IN (
                'publication', 'possible_duplicate', 'not_delivered', 'delivered_late', 'deleted_in_messenger',
                'republished', 'thread_not_attached', 'markup_rejected', 'destination_broken',
                'destination_recovered', 'storm_summary', 'final_edit', 'republished_past_edit_window'))
            NOT VALID;
        ALTER TABLE delivery_events VALIDATE CONSTRAINT delivery_events_kind_v2_check;
        ALTER TABLE delivery_events DROP CONSTRAINT delivery_events_kind_v3_check;
        UPDATE schema_migrations SET version = 47, dirty = false;
        ```

        Skip the `ADD CONSTRAINT` and its `VALIDATE` when `delivery_events_kind_v2_check` still exists, as a failure
        in the second or the third transaction leaves it. No row of the new kinds exists yet: only a replica with
        0048 writes them, and it refuses to start on a dirty schema.

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Going back below 0048 deletes every `mention_not_delivered` and `mention_delivered`: the Timelines no longer say
    that a Mention was not delivered, and the Destinations warn of nothing until a replica with 0048 records the next
    undelivered Mention.

    Migration 0049 adds the Pages in three transactions: the first adds the tables, the columns, and the new CHECKs
    and the foreign keys of the new columns of the Thread replies and the timers, `NOT VALID`; the second validates
    them; the third drops the CHECKs they replace. Each gives up after 5 seconds of waiting for a lock (`lock_timeout`), and PostgreSQL may end the first on
    a deadlock with the running replicas, which change the timers, Thread replies and Timeline it alters; run the
    upgrade at a quiet time. Any such failure leaves the schema recorded as dirty at version 49, and the 0.2.0 replica
    refuses to start with `schema_dirty`. To recover, with the same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.tables
         WHERE table_schema = current_schema() AND table_name = 'pages';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 48, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE thread_replies VALIDATE CONSTRAINT thread_replies_page_id_fkey;
        ALTER TABLE thread_replies VALIDATE CONSTRAINT thread_replies_event_v2_check;
        ALTER TABLE thread_replies VALIDATE CONSTRAINT thread_replies_mentions_v2_check;
        ALTER TABLE timers VALIDATE CONSTRAINT timers_notification_rule_run_id_fkey;
        ALTER TABLE timers VALIDATE CONSTRAINT timers_kind_v3_check;
        ALTER TABLE timers VALIDATE CONSTRAINT timers_subject_v3_check;
        ALTER TABLE thread_replies
            DROP CONSTRAINT IF EXISTS thread_replies_event_check,
            DROP CONSTRAINT IF EXISTS thread_replies_mentions_check;
        ALTER TABLE timers
            DROP CONSTRAINT IF EXISTS timers_kind_v2_check,
            DROP CONSTRAINT IF EXISTS timers_subject_v2_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Going back below 0049 deletes the timers of rule runs and the Thread replies of Pages, and loses every Page with the
    people it named and every run of a Notification rule; the Timeline keeps its `paged` and `page_not_delivered`
    entries without the Team mention or token and the importance of a Page.

    Migration 0050 adds the Assignees in one transaction: a failure leaves nothing of it, but the schema recorded as
    dirty at version 50, as the lock timeout or a deadlock with the running replicas, which write the Alert Groups and
    the Timeline it locks, may cause. To recover, with the same database role as Muster, run
    `UPDATE schema_migrations SET version = 49, dirty = false;` and start the 0.2.0 replica again, or run
    `muster migrate`. Going back below 0050 loses the Assignees and the run steps of the Pages and the runs of
    Notification rules; the Timeline keeps its `assignees_changed` entries without the Assignees after each change.

    Migration 0051 adds the Pages through Notification gateways in three transactions: the first adds the columns, their
    foreign keys and CHECKs and the new CHECKs of the reasons, `NOT VALID`, and the indexes of the new columns; the
    second validates them; the third drops the CHECKs of the reasons they replace. Each gives up after 5 seconds of
    waiting for a lock (`lock_timeout`), such as that of the Connections, which every replica writes, and PostgreSQL
    may end the first on a deadlock with replicas of a development image, which change the Pages and the calls it
    alters; run the upgrade at a quiet time. Any such failure leaves the schema recorded as dirty at version 51, and
    the 0.2.0 replica refuses to start with `schema_dirty`. To recover, with the same database role as Muster:

    1. Check whether the first transaction took effect:

        ```sql
        SELECT count(*) FROM information_schema.columns
         WHERE table_schema = current_schema() AND table_name = 'pages' AND column_name = 'gateway_connection_id';
        ```

    2. If it returns 0, clear the failed attempt: `UPDATE schema_migrations SET version = 50, dirty = false;`.
    3. If it returns 1, finish the second and the third transactions and clear the mark:

        ```sql
        ALTER TABLE gateway_call_items VALIDATE CONSTRAINT gateway_call_items_escalation_run_id_fkey;
        ALTER TABLE gateway_call_items VALIDATE CONSTRAINT gateway_call_items_notification_rule_run_id_fkey;
        ALTER TABLE gateway_call_items VALIDATE CONSTRAINT gateway_call_items_page_id_fkey;
        ALTER TABLE pages VALIDATE CONSTRAINT pages_gateway_connection_id_fkey;
        ALTER TABLE pages VALIDATE CONSTRAINT pages_gateway_call_id_fkey;
        ALTER TABLE pages VALIDATE CONSTRAINT pages_gateway_check;
        ALTER TABLE pages VALIDATE CONSTRAINT pages_reason_v2_check;
        ALTER TABLE page_users VALIDATE CONSTRAINT page_users_reason_v2_check;
        ALTER TABLE pages DROP CONSTRAINT IF EXISTS pages_reason_check;
        ALTER TABLE page_users DROP CONSTRAINT IF EXISTS page_users_reason_check;
        UPDATE schema_migrations SET dirty = false;
        ```

    4. Start the 0.2.0 replica again, or run `muster migrate`.

    Going back below 0051 deletes the Pages of calls and loses what ties each Alert Group of a call to its Page, run
    and rule run; the calls that are still to be made go on without stop checks of their chains and rules, and the
    Timeline keeps its `paged` and `page_not_delivered` entries.

    Migrations 0052 to 0055 each build one index in a single transaction, with `CREATE INDEX` and not
    `CREATE INDEX CONCURRENTLY`, on `thread_replies`, `alert_groups` and, twice, `deliveries`. Like the indexes of
    migration 0040, they block the writes to the table while they build, so on a large `alert_groups` or `deliveries`
    table ingestion and the changes of Alert Groups wait. Each runs under a `statement_timeout` of 5 minutes and gives
    up after 5 seconds of waiting for a lock. A failure, a timeout of the build included, leaves nothing of the index
    but the schema recorded as dirty at the version of the migration, 52, 53, 54 or 55, and the 0.2.0 replica refuses
    to start with `schema_dirty`. To recover, with the same database role as Muster, either
    run the upgrade again at a quiet time or build the index yourself without blocking writes and mark the migration
    applied:

    1. To run it again, clear the failed attempt, with `N` the version the schema is recorded dirty at, 52 to 55, and
       start the 0.2.0 replica again, or run `muster migrate`:

        ```sql
        UPDATE schema_migrations SET version = N - 1, dirty = false;
        ```

    2. To build the index yourself, run the statement of the failed migration outside a transaction (the `psql`
       default), and then set the version to the migration's own:

        ```sql
        -- 0052
        CREATE INDEX CONCURRENTLY IF NOT EXISTS thread_replies_page_pending_idx ON thread_replies (org_id, id)
            WHERE page_id IS NOT NULL AND state IN ('collecting', 'pending');
        -- 0053
        CREATE INDEX CONCURRENTLY IF NOT EXISTS alert_groups_evaluated_idx ON alert_groups (org_id, id)
            WHERE status <> 'resolved' OR grace_deadline IS NOT NULL;
        -- 0054
        CREATE INDEX CONCURRENTLY IF NOT EXISTS deliveries_alert_group_pending_idx ON deliveries
            (org_id, alert_group_id)
            WHERE state = 'pending' AND alert_group_id IS NOT NULL;
        -- 0055
        CREATE INDEX CONCURRENTLY IF NOT EXISTS deliveries_retention_idx ON deliveries (org_id, updated_at)
            WHERE state <> 'pending' AND alert_group_id IS NOT NULL;
        -- then, with N the version of the migration whose index you built
        UPDATE schema_migrations SET version = N, dirty = false;
        ```

       A failed `CONCURRENTLY` build leaves an invalid index of that name: drop it with `DROP INDEX` before building
       again. Migrations run in order, so only the one the schema is recorded dirty at has failed; build its index
       alone, set the version, and the 0.2.0 replica applies the later ones as it starts.

    Going back below 0052, 0053, 0054 or 0055 drops its index and loses nothing else; the queries it served read more
    rows until it is back.

    Going back below 0056 loses only the marks `managed_by`: every object stays as it was, and a tool marks the objects
    it manages again when it next writes them.

    Going back below 0057 loses only the count of the saves of a Connection's mark alone: the marks stay, and the ETag
    of a Connection whose mark alone was saved goes back to its version, so a tool holding an ETag read before gets
    `412` until it reads the Connection again.

    **Going back to 0.1.** Nothing runs down migrations in an installation: `muster migrate` takes no arguments, and the
    "Going back below 00NN" sentences above describe what the down migrations drop, which only Muster's tests run;
    they are not a supported way back. A 0.1.x binary on the 0.2.0 schema stops at start with the log event
    [`schema_too_new`](../reference/log-events.md#schema_too_new), naming the schema version of 0.2.0 and the one it
    knows ("database schema version N is newer than this binary knows (20)" on 0.1.4), and its `muster migrate` exits
    with 1. Going back to 0.1 means restoring the database backup taken before the upgrade
    together with the master keys of that time, and running 0.1 on it, as [Upgrades](../operations/upgrades.md)
    describes; everything written since the upgrade is lost.

0.1.1
:   Migration 0020 is expand only: it adds the column `oidc_settings.groups_claim_seen_at`, and replicas of 0.1.0 that
    are already running keep working on it during a rolling update. 0.1.0 refuses to start on schema 20, so going back
    to 0.1.0 needs the database backup taken before the upgrade, as [Upgrades](../operations/upgrades.md) describes.

## Image tags

The images are `ghcr.io/muster-io/muster` and the tags are:

- `vX.Y.Z`: a release. Use it, so that an upgrade is a decision you make.
- `latest`: the newest release that is not a prerelease. A prerelease tag, such as `v1.4.0-rc.1`, never moves it.
- `edge`: the newest commit on `master`, a development image.
- `sha-<7 hex digits>`: the development image of one commit.

## Verify a release

A release is built by the workflow `release.yml` of the repository, on a tag `vX.Y.Z`. It signs the container image and
the Helm chart with [cosign](https://docs.sigstore.dev/cosign/), keyless, with the identity of that workflow run, so a
valid signature proves that the image or the chart was built by that workflow on that tag. The development images,
`edge` and `sha-…`, are **not signed** and carry no SBOM attestation: the workflow that builds them skips signing.
Install cosign v3 or newer (the release signs with v3.1.3, in the new signature format), then verify the image:

```sh
VERSION=vX.Y.Z
cosign verify ghcr.io/muster-io/muster:$VERSION \
  --certificate-identity "https://github.com/muster-io/muster/.github/workflows/release.yml@refs/tags/$VERSION" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

It prints the verified signature and exits `0`. To accept any release tag, replace `--certificate-identity` with
`--certificate-identity-regexp '^https://github\.com/muster-io/muster/\.github/workflows/release\.yml@refs/tags/v'`.
The signature covers the multi-architecture index and the image of each platform. To pin what you run, deploy the digest
you verified, `ghcr.io/muster-io/muster@sha256:…`, rather than the tag.

**The Helm chart** is signed the same way, by the same workflow run. Its tag is the version without the `v`:

```sh
VERSION=vX.Y.Z
cosign verify ghcr.io/muster-io/charts/muster:${VERSION#v} \
  --certificate-identity "https://github.com/muster-io/muster/.github/workflows/release.yml@refs/tags/$VERSION" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

To install exactly the chart you verified, verify it by its digest and install by the same digest. `helm pull` prints
the digest as `Digest: sha256:…`:

```sh
helm pull oci://ghcr.io/muster-io/charts/muster --version ${VERSION#v}
cosign verify ghcr.io/muster-io/charts/muster@sha256:… \
  --certificate-identity "https://github.com/muster-io/muster/.github/workflows/release.yml@refs/tags/$VERSION" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
helm install muster oci://ghcr.io/muster-io/charts/muster@sha256:… \
  --namespace muster --create-namespace -f values.yaml
```

**The SBOM of the image** is an attestation that BuildKit attaches when the image is pushed, not a cosign attestation.
Read it with Docker:

```sh
docker buildx imagetools inspect ghcr.io/muster-io/muster:$VERSION --format '{{ json .SBOM }}'
```

It prints the software bill of materials, one per platform.

**The archives** are attached to the GitHub release: `muster_<version>_<os>_<arch>.tar.gz` for Linux and macOS on amd64
and arm64, `checksums.txt` with their SHA-256 sums, and one SPDX JSON software bill of materials per archive. Download
the archive and `checksums.txt` into one directory and check it:

```sh
sha256sum --ignore-missing -c checksums.txt
```

On macOS use `shasum -a 256 -c checksums.txt --ignore-missing`. `checksums.txt` is not signed: it finds a broken or
swapped download from the same release, not a swapped release. For that, verify the image.
