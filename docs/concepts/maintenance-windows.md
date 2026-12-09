# Maintenance windows

A **Maintenance window** says ahead of a deploy or an upgrade that the Alerts of an Integration, a Route or a Team are
expected. While a window keeps an Alert Group back, Muster goes on ingesting and grouping its Alerts and its status
changes as usual, but nothing new is delivered for it and no Escalation chain Pages anyone. When the window ends, the
Alert Groups still firing are published with a mark and their chains start over; those that resolved meanwhile are
never posted. One Team's window never keeps back an Alert Group that another Team shares.

Windows are opened in the web UI, on the page of their Integration, Route or Team, and through the API under
`/api/v1/maintenance-windows`, listed in the [API reference](../reference/api.md). A pipeline opens one before a deploy
and closes it after, as [From CI](#from-ci) shows.

## What a window is

A Maintenance window has:

- its **object**: exactly one Integration, one Route or one Team, which never changes — another object takes a new
  window;
- a **start** and an **end**. A window always has an end: it covers its object from now until a time, or over a
  planned span, such as Saturday 02:00–04:00;
- a **reason**, free text, such as "Deploy of payments-api 2.14";
- **Let Urgent Alert Groups through** (`maintenance.urgent_passes`), off by default
  ([Urgent Alert Groups](#urgent-alert-groups)).

A window is **planned** before its start, **active** from its start until its end, and **ended** afterwards, by
Muster's clock. A window lasts at most 7 days and starts at most 90 days ahead (`maintenance.limits`); a start up to 5
minutes in the past opens the window now, at that second (`maintenance.start_grace`), so that a script that sends its
own "now" is not refused for the time its request took. Several windows may cover one object, and windows may overlap.
Windows do not repeat ([Scheduled windows](#scheduled-windows)).

What can change depends on the state:

- a planned window changes in every field but its object, or is deleted;
- an active window changes only its end, its reason and Let Urgent Alert Groups through, and is closed early with
  **End now**, which sets its end to now. It is never deleted, so that the Alert Groups it kept back keep a window to
  name;
- an ended window no longer changes.

A refused time gets `422` at its field: an end that is not after the start or after now, or more than 7 days after the
start, and a planned start in the past or more than 90 days ahead. The built-in "Muster" Integration takes no window
(`422` `maintenance_object_builtin`), so that Muster's own health is never kept back. Deleting an Integration, a Route or
a Team closes its active windows and deletes its planned ones.

A change is saved with `If-Match`, like every configuration. Opening, changing, closing and deleting a window are
recorded in the Audit log as `maintenance_window.created`, `maintenance_window.updated` and
`maintenance_window.deleted`, with the values before and after, the actor and the Transport. The start and the end that
the clock reaches are no one's action: they are the log events `maintenance_window_started` and
`maintenance_window_ended` ([Log events](../reference/log-events.md)) and lifecycle events of the Alert Groups the
window keeps back. Ended windows are kept as long as the Audit log (`retention.audit_log`, 1 year), then deleted.

## Who can open one

Admins and Responders open, plan, change, close and delete windows (`maintenance:write`); everyone reads them, Viewers
included (`maintenance:read`). Permissions stay the same for the whole Organization: a Responder may open a window on any
Team, whether or not they are in it. A pipeline uses the token of a
[Service account](../configure/api-tokens.md#create-a-service-account) whose Role is Responder.

## In the web UI

The pages of an Integration, a Route and a Team have a section **Maintenance windows**:

- **Start maintenance** opens a window from now, for one of the presets — **30 minutes**, **1 hour**, **2 hours** or
  **4 hours** (`maintenance.presets`) — or **Until** a time you enter;
- **Plan a window** takes a **Start** and an **End**;
- both take a **Reason** and **Let Urgent Alert Groups through**;
- the active and the planned windows are listed with their span, their reason and who opened them, with **End now** and
  **Change**, and **Delete** for a planned one.

Times are entered and shown in the time zone of your profile, with the date where it is not today. While a window is
active, the page says under its title how many Alert Groups its windows keep back: "In a Maintenance window until
11:45: 1 Alert Group kept back.". On a Team page, the section states the rule of every Team: "Keeps back an Alert Group
only while every Team of its Alerts is in a Maintenance window: Alert Groups shared with Teams outside a window are still
delivered."

![The Team page of payments: under its title the banner In a Maintenance window until 11:45: 1 Alert Group kept back, and the section Maintenance windows with its hint, the active window 09:45 – 11:45 for the deploy of payments-api, opened by the Service account ci, and a window planned for Saturday 02:00 – 04:00](../assets/screenshots/concepts/maintenance-windows/01-team-section.png){ .screenshot }

**Maintenance windows** in the main navigation lists the active, planned and ended windows of the Organization, the
latest start first, with their object, start, end, reason and who opened them, filtered by state and by the kind of
object. A window is opened on the page of its object, which the list links to.

## Which Alert Groups it keeps back

An Alert Group is **kept back** while at least one of these rules holds for it and
[Urgent Alert Groups](#urgent-alert-groups) do not let it through:

A window of a Route
:   keeps back every open Alert Group of that Route. An Alert Group moved to the Default route is covered by the
    windows of the Default route from then on.

A window of an Integration
:   keeps an open Alert Group back only while **every Integration of its Alerts** is in a window, so that the
    maintenance of one Alertmanager never hides a problem that another one reports. An Alert Group with Alerts from
    `am-prod` and from an Integration outside every window is delivered.

A window of a Team
:   keeps an Alert Group back, in all its Destinations, the operations Destinations included, only while **every Team
    of the Alert Group** is in a window ([Which Alerts belong to a Team](teams.md#which-alerts-belong-to-a-team)). The
    Team that owns its Route is not counted, and an Alert Group without a Team is never kept back by the window of a
    Team.

### A shared Alert Group

`KubePodCrashLooping` fires in production with Alerts of payments and of analytics in one Alert Group, while payments
deploys under a window on the Team payments. The window does not keep that Alert Group back, because analytics is not in
a window: it is delivered and its Escalation chains run as usual, so analytics is Paged as usual. An Alert Group whose
Alerts all belong to payments is kept back meanwhile.

If an Alert of analytics then joins such an Alert Group of payments alone, analytics becomes one of its Teams and is in
no window, so the Alert Group stops being kept back: its Timeline names analytics as the cause. Had analytics opened a
window of its own, its start would keep back the shared Alert Group too, since then every one of its Teams is in a
window. A Team that joins an Alert Group whose chains run, in a window or not, never stops them.

### When it is decided

Only three moments can make an Alert Group kept back: its creation, a move to another Route, and the start of a window
that covers it. An open Alert Group that a window covers when the window starts is kept back from then, whether or not
it was already published. Everything else can only let it go, never keep it back: an Alert or a Team that joins it, its
becoming Urgent, and the end, a change or the deletion of a window. So a window whose end is extended, or whose Let
Urgent Alert Groups through is turned off again, does not take back an Alert Group it already let go.

### The Internal alerts of an Integration

A window of an Integration also keeps back the Internal alerts about that Integration — `MusterHeartbeatLost` and
`MusterSnapshotTruncated` whose `integration` label names it — because an upgrade of Alertmanager is the usual reason
for the window. An Admin plans a window on the Integration `am-prod` for Saturday 02:00–04:00, an upgrade of
Alertmanager: from 02:00 the Integration page says how many Alert Groups are kept back, and the `MusterHeartbeatLost` of
`am-prod` that the upgrade raises is kept back too ([Internal alerts](../reference/internal-alerts.md)).

Windows of Routes and Teams keep back Internal alerts like any other Alerts, by the choice of whoever opens them.
Maintenance windows add no Internal alert of their own.

## While an Alert Group is kept back

What goes on:

- Ingestion and grouping: its Alerts join and resolve and are on its page and in the Alerts view, the Reopen window and
  the Grace period apply, and Muster resolves it when its last Alert resolves. Its Severity level and its Teams follow
  its Alerts.
- Its status: people Acknowledge, Snooze and Resolve it from the web UI, the API and the buttons of the Root messages it
  already has, and a Snooze ends. Every change is in its Timeline.
- The Root messages it already has are edited Quietly, so the status they show stays true, and they say "In a
  Maintenance window until {time}", which follows a change of the window's end. Its
  [preview](../configure/messages-and-templates.md#preview-on-real-alert-groups) and a test message built from it say
  the same.
- Outgoing webhooks in the events mode receive every event, with `kept_back` in `alert_group`
  ([Maintenance windows in the events](../outgoing-webhooks/events.md#maintenance-windows)).
- The Destination test, Destination checks and the direct messages of Account links, which are about no Alert Group.

What stops:

- Delivery: no Root message is published and no Thread reply is sent — no new Alerts, Reopens, end of a Snooze, rise to
  Urgent, ack timeout notice, Reminder, Page or reply to its resolution — so nobody is mentioned. An outgoing webhook in
  the template mode is held like a messenger. A Destination it reaches meanwhile, by a rise in Severity level or a Team
  that joins, waits for the end.
- Escalation chains: none starts and no step is made — no Page, no action of a
  [Notification rule](notification-rules.md), no call through a Notification gateway, no `escalation_webhook`. When a
  window starts to keep the Alert Group back, its running chains stop, as at a start-over, and so do the runs of the
  Notification rules they started, so a call waiting for them is not sent
  ([When chains run](escalation-chains.md#when-chains-run)).
- The ack timeout stops and sends no notice. Reminders keep their schedule, but one due while it is kept back is not sent
  and does not count as unanswered for auto-unacknowledge. Its Assignees and Unclaimed stay as they are.
- Storms: an Alert Group created while kept back counts toward no Storm threshold of its Route and is in no Storm
  summary.

A delivered `created` event of a kept-back Alert Group is not its Publication: a Route whose only Destination is an
outgoing webhook in the events mode starts no ack timeout and no chain for it until it is no longer kept back.

The Timeline records the Quiet lifecycle event `maintenance_started`, without Mentions, naming the windows that keep it
back, and later `maintenance_ended` with its cause ([What happens at the end](#what-happens-at-the-end)). The Alert
Group page says why it is kept back, with a link to the object of the window: "Kept back by the Maintenance window of
payments until 11:45: nothing is delivered and no Escalation chain runs.". The Alert Group list has the badge and the
filter **Kept back**; the API reads `kept_back` and `maintenance_windows` on an Alert Group, and
`GET /api/v1/alert-groups?kept_back=true` lists the kept-back ones.

![The page of the firing Alert Group PaymentsAPIDown of payments with the badge Kept back and the banner Kept back by the Maintenance window of payments until 11:45: nothing is delivered and no Escalation chain runs](../assets/screenshots/concepts/maintenance-windows/02-alert-group-banner.png){ .screenshot }

## Urgent Alert Groups

**Let Urgent Alert Groups through** (`maintenance.urgent_passes`) is a setting of each window, off by default: a new
window keeps back [Urgent](routes-and-group-keys.md#urgent) Alert Groups too. With it on, an Urgent Alert Group is
delivered, and its Escalation chains run, as usual — but only when **every** window that would keep it back lets Urgent
Alert Groups through. Under two overlapping windows of which only one lets them through, it stays kept back.

- An Alert Group that such windows keep back stops being kept back as soon as it becomes Urgent, whether by its Alerts
  or by its Route's [Minimum severity](routes-and-group-keys.md#minimum-severity), and is delivered at once, as
  [What happens at the end](#what-happens-at-the-end) says.
- Turning the setting on in an active window lets go at once the Urgent Alert Groups that it keeps back and that no
  other window holds; the window keeps running for the others.
- An Alert Group whose Severity level falls below critical again is not kept back again, and turning the setting off
  again takes back none.

A window on the Route "Databases" that lets Urgent Alert Groups through publishes a critical Alert Group that arrives
during it at once, while the warnings of the Route wait for the end of the window.

## What happens at the end

When Muster's clock reaches a window's end, or a person closes it early, every Alert Group that the window kept back
is decided again, on any replica: one that another window still keeps back stays so until that one ends. An Alert Group
that is no longer kept back records the lifecycle event `maintenance_ended`, which names its cause:

`window_ended`
:   A window that kept it back reached its end.

`window_closed`
:   A window that kept it back was closed early with **End now**.

`window_changed`
:   A window that kept it back now lets Urgent Alert Groups through; the window keeps running.

`window_deleted`
:   A window that kept it back was closed with its deleted Integration, Route or Team.

`urgent`
:   It became Urgent, and every window that kept it back lets Urgent Alert Groups through.

`team_joined`
:   A Team in no window joined it, named in the entry.

`integration_joined`
:   An Alert of an Integration that no window covers joined it.

`moved`
:   It moved to another Route.

`maintenance_ended` is Loud, with the Mentions of the entries for `new_alert_group`, when the Alert Group is firing and
nobody owns it, and Quiet otherwise, whatever the cause, a change of configuration included. What else happens depends on
the Alert Group:

Resolved meanwhile
:   It is never posted. The delivery state of each Destination where it was never published reads "Not posted: resolved
    during a Maintenance window", the Root messages it had before the window get their final update, and its Timeline
    has the whole story.

Open and never published
:   It is published in every Destination it reaches now, those it reached meanwhile included, with the mark "Published
    after a Maintenance window that ended at {time}" on its Root messages, or "Published after a Maintenance window"
    when no window ended — for every cause but `window_ended`, `window_closed` and `window_deleted`. It is published
    Loudly, with the Mentions of `new_alert_group`, when it is firing and nobody owns it, and Quietly in its status when
    it is acknowledged or snoozed, so that every Destination shows its open problems and their Owners. This is its first
    Publication: where it is firing and nobody owns it, its ack timeout and its chains start at it, as they do for any
    new Alert Group; where no Destination can publish it, its chains start when it stops being kept back.

Open and published before the window
:   Its Root messages are brought to its current state, without the mark of the window. Where it is firing and nobody
    owns it, one Loud Thread reply "The Maintenance window ended: still firing, 3 alerts" — "No longer kept back by a
    Maintenance window: still firing, 3 alerts" when no window ended, as for the mark — is sent in each of its
    Destinations, and its
    Escalation chains, or its ack timeout where no chain applies, start over at their first step, once. The lifecycle
    events recorded meanwhile are not sent one by one. Each Destination it reached meanwhile records
    `destination_joined`: Loudly, with the Mentions of `new_alert_group`, if it is firing; Quietly if it is acknowledged
    or snoozed.

An Alert Group acknowledged or snoozed during the window starts no chain at the end and gets its Reminders as
scheduled. The Publications go gradually through the limiters, Urgent Alert Groups first, as after a Storm, and the end
of a window never starts a Storm: each Alert Group is published on its own, however many are released at once. A Storm
of the Route that is still active then holds them as it holds any Alert Group that is not Urgent.

For example, payments deploys under a window until 14:30 and the deploy fails: `PaymentsAPIDown` still fires at 14:30,
so its Alert Group is published Loudly in every Destination it reaches, marked "Published after a Maintenance window
that ended at 14:30", and the chains of payments start at that Publication. Had the deploy succeeded and its Alerts
resolved before the pipeline closed the window, the Alert Group would never have been posted.

The metrics `muster_maintenance_kept_back_total{route}` and `muster_maintenance_released_total{route,outcome}` count
the Alert Groups that windows kept back and released ([Metrics](../reference/metrics.md)).

## Statistics

The [statistics](alert-groups.md#statistics) count kept-back Alert Groups like any other. Their time to acknowledge runs
from their start, the window included: an Alert Group created during a deploy and acknowledged ten minutes after the
window ended counts the whole wait. Choose a window no longer than the work needs, and close it early when the work is
done.

## From CI

A pipeline opens a window before a deploy and closes it after. Create a Service account `ci` with the Role Responder
and a token for it ([Create a Service account](../configure/api-tokens.md#create-a-service-account)), keep the token in
the pipeline's secrets as `MUSTER_TOKEN`, and find the `id` of the Team, the Route or the Integration to cover, for
example the Team payments by its slug:

```sh
curl -fsS -H "Authorization: Bearer $MUSTER_TOKEN" "$MUSTER/api/v1/teams?q=payments" |
  jq -r '.items[] | select(.slug == "payments") | .id'
```

The script opens a window on the Team payments from now for 30 minutes with `createMaintenanceWindow`, runs the deploy,
and closes the window with `endMaintenanceWindow`:

```sh
#!/bin/sh
set -eu
MUSTER=https://muster.example.org
TEAM=TM4D7K2Q9X1VBN  # the id of the Team payments
VERSION=2.14         # what the pipeline deploys

# Before the deploy: a window on payments from now for 30 minutes. A start a minute back still opens it now, at
# Muster's clock, even if the runner's clock is a little ahead.
window=$(jq -n --arg team "$TEAM" --arg reason "Deploy of payments-api $VERSION" \
    '{object: {type: "team", id: $team}, start: (now - 60 | todate), end: (now + 1800 | todate), reason: $reason}' |
  curl -fsS -X POST "$MUSTER/api/v1/maintenance-windows" \
    -H "Authorization: Bearer $MUSTER_TOKEN" -H 'Content-Type: application/json' --data-binary @-)
echo "$window" | jq -r '"\(.id) \(.state) until \(.end)"'
id=$(echo "$window" | jq -r '.id')

./deploy.sh

# After the deploy: close the window now.
curl -fsS -X POST "$MUSTER/api/v1/maintenance-windows/$id/end" \
  -H "Authorization: Bearer $MUSTER_TOKEN" | jq -r '"\(.id) \(.state) at \(.end)"'
```

The first call answers `201` with the window, whose `state` is `active`: the script prints its `id`, its state and its
end, and keeps the `id`. The second answers `200` with the window closed: its `state` is `ended` and its `end` is now.
`jq` writes the times in UTC; Muster takes any RFC 3339 time with an offset and answers in UTC.

- `set -e` stops the script when the deploy fails, before the window is closed: the window then ends at its end, and
  the Alert Groups still firing are published at that moment. To hear about a failed deploy at once, close the window
  whatever the outcome, for example in a `trap` or in a step of the pipeline that always runs.
- A Viewer's token gets `403`. A time refused gets `422` with the field in `errors`; closing a window that has not
  started gets `409` `maintenance_window_planned`, and one that has already ended `409` `maintenance_window_ended`.
- The Audit log records both calls with the Service account as the actor, and the window lists it as "Opened by ci
  (service account)".

The Terraform provider has no resource for Maintenance windows yet: until a release of the provider adds one, open and
plan them through the API as above.

## Scheduled windows

Windows do not repeat. A recurring window, such as one for an upgrade every Saturday from 02:00 to 04:00, is planned by
a scheduled job of the CI system that runs a few days before each one and plans that week's window, with a start in the
future, at most 90 days ahead, and a length of at most 7 days. The same call as above plans it, with the times of the
time zone that `TZ` names, such as `TZ=Europe/Berlin`:

```sh
start=$(date -d '02:00 next saturday' +%Y-%m-%dT%H:%M:%S%:z)
end=$(date -d '04:00 next saturday' +%Y-%m-%dT%H:%M:%S%:z)
jq -n --arg team "$TEAM" --arg start "$start" --arg end "$end" \
    '{object: {type: "team", id: $team}, start: $start, end: $end, reason: "Weekly database upgrade"}' |
  curl -fsS -X POST "$MUSTER/api/v1/maintenance-windows" \
    -H "Authorization: Bearer $MUSTER_TOKEN" -H 'Content-Type: application/json' --data-binary @- |
  jq -r '"\(.id) \(.state) \(.start)"'
```

`date -d` is GNU `date`, as on the usual Linux runners. The window is listed as planned on the page of its object and
under **Maintenance windows** until its start; a window no longer needed is deleted before it starts, with **Delete** or
`deleteMaintenanceWindow`.
