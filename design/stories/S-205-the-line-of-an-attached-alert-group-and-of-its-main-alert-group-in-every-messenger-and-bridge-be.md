---
id: S-205
title: The line of an attached Alert Group and of its main Alert Group in every messenger and bridge, with the Thread replies and the answers to presses (BE)
capability: C-37
kind: be
layer: L2
depends_on: [S-203, S-126, S-168, S-113, S-081, S-075, S-100, S-067, S-204, S-243]
covers: [C-37.FR-1, C-37.FR-7, C-37.FR-8, C-37.FR-10, C-37.FR-11, C-37.FR-15, C-37.AC-1, C-37.AC-5, C-37.AC-6, C-37.AC-7, C-37.AC-8, C-37.AC-13, C-09.FR-14, C-09.FR-22]
files_touched:
  - design/db/schema.md
  - internal/messages/message.go
  - internal/messages/teststeps.go
  - internal/messages/teststeps_test.go
  - internal/messages/default.go
  - internal/messages/preview_test.go
  - internal/messages/destinationtest_test.go
  - internal/messages/shorten.go
  - internal/messages/shorten_test.go
  - internal/messages/render.go
  - internal/messages/render_test.go
  - internal/messages/replies.go
  - internal/messages/query.sql
  - internal/messages/texts/en.json
  - internal/messages/texts/ru.json
  - internal/groups/dispatcher.go
  - internal/groups/follow.go
  - internal/groups/follow_test.go
  - internal/groups/commands.go
  - internal/groups/commands_test.go
  - internal/groups/maintenance.go
  - internal/groups/maintenance_test.go
  - internal/delivery/delivery.go
  - internal/delivery/gate_test.go
  - internal/delivery/enqueue.go
  - internal/delivery/enqueue_test.go
  - internal/delivery/render_test.go
  - internal/delivery/publication_test.go
  - internal/delivery/concurrency_integration_test.go
  - internal/delivery/lockorder_integration_test.go
  - internal/delivery/live_test.go
  - internal/delivery/loudness_integration_test.go
  - internal/delivery/pages_integration_test.go
  - internal/delivery/threads.go
  - internal/delivery/threads_test.go
  - internal/delivery/worker.go
  - internal/delivery/worker_test.go
  - internal/delivery/outcomes.go
  - internal/delivery/editwindow.go
  - internal/delivery/editwindow_test.go
  - internal/delivery/presses.go
  - internal/delivery/presses_test.go
  - internal/delivery/query.sql
  - internal/delivery/rerender_integration_test.go
  - internal/buttons/buttons_test.go
  - internal/bridge/envelope_test.go
  - internal/bridge/commands.go
  - internal/bridge/commands_test.go
  - internal/bridge/presses.go
  - internal/bridge/presses_test.go
  - internal/mattermost/callback.go
  - internal/mattermost/callback_test.go
  - internal/telegram/layout_test.go
  - internal/telegram/presses.go
  - internal/telegram/presses_test.go
  - internal/slack/presses.go
  - internal/slack/presses_test.go
  - internal/slack/layout.go
  - internal/slack/layout_test.go
  - test/e2e/attach_messages_test.go
  - test/e2e/bridge_layout_test.go
  - test/e2e/slack_test.go
acceptance:
  - "[C-37.FR-10, C-37.AC-1] Attaching `#1288` to `#1287` edits the Root message of `#1288` in the fake Mattermost server to \"Attached to #1287 PostgresPrimaryDown\" in the Route's language, with a link to the page of `#1287` in Muster and without buttons, Quietly, and posts one Quiet Thread reply \"Attached to #1287 by @ivan; it follows the status of #1287.\" with no Mention; the same holds in the fake Telegram server (an edit, which notifies nobody) and the fake Slack server, and the `layout` the fake bridge receives carries the same line as its one notice and the link to `#1287` as its one link, with no fields, labels, Alerts or people (`render_test.go`, `envelope_test.go`, `test/e2e/attach_messages_test.go`, `test/e2e/bridge_layout_test.go`)."
  - "[C-37.FR-10, C-37.AC-6] Detaching `#1290` while `#1287` is acknowledged by Ivan edits its Root message back to the layout of its status with the buttons of that status and of its Destination's button set (Unack, Resolve and Snooze), and posts a Quiet Thread reply \"Detached from #1287 by @ivan\", or for a system detach \"Detached from #1287: #1287 resolved by itself\"; a Bridge Root message past its edit window is republished as on a change of status, also when the status stays (`render_test.go`, `enqueue_test.go`, `editwindow_test.go`, `test/e2e/attach_messages_test.go`)."
  - "[C-37.FR-10, C-37.FR-7, C-37.AC-7] Every other event recorded on an attached Alert Group changes only its line in the Root message and posts no Thread reply; a Reminder or ack timeout notice already queued for it is dropped and never sent; a Destination it reaches meanwhile receives the line Quietly, with its `destination_joined` Quiet (`enqueue_test.go`, `threads_test.go`, `test/e2e/attach_messages_test.go`)."
  - "[C-37.FR-10, C-37.AC-5] The Root message of an Alert Group that the main Alert Group's resolve resolved is edited to the layout of its resolved status with \"Resolved with #1287\", and a `status_followed` on a resolve shows no Thread reply (`render_test.go`, `test/e2e/attach_messages_test.go`)."
  - "[C-37.FR-11, C-37.AC-8] The Root messages of an open main Alert Group show, Quietly, the line \"Attached: #1288, #1290\" with up to five numbers and \"+{K} more\", without links, and nothing is written in its Thread for an attachment; a press of Ack on the Root message of `#1287` in the fake Mattermost, Telegram and Slack servers and through the fake bridge, and a Text command `ack` in its bridge Thread, acknowledge `#1288` too, and the private answer says \"Acknowledged #1287 and 1 attached Alert Group\" in the language the adapter answers in — the Route's in Mattermost and Telegram, the person's in Slack and bridges (C-24.FR-11, C-22.FR-13) — with the Russian plural; a refused press on an attached Alert Group is answered with `refused.alertGroupAttached` in that language (`render_test.go`, `follow_test.go`, `presses_test.go` of delivery, `callback_test.go`, `presses_test.go`, `commands_test.go`, `test/e2e/attach_messages_test.go`)."
  - "[C-37.FR-1] A messenger has no button and no Text command for Attach or Detach: the button sets and the Root message of any status offer none, Telegram has no Text commands, and in a bridge Thread `attach` and `detach` are no Text command, neither answered nor logged (C-22.FR-14) (`buttons_test.go`, `commands_test.go`)."
  - "[C-37.FR-7, C-37.AC-13] While an attached Alert Group is kept back with its main Alert Group, its line is not published in a Destination where it was never published, a Destination it reaches meanwhile included, and is edited Quietly where it was; when its main Alert Group stops being kept back, the line is published Quietly in each Destination where it was never published and brought to its current state where it was, and no Thread reply \"The Maintenance window ended\" is sent for it (`publication_test.go`, `enqueue_test.go`, `threads_test.go`, `test/e2e/attach_messages_test.go`)."
  - "[C-37.FR-7, C-37.FR-8, C-37.FR-10] While an Alert Group is kept back, the Thread replies of `attached` and `detached` are not sent (C-34.FR-11); an Attach that releases it (cause `attached`) publishes it Quietly as its line where it was never published and edits its Root message to the line, Quietly, where it was, with its `attached` reply there, since it is no longer kept back, and no Thread reply of C-34.FR-19; a Detach that releases it (cause `detached`) sends its `detached` reply where it has a Root message, since it is no longer kept back, and is its first Publication where it was never published — Loud with the Mentions of the entries for `new_alert_group` if firing and nobody owns it (C-34.FR-18) — or, where it was published, edits its Root message back to its status and sends the Thread reply of C-34.FR-19 where it is firing and nobody owns it (`publication_test.go`, `enqueue_test.go`, `threads_test.go`, `test/e2e/attach_messages_test.go`)."
  - "[C-37.FR-15] The messenger column of the table of FR-15 is as it says — `attached` a Root message edit and a Thread reply, `alert_group_attached` a Root message update, `status_followed` an update of its line and on a resolve the Root message of its resolved status, `detached` an edit back and a Thread reply, `alert_group_detached` a Root message update — checked row by row in a table-driven test (`enqueue_test.go`)."
verify: "make ci test-integration e2e-go"
operator_attention: false
issue: 812
---

# S-205. The line of an attached Alert Group and of its main Alert Group in every messenger and bridge, with the Thread replies and the answers to presses (BE)

## Scope

**IN**

- The Root message of an attached Alert Group as one line that names its main Alert Group, with a link and no buttons, in
  Mattermost, Telegram, Slack and Bridges, its `layout` for bridges, and its edit back on Detach (C-37.FR-10).
- The Thread replies of Attach and Detach, the dropping of Reminders and ack timeout notices of an attached Alert Group,
  and what every other event on it shows: only an update of its line (C-37.FR-7, FR-10).
- The line "Attached: #1288, #1290" on the Root messages of a main Alert Group, the buttons that act through it, and the
  private answer to a press (C-37.FR-11).
- The messenger column of the table of FR-15, and that messengers offer no Attach or Detach (C-37.FR-1, FR-15).
- The line of a kept-back attached Alert Group (C-37.FR-7 as revised, C-34.FR-11; journal D768): not published where it
  never was and edited Quietly where it was, while its main Alert Group is kept back; when its main Alert Group stops
  being kept back (S-243), published Quietly as its line where it never was, brought to date where it was, and no
  Thread reply "The Maintenance window ended" for it.

**OUT**

- The state, the Commands, following and the endings on a resolve: S-202, S-203. The stopping of chains and timers, and
  the keeping back of an attached Alert Group with its main one: S-204.
- Holding delivery while kept back and the release of a Maintenance window for every Alert Group: S-192 and S-243.
- The list filter, bulk Attach, statistics and webhook events: S-206. The pages: S-207. The documentation: S-208.

## Contracts

- **Message** (`internal/messages/render.go`, `default.go`, `message.go`, `replies.go`, `query.sql`, `texts/en.json`,
  `texts/ru.json`): the Root message of an attached Alert Group is a Message of the kind Root marked `Attached`. In
  Mattermost, Telegram and Slack it is exactly one line, "Attached to #{M} {title of the main Alert Group}" in the
  language of its Route, linked to the main Alert Group's page, with no heading, status, colour of a status, fields,
  text, labels, Alerts, footer or buttons and no Route template applied (ADR-0005 lets the Root message follow its
  Desired state alone), so that a status it follows changes nothing of it and edits nothing there (C-37.FR-7); the
  adapters lay it out as a Root message without a heading — in Mattermost the text of the post's attachment, in Slack
  one section, whose message `text` is the line itself rather than the cut link (`internal/slack/layout.go`). In CommonMark, a bridge's, it keeps what the `layout` of the Bridge protocol
  requires — its own number, title and status, as heading, colour and word — with the line as its one notice and "Open
  #{M} in Muster" as its one link (journal D764), so a bridge's Root message is edited on each status it follows. The
  delivery's own notes still add their lines: the mark of the windows while it is kept back (C-34.FR-11), the mark of
  its release (C-34.FR-18) and the final edit (C-11.FR-14). The Root message of an open main Alert Group has, besides its layout,
  the notice "Attached: #1288, #1290" with up to five numbers, then "+{K} more", without links; a resolved one has none,
  since its resolve ended every attachment in its transaction (C-37.FR-6). A resolved Alert Group whose main Alert
  Group's resolve resolved it has the notice "Resolved with #{M}". The texts of the replies — "Attached to #{M} by
  @{login}; it follows the status of #{M}.", "Detached from #{M} by @{login}", the system's "Detached from #{M}: #{M}
  resolved by itself" — and the notices are in both language files with the Russian plurals. `GetRenderGroup`, which
  every render already reads in the dispatcher's transaction, reads the main Alert Group (number, title, public_id), the
  first five numbers and the count of the attached Alert Groups and the number of the main Alert Group of a resolve
  (`resolved_with_id`); `GetReplyEntry` reads the number of the other Alert Group of the entry and the login of its
  actor. `HasLayout` is already true for the line, so a bridge gets a `layout` and `layout.go` needs no change.
- **Layout for bridges** (no change to `api/bridge.yaml`; see the Open question): the `layout` of an attached Root
  message has `number` and `title` of the attached Alert Group, its `status` and `status_word`, one notice with the line
  and one link to the main Alert Group, and no fields, labels, Alerts, people or summary; the bridge libraries need no
  change.
- **What delivery reads** (`internal/groups` → `internal/delivery/enqueue.go`): the renderer reads the attachment
  itself through `GetRenderGroup` (above). `groups.Rendering` gains `Attached` — the Alert Group was attached before or
  after the change, as the dispatcher decides that its entries are Quiet (C-37.FR-7) — and `Releases` — its release
  (`maintenance_ended`) follows the change in the same transaction (S-204's `keepBackAfter`). The dispatcher already
  re-renders both Alert Groups of `attached`, `detached`, `alert_group_attached` and `alert_group_detached`;
  `status_followed` changes only the line of the attached Alert Group, since the main Alert Group's line names
  numbers only, and its resolve ends every attachment. When the title of a main Alert Group switches to its Group key
  (C-09.FR-23), refresh its attached lines Quietly without recording a status change. On the working copy of a
  Destination test step (`TestStepSource`, C-42.FR-4), clear the references to other Alert Groups and the counts so
  that the step still shows its own layout and buttons. A single Destination test and the layout editor's preview
  render the layout and buttons with the sample data too (C-16.FR-1, FR-4, C-38.FR-10, FR-17). Leave the real Alert
  Group unchanged. A multiline title occupies one line. When a limit requires it, shorten the title within the link or
  the bridge notice, keeping the main Alert Group's number and link. `Table` in `enqueue.go` takes
  the forms of FR-15 (`FormReplyAndUpdate` for `attached` and `detached`, `FormUpdate` for the other three, whose
  `status_followed` on a resolve renders the Root message of the resolved status) in place of S-202's `FormNothing`. A
  Root message in a Destination reached meanwhile is a Quiet Publication of the line (C-26.FR-5 with C-37.FR-7): its
  `destination_joined` is recorded Quiet, which `publicationOf` already follows.
- **Thread replies of an attached Alert Group** (`internal/delivery/enqueue.go`, `threads.go`, `query.sql`): a
  rendering marked `Attached` queues the replies of its events other than `attached` and `detached` dropped, as a
  kept-back one does (C-37.FR-7) — the reply of a `resolved` by its own Alerts, which ends the attachment, included —
  and a Thread reply due for an Alert Group found attached when the worker prepares it — a Reminder, an ack timeout
  notice, an earlier Page, new Alerts batched before the Attach — is dropped there (`GetLeasedReply` reads whether its
  Alert Group is attached; `DropLeasedReply`) and never sent; the replies of `attached` and `detached` are never dropped
  for that reason. An Attach also drops obsolete replies waiting or collecting in the same transaction. A quick
  Detach before a worker claims one cannot bring it back. A first Publication waiting when the Attach happens, and
  a Publication on recovery from Broken, deliver the line Quietly even if the original creation was Loud. At
  the turn of the call the worker checks the lease of a reply again. For a new Publication it checks the state of
  the Alert Group. For a webhook in template mode it reads the attachment from the Alert Group itself, since the
  template need not change on Attach. Check again before resending without markup or a Thread link. Mark a new
  Publication started only at its turn, so a release while it waits can still set its loudness and mark. In
  `round_ends_after_its_attempts` the round hook counts four prepared attempts while the first call is held.
  Only that call has started a Publication on the Connection. A cancelled attempt preserves any prior failure
  for the late note. A Telegram reply waits for its copy before locking the reply.
- **Kept back with the main Alert Group** (`enqueue.go`): an attached Alert Group that S-204 keeps back is held as S-192
  holds any kept-back Alert Group, so its line is not published in a Destination where it never was and is edited
  Quietly where it was; at its release, which S-243 makes from the `groups.Rendering` of `maintenance_ended`, the
  existing release publishes the line Quietly where it was never published — never Loudly, since its
  `maintenance_ended` is Quiet as every event of an attached Alert Group (C-37.FR-7) — and brings it to date where it
  was; the Thread reply "The Maintenance window ended" is dropped for it as any reply of a rendering marked `Attached`.
- **A release by Attach or Detach** (`enqueue.go`; the causes `attached` and `detached` of S-204, whose release is a
  system transition right after the change): while an Alert Group is kept back, the Thread replies of `attached` and
  `detached` are not sent, as no Thread reply is (C-34.FR-11); the change whose release follows (`Releases`) queues them
  where the Alert Group has a Root message, since it is no longer kept back once the transaction commits, and drops them
  where it has none, whose Publication shows the current state. An Attach that releases it publishes it Quietly as its
  line where it was never published, and edits its Root message to the line, Quietly, where it was, with no Thread
  reply of C-34.FR-19 (C-37.FR-7: its release is rendered `Attached`). A Detach that releases it is its first
  Publication where it was never published, under C-34.FR-18 (Loud if it is firing and nobody owns it), and where it was
  published edits its Root message back to its status (C-37.FR-10) and sends the Thread reply of C-34.FR-19 where it is
  firing and nobody owns it. Its chains start over once at that Detach, a rule of S-204. The wording of the mark and of
  that reply for a release that is not a window's end is S-243's Open question 3.
- **Bridge edit windows** (`internal/delivery/worker.go`, `editwindow.go`, `outcomes.go`): past a bridge's edit window
  a Root message is republished when the status it shows changes (C-22.FR-9), compared through
  `deliveries.actual_status`, whose CHECK allows only statuses. The status a line shows counts as unknown — recorded as
  null, and never equal to a desired one — so that past the window an Attach, a Detach and every change of the line
  republish, as a change of status does, with no migration. While a Maintenance window keeps the Alert Group back,
  make no new Publication or pointer reply (C-34.FR-11). Bring the message up to date on release.
- **Buttons** (`internal/buttons`, `internal/messages/render.go`): an attached Alert Group's Root message has none,
  whatever its status was; the Root message of a main Alert Group keeps those of its status, and a press acts on the
  main Alert Group and, through S-203's following, on the attached ones. Attach and Detach have no code in
  `buttons.go` and no Text command in `internal/bridge/commands.go`; Telegram has no Text commands.
- **Answers to a press** (`internal/messages/replies.go`, `internal/groups/commands.go`, `follow.go`,
  `internal/delivery/presses.go`, `internal/mattermost/callback.go`, `internal/telegram/presses.go`,
  `internal/slack/presses.go`, `internal/bridge/presses.go`, `commands.go`): `groups.Result` of a Command carries how
  many attached Alert Groups followed it (`Attached`, counted by `follow` in the Command's transaction) and whether an
  Acknowledge was a Takeover; `messages.DoneFor` answers "Acknowledged #1287 and 2 attached Alert Groups" — "Took over
  #1287 and 1 attached Alert Group" for a Takeover, the Command's own word for Unack, Resolve, Snooze and Unsnooze
  (journal D764) — when the count is above zero, and `messages.Done` stays the answer otherwise. Each adapter answers in
  the language it answers every press in: the Route's in Mattermost and Telegram, the person's in Slack and bridges
  (C-24.FR-11, C-22.FR-13). Mattermost, Slack and a bridge press answer a Command that ran only when attached Alert
  Groups followed it, since the edited Root message shows the rest; Telegram answers every press and a bridge Text
  command answers "Done: {command} #N" otherwise. A refusal `alert_group_attached` (S-203) is answered with the text
  `refused.alertGroupAttached` in that language, `RefusedError` naming the refused Alert Group's number; both through
  `delivery.DoneText` and `delivery.RefusalText`, which the four adapters share.
- **Fakes**: the fake Mattermost, Telegram, Slack and bridge servers already record posts, edits and layouts; no change.
- **Settings**: none. **Log events and metrics**: none new. **Migrations**: none — `thread_replies_event_v4_check`
  (0070) already holds `attached` and `detached`.

## Steps

1. Write the line, the layout and the texts. Check: `render_test.go` and `bridge/envelope_test.go` in English
   and Russian, with the Russian plurals of "{K} more" and "attached Alert Groups".
2. Carry the attachment through the re-render and the forms of the table. Check: `enqueue_test.go` (row by row),
   `rerender_integration_test.go`.
3. Drop the due replies of an attached Alert Group; remove the buttons; republish a line past a bridge's edit window.
   Check the lease again at the turn of each reply. Defer new sends while kept back, including republications.
   Check: `threads_test.go`, `buttons_test.go`, `editwindow_test.go`, `gate_test.go`.
4. Make the four adapters answer a press with the count. Check: `delivery/presses_test.go`, `callback_test.go`,
   `presses_test.go` of the three adapters, `bridge/presses_test.go` and `bridge/commands_test.go`.
5. Write `test/e2e/attach_messages_test.go` and extend `bridge_layout_test.go`. Check: the Verification below.

## Verification

```sh
make dev > dev.log 2>&1 &
API=localhost:8080/api/v1   # A: Admin; I: Ivan; the Routes "databases" and "payments" deliver to the fake Mattermost, Telegram and Slack and the fake bridge; AG1287, AG1288, AG1290 as in S-202
# Ivan is linked to the fake accounts u-bob (Mattermost, the bridge), 5001 (Telegram) and U0FAKEBOB (Slack)
# Mattermost: a Root message is the attachment of its post; its Thread the posts whose root_id is its id. The line has
# no title, so the post of #1288 is found before the Attach and read by its id after it.
mmRoot() { curl -s 127.0.0.1:18065/_fake/posts | jq -c --arg n "#$1 " '[.[] | select(.root_id == "" and .channel_id == "ch-alerts" and .delete_at == 0) | select((.props.attachments[0].title // "") | startswith($n))] | last'; }
mmPost() { curl -s 127.0.0.1:18065/_fake/posts | jq -c --arg id "$1" '.[] | select(.id == $id)'; }
P1288=$(mmRoot 1288 | jq -r .id)
curl -s -H "$I" -X POST $API/alert-groups/$AG1288/attach -d "{\"main_alert_group_id\":\"$AG1287\"}" > /dev/null; sleep 2
mmPost "$P1288" | jq -c '.props.attachments[0] | {title, text, actions: [(.actions // [])[] | .name]}'
# {"title":"","text":"[Attached to #1287 PostgresPrimaryDown](…/alert-groups/AG…)","actions":[]}   one line, linked
curl -s 127.0.0.1:18065/_fake/posts | jq -c --arg id "$P1288" '[.[] | select(.root_id == $id) | .message]'
# ["Attached to #1287 by @ivan; it follows the status of #1287."]   (the `@` neutralized: the reply mentions nobody)
# Telegram: the channel post of #1288 (by its message id) is <a href="…/alert-groups/AG…">Attached to #1287 PostgresPrimaryDown</a>
# with no keyboard; the reply in the discussion group (chat=-1001000000002) has disable_notification
# Slack: the message of #1288 (by its ts) is one section, "<…/alert-groups/AG…|Attached to #1287 PostgresPrimaryDown>",
# without an attachment or an "actions" block; its replies carry the Attached reply
# an Acknowledge of #1287 then edits nothing of these three lines: no new PUT /api/v4/posts/$P1288/patch
curl -s 127.0.0.1:18094/_fake/messages | jq -c '[.[] | select(.envelope.layout.number == 1288)] | last | ((.edits | last) // .envelope) | {buttons: [.buttons[]?.label], notices: .layout.notices, links: (.layout.links | length), fields: (.layout.fields | length)}'
# {"buttons":[],"notices":["Attached to #1287 PostgresPrimaryDown"],"links":1,"fields":0}
mmRoot 1287 | jq -r '.props.attachments[0].text' | grep '^Attached: #1288$'   # and nothing in the Thread of #1287
# press Ack on the main Root message as u-bob: the private answer
curl -s -X POST 127.0.0.1:18065/_fake/press -d "{\"post_id\":\"$(mmRoot 1287 | jq -r .id)\",\"action_id\":\"ack\",\"user_id\":\"u-bob\"}" | jq -c .answer
# {"ephemeral_text":"Acknowledged #1287 and 1 attached Alert Group",…}; Telegram's Unack, Slack's Ack and the bridge's
# press and Text command `unack` are answered the same way (/_fake/answers, /_fake/ephemeral)
# Detach of #1290 attached to #1287 acknowledged by Ivan: the Root message is back with its buttons, and a Quiet reply
curl -s -H "$I" -X POST $API/alert-groups/$AG1290/detach > /dev/null; sleep 2
mmRoot 1290 | jq -c '.props.attachments[0] | {title, actions: [.actions[].name]}'   # "— Acknowledged", Unack, Resolve, Snooze …
curl -s 127.0.0.1:18065/_fake/posts | jq -c --arg id "$(mmRoot 1290 | jq -r .id)" '[.[] | select(.root_id == $id) | .message] | last'   # "Detached from #1287 by @ivan"
# resolving the main Alert Group by hand: the attached Root message reads "Resolved with #1287"
# a new critical Destination reached while attached gets the line, Quietly; a Reminder queued for an attached Alert
# Group is dropped, never sent; with a Maintenance window on databases the line waits for its end
# the Russian run: Routes in ru: «Присоединена к #1287 …», «Подтверждены: #1287 и 1 присоединённая группа алертов»
```

`test/e2e/attach_messages_test.go` repeats these checks in Mattermost, Telegram and Slack, with the presses of the three
messengers, the Detach, the resolve, a critical Destination reached while attached, the line with more than five
attached Alert Groups and the Russian run. With a Maintenance window on the Route of `#1287` only (C-37.AC-13), it
attaches `#1288`, which a rise to critical makes reach a critical Destination meanwhile, and checks that no line is
posted there and no Thread reply "The Maintenance window ended" is sent for `#1288` when the window ends, while its line
is published Quietly in that Destination then. `TestBridgeAttachedLine` in `test/e2e/bridge_layout_test.go` adds the
bridge: the `layout` of the line, a press and a Text command on the main Alert Group, `attach` in a Thread, which is no
Text command, and the Bridge Root message republished past its edit window by the Detach. The worker drops a Reminder found on an attached Alert Group in `TestRepliesOfAnAttachedAlertGroup`
and `TestIntegrationAttachedLine`, which the live check repeats with a queued Reminder row. In
`TestIntegrationAttachDropsReplies`, Attach itself drops the old replies even when Detach comes before the worker.
`TestIntegrationAttachedPublication` checks the Quiet line of a first Publication still waiting at Attach.
`TestAttachedLineFollowsTitle` checks a title change alone. In `TestAttachMessages`, a test run from the attached
Alert Group has buttons while the line in the same channel keeps none. The single test in the same scenario also
keeps its test mark and checks the press. `TestPreviewAttachedSource` exercises an unsaved layout and template, and
`TestAttachedTitleLimit` covers Slack, Telegram and a bridge with a 500-character limit.

## Open questions

1. **How a bridge learns that a message is a line (settled).** C-37.FR-10 says the `layout` sent to bridges carries the
   same line (C-29.FR-8) but the `MessageLayout` of `api/bridge.yaml` has no field for it. Settled by the maintainer
   (journal D764, as this story recommended): the line rides on `notices` and `links` of the existing layout, with no
   field on `MessageLayout`, so a bridge renders the line as it renders any notice and the libraries S-127 and S-128
   need no change.
2. **The private answer for a Takeover (settled).** FR-11's text names Acknowledge. Settled by the maintainer (journal
   D764, as this story recommended): the answers to presses are worded by analogy, with the same count for a Takeover
   ("Took over #1287 and 1 attached Alert Group"), the Snooze buttons and Unack alike, and the Command's own word from
   `command.*`.

## Notes

- Suggested commit: `feat(delivery): show an attached alert group as a line naming its main alert group in every messenger`.
- Implementation starts after the tag of 0.2.0: these capabilities ship in 0.2.x patch releases. No migration.
- The line of an attached Alert Group is not rendered from the Route's `root_message` template: the template is a
  Route's own text, and the line is Muster's (ADR-0005 allows the Root message to follow its Desired state alone).
- Reminders and ack timeout notices of an attached Alert Group stop at their source (S-204); the dropping of a reply
  already queued is this story's, since delivery owns the Thread.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-37.FR-1 | partial | no button or Text command in messengers; the Commands and Permission are completed by S-202, the UI by S-207 |
| C-37.FR-7 | partial | the messenger side of the rule: only an update of the line, a Quiet line in a new Destination, and the line of a kept-back attached Alert Group held and published Quietly at the release (journal D768); the status, loudness and independence of the main Alert Group are completed by S-203 |
| C-37.FR-8 | partial | revised for L2 (journal D768): the messages of a Detach that ends the keeping back — the `detached` reply, the first Publication or the Root message edited back with the Thread reply of C-34.FR-19; what Detach keeps is S-202's, the chains starting over once S-204's |
| C-37.FR-10 | full | |
| C-37.FR-11 | full | |
| C-37.FR-15 | partial | the messenger column; the state's rows S-202, S-203; webhooks S-206 |
| C-37.AC-1 | partial | the Root message and Thread reply; the Timeline, Audit log and API half is completed by S-202 |
| C-37.AC-5 | partial | the Root message "Resolved with #1287"; the statuses S-203, the chain S-204 |
| C-37.AC-6 | partial | the Root message edited back; the Reminder 4 hours later is S-204 |
| C-37.AC-7 | partial | the line in a new Destination; the entries S-203 |
| C-37.AC-8 | full | |
| C-37.AC-13 | partial | the line not published in a Destination reached meanwhile and no Thread reply at the end; the state, the events and no chain are S-204's |
| C-09.FR-14 | partial | revised for L2: the Root message's line of an attached Alert Group and of its main one; the notice, the section and the Alerts on the page are S-206 and S-207 |
| C-09.FR-22 | partial | revised for L2: the messenger column of the five events of Attach and Detach; the rows are S-202 and S-203 |
| reference.md Loud and Quiet | partial | revised for L2: every event of an attached Alert Group Quiet in the messengers; the rule is S-203's |
| reference.md Buttons and links by status | full | revised for L2: an attached Root message has no buttons |
