---
id: S-238
title: The Escalation chains timeline of the Destination page with the chains offered, the start and "Play" (FE)
capability: C-42
kind: fe
layer: L2
depends_on: [S-236, S-235, S-237, S-158, S-135]
covers: [C-42.FR-7, C-42.FR-8, C-42.FR-9, C-42.FR-11, C-42.AC-6, C-42.AC-7, C-42.AC-9]
files_touched:
  - web/src/components/destination-test-panel.tsx
  - web/src/components/destination-test-panel.test.tsx
  - web/src/components/destination-chain-play.tsx
  - web/src/components/destination-chain-play.test.tsx
  - web/src/components/chain-play-timeline.tsx
  - web/src/components/chain-play-timeline.test.tsx
  - web/src/components/test-source-picker.tsx
  - web/src/lib/chain-play.ts
  - web/src/lib/chain-play.test.ts
  - web/src/test/fixtures/chain-play.ts
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - web/e2e/destination-chain-play.spec.ts
  - web/e2e/phone-width.spec.ts
acceptance:
  - "[C-42.FR-7] Under \"Escalation chains\" in the Test panel, after the step-by-step test and whether or not a run is going on, the page takes the source chosen above and a \"Severity level\" of its own, as the step-by-step form does, and lists the offered chains of `listDestinationChainPlayOffers` — each with its name, its origin (\"devops · Route Infrastructure\", \"payments · Team payments\") and the Destinations its Pages would reach (\"Pages in the Threads of infra-critical and infra-notice\") — re-read when the source or the Severity level changes; with none, it says \"No Escalation chain Pages in this Destination.\" with a link to Escalation chains for those who may change them (`escalation-chains:write`); an Alert Group no longer offered sends the selector back to the example (`destination-chain-play.test.tsx`, `chain-play.test.ts`, `destination-chain-play.spec.ts`)."
  - "[C-42.FR-8, C-42.AC-6] \"Start from\" is \"Now\" or a chosen date and time in the person's time zone, and \"Play\" plays the checked chains, one or several from their origin, or, with \"All chains\" (every offer checked), every offered one with `plays` left out, with `createDestinationChainPlay`, showing the answer at once as a timeline of moments \"+0 min\", \"+10 min\" … from the start, each with its time in the person's time zone: each entry with its chain and step number and what it does, whom it \"would Page\" — the On-call with its Team and Schedule, chosen people, a Team or everyone in the chat — normally or importantly and in which Destinations' Threads, each action of a person's Notification rule at its own moment (\"would mention @{login} by their normal Notification rule …\", \"would call @{login} through {gateway} by their important Notification rule\") except the first Mention of the rule of a person a Page names, due at the moment of that Page, which is the Page's own Mention and has no line of its own, as C-42 scenario 5 writes it, a call step's \"would call @{login} through {gateway}\", \"would send escalation_webhook to {Destination}\", and at the end \"the chains have run out: Unclaimed\"; playing makes no request but the operation's own (`chain-play.test.ts`, `chain-play-timeline.test.tsx`, `destination-chain-play.test.tsx`, `destination-chain-play.spec.ts`)."
  - "[C-42.FR-8, C-42.AC-7] A step the play skips shows \"skipped\" and its reason — only during Working hours, Severity level, a gap in the Schedule, a gateway or contact gone, a Viewer or disabled person (\"skipped: @olga is a Viewer\") — and every code of `ChainPlayReason` has its words in English and Russian; a step all of whose people are skipped, which the answer gives only as the skips of its people, says \"skipped: nobody it names may be Paged\" before them; a person a Page would not reach ends the Page's line with \"Page not delivered\" and the reason, as C-42 scenario 5 writes it (\"would Page @petr importantly in the Threads of infra-critical: Page not delivered, @petr has no linked Mattermost account\"), and a later Mention of their rule that would not reach them is followed by a line of its own (\"Page not delivered: @petr has no linked Mattermost account\"); played from a chosen Saturday 03:00 a step limited to Working hours and a Schedule with a gap show them; passes after the first of a repeating chain are folded into one line with their count (\"repeats: 2 more passes after the first, folded into this line\"), and a chain that repeats without end says so and ends at the step limit of a run (`chain-play.test.ts`, `chain-play-timeline.test.tsx`, `destination-chain-play.spec.ts`)."
  - "[C-42.FR-9] The page calls the computation \"Play\" and never a run of a chain: it says that nothing is sent to anyone and nothing is recorded, that the moments are computed and the clock does not move, and that it reads the chains, Schedules, Notification rules, Account links and contacts as they are now; the timeline is shown only on the page and posts nothing in any Test message's Thread; in a real browser the fake Mattermost server and the fake gateway receive nothing while the timeline is played, and the development clock's offset stays (`destination-test-panel.test.tsx`, `destination-chain-play.test.tsx`, `destination-chain-play.spec.ts`)."
  - "[C-42.FR-11, C-42.AC-9] At 360 CSS pixels wide the timeline is a list, entries one under the other, with no horizontal scrolling of the page, in English and in Russian, and the controls — source, Severity level, \"Start from\", \"All chains\", \"Play\" — are reachable; every new text exists in English and Russian with Russian plurals, and a missing key fails `make ci` (`phone-width.spec.ts`, `destination-chain-play.spec.ts`, the missing-key check of `make ci`)."
  - "[C-42.FR-7] The section is absent for a User without `destinations:test`; a `403` or `422` of the operation shows its problem at the form and keeps the last timeline — more than 50 chains, a chain chosen from two Routes, a chain changed since the offers were read (which reads them again) — (`destination-test-panel.test.tsx`, `destination-chain-play.test.tsx`, `chain-play.test.ts`, `destination-chain-play.spec.ts`)."
verify: "make ci e2e-web"
operator_attention: false
issue: 845
---

# S-238. The Escalation chains timeline of the Destination page with the chains offered, the start and "Play" (FE)

## Scope

**IN**

- The part "Escalation chains" of the Test panel: the source and Severity level, the offered chains, "All chains",
  "Start
  from", "Play" and the timeline with its words, skips, undelivered Pages, folded repeats and Unclaimed (C-42.FR-7,
  FR-8, FR-9, FR-11, UI).

**OUT**

- The step-by-step test: S-237. The API: S-235, S-236. The documentation and its link: S-239.
- Any Play from the Escalation chain page or the Route form: C-42 offers the accelerated run on the Destination page
  only.

## Contracts

- **API used**: `listDestinationChainPlayOffers` and `createDestinationChainPlay` of the generated client;
  `listAlertGroups` of the source picker as S-048 and S-237 use it. The page never starts anything but these two reads
  and computations. As S-235 and S-236 delivered them: the offers take the source flattened into `source_kind` and
  `source_alert_group_id` and the `severity_level`, answer `ChainPlayOffers` (`severity_level`, the request's or the
  source's, and `items` of `ChainPlayOffer` with `chain`, `origin` `{kind, id, name}` — the Route or the Team — and
  `destinations`), and refuse an Alert Group no longer offered with `422` `unknown_id` at
  `/query/source_alert_group_id`; a play takes `plays` `{chain_id, route_id | team_id}` by the origin of each offer, or
  leaves them out to play every offer ("All chains", so that a chain offered from two Routes is played once), and
  `start` left out for "Now"; it answers `ChainPlay` (`start`, `moments` of `{offset_seconds, at, entries}`,
  `unclaimed_at`, `repeats_without_end`) with `ChainPlayEntry`s whose `target`, `person`, `gateway` and
  `destinations` are structured, so that the page writes them in either language, and whose `reason` is a
  `ChainPlayReason` (the skip codes of `EscalationSkipReason` and `no_root_message`, `no_account_link`,
  `not_delivered`); it refuses more than 50 chains with `422` `too_long` at `/plays`, a chain chosen twice with
  `duplicate`, and a chain or origin that changed with `unknown_id` at `/plays/{i}/…`. A `page` entry names only the
  people whose rules Mention them at once, so the page writes, as C-42 scenario 5 does, one line for the Page: the
  first `rule_action` `mention` of a person it names at the same moment, chain and step is the Page's own Mention and
  gets no line. A `not_reached` following that Mention ends the Page's line, even if a call for another person
  separated the Mention from the Page ("…: Page not
  delivered, @petr has no linked Mattermost account"); a later Mention and its `not_reached` have lines of their own. A
  step all of whose people are skipped has only the skips of its people.
- **Components**: `destination-chain-play.tsx` — the part: the Severity level of its own beside the source chosen above
  (the one the Test and Preview tabs and the step-by-step test share), the offers as rows with a check each, "All
  chains" (checked when every offer is, then the plays are left out), "Start from" ("Now" or "A date and time" in a
  `datetime-local` field, refused at the form when that time does not exist in the person's time zone) and "Play"; a
  refusal shows its problem at the form and keeps the last timeline, a chain changed since the offers were read reads
  them again. Play waits for a successful read, including after a failed refresh. For an Alert Group the play sends
  the Severity level resolved for the offers, so that a later change to the group cannot change the level played.
  A refusal belongs to its source and Severity level, even when the selection changes before the response arrives;
  an Alert Group no longer offered sends the selector back to the example; a refused read of the offers is shown and
  announced by a live region (a status, since the selector's alert announces an Alert Group no longer offered).
  `chain-play-timeline.tsx` — what it was played from and the number of moments, then the moments as a list, each "+N
  min" with its time in the person's time zone and its lines, "Page not delivered" in the colour of errors, also at the
  end of a Page's line, the Unclaimed moment placed by its time and the note of a chain that repeats without end.
  `web/src/lib/chain-play.ts` — the formatting of "+N min" ("+1 h 5 min" past an hour), the words of every kind of
  entry and of every reason in both languages, a Page's line with its own Mention and the people it would not reach
  folded in, the line that a step Pages nobody before the skips of its people, the Start conversion from the person's
  time zone (C-09.FR-17) with `fromLocalInput` of the Schedule pages, and the problems of a refused play. The
  explanation of what playing is stands under the heading in `destination-test-panel.tsx`, which mounts the part after
  the step-by-step test; `test-source-picker.tsx`'s `SeverityLevelPicker` takes a `hint`, which says here that it is the
  level of the Alert Group the chains would run on.
- **Permissions**: `destinations:test`, which only Admins have; absent without it. The link to the Escalation chains of
  "No Escalation chain Pages in this Destination." is shown with `escalation-chains:write`.
- **Texts** (EN / RU; a missing key fails CI): "Escalation chains" / «Цепочки эскалации»; "All chains" / «Все цепочки»;
  "Start from" / «Начиная с»; "Now" / «Сейчас»; "A date and time" / «Дата и время»; "Play" / «Проиграть»; "+{N} min" /
  «+{N} мин», "+{H} h {M} min" / «+{H} ч {M} мин»; "would Page" / «вызвал бы»; "would mention" / «упомянул бы»; "would
  call" / «позвонил бы»; "skipped" / «пропущен»; "Page not delivered" / «Призыв не доставлен»; "would send" / «отправил
  бы»; "the chains have run out: Unclaimed" / «цепочки закончились: не взята в работу»; "No Escalation chain Pages in
  this Destination." / «Ни одна цепочка эскалации не вызывает в этом месте доставки.»; the explanation of what playing
  is and is not; the words of every `ChainPlayReason`; the Russian plurals of the number of moments and of the folded
  passes («3 момента», «ещё 5 проходов»). "Page not delivered" is «Призыв не доставлен» and "Unclaimed" «не взята в
  работу», as the pages of Escalation chains and the Alert Group list already say them.
- **Fixtures**: `web/src/test/fixtures/chain-play.ts` — builders of offers and timelines, with S-237's builders.

## Steps

1. Write `web/src/lib/chain-play.ts`. Check: `chain-play.test.ts` (the moments, the reasons' words, the Start
   conversion, folded repeats).
2. Write the timeline. Check: `chain-play-timeline.test.tsx` (each kind, skipped, not delivered, Unclaimed, the
   repeating chain).
3. Write the part and mount it in the panel with the texts. Check: `destination-chain-play.test.tsx` (the offers, "All
   chains", the errors keeping the last timeline), `destination-test-panel.test.tsx`; `make ci` (missing keys).
4. Write `destination-chain-play.spec.ts` and extend `phone-width.spec.ts`. Check: the Verification below.

## Verification

Playwright against `make dev`, in English and then Russian, with the setup of S-169 and S-236: the Route
"Infrastructure" naming `devops`, the Team payments naming `payments` with Working hours Monday to Friday, the
Destination "infra-critical", ivan On-call with a confirmed contact at the fake gateway, petr without a Mattermost
Account link. `muster dev` seeds none of it, so `destination-chain-play.spec.ts` makes it through the API as S-236's
live check does: the Route "Infrastructure" naming infra-critical and infra-notice, with "devops" (Page the On-call of
Main normally, wait 10 minutes, Page them importantly, wait 15 minutes) and "quiet" (below critical); the Teams devops
and payments, payments with its Working hours in Berlin, naming infra-critical and "payments" (Page the On-call of
Weekdays only during Working hours, wait 10 minutes, Page petr importantly); the people are `s238-ivan` and
`s238-petr` — not ivan and petr, whom the On-call specs make with their own Account links and rules — so the page writes
"@s238-ivan"; ivan is linked to the fake Mattermost's ivan, confirms a contact at the demo gateway "Example Gateway",
which stands for the scenario's "Phone gateway", and has the important rule "call at once"; petr has rules of his own
(a Mention, and important a Mention, a wait of 5 minutes and a Mention again), so that the Organization's, which other
specs change, do not move the timeline. The Destination no chain Pages in is `s238-no-chains`, the Responder
`s238-responder`. `phone-width.spec.ts` plays a chain of its own, which Pages everyone in the chat and repeats twice,
on the Route and Destination `s238-phone`, so that it needs no person, Schedule or Account link.

1. Sign in as the Admin, open Destinations → infra-critical → "Test" → "Escalation chains", choose "Example" and
   "critical". Expect "devops · Route Infrastructure" and "payments · Team payments" offered, with "Pages in the Threads
   of infra-critical and infra-notice" and "Pages in the Threads of infra-critical".
2. Choose "All chains", "Start from" a Saturday at 03:00, press "Play". Expect the request without `plays`, "Played:
   Example · Severity level: critical · Start: Sat, …, 03:00 · 3 moments" and the timeline, one line for each Page as
   C-42 scenario 5 writes it: "+0 min" with "devops · Step 1 · would Page @s238-ivan (On-call of devops, Main) normally
   in the Threads of infra-critical and infra-notice" and "payments · Step 1 · skipped: only during Working hours";
   "+10 min" with "devops · Step 3 · would call @s238-ivan through Example Gateway by their important Notification
   rule" and "payments · Step 3 · would Page @s238-petr importantly in the Threads of infra-critical: Page not
   delivered, @s238-petr has no linked Mattermost account"; "+15 min" with petr's second Mention, "payments · Step 3 ·
   would mention @s238-petr by their important Notification rule in the Threads of infra-critical", and "payments ·
   Step 3 · Page not delivered: @s238-petr has no linked Mattermost account"; "+25 min" with "the chains have run out:
   Unclaimed". The spec compares the answer with `createDestinationChainPlay` called with the same body through
   the API, as `curl -s -X POST "${A[@]}" $API/destinations/$D/chain-plays …` would.
3. Limit Main to the weekdays, which leaves the Saturday without its member: expect "devops · Step 1 · skipped: a gap
   in the Schedule" (and Step 3 at "+10 min"); the spec restores Main. Set "Start from" to "Now": the request has no
   `start`, and the timeline starts at the business clock's now, within a minute.
4. While the timeline is played, the fake Mattermost server's posts, the fake bridge's `/notifications` and the
   development clock's `offset_seconds` (`/_dev/clock`, whose `now` moves with the real time) are the same before and
   after.
5. Start a step-by-step run in the same panel and play the chains: expect the run's Test message to get no new Thread
   reply. Pick "Warning" as the Severity level: expect only the chains whose condition a warning meets offered —
   "quiet" beside devops and payments.
6. Open a Destination no chain Pages in: expect "No Escalation chain Pages in this Destination." and the link for an
   Admin, which opens the Escalation chains. Sign in as a Responder: expect no "Escalation chains" part. With a second
   Route `s238-search` naming infra-critical and devops, devops is offered from each Route: "All chains" plays it once,
   and devops checked from both is refused with "A chain is chosen twice, from two Routes: …" at the form, the timeline
   kept; a `403` of the operation, answered by the spec's route, shows "You do not have permission to do this." and
   keeps it too; another Severity level clears the problem and keeps the timeline; a `500` of the offers' read,
   answered by the spec's route, shows "Something went wrong. Try again." in the list and in a live region (`status`),
   with "Play" disabled.
7. At 360 px: the timeline is a list, no horizontal scrolling, the controls reachable by touch. Switch to Russian: the
   Russian texts and plurals («3 момента», «ещё 2 прохода»).

## Open questions

None.

## Notes

- Suggested commit: `feat(web): add the escalation chains timeline to the destination test`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases.
- The word "Play" is chosen on purpose: a run is a run of a chain in the database, and this computes only (C-42.FR-9);
  "accelerated run" stays a description in the documentation and is no term of the glossary.
- The design pass of the UI belongs to the later layers (journal D315); this part uses the existing components.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-42.FR-7 | partial | the part, the form and the offers in the browser; the offers' selection is S-236 |
| C-42.FR-8 | partial | the timeline in the browser; its computation is S-235, S-236 |
| C-42.FR-9 | partial | the page's words and the no-effects check in the browser; the guarantee is S-235, S-236 |
| C-42.FR-11 | partial | the chains' part at 360 px and in Russian; the step-by-step part is S-237 |
| C-42.AC-6 | partial | the timeline of the three-step chain in the browser; the API's is S-235, S-236 |
| C-42.AC-7 | partial | the skips from the Saturday 03:00 in the browser; the API's is S-235 |
| C-42.AC-9 | partial | the timeline at 360 px; the step-by-step part is S-237 |
