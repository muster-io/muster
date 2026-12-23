# C-44. Message profiles

[L2 index](../L2.md) · Release: proposed for 0.2.x · UI: yes · Depends on: C-08, C-09, C-10, C-11, C-12, C-13, C-14, C-16, C-20, C-22, C-23, C-24, C-25, C-28, C-29, C-32, C-33, C-37, C-38, C-42, C-43

**Goal.** Let an operator recover the diagnostic detail of the earlier messages, or keep a short view, without writing templates or losing the identity of a Root message. A Message profile specifies presentation. The Route still decides where an Alert Group goes and the Destination still decides which buttons it offers.

## Scenarios

1. An Admin upgrades a running 0.2.5 installation. Nothing is posted. Existing Alert Groups keep their old headings and explicit layouts. A new Alert Group uses Compact. The Admin selects Detailed for the Organization and explicitly leaves a management Route on Compact.
2. Two Alerts fire for the same queue. A responder follows the linked heading, sees the reason first, reads the shared environment once and distinguishes the two pods. When the second Alert resolves the same Root message changes in place. The responder can still read the values on the struck line.
3. An Admin copies Detailed for Team Payments. A Route uses different field order in Telegram. Another Admin adds a shared block. The Route receives it without losing local order. Moving the profile to another Team shows exactly which Routes must switch.
4. A bridge author upgrades the SDK before Muster. Old body-only requests continue working. Later the bridge advertises structured blocks. A new block kind with fallback appears between two known ones in the right position.

Example of Detailed in Mattermost, with the second Alert resolved. The heading links to the actual Alert Group. Labels below use the original names. The address values are examples.

> 🔴 **#3943 RabbitMQUnroutableMessages**
>
> **Messages cannot be routed**
>
> Check the queue bindings.
>
> **Started** 10:15 UTC
>
> **Group Labels**<br>
> **cluster**: prod
>
> **Common Labels**<br>
> **namespace**: payments
>
> • pod: rabbitmq-server-0, instance: 192.0.2.10:15692<br>
> ~~• pod: rabbitmq-server-1, instance: 192.0.2.11:15692~~

The active row comes first. The status, the Alert Group title and its searchable data remain available in the API. Choices below govern the native adapter and the optional Bridge representation. An independent bridge controls its final rendering.

## Functional requirements

### Profiles and assignments

- **C-44.FR-1** Every Organization has immutable Compact and Detailed profiles with stable keys. Admin, Responder and Viewer can list and inspect them. Only Admin receives profile write permission. A new Organization selects Compact.

- **C-44.FR-2** The server resolves a document before storage and returns ordered blocks, inherited sources, effective values, validation problems and a basic rendered preview. The old layout request stays valid. Unsupported block renderers give explicit diagnostics until available.

- **C-44.FR-3** An Admin creates a profile from scratch or an independent copy, edits or renames it and sets the Organization profile, per-status emoji and colour, and excluded label patterns. Validate the whole document and every enabled template before writing.

- **C-44.FR-4** A Route including the Default route stores either an explicit choice or inheritance plus sparse common and per-channel differences. The v1 representation keeps both independent ownership flags for labels and layout. The four old blocks are a projection.

- **C-44.FR-5** Before deleting a referenced block or profile, changing an assignment, moving a profile or changing a Route owner, show the exact affected objects and local differences. Commit confirmed effects and Audit log entries in one transaction after checking rights and resource revisions again.

### Upgrades and effective presentation

- **C-44.FR-6** An upgrade must tolerate a retiring replica whose last write finishes after its registration disappears. The release check must use two distinct binary revisions against one database and retain evidence of their identities and outstanding work.

- **C-44.FR-7** The Alert Group keeps a self-contained effective document for every channel and Thread for its lifetime. Its frozen choices include all status styles, templates, exclusions and selected Link rule IDs. Retained versions and the source profile may disappear independently.

- **C-44.FR-8** An accepted legacy write fixes its target Alert Group IDs, changed fields, resolved reset values and their revision at commit. The effect is visible to later events even while the Route rerender worker is stopped. Only wake-ups may coalesce.

### Content

- **C-44.FR-9** Use the Group key values for Group Labels. For every Alert take the highest episode of its membership, exclude a moved last episode, filter hidden resolved Alerts and only then compare labels and annotations. Missing differs from empty. Display limits never change the comparison set.

- **C-44.FR-10** Each Alert list selects one differing label, all differences, named labels or named labels followed by the rest. Support a compact list, a line, a section, or a line with annotations below it. Strike every line of a resolved Alert or use its pinned resolved emoji.

- **C-44.FR-11** Prefix the linked heading with the current status emoji once. Preserve machine status and the Alert Group title. Summary and Description have independent sources, emphasis, limits and handling of different values. The Destination owns its buttons.

- **C-44.FR-12** Keep existing Root message, Alert line and Ack Timeout notice templates until their owner transfers them through a draft. Support repeatable custom text. A failed part has a local substitute. A failed legacy root uses the pinned profile once, then the protected minimum.

- **C-44.FR-13** Select all current Link rules or explicit IDs per profile. Pin the selection before condition matching. Evaluate the current definitions and Lookup tables when rendering. Deduplicate equal URLs and use named links for Runbook, Dashboard, Source and rule output.

- **C-44.FR-14** Thread replies inherit the root Alert style unless overridden. Every supported event has a structured representation and a complete text body. Capture the Alert ID, episode and event values at enqueue time so later firings cannot change a waiting reply.

- **C-44.FR-15** Fit a single message to each channel. Reserve the protected minimum first. Drop optional blocks by priority, remaining extra links, additional assignees and verbose notices in order before shortening the Alert name and finally using the minimum.

### Channels and Bridge libraries

- **C-44.FR-16** An unsaved profile draft can be sent through the existing Destination test path. Mattermost preserves the selected order of important text, labels and per-Alert detail, even when the attachment field grid cannot express it.

- **C-44.FR-17** Telegram renders a single HTML message with a linked heading, optional keyboard and the configured status. A channel post and its comment in the linked discussion chat keep their own chat and message IDs.

- **C-44.FR-18** Slack uses the same semantic order for its blocks and accessible notification text. Preserve link and button meaning when converting to Slack markup.

- **C-44.FR-19** Bridge v1 extends Root messages and every Thread reply with optional ordered blocks. The bridge advertises structured_blocks and edit_thread_replies independently in /v1/info. A missing flag is false. Deletion stays independent.

- **C-44.FR-20** The Go SDK exposes typed data for known blocks, preserves unfamiliar kinds and accepts old Bridge requests. Existing Messenger implementations compile unchanged. Thread editing is an additional optional handler.

- **C-44.FR-21** The Python SDK provides the same optional data and behaviour without changing the required Messenger protocol. The example advertises only capabilities selected by its author.

### Delivery, editor and adoption

- **C-44.FR-22** Activate profile-aware delivery only after all readers and writers are ready, legacy claims have drained and reconciliation is complete. The upgrade itself causes no sends. Subsequent Alert changes edit the original Root message through delivery.

- **C-44.FR-23** The catalogue exposes the two protected presets and editable copies with owner, current use and management mark. Readers can inspect profiles without mutation controls. The Organization page edits status styles, excluded labels and its default.

- **C-44.FR-24** The same three-panel editor opens from a Message profile and from a Route. Selecting a block highlights its rendered portion in either direction. Small screens switch panels while keeping selection and scroll. Existing Route links remain valid.

- **C-44.FR-25** Each block exposes only applicable controls. A user can build Detailed without templates or set a separate heading template, independent Summary and Description, repeatable labels and annotations, list format, link placement, service fields and buttons.

- **C-44.FR-26** Users add, hide and reorder blocks independently by channel and Route, inspect each source, reset a single parameter, and choose inherited or separate Thread formatting. Template transfer begins in a draft and shows both results before save.

- **C-44.FR-27** A single impact dialog lists inherited choices, explicit ones, pins, substitutions and deleted differences before changing a Route, Organization, Team or profile. Display all incompatible assignments and preserve compatible ones.

- **C-44.FR-28** The provider exposes a custom profile resource, read-only built-in lookup by key, ordered blocks with stable IDs and explicit differences. Omission on the Organization or Default route preserves the actual server choice, including first apply.

- **C-44.FR-29** The upgrade guide explains choosing Detailed, preserving explicit Route settings and legacy templates, the old API exception for open Alert Groups, safe initial migration, changed defaults, Bridge negotiation and provider adoption.

### Shared requirements

- **C-44.FR-30** Check every permission in the access table together at the point of use. A cross-Organization reference or stale analysis can never authorize a write, reveal a private resource or send a message. Preserve the previous permissions for old representations.

- **C-44.FR-31** Preserve the meaning of old reads, writes, resets and queued updates under the ordering rules below. Existing Alert Groups keep their effective presentation through changes to shared profiles and history.

- **C-44.FR-32** The transition is automatic, resumable and safe with the preceding binary still finishing writes. Apply the activation protocol below before accepting writes the earlier release cannot represent.

- **C-44.FR-33** The block catalogue, assignment of values to blocks, ordering and minimum apply to preview and delivery alike. All input comes from authorized Alert Group or example data. Changes in display cannot change grouping, assignees or escalation.

- **C-44.FR-34** For equivalent inputs the live message and preview agree after normalizing test markers and dynamic identifiers. Preserve the compatibility matrix, one body and one editable root at the applicable address.

- **C-44.FR-35** Apply the ownership and confirmation table to changes from both the web UI and automation. A transfer preserves compatible assignments. Never cascade from a profile deletion to an Alert Group or a Link rule.

### Profile document and inheritance

The format version selects the reader. A content revision identifies a saved document. A resource ETag also covers rename and ownership changes. A block ID addresses one occurrence across moves, drafts, renders and comparisons. A copy rewrites all internal IDs and references and has no live parent. Scope IDs by Organization. Use public IDs at the API boundary. A profile is either built in with a stable key, owned by the Organization, or owned by one Team. A Route profile used for routing is a different object.

Resolve the profile common layer, profile channel, Route common layer, then Route channel in this order. Apply this to presence, values, positions and Thread overrides. Store sparse overrides by stable ID, with separate reset intent. Preserve a deliberately pinned value equal to its parent. A deliberately empty list, disabled flag or hidden block is an override. Return each value with its source. Keep the Route ETag stable for a pure inherited change. Preview, analysis and confirmation must also compare the parent revisions.

| Parent and child edit | Required result |
|---|---|
| Parent inserts a block | Insert after the closest preceding parent block that survives locally. Otherwise insert before the nearest surviving successor or at the end of its permitted area. Preserve other local order and overrides without prompting. |
| Parent has Labels, Alerts, Links. Route has Alerts, Labels, Text, Links | Inserting Annotations after Labels produces Alerts, Labels, Annotations, Text, Links. A renamed Labels block stays renamed. The predecessor wins even if the anchors are reversed. |
| Parent deletes a block | Show dependent overrides across all channels and Routes. After confirmation remove only those tied to the deleted ID. Cancel leaves all intact. |
| User chooses a different profile or returns to inheritance | List and confirm loss of all local presentation differences including order. Preserve language, recipients, delivery preferences and independent legacy templates. |
| Organization changes A to B | A clean inheritor gets B. A customized inheritor pins A unless the Admin explicitly confirms a reset to B. An explicit assignment stays. Do not pin a deleted or newly incompatible profile. |
| Route changes or drops its owning Team | Match the actual owning Team, never a label. Choose a replacement or inheritance in the same dialog when incompatible. Confirm lost differences. Keep compatible choices and differences. |
| Shared profile moves to Team X | First replace any Organization default reference. Keep the choices of Routes owned by X. Require a compatible bulk replacement for every incompatible Route. Preserve profile history from C-46. |
| Delete a profile or Team | Protect system profiles. Replace the Organization default and all remaining assignments atomically before removing a used profile. Offer inheritance where legal. Block deletion of a Team while it owns even an unused profile. |

Analyse and apply use the same final ownership graph. Return pins, substitutions, skipped compatible assignments, losses by block ID and every affected object revision. Bind confirmation to the actor, Organization, action, exact proposed change, dependencies and revisions. Recheck within one transaction. Missing required confirmation or changed impact returns a conflict and fresh analysis is necessary. A stale If-Match returns 412. A failed write leaves no partial assignment, successful audit entry or queued work. A previously unused choice becoming used also invalidates the analysis.

### Access

| Operation | Minimum checks together |
|---|---|
| Catalogue and profile content | `message-profiles:read` for Admin, Responder and Viewer. Preserve existing Route reads without exposing unrelated profiles. |
| Create, edit, transfer or remove a profile | `message-profiles:write` for Admin. Reading or copying a source also checks read access. |
| Assign an existing profile | Read the selected profile and require `routes:write` or `organization:write` for the owner being changed. A Team profile can never be the Organization default. |
| Bulk effects | Check the initiating right and read rights on referenced profiles, then every changed resource's write right. Changing a Team requires `teams:write`. A Team label confers no privilege. |
| Draft preview | `templates:preview` plus read access to referenced resources. For real data require `alert-groups:read` and `alerts:read`, and `stored-snapshots:read` if a Stored Snapshot is used. |
| Send a draft | Also require `destinations:test` and target access, and check the actual binding before dispatch. Ordinary C-38 permissions for its original input remain unchanged. |

An OpenAPI list in `x-permission` accepts any matching right. Enforce the full conjunction in the handler, including token scopes. Repeat current checks at confirmation, execution and resume. Verify each missing right separately with partial tokens, Service accounts and another Organization. A caller able to update old Route fields cannot assign an unreadable profile. Do not leak another document through errors, diagnostics or the old representation.

### Block catalogue and rendering

S-263 gives `messages.Message` an optional ordered representation and the status styles needed by the adapters. Preserve old JSON and the Desired state hash when those fields are absent. Keep direct Pages independent. S-276 changes only the Storm style and leaves its content, batching and delivery unchanged.

The server computes an ordered semantic representation from the authorized input, event and presentation. Keep traceable source IDs, visible values, Alert identities, links and diagnostics. Adapters encode it for the channel. Do not send editor diagnostics. Test both English and Russian, including plurals. The [default values](../l1/defaults.md#message-profiles) define the initial presets.

| Block | Cardinality and controls |
|---|---|
| Heading | Exactly one at the top. Toggle number and title composition or supply a separate sandboxed template. Apply the status emoji once outside the template. Use the Alert Group link. Keep the status word in the data only. |
| Summary and Description | At most one each. Annotation or template, emphasis, length, first available value, per-Alert differences or hidden on difference. A shared value appears once. Missing per-Alert text creates no empty row. |
| Information | Repeatable. Select fields, captions, icons and order. Show start, optional end and duration after resolution only. Reopen hides duration. Resolving at 10:40 after an initial start at 10:00 gives 40 minutes even after a previous resolution. Time zone affects display, not elapsed time. |
| Labels | Repeatable. Choose Group key, common or aggregate across all eligible Alerts. Select names, all or all except. Set ordering, aliases, inline, one per line or values only. Allow explicit repetition. Show label names in bold and values normally for Detailed. |
| Annotations | Repeatable. Select and rename. When values differ the default for an enabled block is per Alert. Alternatives are first, unique values or hide on differences. Already displayed Summary, Description and link URLs stay out. |
| Alerts | One block. Select labels, annotation rows, order, resolved visibility, limit, single-Alert treatment and optional Line template. Controls below apply also to an inherited Thread style. |
| Links | One block. Select all or a subset of existing Link rules. Show named Runbook, Dashboard, Source and rule links. Deduplicate equal URLs. |
| Custom text | Repeatable sandboxed text with a format. Validate syntax and dry-run every active template in its own context before storage. |
| Service information | One area. Configure visibility, symbols and time for owner, acknowledgement, Snooze, reason for resolution, Reopen, escalation and maintenance. Keep required notices and restrictions. No separate template per lifecycle event. |
| Buttons | One area. Show the Destination's permitted set or hide all. Revalidate each action when pressed. Preserve the Destination configuration. |

Reorder the middle blocks by ID. Reject invalid placement, duplicates of singletons, cyclic references and incompatible settings at the exact field. Validate all affected channel and Route combinations. Heading and explicit fields take precedence over selected labels, Group Labels, Common Labels, all labels, then Alert lines. Compare original key and value before applying aliases. An aggregate count or a hidden or shortened block cannot consume a pair. Re-evaluate remaining visible occurrences when a preferred occurrence disappears. Do not infer values used by a free template from string matching. Hiding the Severity or Team field leaves an otherwise allowed label visible.

Apply Organization exclusions by exact name or `*` pattern to Labels and Alert rows. A block may extend, disable or override these exclusions, including explicitly allowing a key in only that block. Mandatory data visibility rules always win. Exclusion controls presentation and cannot promise redaction from the source API or a free template.

Use `alert_id` within the Alert Group, equivalent to Integration plus fingerprint. Select maximum `episode` before rejecting `moved`. Never revive an older episode. Apply resolved visibility before exact common-label, annotation and distinct-value aggregation. Do not cap the comparison set at `ReadAlerts` or the display limit. Bound row retrieval after sorting. For values 6, 2, 1, 2, 4, 3, 5 show six distinct values as a count, the first five in natural order plus one more, or nothing, according to the selected mode.

| Format | Allowed selection and result |
|---|---|
| A | One distinguishing label or one explicitly named label, inline with no per-Alert annotation. Reject a potentially multi-label row, multiline template or per-Alert Description with a field error suggesting D. |
| B | One line per Alert. Any of the four label selections. |
| C | One section per Alert. Any selection. |
| D | Labels on one line and annotations below. Any selection. Without lower lines it looks like B. |

For one eligible Alert choose hidden, instance labels or all available labels. In instance mode try `organization.instance_labels`, then selected labels. Suppress empty rows and “1 of 1”. For multiple Alerts sort active first, then resolved in remaining places. Within active choose natural identifier, named label, newest or oldest. Within resolved choose latest resolution, identifier or label. Missing sort values follow present ones, ties use the stable Alert ID. After shortening count only eligible rows omitted from the final output. Use one link to the Alert Group with separate counts of firing and resolved Alerts, for example “1 more firing and 4 resolved”. Suppress zero categories and omit the link when both are zero. Check counts 1, 2 and 5 separately in both locales. Strike every line of each resolved Alert including annotations. Remove conflicting emphasis while keeping working links. When unavailable prefix the entry with the pinned resolved emoji.

Evaluate pinned Link rule IDs with current definitions and Lookup tables and the scope of C-12.FR-9. Pin even rules whose conditions do not yet match. Deleting and recreating a name does not restore its ID. Support one shared list, links beside the matching Alert, or a link on a displayed label value. For two different URLs on one value attach the first and put the other beside it. Never attach an orphaned link to a different Alert.

### Threads, failures and budgets

A Thread inherits the root Alert format unless it has its own label, annotation, limit, link or display settings. Preserve the Ack Timeout notice template. Cover Alerts added and replaced, acknowledgement removed, notices missed, maintenance ended, reminders, Attach and Detach, Reopen, takeover, Snooze ended, urgency raised, resolution, Unclaimed, automatic removal of acknowledgement and the pointer to a new Publication. Keep existing event triggers, buttons, recipients, mentions and Loud or Quiet rules. Record the Alert ID, episode and necessary event values at enqueue time in the Alert Group transaction. A waiting reply keeps those values through a refire. Read old bodies first, or recover an episode only when unique at event time. Otherwise use safe generic event text without invented details.

Keep each legacy template in its existing area until explicitly transferred through a draft with comparison and cancellation. On a local failure substitute that part's built-in text or skip a broken optional part or Link rule. On legacy root failure use the complete pinned profile once without the broken template. If unreadable or unusable, build the minimum independently. Never fall back to all labels. Preview reports errors without touching live state.

Track live failures by Organization, Alert Group, pinned content and applied revision, channel, block and template slot. Reserve stable slots for old templates. A successful fallback, another channel, a later save or an out-of-date result cannot clear the cause. Preserve failures of unchanged parts. Reconcile old Route flags at their next render. Emit Timeline transitions once, count template failures using bounded categories and aggregate the Route warning and `MusterTemplateError` over active causes. Retire a cause on a current success of that part or final end of its use. On a move recompute both Routes. Check again on return to service.

Keep separate `profile_template_failures` records in migration 0092. Project the oldest active cause with a stable tie-breaker into the legacy Route summary using `line`, `ack_timeout_notice` or `root_message` for all other presentation parts. Keep the existing constraint and `TemplateKind` enum. An additive, authorized `getSystemStatus` detail list identifies each failing slot and channel with sanitized diagnostics. Verify that two causes yield one legacy summary and that clearing one leaves the other visible.

Reserve the minimum. Remove optional blocks by ascending priority (low, normal, high, stable document order for ties), then additional links, reduce assignees to the first plus a count, shorten notices, shorten the Alert name, finally emit only the minimum. Stop at the first fit. Never reintroduce discarded blocks or split a message, grapheme, strike or link. Protect the status emoji, linked number, mandatory warnings, Unclaimed and required assignment information, test marker when applicable, and permitted visible buttons where supported. A Thread keeps the essential event text without a root heading. Explain reductions by block ID. Text from an Alert cannot become a mention.

| Channel | Boundary and check |
|---|---|
| Mattermost | 16,383 characters in the current adapter. Use text sections when native fields would defeat the chosen order. |
| Telegram | 4096 characters after markup processing. Check HTML, keyboard and channel versus discussion addresses. No new C-35 dependency. |
| Slack | 3000 characters per section and 50 blocks. Check separate field, button and accessible notification limits. |
| Bridge | Apply `limits.max_body_length` in CommonMark code points, minimum 500. Check total request size, fallback text, SDK limits and `edit_max_age_seconds`. |

Test at, below and above every boundary. Include a resolved multiline entry and different active and resolved emoji in one Root message.

### Bridge v1

Keep required root `status`, `color`, `emoji`, `title`, `link`, `body` and `buttons`. The title is plain text up to 512 characters before the separately supplied status emoji, counted once in the display budget. Keep the nonempty legacy `layout.status.word` and key. Preserve `layout.number`, the title without its number and the closed four-item `LayoutBlock` order. For a custom heading, the root title is the exact composed heading. Describe number and status-word visibility explicitly for the new reader. Never append a hidden number. Omit optional old layout if projection would mislead or reveal filtered values.

Extend both protocol and API copies of the capabilities, the shape check for info, CLI and fake. A `StructuredBlock` has stable ID, an open string kind, typed visible data, format and CommonMark fallback. Keep the old order enum closed. Supply Group and Common origins, visible differences per Alert, `resolved`, `resolved_emoji`, annotations and link association. Keep existing plain text fields plain. A Thread has its own optional layout, no invented root fields. Keep the direct Page schema independent.

| Advertised by `GET /v1/info` | Root and Thread | Editor reply operation |
|---|---|---|
| Neither | Body and a faithful old layout when possible for the root, body alone for the reply | No edit call |
| `structured_blocks` | Also `layout.blocks` on root and reply | No edit call |
| `edit_thread_replies` | Same representation as neither | `editThreadReply` with body |
| Both | Body and blocks | `editThreadReply` with body and blocks |

For `editThreadReply` both SDKs register the operation in their problem maps. Check the same 200, 400, 401, 403, 404, 429 and 500 outcomes as the root edit. Preserve the declared class and reason. In particular `gone` with `edit_window_closed` is terminal for this edit. A bare status code alone never proves `gone`. Only a confirmed new editor operation may replace a message.

The edit takes the ID returned by `replyInThread` at the original address. Root edits and `delete` remain independent. Re-evaluate support if the capability set changes. Do not silently replace an uneditable reply. In both SDKs use an optional handler, refuse a configured capability without it and keep an unadvertised handler dormant. Isolate optional layout before strict model decoding for all create and edit envelopes. Validate the entire array before output. Unknown kinds with usable fallback replace only that block. Invalid structure or missing fallback selects the complete body once. Invalid mandatory data remains an error.

S-273 supplies a single corpus, including repeated labels with different IDs, mixed status emoji, old bodies, a title without number, unknown middle and damaged final blocks, all flag pairs and capability changes between replicas. Use matching pinned `MUSTER_SPEC_URL` and `MUSTER_IMAGE`. Test both directions between 0.2.5, current Muster and old and current SDKs. Run `make spec-check`, `make generate-check`, `make ci` and separate `make conformance` per SDK. Compare PASS and SKIP sets and keep `TestBridgeSchemaCopies` and `TestBridgeAttachedLine`. The bridge-local editor and manual format selection remain outside this release.

### Compatibility writes

Every existing Route, including the Default route, transitions automatically. Preserve language, templates, independent `own_message_labels` and `own_message_layout` and their original values. Without either flag inherit Compact. An explicit empty selection stays empty. Map fields, text, labels and alerts by ID. Expand text into adjacent Summary and Description. Treat a stored layout as wholly explicit, including preserved fields, order and limits. Indicate any previously explicit Route, Team or Severity retained and allow individual resets. Existing successful templates retain their body areas. Never reconstruct manually edited external messages from configuration.

The old GET projects the old shape. Omitting a flag on update preserves its state. False ignores its returned value and resets only that setting. True accepts the old value under the old rules. Treat unchanged reads as unchanged. Expose the new full document only with separate rights. Preserve all valid operations on ordinary 0.2.5 objects. For each actually changed field, require one semantic mapping in the current Route and each affected pinned variant, including channels and previous compatibility effects. Allow the defined split of text. If ambiguous, return 422 `ambiguous_message_profile_field` with a pointer such as `/message_layout/show_labels`, explanation and a remedy. Reject mixed contradictory input as a unit. No successful audit, ETag change or queued work on rejection.

| Cause | Targets and permitted effect |
|---|---|
| Profile, assignment or new style changed in the editor, including exclusions | Future Alert Groups only. Never bulk-edit existing ones. |
| Legacy Route labels, layout or independent reset, language, Snooze durations, root or line template | Only affected fields on Alert Groups open on that Route at save. Future reply lines use the compatible change. Do not rewrite previous replies. |
| Severity, Team and instance label names, time zone, workday or week start | Recompute dependent values and Snooze labels on open Alert Groups in the Organization. Keep unrelated pinned choices. |
| Team renamed | Re-evaluate displayed names on that Team's open Alert Groups. |
| Link rule or Lookup table created, changed or removed | Re-evaluate open Alert Groups in the Organization with the original ID set only. |
| User right, command applicability or mandatory visibility | Always check current access. No saved presentation authorizes an action. |

Order the save with Alert Group creation, Resolve, Reopen and movement. Commit precise open IDs, per-field values including the resolved value of a reset at that instant, monotonic revision, audit and work together. Apply this separate result over the immutable base immediately, never to a shared base. A second change to a field wins, distinct fields accumulate. Keep one durable Route wake-up with independent per-Alert Group progress. Never rediscover targets from the latest Route state. Before completion compare desired and applied revisions so a delayed worker cannot overwrite a newer Desired state. A closure must not publish stale firing content. Reopen, republication and a new Destination retain that Alert Group's own accepted changes. Quiet edits use the usual limits and edit window, with no mentions and no call for unchanged output.

Carry outstanding work through a move to the Default route and deletion of the previous Route. Future targeting follows the new Route. C-09.FR-19 still prevents new Alerts joining that moved Alert Group and automatic Reopen. Keep the original Group key values.

### Activation protocol

Apply this protocol at C-44 and C-46 and gate new editor operations at C-45. The previous release starts first. Expand compatibly. Bootstrap built-ins idempotently on startup. Keep old reads, writes, queued bodies, Desired state, leases, operation keys and progress valid. New representations stay private to isolated dev fixtures until safe. Never require a product environment switch.

1. Persist a transition phase and track changes and deletions from old and new writers before the first batch, including common inputs. A database trigger covers legacy writers. Save each batch with source revisions and a restart checkpoint. Reconcile changed dependencies rather than overwriting a more recent edit.
2. S-262 owns the supported phase in `RecordReplica` at registration, re-registration and every refresh. S-287 and S-295 extend it for their respective transitions. Missing support means legacy. Exercise replicas with the same dev label and distinct SHAs and support. Retain the last old refresh after removal and cover initial registration on a populated installation, as in migrations 0071, 0075 and 0076. Use real time for liveness and leases. Drain old requests and claims. Handle uncertain in-flight sends under C-11.
3. Protect transactions affecting source settings, profile choices, Alert Groups and queue claims with a database phase check and a transaction-local writer version, following 0074. Old transactions participate through the database guard. Under a short exclusive phase lock wait for earlier writers, then recheck registrations, claims, dirty records, deployed readers and completeness. Release and continue in batches if the tail is large.
4. Finish old work under its previous contract or bind its outstanding recipients and compatible result at the boundary. Publish the new phase in the same transaction. A late old write without the new writer version fails atomically. A current writer racing the switch repeats its checks. An uncommitted switch resumes from the checkpoint, and a committed switch is idempotent. New UI actions require server readiness.
5. On PostgreSQL 14 and 17 use two distinct binaries, not two replicas of the same file. Delay a write both before and after first access to the guard and remove the old registration. Interrupt the copy, restart, race the first new record and verify no hole, duplicate initial value, unsolicited external action or accepted stale writer. On a separate disposable database exercise up, down and up of the new migrations. Follow NFR-11 for backups and unsupported downgrades.

### Delivery and performance evidence

Before C-45, compare a draft containing two Labels blocks, an Alert line, a channel difference and a Route difference through preview, the C-38 test and the saved equivalent on four fakes. Preserve test markers and inert actions. Add and resolve an Alert against the saved example. Compare editable root IDs and Telegram discussion identity. Cover Attach and Detach, ordinary C-42, C-43 Pages and gateway isolation. Exercise the queued-write race with a limit of 3 on A, a profile change to 10, creation of B and a language edit while A is resolved. A reopens at 3 with the original language. B has 10 and the new language. Repeat with both open, with a changed parent after reset and with duplicate claims.

Verify only existing Route fields and Organization inputs such as `time_zone` or `instance_labels` on 0.2.5. Exercise new palette writes on the isolated candidate.

Keep NFR-1 through NFR-3. One Organization, 10,000 active Alerts in 1,000 open Alert Groups, 50 webhooks per second for a minute with no loss or errors. Require ingestion p99 at most one second and p95 until messenger handoff at most five seconds with room in the limiters. Compare 0.2.5, Compact and Detailed. Measure the dev load against fake Mattermost and a separate compose run without a Destination. Check the sum of the peak working sets for one Muster replica and PostgreSQL with C-01.FR-15 settings against 256 MB (about 244 MiB). A green load test alone cannot prove a budget the report only records. Record missing samples as missing proof. Report the extra large-group and repeated-render stress cases separately.

## UI

Expose **Message profiles** to readers and the default, palette and exclusions under Organization. Retain the Route layout entry. Three independently scrollable panels show structure, properties and interactive preview. Selection works both ways with keyboard and pointer. At 360 px switch panels without horizontal page scrolling or losing focus and selection. Show the source of each value, a reset control, read-only state and stale-save recovery. Keep a local editor form on failed writes. Support the four C-38 channel tabs, recent accessible Alert Groups, language, limits, technical output and the original test before the C-45 enhancements.

## API surface

Proposed additions to `/api/v1`. Keep the existing public operations usable. Define the schemas in OpenAPI first in their implementing stories. Apply cursor pagination, Organization scoping, public IDs, If-Match for configuration and RFC 9457 problems throughout.

| Method and path | Operation and result |
|---|---|
| GET /message-profiles and /message-profiles/{profile_id} | `listMessageProfiles` and `getMessageProfile` return summaries or the authorized document and its ETag. |
| POST /message-profiles and PUT /message-profiles/{profile_id} | `createMessageProfile` with a document or source ID and `updateMessageProfile` with validated content or metadata. Return created or updated object and ETag. |
| POST /message-profile-previews | `previewMessageProfile` accepts a `MessageProfileDraft`, common and channel overrides, optional Route changes, C-38 source, language, channel, optional Destination and event. Return effective tree, sources, diagnostics by ID and the available rendered result. |
| POST /message-profile-changes/preview and /message-profile-changes | `analyzeMessageProfileChange` returns `ProfileImpact` without writes. `applyMessageProfileChange` confirms one operation including assignments, transfer or deletion. |
| GET /message-profile-upgrade | `getMessageProfileUpgradeStatus` returns phase and counts only, with `system-status:read`. |
| Existing Organization, Route and test operations | Extend reads and writes with selections and explicit differences. `testDestination` accepts the unsaved profile as an alternative to the old layout. Reject conflicting inputs. |

### Terraform and OpenTofu

Read built-ins by key and manage custom profiles with ordered blocks and sparse changes. With no choice a new regular Route inherits. On updates preserve omitted choices. For either singleton and the Default route preserve omitted server fields even on first apply. The Organization must have a concrete choice. Explicit Route inheritance is distinct from omission. Show the exact destructive impact before apply. Bind confirmation to the plan and fail on intervening drift. Import reads without mutation. The next apply and each create or update set `managed_by=terraform` in either tool. UI changes warn and keep the mark. Singleton destroy clears the mark and removes state with a warning. Removing only state leaves the mark.

Use the merged S-276 server commit for S-282 and S-295 including S-287 for S-298, or a later verified superset. Record the full SHA and match `make spec-sync COMMIT=<sha>` to the development image for that commit. Verify again at the tag in the ordinary release process. Keep S-240 Maintenance windows and S-244 Loud and Quiet independent. Rebase old client updates on the newer contract. Neither a prior provider publication nor an unreleased server tag is a prerequisite.

## Acceptance

- **C-44.AC-1** Two startups show exactly one profile per built-in key in the Organization, the same public IDs, Compact selected and the five configured styles. A token without profile read access cannot list profiles. A foreign ID exposes neither content nor ownership. A catalogue read cannot grant access to Organization secrets.

- **C-44.AC-2** A Telegram limit of 5 over a base of 10 becomes 20 under a Route override and 7 under its Telegram override. Resetting those two overrides in sequence gives 20 then 5. Empty and false are explicit. Reject duplicate IDs, a second Summary, cycles and invalid placement with a field path. Moving neighbours around an inserted block preserves previous relative order. A preview creates no deliveries.

- **C-44.AC-3** A copy has fresh block identities and remapped references. Editing it does not affect the source. A no-op preserves its content revision. A successful material update records one before and after diff. Reject a system write, stale ETag, foreign Team, invalid emoji or failing title, body, line or Ack Timeout template without changing stored content. Require the impact operation for dependent resets.

- **C-44.AC-4** Returning a GET unchanged or omitting both flags preserves inheritance. Explicit false resets just its own setting and ignores the accompanying value. True with an empty label list stays explicit. An ambiguous field in an extended profile returns 422 with an RFC 9457 pointer and a remedy. Reject conflicting old and new inputs atomically. A token restricted to routes:write can still perform a valid old update.

- **C-44.AC-5** Switching the Organization default from A to B moves clean inheritors to B, pins customized inheritors to A and leaves explicit choices intact. Choosing a reset instead clears the displayed local changes only after confirmation. A new dependent Route, revoked permission or changed owner invalidates the analysis. An unused Team profile also blocks deletion of its Team. No partial reassignment or success audit survives a failed confirmation.

- **C-44.AC-6** On PostgreSQL 14 and 17 the check starts 0.2.5 before expansion, pauses its Route write, starts the candidate and observes the late transaction and fake requests on a shared data set. The check refuses identical binary revisions. It can interrupt and resume a batch without recreating the database. A separate disposable database completes up, down and up of the new migrations.

- **C-44.AC-7** A pre-upgrade Alert Group keeps the last known 0.2.5 presentation. For a new Alert Group a concurrent profile save produces exactly one coherent revision, including for later Destinations and Reopen. A late legacy write leaves dirty work or is refused at activation. Crash and resume creates neither holes nor duplicates. No backfill alone publishes or edits a Root message.

- **C-44.AC-8** With the worker paused a change to 3 followed by a switch to Detailed with 10 leaves the first Alert Group at 3 and a later one at 10. A second old write affects only those open at its own commit. An ambiguous pinned variant prevents even a uniquely mapped current Route update. Repeating a claimed job cannot restore stale Desired state or leak the patch to another Route.

- **C-44.AC-9** Two Integrations sharing a fingerprint produce two rows. Another firing from the first Integration replaces only its row. A difference on Alert 1001 still prevents a common value when only five rows fit. A legacy Desired state reads and re-encodes with the original hash. A new document round-trips each distinct block ID, repeated block kinds and all status styles. An excluded key does not leak through another alias. A block may opt back in without changing a sibling. A removed block or a count alone never consumes a detailed value.

- **C-44.AC-10** Active Alerts take the available places first. With a limit of one and ten eligible Alerts, show one and a link for the remaining nine. One eligible Alert with no instance or selected label produces no empty bullet or one-of-one count. After shortening, one link distinguishes remaining firing Alerts from remaining resolved ones. Enabled annotations that differ default to per-Alert text. Reject incompatible compact choices before saving. Natural pod-2 precedes pod-10. A hidden resolved Alert contributes neither a row nor an overflow count, while an eligible clipped one contributes to the count.

- **C-44.AC-11** At 10:00 a new Alert Group has no duration. At resolution at 10:20 it shows 20 minutes when enabled, hides it on Reopen and shows 40 minutes at 10:40 after a second resolution. A custom title without a number leaves the API title unchanged. Hiding service detail or buttons cannot suppress required warnings, assigned people before acknowledgement or Unclaimed, or enable an unavailable action.

- **C-44.AC-12** Two failing blocks on one Route stay independently visible. A successful substitute, another channel or saving a different profile cannot clear the outstanding failure. The final recovery clears the Route warning and MusterTemplateError. A preview failure is local to the editor. A stale successful render cannot clear a newer error. A broken root never calls itself recursively or publishes all excluded labels.

- **C-44.AC-13** A previously unmatched selected rule can match later. Updating a lookup changes the target on rerender. Deleting and recreating a rule under the same name does not add its new ID to an old Alert Group. When two URLs match one displayed value, the first links the value and the other remains named beside it. Removing the label or shortening its row never moves either URL to a different Alert.

- **C-44.AC-14** Two Integrations with one fingerprint keep their distinct reply values after a refire. Ack Timeout, Reminder, Attach and Detach retain their notices and original action semantics. An old queued body remains usable. If only an ambiguous fingerprint survives and there is no body, deliver the safe event text without guessing a source or dropping the reply.

- **C-44.AC-15** At each channel boundary, one unit below and above it, the preview explains every discarded block. Overflow counts and surviving links describe exactly the visible rows. A failed profile still produces the protected minimum. The final overflow link carries separate counts of omitted firing and resolved Alerts, excluding hidden rows. No split grapheme, open markup, broken link, accidental mention or partial strike survives. Never restore hidden buttons, disclose excluded labels or emit a second message to fit content.

- **C-44.AC-16** The test post and preview agree on section order, linked heading, button visibility, named links and the strike on every resolved line. Its test marker is visible and its controls are inert. Reject missing combined permissions before sending. Never commit the draft. A successful C-38 send clears Broken as before, a failure does not. Neither changes the Alert Group.

- **C-44.AC-17** The C-38 test and preview preserve nested formatting, visible text, emoji and links up to the 4096-character channel limit after markup processing. A long resolved entry shortens without losing its strike or link. A mismatched discussion target never becomes a posting address. No forum topic support is introduced.

- **C-44.AC-18** A section at 3000 characters and a payload at 50 blocks fit. One unit above either limit triggers explained shortening and still produces a single valid message. Text resembling a mention stays literal, a resolved multiline Alert retains each strike, and hidden controls cannot be reintroduced by shortening or fallback.

- **C-44.AC-19** All four flag combinations work. The old body, required root fields and Page layout remain valid. An unknown block uses its own fallback. A damaged layout or missing fallback yields exactly one complete body. Neither a missing edit capability nor a lost one issues editThreadReply. A legacy layout that would restore hidden content is omitted. A resolved row inside an active Alert Group uses its own pinned emoji.

- **C-44.AC-20** The example and an old Messenger consume the same v1 body. The new example edits the supplied reply ID only when configured. Declaring support without the handler fails at configuration. The new operation preserves the declared Bridge problem class and reason, including gone with edit_window_closed. Before strict decoding isolate an invalid optional layout for post, edit, reply and reply edit. A malformed required envelope still fails. The unknown-block and no-fallback cases match the shared corpus.

- **C-44.AC-21** The runtime-checkable ThreadReplyEditor accepts an edit of the original reply. A bridge without it runs unchanged and cannot advertise editing. Structured blocks work independently of editing. The new operation preserves the declared Bridge problem class and reason, including gone with edit_window_closed. An unknown middle kind with fallback keeps the surrounding blocks. Damage to the final block discards the entire optional layout before model validation. Invalid required fields remain errors.

- **C-44.AC-22** On both supported PostgreSQL test versions a mixed 0.2.5 upgrade resumes after interruption without a missing presentation. An addition and a resolution preserve each editable root ID and the correct Thread across all four channels. An old write after the boundary cannot bypass the fence. A saved profile never bulk-edits previous messages. Old jobs, delayed success, unavailable edit windows, Attach, Detach, Reopen and later Destinations obey their original delivery rules.

- **C-44.AC-23** Copying Detailed produces an independent editable entry. Choosing it as default on a clean Organization leaves a Route explicitly set to Compact unchanged. Reload shows persisted styles. Protected profiles have no save or delete action. A change requiring dependent resets is held for impact confirmation. A failed save keeps the entered values.

- **C-44.AC-24** Moving a block with the keyboard or pointer changes the unsaved preview. A draft with two label blocks, a channel override, a Route difference and an Alert line can be previewed and tested on all four channels before saving. A slow response for an older draft never replaces a later preview. If-Match failure retains input. Viewing a draft never sends or saves it. A test requires the appropriate permissions.

- **C-44.AC-25** The example with two RabbitMQ Alerts shows Group Labels and Common Labels once, every differing pair per Alert and every resolved line struck. The visible link and emoji occur once. An incompatible compact format reports the responsible field before save. Switching to the detailed format preserves selected labels. Disabling buttons does not change the Destination set.

- **C-44.AC-26** An added parent block appears after the nearest retained predecessor even when its neighbours are reversed. A Telegram limit of 7 resets to 20 and then 5. Other channels and existing local order are unchanged. Cancelling a transfer leaves old templates active. Local changes on deleted blocks require impact confirmation. A conflicting save retains the open draft.

- **C-44.AC-27** Moving a shared profile to Team X first replaces its Organization default if needed. Routes owned by X keep compatible differences. Only incompatible Routes need a substitute. Removing a Route owner follows the same flow. Cancelling keeps every previous value. A concurrent assignment invalidates the old confirmation and displays a new analysis. Team deletion remains blocked until even unused profiles have been moved or deleted.

- **C-44.AC-28** Both tools import a configured Default route without reset. The next apply sets managed_by to terraform. A second plan is empty. Explicit inheritance resets only after the displayed impact is confirmed. Drift after planning invalidates a destructive operation. Removing a singleton resource with destroy clears the management mark only. Removing it only from state keeps the mark. An unsupported server fails before mutation.

- **C-44.AC-29** An operator following the guide on an upgraded data set can select Detailed for new Alert Groups, retain one Compact Route and verify the old Alert Group remains unchanged until its next applicable event. The guide distinguishes body-only bridges, prior layouts and current blocks, documents a failed ambiguous write and makes no downgrade promise. No release relies on a future provider tag.

## Settings

Use the [shared table](../l1/defaults.md#message-profiles). The existing C-38 defaults still describe old documents. Product settings change through the configuration API only.

## What changes elsewhere

C-29.FR-1–8 and C-38.FR-1–17 describe the older defaults, shortening, heading and editor. Apply the new presentation rules to profiles and retain the compatibility reads, legacy inputs and explicit overrides described above. C-12.FR-6 recovery changes for profile rendering. C-08 work and C-09 retention preserve presentation separately. C-11 remains the delivery boundary. C-22.FR-20 and FR-21 require both schema copies and the CLI check. C-33 singleton and ownership rules apply. C-37 Attach and Detach, C-42 lifecycle tests and C-43 direct Pages stay intact. Outgoing webhooks, Storm summary content, routing, Loud or Quiet and new Team roles are outside scope.

## Related ADRs

See the [decision index](../../adr/README.md). ADR-0005 for delivery, ADR-0006 and ADR-0007 for database changes and coordination, ADR-0008 and ADR-0009 for API and UI, ADR-0010 for settings, ADR-0012 for templates, ADR-0014 for diagnostics, ADR-0016 for package boundaries and ADR-0017 for Bridge compatibility.

## Depends on

C-08, C-09, C-10, C-11, C-12, C-13, C-14, C-16, C-20, C-22, C-23, C-24, C-25, C-28, C-29, C-32, C-33, C-37, C-38, C-42, C-43. The earlier contracts provide the upgrade baseline. No release of C-35 or of the Terraform provider is required.

## Suggested story split

The [story map](../../stories/README.md#message-profile-delivery-plan) gives merge prerequisites. The [coverage table](../../stories/coverage.md#c-44) includes shared requirements.

- [S-257](../../stories/S-257-built-in-message-profiles.md) · Read the built-in Message profiles and their status styles.
- [S-258](../../stories/S-258-preview-message-profile-drafts.md) · Resolve four layers and preview an unsaved Message profile.
- [S-259](../../stories/S-259-manage-message-profiles.md) · Create independent profiles and choose the Organization defaults.
- [S-260](../../stories/S-260-route-message-profile-compatibility.md) · Assign a Message profile to a Route and preserve the old REST view.
- [S-261](../../stories/S-261-message-profile-impact.md) · Confirm profile changes and bulk replacements atomically.
- [S-300](../../stories/S-300-mixed-version-upgrade-check.md) · Exercise a rolling update with two different Muster binaries.
- [S-262](../../stories/S-262-pin-alert-group-presentation.md) · Pin complete presentation at Alert Group creation.
- [S-301](../../stories/S-301-apply-legacy-message-changes.md) · Preserve the recipients and order of legacy edits.
- [S-263](../../stories/S-263-profile-labels-and-annotations.md) · Compute Group Labels, Common Labels and annotations across the whole Alert Group.
- [S-264](../../stories/S-264-profile-alert-lists.md) · Order and format the Alerts inside a message.
- [S-265](../../stories/S-265-message-profile-heading-and-notices.md) · Render the linked heading, independent text, time and service information.
- [S-266](../../stories/S-266-message-profile-template-recovery.md) · Render existing templates and track independent failures.
- [S-267](../../stories/S-267-profile-link-rules.md) · Bind Link rules to displayed values and Alerts.
- [S-268](../../stories/S-268-profile-thread-events.md) · Render Thread replies from the correct Alert episode.
- [S-269](../../stories/S-269-message-profile-size-budgets.md) · Keep a protected minimum when blocks fail or a message is too long.
- [S-270](../../stories/S-270-mattermost-profile-test.md) · Send a C-38 test of a Message profile to Mattermost.
- [S-271](../../stories/S-271-telegram-message-profiles.md) · Render Telegram profiles and address channel comments.
- [S-272](../../stories/S-272-slack-message-profiles.md) · Render Slack profile blocks and notification text.
- [S-273](../../stories/S-273-bridge-structured-message-blocks.md) · Negotiate structured Bridge blocks and independent Thread editing.
- [S-274](../../stories/S-274-go-bridge-profile-blocks.md) · Support structured messages and optional Thread editing in the Go SDK.
- [S-275](../../stories/S-275-python-bridge-profile-blocks.md) · Support structured messages and optional Thread editing in the Python SDK.
- [S-276](../../stories/S-276-activate-message-profile-delivery.md) · Activate profiles and reconcile existing Root messages.
- [S-277](../../stories/S-277-message-profile-catalogue.md) · Open the Message profile catalogue and select an Organization default.
- [S-278](../../stories/S-278-visual-message-profile-editor.md) · Edit structure beside a live Message profile preview.
- [S-279](../../stories/S-279-message-block-properties.md) · Configure block content, order, visibility and shortening.
- [S-280](../../stories/S-280-profile-channel-and-route-overrides.md) · Override channel and Route structure and transfer templates.
- [S-281](../../stories/S-281-profile-assignment-dialogs.md) · Confirm assignment changes and incompatible Team ownership.
- [S-282](../../stories/S-282-terraform-message-profiles.md) · Manage Message profiles and explicit assignments in Terraform and OpenTofu.
- [S-283](../../stories/S-283-message-profile-upgrade-guide.md) · Document and verify the change from legacy layouts to Message profiles.
