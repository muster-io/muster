# Organization settings

The **Organization** is the owner of all Users, Routes and data in Muster; there is one. Its settings change behaviour
for everyone, so only Admins open them: choose **Organization** in the main navigation, then a page of its
sub-navigation. Every change is recorded in the Audit log (**Organization → Audit log**) with a before and after, and two Admins
editing the same page do not overwrite each other: the second save is refused with "Someone else changed these settings.
Reload to see them.", and you
reload and apply your change again.

The defaults below are what a new installation has.

## General

**Organization → General**

**Name** (`organization.name`, `Muster`)
:   The name of the Organization.

**Time zone of messages** (`organization.time_zone`, `UTC`)
:   The time zone of every time in a message in a messenger. It is `UTC` until you change it, so a new installation
    shows times such as "started 07:12" in UTC. Times in messages are absolute, never "5 minutes ago". Each User sees the
    web UI in their own time zone, which they set in their profile. A change edits every open Root message once, as an
    edit that notifies nobody, so that its start time is in the new time zone: within seconds on a small installation,
    over minutes on one with many open Alert Groups, as the messengers' rate limits allow.

**Start of the working day** (`organization.workday_start`, `09:00`) and **First day of the week** (`organization.week_start`, `monday`)
:   The Snooze presets "Until tomorrow 09:00" and "Until Monday 09:00" end at this time of day and on this day, in the
    time zone of the person who snoozes. A change applies to Snoozes set afterwards; a Snooze already set does not move.
    The open Root messages are edited once, as edits that notify nobody, so that their preset buttons show the new
    labels. See [statuses and commands](../concepts/statuses-and-commands.md).

**Team label** (`organization.team_label`, `team`)
:   The label whose value names the Team of an Alert, by the Team's slug. It cannot be a label that an Internal alert
    sets itself, such as `alertname` or `team_id`. A new Team label evaluates the firing Alerts of open Alert Groups
    again and only adds Teams to them. See [Which Alerts belong to a
    Team](../concepts/teams.md#which-alerts-belong-to-a-team).

**Working hours** (`organization.working_hours`: Monday to Friday, from the start of the working day to `18:00`)
:   The days (`organization.working_days`) and the end of the working day (`organization.workday_end`) of the
    Organization's Working hours, which every Team without its own follows; the start is the **Start of the working
    day** above. An end that is not later than the start is refused. See
    [Working hours](../concepts/teams.md#working-hours).

1. Open **Organization**; **General** opens first.
2. Change the **Name**, the **Time zone of messages** — type in **Search time zones** to narrow the list —, the **Start
   of the working day** or the **First day of the week**, and select **Save**. "Saved." confirms it.

    ![Organization → General: the time zone Asia/Tokyo and the working day starting at 08:30, saved](../assets/screenshots/configure/organization/01-general.png){ .screenshot }

## Severity levels

**Organization → Severity levels**

Alerts say how bad they are in a label. Muster turns its values into three **Severity levels**: critical, warning and
info.

**Severity label** (`organization.severity_label`, `severity`)
:   The label that carries the severity.

**Mapping** (`organization.severity_mapping`)
:   Values of that label and their level. By default `critical` is critical, `warning` is warning, and `info` and `none`
    are info. A label that is missing counts as info; any other value counts as warning and is shown as received.

**Emoji and colours** (`organization.severity_styles`)
:   The emoji and the colour of each level: critical 🟥 `#d32f2f`, warning 🟧 `#f57c00`, info 🟦 `#1976d2`.

**Values seen** (`organization.severity_values_window`, the last 14 days)
:   The values of the severity label that arrived, with their counts. A value with no mapping is marked "No mapping —
    counts as warning" and has a **Map** action. If your alerts use `P1` and `page`, map them to critical here.

1. Open **Organization → Severity levels**.
2. Under **Mapping**, select **Add value**, enter the value, such as `P1`, and choose its level; or select **Map** next
   to a value under **Values seen**. Select **Save**.

    ![The Mapping of the Severity levels with the value P1 mapped to critical](../assets/screenshots/configure/organization/02-severity-levels.png){ .screenshot }

## Alert handling

**Organization → Alert handling**

**Default Message profile** (`organization.default_message_profile_id`)
:   Compact on a new installation and after upgrading. Choose Detailed to show all differences per Alert.
    Review the Routes that will follow, keep a choice or pin the previous default before you confirm.
    A Team-owned profile is available only to Routes owned by that Team.

**Status styles** (`organization.message_status_styles`)
:   Set one emoji and a six-digit hexadecimal colour for each of Firing, Acknowledged, Snoozed, Resolved
    and Storm. The emoji appears once in the heading. Mattermost and Slack also use the colour.

**Excluded labels** (`organization.message_label_exclusions`)
:   Enter exact names or patterns with `*`. Start with an empty list to add no exclusions. Individual
    blocks may override these choices. A template or an API response can still show the values.

These settings affect new Alert Groups. See [Message profiles](message-profiles.md) for the upgrade,
the effect of a change on each Route and the separate rules for older configuration edits.

**Instance labels** (`organization.instance_labels`, `pod`, `instance`, `container`, `endpoint`)
:   A new Alert that differs from a firing one only in these labels is a **Replacement**: it stays in the same Alert
    Group, and the Timeline names the label that changed.

**Buttons of Root messages** (`organization.buttons`, all)
:   Which buttons the Root messages of every Destination show, unless a Destination has a set of its own: **All buttons**,
    the default, or **Only the buttons I tick**, with a tick box for **Acknowledge** (which brings **Unack** with it),
    **Resolve**, each Snooze duration of your Routes and both Snooze presets. **What a Root message shows** lists the
    buttons of a firing and of an acknowledged Root message and follows each tick box. Hidden actions stay in Muster
    and in the Text commands of Bridges. See [Button sets](../concepts/statuses-and-commands.md#button-sets).

**Default notification rules** (`organization.notification_rules`, normal a Mention; important a Mention, a wait of 5
minutes and a Mention)
:   The [Notification rules](../concepts/notification-rules.md) of every User who follows the Organization's, in words.
    **Edit sequences** opens the [editor of sequences](../concepts/notification-rules.md#editor) for an Admin with
    `organization:write`, with its checks, warnings and preview; a call is offered through any Notification gateway,
    since the Organization has no contacts, and the editor says "Users who follow these rules follow a change at
    once.". The rules have their own **Save**, outside the form above it, and a save of them is recorded as
    `organization.updated`. When the Organization's settings are managed by the Terraform provider, the warning at the
    top of the page stays shown while you edit, and the save succeeds and keeps the mark. A Responder cannot open the
    page, and the API refuses their change of the Organization with `403`.

From 0.2.0 the page has no **Critical is Urgent** switch: an Alert Group is
[Urgent](../concepts/routes-and-group-keys.md#urgent) exactly when its Severity level is critical.

Changes to Severity levels and Instance labels apply to Alerts evaluated from then on. Open Alert Groups keep their
status. A change of **Buttons of Root messages** updates the open Root messages of the Destinations that follow the
Organization, as edits that notify nobody. So does a change of the severity label, the Team label or the Instance labels
for every open Root message, which shows them in its
[key labels and Alerts](messages-and-templates.md#the-default-message): each is edited once, and one that the change
does not alter is left as it is. The edits arrive within seconds on a small installation and over minutes on one with
many open Alert Groups, as the messengers' rate limits allow. A Destination sends the edits of Urgent Alert Groups right
after their Root messages and the edits that Alerts and Commands make to them, and before anything about the other Alert
Groups, so the Root message of an Urgent Alert Group waits for work that is not Urgent at most one batch of it, about
ten calls. Thread replies, Urgent or not, come after the Root messages and the edits that Alerts and Commands make of
both: a reply waits for that work due before it in the Destinations whose rate limit has room. Once a Destination's rate
limit is used up, Muster leaves the rest of its messages for a fraction of a second, so a backlog in one Destination
holds up the others by about one batch of ten calls, not by its size. The edits of the other Alert Groups come last:
they never hold up the Root messages of new Alert Groups, the edits of Root messages that Alerts and Commands make, the
Thread replies, such as the one about new Alerts, or the events of outgoing webhooks. A Destination sends those first,
for as long as they use up its rate limit, and these edits with the rest; none is dropped. Alert Groups that keep
flapping can hold them up for a long time: a Telegram chat takes 10 calls a minute, and an Alert Group that resolves and
opens again takes up to four of them, a Root message edit and a Thread reply each time, so about three such Alert Groups
a minute leave nothing for these edits until they calm down.

1. Open **Organization → Alert handling**.
2. Change the **Instance labels**: **Add label** adds one, the × next to a label removes it.
3. Under **Buttons of Root messages**, choose **Only the buttons I tick** and untick what the Root messages should not
   show, such as **Resolve**. Select **Save**.

    ![Organization → Alert handling: Buttons of Root messages with Only the buttons I tick chosen and Resolve unticked](../assets/screenshots/configure/organization/03-alert-handling.png){ .screenshot }

### Direct messages { #direct-messages }

On **Organization → Alert handling**, **Direct messages** (`organization.direct_messages`) is on by default.
With `organization:write`, an Admin can clear it and **Save**. Turn it off if alert titles must stay out of
personal chats. The title can contain Group key values such as `cluster=prod, namespace=payments`, and the
messenger and the person's devices can keep the text after Muster removes the Alert Group.

The Audit log records the setting change. While it is off, the editor disables **Direct message**. A stored
action stays in the person's [Notification rules](../concepts/notification-rules.md#direct-messages) and is
skipped with `direct_messages_disabled`. Make sure the rules can still reach people by Mention or call. Turning
the setting back on lets stored actions run again. The setting applies to Pages only. Account link codes still
work. The Organization's default rules cannot include direct messages even when the setting is on.

## Security

**Organization → Security**

**TOTP required** (`organization.totp_required`, **Nobody**)
:   **Nobody**, **Local users** (Users who sign in with a password) or **Everyone** (OIDC users too). A person the
    policy covers who has no TOTP sets it up right after their next sign-in. See [TOTP](../sign-in/totp.md).

**Token grace for OIDC users without an offline token** (`auth.oidc_token_grace`, 7 days)
:   Applies to Users who sign in through OpenID Connect when the identity provider granted no offline token. Their
    Personal access tokens work while their last OIDC sign-in is no older than this; after that they get `401` with the
    code `oidc_recheck_required` until the person signs in through OIDC again. Service account tokens are not affected.
    See [API tokens and automation](api-tokens.md).

1. Open **Organization → Security**.
2. Choose who must have TOTP under **TOTP required**, and change the **Token grace for OIDC users without an offline
   token (days)**. Select **Save**.

    ![Organization → Security: TOTP required for nobody and a token grace of 14 days, saved](../assets/screenshots/configure/organization/04-security.png){ .screenshot }

## Outbound addresses

**Organization → Outbound addresses**

The **Outbound address policy** (`organization.outbound_policy`) says which network addresses Muster may call:
Destinations, Connections, the identity provider, proxies and the outgoing heartbeat. The check runs after the name is
resolved, so a name that points at a blocked address is blocked.

- **Standard** (the default) allows private addresses and blocks loopback.
- **Strict** allows only public addresses and the entries you allow.

**Allowed** and **Denied** (`organization.outbound_allowed`, `organization.outbound_denied`, both empty) take a network
such as `10.0.0.0/8`, an address, a host name or a domain such as `*.example.org`. A denied entry always wins. Some
addresses are always blocked and no allowed entry opens them: link-local, cloud metadata, unspecified and multicast
addresses. A chat server on the loopback address, for one, needs `127.0.0.0/8` in **Allowed** under Standard.

1. Open **Organization → Outbound addresses**.
2. Choose the **Outbound address policy**. Add entries with **Add allowed entry** and **Add denied entry**, and remove
   one with the × next to it. Select **Save**.

    ![Organization → Outbound addresses: the policy Standard, with 127.0.0.0/8 and 10.20.0.0/16 allowed](../assets/screenshots/configure/organization/05-outbound-addresses.png){ .screenshot }

The screenshot is of a development installation, whose test chat servers listen on the loopback address.

## Retention

**Organization → Retention**

**Stored Snapshots (days)** (`retention.stored_snapshots`, 14)
:   Snapshots kept as received, for debugging, previews and replay.

**Alert details (days)** (`retention.alert_details`, 90)
:   Alerts inside Alert Groups, Timeline entries, delivery events, the steps of the runs of
    [Escalation chains](../concepts/escalation-chains.md#when-chains-run) and the delivery state of each Destination.
    Never Notes.

**Alert Group summaries (days)** (`retention.alert_group_summaries`, 730)
:   The summary row of an Alert Group, with its Notes, and the calls through Notification gateways about it.

**Audit log (days)** (`retention.audit_log`, 365)
:   Who changed or did what.

Each period is 1 to 36,500 days. The summaries must be kept at least as long as the details, because details go first;
a save that breaks this is refused (`retention_order`).

1. Open **Organization → Retention**.
2. Enter the number of days of each period and select **Save**.

    ![Organization → Retention: Stored Snapshots kept 30 days, the other periods at their defaults, saved](../assets/screenshots/configure/organization/06-retention.png){ .screenshot }

## Audit log

**Organization → Audit log** (Admins only) records who changed or did what, newest first, for the last 7 days by
default: the time, the actor with the token or the Transport it acted through, the action, the resource and the changes
with their values before and after. Secrets show only that they changed. Entries are kept for `retention.audit_log`
days, as [Retention](#retention) sets.

1. Open **Organization → Audit log**.

    ![The Audit log: the newest entries, changes of the Organization and of its outbound address policy by admin through the web UI](../assets/screenshots/configure/organization/07-audit-log.png){ .screenshot }

2. Narrow it with the filters: **From** and **To**, the **Actor**, the **Action**, such as `organization.updated`, and
   the **Resource type**, such as `organization`; select **Apply**, and **Clear filters** to see everything again. The
   filters are kept in the address, so a link to a filtered list can be shared.

    ![The Audit log filtered by the resource type organization](../assets/screenshots/configure/organization/08-audit-log-filtered.png){ .screenshot }

3. Read the changes of an entry in its **Changes**: each field with its value before and after.

    ![One entry of the Audit log: the time zone of messages changed from UTC to Asia/Tokyo and the start of the working day to 08:30](../assets/screenshots/configure/organization/09-audit-log-entry.png){ .screenshot }

## Elsewhere

Other Organization pages have their own guides: **Keyring** in [Key rotation](../operations/key-rotation.md), **Outgoing
heartbeat** (`outgoing_heartbeat.url`, unset) in [Outgoing heartbeat](../operations/outgoing-heartbeat.md), **Lookup
tables** and **Link rules** in [Messages and templates](messages-and-templates.md#links), and **System status** in
[Monitoring](../operations/monitoring.md#system-status).

## The API

`GET /api/v1/organization` reads the Organization and its `ETag`; `PUT /api/v1/organization` replaces the fields above
with `If-Match` set to that ETag, as [API tokens and automation](api-tokens.md#conventions) shows. The fields are
`name`, `time_zone`, `workday_start`, `week_start`, `severity_label`, `severity_mapping`, `severity_styles`,
`critical_is_urgent` (ignored from 0.2.0, and always read as `true`), `instance_labels`, `outgoing_heartbeat`
(required, with `proxy`, whose `enabled` is
required; `url` is write-only and kept when omitted), `retention` (`stored_snapshots_days`, `alert_details_days`,
`alert_group_summaries_days`, `audit_log_days`), `totp_required` (`nobody`, `local_users` or `everyone`) and
`oidc_token_grace_seconds`. The outbound policy is `GET` and `PUT /api/v1/organization/outbound-policy`, and the values
seen are `GET /api/v1/organization/severity-values`. Reading the Organization needs any sign-in; reading the outbound
policy and the values seen needs `organization:read`, and changing anything needs `organization:write`; only the Admin
Role holds both. `workday_start` and `week_start` are optional on an update.
