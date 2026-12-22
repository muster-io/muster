---
id: S-254
title: The action Direct message in the rule editors, the direct-message state of Account links in the profile and the Organization's switch (FE)
capability: C-43
kind: fe
layer: L2
depends_on: [S-245, S-253, S-228, S-229, S-052, S-056]
covers: [C-43.FR-3, C-43.FR-4, C-43.FR-19, C-43.FR-23, C-43.AC-6, C-43.AC-9, C-43.AC-13, C-43.AC-14, C-43.AC-15, C-41.FR-2, C-41.FR-3, C-41.FR-4, C-41.FR-5, C-41.AC-1, C-41.AC-3, C-20.FR-1, C-18.FR-10]
files_touched:
  - web/src/lib/notification-rule-editor.ts
  - web/src/lib/notification-rule-editor.test.ts
  - web/src/lib/notification-rules.ts
  - web/src/lib/notification-rules.test.ts
  - web/src/components/notification-rule-list.tsx
  - web/src/components/notification-rule-list.test.tsx
  - web/src/components/notification-rule-preview.tsx
  - web/src/components/notification-rule-preview.test.tsx
  - web/src/components/notification-rules-editor.tsx
  - web/src/components/notification-rules-editor.test.tsx
  - web/src/components/notification-rules-section.tsx
  - web/src/components/notification-rules-section.test.tsx
  - web/src/components/user-notification-rules.tsx
  - web/src/components/user-notification-rules.test.tsx
  - web/src/components/default-notification-rules.tsx
  - web/src/components/default-notification-rules.test.tsx
  - web/src/components/account-links-table.tsx
  - web/src/components/account-links-table.test.tsx
  - web/src/components/audit-diff.tsx
  - web/src/components/audit-diff.test.tsx
  - web/src/components/profile-account-links.tsx
  - web/src/routes/admin.organization.alert-handling.tsx
  - web/src/routes/admin.users.$userId.tsx
  - web/src/test/fixtures/notification-rules.ts
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/notification-rules-editor.spec.ts
  - web/e2e/support.ts
  - web/e2e/profile.spec.ts
  - web/e2e/account-links.spec.ts
  - web/e2e/organization-settings.spec.ts
acceptance:
  - "[C-41.FR-2, C-43.AC-13] The editor of a person's rules (C-41.FR-1) and of a User's rules (C-41.FR-7) lists \"Direct message\" beside \"Mention in the Thread\", \"Call through a Notification gateway\" and \"Wait\", with \"in {messenger}\" and the Account link to choose when more than one qualifies; the action is added, moved and removed as the others are (`notification-rule-list.test.tsx`, `notification-rules-editor.spec.ts`)."
  - "[C-43.FR-4, C-41.FR-3, C-41.AC-3, C-43.AC-9] Where the action cannot work the editor shows it unavailable with the reason: \"Link a Telegram, Mattermost or Slack account first\" without a qualifying link, \"The bridge does not declare direct messages\" for a Bridge link, \"Turned off by an Admin\" while `organization.direct_messages` is off, and for an unreachable link \"The bot is blocked in {messenger}\", \"{messenger} does not accept direct messages from the bot\" or \"The account is unavailable in {messenger}\", by its reason; a stored action reads, by its `unavailable_reason`, \"unavailable: the account link was deleted\" (`account_link_deleted`), \"… the Connection was deleted\" (`connection_deleted`), \"… the bridge no longer declares direct messages\" (`bridge_no_direct_messages`) or \"… turned off by an Admin\" (`direct_messages_disabled`), and may be kept or removed (`notification-rule-list.test.tsx`, `notification-rules-editor.test.tsx`, `notification-rules-editor.spec.ts`)."
  - "[C-43.AC-14] A person with two qualifying links is offered both in \"in {messenger}\"; when adding with exactly one qualifying link, the action shows it and omits `account_link_id`; an unreachable link still qualifies for the API, so with one available and another unreachable the editor sends the available link's id; a saved action keeps its id even after another link is added or its own link is removed; the server's `422` with `required` at `/important/{i}/account_link_id` or at the action (`account_link_required`, `direct_messages_disabled`) shows at that action (`notification-rule-editor.test.ts`, `notification-rules-editor.spec.ts`)."
  - "[C-41.FR-4, C-41.FR-5, C-41.AC-1] The check \"A rule needs a Mention or a call.\" reads \"A rule needs a Mention, a direct message or a call.\" for personal rules and a rule of a direct message alone saves; default rules still need a Mention or a call; the preview reads \"At once: a direct message in Telegram · After 3 min: the direct message again\", and the rules in words in the profile \"a direct message in {messenger}\" (`notification-rule-editor.test.ts`, `notification-rule-preview.test.tsx`, `notification-rules-section.test.tsx`)."
  - "[C-43.FR-3, C-43.AC-15] The editor of the Organization's default rules on Organization → Alert handling (C-41.FR-9) never offers the action, and a `422` `direct_message_not_allowed` from a request made past it shows at the action; the action in a person's own rules saves (`default-notification-rules.test.tsx`, `organization-settings.spec.ts`)."
  - "[C-43.FR-23, C-20.FR-1, C-43.AC-9] Organization → Alert handling has \"Direct messages\" with \"Muster may Page people by direct message from its bot. Alert titles then appear in personal chats.\" and a switch, saved with the other fields under `If-Match` by Admins with `organization:write` and shown read-only to anyone with page access but no write Permission (C-41.FR-9 keeps Responders and Viewers out); turned off, the editors show the action \"Turned off by an Admin\" and the Audit log shows the change with its diff (`organization-settings.spec.ts`)."
  - "[C-43.FR-19, C-18.FR-10, C-43.AC-6] Profile → \"Linked accounts\" and a User's page show an unreachable link with \"The bot is blocked: direct messages do not reach you\", \"{messenger} does not accept direct messages from the bot.\" or \"The account is unavailable in {messenger}: direct messages do not reach you\", by its reason, and the editor offers no new action through it while a stored one stays (`account-links-table.test.tsx`, `account-links.spec.ts`, `notification-rules-editor.spec.ts`)."
  - "[C-43.AC-13] In a real browser 360 CSS pixels wide, in English and in Russian, the person adds the action in the editor, sees it in the preview and in words in the profile, and sees a blocked link's warning; an Admin turns the Organization's setting off and the editor shows the action unavailable; no horizontal scrolling; every new text has its Russian, plurals included, and a missing key fails `make ci` (`notification-rules-editor.spec.ts`, the missing-key check of `make ci`)."
verify: "make ci e2e-web"
operator_attention: false
issue: 939
---

# S-254. The action Direct message in the rule editors, the direct-message state of Account links in the profile and the Organization's switch (FE)

## Scope

**IN**

- The action "Direct message" in the editor of whole sequences (C-41) wherever it edits a person's rules — the profile
  and a User's page — with the link to choose, its unavailable texts, its check and its preview (C-43.FR-4, UI).
- The editor of the Organization's default rules, which never offers it (C-43.FR-3).
- The Organization's switch "Direct messages" on Alert handling (C-43.FR-23).
- The direct-message state of each Account link in the profile and on a User's page (C-43.FR-19).

**OUT**

- The Alert Group page, "How it went", the Schedule page, the Route form, the dashboard and the chains' timeline: S-255.
- The documentation and its links: S-256.

## Contracts

- **API used**: `getMyNotificationRules`, `updateMyNotificationRules`, `getUserNotificationRules`,
  `updateUserNotificationRules`, `listMyAccountLinks`, `listUserAccountLinks` (`AccountLink.direct_messages`),
  `getOrganization`, `updateOrganization` (`direct_messages`), all of the generated client; `NotificationRuleAction`
  with `account_link_id` in requests and `account_link` in reads (S-245, S-253).
- **Library** (`web/src/lib/notification-rule-editor.ts`): the draft's direct-message action with its link; the offers
  of the action from the person's links and the Organization's setting, each with the reason it is unavailable; the
  check "a Mention, a direct message or a call"; the pointers `/…/account_link_id`; the moments of the preview with "a
  direct message in {messenger}" and "the direct message again". `notification-rules.ts`: `ruleWords` names it.
- **Components**: `notification-rule-list.tsx` — the kind and the "in {messenger}" select, the unavailable texts;
  `notification-rule-preview.tsx` — its lines; `notification-rules-editor.tsx` — reads the owner's links (the person's
  or the User's) and passes the offers; `notification-rules-section.tsx` — the words; `user-notification-rules.tsx` —
  the User's links; `default-notification-rules.tsx` — no offer, and the problem shown at the action;
  `account-links-table.tsx`, `profile-account-links.tsx` — the state of each link; the route
  `admin.organization.alert-handling.tsx` — the switch in the form of the Organization's settings;
  `audit-diff.tsx` names `/direct_messages` with the same translated field label.
- **Texts** (EN / RU; `en.json` and `ru.json`; a missing key fails CI): "Direct message" / «Личное сообщение»; "in
  {messenger}" / «в {messenger}»; "a direct message in {messenger}" / «личное сообщение в {messenger}»; "the direct
  message again" / «снова личное сообщение»; "Link a Telegram, Mattermost or Slack account first" / «Сначала привяжите
  аккаунт Telegram, Mattermost или Slack»; "The bridge does not declare direct messages" / «Мост не объявляет личные
  сообщения»; "Turned off by an Admin" / «Выключено администратором»; "The bot is blocked in {messenger}" / «Бот
  заблокирован в {messenger}»; "{messenger} does not accept direct messages from the bot." / «{messenger} не принимает
  личные сообщения от бота.»; "The bot is blocked: direct messages do not reach you" / «Бот заблокирован: личные
  сообщения до вас не доходят»; "The account is unavailable in {messenger}: direct messages do not reach you" /
  «Аккаунт в {messenger} недоступен: личные сообщения до вас не доходят»; "A rule needs a Mention, a direct message or
  a call." / «В правиле нужно упоминание, личное сообщение или звонок.»; "Direct messages" / «Личные сообщения»;
  "Muster may Page people by direct message from its bot. Alert titles then appear in personal chats." / «Muster может
  вызывать людей личным сообщением от бота. Тогда заголовки алертов появляются в личных чатах.»; "The account is
  unavailable in {messenger}" / «Аккаунт в {messenger} недоступен»; the unavailable texts of a stored action, one per
  `unavailable_reason` — "unavailable: the account link was deleted" / «недоступно: привязка аккаунта удалена», "… the
  Connection was deleted" / «… подключение удалено», "… the bridge no longer declares direct messages" / «… мост
  больше не объявляет личные сообщения», "… turned off by an Admin" / «… выключено администратором».
- **Fixtures**: `web/src/test/fixtures/notification-rules.ts` — builders of direct-message actions and of links in
  each state, shared with S-255's tests.
- **Permissions**: the person's own rules from the web session; a User's rules with `users:write`, the
  `x-permission` of `updateUserNotificationRules`; the Organization's switch with `organization:write`; no new
  Permission.
- **Requests and reads**: read the rules owner's links, never the viewing Admin's in place of a User's. Distinguish
  two Connections of one messenger by name. A saved action always sends its stored id, including after a `412` when
  the editor keeps edits and retries against the fresh ETag. Offer only available links for a new action but count
  unreachable links for the API's choice of a sole qualifying link. Never send read-only link data.
- **Refresh**: when the Organization's switch changes, refresh the owner's Account links and rules without losing
  edits. After a refusal because the switch is off, Cancel returns to the updated rules in words. Removing a link
  on a User's page (`admin.users.$userId.tsx`) also refreshes the rules beside the list, so the deleted link's
  reason appears without a reload.
- **Browser checks**: share the fake Telegram setup for a blocked Page in `web/e2e/support.ts` with S-255. Keep the
  two languages, phone width, profile and User checks with the sequences they exercise, and check the switch and the
  Audit log in the Organization settings suite. The profile hint and its test no longer deny direct messages. Restore changed settings and fake state.

## Steps

1. Extend the library. Check: `notification-rule-editor.test.ts`, `notification-rules.test.ts`.
2. Extend the list, the preview, the editor and the three places. Check: their component tests.
3. Write the links' states and the switch. Check: `account-links-table.test.tsx`; `make ci` (missing keys).
4. Extend the e2e specs. Check: the Verification below.

## Verification

Playwright against `make dev` (as `web/e2e/support.ts` sets it up), in English and then Russian, as ivan with Telegram
and Mattermost links (S-245's setup) and as the demo Admin.

1. Profile → "Personal notification rules" → "Edit sequences": make the important rule "Direct message" in Telegram,
   "Wait" 3 minutes, "Direct message": expect the preview "At once: a direct message in Telegram · After 3 min: the
   direct message again"; "Save"; the profile's words read "a direct message in Telegram".
2. With two qualifying links, "in {messenger}" lists Telegram and Mattermost; with the Bridge link only, the action
   reads "The bridge does not declare direct messages".
3. Block the bot in the fake Telegram and Page ivan once (S-253's setup): "Linked accounts" shows "The bot is blocked:
   direct messages do not reach you", and the editor offers no new action through Telegram while the stored one stays.
4. As the Admin, Organization → Alert handling: "Direct messages" with its text; switch it off and save: the editor of
   ivan's rules shows "Turned off by an Admin"; Organization → Audit log shows the change of `/direct_messages`.
5. The Organization's default rules: no "Direct message" in the kinds.
6. At 360 px: the editor, the preview and the links' states with no horizontal scrolling; switch to Russian: the
   Russian texts.

## Open questions

None.

## Notes

- Suggested commit: `feat(web): add direct messages to the rule editors, the profile and alert handling`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases.
- The text for an account the messenger reports unavailable is not quoted in C-43's UI section, which says "or with
  the text of its reason"; this story words it as the other two.
- The editor offers no new action through an unreachable link (C-43.FR-19) from the link's state of S-253; the API
  accepts one, so a stored action and an action sent past the editor behave alike.
- The design pass of the UI belongs to the later layers (journal D315); the editor uses the existing components.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-43.FR-3 | partial | the editor of the default rules; the API S-245 |
| C-43.FR-4 | partial | the editors' texts; the reads S-245, S-253 |
| C-43.FR-19 | partial | the profile; the mark S-253, the Schedule page S-255 |
| C-43.FR-23 | partial | the switch and the editors; the API S-245 |
| C-43.AC-6 | partial | the profile and the editor; the Schedule page S-255 |
| C-43.AC-9 | partial | the editor shows the action unavailable |
| C-43.AC-13 | full | |
| C-43.AC-14 | partial | the link offered in the editor |
| C-43.AC-15 | partial | the editor of the default rules |
| C-41.FR-2 | partial | revised for L2: the action in the list; the text S-256 |
| C-41.FR-3 | partial | revised for L2: its availability; the text S-256 |
| C-41.FR-4 | partial | revised for L2: the check names the direct message; the text S-256 |
| C-41.FR-5 | partial | revised for L2: the preview line; the text S-256 |
| C-41.AC-1 | partial | revised for L2: a rule with a direct message |
| C-41.AC-3 | partial | revised for L2: the unavailable direct message |
| C-20.FR-1 | partial | the switch on Alert handling |
| C-18.FR-10 | partial | the profile lists an unreachable link |
