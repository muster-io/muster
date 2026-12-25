# Messages and templates

Muster shows every Alert Group as one **Root message** in each Destination, and edits it as the Alert Group changes.
For new Alert Groups the Organization starts with the **Compact** [Message profile](message-profiles.md).
Choose **Detailed** for more information per Alert. Use the profile editor for new designs and the controls
below for [Route labels](#labels-in-the-message), the [earlier layout](#message-layout), templates and links.

## The default message

Compact starts with a linked heading and one status emoji, Summary, Description and start time. It shows
the selected Route labels and up to five values of the label that tells the Alerts apart. See the
[comparison with Detailed](message-profiles.md#choose-a-starting-point).

**Earlier layout.** The following Telegram example and preview tabs show the default layout from 0.2.5.
Alert Groups created before activation keep their own presentation, including the status word and the
short fields. After activation, [template failures](#template-failures) follow the same rules for these
Alert Groups as for new ones.

```text
#1287 KubernetesContainerOOMKilled — 🟠 Acknowledged
Severity: warning
Route: Infrastructure
Teams: payments
Started: 2026-10-04 03:12 UTC
Container killed for memory
The container exceeded its limit.
system=kubernetes · team=payments · namespace=checkout
pod: checkout-api-5b2c1, checkout-api-7d9f4, checkout-worker-8e6a0
Acknowledged by Olga
Open in Muster · Runbook · Source
[Unack] [Resolve] [Snooze 1 h] …
```

1. **The title**: `#N` and the Alert Group's title, linked to its page, and the status as a word — Firing,
   Acknowledged, Snoozed or Resolved. The status colour stays: as the colour of the message in Mattermost and Slack,
   and as an emoji beside the word in Telegram.
2. **The fields**: Severity, the Alert Group's Severity level; Route; Teams, left out when the Alert Group has none;
   and Started, absolute in the Organization's time zone.
3. **The summary and the description**: the `summary` and `description` annotations of the first Alert that has each,
   as plain text, each left out when no Alert has it.
4. **The key labels**: the labels of the Route's [Labels in the message](#labels-in-the-message), on one line.
5. **The Alerts**, when the Alert Group has more than one: named by the label that tells them apart — the first of
   the Organization's Instance labels whose values differ (`pod`, `instance`, `container`, `endpoint` by default),
   otherwise the first label, by name, whose values differ — with up to five values (`message.compact_alerts_listed`),
   firing Alerts first and resolved ones struck through, then "…and K more".
6. **The notices** that apply, such as "Nobody has taken this" or the Reopen count.
7. **The footer**: while the Alert Group is firing and [Escalation chains](../concepts/escalation-chains.md#assignees)
   have Paged people, its Assignees, each with the Team of their chain — "Assignees: @ivan (devops), @petr (payments)",
   as Mentions where their account is linked in the Destination's Identity space and by name otherwise; after an
   acknowledgement, who acknowledged it, the Owner, named without a Team and followed by "· Escalation chains stopped"
   when the acknowledgement stopped running chains — "Acknowledged by @ivan · Escalation chains stopped"; otherwise
   who snoozed or resolved the Alert Group, or why Muster resolved it. An edit that shows the Assignees notifies nobody;
   a new message that carries them may.
8. **The buttons** of the Destination's set.
9. **The links**: "Open in Muster" first, then the runbook, the source and the links of Link rules.

Every other label and annotation is on the Alert Group page, one click away through "Open in Muster".

In the earlier layout a Route can [show other fields, hide blocks and reorder them](#message-layout).

The images below are the tabs of the Route's [preview](#what-you-can-change-and-what-you-cannot), for a firing Alert
Group of three `KubernetesContainerOOMKilled` Alerts on the Route "Infrastructure", with the Team `payments`, in
English.

**Mattermost**
:   One attachment in the colour of the status: the title of item 1 as its title, items 3 to 7 as its text with
    the links as its last line, the fields as short fields, which the attachment always draws under its text, and the
    buttons under it. A Loud message has its Mentions as the first line of the text. See [Connect Mattermost](../messengers/mattermost.md#what-muster-posts).

    ![The Mattermost tab of the preview: the title, the summary, the description, the key labels, the pods and the link Open in Muster, and under them the fields Severity, Route, Teams and Started](../assets/screenshots/configure/messages-and-templates/07-preview-mattermost.png){ .screenshot }

**Slack**
:   One attachment in the colour of the status: a section with the title, one section with the fields, a section with
    the summary and the description, the key labels as a context, a section with the Alerts and the notices, the
    footer as a context, a section with the links, and the buttons. See
    [Connect Slack](../messengers/slack.md#what-muster-posts).

    ![The Slack tab of the preview: the blocks of the message, a header with the title, a section with the fields, sections with the summary and the description, a context with the key labels, a section with the pods and a context with the link](../assets/screenshots/configure/messages-and-templates/08-preview-slack.png){ .screenshot }

**Telegram**
:   One message: the title with the status emoji beside the word, the fields as lines `Severity: warning`, then the
    items in order, with the buttons as its inline keyboard. See
    [Connect Telegram](../messengers/telegram.md#what-muster-sends).

    ![The Telegram tab of the preview: the title, the fields as lines, the summary, the description, the key labels, the pods and the link Open in Muster](../assets/screenshots/configure/messages-and-templates/09-preview-telegram.png){ .screenshot }

**A bridge**
:   The envelope of the Bridge protocol: the status with its colour and emoji, the title, the link, the buttons of the
    Destination, the same message as CommonMark in `body` — the form that a bridge renders in its messenger's markup —
    and, where available, `layout`, the same content as structured data, so that a bridge can lay it out natively without
    parsing markup. The Bridge tab shows the `layout` as JSON beside the `body`. A bridge renders either of the two;
    how, is in [Render the structured layout](../messengers/write-a-bridge.md#render-the-structured-layout), and what
    Muster posts through a bridge in [Connect a messenger through a bridge](../messengers/bridge.md#what-muster-posts).

    ![The Bridge tab of the preview: the layout as JSON beside the CommonMark body, whose length is shown against the limit that the bridge sets itself](../assets/screenshots/configure/messages-and-templates/10-preview-bridge.png){ .screenshot }

In the earlier layout, a message longer than its messenger allows — 4,096 characters in Telegram, 3,000 in
a Slack section, 16,383 in Mattermost — loses its description first, then its Alerts, then its summary,
then its key labels. The title, the status, the fields, the footer, the buttons and the link to Muster stay.
Through a bridge, the limit is the
longest `body` that the bridge declares, and the same parts go first. The `layout` that a bridge receives loses the same
parts as its `body`. With a [Message profile](message-profiles.md#change-one-part-of-a-message), the
priority of each optional block determines what Muster removes first.

In the earlier layout a **Root message** template replaces items 3 to 5, the summary and description,
the key labels and the Alerts. An **Alert line** template replaces the distinguishing label value on
each line of item 5. Muster supplies the title, fields, notices, footer, buttons and links. A bridge
receives the complete `body`. The earlier `layout` is omitted when it cannot represent the template's
output. The Bridge tab of the preview shows which representation is available.

## Labels in the message

The following controls apply to Compact's Route labels and the earlier layout. Detailed has separate
Group Labels and Common Labels. Select the appropriate block in the
[profile editor](message-profiles.md#change-one-part-of-a-message) to change just one of them.

"Labels in the message" (`route.message_labels`) chooses the labels of item 4. Choose them in **Routes → a Route →
Message → Labels in the message**: the labels are chips that you remove with their ×, and **+ label** offers the labels
**From recent Alert Groups of the Route**, each with an example value, and takes any other name you type. **Reset to
default** goes back to the computed list. Through the API, give the Route `own_message_labels: true` and its list as
`message_labels` in `updateRoute`, or `own_message_labels: false` to go back to the default. By default the list is the
Route's Group key without `alertname` and the Organization's severity label, which the field Severity already shows,
then the Team label and `namespace`; it follows the Group key and the Organization's settings until the Route has a
list of its own. The preview under the Root message shows the labels saved on the Route.

A label shows as `name=value` when every firing Alert has the same value, as `name: N values` when their values
differ, and not at all when no Alert has it. The Route suggests labels from its recent Alert Groups, each with an
example value (`listRouteLabelSuggestions`). A change of the list, or of the Group key while the list is the default,
edits the open Root messages of the Route, Quietly, to show the new labels.

For the [earlier configuration operations](message-profiles.md#open-alert-groups), a change of the Route's language, its Snooze
durations, or its Root message or line template edits the open Root messages of the Route once, Quietly; a change of the
[severity label, the Team label, the Instance labels, the time zone, the start of the working day or the first day of
the week](organization.md), or of a [Link rule or a Lookup table](#links), re-evaluates the affected content.
Only the Link rule IDs selected at creation apply to an existing Alert Group. A changed message gets a Quiet edit.

A rename of a Team edits those of the open Alert Groups that have the Team; and a new display name of a User or of a
Service account, or a new, changed or removed [Account link](../messengers/account-links.md) of a User, edits those
whose footer names them, as the Owner or as who snoozed the Alert Group, so that the footer shows the new name or
mentions them by the new link. Moving a Mattermost, Slack or Bridge Destination to another Connection edits, once and
Quietly, those of its open Root messages whose footer names a user with an Account link in either Connection, so that
the footer names them as the new Connection's messenger knows them; a move between Telegram Connections edits none. A
message a change does not alter is not edited, and none of these changes sends a new message or a Mention, with one
exception after a move: an edit goes through the new Connection to a message the old one published, so one the new
Connection cannot find is published again, Quietly, where a Mention in its footer may notify, and one it may not edit,
such as a message another Connection published, makes the Destination [Broken](../concepts/broken-destinations.md). Both
happen at an edit after any move; a move only brings them forward to its own edit, and only for the Root messages whose
footer reads otherwise.

## Edit the layout of a Route's message { #message-layout }

This is the earlier four-block editor. Use **Open Message profile for this Route** for channel-specific
settings and for repeated blocks. When a switch would change more than one block, the old API
[refuses the change](message-profiles.md#when-an-old-api-write-is-ambiguous) and points to the field.

The **message layout** of a Route chooses what the Root messages of the Route show and in which order, for every
Destination of the Route: which fields, whether the summary, the description, the key labels, the Alert list and the
other links show, and the order of the blocks between the title and the notices. An Admin edits it under **Routes → a
Route → Message → Message layout**, on a page of its own with the header "Message layout · Route {name}". Everyone with
the Permission to read Routes sees the layout, read-only; editing it needs the Permission to write Routes, and the
preview needs the Permission to preview templates. The layout is a setting of the Route only: neither the Organization
nor a Destination has one, and a Destination keeps its own Mentions and its own button set.

![The message layout editor of the Route Infrastructure: the blocks from top to bottom with their switches and the fields as chips, and beside them the preview of an Alert Group in the Mattermost tab](../assets/screenshots/configure/messages-and-templates/11-message-layout-editor.png){ .screenshot }

### The four blocks and their order

The left side, **Blocks from top to bottom**, starts with the title and the status, which is fixed, and has four
movable blocks. Each has a switch and a handle to drag it; **Move up** and **Move down** do the same from the keyboard
and on a touch screen. The blocks take any order between the title and the notices.

**Fields**
:   A list of up to 10 fields, as removable chips in their order. **+ field** offers the catalogue: Severity, Route,
    Teams, Started, **Firing / total** — the firing Alerts and all Alerts of the Alert Group, "2 / 3" — and a label by
    its name, which the menu offers from the labels of the Route's recent Alert Groups, each with an example value.
    Each field appears once. A label shows as its value, as "N values" when the firing Alerts have different values,
    and is left out when no Alert has it; Teams is left out when the Alert Group has none. A label that is a field is
    not repeated among the key labels. Above 10 fields the editor asks you to remove one first.

**Text**
:   The switches **Summary** and **Description**, both on by default, in that order.

**Key labels**
:   One switch. The labels it lists are still the Route's [Labels in the message](#labels-in-the-message), which you
    edit here, in place.

**Alert list**
:   One switch, and **Up to N values**, from 1 to 20 values; the default is the 5 of the default message, followed by
    "…and K more". The label that tells the Alerts apart stays automatic.

The switch **Other links** shows or hides the runbook, the dashboard, the source and the links of
[Link rules](#links) in the line of links, after "Open in Muster". A block that is switched off keeps its place in the
order, so that switching it on puts it back where it was.

**Reset to default** returns the layout to inheritance from its current source. A Route that
should keep its layout exactly as it is today needs it saved as its own. "Labels in the message" keep their own
setting and their own reset. Muster keeps no earlier versions of a layout: until you apply it, the editor's draft can be
dropped, and afterwards the [Audit log](organization.md#audit-log) shows the layout before the change, which you set
again by hand. **Apply to the Route** saves the layout. If a second Admin saved the Route in the meantime, the save is
refused and the editor offers **Reload the Route**, which drops your draft; leaving the page with unsaved changes asks
first. Through the API, give the Route `own_message_layout: true` and the layout as `message_layout` in `updateRoute`,
or `own_message_layout: false` to follow the default; a Route that follows the default reads back with the effective
layout and `own_message_layout: false`, so a client that sends back what it read does not turn the default into a
layout of its own.

### The blocks that always show

Some blocks have no switch, because a Root message without them cannot be acted on:

- the title with the status, first;
- the notices, such as "Nobody has taken this" or the Reopen count;
- the people and the footer — the Assignees, or who acknowledged, snoozed or resolved the Alert Group — which Pages rely
  on, so that whoever is Paged is visible;
- the buttons of each Destination's set;
- "Open in Muster".

A layout that switches off every movable block and the other links still gives a message with the title, the status,
the notices, the footer, the buttons and "Open in Muster".

In Mattermost the fields always show under the text, whatever the place of the Fields block: the attachment draws its
short fields after its text (F-148). The editor says so beside the Fields block, and the preview shows it.

### How long messages are shortened

A message longer than its messenger allows is shortened in one order, whatever the layout: the description first, then
the Alert list, then the summary, then the key labels. A block that is switched off is not rendered and is not counted
against the limit, so the same message with the description off loses its Alert list first. The fields, the notices, the
people, the buttons and the links stay; only when they cannot fit even alone do the notices go from their end, and then
the title and the footer get cut. The editor shows what a message loses in the [preview](#preview-on-real-alert-groups).

### The layout and a Root message template

A Route with its own [Root message template](#what-you-can-change-and-what-you-cannot) shows the summary, the
description, the key labels and the Alert list as one body that the template renders. While the template is set:

- the switches of those blocks do not apply, and the editor shows them as **Rendered by the Route's template**, with
  **Open the template** to its editor;
- the body takes the place of the first of the Text, Key labels and Alert list blocks in the layout's order;
- the fields, their order and the other links still follow the layout, and a line template still renders each listed
  Alert as before.

If the Root message template fails after [activation](message-profiles.md#upgrade-from-025), Muster uses
the Alert Group's pinned profile for that render. See [Template failures](#template-failures).

**Remove the template** removes the Route's Root message template in the same save as the layout, with one Audit log
row; **Keep the template** undoes the choice before you apply. A template you start from the template editor starts from
the built-in source, as always.

### A change of the layout edits the open Root messages

Applying or resetting a layout edits the open Root messages of the Route once, Quietly and as edits, like a change of
the labels: a message that the change does not alter is not edited, several saves before the edits run make one set of
edits, each edit goes through the Destination's limiter, and nothing is sent anew and nobody is mentioned. A layout
does not rewrite earlier Thread replies or change Storm summaries or whom a Loud message mentions.

### Preview on real Alert Groups

The right side renders the unsaved layout, through the same path as the messages Muster sends, against an Alert Group
that arrived, with its current status, Alerts, people, notices and links, and with the escapes of each messenger.
Nothing is sent and nothing is saved.

**The Alert Group**
:   The picker offers the Route's most recent Alert Groups, open ones first, then resolved ones within the retention of
    Alert details, each newest first, at most 20, each with its number, title, status and number of Alerts, and shows
    the first by default. **Find by number** takes an Alert Group of any Route, which then renders as if this Route had
    taken it; an Alert Group that no longer keeps its details is refused. A Route with no Alert Group renders the
    built-in example, marked **Example**, until you find one.

**The language**
:   The Route's language by default; choose the other to see the built-in texts in it.

**Buttons as in**
:   A Destination of the Route, or **The Organization's set**: the preview shows that set's buttons.

**The four tabs**
:   **Mattermost**, **Slack**, **Telegram** and **Bridge** draw the message as the messenger does. **Show the payload**
    adds the exact payload the messenger receives: the Mattermost attachment, the Slack blocks, the Telegram HTML with
    its inline keyboard, and for a bridge the `body` with its `layout` and `buttons`. A Route with its own Root message
    template or Alert line template has no `layout` for a bridge, and the Bridge tab says so.

**The length**
:   Each tab shows the length of the message as the messenger receives it, after any shortening, against its limit —
    "Length: 812 / 4,096 (Telegram)", 16,383 characters in Mattermost, "Blocks: 9 / 50 (Slack)" with 3,000 characters
    in a section, and through a bridge the longest `body` that the chosen Destination's Connection declares, or none —
    in red only when even shortening leaves it over. When Muster had to shorten the message, "Shortened: …" names what
    was cut, such as "Shortened: the description and 4 Alerts are cut".

![The preview of a long Alert Group in the Telegram tab: the message shortened, with its length against 4,096 characters and the line "Shortened: the description is cut"](../assets/screenshots/configure/messages-and-templates/12-message-layout-preview-shortened.png){ .screenshot }

**Send test message**
:   Choose a **Destination** of the Route and send the unsaved layout to it with the Alert Group shown, marked
    "🧪 Test message". The test mentions nobody, and the Route's open Root messages and its saved layout stay as they
    are. It needs the Permission to test Destinations. Outgoing webhook Destinations, which ignore the layout, are not
    offered.

A bridge that renders `layout` natively follows the same order: see
[Render the structured layout](../messengers/write-a-bridge.md#render-the-structured-layout).

## What you can change, and what you cannot

A Route keeps these templates when its Message profile changes. To compare a replacement and retire
a template separately, see [Keep a Route template](message-profiles.md#keep-a-route-template).

A Route has three templates, under **Routes → a Route → Message**. Each is **Built-in** or **Custom**.

**Root message**
:   The body of the message: items 3 to 5 of [the default message](#the-default-message), the summary, the
    description, the key labels and the Alerts. The title with the status, the fields, the notices, the footer, the
    buttons and the links always come from Muster, so no template can lose the buttons or the link to the Alert Group.
    See [Template failures](#template-failures) for what happens if the template cannot render.

**Alert line**
:   The line of each listed Alert, which then stands on a line of its own instead of the value of the label that tells
    the Alerts apart. It is also called the **Line template**.

**Ack timeout notice**
:   The reply Muster sends when nobody acknowledges an Alert Group in time.

**Language** of the same section sets the language of the built-in texts of the Route, English or Russian
(`route.language`, English by default). Times in messages are absolute and use the Organization's time zone, never
relative: see [Organization settings](organization.md#general).

Choosing **Custom** fills the editor with the source of the built-in template in the Route's language, so you start
from what people see today and edit it. Choosing **Built-in** again keeps your text until you leave the page.

Each editor has a **Preview** under it. Choose the **Sample** it renders against: a **Built-in example**, the **Recent
snapshots of this route**, or the Stored Snapshots of one Integration; and, for the other templates, the **Markup of the preview**, Mattermost,
Slack or Telegram. The preview of the Root message has the tabs **Mattermost**, **Slack**, **Telegram** and **Bridge**:
each lays out [the default message](#the-default-message) as its messenger does and shows its length against the
messenger's limit, in red when it is over; the **Bridge** tab shows the `layout` a bridge receives as JSON beside the
CommonMark body, and says so when a Route with a template of its own sends the body alone. When you save, Muster parses every template and runs it against the most recent Stored Snapshots of
the Route (up to 20, `template.dry_run_sample`, or the built-in example when there are none). A template that does not
parse, or that calls a function Muster does not have, is **not saved**: the editor marks the error at its line and
column.

The Outgoing webhook Destinations have templates of their own, written the same way: see
[template mode](../outgoing-webhooks/templates.md).

## Edit a Route's message

1. Open **Routes** and the Route, and scroll to **Message**. Choose the **Language** of its built-in texts. Each
   template shows **Built-in** or **Custom**, with its **Preview** under it.

    ![The Message section of a Route: the language English, the link Message layout, and the Root message built in, with its preview](../assets/screenshots/configure/messages-and-templates/01-message.png){ .screenshot }

2. Choose **Custom** for the template you change, such as **Alert line**, and edit the source in the editor; it starts
   from the built-in template. The **Preview** renders it as you type, against the **Sample** you choose, in the markup
   of **Mattermost**, **Telegram** or **Slack**. A Route without recent Stored Snapshots renders against the built-in
   example. [The template language](#the-template-language) lists what a template reads.

    ![The Alert line made Custom with the template pod: summary, and its preview of the built-in example](../assets/screenshots/configure/messages-and-templates/02-alert-line.png){ .screenshot }

3. Select **Save**. A template with an error is not saved, and the editor marks the error at its line and column.

To choose the fields and the order of the blocks instead, select **Message layout** in the same section:
[Edit the layout of a Route's message](#message-layout).

## The template language

Templates are Go templates, the language of Alertmanager's own templates, and run in a sandbox:

- The functions are those of Alertmanager's templates under their own names (`toUpper`, `toLower`, `title`, `join`,
  `match`, `reReplaceAll`, `safeHtml`, `stringSlice`, `date`, `tz`, `humanizeDuration`, `toJson` and more), so an
  Alertmanager template usually carries over. On top of them come the string, list, map, conversion and regular
  expression (RE2) functions of the [sprout](https://github.com/go-sprout/sprout) library, `now` and `since` from
  Muster's clock, and two Muster functions: `lookup` (see [Links](#links)) and `mention`.
- There is no function that reads the environment, files or the network; `env` does not exist. Muster has no list of
  functions in the web UI: sprout's documentation and Alertmanager's template reference are the function reference,
  and the editor names an unknown function when you save.
- Loops are capped, a template may run for 2 seconds, and the output is cut at about 50,000 characters
  (`template.output_cap`).
- A label or annotation that is not there is empty text, as in Alertmanager: `{{ .Labels.cluster }}` prints nothing
  and passes `""` to a function, so `toJson` gives `""`, not `null`. Tell a missing value apart with `if` or `or`,
  as in `{{ or .CommonLabels.team "none" }}`.

What the Root message template reads:

`.AlertGroup`
:   `Number`, `Title`, `Summary`, `Status`, `Route`, `SeverityLevel`, `Urgent`, `StartedAt`, `URL`, `ReopenCount`, `Owner`.

`.Alerts`, `.Status`, `.GroupLabels`, `.CommonLabels`, `.CommonAnnotations`, `.ExternalURL`
:   As in Alertmanager's templates. `.Alerts.Firing` and `.Alerts.Resolved` select by status.

The line template reads **one Alert** directly, as `.Labels`, `.Annotations`, `.Status`, `.StartsAt`, `.EndsAt`,
`.GeneratorURL` and `.Fingerprint`, and `.AlertGroup` as above.

Alert data is safe by construction. Label and annotation values arrive already escaped for the Destination's markup,
cut at 4 KB each (`message.value_cap`), and an `@` in them is neutralised with a zero-width space, so `@channel` in a
label notifies nobody. Links in messages are `http` or `https` only.

!!! tip "Two small examples"
    A line template that shows the pod and its summary:

    ```
    {{ .Labels.pod }}: {{ .Annotations.summary }}
    ```

    A Root message template that shows the summary and the pods that fire:

    ```
    {{ .AlertGroup.Summary }}
    {{ range .Alerts.Firing }}- {{ .Labels.pod }}
    {{ end }}
    ```

    Check both in the preview with a sample that has Alerts before you save.

### Template failures

**After Message profile activation**, the same rules apply to new Alert Groups and those created before
the upgrade. If a Route's Root message template fails, Muster renders the Alert Group's
[Pinned presentation](message-profiles.md#open-alert-groups) using its profile, then uses the minimum
message if necessary. A failure on one Alert line replaces just that line. The other Alerts keep their
successfully rendered lines. Neither failure switches the message to a list of every label.

**Before activation**, a failed Route template can bring up the **Fallback template**, which lists
the labels under Muster's heading, footer and buttons. To shorten a long message from a template,
Muster cuts the Alert list first, then the label sections. The title, status, footer, buttons and link
stay. The list shows up to 10 lines of Alerts (`message.alerts_listed`). Above that it shows the
distinct values of each label that differs and "Full list in Muster".

The Route shows **Template error** with the time and the error. The Timeline records that the fallback
was used. **Organization → System status** lists the template errors. The Internal alert
`MusterTemplateError` stays active until the last failing part renders successfully or leaves use.
See its [runbook](../operations/runbooks/MusterTemplateError.md).

## Whom a message mentions

Each Destination has a list of Mention entries, each a target and the Loud events it applies to; its **Mentions**
section edits them. [Whom a message mentions](../concepts/mentions.md) describes every entry, what each Destination
type takes, Team mentions, and why a person needs an Account link to be mentioned.

In a template, `{{ mention "all" }}`, `{{ mention "channel" }}`, `{{ mention "here" }}`, `{{ mention "owner" }}` and
`{{ mention "group" "oncall" }}` write a trusted Mention that Muster renders for the messenger. A literal `@all` written
in a template is escaped and mentions nobody.

## Links

Links to other tools come from data, not from code in a message: Link rules read Lookup tables. They appear as one line
in the message and as the **Links** block on the Alert Group page. Creating, changing or deleting a Link rule or a
Lookup table edits, Quietly, the open Root messages whose links it changes, and no other.

### Add a Lookup table

A **Lookup table** is a table of values: a key and one value per named column. Limits: 50 columns and 10,000 rows,
names and column names up to 200 characters, a description up to 2,000, a key or value up to 4,096
(`lookup_table.size_max`).

1. Open **Organization → Lookup tables** and select **Create table**.
2. Enter the **Name** that Link rules read the table by, and a **Description** if you like. Under **Rows**, name the
   first column, add more with **Add column**, and add each row with **Add row**: its **Key** and a value per column.

    ![The form of a new Lookup table: the name dashboards, the column url and the rows prod-eu and prod](../assets/screenshots/configure/messages-and-templates/03-new-lookup-table.png){ .screenshot }

3. Select **Create**. The list of Lookup tables shows the table with its number of rows.

    ![The Lookup tables: dashboards with 2 rows](../assets/screenshots/configure/messages-and-templates/04-lookup-tables.png){ .screenshot }

### Add a Link rule

A **Link rule** turns an Alert Group, or each value of a label, into a link. Its fields:

**Name**
:   Shown as the text of the link.

**Matchers**
:   Conditions on the Alert Group's common labels. A label that only some Alerts carry counts as missing. Without
    Matchers the rule applies to every Alert Group.

**Scope**
:   **Alert Group** gives one link. **Each value of label** gives one link per distinct value of a label among the
    Alerts.

**URL template**
:   A Go template. It reads `.Labels` (the common labels for the scope Alert Group, the labels of the first Alert with
    the value otherwise), `.Value` (the label's value) and the data of the Root message template. `lookup "table" key
    "column"` reads one cell and gives an empty text when the table, the key or the column does not exist. A template
    that writes nothing, or something that is not an `http` or `https` URL, gives no link.

1. Open **Organization → Link rules** and select **Create rule**.
2. Fill in the fields above. The **Preview** under the URL template shows the link that the rule makes for the
   **Sample** you choose, a built-in example or a recent Alert Group.

    ![The form of a new Link rule: the name Dashboard, no Matchers, the scope Alert Group, the URL template with lookup and its preview link](../assets/screenshots/configure/messages-and-templates/05-new-link-rule.png){ .screenshot }

3. Select **Create**. The list of Link rules shows the rule beside the built-in **Explore**.

    ![The Link rules: Dashboard and the built-in Explore](../assets/screenshots/configure/messages-and-templates/06-link-rules.png){ .screenshot }

All the Link rules of one message together read at most 100 rows with `lookup` in one render
(`template.lookups_per_render`); the 101st is a template error, and a Link rule that fails is left out of the message
and counted.

Example: a dashboard per cluster.

1. Create the Lookup table `dashboards` with the column `url` and one row for each cluster: the key `prod-eu`, the
   value `https://grafana.example.org/d/abc123/prod-eu`.
2. Create the Link rule `Dashboard`, scope **Alert Group**, with the URL template
   `{{ lookup "dashboards" .Labels.cluster "url" }}`. An Alert Group without a common `cluster` looks up an empty key
   and gets no link: a missing label is [empty text](#the-template-language).
3. The preview of the rule shows the link for a sample. Alert Groups with `cluster="prod-eu"` now carry **Dashboard**.

A rule with the scope **Each value of label** and the label `pod` can build one log link per pod:
`https://logs.example.org/search?pod={{ .Value | urlquery }}`.

Muster adds links without a rule as well: the annotations `runbook_url` and `dashboard_url`, shown as **Runbook** and
**Dashboard**, and the `generatorURL` of the first firing Alert, shown as **Source**.

The built-in Link rule **Explore** opens the query of the Alert in Grafana's Explore. It reads the Lookup table
`grafana` with the columns `address` (the address of your Grafana) and `datasource_uid`, and the key is the value of the
`environment` label, else of the `cluster` label. It cannot be deleted, renamed or given another scope; its Matchers and
URL template can be changed. A Lookup table that a Link rule reads cannot be deleted or renamed.

The API has `lookup-tables` and `link-rules` for the same: see the [API reference](../reference/api.md). A list of
Lookup tables comes at most 50 to a page (`lookup_table.page_max`), since each carries its rows.

## Thread replies

Lifecycle events that are Thread replies, such as a Takeover or a Reopen, are sent at once. Only new Alerts are
batched, by the Route's **Thread batching window** (**Routes → a Route → Delivery**, `route.thread_batching_window`, 60
seconds by default): the first new Alert is sent at once and opens the window, and the new Alerts that arrive within it
are sent as one reply when it closes. After a quiet period longer than the window, the next one is again immediate. The earlier
reply lists the first 10 new Alerts and then "…and K more" (`delivery.thread_alerts_listed`).
A [Message profile](message-profiles.md#change-one-part-of-a-message) inherits the Root message's Alert
style for replies unless you override it in the Thread settings.
