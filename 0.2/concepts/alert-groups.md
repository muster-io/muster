# Alert Groups

An **Alert Group** is a set of Alerts that Muster treats as one problem. It is the thing people act on: it has a number
like `#412`, a status, and at most one **Owner**, and each Destination that receives it shows it as a single message
that Muster keeps up to date. Acknowledge it, snooze it or resolve it, and everyone looking at it sees the result.

This page explains what an Alert Group is and how it relates to the other things Muster handles. The pages that follow
go deeper:

- [Routes and Group keys](routes-and-group-keys.md): how an Alert finds its Alert Group.
- [Snapshot semantics](snapshot-semantics.md): how Alertmanager's notifications become Alerts, and when an Alert counts
  as gone.
- [Statuses and commands](statuses-and-commands.md): the four statuses, the commands, ack timeouts and Reminders.
- [Loud and Quiet](loud-and-quiet.md): which changes ring a phone, and whom they Mention.
- [Broken Destinations](broken-destinations.md): what happens when a messenger stops answering.

## The things Muster handles

Four words sound alike and are not the same. Muster keeps them apart:

| Term | What it is |
|---|---|
| Snapshot | One notification from Alertmanager. It lists the current Alerts of one **Alertmanager group**. It is input, not an Alert. |
| Alertmanager group | The alerts Alertmanager notifies about together under one `groupKey`. It is Alertmanager's idea of "together", decided by the `group_by` of its route. |
| Alert | One firing problem reported by a source, identified by its full set of labels, such as one pod, one node or one domain. |
| Alert Group | The problem Muster shows people. It contains Alerts, and which ones go together is decided by a [Route and its Group key](routes-and-group-keys.md), not by Alertmanager. |

Muster does not copy Alertmanager's grouping. Alertmanager's groups exist to batch notifications. An Alert Group exists
so that a person can say "I have this one". The two often look alike, but you can change either without the other.

## What an Alert Group has

Number, `#N`
:   Assigned per Organization, without gaps, when the Alert Group is created. It is what people say aloud: "I took
    #412".

Status
:   `firing`, `acknowledged`, `snoozed` or `resolved`. See [Statuses and commands](statuses-and-commands.md).

Owner
:   The user who acknowledged it. Only a user can be an Owner; a Service account cannot.

Title
:   The `alertname` that its Alerts share. When Alerts with different `alertname` values join it, the Group key values
    instead, such as `cluster=prod, namespace=payments`. It is set when the Alert Group is created and changes at most
    once, at that switch.

Summary
:   The `summary` annotation of the first of its Alerts that has one. It is set once.

Route
:   The [Route](routes-and-group-keys.md) that took its Alerts. It decides the Destinations and the timers.

Severity level
:   The highest Severity level of its firing Alerts — critical, warning or info — raised to the
    [Minimum severity](routes-and-group-keys.md#minimum-severity) of its Route.

Urgent
:   Set exactly when its Severity level is critical. See [Urgent](routes-and-group-keys.md#urgent) and [What critical
    changes](what-critical-changes.md).

Reopen count
:   How many times Muster reopened it.

Teams
:   The [Teams](teams.md#which-alerts-belong-to-a-team) of every Alert that ever joined it, each with the rule that
    brought it: the Team label or a Team matcher. They only grow, and they do not change where the Alert Group is
    delivered, unless its Route delivers to the Teams
    ([Routing to Teams](routing-to-teams.md#also-to-the-teams-from-the-label)). The list filters by Team, and **My
    Teams** shows those of the Teams you are in.

Kept back
:   Whether a [Maintenance window](maintenance-windows.md) keeps it back: it is then ingested and grouped and its status
    changes as usual, but nothing new is delivered for it and no Escalation chain runs on it. Its page says which
    windows keep it back, and the list has the badge and the filter **Kept back**.

Alerts
:   One entry per fingerprint, firing first, resolved ones struck through with their reason.

Timeline
:   The ordered record of everything that happened to it.

The Alert Group page shows all of this, the Alerts with their labels and annotations, the labels they share, and the
previous Alert Groups with the same Route and Group key values. The page and the list work at phone width.

## In the web UI

1. Open **Alert Groups**. The list shows the Alert Groups of the chosen **Time range**, the last 7 days by default,
   newest first: the status, the number, the title, the severity, the Route and the Integrations first. The tabs
   above it — **Open**, **Firing**, **Acknowledged**, **Snoozed**, **Resolved** and **All** — choose the statuses and
   count each one; **Search** finds an Alert Group by its number, such as `#412`, or by text.

    ![The Alert Groups list on the tab All: Alert Groups in each status, with the filters beside it](../assets/screenshots/concepts/alert-groups/01-list.png){ .screenshot }

   The table scrolls sideways inside its box to the columns further right: the Owner, the end of a Snooze, when each
   Alert Group started, how long it has lasted and its last change.

    ![The list scrolled to its right end: the Owner admin, the end of the Snooze, the start, the duration and the last change of each Alert Group](../assets/screenshots/concepts/alert-groups/02-list-columns.png){ .screenshot }

2. Narrow the list with the filters beside it: the **Routes**, the **Integrations**, the **Severity**, **Urgent**, the
   **Owner**, label Matchers and more. They combine, and they live in the address, so a filtered list can be shared;
   **Clear filters** removes them. On a phone they open from **Filters**.

    ![The list filtered by the Route payments: two Alert Groups](../assets/screenshots/concepts/alert-groups/03-filters.png){ .screenshot }

3. Select the number or the title of an Alert Group to open its page: the status, the Owner, the command buttons, the
   [Alerts](#what-an-alert-group-has), the labels, the deliveries to its Destinations and the previous Alert Groups
   with the same Route and Group key values.

    ![The page of an acknowledged Alert Group: its status, its Owner admin, its commands and its Alerts](../assets/screenshots/concepts/alert-groups/04-alert-group.png){ .screenshot }

4. Further down, the [Timeline](#the-timeline) lists what happened to it, with the actor and the Transport of each
   change, and the box to add a Note.

    ![The Timeline of the Alert Group: Alert Group created by Muster, then Acknowledged by admin via the UI](../assets/screenshots/concepts/alert-groups/05-timeline.png){ .screenshot }

The [commands](statuses-and-commands.md#commands-in-the-web-ui) act on the Alert Group from its page.

## Live updates

The list and the Alert Group page change as soon as something happens, without a reload. A mark in the header of every
page says whether these live updates reach your browser, so that on a phone at night you know whether the list in front
of you is current:

| Mark | Meaning |
|---|---|
| Green filled dot, "Live" | Live updates are on. |
| Grey ring, "Connecting…" | The page has loaded and is connecting. The text shows once this has taken 5 seconds. |
| Amber half-filled dot, pulsing, "Reconnecting…" | The connection has been lost for 5 seconds, and the browser keeps trying again. |
| Red ring with a slash, "Offline" | The connection has been lost for 30 seconds, or the page has not connected within 30 seconds of loading. |

On a screen narrower than 640 pixels, such as a phone, only the dot shows, whatever the state, so that the navigation
keeps its room; each state has its own shape as well as its colour, so you can tell them apart without the colour. A
drop shorter than 5 seconds, such as a Muster replica restarting, leaves the mark as it was. Press the mark to read its
state and what it means: in every state but "Live" it says that what you see may be out of date, while reconnecting or
offline it names the time the connection was lost, and when offline it offers to reload the page. As soon as the
connection is back, the list and the page are read again, so they show everything that happened meanwhile. The mark
sends nothing to Muster.

## How Alerts join an Alert Group

When an Alert starts firing, Muster picks its [Route](routes-and-group-keys.md) and reads the values of the Route's
**Group key** from the Alert's labels. Then, in this order:

1. If an **open** Alert Group of that Route has the same Group key values, the Alert joins it.
2. Otherwise, if the system resolved an Alert Group of that Route with the same values within the
   [Reopen window](#reopening), that Alert Group reopens.
3. Otherwise a new Alert Group starts, with the next number.

An Alert that is already in an open Alert Group is not routed again: it stays there until the Alert Group is resolved,
even if you change the Route's Matchers or Group key meanwhile.

What a new Alert does to an Alert Group depends on its status, because the status says whether anybody is paying
attention:

| The Alert Group is | A new Alert joining it is |
|---|---|
| firing | a Loud event, added to the Thread in batches; Quiet on a Route that does not list **New Alerts** ([Loud and Quiet](loud-and-quiet.md#set-per-route)) |
| acknowledged | a Quiet event; the acknowledgement stays, unless the Route has [New Alerts remove the acknowledgement](loud-and-quiet.md#new-alerts-remove-the-acknowledgement) on |
| snoozed | a Quiet update of the Root message only; what accumulated is listed when the Snooze ends |

### Replacements

An exporter restarts and reports the same problem with a new `pod` label. That is a different Alert, since its labels
differ, but it is the same problem. When a new Alert differs from a firing Alert of the same Alert Group only in
[Instance labels](#instance-labels), Muster records a **Replacement**: a Quiet event in the Timeline that names the label
that differs. The old Alert resolving is Quiet too. The Alert Group page suggests the real fix, which is to aggregate the
label away in the rule, for example with `without(pod, instance)`.

### Instance labels

Instance labels are the labels that change when the process reporting an Alert restarts. The Organization lists them in
`organization.instance_labels`; by default `pod`, `instance`, `container` and `endpoint`. See [Instance labels in
informational alerts](../integrations/alertmanager.md#instance-labels-in-informational-alerts) for when to keep them
out of your rules.

## Reopening

An Alert Group is **resolved by the system** when its last Alert resolves, whether Alertmanager said so, or the Alert
went [Gone or Stale](snapshot-semantics.md), or its Integration was deleted. A person can resolve it too.

The two ways to resolve differ in what happens when the problem returns:

| Resolved by | When an Alert with the same Route and Group key values fires again |
|---|---|
| The system | Within the **Reopen window** (`route.reopen_window`, 15 minutes by default) the same Alert Group **reopens**: same number, Reopen count plus one, and it returns to the status it had before, with the same Owner if it was acknowledged. After the window, a new Alert Group starts. |
| A person | The Reopen window does not apply. If the Alerts that were still firing are still reported when the **Grace period** (`route.grace_period`, 15 minutes by default) ends, they are grouped again as if they had just fired. Within the Grace period, a new firing starts a new Alert Group at once. |

A reopen is keyed by the Route and the Group key values, not by one Alert: any Alert with the same values brings the
Alert Group back, whether it is one of its own Alerts or a new one. How loud a reopen is depends on where it returns:
Loud into firing (Quiet on a Route that does not list **Reopen**), Loud into acknowledged but Mentioning only the
Owner, Quiet into snoozed.

A person who resolved the wrong Alert Group presses **Unresolve** in the web UI or the API. Unresolve is not offered in
messengers, and it works only on an Alert Group that a person resolved, not on one that reopens by itself.

The reason is always visible. A resolution by the system carries the reason, such as "Alertmanager no longer reports this
alert", and so does every other automatic change; the page, the Timeline and the message show it.

## Where an Alert Group shows up

A Route lists the Destinations that receive its Alert Groups. For each Alert Group and each of its Destinations, Muster
keeps one **Root message** and brings it to the latest state each time something changes. Replies, such as new Alerts
joining or a Reminder, go to the message's **Thread**. See [Loud and Quiet](loud-and-quiet.md) for which changes are new
messages and which are edits.

An Alert Group whose Route has no Destination, as with the Default route in the [Quick start](../quick-start.md), exists
only in Muster. Its page, the list, the statistics and the Timeline still work.

## The Timeline

The Timeline of an Alert Group shows, in order: Alerts added, resolved, replaced and continued; status changes with the
actor and the Transport; Reopens; Notes; Takeovers; ack timeout notices, Reminders and their answers; use of the
Fallback template; delivery events such as a Publication, a possible duplicate or a delivery that was Not delivered;
moves to the Default route; when a [Maintenance window](maintenance-windows.md) started and stopped keeping it back;
and the periods when Muster itself was down. Each entry that records something Muster might
tell people also shows whether it was Loud and whom it Mentioned.

You can filter the Timeline by kind and read it oldest first or newest first. Notes belong to it: Responders and Admins
can add one, up to 4,000 characters (`alert_group.note_max_length`).

For a [direct message](notification-rules.md#direct-messages), the Timeline and **How it went** show who was
Paged, the messenger and whether delivery is pending, succeeded or failed. A refusal names the reason. A skipped
action shows why it was skipped. No Thread reply announces the direct message.

## Changing a Route does not change an Alert Group

Edits of a Route's settings apply at once, also to its open Alert Groups, whose messages are updated. They never change
an Alert Group's status. A new Group key or new Matchers apply only to Alerts that start firing afterwards.

A Route that still has open Alert Groups cannot be deleted. Muster refuses and offers to move them to the Default
route. A moved Alert Group keeps its Group key values, takes no new Alerts, and never reopens; it stays open until its
Alerts resolve or a person resolves it.

## Statistics

**Statistics** counts the Alert Groups that started in a period and shows how fast they were acknowledged and resolved.
It has four views, chosen under **Show**: **By route**, **By integration**, **By team** and **By people**. The first three
give, for each Route, Integration or Team, the number of Alert Groups and the median and the 95th percentile of the
time to acknowledge and of the time to resolve. **By people** shows who did the acknowledging and the resolving. Days
are split in your time zone. Everyone who can read Alert Groups sees every view and filter; Teams limit nothing.

An Alert Group that a Maintenance window kept back counts like any other: its time to acknowledge runs from its start,
the window included ([Maintenance windows](maintenance-windows.md#statistics)).

[Statistics leaves out an Alert Group resolved with its main Alert Group](attach-and-detach.md#statistics).
An Alert Group that detached or resolved on its own still counts.

The period counts the Alert Groups that **started** in it, not those that were open during it. Choose the **Period** —
**Last 7 days**, **Last 30 days**, **Last 90 days** or **Custom**. The Home page sums up the same numbers in its
[dashboard](#dashboard).

1. Open **Statistics**. Choose the **Period** and the view, and add filters to narrow it.

    ![Statistics of the last 7 days by route: the Alert Groups and the times to acknowledge and to resolve of the Default route and of payments](../assets/screenshots/concepts/alert-groups/06-statistics.png){ .screenshot }

2. Select a Route, an Integration or a Team to see its Alert Groups per day of start, with the median times of each
   day (**Per day**).

    ![The Alert Groups per day of start of the Route payments](../assets/screenshots/concepts/alert-groups/07-statistics-days.png){ .screenshot }

### Filters

The page takes these filters of the Alert Group list, and they apply to every view and stay when you change the view:
**Routes**, **Integrations**, **Severity**, **Urgent**, **Team** (a Team or **My Teams**), **Reopened** and **Label
filters**. It adds one of its own, **Acknowledged first by**: **Anyone**, **Me** or a User; a Service account cannot be
chosen, because it cannot acknowledge. The page has no status tabs and no search. The view, the period and the filters
are in the address of the page, so a link shares exactly what you see.

In **By route**, **By integration** and **By team**, the Routes, Integrations or Teams you choose in their own filter
are also the rows of the table.

### By team

**By team** shows what **By route** shows, for each Team. An Alert Group with several Teams counts for each of them, as
one with Alerts from several Integrations counts for each Integration; an Alert Group with no Team counts for none. So
the Teams do not add up to the total. For example, with the Teams payments and search, an Alert Group of both counts
once for payments and once for search.

The name of a Team opens **By people** for that Team, with the period and the other filters kept.

![Statistics by team: the Teams payments and search, with the Alert Group that both share counted for each](../assets/screenshots/concepts/alert-groups/08-statistics-by-team.png){ .screenshot }

### By people

**By people** is a table with one row for each person who acted on the Alert Groups of the period, with totals over the
period and no split by day. Click a column to sort by it; by default the rows go by **Acknowledged first**, most first.

**Acknowledged first**
:   the number of Alert Groups the person was the first to acknowledge.

**Resolved**
:   the number of Alert Groups the person resolved.

**Median** and **95th percentile** of the **Time to acknowledge**
:   over the Alert Groups the person acknowledged first.

An Alert Group gives one **Acknowledged first** and one **Resolved**, each to one row; they may be two different people.
One that nobody acknowledged counts in no **Acknowledged first**, and one the system resolved counts in no
**Resolved**. Takeovers, Snoozes and Notes are not counted.

A Service account appears with what it resolved, marked **Service account**, and with no times: it cannot acknowledge.

![Statistics by people: alice, bob and the Service account terraform, with what each acknowledged first and resolved and the times to acknowledge](../assets/screenshots/concepts/alert-groups/09-statistics-by-people.png){ .screenshot }

#### Who gets the credit

An Alert Group gives its acknowledgement to whoever acknowledged it **first**. A Takeover, an Unacknowledge, a later
Acknowledge or a Reopen does not move it. So if alice acknowledges an Alert Group five minutes after it starts and bob
takes it over an hour later, the Alert Group stays with alice, with five minutes; bob, who took over late, gets no
credit for it. The acknowledgement counts even when it came after the end of the period, as long as the Alert Group
started in it.

#### The row Unknown

The row **Unknown** holds the Alert Groups that were acknowledged but whose first acknowledger Muster does not know:
those acknowledged before 0.2.0 whose Timeline was already removed, wholly or in part (`retention.alert_details`), and
those first acknowledged while Muster was being updated by a rolling update. It is always the last row, whatever the
sorting, and it has no **Resolved**. It is there so that **Acknowledged first** adds up over the rows to the number of
Alert Groups that were acknowledged, which is the **Acknowledged** column of **By route**. The row is not shown
when it has no Alert Groups, nor when **Acknowledged first by** is set.

### The dashboard on the Home page { #dashboard }

The Home page shows, after [I am an Assignee](escalation-chains.md#assignees) and
[On call now](schedules.md#on-call-now), a **Dashboard** of the last 7 days, or of the period you choose: how many
Alert Groups started, how fast they were acknowledged and resolved, how many Pages fell on each person and which
alerts made the most noise. It sums up the statistics page, which keeps the full tables, and replaces nothing on it. Each part has
a short hint of what it counts.

![The dashboard on the Home page for the last 7 days: 15 Alert Groups, the median and 95th percentile of the times to acknowledge and to resolve, Open now, the Alert Groups per day with 1 critical and 14 below critical, Who was Paged with alice and bob, and Noisy alerts led by KubePodCrashLooping with 3 Alert Groups](../assets/screenshots/concepts/alert-groups/10-dashboard.png){ .screenshot }

**Alert Groups**
:   The number of Alert Groups that started in the period.

**Time to acknowledge**
:   The median, with the 95th percentile beside it, of the time from the start of an Alert Group to its
    [first acknowledgement](#who-gets-the-credit), over the Alert Groups acknowledged at least once.

**Time to resolve**
:   The median, with the 95th percentile beside it, of the time from the start to the resolve, over the resolved Alert
    Groups.

**Open now**
:   The numbers of Firing, Acknowledged and Snoozed Alert Groups, and of
    [Unclaimed](escalation-chains.md#unclaimed) ones, that match the filters now, whatever the period. Each number
    opens the Alert Group list on that tab, or with the filter **Unclaimed**, and with the dashboard's filters.

**Volume and times per day**
:   A bar for each day of start, split into the critical Alert Groups — those whose Severity level is critical, the
    [Urgent](routes-and-group-keys.md#urgent) ones, as the
    [Severity conditions](routing-to-teams.md#severity-conditions) split them — and those below critical, with the
    median time to acknowledge and the median time to resolve of each day. A period of one day goes by hour. The chart
    is a table, so its numbers are also its text alternative.

**Who was Paged**
:   How many Pages of Escalation chains fell on each person ([Who was Paged](#who-was-paged)).

**Noisy alerts**
:   The titles that started the most Alert Groups ([Noisy alerts](#noisy-alerts)).

**Alert Groups**, **Time to acknowledge** and **Time to resolve** show their change against the period of the same
length just before, such as "+18 %" or "−2 min". The change is in a neutral colour that judges it neither good nor bad:
more Alert Groups may mean better coverage as well as more trouble. When the period before had no Alert Groups, no
change is shown. A figure without data shows "—", never 0 minutes, and a part with nothing to count says so, such as
"No Alert Groups started in this period.".

#### Who was Paged

**Who was Paged** shows the load of On-calls: a row for each User whom a Page of an
[Escalation chain](escalation-chains.md) named on an Alert Group of the selection, whenever the Page was made. The Page
may have named them as the On-call of a Schedule, as a person the step chose or as a person called through a
Notification gateway, by the step itself or by a later action of their [Notification rule](notification-rules.md).

**Paged**
:   The Pages by Mention that named the person.

**Calls**
:   The Pages by a call through a [Notification gateway](../messengers/notification-gateways.md) that named the person,
    one per Page however many Alert Groups its call combined: a call about several Alert Groups is a Page on each of
    them, and each of those Alert Groups that is in the selection counts once.

**Direct messages**
:   One per Page by direct message, including a failed delivery. A waiting message dropped when the run stopped
    does not count.

**Outside Working hours**
:   Those Pages of every kind that were made outside the [Working hours](teams.md#working-hours) of the chain's owning
    Team, else the Organization's.

**Not reached**
:   Those Pages of every kind that ended without reaching the person
    ([Undelivered Pages](escalation-chains.md#undelivered-pages)).

**Acknowledged first**
:   The Alert Groups of the selection whose [first acknowledgement](#who-gets-the-credit) the person made, as in
    [By people](#by-people). Only people who were Paged have a row; **By people** lists everyone who acknowledged.

The rows go by the sum of **Paged**, **Calls** and **Direct messages**, most first, then by name; click a column to sort by it. A Page of a whole
Team, or of everyone in the chat, names nobody and is not counted.

Whether a Page came outside Working hours is recorded on the Page when it is made, with the Working hours of that
moment, so a later change of the Working hours never changes past counts. Pages made before the version of Muster that
records it count as inside Working hours; the notes under the table give the moment from which the column counts.
Pages are kept as long as their Alert Group's summary row (`retention.alert_group_summaries`), so the table reaches as
far back as the other parts.

The table does not show time On-call from the [Schedules](schedules.md): for a past period it would be computed from
the current Rotation layers and Overrides, so it would change whenever a Schedule changes.

#### Period and filters

Choose the **Period** — **Last 7 days**, the default, **Last 30 days**, **Last 90 days** or **Custom**, in whole
days — and narrow the dashboard with **Filters**, which are those of the statistics page ([Filters](#filters)),
**Acknowledged first by** included. The period selects the Alert Groups that started in it, and the filters match as on
the statistics page; together they apply to every part of the dashboard, with two exceptions:

- **Open now** takes the filters but no period: it counts what is open now.
- **Open now** and the links to the Alert Group list leave out **Acknowledged first by**, which only the statistics
  take.

The figures and the chart count the Alert Groups as the statistics page counts them: with one Route chosen, they show
what **By route** shows for it. Days and hours are split in your time zone.

The period and the filters are kept in the address of the page, so a view can be shared as a link. Nothing else
remembers them: the Home page opens on the last 7 days without filters. **Open in Statistics** opens the statistics
page with the same period and filters. On a screen narrower than 640 pixels, such as a phone, the filters open in a
sheet from **Filters**, the figures stack, and the chart and the tables scroll inside their own boxes.

#### Noisy alerts

**Noisy alerts** lists the titles with the most Alert Groups that started in the period, up to 10
(`dashboard.noisy_alerts`, built in), ties broken by their Reopens and then by title. A title that started a single
Alert Group is not listed. For each title it shows the number of Alert Groups; **Reopens**, the sum of their Reopen
counts; **Never acknowledged**, those resolved without any acknowledgement; the **Median time to resolve**; and the
**Routes** they came through. The numbers come from the summary rows of the Alert Groups, not from their Alerts.

A title opens the Alert Group list searched by that title, with the dashboard's filters and a time range that covers
the period. The list may show more Alert Groups than the count: its search also matches the Alert Groups whose title
or summary only contains the title, and its time range takes the Alert Groups whose lifetime overlaps the period, not
only those that started in it. The list has no filter by exact title.

#### Refresh and who sees it

Each part reads its numbers on its own, so a slow or failing part shows its own error with **Try again** and leaves
the others as they are. The parts are read when the page opens, when the period or a filter changes, on **Refresh**,
and again every 5 minutes while the page is visible (`dashboard.refresh_interval`, built in). Only **Open now** follows
the [live updates](#live-updates), as the counts of the Alert Group list do, so that a Storm does not make Muster count
the other parts again for every change.

Everyone who can read Alert Groups (`alert-groups:read`: Admin, Responder and Viewer) sees the whole dashboard, **Who
was Paged** included, as everyone sees **By people**. No Permission is added, and Teams limit nothing anyone sees.

## How long Alert Groups are kept

`retention.alert_details`
:   kept for: 90 days

    Alerts in Alert Groups, Timeline entries, delivery events, the steps of the runs of Escalation chains, and the
    delivery state of each Destination with its link to the Root message.

`retention.alert_group_summaries`
:   kept for: 2 years

    The summary row of an Alert Group: number, title, summary, times, Route, status, its Notes and the records of
    direct messages and their Pages (the records hold no message text); and the calls
    through a [Notification gateway](../messengers/notification-gateways.md#how-calls-are-made) about it, once every Alert Group
    a call was about is removed. The text of a call, which names its Alert Groups, is cleared when the call ends.

After the details are removed, search still finds the Alert Group by its title and number, and its page shows the
summary with the notice that the Alerts, the Timeline and the delivery state were removed, and no longer shows
**Delivery**. Muster then no longer knows the Root messages it posted for the Alert Group: an **Unresolve** after that
publishes a new Root message in each Destination that its Route and Teams name at that time, instead of editing the
old one, which stays as it was. The list shows Alert Groups whose lifetime
overlaps the chosen time range, 7 days by default (`alert_group.list_range`), so an Alert Group that has been firing for
weeks is always in the default view. Searching by number ignores the range.
