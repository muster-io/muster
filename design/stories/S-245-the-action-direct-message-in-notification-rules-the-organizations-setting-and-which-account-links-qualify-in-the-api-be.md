---
id: S-245
title: The action Direct message in Notification rules, the Organization's setting and which Account links qualify, in the API (BE)
capability: C-43
kind: be
layer: L2
depends_on: [S-152, S-055, S-051, S-076, S-102, S-145, S-180]
covers: [C-43.FR-1, C-43.FR-2, C-43.FR-3, C-43.FR-4, C-43.FR-23, C-43.AC-9, C-43.AC-10, C-43.AC-14, C-43.AC-15, C-31.FR-1, C-18.FR-4, C-20.FR-1]
files_touched:
  - api/openapi.yaml
  - internal/db/migrations/0082_organization_direct_messages.up.sql
  - internal/db/migrations/0082_organization_direct_messages.down.sql
  - internal/db/db_test.go
  - internal/db/migrate_test.go
  - design/db/schema.md
  - docs/install/versions.md
  - CONTEXT.md
  - internal/notificationrules/rules.go
  - internal/notificationrules/rules_test.go
  - internal/notificationrules/rules_integration_test.go
  - internal/notificationrules/directlinks.go
  - internal/notificationrules/directlinks_test.go
  - internal/notificationrules/query.sql
  - internal/organization/organization.go
  - internal/organization/organization_test.go
  - internal/organization/query.sql
  - internal/accountlinks/accountlinks.go
  - internal/accountlinks/accountlinks_test.go
  - internal/accountlinks/query.sql
  - internal/accountlinks/bridge.go
  - internal/accountlinks/bridge_test.go
  - internal/accountlinks/mattermost.go
  - internal/accountlinks/telegram.go
  - internal/accountlinks/slack_test.go
  - internal/archlint/secretleak.go
  - internal/accountlinks/live_test.go
  - internal/bridge/links.go
  - internal/bridge/links_test.go
  - internal/api/notificationrules.go
  - internal/api/notificationrules_test.go
  - internal/api/organization.go
  - internal/api/organization_test.go
  - internal/api/accountlinks.go
  - internal/api/accountlinks_test.go
  - web/src/test/fixtures/notification-rules.ts
  - web/src/components/account-links-table.test.tsx
  - web/src/components/link-telegram-dialog.test.tsx
  - web/src/components/link-bridge-dialog.test.tsx
  - web/src/lib/notification-rules.ts
  - web/src/lib/notification-rule-editor.ts
  - web/src/lib/notification-rule-editor.test.ts
  - web/src/components/notification-rules-editor.test.tsx
  - web/src/components/notification-rule-list.tsx
  - web/src/components/notification-rule-list.test.tsx
  - web/src/components/notification-rule-preview.tsx
  - web/src/components/notification-rule-preview.test.tsx
  - test/e2e/direct_message_rules_test.go
acceptance:
  - "[C-43.FR-1, C-43.FR-2, C-31.FR-1] `NotificationRuleAction` takes the kind `direct_message` with `account_link_id`, beside `mention`, `call` and `wait`, anywhere in a rule; it counts as an action that Pages — a rule of only a direct message and a wait saves, and a rule of only waits is still `422` `required` — and rules stay within `notification_rule.limits`; `updateMyNotificationRules` and `updateUserNotificationRules` store it, and reads give it back with the stored `account_link_id`, always, `account_link` (the link's id, messenger and Connection, null once the link was deleted), `available` and `unavailable_reason`, so that a read sent back saves unchanged, as a call's `gateway_id` does (`rules_test.go`, `notificationrules_test.go`, `test/e2e/direct_message_rules_test.go`)."
  - "[C-43.FR-2, C-43.AC-14] With one qualifying Account link a direct-message action without `account_link_id` is stored naming that link; with two it is `422` `required` at its `/account_link_id`, and with the id of either it saves; a link added afterwards leaves the stored action naming the first one; two direct-message actions with no wait between them, through two links, save as two actions (`rules_test.go`, `test/e2e/direct_message_rules_test.go`)."
  - "[C-43.FR-2, C-43.FR-4, C-43.AC-10] An Account link qualifies when it is the person's own, its Connection is not deleted and is a Telegram, Mattermost or Slack Connection — a Bridge Connection qualifies only once its `info` declares the Page support, which S-250 adds, so until then every Bridge link reads `unsupported` with the reason `bridge_no_direct_messages` and a direct-message action through it is `422` `account_link_required` —; without a qualifying link, or naming a link that is not the person's or does not qualify, the action is `422` `account_link_required` at the action; one qualification function serves the validation, the rules' reads and the Account link reads (`directlinks_test.go`, `rules_test.go`)."
  - "[C-43.FR-4] A stored direct-message action whose link was deleted, whose Connection was deleted, or whose Bridge stopped qualifying stays stored, reads `available` false with `account_link_deleted`, `connection_deleted` or `bridge_no_direct_messages`, and saves again unchanged — as many direct-message actions through a link as the stored rules of the same owner have pass, as kept calls do — while a further action through it is refused (`rules_test.go`, `rules_integration_test.go`)."
  - "[C-43.FR-3, C-43.AC-15] `updateOrganization` with a direct-message action in `notification_rules` answers `422` `direct_message_not_allowed` at that action's pointer, such as `/notification_rules/important/1`, and stores nothing; the Organization's default rules stay a Mention, and a Mention, a wait of 5 minutes and a Mention; the states \"Call\" and \"Don't call\" and the switch gain no direct-message variant; the same action in a person's own rules saves (`organization_test.go`, `notificationrules_test.go`, `test/e2e/direct_message_rules_test.go`)."
  - "[C-43.FR-23, C-43.AC-9, C-20.FR-1] `organization.direct_messages` is a boolean of `Organization` and `OrganizationInput`, true by default and after the migration for the existing Organization. Omitting the field on PUT preserves its stored value for older clients. `updateOrganization` with `organization:write` changes it under `If-Match` and records `organization.updated` in the Audit log with the before/after diff of `/direct_messages`; while it is false a new direct-message action is `422` `direct_messages_disabled` at the action, stored ones read `unavailable_reason` `direct_messages_disabled` and save again, and every Account link reads `unsupported` with `direct_messages_disabled` (`organization_test.go`, `rules_test.go`, `test/e2e/direct_message_rules_test.go`)."
  - "[C-43.FR-4, C-18.FR-4] `listMyAccountLinks`, `listUserAccountLinks` and confirmations of new and repeated links give each link `direct_messages`: `state` `available`, or `unsupported` with its `reason` (`bridge_no_direct_messages`, `connection_deleted`, `direct_messages_disabled`); the state `unreachable` and its time come with S-253 (`accountlinks_test.go`, `test/e2e/direct_message_rules_test.go`)."
  - "[C-43.FR-2] A successful inbound Bridge Account link by token records the bot that received it. Existing links have no such evidence. A code relink or a change of bot invalidates it, and a stale Connection version cannot establish it (`links_test.go`, `live_test.go`, `migrate_test.go`)."
  - "[C-43.FR-1] Until S-246 merges, a run of a rule makes nothing for a direct-message action — no Page, no skip and no error — and the rule's other actions run as before (`rules_integration_test.go`)."
  - "[C-43.FR-1, C-43.FR-4] Until S-254 offers the action, the editor of C-41 keeps an action of a kind it does not know, `direct_message` included, with its fields: it shows the kind's name as the read gives it, moves and removes it, never shows it as a Mention, and sends it back with its `account_link_id` unchanged. A rule with just this action can be saved and changing the order of two such actions with distinct link ids is an edit, so that saving rules from the web neither re-points the action nor gets a `422` (`notification-rule-editor.test.ts`, `notification-rule-list.test.tsx`, `notification-rule-preview.test.tsx`, `notification-rules-editor.test.tsx`)."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 930
---

# S-245. The action Direct message in Notification rules, the Organization's setting and which Account links qualify, in the API (BE)

## Scope

**IN**

- The action `direct_message` of a Notification rule with the Account link it names, its validation against the
  person's Account links and its read with the reasons it is unavailable (C-43.FR-1 to FR-4, API surface).
- The refusal of the action in the Organization's default rules, `direct_message_not_allowed` (C-43.FR-3).
- `organization.direct_messages` with its migration, its API and its Audit log (C-43.FR-23).
- Which Account links can receive Pages by direct message, one function, and the state `direct_messages` of the
  Account link reads (C-43.FR-2, FR-4; API surface).
- The term Direct message in `CONTEXT.md`, which the PRD gives to the first story of C-43 (Glossary changes).

**OUT**

- Running the action — the Page, the queue, the skips and the stop: S-246; sending: S-247 to S-250.
- The Page support of Bridges, which makes their links qualify: S-250.
- The state `unreachable` of a link and the reasons of FR-19 in the rules' reads: S-253.
- The editors, the profile and the switch on Organization → Alert handling: S-254. The texts of C-31 and the other
  capabilities that "What changes elsewhere" lists: S-256.
- The Terraform provider's `direct_messages` and its refusal at plan: S-244, which follows this story.

## Contracts

- **Spec** (`api/openapi.yaml`, changed first, then generated):
  - `NotificationRuleAction.kind` gains `direct_message`; `account_link_id` (`PublicId`; in a request optional while
    exactly one Account link qualifies; in a read always the stored id, as `gateway_id` is for a call, even once the
    link was deleted) and, in reads, `account_link` — `{id, messenger, connection}` with `connection` a `ConnectionRef`,
    null once the link was deleted. `NotificationRuleUnavailableReason` gains `account_link_deleted`,
    `connection_deleted`, `direct_messages_disabled` and `bridge_no_direct_messages` — the same code as the link read's
    for a Bridge without the Page support; the Page of S-246 records that case with FR-17's `no_account_link`. The
    descriptions of
    `NotificationRuleAction` and `NotificationRuleSet` name the action, its errors and the kept actions.
  - `Organization` and `OrganizationInput` gain `direct_messages` (boolean, required on reads, optional on writes).
    An older client that leaves it out keeps `organization.direct_messages` unchanged.
  - `AccountLink` gains `direct_messages` (`AccountLinkDirectMessages`): `state` — `available`, `unreachable` or
    `unsupported` —, `reason` (null with `available`; with `unsupported` one of `bridge_no_direct_messages`,
    `connection_deleted`, `direct_messages_disabled`; S-253 adds the reasons of `unreachable`) and `since` (null until
    S-253). The schema is complete here; this story never answers `unreachable`.
  - `x-problem-codes` gains `account_link_required`, `direct_messages_disabled` and `direct_message_not_allowed`.
- **Validation** (`internal/notificationrules/rules.go`; ADR-0016 flat CRUD): `KindDirectMessage`; `Check` gains the
  person's Account links as `DirectLinks` and the Organization's setting; `Validate` gives, at the pointers the API
  already uses:
  - no qualifying link — `account_link_required` at the action; several and no `account_link_id` — `required` at
    `/account_link_id`; a link not the person's, unknown, or not qualifying — `account_link_required` at the action;
  - the setting off — `direct_messages_disabled` at the action;
  - in the Organization's rules (`Check` without a person) — `direct_message_not_allowed` at the action, whatever else.
  As many direct-message actions through a link as the stored rules of the same owner (`Kept`) have pass these checks,
  as calls through a deleted gateway do, so a stored action stays when the rules are saved again (C-43.FR-4).
  `Describe` reads each direct-message action's link, `available` and its reason. The states `call` and `no_call` copy
  the Organization's rules, which never hold the action (`states.go` unchanged).
- **Qualification** (`internal/notificationrules/directlinks.go`): `DirectLink` — an Account link with its messenger,
  Connection and whether the Connection is deleted — and `Qualify(link, setting)`, the one function that the validation, the rules' reads and
  `internal/accountlinks` call (accountlinks already depends on this package transitively, through `internal/messages`,
  `internal/routing` and `internal/organization`, so the direct import adds no cycle). Until
  S-250, a Bridge link never qualifies (`bridge_no_direct_messages`); a gateway-only Bridge Connection has no links
  (C-18.FR-10). Read the setting and the links in one statement after locking the User on update, even when
  there are no links. Confirmation reads the current setting and Connection deletion together when consuming
  the request, including a relink.
- **Schema** (migration 0082, expand only, `schema.md` §4.2, Account links and §4.18):
  `organizations.direct_messages boolean NOT NULL DEFAULT true`. The default is the value of P-97 for the existing
  Organization. A nullable `account_links.bridge_inbound_bot_version` records a successful inbound token link for
  the bot of `connections.bridge_bot_version`. The request's `account_link_requests.bridge_bot_version` binds
  the token to that bot from issuance. A change of Bridge address or token invalidates the proof, as does a
  code relink, including writes by an earlier replica. Existing rows stay unknown. Down removes these additions.
  `docs/install/versions.md` tells operators to upgrade all replicas before changing the setting or using the action.
  Earlier replicas ignore the columns and cannot run the new action.
- **Organization** (`internal/organization/organization.go`, `query.sql`): the field in `Organization`, `Input` and
  the Audit diff (`/direct_messages`), changed by `updateOrganization` under `organization:write` and `If-Match`, the
  `managed_by` warning of S-180 unchanged; `updateOrganization`'s validation of `notification_rules` passes the
  Organization's `Check`, which refuses the action.
- **Account links** (`internal/accountlinks/accountlinks.go`, `query.sql`): `Link` gains its direct-message state,
  computed through `Qualify` on reads, confirmations and relinks. Pass the inbound Connection version from
  `internal/bridge/links.go` to `internal/accountlinks/bridge.go` so that evidence for S-250 is recorded only
  for the current bot. A concurrent Connection change must leave the token and previous link intact on
  rejection. Check the success, replay, unknown and expired token paths in the secret leak probe.
  S-250 reads this evidence alongside the Page support in the Connection's stored `info`.
- **API** (`internal/api/notificationrules.go`, `organization.go`, `accountlinks.go`): conversions only.
- **CONTEXT.md**: the term **Direct message** as the PRD words it ("A message that Muster's bot sends to one person in a
  private chat of a messenger — to Page them, as their Notification rules say, or to answer an Account link; never a
  Root message or a Thread reply. _Avoid_: DM, Private message, Notification (on its own)."), placed after Page.
- **Web fixtures**: `web/src/test/fixtures/notification-rules.ts` (the Organization builder) and the typed Account link
  literals of `account-links-table.test.tsx`, `link-telegram-dialog.test.tsx` and `link-bridge-dialog.test.tsx` gain the
  new required fields, so the TypeScript check of this pull request passes.
- **Web editor, unknown kinds** (`web/src/lib/notification-rule-editor.ts`, `notification-rule-list.tsx`,
  `notification-rule-preview.tsx`): today `kindText` shows any kind it does not know as a Mention and `actionOf` sends
  only `{kind}`, so a rule saved from the web would lose the action's `account_link_id` — re-pointed to the only link or
  refused with `required`. The draft keeps such an action as it was read, the list shows it by its kind and lets it be
  moved and removed but not edited. The preview and the editor's current-rule summary (`notification-rules.ts`)
  name it by its kind so a direct-message-only rule never reads as empty. `actionOf` sends it back with its fields.
  A direct message counts as a Page in local checks. Comparing the sequences and their moments includes the
  stored Account link ids. S-254 then offers and edits the action.
- **Settings**: `organization.direct_messages` (P-97, decided), `notification_rule.limits`.

## Steps

1. Write the migration and `schema.md`. Check: `make test-integration` runs up, down and up; `migrate_test.go`.
2. Write the spec parts. Check: `make generate-check`, `make lint`.
3. Write `directlinks.go` and the validation and reads. Check: `directlinks_test.go`, `rules_test.go` (one link, two
   links, none, a deleted link kept, the setting off, the Organization's rules), `rules_integration_test.go`.
4. Write the Organization's field and the Account link state. Check: `organization_test.go`, `accountlinks_test.go`.
5. Write the handlers, the web fixtures, the editor's handling of unknown kinds and `CONTEXT.md`. Check:
   `notificationrules_test.go`, `organization_test.go`, `accountlinks_test.go` of `internal/api`;
   `notification-rule-editor.test.ts`, `notification-rule-list.test.tsx`, `notification-rule-preview.test.tsx`;
   `make ci`.
6. Write `test/e2e/direct_message_rules_test.go`. Check: the Verification below.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1
# A: the Admin's header array; P: the web session and CSRF headers of ivan, a Responder, as in S-152.
# Both arrays include -H "Content-Type: application/json".
# ivan links his Telegram account through the demo bot as S-051's live check does (the fake Telegram's /start).
curl -s "${P[@]}" $API/me/account-links | jq -c '.items[] | {messenger, dm: .direct_messages}'
# {"messenger":"telegram","dm":{"state":"available","reason":null,"since":null}}
E=$(curl -s "${P[@]}" $API/me/notification-rules | jq -r .etag)
curl -s "${P[@]}" -H "If-Match: $E" -X PUT $API/me/notification-rules -d '{"state":"custom",
  "normal":[{"kind":"mention"}],
  "important":[{"kind":"direct_message"},{"kind":"wait","wait_seconds":180},{"kind":"direct_message"}]}' \
  | jq -c '[.important[] | {kind, l: .account_link.messenger, available}]'
# [{"kind":"direct_message","l":"telegram","available":true},{"kind":"wait",…},{"kind":"direct_message","l":"telegram","available":true}]
# ivan also links the Mattermost account; a new action without account_link_id:
# PUT … "important":[{"kind":"direct_message"}] → 422, .errors[0] {"pointer":"/important/0/account_link_id","code":"required"}
# the stored actions still name the Telegram link: GET … | jq '[.important[].account_link.messenger]' → ["telegram",null,"telegram"]
# a Bridge link (ivan linked through "Example Bridge"):
curl -s "${P[@]}" $API/me/account-links | jq -c '.items[] | select(.messenger=="bridge") | .direct_messages'
# {"state":"unsupported","reason":"bridge_no_direct_messages","since":null}
# the Organization's rules refuse the action:
# Send the read back with one change. Omitting direct_messages keeps its stored value.
O=$(curl -s "${A[@]}" $API/organization); OE=$(jq -r .etag <<<"$O")
curl -s "${A[@]}" -H "If-Match: $OE" -X PUT $API/organization \
  -d "$(jq -c '.notification_rules.important = [{kind:"mention"},{kind:"direct_message"}]' <<<"$O")" \
  | jq -c '{status, e: .errors[0]}'
# {"status":422,"e":{"pointer":"/notification_rules/important/1","code":"direct_message_not_allowed",…}}
# the setting off:
curl -s "${A[@]}" -H "If-Match: $OE" -X PUT $API/organization -d "$(jq -c '.direct_messages = false' <<<"$O")" \
  | jq .direct_messages                                                                                   # false
curl -s "${A[@]}" "$API/audit-log?limit=1" | jq -c '.items[0] | {action, d: .diff}'   # organization.updated, /direct_messages true → false
curl -s "${P[@]}" $API/me/notification-rules | jq -c '[.important[] | select(.kind=="direct_message") | .unavailable_reason]'
# ["direct_messages_disabled","direct_messages_disabled"]
```

`test/e2e/direct_message_rules_test.go` repeats these through the generated client, adds a link deleted after it was
named (`account_link_deleted`, saved again unchanged, a new action through it refused) and an Admin's
`updateUserNotificationRules` with the User's link.

## Open questions

None.

## Notes

- Suggested commit: `feat(notificationrules): add the direct message action and the organization's direct messages
  setting`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. The migration number
  is 0082. It replaces no CHECK.
- The interim on `edge` until S-246: the action is stored and read but a run does nothing for it; the editor of S-254
  offers it only after S-253, so no one sets it through the UI before the capability is whole. A rule set through the
  API keeps its action when its person saves the rules from the web in between, since the editor keeps a kind it does
  not know (plan review of #928).
- The field errors follow the call action's: `required` at the field when several choices exist and none is named,
  a code of its own at the action when none can be named (`account_link_required`, as `contact_required` is for calls).
  A link that exists but is not the person's answers the same code as a link that does not exist, so an id of another
  person's link tells nothing about it.
- S-244, the Terraform provider's `direct_messages` and its refusal of the action at plan, depends on this story.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-43.FR-1 | partial | the action, its place and limits; the run is S-246, the single message per action S-247, S-248 |
| C-43.FR-2 | partial | the link named, one link used, a later link changing nothing; two actions at one moment are S-246; Bridges S-250 |
| C-43.FR-3 | partial | the refusal in the API; the editor of the default rules S-254 |
| C-43.FR-4 | partial | the reasons in the reads and kept actions; `unreachable` S-253; the editors' texts S-254 |
| C-43.FR-23 | partial | the setting, the API, the Audit log and the refusals; the skips S-246, the sends S-247, the switch S-254 |
| C-43.AC-9 | partial | the Audit log diff and the refusals; the skips S-246, nothing sent S-247, the editor S-254 |
| C-43.AC-10 | partial | Bridge links offered no action; the Page support S-250 |
| C-43.AC-14 | partial | the link offered, one link used, a later link changing nothing; the two messages and the skip are S-246 |
| C-43.AC-15 | partial | the API; the editor S-254 |
| C-31.FR-1 | partial | the action in the API; the text of C-31.FR-1 is revised by S-256 |
| C-18.FR-4 | partial | an Account link is also where a direct message goes; the text is revised by S-256 |
| C-20.FR-1 | partial | `organization.direct_messages` joins the Organization's settings; the switch S-254 |
