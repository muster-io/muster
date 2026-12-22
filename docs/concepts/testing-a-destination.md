# Testing a Destination

Before a Destination carries real alerts, you can check it from its page, under **Test and preview** on the tab
**Test**. There are three checks, from the smallest to the largest:

- **Send test message** sends one message and shows what it looked like. See [The Test message](#the-test-message).
- **Step-by-step test** walks one Test message through the life of an Alert Group, one step each time you ask for it,
  so that you see in the messenger every edit, Thread reply and button of an Alert Group's life. See [The step-by-step
  test](#step-by-step).
- **Escalation chains** with **Play** computes how the [Escalation chains](escalation-chains.md) that Page in this
  Destination would run, and shows the timeline at once, without sending anything. See [Play the Escalation
  chains](#play).

All three need the Permission `destinations:test`, which only Admins have, whether they come from the web UI or from an
API token. None of them changes an Alert Group.

## The Test message

**Send test message** sends one message marked "🧪 Test message", built from a source you choose: the built-in example
or one of the recent Alert Groups of the Destination's Routes. The result lists each request that Muster made, with
tokens and Secrets masked, the answer of the messenger or of your endpoint and the error class. For the built-in
example this single message uses Muster's default layout and the language of the Default route.

What the message is depends on the type of the Destination.

Mattermost
:   One Root message with the buttons of its status. Muster then presses the message's first button through the bot,
    to check that presses reach Muster: see [Presses](#presses).

Telegram
:   One channel post, Quiet, with the buttons of its status.

Slack
:   One message with the buttons of its status. A bot cannot press its own button in Slack, so the test says so and
    leaves the check of presses to you: see [Presses](#presses).

Bridge
:   One message of the kind `test`, Quiet, through the bridge.

Outgoing webhook
:   The `test` event in the events mode, the "Create" request in the template mode, or both in the mode both.

A test that succeeds in every step also ends the [Broken state](broken-destinations.md#recovery) of the Destination.
The test uses the saved settings of the Destination, so save your changes before you test them.

## The step-by-step test { #step-by-step }

The Test message shows one state. An Alert Group has many: it is created, grows, is acknowledged, reminded, taken over,
snoozed, resolved and reopened, and each change edits the Root message, adds a Thread reply, or both. The step-by-step
test shows all of them in your own channel before the first real alert does.

![The step-by-step test of the Destination infra-critical after its first step: Created, Sent; Would mention: @devops, olga (has no linked Mattermost account), payments (Team payments, the Team has no Team mention for this Connection); the request to the Mattermost server with its token redacted; the button press that reached Muster; and the buttons Next: New Alert and End the test](../assets/screenshots/concepts/testing-a-destination/01-step.png){ .screenshot }

To start it, choose the source and the **Severity level** (by default the source's), and select **Start**. The first
step, Created, is made at once. Every step after it is made only when you select **Next: {step}**: a step is never made
on its own, so you can look at the message in the messenger between steps. Each run has its own Test message, so
several runs, yours or another Admin's, may go on at once without touching each other.

The eight steps, in order:

| # | Step | Root message | Thread reply | Loud |
|---|---|---|---|---|
| 1 | Created | posted | no | by Route |
| 2 | New Alert | edited: two Alerts | yes | by Route |
| 3 | Acknowledge | edited: Acknowledged by you | no | no |
| 4 | Reminder | not changed | yes, with the buttons "Still on it" and "Unack" | yes |
| 5 | Takeover | edited: a new Owner | yes: "{new Owner} took over", would mention the previous Owner | yes |
| 6 | Snooze | edited: Snoozed | no | no |
| 7 | Resolve | edited: Resolved | no | no |
| 8 | Unresolve | edited: Firing again, with no Owner | no | no |

Each step is a valid transition of the step before it, so every message shows a state that an Alert Group can have.
That is why the **Reminder** comes right after **Acknowledge**: a Reminder goes to the Owner, and after Unresolve an Alert
Group has no Owner to remind. The end of a Snooze, an ack timeout notice and a rise to critical are not steps. The
Acknowledge is made by you, as its Owner, and the Takeover by "Example person", a name written in the message only. A
test started with a Service account's token has no Owner of its own, so there "Example person" acknowledges and "Second
example person" takes over.

The Snooze lasts the first Snooze duration of the Destination's button set, or 1 hour. A step is Loud or Quiet as the
[Loud and Quiet table](loud-and-quiet.md) says for that event; the Loud events of the source's Route decide whether
Created and New Alert are Loud, as they do for real alerts, and the Reminder and the Takeover are always Loud.

For an Alert Group, each step uses the message layout, language and Loud events of its Route. For the built-in example,
each step uses Muster's default layout. Its language and Loud events come from the first Route, by name, that names
the Destination, or from the Default route if none does.

What a step does:

- **It sends through the interactive path.** Each request goes through the Destination's own rate limiter, within
  `delivery.interactive_budget`, as a person's Command does. If a request gets no free limiter token in time, that request
  is skipped. Earlier requests of the same step may already have gone through. For example, a webhook in both modes
  may have received the event before the limit stopped the template request. Check the requests before you try again.
- **It shows its requests.** Under each step, **Request** and **Answer** are folded: the request with every token and
  Secret as `[redacted]`, the answer as plain text, and the duration and the error class.
- **A failed step stops the run.** The page offers **Try again**, which makes the same step, and **End the test**. A
  step made again starts from the state of the step before it. The first step counts as a Test message for the
  [Broken state](broken-destinations.md#recovery): when it succeeds on a Broken Destination, the Destination is healthy
  again, and when it fails the Destination stays Broken.
- **A run ends** when its last step is made, when you select **End the test**, or after an hour without a step
  (`destination_test.idle_timeout`). An idle run is ended when someone next touches it, so nothing needs to run in the
  background; a step on an ended run is refused and the page says that the test ended.

## What each step sends { #what-each-step-sends }

Each step renders and sends what delivery sends for that event to that type of Destination, with the message layout of
the source's Route (Muster's default for the built-in example) and the Destination's button set. Every Test message is
sent Quiet: whether a step is Loud decides only whom it lists after "Would mention:".

Mattermost
:   Created posts the Root message. Each later step except Reminder edits it. Thread replies are posts under the Root
    message. The first step also presses the first button through the bot.

Telegram
:   The Root message is a channel post, and a Thread reply is a message in the linked discussion group, under the
    automatic copy of the post. Muster waits for that copy within the same budget, as delivery does, and when the copy
    does not appear the reply fails as Transient. A Destination with no discussion group sends no Thread replies in
    delivery either. Skipping such a reply is expected. Muster sends new Telegram posts and replies with
    `disable_notification`, whether the step is Loud or Quiet.

Slack
:   The Root message is posted with `chat.postMessage`, edited with `chat.update` and answered in its thread. The bot
    token is masked in every request.

Bridge
:   The Root message, its edits and its Thread replies are requests of the [Bridge
    protocol](../reference/bridge-protocol.md) with the bridge's own layout and edit window. Every Test message is
    sent Quiet. Past the bridge's edit window, a step that keeps the status sends nothing to the Root message; a step
    that changes the status posts a new Root message and a pointer reply under the old one, as in delivery.

Outgoing webhook, events mode
:   One event for each step, named as delivery names it: `created`, `alerts_added`, `acknowledged`, `reminder`,
    `takeover`, `snoozed`, `resolved` and `unresolved`. Every event carries `test: true`, the number of the step, 1 to
    8, as its `sequence`, and the version 1, and is signed with the Signing secret like every event. Every event is
    Quiet, with no Mention as data, so the receiver can tell a test from a real event.

Outgoing webhook, template mode
:   The requests that the Destination's templates build for the step: "Create" for Created, "Update" for the steps that
    edit the Root message, and "Reply in thread" for the steps with a Thread reply, preceded once by "Open thread"
    when the Destination has it. The values that the extraction rules read from the answer of "Create" are kept for the
    later steps. In the mode both, the event comes first.

!!! warning "A template-mode request carries no test mark"
    The requests of the template mode are built by your own templates, and Muster adds nothing to them. A chat that
    receives them shows what looks like a real alert, to the people who read that chat. Test such a Destination against
    a chat that nobody is watching, or tell them first.

### Who would be mentioned

A Test message **mentions nobody**, but a messenger can still notify people about a Quiet message. In Mattermost
and Slack this depends on each member's settings. Telegram still delivers a push, and the automatic copy in the
discussion group can ring. See [What Loud means in each Destination](loud-and-quiet.md#what-loud-means-in-each-destination)
before you test in a live channel.

For each Loud step the result lists whom the Destination's Mention entries would mention, including people, messenger
groups, Teams, the On-call or everyone in the chat. The Reminder includes the Owner and the Takeover includes the
previous Owner whatever the entries say. No "Mention not delivered" is recorded.

In a messenger, the Test message lists only the names that would be mentioned, once each, as plain text after
**Would mention:**. If there are none, it leaves out the line. Muster adds no such line to outgoing webhook requests.

For each entry that would mention nobody, the result shows the reason in brackets, for example:

- "has no linked {messenger} account": the person has no [Account link](../messengers/account-links.md) there;
- "this Connection cannot mention it now": for example a Slack user group, when the app lacks the scope
  `usergroups:read`;
- "is not in the discussion group of the channel": a person outside the channel's discussion group, where a Telegram
  Thread reply and its Mentions stand. Muster knows this only from the last Destination check, which looks at the people
  of the Teams that name the Destination; anyone else is listed without this reason;
- "nobody is on call now", "the Team has no Team mention for this Connection", "the source has no Teams", "deleted" and
  "an example person of the test". A Team that names the Destination is listed as in the screenshot above when it has
  no Team mention there.

Use the list to fix a Mention entry or an Account link before an alert needs it.

## Presses

The buttons of a Test message are those its status shows from the Destination's button set. A press on any of them, by
anyone, **changes nothing**. Muster answers the person privately with "This is a test message; nothing was changed",
even if the person has no Account link, and the run shows it as "A press reached Muster: {person}, {button}" under the
step whose message was pressed. That is the proof that presses reach Muster from this messenger.

- **Mattermost**: the first step presses the first button through the bot. When the step says that the press did not
  reach Muster, Mattermost may not be allowed to call Muster's address: see [Let button presses reach
  Muster](../messengers/mattermost.md#let-button-presses-reach-muster) for the setting
  `ServiceSettings.AllowedUntrustedInternalConnections`. A press that reached Muster shows under the step as made by
  the bot, such as "A press reached Muster: @muster-bot, Acknowledge", and changes nothing. When the step says that
  Muster does not know the bot yet, run the Connection check and test again. Neither fails the step, and the run goes
  on.
- **Telegram, Slack and Bridge**: a bot cannot press its own button, so a person presses one in the messenger, and the
  press shows on the run. Presses of the Reminder's buttons count too.
- **Bridge**: the [Text commands](statuses-and-commands.md#text-commands) in the Thread of a Test message are answered
  and shown the same way.

## What a test never changes { #never-changes }

A run changes nothing outside itself:

- No Alert Group, Alert, Timeline entry, Note or Assignee is written, and no Page is recorded.
- It counts in no statistic, and only in the outbound request metrics `muster_client_requests_total` and
  `muster_client_request_duration_seconds`, with the client `interactive`, as the one-message test does.
- Its messages are never reconciled: delivery does not know them.
- **The Test messages stay in the Destination for good**, marked "🧪 Test message", when the run ends. Muster never
  deletes a Test message, which would be an operation outside delivery. Delete them by hand in the messenger if you
  wish.

What the test does leave is its trail in the [Audit log](../configure/organization.md#audit-log): each step that sends is
recorded as a test of the Destination, `destination.tested`, with the run and the step. A step that sent even one request is
recorded, including when the limit stopped a later request. A step that sent nothing is not recorded. Playing the Escalation chains sends nothing and is not recorded.

## Play the Escalation chains { #play }

The part **Escalation chains** of the Test tab answers a different question: if an alert like this stayed firing and
nobody acknowledged it, whom would the chains Page, where, and when? It takes the source chosen above it and a
**Severity level** of its own, whether or not a test run is going on.

![The Escalation chains of the Destination infra-critical played for critical from Saturday at 03:00: devops would Page ivan at +0 min and call him through Phone gateway at +10 min, payments skips its first step outside Working hours and would Page petr importantly, with Page not delivered because petr has no linked Mattermost account, and at +25 min the chains have run out: Unclaimed](../assets/screenshots/concepts/testing-a-destination/02-chains-timeline.png){ .screenshot }

**Which chains are offered.** Muster checks the chains of the Routes that name this Destination. If the source's Route
delivers to Teams and runs their chains, Muster also checks the chains of the Teams that name this Destination.
For the built-in example, the first Route by name that names this Destination decides. If no Route names it directly,
the Teams' chains are considered when at least one Route delivers to Teams and runs their chains.
Each offer names the Route or Team and the Destinations its Pages would reach. Only chains that would Page in this
Destination at the chosen Severity level are offered. A chain that only calls through a gateway, only sends to a webhook
or Pages only in other Destinations is left out.

**All chains** plays each distinct chain once, even if several Routes or Teams name it. When several Routes offer the
same chain, Muster uses the source's Route if it is among them, otherwise the first of those Routes. If more than 50
distinct chains would be played, choose which chains to play.

**The start.** **Now** starts at the business clock's now. **A date and time** starts then, in your time zone, so that
you can check a night, a weekend or a Shift change: a chain limited to Working hours, or an On-call Schedule with a gap,
behaves at that time as it will then.

**The timeline.** Select **Play**, and the timeline appears at once, without waiting, as moments from the start: "+0
min", "+10 min", "+1 h 5 min". Overlapping chains stand on one timeline, each line naming its chain and step number. A
line says:

- **would Page** whom, normally or importantly: the On-call of a Schedule at that moment (with its Team and Schedule),
  chosen people, a Team or everyone in the chat, and in the Threads of which Destinations, naming every Destination of the
  chain and not only this one;
- the actions of each person's [Notification rule](notification-rules.md), each with its own waits, so that a person
  with "mention, wait 5 minutes, mention" has two lines. **would mention** is such an action, and **would call** {person}
  **through** {gateway} is a call, written without the contact;
- **would send a direct message to @petr in Telegram** for a [direct message](notification-rules.md#direct-messages).
  An unreachable link shows its previous refusal because the next Page still tries it. A deleted link or an
  Organization with direct messages turned off skips the action and shows why. Other actions still appear.
- **skipped**, with the reason: only during Working hours, not for this Severity level, a gap in the Schedule, a gateway
  that is gone, no confirmed contact, a person who is a Viewer or is disabled;
- **Page not delivered**, in the colour of errors, for a person whom a Page would not reach, with the reason, such as
  "@petr has no linked Mattermost account". The first Mention of a Page and its "Page not delivered" stand in one line;
- **repeats**: a chain that repeats stands once, with the count of the passes after the first folded in its line, up to
  the 4,020 steps that a run makes, and a note says when a chain repeats without end until that limit stops it;
- **would send** `escalation_webhook` to {Destination}, for a webhook step;
- **Unclaimed**, the moment the Alert Group would become [Unclaimed](escalation-chains.md#unclaimed) when every chain has
  run out, or when the limit of steps ends the chains.

**It only computes.** Playing sends nothing through a messenger, a webhook or a gateway, writes no run, records no Page,
makes no Assignee and counts in no metric. It posts nothing in the Thread of any Test message. It moves no clock, not
the business clock and not the development clock: its moments are the start plus the waits. It reads the chains,
Schedules, Notification rules, Account links and contacts **as they are when you play**, all read at one moment, so
change one and play again. The timeline is shown only on the page, and it is gone when you leave.

"Play" is a way to check the configuration and not a run of a chain: a real run starts only on a real Alert Group, as
[Escalation chains](escalation-chains.md#when-chains-run) describes.
