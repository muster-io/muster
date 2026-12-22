# Request log

The **Request log** keeps the recent HTTP requests Muster sent to a messenger, a bridge or an outgoing webhook, and
those that reached a Connection's addresses, each with its answer and with secrets masked. It shows what Muster sent
and what came back when a Root message looks wrong, a check fails or a button press does nothing, without a packet
capture. It is neither the Audit log, which says who changed what, nor the Delivery events, which say what happened to
an Alert Group's delivery: the Request log keeps the requests themselves, for a short time.

## What is recorded

Each attempt of a request is a record of its own.

**Requests Muster sends** for a Connection or an outgoing webhook Destination: Root messages, their edits, Thread
replies, final edits, Storm summaries and deletions; test messages, and the button press a Mattermost test makes through
the bot (a Slack test makes none, because a bot cannot press its own button); answers to people, such as ephemeral
messages and callback answers; sends and edits of direct messages that Page people; the requests of Account links, such as finding a person and sending a direct message;
channel lists, bridge info and webhook registration; event polling (Telegram `getUpdates`, Bridge `pollEvents`), and the
request that opens a Slack Socket Mode connection; and the requests of checks and tests — the Connection check, the
check before saving, also of a Connection that does not exist yet, the Destination check, the test message and the probe
of a Broken Destination.

**Requests that reach Muster** on the ingest listener, each with the answer Muster gave, refused ones included — a bad
signature, a wrong secret token, a Connection in the other event delivery mode:

`press`
`/api/v1/callbacks/mattermost/{connection_id}`
:   A button press in Mattermost.

`update`
`/api/v1/callbacks/telegram/{connection_id}`
:   A Telegram update in the webhook mode.

`push`
`/api/v1/callbacks/bridge/{connection_id}`
:   An event a bridge pushes.

`interactive`
`/api/v1/callbacks/slack/{connection_id}`
:   A button press in Slack, in the HTTP event mode. In Socket Mode there is no request to Muster: each envelope that
    carries an envelope id is recorded as received under its own type, with the socket's host as its URL, the
    envelope as its request and Muster's confirmation as its answer, without a status; the app subscribes to no events,
    so only `interactive` envelopes arrive. Slack's `hello`, `disconnect` and keep-alive frames are not recorded.

A record holds:

- the time, and the direction: **Sent** (→) or **Received** (←);
- the operation as its protocol names it: the method of the Telegram Bot API (`sendMessage`, `editMessageText`,
  `getUpdates`), the operation of Mattermost's REST API in lower camel case (`createPost`, `patchPost`, `getPing`), the
  operation of the Bridge protocol (`getInfo`, `postMessage`, `pollEvents`), the method of Slack's Web API as Slack
  names it (`chat.postMessage`, `chat.update`, `apps.connections.open`), `response_url` for an answer sent to a press's
  `response_url`, `event` or the request of a template (`create`, `update`, `open_thread`, `reply_in_thread`) for an
  outgoing webhook, and `press`, `update`, `push` or `interactive` for requests that reached Muster;
- the method, the URL, the request headers and body, and the answer's status, headers and body — none for a request
  that got no answer;
- the latency in milliseconds, the path — direct or through the proxy — and the attempt;
- for a request that failed, its error class, what failed — the codes of the checks, such as a DNS lookup that failed
  or no answer in time — and the error text;
- for a request of a check or a test, its kind — **Connection check**, **Check before saving**, **Destination check**,
  **Test message** or **Broken probe** — and its check run, which the requests of one check or test share;
- the Connection or the outgoing webhook Destination it belongs to, and the Destination and the Alert Group it
  concerns, when it concerns one.

## What is not recorded

- A long poll that ended without events: an empty `getUpdates` of Telegram or `pollEvents` of a bridge.
- A request to a callback address whose path names no Connection, or a deleted one.
- The requests of OIDC sign-in and of the outgoing heartbeat.
- The requests of `muster doctor` and `muster bridge check`, which run outside the server.

## Bounds

The bounds are built in; nothing configures them.

`request_log.max_records`
:   The newest 500 records of each Connection, of each outgoing webhook Destination, and of the checks before saving of
    new Connections in an Organization.

`request_log.max_age`
:   7 days on the business clock.

`request_log.body_max`
:   16 KB (16,384 bytes) of each request or answer body.

- A record past either bound is neither listed nor shown, even before it is deleted. The Leader deletes such records
  every minute (the task `request_log_pruning`).
- A longer body is cut at a character boundary and marked with its full size: the record shows "Cut at 16 KB of
  {size} KB". Bodies are stored as text; bytes that are not UTF-8 are replaced.
- A URL is kept up to 16 KB and the names and values of a request's or an answer's headers up to 64 KB in all; what is
  cut ends with "…".
- The body of a request that reached Muster, or of Muster's answer, that is larger than 256 KB, or that was not read to
  the end, is kept as its size only: the record shows "Not kept: {size} KB, too large or not read to the end".
- Writing a record never fails or delays the request it records beyond the write itself, which may take at most 2
  seconds. A record that cannot be written is dropped, logged as `request_log_write_failed` and counted in
  `muster_request_log_write_failures_total`; see [Log events](../reference/log-events.md) and
  [Metrics](../reference/metrics.md).

## Masking

Nothing secret is stored. Muster masks a record before it writes it: the requests it sends where they are made, which
knows each request's secrets, and the requests that reach it in one place shared by the three callback addresses.
Every masked value reads `[redacted]`.

- **Secrets a request carries**, wherever they appear — the URL, the headers and both bodies: a bot token, also inside
  a Telegram URL, the proxy password, an outgoing webhook's Secrets and Signing secret, a bridge's push secret, a
  secret in a query.
- **Headers whose values are always masked**, whatever they hold: `Authorization`, `Proxy-Authorization`, `Cookie`,
  `Set-Cookie`, `X-Telegram-Bot-Api-Secret-Token`, `X-Slack-Signature` and `webhook-signature`, the signature header of
  outgoing webhooks and of pushed Bridge events.
- **The URL** keeps no user information, and the path of a Connection's base URL, which may be a secret — such as the
  path of a bridge behind a reverse proxy — is shown as `[redacted]`, as in errors.
- **Values that authenticate a person**: the signed action ids of buttons, which authenticate a Mattermost or a Slack
  press, the `key_id` and the callback `secret` in the integration data of a Mattermost button, in the posts Muster
  sends and in the presses it receives, and the tokens and codes of Account links — `/start <token>` in a Telegram update, the `token` of an
  `account_link` event, the code in a direct message.
- **Direct messages that Page people**. Muster masks the recipient's messenger id and private chat id in calls to
  the messenger, as well as the signed button data. Message text can still appear in the Request log, including
  the Alert Group title and any label values it contains. The Page and delivery rows store no text. The Audit log
  records rule changes and Commands, with no entry for sending a direct message.
- **What a Notification gateway is sent**: the `contact` and the `text` of every request to `sendNotification`, in the
  request and in its answer, since a contact is personal data and the text names Alert Groups or carries the code that
  confirms a contact ([Notification gateways](../messengers/notification-gateways.md#privacy)). They are masked as the
  values of the JSON members `contact` and `text`, also in a problem that quotes the request as JSON inside a JSON
  string, one level deep, and, from six characters on, wherever they appear; JSON quoted two levels deep, or member
  names written with `\u` escapes, are covered only by the masking from six characters on. A contact shorter than six
  characters, such as an extension `1234`, that a gateway repeats in free text outside a JSON member is not masked
  there, since masking its digits would mask them in every time and id of the record too.
- **What Slack sends and answers with**: the bot token and the app-level token, the Slack signing secret, the address
  that `apps.connections.open` answers with, whose single-use `ticket` opens a socket, the `response_url` of a press,
  and the legacy verification `token` that every Slack payload still carries.

Headers and bodies are untrusted text. The record view shows them as plain text and never renders HTML or Markdown.

## Who may read it

To list the records of a Connection, or of a check run
:   needs: `connections:read`

To list the records of a Destination
:   needs: `destinations:read`

To open a record of a Connection, or of a check before saving
:   needs: `connections:read`

To open a record of an outgoing webhook Destination
:   needs: `destinations:read`

A messenger Destination's requests are its Connection's: its list shows the records of its Connection that concern
it, and opening one of them needs `connections:read`. The built-in Roles — Admin, Responder and Viewer — hold both
Permissions; a Personal access token may hold fewer.

## Where to find it

The Request log of a Connection, or of an outgoing webhook Destination, is a tab of its page:

1. Open **Connections → a Connection**, of any type, or **Destinations → an outgoing webhook**, and select the tab
   **Request log**. A messenger Destination's page has no tab of its own. The list shows, newest first, the time in
   your time zone, the direction arrow, the operation with the kind of check below it, the status — or, without an
   answer, what failed — and the latency; **Load more** shows older records.

    ![The tab Request log of the Mattermost Connection: the requests of its check, with the operation, the status and the latency](../assets/screenshots/operations/request-log/01-connection-request-log.png){ .screenshot }

2. Narrow the list by **Direction**, **Status** — the class `2xx`, `3xx`, `4xx`, `5xx` or **No answer** — and
   **Operation**, and select **Apply**. The filters are kept in the address, such as
   `?tab=request-log&direction=inbound&status_class=4xx`, so a link to a filtered list can be shared.
3. Select an operation to open its record: the request — method, URL, headers, body — and the answer — status,
   headers, body — side by side on a wide screen and one under the other on a narrow one; a JSON body is indented.
   **Copy URL**, **Copy headers** and **Copy body** copy each, the body as it is stored rather than indented. A record
   links to its Destination, its Alert Group and the other requests of its check.

    ![A record of the Request log: the request getMe to the Mattermost server with its headers, the token redacted, and the answer 200 with its body](../assets/screenshots/operations/request-log/02-record.png){ .screenshot }

The same records show in two more places:

- **The Alert Group page → Delivery → Requests** on each Destination's row: what was sent to that Destination for this
  Alert Group and what came back.
- **Requests of this check** under the result of the Connection check, of the check before saving and of the
  Destination's check and test: the requests that check or test made.

The API reads the same records: `listRequestLog` and `getRequestRecord` in the [API reference](../reference/api.md),
with the check run in the results of the Connection check, the check before saving, the Destination check and the
Destination test.

## Examples

- **Button presses in Mattermost do nothing.** Filter the Connection's Request log by **Received**. No `press` at all
  means that the Mattermost server does not reach Muster: see
  [Let button presses reach Muster](../messengers/mattermost.md#let-button-presses-reach-muster). A `press` that Muster
  answered shows the answer the person got, such as the text that their account is not linked.
- **Button presses in Slack do nothing.** In the HTTP event mode, filter the Connection's Request log by **Received**.
  No `interactive` at all means that Slack does not reach Muster: see [Socket Mode or
  HTTP](../messengers/slack.md#socket-mode-or-http). An `interactive` answered `401` means a wrong Slack signing secret,
  a clock further than `slack.request_tolerance` from Slack's, or a Connection in Socket Mode. In Socket Mode, an
  `interactive` is recorded for each press, and the Connection page says whether another program shares the app.
- **A Root message looks wrong.** On the Alert Group page, open **Requests** of that Destination: the `createPost`,
  `sendMessage` or `postMessage` shows the body Muster sent and what the messenger answered.
- **A bridge refuses a message.** The Connection's Request log shows the `postMessage`, the problem the bridge answered
  with its detail, and the latency.
- **A check before saving fails.** **Requests of this check** shows what the address answered, such as an HTML page
  of a reverse proxy instead of the bridge's info.
- **Pushed events are refused.** A bridge that signs its pushes with an old secret shows each `push` answered `401`.
- **An outgoing webhook fails.** The Destination's Request log, filtered by `5xx`, shows each attempt with the
  endpoint's status and body.
