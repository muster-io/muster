---
id: S-272
title: "Render Slack profile blocks and notification text (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-270, S-232, S-249]
covers: [C-44.FR-18, C-44.FR-30, C-44.FR-34, C-44.AC-18, C-16.FR-1]
files_touched:
  - api/README.md
  - internal/slack/layout.go
  - internal/slack/layout_test.go
  - internal/slack/profile.go
  - internal/slack/profile_test.go
  - internal/slack/adapter.go
  - internal/slack/adapter_test.go
  - internal/slack/testmsg.go
  - internal/slack/testmsg_test.go
  - internal/messages/profilepreview.go
  - internal/messages/profilebudget.go
  - internal/messages/profileservice.go
  - internal/messages/profiletemplates.go
  - internal/messages/profilehtml.go
  - internal/messages/profilemeasure.go
  - internal/messages/profilemeasure_test.go
  - internal/messages/profilealerts.go
  - internal/messages/profilealerts_test.go
  - internal/messages/profileprojection.go
  - internal/messages/profileprojection_test.go
  - internal/messageprofiles/query.sql
  - internal/destinations/test.go
  - internal/destinations/test_test.go
  - internal/destinations/query.sql
  - internal/destinations/testruns_integration_test.go
  - internal/api/messageprofiles.go
  - internal/api/destinations_test.go
  - internal/runtime/runtime.go
  - internal/fakes/fakeslack/messages.go
  - internal/fakes/fakeslack/fakeslack_test.go
  - test/e2e/mattermost_profile_test.go
  - test/e2e/mention_kinds_test.go
  - test/e2e/pages_test.go
  - test/e2e/slack_message_profiles_test.go
  - test/e2e/slack_test.go
acceptance:
  - "[C-44.FR-18, C-44.AC-18] A section at 3000 characters and a payload at 50 blocks fit. One unit above either limit triggers explained shortening and still produces a single valid message."
  - "[C-44.FR-30, C-44.FR-34, C-44.AC-18] Text resembling a mention stays literal, a resolved multiline Alert retains each strike, and hidden controls cannot be reintroduced by shortening or fallback."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 1001
---

# S-272. Render Slack profile blocks and notification text (BE)

## Scope

**IN**

- Slack uses the same semantic order for its blocks and accessible notification text. Preserve link and button meaning when converting to Slack markup.

**OUT**

- S-276 verifies chat.update and Thread identity on a real Alert Group.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-18, C-44.FR-30, C-44.FR-34, C-44.AC-18.
- `testDestination`, `previewMessageProfile`, `chat.postMessage`, `chat.update`, `blocks`, `text`, `thread_ts`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Capture a failing fixture for the acceptance case and a control on the existing path. Confirm only the intended assertion fails.
2. Map block budgets to both section fields and action elements, then compare plain notification text and escaped markup. Exercise absent optional scopes and validate the final payload against the fake.
3. Prove the successful and refused or degraded cases in `test/e2e/slack_message_profiles_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci test-integration e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

1. Run `TestBlockLimits` and `TestUpdateTooLong` in the Slack fake, then `TestTesterSendsOneMessage` and
   `TestTesterPlainAfterRejection` in the Slack adapter as controls. Before changing the renderer, run
   `TestSlackProfileWireLimits`. Post once, edit the same message and compare the measured budget with Slack's
   answer around 3,000 section code points, 50 blocks and 4,000 stored bytes of notification text. The current
   measurement alone rejects the valid edit at exactly 4,000 bytes. Capture that failure and repeat after the fix.
   Compare a section of 2,975 ASCII letters and 25 `±` signs with one more letter in preview, draft test,
   post and update. Count mathematical symbols in UTF-8 and reserve space for emoji shortcodes.
2. Check the final blocks and attachments together on post and update, including escaped entities, emoji, links
   and grapheme boundaries. Cover 10 fields per section of 2,000 code points each, 25 actions, unique block and
   action IDs, 255-character action IDs, 75-character labels and button and option values of 2,000 and 150
   characters respectively (F-076, F-078, F-149). Check the accessible text follows the same semantic order.
   Exercise missing `usergroups:read`, a rejected markup retry and a multiline resolved Alert. Each resolved line
   keeps its strike in mrkdwn, including links and literal formatting characters from Alert data. Neither shortening nor the text retry restores hidden buttons or creates a Mention.
   Compare Line, Custom text and Ack Timeout links in preview, blocks, notification and text retry.
   Preserve `@ops` in the generator URL and neutralize it in the caption. For LF and CRLF, give each
   nonempty line of a resolved caption its own complete link inside a strike. Check that the inert group
   name `ops__prod` survives preview, draft test and Quiet delivery after reading a stored message.
   With 98, 99 and 120 Snooze durations, compare the preview, draft test, post and edit. Keep both presets
   and the first 98 visible durations with their original signed arguments. The notification names the same options.
   On `invalid_blocks` exercise text alone at 2,999, 3,000 and 3,001 bytes including multibyte text in a post,
   update and draft test. Keep the marker, link and per-line strikes when a lower priority block can be dropped.
   Run `TestSlack/deleted_root` and `TestSlackProfileReminder`. A Reminder names an unlinked Owner once
   in its notice and notification. Keep linked Mentions, different recipients and the Reminder’s controls.
   In `TestMentionKinds` check that the three Slack Mentions occupy the first section of the Thread reply.
   The notification starts with that same line, followed by the new Alert count and `handler: b`.
   Check the exact Mention count in both decoded blocks and notification text.
   In `TestPages` require one Page in the original Slack Thread with no broadcast. Check both sections
   and the exact notification. The first line mentions Bob once. The chain line keeps his login inert.
3. In `TestSlackMessageProfiles` preview and test boundary and over-budget Root drafts on the dev Slack Destination.
   Inspect `/_fake/requests` on port 18097 for the channel, marker, notification, blocks and buttons. Compare
   normalized content, the shortening explanation and a single accepted `chat.postMessage`. Press a test button
   and check the Alert Group, Timeline and delivery rows stay unchanged. Check the sanitized Audit log.
4. Refuse stale or unauthorized drafts without sending. Check the legacy source form separately. On PostgreSQL
   14 and 17 check the authorized Connection and Slack channel again after the limiter and ensure a late test
   result cannot recover a replaced Destination. Run the end-to-end suite with one and two replicas.

## Open questions

None.

## Notes

- The Block Kit menu limit applies after button visibility. C-24.FR-8 also gives the text retry its own
  3,000-byte budget. Keep the draft’s post-template candidates for this second fit without reading the
  sample or running templates again.
- Preserve the Route’s Snooze durations in the unsigned preview and use the same escaped information fields
  for the preview, notification and native sections. A multiline value remains a single field.
- S-270 supplies the shared draft checks and projection. Slack needs the channel in both SQL checks, before
  sending and before recording recovery. Regenerate the two query packages on the verification host.
  The independent wire fixture uses the Slack fake and needs neither database query.
- The native projection is used by the draft API, the Slack test sender and development delivery. Keep the
  previous source path and its controls. A Slack draft for a Mattermost Destination now fails the channel
  check. Keep the unavailable-adapter check with a Bridge draft.
- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): render Slack profile blocks and notification text`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-18 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-261, S-270, S-271, S-273, S-277, S-278, S-281 |
| C-44.FR-34 | partial | S-270, S-271, S-273, S-274, S-275, S-276, S-278 |
| C-44.AC-18 | full | — |
| C-16.FR-1 | partial | S-270, S-271, S-273, S-288 |
