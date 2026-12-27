# Muster API

`openapi.yaml` is the source of truth for the HTTP API (OpenAPI 3.1.2). It is written before the code it describes, reviewed
like code, and served by the binary at `/api/v1/openapi.yaml`. Generated code (`internal/api/gen/`, `pkg/apiclient/`,
`web/src/api/gen/`) is checked in, `make generate` regenerates it, and CI's `generate` job fails on stale output.
`info.version` is Muster's version: release-please sets it in the release pull request, and the generated code leaves
it out, so a release changes no generated file. Compatibility does not follow this number: CI's `oasdiff` job reports
the breaking changes of each pull request without blocking it before 1.0, the maintainer reviews them, and a breaking
change goes only into a new minor version, with the next layer.

The specification is licensed MIT (`info.license`, `NOTICE`), as the Bridge protocol is, so that clients generated from
it — the Terraform provider in `muster-io/terraform-provider-muster` among them — may carry any licence, while the
server that implements it stays AGPL-3.0-only (ADR-0001).

## How the spec is organised

- **One file.** `paths` are grouped by tag, one tag per capability area: Sessions, Profile, Users, OIDC, Audit log, API
  tokens, Organization, Integrations, Ingest, Messenger callbacks, Routes, Teams, Schedules, Alert groups, Live
  updates, Connections, Destinations, Links, Message profiles, Templates, Account links, Request log, System, Health and metrics, Outgoing
  webhooks.
- **Servers and listeners.** The default server is the app listener, `{public_url}/api/v1`. Operations on the other
  listeners carry their own `servers` entry: ingestion, Heartbeat and messenger callbacks use `{ingest_url}/api/v1`; health
  and metrics use the internal listener. Every operation also names its listener in `x-listener`. One operation of the
  app listener is outside `/api/v1`: the personal iCal feed, `getIcalCalendar` at `{public_url}/ical/{token}.ics`, with
  its own `servers` entry; it is served by hand and left out of the generated server and client
  (`exclude-operation-ids`), since a wildcard of the standard library's `ServeMux` is a whole path segment.
- **Components.** `schemas` hold resources, `*Input` request bodies and `*List` pages; `parameters` hold pagination,
  `If-Match`, the Alert Group filters and path ids; `responses` hold the shared problem answers (`400`, `401`, `403`, `404`,
  `409`, `410`, `412`, `413`, `422`, `428`, `429`, `500`, `503`) with examples.
- **Outgoing webhooks.** The events-mode request that Muster sends is described under the top-level `webhooks` object
  (`OutgoingWebhookEvent`, `version: 1`, with the `webhook-id`, `webhook-timestamp` and `webhook-signature` headers); the
  request body has one example per event name.
- **Live updates.** `GET /live-updates` is a server-sent events stream. OpenAPI 3.1 cannot type event streams, so the
  event data is the schema `HintEvent`: one object `{type, id}` whose `type` enum lists every hint and whose `id` is a
  `public_id` or `null`. The stream starts with `retry: 3000`; when the session ends the server closes it and the
  reconnect gets `401`, which stops `EventSource`.
- **Ingestion is not typed.** The two ingestion operations take any bytes (`*/*`, binary) and the handler stores the raw
  body, so they are excluded from request validation and never answer `400`. `AlertmanagerWebhook` documents what
  processing expects. The draft preview uses that schema to validate supplied Alertmanager JSON on the app listener.

## The Bridge protocol (`bridge.yaml`)

`bridge.yaml` is a second, separate specification: the HTTP protocol that a **bridge** implements so that Muster can
reach a messenger it has no native support for (ADR-0017, capability C-22). Muster is its client, and the bridge its
server; the `webhooks` entry `bridgeEvent` is the one request that goes the other way, an event the bridge pushes to
Muster's ingest listener. It is versioned by its paths (`/v1/`) and by `protocol_version` in `GET /v1/info`, not by
Muster's release, and it is licensed MIT (`info.license`), as `openapi.yaml` is and unlike the rest of the
repository, so that a bridge may be derived from it and stay closed. `make lint` runs Redocly over it with the same
rules. Muster's own operations for Bridge Connections and Destinations, and the push callback itself, are in
`openapi.yaml`, added by the stories that implement them.

The bridge libraries for Go and Python, `muster-io/muster-bridge-go` and `muster-io/muster-bridge-python`, each keep a
copy of `bridge.yaml`, generate their types from it and fail their CI when the copy differs from the one on `master`
here, so a change of `bridge.yaml` reaches each library as a pull request there (ADR-0017).

### Optional structured messages and Thread editing

A messenger can offer `structured_blocks` and `edit_thread_replies` separately. Omission means false. Neither
affects deletion, direct Pages or Notification gateways. Keep the existing Compact projection only when it represents
the complete visible content. In particular, do not reconstruct a hidden number. A bridge offering blocks can receive
only the ordered blocks and explicit visibility flags in the Root layout. A Thread layout contains only blocks.

Validate the mandatory envelope separately. Check every block before rendering. An unknown kind with a usable
CommonMark fallback replaces only that occurrence. For a damaged layout or absent fallback, use the complete body
once. The full JSON request for creating or editing a Root message or Thread reply, after UTF-8 encoding and escaping,
may occupy up to 4,194,304 bytes inclusive. The CommonMark body and plain Root title have independent limits.

For a Quiet edit, use the exact reply ID returned by `replyInThread` as one percent-encoded path segment of
`PATCH /v1/thread-replies/{reply_id}`. Include the original channel, parent message ID and returned Thread reference.
Recheck support and the original Connection before editing. Never replace the reply automatically. See
`api/testdata/profile-blocks/` for the conformance fixtures shared with the Go and Python libraries.

## Conventions (ADR-0008)

| Topic | Rule |
|---|---|
| Identifiers | Plural kebab-case nouns; URLs use the opaque `public_id`, never internal ids or `#N`. |
| Public ids | A type prefix of one or two letters and 12 random characters of Crockford base32 (60 bits), such as `AGK7M3QX9P2RTA`; see [`public_id` format](#public_id-format). Responses use the canonical upper case; input is case-insensitive and normalized. |
| Actions | A state change of an existing resource is a verb sub-path (`/acknowledge`, `/disable`, `/accept`, `/reset-totp`); a result the server computes or creates is a plural noun (`/checks`, `/tests`, `/previews`, `/confirmation`). |
| Pagination | `cursor` and `limit` (default 50, maximum 500); responses carry `next_cursor`. No offsets. Short lists that a page always shows whole are complete and not paginated: `listMySessions`, `listSystemNotices`, `listRoles`, `listPersonalAccessTokens`, `listServiceAccountTokens`, `listSeverityValues`, `listIntegrationTokens`, `listAlertmanagerRoutes`, `listRoutes`, `listRouteProfiles`, `listRouteSuggestions`, `listRouteLabelSuggestions` (at most 50), `listTeamUsers`, `listAlertGroupDeliveries`, `listSnoozePresets`, `listConnectionChannels`, `listDestinationSecrets`, `listMyAccountLinks`, `listLinkableConnections`, `listUserAccountLinks`, `listMyGatewayContacts`, `listUserGatewayContacts` and `getOnCallNow`, one entry per Team. The statistics are complete and not paginated either: `getAlertGroupStatistics`, one item per Route, Integration or Team, or one item for the whole selection with `group_by=all`; `getAlertGroupActorStatistics`, one item per person; `getAlertTitleStatistics`, the noisy alert titles, up to `dashboard.noisy_alerts`; and `getPageStatistics`, one item per User Paged. |
| Filters and sorting | Query parameters: `status`, `route`, `from`, `to`, `q`, `number`, `label`, `sort` with an allowed list (`-` sorts descending). `label` is a whole Alertmanager-syntax Matcher, repeated and combined with AND: `label=namespace%3D%22payments%22&label=pod%3D~%22api-.*%22`. There is no per-label shorthand. Alert Group queries default to the last 7 days; `number` ignores the range. `team` takes a Team's `public_id` or `mine`: on `listRoutes` and `listDestinations` a Team that does not exist matches nothing, while on `listAlertGroups` and `getAlertGroupCounts` it is `422` `unknown_id`, as `route` and `integration` are there, and a deleted Team still matches the Alert Groups that keep it. |
| Errors | RFC 9457 `application/problem+json` (`Problem`) with a stable `type` URI, a stable `code` where a refusal needs one, and `errors[]` items with a JSON `pointer` and a stable `code`. `x-problem-types` lists the types; `x-problem-codes` lists every code per type. An operation that this build does not implement yet answers `501` (`not-implemented`). |
| Concurrency | Configuration resources return `ETag` and the same value as `etag` in the body; updates are `PUT` with `If-Match`; `412` on a mismatch, `428` without the header. The Routes list ETag covers the order for `PUT /route-order`. Deletes and `setDestinationSecret` take an optional `If-Match`. |
| Omitted and null | On an update an omitted optional field keeps its stored value and an explicit `null` clears a nullable one (an optional Secret such as a proxy password or the outgoing heartbeat URL included). A deliberate choice is a field of its own: a Snooze is `{until}` or `{no_end: true}`, never a missing value. A setting that follows Muster's default until it is set reads with the default resolved beside a flag saying whose it is, such as a Route's `own_message_labels` and `message_labels`, and `own_message_layout` and `message_layout`: with the flag false the value is ignored, so a client that sends back what it read never turns Muster's default into a layout of the Route's own, and a change of the default changes no ETag. |
| Conflicts | `409` for natural-key conflicts, resources in use and refused Commands (`command-refused` with a `code`). Adding a person to a Team they are in already is idempotent instead: `addTeamUser` answers `201` with `Location` when it adds the person and `200` when they were in the Team by hand already. |
| Rate limits | `429` with `Retry-After`, per token; ingestion is not rate-limited. Calls on the interactive path (checks, channel lists, link codes) answer `503` with `Retry-After` when no limiter token is free in time. |
| Time and units | RFC 3339 UTC; durations are integer seconds in `*_seconds`. Exceptions: retention periods and the windows of value lists are whole days in `*_days`, measured latencies are milliseconds in `*_ms`. |
| Enums | snake_case values. Kebab-case stays in URL segments, problem types and the `type` of live-update hints. |
| Secrets | Write-only in `*Input` schemas (`writeOnly: true`); reads show `<field>_status` with `set` and `updated_at`. Free text that may echo a remote answer (`error`, `reason`, `message`, `response_body`) is masked. |
| Nullability | Only `type: [T, "null"]`; a nullable object is `oneOf: [{$ref: …}, {type: "null"}]`, generated as `nullable.Nullable[T]`. A required nullable field (such as a hint's `id`) is always present, `null` meaning "none". |
| Actors | An Owner is always a User (`UserRef`). A Service account cannot become an Owner; the resolver of an Alert Group and the author of a Note are an `ActorRef` (a User or a Service account). |

### `public_id` format

Entities keep two identifiers: the `#N` of an Alert Group, for people, and the opaque `public_id` of every resource, for
URLs, the API and signed buttons. A `public_id` is a type prefix followed by 12 random characters of Crockford base32 —
`0`–`9` and `A`–`Z` without `I`, `L`, `O` and `U` — generated in Go (60 bits). The prefixes use the same letters, so a
whole id can be normalized; each type has its own, and all current prefixes have two letters. Responses always carry the
canonical upper-case form. Input is case-insensitive and normalized before lookup: `O` reads as `0`, `I` and `L` as `1`.
The `PublicId` schema carries the pattern, and the database pins each table's prefix and alphabet with a `CHECK`.

| Prefix | Entity | Table |
|---|---|---|
| `AE` | Audit log entry | `audit_log` |
| `AG` | Alert Group | `alert_groups` |
| `AK` | Account link | `account_links` |
| `AR` | Account link request | `account_link_requests` |
| `CA` | Call through a Notification gateway (from S-148) | `gateway_calls` |
| `CN` | Connection | `connections` |
| `CR` | Check run: the requests of one check or test share it (from S-089) | — (no table of its own) |
| `DE` | Delivery event (a Timeline entry of the kind `delivery`) | `delivery_events` |
| `DM` | Direct message of a Page | `direct_messages` |
| `DS` | Destination | `destinations` |
| `DT` | Step-by-step test of a Destination (from S-231) | `destination_test_runs` |
| `EC` | Escalation chain (from S-154) | `escalation_chains` |
| `ER` | Run of an Escalation chain on an Alert Group (from S-169) | `escalation_runs` |
| `GC` | Contact at a Notification gateway (from S-167) | `gateway_contacts` |
| `KR` | Link rule | `link_rules` |
| `MB` | Message block | `message_profiles.document` |
| `MP` | Message profile | `message_profiles` |
| `MS` | Editor test session | `message_test_sessions` |
| `MT` | Editor test operation | `message_test_operations` |
| `MW` | Maintenance window (from S-190) | `maintenance_windows` |
| `NE` | Note (also the id of its Timeline entry) | `notes` |
| `NK` | Integration token | `integration_tokens` |
| `NT` | Integration | `integrations` |
| `PT` | Personal access token | `api_tokens` |
| `RG` | Organization | `organizations` |
| `RQ` | Record of the Request log | `request_log` |
| `RT` | Route | `routes` |
| `RY` | Rotation layer (from S-131) | `rotation_layers` |
| `SA` | Service account | `service_accounts` |
| `SC` | Schedule (from S-131) | `schedules` |
| `SN` | Session | `sessions` |
| `SR` | User | `users` |
| `SS` | Stored Snapshot | `stored_snapshots` |
| `ST` | Service account token | `api_tokens` |
| `TB` | Lookup table | `lookup_tables` |
| `TE` | Timeline entry (lifecycle and system entries) | `timeline_entries` |
| `TM` | Team (from S-115) | `teams` |
| `VR` | Override (from S-131) | `schedule_overrides` |

## Message profiles

`GET /me` and `PUT /me` include `message_profiles_ready` in the caller's profile.
Treat an absent field as false. Refresh the profile to see a completed switch. The flag
becomes true only after activation commits. Check each permission independently.
Before activation the new operations, new Route or Organization inputs and a Destination
test with `profile_draft` return 501. The old representations and test with `source` remain available.

`GET /message-profile-upgrade` takes `system-status:read`. It exposes only the persisted phase and
counts, including the Organization's missing presentations and dirty sources. Replica liveness,
the initial and last-refresh drain and unexpired legacy claims use real time. The endpoint is
read-only. Empty queues do not switch delivery or prove the absence of in-flight transactions.

After activation both catalogue reads require `message-profiles:read`.
`GET /message-profiles` includes only the Organization's presentation defaults alongside the page of summaries.
Use the stable `system_key` (`compact` or `detailed`) to identify a built-in, then follow its `id` with
`GET /message-profiles/{profile_id}` for the document. Each Message block keeps its own ID, including repeated
kinds such as the two Labels blocks in Detailed. The profile ETag covers the profile independently of the
Organization's defaults. Profile writes require `message-profiles:write` and cannot change a built-in.

### Create or edit a profile

Create a profile with `POST /message-profiles`, a name and either a `document` or a
`source_id`. Creating from scratch takes `message-profiles:write`. Copying also requires
`message-profiles:read`. The optional `source_etag` checks the source before copying. Block IDs,
channel order, changes and anchors are remapped together. The copy keeps no reference to the parent.
A document holds ordered `blocks`, optional `thread`, `profile_channels` and `ack_timeout_notice`.
Block templates use `settings.template`. Line templates read one Alert, for example `{{ .Labels.pod }}`.
Heading, body and Ack timeout templates can use `{{ .AlertGroup.Title }}`.

Use `PUT /message-profiles/{profile_id}` with `If-Match` and both profile permissions, since even a
rename returns the saved document. Omit the document to preserve it. Omit `managed_by` to keep the
mark. Changing content advances the content revision and ETag. Only the ETag advances on a rename.
A no-op writes nothing. Explicit Link rule IDs require `link-rules:read`.

The Organization returns presentation settings to profile readers after activation. An
`organization:write` token can still send the old request unchanged. Supplying
`default_message_profile_id` also requires `message-profiles:read` and a built-in or Organization
profile. Replace all five entries of `message_status_styles` together and pass an empty
`message_label_exclusions` array to clear the patterns. A dependent reset or transfer needs the
impact operation and returns `409 profile_impact_required` on a direct write.

The full Audit log stays in the database. With only `audit-log:read`, a caller can see who
changed a Message profile and when. The ID, name, details and diff of the profile and changes to
the three presentation settings of the Organization also need `message-profiles:read`. A hidden
profile ID does not match the `resource_id` filter.

### Assign a Message profile to a Route

After activation, `Route.message_profile` is visible only with `message-profiles:read`, including on list,
create, update and reorder responses and in Route Audit log diffs. To write it, combine that permission
with `routes:write`. The Default route follows the same rules. Send `{"profile_id":null}` inside
`message_profile` to inherit the Organization choice or name an existing profile of the Organization
or the Route’s actual owning Team. Omitted fields stay unchanged. Each supplied `route_override` or
`route_channels` replaces that layer. Use the same block IDs and sparse changes as in preview. A
destructive switch requires impact confirmation. Shared changes leave the Route ETag alone.

The previous operations and delivery path remain available. An old client needs only its original
rights. Both ownership flags remain independent. A false flag ignores the associated value. An owned
empty label list is explicit. Returning a read unchanged or omitting a setting preserves it. The old
view has four movable blocks. Each changed field needs one target per channel, including in each
applicable pinned document when applying old changes to open Alert Groups. IDs can differ by document.

| Old input | Target |
|---|---|
| `message_labels` | Labels selection, including an explicit empty list |
| `fields` | Information fields in order, with Started mapped to `started_at` and a named label to `label:<name>` |
| `show_summary`, `show_description` | Visibility of Summary and Description independently |
| `show_labels`, `show_alerts`, `show_links` | Visibility of Labels, Alerts and Links respectively |
| `alerts_listed` | Alerts limit |
| `order` | Information, adjacent Summary and Description for text, Labels and Alerts by stable ID. Keep unrelated blocks in their relative order |

A missing or repeated target returns `422 ambiguous_message_profile_field` at the changed field.
Edit by block ID in `message_profile` or use the editor. Contradictory changes through the two views
also fail atomically. Neither failure advances the Route ETag, records a success or queues delivery.

After activation a legacy write also checks the same field against every affected
Alert Group, including its four channels and earlier edits. A refusal never identifies those
groups. A successful write fixes the open recipients, changed values and resolved resets at
commit. The next event sees them before the quiet re-render worker runs. Reopen and movement
to the Default route preserve accepted values and outstanding work. Profile choices, palette
and exclusions continue to apply only to future groups.

### Confirming a Message profile change

POST a [ProfileChange](openapi.yaml) to `/message-profile-changes/preview`. Check
the before and after choices, losses and revisions, including every channel. When `complete` is false,
supply the requested default or Route replacements and analyze again. Discard the result to cancel.
To confirm, POST `{"change": <the same proposal>, "confirmation": <the returned proof>}` to
`/message-profile-changes` with the quoted `etag` as `If-Match`. Missing or stale confirmation gives
`409 profile_impact_required`. A stale target gives `412`. Analyze again in either case.

Both calls check `message-profiles:read`, the initiating write permission and the write permissions for
all changes. Seeing Route details requires `routes:read`. Use the same credential for both calls.
Deleting a block checks the saved order after a layout reset in every channel. It also checks
`link-rules:read` and the existence of explicit Link rules retained in each rewritten document.
A confirmed switch preserves unrelated configuration, management marks and existing Alert Groups.

### Preview a draft

`POST /message-profile-previews` takes `templates:preview` and the read permission for every
referenced Message profile, Route, Destination or explicit Link rule. For an Alert Group or Stored Snapshot also
include `alert-groups:read` and `alerts:read`. A Stored Snapshot additionally needs `stored-snapshots:read`.
The checks include token scopes. An explicit `source` selects data for a simulated preview. Without `source`,
use either `alert_group_id` or `stored_snapshot_id`, or omit both to select the original built-in example.
The independent `POST /template-previews` request keeps its sample selection, permissions and `message_layout`.

Use a saved `profile_id`, an unsaved `document` or both. Send the saved `profile_etag` when replacing its
common blocks. Pass `route_etag` with `route_id` to check the Route revision. Stale validators return 412.
When selecting a Destination, pass its quoted `etag` from the list or individual read as
`destination_etag` alongside `destination_id`. A preview with this validator alone returns 422.
For example, this draft changes the Telegram limit twice without changing a Route.

```json
{
  "channel": "telegram",
  "document": {
    "blocks": [
      {"id": "MB0000000000AA", "kind": "heading", "settings": {}},
      {"id": "MB0000000000AB", "kind": "alerts", "settings": {"limit": 10}}
    ]
  },
  "profile_channels": {"telegram": {"changes": [{"id": "MB0000000000AB", "settings": {"limit": 5}}]}},
  "route_override": {"changes": [{"id": "MB0000000000AB", "settings": {"limit": 20}}]},
  "route_channels": {"telegram": {"changes": [{"id": "MB0000000000AB", "settings": {"limit": 7}}]}}
}
```

The resulting limit is 7 from `route_channel`. Replace the last change with
`{"id":"MB0000000000AB","reset":["limit"]}` to get 20 from `route`. Reset that layer to get 5 from
`profile_channel`. An explicit equal value stays pinned. `enabled: false` hides an occurrence and an empty
list clears a selection. `thread` overrides individual Alert settings, with `reset_thread` for individual resets.

Add local occurrences in `blocks`. Keep the Heading first and Service information and Buttons at the end.
Use `order` for the local order of middle IDs. New parent blocks follow their nearest surviving predecessor,
then fall back to the closest successor or the end. An individual move uses `after` and optionally `before`
as its fallback. Invalid edits return 422 with a pointer into the input, including errors in other channels.
Match `blocks`, `sources` and `sections` by ID. The preview supports Heading, basic Summary and
Description, Labels, Annotations, plain Custom text and button labels. An unavailable section names its
diagnostic and contributes no text. The preview saves nothing and sends nothing.

### Simulate an Alert Group

Add `source` to the draft for a Root message with an optional Thread reply. Supply exactly one member.

| Member of `source` | Value |
|---|---|
| `example` | `single_alert`, `mixed_statuses`, `long_content` or `unavailable_link` |
| `alert_group_id` | Public ID of an accessible Alert Group of any Route within `retention.alert_details` |
| `alertmanager` | An Alertmanager webhook object, with `groupKey`, `status` and at least one Alert in `alerts` |

Each supplied Alert has a status, nonempty labels and an RFC 3339 `startsAt`. Use nonblank names and
string values in labels and annotations. When given, `endsAt` must be an RFC 3339 timestamp at or after
`startsAt`, except for a firing Alert's zero end time. No example or supplied webhook is stored or ingested.

For **Profile only**, send the profile draft without Route layers. For **Effective on Route**, include the
chosen `route_id`, its ETag and its draft layers. The Alert Group can belong to a different Route. It
contributes data only. The chosen context controls the language, settings and restrictions. An explicit
`language` still takes precedence. A selected Destination must match `channel`.

For example, this draft shows the third Alert as resolved and includes the Reminder.

```json
{
  "channel": "telegram",
  "document": {
    "blocks": [
      {"id": "MB0000000000AA", "kind": "heading", "settings": {}},
      {"id": "MB0000000000AB", "kind": "alerts", "settings": {"show_resolved": true}}
    ]
  },
  "source": {"example": "mixed_statuses"},
  "simulation": {
    "status": "acknowledged",
    "started_at": "2026-10-04T10:00:00Z",
    "alert_count": 3,
    "resolved_indices": [2],
    "event": "reminder"
  }
}
```

Omit `simulation` to keep the source values. Alert Group status is independent of the Alerts' states.
Set `resolved_at` only for a Resolved Alert Group, at or after its start. A new resolution defaults to the
business clock. No simulation advances the clock.

Set `alert_count` to resize the sample to 1 through 1000 Alerts. Keep the first Alerts or repeat them in
order. Additional copies together are limited to 1 MiB of Alert data. Without resizing, even a larger
Alert Group keeps its full comparison set. Use source order for examples and webhooks, and stable Alert
ID order after selecting the latest episodes and excluding moves for a real Alert Group. To override
membership, choose `resolved_count` for the last N Alerts or `resolved_indices` for a list of distinct
zero-based positions. Positions refer to the resized sample before filtering and display sorting. All
other Alerts are firing. An empty list removes every resolution in the simulation.

The top-level `output`, `sections`, `diagnostics`, `budget` and `technical` describe the Root message.
Read `sample` and `state` for the source, effective language, status, times and counts. Select one
`simulation.event` to get `reply` with its own results and `thread_event`. Both messages use one
read-only snapshot. Each `technical.payload` is the sanitized adapter request body for display, copy
and download. Read Bridge Body from `payload.body` and Layout from `payload.layout`. If Layout is absent,
`technical.layout_unavailable_reason` distinguishes missing cached information, unsupported structured
blocks and no visible blocks. With no usable Bridge information, `technical.assumed_limits` is true and
the body limit is 500 code points. The server masks sensitive links, credentials and signatures and
removes active callback data before returning the payload. A payload cannot authorize a send.

Omit all five top-level selectors `alert_group_id`, `stored_snapshot_id`, `event`, `timeline_entry_id`
and `republication` when using `source`. Mixing them or sending `simulation` alone returns 422.
An empty or ambiguous `source` object returns 400. A missing or foreign Alert Group returns 404.
Expired details return 422 at `/source/alert_group_id`. Invalid structure (400) and inconsistent
values (422) include field pointers in `errors`, for example `/source/alertmanager/alerts/0/endsAt`
or `/simulation/resolved_indices/1`. A request over 1 MiB returns 413.

### Size of a draft

Use `settings.priority` on Summary, Description, Information, Labels, Annotations, Alerts and
Custom text. The renderer first removes optional content in `low`, `normal` (default), `high`
order, using document order for ties. It trims the Alerts list from the end and updates its
firing and resolved counts together. Next it removes extra links, reduces the assignee list,
shortens notices and the title and finally uses the protected minimum. The first fit wins.
An invalid priority or its use on a protected block returns 422 at the offending setting.

Read `budget` for the limit, unit, basis, final size and whether only the minimum remains.
`diagnostics` lists rendering problems followed by reductions in order. Match `block_id`
to the original occurrence. The names `thread_event` and `required_service` identify mandatory
areas when the document has no corresponding block. An omitted occurrence keeps its ID and
has no output. A failed template still reports its substitution even after a size reduction.

The budget measures the adapter request when `basis` is `payload`, before masking it for export.
Older previews can also measure rendered sections. Telegram counts UTF-16 units after HTML parsing.
Slack reports its longest section and block count. For a Bridge, `bridge_cached` uses information
already cached for the selected Destination and `bridge_floor` uses the protocol minimum of 500.
The editor reports the size of the encoded envelope including the CommonMark fallback and
visible blocks.
The request cannot override a channel limit. The same read permissions apply, including
`destinations:read` for a selected Destination. Preview never contacts a messenger.

### Check the target of an Editor test session

A Mattermost, Telegram, Slack or Bridge Destination includes `is_test`. Previously saved Destinations
and new ones created without this field start with false. Set it with `destinations:write` and the
usual `If-Match` on update. Omit the field to preserve it or send false to clear it. An update that
changes only this mark, `managed_by` or both advances the ETag and records the changes in the Audit log.
It skips the Destination check and leaves Broken unchanged. Outgoing webhooks reject `is_test`.

Use `GET /destinations?is_test=true` for marked Destinations or `is_test=false` for ordinary messenger
Destinations. Either filter excludes Outgoing webhooks and combines with the other list filters.

Send `POST /message-test-targets/preview` with a real Destination ID and a fresh ID for this editor.

```json
{"destination_id":"DS0000000000AA","editor_id":"af7a9b27-8d54-4d36-b630-05c9d8d61995"}
```

The request requires `destinations:test`, `destinations:read` and `templates:preview` together.
It makes interactive reads through the saved Connection to verify the bot and actual address.
It sends no message and leaves Broken and the delivery queues unchanged. Show `destination_name`,
`connection_id` and `chat_id` with the applicable team or workspace and linked Telegram
`discussion_chat_id`. Treat messenger names and titles as untrusted text. When `confirmation_required`
is true, show the ordinary Destination warning and require explicit acknowledgement before opening a session.

To recheck the selection, repeat the request with the returned `confirmation`. A changed actor,
editor, revision, bot, address or checked capability invalidates the proof. On
`409 message_test_target_changed` discard it and check the target again. On
`409 message_test_target_unavailable` the server could not verify a usable target. A successful check
confers no future permissions. An edit or removal can still fail because of the message age, address
or current rights. Never infer a message ID after an uncertain result.

`GET /me` and `PUT /me` expose `message_tests_ready` separately from `message_profiles_ready`.
Keep session actions disabled when the field is absent or false, or the server returns 501.
A session operation returns 501 until the installation has activated all editor operations.
This applies in development too. The previous release can still update Destinations during the
transition. If an incompatible replica returns, the server closes session access again.

### Editor test sessions

Open a session with `POST /message-test-sessions`. Pass `editor_id`, `destination_id` and the current
`confirmation` from the target check, with the draft in `draft`. For an ordinary Destination also pass
`acknowledge_ordinary: true` after the warning. Opening verifies access to the sample and the target
and sends nothing. It returns an `MS` ID. Keep it with this tab's editor ID outside the saved draft.
A second editor opens its own session. A restored tab must verify the reference and offer Continue
or Start new before enabling actions.

Read `GET /message-test-sessions/{session_id}?editor_id=…` for the checked target, known message count,
time remaining and current Root message generation and revision. Every use checks the Organization,
actor, editor, current credential, applicable source permissions and the real messenger binding. A
foreign, missing or expired session returns 404. A target change requires a new check and session.
At four hours of inactivity on the business clock the session is inaccessible, even before pruning.
Only a new confirmed success renews it. No expiry action removes messages from a messenger.
Both session and operation reads can return 412 when a source revision is stale, even if the
target is unchanged. Refresh the source and check the draft again. Field errors inside either
POST's draft use pointers rooted at `/draft`, such as `/draft/destination_id`.

Send `POST /message-test-sessions/{session_id}/operations` with `editor_id`, a new `operation_key`,
`slot: root`, `intent: create` and the draft to render. Explicitly set `root_generation` and
`slot_revision` to zero on first publication. To edit, use `intent: update`, a new key, the current
`root_generation` and the session's `root_revision` as `slot_revision`. The draft may change. The
channel and any Destination in the draft must agree with the session. A selected simulated reply
does not change the root slot. The server owns all messenger addresses and supplies any required
Bridge creation key. Never send an external message ID or an Idempotency-Key header to this API.

To send a Thread reply, choose a `PreviewThreadEvent` as `slot` and use the same value in
`draft.simulation.event`. Supply `draft.source`. Missing or mismatched selection returns 422.
For example, after publishing the first root, send the following request with the current editor
ID, a fresh key and your authorized profile.

```json
{
  "editor_id": "tab_1",
  "operation_key": "reply_1",
  "slot": "reminder",
  "intent": "create",
  "root_generation": 1,
  "slot_revision": 0,
  "draft": {
    "channel": "mattermost",
    "profile_id": "MP0000000000AA",
    "source": {"example": "single_alert"},
    "simulation": {"event": "reminder"}
  }
}
```

Use the current `root_generation` and the revision for that event. The session's `last_operation`
describes the root. Its optional `reply_operations` lists the latest attempt for each event in the
current generation. Use that entry's `slot_revision`, or zero when the event has no entry. Check
the state even at revision zero. An uncertain creation may have posted a reply. An edit uses
`intent: update` and the known revision. Only that event advances on success. Editing a root keeps
its replies. Publishing a new root starts with no reply slots.

On `409 message_test_root_required` offer to publish the root first. A missing Telegram discussion
association returns `409 message_test_thread_unavailable`. Check the session again before trying
a reply. A verified automatic copy is a separate known address for cleanup. It does not add a send
to `known_message_count`. A changed discussion requires a new target check and session.
A reply cannot fall back to an unrelated Thread or a channel post. The client supplies no Thread ID.

Bridge reply creations, including replacements, use the last confirmed Thread reference for that
root. A competing creation gets `409 message_test_slot_conflict` while the first is pending.
Read the outcome before choosing the next operation. Edits of separate events are independent.
Each uses its original address and requires current `edit_thread_replies` support.

The response includes the `MT` operation ID. Use
`GET /message-test-sessions/{session_id}/operations/{operation_id}?editor_id=…` to check progress.
An HTTP 200 can carry any of the following states.

| State | Next action |
|---|---|
| `accepted` | Only an authorized repeat of the same operation can continue an interrupted request before dispatch. |
| `started` | Read the result later. Another request cannot take over the send. |
| `succeeded` | Read the committed generation and revision. A successful edit kept its original address. |
| `failed` | Read the reason. The earlier binding and idle deadline remain unchanged. |
| `unknown` | The messenger may have accepted the request. A missing address cannot be inferred or cleaned up. |

If a response was lost, repeat the same input with the same key. A recorded result never sends again
or renews activity. Different input under that key returns `409 message_test_key_conflict`. A busy or
stale slot returns `409 message_test_slot_conflict`. Never issue another create after an uncertain send.
When `replacement_available` is true, show the duplicate risk and offer Send new or Cancel. Cancellation
makes no request. After explicit confirmation repeat the same draft and slot with `intent: replace`,
a fresh key, the previous `MT` ID in `replaces_operation_id` and `acknowledge_duplicate: true`.
A changed draft cannot reuse that confirmation. Missing acknowledgement returns
`409 message_test_confirmation_required`. Replacing the root starts a new generation. Replacing a
reply affects only its event slot under that root. Both keep earlier confirmed addresses for manual
cleanup. Operations in a former generation remain readable under the same access checks. An old
reply cannot be edited or replaced.

The Audit log records each operation and outcome without sample content. Expiry records an abandoned
started operation as `unknown` even if the editor never reads it again. Editor tests never change
Broken or run Alert Group commands, page people or send live Mentions. The existing Destination tests
below and their effects on Broken stay independent.

### Manual cleanup of editor test messages

Opening or reading a session returns an opaque `cleanup_revision`, even before the first send.
It covers all confirmed addresses and their slot revisions in that session, including earlier
generations, replaced posts and verified Telegram discussion copies. A send with no confirmed
message ID adds no address. The revision grants no access.

Only after an explicit choice, send `POST /message-test-sessions/{session_id}/cleanup` with
the original `editor_id`, a new `operation_key` and the session's `cleanup_revision` unchanged.
Never supply a messenger address.

```json
{"editor_id":"tab_1","operation_key":"cleanup_1","cleanup_revision":"f4m2W11oDLMJw0gWEfpW8i5FtLCnIfmSWtGjUl6tCKg"}
```

Use the active owner's current credential with all permissions for the target and affected sources.
An editor or owner mismatch and expiry return 404. A changed binding, conflicting key or competing
write returns 409. A stale source revision returns 412. If the response was lost, read the session.
Its `cleanup` field appears after the first accepted removal attempt.

For a new request the server checks the revision under the session lock. A change to the address
set or a slot revision returns `409 message_test_slot_conflict` before acceptance. This also protects
a request that found no work and recorded no key. Replaying that request after the first publication
or after a Telegram copy arrives cannot delete anything. Read the session again and let the user
review the updated selection before using a fresh key.

For an accepted key, repeat the exact original request, including its original `cleanup_revision`.
It can resume an accepted attempt or report progress. It cannot repeat a started call or select
more addresses. Changing the revision under that key returns `409 message_test_key_conflict`.

Read `items` by `root_generation`, `slot`, `slot_revision` and `discussion_copy`. The server
tries earlier and current replies before their parents. Each Telegram publication and verified
discussion copy has its own entry even when local IDs coincide. The copy needs separate deletion
rights in the group. A live Mattermost root stays in place because deleting it can remove other
people's replies. Individual replies by the bot can still be removed. Cleanup never selects live
messages or posts of an ordinary Destination test.

| State | Interpretation |
|---|---|
| `pending` | No attempt yet. The server can keep a parent to protect an unresolved child. |
| `accepted`, `started` | An operation is in progress. Check the session again. |
| `removed` | The messenger confirmed removal. |
| `absent` | The message was already gone. |
| `removed_or_absent` | Bridge v1 returned 204. It does not say which happened. |
| `unsupported`, `inaccessible` | The channel, age limit or current access prevented removal. |
| `retryable` | A temporary failure left work for another manual request. |
| `unknown` | The call may have succeeded. Do not claim the message was removed. |

`remaining_count` includes every unfinished known address, including copies. `unlocated_count`
counts uncertain sends without an address separately. No request can delete those by guessing.
A fresh cleanup skips all three completed states. Only a newly confirmed `removed` outcome renews
activity. Neither `absent` nor `removed_or_absent` confirms a new removal. Neither renews activity.
A session's send and edit history keeps its original revisions. Check cleanup status before offering
to use a previous binding. There is no background cleanup, including after four idle hours.

### Send a draft to a Destination

`DestinationTestRequest` has two closed variants. In the generated Go client use
`FromDestinationSourceTest` for the existing source and optional layout, or
`FromDestinationProfileTest` for a draft. Existing clients can keep sending the original JSON.

Send `POST /destinations/{destination_id}/tests` with the body
`{"profile_draft":{"channel":"mattermost","profile_id":"MP0000000000AA"}}`, substituting a real profile ID.
The nested object accepts the original Root message sample IDs, document, differences and parent ETags
of `POST /message-profile-previews`. Supplying `profile_draft.source` or `profile_draft.simulation` returns
422 before sending. Omit the outer `source` and both outer layout fields for a draft. A server that still
requires `source` rejects this request without posting. The original `source` form still needs only
`destinations:test`. After activation the new form is available on Mattermost, Telegram, Slack
and Bridge. A Slack test posts one Quiet Root message to the checked channel.
For Telegram the test posts once to the checked channel. Its automatic
copy in the linked discussion group is not a second test. An unavailable adapter returns 501.

Keep the same `destination_etag` in `profile_draft` from preview through test. The test checks it
against the Destination in the path. A mismatch returns 412 without sending. Select the current
Destination and preview again before sending a new test. The validator is optional for older clients.

In addition to `destinations:test`, provide `destinations:read`, `templates:preview` and every read permission
the preview needs. If present, the draft Destination must match the path and a selected Route must use it.
A Thread input or a mismatched Destination or channel returns 422. A stale revision returns 412.
The server checks current access and the actual Connection and chat after waiting for the limiter.
The result uses the same masked steps as the original test. A visible button makes Mattermost check
the callback. Every test button is inert. A test never saves a draft or updates an Alert Group.

### Links in a draft

Use `{"rules":"all","placement":"beside_alert"}` for the defaults. Select individual rules with
`{"rules":["KR0000000000AA"],"placement":"label"}` or disable rules with `{"rules":[]}`.
An explicit ID requires `link-rules:read` (403) and must exist (404). Invalid settings return 422.
Runbook, Dashboard and Source can still appear with an empty rule selection. Hide the Links block
to omit them too. The preview resolves the draft even when its sample is a real Alert Group.
Delivery uses that group's original IDs with current conditions, URL templates and Lookup tables.
Deleting and recreating a rule by name gives it a different ID.

Use `shared` for one list. Group rules always appear there. The other placements use the original Alert
and label pair. With `label` the first rule in creation order links the displayed value. Additional URLs
appear by name beside it. Equal URLs appear once. When the value is absent, a named link can stay beside
its own visible Alert. Removing a row never transfers its links to another row.
For a shared label value, the first eligible Alert in the rule's source order supplies `.Labels`
(firing first, then newest first). Changing the display order or limit leaves that owner in place.
Aggregate label values may come from beyond the first 1000 Alerts. Their URLs use the same owner
selection while the template's `.Alerts` remains bounded at 1000.
The Links section's `links.items` gives each href, its rule ID when applicable and the target block ID.
Indices refer to the target's rows, labels and values. Read the rendered text at that target.
An optional rule that fails during execution contributes no links. The section reports
`link_rule_failed` only to the editor, without recording a live failure.

### Labels and Annotations in a draft

Use `source: group` for the Group key stored when the Alert Group was created, `common` for values
present and equal on every eligible Alert, `route` for the selected Route labels, and `aggregate` or
`all` for all keys. An explicit `labels` array selects names in order. Omit it to keep the source
selection. Set `distinct_values` to `count`, `unique` or `hidden` for differences. The unique list shows
the first `distinct_limit` values in natural order (five by default) and the remaining count.

For example, a Labels block with
`{"source":"common","labels":["zone"],"allow":["zone"],"aliases":{"zone":"Location"}}` shows an
otherwise excluded key under a local name. `exclude` adds exact names or patterns where `*` matches
any text. Set `inherit_exclusions` to false to start with no Organization exclusions in that block.
Each Labels or Alerts block applies its own choices to the original key. Annotations use `annotations`
for the ordered selection and `differences` for `per_alert`, `first`, `unique` or `hide`. Both Labels
and Annotations support `aliases` and `repeat: true`. A hidden block or a count claims no value.

On an Alert Group the latest episode of each Alert determines membership. A moved last episode removes
that Alert. Setting `show_resolved` to false on Alerts excludes resolved Alerts before comparison.
An omitted key differs from a present empty string. The Alerts section exposes `firing_count`,
`resolved_count` and bounded `rows`. Each real row carries the Integration public ID, fingerprint
and episode. A row limit never changes the counts or the values used for comparison.

### Heading, text and notices in a draft

The Heading uses `show_number` and `show_title`. Its `text` is the composed link text. Add the
status emoji once outside the link and keep the status word for machine readers. Changing the
heading never renames the Alert Group. An unavailable template renderer returns a diagnostic.

Summary and Description each select an annotation with `source`, emphasis with `bold` and an
optional positive character `limit`. Count Unicode code points including the ellipsis before
escaping. Shorten only at a grapheme boundary. Choose `differences` independently. The default `first` takes
the first nonempty value in Alert order. A shared value appears once. For `per_alert` the rows
carry identities and the corresponding values. Use `hide` to omit differences or `unique` for
distinct values. Missing text produces no line.

Information keeps `fields` in request order. Set a block `caption` or maps of `captions` and
`icons` by field. Start, end and duration use `started_at`, `resolved_at` and `duration`.
The last two apply only while resolved. Elapsed time starts at creation and spans every Reopen.
Other fields include `severity`, `teams`, `route`, `firing_total` and `label:<name>`.

Service accepts `fields`, `icons` and `show_time`. With no Service block or a disabled one, the
preview still puts `required_service` before the buttons. It includes required warnings, Unclaimed
and the Assignees before acknowledgement. Buttons may hide the whole set via `enabled`. Visible
buttons follow the Destination and current status. Their preview has no executable action IDs.

### Thread previews

Without `source`, set `event` in `previewMessageProfile` to preview a Thread reply alone. Add `alert_group_id` and
`timeline_entry_id` using the lifecycle entry's public `id` (`TE`) from that Alert Group's Timeline.
This selects just that event even in a batch. The event name, entry and Alert Group must match.
A missing match gives 404. The usual sample permissions and retention apply. A captured Page also
requires `destinations:read` and uses a reply from the requested channel. With multiple matching
Destinations, pass `destination_id` to select one. An ambiguous choice gives 422. For a pointer set `republication: true`
without either event field. Conflicting inputs give 422. Omit all three fields for a Root message.
The optional `thread_event` result carries the essential notice and inert actions. Read `output`
for the full text and the Alerts and Links sections for visible detail. A degraded notice preserves
the event when its details have expired or could belong to multiple Alerts.

The Thread uses the Alerts settings and the selected Links of the draft. Override `thread.placement`
with `shared`, `beside_alert` or `label`, or use `thread.links_enabled` to control their visibility.
Neither adds Link rule IDs. Link rules and Lookup tables are evaluated at render time. A preview
never sends a message, signs a button, schedules a retry or records a live template outcome.

### Alert lists in a draft

The Alerts block and its Thread override use the same settings. Firing Alerts fill the available
places before resolved Alerts. Set `limit` from 1 to 20 (default 5). Set `order` to `identifier`,
`newest`, `oldest` or `label` with `order_label`. Set `resolved_order` to `latest`, `identifier`
or `label` with `resolved_order_label`. Identifiers use the first differing Instance label, then
the first other differing name. Natural order puts `pod-2` before `pod-10`. Missing values come
last within each state. The stable Alert ID breaks ties. The example and Stored Snapshots use
their own stable input order for ties.

For `labels` choose `distinguishing`, `all_differences`, an array such as `["pod","node"]`, or
`all` for selected names followed by all remaining names. Set `label_priority` to order the
selection for `all` or `selected` (selection alone). Omitting it uses the Route's selected names.
For `single` choose `hidden`, `instance` (Instance labels, then selected labels), or `all`.
Select additional annotation rows by name in `annotations`.

Format `a` lists one distinguishing or explicitly named value per Alert inline. Incompatible
settings return 422 at the supplying field. Use `b` for one line, `c` for a section, or `d` for
labels with annotations below each row. Without annotations D looks like B. Use `resolved_style`
`strike` to strike each resolved line or `emoji` for the configured symbol.
The section's `alerts.rows[].row_index` indexes `rows` even when empty entries are suppressed.
`more_firing` and `more_resolved` share one `more_url` when there is a remainder.

## Security

- `sessionCookie` plus `csrf` (`X-CSRF-Token`, value from the session) for the UI; both are needed on mutating requests.
  A session can be limited (`totp_required`, `totp_enrolment_required`): only reading it, signing out and the second
  factor or enrolment work, and everything else answers `403` with the same code.
- Operations that change the caller's own account (profile, password, TOTP, Personal access tokens, Account links,
  the OIDC identity, ending sessions) list `sessionCookie` + `csrf` only; a token gets `403` (`session_required`). Reads under `/me` accept a
  User's token and give `403` (`service_account_not_allowed`) to a Service account's.
- `apiToken`: bearer Personal access token (`mstr_pat_`) or Service account token (`mstr_sat_`).
- `integrationToken`: bearer Integration token (`mstr_int_`), accepted only by ingestion and Heartbeat; the path-token
  variants set `security: []` and carry the token in the path.
- The token of a personal iCal feed (`mstr_cal_`, `ical.token`) is no scheme either: `getIcalCalendar` sets
  `security: []` and carries it in the path, which every log line masks as `/ical/[redacted].ics`. The API never
  accepts it as a bearer token.
- `telegramSecretToken`: the webhook secret header of the optional Telegram webhook mode. The Mattermost callback has no
  scheme: authenticity rests on the signed action id in the body.

## Extensions

| Extension | Where | Meaning |
|---|---|---|
| `x-permission` | operation | The Permission needed (`<resource>:<verb>`, see the `Permission` schema for the Role matrix), a list of alternatives, or `authenticated` (any signed-in identity), `integration-token` or `none`. |
| `x-permission-check` | operation | `dispatcher` on the Command operations: the middleware checks only that the caller is authenticated, and the dispatcher of `internal/groups` checks the Permission of `x-permission` as its first step, logs `command_refused` and answers the same `403` `forbidden` (ADR-0016). Without it the middleware checks `x-permission`. |
| `x-listener` | operation, server | `app`, `ingest` or `internal`. |
| `x-unprocessable` | top-level property of a request body | When every failure of the request validation is the `pattern`, `maxLength` or `minLength` of such properties, the answer is the `422` `invalid_format` at each of them that the domain gives for the same value, instead of `400`. A missing property (`required`), a wrong type or `null` (`type`, `nullable`), any other keyword, and any failure elsewhere in the request keep the `400`. A Team's `slug` carries it, and so does `managed_by` on the write schemas of the objects a tool may keep as code (C-33.FR-11). The middleware reads it through `allOf` and through the variants of a `oneOf` body, such as a Connection's or a Destination's, whose sets it merges by name: the variants that share a property must agree on whether it carries it, which `TestUnprocessableVariantsAgree` enforces. |
| `x-problem-types` | `Problem` schema | Stable problem types with their statuses. |
| `x-problem-codes` | `Problem` schema | The stable `code` values of each problem type, and whether they appear in `code` or in `errors[].code`. |
| `x-event-kinds` | `LifecycleEvent` schema | The Timeline kind of each lifecycle event. |

## Tooling

- **make lint** runs Redocly with `.redocly.yaml` over `openapi.yaml` and `bridge.yaml`, which applies the recommended
  ruleset; accepted warnings are listed in `.redocly.lint-ignore.yaml` and explained here under "Spike result".
- **make generate** runs oapi-codegen with `api/codegen-server.yaml` (std-http-server + strict-server + models) and
  `api/codegen-client.yaml` (client + models), and orval for the TypeScript client. It regenerates the route tree and
  the Go and TypeScript clients.
- **oasdiff** compares the spec with the base branch on every pull request. The report goes to the job summary and, on a
  pull request from this repository, into a comment; it does not block before 1.0 (ADR-0008). `bridge.yaml` is compared
  too, and a breaking change of it fails the pull request once its reference is published on the documentation site,
  because bridges are written against it from then on, before Muster's first release; until then the Bridge stories
  that implement it may still correct it (ADR-0017).

Configuration that worked in the spike, for both oapi-codegen files:

```yaml
output-options:
  skip-prune: true       # schemas reachable only from `webhooks` would be dropped otherwise
  nullable-type: true    # tells an omitted optional field from an explicit null
  exclude-tags:          # hand-written handlers; Outgoing webhooks are requests Muster sends
    - Outgoing webhooks
    - Health and metrics
```

`nullable-type` adds a dependency on `github.com/oapi-codegen/nullable`.

## Spike result (OpenAPI 3.1 subset through the generators)

Run against this file, in a scratch module that is not part of the repository.

- The **Redocly CLI recommended ruleset** passed the spike. The ignore list covers nine warnings.
  `operation-2xx-response` applies to the three OIDC redirects (302 only) and `createUserGatewayContact`
  (403 only, since no Admin sets another User's contact). `operation-4xx-response` applies to `/health/live`,
  `/health/ready`, `/metrics` and `/openapi.yaml`, which have no error answers, and to `mattermostAction`,
  which answers 200 to every request.
- **oapi-codegen v2.8.0:** `std-http-server` + `strict-server` + `models` (about 33,000 lines) and, separately, `client` +
  `models` (about 47,000 lines) both generate, `go build ./...` and `go vet ./...` pass. kin-openapi v0.149.0 loads and
  validates the document as 3.1.2.
- **What works as is:** `type: [T, "null"]`, nullable enums, `oneOf` with `discriminator` (Timeline entries, Connections,
  Destinations: union types with `AsX` and `Discriminator()`), `allOf` merging of a base with variants,
  `additionalProperties: true`, `writeOnly`/`readOnly`, top-level `webhooks`, `text/event-stream` responses, and a
  `*/*` binary request body (the generated request object carries `ContentType` and an `io.Reader`).
- **What had to change or be configured:**
  - `skip-prune: true` is required: otherwise schemas reachable only from `webhooks` are dropped and the build fails.
  - `nullable-type: true` turns an optional nullable field into `nullable.Nullable[T]`, so a handler can tell an absent
    field, `null` and a value apart (checked with a unit test on `ProxyConfigInput.password`). A required nullable field
    is `Nullable` without `omitempty`.
  - The generator also emits a `WebhookReceiverInterface` for the `webhooks` entry. Muster sends those requests, so the
    interface is ignored; `exclude-tags` does not suppress it. `exclude-tags` does remove the operations of the excluded
    tags, which is how health and metrics stay out of the strict server.
  - A schema named like an operation's response wrapper collides in the client (`mattermostAction` and a schema
    `MattermostActionResponse`); the schema is `MattermostActionAnswer`. Keep schema names off `<OperationId>Response`.
  - `allOf` with a single member was replaced by the schema itself; `PersonalAccessToken` is one flat object; `HintEvent` is
    one object with an enum `type`, because its former members shared no single `type` value.
  - The raw body of the ingestion endpoint cannot be preserved by a typed handler, so it is declared as binary and the
    request-validation middleware skips the two ingestion operations.
  - Operation-level `servers` mark the other listeners; the request-validation middleware needs one view of the document
    per listener. This was not exercised.
- **Verdict:** OpenAPI 3.1.2 works for this subset; no fallback to 3.0.4 is needed.

## Decisions the requirements left open

These choices were made in the spec and the requirements now carry them (see the capabilities named); confirm or amend
them when a story touches the operation.

- Operations that the first API surfaces did not list are now in them: sign-in options, OIDC start and callback, the
  second-factor step, password setup (C-03); `enable` of a Service account (C-04); Route profiles, Route suggestions
  (`accept` and `dismiss`) and `route-order` (C-08); `live-updates` (C-09); the user directory (C-10); the Mattermost
  callback and the Telegram webhook (C-13, C-14).
- The Permission list is final and in `design/prd/l1/reference.md`: per-command Permissions for Alert Groups,
  `alerts:read`, `templates:preview`, `destinations:test`, `organization:read` (the Admin-only reads of the outbound
  policy, the Keyring and severity values; the basic read of `organization` needs no Permission); answering "Still on it"
  uses `alert-groups:acknowledge`; listing a Connection's channels uses `connections:write` because it calls out with the
  bot token. The allocation to Roles is confirmed (P-42).
- The outgoing heartbeat stays on `organization`, readable by every signed-in identity with the URL masked.
- Integration tokens have an optional `name`; OIDC settings have a `display_name` for "Sign in with {provider}" (default:
  the host of the issuer); an Integration carries `open_alert_group_count` for the delete dialog.
- A Lookup table has named columns and rows of a key and one value per column; a template reads a cell with
  `lookup "<table>" <key> "<column>"`. The built-in "Explore" rule uses the columns `address` and `datasource_uid`.
- Timeline entries without a lifecycle event (downtime, Fallback template use, a missing extracted value) use the kind
  `system`; the names of delivery events are listed in `DeliveryEventKind`, and a delivery entry carries `loudness` and
  `mentions` like the Loud and Quiet table.
- Replay is only the CLI command `muster ingest replay`; there is no API. The metrics are only the pull endpoint
  `/metrics`; the catalogue is not served as JSON.
- Problem `type` URIs live under `https://muster-io.github.io/muster/problems/`.
- A Destination can always be deleted (`deleteDestination` has no `409`): a soft delete that wipes its secrets after
  the final edits. A Connection used by Destinations that are not deleted cannot be deleted (`409` `in_use`).
- A step-by-step test of a Destination (C-42, from S-231) is a resource, `test-runs` (`DT…`), whose steps are made one
  call of `createDestinationTestRunStep` at a time, with no body: each call makes the next step, a call after a
  failed step makes that same step again ("Try again"), and a call after the last step finds the run ended and answers
  `404`, as a call or a read of a run that was ended with `deleteDestinationTestRun` or idled past
  `destination_test.idle_timeout` does. One call at a time makes a step of a run: a call while another makes one
  sends nothing and answers `409` `test_step_in_progress`, so that each step is sent and audited once. Nothing of an ended run is kept, and its Test messages stay in the messenger.
  A Destination of a type whose steps a build cannot make answers `501` on `createDestinationTestRun` and
  `createDestinationTestRunStep`.
- Playing Escalation chains from a Destination (C-42.FR-8, from S-235) is `createDestinationChainPlay`
  (`POST /destinations/{id}/chain-plays`), a computation and not a resource: nothing is stored — no play, run, step,
  timer, Page, Notification rule run or call —, nothing is sent and nothing is recorded in the Audit log, so it answers
  `200` with the timeline and has no read. The request names each chain with the Route or the Team that names it
  (`plays`), and the timeline's moments are the chosen `start` plus the waits; neither the business clock nor the
  development clock moves. The chains a Destination would Page in (C-42.FR-7, from S-236) are read with
  `listDestinationChainPlayOffers` (`GET /destinations/{id}/chain-play-offers`), whose source is the test's
  `TestSource` flattened into the query parameters `source_kind` and `source_alert_group_id`, since a GET has no body
  and an object in a query has no single serialisation; its refusals point at `/query/…`. Each offer names its origin,
  the Route or the Team, which a play takes as `route_id` or `team_id`; a play with `plays` left out plays every offer
  for the same source and Severity level ("All chains"), at most 50 distinct chains.

### Message profile template recovery

A preview checks draft syntax before reading a sample. Execution errors are local to their occurrence.
A section's optional `template` identifies the slot and whether it used a substitute. Its `diagnostic`
contains a code. A failed Custom text is empty. A Thread line uses the Alerts ID, and an Ack timeout
notice uses the first section as its preview anchor. Neither receives action identifiers.

After profile activation `GET /system-status` retains one `template_errors` entry per Route with the
oldest active cause's compatible kind. `profile_template_failures` lists individual causes only with
`routes:read`, `alert-groups:read` and `message-profiles:read` in addition to `system-status:read`.
The list uses public identifiers and contains no template source or Alert values. Its `revision` is
the Alert Group's compatible overlay revision, separate from the pinned `content_revision`.
