# Loud and Quiet

Every change to an Alert Group is either **Loud** or **Quiet**. A Loud change should make people's devices ring. A Quiet
change should only update what they see when they look. Muster fixes the loudness of most changes, and each Route
decides, for seven of them, whether they are Loud on it ([Set per Route](#set-per-route)); each Destination decides whom
a Loud change **Mentions**.

The rule behind it is simple, and it is the same in Mattermost, Slack and Telegram: **an edit never notifies anybody.**
Editing a message, even to add a Mention, does not ring a phone. So a Loud change is always a **new message**, a new
Root message or a reply in the Thread, and a Quiet change is an edit of the Root message or a new message without a
Mention.

## Which changes are Loud

A new Alert Group starts
:   Loud, as a new Root message · mentions: the entries for `new_alert_group`

New Alerts join a **firing** Alert Group
:   Loud, as a Thread reply; batched · mentions: `new_alerts`

New Alerts join an acknowledged or snoozed Alert Group
:   Quiet · mentions: nobody

New Alerts remove an acknowledgement (a Route setting)
:   Loud, as a Thread reply · mentions: the Owner it removed, and `new_alerts`

A Reopen into firing
:   Loud · mentions: `reopen`

A Reopen into acknowledged
:   Loud · mentions: the Owner only

A Reopen into snoozed
:   Quiet · mentions: nobody

A Snooze ends while Alerts still fire
:   Loud, listing what accumulated · mentions: `snooze_ended`

A rise to Urgent that ends a Snooze or removes an acknowledgement
:   Loud, with the reason · mentions: the Owner it removed, and `rise_to_urgent`

A rise in Severity level that changes nothing else
:   Quiet · mentions: nobody

A Takeover
:   Loud · mentions: the previous Owner

An ack timeout notice
:   Loud · mentions: `ack_timeout`

A Reminder
:   Loud · mentions: the Owner

Auto-unacknowledge
:   Loud, with the reason · mentions: the Owner it removed

The Owner is disabled or deleted
:   Loud · mentions: nobody

Several notices missed during downtime
:   Loud, as one reply · mentions: as the notices it stands for

Acknowledge, Unacknowledge, Snooze, Unsnooze, Resolve, Unresolve
:   Quiet · mentions: nobody

An Alert resolves, is replaced or continues, or its annotations change
:   Quiet · mentions: nobody

The system resolves the Alert Group
:   Quiet, with a Thread reply that gives the reason · mentions: nobody

A Note
:   Quiet, and not sent to messengers · mentions: nobody

The pattern: Muster rings when something needs a human who may not be looking, such as a new problem, one that returned,
one that nobody took, or one that someone took and went quiet. It does not ring for what a person just did, because that
person is looking. The Takeover is the only result of a person's command that is Loud, because the previous Owner has
just lost the Alert Group.

Delivery adds a few cases of its own:

| Delivery event | Loud or Quiet |
|---|---|
| A Destination added to a Route receives its open Alert Groups | Quiet |
| A Destination recovers from [Broken](broken-destinations.md): an Alert Group still firing is published | Loud |
| The same recovery, for an Alert Group that is not firing, or an edit of a message already there | Quiet |
| A message published late, after the Alert Group already resolved | Quiet, with a note |
| A Root message posted again because it was deleted | Quiet, with a note |
| A Storm summary, when it first appears | Loud |
| A Storm summary's updates, and the Alert Groups posted after the Storm | Quiet |

The tables above give the loudness of a Route that keeps all seven Loud events and has **New Alerts remove the
acknowledgement** off, which is what every Route did before the settings below existed. A Route can make some of these
changes Quiet ([Set per Route](#set-per-route)); no Route can make an edit Loud. Whom a Loud change Mentions is set on each Destination.

Every lifecycle event on an [attached Alert Group](attach-and-detach.md#what-an-attached-alert-group-does) is Quiet
and carries no Mentions regardless of the Route settings.

## Set per Route

A Route has two Loud and Quiet settings. In the web UI they are the section **Loud and Quiet** of the Route form, which
has a **Learn more** link to this page.

![The section Loud and Quiet of the Route form: one tick box for each of the seven Loud events and the tick box New Alerts remove the acknowledgement](../assets/screenshots/concepts/routes-and-group-keys/10-loud-and-quiet.png){ .screenshot }

Loud events (`route.loud_events`)
:   The Loud events that are Loud on the Route. A tick box each: **New Alert Group**, **New Alerts**, **Reopen**,
    **Ack timeout**, **End of Snooze**, **Rise to critical** and **Start of a Storm**. They are the names that a
    Destination's Mention entries use. The Route's profile fills them in when you create it.

**New Alerts remove the acknowledgement** (`route.new_alerts_remove_ack`)
:   Off by default. See [New Alerts remove the acknowledgement](#new-alerts-remove-the-acknowledgement).

An event that the Route does not list is still delivered, in the same place and with the same text, but Quietly: see
[What Quiet means](#what-quiet-means). A Destination's Mention entries for that event stay as they are and mention
nobody there.

### Which Loud event governs which row

A Loud event governs these rows of the tables above; every other row keeps the loudness the tables give.

| Loud event | Rows it governs |
|---|---|
| **New Alert Group** | A new Alert Group starts; an Alert Group that reaches a further Destination while it is firing, such as the Destination of a Team ([One Alert Group, one status](routing-to-teams.md#one-alert-group-one-status)); the publication after a [Broken Destination](broken-destinations.md) recovers, for an Alert Group that is firing |
| **New Alerts** | New Alerts join a firing Alert Group; the Mentions of the entries for `new_alerts` when new Alerts remove the acknowledgement |
| **Reopen** | A Reopen into firing |
| **Ack timeout** | An ack timeout notice, and the one notice that stands for several missed ack timeout notices |
| **End of Snooze** | A Snooze ends while Alerts still fire |
| **Rise to critical** | A rise to Urgent that ends a Snooze; the Mentions of the entries for `rise_to_urgent` when it removes the acknowledgement |
| **Start of a Storm** | The first publication of a Storm summary |

A Route that does not list the event records the row Quiet, without Mentions. A row about the Owner is the exception:
it stays Loud and drops only the Destination's entries for that event
([Rows that stay Loud on every Route](#rows-that-stay-loud-on-every-route)).

### Rows that stay Loud on every Route

Some rows are about one person, or come from an Escalation chain that a Route or a Team names on purpose. No setting
makes them Quiet:

- a **Takeover**, which Mentions the previous Owner;
- a **Reminder** and an auto-unacknowledge, which Mention the Owner, and the one notice that stands for missed Reminders;
- a Loud Thread reply when the Owner is disabled or deleted;
- a **Page** of an Escalation chain that Mentions people, a Team or everyone in the chat.

The Owner of an acknowledgement that a change ends or returns is Mentioned on every Route too: a Reopen into
acknowledged, a rise to Urgent that removes the acknowledgement, and new Alerts that remove it. What the Loud event of
those rows decides is only whether the Destination's entries for it are Mentioned as well. In the form these rows are
the note "Pages of Escalation chains, Reminders, Takeovers and the Mention of an Owner who loses an acknowledgement are
always Loud."

### Route profiles

The profile only pre-fills the two settings of a new Route:

Loud events (`route.loud_events`)
:   Paging: all seven · Informational: **New Alert Group** only

New Alerts remove the acknowledgement (`route.new_alerts_remove_ack`)
:   Paging: off · Informational: off

On a Route made from **Informational**, a new Alert Group is Loud, and the new Alerts that join it, its Reopens into
firing and the end of its Snoozes reach the Thread Quietly. See [Route profiles](routes-and-group-keys.md#route-profiles).

### Good to know

- **The Route decides at the time of the change.** The loudness of a change is fixed when it is recorded, from the
  settings of the Alert Group's Route at that moment. A change to the Route applies to the events after it; one that was
  recorded before keeps its loudness even if its message is sent later. Saving the Route edits nothing and sends
  nothing. For an Alert Group that reaches the Destinations of its Teams, the Route is still the Alert Group's.
- **Ack timeout.** While the Route's ack timeout is off, the form shows **Ack timeout** unavailable with "The ack
  timeout is off on this Route", and keeps its value. Turning the ack timeout on ticks it, so that a Route that gains an
  ack timeout does not send Quiet notices unless you untick it.
- **Nothing else changes.** Statuses, the Destinations an Alert Group reaches, timers, Storms and Escalation chains
  behave as before. A Quiet new Alert Group still starts its Escalation chains, and Pages stay Loud.

## What Quiet means

A Quiet row of a Route is delivered as the same new Root message, Thread reply or Storm summary, Quietly:

Mattermost
:   A new post without Mentions.

Slack
:   A new message without Mentions.

Telegram
:   A new message sent with `disable_notification`.

Bridge
:   A new message with no Mentions, posted without a notification where the bridge declares `quiet_messages`.

Outgoing webhook
:   In events mode the event has `notify` false and `mentions` `[]`. In template mode `.Notify` is false.

Quiet is not silent everywhere. Telegram's `disable_notification` silences the sound but not the push, and in Mattermost
and Slack a new message notifies by each member's own settings; see [What Loud means in each
Destination](#what-loud-means-in-each-destination).

## New Alerts remove the acknowledgement

By default an Alert that joins an acknowledged Alert Group changes nothing but the list of Alerts: the change is Quiet
and the acknowledgement stays. A Route can say otherwise: tick **New Alerts remove the acknowledgement** and an
acknowledged Alert Group becomes Firing again, without an Owner, when a new Alert joins it. Use it where an
acknowledgement should not cover whatever comes next, such as on a Paging Route.

### What it does

An Alert that newly fires in an acknowledged Alert Group of the Route removes the acknowledgement. The Alert is one the
Alert Group never had, or one of its own that fires again. The change is a transition of the system: the Alert Group is
Firing without an Owner, with the reason "New Alerts arrived", and the Timeline shows it. In a messenger:

- a **Loud** Thread reply says "New Alerts arrived; the acknowledgement of {owner} is removed", lists the new Alerts and
  Mentions the former Owner, and also the entries for `new_alerts` where the Route lists **New Alerts**;
- the Root message is updated to Firing, with the buttons of that status.

The former Owner is Mentioned whatever the Route lists. The reply opens the batching window of the Thread: further new
Alerts within it go into one reply when it closes.

### The order against the rise to Urgent

The rise to Urgent is checked first. When an Alert makes the Alert Group Urgent and **A rise to Urgent removes the
acknowledgement** (`route.urgent_rise_removes_ack`) is on, which it is by default, that rise removes the acknowledgement,
with its own reason, and the new Alerts join a Firing Alert Group: they do not remove an acknowledgement a second time,
and their own row stays the Quiet one of an acknowledged Alert Group. If **A rise to Urgent removes the
acknowledgement** is off for the Route, the same Alert removes the acknowledgement as described here. See [What
critical changes](what-critical-changes.md#what-an-urgent-alert-group-changes).

### What it never does

New Alerts do not remove the acknowledgement in these cases:

- an Alert that **replaces** another one, or that **continues** an Alert that resolved: they are not new Alerts;
- new Alerts in a **snoozed** Alert Group: the Snooze stays;
- a **Reopen**: the Alert Group keeps its Owner, whatever the Route says;
- new Alerts in an [attached Alert Group](attach-and-detach.md): it follows its main Alert Group and new Alerts
  never remove its acknowledgement.

### What it starts over

It is a point at which the Alert Group becomes Firing again, like an Unacknowledge:

- the Escalation chains that apply to it **start over at step 1**, in a new start; the runs of the earlier starts stay
  stopped by the acknowledgement. Where no chain applies, the **ack timeout** starts over from the Route's value
  (`route.ack_timeout`);
- the **Reminders** of the former Owner end, and the count of unanswered Reminders that auto-unacknowledge uses goes with them;
- the Alert Group can become Unclaimed again, and its Assignees are filled in again by the Pages that follow.

What it keeps: the first acknowledgement and the time to acknowledge do not change. The next Acknowledge, by anyone,
the former Owner included, is an Acknowledge and not a Takeover, and an Acknowledge through a Notification gateway
applies again, because nobody owns the Alert Group.

### A worked scenario

The Route "payments-critical" has **New Alerts remove the acknowledgement** on, an ack timeout of 15 minutes and an
Escalation chain that Pages the on-call of the payments team.

1. At 10:00 Alice acknowledges Alert Group `#812`, which has one Alert, `HighLatency` of the service `checkout`. The
   chain stops, and Alice's Reminders are due from 14:00.
2. At 10:20 an Alert `HighErrorRate` of the service `cart` joins `#812`.
3. `#812` is Firing, without an Owner. A Loud Thread reply says "New Alerts arrived; the acknowledgement of @alice is
   removed", lists `HighErrorRate` and Mentions Alice. The Root message shows Firing with the buttons **Ack**,
   **Resolve** and the Snooze buttons.
4. The chain starts over at its first step, and pages the on-call again. Alice's Reminder of 14:00 is not sent.
5. Bob acknowledges at 10:25: he becomes the Owner, and it is an Acknowledge, not a Takeover. The first acknowledgement of
   `#812` is still Alice's, at 10:00.

On a Route without Escalation chains, step 4 is the ack timeout: the next notice comes 15 minutes after 10:20.

## What Loud means in each Destination

Mattermost
:   A Loud change is a new post with its Mentions: at the top of the attachment of a Root message or a Storm summary,
    in the text of a reply in the Thread.

    A Quiet change is an edit, or a new post without a Mention.

Slack
:   A Loud change is a new message, a Root message or a reply in the Thread, with its Mentions.

    A Quiet change is an edit, or a new message without a Mention.

Telegram
:   A Loud change is a new message, in the channel for a Root message and in the discussion group for a Thread reply.

    A Quiet change is an edit, or a new message sent with `disable_notification`.

Bridge
:   A Loud change is a new message that the bridge posts with `notify` on, with its Mentions.

    A Quiet change is an edit, or a new message that the bridge posts without a notification where it declares
    `quiet_messages`.

Outgoing webhook
:   A Loud change is an event with `notify` true (events mode), or `.Notify` true in a template (template mode).

    A Quiet change is `notify` false.

A few details:

- **Mattermost.** A reply in a Thread notifies the Thread's followers by their own settings, and a Mention makes the
  person a follower. So Quiet means "without a Mention", not "nobody is notified". A Loud Root message has its Mentions
  as the first line of its attachment, where a person's Mention, `@channel`, `@here` and `@all` notify; a push or
  desktop notification shows the summary line of the Alert Group, and an email shows no content. A Thread reply has
  its Mentions in its text. See [Who gets notified](../messengers/mattermost.md#who-gets-notified).
- **Slack.** Slack cannot send a message without a notification: whom a new message notifies depends on each member's
  settings for the channel and the Thread. So Quiet means "without a Mention", not "nobody is notified". An edit carries
  no Mention, so it drops the Mentions of the message it edits. See [Who gets
  notified](../messengers/slack.md#who-gets-notified).
- **Telegram.** `disable_notification` silences the sound but does not remove the push. Only members of the channel's
  discussion group get Thread replies, and the automatic copy of every Root message rings them, even for a Quiet one.
  Tell the people on call to join the group and mute the channel itself. See [Known limitation: Quiet Root messages ring
  the group](../messengers/telegram.md#known-limitation-quiet-root-messages-ring-the-group).
- **Bridge.** Whether the bridge can post without a notification depends on the bridge. A bridge that does not declare
  `quiet_messages` posts a Quiet message as an ordinary one, without Mentions.
- **Outgoing webhook.** Muster rings nothing itself. In events mode every event is sent, Quiet ones too, with `notify`
  telling what a person-facing system should do with it. Your receiver decides, for example, to call a phone only when
  `notify` is true. See [events mode](../outgoing-webhooks/events.md#event-names) and [Recipes](../outgoing-webhooks/recipes.md).

## Mentions

A **Mention** is a deliberate @-reference that Muster adds to a message so that a person is notified. Muster adds a
Mention only where this page says it does. Alert data never mention anyone: an `@` in a label or an annotation is
neutralized with a zero-width space, so `@channel` in a label notifies nobody.

### Whom a Loud change Mentions

Each Destination has a list of **Mention entries**: each one a target — everyone in the chat, a user, a messenger
group, a Team, or the On-call of a Team — and the Loud changes it applies to: `new_alert_group`, `new_alerts`,
`reopen`, `ack_timeout`, `snooze_ended`, `rise_to_urgent` and `storm_started`. A Destination without entries mentions
nobody. [Whom a message mentions](mentions.md) describes the entries and
[what each messenger supports](mentions.md#what-each-messenger-supports).

Some Mentions are not an entry. A **Reminder** and an auto-unacknowledge always Mention the Owner, a **Takeover**
Mentions the previous Owner, a Reopen into acknowledged Mentions only the Owner, and a rise to Urgent or new Alerts
that remove an acknowledgement Mention the Owner they removed.

### Account links

A Mention of a user needs an **Account link**: the tie between a Muster user and their account in the messenger. The
people who are Mentioned, and the Owner above all, link their accounts from their profile; see [Link your messenger
accounts](../messengers/account-links.md). Muster renders a Mention in the messenger's own form:

- Mattermost: `@username`;
- Slack: a Mention of the person's Slack account;
- Telegram: a link to the person, whose text is the display name;
- Bridge: a marker that a bridge with `native_mentions` renders as the messenger's mention and any other bridge as the
  person's name.

**A person whom a Mention entry names is mentioned only through their Account link; without one they are left out.**
So an entry that names a person, directly or as an On-call, rings their phone only once they have linked their
account. The Owner of a Reminder, an auto-unacknowledge or a Takeover, and the footer's user — the Owner, who snoozed,
who resolved — are still named by their display name as text without a link, which notifies nobody.

For an outgoing webhook, Muster does not know the receiver's markup, so the Mention is data: the event's `mentions`
list, and `.Mentions` in a template, with the target's type, id, name and login. Your receiver or your template turns
it into whatever the receiving system understands.

## Storm summaries

When many Alert Groups start at once, one Route can flood a Destination. A **Storm** is a Route creating more new Alert
Groups in one minute than its Storm threshold (`route.storm_threshold`, 20 by default). Then each of the Route's
Destinations gets one **Storm summary** instead of a message per Alert Group:

- The summary is Loud only when it first appears, and Mentions the Destination's entries for `storm_started`.
- **Urgent** Alert Groups are still posted on their own, first.
- Its updates and its final state are Quiet. When the rate has stayed below the threshold for 5 minutes
  (`delivery.storm_calm_period`), the summary shows its final state, and the Alert Groups that are still open are
  posted gradually and Quietly. Those that already resolved are not posted.
- Messengers and the template mode of outgoing webhooks follow Storms. The events mode does not: it receives every event.

## What stays fixed

A rule of thumb for on-call: the phones should ring for problems that need a human, and nothing else. Two things hold on
every Route, whatever its settings:

- **An edit never notifies anybody.** In Mattermost, Slack and Telegram an edit, even one that adds a Mention, does not
  ring a phone. So a Quiet change is an edit of the Root message or a new message without Mentions, and no setting
  turns an edit Loud. A person can acknowledge, snooze and resolve all day and the message changes under their eyes
  without a sound.
- **The rows that are about one person stay Loud.** A Takeover, a Reminder, an auto-unacknowledge and the Mention of an
  Owner who loses an acknowledgement ring on every Route, as do the Pages of an Escalation chain.

Commands, such as Acknowledge, Snooze and Resolve, are Quiet on every Route, because the person who ran them is looking.
The rest is chosen per Route and per Destination: the Route lists which of the seven Loud events ring
([Set per Route](#set-per-route)), and each Destination's Mention entries decide whom they ring.
