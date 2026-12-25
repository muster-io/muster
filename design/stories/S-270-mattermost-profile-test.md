---
id: S-270
title: "Send a C-38 test of a Message profile to Mattermost (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-269, S-216, S-249]
covers: [C-44.FR-16, C-44.FR-30, C-44.FR-34, C-44.AC-16, C-16.FR-1]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - design/db/schema.md
  - internal/api/destinations.go
  - internal/api/destinations_test.go
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/api/templates.go
  - internal/messageprofiles/impact_store.go
  - internal/messageprofiles/impact_test.go
  - internal/messageprofiles/query.sql
  - internal/destinations/test.go
  - internal/destinations/test_test.go
  - internal/destinations/delete.go
  - internal/destinations/query.sql
  - internal/delivery/destinationtest.go
  - internal/delivery/destinationtest_test.go
  - internal/delivery/render.go
  - internal/delivery/profile_test.go
  - internal/delivery/delivery.go
  - internal/delivery/query.sql
  - internal/delivery/enqueue.go
  - internal/delivery/threads.go
  - internal/delivery/profile_integration_test.go
  - internal/messages/default.go
  - internal/messages/message.go
  - internal/messages/profilepreview.go
  - internal/messages/profiletemplates.go
  - internal/messages/profilethread.go
  - internal/messages/profilebudget.go
  - internal/messages/profileprojection.go
  - internal/messages/profileprojection_test.go
  - internal/mattermost/layout.go
  - internal/mattermost/layout_test.go
  - internal/mattermost/preview.go
  - internal/mattermost/adapter.go
  - internal/mattermost/testmsg.go
  - internal/mattermost/testmsg_test.go
  - internal/runtime/runtime.go
  - test/e2e/mattermost_profile_test.go
  - test/e2e/mattermost_test.go
  - test/e2e/thread_presentation_test.go
  - web/orval.config.ts
  - web/src/components/message-layout-test-message.test.tsx
acceptance:
  - "[C-44.FR-16, C-44.AC-16] The test post and preview agree on section order, linked heading, button visibility, named links and the strike on every resolved line. Its test marker is visible and its controls are inert."
  - "[C-44.FR-30, C-44.FR-34, C-44.AC-16] Reject missing combined permissions before sending. Never commit the draft. A successful C-38 send clears Broken as before, a failure does not. Neither changes the Alert Group."
  - "[C-44.FR-34] Each Destination fits the same post-template input to its own envelope and permitted controls. A retry after restart can fit it again, with call-time notes or a final edit. Private data alone cannot cause an edit."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 999
---

# S-270. Send a C-38 test of a Message profile to Mattermost (BE)

## Scope

**IN**

- An unsaved profile draft can be sent through the existing Destination test path. Mattermost preserves the selected order of important text, labels and per-Alert detail, even when the attachment field grid cannot express it.

- Prepare the reusable post-template input for the adapter stories before any lossy shortening. Store only necessary private reduction data in the existing JSONB, separately from the hash of the visible projection. Old payloads remain readable. For a Thread retry bind the private result to the exact event sequence, event kind, Destination and channel. Honor detail retention. No new column or second copy of a queued Ack Timeout sample.
- Keep the candidate behind the isolated development reader. The original test and its permissions remain available independently.

**OUT**

- S-271 through S-273 extend this entry point. S-276 owns the real post update on a lifecycle event.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-16, C-44.FR-30, C-44.FR-34, C-44.AC-16.
- `testDestination`, `previewMessageProfile`, `MessageProfileDraft`, `DestinationTestRequest`, `DestinationTestResult`, `Mattermost attachment`, `delivery interactive path`, `C-16.FR-5 and FR-7`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Define exactly one of the original `source` or a Root message `profile_draft` in the spec. Document permissions and problem responses. Regenerate, validate the original request and prove that 0.2.5 refuses a draft without sending.
2. Share the preview's checks and renderer. Require test and read permissions together on a draft and check the current credential, referenced resources and actual Destination binding after the limiter. Keep only a sanitized audit summary. Verify successful recovery under the same binding, failure, and a late response after replacement.
3. Fit per Destination after template execution, then use the same Mattermost attachment for the preview and the interactive path. Exercise the six stages, priority, released pairs, Line results, buttons, notices, final edits, old JSON and restart. Prove the candidate cases in `test/e2e/mattermost_profile_test.go` alongside the existing `TestLayoutTestMessage`. Finish with `make ci test-integration e2e-go`.

## Verification

Use isolated development fixtures only. POST the same Root draft to `/api/v1/message-profile-previews` and under `profile_draft` to `/api/v1/destinations/{destination_id}/tests`. Compare the preview with the single create at port 18065, allowing the test marker and generated action IDs. Inspect ordered text, named links, resolved multiline strike, hidden controls and a real inert press. Verify masked requests, a sanitized Audit log and unchanged Route ETag, Alert Group, Timeline and Desired state. Check attachment lengths 16,382, 16,383 and 16,384 before fitting.

Exercise the original source with the original permissions. On 0.2.5 send only the unsupported draft and count zero new creates. The candidate outside development must also refuse drafts until activation. In development omit each required permission with narrowed Personal access tokens, check Service accounts, an unrelated Organization, stale ETags, wrong Route, address and channel, an unready adapter and Thread inputs. Refusals cause zero creates. Revoke access or change the binding while waiting for a token. A late success cannot heal a replaced Destination. A failed step leaves Broken and a complete success on the same binding clears it.

On PostgreSQL 14 and 17 check two Destinations of one markup with different limits and button sets, a change to one only, a private refresh with no version increment and a restart. Compare the stored visible result, a late note and a final edit. Run the original layout and step-by-step suites alongside these checks.

Check both the OpenAPI schema and the generated validator with source alone, draft alone, both and neither.
Round-trip the original client request, including omitted and nullable fields. Use the linked Alert Group to
locate a live Mattermost post with a custom heading or a hidden number. Exclude test posts. Run
`TestMessageProfileTemplateRecovery`, `TestMessageProfileLegacyLine` and `TestProfileLinkRules`.
Check two Connections with different Account links for the Owner and the Assignees. Verify Publication,
a Quiet edit, restart and a change of just one handle. A test must still use display names. Verify a trusted
group token fitting exactly in 16,383 code points after native replacement. Retry an old message carrying
blocks but no private extension, with the Unclaimed notice and a late note, within the same limit.

For a Loud Publication, send 250 distinct group Mentions of 64-character names to fake Mattermost
and repeat after reading the stored Message profile. Also check the exact limit and one character over
with the required text included. Apply the profile reductions first, then drop whole Mentions from the
end (C-13.FR-3). Expect one successful create per case, with the linked heading, notice and buttons.

In `TestMattermostMessages`, check that the fallback links the heading to the Alert Group without
repeating “Open in Muster” in the body. Show the warning once, keep the selected labels and omit
the excluded key and value. In `TestLegacyThreadEvidence`, verify NULL event data when requeuing an
old reply. After delivery only the private `_profile` for that reply may have been added. Compare the
post with the public Timeline entry's preview for Snooze end and for changed and unchanged Alerts.
Run `TestStormAndNotes` to check that a placeholder inside a replacement value stays literal.

## Open questions

None.

## Notes

- The schema now uses two closed request variants. Orval generated a non-strict Zod union for these,
  which stripped the other variant's key. Enable strict body validation for this operation only and
  exercise the generated validator in the existing client test. The shared Mattermost fixture uses
  the linked Alert Group even if the number is omitted or a status emoji comes first.

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Suggested commit — `feat(messages): send a C-38 test of a Message profile to Mattermost`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-16 | full | — |
| C-44.FR-30 | partial | S-257, S-258, S-259, S-260, S-261, S-271, S-272, S-273, S-277, S-278, S-281 |
| C-44.FR-34 | partial | S-271, S-272, S-273, S-274, S-275, S-276, S-278 |
| C-44.AC-16 | full | — |
| C-16.FR-1 | partial | S-271, S-272, S-273, S-288 |
