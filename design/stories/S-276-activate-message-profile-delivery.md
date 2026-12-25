---
id: S-276
title: "Activate profiles and reconcile existing Root messages (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-301, S-270, S-271, S-272, S-273, S-256, S-239]
covers: [C-44.FR-22, C-44.FR-31, C-44.FR-32, C-44.FR-34, C-44.AC-22, C-12.FR-1, C-12.FR-6]
files_touched:
  - internal/slack/profile.go
  - internal/slack/profile_test.go
  - test/e2e/mention_kinds_test.go
  - test/e2e/telegram_test.go
  - test/e2e/slack_test.go
  - test/e2e/bridge_test.go
  - test/e2e/account_links_test.go
  - test/e2e/several_connections_test.go
  - test/e2e/assignees_test.go
  - internal/buttons/buttons.go
  - internal/buttons/buttons_test.go
  - internal/groups/commands.go
  - internal/groups/snoozepreset.go
  - internal/groups/snoozepreset_test.go
  - internal/delivery/presses.go
  - internal/delivery/presses_test.go
  - internal/mattermost/callback.go
  - internal/slack/layout.go
  - internal/slack/presses.go
  - internal/telegram/layout.go
  - internal/telegram/presses.go
  - internal/bridge/presses.go
  - internal/bridge/commands.go
  - test/e2e/profile_snooze_test.go
  - test/e2e/message_settings_test.go
  - test/e2e/attach_messages_test.go
  - test/e2e/mattermost_test.go
  - test/e2e/statistics_test.go
  - test/e2e/route_message_layout_render_test.go
  - test/e2e/team_evaluation_test.go
  - test/e2e/apply_legacy_message_changes_test.go
  - test/e2e/manage_message_profiles_test.go
  - test/e2e/maintenance_window_timers_test.go
  - test/e2e/maintenance_delivery_test.go
  - test/e2e/maintenance_release_test.go
  - test/e2e/leader_test.go
  - test/e2e/message_profile_size_budgets_test.go
  - test/e2e/message_profile_template_recovery_test.go
  - test/e2e/thread_presentation_test.go
  - web/e2e/statistics.spec.ts
  - web/e2e/route-message.spec.ts
  - web/e2e/route-message-layout.spec.ts
  - web/e2e/alert-group-page.spec.ts
  - web/e2e/support.ts
  - test/load/dashboard.go
  - test/load/main_test.go
  - internal/delivery/threads_test.go
  - internal/messages/default.go
  - internal/messageprofiles/projection.go
  - internal/messageprofiles/projection_test.go
  - internal/routing/messageprofiles_test.go
  - internal/api/messageprofiles_test.go
  - internal/runtime/runtime_test.go
  - internal/api/system.go
  - internal/groups/move.go
  - internal/delivery/editwindow.go
  - internal/delivery/enqueue.go
  - internal/messages/profiletemplates_test.go
  - internal/messages/profilethread_test.go
  - internal/bridge/delivery.go
  - internal/bridge/envelope.go
  - internal/bridge/profile_test.go
  - internal/mattermost/layout.go
  - internal/messages/profileheading.go
  - internal/db/db_test.go
  - internal/delivery/rounds_test.go
  - internal/gateways/calls.go
  - internal/integrations/integrations.go
  - internal/messages/templatefailures_integration_test.go
  - internal/routing/routes_integration_test.go
  - internal/delivery/profile_integration_test.go
  - internal/accountlinks/accountlinks.go
  - internal/connections/connections.go
  - internal/destinations/delete.go
  - internal/escalation/chains.go
  - internal/ingest/worker.go
  - internal/keyring/rotate.go
  - internal/links/lookup.go
  - internal/maintenance/windows.go
  - internal/notificationrules/rules.go
  - internal/outgoingheartbeat/sender.go
  - internal/teams/teams.go
  - internal/timers/worker.go
  - internal/tokens/tokens.go
  - internal/users/admin.go
  - internal/users/users.go
  - internal/db/claim_test.go
  - internal/delivery/gate_test.go
  - internal/delivery/worker_test.go
  - internal/delivery/pages.go
  - internal/timers/worker_test.go
  - internal/messages/render_test.go
  - design/stories/README.md
  - design/stories/S-287-mark-test-destinations.md
  - design/stories/S-288-editor-test-root-sessions.md
  - design/stories/S-295-retain-message-profile-versions.md
  - design/db/schema.md
  - internal/db/migrations/0095_profile_activation.up.sql
  - internal/db/migrations/0095_profile_activation.down.sql
  - internal/db/migrate_test.go
  - internal/db/profilewriter.go
  - internal/db/claim.go
  - internal/keyring/replicas.go
  - internal/keyring/replicas_test.go
  - internal/messageprofiles/query.sql
  - internal/messageprofiles/profiles.go
  - internal/messageprofiles/upgrade_test.go
  - internal/groups/query.sql
  - internal/groups/presentationchanges.go
  - internal/groups/presentationchanges_test.go
  - internal/groups/presentation_integration_test.go
  - internal/groups/presentationchanges_integration_test.go
  - internal/groups/presentation_test.go
  - internal/routing/query.sql
  - internal/routing/messageprofiles.go
  - internal/routing/routes.go
  - internal/organization/organization.go
  - internal/messages/templatefailures.go
  - internal/messages/profiletemplates.go
  - internal/messages/profilelinks.go
  - internal/messages/profilelinks_test.go
  - internal/delivery/delivery.go
  - internal/api/routes.go
  - internal/api/profile.go
  - internal/api/organization.go
  - test/upgrade/presentations_test.go
  - test/upgrade/legacy_test.go
  - test/upgrade/rolling_test.go
  - test/e2e/pin_alert_group_presentation_test.go
  - internal/runtime/runtime.go
  - internal/api/server.go
  - internal/runtime/bootstrap.go
  - internal/messageprofiles/upgrade.go
  - internal/groups/grouping.go
  - internal/groups/updates.go
  - internal/groups/presentation.go
  - internal/groups/dispatcher.go
  - internal/delivery/render.go
  - internal/delivery/rerender.go
  - internal/delivery/threads.go
  - internal/delivery/outcomes.go
  - internal/delivery/worker.go
  - internal/delivery/query.sql
  - internal/messages/render.go
  - internal/messages/replies.go
  - internal/messages/query.sql
  - internal/api/messageprofiles.go
  - test/upgrade/activation_test.go
  - test/e2e/compact_layout_test.go
  - test/e2e/bridge_layout_test.go
  - test/e2e/layout_preview_test.go
  - test/e2e/layout_test_message_test.go
  - web/e2e/route-message-layout-preview.spec.ts
  - test/load/main.go
  - test/load/profile_test.go
  - Makefile
  - api/openapi.yaml
  - api/embed_test.go
  - api/README.md
  - internal/api/problem.go
  - internal/api/server_test.go
  - design/prd/l1/defaults.md
  - test/e2e/bridge_layout_order_test.go
  - internal/delivery/storm.go
  - internal/delivery/storm_test.go
  - internal/delivery/storm_integration_test.go
  - internal/messages/message.go
  - internal/delivery/render_test.go
  - test/e2e/activate_message_profile_delivery_test.go
acceptance:
  - "[C-44.FR-22, C-44.AC-22] On both supported PostgreSQL test versions a mixed 0.2.5 upgrade resumes after interruption without a missing presentation. An addition and a resolution preserve each editable root ID and the correct Thread across all four channels."
  - "[C-44.FR-31, C-44.FR-32, C-44.FR-34, C-44.AC-22] An old write after the boundary cannot bypass the fence. A saved profile never bulk-edits previous messages. Old jobs, delayed success, unavailable edit windows, Attach, Detach, Reopen and later Destinations obey their original delivery rules."
verify: "make ci test-integration e2e upgrade-check"
operator_attention: false
issue: 1005
---

# S-276. Activate profiles and reconcile existing Root messages (BE)

## Scope

**IN**

- Activate profile-aware delivery only after all readers and writers are ready, legacy claims have drained and reconciliation is complete. The upgrade itself causes no sends. Subsequent Alert changes edit the original Root message through delivery.

**OUT**

- S-277 through S-281 supply the UI after activation. S-283 consolidates the acceptance evidence.

## Contracts

- After activation, a Root Snooze takes the duration, start of the working day, first day of the week and Organization time zone from the group's effective presentation. A linked User's current time zone still takes precedence. Recheck the live address, account, rights and button set. The current Bridge Text commands remain independent of the set. A different meaning at a signed index must never run the new choice. Page actions and the earlier reader keep their existing rules.
- Use the same signed action and key handling for a changed Root Snooze with an optional eight-byte revision. The old format is revision zero. The compact form stays within 64 bytes. Neither a change to another field nor activation alone changes the action.
- `getMe` and `updateMe` return the optional boolean `Me.message_profiles_ready`. Absent means false. Only committed activation makes it true. It confers no permission. The existing `getMessageProfileUpgradeStatus` and its counts still require `system-status:read`. Before activation, new operations and new input variants return 501. Legacy inputs keep their original permissions and output.
- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-22, C-44.FR-31, C-44.FR-32, C-44.FR-34, C-44.AC-22.
- `message_profile_upgrade`, `alert_group_presentations`, `open_group_updates`, `deliveries`, `thread_replies`, `Desired state`, `C-11`, `C-29.FR-2`, `C-38.FR-14`, `NFR-1 through NFR-3`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Correct this contract, the migration register, schema and API first. Expand with 0095. Regenerate the clients, server and queries. Check up, down and up on separate PostgreSQL 14 and 17 databases, the old and new registration cases and the previous API shape. Check that the driver applies 0095 and rejects a newer schema.
2. Protect every transaction that writes the guarded data, including short single-statement claims, renewal, provisioning, cleanup and shared template result processing. Test writer 2 with registration support still below 2. In Page tests distinguish transaction setup from writing Account link status, including failures and replays. Exercise competing transactions in both orders. Check all readiness predicates. Count live leases even on withheld and retired deliveries. Scan historical states outside the exclusive lock and check the observed revision, owners and deadlines under the lock. Drain a small final batch of individual groups under the lock. Release and retry on common changes, a larger tail or a changed lease revision and resume after rollback.
3. Connect the dispatcher, renderer, API and workers. Check readiness per request, including the optional settings and System status fields. Exercise movement with outstanding work, the original Thread path during backfill and notices captured on the active path. Verify the Storm glyph and attachment colour in the native formats. Advertise support 2 only with all paths ready. Test the real 0.2.5 upgrade and a fresh active installation separately. Preserve C-38 for earlier groups. Use profile blocks for new Compact and Detailed groups. Compare the legacy hash, the new blocks after restart and only the configured style change on a Storm summary.
4. Verify all four channels and the existing Route editor. Check the load reports and large-group fixtures independently. Finish with `make ci test-integration e2e upgrade-check`.

## Verification

Run `web/e2e/route-message-layout.spec.ts` on a fresh active server. Check the exact Compact block order in the fake Mattermost attachment text, the linked count of remaining firing Alerts and the empty field grid. Verify one Quiet edit of the same Root message per layout change, including the concurrent save and reset. A successful Root message template restores the grid on that post. Removing it restores the ordered text. Keep `TestRouteMessageLayoutRender` on `legacyLayouts` to verify the original grid during backfill.

Check TestSlackProfileFallback, TestSlack, TestSlackAccountLinks and TestMentionKinds for C-24.FR-4 and C-24.AC-15. Decode the posted JSON including escaped angle brackets. A Loud Root carries the exact chosen recipients once each in the top section and once each in the accessible text. Its attachment, including its fallback, carries none. A test keeps its marker in the fallback. Keep Quiet edits, Service names and retries unchanged.

Run TestMattermost, TestMattermostMessages, TestTelegram, TestSlack, TestBridgeBodyLimit, TestAccountLinks, TestBridgeAccountLinks, TestSlackAccountLinks, TestSeveralConnectionsTelegramSameChat, TestMentionKinds and TestAssignees on a fresh active server. Repeat each with its Legacy suffix on an isolated server in backfill. Compare native headings, fields, escaping, dates, links, accessibility text, edits, fallback and omitted Alert counts, including the 600-Alert case. Verify the exact identity and position of each Account link, Loud and Quiet recipients, the note after deletion and a second Telegram bot. Check Slack group and everyone Mentions in the native Root and Thread sections and accessibility text, including withdrawal of access. Exercise a Bridge without structured blocks and a separate Service block for Assignees with their Teams and linked identity.

Run TestMaintenanceDelivery and TestMaintenanceRelease in both phases. Compare the Bridge body and its Service blocks with structured blocks enabled after activation. In backfill check the original layout notices. Verify each phase's acknowledged Mattermost heading, the timing of the release marks and the exact Thread replies. In TestDowntimeAfterAFullStop register the newly started replica with current profile support and verify that it cannot hide the downtime. Keep TestBridgeTransientInvalidGone's retry, Destination health and deleted Root guarantees.

Start TestBridgeTransientInvalidGone with no cached Bridge info. Require one POST with buttons and no PATCH after marking the first Publication, then exactly one failed edit and one successful retry for the acknowledgement. In TestIntegrationBridgeProfilePublication on both database versions compare the Quiet projection of the original payload under the capabilities used for the first POST. Only a first successful, unreplayed profile Publication with the same Desired state version and hash may correct that hash. Preserve a concurrent change, retirement, replay and later capability changes.

For an Alert Group already published in Mattermost, add a Bridge Destination with no cached info. During the first info read, change the button set to Acknowledge and drain the update before storing the capabilities. Verify that the payload changed while the Desired state version and hash stayed fixed. Compare the current payload under the delivery lock with the first POST using the negotiated capabilities. Require exactly one Quiet edit for a visible change, none for an invisible change and none on a repeat render.

Exercise overlapping short writers and insert groups between the scan and phase change on both database versions. Check progress from the actual worker loop, a long writer, a late old writer and interrupted work. Scan history outside the phase lock, retain only verified evidence in that worker and bound the last group batch. Confirm that a changed common input cannot be published without reconciliation.

In `TestIntegrationPresentationGapRewind` use the same worker scan on both sides of a missing presentation. Repair it, move the real clock back across an unknown withheld lease's deadline with the same claim revision and verify that the switch waits until the lease expires. Check the scan timestamp on the early return in `TestPresentationActivationTail`.

In `TestPresentationDeferredSnoozeUpgrade` publish a five-minute button with 0.2.5. While mixed, change the duration to an hour and defer the actual edit with a 429. Check activation without sending or waiting for this retry. Press the original button and check that the Alert Group remains firing without a Snooze deadline. Retry on the same Root, compare the new label and check the hour applied by its button. Keep the unchanged 0.2.5 button in `TestPresentationActivationUpgrade`. In `TestRootSnoozeOffer` and `TestIntegrationProfileLegacyButtons` compare the applied argument, localized duration, calendar settings, key and channel binding, including a superseded Bridge message and a Telegram copy. Preserve the independent Page and Text command policies.

Use the actual buttons on Mattermost, Telegram, Slack and Bridge after closing a group, changing the Route from five minutes to one hour, and reopening. Check the visible option and stored `snooze_until`, a moved group, removed and replaced indices, calendar options, rights, old actions, unchanged actions and hidden choices. Check the previous signature format, length, masking and receipt on upgrade. On a real 0.2.5 group, reset an empty selection to a Mattermost parent with `region` and compare the stored change, Desired state and original post before and after the worker. Compare a custom heading, palette and hidden number in preview, success, failure and recovery on all four channels. Keep the earlier heading for historical groups. Compare an outgoing webhook's group and Alert timestamps and request hash with the old renderer after changing the Organization time zone while resolved.

For the original C-29/C-38 layout assertions start an isolated dev database under a real drain. Register a support-0 replica and delete its row before bootstrap. Hold the Organization's backfill row with `FOR KEY SHARE` for the scenario and check that both the phase and `getMe` still report backfill at each end. Never set the phase or adjust clocks in these scenarios. Keep ordinary `Start` active. Verify the four new payloads and repeated Labels independently on fresh active groups. The legacy preview and test request must still work on the active API.

Use the same load client with no profile flag on 0.2.5 and with `-message-profile=compact` and `-message-profile=detailed` on fresh active installations. Select by system key before sampling and verify the ID returned by the new Route. For each run keep the same 50 webhooks/s, one minute, 10,000 Alerts, 1,000 Alert Groups. A skipped test cannot supply evidence. Independently check `dashboard-data` on a small separate dev database. Check both Routes, one matching presentation per summary, no delivery work and no changes to older rows. Keep the refusal of a database without the development key.

Run the affected E2E fixtures with the active guard, including the old Thread replay and the retention cases on both web pages. The two role checks, upgrade checks and unmarked writer refusals must continue to use their original identities.

Check the mixed catalogue with a token holding `message-profiles:read` (501) and an otherwise authenticated identity missing it (403). Check `TestProfileThreadCompactPointer` and `TestIntegrationProfileCompactPointer` with an expired Bridge edit window. After restart the pointer under the original Thread is Quiet and links to the new Root. Preserve an old queued plain pointer across activation and structure the pointer of an actual new Compact group.

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Run `make upgrade-check` with the S-300 fixture and distinct executables. On PostgreSQL 14 and 17 pause 0.2.5 before and after first guard access, remove its registration and verify the real-clock drain, lost and expired owners, support 0 and 1, equal display labels, rollback, a late old write and a racing new group. Keep old retries, addresses, leases, operation keys and cursors. Move a pending delivery to withheld or retired with an outstanding response, release or expire that claim, change its owner, delete the row and return another row to pending. Exercise a change between the scan and switch. Record both real registration timestamps and the barrier before and after removal of the old binary. Only in the disposable fixture, backdate the two real-time drain timestamps to test expiry. Leave phase, claims and dirty work under the control of the actual worker. A publication without an answer follows C-11. Prove a clean restart and no delivery caused by activation. Verify no transaction-local writer survives commit or rollback on a reused connection.

While mixed, save limit 3 on the candidate then 7 on 0.2.5. Check all channels, independent false and empty choices, legacy templates, the Default route and later Destinations. After activation exercise A at 3, B at 10, a language change with A closed and then both open, Reopen, independent resets, changed parent, moves and repeated claims.

In dev compare a draft with two independently configured Labels blocks, an Alert line and both Route and channel changes through preview, test and the saved equivalent on all fakes. Add and resolve an Alert. Verify the original Root IDs and Thread addresses, Quiet edits, test markers and inert actions, template failure and recovery, Attach, Detach, Pages and gateway isolation. Compare the order, rendered text and serialized Desired state of a successful historical Line with 0.2.5. A failed Line substitutes only that Alert, preserves the channel failure and records recovery only on execution. Check an event with no visible rows in between. Keep the original expectations in TestCompactLayout, TestBridgeLayout, TestBridgeLayoutOrder, TestRouteMessageLayoutRender and TestBridgeAttachedLine. Run TestLayoutPreview and TestLayoutTestMessage with the original request on an active server. Check current profiles with TestCompactLayoutActive, TestActivateMessageProfileDelivery and TestBridgeAttachedLineActive, including the service line of the main group, the attached line and the republished Root after Detach. Include `web/e2e/route-message-layout-preview.spec.ts` and prove readiness without operator rights. Check the original request and the rejected draft separately on 0.2.5 and before activation. Check the isolated and existing transaction paths in `TestProfilePoolWrites`. Exercise a Telegram copy arriving after a reply was deferred in `TestIntegrationProfileCopyWake`. Check both the wake and a second copy after activation. Compare `TestMessageSettingsRerender` with `TestMessageSettingsRerenderActive` for the Organization label keys and time zone, same-value saves and a Team rename with an explicit Teams field. Compare `TestAttachMessages` with `TestAttachMessagesLegacy`. Require the exact current and historical headings. In `TestLegacyGroupKeyAndTeamLabel` verify the committed Team before its independent evaluation, the default Compact labels and the explicitly selected Teams field. For the web Route controls keep the C-38 preview and test assertions and verify one ordered edit on the same live Root, including an explicit reset. Use `TestProfileLinksBeyondSampleOwnership` and `TestProfileLinksProjected3000` for 1,001 Alerts, 3,000 links, link ownership after reductions, retry after restart and constant database and sandbox work across size candidates.

**Required separate load evidence.** Run after the automated checks release their ports. Follow the two isolated environments in the nightly load job at the candidate revision. Start a fresh `muster dev` with fake Mattermost, wait for readiness, select the profile under test and run `make load-test` against it. Save the ingestion and handoff reports and stop this fixture. Separately start the compose example with the candidate image, the C-01.FR-15 database settings and its metrics listener bound to loopback. Confirm readiness and collect peak working sets while running `make load-test LOAD_TEST_FLAGS=-destination=none` with the compose test identity and metrics URL. Save both peaks and the sum, check the NFR-3 budget explicitly and tear down the isolated fixture. Compare 0.2.5 and both candidate presets on equivalent data. Missing samples do not pass. The extra large Alert Group case is measured separately.

On PostgreSQL 14 and 17 after activation, claim two Bridge Root edits in one batch. Return a single channel 429 for the edit window refresh. Check that both leases clear, both retries are due after seven seconds plus TokenMargin and no request goes out early. Cover rescheduling both inside an existing transaction and through the pool.

Keep the Organization's mixed-case colour on API reads. Check lowercase colours in Bridge POST and PATCH JSON with and without structured blocks for a successful Root template and a Storm summary. Exercise template failure, recovery and the final summary edit. On both database versions publish a successful Root template with 0.2.5 and no heading template. Preserve leading and trailing spaces and the newline in the stored title. Compare serialized messages, hashes and native headings on all four channels after activation and a new render.

**Failure check.** An old write after the boundary cannot bypass the fence. A saved profile never bulk-edits previous messages. Old jobs, delayed success, unavailable edit windows, Attach, Detach, Reopen and later Destinations obey their original delivery rules.

## Open questions

None.

## Notes

- Activation already changes what the existing Route editor delivers. Mattermost always draws its grid below the attachment text, so `profilePost` renders Compact fields in the text to preserve block order. The Playwright check belongs here even before the new editor ships.

- A completed compatibility walk can leave a Root edit pending after a rate limit. The original button format only identifies an index. For a historical Root with no revision for that choice, use the current publication's confirmed button and the frozen meaning together. Neither a pending edit nor an older Bridge publication proves what that Root displays. Keep this check in the existing binding queries. Keep the retained-lease scan time even when a missing presentation starts a repair sweep.

- The Slack profile renderer reused a top section with Loud Mentions as the attachment fallback. Keep only the linked heading and any test marker there. Activation exposes this path on real Root messages. Check it separately from the notification text and from Service names.

- Keep both versions of the messenger fixtures. The previous checks depend on the C-29 field grid and a link after the footer. Compact moves Started into the ordered body, links the heading, and places delivery notices after Service. Reuse the same operations, limits and recipient assertions in both phases to exercise both contracts.

- Activation makes the difference between a saved message and current settings observable on a real press, webhook and template body. Cover the existing adapters and signed actions in this change so that the enabled reader cannot publish a button that selects another duration. Add the bounded phase wait and final group checks here to cover live traffic during the switch. Neither change needs another migration.
- `LearnCopy` wakes replies through the pool after committing the copy. Give that separate guarded write its own short writer transaction. Keep the wake outside the copy lock. In the historical Route test pause the actual legacy work item in the database. Its `presentation_work` flag is false during backfill.
- The immutable Compact preset owns its ordered blocks, including Started in the body. Earlier groups retain their original native fields. Keep the previous assertions unchanged under the isolated backfill fixture and exercise new groups separately. In the second settings scenario select Teams explicitly so a renamed Team remains visible. The real 0.2.5 process remains in the upgrade suite.
- Scope transaction-local support 2 to the fixture writes that seed or age rows directly after activation. In Go these are the Mattermost lease, Team evaluation, Maintenance and legacy change jobs, old profile and template-error fixtures, statistics and Thread replay including the held ingest claim. In web they are the two retention dates, attribution in statistics and the Route template error. Leave general readers, pre-activation data, older writers and actual HTTP operations unchanged.
- The dashboard load fixture creates synthetic groups directly. Reuse the existing presentation logic once per Route and batch inside its dev-only transaction. Copy only to that run's new rows of the same Organization, number range and Route. Check the row count so no incomplete batch can commit. This keeps the previous load scenario usable without adding a production delivery path.
- The optional profile selector belongs to the L1 load client only. The separate memory measurement uses two working-set peaks, their sum in bytes and a maximum of 256,000,000 bytes. Record the tested commits and any missing observations in the pull request.
- S-271 took physical migration 0094. Use 0095 for the activation fence. Move only the three pending reservations of S-287, S-288 and S-295 and update the register. Record the contract changes for `stories-sync` in the pull request.
- The original file list missed transactions outside delivery, registration, the schema, compatibility reads and the real upgrade fixtures. Keep the stages independently verifiable in one change. Publishing the support level separately could activate while a reader still uses live settings or a worker cannot record its outcome. Extend the explicit paths before touching each additional writer.
- For `upgrade-check` supply `PREVIOUS_MUSTER` and `CANDIDATE_MUSTER` as distinct binaries. Use the 0.2.5 baseline. Record both SHAs, database version, queue counts and outcomes.
- Suggested commit — `feat(messages): activate profiles and reconcile existing Root messages`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-22 | full | — |
| C-44.FR-31 | partial | S-260, S-262, S-301 |
| C-44.FR-32 | partial | S-300, S-262, S-301, S-268 |
| C-44.FR-34 | partial | S-270, S-271, S-272, S-273, S-274, S-275, S-278 |
| C-44.AC-22 | full | — |
| C-12.FR-1 | partial | S-262, S-265 |
| C-12.FR-6 | partial | S-266, S-269 |
