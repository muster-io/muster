---
id: S-203
title: Attached Alert Groups follow their main Alert Group, and the attachment ends on a resolve (BE)
capability: C-37
kind: be
layer: L2
depends_on: [S-202, S-199, S-173, S-169, S-063]
covers: [C-37.FR-3, C-37.FR-5, C-37.FR-6, C-37.FR-7, C-37.FR-9, C-37.FR-15, C-37.AC-3, C-37.AC-4, C-37.AC-5, C-37.AC-7, C-09.FR-1, C-09.FR-4, C-09.FR-6, C-09.FR-9, C-09.FR-22, C-10.FR-1, C-26.FR-5, C-30.FR-6]
files_touched:
  - api/openapi.yaml
  - design/db/schema.md
  - web/src/test/fixtures/alert-groups.ts
  - web/src/components/timeline.tsx
  - web/src/components/timeline.test.tsx
  - web/src/locales/en.json
  - web/src/locales/ru.json
  - internal/groups/follow.go
  - internal/groups/follow_test.go
  - internal/groups/attach.go
  - internal/groups/commands.go
  - internal/groups/commands_test.go
  - internal/groups/dispatcher.go
  - internal/groups/dispatcher_test.go
  - internal/groups/grouping.go
  - internal/groups/transitions.go
  - internal/groups/transitions_test.go
  - internal/groups/loudness.go
  - internal/groups/loudness_test.go
  - internal/groups/release.go
  - internal/groups/release_test.go
  - internal/groups/snooze.go
  - internal/groups/timers.go
  - internal/groups/timers_test.go
  - internal/groups/read.go
  - internal/groups/query.sql
  - internal/groups/groups_integration_test.go
  - internal/groups/walks_integration_test.go
  - internal/api/alertgroups.go
  - internal/api/alertgroups_test.go
  - internal/api/commands_test.go
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - test/e2e/attach_follow_test.go
  - test/e2e/gateway_acknowledge_test.go
acceptance:
  - "[C-37.FR-5, C-37.AC-3] Acknowledge, a Takeover, Snooze and Unsnooze of `#1287` through the API each record `status_followed` on `#1288` with the same status and Owner and the person behind it, as a system transition of the dispatcher with Muster as the actor and the Transport `system`, and no Audit log entry for `#1288`; Unacknowledge of `#1287` makes `#1288` firing without an Owner and starts none of its Escalation chains (`follow_test.go`, `groups_integration_test.go`, `test/e2e/attach_follow_test.go`)."
  - "[C-37.FR-5] The other changes of the main Alert Group are followed too — the end of a Snooze, auto-unacknowledge, a rise to critical that removes the acknowledgement (C-09.FR-9), new Alerts that remove it (C-36.FR-6) and an Owner disabled or deleted — each as one `status_followed`; following an acknowledgement sets the first acknowledgement of the attached Alert Group, when it has none, to the main Alert Group's Owner, and following never starts its own Escalation chains, ack timeout or Reminders whatever status it takes (`follow_test.go`, `release_test.go`, `timers_test.go`, `test/e2e/attach_follow_test.go`)."
  - "[C-37.FR-6, C-37.AC-5] Resolving `#1287` by hand resolves `#1288` with the same person as the resolver, records `status_followed` with that person, sets `resolved_with_id`, ends the attachment, and groups the Alerts of it that still fire again after the Route's Grace period as after any manual resolve (`follow_test.go`, `groups_integration_test.go`, `test/e2e/attach_follow_test.go`)."
  - "[C-37.FR-6, C-37.FR-15, C-37.AC-5] When the system resolves `#1287` while an Alert of `#1290` still fires, `#1290` records `detached` with the reason \"#1287 resolved by itself\" and `#1287` records `alert_group_detached`, `#1290` keeps its status, is no longer attached and lives on its own; an attached Alert Group whose own Alerts all resolve is resolved by the system as any other (C-09.FR-3), the attachment ends, and `#1287` records `alert_group_detached` and no longer lists it; an Unresolve or a Reopen of either never attaches again (`follow_test.go`, `groups_integration_test.go`, `test/e2e/attach_follow_test.go`)."
  - "[C-37.FR-7, C-37.AC-7] A new critical Alert joining an attached, acknowledged warning Alert Group records Quiet entries only, without Mentions, the Owner's included, ends no Snooze, removes no acknowledgement and leaves it acknowledged; its Severity level and Teams follow its Alerts, and the Severity level, Urgent flag, Teams, Destinations and Escalation chains of the main Alert Group do not take its Alerts into account; `destination_joined` into a Destination it reaches meanwhile is Quiet (`loudness_test.go`, `transitions_test.go`, `groups_integration_test.go`)."
  - "[C-37.FR-9, C-37.AC-4] While an Alert Group is attached, Acknowledge, Unacknowledge, Resolve, Snooze and Unsnooze on it, from any Transport, are refused with `409` `alert_group_attached` and the message \"#1288 follows #1287; act on #1287, or detach it first\"; Add Note and Detach stay allowed; an acknowledgement reported by a Notification gateway is answered as one for an Alert Group someone owns (`commands_test.go`, `test/e2e/attach_follow_test.go`, `test/e2e/gateway_acknowledge_test.go`)."
  - "[C-37.FR-3] Every Command and system transition that touches a main Alert Group or an attached one locks the main Alert Group first and then its attached Alert Groups in the order of their ids, and following runs in the transaction of the change of the main Alert Group: an Acknowledge of the main Alert Group, a Detach of one attached and a resolve by the system, run concurrently, end without a deadlock and with consistent status and attachments (`walks_integration_test.go`, `groups_integration_test.go`)."
  - "[NFR-2] On one host, `make load-test` with its defaults and with `LOAD_TEST_FLAGS='-scenario l2'`, against `muster dev` built from this branch and from `master`, interleaved ABBA with at least 3 runs per arm, with no Maintenance window and no attachment: P-44 (ingestion's 99th percentile at most 1 s) holds in every run of the branch, NFR-2 (delivery's 95th percentile at most 5 s) passes in at least as many runs as on `master`, and the Snapshots are no slower: the samples are the per-run mean `duration_ms` of `snapshot_processed` (n ≥ 3 per arm, `muster dev` restarted on a fresh database and `dev.log` truncated before each run), and the statement fails when the branch's mean exceeds 1.02 × `master`'s and a one-sided Welch's t-test gives p < 0.05; the pull request carries the table of runs."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 810
---

# S-203. Attached Alert Groups follow their main Alert Group, and the attachment ends on a resolve (BE)

## Scope

**IN**

- Following: every change of a main Alert Group's status applied to each attached Alert Group in the same transaction as
  a system transition recording `status_followed`, with the first acknowledgement and the guard that following starts no
  chain, ack timeout or Reminder of its own (C-37.FR-5). A first acknowledgement taken by following records
  `muster_alert_group_time_to_ack_seconds` once after commit on the attached Alert Group's Route.
- The end of an attachment when either Alert Group resolves, in its three cases, with `resolved_with_id`
  (C-37.FR-6).
- What an Alert Group does with its own Alerts while attached, and the rule that every event recorded on it is Quiet and
  carries no Mentions (C-37.FR-7).
- The refusal of the other Commands on an attached Alert Group, and the lock order of a main Alert Group with its attached
  ones (C-37.FR-3, FR-9).

**OUT**

- The state, Attach and Detach themselves, the refusals of FR-2 and the limit: S-202.
- Stopping and starting over chains and timers, including the detached Alert Group's start-over after a system resolve
  of its main one: S-204. Until it merges, following sets `noChains` and nothing else starts or stops a timer.
- The line, the Thread replies and the "Resolved with" Root message in messengers: S-205.
- The `attached` list filter, bulk Attach and bulk refusals, statistics and webhook events: S-206.
- The pages: S-207. The documentation: S-208.

## Contracts

- **Spec** (`api/openapi.yaml`): the problem code `alert_group_attached` (`409`) is added to the descriptions of the
  Commands that it refuses and to the `command-refused` codes of `x-problem-codes`, with `related_alert_group` naming
  the main Alert Group; `internal/api/problem.go` already answers every `groups.RefusedError` as `command-refused` with
  its code, detail and related Alert Group and is unchanged. `AlertGroup` gains the required `resolved_with` (an
  `AlertGroupRef` with its title, or null, the read of `resolved_with_id` in `internal/groups/read.go` and
  `internal/api/alertgroups.go`), which the builder of `web/src/test/fixtures/alert-groups.ts` sets to null so that the
  TypeScript check stays green after `make generate`, as S-202's fields do. `TimelineStatusEntry` gains `caused_by` (an
  `ActorRef` or null) on `status_followed`: the User or Service account whose Command on the main Alert Group it
  follows, the person behind it and on a resolve its resolver, null for a change the system made, whose `reason` the
  entry carries; no other entry has the field. S-202 added the other fields and the five events.
- **Schema**: none new; `alert_groups.resolved_with_id` and `attached_to_id`, and `timeline_entries.caused_by_user_id`
  and `caused_by_service_account_id` (the person behind a `status_followed`, without foreign keys as `actor_user_id`
  has none) are S-202's migration 0070, the capability's one, and no CHECK changes. The lock order of `schema.md` §4.9
  says that the Alert Groups of a transaction are locked each main one before its attached ones, and which Storms a
  Snapshot shares up front.
- **Following** (`internal/groups/follow.go`, ADR-0016: one command layer): after the transition of a main Alert Group
  has been applied, recorded and saved in a transaction (`dispatcher.dispatch` in `dispatcher.go`), when it changed the
  main Alert Group's status, Owner or Snooze end, the dispatcher reads the Alert Groups whose `attached_to_id` is the
  main one (`ListAttachedGroups`, on `alert_groups_attached_to_idx`), locks them in the order of their ids — the main one
  has been locked first, as FR-3 says, and its lock holds the set of its attached Alert Groups, since Attach and Detach
  lock it first too — and applies to each the system transition `follow`: the main Alert Group's status, Owner and Snooze
  end, through the same code as Attach's (`attach.go`), with an entry `status_followed` naming the new status, the Owner
  after it and the Owner it lost, the main Alert Group, the person behind the change — the User or the Service account of
  the Command on the main Alert Group, in `caused_by_user_id` or `caused_by_service_account_id`, the API's `caused_by` —
  and, for a change the system made, which names nobody there, its reason (`owner_disabled`, `reminders_unanswered`,
  `new_alerts`, `snooze_ended` or `urgency_raised`, for example). The reason belongs to the entry that changed
  the status, even when a Quiet rise follows it. The Timeline translates both new codes with its existing texts.
  The actor is Muster and its Transport `system`. The same code runs for every source of a change, as they are
  named in `master`: the Commands `acknowledge` (a Takeover included), `unacknowledge`, `snooze` and `unsnooze`
  (`commands.go`), `endSnooze` (`snooze.go`), the auto-unacknowledge of `reminderDue` (`timers.go`),
  `snapshotChange.rise` and `snapshotChange.removeAck` (`transitions.go`, C-09.FR-9 and S-199's
  `new_alerts_remove_ack`) and `release` (`release.go`, which skips an attached Alert Group when it walks the Alert Groups
  of the Owner, since the main one carries it). Following is not in the Audit log; the Command on the main Alert Group
  is. The change of the attached Alert Group sets `noChains` and a flag `follows` with which the dispatcher's
  `syncTimers` (`timers.go`) and `syncSnoozeTimer` (`snooze.go`) start no ack timeout, no Reminder and no end-of-Snooze
  timer of its own, while what leaving a status stops still stops; the guard that no later path starts a chain, the ack
  timeout or a Reminder for an attached Alert Group is S-204's. Following changes no `kept_back`: `keepBackAfter`
  (`maintenance.go`) asks only after a creation, a move, a rise to Urgent, a Team or Alerts that join, and the
  `kept_back` of an attached Alert Group that follows its main one (journal D768) is S-204's.
- **Resolve** (`follow.go`, `attach.go`): the main Alert Group resolved by a person resolves each attached one with the
  same resolver and the reason of its status, records `status_followed` naming that person as `caused_by`, sets
  `resolved_with_id`, clears
  `attached_to_id`, and for each starts the Grace period of its own Route (C-09.FR-5); the main Alert Group resolved by
  the system detaches each attached one, which still has firing Alerts, with `detached` and the reason "#{M} resolved by
  itself", keeping its followed status, Owner and Snooze end, as after a Detach (C-37.FR-6, FR-8), and the main Alert
  Group records `alert_group_detached` for each, since C-37.FR-15 records it whenever an attached Alert Group is
  detached; an attached Alert Group whose own Alerts all resolve is
  resolved by the system through the existing path, the attachment ends and the main Alert Group records
  `alert_group_detached`. When a Snapshot resolves both by their own Alerts, the attached Alert Group's own change
  takes effect first, in either id order. It does not go through an intermediate Detach or restart its timers.
  The numbers in `snapshot_processed.alert_groups` include groups changed by following or the end of an attachment.
  The unresolved or reopened Alert Group never attaches again, since `attached_to_id` is cleared
  when the attachment ends; an Unresolve also clears `resolved_with_id`, so that a later resolve of its own counts it on
  its own (C-37.FR-14).
- **Own Alerts of an attached Alert Group** (`grouping.go`, `transitions.go`): it still takes Alerts by its Route and
  Group key and its level and Teams change, but the snapshot transition (`snapshotChange`) skips the rise's effect on the
  status — `snapshotChange.rise` ends no Snooze and removes no acknowledgement, `snapshotChange.removeAck` (the guard of
  `new_alerts_remove_ack` S-199 left) removes none — and records `urgency_raised` as the row that removes nothing. The
  main Alert Group's own computations read only its own Alerts, so nothing changes there; a test proves it.
- **Loudness** (`loudness.go`, S-198's resolver `loudnessOf`, which `dispatcher.record` calls): an entry recorded on an
  attached Alert Group — one attached before or after the change that records it — is Quiet with no Mentions whatever
  its row and its Route's settings say (C-37.FR-7, reference.md Loud and Quiet), including `destination_joined`. The
  order in the resolver is: attached first, then the Route's Loud events, which are then not read.
- **Refusals** (`commands.go`): before the transition of Acknowledge, Unacknowledge, Resolve, Snooze and Unsnooze, an
  attached Alert Group is refused with `409` `alert_group_attached`, `related_alert_group` its main Alert Group and the
  message "#{N} follows #{M}; act on #{M}, or detach it first", which the problem's detail ends with a full stop as every
  refusal's does; Add Note, "Still on it" and Detach pass; a bulk command meets the same precondition per item (tested
  in S-206); the Acknowledge of the Transport `gateway` is refused with `owned_by_other` and the Owner it follows, if
  any, as for an Alert Group someone owns (C-30.FR-6), which `internal/gateways/acknowledge.go` answers as it does.
  The text joins `internal/messages/texts/{en,ru}.json` as `refused.alertGroupAttached`; the four adapters answer a
  press with a refusal's detail today, and the answers to presses in the Route's language are S-205's (it owns
  `callback.go` and the three `presses.go`).
- **Lock order** (`dispatcher.go`, `query.sql`): the one function that locks Alert Groups, `lock` with the query
  `LockGroups`, locks in one statement the Alert Groups asked for and the main Alert Group of each attached one among
  them. When both are requested, it also locks the other Alert Groups attached to that main one up to the largest
  attached id requested. This preserves the order even if following later needs all of them. Each main Alert Group
  comes right before its attached ones, those by id, and any other by id. The transaction takes the same order as a
  Command on the main Alert Group, which locks it and then, through following, its attached ones by id. Every path
  already locks through it: the Commands, Attach and Detach, grouping's `lockAll` and `EndGracePeriod`, the timers,
  `release.go`, the walks of `updates.go`, the Maintenance window batches (`maintenance.go`), the move and the Teams.
  `lock` keeps the Alert Groups a transaction locked in a registry of its context, so that following and the endings
  change the very `Group` that grouping or a walk holds. An Attach or a Detach that commits between the statement's
  snapshot and its locks can still make two transactions take a pair in opposite orders: PostgreSQL ends one of them,
  and it runs again — Snapshot processing in its lane, the Commands up to three times (`commands.go`, as Attach and
  Detach do), the timers and the walks of `open_group_updates` after their lease. The release of a disabled or deleted
  Owner (`release.go`) runs in the same transaction as the account change. On a deadlock, Disable or Delete repeats
  the whole transaction, for up to three attempts, as does Move (S-202). A Snapshot shares up front the Storm of the Route of
  the main Alert Group of an attached one it changes (`grouping.go`, `lockStorms`), which records `alert_group_detached`
  when that one resolves by its own Alerts. Following lists all the attached Alert Groups after their main one changes.
  The re-render shares their Routes' Storms then (`schema.md` §4.9). The tests of
  `walks_integration_test.go` and `groups_integration_test.go` lock a main Alert Group with attached ones of lower and
  higher ids and run an Acknowledge of it, a Detach of one and a system resolve at once.
- **Settings**: none.
- **Log events**: none new; a system transition logs as the others do.

## Steps

1. Make the lock function `lock` take each main Alert Group before its attached ones and keep a registry per
   transaction; every path, the dispatcher, the timers, `release.go` and `updates.go` included, already locks through
   it. Check: `walks_integration_test.go`, `dispatcher_test.go`, `groups_integration_test.go` (an Acknowledge, a Detach
   and a system resolve at once).
2. Write `follow.go` and run it from every source of a change. Check: `follow_test.go` with a table over the sources of
   FR-5; `release_test.go`.
3. Write the three endings on a resolve. Check: `follow_test.go`, `groups_integration_test.go` (hand resolve, system
   resolve with a firing Alert, own Alerts resolved).
4. Add the loudness override and the guard on the rise and on new Alerts. Check: `loudness_test.go`,
   `transitions_test.go`.
5. Add the refusals, the problem code and the texts. Check: `commands_test.go`; `make generate-check`.
6. Write `test/e2e/attach_follow_test.go`. Check: the Verification below.
7. Run the load test of NFR-2 on one host, ABBA against `master`, with `muster dev` restarted on a fresh database and
   `dev.log` truncated before each run. Check: the table of runs and the one-sided Welch's t-test on the per-run means
   meet the statement `[NFR-2]`; they go into the pull request.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1; CLK=localhost:8082/_dev/clock   # A: Admin; I: Ivan; #1288 and #1290 attached to #1287 as in S-202 (AG1287, AG1288, AG1290)
JSON='Content-Type: application/json'
# Start with fresh groups and no acknowledgement. The fake Alertmanager group live uses the receiver live,
# the Route for team pay groups by alertname and cluster, and #1288 is CheckoutLatencyHigh, cluster c1.
curl -fsS -H "$I" -X POST $API/alert-groups/$AG1287/acknowledge > /dev/null
curl -s -H "$A" "$API/alert-groups/$AG1288/timeline?kind=status&order=asc&limit=200" | jq -c '[.items[] | select(.event=="status_followed") | {to: .to_status, o: .owner.login, main: .main_alert_group.number, l: .loudness}] | last'
# {"to":"acknowledged","o":"ivan","main":1287,"l":"quiet"}
for id in "$AG1287" "$AG1288"; do
  expected=0
  if [ "$id" = "$AG1287" ]; then expected=1; fi
  curl -fsS -H "$A" "$API/audit-log?resource_id=$id&action=alert_group.acknowledged" |
    jq -e --argjson n "$expected" '(.items | length) == $n' || exit 1
done
# the other Commands on an attached Alert Group are refused; a note and Detach are not
curl -s -H "$I" -H "$JSON" -X POST $API/alert-groups/$AG1288/resolve -d '{}' | jq -c '{status, code, detail, m: .related_alert_group.number}'
# {"status":409,"code":"alert_group_attached","detail":"#1288 follows #1287; act on #1287, or detach it first.","m":1287}
curl -s -o /dev/null -w '%{http_code}\n' -H "$I" -H "$JSON" -X POST $API/alert-groups/$AG1288/notes -d '{"body":"same cause"}'   # 201
# Snooze and Unsnooze of the main Alert Group, and the end of a Snooze, are followed
curl -s -H "$I" -H "$JSON" -X POST $API/alert-groups/$AG1287/snooze -d "{\"until\":\"$(date -u -d "$(curl -s $CLK | jq -r .now) + 1 hour" +%FT%TZ)\"}" > /dev/null
curl -s -H "$A" $API/alert-groups/$AG1288 | jq -c '{status, snooze_until}'                         # {"status":"snoozed", ...}
curl -fsS -H "$JSON" -X POST "$CLK" -d '{"advance_seconds": 3700}' > /dev/null
for i in $(seq 1 100); do
  curl -fsS -H "$A" "$API/alert-groups/$AG1288" | jq -e '.status=="firing"' >/dev/null && break
  test "$i" -lt 100 || exit 1
done
curl -s -H "$A" $API/alert-groups/$AG1288 | jq -r .status                                         # firing
# a new critical Alert in the attached Alert Group is Quiet and changes no status
FAM=http://127.0.0.1:19093/_fake/groups/live
TL="$API/alert-groups/$AG1288/timeline?order=asc&limit=200"
before=$(curl -fsS -H "$A" "$TL" | jq '.items | length')
curl -fsS -H "$JSON" -X PUT "$FAM/alerts/checkout-critical" -d '{"labels":{"alertname":"CheckoutLatencyHigh","team":"pay","cluster":"c1","severity":"critical","service":"api"},"status":"firing"}'
curl -fsS -H "$JSON" -X POST "$FAM/notify" -d '{"reason":"critical joins"}'
for i in $(seq 1 100); do
  curl -fsS -H "$A" "$TL" | jq -ec --argjson n "$before" '
    [.items[$n:][] | select(.event=="alerts_added" or .event=="urgency_raised")] |
    select((map(.event) | sort) == ["alerts_added","urgency_raised"] and all(.[]; .loudness=="quiet" and .mentions==[])) |
    map({event,loudness,mentions})' && break
  test "$i" -lt 100 || exit 1
done
# the main Alert Group is resolved by hand: #1288 resolves with it, #1290 too
curl -s -H "$I" -H "$JSON" -X POST $API/alert-groups/$AG1287/resolve -d '{}' > /dev/null
curl -s -H "$A" $API/alert-groups/$AG1288 | jq -c '{status, with: .resolved_with.number, by: .resolution.actor.name, a: .attached_to}'   # {"status":"resolved","with":1287,"by":"Ivan","a":null}
# the system resolves a main Alert Group while an attached one still has an Alert: detached by the system
# (a second main #1295 with #1296 attached; PUTA resolves of #1295's alerts only)
curl -s -H "$A" "$API/alert-groups/$AG1296/timeline?kind=status&order=asc&limit=200" | jq -c '[.items[] | select(.event=="detached") | .reason] | last'   # "#1295 resolved by itself"
psql "$MUSTER_DATABASE_URL" -c "select number, status, attached_to_id is not null as attached, resolved_with_id is not null as resolved_with from alert_groups order by number"
```

`test/e2e/attach_follow_test.go` repeats these checks and adds the table of the sources of FR-5 (the end of a Snooze,
auto-unacknowledge after two unanswered Reminders on the main Alert Group, a rise to critical that removes the
acknowledgement, `new_alerts_remove_ack`, an Owner disabled), the first acknowledgement set by following, the Grace
period after a hand resolve, the own Alerts of an attached Alert Group that resolve, an Unresolve that attaches nothing,
and the Acknowledge through the fake gateway for an attached Alert Group (`test/e2e/gateway_acknowledge_test.go`).

The load test (NFR-2): on one host, `make load-test` with its defaults and with `LOAD_TEST_FLAGS='-scenario l2'`,
against `make dev` built from this branch and from `master` in turn, interleaved ABBA (`master`, branch, branch,
`master`, …) with at least 3 runs per arm, with no Maintenance window and no attachment: the common path, on which the
lock of the main Alert Group (C-37.FR-3) and the check of following run for every Snapshot and Command (finding M5,
journal D768; no change to `test/load`); `muster dev` is restarted on a fresh database and `dev.log` truncated before
each run. The samples are the per-run mean `duration_ms` of the `snapshot_processed` lines of `dev.log`; the statement
fails when the branch's mean exceeds 1.02 × `master`'s and a one-sided Welch's t-test gives p < 0.05. The pull request
carries the table of runs — for each, the arm, ingestion's 99th percentile and delivery's 95th percentile from the
report, and the run's mean `duration_ms` — and the result of the test.

## Open questions

None.

## Notes

- Suggested commit: `feat(groups): let attached alert groups follow their main alert group and end the attachment on a resolve`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. No migration.
- Interim on `edge` between this story and S-204: following sets no chain and starts no timer, but the ack timeout and
  Reminders of an attached Alert Group that S-202 left running are stopped only by S-204; a detached Alert Group's chains
  do not yet start over.
- The main Alert Group resolved by the system records `alert_group_detached` for each Alert Group it detaches, and each of
  those records `detached` with the reason "#{M} resolved by itself" (C-37.FR-6, FR-15: whenever an attached Alert Group is
  detached the main one records it); their pages show it.
- A rise to critical that would have ended an attached Alert Group's Snooze changes nothing, as FR-7 says; its Severity
  level still rises and the Quiet `severity_raised` or `urgency_raised` (removes nothing) records it.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-37.FR-3 | partial | the lock order of a main Alert Group with its attached ones; the pair of Attach and Detach is S-202's |
| C-37.FR-5 | partial | following; starting no chain or timer of its own is completed by S-204 |
| C-37.FR-6 | partial | the three endings of an attachment; the chain and the ack timeout of an Alert Group that the system detaches start over in S-204; the Root message edit "Resolved with #{M}" is S-205's, the statistics S-206's |
| C-37.FR-7 | partial | the status, the loudness and the independence of the main Alert Group; the messenger side of the rule — only an update of its line, a Quiet line in a new Destination — is S-205 |
| C-37.FR-9 | partial | the Commands from any Transport; a bulk command's item outcome is S-206 |
| C-37.FR-15 | partial | `status_followed`, and `detached` and `alert_group_detached` when the system ends an attachment (a resolve of the main Alert Group, or of the attached one's own Alerts); the messenger column S-205, webhooks S-206 |
| C-37.AC-3 | full | |
| C-37.AC-4 | partial | `alert_group_attached`; the bulk Acknowledge is S-206 |
| C-37.AC-5 | partial | the statuses and the entries; the Root message "Resolved with #1287" and the chain at step 1 are S-205 and S-204 |
| C-37.AC-7 | partial | the entries, the status and the main Alert Group; the Quiet line in a new Destination is S-205 |
| C-09.FR-1 | partial | revised for L2: following the main Alert Group's status; the attached state is S-202's |
| C-09.FR-4 | partial | revised for L2: a Reopen never attaches again; the Reopen as a Loud event is S-198's, a Reopen into acknowledged S-199's |
| C-09.FR-6 | partial | revised for L2: new Alerts in an attached Alert Group change no status; the removal of an acknowledgement is S-199's |
| C-09.FR-9 | partial | revised for L2: a rise changes no status of an attached Alert Group; `rise_to_urgent` as a Loud event is S-198's |
| C-09.FR-22 | partial | revised for L2: `status_followed` and the system endings of an attachment; the five rows are S-202's, the messenger column S-205's |
| C-10.FR-1 | partial | revised for L2: the refusal of the other Commands on an attached Alert Group; the Commands Attach and Detach are S-202's |
| C-26.FR-5 | partial | `destination_joined` into a Destination an attached Alert Group reaches is Quiet |
| C-30.FR-6 | partial | an acknowledgement for an attached Alert Group is answered as one for an Alert Group someone owns |
| reference.md Loud and Quiet | partial | revised for L2: every event of an attached Alert Group is Quiet; the messenger side is S-205's |
