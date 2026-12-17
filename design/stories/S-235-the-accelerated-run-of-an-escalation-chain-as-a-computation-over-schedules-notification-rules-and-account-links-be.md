---
id: S-235
title: The accelerated run of an Escalation chain as a computation over Schedules, Notification rules and Account links (BE)
capability: C-42
kind: be
layer: L2
depends_on: [S-169, S-155, S-157, S-156, S-131, S-152, S-154, S-047, S-164]
covers: [C-42.FR-8, C-42.FR-9, C-42.FR-10, C-42.AC-6, C-42.AC-7, C-42.AC-8]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/escalation/play.go
  - internal/escalation/play_test.go
  - internal/escalation/play_integration_test.go
  - internal/escalation/engine.go
  - internal/escalation/pages.go
  - internal/escalation/calls.go
  - internal/escalation/webhook.go
  - internal/escalation/query.sql
  - internal/notificationrules/runs.go
  - internal/notificationrules/runs_test.go
  - internal/delivery/where.go
  - internal/delivery/delivery.go
  - internal/bridge/envelope.go
  - internal/bridge/envelope_test.go
  - internal/delivery/query.sql
  - internal/delivery/pages_test.go
  - internal/groups/pages.go
  - internal/groups/pages_test.go
  - internal/destinations/chainplay.go
  - internal/destinations/chainplay_test.go
  - internal/destinations/destinations.go
  - internal/destinations/query.sql
  - internal/api/destinations.go
  - internal/api/destinations_test.go
  - internal/api/server.go
  - internal/runtime/runtime.go
  - internal/runtime/runtime_test.go
  - test/e2e/destination_chain_play_test.go
acceptance:
  - "[C-42.FR-8, C-42.AC-6] `createDestinationChainPlay` (`POST /destinations/{id}/chain-plays`) with one chain of three steps — Page the On-call normally, wait 10 minutes, Page them importantly — and the important rule of a Mention, a wait of 5 minutes and a call, answers a timeline with moments \"+0 min\" (the step 1 Page and its normal rule's Mention), \"+10 min\" (step 3's Page and the Mention of the important rule) and \"+15 min\" (the call, \"would call @{login} through {gateway}\" without the contact), the Page of each step naming the On-call of the Schedule at that moment from its Result, normally or importantly, and the Destinations of the chain whose Threads it would Page in, every Destination named and not only this one (`play_test.go`, `play_integration_test.go`, `test/e2e/destination_chain_play_test.go`)."
  - "[C-42.FR-9, C-42.AC-6] Playing is only a computation: it runs in a read-only transaction, writes no row of an `escalation_runs`, `escalation_run_steps`, `notification_rule_runs`, `pages`, `gateway_calls` or `timers`, sends nothing through a messenger, an outgoing webhook or a Notification gateway, records no `page_not_delivered` or `escalation_step_skipped`, makes no Assignee, counts in no metric and logs no Page; with the fake gateway running, it receives nothing, and the business clock and the development clock read the same before and after — `/_dev/clock` is not used and the real clock is not read for the moments, which are the chosen start plus the waits on the business clock (`play_integration_test.go`, `test/e2e/destination_chain_play_test.go`)."
  - "[C-42.FR-8] Each action of each person's Notification rule is shown with its own waits (C-31.FR-3) — the Mention, the wait, the call — for the rule the person has at the moment, whether the Organization's, one of \"Call\" and \"Don't call\" or a custom one, and a person a Page would not reach is shown with the reason of C-32.FR-10 and FR-11 — no Account link in the Identity space of the Destination's Connection, no Root message, a gateway or contact gone; an outgoing webhook step shows as \"would send `escalation_webhook` to {Destination}\" (`play_test.go`, `test/e2e/destination_chain_play_test.go`)."
  - "[C-42.FR-8, C-42.AC-7] Played from a chosen Saturday 03:00 of the Team's time zone, a step limited to Working hours is shown skipped with its reason, a Schedule with a gap at that moment shows the skip of a gap, a step whose gateway or contact is gone, and one whose person became a Viewer or was disabled, each shows its reason as C-32.FR-14 words it; a step that Pages the whole Team or everyone in the chat is shown as such and names nobody (`play_test.go`, `test/e2e/destination_chain_play_test.go`)."
  - "[C-42.FR-8] Repeats are made as C-32.FR-15 makes them, up to the 4,020 steps a run makes, the passes after the first folded in the timeline as one entry with the count of passes; at the end the timeline shows the moment the Alert Group would become Unclaimed (C-32.FR-7) — after the last chain ran out and the last step's waits — and says, with `repeats_without_end`, that a chain repeats until the step limit ends it, the Unclaimed moment then being when it reaches the limit, where the running engine runs it out (`play_test.go`)."
  - "[C-42.FR-8, C-42.FR-9] The decisions of a step — whether it is skipped and why, the people it names, how repeats count and which Page importance it has — are made by the same functions the running engine calls (`internal/escalation/engine.go`, `pages.go`, `calls.go`, `webhook.go`, the rules' walk in `internal/notificationrules/runs.go`, where delivery's `PageTargets` and groups' outcome of a Page send a Page), extracted so that a change of the engine changes the play, never by a copy; the engine's behaviour and its tests are unchanged (`engine_test.go`, `play_test.go`)."
  - "[C-42.FR-10, C-42.AC-8] The operation needs `destinations:test`: a Responder and a Viewer get `403`, without authentication `401`; a chain that does not exist or does not name the Route or the Team given is `422` `unknown_id`; a start in the past or the future is accepted and a start that is not a time is `400`; playing is not recorded in the Audit log (`destinations_test.go`, `test/e2e/destination_chain_play_test.go`)."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 842
---

# S-235. The accelerated run of an Escalation chain as a computation over Schedules, Notification rules and Account links (BE)

## Scope

**IN**

- The computation: the timeline of one Escalation chain, played from a start on the business clock as if nobody
  acknowledged, with the Schedules' Results at each moment, the Notification rules of each person, the skips, the people
  not reached, the repeats and the moment of Unclaimed (C-42.FR-8).
- `createDestinationChainPlay` for chains named in the request, which proves the computation live; the guarantee that it
  writes, sends and counts nothing (C-42.FR-9).

**OUT**

- The chains the Destination would play on an Alert Group — "Escalation chains" listing from the Routes and the Teams,
  the Severity condition, "All chains" and the one timeline of overlapping chains: S-236.
- The page: S-238. The documentation: S-239.
- The step-by-step test: S-231 to S-234; the two features share a page and nothing else.

## Contracts

- **Spec** (`api/openapi.yaml`, changed first, then generated): `createDestinationChainPlay`
  (`POST /destinations/{destination_id}/chain-plays`, tag Destinations, `x-permission: destinations:test`,
  `x-listener: app`; the request `DestinationChainPlayRequest` has the source and Severity level as the test's
  `TestSource` and `severity_level`, `plays` — 1 to 50 `ChainPlayChoice`s `{chain_id, route_id | team_id}`, the Route
  or the Team whose naming of the chain makes it run — and `start`, a date-time, default the business clock's now) →
  `200` `ChainPlay` (nothing is created): `start`, `moments` — each `{offset_seconds, at, entries}` —, `unclaimed_at`
  (when the last chain played ran out, the step limit included; null only when no chain is played) and
  `repeats_without_end` (a chain repeats until the step limit of a run ends it). The schema `ChainPlayEntry` has `kind`
  (`ChainPlayEntryKind`: `page`, `rule_action`, `call`, `skipped`, `not_reached`, `webhook`, `repeats`), `chain`
  (`EntityRef`), `step`, `importance`, `target` (`ChainPlayTarget`: `kind` `on_call`, `people`, `team` or `everyone`,
  with the `schedule`, the `people` as `UserRef`s, the `team` or the word for `everyone`, so that the page writes the
  names in its language), `destinations` (`ChainPlayDestination`s: every Destination whose Threads the Page would be
  made in, by name), `person` (`UserRef`), `action` (`mention` or `call`, for the actions of a person's rule),
  `gateway` (`EntityRef`), `reason` (`ChainPlayReason`: the skip codes of `EscalationSkipReason` and the codes of a Page
  by Mention not delivered, `no_root_message`, `no_account_link`, `not_delivered`), `count` (a folded repeat); every
  field is present, null where the kind has none. A play without a Route or a Team is `422` `required` at its
  `route_id`, with both `unsupported` at its `team_id`; a chain named twice from one origin, or from two Routes, is
  `duplicate`; one chain from the Route and a Team is played once with both as its sources (P-70). `api/README.md`
  says that nothing is stored.
- **Package `escalation`** (flat; `org_id` in every query): `play.go` has `(*Player).Play(ctx, PlayInput) (Play,
  error)` — the chain and its steps as they are, as a run takes them (`SnapshotSteps`), the owning Team's Working hours
  else the Organization's, the people and Schedules as they are now —, run in a transaction of the main pool made
  read-only and REPEATABLE READ by its first statement (`SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY`,
  so a write fails it and every read, the chain read by `withSteps` and its steps read by `SnapshotSteps` included,
  sees one snapshot) and rolled back, with no clock read: the moments are the start plus the waits. The sources of a
  chain that several plays name are ordered as `ListChainSources` orders those of a run — the Route's, then the
  Teams' by id —, whatever order the plays name them in, so that `teamOf` takes the Team the engine takes. The rule
  of each person for an importance and the gateway of each call are read once per play, since the snapshot does not
  change. The decisions are extracted as functions of plain values that both
  the running engine and `Play` call: `stepSkip` (Severity condition, Working hours, a gap of the Schedule — was
  `walk.skipReason`), `pageable` (the people of a step — was in `walk.people`), `repeatTo` (repeat counting) in
  `engine.go`; `destinationSkip` in `webhook.go`; `teamOf` (whom a step "Page the whole Team" Pages) in `pages.go`;
  `gatewaySkip` and `contactSkip` in `calls.go`. `steps.go` has no decision to give up. The importance selects the
  person's rule (`EffectiveAt`). `query.sql` gains `GetPlayRouteID`, the Route of the source by `public_id`.
- **Schedules**: the On-call of a Schedule at a moment from its Result is `OnCallAtIn(ctx, db, scheduleID, t)`, which
  S-131 added and the running engine already calls; a gap at `t` returns a segment without a person (`schedule_gap`).
  No new file.
- **Notification rules** (`internal/notificationrules/runs.go`): `(*Runs).EffectiveAt(ctx, db, userID, importance)`
  returns the actions of the rule a person has — Organization's, `call`, `no_call`, `custom` — for an importance, read
  through the play's transaction by the same `effectiveIn` a run starts from, without starting a run; and
  `Plan(actions, start)` the moments the actions would come due on time, by the same `walk` that `Start` and `Advance`
  take, with the `again` of a later Mention. A call action's availability is decided as a run decides it, by the
  gateway's target (`gatewaySkip`, `contactSkip`), not by the rule's read.
- **Where Pages go** (`internal/delivery/where.go`, `internal/groups/pages.go`): `(*delivery.Service).PlayTargets` is
  `PageTargets` for an Alert Group that does not exist — the Destinations the Route's and the Teams' entries reach at
  the Severity level (`routing.Reach`), the Teams' only where the Route delivers to the Teams, read as `PageTargets`
  reads it (`GetRouteDelivery`), each taken to have its Root message where it has Root messages at all, then
  `PageTargets`' own choice by the sources, types that reply, what the Connection can mention, Broken and Account
  links (one function, `targetsOf`, for both); `query.sql` gains `ListPlayRoots`. `groups.MentionOutcome` is the
  outcome of a person of a new Page (`outcomeOf`), which says why a Page would not reach them. For each Page
  through a Bridge, apply the same Mention line limit and marker selection as the adapter using the stored
  Connection info. A person omitted from all replies is not reached (C-32.FR-10). A later Mention of just
  that person has its own limit.
- **Destinations** (`internal/destinations/chainplay.go`): `PlaySource` resolves the Destination, the source and the
  Severity level as `Test` does, and the Route a Team's chain falls back to — the source's Route, the Alert Group's,
  or for the example the first Route by name that names the Destination, as a test run takes its Route. Read
  only the Route and Severity level of an Alert Group. Neither source renders Link rules or counts a template
  render or error (C-42.FR-9). The handler
  then calls `(*escalation.Player).Play`, which checks the chains and their origins, and maps the timeline:
  `destinations` cannot import `escalation`, which imports `gateways`, whose tests import `connections`, which imports
  `destinations` (an import cycle in the tests). A play without a start starts at the business clock's now, read by
  `escalation`.
- **Clocks**: the moments are the chosen start plus the waits, computed on the business clock's value; no timer, run or
  row exists, and neither clock moves (C-42.FR-9). The real clock is not read for them.
- **Terminology**: "accelerated run" is a description, never a term of the glossary and never a run of a chain: the UI
  calls it "Play" (C-42.FR-9).

## Steps

1. Extract the decisions of a step from `engine.go`, `pages.go`, `calls.go` and `webhook.go` into shared functions.
   Check: `engine_test.go` unchanged and green; `make lint-arch`.
2. Write `EffectiveAt` and `Plan` (`OnCallAtIn` exists), `PlayTargets` and `MentionOutcome`. Check: `runs_test.go`
   (`TestPlan`, `TestEffectiveAt`), `pages_test.go` of delivery (`TestPlayTargets`,
   `TestPlayTargetsAsPageTargets`) and of groups (`TestMentionOutcome`). Check a Bridge that omits the last
   person for length, a later solo Mention and another Destination that reaches them.
3. Write `play.go`. Check: `play_test.go` (the three-step chain of AC-6, skips, not reached, a Page only with the
   Mentions due at once, repeats folded, the 4,020 limit, Unclaimed, the same decisions as the engine with its Pages,
   rule runs and gateways wired), `play_integration_test.go` (read-only, no rows, no timers, the same clock).
4. Add the spec, the service, the handler and the wiring. Check: `make generate-check`, `make lint`,
   `destinations_test.go`.
5. Write `test/e2e/destination_chain_play_test.go`. Check: the Verification below.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; FBR=127.0.0.1:18094/_fake; CLK=localhost:8082/_dev/clock
# A: the Admin's header array; the setup of S-169 and S-157: the Route "Infrastructure" naming the chain "devops" (Page the On-call of
# "Main" normally, wait 10 minutes, Page them importantly), ivan On-call, linked to the fake Mattermost, a confirmed contact at the
# fake gateway, an important rule of a Mention, a wait of 5 minutes and a call; the Team "payments" with Working hours Monday to Friday
D=$(curl -s "${A[@]}" $API/destinations | jq -r '.items[] | select(.name=="infra-critical") | .id')
BEFORE=$(curl -s $CLK | jq -r .now); RUNS=$(psql "$MUSTER_DB" -Atc "select (select count(*) from escalation_runs), (select count(*) from pages), (select count(*) from timers)")
# C-42.AC-6: the timeline
curl -s -X POST "${A[@]}" $API/destinations/$D/chain-plays -d '{"source":{"kind":"example"},"severity_level":"critical","plays":[{"chain_id":"'$CHAIN'","route_id":"'$ROUTE'"}]}' \
  | jq -r '.moments[] | "+\(.offset_seconds/60) min · " + ([.entries[] | .kind + " " + ((.target | select(.) | .kind + " " + (.schedule.name // "") + " " + ([.people[].login] | join(","))) // .person.login // "") + " " + (.gateway.name // "")] | join("; "))'
# +0 min · page on_call Main ivan ; rule_action ivan
# +10 min · page on_call Main ivan ; rule_action ivan
# +15 min · call ivan Example Gateway
# nothing was written, sent or moved
test "$(psql "$MUSTER_DB" -Atc "select (select count(*) from escalation_runs), (select count(*) from pages), (select count(*) from timers)")" = "$RUNS" && echo same
curl -s $FBR/notifications | jq length          # 0: the fake gateway received nothing
test "$BEFORE" = "$(curl -s $CLK | jq -r .now)" && echo clock-unmoved
curl -s localhost:8082/metrics | grep -E '^muster_pages_total' | md5sum      # unchanged
# C-42.AC-7: from a Saturday 03:00 of the Team's zone
curl -s -X POST "${A[@]}" $API/destinations/$D/chain-plays -d '{"source":{"kind":"example"},"severity_level":"warning","start":"2026-11-28T03:00:00+01:00","plays":[{"chain_id":"'$PAYCHAIN'","team_id":"'$PAYTEAM'"}]}' \
  | jq -c '[.moments[].entries[] | select(.kind=="skipped") | .reason]'
# ["outside_working_hours","schedule_gap", …]
# a person a Page would not reach, and a webhook step
curl -s -X POST "${A[@]}" $API/destinations/$D/chain-plays -d "$PLAY_PETR" | jq -c '[.moments[].entries[] | select(.kind=="not_reached") | [.person.login,.reason]]'   # [["petr","no_account_link"], …]
# repeats and Unclaimed
curl -s -X POST "${A[@]}" $API/destinations/$D/chain-plays -d "$PLAY_REPEATING" | jq -c '{u: .unclaimed_at, r: .repeats_without_end}'
# C-42.FR-10
curl -s -o /dev/null -w '%{http_code}\n' -X POST "${V[@]}" $API/destinations/$D/chain-plays -d "$PLAY"        # 403
curl -s "${A[@]}" "$API/audit-log?limit=5" | jq -c '[.items[].action] | index("destination.tested")'          # null: playing is not recorded
make lint-arch
```

`muster dev` seeds no Route, Team, Schedule, chain or Destination: the live check creates them through the API —
the Route "Infrastructure" naming `infra-critical` and `infra-notice` and the chain "devops" of the Team devops
(ivan On-call of its "Main", linked to the fake Mattermost, a confirmed contact at the demo gateway "Example Gateway"
and the custom important rule of a Mention, a wait of 5 minutes and a call), and the Team payments (own Working hours
Monday to Friday 09:00 to 18:00, Europe/Berlin) naming `payments-critical` and the chain "payments", whose Schedule
"Weekdays" has a gap at weekends.

`test/e2e/destination_chain_play_test.go` repeats these through the generated client.

## Open questions

- **The shape of the request and of the timeline (settled).** The PRD names the operation, what it takes and what the
  timeline shows, not the schema; this story names `plays`, `ChainPlay` and `ChainPlayEntry` as above, with the origin
  of each chain — the Route or the Team that names it — in the request because the Destinations of a Page depend on it
  (C-32.FR-8); the server could not find the origin from the chain alone, since a chain may be named by several Routes
  and Teams. Settled by the maintainer (journal D764): the shape is accepted.
- **Which gaps and reasons (settled).** C-32.FR-14 names the skip reasons in words; this story reuses their codes. A
  skip that has no code in the spec today would be added to `ChainPlayEntry.reason` as a new value. Settled by the
  maintainer (journal D764): the reuse of the skip codes is accepted.

## Notes

- Suggested commit: `feat(escalation): add the accelerated run of an escalation chain as a computation without effects`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. No migration.
- The extraction of the decisions is the load-bearing part: copying them would let the play drift from the engine, which
  is why a changed engine test is a defect of this story (acceptance statement 6), the way S-215 exports the adapters'
  payload builders.
- The moments are on the business clock but the play never advances it: under `muster dev` the development clock moves
  the business clock only by its own endpoint, which the play does not call (C-42.FR-9).
- A chain that Pages only through a gateway, or only in other Destinations, is not offered by S-236, but may be played
  here when named explicitly, since the request names the chain and its origin; the Destination only chooses the
  source's Routes and the layout of the answer.
- Every firing of a play is on time, so the hold of a late firing (`walk.holdFor`, C-32.FR-15 revised #594) never
  applies; the time of each step depends only on the waits and the repeats, never on whether a step was skipped, so
  the passes of a repeat after its first are walked for their time and their count toward the 4,020 steps without
  deciding their steps, which the timeline folds anyway — a play decides at most the 20 steps of the first pass.
- The step limit: where the running engine reaches `escalation.MaxStepsPerRun` it runs the chain out and the Alert
  Group becomes Unclaimed, so the play does the same — `unclaimed_at` is that moment and `repeats_without_end` says
  that the limit ended the chain; the contract's "null with `repeats_without_end`" would say an Unclaimed state the
  engine never has. `unclaimed_at` is null only when no chain is played, which S-236's offers may make.
- The actions of the people's rules may come after `unclaimed_at`, as in a run: a rule run stops with an
  acknowledgement, not when its chain runs out (C-31.FR-3).
- Several plays are one timeline already, ordered by moment and then by chain name, and the plays of one chain are one
  run of all their origins (P-70), since the request is a list; S-236 adds the offers, `plays` left out for all of
  them, and the e2e of overlapping chains.
- The Destinations of a Page: a play has no Alert Group and no Root message, so the Destinations that the origin's
  entries reach at the Severity level stand for those with the Root message, an outgoing webhook in the events mode
  excepted (it has none); a Destination that is Broken now withholds the reply (`not_delivered`). A Team's chain falls
  back to the source's Route, for the example the first Route by name naming the Destination, as a test run takes it.
- The Teams' Destinations count, in a play as in a run, only where the Route delivers to the Teams: `PlayTargets`
  reads "Also to the Teams from the label" of the Route (`GetRouteDelivery`, by `org_id`) as `PageTargets` reads the
  Alert Group's Route, so a Team's chain played on a Route without it Pages in the Route's Destinations, as a run does
  whose Route lost the setting after it started; with no Route at all (the example source when no Route names the
  Destination) the Team's Destinations count. The engine starts a Team's chain only on a Route that delivers to the
  Teams and runs their chains (`ListChainSources`); a play plays what the request names, and S-236 offers only the
  chains that would run.
- The Page of a step is the engine's: `Pages.makeStep` makes the Page of a `page_on_call` or `page_people` step only
  of the Mentions that the people's rules make at once (`Started.Mentioned`), naming only them, and none when no rule
  Mentions anyone then — a rule that begins with a wait, or of only calls; a later Mention is a Page of its own when
  the rule run's timer fires (`FireRule`). The play shows the `page` entry only then, naming those people, and every
  Mention and call as an action of the rule at its own moment (`TestPlayPageOnlyWithMentionsAtOnce`,
  `TestPlayDecidesAsTheEngine`, which runs the engine with its Pages, the real rule runs of `notificationrules.Runs`
  over an in-memory database of the rules, gateways and targets wired, every timer on time, against the play of the
  same chains reading the same rules, entry by entry: a repeat, repeats nested, the step limit, a step for the Team
  that two Teams name, and calls included; where Pages go is compared by delivery's
  `TestPlayTargetsAsPageTargets`, `PlayTargets` against `PageTargets` on an Alert Group whose deliveries are those
  `routing.Reach` makes). The play's sources were first kept in the order of the request, which made a step for the
  Team of a chain that two Teams name Page the first Team named rather than the engine's; changed in review.
- When every person a step names is skipped — each a Viewer or disabled, or none with a confirmed contact at a call
  step's gateway — the play shows the skip of each person, not an entry of the step: the engine records the step
  skipped with the first person's reason, or `no_confirmed_contact`, and `escalation_step_skipped` of each person, and
  the page (S-238) says the step was skipped when all its people were.
- The cost of one play is bounded: a request has at most 50 plays, each chain decides at most the 20 steps of its
  first pass (the folded passes are walked for their time, without a read, at most `MaxStepsPerRun` iterations), and
  a decided step reads at most the On-call of its Schedule, the states of its people, the rule of each person, the
  gateway of each call and where a Page goes (the Destinations, their Root messages and Account links), all short
  reads by `org_id` in one read-only transaction of the main pool — at most 50 × 20 steps, each with up to the 50
  people a step names (`EscalationStepInput.user_ids`) — and only for a holder of `destinations:test`.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-42.FR-8 | partial | the timeline of the chains named in the request; the offered chains and the one timeline of overlapping chains are S-236, the page S-238 |
| C-42.FR-9 | partial | no effects, no clock movement; that playing posts nothing in the Thread of a Test message is checked with the offers in S-236 |
| C-42.AC-6 | partial | the three-step chain and the unchanged clock; the offers and "All chains" are S-236 |
| C-42.AC-7 | full | |
| C-42.FR-10 | partial | the Permission of playing and that it is not recorded; the steps' Permission and Audit log are S-231 |
| C-42.AC-8 | partial | `403` and no Audit log entry for playing; the steps' part is S-231 |
