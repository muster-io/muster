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
moves to the Default route; and the periods when Muster itself was down. Each entry that records something Muster might
tell people also shows whether it was Loud and whom it Mentioned.

You can filter the Timeline by kind and read it oldest first or newest first. Notes belong to it: Responders and Admins
can add one, up to 4,000 characters (`alert_group.note_max_length`).

## Changing a Route does not change an Alert Group

Edits of a Route's settings apply at once, also to its open Alert Groups, whose messages are updated. They never change
an Alert Group's status. A new Group key or new Matchers apply only to Alerts that start firing afterwards.

A Route that still has open Alert Groups cannot be deleted. Muster refuses and offers to move them to the Default
route. A moved Alert Group keeps its Group key values, takes no new Alerts, and never reopens; it stays open until its
Alerts resolve or a person resolves it.

## Statistics

**Statistics** counts the Alert Groups that started in a period and shows how fast people took and closed them. It has
four views, chosen under **Show**: **By route**, **By integration**, **By team** and **By people**. The first three
give, for each Route, Integration or Team, the number of Alert Groups and the median and the 95th percentile of the
time to acknowledge and of the time to resolve. **By people** shows who did the acknowledging and the resolving. Days
are split in your time zone. Everyone who can read Alert Groups sees every view and filter; Teams limit nothing.

The period counts the Alert Groups that **started** in it, not those that were open during it. Choose the **Period** —
**Last 7 days**, **Last 30 days**, **Last 90 days** or **Custom**.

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

## How long Alert Groups are kept

`retention.alert_details`
:   kept for: 90 days

    Alerts in Alert Groups, Timeline entries, delivery events, the steps of the runs of Escalation chains, and the
    delivery state of each Destination with its link to the Root message.

`retention.alert_group_summaries`
:   kept for: 2 years

    The summary row of an Alert Group: number, title, summary, times, Route, status, and its Notes; and the calls
    through a [Notification gateway](../messengers/notification-gateways.md#how-calls-are-made) about it, once every Alert Group
    a call was about is removed. The text of a call, which names its Alert Groups, is cleared when the call ends.

After the details are removed, search still finds the Alert Group by its title and number, and its page shows the
summary with the notice that the Alerts, the Timeline and the delivery state were removed, and no longer shows
**Delivery**. Muster then no longer knows the Root messages it posted for the Alert Group: an **Unresolve** after that
publishes a new Root message in each Destination that its Route and Teams name at that time, instead of editing the
old one, which stays as it was. The list shows Alert Groups whose lifetime
overlaps the chosen time range, 7 days by default (`alert_group.list_range`), so an Alert Group that has been firing for
weeks is always in the default view. Searching by number ignores the range.
