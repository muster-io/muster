# C-46. Message drafts and profile history

[L2 index](../L2.md) · Release: proposed for 0.2.x · UI: yes · Depends on: C-20, C-25, C-33, C-44, C-45

**Goal.** Recover work after closing the editor, resolve concurrent edits and restore earlier presentation without changing existing Alert Groups or losing someone else's draft.

## Scenarios

1. An Admin opens the same Route in two tabs. One save succeeds while the other tab still has unsaved changes. After a browser restart the second draft can be merged against the newly saved Route.
2. An Admin restores a version from before a Team transfer. A selected Link rule has since disappeared. The editor identifies it, shows the current owner and assignments, and asks for repair or explicit removal before saving.
3. With one retained version an Admin prepares a profile deletion. Another writer saves different content. The count is still one. The old confirmation fails and the Admin can inspect the actual version about to be lost.

## Functional requirements

### Retention and local editing

- **C-46.FR-1** When history becomes available, initialize exactly one current version for each existing custom profile. Save later content changes and the attributed version atomically. The Organization keeps the latest 50 by default and may select 1 through 100 including current.

- **C-46.FR-2** Autosave only the editable profile or Route message settings, base content, revision, ETag and differences in the browser. Scope each draft to the installation, Organization, user, object and editing identity. No application quota or draft export is introduced.

- **C-46.FR-3** Compare the draft base, latest server value and local changes by stable block identity and parameter. Merge disjoint edits and ask for an explicit choice for conflicting values, deletion versus modification and competing block orders.

- **C-46.FR-4** Keep at most 100 reversible editing actions per active editor in memory. Group continuous typing into meaningful actions. Structural edits, parameter resets and channel-specific changes restore their previous local values.

### History and restoration

- **C-46.FR-5** A reader can browse versions, author, time and revision, compare content and preview it with current dependencies when permitted. A writer can create an independent copy. Organization settings expose retention. Deletion displays the exact irreversible loss.

- **C-46.FR-6** Open a retained version as a candidate draft. Preserve current profile name, ownership, assignments, Organization settings and current Route differences. Offer a separate copy or merge with unsaved work. Require current validation, preview and impact review before save.

- **C-46.FR-7** Terraform and OpenTofu can set the test marker on supported messenger Destinations and configure the Organization retention limit. Omitted fields preserve imported server values. Sessions, versions and drafts are never independent resources.

- **C-46.FR-8** The guide distinguishes local drafts, tab-bound test references, Undo, current server content, retained versions, Audit log and the lifetime presentation of an Alert Group.

### Shared requirements

- **C-46.FR-9** Retention, history reads, restoration, confirmation and deletion must agree on the current revision and current dependencies. Never infer identity from the count. Preserve the lifetime presentation independently of the version store.

- **C-46.FR-10** The recovery table separates unsaved editor content, local history, tests and saved versions. No editor may discard another editor's work or make a remote change through a local undo.

### Recovery table

| Data | Owner and lifetime | After reload or removal |
|---|---|---|
| Local draft | Browser, installation, Organization, signed-in user, object kind and ID or unsaved document ID, editing identity and local revision | Recover the matching base and changes, including after closing. A duplicate tab gets a new identity. Never offer a draft to another user. |
| Undo and Redo | Active editing session in memory | Clear on reload and successful save. Do not restore discarded history from disk. |
| Test messages | Server-owned bindings with only an opaque tab reference under C-45 | Apply the independent reload, restoration and expiry rules. Closing a draft never authorizes deletion of a message. |
| Saved content | Immutable per-profile versions with current version, content, author and business time | Prune by the Organization limit or delete with the profile. Preserve audit records separately. |
| Effective presentation | Owned by the Alert Group for its lifetime | No dependency on an editor, profile row or retained version. Continue to apply C-44 compatibility changes. |

### Local persistence and conflicts

Persist only the profile document or the message part of a Route, its base content, revision, ETag and explicit changes. No real example, imported JSON, rendered output, exported payload, test ID, authentication data or Undo stack. Enforce the existing API request limit independently. No application storage quota, operator setting, saved-example collection or draft export. A browser write failure shows a persistent warning and keeps both the previous good copy and the current in-memory input.

Use conditional local writes and removal against the exact editing identity and local revision submitted. Never delete input added during a request. A restored tab with uncertain exclusive ownership works on an independent copy. A missing server object may not be silently re-created. Offer a separate copy of recoverable content subject to current permissions. This does not recover deleted server history.

Compare base, server and draft by block ID and parameter, treating order as one change. Combine non-overlapping changes, ask about competing values or order, and require a decision for deletion versus editing. Show inherited sources after merging. Recompute preview, dependencies and impact against the new base and ETag. A second conflicting write restarts comparison. Cancel preserves the prior draft.

Continuous typing is one coherent action until the editing context changes. A completed drag, keyboard move, reset or accepted merge is one action. Undo affects local state only, including channel and structure. Redo reapplies it until another action clears that branch. After 101 distinct actions only the latest 100 can be undone. Reload and a successful save reset the stack. Calls, server writes and manual cleanup never enter it.

### Versions and removal

Apply the C-44 phase protocol before enabling history. During the mixed C-45 and C-46 period track saves, transfers and deletions and reconcile their current content. When activated create one initial version per surviving custom profile, using its current content revision. Record initialization as such with the system actor if original attribution is unavailable. Do not fabricate older changes. The old writer guard and stale confirmation check also apply to old deletion requests. Repeated activation never duplicates a version. A new profile starts with its own initial record. Built-ins do not accumulate history.

For later writes compare canonical document content including order, templates, explicit equal overrides, false and empty values. Ignore formatting and technical differences. A material change atomically writes the content, audit and a new monotonically increasing attributed version. There is no publish step. A rename or owner transfer alone changes the resource ETag and audit, preserving versions. Organization style and Route edits are not saves of a custom profile.

Count current content toward `organization.message_profile_history_limit`. Reject non-integers and out-of-range updates without mutation. Serialize a reduction with simultaneous saves. Remove oldest records first on a save or reduction, retaining current content. An increase never restores evicted versions. At one there is no earlier record for comparison. Test 0, 1, 50, 51, 100 and 101, two writers and an unchanged count after eviction. A removed version returns an explicit unavailable result, never another version under the same number.

Before deleting a profile display the exact number including current, irreversible loss, affected assignments, substitutions and lost differences together. Bind the confirmation to actor, Organization, profile ETag, head version ID, retained set, current limit, dependency revisions and proposed changes. A separate `version_loss_acknowledgement` carries the displayed count and the identity of that retained set after explicit consent. Returning the opaque impact handle alone, even a fresh one, is insufficient. After activation every path including requests from the earlier UI and provider returns 409 without deletion when that acknowledgement is absent. Recheck all together with permissions at commit. A changed head with the same count requires new analysis. Delete profile and its versions atomically with replacements, resets and the Audit log. No recycle bin. Never delete Link rules, audit history or pinned presentations.

### Restoration

A retained version opens as a draft of the historical content. Read current Link rules and Lookup tables. Show missing references, require their repair or explicit removal and test the candidate. The user may merge with unsaved work or create an independent copy. Keep current name, owning Team, assignments, Organization choices, palette, exclusions and version limit. Never recreate prior Route overrides. Changes that invalidate existing differences go through the same explicit impact confirmation as an ordinary edit. Only a validated, explicitly saved content change appends a version. A cancellation, eviction or permission change cannot overwrite the local input.

## UI

Offer **Recover draft**, **Compare changes**, **Undo**, **Redo** and an accessible conflict panel in the profile and Route editors. Show base, current and local values, conflicting order and deletion separately. Versions are available on a custom profile to readers. Show author, time, version number and current state. Require appropriate preview or write access for preview, restore, copy and save. Show the irreversible count in the shared delete dialog, and show retention and its consequences in Organization settings. Provide English and Russian labels, keyboard navigation and the same operations on a 360 px screen.

## API surface

| Method and path under `/api/v1` | Operation and result |
|---|---|
| GET /message-profiles/{profile_id}/versions | `listMessageProfileVersions` uses cursor pagination, latest first, with stable version identity, author, timestamp and current marker. |
| GET /message-profiles/{profile_id}/versions/{version_id} | `getMessageProfileVersion` reads one authorized immutable document in its own Organization and profile. Missing or foreign content never falls through to current content. |
| Existing profile and change operations | Read with `message-profiles:read`. Save with `message-profiles:write`, If-Match and all applicable impact checks. Retain ordinary 412 for stale resource tags and 409 for stale analysis. Restoration has no write endpoint of its own. |
| Existing Organization operations | Read and change the retention setting under Organization permissions, ETag and audit. Report invalid values with 422 at the exact field. |

No public API for storing drafts or Undo. Extend the provider's Organization and four messenger Destination resources on a compatible S-295 server including S-287. Preserve omitted server values, require a fresh plan on drift and keep the singleton destroy semantics of C-44. For a custom profile show version loss in the plan. Require explicit matching consent to that analysis before apply. Reject blind destruction, including after a fresh analysis without consent.

## Acceptance

- **C-46.AC-1** With a full history at 1 or 50, a concurrent save changes version identity even though the count stays constant. An older deletion confirmation is rejected. Confirmed deletion removes all versions with the profile, keeping Audit log and pinned presentations. Only semantic document changes advance history. A no-op, rename or transfer alone creates no content version. A failed save creates none. Lowering the limit cannot remove current content or reuse a number. A current impact handle alone does not confirm version loss. Decline a deletion lacking separate explicit acknowledgement, including requests from earlier clients.

- **C-46.AC-2** Two tabs of one Admin edit the same profile independently. A successful save in the first does not erase the second or newer local input entered while the save was pending. Reopening can recover the matching draft. A storage failure keeps the form and last good copy, with a visible warning. Real examples, imported JSON, rendered output, payloads, test references and Undo stacks never enter persisted drafts.

- **C-46.AC-3** The user can keep a local label alias and a remote colour change together, choose block order as a unit and preview the recomputed result before saving against the new ETag. A second concurrent change restarts comparison. Cancelling, an invalid merged document or a rejected impact analysis never discards the draft or silently resurrects a deleted block.

- **C-46.AC-4** After 101 independent actions Undo can reverse exactly the last 100. Redo restores them in order. A new action after Undo clears the redo branch. A successful save and page reload start a fresh stack. A failed save preserves it. Neither command can repeat a send, revoke a server save, remove a post or change a live assignment.

- **C-46.AC-5** At a full limit of 1 or 50, another writer changes the head after analysis. The dialog refreshes and demands confirmation again even if the number shown is identical. Only explicit acceptance of the displayed count and version set permits a deletion submission. An evicted version is reported unavailable. Missing rules are identified. Readers without preview or write permission cannot exercise those operations. Cancelling a lower limit preserves history.

- **C-46.AC-6** After an old version is selected the server stays unchanged. A changed save creates one new monotonic version. Unchanged content creates none. Formerly removed local differences never reappear. An evicted version, deleted profile, missing rule, second writer or cancelled operation cannot overwrite local work. A removed dependency must be repaired or explicitly removed before save.

- **C-46.AC-7** Each tool imports a marked Destination and an Organization with a custom limit, preserves both when omitted, applies explicit changes and produces an empty second plan. Limits below 1 or above 100 fail before mutation. A stale destructive change requires a fresh plan. Destroying the Organization resource leaves settings in Muster. Neither tool controls the session timeout. Neither an implicit destroy nor a stale acknowledgement can remove profile versions.

- **C-46.AC-8** An operator following the guide can reconcile two editors, restore a retained version through a draft and verify an earlier Alert Group keeps its appearance after a profile is replaced and deleted. The guide identifies what F5, closing a tab, loss of storage, pruning and deletion remove. It never promises exported drafts, restoration of deleted assignments or undoing a messenger action.

## Settings

See [shared settings](../l1/defaults.md#message-profiles). Retention is per Organization. Undo is fixed per editor and never a server retention setting.

## What changes elsewhere

Extend C-44 impact confirmation and the C-33 provider. Leave C-45 session ownership and timeouts unchanged. No export of drafts, scheduled publication, new Team role or grant, or rollback of routing and ownership.

## Related ADRs

See the [decision index](../../adr/README.md). ADR-0006 and ADR-0010 govern saved configuration. ADR-0008, ADR-0009 and ADR-0016 govern the API, browser and storage boundaries.

## Depends on

C-20, C-25, C-33, C-44, C-45. Use the earlier capability acceptance and server contract before exposing the dependent controls.

## Suggested story split

The [story map](../../stories/README.md#message-profile-delivery-plan) gives merge prerequisites. The [coverage table](../../stories/coverage.md#c-46) includes shared requirements.

- [S-295](../../stories/S-295-retain-message-profile-versions.md) · Retain versioned Message profile content on save.
- [S-292](../../stories/S-292-local-message-drafts.md) · Recover separate browser drafts for concurrent editors.
- [S-293](../../stories/S-293-merge-message-draft-conflicts.md) · Compare and merge conflicting profile and Route edits.
- [S-294](../../stories/S-294-undo-message-profile-edits.md) · Undo and redo the last hundred editor actions.
- [S-296](../../stories/S-296-browse-message-profile-history.md) · Inspect saved versions and confirm irreversible history deletion.
- [S-297](../../stories/S-297-restore-message-profile-content.md) · Restore historical content through a reviewable draft.
- [S-298](../../stories/S-298-terraform-message-test-and-history-settings.md) · Manage test markers and profile history limits in both Terraform tools.
- [S-299](../../stories/S-299-message-draft-recovery-guide.md) · Document recovery, retention and the limits of restoration.
