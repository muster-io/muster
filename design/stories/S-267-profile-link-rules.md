---
id: S-267
title: "Bind Link rules to displayed values and Alerts (BE)"
capability: C-44
kind: be
layer: L2
depends_on: [S-262, S-264, S-265, S-125]
covers: [C-44.FR-13, C-44.FR-33, C-44.AC-13]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - design/db/schema.md
  - internal/api/messageprofiles.go
  - internal/api/messageprofiles_test.go
  - internal/links/render.go
  - internal/links/render_test.go
  - internal/links/lookup_test.go
  - internal/links/rules.go
  - internal/links/query.sql
  - internal/messageprofiles/profiles.go
  - internal/messageprofiles/projection.go
  - internal/messageprofiles/projection_test.go
  - internal/messageprofiles/upgrade.go
  - internal/messages/message.go
  - internal/messages/profilelinkowners.go
  - internal/messages/profilelinks.go
  - internal/messages/profilelinks_test.go
  - internal/messages/profilepreview.go
  - internal/messages/profilepreview_test.go
  - internal/messages/profiletemplates.go
  - internal/messages/profiletemplates_test.go
  - internal/messages/query.sql
  - internal/messages/render.go
  - internal/messages/render_test.go
  - internal/messages/replies.go
  - internal/messages/profilelabels.go
  - internal/messages/profilealerts.go
  - internal/messages/profileannotations.go
  - internal/routing/messageprofiles.go
  - internal/routing/messageprofiles_test.go
  - internal/delivery/render.go
  - test/e2e/message_settings_test.go
  - test/e2e/profile_labels_and_annotations_test.go
  - test/e2e/profile_link_rules_test.go
  - test/load/profile_test.go
acceptance:
  - "[C-44.FR-13, C-44.AC-13] A previously unmatched selected rule can match later. Updating a lookup changes the target on rerender. Deleting and recreating a rule under the same name does not add its new ID to an old Alert Group."
  - "[C-44.FR-33, C-44.AC-13] When two URLs match one displayed value, the first links the value and the other remains named beside it. Removing the label or shortening its row never moves either URL to a different Alert."
verify: "make ci e2e-go"
operator_attention: false
issue: 996
---

# S-267. Bind Link rules to displayed values and Alerts (BE)

## Scope

**IN**

- Select all current Link rules or explicit IDs per profile. Pin the selection before condition matching. Evaluate the current definitions and Lookup tables when rendering. Deduplicate equal URLs and use named links for Runbook, Dashboard, Source and rule output.

**OUT**

- S-269 handles clipping. S-276 checks quiet delivery updates.

## Contracts

- [C-44](../prd/l2/C-44-message-profiles.md) · C-44.FR-13, C-44.FR-33, C-44.AC-13.
- `previewMessageProfile`, `ProfileLinkBlock`, `link_rules`, `lookup_tables`, `alert_group_presentations`, `C-12.FR-9`.
- Use flat domain packages and scoped queries. For a new operation update OpenAPI before generation. For a database change use expand/contract, update the schema and do not edit an applied migration.

## Steps

1. Describe the input, response, permissions and problem variants in the specification. Regenerate and check compatibility with an existing request.
2. Bind by original label and Alert identities before applying display names. Test the shared list, per-Alert placement and linked label values against rule changes, stale IDs, lookup failure and two equal URLs.
3. Prove the successful and refused or degraded cases in `test/e2e/profile_link_rules_test.go`. Compare observed side effects with the acceptance statements. Finish with `make ci e2e-go`.

## Verification

Use `muster dev` with the [development fixtures](README.md#5-verification). Use authenticated `curl` relative to `/api/v1` and `psql` for database observations. Advance the development clock for business time.

Inspect the original rule IDs under each channel in `alert_group_presentations.document` before a non-matching
rule starts to match. Check the Root message in a fake messenger after a condition change, a Lookup table edit
and a deletion and recreation by name. Compare the pinned ID list again and open a new Alert Group. Verify
that only the new group can use the new ID. Repeat the Quiet update check for an existing rule and keep the
unactivated reader's behaviour covered independently.

Preview the same Alert Group with a draft in each placement. Compare the href and rule ID with the current
selection and the target block, row and value. Check explicit IDs with and without `link-rules:read`, a missing
ID and an invalid placement. A broken optional rule leaves the body usable and a diagnostic on the preview.
Compare template errors, durations, logs, Route warning, Timeline and delivery state across repeated previews.
Keep the Ack Timeout notice's shared links restricted to the frozen channel selection. Use a real Lookup
table, equal URLs, two Integrations sharing a fingerprint, a refire, hidden and moved rows,
an alias and values with equal visible prefixes. In the existing two-Integration webhook scenario,
compare the href to the Integration and episode of the target row, then verify that a move never
restores the first episode. Exercise Runbook, Dashboard and Source in both languages.

Empty a Lookup table, populate it and empty it again. In each Root message keep the same Custom text,
resolved visibility and Bridge commands, including the first Snooze duration. Repeat with a template.
Rename the first rule on a linked value without changing its URL. Check the name in preview, unchanged
Desired state version and no edit in the fake. Renaming a visible adjacent rule must still cause a Quiet edit.

In both a real Alert Group and its Stored Snapshot, display only the oldest of 1001 firing Alerts.
Check its two rule URLs and Source, including after a refire. Preserve the separate 1000-Alert template
context. Compare plans and client allocations for both settings of the latest-episode check on PostgreSQL
14 and 17. In Compact and a legacy presentation, refire and then move an Alert and verify that neither
the earlier episode nor its links return in the Root message.

Repeat with 1000 newer Alerts followed by two with the same pod and different nodes. Showing the
oldest row alone must never transfer links from the first owner in C-12 order. Show both rows, reverse
their display order and check the owner's node in both hrefs. In a group of 1001 show just the newest
row and two unique aggregate values, one found only on the oldest Alert. Check both URLs on that value,
with 1000 Alerts in the template. Repeat both checks on the Stored Snapshot. Include a superseded
membership inside the first 1000 and verify latest-episode, resolved visibility and exclusion handling.
On PostgreSQL 14 and 17 measure the batched owner query with EXPLAIN (ANALYZE, BUFFERS) and client
allocations, including large annotations. Check that two requested pairs on one owner return its labels
once. Check that a complete sample, a hidden aggregate and an unmatched rule add no owner query.

Move Links before Summary and compare the group rule's location in preview and delivery. Independently
select eleven valid Information fields. Check that delivery preserves every field, while a compatible
ten-field Compact channel can still use the preceding layout.
Reorder all four parts of a compatible Compact layout through the preceding editor, before and
after pinning. Keep its trailing Links line at the end. Preserve explicit profile moves and reset
the preceding edit without changing the original order.

In a copy of Compact put Telegram Links before Alerts, with Annotations before both. Through the
preceding editor swap just Information and Text, then reset. Compare the position of a group link
on an existing recipient and a newly frozen channel at each step. Check the unaffected channels too.
Then move Alerts ahead of Labels so that Links temporarily comes last. Open another Alert Group,
reset the order and compare the group link on both recipients and a third opened after the reset.
Exercise all 24 orders, repeat the write and reset across the profile, profile channel, Route
and Route channel layers. Round-trip the private documents, including one without the optional
position binding. Change the parent separately and check that a legacy edit never imports the
new link position or settings into an existing group. Check the ordinary Compact document stays
unchanged and the position binding alone has no effect on the rendered payload or its hash.
For Information below ten fields try a repeated pod field and a label named `service name`. Compare
preview and delivery for the complete ordered list, including both occurrences of pod where selected.

**Failure check.** When two URLs match one displayed value, the first links the value and the other remains named beside it. Removing the label or shortening its row never moves either URL to a different Alert.

## Open questions

None.

## Notes

- Exercise the candidate path in an isolated development database with fakes. Keep the preceding production path usable until S-276. Never send to an installation used by customers.
- Until S-276, retain the C-38 delivery projection for a compatible Compact channel, legacy presentations
  and successful Route Root templates. Check the resolved channel against the Compact preset and the
  settings that the old layout can represent. A rule match or a Lookup result never chooses a renderer.
  At S-276 remove this temporary Compact boundary for new groups. Preview already uses the actual placement.
  Preserve the preceding compatibility checks independently of the new profile cases.
- Reuse the Route layout's field conversion and validation before choosing the preceding renderer.
  Its compatibility view can fall back to a different field list, so the view alone cannot prove that
  a channel can use this renderer. Preserve the position of Links among the four movable parts on
  every channel when merging an order written by the preceding editor.
- A legacy edit can put a profile link last temporarily. Preserve its original placement in the
  private channel document even for a recipient created during the edit. Reuse the saved Route
  positions when freezing it. This keeps repeated legacy saves and resets independent of later
  parent edits. The public API and the schema of the database tables stay unchanged.
- Keep the C-12 template context bounded independently of the profile display order. A displayed row
  supplies its own annotation and Source links. Beyond that context, use one scoped read in the same
  transaction for missing original pairs of matching rules on eligible rows and displayed aggregates.
  Choose each first owner before the display limit and return its labels once, without annotations.
  Stored Snapshots already contain the required Alerts. Only the editor needs the source rule ID or
  the name behind an inline value.
- S-262 already freezes every channel's selected IDs before matching. Reuse that document and the existing
  permission and error handling. The evaluator needs the selection, original pairs and a read-only mode.
  Select IDs before the rule read limit. Carry membership identity from the scoped Alert read through the semantic blocks and expose only public
  preview references. Check actual pinned delivery separately from the draft resolver. The dev rerender
  fixture must change an existing rule to exercise Quiet updates on groups created before the change.
- Suggested commit — `feat(messages): bind Link rules to displayed values and Alerts`.

## Coverage

| Requirement | Coverage | Completed with |
|---|---|---|
| C-44.FR-13 | full | — |
| C-44.FR-33 | partial | S-263, S-264, S-265, S-266, S-268, S-269, S-279 |
| C-44.AC-13 | full | — |
