# Notification rules

A **Notification rule** says how a Page reaches a person. Every User has two: the **normal** rule and the
**important** rule. A rule is a short sequence of actions:

- **Mention**: a Thread reply that mentions the person;
- **[Direct message](#direct-messages)** from the bot to one linked account.
- **Call**: a call through a [Notification gateway](../messengers/notification-gateways.md) to the person's confirmed
  contact there;
- **Wait**: a pause of whole minutes before the next action.

Actions without a wait between them happen at the same moment. An
[Escalation step](escalation-chains.md) decides whom to Page and when; the rule decides how, and
[How an alert reaches people](how-an-alert-reaches-people.md) shows the two working together. The rules are read and
changed through the API under `/api/v1/me/notification-rules` and `/api/v1/users/{user_id}/notification-rules`, listed
in the [API reference](../reference/api.md).

## Normal and important

The Organization sets the default rules, the field `notification_rules` of the Organization
(`organization.notification_rules`):

- **normal**: a Mention;
- **important**: a Mention, a wait of 5 minutes and a second Mention.

An Admin changes them on **Organization → Alert handling** with the [editor of sequences](#editor), or through the API
with `updateOrganization`, with the same checks; the change is recorded in the Audit log as `organization.updated`, at
`/notification_rules/normal` and `/notification_rules/important`. A call in the Organization's rules needs only an
existing Notification gateway.

A personal rule has at least one Mention, direct message or call and at most 10 actions, and a wait lasts from 1 to 60 minutes
(`notification_rule.limits`). The API gives a wait in seconds, `wait_seconds`, a multiple of 60 from 60 to 3600: a wait
of 5 minutes is `{"kind": "wait", "wait_seconds": 300}`. A rule outside the limits is refused with `422`: `out_of_range`
at the rule for more than 10 actions or at its `wait_seconds` for a wait such as 90 or 3660, and `required` at the rule
when it has no action that Pages. The Organization's rules need a Mention or call.

A call names its gateway with `gateway_id`, which may be left out while only one Notification gateway exists. A call
whose gateway is deleted later, or at which the person no longer has a confirmed contact, stays in the rule: a read
shows it with `available` false and `unavailable_reason` `gateway_deleted` or `no_confirmed_contact`.

## The switch

Each person's rules are in one of four states. The switch "Also call through the Notification gateway" chooses among
the first three:

`organization`, "As in the Organization"
:   The default. The person follows the Organization's current rules: when an Admin changes them, the change reaches
    the person at once.

`call`, "Call"
:   The Organization's rules as they were when the person chose "Call", with a call through the gateway at the start
    of the important rule, at the same moment as its first action. With the default rules, the important rule becomes
    a call and a Mention, a wait of 5 minutes and a Mention; the normal rule stays a Mention. When the Organization's
    important rule already calls through that gateway, nothing is added.

`no_call`, "Don't call"
:   The Organization's rules as they were when the person chose "Don't call", without any call. A rule left without a
    Mention gets one in place of its first call and keeps its waits.

A later change of the Organization's rules does not reach a person in "Call" or "Don't call": they keep the rules of
the moment they chose. "Reset to the Organization's rules", `resetMyNotificationRules`, returns a person to "As in the
Organization".

"Call" needs a Notification gateway and a confirmed contact of the person there
([Contact for calls and SMS](../messengers/notification-gateways.md#contact-for-calls-and-sms)). With contacts at
several gateways, `gateway_id` names the one; without it the answer is `422` `required` at `/gateway_id`. While no
gateway exists the answer is `422` `gateway_required`, and for a gateway without the person's confirmed contact
`contact_required`.

A person changes their own rules from their web session only: a Personal access token gets `403`
(`session_required`) on `/me/notification-rules`. An Admin sees and changes any User's rules with
`getUserNotificationRules` and `updateUserNotificationRules`, by session or token, except their own, which they change
from their web session. Every change is recorded in the Audit log as `notification_rules.updated` with a before/after
diff of the state, the gateway and both rules. A change needs `If-Match` with the ETag of the last read, and a stale
one gets `412`.

## Custom rules

The state `custom` takes any normal and important rule within the limits, through the API:

```json
{
  "state": "custom",
  "normal": [{"kind": "mention"}, {"kind": "wait", "wait_seconds": 600}, {"kind": "mention"}],
  "important": [{"kind": "mention"}, {"kind": "call", "gateway_id": "CN0000000000G1"}]
}
```

A call in a person's custom rules needs their confirmed contact at its gateway (`contact_required` at the action), and
a call while no gateway exists is `gateway_required` at the action. Custom rules stay as they are when the
Organization's rules change. "Reset to the Organization's rules" brings back "As in the Organization".

Deleting a User deletes their rules. How the rules run when an Escalation step Pages a person is described below.

## The editor of sequences { #editor }

**Edit sequences**, next to the rules in words in **Profile → Personal notification rules** and, for an Admin, on a
User's page, opens the editor of both rules together: **Normal** and **Important**, each starting from the sequence in
effect — the Organization's rules, those of "Call" or "Don't call", or the custom ones. The switch "Also call through
the Notification gateway" stays as the short way for the common case.

Each rule is a list of actions, and each action has its kind:

**Mention in the Thread**
:   A Thread reply that mentions the person.

**Direct message**
:   Choose the [Account link](../messengers/account-links.md#direct-messages) for the bot to use. With one available
    link the editor selects it. With several, choose the messenger and, where needed, the Connection. A stored
    action keeps its link even if you link another account later. Only personal rules offer this action.

**Call through a Notification gateway**
:   A call to the person's confirmed contact at a gateway. With more than one gateway, **Call through** chooses it.

**Wait**
:   A pause of whole **minutes** before the next action.

**Add action** below a rule adds an action at its end, and the **Add action** of an action adds one right after it; a
new action is a Mention; its select changes its kind. **Move up** and **Move down** move an action, **Remove** removes
it. These are buttons, which work from the keyboard and on a phone: the editor offers no dragging. Actions without a
wait between them happen at the same moment and are marked as one: the first says when, such as "At once" or "After
3 min", and the others "at the same time".

The editor checks each rule as the API does (`notification_rule.limits`), while you edit:

- at most 10 actions, waits included: at 10, **Add action** is unavailable with "A rule has at most 10 actions, waits
  included.";
- each wait a whole number of minutes from 1 to 60: "A wait is 1 to 60 minutes." at the wait;
- "A rule needs a Mention, a direct message or a call." under a personal rule with only waits. The Organization's
  editor still says "A rule needs a Mention or a call."

A problem shows at its action or rule, and **Save** stays unavailable while one remains, with "Fix the problems shown
above to save.". A refusal of the server shows at the same places. Two things are allowed, as the API allows them and
rules already stored may have them, but warned about at the action: "A wait at the end does nothing", and "Two waits in
a row add up", with **Merge the waits**, which makes one wait of their sum when it is at most 60 minutes: waits of 20
and 30 minutes become one of 50. A warning never keeps **Save** unavailable.

Under each rule, "What happens when you are Paged importantly" (or normally) previews a Page of that rule, from the
moment an Escalation step Pages you: each moment, "At once" or "After N min", with what is made then — a Mention in the
Thread, a direct message in Telegram, a call to your contact, masked, through its named gateway, or the same again — and then "Stops as soon as
someone acknowledges, snoozes or resolves the Alert Group, or the chain stops or starts over". The preview follows
every change at once. The important rule Mention, a wait of 3 minutes, a call through the gateway "Phone gateway", a
wait of 10 minutes and a second call reads:

- At once: a Mention in the Thread
- After 3 min: a call to +7 900 *** ** 00 through Phone gateway
- After 13 min: the call again

![The editor of the profile: the normal rule a Mention, the important rule a Mention, a wait of 3 minutes and a call through Phone gateway, with the preview of each](../assets/screenshots/concepts/notification-rules/01-editor.png){ .screenshot }

### Saving

**Save** stores both rules as custom, `updateMyNotificationRules` with the state `custom`, and **Cancel** leaves them
as they were. From "As in the Organization", "Call" or "Don't call", **Save** stores the rules as custom even when you
changed nothing in them, since their state changes; custom rules saved unchanged send nothing, and the editor just
closes. Custom rules do not follow later changes of the
Organization's rules, even when you save rules equal to the Organization's: before the first save of rules that
follow the Organization, the editor says "Your rules will no longer follow the Organization's rules. 'Reset to the
Organization's rules' brings that back.", and while the edited rules equal the Organization's current ones, "These are
the Organization's rules. Saved here, they will no longer follow its changes." with **Reset to the Organization's
rules** beside **Save**. That button, in the editor or under the rules in words, returns you to "As in the
Organization". When the rules changed in another tab since the editor opened, **Save** answers "The rules changed in
the meantime. They are shown as they are now; try again.", shows the current rules in words, and keeps your edits;
**Save** again stores them. Leaving the page with unsaved edits asks "Leave without saving?" first.

### Calls in the editor

A call is offered only while a Notification gateway exists, and only through a gateway at which the person has a
confirmed contact. The other gateways are listed as unavailable, in the profile with "Confirm your contact for calls and
SMS below first." and on a User's page with "{name} has no confirmed contact for calls and SMS.". Without any gateway
the action reads "Unavailable: a Notification gateway is needed (a bridge for calls and SMS)". A stored call whose
gateway was deleted reads "unavailable: the Notification gateway was deleted", and one whose contact is gone reads the
contact text; such a call may stay, since a save keeps as many calls through that gateway as the stored rules have, or
be removed, and its preview reads "a call that reaches nobody: …". Rules that follow the Organization's are not the
person's own: there, a call at a gateway where the person has no confirmed contact is a problem until it is removed.

### A User's rules

An Admin (`users:write`) opens **Edit sequences** on a User's page and edits that User's rules with the same editor,
which names them — "What happens when {name} is Paged importantly" — and saves through `updateUserNotificationRules`.
The User is not notified; their profile shows the rules as custom, and the Audit log records `notification_rules.updated`
with the diff of both rules. Viewers and Responders cannot open a User's page, and the API refuses their requests for
another User's rules with `403`.

The Terraform provider manages only the Organization's default rules, never a person's or a User's, so neither editor
shows a "Managed by" mark.

### The Organization's default rules

On **Organization → Alert handling**, an Admin with `organization:write` opens **Edit sequences** under **Default
notification rules**: the same editor, with its checks and warnings, for the rules every User in the state "As in the
Organization" follows. A call is offered through any Notification gateway, since the Organization has no contacts,
and names its gateway in the preview, "What happens when someone who follows these rules is Paged importantly". The
editor says "Users who follow these rules follow a change at once.": **Save** stores the rules as a change of the
Organization's settings, `updateOrganization` with `If-Match`, recorded in the Audit log as `organization.updated`, and
the Users who follow them read the new rules at once. The version covers every setting of the Organization, so a
change of another one meanwhile answers "The rules changed in the meantime…" with your edits kept. When the
Organization's settings are managed by the Terraform provider, the page's warning "This organization is managed by
terraform. Changes you save here are undone by the next run of terraform: change its code instead." stays shown while
you edit; the save succeeds and keeps the mark. A Responder cannot open the page.

![The editor of the Organization's default rules on Organization → Alert handling: the normal rule a Mention, the important rule a Mention, a wait of 5 minutes and a Mention, the preview of each for someone who follows these rules, and the note that Users who follow these rules follow a change at once](../assets/screenshots/concepts/notification-rules/02-organization-editor.png){ .screenshot }

## In the web UI

In **Profile**, the section **Personal notification rules** shows "Normal" and "Important" each in words, as the
person's own sequence — "a Mention in the Thread of the Root message" for the normal rule with the default rules — with
the switch "Also call through the Notification gateway":
"As in the Organization", "Call" and "Don't call", the contact a call goes to ("to +10000000001") and, with several
gateways, "Call through" to choose one. Without a confirmed contact the section says "Confirm your contact for calls
and SMS below first.", and without a gateway "Unavailable: a Notification gateway is needed (a bridge for calls and
SMS)". Custom rules show as "These rules are custom: they were set by you, through the API or by an Admin.", since you
may have set them yourself in the [editor](#editor), and **Reset to the Organization's rules** brings back the default.
An Admin sees and changes the rules of any User on the User's page, where custom rules read "These rules are custom:
they were set by {name}, through the API or by an Admin.". **Edit sequences** opens the [editor of
sequences](#editor) in both places.
**Linked accounts** lists your accounts and shows [past refusals](../messengers/account-links.md#direct-messages).
Open **Edit sequences** to see which links you can choose for a new **Direct message** action. For example,
a bridge that sends Account link codes may lack support for Pages.

## With the steps of a chain

An [Escalation step](escalation-chains.md#steps) that Pages people — "Page the On-call of a Schedule", "Page people" —
Pages each person by their own rule, the one named by the step's importance: `normal` or `important`. The step
decides whom and when; the person's rule decides how and how often. A step "Page the whole Team" Pages nobody by a
rule: it writes the Team mention, or the word for everyone in the chat, once. A step "Call through a Notification
gateway" calls the persons it names through its gateway, whatever their rules say.

The rule belongs to the Page that started it, and stops with it. It stops when the Alert Group is acknowledged,
snoozed or resolved, and when its chain starts over; a Mention, direct message or call that comes due after that is not made. A chain
that has only run out does not stop its rules: the later Mention of an important Page still comes due. The rule is read
when the Page starts, so a change of a person's rules reaches their next Page and not the one that runs. The same person
Paged by two steps, or by two chains, has two runs of their rule, each of its own.

A person who has to be reached by a call at night puts a call in the rule their Pages run — in the state "Call", the
important rule. A chain then needs no call step for them: a step that Pages them importantly rings their phone.

## Mentions and Account links

A Mention of a rule is a Thread reply that names the person as their messenger understands it, and Muster can name
them only through an [Account link](../messengers/account-links.md) in the Identity space of the Connection of the
Destination in whose Thread the reply is written. A person with no Account link there is named in a line "Page not
delivered: @petr has no linked Mattermost account" instead, which mentions nobody, and their rule's Mentions of that
Destination do not make them an Assignee. A direct message can still reach them through another linked account.
Their calls are not affected: a call needs a confirmed contact at a gateway,
not an Account link.

An Identity space is all of Telegram, one Mattermost Connection, one Slack Connection or one Bridge. A person with
Account links in several of them is Mentioned in each Destination whose Connection lies in one of their spaces, and a
person linked in one Mattermost Connection is not Mentioned in the Destinations of another. Where they are Mentioned,
the Mention pushes to their phone in Mattermost, Slack and Telegram with their default settings, but not through Do Not
Disturb, and Muster cannot see whether the push arrived; a call through a Notification
gateway reaches them whatever their phone and messenger do
([At night](../messengers/notification-gateways.md#at-night)).

## Calls in rules

When an [Escalation step](escalation-chains.md) Pages a person normally or importantly, their rule of that name runs:
its Mentions are Thread replies in the chain's Threads, and each call action is a call through its gateway to their
confirmed contact there, a Page of the same step. In the state "Call" with the default rules, an important Page
Mentions the person and calls them at once, then Mentions them again 5 minutes later unless someone acknowledged
meanwhile; a normal Page only Mentions them. The call records the Quiet `paged` in the Timeline, naming the person
and the gateway, and writes nothing in the Thread.

A call action whose gateway was deleted, or that finds the person without a confirmed contact there — such as one
removed after they chose "Call" —, is not made: the Timeline records `escalation_step_skipped` for the step with the
person and the reason, `gateway_deleted` or `no_confirmed_contact`, and the person still gets the Mentions of the
rule. The rule goes on with its next action.

The calls of rules and of call steps go through one queue per person and gateway: the first call goes at once, and
the Pages that come due while a call to the person waits, is being retried, or within `gateway.combine_window` after
the previous call ended join the next call, which goes once that window has passed, as one call about all of their
Alert Groups. Mentions are never combined. A call drops, before its first attempt, the Alert Groups on which the
rule run that called stopped — its Alert Group acknowledged, snoozed or resolved, or its chain stopped or started
over —, and is not sent when none is left. A call the gateway accepted makes the person an Assignee of the chain;
one that ends Not delivered records `page_not_delivered` and lets the chain and the rules go on
([Calls through a Notification gateway](escalation-chains.md#calls-through-a-notification-gateway)). When a rule
comes due late, as after Muster was down, its overdue Mentions are made as one, and each overdue call is still made.

## Direct messages { #direct-messages }

A direct message goes to one person in a private chat with the bot. Anyone in the Destination can read a Mention
in the Thread. The bot sends the direct message to the recipient's chat and writes nothing in the Thread.
It needs an [Account link](../messengers/account-links.md#direct-messages) that can receive Pages and works
even without a Destination or Root message. A call needs a confirmed contact at a Notification gateway instead.

1. In **Profile → Linked accounts**, link the account where you want the bot to write.
2. In **Personal notification rules → Edit sequences**, under **Important**, choose **Direct message**.
   The preview shows “At once: a direct message in Telegram” for a Telegram link. To reach two messengers at
   once, add another action and choose the second account, with no wait between them.
3. Check both previews and **Save**. You or an Admin can put this action in your own rules. The Organization's
   default rules cannot name a person's Account link. To stop these messages, **Remove** the action wherever it
   appears and save, or **Reset to the Organization's rules**. Keep at least one action that Pages in each rule.

![An important rule with a direct message in Telegram and the preview of when the bot sends it](../assets/screenshots/concepts/notification-rules/03-direct-message.png){ .screenshot }

Through the API, use the id from `GET /api/v1/me/account-links`. For example, an important Page can Mention you
in the Thread and send a direct message at the same time.

```json
{
  "state": "custom",
  "normal": [{"kind": "mention"}],
  "important": [{"kind": "mention"}, {"kind": "direct_message", "account_link_id": "AK000000000001"}]
}
```

Each action sends a new message for its Alert Group, including a repeat. After downtime, overdue actions of one
run through the same link make one message. Different links still get one each. Sends to one person through one
Connection are at least a second apart (`direct_message.person_spacing`). If the run stops before a waiting message
goes out, Muster drops it. Other actions still run when a link goes missing or an Admin
[turns direct messages off](../configure/organization.md#direct-messages).

### What the bot sends

In your profile language the message gives the Severity level, step, chain and reason you were Paged, the title,
number and link to the Alert Group, its Route and any Team. It includes no individual Alerts, annotations, summary,
description or separate labels. The title is cut to 200 characters (`direct_message.title`). It can include the
`alertname` or Group key values such as `cluster=prod, namespace=payments`. The messenger keeps this text under its
own retention rules and your devices may keep it too. Unlinking stops edits and leaves the messages in your chat.

In Muster, anyone with `connections:read` can open the Connection's
[Request log](../operations/request-log.md#who-may-read-it). It masks the recipient's id, but the message text,
including the title, can appear in a request or response body.

Use **Acknowledge** or **Snooze** for one of the Route's durations. Only the recipient can act from the original
message, with the same Permissions as in Muster. Where buttons are unavailable, follow the link to act in Muster.
The first acknowledgement, Snooze or resolution by anyone makes the bot edit the message once, showing that change
and removing the buttons. A later Reopen leaves it alone. A new Page sends a new message.
[Your notification settings](../messengers/notification-gateways.md#at-night) still apply. Delivery cannot tell
you whether the phone rang.
