# Muster L1 — database schema

- Status: Draft; the first migration is embedded in the binary and applied by `muster migrate`
- Date: 2026-10-03
- Migrations: [`0001_init.up.sql`](../../internal/db/migrations/0001_init.up.sql) and
  [`0001_init.down.sql`](../../internal/db/migrations/0001_init.down.sql), then
  [`0002_stored_snapshots_replayed_at`](../../internal/db/migrations/0002_stored_snapshots_replayed_at.up.sql)
  (`stored_snapshots.replayed_at`, S-021) and
  [`0003_alert_groups_firing_again_after_on_delete`](../../internal/db/migrations/0003_alert_groups_firing_again_after_on_delete.up.sql)
  (`alert_groups.firing_again_after_id` `ON DELETE SET NULL`, S-029) and
  [`0004_thread_replies_pending_index`](../../internal/db/migrations/0004_thread_replies_pending_index.up.sql)
  (`thread_replies_pending_idx`, S-065) and
  [`0005_webhook_events_received_at`](../../internal/db/migrations/0005_webhook_events_received_at.up.sql)
  (`webhook_events.received_at`, S-044) and
  [`0006_deliveries_published_at`](../../internal/db/migrations/0006_deliveries_published_at.up.sql)
  (`deliveries.published_at` marks a Root message that exists, S-045) and
  [`0007_alert_groups_first_published_at_backfill`](../../internal/db/migrations/0007_alert_groups_first_published_at_backfill.up.sql)
  (`alert_groups.first_published_at` filled for Alert Groups published before S-049) and
  [`0008_bridge_connections`](../../internal/db/migrations/0008_bridge_connections.up.sql)
  (Bridge Connections, S-073) and
  [`0009_bridge_destinations`](../../internal/db/migrations/0009_bridge_destinations.up.sql)
  (Bridge Destinations, S-080) and
  [`0010_bridge_edit_windows`](../../internal/db/migrations/0010_bridge_edit_windows.up.sql)
  (the edit windows of Bridge Root messages, S-081) and
  [`0011_bridge_events`](../../internal/db/migrations/0011_bridge_events.up.sql)
  (Bridge events: the Transport `bridge`, Bridge Account links, `bridge_events_seen`, S-075) and
  [`0012_bridge_account_link_requests`](../../internal/db/migrations/0012_bridge_account_link_requests.up.sql)
  (Bridge Account link requests, S-076) and
  [`0013_request_log`](../../internal/db/migrations/0013_request_log.up.sql)
  (the Request log, S-088) and
  [`0014_alerts_org_last_seen_index`](../../internal/db/migrations/0014_alerts_org_last_seen_index.up.sql)
  (`alerts_org_last_seen_idx` for the values seen of the severity label) and
  [`0015_snooze_presets`](../../internal/db/migrations/0015_snooze_presets.up.sql)
  (`organizations.workday_start` and `organizations.week_start` for the Snooze presets, S-092) and
  [`0016_slack_connections`](../../internal/db/migrations/0016_slack_connections.up.sql)
  (Slack Connections, S-097) and
  [`0017_slack_destinations`](../../internal/db/migrations/0017_slack_destinations.up.sql)
  (Slack Destinations, S-098) and
  [`0018_slack_presses_and_links`](../../internal/db/migrations/0018_slack_presses_and_links.up.sql)
  (the Transport `slack` and Slack Account links and requests, S-100) and
  [`0019_request_log_socket_envelopes`](../../internal/db/migrations/0019_request_log_socket_envelopes.up.sql)
  (`request_log_answer_check` takes the answer of an inbound record without a status, S-101) and
  [`0020_oidc_groups_claim_seen_at`](../../internal/db/migrations/0020_oidc_groups_claim_seen_at.up.sql)
  (`oidc_settings.groups_claim_seen_at`, C-03.FR-6) and
  [`0021_minimum_severity`](../../internal/db/migrations/0021_minimum_severity.up.sql)
  (`routes.minimum_severity` and the queue `open_group_updates`, C-26.FR-8 to FR-10) and
  [`0022_teams`](../../internal/db/migrations/0022_teams.up.sql)
  (Teams, the people in them, the owning Team of Routes and Destinations and the Organization's Working hours, C-25,
  S-115) and
  [`0023_button_sets`](../../internal/db/migrations/0023_button_sets.up.sql)
  (`organizations.buttons`, `destinations.buttons` and the re-render of their open Root messages through
  `open_group_updates`, C-28.FR-8 to FR-10) and
  [`0024_team_label_and_matchers`](../../internal/db/migrations/0024_team_label_and_matchers.up.sql)
  (the Team label, Team matchers, the Teams of Alerts and Alert Groups and the lifecycle events `team_joined` and
  `unknown_team_value`, C-25.FR-5 to FR-7, S-118) and
  [`0025_schedules`](../../internal/db/migrations/0025_schedules.up.sql)
  (Schedules, their Rotation layers with their people, and Overrides, C-27, S-131) and
  [`0026_ical_feeds`](../../internal/db/migrations/0026_ical_feeds.up.sql)
  (the personal iCal feeds, C-27.FR-10, S-134) and
  [`0027_team_evaluation`](../../internal/db/migrations/0027_team_evaluation.up.sql)
  (`open_group_updates.team_id` and the kind `team_evaluation`, the evaluation of the open Alert Groups when a Team or
  the Team label is saved, C-25.FR-13, S-163) and
  [`0028_schedule_gap_alert`](../../internal/db/migrations/0028_schedule_gap_alert.up.sql)
  (`schedules.gap_alert`, C-27.FR-7, S-133) and
  [`0029_route_message_labels`](../../internal/db/migrations/0029_route_message_labels.up.sql)
  ("Labels in the message" of a Route, `routes.message_labels`, the re-render of its open Root messages through
  `open_group_updates`, and `alert_groups.description`, C-29.FR-1, FR-2, S-125) and
  [`0030_identity_provider_claims_and_team_entries`](../../internal/db/migrations/0030_identity_provider_claims_and_team_entries.up.sql)
  (the claim of every entry of the Role mapping, the claims seen, missing and listed, the Team entries of the identity
  provider and the membership they give, C-03.FR-5 to FR-7 revised for L2, C-25.FR-4, S-117) and
  [`0031_message_settings_updates`](../../internal/db/migrations/0031_message_settings_updates.up.sql)
  (the kinds `organization_message_settings` and `team_name` of `open_group_updates`, the re-render of the open Root
  messages after a change of the Organization's message settings or a rename of a Team, C-29.FR-1 to FR-3) and
  [`0032_destination_entries_and_teams`](../../internal/db/migrations/0032_destination_entries_and_teams.up.sql)
  (the Severity conditions of the Destinations of Routes and Teams, `routes.deliver_to_teams` and
  `routes.run_team_chains`, `team_destinations`, `deliveries.entries`, the lifecycle event `destination_joined` and the
  kind `team_destinations` of `open_group_updates`, C-26.FR-1 to FR-5, S-121) and
  [`0033_gateway_contacts`](../../internal/db/migrations/0033_gateway_contacts.up.sql)
  (the contacts of people at Notification gateways and their confirmation codes, C-30.FR-3, S-167) and
  [`0034_gateway_calls`](../../internal/db/migrations/0034_gateway_calls.up.sql)
  (the queue of calls through Notification gateways, the Timeline kind `escalation` with its events, the Mention
  `paged`, `timeline_entries.paged_user_ids` and `gateway_connection_id`, and the Transport `gateway`, C-30.FR-4,
  FR-7, C-32.FR-19, S-148) and
  [`0035_gateway_call_signature`](../../internal/db/migrations/0035_gateway_call_signature.up.sql)
  (`gateway_calls.action_data` and `button_key_id`, the signed action data of a call and its key, C-30.FR-6, S-173) and
  [`0036_gateway_broken`](../../internal/db/migrations/0036_gateway_broken.up.sql)
  (the Broken state of Notification gateways on `connections`, C-30.FR-8, S-149) and
  [`0037_notification_rules`](../../internal/db/migrations/0037_notification_rules.up.sql)
  (`organizations.notification_rules` and the Notification rules of the Users, `notification_rules`, C-31, S-152) and
  [`0038_deliveries_configuration_only`](../../internal/db/migrations/0038_deliveries_configuration_only.up.sql)
  (`deliveries.configuration_only` and the claim index `deliveries_due_v2_idx`, which takes the edits of a change of
  configuration after the other due deliveries, C-11.FR-3, FR-15) and
  [`0039_route_message_settings_and_links_updates`](../../internal/db/migrations/0039_route_message_settings_and_links_updates.up.sql)
  (the kinds `route_message_settings` and `organization_links` of `open_group_updates`, the re-render of the open Root
  messages after a change of a Route's language, Snooze durations or templates, or of a Link rule or a Lookup table,
  C-12.FR-2, FR-3, FR-9, C-10.FR-6) and
  [`0040_footer_user_updates`](../../internal/db/migrations/0040_footer_user_updates.up.sql)
  (the kinds `user_name`, `account_links` and `service_account_name` of `open_group_updates`, with
  `open_group_updates.user_id` and `service_account_id`, and the indexes `alert_groups_snoozed_by_user_idx` and
  `alert_groups_snoozed_by_service_account_idx`, partial on the open Alert Groups, the re-render of the open Root messages whose footer names a User or
  a Service account after a change of their name or of the User's Account links, C-12.FR-12) and
  [`0041_destination_connection_updates`](../../internal/db/migrations/0041_destination_connection_updates.up.sql)
  (the kind `destination_connection` of `open_group_updates`, the re-render of the open Root messages of a Destination
  after a change of its Connection, C-12.FR-12) and
  [`0042_team_mentions`](../../internal/db/migrations/0042_team_mentions.up.sql)
  (the Team mentions, `team_mentions`, and what a check of a Connection found of its groups,
  `connections.slack_usergroups_read` and `connections.mattermost_groups_read`, C-25.FR-8, C-24.FR-1, FR-2, S-139) and
  [`0043_mention_entries`](../../internal/db/migrations/0043_mention_entries.up.sql)
  (the Mention entries, `mention_entries`, the conversion of the L1 Mention settings into them, the Alert Groups
  each Storm counts, `storm_alert_groups`, and the Mention `storm_started` of `delivery_events`, C-28.FR-1, FR-5,
  FR-7, S-140) and
  [`0044_telegram_discussion_members`](../../internal/db/migrations/0044_telegram_discussion_members.up.sql)
  (what the last Destination check of a Telegram Destination saw of the members of its discussion group,
  `destinations.telegram_absent_user_ids` and `destinations.telegram_members_checked_at`, C-27.FR-8, S-164) and
  [`0045_first_acknowledged_by`](../../internal/db/migrations/0045_first_acknowledged_by.up.sql)
  (`alert_groups.first_acknowledged_by_user_id`, who made the first acknowledgement, filled from the Timeline where it
  is whole, C-09.FR-27, S-174) and
  [`0046_escalation_chains`](../../internal/db/migrations/0046_escalation_chains.up.sql)
  (the Escalation chains with their steps, and the chains of Routes and Teams, C-32.FR-1 to FR-3, S-154) and
  [`0047_escalation_runs`](../../internal/db/migrations/0047_escalation_runs.up.sql)
  (the runs of the chains on Alert Groups, `escalation_runs` and `escalation_run_steps`, the timer kind
  `escalation_step` whose subject is the run, `timers.escalation_run_id`, the columns of the escalation entries of the
  Timeline and `alert_groups.chain_generation`, C-32.FR-4 to FR-7, FR-14 to FR-18, S-169) and
  [`0048_mention_delivery_events`](../../internal/db/migrations/0048_mention_delivery_events.up.sql)
  (the delivery events `mention_not_delivered` and `mention_delivered` of undelivered Mentions and the partial index
  `delivery_events_mentions_idx` that the warnings of the Destinations read, C-28.FR-3, C-11.FR-21, S-165) and
  [`0049_pages`](../../internal/db/migrations/0049_pages.up.sql)
  (the Pages by Mention, `pages` and `page_users`, the runs of Notification rules, `notification_rule_runs`, the timer
  kind `notification_rule_action` whose subject is the rule run, `timers.notification_rule_run_id`, the Thread replies
  of Pages and the Team mention or token and the importance of a Page in the Timeline, C-32.FR-3, FR-8 to FR-10,
  FR-19, C-31.FR-3, S-155),
  [`0050_assignees`](../../internal/db/migrations/0050_assignees.up.sql)
  (the Assignees of Alert Groups, `alert_group_assignees`, the Assignees after a change in the Timeline and the run
  step of the Pages and the runs of Notification rules, C-32.FR-12),
  [`0051_gateway_pages`](../../internal/db/migrations/0051_gateway_pages.up.sql)
  (the Pages through Notification gateways: the Page, the run and the rule run of each Alert Group of a call, the
  gateway and the call of a Page of the kind call and the reasons of a call, C-32.FR-3, FR-10, FR-12, C-31.FR-3,
  C-30.FR-4),
  [`0052_thread_replies_page_pending_index`](../../internal/db/migrations/0052_thread_replies_page_pending_index.up.sql)
  (`thread_replies_page_pending_idx`, the Page replies still to be sent that the delivery worker drops in Broken
  Destinations, C-32.FR-10),
  [`0053_alert_groups_evaluated_index`](../../internal/db/migrations/0053_alert_groups_evaluated_index.up.sql)
  (`alert_groups_evaluated_idx`, the open Alert Groups and those in their Grace period that each batch of the
  evaluation of the Teams lists by id, C-25.FR-13),
  [`0054_deliveries_alert_group_pending_index`](../../internal/db/migrations/0054_deliveries_alert_group_pending_index.up.sql)
  (`deliveries_alert_group_pending_idx`, the pending deliveries of Alert Groups by Alert Group, from which each batch of
  the walks of a change of configuration lists the resolved Alert Groups whose final edit waits, C-12.FR-12,
  C-26.FR-9),
  [`0055_deliveries_retention_index`](../../internal/db/migrations/0055_deliveries_retention_index.up.sql)
  (`deliveries_retention_idx`, the deliveries of Alert Groups that are not pending by their last change, which the
  retention of deliveries walks, C-09.FR-16),
  [`0056_managed_by`](../../internal/db/migrations/0056_managed_by.up.sql)
  (`managed_by`, the tool that keeps an object as code, on the twelve kinds of configuration of C-33.FR-11,
  [4.19](#419-managed-by)),
  [`0057_connections_managed_by_version`](../../internal/db/migrations/0057_connections_managed_by_version.up.sql)
  (`connections.managed_by_version`, the count of the saves of a Connection's mark alone, which its ETag adds to
  `version`, C-33.FR-11, [4.19](#419-managed-by)),
  [`0058_pages_destination_types`](../../internal/db/migrations/0058_pages_destination_types.up.sql)
  (`pages.destination_types`, the types of the Destinations of a Page's Thread replies, kept with the Page so that the
  retention of the replies does not take them, filled for the earlier Pages from the replies they still have,
  C-32.FR-18, FR-19, [4.18](#418-paging)),
  [`0059_route_loud_events`](../../internal/db/migrations/0059_route_loud_events.up.sql)
  (the Loud and Quiet settings of a Route, `routes.loud_events` and `routes.new_alerts_remove_ack`, all seven Loud
  events and false for every existing Route, C-36.FR-1, FR-10, [4.8](#48-routes)),
  [`0060_user_theme`](../../internal/db/migrations/0060_user_theme.up.sql)
  (`users.theme`, the theme of the web UI a User chose in the profile, `system` by default, C-39.FR-1, FR-2,
  [4.3](#43-users-sign-in-and-sessions)),
  [`0061_pages_outside_working_hours`](../../internal/db/migrations/0061_pages_outside_working_hours.up.sql)
  (`pages.outside_working_hours`, whether a Page was made outside the Working hours of its chain, null for the Pages
  made before it, C-40.FR-6, [4.18](#418-paging)),
  [`0062_route_message_layout`](../../internal/db/migrations/0062_route_message_layout.up.sql)
  (`routes.message_layout`, the message layout of a Route's own, null while it follows Muster's default, C-38.FR-1,
  FR-14, [4.8](#48-routes)),
  [`0063_maintenance_windows`](../../internal/db/migrations/0063_maintenance_windows.up.sql)
  (`maintenance_windows`, the Maintenance windows of Integrations, Routes and Teams, and the Permissions
  `maintenance:read` and `maintenance:write`, C-34.FR-1, FR-2, [4.20](#420-maintenance-windows)),
  [`0064_maintenance_window_timers`](../../internal/db/migrations/0064_maintenance_window_timers.up.sql)
  (the timer kinds of the start and the end of a Maintenance window, `timers.maintenance_window_id`, and the work rows
  their moments leave for its Alert Groups, the kinds `maintenance_window_keep_back` and `maintenance_window_release` of
  `open_group_updates` with `maintenance_window_id`, `cause` and `affected_count`, C-34.FR-1, FR-16,
  [4.10](#410-timers-and-storms), [4.20](#420-maintenance-windows)),
  [`0065_alert_groups_kept_back`](../../internal/db/migrations/0065_alert_groups_kept_back.up.sql)
  (`alert_groups.kept_back`, the Maintenance windows that keep an Alert Group back in
  `alert_group_maintenance_windows`, the index of the kept-back open Alert Groups by Route, and the lifecycle events
  `maintenance_started` and `maintenance_ended` with `timeline_entries.maintenance_window_id` and `cause`, C-34.FR-6 to
  FR-9, FR-13, FR-21, [4.9](#49-alert-groups-alerts-inside-them-and-the-timeline)),
  [`0066_deliveries_held_by_maintenance`](../../internal/db/migrations/0066_deliveries_held_by_maintenance.up.sql)
  (`deliveries.held_by_maintenance`, the Publications that a Maintenance window holds, and the claim index
  `deliveries_due_v3_idx`, which leaves them out in place of `deliveries_due_v2_idx`, C-34.FR-11,
  [4.11](#411-delivery)),
  [`0067_deliveries_maintenance_release`](../../internal/db/migrations/0067_deliveries_maintenance_release.up.sql)
  (`deliveries.published_after_maintenance_at`, the end of the window that released an Alert Group never published
  before, which the mark of its Root messages names, `deliveries.withheld_reason` with
  `deliveries_withheld_reason_check`, `alert_groups.created_kept_back`, which keeps an Alert Group created kept back
  out of every Storm count once released, and the Thread reply event `maintenance_ended` through
  `thread_replies_event_v3_check`, C-34.FR-12, FR-17 to FR-19, [4.11](#411-delivery)),
  [`0068_destination_test_runs`](../../internal/db/migrations/0068_destination_test_runs.up.sql) and
  [`0069_destination_test_presses`](../../internal/db/migrations/0069_destination_test_presses.up.sql)
  (the step-by-step tests of Destinations and the presses on their Test messages, C-42.FR-1, FR-5),
  [`0070_alert_group_attachments`](../../internal/db/migrations/0070_alert_group_attachments.up.sql)
  (`alert_groups.attached_to_id` and `resolved_with_id`, the main Alert Group an Alert Group is attached to and the one
  it resolved with, their partial indexes, `timeline_entries.other_alert_group_id`, `caused_by_user_id` and
  `caused_by_service_account_id`, the Permission
  `alert-groups:attach`, and the lifecycle events of Attach and Detach through the `_v6` and `_v5` CHECKs of the
  Timeline, `webhook_events_event_v6_check` and `thread_replies_event_v4_check`, C-37.FR-1 to FR-4, FR-15, FR-16,
  [4.9](#49-alert-groups-alerts-inside-them-and-the-timeline)),
  [`0071_replica_attachments`](../../internal/db/migrations/0071_replica_attachments.up.sql)
  (`replicas.supports_attachments` during a rolling update, NFR-11, [4.1](#41-reference-data-and-platform-state)),
  [`0072_attachment_state`](../../internal/db/migrations/0072_attachment_state.up.sql)
  (the state of both sides at commit, C-37.FR-5 and FR-6),
  [`0073_webhook_reach`](../../internal/db/migrations/0073_webhook_reach.up.sql)
  (the Destinations reached before retention, C-15.FR-2),
  [`0074_attachment_writes`](../../internal/db/migrations/0074_attachment_writes.up.sql)
  (a previous replica's writes and the membership of reached webhooks, C-37.FR-15, C-26.FR-6),
  [`0075_attachment_drain`](../../internal/db/migrations/0075_attachment_drain.up.sql)
  (the last refresh of an earlier replica, NFR-11),
  [`0076_attachment_upgrade`](../../internal/db/migrations/0076_attachment_upgrade.up.sql)
  (first registration and pending Team updates during an upgrade, NFR-11, C-26.FR-6),
  [`0077_team_webhook_condition`](../../internal/db/migrations/0077_team_webhook_condition.up.sql)
  (the check of the current Team entry, C-26.FR-4 and FR-6),
  [`0078_team_webhook_reach`](../../internal/db/migrations/0078_team_webhook_reach.up.sql)
  (webhook recipients on Team saves by either version, C-15.FR-2, C-26.FR-4 and FR-6),
  [`0079_legacy_webhook_rise`](../../internal/db/migrations/0079_legacy_webhook_rise.up.sql)
  (a webhook reached again by an earlier replica, C-26.FR-4),
  [`0080_route_webhook_reach`](../../internal/db/migrations/0080_route_webhook_reach.up.sql)
  (Route entry changes on existing webhook pairs, C-26.FR-6),
  [`0081_team_webhook_membership`](../../internal/db/migrations/0081_team_webhook_membership.up.sql)
  (Team joins and delivery to Teams on existing webhook pairs, C-26.FR-4 and FR-6),
  [`0082_organization_direct_messages`](../../internal/db/migrations/0082_organization_direct_messages.up.sql)
  (the Organization's direct messages setting and the bot of an inbound Bridge link, C-43.FR-2 and FR-23),
  [`0083_direct_messages`](../../internal/db/migrations/0083_direct_messages.up.sql)
  (Pages by direct message, C-43.FR-5, FR-9, FR-17 and FR-24),
  [`0084_telegram_chat_holds`](../../internal/db/migrations/0084_telegram_chat_holds.up.sql)
  (Telegram RetryAfter across replicas, C-14.FR-7 and C-43.FR-11),
  [`0085_direct_snooze_buttons`](../../internal/db/migrations/0085_direct_snooze_buttons.up.sql)
  (the durations of a direct message's Snooze buttons, C-43.FR-7 and FR-14),
  [`0086_direct_bridge_bot`](../../internal/db/migrations/0086_direct_bridge_bot.up.sql)
  (the original Bridge bot of a direct message, C-43.FR-2, FR-8 and FR-14),
  [`0087_account_links_direct_unreachable`](../../internal/db/migrations/0087_account_links_direct_unreachable.up.sql)
  (Account links unreachable by direct message, C-43.FR-19),
  [`0088_message_profiles`](../../internal/db/migrations/0088_message_profiles.up.sql)
  (Message profiles, the Organization default and status styles, C-44.FR-1),
  [`0089_route_message_profiles`](../../internal/db/migrations/0089_route_message_profiles.up.sql)
  (the Message profile selection and differences on a Route, C-44.FR-4),
  [`0090_group_presentations`](../../internal/db/migrations/0090_group_presentations.up.sql)
  (the presentation of each Alert Group and the upgrade boundary, C-44.FR-7 and FR-32),
  [`0091_presentation_changes`](../../internal/db/migrations/0091_presentation_changes.up.sql)
  (legacy edits for the open Alert Groups at commit, C-44.FR-8),
  [`0092_profile_template_failures`](../../internal/db/migrations/0092_profile_template_failures.up.sql)
  (template outcomes, C-44.FR-12),
  [`0093_thread_presentation_data`](../../internal/db/migrations/0093_thread_presentation_data.up.sql)
  (Thread event values, C-44.FR-14),
  [`0094_telegram_publications`](../../internal/db/migrations/0094_telegram_publications.up.sql)
  (the original Telegram channel and discussion, C-44.AC-17),
  [`0095_profile_activation`](../../internal/db/migrations/0095_profile_activation.up.sql)
  (replica drain and the switch to the saved presentation, C-44.FR-22 and FR-32),
  [`0096_test_destinations`](../../internal/db/migrations/0096_test_destinations.up.sql)
  (test Destinations and separate Editor test session readiness, C-45.FR-4 and FR-11) and
  [`0097_message_test_sessions`](../../internal/db/migrations/0097_message_test_sessions.up.sql)
  (editor operations, confirmed addresses and idle expiry, C-45.FR-5 through FR-7 and FR-11), in
  `internal/db/migrations/` — golang-migrate
  format, hand-written SQL,
  embedded in the binary, the same directory `sqlc` reads
  ([ADR-0006](../adr/0006-postgresql-only-storage-and-queues.md))
- PostgreSQL 14 or newer; one extension, `pg_trgm`

This document explains the physical schema of L1: every table group with its purpose, key columns, invariants, indexes,
partitioning and retention, and the capability and ADR it serves. Terms follow [`CONTEXT.md`](../../CONTEXT.md); the
conceptual model it implements is section 6 of [`architecture.md`](../architecture.md). Capability ids (`C-NN`) refer to
the files under [`prd/l1/`](../prd/l1/); `area.setting` names refer to [`defaults.md`](../prd/l1/defaults.md).

Contents: [1. Conventions](#1-conventions) · [2. Inventory](#2-inventory) · [3. Diagrams](#3-entity-relationship-diagrams) ·
[4. Table groups](#4-table-groups) · [5. Queues and claims](#5-queues-and-claims) ·
[6. Partitions and retention](#6-partitions-and-retention) · [7. Decisions](#7-decisions-and-alternatives) ·
[8. Validation](#8-validation) · [9. Resolved design questions](#9-resolved-design-questions)

---

## 1. Conventions

**Keys.** Every table has an internal `bigint GENERATED ALWAYS AS IDENTITY` key that never leaves the server. Resources
exposed through the API carry an opaque `public_id`, unique per Organization: `UNIQUE (org_id, public_id)`. It is
generated in Go: a two-letter type prefix and 12 random characters of Crockford base32 (60 bits), stored in canonical
upper case, for example `AGK7M3QX9P2RTA`; the API accepts any case and normalizes `O` to `0` and `I`, `L` to `1` before
the lookup. A `CHECK` on every `public_id` column pins its table's prefix and the alphabet — a regular expression per
column rather than a domain, which `sqlc` cannot read; `api_tokens` ties the prefix to the token kind (`PT` or `ST`).
The prefix table is in [`api/README.md`](../../api/README.md#public_id-format). URLs, the API and signed buttons use
`public_id`; people use the Alert Group number `#N` ([ADR-0003](../adr/0003-route-first-then-group-by-label-list.md),
[ADR-0008](../adr/0008-spec-first-openapi-and-api-conventions.md)). On partitioned tables `public_id` is indexed but
cannot be unique across partitions (a unique index must include the partition key); its randomness carries uniqueness.

**Organization scope.** Every organization-scoped table has `org_id bigint NOT NULL REFERENCES organizations (id)` from
day one, although L1 has a single Organization, and every query filters by it — the architecture lint parses the
queries ([ADR-0016](../adr/0016-flat-domain-packages-command-layer-and-architecture-lints.md)). Indexes used by
org-scoped queries lead with `org_id`. Installation-level tables have no `org_id`, on purpose: `roles`, `permissions`,
`role_permissions` (reference data), `keyring_state`, `replicas`, `runtime_state` and `downtime_periods` (one Muster
installation, one Keyring, one Leader). Authentication lookups cannot start from an Organization, because the request
carries only a secret or an id from a path: session cookies, API tokens, Integration tokens, password setup and Telegram
link tokens and the tokens of iCal feeds are found by their hash alone (each hash column is globally unique), and
messenger callbacks by the Connection in their path; these queries yield the Organization and are the lint's
allow-list. Background work is not on that list: worker claims, Leader scans, retention deletes and pruning run per
Organization — they iterate over the Organizations (one in L1) and pass `org_id` to every query, as the claims of
[section 5](#5-queues-and-claims) show.

**Time.** Every timestamp is `timestamptz` and is passed from Go, so tests drive windows and timers with a virtual clock
([ADR-0006](../adr/0006-postgresql-only-storage-and-queues.md)). No business column has a `now()` default. The single
exception is `audit_log.recorded_at DEFAULT now()`: a database-side receipt time next to the business time `at`, kept
for tamper evidence. Durations are stored as integer seconds (`*_seconds`) or, for the liveness clock, milliseconds
(`*_ms`), matching the API conventions.

**Closed value sets** (statuses, kinds, Transports, error classes, Mention names, lifecycle events) are `text` with a
`CHECK`, not `ENUM` types. Widening a set later is an expand/contract migration that replaces the `CHECK`
(`NOT VALID`, then `VALIDATE`), instead of `ALTER TYPE ... ADD VALUE`, which cannot be undone. Go keeps typed constants;
CI compares them with the `CHECK` lists.

**Secrets** ([ADR-0011](../adr/0011-application-level-secret-encryption.md)) are never stored in plaintext. Each secret
field is a triple `<name>_ciphertext bytea` (AES-256-GCM), `<name>_key_id text` (the Keyring key that encrypted it) and
`<name>_updated_at` (for the API's "set, and when it last changed"); a `CHECK` keeps ciphertext and key id together. The
view [`encrypted_values`](#414-encrypted_values-view) lists every encrypted value with its key id. Tokens Muster issues
(`mstr_pat_`, `mstr_sat_`, `mstr_int_`, `mstr_cal_`, session cookies, password setup links, link tokens and codes) are
stored only as 32-byte SHA-256 hashes; they are high-entropy and only ever verified. TOTP recovery codes are short, so
they are hashed with argon2id (PHC string) instead.

**Optimistic locking.** Configuration rows carry `version bigint` (default 1). The ETag is derived from it; an update is
`... SET version = version + 1 WHERE id = $1 AND version = $2`, and zero updated rows is a `412`
([ADR-0008](../adr/0008-spec-first-openapi-and-api-conventions.md)). The Route list has its own
`organizations.route_order_version`, because its ETag covers the order. The ETag of a Connection is `version` plus
`connections.managed_by_version`, which only a save of its mark `managed_by` alone moves, so that such a save keeps the
`version` that the Leader's sockets and pollers and the version-guarded writes follow ([4.19](#419-managed-by)).
Runtime columns on configuration rows (Heartbeat state, health, counters) never touch `version`.

**Soft deletion** is used where history keeps pointing at a row: Integrations, Routes, Connections, Destinations,
Service accounts (`deleted_at`) and Users (`status = 'deleted'`, pseudonymized). Unique names are partial indexes
`WHERE deleted_at IS NULL`, so a name can be reused. Nothing in L1 hard-deletes these rows. A deleted Destination keeps
its row but loses its secrets once the final edits of its open Root messages are done
([4.5](#45-connections-destinations-and-account-links)). A deleted Connection loses its bot token (and proxy password,
Telegram webhook secret token and Bridge push secret) at once: `connections_bot_token_check` allows a missing token only
on a deleted row.

**One writer per table.** The architecture lint "only `groups` writes Alert Group tables" applies to `alert_groups`,
`alert_group_alerts`, `timeline_entries`, `notes` and `alert_group_counters`. Snapshot processing (`ingest`) writes the
Snapshot tables and `alerts`; `delivery` writes the delivery tables and `delivery_events`, called inside the
dispatcher's transaction for the re-render step; `audit` appends to `audit_log`.

**Migrations.** The file runs in one transaction and starts with `SET LOCAL lock_timeout` and `statement_timeout`;
later migrations keep that pattern and follow expand/contract
([ADR-0006](../adr/0006-postgresql-only-storage-and-queues.md)). A run that applied at least one migration ends with
`ANALYZE` of the tables of the current schema, partitioned tables with their partitions, under the migration advisory
lock (`schema_analyzed`). The migration creates no data except the reference
rows of `roles`, `permissions` and `role_permissions`. The Organization and its companions — the outbound policy, the
Default route, the built-in "Muster" Integration, the built-in "Explore" Link rule, Compact and Detailed, the Keyring state with the canary
and the bootstrap Admin — are created by Go at first start under the migration advisory lock, with the values of
`defaults.md` (C-02.FR-7, C-02.FR-23, C-03.FR-22). The `alert_group_counters` row is the exception: `groups`, its only
writer, creates it with the first Alert Group ([4.2](#42-organization)).

## 2. Inventory

57 tables (5 of them partitioned) and 1 view; 90 explicit indexes in the migration. Later migrations add columns,
indexes, one short-lived table, `bridge_events_seen` (0011), the Request log, `request_log` (0013), the queue of
changes of configuration that reach the open Alert Groups, `open_group_updates` (0021), the Teams, `teams` and
`team_users` (0022), the Team matchers and the Teams of Alerts and Alert Groups, `team_matchers`, `alert_teams` and
`alert_group_teams` (0024), the Schedules, `schedules`, `rotation_layers`, `rotation_layer_users` and
`schedule_overrides` (0025), the personal iCal feeds, `ical_feeds` (0026), the identity provider entries
of the Teams, `team_idp_entries` (0030), the Destinations of the Teams, `team_destinations` (0032), and the contacts at
Notification gateways with their codes, `gateway_contacts` and `gateway_contact_codes` (0033), and the calls through
them, `gateway_calls` and `gateway_call_items` (0034), the Notification rules of the Users, `notification_rules`
(0037), the Team mentions, `team_mentions` (0042), and the Mention entries of the Destinations, `mention_entries`,
and the Alert Groups each Storm counts, `storm_alert_groups` (0043), and the Escalation chains, `escalation_chains`,
`escalation_steps` and `escalation_step_users`, with the chains of Routes and Teams, `route_escalation_chains` and
`team_escalation_chains` (0046), and the runs of the chains, `escalation_runs` and `escalation_run_steps` (0047), and
the Pages with their people and the runs of the Notification rules, `pages`, `page_users` and `notification_rule_runs`
(0049), and the Assignees of Alert Groups, `alert_group_assignees` (0050), and the Maintenance windows,
`maintenance_windows` (0063), and the windows that keep Alert Groups back, `alert_group_maintenance_windows` (0065),
and the step-by-step tests of Destinations, `destination_test_runs` (0068), and the presses on their Test messages,
`destination_test_presses` (0069). With `webhook_reach` (0073), `attachment_drain` (0075), `direct_messages` (0083),
`telegram_chat_holds` (0084) and `message_profiles` (0088) the schema had 100 tables.
Migration 0097 adds three tables for Editor test sessions.

| Group | Tables | Writer | Retention |
|---|---|---|---|
| Reference data | `roles`, `permissions`, `role_permissions` | migrations | — |
| Platform state | `keyring_state`, `replicas`, `runtime_state`, `downtime_periods` | runtime, Leader, CLI | stale replicas pruned |
| Organization | `organizations`, `outbound_policies`, `alert_group_counters` | organization; `alert_group_counters` only `groups` | — |
| Message profiles | `message_profiles` | messageprofiles | Built-ins are permanent |
| Alert Group presentations | `alert_group_presentations`, `alert_group_presentation_changes` | groups | with the Alert Group summary |
| Message profile upgrade | `message_profile_upgrade`, `message_profile_dirty`, `message_profile_drain` | groups, keyring, messagetests, database triggers | a completed sweep clears its checkpoint |
| Editor test sessions | `message_test_sessions`, `message_test_operations`, `message_test_posts` | messagetests | prune after `message_test.idle_timeout` |
| Users and sign-in | `users`, `user_totp`, `user_recovery_codes`, `sessions`, `sign_in_throttles`, `password_setups`, `oidc_auth_requests`, `oidc_settings`, `oidc_checks` | users / auth | expired rows pruned |
| API tokens | `service_accounts`, `api_tokens`, `api_token_permissions` | users / auth | — |
| Messengers | `connections`, `destinations`, `destination_secrets`, `destination_test_runs`, `destination_test_presses`, `mention_entries`, `account_links`, `account_link_requests`, `bridge_events_seen` | destinations, account links, connections; `teams` clears `destinations.owning_team_id` when it deletes the Team; `mention_entries` mentions, called by destinations at a save and by teams when a Team names a Destination; `destination_test_presses` destinations, called by the interactive path of each messenger | expired requests and handled Bridge event ids pruned; `mention_entries` with their Destination's row; `destination_test_runs` when they end or idle past `destination_test.idle_timeout`, lazily, and with their Destination's row; `destination_test_presses` with their run |
| Ingestion | `integrations`, `integration_tokens`, `ingest_claims`, **`stored_snapshots`**, **`snapshot_bodies`** | integrations, ingest | 14 days, daily partitions |
| Snapshot semantics | `alertmanager_routes`, `alertmanager_groups`, `alerts`, `alert_presences`, `alert_teams` | ingest, routing; `alert_teams` routing, and `groups`, which only adds | 90 days after resolution, batched delete; `alert_teams` with its Alert |
| Routing | `routes`, `route_matchers`, `route_destinations`, `route_escalation_chains`, `route_suggestion_dismissals` | routing; `teams` clears `routes.owning_team_id` when it deletes the Team | `route_escalation_chains` with its chain |
| Open Alert Group updates | `open_group_updates` | routing, organization, destinations, teams, links, users, account links, tokens and maintenance insert, `groups` claims and deletes | deleted with the last batch of its run; the rows of a Maintenance window with the window |
| Teams | `teams`, `team_users`, `team_matchers`, `team_idp_entries`, `team_mentions`, `team_escalation_chains` | teams, called by OIDC at a sign-in or a re-check for the membership through the identity provider; users takes a deleted user out of `team_users` through the Teams; connections deletes the `team_mentions` of a Connection it deletes and gives each Team they belonged to a new `version` | deleted Teams kept, marked deleted; `team_mentions` with their Team or Connection |
| Notification gateways | `gateway_contacts`, `gateway_contact_codes`, `gateway_calls`, `gateway_call_items` | gateways; users erases a deleted user's rows through the gateways | codes pruned a day after they expired, with the Account link requests; contacts with their removal or their User's deletion; items with their Alert Group, ended calls once they have none |
| Telegram | `telegram_chat_holds` | delivery | short-lived pruning after both deadlines |
| Direct messages | `direct_messages` | delivery, in the dispatcher’s transaction when queued or stopped | with the Page and its Alert Group |
| Paging | `notification_rules`, `escalation_chains`, `escalation_steps`, `escalation_step_users`, `escalation_runs`, `escalation_run_steps`, `notification_rule_runs`, `pages`, `page_users` | notificationrules, its rule runs in the dispatcher's transaction; users deletes a deleted user's row through the Notification rules; escalation, the runs in the dispatcher's transaction; `groups` deletes `escalation_run_steps` in the retention of the details, and writes `pages` and `page_users`, a Page as its dispatcher records it and its outcome as delivery reports it | `notification_rules` with "Reset to the Organization's rules" or the User's deletion; steps with their chain; run steps with the details (`retention.alert_details`, by the Leader task `alert_group_retention`); runs, rule runs and Pages with their Alert Group |
| Schedules | `schedules`, `rotation_layers`, `rotation_layer_users`, `schedule_overrides`, `ical_feeds` | schedules; users deletes a deleted user's `ical_feeds` row through the Schedules | deleted with their Schedule; a feed with its revocation or its User's deletion |
| Maintenance windows | `maintenance_windows` | maintenance | a planned window with its deletion or its object's; ended windows `retention.audit_log` after their end, by the Leader task `maintenance_window_retention` (C-34.FR-3) |
| Alert Groups | `alert_groups`, `alert_group_alerts`, `alert_group_teams`, `alert_group_assignees`, `alert_group_maintenance_windows`, **`timeline_entries`**, `notes` | `groups` only | summaries, their Notes and their Teams 2 years; details 90 days; Assignees only while firing; the windows that keep one back only while they do, and with the Alert Group or the window |
| Timers and Storms | `timers`, `storms`, `storm_alert_groups` | `groups`, timers, delivery, escalation (the timers of runs), notificationrules (the timers of rule runs), maintenance (the timers of windows); `storm_alert_groups` delivery, as a Storm starts and joins | queue rows deleted when done; `storm_alert_groups` with its Storm or its Alert Group; the timer of a run or a rule run with its run, of a window with its window |
| Delivery | `deliveries`, `thread_replies`, `webhook_events`, **`delivery_events`**, `telegram_post_copies`, `rate_limit_buckets` | delivery | events 90 days, monthly partitions |
| Request log | `request_log` | requestlog | newest `request_log.max_records` per owner and `request_log.max_age`; batched `DELETE` every minute |
| Links | `lookup_tables`, `lookup_table_entries`, `link_rules`, `link_rule_matchers` | messages | — |
| Audit | **`audit_log`** | audit | 1 year, monthly partitions, append-only |
| View | `encrypted_values` | — | — |

## 3. Entity-relationship diagrams

Physical tables with their main columns. A solid line is a foreign key; a dotted line is a reference without a foreign
key, kept by the single writer — used for partitioned tables, which reference only `organizations`
([section 7](#7-decisions-and-alternatives)). `organizations` is drawn only where it owns top-level configuration; every
table carries `org_id`.

### 3.1 Identity and access

```mermaid
erDiagram
    organizations ||--o{ users : has
    organizations ||--o{ service_accounts : has
    organizations ||--o| oidc_settings : has
    roles ||--o{ users : "role of"
    roles ||--o{ service_accounts : "role of"
    roles ||--o{ role_permissions : grants
    permissions ||--o{ role_permissions : "granted in"
    users ||--o{ sessions : "signs in with"
    users ||--o| oidc_checks : "re-checked by"
    users ||--o| user_totp : enrols
    users ||--o{ user_recovery_codes : holds
    users ||--o{ password_setups : "sets password with"
    users ||--o{ api_tokens : "owns personal"
    service_accounts ||--o{ api_tokens : "owns"
    api_tokens ||--o{ api_token_permissions : "narrowed to"
    permissions ||--o{ api_token_permissions : "named in"
    users ||--o{ account_links : has
    connections ||--o{ account_links : "identity space"
    users ||--o{ account_link_requests : starts
    connections ||--o{ account_link_requests : "bot of"

    users {
        bigint id PK
        bigint org_id FK
        text public_id UK
        text login UK "case-insensitive"
        text email "optional"
        text role FK
        text source "how it was created"
        text status "active disabled deleted"
        text password_hash "argon2id, never with an identity"
        text oidc_issuer "OIDC identity, never with a password"
        text oidc_subject "unique with issuer"
        bytea oidc_offline_token_ciphertext "Secret"
        timestamptz oidc_last_contact_at
        timestamptz oidc_refused_at "tokens refused"
    }
    oidc_checks {
        bigint user_id PK
        timestamptz deadline "every recheck interval"
        timestamptz lease_until
    }
    sessions {
        bigint id PK
        bigint user_id FK
        bytea token_hash UK
        text state "active totp_required totp_enrolment_required"
        text method "local oidc"
        timestamptz idle_expires_at
        timestamptz expires_at
        timestamptz ended_at
    }
    user_totp {
        bigint user_id PK
        bytea seed_ciphertext "Secret"
        bytea pending_seed_ciphertext "Secret"
        bigint last_used_step "replay guard"
    }
    api_tokens {
        bigint id PK
        text kind "personal service_account"
        bigint user_id FK
        bigint service_account_id FK
        bytea token_hash UK "mstr_pat_ or mstr_sat_"
        timestamptz expires_at
        timestamptz revoked_at
    }
    account_links {
        bigint id PK
        bigint user_id FK
        text messenger "telegram mattermost bridge slack"
        bigint connection_id FK
        text identity_space "generated: telegram, or messenger:connection_id"
        text external_id "UK with identity_space"
        text display_name "Bridge links"
    }
    account_link_requests {
        bigint id PK
        text messenger "telegram mattermost bridge slack"
        text method "token code; required for bridge"
        bytea secret_hash "token or code"
        bigint attempts
        timestamptz expires_at
    }
    oidc_settings {
        bigint org_id PK
        text issuer_url
        bytea client_secret_ciphertext "Secret"
        date client_secret_expires_on
        jsonb group_mappings "read by 0.1"
        jsonb role_mappings "from 0.2.0"
        text unmatched_role
    }
```

### 3.2 Ingestion and Alerts

```mermaid
erDiagram
    organizations ||--o{ integrations : has
    integrations ||--o{ integration_tokens : accepts
    integrations ||--|| ingest_claims : "processing lease"
    integrations ||..o{ stored_snapshots : receives
    snapshot_bodies ||..o{ stored_snapshots : "body by hash and day"
    integrations ||--o{ alertmanager_routes : learns
    alertmanager_routes ||--o{ alertmanager_groups : contains
    integrations ||--o{ alerts : reports
    alerts ||--o{ alert_presences : "listed in"
    alertmanager_groups ||--o{ alert_presences : lists
    routes |o--o{ alerts : took

    integrations {
        bigint id PK
        text name UK "among non-deleted"
        boolean builtin "the Muster Integration"
        jsonb static_labels
        bigint duplicate_window_seconds
        text heartbeat_state "not_configured waiting live lost"
        bigint liveness_clock_ms "counted live time"
    }
    stored_snapshots {
        bigint id PK
        timestamptz received_at PK "daily partitions"
        bigint integration_id
        text source "webhook internal"
        bytea body_sha256
        text state "pending processed failed"
        timestamptz replayed_at "set by replay"
        bigint_array route_ids
    }
    snapshot_bodies {
        bigint org_id PK
        bytea body_sha256 PK
        date body_day PK "daily partitions"
        bytea body "as received"
    }
    alertmanager_routes {
        bigint id PK
        text route_path
        bigint learned_repeat_interval_ms
    }
    alertmanager_groups {
        bigint id PK
        text group_key
        bigint window_seq "duplicate window"
        boolean truncated
        timestamptz last_snapshot_at
    }
    alerts {
        bigint id PK
        bigint integration_id FK
        text fingerprint "UK with integration"
        jsonb labels
        text status "firing resolved"
        timestamptz starts_at "source clock"
        bigint episode
        text resolve_reason
        bigint route_id FK
    }
    alert_presences {
        bigint alert_id PK
        bigint alertmanager_group_id PK
        text state "listed missed gone stale"
        timestamptz missed_since
        bigint last_seen_clock_ms
        bigint last_listed_window
    }
```

### 3.3 Alert Groups and timers

```mermaid
erDiagram
    organizations ||--|| alert_group_counters : "numbers"
    routes ||--o{ alert_groups : "groups into"
    users |o--o{ alert_groups : owns
    alert_groups ||--o{ alert_group_alerts : contains
    alerts ||--o{ alert_group_alerts : "firings"
    alert_groups ||..o{ timeline_entries : records
    alert_groups ||--o{ notes : "kept with"
    alert_groups ||--o{ timers : schedules
    storms ||--o{ timers : "calm check"
    routes ||--o{ storms : "has"
    storms ||--o{ storm_alert_groups : counts
    alert_groups ||--o{ storm_alert_groups : "counted by"
    alert_groups |o--o{ alert_groups : "firing again after"
    routes |o--o{ alert_groups : "moved from"

    alert_groups {
        bigint id PK
        text public_id UK
        bigint number UK "per organization, no gaps"
        bigint route_id FK
        bigint moved_from_route_id FK "moved to the Default route"
        bytea group_key_sha256 "one open per route and key"
        text title "trigram"
        text summary "trigram"
        jsonb common_labels "GIN"
        bigint_array integration_ids "GIN"
        text status "firing acknowledged snoozed resolved"
        bigint owner_user_id FK "users only"
        timestamptz snooze_until
        bigint snoozed_by_user_id FK "or a Service account"
        text resolved_by_kind "user system"
        timestamptz reopen_deadline
        text prior_status "restored by Reopen"
        timestamptz grace_deadline
        bigint event_seq
    }
    alert_group_alerts {
        bigint id PK
        bigint alert_group_id FK
        bigint alert_id FK
        bigint episode
        text state "firing resolved moved"
    }
    timeline_entries {
        bigint id PK
        timestamptz at PK "monthly partitions"
        bigint alert_group_id
        text kind "status alerts timers system"
        text event "lifecycle event"
        text loudness "loud quiet"
        text_array mentions
        text transport
    }
    notes {
        bigint id PK
        bigint alert_group_id FK "deleted with the summary row"
        bigint event_seq "its note_added event"
        text body
        text actor_kind "user service_account"
        text transport "ui api"
    }
    timers {
        bigint id PK
        bigint alert_group_id FK
        bigint storm_id FK
        text kind
        timestamptz deadline
        timestamptz lease_until
    }
    storms {
        bigint id PK
        bigint route_id FK
        timestamptz started_at
        timestamptz ended_at
    }
```

### 3.4 Routing and delivery

```mermaid
erDiagram
    routes ||--o{ route_matchers : "picks with"
    routes ||--o{ route_destinations : "delivers to"
    destinations ||--o{ route_destinations : "used by"
    connections |o--o{ destinations : "posts through"
    destinations ||--o{ destination_secrets : holds
    destinations ||--o{ mention_entries : "mentions through"
    alert_groups ||--o{ deliveries : "desired state"
    storms |o--o{ deliveries : "summary or held"
    destinations ||--o{ deliveries : "reconciled to"
    deliveries ||--o{ thread_replies : "follow-ups"
    alert_groups ||--o{ webhook_events : "ordered by sequence"
    destinations ||--o{ webhook_events : "events mode"
    destinations ||..o{ delivery_events : records
    alert_groups |o..o{ delivery_events : "merged into Timeline"
    connections ||--o{ telegram_post_copies : buffers
    connections ||--o{ bridge_events_seen : "handled events"
    routes ||--o{ open_group_updates : "changed for its open Alert Groups"
    destinations |o--o{ open_group_updates : "button set changed"
    teams |o--o{ open_group_updates : "saved, open Alert Groups evaluated"
    users |o--o{ open_group_updates : "name or Account links changed"
    service_accounts |o--o{ open_group_updates : "renamed"

    routes {
        bigint id PK
        text name UK "among non-deleted"
        bigint position
        boolean is_default "exactly one"
        text minimum_severity "none warning critical"
        boolean urgent "minimum_severity = critical"
        text_array group_key
        bigint reopen_window_seconds
        bigint grace_period_seconds
        text template_root_message
    }
    connections {
        bigint id PK
        text type "mattermost telegram bridge slack"
        bytea bot_token_ciphertext "Secret"
        text telegram_bot_api_base_url
        bigint telegram_update_offset
        text bridge_base_url
        text bridge_event_delivery "poll push"
        text bridge_events_cursor "poll mode"
        bytea bridge_push_secret_ciphertext "Secret"
        jsonb bridge_info
        text slack_event_mode "socket http"
        bytea slack_app_token_ciphertext "Secret"
        bytea slack_signing_secret_ciphertext "Secret"
        text slack_team_id
        jsonb proxy
        timestamptz gateway_broken_since "a Broken Notification gateway"
        timestamptz gateway_next_probe_at
    }
    destinations {
        bigint id PK
        text type "mattermost telegram webhook bridge slack"
        bigint connection_id FK "type-checked"
        text telegram_channel_id "the only Telegram setting"
        bigint telegram_discussion_chat_id "found by the check"
        bigint_array telegram_absent_user_ids "Users outside the discussion group"
        text bridge_channel_id "as its messenger names it"
        text slack_channel_id "C… or G…, as entered"
        text webhook_mode "events template both"
        bytea signing_secret_ciphertext "Secret"
        jsonb mentions "L1, not written from 0043"
        text health "healthy broken"
        timestamptz next_probe_at
        timestamptz deleted_at "secrets wiped after final edits"
    }
    deliveries {
        bigint id PK
        bigint alert_group_id FK
        bigint destination_id FK
        text state
        bigint desired_version
        bytea desired_hash
        text message_id
        timestamptz publication_started_at
        jsonb response_values "extracted values"
        bigint attempts
        timestamptz next_attempt_at
        timestamptz lease_until
    }
    thread_replies {
        bigint id PK
        bigint delivery_id FK
        text event
        text state "collecting pending sent dropped"
        timestamptz next_attempt_at
    }
    webhook_events {
        bigint id PK
        bigint alert_group_id FK
        bigint sequence "UK per destination and group"
        text webhook_id UK
        text state "pending delivered not_delivered"
    }
    delivery_events {
        bigint id PK
        timestamptz occurred_at PK "monthly partitions"
        bigint destination_id
        bigint alert_group_id
        text kind
    }
    telegram_post_copies {
        bigint connection_id PK
        bigint channel_chat_id PK
        bigint channel_message_id PK
        bigint copy_message_id
    }
    bridge_events_seen {
        bigint connection_id PK
        text event_id PK
        timestamptz seen_at "pruned after the dedup window"
    }
```

### 3.5 Configuration, audit and platform

```mermaid
erDiagram
    organizations ||--|| outbound_policies : has
    organizations ||--o{ message_profiles : has
    organizations ||--o{ lookup_tables : has
    lookup_tables ||--o{ lookup_table_entries : rows
    organizations ||--o{ link_rules : has
    link_rules ||--o{ link_rule_matchers : "applies when"
    organizations ||..o{ audit_log : records
    users |o..o{ audit_log : "acts in"
    service_accounts |o..o{ audit_log : "acts in"

    organizations {
        bigint id PK
        text time_zone
        text workday_start
        text week_start
        jsonb severity_mapping
        text_array instance_labels
        bigint retention_alert_details_days
        bigint oidc_token_grace_seconds
        bytea outgoing_heartbeat_url_ciphertext "Secret"
        jsonb buttons "button set, all by default"
        bigint default_message_profile_id FK
        jsonb message_status_styles
        text_array message_label_exclusions
        bigint version "ETag"
    }
    audit_log {
        bigint id PK
        timestamptz at PK "monthly partitions"
        text actor_kind
        bigint api_token_id
        text transport
        text action
        jsonb diff
    }
    keyring_state {
        boolean singleton PK
        text active_key_id
        bytea canary_ciphertext
    }
    replicas {
        text replica_id PK
        text_array key_ids
        timestamptz refreshed_at
        boolean supports_attachments
    }
    runtime_state {
        boolean singleton PK
        text leader_replica_id
        timestamptz alive_at
        timestamptz recovery_until
        bigint dev_clock_offset_seconds
    }
    downtime_periods {
        bigint id PK
        timestamptz started_at
        timestamptz ended_at
    }
```

## 4. Table groups

### 4.1 Reference data and platform state

Serves C-02, C-03.FR-2, C-20.FR-6–7; [ADR-0007](../adr/0007-active-replicas-with-advisory-lock-leader.md),
[ADR-0011](../adr/0011-application-level-secret-encryption.md).

- **`roles`, `permissions`, `role_permissions`** — the three fixed Roles, the closed Permission set of the API
  specification and the default allocation of [reference.md](../prd/l1/reference.md#roles-and-permissions), seeded by
  the migration. Permission checks are made against Permissions, never Roles (C-03.FR-2); the application loads the
  allocation at startup and a test compares the seed with the reference matrix. The allocation was confirmed with the
  C-03 sign-in story (P-42); changing it is a new migration. `users.role`, `service_accounts.role` and `api_token_permissions.permission` are
  foreign keys into these tables, so an unknown Role or Permission cannot be stored.
- **`keyring_state`** (singleton) — the active key id and the key canary. `CHECK (canary_key_id = active_key_id)`
  encodes the rule that activation re-encrypts the canary in the same transaction, so removing an old key never breaks
  startup. Written under the migration lock at first start and by `muster secrets rotate-key`.
- **`replicas`** — one row per running replica: the key ids it holds and `refreshed_at`, refreshed every
  `replica.key_record_refresh`; a replica is live while the row is younger than `replica.live_expiry`. Activation
  refuses when a live replica lacks the key; the System status page lists live replicas. Rows not refreshed for
  `replica.prune_after` are pruned by the Leader. `started_at` is the start of the replica, or of its latest
  registration: a replica that could not refresh its row for longer than `leader.absence_notice` (it lost the database)
  re-registers with a new `started_at` when it reaches the database again.
  Migration 0071 adds `supports_attachments`, false for existing rows and by default for inserts by older replicas.
  A replica that handles attachments sets it to true on registration and every refresh. During a rolling update,
  single and bulk Attach check for a live replica with the flag still false, using `refreshed_at` on the real clock.
  Such a replica could resolve a main Alert Group without resolving its attached Alert Groups (C-37.FR-6), so both
  Commands return `409` `attachment_upgrade_in_progress` until two minutes after the last such refresh.
- **`attachment_drain`** (migration 0075) — at most one row. An earlier replica removes its record before
  finishing requests, including Route saves that can publish a Root message without saving an Alert Group.
  On deletion, `replicas_attachment_drain` keeps the latest `refreshed_at` of replicas without attachment support.
  This preserves their original real-clock expiry for Attach without keeping their keys or showing them as live.
  A stale row or a capable replica shutting down cannot restart the wait.
  Migration 0076 adds `registered`, false until the first capable replica registers. On a database with Alert
  Groups, registration keeps the later of the saved timestamp and its own real-clock refresh. This covers requests
  still finishing after a removal just before migration 0075, even if a second removal already created the row.
  On an empty database without a recorded refresh it stores an expired cutoff (`-infinity`).
  Later registrations do not delay Attach.
- **`runtime_state`** (singleton) — the Leader's alive mark (`alive_at`, every `leader.alive_mark_interval`), who leads,
  and `recovery_until`, the end of the "recovering after downtime" notice. The "no replica is leading" notice is derived
  from `alive_at` older than `leader.absence_notice`. `dev_clock_offset_seconds` is the offset of the development clock
  of `muster dev`, kept here so that every replica of a development database runs on one clock; it is written only in
  development mode and stays 0 elsewhere.
- **`downtime_periods`** — each period without an alive mark, recorded by the next Leader (C-02.FR-12): the source of
  the downtime log event, the recovery window and the "Muster was unavailable" Timeline entries (C-09.FR-18). A period
  starts at the later of the last alive mark and the last record refresh of another replica that ran across it (whose
  `replicas.started_at` is no later than `leader.absence_notice` after the mark), so that time while replicas ran
  without a Leader is not downtime; `started_at` is that start, not always the mark.

### 4.2 Organization

Serves C-02.FR-21–23, C-03.FR-20, C-10.FR-17, C-19.FR-7, C-20; [ADR-0003](../adr/0003-route-first-then-group-by-label-list.md),
[ADR-0015](../adr/0015-outbound-http-and-ssrf-policy.md).

- **`organizations`** — the `organization` resource: time zone, the start of the working day and the first day of the
  week at which the Snooze presets end (`workday_start`, `HH:MM` on the 24-hour clock, and `week_start`, `monday` to
  `sunday`; migration 0015, C-20.FR-9, C-10.FR-17), Severity levels (`severity_label`, `severity_mapping`,
  `severity_styles` as JSON arrays), "critical is Urgent", Instance labels, the four retention periods in days, the TOTP
  policy, the token grace for OIDC accounts (`auth.oidc_token_grace`) and the outgoing heartbeat (URL as a Secret, its
  proxy, and the last result for System status). Invariants:
  `retention_alert_group_summaries_days >= retention_alert_details_days`, because details always go before the summary
  rows they belong to; the API refuses the opposite with `422` (`retention_order`) before it reaches the database. A
  `CHECK` keeps `workday_start` a valid time of day and `week_start` a day of the week; the defaults of migration 0015,
  `09:00` and `monday`, gave the Organization that existed before it its values, and the start-up step sets both for a
  new one. A Snooze stores its end as an instant, so a later change of either never moves one already set. The
  Organization's Working hours (`organization.working_hours`, C-25.FR-9, migration 0022) are `working_days`, `monday` to
  `sunday`, at least one, and `workday_end`, `HH:MM`, from `workday_start` in `time_zone`; `CHECK (workday_end >
  workday_start)` keeps the end later than the start on the same day (P-63). Migration 0022 added the CHECKs `NOT
  VALID` and validated them in a second transaction, after giving an Organization whose working day started at 18:00
  or later the end `23:59` (and the start `23:58` where it was `23:59`); the API refuses an update that breaks the order
  with `422` `out_of_range` at the field it changes.
  `buttons` (migration 0023, C-28.FR-8, `organization.buttons`) is the Organization's button set, the buttons the Root
  messages of the Destinations that follow it show: `{"all": true}`, the default, for every button — durations a Route
  gains later included — or `{"all": false, "items": [...]}` with the items of the API's `ButtonSetItem`
  (`{"button": "acknowledge" | "resolve"}`, `{"button": "snooze", "snooze_seconds": N}`,
  `{"button": "snooze_preset", "preset": "tomorrow" | "week_start"}`); a `CHECK` keeps it an object. A change of it
  inserts a row `organization_buttons` of `open_group_updates` in the same transaction
  ([section 5](#5-queues-and-claims)).
  `team_label` (migration 0024, C-25.FR-5, `organization.team_label`, default `team`) is the label whose value names a
  Team by its slug; a `CHECK` keeps it a label name, and the API refuses a label that an Internal alert sets itself
  (`internalalerts.ReservedLabels`) with `422` `reserved_label`. `teams_version` is the stamp of the Teams that every
  replica caches for the classification of Alerts ([4.7](#47-snapshot-semantics-alertmanager-routes-and-groups-alerts-presence)):
  every creation, change or deletion of a Team raises it in its transaction, after taking the Organization's row
  `FOR NO KEY UPDATE` ahead of the Team's own — the order of a Route saved with an owning Team, which bumps the
  Route list first — and an update of the Organization that changes the Team label raises it in the same `UPDATE`
  and inserts a row `team_evaluation` of `open_group_updates` without a Team in the same transaction
  ([section 5](#5-queues-and-claims)).
  An update that changes `severity_label`, `team_label`, `instance_labels`, `time_zone`, `workday_start` or
  `week_start`, which the Root messages show (C-29.FR-1 to FR-3, C-10.FR-18), inserts a row
  `organization_message_settings` of `open_group_updates` without a scope in the same transaction (migration 0031,
  [section 5](#5-queues-and-claims)).
  `notification_rules` (migration 0037, C-31.FR-2, C-20.FR-1, `organization.notification_rules`) is the Organization's
  default Notification rules, `{"normal": [...], "important": [...]}` with the actions of the API's
  `NotificationRuleAction` as stored — `{"kind": "mention"}`, `{"kind": "call", "gateway_id": "<Connection public_id>"}`,
  `{"kind": "wait", "wait_seconds": N}` — whose default, normal a Mention and important a Mention, a wait of 300
  seconds and a Mention, the migration gave every existing Organization and a replica of an earlier version gives a new
  one; `organizations_notification_rules_check` keeps it an object with the arrays `normal` and `important`, and the
  API checks the rest ([4.18](#418-paging)). A call names its gateway by `public_id`, without a foreign key: one whose
  Connection was deleted stays. Every User without a row of `notification_rules` follows these rules, read at the
  moment they are needed, so that a change reaches them at once; a change touches no other table (journal D569).
  `direct_messages` (migration 0082, C-43.FR-23) permits direct messages in a person's Notification rules,
  true by default for existing and new Organizations. The Organization's own rules never allow the action.
  The Organization selects a Message profile by `default_message_profile_id` (0088, C-44.FR-1). The composite
  foreign key includes the Organization ID. `message_status_styles` maps firing, acknowledged, snoozed, resolved
  and storm to emoji and colour. Both columns admit null until bootstrap so an earlier replica can still insert
  a row. `message_label_exclusions` starts empty. Existing Organization updates leave all three fields alone.
- **`message_profiles`** — each Organization has one immutable profile per `system_key`, `compact` and `detailed`.
  On startup, under the Organization row lock, one transaction inserts missing built-ins and fills only missing
  defaults (Compact and the [five styles](../prd/l1/defaults.md#message-profiles)). It keeps existing IDs, choices
  and versions. The `document` contains ordered blocks with persistent IDs. `format_version` selects the reader,
  `content_revision` identifies saved content and `version` supplies the resource ETag. Only profiles without
  a system key may have an owning Team or a `managed_by` mark. The catalogue requires `message-profiles:read`
  and reads only the presentation settings from the Organization. `message-profiles:write` belongs to Admins.
  The Audit log resource is `message_profile`. Bootstrap and reads queue no work and leave Route layouts alone.
- **`outbound_policies`** — the outbound address policy (`standard` or `strict`) with its allowed and denied lists of
  networks, host names and domains, a resource with its own ETag (`organization/outbound-policy`). Rules that always
  apply (link-local, metadata, unspecified, multicast) are code, not data.
- **`alert_group_counters`** — one row per Organization for `#N` without gaps: the transaction that creates an Alert
  Group runs `INSERT INTO alert_group_counters (org_id) VALUES ($1) ON CONFLICT (org_id) DO NOTHING`, which creates the
  row on first use, then
  `UPDATE alert_group_counters SET last_number = last_number + 1 WHERE org_id = $1 RETURNING last_number`. Both
  statements are in `internal/groups`, the table's only writer (lint 2); no start-up step creates the row.
  The row lock serializes creations and Reopens per Organization (a Storm of 300 Alert Groups per minute is far below
  what one row lock sustains), and a rollback returns the number, so no gap appears. A sequence would leave gaps.
  Grouping takes the row only when a Snapshot's Alerts need a new or a reopened Alert Group; Alerts that join open
  Alert Groups lock those rows alone, and a join that finds its Alert Group resolved after the lock rolls back to a
  savepoint and groups again under the counter row, so that no lookup after an Alert Group lock needs it.

### 4.3 Users, sign-in and sessions

Serves C-03 (FR-3–FR-27), C-18.FR-8, C-27.FR-10; [ADR-0008](../adr/0008-spec-first-openapi-and-api-conventions.md),
[ADR-0010](../adr/0010-configuration-only-through-the-api.md), [ADR-0011](../adr/0011-application-level-secret-encryption.md).

- **`users`** — local, OIDC and bootstrap users. `login` is stored as entered; uniqueness (`lower(login)`) and sign-in
  compare it lowercased, so logins are case-insensitive. The IdP is the only source of truth for an OIDC account, so an
  account holds one credential at most (`CHECK`): a password (`password_hash`, an argon2id PHC string) or an OIDC
  identity (`oidc_issuer` and `oidc_subject`, set together, one account per identity). A local account waits for its
  first password with neither. `source` only records how the account was created. An account is never merged with an
  identity by login or email: the first OIDC sign-in of an identity creates a user with the login from
  `preferred_username`, the email or `sub`, and is refused as `login_taken` when that login exists. Linking an identity
  from the account's web session sets it and wipes the password in one update. An Admin's conversion to local, and
  `muster admin reset-password` — the emergency access, which sets a password on any account — remove the identity in
  the same update, which keeps the `CHECK` without an exception for the CLI. When the IdP grants `offline_access`, the
  user's offline token is kept here as a Secret (`oidc_offline_token_*`), replaced at each OIDC sign-in and never
  returned by the API; a `CHECK` allows it only on an active account with an OIDC identity, so disabling, deleting and
  converting the user must wipe it. `oidc_last_contact_at` is the last successful OIDC sign-in or background re-check.
  `oidc_refused_at` marks a refusal by the IdP: the user's Personal access tokens are refused until the next OIDC
  sign-in clears it. For a user without an offline token, Personal access tokens work while the last OIDC sign-in is
  within `organizations.oidc_token_grace_seconds`. Deleting a user sets `status = 'deleted'`, renames it
  `deleted-user-<id>` (login too, freeing the unique login) and erases the email (`CHECK`); the row stays because Alert
  Groups, the Timeline and the Audit log point at it and show "(deactivated)". The transaction of the deletion also
  deletes the user's Notification rules ([4.18](#418-paging)). A change of `name` — a profile update, an update by an
  Admin, the pseudonym of a deletion — inserts a row `user_name` of `open_group_updates` in its transaction, after the
  row is locked, unless one of the User is still unclaimed (migration 0040, [section 5](#5-queues-and-claims)).
  `theme` (migration 0060, C-39.FR-1) is the theme of the web UI the User chose in the profile: `system`, `light` or
  `dark` (`CHECK`), `system` by default and for every User who existed before the migration, which backfills nothing.
  Only the profile update writes it, in the statement that writes the name, the time zone and the language, and keeps
  it when the request leaves it out; no Admin operation and no Organization setting sets it. A change of the theme
  alone inserts no `user_name` row. A replica without the migration neither reads nor writes it, so that a profile it
  saves keeps the theme already there.
- **`user_totp`** — the TOTP seed (a Secret) once enrolled, and a pending seed between "enrol" and "confirm", so
  re-enrolment never loses the active factor before the new one is confirmed. `last_used_step` rejects a replayed code.
- **`user_recovery_codes`** — single-use codes, argon2id-hashed; regenerating deletes the unused ones.
- **`sessions`** — sessions in PostgreSQL (C-03.FR-9): the cookie value hashed, `state` (`active`, `totp_required`,
  `totp_enrolment_required`), idle and absolute expiry, `ended_at` with the reason (password change, disable, Role
  change, sign out everywhere, OIDC linked, conversion to local, refused by the IdP). The CSRF token is derived from the
  session token with a Keyring sub-key and not stored. `last_used_at` is refreshed at most once a minute to avoid a
  write per request. A session holds no IdP token: OIDC users are re-checked per user (`oidc_checks`), and a refusal
  ends all of the user's sessions. An OIDC session of a user without an offline token gets `expires_at` at most
  `auth.oidc_fallback_session_lifetime` after sign-in.
- **`oidc_checks`** — the background re-checks of OIDC users at the IdP: one row per user who holds an offline token,
  due every `auth.oidc_recheck_interval`, claimed by any replica with `FOR UPDATE SKIP LOCKED` and a lease like a timer
  (section 5), so one check per user runs at a time and a rotated refresh token is never refreshed twice. A user
  without a live session or a usable Personal access token is skipped without calling the IdP. Deleting the user, or
  wiping the offline token, removes the row.
- **`sign_in_throttles`** — consecutive failures and `blocked_until` per account and per source address
  (`auth.signin_throttle`), shared by all replicas. The account subject is the SHA-256 of the lowercased login in hex,
  so that its key has a fixed size; the address subject is an IPv4 address or the /64 network of an IPv6 address.
- **`password_setups`** — single-use setup links: token hash, expiry (`auth.password_setup_link_ttl`), `used_at`, and
  `superseded_at` when a newer link replaced it, a newer reset, or the deletion of the user (all answer `410
  link_used`). A row is deleted `auth.password_setup_prune_after` past its expiry.
- **`oidc_auth_requests`** — in-flight OIDC redirects, keyed by the hash of `state` and valid for
  `oidc.auth_request_ttl`, with the nonce, the PKCE verifier (a Secret) and a `return_to` that a `CHECK` restricts to a relative path (no `//host`, no `/\host`). In the database
  because the callback may reach another replica. `purpose` is `sign_in` or `link`; a link names the account
  (`link_user_id`) and the web session (`link_session_id`) that started it, and its callback is accepted only from that
  session, so an identity cannot be linked into someone else's account through a forged callback.
- **`oidc_settings`** — one row once configured: issuer, client, client secret (Secret) and its optional expiry date
  (`MusterOIDCSecretExpiring`), scopes, groups claim, group-to-Role mappings, the unmatched Role, the switches, the
  proxy, `groups_claim_missing_since` (warning `groups_claim_missing`: since when the latest check found discovery not
  advertising the groups claim while `groups_claim_seen_at` was null) and `groups_claim_seen_at` (migration 0020: when
  a sign-in or a link first found the claim in an ID token or userinfo). A sign-in that finds the claim sets
  `groups_claim_seen_at`, keeping the first time, and clears the warning; one without it writes nothing; a check
  raises or clears the warning only while `groups_claim_seen_at` is null, and clears it when it is set, which repairs a
  warning that a 0.1.0 replica wrote during a rolling update; the settings show the warning only while
  `groups_claim_seen_at` is null. Saving another groups claim, issuer, client ID or scopes clears both. The records
  carry the groups claim, issuer, client ID and scopes they read and change nothing when an Admin saved others
  meanwhile, and write no row when nothing changes.
  From 0.2.0 (migration 0030, C-03.FR-5 to FR-7 revised for L2) every entry of the Role mapping names the claim it
  reads, by default the groups claim, and may be a subtree `a/b/*`. `role_mappings` holds every entry
  (`{claim, group, role}`, the claim left out for the groups claim) and is what 0.2.0 reads; the migration fills it from
  `group_mappings`. A save writes `group_mappings` with only the entries a 0.1 replica, which reads every entry there
  against the groups claim and exactly, reads the same way — the groups claim and a group without `*` — so that during
  a rolling update such a replica never grants a Role through another claim or a subtree; it matches fewer people
  instead. A read takes `group_mappings` in place of `role_mappings` when the two no longer agree, which only a save by
  a 0.1 replica causes, until the next save. 0.3.0 drops `group_mappings`. `claims_seen` maps each claim a sign-in or a
  link found to `{"at": when one first did, "id_token": whether the refreshed ID token of a re-check ever carried
  it}` — sign-ins write only `at`, and a re-check sets `id_token` for the claims its refreshed ID token carries, in its
  own transaction; a re-check whose refreshed ID token lacks a claim takes it as carrying no values when `id_token` is
  true and leaves it undecided otherwise, so that a provider that leaves a claim out of refreshed ID tokens never has
  it decided as empty; the migration fills the groups claim seen with `id_token` false — `claims_missing` lists the claims the Role mapping reads that the last check found
  not advertised, and `claims_supported` what discovery listed at that check; the warning `groups_claim_missing` of a
  claim shows while it is missing and not seen. `groups_claim_seen_at` and `groups_claim_missing_since` are written in
  step for the groups claim, which a 0.1 replica reads, and stay the source of its warning. Saving another groups claim,
  issuer, client ID or scopes clears `claims_seen` and `claims_missing`, and another issuer `claims_supported`.

- **`ical_feeds`** (migration 0026, C-27.FR-10) — the personal iCal feed of a User, at most one: primary key
  `user_id`, the SHA-256 of its token (`ical.token`: `mstr_cal_` and 32 random bytes) in `token_hash`, 32 bytes and
  unique, and `issued_at` on the business clock. Issuing a feed again is one `INSERT ... ON CONFLICT (user_id) DO
  UPDATE`, so the previous token stops working in the same statement; revoking deletes the row. The feed's path
  carries only the token, so `FindIcalFeed` looks it up by its hash alone (`-- archlint:org-exempt`) and yields the
  Organization and the User's status; a disabled or deleted User's token answers `404`. Disabling a User keeps the
  row; deleting them deletes it in the transaction of the deletion, through the Schedules, which own the table.

### 4.4 Service accounts and API tokens

Serves C-04; [ADR-0011](../adr/0011-application-level-secret-encryption.md).

- **`service_accounts`** — name (unique among non-deleted), Role, `active`/`disabled`/`deleted`. A Service account can
  never be an Owner: `alert_groups.owner_user_id` references `users` only. A rename inserts a row
  `service_account_name` of `open_group_updates` in its transaction, unless one of the Service account is still
  unclaimed (migration 0040, [section 5](#5-queues-and-claims)).
- **`api_tokens`** — Personal access tokens and Service account tokens in one table, so authentication is one lookup by
  hash and the Audit log references one table. `CHECK` ties `kind` to exactly one owner. The token prefix (`mstr_pat_`,
  `mstr_sat_`) tells the authenticator the kind before the lookup and lets scanners find leaked tokens. `last_used_at`
  and `last_used_address` are refreshed at most once a minute. `revoked_reason = 'owner_deleted'` records the revocation
  that follows deleting a user. A Personal access token of an OIDC account is refused, not revoked, while its owner's
  `users.oidc_refused_at` is set or, for an owner without an offline token, while the last OIDC sign-in is older than
  the token grace.
- **`api_token_permissions`** — the Permissions a Personal access token is narrowed to; effective Permissions are the
  intersection with the owner's current Role (C-04.FR-1), computed at request time.

### 4.5 Connections, Destinations and Account links

Serves C-11.FR-18, C-12.FR-8, C-13, C-14, C-15, C-18, C-22, C-24;
[ADR-0005](../adr/0005-delivery-as-desired-state-reconciliation.md),
[ADR-0013](../adr/0013-account-links-from-web-session-only.md), [ADR-0015](../adr/0015-outbound-http-and-ssrf-policy.md).

- **`connections`** — a Mattermost bot (server URL), a Telegram bot (Bot API base URL, update mode), a Bridge (base
  URL, event delivery mode `poll` or `push`; C-22) or the bot of a Slack app (event mode `socket` or `http`; C-24). The
  bot token, the proxy password, the Telegram webhook secret token, the Bridge push secret, the Slack app-level token
  and the Slack signing secret are Secrets; the proxy settings object of C-03.FR-19 is `proxy jsonb`
  (`{"enabled", "type", "address", "username"}`) next to the password triple — the same shape on `connections`,
  `destinations`, `oidc_settings` and the outgoing heartbeat. `telegram_update_offset` lets a new Leader resume
  `getUpdates` where the old one stopped. A Bridge in push mode has a push secret until it is deleted
  (`connections_type_fields_check`), kept with its key id by `connections_bridge_push_secret_check`; a Bridge in poll
  mode has none. `bridge_info` is the last `info` Muster read — on a Connection check, right after a save that created
  the Connection or gave it a new base URL or bot token, or before a call that depends on it — as the bridge sent it,
  at most 64 KiB, fields Muster does not know yet included, with `bridge_info_read_at` on the business clock; `bridge_events_cursor`
  is where the poller of the Bridge's events goes on, written by the Leader task `bridge_polling` after each batch it
  handled, and only for the version of the Connection the poller read, so that a poller of an earlier version or of a
  frozen old Leader writes nothing; it is not a change of the configuration. A new base URL or bot token forgets all
  three, as it forgets the bot a check learned. A Slack Connection keeps its bot token in the `bot_token_*` columns and
  two more Secrets: the app-level token (`slack_app_token_*`), which `socket` mode needs, and the Slack signing secret
  (`slack_signing_secret_*`), which `http` mode needs, each until the Connection is deleted
  (`connections_type_fields_check`) and kept with its key id by `connections_slack_app_token_check` and
  `connections_slack_signing_secret_check`; a change of the event mode keeps the other mode's secret. Slack's address
  is fixed, so the Connection has none. What the last passing check learned — `slack_team_id`, `slack_team_name`,
  `slack_team_url` (the `url` of `auth.test`), `slack_app_id` and `slack_bot_id`, with the bot's user id and name in
  `bot_user_id` and `bot_username` — is written only for the version of the Connection the check read and is not a
  change of the configuration; a new bot token forgets it. `slack_socket_hello_at` and `slack_socket_other_connections`
  hold what the last Socket Mode `hello` counted — its time on the business clock and the connections it counted beyond
  those the Leader holds — written by the Leader from S-101 for the version its socket read, not a change of the
  configuration; a save that changes the Connection forgets both, since its socket starts again and counts at its next
  `hello`; a save without changes writes nothing and keeps them, and a save of the mark `managed_by` alone keeps them
  with its `version` ([4.19](#419-managed-by)).
  **Groups a Connection reads** (migration 0042, C-25.FR-8): `slack_usergroups_read` is whether the `x-oauth-scopes`
  of the last passing check of a Slack Connection named the optional scope `usergroups:read` (C-24.FR-1, FR-2), which
  its Team mentions and user group entries need; `mattermost_groups_read` is whether the last passing check of a
  Mattermost Connection could read the groups (`GET /api/v4/groups`, its step `groups`). Both are null until a check
  sets them, are written like what the check learned — only for the version of the Connection the check read, not a
  change of the configuration — and a new bot token or server URL forgets them with the bot; one saved on a replica
  without 0042 keeps them until the Connection's next check on a replica with it. A Slack Connection whose last check
  found no `usergroups:read` keeps its Team mentions, which then mention nobody.
  **Broken Notification gateway** (migration 0036, C-30.FR-8): a Bridge Connection that is a Notification gateway
  ([4.17](#417-notification-gateways)) is Broken while `gateway_broken_since` is set, with `gateway_broken_reason`
  (the masked error of the call that made it Broken or of its last probe) and `gateway_next_probe_at`, when any
  replica probes it through `info` again; `connections_gateway_broken_check` keeps the three set or null together.
  Its probe is leased by `gateway_probe_lease_owner` and `gateway_probe_lease_until`
  (`connections_gateway_probe_lease_check`: both or neither), claimed like a call ([5](#5-queues-and-claims)) through
  the partial index `connections_gateway_probe_idx` on `(org_id, gateway_next_probe_at) WHERE gateway_broken_since IS
  NOT NULL`. `gateway_recovered_at` is when its last Broken state ended, kept after the state's other columns are
  cleared: a call whose due time (`gateway_calls.next_attempt_at`) lies before it came due while the gateway was Broken
  and ends `not_delivered` with `gateway_broken` too, also when a replica claimed it before another ended the state
  (P-68). The partial index `gateway_calls_failed_idx` on `(org_id, connection_id, ended_at) WHERE state =
  'not_delivered'` serves the reconciliation that the Leader runs in its task `delivery_queue`, every 15 s: a gateway
  that is not Broken whose call ended `not_delivered` with `call_refused` and the class `fatal`, or with
  `call_budget_used`, within twice `delivery.broken_probe_interval` and after `gateway_recovered_at`, becomes Broken,
  as the replica that ended the call stopped before it did so; Muster's own refusals that never reached the gateway end
  `gateway_deleted` and do not count. The same run resolves an open `MusterNotificationGatewayBroken` of a Connection
  that is not Broken or is deleted, after locking its row. The comparison holds within the clock skew of the replicas: a Page made on a replica whose clock is behind by
  δ, within δ after the end, may get a due time before it and end so too. This is accepted without a margin, as NTP
  keeps δ to milliseconds and `MusterClockSkew` fires above 2 s. `gateway_broken_since`, `gateway_next_probe_at` and `gateway_recovered_at` are on the business clock, the
  lease on the real clock. The state
  is kept apart from the health of the Connection's Destinations: only the gateway sender's calls set it, and a
  successful probe, a successful check of the Connection or its deletion clears it. Every transaction of the state — a
  Break, an end by a probe or a check, the record of a failed probe, the resolve of an orphan Internal alert — takes the
  transaction advisory lock of class `0x6d75_000c` (`db.GatewayStateLockClass`, keyed by `hashint8` of the
  Connection's id) first, then the Connection's row by a single update, so that none of them queues for the row behind
  another; a change or the deletion of the Connection, which locks its row first, does not take it. It is not a change of the
  configuration: it does not bump `version` and writes no Audit log entry. These columns are written only by
  `gateways`.
  `UNIQUE (id, type)` is the target of type-checked foreign keys. A Connection cannot be deleted while a Destination
  that is not deleted uses it; deleting it abandons the final edits still pending for its deleted Destinations, whose
  deliveries end as `not_delivered`, and deletes its Team mentions ([4.15](#415-teams)) in its transaction, each in the
  Audit log diff of its Team.
- **`destinations`** — one table for the five types, with type-specific nullable columns and a `CHECK` per type. The
  composite foreign key `(connection_id, type) REFERENCES connections (id, type)` guarantees that a Mattermost
  Destination posts through a Mattermost Connection, a Telegram one through a Telegram Connection, a Bridge one
  through a Bridge Connection and a Slack one through a Slack Connection; an outgoing webhook has no Connection.
  Migration 0096 adds `is_test`, false for existing rows and on creation unless explicitly set.
  The `destinations_test_messenger_check` constraint allows true only for the four messengers.
  Older updates leave the column untouched. A change to this mark alone or together with `managed_by`
  advances the same version and records one Audit log diff without a Destination check, health change
  or re-render. The mark grants no access. A target check reads the current Destination and Connection,
  verifies the actual bot and address, then checks the binding under share locks before returning a proof.
  No target check creates an Editor test session or stores a draft.
  Outgoing webhooks keep their request templates as `jsonb` (`webhook_events_config`, `webhook_template_config`,
  matching `WebhookEventsConfig` and `WebhookTemplateConfig`), their own proxy, and the current and previous Signing
  secrets (the previous one with `previous_signing_secret_since`, shown as "still signs since"); a `CHECK` requires a
  Signing secret on every outgoing webhook that is not deleted, because it is generated at creation. A Telegram
  Destination stores only its channel as entered (`telegram_channel_id`); the numeric channel id, the channel's linked
  discussion group (`getChat` → `linked_chat_id`, in `telegram_discussion_chat_id`) and their titles are learned by the
  Destination check. **Members of the discussion group** (migration 0044, C-27.FR-8): `telegram_absent_user_ids` holds
  the `users.id` — Muster User ids, not Telegram user ids — of the active people of the Teams that name the
  Destination who are not Viewers, with a Telegram Account link, whom the Destination checks saw outside its discussion
  group (`getChatMember` answered `left`, `kicked`, `restricted` with `is_member` false, or `400` `Bad Request:
  PARTICIPANT_ID_INVALID`, F-128), and `telegram_members_checked_at` when the last check ran, on the business clock.
  Each check writes the people it saw outside the group and keeps, of those stored, the ones it could not tell — not
  asked before its deadline or a refused request, or not answered definitively — so that only a definitive answer
  that a person is in the group ends their absence. Both are null until a check on a replica with 0044 sets them and
  for the other types; the check of a save, of "Check" and of nothing else writes them, only for a Telegram Destination
  that is not deleted and only while its stored discussion group is the one the check read; the Schedules read them
  for their warnings `not_in_discussion_group`, and the steps of a test run (C-42) read `telegram_absent_user_ids` for
  the reason `not_in_discussion_group` of "Would mention" (`GetTestRunAbsentUsers`). It is not a change of the
  configuration: it bumps no `version` and writes no Audit log entry.
  A Bridge Destination stores its channel id as its messenger names it (`bridge_channel_id`, an
  opaque string of up to 512 characters) and the channel's name its Destination check (`checkChannel`) answered
  (`bridge_channel_name`). A Slack Destination stores its channel id as entered (`slack_channel_id`, `C…` or `G…`) and
  the channel's name its Destination check (`conversations.info`) answered (`slack_channel_name`); its `CHECK` leaves
  every other type's column null, and theirs leave the Slack columns null. `owning_team_id` names the Team that owns the
  Destination (C-25.FR-2, migration 0022), with the partial index `destinations_owning_team_idx` on
  `(org_id, owning_team_id)` for the filters by Team; it never makes the Destination one of the Team's Destinations.
  **Health**: `health`, `broken_since`, `broken_cause` (`fatal` or `unavailable`), `broken_reason` (masked) and
  `next_probe_at`; the `CHECK` keeps them consistent. `mentions` holds the L1 Mention settings per kind of Loud event:
  from migration 0043 it keeps what the migration found and is not written, except that a Destination created from
  0.2.0 on stores the L1 default, nobody, so that a replica of 0.1 of a rolling update mentions by it as before;
  0.3.0 drops it (C-28.FR-5).
  `buttons` (migration 0023, C-28.FR-8, `destination.buttons`) is the Destination's own button set, an array of the
  items of `organizations.buttons`, or null — the default, which a replica of 0.1 writes — for "As in the
  Organization"; a `CHECK` keeps it an array. Only messenger Destinations set it: an outgoing webhook sends no buttons.
  A change of it inserts a row `destination_buttons` of `open_group_updates`, with the Destination in
  `destination_id`, in the same transaction ([section 5](#5-queues-and-claims)), and so does a change of
  `connection_id` with a row `destination_connection` (migration 0041). The
  template error state of an outgoing webhook request is kept here (`MusterTemplateError`). **Deletion** is soft:
  `deleted_at` is set and the Destination leaves its Routes; its open Root messages get their final edit
  (`deliveries.desired_retire`), and then its secrets — the Signing secrets, the proxy password and its
  `destination_secrets` rows — are wiped. An outgoing webhook in events mode has no Root message: its pending
  `webhook_events` end as `not_delivered`, no final event is sent and its secrets are wiped at once. One exception: a
  webhook step reads its Destination without a lock (S-156), so a deletion that commits while the step runs can leave
  the `escalation_webhook` rows of that one firing — several, when repeats make the step again without a wait —
  `pending` for good: never claimed, as the claim skips deleted Destinations, with no `not_delivered` delivery event,
  and removed with their Alert Group; `InsertWebhookEvent` inserts nothing for a
  Destination already deleted. The row stays for the deliveries, events and Audit log entries that point at it.
- **`mention_entries`** (migration 0043, C-28.FR-1) — the Mention entries of a Destination, in `position` order (unique
  `(destination_id, position)`), each one target and the Loud events it applies to: `target_kind` — `everyone` with
  `everyone` (`channel`, `here`, `all` or `everyone`), `user` with `user_id`, `group` with `group_name` and, for a Slack
  user group, `slack_usergroup_id`, `team` and `on_call_of_team` with `team_id`, and `teams_from_label` and
  `on_call_of_teams_from_label` with none — and `events`, a non-empty subset of the seven Loud events
  (`new_alert_group`, `new_alerts`, `reopen`, `ack_timeout`, `snooze_ended`, `rise_to_urgent`, `storm_started`);
  `mention_entries_target_check` gives each kind exactly its fields. Written only by `mentions`: a save of the
  Destination replaces them as a whole in its transaction, after the Destination's row, and a Team that names the
  Destination as one of its Destinations adds "Team {Team}" after the others, locking the Destination's row `FOR NO
  KEY UPDATE` after the Team's and before the Team's membership lock, the order of a deletion of the Destination, and
  giving it a new `version`. What a target names is not checked against the Connection here: `mentions` refuses a new
  target the Connection cannot mention, and an entry whose Connection later lost the ability, or whose User or Team
  was deleted (`user_id` and `team_id` are foreign keys to the soft-deleted rows), stays and mentions nobody. Deleted
  with the Destination's row (`ON DELETE CASCADE`), which a soft deletion keeps. Indexes `mention_entries_team_idx`
  `(org_id, team_id)` and `mention_entries_user_idx` `(org_id, user_id)`. The up migration converts the L1 settings
  of every Destination — each everyone choice other than `none` that L1 took on the type, each chosen User, each group
  on Mattermost and outgoing webhooks, one entry for the kinds it was chosen for with `storm_started` where
  `new_alert_group` is among them, in the order everyone, Users, groups — as `mentions.FromSettings` converts a request
  with the L1 form until 0.3.0, and gives each Destination of a Team (`team_destinations`) other than a Telegram one
  "Team {Team}" for every event when no entry names that Team.
- **`destination_secrets`** — the named Secrets of an outgoing webhook, referenced as `{{ .Secrets.<name> }}`; the name
  is checked to be a template identifier.
- **`destination_test_runs`** (migration 0068, C-42.FR-1) — the step-by-step tests of a Destination, one row per run,
  so that any replica makes its next step: its `public_id` (`DT`), its Destination (`ON DELETE CASCADE`), who started
  it — `created_by_user_id` or `created_by_service_account_id`, exactly one (`destination_test_runs_creator_check`) —
  its `source` (the `TestSource` as JSON), its `severity_level`, `step_number`, how many of its eight steps were made,
  `results`, the result of each step made or tried, in order, with its requests masked and what the Destination type
  keeps after it for the next step, which no read shows — a Bridge's last `thread_ref`, when its Root message was
  posted and the status it shows, an outgoing webhook's extracted values (S-233) — and `message_ref`, the Root
  message's identifier in its messenger once the first step posted it, which lives as long as the run (journal D768).
  `last_step_at` is the business time of its last step, or of its start before one. A run is deleted when its last step
  is made, by `deleteDestinationTestRun`, and once it has made no step for `destination_test.idle_timeout`: the next
  step, read or new run of its Destination that finds it so deletes it, with no Leader task (ADR-0007), through
  `destination_test_runs_last_step_idx` `(org_id, last_step_at)`; `destination_test_runs_destination_idx`
  `(org_id, destination_id)` serves the reads of a Destination's runs. Nothing points at its Test messages, which stay
  in the messenger (C-42.FR-6). A soft-deleted Destination's runs answer `404` with it and stay until its row goes.
  The identifier of each Thread reply a step posted is kept in its result too (`reply_ref`, which no read shows), so
  that a press on the Reminder's buttons finds its run as a press on the Root message does (S-234). A step locks its
  run `FOR NO KEY UPDATE NOWAIT`, so that a press recorded while a step is being made, whose foreign key takes
  `FOR KEY SHARE` of the run, does not wait for the step. When an edit succeeds and its Thread reply fails,
  the result keeps `root_updated` across retries so the retry position and the step visible on the Root message
  can differ. While a Mattermost run starts, the transaction holds an advisory lock of class `0x6d75_000e`
  (`db.TestRunStartLockClass`, keyed by `hashtext` of the run's public_id). A person's press that cannot yet
  see the run waits on that lock and repeats the message lookup after commit. The bot callback does not take it.
- **`destination_test_presses`** (migration 0069, C-42.FR-5) — the presses on the Test messages of a run that reached
  Muster, which `getDestinationTestRun` lists in order: its run (`ON DELETE CASCADE`), the `step` whose message was
  pressed — the step the Root message shows, or the step whose Thread reply carries the button —, the `action`, the
  Command of the button or of a Bridge run's Text command, the `person`, the User's login when the account has an
  Account link, with `user_id`, else the messenger's own name of the person, and `pressed_at`, on the business clock.
  The interactive path of each messenger finds the run by the Destination its signed data name — a Text command, which
  has none, by the Bridge Connection — and the identifier of the message pressed, `message_ref` or a step's
  `reply_ref`, in the chat of the Root message or of its Thread for Telegram (before a check learned the channel's id,
  any chat but the discussion group for the Root message), while the run has not expired; a press whose run has ended
  is recorded nowhere. The bot's own press of a Mattermost run's first step is written in the
  transaction of that step, with the bot's username as the person. `destination_test_presses_run_idx`
  `(org_id, run_id)` serves the read and the cascade.
- **`account_links`** — a new, replaced or removed link, and a link made again whose username or display name
  changed, insert a row `account_links` of `open_group_updates` in the transaction of the change, under the lock of
  the User, unless one of the User is still unclaimed (migration 0040, [section 5](#5-queues-and-claims)). The identity
  space is a stored generated column: `'telegram'` for every Telegram link,
  `'<messenger>:<connection_id>'` for the others — `'mattermost:<connection_id>'` for a Mattermost link,
  `'bridge:<connection_id>'` for a Bridge one (migration 0011, C-22.FR-15), and `'slack:<connection_id>'` for a Slack
  one (migration 0018, C-24.FR-12), with the expression of 0011 unchanged. Two unique constraints carry the rules of
  ADR-0013: `account_links_account_key` `(org_id, identity_space, external_id)` — one messenger account belongs to one
  User — and `account_links_user_space_key` `(org_id, user_id, identity_space)` — one account per space per User; a
  new link replaces the old one in one transaction (delete, insert, Audit log). The composite foreign key
  `(connection_id, messenger)` makes a Telegram link name a Telegram Connection, a Mattermost one a Mattermost
  Connection, a Bridge one a Bridge Connection and a Slack one a Slack Connection. `display_name` (nullable) is the
  account's name as a bridge reported it, or a Slack account's display name (`profile.display_name`, else
  `profile.real_name`, C-24.FR-12), which Bridge and Slack links store for Mentions and the footer. A generated column
  cannot change its expression before PostgreSQL 17, so migration 0011 adds the new column, drops the two unique
  constraints and the old column, renames the new one and adds the constraints again under their old names, under one
  exclusive lock of the small table; the values of Mattermost and Telegram links do not change, so an earlier binary
  reads and writes the column and catches the unique violations by name as before. Its down migration deletes the Bridge
  links and swaps the column back the same way. S-076 writes `display_name` for every Bridge link, and a Mention marker
  and the footer where it carries no marker name a User linked through a Bridge by it, else by the link's `username`
  (C-22.FR-16). S-102 writes `username` (the Slack account's `name`) for every Slack link and `display_name` when the
  account has one; a Mention and the footer write a User linked through a Slack Connection as `<@external_id>`
  (C-24.FR-6, C-12.FR-12).
  For a Bridge link, only a successful inbound token records `bridge_inbound_bot_version` (migration 0082,
  C-43.FR-2). It must equal the current `connections.bridge_bot_version` to prove the person wrote to this bot.
  The token request stores the same bot version at creation. An event for an older Connection version or a
  token issued for another bot cannot establish proof. An older request or link has null, meaning unknown.
  `connections_change_bridge_bot` advances the bot version on a change of the token or Bridge base URL,
  including a change back, while a rename, an info refresh and a Master key rotation keep it.
  `account_links_clear_bridge_inbound_bot` clears the proof on a relink, including one by an earlier replica.
  Only a new inbound token restores it. The proof contains no token or messenger account details.
  Migration 0087 pairs `direct_unreachable_at` (business time) with `direct_unreachable_reason` under
  `account_links_direct_unreachable_check`. Both are null until a Page ends `bot_blocked`, `account_unavailable`
  or `direct_messages_not_accepted`. Delivery or a verified press clears both in its transaction.
  `account_links_relink_direct_messages` clears both and advances `direct_link_version` (initially 1) on each
  relink, including one by an earlier replica. Each new mark advances `direct_refusal_version` (initially 0),
  even when two Pages fail at the same business time for the same reason. A last-use update changes none
  of these fields.
- **`account_link_requests`** — pending links started from the web session: the hashed Telegram token (looked up by
  hash alone when `/start` arrives, so it has a unique partial index) or the hashed Mattermost code with its target
  account and `attempts` (`account_link.mattermost_code`). Two indexes back the request limits per requesting User and
  per target account (`account_link.mattermost_code_requests`); the per-target index also serves the count of one
  User's requests for the account, which filters the account's rows of the hour by `user_id`, as the per-target
  indexes of Bridge and Slack do for theirs. A Bridge request (migration 0012, C-22.FR-15) has a
  `method`: `token`, the hashed token a person sends to the bot, which an `account_link` event names alone, so that it
  is found by its hash through its own partial unique index `account_link_requests_bridge_token_key`
  (`messenger = 'bridge' AND method = 'token'`), beside the Telegram one; or `code`, the hashed code sent by direct
  message, with its target account — `target_external_id`, `target_username` (the handle the bridge reported) and
  `target_display_name`, which the link takes on confirmation — and `attempts` (`account_link.bridge_code`). Three
  CHECKs hold `method` to `token` or `code`, require it on a Bridge request and require a Bridge code's
  `target_external_id`; `method` stays nullable because an earlier binary writes Telegram and Mattermost requests
  without it. `account_link_requests_bridge_target_idx` backs the per-target limit of
  `account_link.bridge_code_requests`, as `account_link_requests_target_idx` backs Mattermost's; the per-User count
  uses `account_link_requests_user_idx`. The composite foreign key `(connection_id, messenger)` binds a Bridge request
  to a Bridge Connection. A Slack request (migration 0018, C-24.FR-12) is a hashed code sent by direct message with its
  target account — `target_external_id` (the user id), `target_username` (its `name`) and `target_display_name`, which
  the link takes on confirmation — and `attempts` (`account_link.slack_code`), as a Mattermost one is:
  `account_link_requests_slack_target_check` requires its `target_external_id`, the partial index
  `account_link_requests_slack_target_idx` backs the per-target limit of `account_link.slack_code_requests`, and the
  composite foreign key binds it to a Slack Connection; a new request of the same User through the Connection voids the
  pending one, and the per-User count of `account_link.slack_code_requests` uses `account_link_requests_user_idx`. A
  request is deleted by `short_lived_pruning` `account_link.request_prune_after` past its `expires_at`, consumed and
  voided ones included, whatever its messenger, which keeps the hour the limits count; the batched delete scans the
  small table without an index of its own.

### 4.6 Integrations and ingestion

Serves C-05, C-06.FR-1, C-06.FR-17, C-06.FR-20, C-07; [ADR-0002](../adr/0002-webhook-only-ingestion-with-snapshot-semantics.md),
[ADR-0006](../adr/0006-postgresql-only-storage-and-queues.md).

- **`integrations`** — name (unique among non-deleted), the Connection mode (`webhook_only`), Static labels, the
  duplicate window, the Heartbeat settings and state (`not_configured`, `waiting`, `live`, `lost` with
  `heartbeat_lost_since`), and `builtin` for the "Muster" Integration (exactly one per Organization, never deleted,
  never with a Heartbeat). `liveness_clock_ms` is explained in 4.7. `snapshot_count` and `last_snapshot_at` are
  maintained by processing, as the last statement of each Snapshot's transaction, so the ingestion handler never
  updates the Integration row and stays insert-only; a Snapshot that changes the truncation of a `groupKey` locks the
  row just before, so that the Integration's `MusterSnapshotTruncated` is decided in one order.
- **`integration_tokens`** — `mstr_int_` tokens as hashes; ingestion and Heartbeat look them up by hash alone.
  `last_used_at` is refreshed at most once a minute, never on every webhook (50 webhooks per second would otherwise
  serialize on one row).
- **`ingest_claims`** — one row per Integration holding the processing lease (`lease_owner`, `lease_until`): one
  replica processes an Integration at a time, at most one Stored Snapshot per Alertmanager group and up to
  `processing.parallel_groups` of them (C-06.FR-1). The holder renews the lease; each Snapshot's transaction checks it
  with `FOR KEY SHARE`, which leaves the renewal free and makes another replica's claim skip the row. See
  [section 5](#5-queues-and-claims).
- **`stored_snapshots`** (partitioned by day on `received_at`) — the ingestion queue itself: one row per accepted
  request with its processing state (`pending`, `processed`, `failed` with `processing_error`; the `CHECK` keeps
  `processed_at` and the error consistent, and replay resets both and sets `replayed_at`, so that processing counts a
  Stored Snapshot in `integrations.snapshot_count` only when it leaves `pending` for the first time). Values read
  during processing (`group_key`, `alert_count`, `truncated_alerts`) and the Routes that took its Alerts (`route_ids`,
  GIN-indexed for template dry runs over "the most recent Stored Snapshots that the Route took", C-12.FR-5) are written
  back. `source = 'internal'` marks raises and resolves of Internal alerts ([section 7](#7-decisions-and-alternatives))
  and the marker that `deleteIntegration` writes into the queue of the deleted Integration (C-06.FR-16).
  Indexes: the partial `(org_id, integration_id, received_at, id) WHERE state = 'pending'` gives processing order per
  Integration and stays tiny; `(org_id, integration_id, received_at DESC, id DESC)` serves the Stored Snapshot list with
  cursor pagination and the time of the last Snapshot.
- **`snapshot_bodies`** (partitioned by day on `body_day`) — the bodies, exactly as received (`bytea`, so any bytes up
  to `ingest.body_limit` are kept; the API returns `utf8` or `base64`), de-duplicated by SHA-256 per Organization and
  UTC day: `INSERT ... ON CONFLICT DO NOTHING` in the ingestion transaction. A Stored Snapshot points at its body by
  `(org_id, body_sha256, body_day)`, and a `CHECK` ties `body_day` to the UTC day of `received_at`, so the two tables
  are partitioned on the same days and dropped together.

Ingestion is one short transaction: insert the body (or find it), insert the Stored Snapshot, `NOTIFY`, commit, answer
`202`. Nothing is parsed and nothing else is updated on that path.

### 4.7 Snapshot semantics: Alertmanager routes and groups, Alerts, presence

Serves C-06, C-07.FR-5, C-08.FR-13; [ADR-0002](../adr/0002-webhook-only-ingestion-with-snapshot-semantics.md).

- **`alertmanager_routes`** — an Alertmanager route of an Integration (the route part of `groupKey`, stored with a hash
  for the unique key because `groupKey` can be long). `learned_repeat_interval_ms` is null until learned (then
  `stale_after` is `processing.stale_after_unlearned`); `recent_repeat_gaps_ms` keeps a short ring of observed gaps from
  which the interval (their median) is computed. Serves `integrations/{id}/alertmanager-routes` (C-06.FR-18).
- **`alertmanager_groups`** — one `groupKey` of an Integration:
  - **duplicate window**: `window_seq`, `window_started_at`, `window_truncated`. Snapshots arriving within the
    Integration's duplicate window of `window_started_at` belong to the same window; a later Snapshot opens window
    `window_seq + 1`. A window that contained a truncated Snapshot proves no absence.
  - **truncation**: `truncated`, `truncated_since` (`CHECK` keeps them together). The partial index on truncated groups
    answers "is any `groupKey` of this Integration truncated" (`MusterSnapshotTruncated`, the warning, the count in
    `AlertmanagerRoute.truncated_group_count`). Truncation also expires when no Snapshot has arrived for `stale_after`
    counted like staleness, hence `last_snapshot_clock_ms`.
  - **repeat learning**: `last_repeat_at` (Snapshots whose `notification_reason` marks a repeat) and
    `last_content_sha256`, `last_content_at` (fingerprints and statuses, for the fallback of identical Snapshots).
- **`alerts`** — one row per Integration and fingerprint (`UNIQUE (integration_id, fingerprint)`): labels with Static
  labels applied (and `static_label_conflicts`), annotations, `generatorURL`, `status`, `starts_at`/`ends_at` on the
  source clock, `fired_at`/`first_seen_at`/`last_seen_at` on Muster's clock, the resolution and its reason
  (`resolved`, `gone`, `stale`, `integration_deleted`, with the full text), and routing of the current firing
  (`route_id`, `severity_level`, `severity_raw`). Idempotency per Alert on `fingerprint + status + startsAt` compares
  with this row. A new firing after a resolution reuses the row and increments `episode`; a Continuation (new
  `startsAt`, no resolve in between) only updates `starts_at`. This is the Alerts view of an Integration (C-06.FR-19):
  indexes for sorting by `last_seen_at` or `starts_at` with cursor `(value, id)`, GIN on `labels` for label filters.
  `alerts_org_last_seen_idx` `(org_id, last_seen_at)` (migration 0014) serves the values seen of the severity label
  (C-20.FR-1), which range over the last `organization.severity_values_window` of every Integration of the Organization
  at once, where the sorting index leads with `integration_id`. Internal alerts are the rows of the built-in
  Integration, deduplicated by fingerprint through the same unique key.
  `unknown_team_value` (migration 0024) is the value of the Team label that named no Team when the Alert last started
  firing (C-25.FR-7), null for none.
- **`alert_teams`** (migration 0024, C-25.FR-5) — the Teams an Alert belongs to, primary key `(alert_id, team_id)`, with
  the rule that decided each: `label` (the value of the Team label, with the Static labels, equals the Team's slug) or
  `matcher` with the Team matcher in the Alertmanager syntax (`CHECK` keeps the matcher exactly with the rule
  `matcher`). Routing writes them, with `alerts.unknown_team_value`, in the Snapshot's transaction for every fired
  change — the first firing of an Alert and each firing after a resolve, a Continuation being none — replacing those of
  the previous firing; the classification reads the Teams that are not deleted and their Team matchers, compiled and
  cached per replica under `organizations.team_label` and `teams_version`, which the Snapshot reads with the Routes'
  stamp. The rows go with their Alert (`ON DELETE CASCADE`). The evaluation on save (C-25.FR-13,
  [section 5](#5-queues-and-claims)) adds, in the transaction of the Alert Group's change, the rows of the Teams that
  the firing Alerts of an open Alert Group now belong to, with `INSERT ... ON CONFLICT DO NOTHING`: a row it finds keeps
  its rule, and it deletes none.
- **`alert_presences`** — the presence of an Alert in one `groupKey`: `state` (`listed`, `missed`, `gone`, `stale`),
  `last_seen_at`, `last_listed_window`, `last_seen_clock_ms` and `missed_since`, the receipt time of the first window
  that missed it (set only while `missed`; `CHECK` keeps them together). An Alert listed in several Alertmanager groups
  has several rows and resolves by absence only when every row is `gone` or `stale` (C-06.FR-7). Absence is decided on
  receipt of each Snapshot that is not truncated, never when a window closes: the partial index over active rows of a
  `groupKey` finds the rows not listed in the current window; a `listed` one becomes `missed` with `missed_since` = the
  start of that window, and one already `missed` in an earlier window becomes `gone` as soon as a Snapshot arrives at
  least `processing.gone_min_absence` after `missed_since` — so Gone is decided by the second missing Snapshot
  (C-06.FR-5, C-06.AC-1, C-06.AC-2). The partial index over `(org_id, integration_id, last_seen_clock_ms)` drives the
  Leader's Stale scan.

**The liveness clock.** Staleness must count only time during which the Integration's path was alive: never time with a
lost Heartbeat, "from the last signal before the loss until the signal returns", and never time while Muster was down
(C-06.FR-9, C-07.AC-4). Instead of subtracting pause intervals, each Integration has `liveness_clock_ms`, a logical
clock that advances only between Heartbeat signals: when a signal arrives within `heartbeat_timeout_seconds` of the
previous one, the gap is added; when the gap was longer (the Heartbeat was lost, or Muster could not receive anything
because it was down), nothing is added. A Muster downtime shorter than the Heartbeat timeout is therefore not told apart
from a normal gap and counts; C-06.FR-9 accepts this: the error is at most the timeout, 5 minutes by default, against a
`stale_after` of at least three learned repeat intervals, and subtracting `downtime_periods` from each gap was rejected
as bookkeeping for no practical gain. A presence stores the clock value when it was last listed, and an Alert is Stale
in a `groupKey` when `liveness_clock_ms (+ time since the last signal, while live) - last_seen_clock_ms` exceeds
`stale_after` of its Alertmanager route. With the numbers of C-07.AC-4 — a 5-minute interval and no signal from T to
T+10 min — the clock stands still for those 10 minutes and the Alert goes Stale at T+25 min. An Integration without a
Heartbeat, or still waiting for its first signal, never advances its clock and therefore never stales anything. The
Leader's Heartbeat check (C-07.FR-4) measures the timeout from the later of `heartbeat_last_signal_at` and, when the
current Leader recorded a downtime on taking over, `runtime_state.leader_since`: Muster's own outage does not make every
Integration Heartbeat lost, and the first signal after an outage longer than the timeout adds nothing to the clock.

### 4.8 Routes

Serves C-08, C-09.FR-19, C-11.FR-14, C-12, C-17; [ADR-0003](../adr/0003-route-first-then-group-by-label-list.md),
[ADR-0004](../adr/0004-alert-group-state-machine.md).

- **`routes`** — name (unique among non-deleted), `position`, `is_default` (exactly one per Organization through a
  partial unique index; never deleted), `minimum_severity` (`none`, `warning` or `critical`, from migration 0021),
  `urgent`, `group_key text[]`, and every policy field as its own typed column
  (Reopen window, Grace period, rise-to-Urgent rule, Snooze durations, Thread batching window, Storm threshold,
  language, the three templates, ack timeout, Reminders with `CHECK (cap >= first)`, auto-unacknowledge) — not a JSON
  blob, so every field has a `CHECK`. All of them exist from the first migration, except the Loud and Quiet settings
  of migration 0059 below, and every Route stores them from its creation (C-08.FR-1); each capability brings the
  behaviour of its fields, not their columns. Route profiles only
  pre-fill these columns and are not stored (C-08.FR-7). The template error state (`MusterTemplateError`) of a Route's
  message templates is kept on the row. Routes are soft-deleted because two-year summary rows of Alert Groups point at
  them; deletion with open Alert Groups is refused by the application (C-09.FR-19), using the open-key index of
  `alert_groups`. Evaluation order is `ORDER BY is_default, position, id`; a reorder rewrites `position` in one
  transaction and bumps `organizations.route_order_version`. `position` is deliberately not unique: a unique index
  cannot be deferred, and a reorder would collide halfway. `minimum_severity` raises the Severity level of the Route's
  Alert Groups (C-26.FR-8); `urgent` no longer acts from 0.2.0 (C-26.FR-10): migration 0021 gave every Route marked
  urgent the Minimum severity critical, and every create and update writes `urgent` as `minimum_severity =
  'critical'`, so that a 0.1 replica of a rolling update, which still reads `urgent`, finds the same urgency; 0.3.0
  drops the column. A change of `minimum_severity` on a Route with open Alert Groups inserts a row of
  `open_group_updates` in the same transaction ([section 5](#5-queues-and-claims)).
- **`route_matchers`** — Matchers of a Route, `op` checked against `=`, `!=`, `=~`, `!~`; replaced as a whole on update.
  The Default route has none (enforced by the routes package; a trigger was not worth it).
- **`route_destinations`** — Destinations of a Route with `added_at`, which drives the Quiet publication of the Route's
  open Alert Groups into a newly added Destination (C-11.FR-14), and, from migration 0032, `severity_condition`
  (`any`, the default and the value of every row made before, `critical` or `below_critical`,
  `route_destinations_severity_condition_check`), checked against the Alert Group's Severity level (C-26.FR-1). The API
  still derives `destination_ids` from these rows until 0.3.0.
- **`routes.deliver_to_teams`** and **`routes.run_team_chains`** (migration 0032, C-26.FR-2) — "Also to the Teams from
  the label", off by default, which also delivers an Alert Group of the Route to the Destinations of each of its Teams
  (`team_destinations`) whose condition its Severity level meets, and "Run the Teams' Escalation chains", on by default,
  stored and returned until Escalation chains run. The reach of an Alert Group — its Route's entries whose condition its
  level meets and, with `deliver_to_teams`, the entries of its Teams that it meets, by Destination — is one rule of
  `internal/routing` (`Reach`), which the dispatcher and delivery apply to what each reads under the Route's
  membership lock; the owning Team of a Route adds nothing.
- **`route_escalation_chains`** (migration 0046, C-32.FR-2) — the Escalation chains of a Route, primary key
  `(route_id, chain_id)`, each with its `severity_condition` (`any` by default, `critical` or `below_critical`) and
  `added_at`; a save of the Route's `chain_entries` replaces them, keeping the rows it keeps, after locking the Route's
  row and then the chains `FOR KEY SHARE` (the lock order of [4.18](#418-paging)). Routes are soft-deleted and keep
  their rows, which no read returns; `chain_id` cascades, so the rows of deleted Routes go with their chain.
  `route_escalation_chains_chain_idx` on `(org_id, chain_id)` lists the Routes that name a chain.
- **`route_suggestion_dismissals`** — suggestions (`heartbeat_lost`, `internal_alerts`) dismissed per user (C-08.FR-11).
- **`routes.owning_team_id`** — the Team that owns the Route (C-25.FR-2, migration 0022), which only organizes and
  filters and never adds delivery, with the partial index `routes_owning_team_idx` on `(org_id, owning_team_id)`.
- **`routes.message_labels`** — "Labels in the message" (`route.message_labels`, C-29.FR-2, migration 0029), the label
  names of the line of key labels of the Route's Root messages, in their order; null while the list is computed from
  the current Group key and the Organization's settings — the Group key without `alertname` and
  `organizations.severity_label`, then `organizations.team_label` and `namespace` — which the application does on every
  read, so that a change of the Group key or of a setting is followed. A change of the list, or of the Group key while
  it is computed, on a Route with open Alert Groups inserts a row of `open_group_updates` of the kind
  `route_message_labels` in the same transaction, whose run re-renders their Root messages Quietly
  ([section 5](#5-queues-and-claims)). A change of the Route's `language`, `snooze_durations_seconds`,
  `template_root_message` or `template_line`, which its Root messages show, inserts a row of the kind
  `route_message_settings` the same way (migration 0039); a save that also changes the effective list or the name
  inserts only the row `route_message_labels`, whose run renders with every setting as it is then.
- **`routes.loud_events`** and **`routes.new_alerts_remove_ack`** (migration 0059, C-36.FR-1) — the Loud and Quiet
  settings of a Route: the Loud events that are Loud on it (`route.loud_events`), a `text[]` of the names of
  `mentions.Events`, the list Mention entries use, stored once each in its order, and "New Alerts remove the
  acknowledgement" (`route.new_alerts_remove_ack`). `routes_loud_events_check` (`loud_events <@ ARRAY[...]`) keeps the
  column within the seven names; a name listed twice cannot be refused by a `CHECK`, which takes no subquery, so the
  routes package refuses it with `422` `duplicate` and the column does not. `ack_timeout` stays stored while the Route's
  ack timeout is off (C-36.FR-9). Profiles are not stored, so the migration gives every existing Route, the Default
  route included, the defaults of the columns, all seven Loud events and false, the fixed loudness of L1
  (C-36.FR-10); the application writes both columns on every create and update, so the defaults matter only to a
  replica of the earlier version during a rolling update, which neither reads nor writes them.
- **`routes.message_profile_id`, `routes.message_overrides`** (0089, C-44.FR-4) — a null reference inherits
  the Organization default, including on the Default route. A composite foreign key checks the Organization.
  The nullable JSON object stores sparse Route and channel overrides by block ID and records which compatibility
  fields the earlier API set for independent resets. For an order change, `legacy_positions` preserves
  each changed layer's original order, change IDs and anchors. Reset restores these inputs before the
  order merge without rolling back later setting edits. Null means no new differences. Both old columns stay
  writable. The earlier reader and delivery path use only those columns until activation. A change inherited
  from a parent never rewrites the Route or advances its version.
- **`routes.message_layout`** (migration 0062, C-38.FR-1, FR-2) — the message layout of a Route's own
  (`route.message_layout`), a `jsonb` of the order of the four movable blocks (`fields`, `text`, `labels`, `alerts`,
  hidden ones included), the fields in their order and the settings of the blocks and of the other links; null while
  the Route follows Muster's default, the layout of C-29.FR-1, which is never stored, so that it follows later releases
  and the application resolves it on every read, as it computes `routes.message_labels` while that is null. The layout
  holds no copy of "Labels in the message". The routes package checks a layout before it stores one (C-38.FR-4) and no
  `CHECK` reads the JSON; a reset stores null again, and no earlier layout is kept, the Audit log's diff being the only
  record (C-38.FR-5). The migration is expand only and backfills nothing: every existing Route follows the default, and
  a replica of the earlier version during a rolling update neither reads nor writes the column, so a Route it saves
  keeps its layout. A change of the stored layout, a reset included, on a Route with open Alert Groups inserts a row of
  the kind `route_message_settings` of `open_group_updates` in the same transaction, as a change of `language` or a
  template does, which a pending row of either kind of the same Route already covers ([section 5](#5-queues-and-claims),
  C-38.FR-14); a save that stores the same layout inserts none.

### 4.9 Alert Groups, Alerts inside them and the Timeline

Migration 0090 prepares the transition to Message profiles without switching delivery. The creation
transaction in `groups` writes one `alert_group_presentations` row per Alert Group before dispatch.
It reads the Route, Organization, selected profile, all Link rule IDs and their applicable revisions
in one statement. The JSON holds four complete ordered documents with resolved Thread settings,
all status styles, exclusions, labels, language, Snooze durations, template slots and display inputs.
An explicit empty selection stays empty. The saved profile identity and revisions are provenance.
There is no foreign key to a profile or its history. The guard checks the Organization of the Alert
Group. Removing its summary cascades to its presentation. A later Destination and Reopen reuse the row.

A channel can carry an optional private `link_position` binding by block ID. It records the position
before a legacy layout edit so a line temporarily at the end keeps its original placement on the
next edit or reset. A channel frozen during that edit derives the binding from `legacy_positions`.
The default trailing link line of Compact needs no binding. Existing documents without the field
remain readable. The binding belongs only to the private channel and its cumulative changes. It
is absent from the rendered message and the Desired state hash.

During `backfill`, an existing Alert Group has a provisional `legacy` document with the computed or
explicit 0.2.5 layout, both independent flags and the old palette and heading semantics. Links keep
their shared line after all four movable parts, even when Text follows Alerts. Only provisional
rows are reconciled. The old columns remain authoritative for reads and compatible writes during
this phase. The delivery queue, leases, cursors and operation keys retain their previous meaning.

- Each source write, Alert Group transition and relevant queue mutation takes a transaction-scoped
  key-share lock on the Organization's `message_profile_upgrade` row. The unique key includes
  `phase` so publishing a new phase conflicts with those locks. The preparation release sets
  transaction-local `muster.message_profile_writer` to 1. Both generations record new groups
  so a concurrent sweep cannot miss an uncommitted provisional creation.
  The `active` phase requires writer 2 and replica support 2.
- A trigger creates a `message_profile_dirty` sweep for a changed Organization, Route or Alert Group.
  Profile and Link rule mutations, including deletion, invalidate common inputs. A moved group gets
  its own sweep. The first sweep covers the existing Organization. Each replica can take a batch
  by locking the phase row for no-key update with skip locked. It saves documents and advances
  `after_group_id` or deletes the completed sweep in the same transaction. A concurrent invalidation
  increments the sweep revision and resets its cursor. The earlier checkpoint cannot consume it.
- `replicas.message_profile_phase` defaults to 0 for the preceding binary. Registration, refresh and
  re-registration write 1 for preparation and 2 for activation, independently of the displayed version. The singleton
  `message_profile_drain` retains the greatest earlier refresh, including a deletion before initial
  registration. The first registration with a pre-existing Organization or Alert Groups also
  starts a safety interval, even when a retiring replica has yet to commit its first Alert Group.
  These intervals and claim expiry use the real clock. An unexpired claim with no live supporting
  owner counts as legacy. Match a replica ID exactly, also accepting that ID with the suffix
  `/stale-scan` on `ingest_claims` alone. Neither deleting a replica record nor observing zero
  counts activates delivery.

Migration 0095 extends the fence without updating any Alert Group or working queue.
Every existing `message_profile_upgrade` row starts with `writer_since` null, even if the
preparation release created the Organization. The first real registration or refresh with
support 2 records its real timestamp. A removed preparation replica could have been missed
before the migration. Allow a full live interval after this timestamp. An Organization first
created on the new schema starts with `-infinity` for this check alone. This value stays in SQL.
Removing or replacing a replica with earlier support preserves the greatest old refresh in
`message_profile_drain`. Deletion participates in the same ordering as registration. A new
Organization cannot shorten that drain or release a claim.

The current writer sets `muster.message_profile_writer` to 2 locally in each protected transaction.
This includes single claims, renewals, cleanup and bootstrap. The guard also protects the
results, failure records and Route projections of 0092. A phase-dependent writer locks the
phase before relying on it. Both commit and rollback release the setting and locks.

An in-flight Publication can still own its lease when resolution or removal moves it to
`withheld` or `retired`. During preparation, the same guard advances
`message_profile_upgrade.claim_revision` when a write adds, changes or removes a retained
lease outside the ordinary pending states of either queue. Capture this revision before scanning
the historical rows without the exclusive lock. Group outstanding leases by owner and keep
the last real deadline. Retry on an unsupported owner or a changed revision. Recheck the
deadlines and owners with the live registrations under the phase lock. Ordinary pending rows
use the queue indexes directly. This avoids building indexes over the history under a migration
write lock. Once active, the existing guard checks the writer without maintaining the revision.

Any replica may attempt the switch after a completed sweep. Check the retained summaries for
holes outside the exclusive phase lock and return missing work to the normal batch loop.
Creation, movement, source changes and deletion of a pin for a retained summary invalidate the
check through `message_profile_dirty`. Once a worker has found no untracked hole, every later
group insertion or move either has a complete pin or leaves a group checkpoint. Deleting a
retained pin also leaves a checkpoint. A common change restarts its own ordinary sweep. The
worker can therefore retry a short final batch without scanning all retained summaries for
each new group. Retained lease evidence has its own validity check against `claim_revision`.
The worker forgets its scans on restart, uncertain results and clock regression.

Queue for the exclusive phase lock with a local lock timeout of 250 ms. Roll back on timeout.
Under that lock reconcile at most four individual group checkpoints by ID. Leave a larger tail
or common changes to the normal batches. A separate statement with a fresh snapshot rechecks
the dirty records, the current replica, all earlier readers, both drains, the outstanding
legacy settings walks and live claims. The last checkpoints and the phase can commit together.
No enqueue, edit, owner change or acknowledgement of a Publication follows from the switch.
Keep the C-11 retry evidence of uncertain requests. Only after commit can a new request use
the new API and delivery reader.

Migration 0096 adds an independent `message_profile_upgrade.editor_ready` gate, initially false.
The Message profile phase remains `active` after activation. Writer 2 and replica support of at least 2
continue to serve those operations. Replica support 3 is reserved for a server with all Editor test
session operations. The server introducing 0096 still advertises 2. No session tables exist at 0096.

An existing Organization starts with `editor_since` null. Its first supporting registration or refresh
while Message profiles are active sets that field to the supplied real time. Allow a full live interval
from then even if the previous replica removed its row before expansion. A fresh Organization starts
with `-infinity` for that check.

Replicas serve the installation. The `replica_editor_history` trigger stores the greatest refresh below
support 3 across both old and new records in `message_profile_drain.editor_legacy_at`. It runs on insert,
changes to `refreshed_at` or `message_profile_phase`, and removal. Editing the version label leaves the
history alone. A returning incompatible replica closes an open gate in its registration transaction.
Its later removal cannot shorten the drain.

Take the phase locks before writing the singleton. PostgreSQL runs row triggers for the same event in
name order. Migration 0096 renames the existing `message_profile_drain` trigger to `replica_profile_drain`
so even a removal takes the key-share locks in `message_profile_registration_history` first. Reversing
0096 restores its old name. During backfill the editor trigger never strengthens the phase lock, so
refresh and removal can finish while `LockPresentationBatch` holds a no-key-update lock.

Before scanning the queues, briefly lock the phase exclusively in a separate transaction to drain
writers that could have seen an earlier open gate. Keep the `message_profile_drain.editor_claim_revision`
returned by that lock. Release the lock and read retained leases outside the pending indexes. The scan
must see both a closed gate and that same revision in its snapshot. Restart from the first lock on a
mismatch. This also covers an activation followed by a close while a writer from the open interval
still holds its claim transaction.
During the transition from active profiles
to editor readiness, a new or changed retained lease advances this counter under the writer's
existing phase lock. The singleton avoids upgrading that lock after the writer has locked
queue rows. Removal of a retained lease can only delay one check. Recheck the revision and each
owner's latest unexpired deadline at activation. Advance the revision on activation too, so a scan
cannot survive an intervening open and close. Ordinary pending changes never write the counter.
Once ready, neither queue maintains it.

Registration and removal take the existing key-share phase locks. Activation takes the exclusive
phase lock and checks again in a separate statement with a fresh snapshot. It requires an active
profile phase, a live supporting caller, no live earlier replica, elapsed drains, complete preparation
and no claim with an unknown or earlier owner. The gate can open only on commit. Editor session writes
and operation claims must check the committed gate under a share lock in the same transaction.
That lock also conflicts with the update closing the gate. These checks do not enqueue delivery.

Root Snooze actions read the effective document in the same snapshot as the current message
binding. An optional private `snooze_button_revisions` object in that document maps a changed
duration index or preset argument to the revision that changed its meaning. An absent entry
preserves the original signed action. Replacing a value, or adding it back after removal,
requires a new signed revision. No presentation supplies an identity or a permission. A Page
continues to use its separately confirmed offer. A reset recorded in the changes row for
`/message_labels` selects the resolved channel values even on a legacy group. Untouched
computed legacy labels still follow later changes to their display inputs.

Migration 0091 adds the optional result of legacy changes alongside the immutable presentation.
After activation a settings transaction locks the relevant Routes against opening, reopening
and moving groups. It locks open Alert Groups by ID against resolution and writes the cumulative
effective document, the changed fields with their values, reset flags and revisions, and the desired
revision for each recipient. A later event reads this result immediately. Neither deletion of a
profile nor a later change of parent is needed to interpret it. A Route reset stores each channel's
resolved labels separately. The display key used for computed labels can follow a Route edit while
the Alert Group keeps its original grouping labels, values and hash. The calculation uses the
recipient's own Team and Severity label names. A key that leaves the list unchanged updates only this
input. It preserves both revisions and the changed fields. With no earlier edits, both revisions
are zero and the field map is empty. No work is requested.

One marked `open_group_updates` row per Route wakes the existing worker. It reads only recorded IDs
whose applied revision is behind, under the same ordering lock as the saves and moves. A move
transfers pending work to the Default route. A batch renders the locked current state and acknowledges
only that revision in the same transaction. For a pending Team label revision the batch also evaluates
Teams before commit, including when the wake-up came from a Route change. Other recipients sharing
that wake-up keep their own revisions. Every marked batch takes the exclusive Team evaluation lock
before the presentation work lock. A Snapshot can therefore finish its Route work before the batch
lists recipients, even when the wake-up predated the Team label edit. Older rows keep their original
cursor and lease semantics.
All replicas use the preceding path until activation.

Serves C-09, C-10, C-17; [ADR-0004](../adr/0004-alert-group-state-machine.md),
[ADR-0016](../adr/0016-flat-domain-packages-command-layer-and-architecture-lints.md). Written only by `groups`, through
the dispatcher; every command and system transition locks the Alert Group row (`SELECT ... FOR NO KEY UPDATE`), which
serializes commands on one Alert Group (C-10.FR-10). Rows are locked in one order: the Route's row and its membership
advisory lock, `alert_groups` by id — each main Alert Group right before the Alert Groups attached to it, those by id,
in one statement (`LockGroups`, C-37.FR-3) — the membership advisory locks of its Teams by id and
the Route's `storms` row, then `deliveries`, then `thread_replies`; an attachment that commits while a statement waits
for its locks can still cross two transactions, one of which PostgreSQL ends and the caller retries. A Snapshot shares up
front the Storms of the Routes of the Alert Groups it changes and of the main Alert Group of an attached one among them;
following lists all attached Alert Groups after their main one changes, so the re-render shares
their Routes' Storms after the others, and a Snapshot caught that way is ended by PostgreSQL and retried in its lane.
When a statement requests both an attached Alert Group and its main one, it also locks the other Alert Groups
attached to that main one with lower ids. Following can then lock the remaining ones without reversing the order.
A request for just an attached Alert Group also locks its main one first.
How the Alert Group locks interleave with the Route and Storm locks differs between the dispatcher and a change of a Route's
Destinations, as `internal/delivery/worker.go` describes. PostgreSQL re-checks the foreign keys of a row that its own
transaction updates a second time (or updates after inserting it), taking `FOR KEY SHARE` on each referenced row, which
runs against that order; so explicit locks on `alert_groups`, `deliveries`, `storms` and `destinations` are `FOR NO KEY
UPDATE`, which such checks never wait for, and never `FOR UPDATE` outside the `SKIP LOCKED` claims and deletes. The full
rules are in `internal/delivery/worker.go`.

**`alert_groups`** is at the same time the working row of an Alert Group and its **summary row**, kept for
`retention.alert_group_summaries` (2 years): the list, search, statistics, `#N` lookup and the "details removed" page
need nothing else. Its details — `alert_group_alerts`, `timeline_entries` and `delivery_events` — are separate tables
kept for `retention.alert_details` (90 days); its Notes (`notes`) are kept with the summary row and deleted with it.
Columns by concern:

| Concern | Columns |
|---|---|
| Identity | `number` (`#N`, unique per Organization), `public_id`, `route_id`, `moved_from_route_id` (set when the Alert Group was moved to the Default route), `group_key_labels` and `group_key_values` (the key as it was at creation), `group_key_sha256` |
| Display and search | `title`, `title_from_group_key` (the single allowed title switch, C-09.FR-23), `summary`, `description` (the `description` annotation of the first Alert that has one, set once like `summary`, C-29.FR-1, migration 0029; null for an Alert Group created before it), `common_labels`, `common_annotations`, `integration_ids` |
| Status | `status`, `severity_level`, `urgent`, `owner_user_id` and `acknowledged_at`, `first_acknowledged_at` and `first_acknowledged_by_user_id` (migration 0045), `snooze_until`, `snooze_no_end`, `snoozed_while_urgent`, `snoozed_by_user_id` or `snoozed_by_service_account_id` |
| Resolution | `resolved_at`, `resolved_by_kind` (`user` or `system`), `resolved_by_user_id` or `resolved_by_service_account_id` (the `ActorRef` kinds), `resolve_reason` and `resolve_reason_text` |
| Reopen window | `reopen_deadline`, `prior_status`, `prior_owner_user_id`, `prior_snooze_until`, `prior_snooze_no_end`, `prior_snoozed_while_urgent`, `prior_snoozed_by_user_id`, `prior_snoozed_by_service_account_id` |
| Grace period | `grace_deadline`, `firing_again_after_id` ("firing again after a manual resolve of #N"; `ON DELETE SET NULL` since migration 0003, so that summary retention can delete the earlier Alert Group) |
| Counters | `firing_alert_count`, `resolved_alert_count`, `reopen_count`, `event_seq` |
| Timers | `first_published_at` (filled by migration 0007 for Alert Groups published before it was set: the earliest `deliveries.published_at` or delivered `webhook_events.delivered_at`; their ack timeout starts at their next transition into firing), `ack_timeout_started_at`, `ack_timeout_notices_sent`, `unclaimed`, `reminders_sent`, `reminders_unanswered`, `last_reminder_at`, `owner_answered_at`, `chain_generation` (migration 0047: the current start of its Escalation chains, raised by each start and start-over, 0 before the first; [4.18](#418-paging)) |
| Maintenance | `kept_back` (migration 0065: Maintenance windows keep it back, C-34.FR-6 to FR-9; the windows are the rows of `alert_group_maintenance_windows`; false for every Alert Group before it), `created_kept_back` (migration 0067: windows kept it back when it was created, set by the dispatcher's save of that change and never cleared, so that it counts toward no Storm of its Route, even once released, C-34.FR-12, C-11.FR-6 — the Storm count of the last minute and the calm of a Storm leave out both; false for every Alert Group before it, the default only a change of the catalog) |
| Attachment | `attached_to_id` (migration 0070: the main Alert Group it is attached to, C-37.FR-1 to FR-4, set by Attach and cleared by Detach, never the Alert Group itself), `resolved_with_id` (migration 0070: the main Alert Group whose resolve resolved it, C-37.FR-6, FR-14); both null for every Alert Group before it, and both `ON DELETE SET NULL`, as `firing_again_after_id`, so that summary retention deletes either Alert Group |
| Time | `created_at` (start), `last_changed_at` |

Invariants, enforced by `CHECK`:

- the Owner is set exactly while `acknowledged`, and is a User (foreign key to `users`; a Service account cannot own);
- while `snoozed`, exactly one of `snooze_until` and `snooze_no_end`, and exactly one snoozer (a User or a Service
  account); otherwise none of them, and no `snoozed_while_urgent`;
- `resolved` exactly when `resolved_at` is set; a person's resolve names exactly one User or Service account and no
  reason code; a system resolve names nobody and carries a reason;
- a Reopen window (`reopen_deadline`) only after a system resolve, with the status to return to (`prior_status`), and
  never on an Alert Group moved to the Default route; a Grace period (`grace_deadline`) only after a person's resolve;
- `unclaimed` only while `firing` (Unclaimed ends when the Alert Group stops being firing, C-17.FR-3);
- who made the first acknowledgement (`first_acknowledged_by_user_id`, a User by foreign key) only with
  `first_acknowledged_at` (`alert_groups_first_acknowledged_by_check`, migration 0045);
- an Alert Group is never attached to itself (`alert_groups_attached_to_check`, migration 0070). That attachment is one
  level deep, with no cycle, and at most `alert_group.attach_max` per main Alert Group, is the dispatcher's
  precondition (C-37.FR-2, FR-16), checked with the main Alert Group and then the Alert Group locked: the main Alert
  Group's lock serializes every Attach to it, which counts its attached Alert Groups on `alert_groups_attached_to_idx`.
  An earlier replica can finish a Command after removing its record or losing contact. Migration 0072 adds the
  deferred constraint trigger `alert_groups_attachment_state_check`. When the attachment, status, Owner or
  Snooze end changes, it checks the final rows of both sides at commit. While attached, both must be open and
  agree on the status, Owner and Snooze end. The dispatcher can update them one at a time in the same transaction.
  Migration 0074 also protects a change that leaves all those fields alone, such as Add Note. `SaveGroup` marks
  the transaction with `muster.attachment_writer` using transaction-local `set_config`. The trigger
  `alert_groups_attachment_writer_check` rejects an earlier writer's update of `event_seq` on either side or on
  an Alert Group resolved with its main one. The marker does not survive the transaction or need a session pool.

`first_acknowledged_at` is set by the first acknowledgement and never changed afterwards — Takeover, Unacknowledge and
Reopen leave it — and gives the time to acknowledge of the statistics (C-09.FR-15); an Alert Group that was never
acknowledged has none and is left out of it. `first_acknowledged_by_user_id` is the User who made that acknowledgement
(C-09.FR-27), written by the dispatcher's Acknowledge in the same transaction and never changed afterwards either; there
is no Service account column, as only Users acknowledge (C-04.FR-2). It is kept with the summary row, a deleted User
under the name the deletion leaves. Migration 0045 filled it for the Alert Groups acknowledged before it from the
earliest `acknowledged` entry by (`at`, `id`) of their Timeline (`timeline_entries_group_idx`), only where the
Timeline is still whole — the `created` entry is kept, and since retention drops whole months, oldest first, so is
every later entry; an Alert Group whose Timeline is gone or partly gone, and one first acknowledged by a replica of an
earlier version during the rolling update, keeps it empty, which the statistics by people count as "Unknown"
(C-09.FR-28). The statistics need no index of their own: every query of them starts from the period on
`alert_groups_started_idx`. Every read of the statistics, those of the dashboard included, leaves out an Alert Group
resolved with its main one (`resolved_with_id IS NOT NULL`, C-37.FR-14) by a condition on each row that index reads,
which changes no plan (`TestIntegrationStatisticsPlans`, `TestDashboardPlans`). Who set the current Snooze ("Snoozed by" in the Root message,
`snoozed_by` in the API) is kept on the row: set by Snooze, restored with the Snooze by a Reopen into snoozed (from the
`prior_snoozed_by_*` columns), and cleared when the Snooze ends, so it never depends on Timeline retention.

**The reads of the dashboard** (C-40.FR-10, P-96) were measured on the data of P-96 — 500,000 summary rows spread
evenly over the 365 days before now (1,370 a day, so about 9,600 in the last 7 days and 123,000 in the last 90), 1 % of
them still open (2,500 firing, half of those Unclaimed, and 2,500 acknowledged), two Routes and two Teams, first
acknowledgements, Reopens, 400 titles of skewed frequency, critical and below-critical Severity levels, and 50,000
Pages, a Mention and a call on every 20th Alert Group, 10 % of them without the record of outside Working hours
(`go run ./test/load -scenario dashboard-data`) — by `TestDashboardPlans`
(`internal/groups/dashboard_plans_integration_test.go`), 50 runs of each read through `groups.Service` on the
development PostgreSQL 17.11 of `make dev-db` on a VM of 8 vCPU and 16 GB, its default settings (`shared_buffers` 128 MB,
JIT on), the data in the page cache:

| Read | Filter | 7 days, 95th percentile | 90 days, 95th percentile | Plan |
|---|---|---|---|---|
| `group_by=all` (`AllStatistics`) | none | 25 ms | 284 ms | Index Scan (7 days), Bitmap Index and Heap Scan (90 days) on `alert_groups_started_idx`, then the grouping sets |
| | Team | 38 ms | 845 ms | the same, the Team's `EXISTS` an Index Only Scan of `alert_group_teams_team_idx` per row |
| `alert-title-statistics` (`TitleStatistics`) | none | 31 ms | 408 ms | as `group_by=all`, then a sort by title |
| | Team | 43 ms | 894 ms | as above |
| `page-statistics` (`PageStatistics`, `FirstRecordedPage`) | none | 52 ms | 244 ms | the selection on `alert_groups_started_idx`, hash-joined to a Seq Scan of `pages` and of `page_users` (50,000 rows each, 5 to 15 ms); `FirstRecordedPage` a Seq Scan of `pages` with a top-1 sort (16 ms) |
| | Team | 107 ms | 1,278 ms | as above |
| `alert-group-counts`, without and with `unclaimed=true` (`CountGroups`) | none | 27 ms, 19 ms | — | no period: a BitmapOr of `alert_groups_evaluated_idx` (the 5,000 open Alert Groups) and `alert_groups_resolved_idx` (the 9,500 resolved in the list's default range) |
| | Team | 65 ms, 25 ms | — | as above |

Every read stays far within its budget — 1 second for 7 days, 3 seconds for 90 days — and every plan of a period reads
`alert_groups` through `alert_groups_started_idx` alone, by no other index and never sequentially. No index was added: the Pages and their people
are read by hash joins over sequential scans that take 5 to 15 ms at 50,000 rows, so neither candidate — `pages
(org_id, alert_group_id, id)` for the counts nor `pages (org_id, created_at) WHERE outside_working_hours IS NOT NULL`
for `outside_working_hours_since` — would change a measurable share of any read. The slowest reads are those with a
Team over 90 days, where the `EXISTS` on `alert_group_teams` raises the estimated cost above `jit_optimize_above_cost`,
and the JIT compilation of the plan takes 0.4 to 0.6 seconds of the time. With the same rows packed into the last 90
days instead (`-days 90`, four times the density), the reads of 7 days stay under 250 ms and those of 90 days under 2.4
seconds at the 95th percentile, the 90 days then read by a sequential scan of `alert_groups`, which the planner rightly
prefers once the period covers the whole table.

Indexes and the queries they serve:

| Index | Query |
|---|---|
| `alert_groups_open_key` UNIQUE `(route_id, group_key_sha256) WHERE status <> 'resolved' AND moved_from_route_id IS NULL` | grouping: join the open Alert Group of a Route and key — and the invariant that there is at most one; Alert Groups moved to the Default route are left out |
| `alert_groups_reopen_idx` `(route_id, group_key_sha256) WHERE reopen_deadline IS NOT NULL` | Reopen: a system-resolved Alert Group with the same key inside its window |
| `alert_groups_related_idx` | previous Alert Groups with the same Route and key (C-09.FR-20) |
| `UNIQUE (org_id, number)` | search by `#N`, which ignores the time range |
| `alert_groups_open_idx` `(org_id, created_at DESC, id DESC) WHERE status <> 'resolved'` | the default tab (open Alert Groups, newest first) |
| `alert_groups_evaluated_idx` `(org_id, id) WHERE status <> 'resolved' OR grace_deadline IS NOT NULL` | the batches of the evaluation of the Teams by id after a cursor, behind the exclusive evaluation lock (`ListEvaluatedGroupsAfter`, C-25.FR-13, migration 0053): the open Alert Groups and those in their Grace period, without walking the primary key over every resolved one; the query's condition implies the index predicate with constants only, no parameters, so generic plans use it too. The walks of the open Alert Groups by id (`ListOpenGroups…After`), whose `status <> 'resolved'` implies the predicate as well, may use it too |
| `alert_groups_started_idx`, `alert_groups_changed_idx` | lists sorted by start or last change, cursor on `(created_at, id)` or `(last_changed_at, id)` |
| `alert_groups_resolved_idx` `(org_id, resolved_at) WHERE status = 'resolved'` | the time-range overlap (not resolved before `from`), resolved-by filters, summary retention |
| `alert_groups_route_idx` | Route filter, statistics per Route and day |
| `alert_groups_owner_idx` | Owner filter and "Mine"; the open Alert Groups whose footer names a User (`user_name`, `account_links`) — it holds only acknowledged Alert Groups, since `alert_groups_owner_check` sets `owner_user_id` only while acknowledged |
| `alert_groups_snoozed_by_user_idx` `(org_id, snoozed_by_user_id) WHERE snoozed_by_user_id IS NOT NULL AND status <> 'resolved'`, `alert_groups_snoozed_by_service_account_idx` `(org_id, snoozed_by_service_account_id) WHERE snoozed_by_service_account_id IS NOT NULL AND status <> 'resolved'` | the open Alert Groups whose footer names who snoozed them, a User or a Service account (`user_name`, `account_links`, `service_account_name`, migration 0040) |
| trigram GIN on `title` and on `summary` | search by text, case-insensitive, parts of words (`ILIKE '%…%'`) |
| GIN `jsonb_path_ops` on `common_labels` | label filters, which match the common labels (a label the Alerts do not share counts as absent), so they also work after the details are removed: `=` by containment; `!=`, `=~`, `!~` are filtered row-wise after the other conditions |
| GIN on `integration_ids` | Integration filter, statistics per Integration (an Alert Group counts for each of its Integrations) |
| `alert_groups_attached_to_idx` `(org_id, attached_to_id) WHERE attached_to_id IS NOT NULL` | the Alert Groups attached to a main one: the limit of Attach and `attached_count` (C-37.FR-16) of the read and of the list's items, the filter `attached_to` of the list and its counts, and the Alerts of the Alert Groups attached to a main one (C-37.FR-12, FR-13); partial, so it holds only the attached Alert Groups (migration 0070). The `SET NULL` of a main Alert Group's deletion looks its attached Alert Groups up by `attached_to_id` alone, without `org_id`, the index's first column: the partial index still qualifies, since that equality implies its predicate, but is read whole with `attached_to_id` as the condition of each entry, which stays cheap as it holds only the attached Alert Groups; and summary retention deletes only resolved Alert Groups, which have none attached once S-203 ends an attachment on a resolve |
| `alert_groups_resolved_with_idx` `(resolved_with_id) WHERE resolved_with_id IS NOT NULL` | the `SET NULL` of `resolved_with_id` when summary retention deletes the main Alert Group, as `alert_groups_firing_again_idx` serves `firing_again_after_id` (migration 0070) |

The list's time range selects Alert Groups whose lifetime overlaps it: `created_at < $to AND (resolved_at IS NULL OR
resolved_at >= $from)`, written with the status that the resolution `CHECK` ties to `resolved_at` — `status <>
'resolved' OR (status = 'resolved' AND resolved_at >= $from)` — so that the partial open index and
`alert_groups_resolved_idx` serve it. The list and count queries run as unnamed statements, planned with their
parameters, so that the optional filters left unset fold away. A text of fewer than three characters cannot use the
trigram indexes and is filtered row by row within the other conditions, and counts with Matchers other than `=` read
one row per status and set of common labels in the range; both are bounded by the time range. `severity_level` is the
highest level of the Alert Group's firing Alerts, info when none fires, raised to its Route's `minimum_severity`, and
`urgent` is `severity_level = 'critical'` (C-26.FR-8); the reads derive the urgency they show and filter by from
`severity_level` alone. Migration 0021 computed both once for every open Alert Group, and the urgency of its pending
deliveries, by that rule, writing no Timeline entry; `organizations.critical_is_urgent` is `true` from it on and no
longer read, kept for the 0.1 replicas of a rolling update until 0.3.0 drops it. "Delivery problem" is not a column (delivery may not write Alert Group tables): it is an
`EXISTS` over `deliveries` of the Alert Group. "Details removed" is derived: `resolved_at` older than
`retention.alert_details`.

**Grouping after a person's resolve and after a move.** The open-key index admits one open Alert Group per Route and
key, and two rules keep the lifecycle of C-09 inside it. When the Grace period after a person's resolve ends
(`grace_period_end`), the Alerts still firing in that Alert Group are grouped again on its Route, under the Route's
current Group key and in the order of C-09.FR-3: they join the open Alert Group with those values — typically one that
a new Alert with the same key started within the Grace period — or reopen a system-resolved one inside its Reopen
window, and only otherwise start a new Alert Group with `firing_again_after_id` (C-09.FR-5); their rows in the resolved
Alert Group become `moved`. An Alert Group moved to the Default route (C-09.FR-19) keeps its `group_key_*` columns and
gets `moved_from_route_id`. The open-key index and the grouping lookup leave it out, so it never collides with the
Default route's own open Alert Group for the same values and never takes new Alerts; a system resolve gives it no
Reopen window (`CHECK`), so nothing reopens it. Its Alerts stay in it until they resolve; after a person's resolve its
Grace period ends like any other, and the remaining Alerts are grouped on the Default route.

**`alert_group_alerts`** — Alerts inside Alert Groups: one row per firing (`episode`) of an Alert in an Alert Group,
with the annotations as last seen there, `starts_at` (updated by a Continuation), and how it ended: `resolved` with the
reason, or `moved` into `moved_to_alert_group_id` when the Grace period after a manual resolve ended with the Alert
still firing. `state = 'firing'` also covers the tails of an Alert Group resolved by a person, which is how "N alerts
still firing" is counted. The partial unique index `(alert_id) WHERE state = 'firing'` guarantees that an Alert lives in
at most one Alert Group at a time — the fingerprint "stays there until that Alert Group is resolved" (C-08.FR-8). Labels
are not copied: they are the identity of the Alert and stay on `alerts`.

**`timeline_entries`** (partitioned by month on `at`) — the Timeline: every lifecycle event except `note_added` with its
`event`, `event_seq` (position among the Alert Group's lifecycle events, the webhook `sequence`), `loudness` and
symbolic `mentions`; and system entries without a lifecycle event (`muster_unavailable`, `fallback_template_used`,
`template_value_missing`). The actor (`user`, `service_account` or `system` with `transport = 'system'`), the token used
and the Transport (`ui`, `api`, `mattermost`, `telegram`, `bridge`, `slack`, `gateway`, `cli`, `system`) are
recorded; the Transport CHECK is widened as the one of `audit_log` is ([4.13](#413-audit-log)). `CHECK` constraints encode the
lifecycle event tables: every event has its Timeline kind (`x-event-kinds` of the API specification), a lifecycle
event always carries loudness and a sequence number, an entry without an event is a `system` entry,
`moved_to_default_route`, `unknown_team_value`, `destination_joined`, from 0065 `maintenance_started` and
`maintenance_ended`, and from 0070 `alert_group_attached` and `alert_group_detached`, are both, and `mentions` only uses the nine symbolic names, `paged` among them from 0034.
Migration 0024 replaced the `CHECK`s of the events, event kinds, system events and the system rule of `0001` by `_v2`
ones with `team_joined` (kind `alerts`) and `unknown_team_value` (kind `system`, with the same `system_event`), added
`NOT VALID`, validated in a second transaction and the old ones dropped in a third, and added the columns of the Teams:
`team_id`, `team_rule` and `team_matcher` of `team_joined`, `team_value` of `unknown_team_value`; `team_id` has no
foreign key, as the actor columns have none, and names a Team that may be deleted since. Migration 0032 replaced the
`_v2` `CHECK`s by `_v3` ones with `destination_joined` (kind `system`, with the same `system_event`), in the same three
transactions, and added `destination_id`, the Destination an Alert Group joined after its first Publication elsewhere
(C-26.FR-5), likewise without a foreign key. Migration 0034 replaced the `CHECK`s of the kinds, events, event kinds
and Mentions by `_v4` ones (`timeline_entries_kind_v4_check` replacing the `kind` CHECK of `0001`,
`timeline_entries_mentions_v4_check` its `timeline_entries_mentions_check`) with the kind `escalation` of C-32.FR-19 and
every event of that kind in the L2 lifecycle event table — `paged`, `page_not_delivered`, `escalation_step_skipped`,
`assignees_changed`, `escalation_webhook` — and the symbolic Mention `paged`, so that the later stories of C-30 and
C-32 record their events without a new version; and `timeline_entries_transport_v4_check` with `gateway`, in the same
three transactions. It added `paged_user_ids` (`users.id` of the people a Page names) and `gateway_connection_id`
(`connections.id` of the Notification gateway of a call), without foreign keys; the reason of `page_not_delivered` is
`reason`. The dispatcher records `page_not_delivered` for a call that ended Not delivered ([4.17](#417-notification-gateways)),
with the run, the chain and the step of its Page from 0051, and the Quiet `paged` of a call step or a call action of a
rule, its person in `paged_user_ids` and its gateway in `gateway_connection_id`.
Migration 0083 adds `direct_page_id` for `paged` and `page_not_delivered` of a direct message. The exact Page
gives the Connection and current outcome even for simultaneous identical actions. Like the run id, this internal
reference on the partitioned Timeline has no foreign key.
Migration 0047 added `escalation_run_id`, `escalation_chain_id` and `step_number`, the run, the chain and the number of
the step of an event of an Escalation chain such as `escalation_step_skipped`, whose reason is `reason` and whose
person, for a skip of a person, is `paged_user_ids` ([4.18](#418-paging)); without foreign keys, as the chain may be
deleted since and the entries outlive the runs. Migration 0049 added `page_everyone`, the token of a step "Page the
whole Team" for everyone in the chat, and `page_importance`, `normal` or `important`, of a Page by Mention of people,
on its `paged` and its `page_not_delivered` (S-177);
the Team of such a step is `team_id` (S-118), and the people of a Page of people `paged_user_ids`. Neither has a
CHECK or a foreign key: the Timeline keeps what the Page was. Migration 0050 added `assignees`, the Assignees after an
`assignees_changed` as a JSON array of `{user_id, team_id, run_id, since}` by internal ids, `[]` once Acknowledge,
Snooze or Resolve cleared them, null on every other entry; without a foreign key, as the people, Teams and runs may be
deleted since. Migration 0065 replaced the `CHECK`s of the events and event kinds by `_v5` ones
(`timeline_entries_event_v5_check`, `timeline_entries_event_kind_v5_check`) and those of the system entries by `_v4`
ones (`timeline_entries_system_event_v4_check`, `timeline_entries_system_v4_check`) with `maintenance_started` and
`maintenance_ended` of C-34.FR-13, both of the kind `system` with the `system_event` of the same name, in the same
three transactions, and added `maintenance_window_id`, the Maintenance window an entry of the two names, and `cause`,
the cause of a `maintenance_ended` (`window_ended`, `window_closed`, `window_changed`, `window_deleted`, `urgent`,
`team_joined`, `integration_joined`, `moved`, as the API's `MaintenanceEndedCause` lists them); neither has a CHECK or
a foreign key: the Timeline outlives the window, and later causes need no migration. Migration 0070 replaced them by
`_v6` ones (`timeline_entries_event_v6_check`, `timeline_entries_event_kind_v6_check`) and `_v5` ones
(`timeline_entries_system_event_v5_check`, `timeline_entries_system_v5_check`) with the five lifecycle events of
Attach and Detach (C-37.FR-15) — `attached`, `status_followed` and `detached` of the kind `status`,
`alert_group_attached` and `alert_group_detached` of the kind `system` with the `system_event` of the same name — in
the same three transactions, and added `other_alert_group_id`, the other Alert Group of those events: the main one of
the three of the kind `status`, the attached one of the two of the kind `system`, which the API names as
`main_alert_group` and `attached_alert_group`, omitted once that Alert Group is gone; without a foreign key, as the
Timeline outlives the summary row. It also added `caused_by_user_id` and `caused_by_service_account_id`, at most one of
them set: the User or the Service account whose Command on the main Alert Group a `status_followed` follows — the
person behind it, and on a resolve its resolver (C-37.FR-5, FR-6), as the entry's actor is Muster — null for a change
the system made, whose reason the entry carries; without foreign keys, as `actor_user_id` and
`actor_service_account_id`, and the API names them as `caused_by`.

**`alert_group_maintenance_windows`** (migration 0065) holds the Maintenance windows that keep an Alert Group back
(C-34.FR-6 to FR-9, FR-21): `org_id`, `alert_group_id` (cascade) and `maintenance_window_id` (`ON DELETE CASCADE`, so
that neither retention ever fails on a row left behind), primary key both; a row exists exactly while the window keeps
the Alert Group back, with `alert_groups.kept_back` set, and only the dispatcher writes them, on the locked Alert
Group: its creation and a move may make it kept back, and a joining Alert or Team, a rise to Urgent, a move and a
window's end, close, change or deletion may release it, which deletes its rows. `alert_group_maintenance_windows_window_idx`
on `(maintenance_window_id, alert_group_id)` serves a window's `kept_back_count`, the walk of its release row
([section 5](#5-queues-and-claims)) and the cascade. `alert_groups_kept_back_idx` on `alert_groups (org_id, route_id,
id) WHERE kept_back AND status <> 'resolved'` holds the open Alert Groups kept back, by Route, for the filter
`kept_back` of the list; migration 0065 builds it in a transaction of its own under a `lock_timeout` of 5 seconds and
a `statement_timeout` of 5 minutes, as 0053 to 0055 do. Whether windows keep an Alert Group back is decided by
`internal/maintenance` (`KeepBack.Decide`) in the dispatcher's transaction: with no window of the Organization active
at the business clock, one probe of `maintenance_windows_ends_at_idx` answers; otherwise it reads the windows that
would keep it back `FOR SHARE`, after their Integrations, Routes and Teams `FOR KEY SHARE` — object then window, the
order in which the deletion of an object takes them — and a window whose `released_at` is set keeps nothing back. The
deletion of an Integration locks it `FOR UPDATE`, which waits for that `FOR KEY SHARE`; the deletions of a Route and
of a Team lock their row `FOR NO KEY UPDATE`, which it lets through, and the order holds by the locks around the
decision: grouping holds the Route's row `FOR SHARE` before it, a Route with open Alert Groups is not deleted, and a
Team's deletion closes the Team's windows before it takes the Team's membership lock, which the re-render takes
shared after the decision.

**`alert_group_assignees`** (migration 0050) holds the Assignees of an Alert Group (C-32.FR-12): one row per run of
an Escalation chain and person — `org_id`, `alert_group_id` (cascade), `escalation_run_id` (cascade), `step_number`
of the step that reached them, `user_id`, `team_id` (the owning Team of the chain when its run started, null for
none) and `since` — with the primary key `(alert_group_id, escalation_run_id, user_id)` and the index
`alert_group_assignees_user_idx (org_id, user_id, alert_group_id)` of the list's and the counts' filter Assignee.
`run_step_seq` is the `seq` of the `escalation_run_steps` row of the step whose reach made the chain's Assignees.
Migration 0050 also gave `pages` and `notification_rule_runs` a `run_step_seq`: escalation passes the seq a step is
recorded with — one more than the run's steps before it — to the Page of its first Mentions and to the rule runs it
starts, whose later Mentions belong to it, and `LockPage` reads the rule run's, else the Page's. It orders the steps of
a run, repeated ones and those one firing makes at one time included: a reach by a greater seq replaces the chain's
Assignees, one by the same seq — another reply, or a later Mention of that step's rules — adds to them, and one by a
smaller seq — a late reply, or a later Mention of the rule of a step a later step replaced — changes nothing. A Page
or a rule run of an earlier binary has no seq: its reach adds only to a run without Assignees, or whose Assignees have
none either, and a reach with a seq replaces Assignees without one. Only `groups` writes the table, through the dispatcher
(lint 2): the outcome of a Page (`SettlePage`) adds and replaces rows while the Alert Group is firing and its run is
not stopped, and the change that makes it stop being firing — Acknowledge, Snooze or Resolve — deletes them in its
transaction; so the table holds the Assignees of firing Alert Groups only, and the reads, the outgoing webhook data
and the filter also require the Alert Group to be firing, so that rows a replica without 0050 left after an
acknowledgement never show; and the cascades from a run or an Alert Group scan few rows; a Team is only soft-deleted,
so the `SET NULL` of `team_id` never acts. A chain that runs out keeps its rows.
Delivery events are not stored
here; the Timeline endpoint merges `delivery_events` by time as the kind `delivery`
([ADR-0005](../adr/0005-delivery-as-desired-state-reconciliation.md)), and Notes as the kind `notes`. One index,
`(org_id, alert_group_id, at, id)`, serves the Timeline (both directions, kind filter).

**`alert_group_teams`** (migration 0024, C-25.FR-6) — the Teams of an Alert Group, primary key
`(alert_group_id, team_id)`: the Teams of every Alert that ever joined it, with the rule of the first that brought each
(`label` before `matcher` among the Alerts of one change), its Team matcher and `joined_at`. They only grow: the
dispatcher adds, when Alerts join — `created`, `alerts_added`, `reopened`, a Replacement, the end of a Grace period —
the Teams of the joining Alerts that are not deleted with `INSERT ... ON CONFLICT DO NOTHING RETURNING`, and records one
Quiet `team_joined` per Team it returns, as does the evaluation on save of C-25.FR-13 for the Teams of the firing
Alerts; nothing removes a row but the deletion of its Alert Group (`ON DELETE
CASCADE`), so a deleted Team stays by its name (C-25.FR-10). `alert_groups.unknown_team_values` holds the values of the
Team label without a Team already recorded, each recorded once as a Quiet `unknown_team_value`. The index
`alert_group_teams_team_idx` `(org_id, team_id, alert_group_id)` serves the filter by Team of the list and the counts
and "My Teams" (the Teams of the caller from `team_users`). Written only by `groups` (lint 2).

**`notes`** — the Notes: text a User or a Service account adds from the UI or the API, with its author, the token used,
the Transport and the `event_seq` of the `note_added` lifecycle event it records (always Quiet, without Mentions).
Notes are kept as long as the summary row, not with the details: the table is not partitioned, so dropping a Timeline
month never takes a Note, and its foreign key `ON DELETE CASCADE` removes the Notes with their summary row. The index
`(alert_group_id, created_at, id)` serves the Notes list, the Timeline merge and that cascade.

### 4.10 Timers and Storms

Serves C-09.FR-12, C-11.FR-6, C-17; [ADR-0006](../adr/0006-postgresql-only-storage-and-queues.md),
[ADR-0007](../adr/0007-active-replicas-with-advisory-lock-leader.md).

- **`timers`** — rows with a deadline, claimed by any replica with `FOR UPDATE SKIP LOCKED` and a lease
  (`lease_owner`, `lease_until`). Kinds: `ack_timeout` (the next notice, `notice_number`), `reminder`, `snooze_end`,
  `reopen_window_end`, `grace_period_end` per Alert Group, and `storm_calm_check` per Storm. One row per subject and kind
  (partial unique indexes), so rescheduling is an `UPDATE` of `deadline`, and stopping a timer is a `DELETE`. After
  downtime, overdue rows are claimed like any others and fire once, collapsed (`notices_missed`). The next scheduled
  notice or Reminder of an Alert Group (C-17.FR-9) is read from here. Migration 0047 adds the kind `escalation_step`,
  the next step of a run of an Escalation chain, whose subject is its run, `escalation_run_id` (`ON DELETE CASCADE`),
  with `alert_group_id` and `storm_id` null (`timers_subject_v2_check`, replacing `timers_subject_check`, and
  `timers_kind_v2_check`, replacing the inline kind CHECK of 0001, each added `NOT VALID`, validated in a second
  transaction and the old one dropped in a third); `timers_escalation_run_key` on `(escalation_run_id) WHERE
  escalation_run_id IS NOT NULL` keeps one timer per run and serves the cascade of a run's deletion; only the timers of
  runs name a run. A timer of a run names the run rather than its Alert Group because
  several chains run on one Alert Group at once (C-32.FR-4), each with its own timer beside the Alert Group's ack
  timeout, Reminder or Snooze timer, while `timers_alert_group_key` allows one timer per Alert Group and kind: narrowing
  that index would break the `ON CONFLICT` inference of `UpsertTimer` in `internal/groups` and of the replicas of an
  earlier version during a rolling update. The runs' own upsert in `internal/escalation` conflicts on
  `timers_escalation_run_key`. A run cascades from its Alert Group and its timer from the run, so deleting an Alert
  Group still deletes every timer about it. Migration 0049 adds the kind `notification_rule_action`, the next action of
  the run of a person's Notification rule after a wait (C-31.FR-3), for the same reason: one step may Page several
  people, each with a rule run that waits. Its subject is the rule run, `notification_rule_run_id` (`ON DELETE
  CASCADE`; `timers_notification_rule_run_id_fkey`, added `NOT VALID` and validated with the CHECKs, so that the scan
  of its validation runs in the second transaction), with `alert_group_id`, `storm_id` and
  `escalation_run_id` null, and `notification_rule_run_id` is null on
  every other kind (`timers_subject_v3_check` and `timers_kind_v3_check`, replacing the `_v2` CHECKs of 0047 in the
  same three transactions); `timers_notification_rule_run_key` on `(notification_rule_run_id) WHERE
  notification_rule_run_id IS NOT NULL` keeps one timer per rule run and serves the cascade of its deletion. The rule
  runs' own upsert in `internal/notificationrules` conflicts on that index, never `UpsertTimer`'s. A rule run cascades
  from the run of its chain and from its Alert Group, and its timer from it. Migration 0064 adds the kinds
  `maintenance_window_start` and `maintenance_window_end`, the start and the end of a Maintenance window (C-34.FR-1),
  whose subject is the window, `maintenance_window_id` (`ON DELETE CASCADE`; `timers_maintenance_window_id_fkey`, added
  `NOT VALID` and validated with the CHECKs), with `alert_group_id`, `storm_id`, `escalation_run_id` and
  `notification_rule_run_id` null, and `maintenance_window_id` null on every other kind (`timers_subject_v4_check` and
  `timers_kind_v4_check`, replacing the `_v3` CHECKs of 0049 in the same three transactions);
  `timers_maintenance_window_key` on `(maintenance_window_id, kind) WHERE maintenance_window_id IS NOT NULL` keeps one
  timer per window and kind and serves the cascade of a window's deletion. `internal/maintenance` writes them in the
  transaction of each change of the window, with its own upsert on that index: a creation sets both, the start of a
  window opened from now due at once; a change of a planned window moves both and of an active one its end; an early
  close removes them, and a deleted window takes them with it. The claim returns `maintenance_window_id` with the row,
  and the timer worker hands each kind to its handler in `internal/maintenance` ([section 5](#5-queues-and-claims)).
- **`storms`** — a Storm per Route (`started_at`, `calm_since`, `ended_at`, counts); at most one active per Route. Storm
  summaries and the Alert Groups they stand for are delivery rows (4.11).
- **`storm_alert_groups`** (migration 0043, C-28.FR-7) — the Alert Groups a Storm counts, primary key
  `(storm_id, alert_group_id)`: the one that started it and each one that joined it, written by delivery in the same
  statement as the count (`StartStorm`, `JoinStorm`, a data-modifying CTE), so that the rows match
  `storms.alert_group_count`. No column links a Storm to the Alert Groups it counts: `deliveries.held_by_storm_id` is
  per Destination, never set on Urgent Alert Groups and cleared at hand-over, and the Route and creation time of an
  Alert Group do not tell the counted ones from the others. The first publication of a Storm summary reads the Teams
  of these Alert Groups for "Team from the label" and "On-call of the Team from the label". Deleted with its Storm or
  its Alert Group (`ON DELETE CASCADE`); index `storm_alert_groups_alert_group_idx` `(alert_group_id)` serves the
  cascade of the retention of Alert Groups. Storms started before 0043, and Alert Groups that 0.1 replicas count
  during a rolling update, have no row.

### 4.11 Delivery

Serves C-11 – C-16, C-17.FR-4, C-20.FR-6–7, C-23; [ADR-0005](../adr/0005-delivery-as-desired-state-reconciliation.md),
[ADR-0015](../adr/0015-outbound-http-and-ssrf-policy.md).

- **`deliveries`** — the desired state per Alert Group × Destination (or Storm summary × Destination: exactly one of
  `alert_group_id`, `storm_id`), the main delivery table:
  - A Message profile after activation can add a private `_profile` object, version 1, to
    `desired_payload`. The outer fields keep the selected blocks and the existing footer data by
    identity space. The adapter renders Account links only in the selected Service items, using the
    Connection at send time. A change in another space refreshes retry data without editing a post.
    The object contains
    the markup, group number, changes from those fields to the widest viable blocks, subsequent optional
    removals and changed occurrences, and the short forms of protected notices. Unchanged blocks refer to
    the outer fields. Shorter Alert lists retain their original counts and use prefix lengths. No template
    source, original sample, credentials or editor diagnostics are stored there. The number of reductions
    cannot exceed the number of optional occurrences plus the selected rows (at most 20 per Alert list).
    Skip a candidate before adding the envelope only when its minimum native size exceeds the channel
    ceiling. Internal Mention tokens are never measured as displayed characters. Account links can shorten
    the Service text, so count that text in the final per-Connection fit. The ceilings are 16,383
    code points for Mattermost, 4,096 UTF-16 units after HTML for Telegram, Slack's section limits and at
    most 100,000 CommonMark characters for a Bridge. A Bridge request has its own inclusive 4 MiB limit.
    The serialized private data is never part of that request, the visible hash or the public API.
    An absent object denotes an older payload. A checksum over the typed extension and shared blocks detects damage. Reject an unreadable extension. A change confined to the
    private object uses `RefreshDesiredMessage` without incrementing the version or scheduling an edit.
  - *desired state*: `desired_version` (incremented when a re-render changes the visible message), `desired_text`, `desired_payload` (buttons,
    colour, or for an outgoing webhook in template mode the data its request templates read), `desired_hash` (for that
    webhook, the hash of the rendered "update" request with its Secrets and extracted values left out; for a Root
    message of an Alert Group, the hash of its rendering or, after the repair of a stored message a send may have shown
    wrong, its repair hash, salted with `desired_version` — see [section 5](#5-queues-and-claims) — so code that
    compares the stored hash of such a Root message with a rendering's goes through `sameHash` in
    `internal/delivery/render.go`; Storm summaries and outgoing webhooks are never repaired),
    `desired_button_key_id`, `desired_retire` (the next call is the final "no longer updated here" edit),
    `desired_received_at` (the receipt time of the oldest Snapshot whose change the actual message does not show yet —
    null when only Commands or timers changed it; the adapter call observes `muster_delivery_latency_seconds` from it
    and a delivered version clears it), `publication_loud`,
    `late_note`; `entries` (migration 0032, `jsonb`, an array, `deliveries_entries_check`) — the entries that reached the
    Destination of an Alert Group's delivery, appended and never removed, one per Route (`{"kind": "route"}`) or Team
    (`{"kind": "team", "team_id": N}`) with the `severity_condition` it had when it first reached it, so that the
    delivery state says why an Alert Group is in a channel after its level fell or its Team's Alerts resolved, and a
    change of a Route's or a Team's entries finds the deliveries whose entry it took away (C-26.FR-6) — a delivery that
    stays because another entry still names its Destination gets that entry appended; empty for the deliveries made
    before 0.2.0 until their next re-render, which count as reached by their Route's entry, and for Storm summaries;
  - *actual message*: `actual_version`, `actual_hash`, `actual_button_key_id`, `message_id`, `message_url`; for outgoing
    webhooks in template mode `response_values` — the dictionary of values extracted from responses (`.Response`),
    replaced by each "create" and added to by "open thread" — and `thread_opened`, reset by each "create";
  - *Publication*: `publication_started_at` is the marker recorded before the API call (a retry after it publishes
    again and records a possible duplicate; for a Bridge, whose Publications carry an idempotency key, it is kept
    across the retries of one Publication that may have reached the bridge, and the outcome decides the possible
    duplicate: none when the bridge replays the Publication, which then dates `published_at`; one whose final edit
    comes due meanwhile is not withheld but made again carrying it, so that a replay names the Root message to edit),
    `published_at` (set by the call that published the current Root message and cleared with it when the message is
    forgotten for a republication; it, not `message_id`, tells a published Root message — an outgoing webhook in
    template mode may publish with no id to extract; migration 0006), `publications`, `possible_duplicate`,
    `republished_after_delete` (a deleted Root message is republished once);
  - *edit window* (migration 0010, C-22.FR-9): `actual_status` — the status the Root message shows (`firing`,
    `acknowledged`, `snoozed`, `resolved`, or `storm` for a Storm summary), recorded by each delivered Publication and
    edit from the Desired state's status. A null value counts as a change of status, as before migration 0010, after a
    replayed answer or for the line of an attached Alert Group (C-37.FR-10).
    `past_edit_window` is set once a Bridge Root message is past its bridge's edit window, by the first call due
    after the window ended or at once by an edit refused as `gone` with
    `edit_window_closed`. It is cleared with every new Root message, including a republication past the window,
    after a deletion, or after the Destination rejoined the Route. `republication_started_at` records the start of a republication
    past the window before its call. It is kept, as `publication_started_at` is for a first Publication, while
    its answer was lost, so that the next call posts again with the same key whatever the status and dates a replayed
    answer from it; `publication_started_at` cannot carry it, as it stays set once a Root message is published
    (Telegram's copy wait reads it); cleared by the republication's record, by Not delivered, by a deleted Root
    message and by the final edit;
    `superseded_message_ids` (`text[]`, default empty), the ids of the older Root messages that republications past
    the window replaced, which presses and Text commands on them resolve to their delivery through the partial GIN
    index `deliveries_superseded_idx ... WHERE superseded_message_ids <> '{}'`; a lookup repeats
    `superseded_message_ids <> '{}'` beside `superseded_message_ids @> ARRAY[...]`, or the planner cannot use the
    partial index;
  - *Thread*: `thread_state` (`none`, `waiting_for_copy`, `attached`, `unattached`), `thread_anchor_id` (Telegram's
    automatic copy, or a Bridge's last `thread_ref`, from its post or a reply, which the next reply sends) and the
    Telegram `thread_chain_last_id`, and `thread_batch_until`, the open Thread batching window;
  - *state*: `pending` (work to do — also "waiting" while the Destination is Broken: the API shows such a row as
    `waiting_for_broken_destination`, a value derived from `pending` and the Destination's health, never stored),
    `delivered`, `not_delivered` (terminal until the desired state changes; requires the error), `withheld` (never to be
    published: covered by a Storm summary, resolved before publication while the Destination was Broken, or resolved
    while a Maintenance window kept the Alert Group back), `deleted_in_messenger`, `retired`; `withheld_reason`
    (migration 0067, `deliveries_withheld_reason_check`) says why a withheld delivery was never published where the
    API names it: `resolved_in_maintenance`, set by the release of an Alert Group that resolved while kept back on its
    deliveries never published and whose Publication never started (C-34.FR-17), null for every other delivery, a
    Storm's and a Broken Destination's withheld ones included; whatever makes a delivery pending again — a change of
    its Desired state that publishes it after all (`SetDesired`), a rejoin (`RejoinDelivery`) or the record of a
    Publication that raced its withholding (`RecordDelivered`) — clears it;
    `held_by_storm_id` names the Storm whose summary stands for the Alert Group; `held_by_maintenance` (migration
    0066, default false) — a Maintenance window keeps the Alert Group back and a new Publication waits, pending, for
    the release (C-34.FR-11). This includes the first Publication and, past a bridge's edit window, a republication
    that would send a new Root message, for example the line of an attached Alert Group (C-37.FR-7, FR-10).
    A final edit past the window that would require a new Thread reply waits too. Set at the creation of a kept-back
    Alert Group, by a change of the Desired state of an unpublished delivery while it is kept back — the Quiet Publication of a
    Destination that a change of configuration adds to an Alert Group published before included, which the release
    publishes Quietly and for which the dispatcher records no `destination_joined` (C-26.FR-5, FR-6) — and by the
    worker for one it finds kept back, or held, when it would publish it; cleared when the delivery leaves its
    Destination (the final edits,
    which withhold it, and a rejoin) and by the record of a Publication (`RecordDelivered`): a window that starts while
    the first Publication is in flight holds the delivery, and the Root message that Publication makes can still be
    edited, including to show the mark. The Alert Group's own `kept_back` decides; the column keeps the queue. A
    held delivery is no work: the claims, the next due time, the Broken probe, the recovery of a Destination, the
    settling of a resolved Alert Group's first Publication, the Destinations of a Page and the queue depth leave it
    out, as they leave out the deliveries a Storm holds. While held, its `next_attempt_at` is `'infinity'` — set where
    it is held (`EnsureDelivery`, `SetDesired`, `HoldLeased`) and kept by every change that leaves it held (a retry of
    an in-flight Publication, the release of a Storm that held it too) — so it sits behind every due delivery of its
    Destination in the per-Destination pending index, and the reads of a Destination's first pending delivery and its
    queue depth stop before it (`next_attempt_at < 'infinity'`): a window that holds thousands of Alert Groups for
    hours adds no read to a round. Whatever ends the hold makes it due again: the final edits and the record of a
    Publication at their time, and the release at the business clock's now; no delivery that is not held is ever due
    at `'infinity'`. The worker's hold (`HoldLeased`) runs in a transaction of its own and reads `kept_back` again
    under a lock of the Alert Group `FOR SHARE` taken before the delivery's, the dispatcher's order. So the release
    keeps one rule: in the dispatcher's transaction, after the Alert Group's lock and the membership locks and the
    Route's Storm `Enqueue` takes, one statement (`ReleaseMaintenance`) locks every delivery of the Alert Group in
    Destination order, clears `held_by_maintenance` and makes each held one due at the business clock's now, before
    `Enqueue` locks any delivery. A worker's hold then either committed before that statement, which clears it, or
    waits for the release and reads `kept_back` false; and a held delivery that a change of the Route's or a Team's
    Destinations created from a `kept_back` read before the release committed commits before that statement, as that
    change holds the membership lock the release waits for. The same statement settles the release (C-34.FR-17,
    FR-18): an Alert Group that resolved while kept back has its deliveries never published and never started
    `withheld` with `withheld_reason` `resolved_in_maintenance`; one never published and open has its deliveries never
    published and whose Publication never started made its first Publication, Loud as its `maintenance_ended`,
    starting the Escalation chains (no `published_by_configuration`), held by the Route's active Storm unless it is
    Urgent, and marked with `published_after_maintenance_at` (migration 0067): the `ends_at` of the window whose end,
    early close or deletion released it, or `'-infinity'` when no window's end released it (a change that lets Urgent
    Alert Groups through, which leaves the window running, a rise to Urgent, a joined Team or Integration, a move), so
    that the mark names no time; a Publication in flight when the window started keeps its loudness and gets no mark,
    as its Root message may already be posted. The worker adds the mark to every call of such a delivery, its
    Publication and its edits, from the leased row, so that it costs no read of a rendering; its `'-infinity'` is read
    with its infinity modifier, never into a Go `time.Time`. A rejoin (`RejoinDelivery`) that publishes the delivery
    afresh clears the mark, which belonged to the Root message it retired. The same statement gives each held delivery,
    and each it publishes, the receipt of the Snapshot behind the release as `desired_received_at` — null for a
    window's moment, a timer or a person's change — in place of the receipt of the Snapshot that last changed it while
    held, so that `muster_delivery_latency_seconds` never counts the window (NFR-2);
  - *retry and lease*: `attempts` and `first_failed_at` (the attempt and time budgets of `delivery.transient_budget`),
    `next_attempt_at` (`'infinity'` while a Maintenance window holds the delivery), `lease_owner`, `lease_until`,
    `last_error_class`, `last_error` (masked, untrusted);
    `configuration_only` (migration 0038, default false) — the pending work is only an edit of the published Root
    message that a change of configuration made (a re-render of the open Root messages, the evaluation of the Teams, a
    raised Minimum severity, the re-render after a key rotation): set by a change of the Desired state of a delivered
    row with a Root message and no final edit due, kept by one on a pending row that has it, and cleared by every
    other change of the Desired state, a final edit, a republication and a rejoin, so that a Publication, a final edit
    and a change of Alerts or a Command keep their place; `published_by_configuration` (migration 0047, default false)
    — a change of configuration released the delivery from its Storm (`ReleaseHeld` of a raised Minimum severity), so
    its Publication, when it is the Alert Group's first, starts no Escalation chain (C-32.FR-5, ADR-0018); every other
    first Publication, after a Storm, a restart or a join, starts them.
  The claim index `deliveries_due_v3_idx` `(org_id, urgent DESC, configuration_only, next_attempt_at) WHERE state =
  'pending' AND NOT held_by_maintenance` (migration 0066, which replaced `deliveries_due_v2_idx` of 0038 without the
  hold, itself in place of `deliveries_due_idx` without `configuration_only`) serves the four claims of due deliveries,
  one per urgency and mark, each a range read in `next_attempt_at` order, and leaves out the deliveries a Maintenance
  window holds, so that a window holding many Alert Groups costs the claims nothing; each claim repeats `NOT
  held_by_maintenance`, a constant condition, which custom and generic plans both match. Migration 0066 builds it in a
  transaction of its own under a `lock_timeout` of 5 seconds and a `statement_timeout` of 5 minutes, and its down
  migration makes the held deliveries, due at `'infinity'`, due again at their last change; the per-
  Destination pending index gives queue depth and the oldest waiting delivery for the Broken probe, each read up to
  `'infinity'`, short of the deliveries a Maintenance window holds;
  `deliveries_alert_group_pending_idx` `(org_id, alert_group_id) WHERE state = 'pending' AND alert_group_id IS NOT
  NULL` (migration 0054) gives the walks of a change of configuration the resolved Alert Groups whose final edit
  waits, by Alert Group after the cursor, without reading `deliveries_alert_group_key`, which keeps every delivery ever
  made, from the cursor (`ListOpenGroups…After`, `ListEvaluatedGroupsAfter`); `deliveries_retention_idx`
  `(org_id, updated_at) WHERE state <> 'pending' AND alert_group_id IS NOT NULL` (migration 0055) gives the retention
  of deliveries those last changed before its cutoff, almost all of which it deletes (§6); `message_id` and
  `thread_anchor_id` indexes resolve incoming Telegram updates and button presses to their delivery;
  `actual_button_key_id` answers "does an open Root message still depend on this key" on the Keyring page;
  `deliveries_superseded_idx` finds the delivery of an older Bridge Root message.
  `superseded_button_key_ids` (`text[]`, default empty; migration 0011) records, for each older Root message that a
  republication past the edit window replaced and that carried buttons, the key that signed those buttons, appended by
  the republication's record, one element per such message. Those buttons still work (C-22.FR-9), so the Keyring
  counts these keys beside `actual_button_key_id`: an open Alert Group's older Root message keeps its key needed until
  the Alert Group resolves (C-20.FR-6). The Keyring page counts them by unnesting the array; the check whether a key
  is still in use, after an outcome replaced it, looks them up through the partial GIN index
  `deliveries_superseded_keys_idx ... WHERE superseded_button_key_ids <> '{}'` and so repeats
  `superseded_button_key_ids <> '{}'` beside `@>`, as for `superseded_message_ids`.
- **`thread_replies.event_data`** (0093) — nullable private JSON object keyed by the decimal event number.
  Each versioned value belongs to this Organization and Alert Group. The dispatcher binds an Alert by
  `alert_id` and `episode` with the Integration identity, original labels, annotations, times and source
  needed to render it. The queue combines these values atomically with `event_seqs`. That array remains
  authoritative across mixed writers. The preceding reader still sees its own fingerprint list.
  Version 0.2.5 stores no reply body. Prefer a saved body when present in a document. Recover details
  of a previous event only with unique, unchanged evidence at its time and within
  `retention.alert_details`. Missing, expired or ambiguous details leave a safe notice.
  A built-in Ack Timeout keeps its title and a reference to the optional shared input. A Page by
  Mention carries its Destination's display values separately from the delivery targets. A draft
  selects the public Timeline entry ID. The event numbers never leave the internal reader.
  The same limit applies to captured details while a pending reply outlives normal retention.
  After activation, the reserved nonnumeric key `_profile` can hold a version 1 rendered reply and
  its private reductions after the first attempt under lease. It is reusable only for the same Organization,
  group, Destination and revision, channel, event, ordered event numbers and Page Mention mode, within
  detail retention. The worker resolves current Mention targets again. The numeric values remain untouched
  for older readers and the event preview selects only its own numeric key. No copy of the shared
  Ack Timeout input is included.
  Dropping the columns preserves the queue, its leases, delivery order and previous columns.
- **`timeline_entries.thread_notice`** (0093) — nullable private JSON on the partitioned parent.
  An Ack Timeout with a queued messenger recipient can use one of two bounded inputs of up to
  1000 Alerts. A configured template requires full template data. Otherwise enabled Links need
  only the group values, ordered Alert identities and labels, times, status, generator URLs and
  Runbook and Dashboard addresses. Other annotations are omitted. Without either need this column
  stays null. The dispatcher stores at most one input after identifying all recipients in this transaction.
  Its replies reference it by Organization, Alert Group and event number. Only the specific notice
  read fetches it. Ordinary Timeline reads, exports, logs and webhook bodies omit it. Existing and
  future partitions follow Timeline retention. There is no extra retention task.
- **`thread_replies`** — follow-ups under a Root message. A `collecting` row is the open batch of new Alerts (at most
  one per delivery), due at the end of the Thread batching window; other replies (notices, Reminders, Takeovers,
  Reopens, Snooze ended, resolution by the system, the release of a disabled or deleted Owner) are `pending` at once. `event_seqs` lists the lifecycle events a
  reply carries; Reminders keep `message_id` and `button_key_id` so that a press on "Still on it" or "Unack" can be
  checked against its message; the partial index `thread_replies_reminder_message_idx` `(destination_id, message_id)
  WHERE event = 'reminder' AND message_id IS NOT NULL` (migration 0011) finds a sent Reminder by the message id of a
  Bridge press, before its data is verified. Replies that came due while the Destination was Broken become `dropped` (C-11.FR-19).
  Within one delivery, replies are sent in `id` order (head-of-line, as below); `thread_replies_pending_idx`
  `(delivery_id, id) WHERE state = 'pending'` (migration 0004) answers "an earlier reply of this delivery is pending"
  for every candidate of a claim, so that a backlog of replies does not make each claim scan all pending ones.
  Migration 0049 adds the replies of Pages by Mention (C-32.FR-9): the event `paged` and the Mention `paged`
  (`thread_replies_event_v2_check` and `thread_replies_mentions_v2_check`, replacing the inline CHECKs of 0001 in three
  transactions), `page_id`, the Page (`ON DELETE CASCADE`, `thread_replies_page_idx`;
  `thread_replies_page_id_fkey`, added `NOT VALID` and validated with those CHECKs), `paged_user_ids`, the people
  of the Page with an Account link in the Destination's Identity space whom the reply mentions, decided when it is
  queued — once it is `sent`, without those its line of Mentions left out for length through a bridge (C-12.FR-11)
  and those it named by the plain name there for want of a marker (C-22.FR-16), whom it did not reach (C-32.FR-10) —
  and `page_source`, `route` or `team`, whether the Destination is one of the
  Route or of a Team of the chain, which its text names ("Chain of the Route …"). A reply of a Page is `pending` at
  once, never batched. A reply of a Page does not wait for a Broken Destination to recover: one queued while it is
  Broken is inserted `dropped`, and one still to be sent when it became Broken is made `dropped` by the round of the
  delivery worker that follows, which settles its Page (C-32.FR-10); that drop skips a reply whose lease still runs
  and rows another transaction holds (`FOR UPDATE SKIP LOCKED`), and locks no delivery. Migration 0052 adds
  `thread_replies_page_pending_idx` `(org_id, id) WHERE page_id IS NOT NULL AND state IN ('collecting', 'pending')`
  for that drop, run every round: it reads only the Page replies still to be sent, not every Page reply ever sent nor
  every pending reply that is not a Page. Migration 0067 adds the event `maintenance_ended`
  (`thread_replies_event_v3_check` in place of `thread_replies_event_v2_check`, in the three transactions of 0049):
  the one reply of the release of a firing Alert Group, published before a Maintenance window kept it back, that
  nobody owns, in each Destination where it has a Root message (C-34.FR-19); its down migration deletes those
  replies first. Migration 0070 adds `attached` and `detached` (`thread_replies_event_v4_check` in place of
  `thread_replies_event_v3_check`, in the same three transactions), the two lifecycle events of Attach and Detach with
  a Thread reply (C-37.FR-10, FR-15).
- **`webhook_reach`** (migration 0073) — the ids of the Organization, Alert Group and Destination, with primary
  key `(alert_group_id, org_id, destination_id)`. The statement trigger `webhook_events_keep_reach` records
  each pair for a surviving Alert Group when retention deletes an event other than `escalation_webhook`.
  No event body is kept here. The queue and these pairs together tell which webhooks have received lifecycle
  events, even when a Maintenance window delays the first Root message in mode `both`. Deleting the Alert Group
  or Destination deletes the pair. No event removed before the migration can supply a missing pair.
  Since migration 0074, `active` defaults to true. Removing the last entry for a webhook makes the pair inactive.
  The queued events can still finish, but neither the queue nor its cleanup can add that webhook again.
  A new entry that reaches the Alert Group makes the pair active. Removing a webhook in mode `template`
  also ends any earlier subscription to events. A new Team entry whose condition does not match cannot
  revoke an existing subscription. Migration 0076 adds `open_group_updates.webhook_reach_checked`, true for
  a Team save that checked the conditions itself. It defaults to false so a worker can check a pending change
  from an older replica.
  Migration 0077 adds `team_destinations.webhook_reach_checked`. A worker reads the flag of the current Team
  entry under the membership lock, falling back to the queued check for pre-existing entries (null).
  A new entry defaults to false. The trigger `team_webhook_condition` resets it to false when the condition
  changes. A save that checks the condition sets it to true in the same transaction. Even when a save reuses
  an existing update or a lease expires, the worker sees whether the current condition was checked.
  Since migration 0078 the trigger `team_webhook_reach` checks the condition for new and changed entries and
  marks the check on the entry, including for writes by an earlier replica. It records the eligible open Alert
  Groups during the save, before a later fall in Severity. Deleting the last entry ends the subscription for
  resolved Alert Groups too.
  Migration 0079 handles an earlier replica queuing a rise to critical after a webhook was added back with
  that condition. The trigger `webhook_events_legacy_rise` reactivates an inactive pair only on a new rise
  event and a matching critical entry. Retention and a retry of an existing event cannot do so.
  On a change of a Route entry, the deferred trigger `route_webhook_reach` (migration 0080) checks existing
  pairs at commit even for an earlier replica. It respects a remaining Team entry, deactivates a pair on the
  last removal and reactivates it on a matching addition or condition change for an open Alert Group.
  With migration 0081, `route_team_webhook_membership` checks existing pairs when delivery to Teams changes.
  Turning it off retains a pair still named by a Route entry. Turning it on restores pairs for matching
  Team entries on open Alert Groups. On a join, `joined_team_webhook_membership` checks only that Team.
- **`webhook_events`** — the events-mode queue of outgoing webhooks: one row per lifecycle event and Destination, with
  `sequence` (the Alert Group's `event_seq`: it grows with every lifecycle event, may have gaps on one Destination and
  does not start at 1 for a Destination added to the Route later), `webhook_id` (unique, kept across retries), `notify`,
  `occurred_at` and the version 1 `body` rendered when the event was queued, so it carries the state at that moment;
  `received_at` (migration 0005) is the receipt time of the Stored Snapshot behind the change, null for Commands and
  timers, from which the call that delivers the event observes `muster_delivery_latency_seconds`.
  `UNIQUE (destination_id, alert_group_id, sequence)`; only the head event of an Alert Group and Destination is
  attempted, the next waits until it is `delivered` or `not_delivered` (at least once, in order, never collapsed). Not
  subject to Storms and never dropped while the Destination is Broken, with no age limit. The `CHECK` of `event` lists
  every lifecycle event; migration 0024 replaced the one of `0001` by `webhook_events_event_v2_check` with
  `team_joined` and `unknown_team_value`, migration 0032 replaced it by `webhook_events_event_v3_check` with
  `destination_joined`, migration 0034 by `webhook_events_event_v4_check` with the five events of the kind
  `escalation`, migration 0065 by `webhook_events_event_v5_check` with `maintenance_started` and
  `maintenance_ended`, and migration 0070 by `webhook_events_event_v6_check` with the five events of Attach and Detach,
  each in the three transactions of the Timeline's.
- **`delivery_events`** (partitioned by month on `occurred_at`) — what happened while delivering: Publication, possible
  duplicate, Not delivered with its error class and error, delivered late, deleted in the messenger, republished, Thread
  not attached, rejected markup, Broken and recovered, Storm summary, final edit, republished past the edit window
  (`republished_past_edit_window`, migration 0010) — with loudness and Mentions as in the Loud/Quiet table of delivery
  events. Written only by delivery, never into Alert Group tables; merged into the Timeline by
  `(org_id, alert_group_id, occurred_at, id)`. The `kind` CHECK is widened on the partitioned parent: migration 0010
  adds `delivery_events_kind_v2_check` `NOT VALID`, which adds it to every partition, validates it in a second
  transaction, which recurses to every partition on PostgreSQL 14 and 17 alike, and drops the old
  `delivery_events_kind_check` in a third, each under the migration's `lock_timeout`. The `mentions` CHECK takes
  `storm_started` from migration 0043, the Mention of the first publication of a Storm summary (C-28.FR-7), in the same
  three steps (`delivery_events_mentions_v2_check`); its down migration turns `storm_started` back into
  `new_alert_group`, which an L1 summary carried, and restores `delivery_events_mentions_check`. Migration 0048 widens
  the `kind` CHECK in the same three steps (`delivery_events_kind_v3_check`) with the events of undelivered Mentions
  (C-28.FR-3): `mention_not_delivered`, recorded after a delivered Loud message for each person whom a Mention entry
  named and the message did not mention as their messenger mentions them, and `mention_delivered`, recorded only for
  a person and entry whose latest such event on the Destination is `mention_not_delivered`, which closes that
  warning. Both are Quiet, without Mentions; their `detail` holds the person (`user_id`), the entry (`entry_id`,
  `position` and `target`, the target in the API's form, which identifies the entry across saves of the Destination,
  which write its entries again), the Loud event (`event`) and, for `mention_not_delivered`, the `reason`
  (`no_account_link`, `bridge_cannot_mention_people` or `message_too_long`, a free value that no CHECK constrains). A
  group, a Team mention or everyone in the chat that an entry named and a bridge's line of Mentions left out for length
  (C-12.FR-11, #626) is recorded the same way, keyed by `mention` (`{"kind": "group" | "everyone", "name": …}`) in
  place of `user_id`; one of a template's token names no entry, so its `detail` has only `mention` and `reason`, and it
  is written only about an Alert Group and never warns. The Team mention or everyone that a Page's Thread reply left
  out (#690) names no entry either: its `detail` has `mention`, `reason` and the Page in place of the entry, `page`
  (`{"step": …, "chain_name": …}`, the step and the name of the chain when its run started), and it never warns. The
  Timeline lists `mention_not_delivered` and never `mention_delivered`. The warnings of a Destination are computed
  from them, never stored, on the partial index `delivery_events_mentions_idx` `(org_id, destination_id, kind,
  occurred_at DESC) WHERE kind IN ('mention_not_delivered', 'mention_delivered')`: created on the parent alone,
  invalid, which every partition created later gets too, then built on each existing partition, oldest first, and
  attached, in a fourth transaction, so that writes of the current month wait only while its partition is scanned; a partition whose `DETACH … CONCURRENTLY`
  retention left unfinished (`pg_inherits.inhdetachpending`) is skipped, since it takes no attached index, and the
  parent's index is valid without it. Its down migration deletes the rows of both
  kinds, drops the index and restores `delivery_events_kind_v2_check`.
- **`telegram_post_copies`** — the Telegram Thread mapping buffer: the automatic copy of a channel post in the
  discussion group, keyed by `(connection_id, channel_chat_id, channel_message_id)`, written by whichever replica sees
  the update (the Leader's poller or the webhook) — before or after the send call returns — and learned from the copy or
  from the first comment under the post. Accept the first copy in the configured discussion group.
  A matching copy replaces a buffered entry for a different group. Pruned after a day.
- Migration 0094 stores the original numeric channel in `deliveries.telegram_channel_chat_id`.
  A Telegram message number is local to that chat. The anchor and chain in a delivery and the number
  of a sent Thread reply each have a separate `telegram_discussion_chat_id`. Changing the Destination
  invalidates the old addresses at read time, with no delivery locks in a save. Preserve the post and reply
  history. A new channel never inherits another channel's message number. An unmatched attempt ends
  Not delivered and does not break the Destination. A changed discussion waits for its own matching copy.
  The nullable columns support earlier writers. There is no bulk backfill. Without a recorded binding,
  an unchanged Destination at version one can prove the original address. A numeric permalink containing
  the exact post number independently identifies the channel, never its discussion. Neither a username
  nor a timestamp proves which committed setting the sender could read.

  `deliveries.telegram_thread_revision` starts at zero. The new writer advances the revision when
  it sets the copy or chain with a verified discussion. A trigger invalidates a binding on a write
  by an older replica, including a write of the same number. A missing discussion at a nonzero
  revision is unverified even at Destination version one. New Root edits and reconciliation preserve
  a binding when they keep the same Thread. Clearing a post resets the bindings and revision too.
  Delivery records a Telegram health result only against the Connection, channel and discussion of
  that attempt. A save never locks those deliveries.
- **`bridge_events_seen`** (migration 0011, C-22.FR-11) — the ids of the Bridge events a Connection handled, keyed by
  `(org_id, connection_id, event_id)` (`event_id` checked as 1 to 200 printable ASCII characters), with `seen_at` on
  the business clock. An event is claimed in a transaction that takes the claim's advisory lock (section 5) and looks
  its id up here; an id found is acknowledged without handling; otherwise the event is handled — its Command runs
  through the dispatcher in its own transaction — and its id inserted before the claim commits, so an event whose
  handling fails is not recorded and comes again. A short-lived table: `short_lived_pruning` deletes a row
  `bridge.event_dedup_window` after `seen_at` (index `(org_id, seen_at)`), so an id stays handled at least that long.
  Its foreign key to `connections` takes `FOR KEY SHARE`, which a save of the Connection (`FOR NO KEY UPDATE`) does not
  wait for. Written by `internal/connections`, whose table it is, like the cursor.
- **`telegram_chat_holds`** (migration 0084, C-14.FR-7 and C-43.FR-11). A 429 holds its chat until
  `held_until` on the business clock across all replicas and Destinations of a Connection, private chats included.
  Date the answer on both clocks at receipt, before waiting on database locks. Serialize writes on the
  Connection bucket. Keep each receipt under its Organization, Connection, chat and `limited_at`.
  Simultaneous answers of one chat share the longer deadline. Each chat observes its own longest hold.
  A pair of distinct chats within 60 real seconds also holds the Connection until the later answer's
  deadline, the longer deadline on a tie, whichever commits first. Search by Connection and receipt time
  with `telegram_chat_holds_window`. Prune each receipt after its hold and after the real-clock window
  plus one delivery lease, so that an answer delayed in settlement can still find its pair.
- **`rate_limit_buckets`** — token buckets of the limiters per Destination and per Connection, shared by all replicas
  so that two replicas do not double a messenger's rate; the interactive path takes its token from the same bucket,
  ahead of waiting deliveries. Limiter settings themselves are columns of `destinations` and `connections`.
- **`request_log`** (migration 0013, C-23) — the Request log: one row per HTTP request Muster sent for a Connection or
  an outgoing webhook Destination, each attempt a row of its own, and one per request that reached a Connection's
  callbacks (a Mattermost `press`, a Telegram `update` in the webhook mode, a Bridge `push`, a Slack `interactive`),
  refused ones included, with its answer, and one per envelope that reached a Slack Connection over its Socket Mode
  connection (from S-101). Columns: `public_id` (`RQ`), `at` on the business clock, `direction` (`outbound`, `inbound`),
  `operation` as its protocol names it (1 to 64 characters), `check_kind` (`connection_check`, `draft_check`,
  `destination_check`, `test` or `probe`) and `check_run` (a `CR` id that the requests of one run of a check or a test
  share, which its result names), both null for any other request, `method`, `url` as errors show it — for an inbound
  request its path and query as received —, the request's `request_headers` (a `jsonb` object of string arrays) and
  `request_body`, the answer's `status` (100 to 999), `response_headers` and `response_body` — all three null for a
  request that got no answer, and an answer with a status has the other two (`request_log_answer_check`) — each body's
  size (`*_body_bytes`: the length in bytes of the body the outbound package hands over — after Secrets are masked,
  before the masking of signed action ids and tokens, the replacement of invalid bytes and the cut; for an answer
  larger than the client reads, of the bytes read) and whether its text was cut (`*_truncated`), `latency_ms` on the
  real clock, `via` (`direct`, `proxy`), `attempt`, and for a failed attempt `error_class` (the outcomes of the outbound
  package), `error_code` (a check code, only without an answer: `request_log_code_without_answer_check`) and the masked
  `error`. An inbound record has the path `direct`, the attempt 1, no error and Muster's answer as its status; a body
  the callback did not read whole, or larger than 256 KiB, is stored empty, marked cut, with its size. The record of an
  envelope of Slack's Socket Mode (C-24.FR-14) is inbound, with the envelope's `type` as its operation, the method
  `WEBSOCKET` — a frame has no HTTP method — the socket's address without its query as its URL, no request headers, the
  envelope as its request body, and Muster's confirmation `{"envelope_id": …}` as the answer's body without a status or
  headers: only an inbound record may have an answer body without a status (`request_log_answer_check`, migration 0019);
  its `via` is that of the Connection. Nothing secret is stored: the outbound package masks the Secrets of the client
  and of the request and the values of `outbound.MaskedHeaders` before the record leaves it, `requestlog.Inbound` the
  values of `outbound.MaskedHeaders` of an inbound request and its answer, and `internal/requestlog` masks signed action
  ids, `/start` tokens and the token of an `account_link` event, cuts each body to `request_log.body_max` at a
  character boundary and replaces bytes that are not UTF-8 and NUL; headers, bodies and the error are untrusted text.
  The caller of a callback chooses its URL and headers, up to the 1 MiB net/http takes, so a record also keeps at most
  `request_log.body_max` bytes of a URL and 64 KiB of the names and values of each set of headers (the bound of the
  outbound package on an answer's header), counted after the masking so that no part of a secret survives a cut: the
  URL, or the header name or value that crosses its bound in the order of the names, is cut at a character boundary
  and ends with `…`, and the headers after it are left out.
  The owner of a record is its `connection_id`, else its `destination_id` (an outgoing webhook), else nobody (the checks
  before saving of new Connections, read by their `check_run`); a delivery request of a Connection also names its
  messenger Destination in `destination_id`, and a request about an Alert Group its `alert_group_id`, which has no
  foreign key and is kept by the single writer: records go long before their Alert Group. The foreign keys to
  `connections` and `destinations` cascade on a hard deletion and take `FOR KEY SHARE`, which a save of the Connection
  or Destination (`FOR NO KEY UPDATE`) does not wait for. Indexes: `request_log_connection_idx (org_id, connection_id,
  at DESC, id DESC) WHERE connection_id IS NOT NULL` and `request_log_destination_idx (org_id, destination_id, at DESC,
  id DESC) WHERE destination_id IS NOT NULL` for the lists and the count bound — an outgoing webhook's own records and
  the records of a Connection that name a messenger Destination — `request_log_unowned_idx (org_id, at DESC, id DESC)
  WHERE connection_id IS NULL AND destination_id IS NULL` for the count bound of the records without an owner, and
  `request_log_at_idx (org_id, at)` for the age bound. Every list reads at most the newest `request_log.max_records` of
  an owner, chosen once in a materialized CTE, so its other filters scan no more than that; a messenger Destination's
  view is its Connection's bounded set filtered by `destination_id`, and a `check_run` beside an owner is one more
  filter on that set. A list by `check_run` alone — the records of a Connection that is not deleted and those without an
  owner, which `connections:read` reads — finds the run's few rows through `request_log_at_idx` and `check_run`, and
  holds each to its owner's count bound by counting at most `request_log.max_records` newer records of that owner, as
  the read of one record does; there is no index on `check_run`, since the table is bounded per owner and a run is read
  once per check panel (a partial index `(org_id, check_run) WHERE check_run IS NOT NULL` is the expand-only answer
  should a plan show a large scan). Not partitioned: its size is bounded per owner, so it is short-lived state removed
  by batched deletes (section 6); time partitions would not spare the deletes the count bound needs, and ADR-0006 keeps
  partitions for tables whose size grows with their retention period. Written by `internal/requestlog` only, one
  `INSERT` per attempt after its outcome, per inbound request after its answer was sent and per envelope after its
  confirmation was sent, on the main pool outside any transaction of the caller, under its own 2-second timeout; a
  write that fails is dropped, logged (`request_log_write_failed`) and counted, and never fails the request it
  records.
  - *Notes (write volume)*: one row per request — each Publication, edit and Thread reply, answer, check, non-empty poll
    and callback request — typically a few thousand to a few tens of thousands a day per installation. Outbound rows
    are at most the sum of the limiters at a peak (a Mattermost Connection 5 requests per second, a Telegram Connection
    15, a Bridge Connection 10, an outgoing webhook 5). Inbound rows are one per request to a known Connection's
    callback, refused ones included, which no limiter bounds: whoever knows a callback address can send them, each
    costing a lookup of the Connection and one `INSERT` on the main pool. Each row holds at most two bodies and a URL of
    `request_log.body_max` and two sets of headers of 64 KiB. The table holds at most `request_log.max_records` rows
    per owner plus what arrived since the last pruning, which runs every minute.

### 4.12 Link rules and Lookup tables

Serves C-12.FR-9.

- **`lookup_tables`** and **`lookup_table_entries`** — a table with ordered `column_names` and one row per key whose
  `cells` (`jsonb`) map every column to its value; `lookup "<table>" <key> "<column>"` reads one cell by primary key.
  The application checks that `cells` has exactly the table's columns (`422` otherwise).
- **`link_rules`** and **`link_rule_matchers`** — name, scope (`alert_group` or `label_value` with its label), URL
  template, and Matchers like a Route's; `builtin` marks the "Explore" rule, at most one per Organization, which cannot
  be deleted.
- A creation, change or deletion of a Lookup table or a Link rule inserts a row `organization_links` of
  `open_group_updates` without a scope in the same transaction, unless one of the Organization is still unclaimed
  (migration 0039, [section 5](#5-queues-and-claims)): its run re-renders every open Root message, whose links it may
  change.

### 4.13 Audit log

Serves C-03.FR-14–15, C-04.FR-6, C-10.FR-12, C-18.FR-9, C-20.FR-8.

**`audit_log`** (partitioned by month on `at`) — every configuration change with a before/after `diff` (Secrets appear
only as `secret_changed`), security events and every command of people and automation: actor (`user`, `service_account`,
`system`, `bootstrap`, or `cli` with the `--actor` name), the token used (`api_token_id`, `token_name`), the Transport
(`ui`, `api`, `mattermost`, `telegram`, `bridge`, `slack`, `gateway`, `cli`, `system`), a stable `action`
(`<resource>.<verb>`, checked by pattern), the resource and `details`. Users are referenced by id and shown by their
current name, so pseudonymization never rewrites a row. Migration 0011 adds `bridge` to the Transport CHECKs of
`audit_log` and `timeline_entries`: each new CHECK (`..._transport_v2_check`) is added to the partitioned parent `NOT
VALID`, which adds it to every partition, validated in a second transaction, which recurses to every partition on
PostgreSQL 14 and 17 alike, and the old one is dropped in a third. Its down migration never deletes or rewrites a row
with the Transport `bridge` — the Audit log is append-only and the Timeline is history: it restores the old CHECKs `NOT
VALID`, which hold every new row, and validates them only when no such row exists. Migration 0018 adds `slack` the same
way, `..._transport_v3_check` replacing `..._transport_v2_check`; its down migration keeps the rows with the Transport
`slack`, as 0011's keeps those with `bridge`, and restores the `_v2` CHECKs under their names, which 0011's own down
migration drops. Migration 0034 adds `gateway`, the Transport of an Acknowledge through a Notification gateway
(C-30.FR-6), as `..._transport_v4_check`, the same way; its down migration keeps the rows with the Transport `gateway`.

**Append-only** is enforced by triggers, not by privileges: a `BEFORE UPDATE OR DELETE` row trigger and a
`BEFORE TRUNCATE` statement trigger raise `insufficient_privilege`. Row triggers on a partitioned table are cloned to
every partition, also to partitions created later (verified). Retention drops whole partitions, which fires no row
trigger. A revoke-based approach was not chosen because Muster usually connects as the owner of its tables, and owners
bypass revokes; installations that run with a separate, non-owner role may revoke `UPDATE`, `DELETE` and `TRUNCATE`
on top. `recorded_at` defaults to the database clock as tamper evidence next to `at`.

### 4.14 `encrypted_values` view

Serves C-20.FR-6–7, C-02.FR-14; [ADR-0011](../adr/0011-application-level-secret-encryption.md).

A `UNION ALL` of every encrypted field — `field`, `org_id`, `row_key`, `key_id` — over `organizations`, `oidc_settings`,
`oidc_auth_requests`, `users`, `user_totp`, `connections`, `destinations` and `destination_secrets`.
`muster secrets rotate-key` re-encrypts what it lists (the key canary separately, in the same transaction); the Keyring
page and `muster doctor` group it by `key_id` to say whether an older key is still needed (together with
`deliveries.actual_button_key_id` and `deliveries.superseded_button_key_ids` of open Alert Groups). A test asserts that every `*_ciphertext` column of the schema
appears in the view, so a new secret field cannot be forgotten by rotation.

### 4.15 Teams

Serves C-25 (from 0.2.0, migration 0022); [ADR-0018](../adr/0018-on-call-model-teams-schedules-and-escalation-chains.md).

- **`teams`** — a name, unique ignoring case among the Teams that are not deleted (`teams_name_key` on
  `(org_id, lower(name)) WHERE deleted_at IS NULL`), a slug, the value of the Team label (`team.slug_format`:
  `CHECK (slug ~ '^[a-z0-9][a-z0-9._-]{0,62}$')`, unique among the Teams that are not deleted through `teams_slug_key`),
  a description and the Team's own Working hours: `working_days`, `working_start`, `working_end` and
  `working_time_zone` are set exactly when `own_working_hours` (`teams_working_hours_check`), and
  `working_end > working_start` (P-63). A Team without them follows the Organization's. Deletion is soft, because the
  Alert Groups that had the Team keep its name (C-25.FR-10): `deleted_at` is set, the Working hours are cleared, the
  people leave and the name and slug are free at once. A Team that has Schedules is not deleted (`team_in_use`, P-64):
  the deletion reads them under the lock `FOR NO KEY UPDATE` of the Team that every change of its Schedules takes
  first. The deletion clears `owning_team_id` on the Destinations, then
  the Routes, that the Team owned, raising their `version` as their own saves do and recording each in the Audit log
  by the system, with the queries of `internal/teams` — the package stays a leaf of the import graph; a save that names
  an owner reads the Team `FOR SHARE` before it locks its own row, the order the deletion takes.
- **`team_matchers`** (migration 0024, C-25.FR-1, FR-5) — the Team matchers of each Team in their order (`position`),
  in the syntax of Route Matchers; a save replaces them as a whole and the deletion of the Team removes them. Each is
  enough on its own: an Alert that any one picks belongs to the Team.
- Creating a Team, and saving one with a changed slug or changed Team matchers, inserts in the transaction of the save a
  row `team_evaluation` of `open_group_updates` with the Team in `team_id` ([section 5](#5-queues-and-claims)); a save
  of the name, the description, the Working hours or the people inserts no row `team_evaluation`. A save with a changed
  name inserts a row `team_name` with the Team in `team_id` (migration 0031), which re-renders the Root messages of the
  open Alert Groups that have the Team, whose field Teams shows its name (C-29.FR-1).
- **`team_destinations`** (migration 0032, C-26.FR-1) — the Destinations of each Team, primary key
  `(team_id, destination_id)`, each with its `severity_condition` (`any` by default, `critical` or `below_critical`)
  and `added_at`; a save of the Team's `destination_entries` replaces them, keeping the rows it keeps. The index
  `team_destinations_destination_idx` on `(org_id, destination_id)` lists the Teams that name a Destination. The
  dispatcher and delivery read them for the Teams of an Alert Group (`alert_group_teams`) on a Route with
  `deliver_to_teams`, under the Team's membership lock (`db.TeamMembershipLockClass`, `0x6d75_0009`, keyed by `hashint8`
  of the Team, taken shared), which a save that changes them, the deletion of the Team and the deletion of a
  Destination take exclusively. A save that changes them inserts one row `team_destinations` of `open_group_updates`
  per Destination whose entry it added or changed, with the Team and that Destination, or one with the Team alone when
  it only removed entries ([section 5](#5-queues-and-claims)); the deletion of a Team deletes its rows under the lock,
  which it takes last in its transaction, after releasing the Destinations and Routes it owned, and inserts the row of
  the Team alone; the deletion of a Destination deletes the rows that name it.
- **`team_mentions`** (migration 0042, C-25.FR-8) — the Team mention of each Team for a Connection whose messenger can
  mention a group, primary key `(team_id, connection_id)`: `group_name`, the name of a Mattermost group, the handle of
  a Slack user group or a group name of a bridge, 1 to 64 characters, and for a Slack Connection only
  `slack_usergroup_id`, the user group's id (`S…`), which `internal/teams` requires there and refuses elsewhere, and
  `created_at`. A save of the Team's `team_mentions` replaces them as a whole, after checking each against what its
  Connection can mention now — a Mattermost Connection always, a Slack one whose `slack_usergroups_read` is true, a
  Bridge whose stored `bridge_info` declares `group_mentions`, a Telegram one never — and it is in the Team's Audit log
  diff. A Connection that later loses the ability keeps the row, which reads unavailable and mentions nobody. Teams
  and Connections are deleted softly, so no foreign key cascades: the deletion of a Team deletes its rows, and the
  deletion of a Connection deletes those of the Connection through the index `team_mentions_connection_idx` on
  `(org_id, connection_id)`, recording each in the Audit log of its Team and giving each such Team a new `version`.
  Every path that locks both takes a Team before a Connection: the deletion of a Connection locks the Teams of its
  Team mentions `FOR NO KEY UPDATE`, in id order, before the Connection's row, and reads, deletes and records their
  Team mentions under those locks; a save of a Team locks the Team's row and then takes the Connections of its Team
  mentions `FOR SHARE`; a save of a Destination takes its owning Team and then its Connection `FOR SHARE`. The set of
  Teams the deletion locks is read before it holds the Connection, so a save of another Team may still give the
  Connection that Team's first Team mention meanwhile; once it holds the Connection no save can, and it reads the
  Teams with a Team mention for it again, and works on those alone: one it did not lock rolls the deletion back, and the
  deletion runs again with it, up to three times, after which it is refused with `409` `team_mentions_changed`
  (locking that Team after the Connection would invert the order); one it locked whose save removed its Team mention
  for the Connection meanwhile gets no Audit log entry and no new version. A save of a Team that reaches the Connection after the deletion locked it waits for it and then finds
  the Connection deleted. A replica without 0042 that deletes a Team
  or a Connection leaves its rows, which no read returns — every read of the Team mentions, `ForConnection` included,
  joins a Team and a Connection that are not deleted — and the Team's next save of its Team mentions replaces them.
- **`team_escalation_chains`** (migration 0046, C-32.FR-2) — the Escalation chains of each Team, primary key
  `(team_id, chain_id)`, each with its `severity_condition` and `added_at`, written like `route_escalation_chains`
  after the Team's row; the deletion of a Team deletes its rows. A Team that owns a chain (`escalation_chains.owning_team_id`)
  is not deleted (`team_in_use`, P-64): the deletion reads the chains under the Team's lock `FOR NO KEY UPDATE`, which a
  save of a chain naming the Team as its owner waits for, since it reads the Team `FOR SHARE` first.
  `team_escalation_chains_chain_idx` on `(org_id, chain_id)` lists the Teams that name a chain.
- **`team_users`** — the people in each Team, primary key `(team_id, user_id)`; `by_hand` marks a person an Admin
  added (C-25.FR-3), `by_idp` (0030) a person whom an identity provider entry of the Team matched at their last OIDC
  sign-in or re-check, with those entries in `idp_matches` (C-25.FR-4); every row has one or both
  (`team_users_source_check`, added `NOT VALID` and validated in a second transaction). Removing a person by hand clears
  `by_hand` and keeps the row while `by_idp` is set; the identity provider clears `by_idp` and keeps the row while
  `by_hand` is set. The index `team_users_user_idx` on `(org_id, user_id)` serves "My Teams", the membership a sign-in
  follows and the deletion of a user, which removes their rows in its transaction; disabling a user keeps them.
- **`team_idp_entries`** (0030) — the identity provider entries of each Team (C-25.FR-4): `claim`, null for the groups
  claim of the OIDC settings, `group_name`, an exact group or a subtree `a/b/*`, and `position`, unique per Team;
  replaced as a whole on update, like `route_matchers`, and removed when the Team is deleted. Every OIDC sign-in, link
  and successful re-check reads the entries of the Organization's Teams (`team_idp_entries_org_idx`) and, in its own
  transaction, which holds the row of the user locked, puts the user into the Teams whose entries match and takes them
  out of those they are in only through entries that no longer match. A change of the entries changes nobody's
  membership until their next sign-in or re-check. A sign-in takes no lock on the Teams, so that it never deadlocks
  with an addition by hand, which locks the Team before the User: one that races the deletion of a Team may leave a
  row of the deleted Team in `team_users`. Such a row is never shown: the lists and counts of a Team's people go
  through a Team that is not deleted, "My Teams" joins the Teams that are not deleted, and the filters of Routes and
  Destinations by Team go through `owning_team_id`, which the deletion cleared. The user's next sign-in or re-check,
  which holds the row of the user, deletes their rows in deleted Teams.

### 4.16 Schedules

Serves C-27 (from 0.2.0, migration 0025); [ADR-0018](../adr/0018-on-call-model-teams-schedules-and-escalation-chains.md).
Every change of a Team's Schedules locks the Team `FOR NO KEY UPDATE` first, then the Schedule, so that the first
Schedule of a Team is its main one and a Team with Schedules is never deleted.

- **`schedules`** — a Schedule of a Team (`team_id`), with a name unique in the Team ignoring case
  (`schedules_name_key` on `(team_id, lower(name))`), the time zone stored at creation (`schedule.time_zone`, P-77)
  and `main`; the partial unique index `schedules_main_key` on `(team_id) WHERE main` keeps at most one main Schedule
  per Team. A Team's first Schedule is created main (P-90); marking another one main clears the previous one in the
  same transaction, and deleting the main Schedule leaves the Team without one (P-66). Deletion is a `DELETE` that
  cascades to the Rotation layers, their people and the Overrides; the Audit log keeps the name. `gap_alert`
  (migration 0028, `schedule.gap_alert`, C-27.FR-7) is `by_default`, `on` or `off` (`schedules_gap_alert_check`),
  `by_default` for every Schedule the migration found and for one created without it; with `by_default` the Leader's
  gap scan raises `MusterScheduleGap` while the Schedule is main. The scan reads every Schedule of the Organization
  and writes only Internal alerts, so the column needs no index.
- **`rotation_layers`** — the Rotation layers of a Schedule, `position` 1 for the lowest, unique per Schedule through
  `rotation_layers_position_key`, deferred to the commit so that a save renumbers the layers it keeps. `shift_length`
  is `day`, `week` or `hours`; `shift_seconds` is set exactly with `hours`, a multiple of 3600 from 3600 to 2419200,
  28 days (`rotation_layers_shift_seconds_check`), and `handover_day` exactly with `week` (`rotation_layers_handover_day_set_check`). `handover_time` and the limits'
  `limit_start` and `limit_end` are `HH:MM`; `start_date` is from 2000-01-01 to 2100-12-31; `limit_days` are days of the week, and a time of day needs days and both
  its ends (`rotation_layers_limit_times_check`). `limit_end <> limit_start`: an end earlier than the start crosses
  midnight, and the window belongs to the day it starts on (C-27.FR-2).
- **`rotation_layer_users`** — the people of a Rotation layer in turn, primary key `(rotation_layer_id, position)`;
  `rotation_layer_users_user_idx` on `(org_id, user_id)` finds the layers of a user. A save writes them again.
- **`schedule_overrides`** — an Override of a Schedule: the User who takes the Shift (`user_id`), the one whose Shift
  it takes (`replaces_user_id`, nullable), `starts_at < ends_at` (`schedule_overrides_span_check`), and its maker,
  exactly one of `created_by_user_id` and `created_by_service_account_id` (`schedule_overrides_created_by_check`).
  The id orders the Overrides where they overlap, the one created last winning (P-65): it comes from one sequence,
  where `created_at` may skew between replicas. The index
  `schedule_overrides_period_idx` on `(org_id, schedule_id, ends_at)` serves the reads of a period.

The Permissions `schedules:read`, `schedules:write` and `schedule-overrides:write` and their allocation are reference
data of migration 0025, as in 0001 and 0022.

### 4.17 Notification gateways

Serves C-30.FR-3 (from 0.2.0, migration 0033); [ADR-0013](../adr/0013-account-links-from-web-session-only.md),
[ADR-0017](../adr/0017-bridge-protocol-for-messengers-without-native-support.md). A Notification gateway is a Bridge Connection whose
stored `info` declares the role `gateway`; it has no table of its own.

- **`gateway_contacts`** — a person's contact at a gateway (`user_id`, `connection_id`): the text the gateway
  understands, 1 to 200 characters (`gateway_contacts_contact_check`), stored in plain text since a contact is personal
  data, not a Secret — its person, Admins and the gateway read it, and the Request log masks it. `confirmed_at` is set
  by the right code; the partial unique index `gateway_contacts_confirmed_key` on `(user_id, connection_id) WHERE
  confirmed_at IS NOT NULL` keeps one confirmed contact per person and gateway, which a new contact replaces — deleted in
  the transaction that confirms the new one — so that changing a number never leaves a person unreachable. A new
  contact deletes the person's earlier unconfirmed one for the gateway. `gateway_contacts_connection_idx` on `(org_id,
  connection_id)` finds the contacts of a gateway, `gateway_contacts_user_idx` on `(org_id, user_id)` those of a
  person. Removing a contact, and deleting its User (C-03.FR-13), is a `DELETE`; the Audit log keeps its entries and
  shows `/contact` as `[erased]` once the User is deleted. The codes of a removed contact stay, for the limits.
- **`gateway_contact_codes`** — the codes of `gateway.contact_code`: the HMAC-SHA256 of the code bound to its
  contact's `public_id` (`code_hash`), made with the active key's Keyring sub-key `gateway-contact-code` and checked
  with every key of the Keyring, so that the value checks nothing without a master key (codes stored before as the
  plain SHA-256 are still accepted until they expire), the web session that asked for it (`session_id`, `ON DELETE
  CASCADE`: the code is checked only in that session, ADR-0013), `attempts`, `expires_at` on the business clock,
  `sent_at` once the gateway accepted its notification — only the newest sent code of a contact is checked, so that a
  code still being sent, or one whose
  sending failed, never hides an earlier valid one — `used_at` once it confirmed its contact and `voided_at` once the
  last attempt was wrong, a newer code of the contact was sent or its own sending failed. `user_id` and `contact_hash`,
  the SHA-256 of the trimmed contact text, count the requests of `gateway.contact_code_requests` per User and per User
  and contact (`gateway_contact_codes_user_idx`) and per contact whoever asked (`gateway_contact_codes_hash_idx`), each
  on `(org_id, …, created_at)`; `contact_id` turns null when the contact is removed (`ON DELETE SET NULL`), so that
  removing and adding a contact again does not reset the limits. `gateway_contact_codes_contact_idx` on `(org_id,
  contact_id, created_at)` finds the codes of a contact, of which the newest sent one by id is checked, since
  `created_at` comes from the clocks of several replicas. `gateway_contact_codes_session_idx` on `(session_id)` and
  `gateway_contact_codes_contact_fk_idx` on `(contact_id)` serve the foreign key actions: the pruning of sessions
  deletes their codes, and removing a contact sets the contact of its codes to null. The Leader's short-lived pruning
  deletes the codes that expired a day ago (`gateway_contact_codes_expires_idx` on `(org_id, expires_at)`) with the
  expired Account link requests; deleting a User deletes theirs. Codes of one contact are counted, marked sent, voided
  and checked under the lock of its User (`FOR NO KEY UPDATE`) and of the code's row, so that parallel wrong codes never
  pass the attempts of `gateway.contact_code`; the requests for one contact text of several Users serialize on the
  transaction advisory lock of class `GatewayContactLockClass`.
- **`gateway_calls`** (migration 0034, C-30.FR-4) — a call to a person (`user_id`) through a gateway
  (`connection_id`), with its `CA` `public_id`: its `state` — `waiting` for its first attempt, `sending` from it on,
  then `accepted`, `not_delivered` with its `reason` (`gateway_calls_reason_check`: a reason exactly when Not delivered)
  or `dropped` — and `ended_at` exactly once it ended (`gateway_calls_ended_check`); `critical` once a critical Alert
  Group joined it; from its first attempt (`first_attempt_at`) its `contact_id`, `language` and `text`, which every
  retry sends again under the `Idempotency-Key` `calls/<public_id>`; the end of a call clears its `text`, which names
  its Alert Groups, and keeps its `language` (`gateway_calls_text_check`: a language exactly from the first attempt, a
  text only from it and always while the call is sent), the contact turning null when it is removed (`ON DELETE SET
  NULL`, `gateway_calls_contact_idx`); `not_before`, the end of the previous call plus `gateway.combine_window`, null
  while that call is still sent; `next_attempt_at`; the lease (`gateway_calls_lease_check`); `attempts`,
  `first_failed_at`, `last_error_class` and `last_error` of `delivery.transient_budget`; and the gateway's
  `notification_id` of an accepted call. From the first attempt (migration 0035) `action_data` holds the action data
  that the active button-signature key signed for the call, which every retry sends again, and `button_key_id` the id of
  that key; the end of a call clears `action_data` — unless a replica of an earlier version ends it during a rolling
  update, which leaves it until the call is deleted — and keeps `button_key_id`, which the Keyring page counts while the
  call is waiting or being sent, or — accepted, or Not delivered after an attempt — for twice `bridge.event_max_age`
  after it ended (`keyring.CallKeyWindow`, a margin for the call to ring) while any of its Alert Groups is open, so that
  the key is not removed while the gateway may still report the data. A call that a replica of an earlier version
  started has neither, and each of its attempts is signed with the active key. The partial unique index
  `gateway_calls_waiting_key` on `(connection_id, user_id) WHERE state = 'waiting'` keeps one waiting call per person
  and gateway, which the later Pages join; `gateway_calls_due_idx` on `(org_id, next_attempt_at) WHERE state IN
  ('waiting', 'sending')` serves the claim, `gateway_calls_person_idx` on `(org_id, connection_id, user_id, id)` the
  previous call whose end starts the window, `gateway_calls_user_idx` on `(org_id, user_id)` the calls of a User.
  `not_before`, `next_attempt_at` and `ended_at` are times of the business clock, `lease_until` of the real clock. A
  Page, the start of a first attempt and the end of a call take the transaction advisory lock of class
  `GatewayCallLockClass` of their person and gateway first ([5](#5-queues-and-claims)). An ended call, without its text
  already, is deleted once it has no item left, its Alert Groups deleted by the Alert Group retention
  ([6](#6-partitions-and-retention)), as its text names them; `gateway_calls_ended_idx` on `(org_id, id) WHERE state IN
  ('accepted', 'not_delivered', 'dropped')` serves that batch. Written only by `gateways`.
- A Notification gateway is **Broken** (migration 0036, C-30.FR-8) while its Connection has `gateway_broken_since`
  ([4.5](#45-connections-destinations-and-account-links)); a call that comes due then ends `not_delivered` with the
  reason `gateway_broken`, unsent. A call that Muster refused at its attempt without reaching the gateway — its
  Connection gone, or its info no longer declaring the role gateway — ends `not_delivered` with `gateway_deleted`,
  which keeps it apart from a Fatal answer (`call_refused`, class `fatal`) for the reconciliation of the Broken state.
- **`gateway_call_items`** (migration 0034) — the Alert Groups of a call, primary key `(call_id, alert_group_id)`, with
  `queued_at` and `dropped_at`, set before the first attempt for an Alert Group that stopped, which the call is then not
  about. Deleted with their call and with their Alert Group (`ON DELETE CASCADE`, `gateway_call_items_alert_group_idx`
  on `(alert_group_id)`). From migration 0051 (C-30.FR-4, C-32.FR-3, C-31.FR-3) an item keeps the Page that queued it,
  `page_id` (`ON DELETE CASCADE`, `gateway_call_items_page_idx`), and the stop check that Page passed: the run of its
  chain, `escalation_run_id`, and for a call action of a Notification rule its rule run, `notification_rule_run_id`
  (both `ON DELETE SET NULL`, `gateway_call_items_run_idx` and `gateway_call_items_rule_run_idx`, partial on not
  null). The Alert Group has stopped for the item when it is no longer firing, when that run is `stopped` or of an
  earlier `generation` than the Alert Group's `chain_generation` — a start-over leaves a run that had run out as it
  was —, or when that rule run is `stopped`; a run that ran out has not stopped, so a call step that is the last step
  of its chain still calls. An item of an earlier binary, or of the hook of `muster dev`, has none of them and stops
  only when its Alert Group is no longer firing. When another Page of the same Alert Group joins the call, as after a
  start-over of its chain, the item takes the Page and the stop check of that latest Page; one dropped is queued
  again.

### 4.18 Paging

Serves C-31 (from 0.2.0, migration 0037), C-32 (migration 0046) and C-40.FR-6 (migration 0061); [ADR-0018](../adr/0018-on-call-model-teams-schedules-and-escalation-chains.md).

- **`notification_rules`** — the Notification rules of a User whose state is not "As in the Organization": primary key
  `user_id` (`ON DELETE CASCADE`, though Users are never hard-deleted: their deletion deletes the row in its
  transaction), `state` `call`, `no_call` or `custom` (`notification_rules_state_check`) — the state `organization` is
  the absence of a row, whose User follows `organizations.notification_rules` — and `normal` and `important`, JSON
  arrays of the actions as `organizations.notification_rules` stores them, the sequences in effect: those of `call` and
  `no_call` were computed from the Organization's rules when the User chose the state and do not follow a later change
  of them (journal D569). A custom rule also takes `{"kind":"direct_message","account_link_id":"<Account link public_id>"}`
  (C-43.FR-1 to FR-4). The stored id survives deletion of the Account link and cannot silently select a new one.
  `gateway_connection_id` is the Notification gateway of the state `call`, set exactly with it
  (`notification_rules_gateway_check`); Connections are only soft-deleted, so the foreign key never acts, and the call
  of a deleted gateway stays in the rule and reads unavailable, as one whose User no longer has a confirmed contact
  there. `notification_rules_gateway_idx` on `(org_id, gateway_connection_id)` backs the foreign key. `version` comes
  from the sequence `notification_rules_version_seq`, owned by the column, on every write, so that a row deleted by
  "Reset to the Organization's rules" and written again never repeats the version of an earlier row, which would let a
  stale `If-Match` pass. The ETag of a User's rules is twice `version`, or, in the state `organization`, without a row,
  twice `organizations.version` plus one: even and odd never collide, the ETag of a stored row never repeats, and that
  of the state `organization` changes with every change of the Organization, whose rules the User follows. `updated_at` is on the business clock. A change
  locks the User's row `FOR NO KEY UPDATE` first, then writes this row, as the deletion of a User locks the User first,
  so that a change never deadlocks with the deletion and never writes the rules of a deleted User; it reads the
  Organization's row without a lock. The validation of the rules — at most 10 actions, waits of whole minutes from 1
  to 60 (`notification_rule.limits`), a Mention or a call in each rule, a call through an existing gateway and, for a
  User, with their confirmed contact there — is in `internal/notificationrules`, the only writer; `users` deletes a
  deleted User's row through it.
- **`escalation_chains`** (migration 0046, C-32.FR-1) — an Escalation chain with its `EC` `public_id`, a name unique
  ignoring case (`escalation_chains_name_key` on `(org_id, lower(name))`), a description, an optional
  `owning_team_id` (`escalation_chains_owning_team_idx` on `(org_id, owning_team_id)` filters by Team and finds the
  chains that refuse a Team's deletion), `version` and the times of the business clock. Chains are deleted with
  `DELETE`, which cascades to their steps, the people of the steps and the entries of deleted Routes; a chain that a
  Route or a Team that is not deleted names is refused (`chain_in_use`) by `internal/escalation`, which locks it `FOR
  UPDATE` and then reads its entries, so that a save of a Route or a Team that names it — which reads it `FOR KEY SHARE`
  after its own row — either commits first and refuses the deletion, or waits and finds the chain gone.
- **`escalation_steps`** (migration 0046, C-32.FR-3) — the steps of a chain, `position` from 1 to 20, unique per chain
  (`escalation_steps_position_key`), of one `kind` — `page_on_call`, `page_people`, `page_team`, `call`, `wait`,
  `webhook` or `repeat` — with exactly the fields of its kind (`escalation_steps_fields_check`): `importance` with the
  Pages of the On-call and of people; `schedule_id` with `page_on_call` and a `call` with the `call_target` `on_call`;
  `team_id` (null for the chain's owning Team) or `everyone` (`channel`, `here`, `all`, `everyone`) with `page_team`;
  `call_target` and `gateway_connection_id`, the gateway the save resolved, with `call`; `wait_seconds`, a multiple of
  60 from 60 to 86400 (`escalation.limits`), with `wait`; `destination_id` with `webhook`; `repeat_from`, an earlier
  position (`escalation_steps_repeat_from_check`), and `repeat_times`, 1 to 10, with `repeat`; `working_hours_only` and
  `severity_condition` with every kind but `wait` and `repeat`. A save replaces the steps of its chain as a whole.
  Teams, Connections, Destinations and Users are soft-deleted, so their foreign keys never act: a step whose gateway or
  Destination was deleted keeps it and reads a warning. Schedules are deleted with `DELETE`, and one that a step names
  is refused (`schedule_in_use`): `internal/schedules` reads the steps through `escalation_steps_schedule_idx` on
  `(schedule_id)`, which also backs the foreign key, under the Schedule's lock `FOR UPDATE`, which a save of a chain
  waits for, since it reads the Schedules of its steps `FOR KEY SHARE`, in id order; a change of a Schedule that keeps
  its key, such as making another one main, does not wait for that lock, so the two never deadlock.
  `escalation_steps_team_idx`, `escalation_steps_gateway_idx` and `escalation_steps_destination_idx` on `(org_id, …)`
  find the steps that name a Team, a gateway or a Destination.
- **`escalation_step_users`** (migration 0046) — the people of a `page_people` or `call` step in their order, primary
  key `(step_id, position)`, each person once in a step (`escalation_step_users_user_key` on `(step_id, user_id)`),
  deleted with their step.
- **Lock order of the chains.** A transaction that locks rows of more than one of these locks them in this order: the
  Organization's row of the Teams, the Teams, the Routes, the Escalation chains, the Schedules. A save of a chain reads
  its new owning Team `FOR SHARE`, locks the chain's row `FOR NO KEY UPDATE`, then reads the Schedules of its steps `FOR
  KEY SHARE` in id order; no transaction of a chain locks a Route or a Team for a change.
- **`escalation_runs`** (migration 0047, C-32.FR-4 to FR-7, FR-16, FR-18) — one run of a chain on an Alert Group from a
  start of its chains, with its `ER` `public_id`: `alert_group_id` (`ON DELETE CASCADE`), `chain_id` (`ON DELETE SET
  NULL`, the run keeping `chain_name`), `owning_team_id`, the owning Team the chain had when the run started, whose
  Working hours its steps use (P-73; Teams are only soft-deleted, so its `ON DELETE SET NULL` never acts), `sources`, the Route and the Teams that named the chain as a JSON array of
  `{kind, team_id}`. When the chain is deleted, `DeleteChain` saves its internal id as `deleted_chain_id` on the first
  source and clears `chain_id` in the same statement. A Page still in flight can then replace Assignees of earlier
  runs of that chain alone (C-32.FR-12). The key is absent from older deletions and never denotes a live link. There
  is one run however many sources name it (P-70, `escalation_runs_chain_key` on `(alert_group_id, generation,
  chain_id)`) —, `steps`, the steps the chain had when the run started, kept until it stops or starts over (P-73),
  `step_index`, the next step from 0, `repeats`, the passes of each `repeat` step by its number, `state` `running`,
  `ran_out` once it passed its last step or `stopped` (`escalation_runs_ended_check`: `ended_at` exactly when it no
  longer runs), `stop_command` `acknowledge`, `snooze`, `resolve` or `started_over` exactly when stopped
  (`escalation_runs_stop_check`), `stop_event_seq`, the lifecycle event of the change that stopped it, whose Timeline
  entry names the actor, and `generation`, the value of `alert_groups.chain_generation` it started in: the read of an
  Alert Group gives the runs of its current start (`escalation_runs_group_idx` on `(alert_group_id, generation)`,
  which also serves the cascade of the deletion of an Alert Group), and "How it went" the recent runs of a chain
  (`escalation_runs_chain_idx` on `(chain_id, started_at DESC, id DESC)`, which also serves the `SET NULL` of the
  deletion of a chain). Every write of a run is in the dispatcher's transaction, after the lock of its Alert Group: a
  start reads the chains it runs `FOR KEY SHARE` in id order before it writes a run — the deletion of a chain locks it
  `FOR UPDATE` and then sets `chain_id` of its runs to null —, then the runs, then their timers; a step locks its Alert
  Group, then its run `FOR NO KEY UPDATE`, then writes its timer.
- **`escalation_run_steps`** (migration 0047, C-32.FR-14, FR-18) — the steps a run made or skipped, primary key
  `(run_id, seq)`, each with its `number`, `kind`, `at`, `outcome` `made` or `skipped` and the `reason` of a skip
  (`escalation_run_steps_reason_check`), what "How it went" lists: whole steps, while the people a made step
  skipped are in the Timeline. They are details of their Alert Group: the retention of the details deletes them once
  the Alert Group was resolved `retention.alert_details` ago (`DeleteExpiredRunSteps` in `internal/groups`, in
  batches), and they also go with their run, which goes with its Alert Group. `escalation_run_steps_at_idx` on
  `(org_id, at)` lets the retention start from the steps made before the cutoff — a step is made while its Alert Group
  fires, so before it resolves — rather than from every Alert Group resolved long ago, whose steps are mostly gone:
  once none is due, its plan reads that index and nothing else.
- **`notification_rule_runs`** (migration 0049, C-31.FR-3) — the run of a person's normal or important Notification
  rule for a step of a run that Paged them: the Alert Group and the run of the chain (both `ON DELETE CASCADE`), the
  `step_number`, the person, the `importance`, the `actions` the rule had when the run started, the `position` of its
  next action and its `state`, `running`, `done` after its last action or `stopped` with the run of its chain
  (`notification_rule_runs_ended_check`: `ended_at` exactly when it no longer runs). Its wait is a timer of the kind
  `notification_rule_action` whose subject is the rule run ([4.10](#410-timers-and-storms)). `run_step_seq` (migration
  0050) is the `seq` of the run step that started it, which its later Mentions belong to for the Assignees
  ([4.9](#49-alert-groups-alerts-inside-them-and-the-timeline)); null for a rule run of an earlier binary.
  `notification_rule_runs_run_idx` on `(escalation_run_id)` finds the rule runs that the stop of a run stops and serves
  the cascade of its deletion; `notification_rule_runs_group_idx` the cascade of the Alert Group's.
- **`direct_messages`** (migration 0083, C-43.FR-5, FR-8, FR-9, FR-17 and FR-24). One row per queued Page,
  uniquely named by `page_id` and by `(org_id, public_id)` (prefix `DM`). The Page and Alert Group cascade on
  deletion. A removed Account link, run or rule run sets its reference to null. Each has a partial index on the
  non-null reference. The User and Connection remain, even when deleted. The row stores no message text.
  `critical` records the Severity level at queue time. `waiting` and `sending` are open. `sent` records both
  messenger ids and `sent_at`, `not_delivered` has a reason and `dropped` has none. Each end records `ended_at`.
  Send and edit keep separate retry times, attempts and errors. The first status change during a send can record
  the actor, status and time with `edit_state = none`. A Snooze without an end leaves `edit_until` null.
  Only a sent message can have an edit due, edited or failed. Only a due edit has `edit_next_attempt_at` and only
  a failed one has `edit_error`.
  Migration 0085 stores the durations of the Snooze buttons in `snooze_button_seconds`, in the order
  shown, from the first send attempt. A retry uses the same list. Only a replica that sent those buttons
  sets `snooze_buttons_confirmed` on success. Earlier rows and a retry sent by an older replica keep it
  false. A press can Snooze only for the confirmed duration at its signed index and only while the Route
  still has the same duration at that index. Acknowledge needs no duration.
  During a rolling upgrade, the `direct_messages_settle_earlier_send` trigger of migration 0085 handles an
  earlier sender releasing a lease with the provisional change left intact. If delivery succeeded and
  the original link remains, the first change becomes due at `sent_at`. Failure, dropping the Page, a
  retry or unlinking clears the provisional change. The current sender records these outcomes itself.
  Both paths notify `muster_delivery` when the change becomes due.
  Migration 0086 records `connections.bridge_bot_version` in `direct_messages.bridge_bot_version` before
  the first Bridge send, including a send whose answer is lost. Only the same bot may retry the send,
  edit the message or accept a press. Changing the token or URL and then changing it back still advances
  the version (0082). Other messengers and Bridge Pages awaiting their first send leave the column null.
  From migration 0087 the sender records `direct_link_version` and `direct_bot_version` for a delivered message.
  The first Bridge offer freezes `direct_link_version` and `direct_refusal_version` before HTTP, alongside
  `bridge_bot_version`. Waiting and lease recovery retain them. A replay can clear a mark only when the
  original link, bot and refusal versions are all known and unchanged. It keeps the original link revision
  or leaves both delivery revisions null when an earlier sender did not record the link. A fresh delivery
  uses its own link and bot revisions. The bot revision is `connections.bridge_bot_version` for a Bridge.
  For native messengers the trigger
  `connections_change_direct_bot` advances `connections.direct_bot_version` (initially 1) on token and endpoint
  changes, including a change back. Renaming and Master key rotation preserve it. A known change from the
  delivered bot revision prevents a native edit. Messages from earlier native senders retain their edit
  checks. A verified press needs only the same link and bot versions to clear a mark, including after a
  replay. Earlier senders leave both null, so a verified Command on an earlier
  message cannot clear a newer mark. Settlement and presses lock the Alert Group, then the Account
  link for no key update, then the message, in that order. Deleting the link sets the reference null.
  Migration 0083 also adds `direct_message` to `pages_kind_v2_check` and requires `direct_connection_id`
  exactly for this kind. `pages_reason_v3_check` and `page_users_reason_v3_check` admit the reasons of C-43.FR-17.
  A stopped, unleased waiting message ends its Page without a reason, with its person's outcome still pending.
- **`pages`** (migration 0049, C-32.FR-9, FR-10, FR-19) — a Page by Mention of a step or of a later action of a rule
  (`kind` `mention`), or, from migration 0051, a call through a Notification gateway of a call step or of a call
  action of a rule (`kind` `call`, C-32.FR-3, C-31.FR-3), which names one person, its gateway in
  `gateway_connection_id` — exactly for a call (`pages_gateway_check`; Connections are only soft-deleted, so its
  foreign key never acts) — and the call it joined in `gateway_call_id` (`ON DELETE SET NULL` once the ended call is
  pruned, `pages_gateway_call_idx` on `(gateway_call_id) WHERE gateway_call_id IS NOT NULL`, which also finds the
  Pages the end of a call settles). A call is `pending` until its call ends, then `delivered` when the gateway
  accepted it, `not_delivered` with the reason of the call when it ended Not delivered, and `not_delivered` without a
  reason, its person still `pending`, when the call was not made for its Alert Group: dropped before its first attempt,
  or dropped whole, as the chain or the rule that Paged stopped first. The rule run of a call action is named on its
  Page from the first action on. `pages_reason_v2_check` (0051) adds the reasons of a call to those of a Page by
  Mention. During the mixed-version window of a rolling update, a call that a replica of a binary before 0051 sends
  ends without settling its Pages and without the stop checks of its items: those Pages stay `pending` and make no
  Assignee. And the delivery worker of such a replica, whose `ListEndedPages` does not filter by `kind`, settles the
  Pages of calls of a 0051 binary as Pages by Mention within a round: it ends them `not_delivered` with the reason
  `not_delivered`, records a wrong `page_not_delivered`, counts them with the kind `mention`, and an accepted call then
  makes no Assignee. The fields of a Page by Mention: the Alert Group (`ON DELETE CASCADE`), the run of the chain and, for a later
  Mention, the rule run, the `step_number`, the Team (`team_id`) or the token (`everyone`) of a page_team step
  (`pages_target_check`), the `importance` of a Page of people, the Schedule of a page_on_call step (`ON DELETE SET
  NULL`, `pages_schedule_idx` on `(schedule_id) WHERE schedule_id IS NOT NULL`; a later Mention of a rule reads it
  through `schedules`, so a Schedule deleted since its step was made leaves it null and the reply names the person
  instead of "On-call of …"), `chain_team_id`, the Team that "Chain of the Team" names — the owning Team the run had when it started, else
  the first Team that named the chain —, `again_seconds`, the wait until the rule's next Mention, `again` for a later
  Mention, and its `state`, `pending` until its Thread replies ended, then `delivered` or `not_delivered` with an
  optional `reason` (`pages_ended_check`, `pages_state_reason_check`). `pages_pending_idx` on `(org_id, id) WHERE state =
  'pending'` finds the Pages whose replies the delivery worker settles; `pages_run_idx`, `pages_group_idx` and
  `pages_rule_run_idx` serve "How it went" and the cascades. `groups` writes the Page when its dispatcher records
  `paged`, and its outcome when delivery reports what the replies did (`SettlePage`) or, for a call, when the gateway
  sender reports how its call ended (`SettleCall`); delivery settles only Pages by Mention. `run_step_seq` (migration 0050)
  is the `seq` of the run step that made the first Mentions of a step, null on a later Mention of a rule, whose rule
  run carries it, and on a Page of an earlier binary ([4.9](#49-alert-groups-alerts-inside-them-and-the-timeline)).
  `destination_types` (migration 0058, `text[]`) are the types of the Destinations a Page by Mention writes its Thread
  replies in, each once in alphabetical order, Broken ones included (C-32.FR-8, FR-18, FR-19): `groups` writes them
  with the Page, from the targets that delivery's `PageTargets` returns in the dispatcher's transaction, and the
  `Enqueue` of the same transaction writes one reply of its `paged` in each target, pending or dropped, and in no
  other Destination, so they are the types of its replies. They are `'{}'` for a call, which writes no Thread reply,
  and for a Page that found no Destination (`no_root_message`), and never null on a Page this binary writes. Thread
  replies are deleted `retention.alert_details` after they were created, while their Alert Group may stay open
  ([section 6](#6-partitions-and-retention)), so "How it went" and the Timeline read the types from the Page
  (`ListRunPages`, `ListTimelinePages`) and derive them from the replies the Page still has only when the column is
  null: on a Page written before 0058 that had no reply left when 0058 filled the column from the replies, or one
  that a replica without 0058 wrote during a rolling update, which keeps null and reads as before, without types once
  the retention deleted its replies. 0058 adds the column in one transaction and fills it in a second, which locks
  only the rows it updates; all the replies of a Page are written with it, at one time, so a Page that has replies
  when 0058 runs has them all, unless one of them was still pending past the retention while the others were deleted,
  and then reads as the derivation did.
  `outside_working_hours` (migration 0061, `boolean`, C-40.FR-6) is whether the Page was made outside the Working
  hours of its run's chain — those of the owning Team the chain had when the run started, else the Organization's
  (C-25.FR-9, P-73) — at the moment it was made, on the business clock: `escalation` decides it and `groups` writes it
  with the Page, true or false, for a Page of people, of a Team or of everyone in the chat and a call alike, and
  nothing changes it afterwards, so a later change of the Working hours changes no past count. It is not the reason
  `outside_working_hours` of a step limited to Working hours that was skipped outside them, which made no Page. It is
  null on a Page made before 0061 or by a replica without it during a rolling update, which the dashboard counts as
  inside Working hours; the earliest Page with a value is the moment from which the count holds. It has no default,
  no CHECK and no index, and nothing backfills it.
  "Who was Paged" (`getPageStatistics`, C-40.FR-6) reads the Pages of the Alert Groups the statistics select
  (`PageStatistics` in `internal/groups`): from the period on `alert_groups_started_idx`, joined to the Pages of those
  Alert Groups and their people — by hash joins over both tables at the sizes of P-96, which [4.9](#49-alert-groups-alerts-inside-them-and-the-timeline)
  measures, so no index of its own —, per person; a Page of a Team or of everyone in the chat has no `page_users` row
  and counts for nobody, and the kinds, `coalesce(outside_working_hours, false)` and the outcome `not_delivered` of
  the person make the columns. `outside_working_hours_since` is the earliest `created_at` of the
  Organization's Pages with a value (`FirstRecordedPage`). Pages are deleted only with their Alert Group, so the table
  reaches as far back as the summary rows. `FirstRecordedPage` reads `pages` sequentially on every read of the
  dashboard, its refreshes included — 16 ms at the 50,000 Pages of P-96 —; should `pages` grow well beyond that, the
  partial index `pages (org_id, created_at) WHERE outside_working_hours IS NOT NULL` makes it a single index probe.
- **`page_users`** (migration 0049) — the people a Page names, primary key `(page_id, user_id)`, each with an
  `outcome`, `pending`, `delivered` once a delivered reply mentioned them, or `not_delivered` with its `reason`
  (`no_root_message`, `no_account_link`, `not_delivered`; `page_users_outcome_reason_check`); they go with their Page.
  The person of a call is `delivered` once the gateway accepted it and `not_delivered` with the reason of the call
  when it ended Not delivered (`page_users_reason_v2_check`, migration 0051).

The Permissions `escalation-chains:read`, for every Role, and `escalation-chains:write`, for Admins, and their
allocation are reference data of migration 0046, as in 0025.

### 4.19 Managed by

Serves C-33.FR-11 (migrations 0056 and 0057); [ADR-0001](../adr/0001-agpl-license-cla-and-dependency-policy.md) for
the specification the tools are built from.

- **`managed_by`** — a nullable `text` on `integrations`, `routes`, `teams`, `schedules`, `escalation_chains`,
  `lookup_tables`, `link_rules`, `connections`, `destinations`, `organizations`, `outbound_policies` and
  `oidc_settings`: the name of the tool that keeps the object as code, such as `terraform`, null when none does. It has
  no default, no CHECK and no index: the domain packages check its format (`internal/managedby`, 1 to 32 characters of
  `[a-z0-9._-]` starting with a letter or a digit), so that a later change of the format needs no migration, and no
  query looks a row up by it. It is a mark only: the reads and writes of the object carry it, a change of it gives the
  object a new ETag — a new `version`, on a Connection a new `managed_by_version` — and is in the Audit log diff like
  any field, and nothing else reads it — routing, delivery, the order of the Routes and the evaluation of the Teams
  ignore it. A create without it stores null; an update without it keeps it, and null clears it. The Default route
  takes it like any Route.
- **A save of the mark alone** — one whose Audit log diff is `/managed_by` and nothing else — changes no behaviour and
  never refuses a write. On a Mattermost, Telegram, Bridge or Slack Destination it runs no Destination check and calls
  no messenger, so that it is saved while the channel is unreachable: in one transaction under the lock of the
  Destination at the version read, `SetDestinationMark` writes `managed_by`, `updated_at` and a new `version`, and what
  the last check found and the health stay — a Broken Destination stays Broken, since nothing was checked; no re-render
  is requested. An outgoing webhook, which has no Destination check, is saved as before. On a Connection,
  `SetConnectionMark` writes `managed_by` and `updated_at` and moves **`connections.managed_by_version`** (migration
  0057, `bigint NOT NULL DEFAULT 0`) instead of `version`: the Leader's Slack sockets, its Telegram and Bridge pollers,
  the cached clients, the copy of a bridge's info and the writes guarded by `version` (`SetBridgeInfo`,
  `StoreBridgeEventsCursor`, `RecordSocketHello`, `SetSlackIdentity`, `SetGroupsRead`) follow `version`, so no socket
  reconnects, no poller starts again and nothing is forgotten, the last `hello` included. The ETag of a Connection, and
  the `If-Match` of its update and deletion, is `version + managed_by_version`: each save moves one of them and neither
  goes back, so an ETag read before a save never matches after it. A save of the mark with any other field is saved as
  any other save. 0057 is expand only: a replica without it saves the mark alone through `UpdateConnection` with a new
  `version` and gives the ETag `version` alone, so during a rolling update a client may get one `412` after a save of
  the mark alone on the other kind of replica and read again. A replica without 0057 also lets some stale ETags pass:
  its ETag is `version`, which a save of the mark alone does not move, so a tag read on it before such a save still
  passes on it after.

### 4.20 Maintenance windows

Serves C-34 (from 0.2.x, migration 0063); [ADR-0018](../adr/0018-on-call-model-teams-schedules-and-escalation-chains.md).
Only `internal/maintenance` writes the table.

- **`maintenance_windows`** — a Maintenance window of one object: `object_type` is `integration`, `route` or `team`,
  and exactly the column of that type of `integration_id`, `route_id` and `team_id` is set
  (`maintenance_windows_object_check`). Each foreign key is `ON DELETE RESTRICT`: Integrations, Routes and Teams are
  deleted softly, and the domain that deletes one closes its active windows and deletes its planned ones in the same
  transaction, through the `WindowCloser` it declares (C-34.FR-3), so the key never acts. `starts_at < ends_at`
  (`maintenance_windows_span_check`); a window opened from now starts at the business clock's now to the second, without its fraction, when it is created, so that
  a client sends the start it read back unchanged. `reason` is free text, `''` for none, and
  `urgent_passes` is `maintenance.urgent_passes`, false by default. Its maker is exactly one of `created_by_user_id`
  and `created_by_service_account_id` (`maintenance_windows_created_by_check`), as for Overrides. `closed_at` is set
  by an early close, which sets `ends_at` to the same business time. `released_at` is the moment the release of the
  Alert Groups the window kept back was queued — by its end, its early close or the close of its object — stamped under
  the window's row lock, taken `FOR UPDATE`, in the transaction that inserts its release row and before it, so that a
  reader that holds the window `FOR SHARE` delays the release until it commits; it stays null until then, and a window
  with `released_at` set keeps nothing back any more. `version` is the ETag.
- **Moments** (C-34.FR-1, FR-16, migration 0064) — the start and the end of a window are its two timer rows
  ([4.10](#410-timers-and-storms)); their handlers, the early close, a change of an active window that moves its end
  or turns `urgent_passes` on and the close of a deleted object each leave one work row in `open_group_updates` for
  the Alert Groups the window covers ([section 5](#5-queues-and-claims)): `maintenance_window_keep_back` at the start,
  only while the window is active at the business clock, and `maintenance_window_release` with the cause
  `window_ended`, `window_closed`, `window_changed` or `window_deleted`. Every cause but `window_changed` stamps
  `released_at` first, under the lock. The deletion of an object closes its active windows — `ends_at`, `closed_at`
  and `released_at` now, the timers removed, a release row `window_deleted` — and deletes its planned ones, each
  recorded in the Audit log as the deletion, its actor and its Transport; its ended windows stay. The Leader task
  `maintenance_window_retention` deletes, in batches of 1,000, the windows that ended `retention.audit_log` before now
  and whose release is done — `released_at` set and no work row of the window left in `open_group_updates` — with
  their timers by cascade; a window whose release row still waits, or whose release was never queued, stays until a
  later run finds it done.
- **State** — `planned` while the business clock is before `starts_at`, `active` from `starts_at` until `ends_at`,
  `ended` from `ends_at` (C-34.FR-1). It is never stored: every read computes it from `starts_at` and `ends_at` at the
  business clock's now passed from Go, and so does the filter `state` of `listMaintenanceWindows`, so the development
  clock moves it and no timer is needed to read it.
- **Indexes** — `maintenance_windows_integration_idx`, `maintenance_windows_route_idx` and
  `maintenance_windows_team_idx`, each partial on its column being set, on `(org_id, <object>_id, ends_at)`, serve the
  windows of one object and back the foreign keys. The read of an object's active windows (`ListActiveWindows`, on
  `getIntegration`, `getRoute` and `getTeam`) and the filter of the list by an object (`ListWindows`) name the object
  by the `public_id` of its type, resolve it to its id in that type's own table and compare the column of that type,
  so the index of that column applies, and the read of active windows bounds `ends_at` after now, so it never scans the
  ended windows. The cascade of a deleted object locks its windows with the query of its type (`LockIntegrationWindows`,
  `LockRouteWindows`, `LockTeamWindows`), which compares that column alone, so its index serves the lock under any
  plan. `maintenance_windows_ends_at_idx` on `(org_id, ends_at)` serves the question whether any window has
  not ended at a time, the pruning of the ended ones, and the read of an object's active windows under a generic plan,
  which does not know which object column is filtered.

The Permissions `maintenance:read` and `maintenance:write` and their allocation are reference data of migration 0063,
as in 0025 and 0046.

### 4.21 Profile template failures

Expansion 0092 adds `profile_template_failures` and the monotonic sequence
`profile_template_attempt`. The delivery reader records results for pinned renders after activation.
The shared worker settles committed results even when another replica performed the render.
The primary key identifies the Organization, pinned Alert Group, channel, block and template slot.
An empty block ID reserves a slot outside the ordered document. The profile public ID, content
revision, legacy flag and effective overlay revision identify the source. A source digest preserves
unresolved, unchanged parts across compatible edits. Never store source text or Alert values here.

Reserve an attempt before executing a template. In the delivery transaction insert a compact row in
`profile_template_results`, keyed by Organization and attempt. Include Alert Group and Route IDs, the
profile and overlay identity, a digest of the effective document, time and per-slot digests and outcome
flags. No source text, rendered data or document is queued. An index by Organization, Alert Group and
attempt gives each group its order. The existing presentation loop claims the oldest committed result
of a group with SKIP LOCKED. It locks affected Routes by ID before the Alert Group and pin. A separate
statement checks current content, revision, Route and detail retention after the wait. A temporary
legacy document is unavailable until activation. A missing or stale pin discards the result.
A valid result applies to the journal, Timeline, Route and Internal alert atomically with removal from
the queue. A crash before commit leaves the result eligible for retry. Counters and logs follow commit.
Use application time for the Timeline entry so a delayed result for an open Alert Group can be recorded
after its original Timeline partition has expired. Keep the time of the render on the failure.
If a transaction fails, another group may still run within this batch. Earlier work for the failed group
remains ahead of every later attempt.

`profile_template_projections` holds only the Organization and Route IDs of a currently installed
profile projection. An unmarked Route warning belongs to the previous writer even if its diagnostic
matches a profile code. Preserve its kind and time until its own template succeeds or is retired.
Updating the warning or deleting the Route removes the marker. Installing a profile warning inserts
the marker again under the same Route lock in the same transaction. A hard deletion cascades.

Expansion 0092 adds nullable bigint `routes.template_error_generation`. The trigger allocates a
new generation from `profile_template_attempt` on a warning write, even if its kind, time and
diagnostic repeat. A warning predating expansion reads as generation zero. Clearing the warning
sets the generation to null. Ordinary configuration edits leave the generation untouched, and
warning changes do not change the configuration version or ETag. The result carries the inherited
generation observed when reserving its attempt. A successful slot can clear that warning only if
its kind and generation still match under the Route lock. On retirement by a compatibility save,
project remaining causes immediately. A missing projection can be restored on a repeated failure
without recording a second Timeline entry. Downgrade removes the generation and leaves the warning.
Cleanup processes bounded batches. No delivery transaction upgrades its shared Route lock.
A null `since` records a successful slot's last accepted attempt to reject late failures.
Retire a removed slot after validating the effective pin revision.
Ordinary renders with no templates and no existing causes need no row. Retire causes before Alert Group detail
retention and cascade any remaining rows with the pin. Recompute the old and new Route summaries on movement, using the active index
ordered by onset, group, channel, block and slot. Keep the 0001 Route checks. Existing single warnings
remain readable and are reconciled by the next applicable render. Downgrade drops the new detail,
leaving the summary intact. Previews neither allocate an attempt nor write a result.

### 4.22 Editor test sessions

Migration 0097 expands the schema without changing the gate, replica registration or any delivery
queue. The first server using these tables still advertises support 2. The installation gate stays
closed until support 3 includes replies and manual cleanup. Before then, only an isolated `muster dev`
can exercise the interactive path against its local fakes. For this path require an active profile
phase, `preexisting = false` and `editor_since = -infinity` under the same share lock. Recheck the
live caller, registrations and outstanding leases. Both supported upgrade paths start with an
Organization older than 0096 and fail this check. Support 2 alone cannot distinguish the intermediate
0096 server, which has no session handler or worker. See [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md).

`message_test_sessions` binds an `MS` reference to the Organization, User or Service account, editor,
Destination, Connection, revisions and immutable messenger addresses. `binding_digest` is a Keyring MAC
over the checked binding including the bot identity. The server checks it with `binding_key_id` and
rechecks current capabilities separately. Losing the key or changing the binding invalidates the session.
`source_access` holds the references, versions and permission names needed to repeat the source check.
It grants no rights. Recheck the current credential and scopes, including when reading a previous operation.
Opening and later actions may use different drafts. No draft, Alert content, confirmation or credential is saved.

`message_test_operations` records an `MT` ID and a key unique within the session. The request digest
identifies identical repeats. The content digest ties a confirmed replacement to the earlier input
while allowing a fresh key. The reference to that attempt must be in the same session. A server-issued
Bridge key derives from the persisted operation identity. The operation keeps its own source references
and expected generation and slot revision. An empty root starts at zero for both. Under the session lock
check the current slot, unresolved earlier publications and competing work. A partial unique index permits
only one `accepted` or `started` operation per slot. A new root excludes work on its replies.
`audit_context` captures the original actor and token metadata, Transport and source address at
acceptance. It contains no token value, draft or access grant. Use it with the original Destination
reference on the session when recording the outcome, even after revocation or a change of address.

Commit `accepted` before dispatch. Only a currently authorized request with the same input can attempt
the transition to `started`. Check the gate again in that transaction. Commit a single `started_by`
and a real-clock `claim_until` before calling the messenger outside the transaction. Skip a locked
operation and bound lock waits throughout the short start transaction. If contention causes a rollback,
check capabilities again outside the transaction before retrying the claim. The deadline bounds
ownership. Expiry permits only an `unknown` result. A lost reply or failed result commit never authorizes
a second call. Store a definitive refusal as `failed`. Neither outcome renews activity. Only an explicitly
confirmed new attempt may replace an uncertain publication. No delivery worker claims these operations.

`message_test_posts` holds only confirmed addresses. The pair is the unchanged session `chat_id` and
`message_id`, or `discussion_chat_id` and `message_id` when `in_discussion` is true. Equal local IDs in
the two chats remain distinct. A Telegram channel publication and its verified `discussion_copy` use
separate rows in the same generation. A missing copy cannot supply a reply address. A reply keeps its
event slot, original `thread_ref` and generation, which identifies the parent even after a replacement.
`published_at` uses the original business-clock `started_at` for messenger edit windows.
The partial current index permits one current row per slot in the session. A successful edit advances
the slot revision at the same address. A new root advances both the root generation and revision and
retires every earlier current slot. Replacing a reply retires only that slot. Preserve the old rows
for manual cleanup. Each address keeps its own removal outcome, including `removed_or_absent` for
the combined Bridge result.

Commit `succeeded`, the post reference, slot change, Audit log entry and activity together after checking
ownership and expected revisions. Recheck the original lease and idle deadlines after inserting the
Audit log entry, before committing a result that could renew activity. Successful publication or edit
advances the expected slot revision by one. Only publishing a new root advances the expected generation.
The original operation retains its result even as later edits advance the post. Opening starts the
four-hour business-clock deadline. Only a newly confirmed success renews it. Reject at or beyond the
deadline even before physical pruning.

The existing short-lived pruning task locks expired sessions in bounded batches through the
activity index. In the same transaction it records an unfinished `started` operation as `unknown` and an
unstarted `accepted` operation as `failed` with reason `unavailable`, writes the original actor's outcome
entries and only then deletes those sessions. A rollback preserves the pending operations for the next
pass. Composite foreign keys cascade that deletion to their operations and posts within the Organization.
Downgrade drops only these three tables. Neither path deletes anything in a messenger.

## 5. Queues and claims

All three queue mechanisms of [ADR-0006](../adr/0006-postgresql-only-storage-and-queues.md) follow one shape: claim
rows in a short transaction with `FOR UPDATE SKIP LOCKED`, set a lease, commit; do the slow work (HTTP calls) outside
any transaction; record the outcome in another short transaction. A row whose lease ran out is claimed again by any
replica. `$business_now` (due times; shifted by the development clock in `muster dev`) and `$real_now` (leases) always come from Go. Workers are woken by `LISTEN/NOTIFY` and fall back to polling at the earliest
`next_attempt_at` or `deadline`.

**Ingestion** (per Integration; in order per Alertmanager group):

```sql
-- Integrations with work: the partial index holds only pending rows.
SELECT DISTINCT integration_id FROM stored_snapshots
 WHERE org_id = $1 AND state = 'pending' AND received_at >= $horizon;
-- Lease one Integration; zero rows means another replica holds it.
UPDATE ingest_claims SET lease_owner = $replica, lease_until = $real_now + $lease
 WHERE org_id = $1 AND integration_id = $2 AND (lease_until IS NULL OR lease_until <= $real_now)
RETURNING integration_id;
-- Then the oldest pending Snapshots, a page at a time; the holder renews the lease meanwhile.
SELECT id, received_at FROM stored_snapshots
 WHERE org_id = $1 AND integration_id = $2 AND state = 'pending' AND received_at >= $horizon
   AND NOT (id = ANY($in_hand))
 ORDER BY received_at, id LIMIT $page;
-- One transaction per Snapshot, up to processing.parallel_groups at a time: none starts before an earlier one of its
-- groupKey, or one listing a common fingerprint, has finished; it checks the lease, applies, marks it processed or
-- failed.
SELECT 1 FROM ingest_claims WHERE org_id = $1 AND integration_id = $2 AND lease_owner = $replica FOR KEY SHARE;
```

The rows that several Snapshots of one Integration share are locked in one order — the Alertmanager group, the Alerts
by id, the Routes `FOR SHARE`, the counter row when an Alert Group is created or reopened, the Alert Groups by id,
Storms, then the Alertmanager route row and the Integration row at the end — and a deadlock or serialization failure
retries the Snapshot.

A failed Snapshot leaves `pending`, so it never blocks the ones behind it (C-06.FR-20). Two requests of the same
Integration that commit within milliseconds can become visible slightly out of `received_at` order; both fall into one
duplicate window, where order does not matter, and Alert-level ordering uses `startsAt`/`endsAt` of the same source.

**Delivery** (one rank at a time, never past a limiter):

```sql
SELECT d.id FROM deliveries d JOIN destinations ds ON ds.id = d.destination_id
 WHERE d.org_id = $1 AND d.state = 'pending' AND NOT d.held_by_maintenance AND d.next_attempt_at <= $business_now
   AND (d.lease_until IS NULL OR d.lease_until <= $real_now) AND ds.health = 'healthy'
   AND d.urgent = $urgent AND d.configuration_only = $configuration_only
 ORDER BY d.next_attempt_at
 LIMIT $n FOR UPDATE OF d SKIP LOCKED;
UPDATE deliveries SET lease_owner = $replica, lease_until = $real_now + $lease WHERE id = ANY($ids);
```

A delivery whose limiter has no token is rescheduled (`next_attempt_at`), not failed. Each round of the delivery worker
claims, per Organization, the Urgent deliveries that are not configuration only, the Urgent configuration edits, the
other deliveries that are not configuration only, the Thread replies, the outgoing webhook events and last the other
configuration edits (C-11.FR-3). Each claim is an equality on `urgent` and `configuration_only`, a range of
`deliveries_due_v3_idx`, which holds no delivery a Maintenance window holds (C-34.FR-11); an `OR` of ranks would
filter every pending delivery instead. Every row denied a token is due
again at that token's time plus a margin, which leaves the token to the interactive path, so the order of the claims
decides who gets it. Urgent Root messages wait behind those that are not Urgent for at most one claimed batch of a later
rank; Thread replies and webhook events, Urgent or not, come after the Root-message work of both. Within one replica the
order holds between the ranks: no row takes a token that a refused row of an earlier rank waits for, on its Destination
or its Connection; within a rank it goes by due time, and a refused row is due at its token's time plus the margin.
Configuration edits wait for as long as the work before them uses up the limiter, take every token it leaves, by age,
and an edit that waits is carried by the next change of its Alert Group, which clears the mark. The configuration edits
that are not Urgent wait while Root-message work, Thread replies and webhook events together use up the limiter: in a
Telegram chat at 10 calls a minute, about three Alert Groups a minute that resolve and open again, each taking up to
four calls (a Root message edit and a Thread reply each time), leave them nothing. The two Urgent claims take only the
rows due when their pass started: the first is drained, each drain due by its own start, the second takes one batch at a
time, due by the start of the round or of the visit, with the first drained again after a full one, until it comes back
short; after each drain, and at the end of a visit after a last batch of the second that claimed a row or a full batch
due now, the visit claims one batch of the first due now, never repeated while full. The four later claims take only the
rows due when the round started, in order, each one batch at a time until it comes back short; between two batches of
the configuration edits the round claims one batch each, due now, of the other three, never repeated while full; after
every later batch that claimed a row the round visits the Urgent claims again, due by then. Urgent work that comes due
during the round goes within one claimed batch, behind the rows of its rank due before it; a visit leaves for the next
visit, or for the next round when no later batch follows, only the Urgent configuration edits that come due during it,
the Urgent work that comes due during its last batch due now, and what comes due during its last drain beyond two
batches. A limiter that refused a take, a Destination's (`skip_destinations`) or a Connection's with every Destination
behind it (`skip_connections`), is left out of the later claims of the work that is not Urgent for the rest of the round
and in the rounds that start before its token's time plus the margin; out of the Urgent claims until the refused token
is due, the bounded ones for the rest of the visit that saw the refusal too, and those of the Urgent configuration
edits, after a refused Urgent delivery that is not configuration only, until its token's time plus the margin, judged at
the start of the step of the visit: its rows stay untouched, not leased and not rescheduled, and Urgent work that comes
due meanwhile still gets its next token within one claimed batch once that token is due, from a batch due now. So new
Urgent Root-message work waits at most one claimed batch of a later rank, other new work during a pass of configuration
edits at most one batch of them per batch of its own rank, a Thread reply or a webhook event waits for the Root-message
work due before it on Destinations whose limiter has tokens and, per limiter that is spent, for at most one claimed
batch of refused takes of the bounded claims and one per batch due now of the Urgent claims that finds its token due,
and a token that comes back to a refused limiter during the round goes only to its Urgent work. Each row of the claims
bounded by the start is attempted at most once a round, unless its lease runs out within it, a round makes at most one
batch of refused takes per limiter for the work that is not Urgent, one per limiter and visit of the Urgent claims, and
one per limiter and batch due now that finds its token due, and none in a round that starts before its token is due. The
worker keeps the latest due time of the tokens each limiter refused across rounds and, at the start of a round, reads
the buckets of the limiters it carries again by the current limits (`LimiterDues`, without locks), woken for it by every
change of a Destination or a Connection, so that a limit raised meanwhile ends the wait of the Urgent claims for the
next token, while the later claims wait until the refused rows are due again; a failed read carries them as they were.
Under a lasting backlog the worker sleeps until the earliest refused token's time, then until that time plus the margin
(`NextDeliveryWork` leaves the skipped work out), woken earlier by `NOTIFY` or by work due elsewhere, and each round
after a token makes about one claimed batch of takes there and about a dozen claims per Organization; work that is not
Urgent and comes due during ranks 3 to 5 goes in the next round. The skip is a filter, not part of the index range: with
1,000 skipped rows due first, a claim reads them and still takes about a millisecond. A `RetryAfter` sets
`next_attempt_at` exactly and does not touch `attempts`; `Transient` increments `attempts` and starts the time budget at
`first_failed_at`; running out of either makes the Destination Broken. A new Desired state (`SetDesired`), a final edit
(`RetireDeliveries`, `RetireGroupDeliveries`, `RetireDestinationDeliveries`) and a rejoin (`RejoinDelivery`) make a
delivery due now, except one that was `pending` with `attempts > 0` and stays `pending`: it keeps a later
`next_attempt_at`, its backoff or a wait set since, and the attempt then sends the newest version or the final edit.
A delivery that comes back from `withheld` or `retired` — a rejoin (`RejoinDelivery`), its Alert Group open again
(`SetDesired`) or a Storm summary in a Destination that joins again (`EnsureStormSummary`) — starts with a fresh budget:
`attempts`, `first_failed_at`, `last_error_class` and `last_error` are cleared, so that the time it spent away does not
count against the time budget; a `pending` one keeps them.

**Thread replies and webhook events** (head-of-line per delivery, or per Alert Group and Destination):

```sql
SELECT e.id FROM webhook_events e
 WHERE e.org_id = $1 AND e.state = 'pending' AND e.next_attempt_at <= $business_now
   AND (e.lease_until IS NULL OR e.lease_until <= $real_now)
   AND NOT EXISTS (SELECT 1 FROM webhook_events p
                    WHERE p.org_id = e.org_id AND p.destination_id = e.destination_id
                      AND p.alert_group_id = e.alert_group_id AND p.state = 'pending' AND p.sequence < e.sequence)
 ORDER BY e.next_attempt_at LIMIT $n FOR UPDATE SKIP LOCKED;
```

**Timers**:
`SELECT id FROM timers WHERE org_id = $1 AND deadline <= $business_now AND (lease_until IS NULL OR lease_until <= $real_now) ORDER BY deadline LIMIT $n FOR UPDATE SKIP LOCKED`.
The timers of the runs of Escalation chains (`escalation_step`, migration 0047) are claimed like any timer by any
replica; the handler reads the run by `escalation_run_id`, locks its Alert Group through the dispatcher and then the
run, and does nothing when the run no longer runs or its timer was moved since the claim, so that two replicas make
each step once.
**Broken probes**: the same claim over `destinations WHERE org_id = $1 AND health = 'broken' AND next_probe_at <= $business_now`,
bumping `next_probe_at` by `delivery.broken_probe_interval` as the lease. **Probes of Broken Notification gateways**
(C-30.FR-8): the gateway sender of every replica claims `connections WHERE org_id = $1 AND gateway_broken_since IS NOT
NULL AND deleted_at IS NULL AND gateway_next_probe_at <= $business_now` whose `gateway_probe_lease_until` is free or ran
out at `$real_now`, `FOR NO KEY UPDATE SKIP LOCKED`, setting the lease and bumping `gateway_next_probe_at` by
`delivery.broken_probe_interval`; the outcome of its `getInfo` is recorded only while the lease is held. **OIDC re-checks**: the timer claim over
`oidc_checks`, also with `org_id = $1`. All of these were checked to use their indexes (section 8).
**Maintenance windows** (C-34.FR-1, migrations 0063 and 0064) are rows with a start and an end: their state is read
from `starts_at` and `ends_at` at `$business_now` on every read, so a window starts and ends for its readers when the
business clock passes its times, on every replica at once. Its timer rows (`maintenance_window_start`,
`maintenance_window_end`) act on its Alert Groups at those moments: they are claimed like any timer by any replica, with
the window in `RETURNING`; the handler locks the window `FOR UPDATE` in the timer's transaction and checks it at the
business clock, so a timer of a window moved, closed or deleted since changes nothing, and the start inserts a row
`maintenance_window_keep_back`, the end stamps `released_at` and inserts a row `maintenance_window_release` with the
cause `window_ended`, each `ON CONFLICT DO NOTHING` with a `NOTIFY` on `muster_open_group_updates`. With two replicas
each moment fires once, under the lease, and a second insert while a row waits inserts nothing.

**Open Alert Group updates** (C-26.FR-9): a change of configuration that must reach the open Alert Groups of its scope
after the save — the Minimum severity of a Route (`route_minimum_severity`, with its Route in `route_id`), the button
set of a Destination (`destination_buttons`, with its Destination in `destination_id`) and that of the Organization
(`organization_buttons`) from 0.2.0, the evaluation of the Teams of the open Alert Groups after a save of a Team or of
the Team label (`team_evaluation`, with the saved Team in `team_id`, null for the Team label; `ON DELETE SET NULL`, as
Teams are deleted softly), and "Labels in the message" of a Route (`route_message_labels`, with its Route in `route_id`,
which `open_group_updates_route_scope_check` requires; it also covers a rename of the Route, which the field Route of
the messages shows), the Severity label, Team label, Instance labels, time zone, start of the working day or first day
of the week of the Organization, which the Root messages show (`organization_message_settings`, without a scope), and
the name of a Team (`team_name`, with the Team in `team_id`) from migration 0031, the Destinations of a Team
(`team_destinations`, with the Team in `team_id`), which the kind `CHECK` takes from migration 0032, and the language,
Snooze durations, `root_message` or `line` template of a Route (`route_message_settings`, with its Route in
`route_id`, which `open_group_updates_route_settings_scope_check` requires; from migration 0062 its message layout
too, which reuses the kind and changes no `CHECK`) and the Link rules and Lookup tables
(`organization_links`, without a scope) from migration 0039, and the display name of a User (`user_name`), the Account
links of a User (`account_links`), both with the User in `user_id`, which `open_group_updates_user_scope_check`
requires, and the name of a Service account (`service_account_name`, with it in `service_account_id`, which
`open_group_updates_service_account_scope_check` requires) from migration 0040, whom the footer of a Root message
names (C-12.FR-12); both foreign keys are `ON DELETE CASCADE`, as Users and Service accounts are deleted softly and a
row without its person has nothing to render; and the Connection of a Destination (`destination_connection`, with the
Destination in `destination_id`, which `open_group_updates_destination_connection_scope_check` requires) from
migration 0041, which decides the identity space of the footers of its Root messages (C-12.FR-12), and the moments of
a Maintenance window (`maintenance_window_keep_back` and `maintenance_window_release`, with the window in
`maintenance_window_id`, which `open_group_updates_maintenance_window_scope_check` requires of these two kinds and
refuses on every other) from migration 0064 (C-34.FR-16) — more kinds as later stories add them to the kind `CHECK`,
versioned `open_group_updates_kind_v10_check` since migration 0064 — is one row of
`open_group_updates`, inserted in the transaction of the change with a `NOTIFY` on `muster_open_group_updates`. The
worker of every replica — not a Leader task — is woken at start, by that notification and by the development clock, and
claims one row at a time:

```sql
WITH due AS MATERIALIZED (
    SELECT id FROM open_group_updates
     WHERE org_id = $1 AND kind = ANY($kinds) AND (lease_until IS NULL OR lease_until <= $real_now)
     ORDER BY requested_at, id LIMIT 1 FOR UPDATE SKIP LOCKED)
UPDATE open_group_updates u SET leased_by = $replica, lease_until = $real_now + $lease
  FROM due WHERE u.org_id = $1 AND u.id = due.id
RETURNING u.id, u.kind, u.route_id, u.destination_id, u.team_id, u.user_id, u.service_account_id,
          u.maintenance_window_id, u.cause, u.after_alert_group_id;
```

A replica claims only the kinds it handles, so a row of a kind added by a later 0.2.x waits for a replica that knows it.
It then walks the open Alert Groups of the row's scope by id after `after_alert_group_id`, 50 at a time, each batch in
one transaction that checks the lease, locks the Alert Groups, applies the change through the dispatcher as a system
transition, and moves `after_alert_group_id` and the lease (60 s, real clock) on; the transaction of the last batch
deletes the row. A lost lease leaves the row to any replica, which resumes after the last committed batch; an Alert
Group already as the change wants it is skipped, so a batch that runs twice records nothing the second time (ADR-0007).
`requested_at` is on the business clock, the lease on the real clock. A row of a button set walks the open Alert Groups
with a delivery in its Destination, or in any messenger Destination that follows the Organization, and runs the
dispatcher's re-render step without a lifecycle event: a Root message whose Desired state the set changed is edited,
Quietly, and the others keep their hashes, so a second run changes nothing. A row `team_evaluation` walks every open
Alert Group: it classifies the labels of the Alerts firing in it — those whose own status is firing, so that an Alert a
Snapshot fires again is left to that Snapshot's routing — with the classification of the Teams as of the batch's
transaction, adds the missing `alert_teams` rows and, through the dispatcher as the system transition `TeamsEvaluated`,
the missing `alert_group_teams` rows, each with a Quiet `team_joined` that re-renders the Root messages Quietly — the
rendering is marked as a change of configuration, so delivery publishes a Publication it revives and releases a held
Urgent Alert Group Quietly; it records no `unknown_team_value`, starts nothing, and leaves an Alert Group without a new
Team as it is, so a second run records nothing. Of an Alert Group a person resolved that is still in its Grace period it
only adds the `alert_teams` rows of the firing tails, which the end of the Grace period groups again with them. The
Alert Groups of a batch are changed in the order (Route, id), as those of a button set are. A row
`organization_message_settings` walks the Alert Groups that `team_evaluation` walks; each of its batches runs the
re-render step without a lifecycle event on the open ones, marked as a change of configuration, then evaluates the Teams
of its Alert Groups as a batch of `team_evaluation` does. The re-render goes first, so that the Routes' locks of the
re-render step are taken in one ascending pass over (Route, id); a Team that a new Team label brings then joins with the
Quiet `team_joined`, which renders its Alert Group again in the same transaction, and delivery stores the later Desired
state over the earlier one before any worker sees either, so a new Team label, which also writes a row
`team_evaluation`, edits each Root message once, whichever row runs first. A row `team_name` walks the open Alert Groups
with an `alert_group_teams` row of its Team and only runs the re-render step on them: the classification is per Team, so
new Team matchers saved with the name can bring only that Team, which those Alert Groups already have; a row whose Team
is gone (`team_id` null) is done. A row `route_message_settings` walks the open Alert Groups of its Route, as a row
`route_message_labels` does, and only runs the re-render step on them; neither needs a barrier, since grouping holds
the Route `FOR SHARE` until the Snapshot commits and the update of the Route takes it `FOR UPDATE`. A row
`organization_links` walks every open Alert Group of the Organization and only runs the re-render step on them: the
links of each are computed from its labels, so the run cannot tell which a change of a rule or a table reaches, and
delivery edits only the Root messages whose Desired state, and so whose links, changed. A row `team_destinations`
walks the open Alert Groups that a row `team_name` walks, runs the re-render step on each without a lifecycle event,
marked as a change of configuration that may grow the reach by the Team's entry of
the row's Destination (`destination_id`, null for a row that only removes), so delivery publishes it Quietly in that
Destination when that entry reaches it now and it is not there, and nowhere else, and then gives the final edit to
each delivery
whose `entries` hold an entry of the Team when no entry of its Route or, while the Route delivers to the Teams, of one
of its Teams still names that Destination (C-26.FR-6); a second run changes nothing. It needs no barrier: the Team's
membership lock orders the save against the Snapshots that read its entries. A save inserts no second row while one
of the same Team and Destination is still unclaimed. A row `user_name` or `account_links` walks the open Alert Groups
whose footer names its User — `owner_user_id` while acknowledged, `snoozed_by_user_id` while snoozed, and its rows of
`alert_group_assignees` while firing, in a branch of their own through `alert_group_assignees_user_idx`, ordered by id,
limited to the batch and distinct, since two chains can each make the User an Assignee — and a row
`service_account_name` those with its Service account in `snoozed_by_service_account_id`, and each only runs the
re-render step on them, so delivery edits only the Root messages whose footer changed: the Desired state of a Root
message stores the footer of every identity space, and the adapter writes the one of the Destination's Connection when
it sends, so that an edit queued before a change of the Connection and sent after it is right, but its hash covers only
the footer of the Destination's identity space, so a link in another space edits nothing there. A rendering whose hash
is the stored one but whose message differs in the footers of other spaces writes `desired_text` and
`desired_payload` without a new version, state or due time (`RefreshDesiredMessage`), so a later send after a change
of the Connection writes the new space's footer as it is now; a rendering without a footer has a stored message
without one, so it reads nothing. When the stored message, read after the delivery's lock in the identity space of the
Destination as it is then — a change of the Connection may have committed after the rendering read the Destination —
differs from the rendering there, and its Root message was published or its Publication started and is still
pending, the delivery is due again: a send after a change of the Connection, before the re-render of a link change
ran, may have shown a footer of the new space that is no longer right. Enqueue makes it due Quietly and asks
`SetDesired` for `configuration_only`, whatever rendering found it, and `SetDesired` sets the mark as for any edit of
configuration, only on a delivered row or a pending row that had it; the gain of a Destination by a Route (`join`)
makes it due as it makes its own changes, Quietly and without the mark. `desired_hash` is then the repair hash of the
rendering's hash for the new `desired_version`, which no rendering yields and no earlier send carried, so that the
worker, which takes a delivery whose `actual_hash` is `desired_hash` as delivered, edits it even when a call in
flight records the hash it was sent with, or two repairs come before the send; a rendering takes the repair hash of
the stored version as its own hash, so it edits nothing more. A Root message that was never shown is only
refreshed. A row `destination_connection` walks the open
Alert Groups that a row `destination_buttons` walks and only runs the re-render step on them, so delivery edits, once
and Quietly, each Root message whose footer reads otherwise in the new space and leaves the others. It needs no
barrier, as for a button set: a Snapshot locks its Alert Group before it reads the Destination, so the batch waits for
one that read the old Connection, and an Alert Group a Snapshot creates meanwhile is rendered with the footer of every
space. A save inserts the row only when the Connection changes and with it the identity space — every Telegram
Connection shares one — and not when the button set changes in the same save, whose row `destination_buttons` walks
the same Alert Groups; it inserts one each time. A change of a User's
display name — a profile update, an update by an Admin, the pseudonym of a deletion — inserts `user_name`, a new,
replaced, changed or removed Account link `account_links`, and a rename of a Service account `service_account_name`,
each in the transaction of the change and none while a row of the same person is still unclaimed (`user_name` and `account_links`
count as one, as both render the name and the links as they are when the row runs). Each batch of the three kinds
waits for the Snapshots in flight under the lock of the evaluation, as `team_name` does, since a Snapshot that reopens
an Alert Group gives it back its Owner or snoozer without a lock of that person's row; the Commands that make a footer
name someone, Acknowledge, Snooze and Resolve, lock that User's or Service account's row `FOR SHARE` before the
Alert Group, and the changes lock it before they insert, so a change either waits for the Command and then sees its
Alert Group, or the Command renders after the change. The re-render step of every batch, and every batch of
`team_evaluation` and `organization_message_settings`, takes the membership locks of the batch's Routes, then of their
Teams and of the Teams the evaluation brings, shared and in id order, before its first change.
Each batch of `team_evaluation`, `organization_message_settings`, `team_name`, `organization_links`, `user_name`,
`account_links` and `service_account_name` takes the transaction advisory lock of the class `0x6d75_0008` (`db.TeamEvaluationLockClass`, keyed by `hashint8` of the
Organization) exclusively before it lists its Alert Groups, and routing takes it shared before a Snapshot reads the
stamp of the classification, holding it until the Snapshot commits: a Snapshot that read the Teams, the settings, the
names or the Link rules and Lookup tables before a save commits the Alert Groups it creates or changes before the
batch lists them, so none is missed. The outcome of a Page that reached someone (`SettlePage`), who may become an
Assignee whom the footer names, takes it shared the same way before it locks its Alert Group, so a batch of
`user_name` or `account_links` lists the Alert Groups of the Assignees such an outcome makes; it does not lock the rows
of the people, since the changes of a User lock the active Admins in id order before the User. The cost is a stall
of Snapshot processing and of the settling of Page outcomes, never of ingestion: while a batch holds the lock, the
processing of every new Snapshot of the Organization, and the settling of each such outcome, waits at its shared
lock for the length of the one transaction of the batch, which locks, classifies and renders at most 50 Alert Groups (the batch size); the received Snapshots, already stored, are processed
in order once it commits, and a run of many batches stalls them once per batch, with the gaps between batches free. A save inserts no second row while one
`team_evaluation` row of the Organization is still unclaimed (`leased_by IS NULL`): it locks that row `FOR UPDATE`, so
no worker claims it before the save commits, and its run classifies with every save before it. A row
`organization_message_settings` is inserted the same way while one of the Organization is still unclaimed, and a row
`team_name` while one of the same Team is, a row `organization_links` while one of the Organization is, a row
`user_name` or `account_links` while one of either kind of the same User is, a row `service_account_name` while
one of the same Service account is, a row `route_minimum_severity` while one of the same Route is, and a row
`route_message_labels` or `route_message_settings` while one of either kind of the same Route is: the run renders with
the settings, the name, the rules, the tables, the links and the Route as they are then.

The rows of a Maintenance window's moments (migration 0064, C-34.FR-16) are written by `internal/maintenance`: a row
`maintenance_window_keep_back` walks the open Alert Groups that the window's object covers, published or not — those
of its Route; those with an Alert of its Integration; those with its Team among their Teams —, and a row
`maintenance_window_release` walks the Alert Groups that `alert_group_maintenance_windows` lists for the window and
decides each again. The worker of every replica claims both kinds and walks them in batches like every kind; each
batch locks the window's object (the Integration `FOR KEY SHARE`, the Route or the Team `FOR SHARE`), then the window
`FOR SHARE`, then its Alert Groups by id, and a keep_back row or a `window_changed` row whose window is no longer
active is deleted without effect, the release row of that end deciding what the window kept back; the last batch of a
release row walks again while an Alert Group still lists the window. An Alert Group that stays kept back while its
windows changed — a window started or stopped among them, or a `window_changed` row moved the end of one — is
rendered again without a lifecycle event and hinted, so that the time on its Root messages follows (C-34.FR-11);
nothing of it is saved. `cause` is null on every row but a release row, which has `window_ended` (its end),
`window_closed` (its early close), `window_changed` (the end of an active window moved, or `urgent_passes` turned on
in it) or `window_deleted` (the deletion of its object), as `open_group_updates_cause_check` requires; a
`window_changed` row releases only the Urgent Alert Groups that every window keeping them back lets through, and leaves
one that another window stopped keeping back, with its windows, to the release row of that window, which names it.
`affected_count`, 0 when inserted, counts the Alert Groups its batches changed. The `requested_at` of a
`window_changed` row is the window's `updated_at` at the change it covers, not the time of the request that inserted
the row: a batch that finds the window changed since — a later change found the row waiting and inserted none — walks
again from the first Alert Group and stores the new `updated_at` in `requested_at`, so that no Alert Group keeps the
end of the earlier change. Such a restart moves the row behind the rows requested in between in the claim order
(`ORDER BY requested_at, id`), which matters only when a batch fails or the lease is lost and the row is claimed
again, since a replica runs the batches of the row it claimed until the row is done. Every insert is
`ON CONFLICT DO NOTHING` against the unique partial index `open_group_updates_maintenance_window_key` on
`(maintenance_window_id, kind, coalesce(cause, ''))`, so a moment inserted twice while its row waits leaves one row,
and a release row of another cause is a row of its own; once a row's last batch has deleted it, the same moment can
insert it again. `maintenance_window_id` cascades from the window (`ON DELETE CASCADE`); the retention of ended
windows deletes a window only once none of its rows waits, so that a queued release is never dropped with it.

Every walk also takes the resolved Alert Groups of its scope whose final edit still waits, those with a `pending`
delivery — in its Destination for `destination_buttons` and `destination_connection`, in a Destination that follows
the Organization for `organization_buttons`; for `user_name` and `account_links` those its User resolved
(`resolved_by_user_id`), for `service_account_name` those its Service account resolved — so that the final edit shows
the change. Each batch lists them in a second branch of a `UNION`, from the pending deliveries after the cursor in the
order of their Alert Group through the partial index `deliveries_alert_group_pending_idx` (migration 0054), looking
up the Alert Group of each by its primary key in a `LATERAL` subquery with `LIMIT 1`, each branch ordered by id and
limited to the batch, so that the branch of the open Alert Groups keeps its own plan. The cursor is on the delivery
(`p.alert_group_id > @after_id`), so that the index scan starts there under custom and generic plans alike; as a plain
join, PostgreSQL merged the pending deliveries with `alert_groups_pkey` walked from the cursor, every resolved Alert
Group up to the first one whose final edit waits. Delivery renders such an Alert Group only in the
Destinations where its delivery is still `pending`, checked again under the delivery's lock, Quietly and keeping the
final edit's place in the claims: a final edit that went out is not sent again, a delivery `not_delivered`,
`withheld`, `deleted_in_messenger` or `retired` is not revived, no Destination is added, and the Timeline records
only what the re-render of an open Alert Group records. `route_minimum_severity` and `team_evaluation` leave a
resolved Alert Group as it is, and `team_destinations` leaves it out, as it neither grows nor ends the reach of one.
Resolve, which makes the footer name who resolved, locks that User's or Service account's row `FOR SHARE` before the
Alert Group, as Acknowledge and Snooze do.

**Bridge events** (C-22.FR-11) are claimed rather than queued: the poller and the push callback hand each event to
one handler, which runs it in a transaction that holds a transaction advisory lock of the class `0x6d75_0007`, keyed by
`hashtext` of the Connection's id and the event id, then looks the id up in `bridge_events_seen`:

```sql
SELECT pg_advisory_xact_lock(1836384263, hashtext(format('%s/%s', $connection_id, $event_id)));  -- 0x6d75_0007
SELECT EXISTS (SELECT 1 FROM bridge_events_seen
                WHERE org_id = $1 AND connection_id = $2 AND event_id = $3);
-- not seen: the event's Command runs through the dispatcher in its own transaction, then
INSERT INTO bridge_events_seen (org_id, connection_id, event_id, seen_at) VALUES ($1, $2, $3, $business_now)
    ON CONFLICT DO NOTHING;
```

A second copy of the event — a push retried while the first runs, or an overlapping poll — waits on the lock and then
finds the id. The claim holds no row lock the dispatcher takes; a crash between the Command and the insert repeats the
Command once on redelivery, which the dispatcher's preconditions turn into a refusal or a no-op (ADR-0017).

**Calls through Notification gateways** (C-30.FR-4, migration 0034): the gateway sender of every replica claims the due
calls — waiting for their first attempt or being retried — critical first, in one statement:

```sql
WITH due AS MATERIALIZED (
    SELECT id FROM gateway_calls
     WHERE org_id = $1 AND state IN ('waiting', 'sending') AND next_attempt_at <= $business_now
       AND (lease_until IS NULL OR lease_until <= $real_now)
     ORDER BY critical DESC, next_attempt_at, id LIMIT $n
       FOR NO KEY UPDATE SKIP LOCKED)
UPDATE gateway_calls c SET lease_owner = $owner, lease_until = $real_now + lease FROM due
 WHERE c.org_id = $1 AND c.id = due.id;
```

For direct messages the dispatcher locks the Alert Group, then rule runs and then waiting messages by id
(`direct_messages_group_idx`). Send and edit claims use `direct_messages_due_idx` and `direct_messages_edit_due_idx`.
The partial unique `direct_messages_lease_key` allows one lease per Organization, Connection and User. Reclaim
an expired lease with a fresh `lease_owner` and guard completion by the owner and the real-clock `lease_until`.
The other times use the business clock. `direct_messages_person_idx` supports the spacing check by `sent_at`.
Direct message sends come between Urgent Root messages and their configuration edits, critical first and
then by `next_attempt_at` and id. Claim one head per person and Connection, skipping locked rows. Before HTTP,
lock the Alert Group, its direct message and then the Connection bucket. On first use create the bucket only
for an eligible send. Read current settings, the run, the person, the Account link and the chat hold after
the bucket lock. On a terminal refusal, roll back to a savepoint just before the bucket lock. The
dispatcher can then re-render the Root message without reversing the order of delivery and bucket locks.
Keep the earlier Alert Group and message locks. Check the lease and the one-second interval. Recheck whether a critical
Page became due after a warning was claimed. Take a Connection token and commit before HTTP. To record the
result, lock the Alert Group before the message and check the lease again. After success, move that person's
other waiting messages on the Connection to at least one second after the send. Leave leased or locked rows
alone. A row queued concurrently checks the interval on its own attempt. A refused Connection token
moves the same waiting set to at least the token deadline plus `TokenMargin`. Before taking a token,
a newly arriving warning observes a waiting critical Page's shared delay on the same Account link.
The retry after a provider error belongs to the individual Page and only has priority when due.
When a later shared deadline replaces it, clear `last_error_class` as on a limiter refusal. Preserve
any longer provider retry, the attempt count and `first_failed_at`.

A waiting call whose previous call is still being sent has no `next_attempt_at` and is never claimed; the end of that
call sets its `not_before` and `next_attempt_at` to the end plus `gateway.combine_window`. Lock order: the Alert Groups
by id (the dispatcher's lock, with what its re-render step locks after it), then the transaction advisory lock of class
`0x6d75_000b` (`db.GatewayCallLockClass`, keyed by `hashtext` of the Organization, the Connection and the User), then
that person's `gateway_calls` by id — the call that ends before the call waiting behind it — then
`gateway_call_items`, then the gateway's `rate_limit_buckets`. A Page runs in its caller's transaction after the Alert
Groups that transaction holds, takes the advisory lock and then joins the waiting call or inserts one; a caller takes
every Alert Group it locks before its first Page: the dispatcher's `ChainStep` queues the calls of a step's Pages after
its dispatches. A transaction that Pages several people takes their advisory locks in the order of the gateway's
Connection and then the User, so that two steps calling the same people never wait for each other's locks. The preparation of an attempt takes the advisory lock, the call, drops the stopped items and takes the
limiter token, reading the Alert Groups' status and their runs unlocked; the end of a call — accepted, Not delivered,
or dropped once every Alert Group of it stopped — settles the Pages that joined it through the dispatcher first
(`SettleCall`: the Assignees of an accepted call, `page_not_delivered` of one Not delivered) and then takes the
advisory lock and the call, in one transaction; a drop that then finds an Alert Group firing again rolls back and makes
the call due at once. Explicit locks of `gateway_calls` are `FOR NO KEY UPDATE`,
since the foreign-key check of a new item takes `FOR KEY SHARE` on its call. The test
`TestNotDeliveredAgainstPageLockOrder` (`internal/gateways`) shows the deadlock (40P01) the reversed order makes.

## 6. Partitions and retention

| Data | Table | Partitioning | Kept | Removed by |
|---|---|---|---|---|
| Stored Snapshots and bodies | `stored_snapshots`, `snapshot_bodies` | daily (UTC) | `retention.stored_snapshots`, 14 days | dropping both day partitions |
| Timeline entries | `timeline_entries` | monthly (UTC) | `retention.alert_details`, 90 days | dropping the month |
| Delivery events | `delivery_events` | monthly | `retention.alert_details`, 90 days | dropping the month |
| Audit log | `audit_log` | monthly | `retention.audit_log`, 1 year | dropping the month |
| Alerts inside Alert Groups | `alert_group_alerts` | — | 90 days after the firing ended | batched `DELETE` |
| Steps of the runs of Escalation chains | `escalation_run_steps` | — | `retention.alert_details`, 90 days after their Alert Group resolved; hidden from "How it went" from then on | batched `DELETE` in the Leader task `alert_group_retention`, after the Alerts inside Alert Groups; the cascade from the run and its summary row too |
| Alerts view (resolved fingerprints) | `alerts`, `alert_presences` | — | 90 days after resolution | batched `DELETE` (cascades) |
| Alert Group summary rows | `alert_groups` | — | `retention.alert_group_summaries`, 2 years after resolution | batched `DELETE` (cascades Notes, deliveries, timers, queues) |
| Notes | `notes` | — | as long as their summary row | the cascade from the summary row; never the details purge |
| Calls through Notification gateways | `gateway_calls`, `gateway_call_items` | — | items as long as their Alert Group; the text of a call until it ends; an ended call until it has no item left | the cascade from the summary row for the items; then batched `DELETE` of the ended calls without items in the same Leader task `alert_group_retention` |
| Thread replies and outgoing webhook events | `thread_replies`, `webhook_events` | — | while needed (pending), then `retention.alert_details` after they were created, also while their Alert Group stays open; a Page keeps the types of the Destinations of its replies (`pages.destination_types`, migration 0058), which "How it went" and the Timeline still name after the replies are deleted | batched `DELETE` of the sent, dropped, delivered and Not delivered rows in the Leader tasks `thread_reply_retention` and `webhook_event_retention` |
| Deliveries of Alert Groups (the delivery state and the Root message's record) | `deliveries` with `alert_group_id` | — | `retention.alert_details` after their Alert Group resolved and after their last change, and longer while a worker still needs one: pending, under a lease that has not run out, or with a Thread reply collecting or pending; hidden from the Alert Group page once its details are removed | batched `DELETE` in the Leader task `alert_group_retention`, with their Thread replies by cascade; the cascade from the summary row for the rest. An Unresolve after that publishes a new Root message in each Destination its Route and Teams name then, instead of editing the old one |
| Deliveries of Storm summaries | `deliveries` with `storm_id` | — | as long as their Storm | the cascade from the Storm; no retention removes Storms yet |
| Short-lived state | sessions, OIDC requests, setup links, link requests, throttles, Telegram copies, handled Bridge event ids, stale replicas | — | until expiry; sessions `auth.session_prune_after` after they ended, throttles `auth.signin_throttle_prune_after` after the last failure, setup links `auth.password_setup_prune_after` after they expired, Account link requests `account_link.request_prune_after` after they expired, `bridge_events_seen` `bridge.event_dedup_window` after `seen_at` | batched `DELETE`; the hourly Leader task `short_lived_pruning` for sessions, throttles and setup links, each later short-lived table added by its story |
| Maintenance windows | `maintenance_windows` | — | a planned window until its deletion or its object's; an ended window `retention.audit_log`, 1 year, after its end, once its release is done: `released_at` set and no work row waiting (C-34.FR-3) | batched `DELETE`, 1,000 rows per statement until a batch comes back short, by the hourly Leader task `maintenance_window_retention`, also when the development clock moves; its timers by cascade |
| Request log | `request_log` | — (bounded per owner; ADR-0006 keeps partitions for tables that grow with their retention period) | the newest `request_log.max_records` of each Connection, each outgoing webhook Destination and the records without an owner, none older than `request_log.max_age` | batched `DELETE`, 5,000 rows per statement until a batch comes back short, by the Leader task `request_log_pruning` every minute and when the development clock moves |

**Partition maintenance** is runtime work, never a migration ([ADR-0006](../adr/0006-postgresql-only-storage-and-queues.md),
C-02.FR-11). At startup, under the migration advisory lock and before serving, and then hourly on the Leader, Muster
creates the partitions it will need — daily partitions for today and the next 7 days, monthly partitions for this and
the next 2 months — named `<table>_pYYYYMMDD` or `<table>_pYYYYMM`, with UTC boundaries:

```sql
SET lock_timeout = '2s';  -- retried on the next run instead of queueing behind long transactions
CREATE TABLE IF NOT EXISTS stored_snapshots_p20261010 PARTITION OF stored_snapshots
    FOR VALUES FROM ('2026-10-10 00:00:00+00') TO ('2026-10-11 00:00:00+00');
CREATE TABLE IF NOT EXISTS snapshot_bodies_p20261010 PARTITION OF snapshot_bodies
    FOR VALUES FROM ('2026-10-10') TO ('2026-10-11');
```

Retention drops a partition when its whole range is older than the period, after detaching it without blocking
writers (`DETACH ... CONCURRENTLY` runs outside a transaction block; PostgreSQL 14+):

```sql
ALTER TABLE stored_snapshots DETACH PARTITION stored_snapshots_p20260919 CONCURRENTLY;
DROP TABLE stored_snapshots_p20260919;
```

Consequences: daily partitions keep the 14-day promise within a day; monthly partitions keep data between 90 and about
120 days ([ADR-0006](../adr/0006-postgresql-only-storage-and-queues.md) accepts this for monthly data). The API hides
what is past its period, so behaviour does not depend on when a partition is dropped: an Alert Group whose
`resolved_at` is older than `retention.alert_details` is shown as its summary ("details removed"), even while rows of
its last month still exist. There is **no `DEFAULT` partition**: a row without a partition fails loudly (`23514`)
instead of landing in a default partition that would later block creating the partition for its range. Muster creates
partitions days and months ahead, so this only happens if partition maintenance is broken — which `MusterNoLeader`
covers. Every Leader task is idempotent (`IF NOT EXISTS`, drops of what exists), so two overlapping Leaders are harmless
([ADR-0007](../adr/0007-active-replicas-with-advisory-lock-leader.md)).

**Batched deletes** run on the Leader for the unpartitioned tables, in small batches (for example 5,000 rows per
transaction by primary key ranges) so that no long transaction holds locks or bloats the tables. The cutoffs come from
`organizations.retention_*`; the `CHECK` that summaries outlive details keeps the cascade order right.

**Alert Group retention** (S-029) is the hourly Leader task `alert_group_retention`, which also runs when the
development clock moves. Per Organization, at one business time, it deletes first the `alert_group_alerts` rows that
ended `retention.alert_details` ago, then the `alert_groups` resolved `retention.alert_group_summaries` ago, 5,000 rows
per statement (`FOR UPDATE SKIP LOCKED`) until a batch comes back short; their Notes, timers, deliveries and queue rows
go by cascade, and so do the items of the calls through Notification gateways about them. The same task then deletes,
in batches of 5,000 at the same business time, the `deliveries` of the Alert Groups resolved `retention.alert_details`
ago and last changed before then (`DeleteExpiredDeliveries`, in the `delivery` package that owns them, counted with the
details), skipping those a worker still needs — `pending`, under a lease that has not run out on the real clock
(`lease_until` after the real time the task passes; a lease that ran out, kept by a withheld Publication or by a
replica that stopped, holds nothing, as no worker claims a delivery that is not pending) or with a Thread reply
`collecting` or `pending` — and rows another transaction holds; their Thread replies go by cascade. A delivery that an
Unresolve makes pending meanwhile is checked again on its new row and kept. With them goes the Root message's record:
the Alert Group page no longer shows the delivery state, and an Unresolve after that publishes a new Root message in
each Destination its Route and Teams name then, instead of editing the old one. The query walks `deliveries_retention_idx` (migration 0055) by
`updated_at`: the rows before the cutoff are almost all deleted, so a run reads few more than it deletes, where a walk
of the Alert Groups resolved before the cutoff read every summary row kept for `retention.alert_group_summaries`
(1.4 s per run for 640,000 of them on the development PostgreSQL, against 10 ms through the index). A final edit after the resolution defers its
delivery by as long. Then it deletes, in batches of 5,000 at the same business time, the ended calls without an item
left (`PruneEndedCalls`); their texts,
which named the Alert Groups, were cleared when they ended. Two references between summary rows have no cascade: `firing_again_after_id` becomes null when the
earlier Alert Group goes (migration 0003; the later one loses the notice `firing_again_after_manual_resolve`), and a
summary row that an Alert of another Alert Group still names in `moved_to_alert_group_id` waits until that row's
details are deleted — which, as the move happened while the target was open, is by the same run or an earlier one. The
reads hide the details of an Alert Group resolved `retention.alert_details` ago whether or not the rows are gone yet.

**Foreign keys and partitions.** Partitioned tables reference only `organizations` by foreign key. Their other
references — `alert_group_id`, `integration_id`, `destination_id`, actors and tokens — are kept by their single writer:
the Timeline is written by `groups` in the same transaction as the Alert Group it describes, delivery events by delivery
for rows that exist, the Audit log for Users and tokens that are never hard-deleted, and details are always removed
before their summary rows. A foreign key from a partitioned table would make every monthly partition creation lock the
referenced hot table (`alert_groups` is updated constantly) and would make deleting summary rows check every partition.

## 7. Decisions and alternatives

- **`alerts` and `alert_group_alerts` are not partitioned.** An Alert Group lives as long as any of its Alerts fires —
  informational Alerts fire for weeks or months — so dropping a time partition would delete the state of Alerts that
  still fire. These two tables are current state plus a bounded tail: 10,000 active Alerts (NFR-1) plus the firings that
  ended in the last 90 days. They are pruned by batched deletes of rows that ended long enough ago. Alternatives
  rejected: partitioning by the end time with open rows in a `DEFAULT` partition (every resolution moves a row between
  partitions, which breaks `FOR UPDATE` under concurrency), and moving open rows forward before each drop (the same row
  movement, done in bulk by the Leader).
- **Bodies de-duplicated by hash within a day** ([ADR-0006](../adr/0006-postgresql-only-storage-and-queues.md) leaves this
  to the schema). Repeats of an Alertmanager group and the copies of an HA pair are byte-identical, so a body is stored
  once per Organization and day; the day key keeps de-duplication inside one partition, so dropping a day is still a
  plain `DROP`. Cost: one `INSERT ... ON CONFLICT DO NOTHING` per webhook and a join on reads.
- **Internal alerts need no table of their own.** Their state is the `alerts` rows of the built-in Integration,
  deduplicated by fingerprint through its unique key. Raises and resolves enter processing as Stored Snapshots of the
  built-in Integration with `source = 'internal'`, so they are processed by the same worker, in order, under the same
  per-Integration lease — no second path that could race with itself — and they are visible and replayable like any
  Snapshot. The registry itself (name, labels, condition, runbook) is code ([ADR-0014](../adr/0014-metrics-and-logging-policy.md)).
- **The liveness clock** (4.7) replaces bookkeeping of pause intervals per Integration: one counter makes "time without
  a live Heartbeat never counts" a property of the data, and Muster's own downtime with it once that is longer than the
  Heartbeat timeout; a shorter downtime counts, which C-06.FR-9 accepts.
- **Text with `CHECK` instead of `ENUM`**, for expand/contract migrations (section 1).
- **One open Alert Group per Route and key, kept through a Grace period and a Route deletion** (C-09.FR-5, FR-19). Two
  flows of C-09 could otherwise make a second open Alert Group with the same key: the Alerts still firing when a Grace
  period ends, after a new Alert with that key already started an Alert Group within it; and the open Alert Groups of a
  deleted Route moved to a Default route that has its own open Alert Group with the same values. Chosen (4.9): the
  Alerts at the end of a Grace period are grouped like newly firing ones — join, reopen, and only then a new Alert
  Group marked "firing again" — and a moved Alert Group carries `moved_from_route_id`, which the predicate of
  `alert_groups_open_key` leaves out and a `CHECK` keeps without a Reopen window, so it only drains. Rejected: dropping
  the uniqueness (grouping would have to choose between two open Alert Groups), merging a moved Alert Group into the
  Default route's one (two `#N`, Owners and Timelines in one), and hashing the former Route into the moved Alert
  Group's `group_key_sha256` (the same effect, hidden in a value that would no longer mean "the key").
- **Policy fields of a Route as columns, Matchers as a child table**, rather than JSON: typed and checked, all present
  from the first migration (C-08.FR-1). Request templates of outgoing webhooks, Mention settings, severity mappings and OIDC
  group mappings are `jsonb`: they are value objects that are always read and written whole and never queried inside.
- **Notes in a table of their own**, not in the partitioned Timeline: a Note is kept as long as its summary row (two
  years by default), while Timeline months are dropped after `retention.alert_details`. An unpartitioned table — Notes
  are few — deleted by cascade with the summary row keeps the detail purge a plain partition drop; the Timeline view
  merges Notes by time, like delivery events. Rejected: partitioning the Timeline by kind first and by month second (a
  second partition scheme for one low-volume kind), and deleting rows instead of dropping months.
- **Shared limiter buckets** (`rate_limit_buckets`): limiters per Destination and Connection hold across replicas
  ([ADR-0005](../adr/0005-delivery-as-desired-state-reconciliation.md)); in-process buckets would let two replicas send
  twice the documented rate.
- **One table for each of Connections, Destinations and API tokens**, with per-type columns, `CHECK` constraints and
  type-checked composite foreign keys, rather than a table per subtype: one query per lookup, and `sqlc` maps it to one
  struct.
- **No `pg_partman`, no other extensions.** `pg_trgm` is a trusted contrib extension since PostgreSQL 13, available on
  managed PostgreSQL; the down migration leaves it in place because it may be shared.

## 8. Validation

A throwaway spike in a scratch directory — no Docker daemon was running, so real PostgreSQL server binaries
(`embedded-postgres` builds of **17.10** and **14.23**) were run on loopback with a scratch data directory, then
stopped:

- **`up → down → up`** passes on both versions: 269 objects after `up`, 0 after `down`, 269 after the second `up`; a
  third cycle with runtime partitions present also passes (dropping a parent drops its partitions).
- **Smoke checks** (both versions): partitions created as the Leader would, `DETACH ... CONCURRENTLY` + `DROP`; 60
  expected rejections all raised with the right SQLSTATE — a second Default route, a second open Alert Group for the
  same Route and key, a Reopen window on an Alert Group moved to the Default route, an Alert in two Alert Groups, an
  Owner that is not a User, inconsistent snooze and resolution states, a Snooze without its snoozer, a `public_id` in
  lower case, with another type's prefix, with a letter outside the alphabet or of the wrong length, a token whose
  prefix contradicts its kind, an account with both a password and an OIDC identity, an OIDC identity linked to a second
  account, an issuer without a subject, a link request without its web session, a sign-in request that links, an offline
  token on a local account, without its key id or kept on a disabled user, a second re-check row for one user, Timeline
  kinds and Mention names, a Note in the Timeline table, a Note by the system or from a messenger, a Note of an unknown
  Alert Group, an outgoing webhook that is not deleted losing its Signing secret, a CLI Audit entry without `--actor`,
  `UPDATE`/`DELETE`/`TRUNCATE` on the Audit log (also on a partition created after the triggers), a row with no
  partition, a Telegram link through a Mattermost Connection, a second account in one identity space, the canary not
  matching the active key, retention periods in the wrong order. `#N` stays gapless after a rolled-back increment; an
  Alert Group moved to the Default route stays open, and opens again after an Unresolve, beside the Default route's own
  open Alert Group with the same key; a duplicate body is stored once; a Telegram Destination is stored with its channel
  alone; a deleted outgoing webhook keeps its row with its secrets wiped; linking an identity wipes the password in the
  same update, and an Admin's conversion removes the identity of an account created through OIDC; an OIDC user's offline
  token is listed in `encrypted_values`; a due `oidc_checks` row is claimed with `SKIP LOCKED` and a lease and is not
  claimable again meanwhile; a refusal ends the user's sessions and wipes the token. Retention order: dropping the
  Timeline month and deleting the ended Alerts leaves both Notes of an Alert Group; deleting its summary row then
  removes the Notes, deliveries, webhook events and timers by cascade.
- **Plans**: the delivery, timer, ingestion and webhook head-of-line claims use their indexes; with 200,000 summary
  rows, text search uses both trigram indexes, label filters the `jsonb_path_ops` index, `#N` the unique index, grouping
  the open-key index and the default tab the partial open index; the Notes list uses `notes_group_idx` and the OIDC
  re-check claim `oidc_checks_due_idx`.
- **squawk 2.66.0**: `0001_init.up.sql` — 0 issues (`--pg-version` 14 and 17). `0001_init.down.sql` — only
  `ban-drop-table` (56, one per table), inherent to reverting the initial schema; CI should lint `*.up.sql` only (or
  exclude that rule for down files).

Not run: `sqlc` (not installed in the spike); the schema avoids constructs it cannot read (no domains, no composite
types, no `ENUM`s).

## 9. Resolved design questions

Questions that came up while designing the schema, and how the design documents now answer them.

1. **Alerts inside Alert Groups are not partitioned**: batched deletes remove them
   ([section 7](#7-decisions-and-alternatives)), and [`architecture.md`](../architecture.md) §6 says the same.
2. **Label filters on Alert Groups** match the common labels — labels every Alert of the group has with the same value —
   which also works on summary rows after the Alerts are removed (C-09.FR-13, `LabelMatchers`).
3. **Retention order** — `retention.alert_group_summaries` must be at least `retention.alert_details`; otherwise the API
   answers `422` with `retention_order` (C-20.FR-1, `RetentionSettings`), and the `CHECK` backs it.
4. **Limiters** per Destination and per Connection are shared by all replicas through `rate_limit_buckets` (ADR-0005,
   C-11.FR-3).
5. **Webhook `sequence`** is the Alert Group's lifecycle event number: monotonic, with gaps, and not starting at 1 for a
   Destination added later; receivers rely only on "greater means newer" (C-15.FR-2).
6. **Deleting a Destination** is a soft delete: final edits, then its secrets are wiped; a deleted Destination does not
   use its Connection, and deleting the Connection abandons pending final edits as Not delivered (C-11.FR-14,
   C-13.FR-6).
7. **Internal alerts** enter processing as synthetic Stored Snapshots of the built-in Integration with
   `source = 'internal'`, listed with its other Stored Snapshots (C-06.FR-14).
8. **Local sign-in** is always available; there is no switch and no column for it (C-03.FR-24).
9. **Time to acknowledge** runs from the start to the first acknowledgement (`first_acknowledged_at`); Takeover,
   Unacknowledge and Reopen do not change it, and never-acknowledged Alert Groups are left out (C-09.FR-15).
10. **Notes** are kept as long as the summary row, in the table `notes`, and deleted with it; the detail purge never
    removes them (C-09.FR-16).
11. **"Snoozed by"** is a column of `alert_groups`, set by Snooze and cleared when it ends, exposed read-only as
    `AlertGroup.snoozed_by` (C-12.FR-1).
12. **Logins** are case-insensitive: stored as entered, compared lowercased for uniqueness and sign-in (C-03.FR-3).
