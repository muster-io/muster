---
id: S-255
title: Direct messages in the Timeline, How it went, the Schedule warnings, the Route form, the dashboard and the chains timeline (FE)
capability: C-43
kind: fe
layer: L2
depends_on: [S-246, S-247, S-248, S-253, S-254, S-159, S-158, S-135, S-136, S-226, S-238]
covers: [C-43.FR-17, C-43.FR-18, C-43.FR-19, C-43.FR-20, C-43.AC-6, C-43.AC-11, C-43.AC-17, C-27.FR-8, C-32.FR-17, C-32.FR-19, C-40.FR-6, C-42.FR-8]
files_touched:
  - web/src/components/timeline.tsx
  - web/src/components/timeline.test.tsx
  - web/src/components/escalation-chain-runs.tsx
  - web/src/components/escalation-chain-runs.test.tsx
  - web/src/lib/page-words.ts
  - web/src/lib/page-words.test.ts
  - web/src/components/schedule-warnings.tsx
  - web/src/components/schedule-warnings.test.tsx
  - web/src/components/on-call-now.tsx
  - web/src/components/on-call-now.test.tsx
  - web/src/components/route-chains.tsx
  - web/src/components/route-chains.test.tsx
  - web/src/components/dashboard-paged-table.tsx
  - web/src/components/dashboard-paged-table.test.tsx
  - web/src/lib/dashboard.ts
  - web/src/lib/dashboard.test.ts
  - web/src/components/chain-play-timeline.tsx
  - web/src/components/chain-play-timeline.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - design/prd/l1/reference.md
  - web/e2e/alert-group-page.spec.ts
  - web/e2e/escalation-chains.spec.ts
  - web/e2e/schedules.spec.ts
  - web/e2e/routes.spec.ts
  - web/e2e/home-dashboard.spec.ts
  - web/e2e/destination-chain-play.spec.ts
  - web/e2e/phone-width.spec.ts
acceptance:
  - "[C-43.FR-17, C-43.FR-18, C-32.FR-19] The Timeline of the Alert Group page and \"How it went\" of the chain page show a Page by direct message as \"Direct message to {person} in {messenger}: delivered\", \"…: pending\" or \"…: not delivered: {reason}\", each reason of C-43.FR-17 in words — such as \"the bot is blocked in Telegram\" and \"Telegram does not accept direct messages from the bot\" —, a dropped one as not made, and the skips `account_link_deleted`, `connection_deleted` and `direct_messages_disabled` in words; an unknown kind or reason shows as it is (`page-words.test.ts`, `timeline.test.tsx`, `escalation-chain-runs.test.tsx`, `alert-group-page.spec.ts`)."
  - "[C-43.FR-19, C-27.FR-8, C-43.AC-6] The Schedule page shows a `direct_unreachable` warning as \"Unreachable by direct message in {messenger}: {reason}.\" for its segment and person (`schedule-warnings.test.tsx`, `schedules.spec.ts`)."
  - "[C-43.FR-20, C-27.FR-8, C-43.AC-17] An `unreachable` warning of the Schedule page and of On call now with `direct_message_reaches` true adds \"A direct message works.\" beside the text about calls (`schedule-warnings.test.tsx`, `on-call-now.test.tsx`, `schedules.spec.ts`)."
  - "[C-43.FR-20, C-32.FR-17, C-43.AC-11] The Route form's warning for a Route that names a chain and no Destination, and does not deliver to the Teams, reads \"Only a Notification gateway or a direct message can reach anyone from this Escalation chain: the Route has no Destination.\", as `reference.md` now says (`route-chains.test.tsx`, `routes.spec.ts`)."
  - "[C-40.FR-6] \"Who was Paged\" of the dashboard has the column \"Direct messages\" beside \"Paged\" and \"Calls\", sortable like them (`PAGED_COLUMNS`), and its default order is the server's of S-253 — the sum of the three kinds, most first, then by name — in `sortPaged`'s `byLoad`, its hint saying the Pages of every kind (`dashboard.test.ts`, `dashboard-paged-table.test.tsx`, `home-dashboard.spec.ts`)."
  - "[C-42.FR-8] The Escalation chains timeline of the Destination page shows a direct-message action as \"would send a direct message to @{login} in {messenger}\", or with the reason it would not (`chain-play-timeline.test.tsx`, `destination-chain-play.spec.ts`)."
  - "[C-43.FR-18] At 360 CSS pixels wide the Alert Group page shows the Pages by direct message with no horizontal scrolling, in English and in Russian; every new text exists in both, and a missing key fails `make ci` (`phone-width.spec.ts`, the missing-key check of `make ci`)."
verify: "make ci e2e-web"
operator_attention: false
issue: null
---

# S-255. Direct messages in the Timeline, How it went, the Schedule warnings, the Route form, the dashboard and the chains timeline (FE)

## Scope

**IN**

- The Pages by direct message where the web UI shows Pages — the Alert Group page's Timeline and "How it went" of a
  chain — with their outcomes and reasons in words (C-43 UI, FR-17, FR-18).
- The Schedule page's and On call now's warnings of FR-19 and FR-20, and the Route form's warning (C-43.FR-20).
- The revised reads of other capabilities: the dashboard's "Who was Paged" (C-40.FR-6) and the chains' timeline of the
  Destination page (C-42.FR-8).

**OUT**

- The editors, the profile and the switch: S-254. The documentation: S-256.

## Contracts

- **API used**: `getAlertGroupTimeline` and `listEscalationChainRuns` (`direct_connection`, the kind and the reasons,
  S-246), `getScheduleOnCall` and On call now (`direct_unreachable`, `direct_message_reaches`, S-253),
  `getPageStatistics` (`direct_messages_count`, S-253), `createDestinationChainPlay` (the kind `direct_message`, S-253).
- **Words** (`web/src/lib/page-words.ts`): one place for the words of a Page — kind, outcome, reason — that the
  Timeline and "How it went" share, with the reasons of C-43.FR-17 and the skips of FR-5.
- **Components**: `timeline.tsx`, `escalation-chain-runs.tsx` — the line of a Page by direct message;
  `schedule-warnings.tsx`, `on-call-now.tsx` — the two warnings; `route-chains.tsx` — the new text;
  `dashboard-paged-table.tsx` — the column; `chain-play-timeline.tsx` (S-238) — the entry.
- **Dashboard library** (`web/src/lib/dashboard.ts`): `PAGED_COLUMNS` gains the column of `direct_messages_count`, and
  `byLoad`, which today orders by "Paged" plus "Calls", orders by the sum of the three kinds, as the server does from
  S-253, so that the table's default order and the read's agree.
- **Texts** (EN / RU; a missing key fails CI): "Direct message to {person} in {messenger}" / «Личное сообщение
  {person} в {messenger}»; the outcome words as the other kinds use them; the reasons — "the bot is blocked in
  {messenger}" / «бот заблокирован в {messenger}», "the account is unavailable in {messenger}" / «аккаунт в {messenger}
  недоступен», "{messenger} does not accept direct messages from the bot" / «{messenger} не принимает личные сообщения от
  бота», "the messenger refused it" / «мессенджер отказал», "the messenger's answer was not understood" / «ответ
  мессенджера не распознан», "it kept failing" / «не удавалось отправить», "the account link was deleted" / «привязка
  аккаунта удалена», "the Connection was deleted" / «подключение удалено», "direct messages are turned off" / «личные
  сообщения выключены», "no account that can receive it" / «нет аккаунта, который может его получить»; "Unreachable by
  direct message in {messenger}: {reason}." / «Недоступен для личных сообщений в {messenger}: {reason}.»; "A direct
  message works." / «Личное сообщение дойдёт.»; the Route form's warning / «До кого-то из этой Escalation chain
  дойдут только Notification gateway или личное сообщение: у Route нет Destination.»; "Direct messages" / «Личные
  сообщения»; "would send a direct message to @{login} in {messenger}" / «отправит личное сообщение @{login} в
  {messenger}».
- **reference.md**: the Route form's warning in the table of warnings reads as in C-43.FR-20.

## Steps

1. Write `page-words.ts` with the reasons. Check: `page-words.test.ts`.
2. Extend the Timeline and "How it went". Check: `timeline.test.tsx`, `escalation-chain-runs.test.tsx`.
3. Extend the warnings, the Route form, the dashboard and the chains' timeline. Check: their component tests;
   `make ci` (missing keys).
4. Extend the e2e specs and `reference.md`. Check: the Verification below.

## Verification

Playwright against `make dev`, in English and then Russian, with the setups of S-247 and S-253.

1. Anna (scenario 3) is Paged: the Alert Group page's Timeline shows "Direct message to Anna in Telegram: not
   delivered: the bot is blocked in Telegram" and "Direct message to Anna in Mattermost: delivered"; at 360 px with no
   horizontal scrolling. The chain's page, "How it went", shows the same.
2. The Schedule page of her Team: "Unreachable by direct message in Telegram: the bot is blocked." for her segment;
   after she unblocks the bot and a direct message is delivered, the warning goes.
3. An On-call whose Destination cannot mention them and whose rule is a direct message: the warning ends with "A direct
   message works."
4. The Route form of a Route with a chain and no Destination: "Only a Notification gateway or a direct message can
   reach anyone from this Escalation chain: the Route has no Destination."
5. Home → the dashboard: "Who was Paged" has "Direct messages" with Anna's count.
6. The Destination page → Escalation chains → "Play": "would send a direct message to @anna in Telegram".
7. Switch to Russian: the Russian texts.

## Open questions

None.

## Notes

- Suggested commit: `feat(web): show pages by direct message on the alert group, schedule, route and dashboard pages`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases.
- The chains' timeline is S-238's, so this story follows C-42's frontend; C-42 is ahead of C-43 in the maintainer's
  queue.
- `page-words.ts` moves the words of a Page out of `timeline.tsx` so that "How it went" uses the same ones; no text of
  the other kinds changes.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-43.FR-17 | partial | the reasons in words |
| C-43.FR-18 | partial | the Timeline and "How it went" show the Pages |
| C-43.FR-19 | partial | the Schedule page's warning |
| C-43.FR-20 | partial | "A direct message works." and the Route form's warning |
| C-43.AC-6 | partial | the Schedule page |
| C-43.AC-11 | partial | the Route form's warning |
| C-43.AC-17 | partial | the Schedule page |
| C-27.FR-8 | partial | revised for L2: the warnings on the page |
| C-32.FR-17 | partial | revised for L2: the warning's text; the PRD's text S-256 |
| C-32.FR-19 | partial | the kind on the pages |
| C-40.FR-6 | partial | revised for L2: the column |
| C-42.FR-8 | partial | revised for L2: the entry of the chains' timeline |
