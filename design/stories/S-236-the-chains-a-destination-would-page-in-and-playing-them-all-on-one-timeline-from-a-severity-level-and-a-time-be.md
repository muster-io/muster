---
id: S-236
title: The chains a Destination would Page in, and playing them all on one timeline from a Severity level and a time (BE)
capability: C-42
kind: be
layer: L2
depends_on: [S-235, S-231, S-111, S-121, S-154, S-162]
covers: [C-42.FR-7, C-42.FR-8, C-42.FR-9, C-42.FR-10, C-42.AC-6, C-42.AC-8, C-42.AC-10]
files_touched:
  - api/openapi.yaml
  - api/README.md
  - internal/destinations/chainplay.go
  - internal/destinations/chainplay_test.go
  - internal/escalation/play.go
  - internal/escalation/play_test.go
  - internal/escalation/play_integration_test.go
  - internal/escalation/query.sql
  - internal/api/destinations.go
  - internal/api/destinations_test.go
  - internal/api/server.go
  - test/e2e/destination_chain_play_test.go
acceptance:
  - "[C-42.FR-7] `listDestinationChainPlayOffers` (`GET /destinations/{id}/chain-play-offers`, with `source_kind`, `source_alert_group_id` and `severity_level`, the source and Severity level as the test takes them) lists the chains that would run on such an Alert Group and Page in this Destination: those that the Routes naming this Destination name and, where the source's Route delivers to the Teams and runs their chains (C-26.FR-2), those that the Teams naming this Destination name, each whose Severity condition that Severity level meets (C-32.FR-2, FR-4, FR-8); each offer names the chain, its origin — the Route or the Team — and the Destinations its Pages would reach; with Routes \"Infrastructure\" naming `devops` and payments naming `payments` it offers both, for `warning` and for `critical` as the conditions say, and offers no chain that Pages only through a gateway, only in other Destinations, or only by steps whose own Severity condition the level does not meet (`play_test.go` `TestPlayOffers`, `play_integration_test.go` `TestIntegrationPlayOffers`, `test/e2e/destination_chain_play_test.go` `TestDestinationChainPlayOffers`)."
  - "[C-42.FR-7] The offers work whether or not a step-by-step run of the Destination is going on, with the source and Severity level of their own, and the default Severity level is the source's; the offers read the Routes, the Teams and their Destinations as they are when asked and write nothing (`play_integration_test.go` `TestIntegrationPlayOffers`, `destinations_test.go` `TestDestinationChainPlayOffersAPI`)."
  - "[C-42.FR-8, C-42.AC-6] `createDestinationChainPlay` with `plays` left out plays all the offered chains from one start — read in the play's own transaction, in the one snapshot of all its reads, a chain that two Routes name once, from the source's Route where it is one of them, and more than 50 refused with `422` `too_long` at `/plays` — and shows overlapping chains on one timeline ordered by moment, each entry named with its chain; with `plays` naming one it plays only that, with its Destinations as the offer names them; the start is the business clock's now or a chosen time, so that nights, weekends and Shifts can be checked: from the Saturday 03:00 of the Team's time zone the timeline reads \"+0 min · devops · Step 1 · would Page @ivan (On-call of devops, Main) normally in the Threads of infra-critical and infra-notice\", \"+0 min · payments · Step 1 · skipped: only during Working hours\", \"+10 min · devops · Step 3 · would call @ivan through Phone gateway\", \"+10 min · payments · Step 3 · would Page @petr importantly: Page not delivered, @petr has no linked Mattermost account\" and \"+25 min · the chains have run out: Unclaimed\" (`play_test.go` `TestPlayAll`, `TestPlayAllOneRoute`, `TestPlayAllLimit`, `test/e2e/destination_chain_play_test.go` `TestDestinationChainPlayOffers`)."
  - "[C-42.FR-9, C-42.AC-10] Playing all chains writes no row, sends nothing, counts in no metric and moves neither clock, as S-235 proves for one; it posts nothing in the Thread of any Test message of a step-by-step run — with a run going on, the fake Mattermost server holds the same Thread replies before and after — and its timeline is only the answer of the operation (`play_integration_test.go` `TestIntegrationPlayOffers`, `test/e2e/destination_chain_play_test.go` `TestDestinationChainPlayOffers`)."
  - "[C-42.FR-10, C-42.AC-8] The two operations need `destinations:test`: a Responder and a Viewer get `403` on each, without authentication `401`; playing the chains, one or all, adds no Audit log entry, while each step of a run that sends adds one (`destinations_test.go` `TestDestinationChainPlayOffersAPI`, `TestDestinationChainPlaysAPI`, `test/e2e/destination_chain_play_test.go` `TestDestinationChainPlayOffers`)."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 843
---

# S-236. The chains a Destination would Page in, and playing them all on one timeline from a Severity level and a time (BE)

## Scope

**IN**

- The offers: which chains would run on an Alert Group of a source and a Severity level and Page in this Destination
  (C-42.FR-7).
- Playing all the offered chains from one start on one timeline, the choice of the start, and the proof that nothing is
  posted in any Test message's Thread (C-42.FR-8, FR-9).
- The Permission and the absence of an Audit log entry for playing (C-42.FR-10).

**OUT**

- The computation of one chain and `createDestinationChainPlay` for named chains: S-235.
- The page: S-238. The documentation: S-239.

## Contracts

- **Spec** (`api/openapi.yaml`): the new operation `listDestinationChainPlayOffers`
  (`GET /destinations/{destination_id}/chain-play-offers`, tag Destinations, `x-permission: destinations:test`,
  `x-listener: app`; `source_kind` (`alert_group` or `example`, required), `source_alert_group_id` (required for
  `alert_group`) and `severity_level` — the `TestSource` of the test, flattened into query parameters, since a GET has
  no body and an object in a query has no single serialisation; the handler builds the `TestSource` from the two and
  rejects a missing `source_alert_group_id` as the test does, its refusals at `/query/source_kind`,
  `/query/source_alert_group_id` and `/query/severity_level`) answering `ChainPlayOffers` — `severity_level`, the level
  the chains are offered for (the request's, else the source's), and `items` of `ChainPlayOffer`: `chain` (an
  `EntityRef`), `origin` (`ChainPlayOrigin`: `kind` `route` or `team`, `id`, `name`) and `destinations`
  (`ChainPlayDestination`s, by name) — complete and not paginated, by chain name, the Routes before the Teams.
  `createDestinationChainPlay` (S-235) takes `plays` optional: left out, it plays every offer, a chain offered from two
  Routes once (from the source's Route where it is one of them, else the first by name), more than 50 refused with
  `422` `too_long` at `/plays`. Descriptions say that the offers are the same ones, for the same source and Severity
  level, that the play would take. `internal/api/server.go` lists the new operation as implemented.
- **Package `escalation`** (`play.go`, `query.sql`; flat, `org_id` in every query): the selection of C-42.FR-7 is
  `(*Player).Offers(ctx, OffersInput{Destination, Level, Route})`, in the play's read-only transaction —
  `ListPlayOffers` reads the chains of the Routes that are not deleted and name this Destination through their entries
  and, where the source's Route (the play's `Route`; for the example of a Destination no Route names, any Route) is not
  deleted, delivers to the Teams and runs their chains (as `ListChainSources` takes the Teams' chains), those of the
  Teams that are not deleted and name it, each with its Severity condition; each candidate whose condition the level
  meets is resolved as a play resolves it (`resolve`) and offered when its Pages by Mention would be made in this
  Destination (`pagedIn`, over the steps whose own Severity condition the level meets, as `stepSkip` skips the others:
  the targets of a Page of the On-call or of people, and for a step for the Team or everyone in the chat those of whom
  `teamOf` says it Pages, through the play's `PlayTargets`), with every Destination of its Pages; a chain whose steps
  only call through a gateway, send to a webhook, wait or repeat, whose Pages go only to other Destinations, or whose
  only Paging steps are for another Severity level, is not offered. `Play` with `PlayInput.Destination` and no `Plays`
  plays every offer, computed in its own transaction (`playsOf`, `MaxPlays` = 50). The play's transaction is
  REPEATABLE READ as well as read-only — S-235's first statement, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ,
  READ ONLY` (first written here, moved into S-235 in its review) —, so that the offers and the chains resolved after
  them, and every Schedule, rule and Account link a long play reads, come from one snapshot, the configuration "as it
  is when it is played" (C-42.FR-9): at READ COMMITTED a chain deleted between the offers and their resolution would be
  refused as `unknown_id` at a `/plays/{i}/chain_id` the request never sent. S-235's `Play` already merges several
  plays by offset and then by chain name with the Unclaimed moment of the whole selection; nothing else of it changes.
  The selection is in
  `escalation`, not in `destinations` as first written: it decides "Pages in this Destination" by the play's own
  targets and the engine's `teamOf`, which `destinations` cannot import (the import cycle S-235 notes), and the play of
  every offer must read the offers in the play's transaction; `destinations` keeps only S-235's `PlaySource`, which
  both operations take.
- **Not touched**: the step-by-step run's tables and messages; the play never reads or writes them, which is how it can
  post nothing in a Test message's Thread (C-42.FR-9). No migration.

## Steps

1. Write the selection of offers (`ListPlayOffers`, `Offers`, `pagedIn`). Check: `play_test.go` `TestPlayOffers` (a
   Route's and a Team's chain, the source's Route, the Severity condition for `warning` and `critical`, a chain whose
   Paging steps are for `critical` only offered at `critical` and not at `warning`, a gateway-only chain, a chain of
   other Destinations and one for a Team no Destination can mention left out), `play_integration_test.go`
   `TestIntegrationPlayOffers` (the query on PostgreSQL 14 and 17), `TestIntegrationPlay` (the play's transaction is
   `repeatable read` and read-only).
2. Play every offer on one timeline (S-235's `Play` already merges several plays). Check: `play_test.go` `TestPlayAll`
   (the order, the chain names, Unclaimed after the last chain), `TestPlayAllOneRoute`, `TestPlayAllLimit`.
3. Add the spec part and the handler; make `plays` optional. Check: `make generate-check`, `make lint`,
   `destinations_test.go`.
4. Extend `test/e2e/destination_chain_play_test.go`. Check: the Verification below.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; FMM=127.0.0.1:18065/_fake
# A: the Admin's header array; V: a Viewer's. The setup of this story (C-42 scenario 5), made with the API of S-154/S-169:
#  - the Route "Infrastructure" naming `infra-critical` and `infra-notice`, with the chain "devops": step 1 Page the On-call of
#    "Main" normally, step 2 wait 10 minutes, step 3 Page the On-call of "Main" importantly, step 4 wait 15 minutes; ivan is
#    On-call, linked to the fake Mattermost, with a confirmed contact at the fake Phone gateway and the important rule "call at once";
#  - the Team "payments" (Working hours Monday to Friday 09:00 to 18:00, Europe/Berlin) naming `infra-critical`, with the chain
#    "payments": step 1 Page the Team's On-call, only during Working hours, step 2 wait 10 minutes, step 3 Page petr importantly;
#    petr has no Account link in Mattermost.
#  - beside them, so that the offers leave chains out: the Route's chain "phone" that only calls through the gateway, its
#    chain "quiet" for below_critical only, and the Route "Search" naming infra-critical for below_critical and
#    search-notice, with the chain "search" for critical only, which then Pages only in search-notice.
D=$(curl -s "${A[@]}" $API/destinations | jq -r '.items[] | select(.name=="infra-critical") | .id')
SRC='source_kind=example'
# C-42.FR-7: the offers for a critical Alert Group, and for a warning one
curl -s "${A[@]}" "$API/destinations/$D/chain-play-offers?$SRC&severity_level=critical" | jq -c '[.items[] | [.chain.name, .origin.kind, .origin.name, [.destinations[].name]]]'
# [["devops","route","Infrastructure",["infra-critical","infra-notice"]],["payments","team","payments",["infra-critical"]]]
curl -s "${A[@]}" "$API/destinations/$D/chain-play-offers?$SRC&severity_level=warning" | jq -c '[.items[].chain.name]'    # the chains whose condition a warning meets
# ["devops","payments","quiet"]
curl -s "${A[@]}" "$API/destinations/$D/chain-play-offers?$SRC" | jq -c .severity_level    # "warning", the example's
# C-42.AC-6 and the scenario of C-42: all chains from a Saturday 03:00 on one timeline
curl -s -X POST "${A[@]}" $API/destinations/$D/chain-plays -d '{"source":{"kind":"example"},"severity_level":"critical","start":"2026-11-28T03:00:00+01:00"}' \
  | jq -r '.moments[] | .offset_seconds as $o | .entries[] | "+\($o/60) min · \(.chain.name) · Step \(.step) · \(.kind) \(.importance // "") \((.target.people // []) | map(.login) | join(",")) \(.person.login // "") \(.gateway.name // "") \(.reason // "") \([.destinations[].name] | join(","))"'
# +0 min · devops · Step 1 · page normal ivan   infra-critical,infra-notice
# +0 min · devops · Step 1 · rule_action normal  ivan  infra-critical,infra-notice
# +0 min · payments · Step 1 · skipped    outside_working_hours
# +10 min · devops · Step 3 · call important  ivan Example Gateway
# +10 min · payments · Step 3 · page important petr   infra-critical
# +10 min · payments · Step 3 · rule_action important  petr  infra-critical
# +10 min · payments · Step 3 · not_reached important  petr no_account_link
# (+15 min: petr's rule Mentions him again; devops: step 4 waits 15 minutes after +10, so the chains have run out at +25)
curl -s -X POST "${A[@]}" $API/destinations/$D/chain-plays -d '{"source":{"kind":"example"},"severity_level":"critical"}' | jq -c '[.start, .unclaimed_at]'   # +25 min
# C-42.AC-10: with a run going on, playing adds no Thread reply to its Test message
RID=$(curl -s -X POST "${A[@]}" $API/destinations/$D/test-runs -d '{"source":{"kind":"example"},"severity_level":"critical"}' | jq -r .id)
N=$(curl -s $FMM/posts | jq length)
curl -s -X POST "${A[@]}" $API/destinations/$D/chain-plays -d '{"source":{"kind":"example"},"severity_level":"critical"}' > /dev/null
test "$N" = "$(curl -s $FMM/posts | jq length)" && echo no-reply-added
# C-42.AC-8
curl -s -o /dev/null -w '%{http_code}\n' "${V[@]}" "$API/destinations/$D/chain-play-offers?$SRC&severity_level=critical"       # 403
curl -s -o /dev/null -w '%{http_code}\n' -X POST "${V[@]}" $API/destinations/$D/chain-plays -d '{"source":{"kind":"example"}}'   # 403
curl -s "${A[@]}" "$API/audit-log?limit=10" | jq -c '[.items[].action | select(.=="destination.tested")] | length'       # 1: the run's first step, none for the plays
make lint-arch
```

`muster dev` seeds none of this: the live check creates it through the API as S-235's does, with the demo gateway
"Example Gateway" standing for the scenario's "Phone gateway".

`test/e2e/destination_chain_play_test.go` repeats these through the generated client (`TestDestinationChainPlayOffers`).

## Open questions

- **Listing the offers** (settled). C-42's API surface named four operations and none that lists the offered chains,
  which the UI of C-42.FR-7 needs before "Play"; this story adds `listDestinationChainPlayOffers` as a read, with the
  same Permission, and the maintainer accepted it, so C-42's API surface now names it (journal D764).

## Notes

- Suggested commit: `feat(destinations): offer the chains a destination would page in and play them together on one
  timeline`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. No migration.
- "Would run on such an Alert Group" depends on the Severity level only through the chains' Severity conditions; the
  Routes' own Minimum severity and matchers are those of the Alert Groups that arrive, not of the sample, so the offers
  assume the Alert Group reaches the Route, as the Destination's Route preview does.
- Overlapping chains are shown on one timeline because a real Alert Group runs them together; the entries are ordered by
  moment and then by chain name so that the timeline is stable between plays.
- The Teams' chains are offered where the source's Route — the Alert Group's, or for the example the first Route by
  name that names the Destination, as a test run takes its Route — delivers to the Teams and runs their chains, since
  that Route is the one the play of a Team's chain takes (S-235's `PlayTargets` reads its "Also to the Teams from the
  label"): an offer is then what its play shows. For the example of a Destination that no Route names there is no
  such Route, and a Team's chain is offered where any Route of the Organization delivers to the Teams and runs their
  chains, the play then taking the Team's Destinations as S-235 does without a Route. The Routes' chains are those of
  every Route naming the Destination, as C-42.FR-7 says, whatever the source.
- A chain that two Routes naming the Destination both name is offered from each, since an Alert Group of either runs
  it; playing all chains plays it once, from the source's Route where it is one of them, else from the first by name,
  since an Alert Group has one Route and S-235's play refuses one chain from two Routes as `duplicate`. Naming every
  offer in `plays` is therefore refused in that one case; the page plays "All chains" with `plays` left out.
- "Pages in this Destination" is decided as the play Pages: a step that Pages the On-call or people Pages where the
  chain's Pages by Mention go, and a step for the Team or everyone in the chat only where the Connection can mention
  whom it Pages. A step whose own Severity condition the level does not meet makes no Page, as the engine skips it
  (`stepSkip`), so a chain named for any level whose only Paging steps are for `critical` is not offered at `warning`,
  where its play would be nothing but skips (first written as left to the play; changed in review, since such an offer
  Pages nobody). Working hours depend on the start, which the offers do not take, and stay left to the play, which
  shows them as skips.
- Both operations resolve the source inside their read-only snapshot. For named people, a reachable step needs a
  person who can be Paged and whose effective rule includes a Mention, even after a wait. The On-call depends on the
  chosen start. Steps beyond the run limit do not count. Listing reads the states of named people and caches their
  rules by person and importance. See `TestPlayOfferMentions` and `TestIntegrationPlayOffers`.
- "All chains" counts distinct chains (P-70). If an offered Route differs from the source's Route, each Team keeps
  the Destinations of its own offer, including any fallback to the source's Route. The play combines these with the
  offered Route's Destinations once each. See `TestPlayAllLimit` and `TestIntegrationPlayOffers`.
- The cost: a play of every offer takes at most 50 distinct chains (`MaxPlays`), more being refused with
  `422` `too_long` at `/plays` rather than cut, so that the timeline never silently leaves a chain out; the offers are
  as many as the Routes and Teams naming the Destination name chains, each resolved with a few short reads by `org_id`
  and one read of where its Pages go per kind of Page and origin, in a read-only transaction and only for a holder of
  `destinations:test`; the description of `listDestinationChainPlayOffers` says so.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-42.FR-7 | partial | the offers and the source and Severity level of their own; the listing on the page is S-238 |
| C-42.FR-8 | partial | all chains on one timeline; the page is S-238 |
| C-42.FR-9 | full | |
| C-42.FR-10 | partial | the Permission of the offers and of playing all, and no Audit log entry for playing; the steps' Permission and Audit log are S-231, the first play's S-235 |
| C-42.AC-6 | full | with S-235's three-step chain |
| C-42.AC-8 | partial | `403` for the offers and plays, no Audit log entry for playing; the steps' part is S-231 |
| C-42.AC-10 | partial | playing adds no Thread reply; the Mattermost Test message's markup is S-231 |
