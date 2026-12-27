# Message profiles

A **Message profile** controls the Root message and Thread replies in Mattermost, Slack, Telegram and through
a Bridge. Choose one for the Organization and keep exceptions on individual Routes, including the Default route.
A [Route profile](../concepts/routes-and-group-keys.md#route-profiles) such as Paging controls routing behaviour
separately.

**Changing the default affects new Alert Groups.** Each Alert Group keeps the presentation it received when
Muster created it. To check a change, use a new [Group key](../concepts/routes-and-group-keys.md#group-keys)
value. Another Alert in the same Alert Group will use its existing presentation.

To try a draft without changing a Route or creating an Alert Group, follow
[Preview and test a draft](#preview-and-test-a-draft).

## Choose a starting point

Open **Organization → Message profiles**. Admins, Responders and Viewers can inspect Compact and Detailed.
Both are read-only. Select a name to see its Message blocks, who owns it and which Routes use it. An Admin
can choose **Copy** to make an independent profile or **Create profile** to start with a Heading.

![The Message profiles catalogue with Compact as the Organization default and Detailed expanded to show its blocks](../assets/screenshots/configure/message-profiles/01-catalogue.png){ .screenshot }

| What people see | Compact | Detailed |
|---|---|---|
| Heading | One status emoji and the linked number and title | Same |
| Summary and Description | First available value of each | First summary, shared description once or differences per Alert |
| Time | Start | Start, plus end and elapsed time once resolved |
| Labels | The Route's selected labels in one line | Group Labels and Common Labels separately, one pair per line |
| Alerts | Up to five values of one distinguishing label | Up to ten Alerts with all differences, newest firing first |

Both start with the Summary in bold and extra annotations off. Resolved Alerts follow firing ones, most
recently resolved first, with their lines struck through. Thread replies inherit the Alert style. The
Destination supplies the applicable buttons. New messages omit the old status word, the separate Severity,
Route and Teams fields and the duplicate link in the footer. The heading still opens the Alert Group.

## Upgrade from 0.2.5 { #upgrade-from-025 }

For a rehearsal, use an isolated installation with test Destinations in Mattermost and through a Bridge.
On 0.2.5, create these three Paging Routes with the Group key `alertname, batch_key`. Use the indicated
`team` Matcher and the same Destinations on each.

| Route | Matcher | Local presentation on 0.2.5 |
|---|---|---|
| History | `team=history` | In **Message layout**, set the Alert list to 7 values. Select only `region` under **Labels in the message** and use the Alert line template below |
| Operations | `team=fixed` | Leave the layout and labels at their defaults |
| Queues | `team=follow` | Leave the layout and labels at their defaults |

```text
Broker {{ .Labels.instance }}
```

Send [Alert A](#verify-the-result-with-alerts) to History and wait for its Root message in both
Destinations. While A is still firing, send Alert B with the same Group key. Wait for the updated Root
message and a Thread reply in each Destination. Leave both Alerts firing. On a live installation, you
can instead observe a suitable open Alert Group and its existing configuration.

1. **Before starting the first new binary or running migrations**, take a [database backup](../operations/backup-and-restore.md)
   and retain the matching master keys and old binary. Follow the [upgrade instructions](../operations/upgrades.md).
   Downgrades are unsupported. Recovery to the old version requires restoring that backup with its keys.
   Writes since the backup are lost.
2. Record an open Alert Group's number, linked heading, Root message and Thread addresses in each Destination.
   Note the Route's language, templates, **Labels in the message** and **Message layout**. Keep an example with
   explicit settings and one Route with no local changes.
3. Complete the rollout on every replica. Muster copies existing presentations in batches, resumes interrupted
   work and reconciles settings changed during the rollout. Normal delivery continues. The upgrade itself
   sends and edits nothing. Leave the database and delivery queue intact.
4. Check **Organization → System status** for remaining old replicas. With an
   [API token](api-tokens.md#call-the-api) that has `system-status:read`, query a new replica.

    ```sh
    curl -fsS -H "Authorization: Bearer $TOKEN" "$MUSTER/api/v1/message-profile-upgrade"
    ```

    During `backfill`, `missing_presentations` counts Alert Groups still to copy and `dirty_sources` includes
    changes still to reconcile. `legacy_replicas`, `draining` and `legacy_leases` can keep activation waiting
    after copying finishes. A departing replica can still have work in flight. **Wait for `phase` to be
    `active`** even when the counts are zero. Activation is automatic. If progress stops, check the rollout,
    replica health and logs. A new replica can return `501` for profile operations before activation.
5. Reload the web UI. In **Organization → Alert handling**, check that **Default Message profile** is
   **Compact**. Check the old message against the addresses you recorded. It should still show its previous
   heading and content unless an Alert, Command or [applicable configuration edit](#open-alert-groups)
   intervened.

**Check automation after upgrading.** All built-in Roles gain `message-profiles:read` and Admin also
gains `message-profiles:write`. Service account tokens follow their Role automatically. Existing Personal
access tokens gain neither Permission. A token must hold every Permission of a Role to assign it to
a User or Service account. Even a script that never reads profiles can therefore get `422`
`permission_not_held` at `/role`. If your script needs the new Permissions,
[create a replacement token in the web UI](api-tokens.md#create-a-personal-access-token)
with only the Permissions it needs, switch the script to it, verify it works and revoke the old token.

Every Route starts by inheriting Compact unless you choose otherwise. A saved layout keeps its fields,
order, switches and limits, including choices that matched the old defaults. The old Text block maps to
Summary and Description together. The list of labels remains independent, including an explicitly empty
list. Language and existing templates stay in place. There is no need to open and save each Route.

**Check existing Telegram templates.** Muster now escapes URLs for Telegram HTML before the template runs.
This includes `.GeneratorURL` on each Alert, `.ExternalURL` in a Root message and `.AlertGroup.URL` in
both Root message and Alert line templates. If a template applies `| html` to one of these fields,
[preview the Telegram HTML](messages-and-templates.md#edit-a-routes-message) with a URL containing two
query parameters. A second escape turns `&amp;` into `&amp;amp;` and can change the link target. Remove the
extra `| html` from that field, for example `{{ .GeneratorURL }}` in an Alert line, and check that the
link keeps both parameters before saving.

## Make Detailed the default

Use an Admin account. In the [example above](#upgrade-from-025), History already has a layout of its
own. Operations and Queues start without local changes.

1. Go to **Routes → Operations → Assign Message profile**. Under **Message profile for this Route**,
   choose **Compact** explicitly. Review and select **Confirm changes**. Even though the default is Compact
   now, this Route will keep it when you change the default. Leave Queues on **Inherit the Organization default**.
2. In **Organization → Alert handling**, choose **Detailed** as the **Default Message profile** and select
   **Save**. Review the effects before confirming.

    - Queues follows the new default.
    - Operations keeps its explicit choice and local settings.
    - History pins the previous default to preserve its local settings. Leave the reset option clear.
      Resetting would discard the listed differences, including order and Thread settings.

    ![The change of default lists which Routes will follow Detailed and which will keep Compact](../assets/screenshots/configure/message-profiles/02-change-default.png){ .screenshot }

3. Select **Confirm changes**. Under **Status styles**, try 🔥 for **Emoji for Firing** and `#c81320`
   for **Colour of Firing**. Select **Save**, reload and check the values. Check that the existing Root
   message has received no edit from either save.

The Organization can choose a built-in or an Organization-owned profile. A Team profile is available only
on Routes owned by that Team. Before transferring or deleting a profile, review all affected Routes and
supply any required replacements. A Team must give up even unused profiles before deletion. If another
Admin changes a dependency, reload and review the new effects.

### Verify the result with Alerts

Send `alertname=RabbitMQUnroutableMessages` with `severity=warning` through your
[Alertmanager Integration](../integrations/alertmanager.md). Add the four labels in each row to the
corresponding Alert. Set `team` and `batch_key` both to `history` before upgrading. After changing the
default, send a pair with both set to `fixed` and another with both set to `follow`. Each pair needs
its own Group key so that the result shows which profile a **new** Alert Group receives.

| Alert | pod | instance | region | cluster |
|---|---|---|---|---|
| A | workerA | nodeA | eastRegion | westCluster |
| B | workerB | nodeB | eastRegion | westCluster |

- **Operations** gets a new Compact message with the new Firing style and a short list of identifiers.
- **Queues** gets a new Detailed message. Follow its heading to check the Alert Group. In Mattermost and
  the Bridge body, look for each shared region and cluster value once and both pod and instance values for
  each Alert. Resolve B while A still fires. B's lines should now be struck through.
- **History** keeps the earlier presentation. While both original Root messages are still editable,
  send Alert C with the same labels as A on History, changing only `pod` to `workerC` and `instance` to
  `nodeC`. Wait until both Root messages show `Broker nodeC` and each Thread has a new reply. Then
  resolve C while A and B still fire. Check that both Root messages update again with the same IDs
  and that replies stay in the original Threads.

## Change one part of a message

Choose **Open profile** in the catalogue. Select a block under **Structure** to see its **Properties**
and highlight it in **Preview**, or select it in the preview. On a phone, switch panels to see the same
selection. To change just one Route, open **Routes → a Route → Message → Open Message profile for this Route**.
The Route editor saves local settings. Choosing a Route as a preview sample in the shared editor still
saves to the shared profile.

![Detailed in the read-only profile editor with Structure, Properties and Preview side by side](../assets/screenshots/configure/message-profiles/03-editor.png){ .screenshot }

Muster applies settings in this order. A later value takes precedence.

1. The profile for all channels.
2. The profile for one channel.
3. The Route for all channels.
4. The Route for one channel.

For example, set an Alert limit of 10 on a copy of Detailed, 5 for Telegram, 20 on the Route and 7 on the
Route's Telegram layer. Telegram shows up to 7 Alerts. **Reset Alert limit** on that last layer restores
20. Reset the Route-wide limit too and Telegram uses 5. Turning a setting off, choosing an empty list or
pinning the same value as the parent all keep an explicit choice. Reset the setting to follow the parent.

Each Message block has a stable ID. Moving or renaming a block preserves it. A copy gets new IDs.
Deleting a block can also remove settings and positions on dependent Routes. Compare them by ID before
confirming. Returning a Route to inheritance or assigning a different profile clears its local presentation
settings after confirmation. Its language, recipients and separate Route templates stay in place.

- Use **Excluded labels** in [Alert handling](organization.md#alert-handling) for exact keys or patterns
  such as `k8s.*`. A block can make exceptions. These display settings do not remove data from the API
  or prevent templates from showing it.
- Change a Thread setting to override the inherited Alert style. **Inherit all Thread settings** resets
  that layer. Earlier replies stay as sent.
- Preview each messenger you use. Check **Rendering and shortening** for content dropped to fit a single
  message. The linked heading, current status and required actions take priority over optional detail.

### Keep a Route template

A working [Route template](messages-and-templates.md#what-you-can-change-and-what-you-cannot) keeps control
of its part of the message. A custom Root message can therefore hide changes to the body. A custom Alert
line or Ack timeout notice also keeps precedence. To keep the template, leave it enabled.

To move one, choose **Transfer template** in the Route's profile editor. Compare **Current template** and
**Proposed message** on the same sample. Save local settings where offered or save an independent profile.
If assigning a new profile, review and confirm its effects separately. Saving the new settings leaves the
original template active. Only disable that specific Route template once the comparison looks right.
Disabling it is a legacy edit and can change open Alert Groups.

After activation, [template failures](messages-and-templates.md#template-failures) follow the same rules
even for Alert Groups created on 0.2.5. A failed Route Root message template falls back to the pinned
profile, then to the minimum message if necessary. If one Alert line fails, Muster replaces only that line.

## Preview and test a draft

Start in **Organization → Message profiles**. Select a profile and choose **Open profile**.
Use the **Preview** panel. On a phone, select **Preview** to bring it into view. Leave the
profile unsaved throughout this exercise. A preview contacts no messenger. **Sending a test
puts a real message in the chosen chat.** Use a dedicated test channel with no other readers.

### Choose a test Destination

1. Open **Destinations** and inspect the Connection and actual channel. A writer with
   `destinations:write` can select **Test destination** on a messenger Destination and save it.
   Only mark a channel set aside for tests. The mark makes it easier to find and skips the extra
   warning. It grants no permissions. Outgoing webhooks cannot be used here.
2. Return to the editor. Select **Mattermost** and the **Destination**. **Show tests only**
   filters the list. Clear it to see ordinary Destinations. Choose English as the message
   language for the examples below. After cleanup, choose **Start new** and repeat the exercise
   in **Bridge** with its own Destination and session. This keeps your preview settings, including
   the simulated status.
3. For Route-specific settings, open the [Route editor](#change-one-part-of-a-message) and select
   **Effective on Route**. On a Destination page, **Message profile preview** uses the saved
   Destination. Choose a Route that sends there. To send and manage a test use the editor.

Preview requires `templates:preview` and read access to the Message profile, selected Route,
Destination and any explicitly selected Link rules. To use an Editor test session you also need
`destinations:read` and `destinations:test`. These permissions and access to the sources are
checked again on use, including cleanup. If the panel is missing, check your access, selection
and preview errors. During an upgrade the profile editor can be available before test sessions are.

### Try the three preview sources

Under **Preview source**, try **Mixed statuses** to see firing and resolved Alerts. Try **Long
content** to check **Rendering and shortening** and any assumed limits. Choose **Existing Alert
Group**, enter its number to filter the list and select the matching entry under **Alert Group**.
Check the Route name before using the data. You need both `alert-groups:read`
and `alerts:read`. A Stored Snapshot also requires `stored-snapshots:read`. The source supplies
values. The draft and selected Route determine how they appear. A simulated change leaves the
original Alert Group and its Timeline untouched. If details have expired, choose another source.

For a reproducible test choose **Alertmanager JSON** and paste this webhook body into the editor.
Keep sample data free of credentials and personal information.

```json
{
  "groupKey": "queue-practice",
  "status": "firing",
  "groupLabels": { "alertname": "QueueDepth" },
  "alerts": [
    {
      "status": "firing",
      "labels": { "alertname": "QueueDepth", "pod": "worker-2" },
      "annotations": { "summary": "12 jobs waiting" },
      "startsAt": "2026-10-12T03:00:00Z"
    }
  ]
}
```

The preview should show one firing Alert. Label and annotation values must be strings. For example,
changing `"worker-2"` to `2` identifies the invalid field. Correct it before continuing. Use RFC 3339
timestamps and keep the entire preview request within 1 MiB. Pasting JSON never delivers a webhook
or saves an example.

Select **Reminder** under **Thread event**. Check the Root message and the separate reply.
You can simulate a different status or change **Time and Alert counts**, including which Alerts
resolved. Before the first send on **each** Destination, set **Alert Group status** to **Use
source value** and check that the preview shows **Firing**. This resets **Acknowledged** from
the previous exercise.

### Compare the two exports

Open **Payload** for the Root message. Choose **Copy JSON**, paste into a local text editor and
compare it with **Download JSON**. Repeat for the Reminder. Each pair should match the JSON in
its own panel. If the browser refuses clipboard access, select the displayed text or use the
download. Wait for a fresh preview after any change.

These are display copies. Message IDs can be placeholders, controls are inactive and sensitive
link parameters are masked. The files can still contain Alert data. Keep them private. When
comparing with a test in the messenger, allow for the test mark and the actual Thread address.

On Bridge, **Bridge preview** illustrates one possible rendering. Compare **Body** with the
CommonMark text and **Layout** with the optional structure. If the chosen blocks need support
the bridge lacks, Muster explains why the layout is absent. Check the body instead.

![Bridge Layout explains that the bridge receives only the body and message details](../assets/screenshots/configure/message-profiles/04-bridge-body.png){ .screenshot }

### Send and edit a test

1. In **Editor test session**, choose **Check test address**. Compare the Destination name,
   Connection, chat or channel, team or workspace and any linked discussion group with your
   intended test address. On an ordinary Destination, acknowledge that people may receive a
   notification only if it is safe to proceed. Otherwise stop. Check again after changing the
   selection, draft, Connection or address. A previous acknowledgement cannot authorize a change.
2. Choose **Open test session**. Neither checking nor opening sends a message. Choose
   **Send Root message** once and wait for **Confirmed**. Check the 🧪 Test message in the
   channel. Choose **Send Reminder** and find it in the same Thread. Test actions are inert.
   These sends make no live Mentions, issue no Commands and trigger no Pages or Escalation chains.
3. Change **Alert Group status** to **Acknowledged**. Inspect the new preview. Choose
   **Update Root message**, then **Update Reminder**. Each success edits its original message.
   Changing the event selects a separate reply. Keep Reminder selected to edit that reply.
   On a bridge with reply editing disabled, follow the replacement decision below.

### Recover a test session

If the browser reports a lost response, leave the tab open and choose **Check session**. This
refreshes the history without sending anything. **Confirmed** can still refer to an earlier
send or edit. The history alone cannot tell you whether Muster accepted the key of the request
whose response was lost. Reconnecting never repeats a request.

While the warning remains, normal send and edit controls may be unavailable. Restore the same
draft, sample and event. Choose **Repeat original request** only if you still want the action.
It reuses the original key and revision. It can send or edit for the first time if the request
never arrived, resume an accepted request or return a recorded result. If you were replacing a
message, review the duplicate risk again. You can also [clean up known addresses](#remove-known-test-messages)
when offered. Confirming cleanup ends the offer to repeat the lost send.

| Recorded operation | What to do |
|---|---|
| Accepted | The messenger call has yet to start. Restore access if necessary, check again and explicitly repeat the original request when offered. |
| In progress | Check again later. Another request cannot take over the call. |
| Confirmed | Inspect the original message. Repeating a recorded result sends nothing. |
| Failed | Check the reason and address. An earlier message can still be present. |
| Outcome unknown | A message may exist even at revision zero. Never infer its address from text or use another send as a lookup. |

When an edit is unsupported, its window has closed or a send is uncertain, look for **Review
replacement** for that message. If offered, review the risk of a duplicate. **Cancel** sends
nothing. **Send new** confirms a separate send with a new key for that same draft and slot.
Changing the draft invalidates that decision. A new Root message starts a new Thread with no
replies. A new Reminder replaces only the current Reminder. Earlier known addresses stay in scope
for cleanup. Without an address Muster cannot edit or remove a possible duplicate.

**Before reloading**, remember that recovery requires a saved session reference in the browser's
tab storage and exclusive control by one tab through Web Locks. If storage is blocked, Web Locks
are unavailable or you are unsure, finish cleanup in the open tab. A separately saved sample
cannot restore access to the session. The reference stores no sample or confirmation.

Reload the same editor tab to continue after verification. A duplicate tab gets no automatic
control. A restored tab can show the checked Destination, known message count and time left.
Choose **Continue** to resume or **Start new** to leave the earlier messages in place. A changed
account, lost access, changed target or expiry can prevent recovery.

![A restored Editor test session shows its verified Destination, message count, time left and the choices Continue and Start new](../assets/screenshots/configure/message-profiles/05-restore.png){ .screenshot }

### Remove known test messages

Choose **Review cleanup** even if the original draft is gone. Check the refreshed session before
choosing **Remove test messages**. This covers eligible earlier and current addresses in this
session, replies before their parents. A parent may stay to protect replies. **Cancel** deletes
nothing. Send and edit history remains visible. Read **Cleanup results** for each address.

| Destination | What to check |
|---|---|
| Mattermost | The bot can remove its own replies. A live Root message stays to protect other people's replies. |
| Telegram | Wait for the verified automatic copy in the linked discussion group before replying. The publication and copy need separate deletion rights and have separate results. The copy adds no second send to the count. |
| Slack | The reply must stay in the original Thread. Its message and the parent have distinct addresses. |
| Bridge | Reply edits require `edit_thread_replies`. Removal needs `delete`. A 204 means removed or already absent (`removed_or_absent`). |

Check the count of known addresses still needing attention separately from sends without an address.
An unknown removal may have succeeded. Do not report it as confirmed. A fresh review can retry
eligible unfinished work. Missing rights, unsupported removal or age limits may leave messages in
place. There is no automatic cleanup.

If the browser loses the response, choose **Check session**. This reads the results without
removing anything. Choose **Repeat original cleanup** only if you still want to remove the
reviewed messages. It reuses the original key and `cleanup_revision`. If the first request
never arrived and the selection is unchanged, this can **start deletion for the first time**.
After acceptance, repeating can finish an accepted removal or show the recorded progress.
It cannot add a late Telegram copy. If the selection changed before acceptance, review it again
and make a new decision. Each new cleanup uses the fresh revision and a new key. Never substitute
messenger IDs.

### Which test changes Broken?

| Action | Effect on Broken | Lifetime and removal |
|---|---|---|
| [Send test message](messages-and-templates.md#message-layout) from the layout or original sample | A fully successful test clears Broken. A failure leaves it unchanged. | One test, no session timer. Its messages stay. |
| [Step-by-step test](../concepts/testing-a-destination.md#step-by-step) | A successful first step clears Broken. | Ends after one hour without a step, on completion or when ended. Its messages stay. |
| Editor test session | Leaves Broken unchanged, including on success. | Four idle hours. Only manual cleanup can remove its eligible messages. |

The two timers use Muster's business clock independently. Only a newly confirmed send, edit or
removal renews the editor timer. Of the cleanup results, only `removed` renews it. Already absent,
Bridge's ambiguous 204, failed or unknown outcomes, repeated results, reads and tab restoration
do not. A messenger's own edit or removal window can close sooner. Expiry ends access and leaves
messages in place. Editor cleanup never acts on the other tests or on live Alert Groups.

## Open Alert Groups

An Alert Group's **Pinned presentation** includes the effective blocks and Thread settings for every channel,
templates, status styles, exclusions and selected Link rule IDs. It survives Reopen, republication and
delivery to another Destination.
Changing a profile, an assignment, the palette or exclusions affects future Alert Groups only.
Real events still update the message with the Alert Group's own presentation.

**Earlier configuration operations can update open Alert Groups.** An accepted change to a Route's old
labels, layout, language, Snooze durations, Root message or line template updates just the affected fields
for Alert Groups open on that Route at save time. A reset takes its inherited value at that time. A later
event sees the change even if the queued edits have yet to run. Edits are Quiet, respect edit windows
and skip unchanged output. They leave earlier Thread replies alone.

For example, change **Labels in the message** on History from `region` to `cluster`. On an open Alert Group
with the earlier layout, `westCluster` replaces `eastRegion`. The heading, Alert line template and Root
addresses stay the same. Other Routes keep their settings.

Changes to the Organization's label names, Instance labels, time zone, workday or week start update the
values that depend on them. A Team rename can update displayed names. A pinned list of Link rules uses
the current definitions and Lookup tables for those IDs. Adding a new rule does not add its ID to an
existing list. Muster always checks current permissions when someone acts.

### When an old API write is ambiguous

The old Route fields still work where each edited setting has a single meaning on the Route and in
every affected Alert Group, including per-channel settings. Omitting either of
`own_message_labels` and `own_message_layout` preserves that choice. Setting one to `false` resets just
that choice and ignores its accompanying value. With `own_message_labels: true`, `message_labels: []`
explicitly selects no labels.

1. Read `GET /api/v1/routes/{route_id}` for Queues. Check that `message_layout.show_labels` is `true`.
   Detailed has two Labels blocks, Group and Common.
2. With that Route's `ETag` in `If-Match`, send the old Route input to `PUT /api/v1/routes/{route_id}`.
   Omit `message_profile`, set `own_message_layout` to `true` and change only
   `message_layout.show_labels` to `false`.
3. Expect `422` with `errors[].code` equal to `ambiguous_message_profile_field` at
   `/message_layout/show_labels`. The old switch cannot identify which block to hide. The Route, ETag,
   Audit log and delivery queue are unchanged.
4. Open the Route's Message profile, select **Common Labels** by its block ID and turn that block off.
   Keep **Group Labels** enabled. Preview, then save. For the API, read the effective profile's document
   and find the `labels` block with `settings.source` equal to `common`. In the Route input, keep the
   existing local settings and add a change for that ID. For a clean inheriting Route the relevant
   fragment looks like this, with the actual block ID substituted.

    ```json
    {
      "message_profile": {
        "route_override": {
          "changes": [
            { "id": "MB000000000001", "settings": { "enabled": false } }
          ]
        }
      }
    }
    ```

Use a fresh Route ETag and omit the conflicting old change. This block edit affects **new** Alert Groups.
For assignment changes, preview the operation at `POST /api/v1/message-profile-changes/preview`. Send the
same change and returned confirmation to `POST /api/v1/message-profile-changes` with the preview's ETag
in `If-Match`. After a conflict (`409`) or a stale version (`412`), read again and review a new preview.
See the [API reference](../reference/api.md).

## Bridges

Every bridge can use the complete CommonMark `body`. Earlier bridges may also receive a compatible
four-block layout for a Root message. A bridge that advertises `structured_blocks` can receive ordered
blocks for Root messages and Thread replies. Thread editing is a separate capability. See
[what Muster posts](../messengers/bridge.md#what-muster-posts) and
[how to render a layout](../messengers/write-a-bridge.md#render-the-structured-layout).

## Terraform and OpenTofu

The server upgrade and the UI steps work independently of the provider. Check the schema of the
[provider](https://github.com/muster-io/terraform-provider-muster) you have installed before adding profile
attributes. Keep them omitted on earlier servers or while activation is pending. The provider's Service
account needs `system-status:read` to check the upgrade status, `message-profiles:read` to read profiles
and `routes:read` to see affected Routes. Check write access for every resource that will change.
Selecting Link rules by ID also requires `link-rules:read`.

With a provider that supports Message profiles, start with the existing singleton settings omitted.
In a configured workspace, declare the resources you intend to manage.

```hcl
resource "muster_organization" "this" {}
resource "muster_default_route" "this" {}

data "muster_message_profile_builtin" "compact" {
  system_key = "compact"
}
```

If these resources are new to your state, import them before changing a choice or the Default route's
owning Team. This applies even when the Route inherits its profile. Use `tofu` in place of `terraform`
for OpenTofu.

```sh
terraform import muster_organization.this default
terraform import muster_default_route.this default
terraform plan -out=review
terraform apply review
terraform plan
```

Review the plan before applying. Import reads the settings. The first apply sets `managed_by` to
`terraform` with either CLI. The next plan should show no changes. Omitting the Organization's
`default_message_profile_id` or the Route's `message_profile` keeps the server choice, including on adoption
and after a UI edit. A UI edit shows a warning and retains the mark.

To enforce Compact, add `message_profile = { profile_id = data.muster_message_profile_builtin.compact.id }`
inside the Default route resource. Use `message_profile = { inherit = true }` to explicitly restore
inheritance. Omitting both `inherit` and `profile_id` or setting both to null preserves the choice.
Set local differences in a separate plan. Omitting a layer keeps it, while `route_override = {}` clears
that layer. Manage custom profiles with `muster_message_profile`. Keep block IDs stable and retain the
intended order.

When turning on `own_message_labels`, make sure any explicit Labels block selections on the Route and
its channels agree with `message_labels`. Turning it off resets those selections. Remove them from the
configuration for that apply, then set any you want to keep in a separate plan. The Alerts block has
its own independent selection.

Review each proposed loss, replacement and change of ownership. Applying the saved plan confirms those
effects. If a UI edit intervenes, the CLI can report that Muster changed or that the final plan differs
at `.profile_change_id`. Discard that plan and review a new one. An explicit choice will correct drift.
Destroying either singleton resource clears its management mark and keeps the server settings. Removing
only the state entry leaves the mark in Muster.
