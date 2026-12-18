# Attach and Detach

## When to attach

When several Alert Groups describe the same problem, choose one as the **main Alert Group**. Attach the others so you
can act on the problem from one place. For several teams coordinating their work on one problem, Incidents are planned
for L3.

1. A database primary fails. **#1287 PostgresPrimaryDown** fires on the Route "databases". Within two minutes,
   **#1288 CheckoutLatencyHigh** and **#1290 PaymentsErrorRate** fire on the Route "payments". Ivan attaches both to
   #1287. Their Root messages in payments-critical read "Attached to #1287 PostgresPrimaryDown", with a link and
   without buttons. The payments Escalation chains on those two Alert Groups stop Paging.
2. Ivan acknowledges #1287 in Mattermost. Both attached Alert Groups follow it and show Ivan as their Owner. The page
   of #1287 lists both under **Attached Alert Groups** and shows their Alerts.
3. Petr finds that #1290 has a cause of its own and selects **Detach**. #1290 stays acknowledged by Ivan, its Root
   message shows its own status and buttons again, and its Reminders start for Ivan.
4. Ivan resolves #1287 after the failover. #1288 resolves with it. #1290 stays acknowledged.

## What an attached Alert Group does

- It immediately takes its main Alert Group's status, Owner and Snooze end, replacing any acknowledgement or Snooze
  it already had. It follows later changes to those values. Its Escalation chains, Notification rule runs, waiting
  calls, ack timeout, Reminders and Snooze timer stop. The main Alert Group's chains and timers continue to apply
  to the main Alert Group.
- It still takes its own Alerts by its Route and Group key. Its Severity level and Teams can change as Alerts arrive.
  Its Alerts appear on the main Alert Group's page after the main Alert Group's own Alerts. They have no effect on
  the main Alert Group's Alert counts, Severity level, Urgent flag, Teams, Destinations or Escalation chains. New
  Alerts and a rise to critical leave a followed acknowledgement or Snooze in place.
- Its lifecycle events are [Quiet](loud-and-quiet.md), with no Mentions. In each messenger Destination, its Root
  message is one line with a link to the main Alert Group and no buttons. Where Thread replies can be delivered,
  Attach and Detach each add a Quiet reply. The main Alert Group's Root messages list up to five attached numbers
  and show how many more are attached. Its buttons still act on the main Alert Group.
- It is [kept back by a Maintenance window](maintenance-windows.md) exactly while its main Alert Group is, under the
  same windows, regardless of any windows on its own Route, Integrations or Teams. While kept back, its line is held
  too. When the main Alert Group stops being kept back, Muster publishes or updates the line Quietly, without a
  Thread reply or a restart of the attached Alert Group's own chains or timers.
- Commands that change its status, such as Acknowledge or Snooze, are refused with `409` and `alert_group_attached`.
  Act on the main Alert Group or detach it first. **Add Note** and **Detach** still work on the attached Alert Group.

## Attach

1. Open the Alert Group you want to attach and select **Attach to #…**.
2. Under **Number or title**, find and select the main Alert Group. The dialog shows the status the Alert Group will
   take and which chains and timers will stop. If the Alert Group is critical and the main one is of lower
   Severity, the dialog warns that its Escalation chains for critical stop.
3. Select **Attach**. In the list, the attached Alert Group shows **→ #N** with its main Alert Group's number,
   and the main Alert Group shows how many are attached. Under **Attached**, choose **Only attached** or
   **None attached** to filter the list.

![The Attach dialog with the database Alert Group selected, showing the status, the chains that stop and the critical warning](../assets/screenshots/concepts/alert-groups/11-attach-dialog.png){ .screenshot }

An attachment can span Routes and Integrations within the same Organization. Both Alert Groups must be open.
Attachment is one level deep. If the Alert Group you want to attach is already attached, detach it first. If it
already has attached Alert Groups of its own, detach those first. If your intended main Alert Group is itself
attached, choose its main Alert Group. A main Alert Group can have up to 100 attached Alert Groups
(`alert_group.attach_max`).

To attach several at once, select up to 100 Alert Groups in the list (`alert_group.bulk_max`), choose
**Attach to #…**, and select the main Alert Group. The preview shows the changes for the Alert Groups that fit
within the limit. Muster checks each selected Alert Group separately and reports which attached and why any
were refused.

During a rolling upgrade, single and bulk Attach can be refused with `409` and
`attachment_upgrade_in_progress` while an earlier replica is live or finishing requests. On an installation
with Alert Groups the first upgraded replica also allows two minutes for requests still in progress. Retry two
minutes after the upgrade finishes. See [Version compatibility](../install/versions.md).

## Detach

Select **Detach** in the notice on the attached Alert Group or in its row under **Attached Alert Groups** on the
main Alert Group's page.

![The database Alert Group page with the Attached Alert Groups section listing the checkout Alert Group and its Detach button](../assets/screenshots/concepts/alert-groups/12-main-alert-group.png){ .screenshot }

The detached Alert Group keeps the status, Owner and Snooze end it last followed. Its Root messages return to the
layout and buttons for that status. Muster checks any Maintenance windows on the Alert Group's own Route,
Integrations and Teams again.

- **Firing.** Its Escalation chains start over at step 1. If no chain applies, its ack timeout (`route.ack_timeout`)
  starts over.
- **Acknowledged.** Its Reminders (`route.reminders`) start for the Owner, measured from the Detach.
- **Snoozed.** Its Snooze ends at the time it kept.

If a window keeps it back after the Detach, its chains, ack timeout and Reminders wait until the window stops keeping
it back. If the main Alert Group was kept back and the detached Alert Group is now free of windows, Muster publishes
it or brings it up to date as it would at the end of a window.

## When an Alert Group resolves

- **A person resolves the main Alert Group.** Each attached Alert Group resolves with it and shows
  **Resolved with #N**. Its still-firing Alerts are grouped again after the Grace period of its own Route.
- **Muster resolves the main Alert Group.** It detaches each Alert Group that still has firing Alerts. Each keeps its
  last followed status, as after a Detach by a person.
- **All Alerts in an attached Alert Group resolve.** Muster resolves that Alert Group on its own and removes it from
  the main Alert Group's list of attached Alert Groups.

Each resolution ends the attachment. An Unresolve or Reopen leaves the Alert Groups independent.

## Statistics

[Statistics](alert-groups.md#statistics) leaves out an Alert Group that resolved with its main Alert Group. The main
Alert Group counts for the problem and its first acknowledgement is credited once. A detached Alert Group and one
that resolved on its own while attached count as usual.

## Who may

Attach and Detach both require `alert-groups:attach`. Admins and Responders have this Permission, including Service
accounts with either Role. Viewers can read the attachment. A Personal access token needs the Permission selected
when it is created.

Use the web UI or API. Messengers offer neither buttons nor Text commands for Attach or Detach. Support through the
MCP server is planned.

## From the API

Create a [Personal access token](../configure/api-tokens.md#create-a-personal-access-token) as a Responder with
`alert-groups:attach` and `alert-groups:read`. Set `TOKEN` to that token and replace both example IDs with the
Alert Groups' public IDs from their page URLs. Use your Muster URL.

```sh
MUSTER=https://muster.example.org
MAIN=AGK7M3QX9P2RTA
ATTACHED=AG9D2SN7W6H4FC

curl --fail-with-body -sS -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  --data "{\"main_alert_group_id\":\"$MAIN\"}" "$MUSTER/api/v1/alert-groups/$ATTACHED/attach"

curl --fail-with-body -sS -H "Authorization: Bearer $TOKEN" \
  "$MUSTER/api/v1/alert-groups?attached_to=$MAIN&limit=100"
```

The first request (`attachAlertGroup`) returns `200` with `alert_group.attached_to.id` set to `MAIN`. The second
(`listAlertGroups`) requests up to 100 items so the entire list of Alert Groups currently attached to `MAIN`
fits on one page. Check `items` for `ATTACHED`.
