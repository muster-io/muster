---
id: S-302
title: "Manually remove known test posts of the active editor session (BE)"
capability: C-45
kind: be
layer: L2
depends_on: [S-289, S-234]
covers: [C-45.FR-7, C-45.FR-11, C-45.AC-7, C-11.FR-2]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/api/messagetests.go
  - internal/api/messagetests_test.go
  - internal/api/profile.go
  - internal/api/server.go
  - internal/messagetests/query.sql
  - internal/messagetests/cleanup.go
  - internal/messagetests/cleanup_test.go
  - internal/messagetests/operations.go
  - internal/messagetests/operations_test.go
  - internal/messagetests/sessions_integration_test.go
  - internal/messagetests/target.go
  - internal/messagetests/target_test.go
  - internal/messagetests/activation.go
  - internal/delivery/interactive.go
  - internal/delivery/limiter_test.go
  - internal/archlint/archlint.go
  - internal/archlint/archlint_test.go
  - internal/archlint/secretleak.go
  - internal/archlint/testdata/rule3/internal/delivery/adapter.go
  - internal/archlint/testdata/rule3/internal/delivery/interactive.go
  - internal/requestlog/mask.go
  - internal/requestlog/mask_test.go
  - internal/outbound/client.go
  - internal/outbound/client_test.go
  - internal/mattermost/editortest.go
  - internal/telegram/editortest.go
  - internal/telegram/client.go
  - internal/slack/editortest.go
  - internal/bridge/client.go
  - internal/bridge/editortest.go
  - internal/fakes/fakemattermost/fakemattermost.go
  - internal/fakes/fakemattermost/posts.go
  - internal/fakes/faketelegram/faketelegram.go
  - internal/fakes/faketelegram/chats.go
  - internal/fakes/fakebridge/messages.go
  - internal/keyring/replicas.go
  - internal/keyring/replicas_test.go
  - internal/keyring/keyring_test.go
  - internal/runtime/runtime.go
  - internal/groups/presentation.go
  - test/upgrade/activation_test.go
  - test/upgrade/presentations_test.go
  - test/upgrade/editor_test.go
  - test/e2e/editor_test_root_sessions_test.go
  - test/e2e/mark_test_destinations_test.go
  - test/e2e/remove_editor_test_messages_test.go
acceptance:
  - "[C-45.FR-7, C-45.AC-7] After partial success a second cleanup attempts only unfinished eligible addresses. Same local IDs in different chats remain distinct. Expiry drops bindings and leaves all remaining posts untouched. An earlier worker cannot claim a real editor operation in the mixed-version test."
  - "[C-45.FR-11, C-45.AC-7] No target change, lost permission, missing ID, unsupported delete capability or expired session can trigger a delete on another message. Never clean C-42 or live posts. A stale test button stays inert."
verify: "make ci test-integration e2e-go upgrade-check"
operator_attention: false
issue: 1031
---

# S-302. Manually remove known test posts of the active editor session (BE)

## Scope

**IN**

- Manual cleanup affects only confirmed addresses belonging to this editor session. Attempt replies before roots, including known previous posts. Report removed, already absent, unsupported, uncertain or retryable outcomes per address.

**OUT**

- S-290 presents partial results. S-295 adds history independently of these bindings.

## Contracts

- [C-45](../prd/l2/C-45-message-previews-and-editor-tests.md) · C-45.FR-7, C-45.FR-11, C-45.AC-7.
- `cleanupMessageTests` takes the session reference, `editor_id`, `operation_key` and the opaque `cleanup_revision` returned on session creation and read, even for an empty session. Select addresses only from the session's confirmed posts, including old generations and earlier revisions of a replaced slot. Distinguish a Telegram publication, its verified automatic copy and replies in the discussion. Never accept an external ID. Return the generation, slot, revision, outcome and remaining work. Count uncertain publications without an address separately.
- Bind `cleanup_revision` to the session and its entire set of confirmed addresses and slot revisions, including previous posts and verified discussion copies. An uncertain publication without an address cannot add a binding. Under the session lock, attach verified copies and reject a stale revision with `409 message_test_slot_conflict` before accepting new work. An empty selection records no key. Replaying it after a publication, edit or late copy must never start a deletion. Include the submitted revision in the accepted request digest. An accepted key with different input returns `409 message_test_key_conflict`. An exact repeat can recover only the previously accepted attempt, even when the address set has grown.
- Use `message_test_sessions`, `message_test_operations` and `message_test_posts` from 0097. A manual request can make several attempts. Commit a separate `remove` operation, audit and result per address. Only the first confirmed `removed` outcome for that address can renew the session. Test that `absent`, `removed_or_absent`, repeats and reads never renew it. Only one removal can be pending in the session. Work through multiple generations of the same slot sequentially. An identical repeat can continue an already accepted attempt and report progress. It cannot choose new addresses or dispatch a started attempt. A new explicit request rechecks the remaining work. No background delivery, external deletion on expiry, new migration or automatic recovery call.
- Check access to every source that may still be displayed at a confirmed address. This includes the last confirmed write and every subsequent update with an unknown outcome until the next confirmed write to that same post. A Telegram copy uses its publication's sources. An uncertain edit leaves the confirmed address, revision and `unlocated_count` unchanged. Check these permissions before accepting cleanup and again after waits.
- Use the existing interactive path and its narrow Editor interface. Recheck the actor, current scopes, sources, Destination, Connection, bot, chats, slot, gate, expiry and channel limits after waits. Never hold database locks during a messenger call. Process all replies before discussion copies and roots. Preserve a parent if an unresolved or ineligible child could be affected. Do not claim deletion on an uncertain response. Bridge v1 `deleteMessage` requires `capabilities.delete` and 204 means `removed_or_absent`.
- The installation gate in `message_profile_upgrade` requires C-44 activation, a live supporting caller, the previous reader drain and the existing claim checks. Retain C-44 writer 2. Advertise support 3 at startup, re-registration and refresh only with all editor operations available. Remove the temporary development exception for sessions.

## Steps

1. Specify the cleanup request, per-address results, concurrency, permissions, errors and availability in OpenAPI and the API conventions. Add scoped queries for the locked selection, removal outcomes and active registration. Regenerate and lint the specification. Check compatibility with the existing session and operation inputs.
2. Replace calls to the removed development gate with the locked, committed gate and a live caller check. Keep support 2 and readiness false through step 3. Only isolated test fixtures can supply a fully activated gate and a supporting registration. Verify the running server still rejects session work. Implement the four clients' checked removals through interactive delivery, fake state changes, Request log masking and architecture rules 3 and 5. Test the real HTTP address, ownership and protocol response, including one bodyless DELETE on a warmed connection closed after persistence, and run the delivery coverage and architecture checks.
3. Implement session-scoped cleanup and the handler. Serialize acceptance and start with writes to the same session. Commit results, audit and any renewal together. Check empty requests before and after a root appears, an unknown result without an ID, late discussion copies, edits, exact and conflicting repeats of accepted keys, previous posts, authorization after waits, a failed result transaction, concurrent update, two replicas and both clocks on PostgreSQL 14 and 17.
4. Only after all operations are installed, finish activation through the existing C-44 preparation loop. Register support 3, report committed readiness and enforce it in every session transaction. Check fresh startup, incompatible registration and removal, drains, retained leases, both lock orders, rollback and restart. Recheck the earlier marker, root and reply scenarios with real readiness.
5. Exercise the running binary, both upgrade pairs and all acceptance cases below. Finish with `make ci test-integration e2e-go upgrade-check`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

On two replicas, post a root, replies and confirmed replacements. Use `POST /message-test-sessions/{session_id}/cleanup` with scripted success, refusal, absence and a lost response. Repeat the exact request. Read the session again and request cleanup explicitly with its `cleanup_revision` and a fresh key. Check that replaying an empty request after a root or a discussion copy appears returns 409 with no acceptance, audit or messenger deletion. Compare actual HTTP calls and ordering with every fake's stored posts, per-address results, audit, original slot revisions and idle deadline. Exercise equal local IDs in separate Telegram chats, unlinked copies, capability or binding changes, foreign replies, old generations, a concurrent edit and a crash. Prove that live messages and C-38 and C-42 tests survive, Broken and its Internal alert stay independent, stale actions remain inert and neither the one-hour nor four-hour deadline causes a messenger deletion.

On PostgreSQL 14 and 17, lose an edit response for a root and a reply after changing their source from an example to an Alert Group. Revoke `alerts:read` before cleanup and during a dispatch wait. Require 403 and zero delete calls. A refusal before acceptance leaves no removal operation or acceptance audit. Restore access and verify one authorized removal per address with no repeat on replay.

On PostgreSQL 14 and 17 start each previous binary before expansion. Retain its writes, pending work and claims through restart. Stage a valid accepted editor operation in the isolated 0097 database. Observe its state, owner, transition count and fake requests while both processes run. Prove zero starts before activation and exactly one authorized start, call and result after activation under the same key. Exercise up/down/up separately. Never add a worker to claim this interactive work.

**Failure check.** No target change, lost permission, missing ID, unsupported delete capability or expired session can trigger a delete on another message. Never clean C-42 or live posts. A stale test button stays inert.

## Open questions

None.

## Notes

- The 48 hand-written paths keep one proof of safe activation and cleanup. The additional path `internal/bridge/client.go` only corrects the `DeleteMessage` comment because manual editor cleanup joins the existing conformance check as a caller. The interactive part uses the four existing `editortest.go` clients and `delivery/interactive.go`. The rule 3 fixtures live under `testdata/rule3`. The shared outbound single-attempt path needs explicit coverage for a bodyless DELETE. Slack already models deletion of a nested reply. Only the other three fakes need changes. Telegram bot rights and message selection share the lock in `chats.go`. Keep the existing copy controls and test the changed Mattermost target capability separately from Slack in `target_test.go`. Share adapter fixtures in `messagetests/cleanup_test.go` and verify fake state in the live suite.
- An empty selection has no post for a `remove` operation in 0097. A key alone therefore cannot distinguish replay from new work after a publication or a late Telegram copy. The session supplies an opaque revision for that check without exposing addresses, persisting a dummy operation or changing the migration.
- The session and API part reuses the existing gate queries, slot locks, request guards and problem codes. The committed readiness check belongs in the profile response. The implementation registry is in `api/server.go`. Activation runs with the existing presentation poll and the shared Keyring recorder. Registration tests and earlier end-to-end and upgrade tests distinguish support 3 from the earlier expectations of 2 without changing C-44 writes. These paths keep the mixed-version proof in the same change as the final method required for readiness.
- [Mattermost root deletion](https://github.com/mattermost/mattermost/blob/master/server/channels/store/sqlstore/post_store.go#L942-L973) also deletes replies. The API offers no atomic empty-Thread condition. A separate read cannot exclude a concurrent reply. Report `unsupported` for a live Mattermost root, `absent` only on evidence of absence, and allow deletion of individually verified replies owned by the bot. This protects other people's posts under C-45.FR-7.
- Run `make upgrade-check` twice with distinct verified `PREVIOUS_MUSTER` and `CANDIDATE_MUSTER` binaries. Preserve v0.2.5 at `0095e25396c89bfa23ebc4ad3f55c825ffed1433` (schema 87) and use C-44 at `905ab81c0c8945d53e6865593e55bf32da974162` (schema 95) for the second run. Record both SHAs, database version, queue counts and outcomes.
- Suggested commit — `feat(destinations): manually remove known test posts of the active editor session`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-45.FR-7 | full | — |
| C-45.FR-11 | partial | S-287, S-288, S-289, S-290 |
| C-45.AC-7 | full | — |
| C-11.FR-2 | partial | S-288, S-289 |
