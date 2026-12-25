---
id: S-273
title: "Negotiate structured Bridge blocks and independent Thread editing (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-270, S-233, S-250]
covers: [C-44.FR-19, C-44.FR-30, C-44.FR-34, C-44.AC-19, C-16.FR-1, C-22.FR-4, C-22.FR-20, C-22.FR-21]
files_touched:
  - api/README.md
  - api/bridge.yaml
  - api/openapi.yaml
  - api/bridge_test.go
  - api/embed.go
  - api/bridge-oasdiff-ignore.txt
  - api/testdata/profile-blocks/**
  - internal/api/destinations_test.go
  - internal/api/messageprofiles.go
  - internal/bridge/client.go
  - internal/bridge/info.go
  - internal/bridge/info_test.go
  - internal/bridge/envelope.go
  - internal/bridge/delivery.go
  - internal/bridge/profile.go
  - internal/bridge/profileline.go
  - internal/bridge/profile_test.go
  - internal/bridge/testmsg.go
  - internal/bridge/conformance.go
  - internal/bridge/conformance_test.go
  - internal/cli/bridge_test.go
  - internal/delivery/delivery.go
  - internal/delivery/editwindow.go
  - internal/delivery/query.sql
  - internal/delivery/render.go
  - internal/delivery/worker.go
  - internal/delivery/profile_integration_test.go
  - internal/delivery/rounds_test.go
  - internal/destinations/query.sql
  - internal/destinations/test.go
  - internal/destinations/testruns_integration_test.go
  - internal/messageprofiles/query.sql
  - internal/messages/message.go
  - internal/messages/profilealerts.go
  - internal/messages/profiletemplates.go
  - internal/messages/profilepreview.go
  - internal/messages/profilebudget.go
  - internal/messages/profileprojection_test.go
  - internal/messages/profilemeasure.go
  - internal/runtime/runtime.go
  - internal/fakes/fakebridge/fakebridge.go
  - internal/fakes/fakebridge/fakebridge_test.go
  - internal/fakes/fakebridge/messages.go
  - internal/fakes/fakebridge/events.go
  - internal/fakes/fakebridge/wire.go
  - test/e2e/bridge_check_test.go
  - test/e2e/bridge_example_test.go
  - test/e2e/mattermost_profile_test.go
  - test/e2e/bridge_structured_message_blocks_test.go
acceptance:
  - "[C-44.FR-19, C-44.AC-19] All four flag combinations work. The old body, required root fields and Page layout remain valid. An unknown block uses its own fallback. A damaged layout or missing fallback yields exactly one complete body."
  - "[C-44.FR-30, C-44.FR-34, C-44.AC-19] Neither a missing edit capability nor a lost one issues editThreadReply. A legacy layout that would restore hidden content is omitted. A resolved row inside an active Alert Group uses its own pinned emoji."
verify: "make ci e2e-go"
operator_attention: false
issue: 1002
---

# S-273. Negotiate structured Bridge blocks and independent Thread editing (BE)

## Scope

**IN**

- Bridge v1 extends Root messages and every Thread reply with optional ordered blocks. The bridge advertises structured_blocks and edit_thread_replies independently in /v1/info. A missing flag is false. Deletion stays independent.

**OUT**

- S-274 and S-275 implement the SDK handlers. S-289 uses the optional edit for editor replies.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-19, C-44.FR-30, C-44.FR-34, C-44.AC-19.
- `api/bridge.yaml` and the marked copies in `api/openapi.yaml` define `Capabilities` and `BridgeCapabilities`.
  Keep `LayoutBlock` closed. `StructuredBlock.kind` is open. `ChannelLayout` permits the complete legacy `Layout`
  or `StructuredRootLayout` with only visible blocks and explicit number and status word visibility.
  `ThreadLayout` carries only blocks. `PageLayout` keeps direct Pages independent.
- `postMessage` takes `MessageInput`, `editMessage` takes `MessageContent` and `replyInThread` takes
  `ThreadReplyInput`. `editThreadReply` takes the exact `ThreadReplyPosted.message_id` as a single encoded segment
  in `PATCH /v1/thread-replies/{reply_id}` and the original channel, parent message ID and Thread reference in
  `ThreadReplyEditInput`. The response is `MessageEdited` or the same problem as for `editMessage`.
  This Quiet edit has no Mentions, replacement or dependency on `deleteMessage`.
- `DestinationTestRequest` and `DestinationTestResult` keep the old source and the separate draft variant.
  Use the same per-Connection projection in preview, the Root-only test and delivery. Recheck the role, generation,
  address, permissions, references and ETag after waiting. Never heal a replaced target on a late result.
- The marked copies, `muster bridge check` and `api/testdata/profile-blocks/` are the common compatibility checks
  for both SDKs. Store expected rendering or rejection per case and recipes for generated boundary cases.

## Steps

1. Extend the two specifications first. Add the scoped reads of current Bridge information and address checks for
   the draft and test paths. Run `make generate`, `TestBridgeSchemaCopies`, `TestBridgeProfileContract` and
   oasdiff in both directions against the parent revision. Explain any necessary gated exception individually.
2. Implement capability checks, client, fake, conformance and the shared corpus. Preserve the ID returned by the
   original reply through the edit. Check supported and unsupported CLI results and run the legacy example flows.
   Validate the mandatory envelope independently and the entire optional layout before displaying any of it.
3. Connect the native projection to delivery and to the development preview and test. Verify the actual JSON of all
   four operations, the shared fixtures, the previous Compact and Page paths and the end-to-end scenarios below.
   Finish with `make ci e2e-go` on the verification host.

## Verification

Use an isolated development database and the [development fixtures](README.md#5-verification). Observe
`/_fake/messages`, received bodies, Timeline, Audit log and the delivery rows. Advance the development clock
for business time. Run `go test -race -count=1 ./api -run '^TestBridge(SchemaCopies|ProfileContract)$'` after
generation. Compare the spec with the parent using the pinned oasdiff and the CI severity levels for the reverse check.

- Run `go test -race -count=1 ./internal/bridge ./internal/fakes/fakebridge ./internal/messages ./internal/api ./internal/destinations ./internal/delivery ./internal/runtime`.
  Exercise the four flag combinations with deletion independently enabled and disabled. Include a missing handler,
  a changed generation or capability after waiting, opaque IDs, a bare 404 and all declared problem responses.
  Verify that a lost capability issues no PATCH and that `gone` with `edit_window_closed` issues no replacement.
- Measure 4,194,303, 4,194,304 and 4,194,305 bytes of complete JSON for each operation, including escaping,
  address where present, fallback, visible blocks, buttons and Mentions as applicable. Independently test titles of
  511, 512 and 513 code points and the declared CommonMark limit from 500 to the local ceiling of 100,000.
  Cover repeated kinds, unknown middle fallback, damaged final block, missing fallback and mandatory errors.
- Run `TestIntegrationBridgeProfileProjection` and `TestIntegrationBridgeDraftBinding` on PostgreSQL 14 and 17.
  Check that the original delivery can refit after restart, refresh an invisible change without an edit and reject
  a changed channel or Connection before sending and before recovery.
- Run `TestBridgeStructuredMessageBlocks`, `TestBridgeAttachedLine`, `TestBridgeCheck`, `TestBridgeExampleCheck`
  and `TestBridgeExampleFlows` with one and two replicas on the verification host. Check the exact PASS and SKIP
  results. Compare preview, an inert test and a real Root, edit and Thread on the fake. Check a mixed resolved row,
  hidden data, old inputs, denied actions, changed targets and independent Pages. Confirm zero group effects from tests.
- Run `TestBridgeProfileFinalReply` after the edit window with both values of `structured_blocks`. Read the saved profile in the
  worker, send one Quiet final reply with the original Thread reference and count the linked title only once.
  Compare preview, test and delivery with no buttons and the protocol minimum
  of two, including Reminder previews. Exercise a stored one-button limit defensively in a unit test. A new info
  with that value still fails protocol validation.
  Check the diagnostic for created and acknowledged without a Timeline entry over HTTP.
- In `TestBridgeProfileCorpus` and `TestBridgeProfilePlainLine` compare literal punctuation, escaped data and a formatted Line with its
  visible plain text, resolved emoji and links. Use the whole block fallback when that text cannot be recovered
  reliably. Check 429 and 403 on info refresh before sending, including a refresh after a hold check. Revoke blocks
  before a post and an edit and check one body. Press the latest reply buttons after replacement and removal in
  `TestThreadReplyEditedButtons`.
- In `TestBridgeProfileFlags`, compare the label and Alert Group URL for omitted Alerts in the typed block
  and its fallback on Root messages and Thread replies. Check lowercase wire colors with every flag combination.
  In `TestBridgeStructuredMessageBlocks`, set a mixed-case Organization color and check the post, edit and test.
- In `TestBridgeProfileWindowRefresh`, expire the copy of info after publishing a Root message. During the
  worker's edit window lookup, return one 429 with a seven-second wait for each scope (bot, channel and absent).
  Change the title during the wait. Check that even another worker makes no second read or edit before the
  deadline, then edit the same Root with its latest title. A single 403 must be Fatal without an edit.
  In `TestBridgeProfileWindowBatch`, check that a second claimed edit respects the first edit's 429.
- In `TestReplyWithinOneBatchOfABacklog`, hold the Connection of 1,000 Bridge profile edits with a batch
  of one. Send the Thread reply on the other Destination and leave the remaining 999 edits untouched
  (C-11.AC-17). Read both limiter deadlines before refreshing info without spending a second token.
- In `TestBridgeProfileInfoFailure` and `TestBridgeInfoGoneKeepsPublication`, check an invalid `gone` from
  `getInfo` with missing and expired snapshots, including a refresh after the hold check. Keep the Root address
  and the Thread anchor. In `TestBridgeInfoGoneAndMessageGone` confirm that an actual edit or reply can still
  report a deleted Root.
- For the SDK handoff record the exact candidate revision, matching spec URL, immutable local image and digests.
  Run the previous 0.2.5 and candidate combinations with the old and new example on the isolated host as the SDKs
  land, verifying each digest before use. Preserve the normal published workflow. No publication is needed for this check.

## Open questions

None.

## Notes

- The shared Alerts renderer supplies the visible remainder link. A profile edit needs current info even
  when the worker first reads the edit window. Preserve the previous lookup for legacy messages.
- The worker regression uses the delivery round fixtures to check that an `info` failure cannot trigger a new
  Publication. The same failure classification applies before the first snapshot and on a required refresh.
- The profile preview needs the same Route durations as the Bridge adapter. The fake dispatches button presses
  from its events handler. Both paths are included to check the controls actually available in a message.
  Convert only unambiguous CommonMark Lines to a plain structured field without adding a parser dependency.
- The three checks stay in one change because both schema copies, the fake, the shared compatibility fixtures and
  the real per-target requests must describe the same wire format. The extra paths follow the existing profile
  projection and C-38 test flow, including scoped reads after the limiter. The CLI runs the Bridge conformance code.
  The fake reads the embedded Bridge protocol once, lazily, using the existing OpenAPI library. This keeps its
  checks of required fields and optional layouts in sync with the SDK fixtures without network or disk reads.
  A successful legacy Root template still uses the pinned heading. Preserve explicit number hiding on its internal
  Bridge heading without changing the stored number, old JSON or other channels. Only a bridge advertising blocks
  receives the explicitly numberless legacy template as one CommonMark section. Include the CLI's exact output
  test and the 422 mismatch check in the Mattermost draft scenario now that Bridge drafts are supported.
  The embedded protocol source is 89,122 bytes. Keep the generated files separate from the hand-written list.
  Permission and delivery checks use existing tables. No migration or new API operation on Muster is required.
- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): negotiate structured Bridge blocks and independent Thread editing`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-19 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-261, S-270, S-271, S-272, S-277, S-278, S-281 |
| C-44.FR-34 | partial | S-270, S-271, S-272, S-274, S-275, S-276, S-278 |
| C-44.AC-19 | full | — |
| C-16.FR-1 | partial | S-270, S-271, S-272, S-288 |
| C-22.FR-4 | full | L2 revision only |
| C-22.FR-20 | full | L2 revision only |
| C-22.FR-21 | partial | S-274, S-275 |
