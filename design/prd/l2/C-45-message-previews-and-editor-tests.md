# C-45. Message previews and editor tests

[L2 index](../L2.md) · Release: proposed for 0.2.x · UI: yes · Depends on: C-11, C-16, C-22, C-23, C-42, C-44

**Goal.** Let an editor inspect a draft against representative data and safely test the same root and one kind of reply at a time. Keep the existing Destination lifecycle test independent.

## Scenarios

1. An Admin selects an actual Alert Group from Route A while editing Route B. The data comes from A, but the selected draft and effective limits come from B. The user switches to an example with resolved Alerts and inspects a reply with the root collapsed.
2. A colleague runs an independent test in another tab. One session cannot remove the other's posts, even when the Destination ID and user match.
3. A bridge accepts a reply but the response is lost. A second replica reads the operation and reports that delivery is uncertain. The Admin cancels the proposed new send, then removes only the posts with confirmed addresses.

## Functional requirements

### Simulated data and display

- **C-45.FR-1** Simulate an Alert Group from a built-in example, an accessible Alert Group or supplied Alertmanager JSON. Select status, time, counts, resolved membership and a Thread event. The selected draft controls presentation even when another Route supplies data.

- **C-45.FR-2** The profile editor starts in Profile only. Route and Destination contexts start in Effective on Route. A user can change the simulated data and inspect one reply alongside the collapsible root, including removed blocks and their reasons.

- **C-45.FR-3** Offer a universal Bridge visualization, Body and Layout views, and Payload for each channel. Explain missing optional layout. Copying and downloading export the same sanitized JSON shown on screen.

### Operations in an editor session

- **C-45.FR-4** A Destination is ordinary unless explicitly marked for tests. Filter and identify marked Destinations. For an ordinary target preview its actual address and require an explicit warning acknowledgement bound to that address and revision.

- **C-45.FR-5** An authorized user can publish a marked test root and edit it in a session bound to that user, Organization and target. Expire after four idle business hours. A repeated operation returns recorded state without sending again after an uncertain result.

- **C-45.FR-6** A test reply belongs to its own current root and event type. Edit the known reply only at its original address. On Bridge use editThreadReply only if advertised. Missing support offers a confirmed new reply.

- **C-45.FR-7** Manual cleanup affects only confirmed addresses belonging to this editor session. Attempt replies before roots, including known previous posts. Report removed, already absent, unsupported, uncertain or retryable outcomes per address.

- **C-45.FR-8** The Destination form exposes the test marker. The editor identifies the actual target and offers Send, Update, confirmed replacement and manual cleanup. Reloading the same tab continues an active session. Restoring a closed tab requires a choice.

- **C-45.FR-9** An operator can follow one guide from JSON import to a safe test root, an edited reply, recovery after a connection failure and manual cleanup.

### Shared requirements

- **C-45.FR-10** Use the same draft, source, permissions and rendering path for preview and test. Exports are inert. No session action creates real Alerts or changes delivery, paging or escalation state.

- **C-45.FR-11** Bind the operation to the actor and the actual target. Apply the operation-state table and capability matrix to all four channels. Neither uncertainty nor a lost session permits implicit publication or deletion.

### Preview and input

| Source | Validation and scope |
|---|---|
| Built-in | Offer a single Alert, mixed states, long content and an unavailable link. The examples never enter production storage. |
| Existing Alert Group | Apply current read rights, visibility and retention to the referenced data. The source contributes values only. Mark that the current draft is being used rather than implying the real message will change. |
| Alertmanager JSON | Check the ordinary API size bound and structure, nested field errors, labels, annotations and timestamps. Require exactly one source. Return a field problem for invalid values and 413 for an oversized request. Do not save examples. |

Allow state, time, Alert counts, resolved membership and a selected event to be changed without advancing the real lifecycle. Show the source, effective values, assumed limits, discarded parts and reasons. Share the C-44 budget and fallbacks. Normalize only dynamic IDs, test marking and inactive actions when comparing preview with real output. Mask sensitive link parameters, signatures, secrets and callback data before returning technical views. Copy and download must use the same safe representation. No preview changes a live diagnostic, Timeline or Destination.

### Operations and binding

Use the C-44 access table for every source and target. Marking a Destination requires `destinations:write`. Sending, updating, continuing and cleaning require current `destinations:test` plus the applicable read and preview rights. An ordinary target needs a warning showing its actual name and address. The marker does not confer authority. Scope a session to the Organization, actor, editor and actual target. A client supplies a server-issued session reference, never a freely chosen message ID.

Keep the Destination and Connection IDs, Connection revision, bot identity, channel or chat, root, Thread address, reply ID and event type. Store the Telegram publication and linked discussion copy separately. Two equal local IDs in different chats are distinct. A changed binding invalidates old confirmation and authority to edit or delete. No redirect on a changed Connection. Verify both actions and reads again at use. Reject access to other sessions without revealing contents.

| Channel | Create and reply | Edit and remove | Recovery after a lost answer |
|---|---|---|---|
| Mattermost | Publish to the channel and reply under the root ID | Authorized own message at the recorded channel and ID within the window | Check only a known address where available. There is no guaranteed lookup by local key. |
| Telegram | Chat or channel plus separate linked discussion target | Check chat and message pair, available rights and age for each operation | Never infer a message ID or assume arbitrary lookup. A missing discussion association prevents a reply. |
| Slack | Channel and root `thread_ts` | Use the message's own channel and `ts` for update or delete | Use accessible evidence only. Do not require additional history access. |
| Bridge v1 | `postMessage` and `replyInThread` with the required creation key | Root edit as usual, reply edit only with `edit_thread_replies`, removal only with `delete` | MemoryStore may lose keys on restart even inside 24 hours. A key and elapsed time alone never prove a previous result. |

Recheck each adapter's actual capabilities, permissions and age limits before invocation. A missing edit capability does not prevent an original send. The edit and delete paths stay inside interactive delivery under ADR-0005. Extend architecture lint 3 to those operations, rule 5 probes to their secrets, and mask Request log entries under C-23. Never install a working production action on an editor test. A press stays inert after expiry.

| Operation state | Behaviour on another request |
|---|---|
| Accepted, no external action started | Persist actor, session, target, operation ID, kind, content digest and key before dispatch. Reject a reused key with different input. One claimant can cross the start boundary after current checks. Serialize each root and event slot. |
| Started | Other replicas return recorded progress. Loss of ownership after the start boundary is not permission to issue another external call. |
| Confirmed success | Commit result, known address, slot and activity time together. An identical repeated request returns the known result without another call or renewal. A late result cannot replace a newer slot. |
| Definitive failure | Preserve the previous binding. Show the reason. Never extend activity. A closed edit window, gone message or unsupported edit offers Send new or Cancel. |
| Unknown | A lost response, crash or failed result commit after dispatch may conceal success. Read independently verifiable evidence only. Never retry creation automatically, including at the transport layer. No guessing by text. No unknown ID may be edited or removed. |

For both root and reply, cancellation sends nothing. After explicit confirmation of a replacement and any duplicate risk, use a new operation and key with fresh address and permission checks. On confirmed success replace only the indicated current slot. Preserve known old IDs for cleanup. A new root starts its own empty reply slots. Without a root offer root creation first. A reply cannot silently become a root. Do not transfer the previous Thread's IDs. Production C-11 retries and C-22.AC-6 stay unchanged.

Manual cleanup handles known replies before roots, records per-address outcomes and on another request processes only still-eligible unfinished work. Show missing, removed, unsupported, inaccessible and unknown separately. Do not claim success for an unknown post. Keep a parent while doing so is necessary to avoid deleting an unrelated or ineligible reply. No automated deletion of external messages, including on idle expiry.

### Session boundaries and effects

Use business time for `message_test.idle_timeout`. Only a newly confirmed successful send, update or cleanup renews it. Progress checks, duplicate reads, draft editing, failed attempts, unknown outcomes and tab restoration do not. Reject at or beyond the idle boundary. Discard server bindings at expiry, keep channel messages and local drafts. The ordinary C-42 timer stays independent. A channel window can end earlier.

Reload of the same tab continues a valid reference. On restoration after closing, verify reference, user, Organization, actual target, permissions and expiry first. Show name, count and time remaining. Require Continue or Start new before enabling actions. A new tab, a duplicate, an expired reference or a browser without restored tab state starts separately. If restoration is ambiguous, do not grant automatic control. Keep the reference outside persistent drafts. Closing is not a reliable server signal.

| Action on a Broken Destination | Observable result |
|---|---|
| Existing C-38 test, C-16 send, or first C-42 step | Preserve current audit. Success ends Broken and its Internal alert. Failure does not change it. The editor cannot remove those messages. |
| New editor session operations | Audit the actor, target, operation and outcome without Alert content. No change to Broken, production attempts, command or paging counters, real mentions, escalation, Alert Groups or Timeline. Interactive request accounting remains. |

The C-44 activation protocol gates the new session operations together. S-287 proves the gate is closed without requiring session tables. S-302 tests a pending operation from the S-288 tables in a mixed installation. An old worker cannot claim it. The additive Destination marker defaults to false and must survive old updates. Rehearse restart while the previous binary finishes work and before enabling the new UI. Test lost responses on each channel and a failed result transaction on another replica. For Bridge exercise both retained keys and `replays=false` on root and reply. On a warmed, reused connection have the fake accept the root or reply, persist it and close before writing response headers. Count actual HTTP requests received, including transport retries. For editor creates disable replay through both the Bridge client and outbound transport, retaining the mandatory Idempotency-Key. Require one create before confirmation, unchanged expiry, no guessed address and no call on cancellation. Keep ordinary production delivery retries unchanged. A confirmed new operation can create one additional post.

## UI

Use **Profile only** in a profile and **Effective on Route** in a Route or Destination context. Switch sample, source, simulation and event with explicit loading and error states. Only the latest response may appear or be exported. Show a collapsible Root message and the selected reply. Bridge visualization is indicative. Show Body, Layout when supported with an explanation otherwise, and Payload. All channels offer sanitized JSON copy and download. Keep all controls reachable at 360 px. The Destination form offers **Test destination**. The editor shows the actual destination and which slot will be updated.

## API surface

Extend `previewMessageProfile` with `MessagePreviewSource`, `PreviewSimulation` and sanitized technical views. Extend Destination create, read, update and list with `is_test` and filtering for the four messenger kinds. Keep C-42 endpoints and semantics separate. All paths below are relative to `/api/v1`.

| Method and path | Operation and boundary |
|---|---|
| POST /message-test-targets/preview | `previewMessageTestTarget` resolves current capabilities and the confirmation challenge without sending. |
| POST /message-test-sessions | `createMessageTestSession` binds the checked target and returns the opaque reference and expiry. Opening alone does not send. |
| GET /message-test-sessions/{session_id} | `getMessageTestSession` returns authorized active state, remaining time and known counts without renewal. |
| POST /message-test-sessions/{session_id}/operations | `createMessageTestOperation` accepts the draft, source, event slot, operation key and intent to create, update or confirm a replacement. Reused key with different input or stale target returns 409. |
| GET /message-test-sessions/{session_id}/operations/{operation_id} | `getMessageTestOperation` reads one persisted outcome. Unknown is an explicit state. |
| POST /message-test-sessions/{session_id}/cleanup | `cleanupMessageTests` processes the server's current eligible bindings. Return individual outcomes and remaining work. |

Use signed-in access under the same Organization boundary as C-44. Reject expired references even if physical cleanup is pending. Scope active operation IDs by session. Marking and unmarking is a configuration update with If-Match and audit.

## Acceptance

- **C-45.AC-1** A real example from Route A previewed on B uses B's choices and restrictions. The response includes root, selected reply, diagnostics, normalized payload and any assumed limits. An oversized or invalid input, an unavailable Alert Group or a missing read permission fails before rendering. Simulation never ingests, persists a sample, creates an Alert Group, runs an action or sends a request to the channel.

- **C-45.AC-2** Changing status and source rapidly displays the latest result. Collapsing the root leaves the chosen Thread event visible. Switching the target preserves the draft and updates the displayed source of inherited settings. Invalid JSON identifies the field. An expired real example cannot leave another user's result on screen. Changing an input during a request invalidates even a late successful response.

- **C-45.AC-3** For each channel the copied value and downloaded JSON parse to the displayed payload. Normalizing dynamic IDs and test markers yields the corresponding fake request. A legacy bridge shows an explicit reason for an absent Layout. No live callback action, credential, signature or sensitive URL parameter is present in the export. Invalidated results cannot be downloaded. A denied clipboard operation leaves download usable.

- **C-45.AC-4** An upgraded Destination starts unmarked. Marking requires destinations:write. A user without destinations:test cannot send even to a marked Destination. Replacing the Connection or chat revokes a prior confirmation. The target analysis is testable in isolated dev. Before activation editor session operations remain closed and cannot enqueue work. A feature flag alone is not sufficient evidence of edit, delete or replay support. Verify each row of the channel matrix before accepting new operations.

- **C-45.AC-5** A successful edit keeps the same ID. When editing is impossible only explicit confirmation starts a new operation. A lost reply, worker crash or failed result commit never authorizes automatic recreation, even on Bridge. Another user, changed target or expired session cannot edit. A failed or unknown outcome never renews activity. No real mentions, commands, Broken change or real delivery counts occur. Audit the operation and outcome. On a reused connection even a transport replay counts as a second request.

- **C-45.AC-6** Editing the same event twice keeps a single current reply. Choosing another event starts a separate slot. Replacing the root leaves its former replies available for manual cleanup only. A reply without a root prompts for one. Losing an answer or the Bridge replay store leaves the outcome unknown. No implicit retry creates a second reply. A different discussion chat cannot inherit an old ID.

- **C-45.AC-7** After partial success a second cleanup attempts only unfinished eligible addresses. Same local IDs in different chats remain distinct. Expiry drops bindings and leaves all remaining posts untouched. An earlier worker cannot claim a real editor operation in the mixed-version test. No target change, lost permission, missing ID, unsupported delete capability or expired session can trigger a delete on another message. Never clean C-42 or live posts. A stale test button stays inert.

- **C-45.AC-8** A valid restored tab shows the target, message count, remaining time and Continue or Start new. A new or duplicated tab has no automatic control over another session. An ordinary target requires a warning. Without a valid reference, matching user, permissions and unexpired session the old posts stay inaccessible. Cancellation makes no call. Unknown results show the duplicate risk and explain why cleanup may be impossible.

- **C-45.AC-9** The documented sequence works with both a native fake and Bridge. A disabled edit capability or expired window yields the documented confirmation. Both copies of exported JSON agree. The instructions distinguish C-38, C-42 and editor effects on Broken, timeouts and cleanup. They never imply that an unknown post can be located or removed.

## Settings

See [shared settings](../l1/defaults.md#message-profiles). The editor idle period is fixed. Neither a token nor a target marker overrides channel limits.

## What changes elsewhere

C-16 and C-38 retain their existing test effects. The new session deliberately differs from C-42.FR-6 and does not own its posts. Extend C-22 only through the C-44 protocol operations and C-23 masking. No automatic deletion, new lifecycle engine or editable Bridge-local layout.

## Related ADRs

See the [decision index](../../adr/README.md). ADR-0005, ADR-0015 and ADR-0016 govern the interactive delivery path. ADR-0008, ADR-0009 and ADR-0017 govern the editor and Bridge contract.

## Depends on

C-11, C-16, C-22, C-23, C-42, C-44. Use the earlier capability acceptance and server contract before exposing the dependent controls.

## Suggested story split

The [story map](../../stories/README.md#message-profile-delivery-plan) gives merge prerequisites. The [coverage table](../../stories/coverage.md#c-45) includes shared requirements.

- [S-284](../../stories/S-284-simulate-message-previews.md) · Preview examples, real Alert Groups and Alertmanager JSON.
- [S-285](../../stories/S-285-interactive-message-preview.md) · Control the preview source, mode and selected event.
- [S-286](../../stories/S-286-inspect-message-payloads.md) · Inspect Bridge blocks and export sanitized payloads.
- [S-287](../../stories/S-287-mark-test-destinations.md) · Mark test Destinations and bind confirmation to the actual target.
- [S-288](../../stories/S-288-editor-test-root-sessions.md) · Send and update a marked test Root message in an editor session.
- [S-289](../../stories/S-289-editor-test-thread-replies.md) · Keep one editable test reply per root and event.
- [S-302](../../stories/S-302-remove-editor-test-messages.md) · Manually remove known test posts of the active editor session.
- [S-290](../../stories/S-290-editor-test-controls.md) · Manage editor tests and resume a restored tab.
- [S-291](../../stories/S-291-message-preview-and-test-guide.md) · Document preview, test recovery and cleanup.
