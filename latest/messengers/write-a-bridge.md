# Write a bridge

A **bridge** connects Muster to a messenger that Muster does not support natively. This page is for the people who
write one. It starts with the bridge libraries, which do the protocol's part of a bridge, and then describes the
**Bridge protocol** step by step for a bridge written without a library. If you run a bridge that somebody else wrote,
read [Connect a messenger through a bridge](bridge.md) instead.

## What a bridge is, and when to write one

Muster has native support for [Mattermost](mattermost.md), [Slack](slack.md) and [Telegram](telegram.md). For any other
messenger, Muster talks to a bridge: a small HTTP service that you write and run. Muster calls the bridge to post, edit
and reply to messages. The bridge calls the messenger. When people press a button or write in a Thread, the bridge
reports it back to Muster as an **event**.

Write a bridge when your team uses a messenger with a bot API that Muster does not support. A bridge does not need to
live in Muster's repository, and it may stay closed: the protocol is MIT licensed (see [Licence](#licence)).

```mermaid
flowchart TB
  subgraph muster["Muster"]
    calls["Delivery worker and interactive path"]
    poller["Poller"]
    callback["Push callback on the ingest listener"]
    handler["Commands and Account links"]
    health["Destination health"]
  end
  subgraph bridge["Your bridge"]
    api["Bridge protocol: the /v1/ operations"]
    queue["Event queue"]
  end
  messenger["Your messenger"]

  calls -- "getInfo, postMessage, editMessage, replyInThread, checkChannel, answerEvent, findUsers, sendDirectMessage, editDirectMessage" --> api
  api -- "calls the messenger's own API" --> messenger
  messenger -- "presses, Thread messages, direct messages, deletions" --> queue
  poller -- "poll mode: pollEvents" --> queue
  queue -. "push mode: bridgeEvent, signed" .-> callback
  poller --> handler
  callback --> handler
  api -. "answers and error classes" .-> health
  health -- "Broken, every 5 minutes: the oldest waiting delivery, or checkChannel when nothing waits" --> api
```

Muster is always the caller of the `/v1/` operations, and the bridge is always the caller of the messenger. Events
travel the other way, in one of two modes that the Admin chooses on the Bridge Connection: Muster **polls** the bridge
with `pollEvents`, or the bridge **pushes** each event, signed, to Muster's callback address. The bridge answers every
call with a result or an error class, and Muster turns those into the health of the Destination: a Destination whose
bridge keeps failing, or refuses the channel, becomes Broken until a check succeeds (see
[Run your bridge](#run-your-bridge)).

Terms follow Muster's glossary: a **Root message** is the one editable message that shows an Alert Group in a channel
of the messenger, its **Thread** holds the replies under it, and a **Mention** is a deliberate @-reference. A **Bridge
Connection** in Muster is one bot of your messenger behind one bridge: one token is one bot.

## Start with a library

Most bridge authors should not write the protocol again. A bridge library does the protocol's part of a bridge, and
you write only the calls to your messenger.

### What a library does, and what is left to you

A library:

- serves every operation of the protocol under `/v1/`;
- checks the token of each bot in constant time, and keeps the events and idempotency keys of each bot apart;
- validates every request against `api/bridge.yaml` and every answer before it is sent, and enforces the bridge's
  limits;
- keeps each `Idempotency-Key` with its result and answers a repeated key with that result and `replayed: true`;
- builds the answer to `getInfo` from the features and limits you give it;
- answers failures as problems with an error class, and never logs a token or a push secret;
- queues events for `pollEvents`, and pushes them with Standard Webhooks signatures and retries;
- turns a direct message that carries an Account link token into an `account_link` event.

You write:

- the calls to your messenger: post, edit, reply in a Thread, check a channel and show an answer to a person, and,
  where the messenger offers them, finding a person, sending a direct message and deleting a message;
- the mapping of the messenger's failures to the five error classes (see [Error classes](#error-classes));
- the reports of what people do: a press, a message in a Thread, a deleted message and a direct message;
- the rendering of the envelope in the messenger's markup (see [Rendering the envelope](#rendering-the-envelope)).

The Go library, `muster-bridge-go`, is released from its own repository, under the MIT licence and without a CLA. The
same holds for every bridge library of the project.

### The Go library

The Go module is `github.com/muster-io/muster-bridge-go`, and its package is `bridge`.

```sh
go get github.com/muster-io/muster-bridge-go
```

Each release of a library is a tag `vX.Y.Z`, and `go get` without a version takes the newest release. Versions stay
`0.x` until Muster 1.0, and every library release speaks the protocol versions Muster supports at that time, today
protocol version 1; a breaking protocol change is a new protocol version, not a new major version of a library.

**1. Implement `bridge.Messenger`.** It has five methods, each given the name of the bot whose token Muster sent:
`PostMessage`, `EditMessage`, `ReplyInThread`, `CheckChannel` and `AnswerEvent`. The sketch below is for Parley, a
fictional messenger; its client `parleyClient` stands for whatever library your messenger has.

```go
// parleyMessenger is the bridge's calls to the fictional messenger Parley.
type parleyMessenger struct{ api *parleyClient }

// mention is how Parley writes a mention of a person.
func mention(p bridge.Mention) string { return "<@" + p.ExternalId + ">" }

func (m *parleyMessenger) PostMessage(ctx context.Context, bot string, in bridge.MessageInput) (
	bridge.MessagePosted, error) {
	body := bridge.ReplaceMentions(in.Body, in.Mentions, mention)
	id, err := m.api.Send(ctx, in.ChannelId, render(in.Title, body))
	if err != nil {
		return bridge.MessagePosted{}, classify(err)
	}
	return bridge.MessagePosted{MessageId: id}, nil
}

func (m *parleyMessenger) EditMessage(ctx context.Context, bot, messageID string, in bridge.MessageContent) (
	bridge.MessageEdited, error) {
	if err := m.api.Edit(ctx, messageID, render(in.Title, in.Body)); err != nil {
		return bridge.MessageEdited{}, classify(err)
	}
	return bridge.MessageEdited{}, nil
}

func (m *parleyMessenger) ReplyInThread(ctx context.Context, bot, messageID string, in bridge.ThreadReplyInput) (
	bridge.ThreadReplyPosted, error) {
	var thread string
	if in.ThreadRef != nil {
		thread = *in.ThreadRef
	}
	body := bridge.ReplaceMentions(in.Body, in.Mentions, mention)
	id, thread, err := m.api.Reply(ctx, messageID, thread, body)
	if err != nil {
		return bridge.ThreadReplyPosted{}, classify(err)
	}
	return bridge.ThreadReplyPosted{MessageId: id, ThreadRef: thread}, nil
}

func (m *parleyMessenger) CheckChannel(ctx context.Context, bot, channelID string) (string, error) {
	name, err := m.api.ChannelName(ctx, channelID)
	if err != nil {
		return "", classify(err)
	}
	return name, nil
}

// AnswerEvent answers an Account link in its direct chat, a Thread message in its Thread, and a press privately.
func (m *parleyMessenger) AnswerEvent(ctx context.Context, bot string, ev bridge.ReportedEvent, text string) (
	bridge.AnswerShownShownAs, error) {
	switch ev.Type {
	case bridge.EventTypeAccountLink:
		if err := m.api.SendDirect(ctx, ev.Chat, text); err != nil {
			return "", classify(err)
		}
		return bridge.AnswerShownShownAsDirect, nil
	case bridge.EventTypeThreadMessage:
		if _, _, err := m.api.Reply(ctx, ev.MessageID, ev.ThreadRef, text); err != nil {
			return "", classify(err)
		}
		return bridge.AnswerShownShownAsThread, nil
	default:
		if err := m.api.Whisper(ctx, ev.Chat, text); err != nil {
			return "", classify(err)
		}
		return bridge.AnswerShownShownAsEphemeral, nil
	}
}
```

For the features you declare, also implement `UserFinder` (when `UserLookup` is not `none`), `DirectMessenger` (when
the bridge offers direct messages), `DirectMessageEditor` (for [Pages](#pages-by-direct-message)) and `Deleter`
(when it offers deletion). `bridge.New` refuses a configuration whose
features lack their interface, or whose `info` would not match the protocol, and names the reason.

**2. Answer failures with error classes.** A method returns `bridge.TransientError`, `bridge.RateLimitedError`,
`bridge.GoneError` (with `bridge.ReasonEditWindowClosed` for an edit that the messenger refuses only for the message's
age), `bridge.ForbiddenError` or `bridge.InvalidError`. Any other error, and a panic, is answered as `transient`.

```go
// classify tells Muster what a failure of Parley means. Only the bridge knows.
func classify(err error) error {
	var pe *parleyError
	if !errors.As(err, &pe) {
		return bridge.TransientError("Parley did not answer.")
	}
	switch pe.Code {
	case "slow_down":
		return bridge.RateLimitedError(time.Duration(pe.RetryIn)*time.Second, bridge.ProblemScopeChannel,
			"Parley asks to slow down.")
	case "message_not_found", "thread_removed":
		return bridge.GoneError("The message no longer exists.")
	case "edit_too_old":
		return bridge.GoneError("The message can no longer be edited.", bridge.ReasonEditWindowClosed)
	case "channel_not_found", "not_a_member", "bot_banned", "no_permission":
		return bridge.ForbiddenError("The bot is not a member of this channel.")
	case "user_blocked_bot":
		return bridge.ForbiddenError("This person cannot receive a message from the bot.")
	case "text_too_long", "bad_request":
		return bridge.InvalidError("Parley refused the request.")
	default:
		return bridge.TransientError("Parley is not available.")
	}
}
```

**3. Create the bridge with `bridge.New`.** Give it the bot's token in `Config.Bots`, the features in
`Config.Capabilities` and the limits in `Config.Limits`, and mount `b.Handler()` behind an HTTP server. The code below
is the body of a function that returns an `error`.

```go
token, err := os.ReadFile("/run/secrets/muster-token")
if err != nil {
	return err
}
messenger := &parleyMessenger{api: &parleyClient{}}

b, err := bridge.New(bridge.Config{
	Name:          "parley-bridge",
	Version:       "0.1.0",
	MessengerName: "Parley",
	Bots:          []bridge.Bot{{Name: "main", Token: strings.TrimSpace(string(token))}},
	Limits:        bridge.Limits{MaxBodyLength: 4000},
	Capabilities: bridge.Capabilities{
		Buttons: &bridge.Capabilities_Buttons{MaxPerMessage: 5, MaxPerRow: 5, DataMaxBytes: 64,
			Styles: []bridge.ButtonStyle{bridge.ButtonStylePrimary, bridge.ButtonStyleSuccess,
				bridge.ButtonStyleNeutral, bridge.ButtonStyleDanger}},
		ThreadMessages: new(bridge.CapabilitiesThreadMessagesAll),
		PrivateAnswers: &[]bridge.CapabilitiesPrivateAnswers{bridge.CapabilitiesPrivateAnswersEphemeral},
	},
	UserLookup: bridge.InfoUserLookupNone,
}, messenger)
if err != nil {
	return err
}
defer b.Close(context.Background())

srv := &http.Server{
	Addr:              "127.0.0.1:8095",
	Handler:           b.Handler(),
	ReadHeaderTimeout: 10 * time.Second,
	// No WriteTimeout: pollEvents holds a request open for up to 60 seconds.
}
return srv.ListenAndServe()
```

`MaxBodyLength` is the longest `body` that your bridge always accepts, after its own rendering; the protocol's smallest
value is 500, and the library takes at most 100000. `Capabilities` lists the optional features: a nil member is a
feature the bridge does not offer, and Muster never calls an operation that the bridge did not declare. To serve the
handler under a path prefix, mount it with `http.StripPrefix`.

!!! warning "No WriteTimeout"
    `pollEvents` holds a request open for up to 60 seconds. Serve the handler with no `WriteTimeout`, or one above 75
    seconds. A shorter one cuts a poll off without an answer, and its events reach Muster late.
    `ReadHeaderTimeout` and `IdleTimeout` are safe to set.

**4. Report what happens in the messenger.** When a person presses a button, writes in a Thread, deletes a message of
the bot or writes to the bot, call `b.Press`, `b.ThreadMessage`, `b.MessageDeleted` or `b.DirectMessage`. Each returns
at once, so confirm a press to your messenger within its deadline whatever Muster does. Give the messenger's own id of
the update as `UpdateID`: an update that the messenger delivers twice is then queued once.

```go
// onPress is called when a person presses a button in Parley. chat is what AnswerEvent needs to whisper to
// the person; the library keeps it with the event and never sends it to Muster.
func onPress(ctx context.Context, b *bridge.Bridge, updateID, messageID, data, chat string, who bridge.Person) error {
	// ... confirm the press to Parley first, then report it. Press returns at once.
	return b.Press(ctx, "main", bridge.Press{
		UpdateID: updateID, MessageID: messageID, User: who, Data: data, Chat: chat,
	})
}
```

`Chat` comes back as `ReportedEvent.Chat` when Muster answers the event; `b.ThreadMessage` and `b.DirectMessage` take
one too.

A direct message whose whole text is an Account link token becomes an `account_link` event; any other direct message is
ignored.

**5. Turn Mention markers into mentions.** `bridge.ReplaceMentions(body, mentions, render)` replaces each marker
`[@Name](muster-mention:ref)` by what `render` returns for its entry in `mentions`, as the sketch above does. For a
bridge without `NativeMentions`, pass a nil `render` and the markers become plain names.

**6. Push, if you want it.** Give a bot a `bridge.PushTarget` with the callback address that its Bridge Connection
shows and the push secret you entered on it, in `Config.Bots` or later with `b.SetPush`. `b.Close` stops the pushers.

**7. Use a `Store` that survives restarts.** `bridge.NewMemoryStore`, the default, keeps the idempotency keys and the
queued events in memory. A restart forgets them: a retried request that Muster sends after the restart then posts a
second message, and events that Muster has not collected are lost. Implement `bridge.Store` over your database and
set `Config.Store`. Long polls and pushers are woken in the process that queued an event, so with several processes
over one store, run each bot in one process only.

**8. Check it.** Run `muster bridge check` against your bridge (see [Test your bridge](#test-your-bridge)).

The library's repository has a complete bridge in one file, `examples/minimal`: its messenger lives in memory and
writes every message the bot posts to the log. From a clone of the repository, with Go 1.26 or newer, run it with a
token, the one a Bridge Connection in Muster would hold:

```sh
git clone --branch v0.1.2 https://github.com/muster-io/muster-bridge-go && cd muster-bridge-go
printf example-token > /tmp/bt
go run ./examples/minimal -token-file /tmp/bt
```

It listens on `127.0.0.1:18095` and knows the channels `alerts` and `ops` and the people `alice` and `bob`.
In `v0.1.2`, direct messages carry Account link codes only. A check that includes the
[Page step](#pages-by-direct-message) skips it for this version. In another terminal:

```sh
curl -s -o /dev/null -w '%{http_code}\n' 127.0.0.1:18095/v1/info          # 401: no token
curl -s -H 'Authorization: Bearer example-token' 127.0.0.1:18095/v1/info \
  | jq -c '{protocol_version, user_lookup}'                                 # {"protocol_version":"1","user_lookup":"login"}
```

Then run `muster bridge check` against it, here from Muster's image, which reaches the host's loopback with
`--network host` on Linux only:

```sh
docker run --rm --network host -v /tmp/bt:/token:ro ghcr.io/muster-io/muster:latest bridge check \
  http://127.0.0.1:18095 --token-file /token --channel alerts --forbidden-channel nobot --handle alice \
  --no-interactive
```

```text
PASS info
ROLES messenger
PASS channel_check
PASS post
PASS replayed_key
PASS buttons
PASS edit
PASS thread_reply
PASS thread_ref
PASS forbidden_channel
PASS user_lookup
PASS direct_message
SKIP direct_message_page: the bridge does not offer direct_messages.pages
SKIP structured_blocks: the bridge does not offer structured_blocks
SKIP edit_thread_reply: the bridge does not offer edit_thread_replies
PASS delete
PASS poll
SKIP press: --no-interactive
SKIP push: --no-interactive
PASS answer
SKIP notification: the bridge is not in the role gateway
SKIP notification_acknowledged: the bridge is not in the role gateway
```

The package documentation on pkg.go.dev describes what the library does for every operation.

### The Python library

The Python library is `muster-bridge` on PyPI, and its import package is `muster_bridge`. It needs Python 3.11 or
newer and depends only on Starlette, httpx and pydantic 2. Like the Go library, it is released from its own repository,
`muster-bridge-python`, under the MIT licence and without a CLA.

```sh
python3 -m venv .venv && . .venv/bin/activate
pip install muster-bridge
```

Its versions stay `0.x` until Muster 1.0 and speak the protocol versions Muster supports, as the Go library's do.

The library serves the protocol as an ASGI application, `BridgeApp`, and calls your code with `async` methods on the
event loop that serves the bridge. Call your messenger with an asynchronous client, or move a blocking call off the
loop with `asyncio.to_thread`.

**1. Implement `Messenger`.** It is a protocol of five coroutines, each given the name of the bot whose token Muster
sent: `post_message`, `edit_message`, `reply_in_thread`, `check_channel` and `answer_event`. Define them with
`async def`. The sketch below is for Parley, the same fictional messenger; its asynchronous client `ParleyClient`
stands for whatever library your messenger has.

```python
from muster_bridge import (
    AnswerShownShownAs,
    Mention,
    MessageContent,
    MessageEdited,
    MessageInput,
    MessagePosted,
    ReportedEvent,
    ThreadReplyInput,
    ThreadReplyPosted,
    replace_mentions,
)


def mention(m: Mention) -> str:
    """Write a mention of a person as Parley does."""
    return f"<@{m.external_id}>"


class ParleyMessenger:
    """The bridge's calls to the fictional messenger Parley."""

    def __init__(self, api: ParleyClient) -> None:
        self.api = api

    async def post_message(self, bot: str, message: MessageInput) -> MessagePosted:
        body = replace_mentions(message.body, message.mentions, mention)
        try:
            message_id = await self.api.send(message.channel_id, render(message.title, body))
        except ParleyError as error:
            raise classify(error) from error
        return MessagePosted(message_id=message_id)

    async def edit_message(self, bot: str, message_id: str, content: MessageContent) -> MessageEdited:
        try:
            await self.api.edit(message_id, render(content.title, content.body))
        except ParleyError as error:
            raise classify(error) from error
        return MessageEdited()

    async def reply_in_thread(self, bot: str, message_id: str, reply: ThreadReplyInput) -> ThreadReplyPosted:
        body = replace_mentions(reply.body, reply.mentions, mention)
        try:
            reply_id, thread = await self.api.reply(message_id, reply.thread_ref, body)
        except ParleyError as error:
            raise classify(error) from error
        return ThreadReplyPosted(message_id=reply_id, thread_ref=thread)

    async def check_channel(self, bot: str, channel_id: str) -> str:
        try:
            return await self.api.channel_name(channel_id)
        except ParleyError as error:
            raise classify(error) from error

    async def answer_event(self, bot: str, event: ReportedEvent, text: str) -> AnswerShownShownAs:
        """Answer an Account link in its direct chat, a Thread message in its Thread, and a press privately."""
        try:
            if event.type == "account_link":
                await self.api.send_direct(event.chat, text)
                return AnswerShownShownAs.direct
            if event.type == "thread_message":
                await self.api.reply(event.message_id, event.thread_ref, text)
                return AnswerShownShownAs.thread
            await self.api.whisper(event.chat, text)
            return AnswerShownShownAs.ephemeral
        except ParleyError as error:
            raise classify(error) from error
```

For the features you declare, also implement `UserFinder` (`find_user`, when `user_lookup` is not `none`),
`DirectMessenger` (`send_direct_message`, when the bridge offers direct messages), `DirectMessageEditor`
(`edit_direct_message`, for [Pages](#pages-by-direct-message)) and `Deleter` (`delete_message`, when it offers
deletion). `BridgeApp` raises `ConfigError` for a configuration whose features lack their methods, or whose
`info` would not match the protocol, and names every reason.

**2. Answer failures with error classes.** A method raises `Transient`, `RateLimited` (with the wait `retry_after` in
seconds, and `scope` `"channel"` or `"bot"`), `Gone` (with `edit_window_closed=True` for an edit that the messenger
refuses only for the message's age), `Forbidden` or `Invalid`. Each takes a `detail` that Muster shows the Admin, so
keep secrets out of it. Any other exception is answered as `transient`, with a generic detail that carries none of its
text.

```python
from muster_bridge import BridgeError, Forbidden, Gone, Invalid, RateLimited, Transient


def classify(error: ParleyError) -> BridgeError:
    """Tell Muster what a failure of Parley means. Only the bridge knows."""
    match error.code:
        case "slow_down":
            return RateLimited("Parley asks to slow down.", retry_after=error.retry_in, scope="channel")
        case "message_not_found" | "thread_removed":
            return Gone("The message no longer exists.")
        case "edit_too_old":
            return Gone("The message can no longer be edited.", edit_window_closed=True)
        case "channel_not_found" | "not_a_member" | "bot_banned" | "no_permission":
            return Forbidden("The bot is not a member of this channel.")
        case "user_blocked_bot":
            return Forbidden("This person cannot receive a message from the bot.")
        case "text_too_long" | "bad_request":
            return Invalid("Parley refused the request.")
        case _:
            return Transient("Parley is not available.")
```

**3. Create the bridge with `BridgeApp`.** Give its `Config` the bot's token in `bots`, the features in
`capabilities` and the limits in `limits`, and serve the `BridgeApp` with uvicorn or another ASGI server.

```python
from pathlib import Path

import uvicorn

from muster_bridge import (
    Bot,
    BridgeApp,
    ButtonStyle,
    Capabilities,
    CapabilitiesButtons,
    CapabilitiesPrivateAnswer,
    CapabilitiesThreadMessages,
    Config,
    Limits,
)

token = Path("/run/secrets/muster-token").read_text(encoding="utf-8").strip()

config = Config(
    name="parley-bridge",
    version="0.1.0",
    messenger_name="Parley",
    bots=[Bot(name="main", token=token)],
    limits=Limits(max_body_length=4000, edit_max_age_seconds=None),
    capabilities=Capabilities(
        buttons=CapabilitiesButtons(
            max_per_message=5,
            max_per_row=5,
            data_max_bytes=64,
            styles=[ButtonStyle.primary, ButtonStyle.success, ButtonStyle.neutral, ButtonStyle.danger],
        ),
        thread_messages=CapabilitiesThreadMessages.all,
        private_answers=[CapabilitiesPrivateAnswer.ephemeral],
    ),
    user_lookup="none",
)
bridge = BridgeApp(config, ParleyMessenger(ParleyClient()))

uvicorn.run(bridge, host="127.0.0.1", port=8095)
```

`max_body_length` is the longest `body` that your bridge always accepts, after its own rendering; the protocol's
smallest value is 500, and the library takes at most 100000. `Limits` also needs `edit_max_age_seconds`, how long the
bot can edit a message after posting it, or `None` when edits never expire. A member of `Capabilities` left `None` is
a feature the bridge does not offer, and Muster never calls an operation that the bridge did not declare.

To serve the bridge under a path of a Starlette or FastAPI application, mount it there and pass its `lifespan` to the
application. The base URL of the Bridge Connection then ends with that path.

```python
from fastapi import FastAPI

app = FastAPI(lifespan=bridge.lifespan)
app.mount("/bridge", bridge)
```

Starlette runs the lifespan of the top-level application only, and the bridge's lifespan starts and stops its pushers.
An application with a lifespan of its own enters the bridge's in it, with `async with bridge.lifespan(app):`. A
`BridgeApp` has one lifespan, and its end stops the pushers for good: a program or a test that starts the application
again makes a new `BridgeApp`.

!!! warning "A read timeout above 75 seconds"
    `pollEvents` holds a request open for up to 60 seconds. uvicorn sets no timeout that cuts such a request short, but
    a proxy in front of the bridge needs a read timeout above 75 seconds. A shorter one cuts a poll off without an
    answer, and its events reach Muster late.

**4. Report what happens in the messenger.** When a person presses a button, writes in a Thread, deletes a message of
the bot or writes to the bot, await `bridge.press(...)`, `bridge.thread_message(...)`, `bridge.message_deleted(...)`
or `bridge.direct_message(...)`, all four coroutines, in the event loop that serves the bridge. Each queues
the event and returns at once, so confirm a press to your messenger within its deadline whatever Muster does. Give the
messenger's own id of the update as `update_id`: an update that the messenger delivers twice is then queued once.

```python
from muster_bridge import BridgeApp, Person


async def on_press(bridge: BridgeApp, update_id: str, message_id: str, data: str, chat: str, who: Person) -> None:
    """Report a press in Parley.

    chat is what answer_event needs to whisper to the person; the library keeps it with the event and never sends it
    to Muster.
    """
    # ... confirm the press to Parley first, then report it. press returns at once.
    await bridge.press("main", message_id=message_id, user=who, data=data, update_id=update_id, chat=chat)
```

`chat` comes back as `ReportedEvent.chat` when Muster answers the event; `thread_message` and `direct_message` take
one too. `Person` and the other models validate when they are built, so cut a display name to 200 characters before you
build the `Person` of a report. A report raises `UnknownBotError` for a bot that the `Config` lacks, `NotOfferedError`
for a feature that the bridge does not offer, and `InvalidEventError` for an event that would not match the protocol.
From another thread, hand the coroutine to the event loop with `asyncio.run_coroutine_threadsafe`.

A direct message whose whole text is an Account link token becomes an `account_link` event; any other direct message is
ignored.

**5. Turn Mention markers into mentions.** `replace_mentions(body, mentions, render)` replaces each marker
`[@Name](muster-mention:ref)` by what `render` returns for its entry in `mentions`, as the sketch above does. For a
bridge without `native_mentions`, pass `None` as `render` and the markers become plain names.

**6. Push, if you want it.** Give a bot a `PushTarget` with the callback address that its Bridge Connection shows and
the push secret you entered on it, in `Bot(push=...)` or later with `bridge.set_push(bot, target)`, from the thread of
the event loop that serves the bridge. The end of the bridge's lifespan, or `await bridge.aclose()`, stops the
pushers; the events stay queued for polling.

**7. Use a `Store` that survives restarts.** `MemoryStore`, the default, keeps the idempotency keys and the queued
events in memory. A restart forgets them: a retried request that Muster sends after the restart then posts a second
message, and events that Muster has not collected are lost. Implement the protocol `Store` over your database and pass
it as `Config(store=...)`. Long polls and pushes are woken in the process that queued an event, so with several
processes over one store, run each bot in one process only.

**8. Check it.** Run `muster bridge check` against your bridge (see [Test your bridge](#test-your-bridge)).

The library's repository has a complete bridge in one file, `examples/memory_bridge.py`: its messenger lives in memory
and writes every message the bot posts to the log. With the library installed as above, clone the repository, install
uvicorn beside the library and run the example with a token, the one a Bridge Connection in Muster would hold:

```sh
git clone --branch v0.1.2 https://github.com/muster-io/muster-bridge-python && cd muster-bridge-python
pip install uvicorn
printf example-token > /tmp/bt
python examples/memory_bridge.py --token-file /tmp/bt
```

Like the Go library's example, it listens on `127.0.0.1:18095`, knows the channels `alerts` and `ops` and the people
`alice` and `bob`. The `curl` calls and the `muster bridge check` command of [the Go library](#the-go-library)
give the same answers with the default features. The `v0.1.2` example sends Account link codes and skips the
[Page step](#pages-by-direct-message). Set `BRIDGE_FEATURES` to limit the features it offers.
Outside the protocol, the example serves `POST /demo/press`, which presses the first button of a message as a person,
so that a script can play the person of an interactive check. It has no authentication of its own: keep it on
loopback.

The library's README and the docstrings of the package describe what the library does for every operation.

### The example bridge

The **example bridge** is built on the Go library and lives in its repository, in `examples/chat`. It is a small chat
that runs in memory, with a web page: channels, Threads, buttons, direct chats between a person and the bot, and users
found by login. It offers both event delivery modes. Its direct chats support Account links by code, even though
the chat does not declare `direct_messages.pages`. Use it to try Muster without a real messenger. To test Pages,
use the [examples that support sending and editing them](#pages-by-direct-message).

Its image is `ghcr.io/muster-io/muster-example-bridge`, tagged `vX.Y.Z` with each release of the Go library; `edge`
follows the `master` branch of the library's repository.

```sh
docker run --rm -p 8095:8095 -e BRIDGE_TOKEN=example-token ghcr.io/muster-io/muster-example-bridge:v0.1.2
```

The page is then at `http://127.0.0.1:8095/`, and the protocol under `/v1/` on the same port. `BRIDGE_FEATURES` limits
the features the example offers, comma-separated: with `BRIDGE_FEATURES=thread_messages`, for one, it shows no buttons,
and people answer with Text commands in Threads.

!!! warning "The page has no authentication"
    The protocol under `/v1/` needs the token, but the example's page and its JSON API under `/chat/api/` have no
    authentication of their own: whoever reaches them reads every message and acts as any person. Keep the example on
    your machine's loopback, or put it behind an authenticating proxy.

**Next to `muster dev`:**

1. Start `muster dev` from a Muster checkout (`make dev`) and sign in.
2. Start the example on the host's loopback at `127.0.0.1:18095`. From a checkout of the library, `go run
   ./examples/chat -token-file <file>` listens there by default. With the image on Linux, use `--network host`, mount
   the token file, and give `-listen 127.0.0.1:18095 -token-file /token`, because the image listens on `:8095`
   otherwise. The image runs as the user 65532, so the mounted file must be readable by that user, for example with
   mode 0644. `muster dev` lets Muster call loopback addresses; elsewhere the Organization's outbound address policy
   blocks them, and you allow the example's address there.
3. Create a Bridge Connection with the base URL `http://127.0.0.1:18095`, the token you gave the example and the
   event delivery **Polling**. **Check connection** shows "Messenger: Example chat" and the features the example
   offers.
4. Create a Destination on that Connection for the channel `alerts`. **Send test message** makes the message
   "🧪 Test message" appear in `#alerts` on the page.
5. Alert Groups that a Route sends to the Destination appear in `#alerts`, one Root message each. A press acts for the
   Muster User whose account is linked to the person who pressed, so link an account first: copy the token from your
   profile, pick the person under "You are", open their direct chat with the bot under "Direct", and send the token.

**Next to the Quick start:** run the example as one more service of the compose project, so that Muster reaches it by
name and nothing on the host's loopback is involved.

1. In the directory of the [Quick start](../quick-start.md), where `docker-compose.yml` and `.env` are, add a token to
   `.env` and write a file `compose.override.yaml` next to them, which Docker Compose merges into the project by itself.
   `docker compose up -d --wait` then starts the example, and leaves Muster running if it already runs:

    ```sh
    echo "EXAMPLE_BRIDGE_TOKEN=$(openssl rand -hex 16)" >> .env
    cat >compose.override.yaml <<'EOF'
    services:
      example-bridge:
        image: ghcr.io/muster-io/muster-example-bridge:v0.1.2
        environment:
          BRIDGE_TOKEN: ${EXAMPLE_BRIDGE_TOKEN}
        ports:
          - "127.0.0.1:8095:8095"
        restart: unless-stopped
    EOF
    docker compose up -d --wait
    ```

    The example's page is published on the loopback of the host only, at `http://127.0.0.1:8095/`, because it has no
    authentication (see the warning above). On a VM, reach it with an SSH tunnel, `ssh -L 8095:localhost:8095 <vm>`.
    The whole port is published, so `/v1/` is reachable on the host's loopback too, and it needs the token. Muster
    reaches
    the example inside the compose network.
2. Create a Bridge Connection with the base URL `http://example-bridge:8095`, the token from `.env`
   (`grep EXAMPLE_BRIDGE_TOKEN .env`) and the event delivery **Polling**. The Organization's outbound address policy
   is **Standard**, which allows the private address that the name resolves to; only loopback is blocked.
3. Then do the check of step 3 above, which shows "Messenger: Example chat", and steps 4 and 5: a Destination for the
   channel `alerts`, and an account link to press buttons. Do not create the loopback Connection of step 3.

To remove the example and keep Muster and its data, run `docker compose rm -sf example-bridge` and delete
`compose.override.yaml`. Do not run `docker compose down -v` for this: it deletes Muster's database too.

For **Push**, choose a push secret (see [Push](#push)), enter it in the Connection, and restart the example with
`BRIDGE_PUSH_URL` set to the callback address that the Connection shows, and the secret in `BRIDGE_PUSH_SECRET` or in
the file of `-push-secret-file`. With the compose service, set `BRIDGE_PUSH_URL` in the override's `environment` to the
callback address with the service name of Muster, `http://muster:8080/api/v1/callbacks/bridge/<id>`, not `localhost`:
the example reaches Muster inside the compose network.

## The protocol without a library

This part describes the protocol in the order a bridge author implements it. The full definition is the
[Bridge protocol reference](../reference/bridge/spec/index.html), rendered from `api/bridge.yaml`; the page
[Bridge protocol](../reference/bridge-protocol.md) in the Reference gives its version and the specification itself.
Every request and answer below follows that specification. The values in the examples are examples only.

**Conventions.**

- Every path is under `/v1/`. `GET /v1/info` returns `protocol_version` `"1"`. A bridge ignores request fields it does
  not know, and Muster ignores fields of `info` it does not know. A change that breaks existing bridges gets a new major
  path.
- Muster sends the Connection's token on every request as `Authorization: Bearer <token>`. The bridge answers `401` to
  a missing or wrong token. Muster sends the token only to the base URL saved on the Connection, and follows no
  redirects.
- The Bridge Connection's base URL may have a path prefix. Muster sends every request to `<base URL>/v1/…`.
- `message_id` and `channel_id` are opaque strings of up to 512 characters. Muster percent-encodes each as one path
  segment, and the bridge decodes it.
- Request bodies are JSON, with `Content-Type: application/json`. Errors are `application/problem+json`.
- One token is one bot. A bridge that serves several Connections tells them apart by the token.

**What every bridge implements:** `getInfo`, `postMessage`, `editMessage`, `replyInThread`, `checkChannel`,
`answerEvent`, and events by `pollEvents`, by the `bridgeEvent` push, or by both. A bridge sends at least
`account_link` events, because every bridge takes Account link tokens. Everything else is optional and declared in the
`capabilities` of `info`.

### `getInfo`

Muster calls it on every Connection check, and again before a call that depends on it when its copy is older than 10
minutes. A bridge whose features change is therefore picked up without a restart of Muster.

```http
GET /v1/info HTTP/1.1
Authorization: Bearer <token>
```

```json
{
  "protocol_version": "1",
  "bridge": { "name": "parley-bridge", "version": "0.1.0" },
  "messenger": { "name": "Parley" },
  "capabilities": {
    "buttons": { "max_per_message": 5, "max_per_row": 5, "data_max_bytes": 64,
                 "styles": ["primary", "success", "neutral", "danger"] },
    "thread_messages": "all",
    "direct_messages": { "bot_can_start": true },
    "private_answers": ["ephemeral"],
    "native_mentions": true,
    "group_mentions": true,
    "everyone_mentions": ["channel", "here"],
    "quiet_messages": true,
    "status_color": true
  },
  "limits": { "max_body_length": 4000, "edit_max_age_seconds": null },
  "user_lookup": "login",
  "event_delivery": ["poll", "push"],
  "link_url_template": "https://chat.example.org/bots/muster?start={token}"
}
```

- `messenger.name` is shown on the Connection and the Destinations.
- `limits.max_body_length` is the longest `body` you always accept, in code points, at least 500.
  `limits.edit_max_age_seconds` is how long after posting the bot can still edit a message, at least 300, or `null`
  when edits never expire.
- `user_lookup` is what a person enters to be found for an Account link by code: `email`, `login`, `username`,
  `user_id` or `none`.
- `event_delivery` lists the modes you offer, `poll`, `push` or both. Each Connection chooses one.
- `link_url_template` is an `http` or `https` link that opens a chat with the bot and hands it the Account link token,
  with `{token}` where the token goes. Use `null` or leave it out when your messenger has no such link.

The answer must match the protocol and be smaller than 64 KiB, or the Connection check fails.

### `checkChannel`

The Destination check. It must **not** post anything. Answer `200` only when the bot can post, edit its own messages and
reply in Threads in the channel. Muster runs it when a Destination is saved, when a person presses **Check**, and every
few minutes while the Destination is Broken.

```http
POST /v1/channels/ch-alerts/check HTTP/1.1
Authorization: Bearer <token>
```

```json
{ "channel_id": "ch-alerts", "name": "alerts" }
```

`name` is the channel's name as people see it. When the channel does not exist, or the bot cannot use it, answer
`forbidden` with a `detail` that a person can act on:

```json
{
  "title": "Forbidden",
  "status": 403,
  "detail": "The bot is not a member of this channel.",
  "class": "forbidden"
}
```

### `postMessage`

Posts a Root message, a Storm summary or a test message. The request carries an `Idempotency-Key`, and the answer
names the message for later edits and Thread replies.

```http
POST /v1/messages HTTP/1.1
Authorization: Bearer <token>
Idempotency-Key: <key>
Content-Type: application/json
```

```json
{
  "channel_id": "ch-alerts",
  "kind": "root",
  "status": "firing",
  "color": "#d32f2f",
  "emoji": "🔴",
  "title": "#42 HighErrorRate",
  "link": {
    "url": "https://muster.example.org/alert-groups/AGK7M3QX9P2RTA",
    "label": "Open in Muster"
  },
  "body": "[@Alice Smith](muster-mention:m1)\n\nprod · started 14:03\n\n> **namespace** payments\n\n- `api-7f9c` error rate 12 %\n- `api-5d2a` error rate 9 %\n\n[Runbook](https://wiki.example.org/runbooks/high-error-rate)",
  "buttons": [
    { "label": "Ack", "style": "primary", "data": "a1.k2.QmFzZTY0U2lnbmF0dXJlRXhhbXBsZQ" },
    { "label": "Resolve", "style": "success", "data": "a2.k2.U2Vjb25kU2lnbmF0dXJlRXhhbXBsZQ" }
  ],
  "mentions": [
    { "ref": "m1", "external_id": "u-alice", "display_name": "Alice Smith" }
  ],
  "notify": true
}
```

```json
{
  "message_id": "m-77",
  "thread_ref": null,
  "url": "https://chat.example.org/c/alerts/m-77",
  "truncated": false,
  "replayed": false
}
```

- `kind` is `root`, `storm_summary` or `test`. `status` is `firing`, `acknowledged`, `snoozed`, `resolved` or `storm`.
- `message_id` is opaque to Muster: encode in it whatever you need to edit the message and reply under it.
- `thread_ref` may be returned when the messenger's Thread id is known at once; otherwise the first `replyInThread`
  returns it (see [`thread_ref`](#thread_ref)).
- `url` is a link that opens the message in your messenger, if it has one. Muster shows it on the Alert Group page and
  links to it from the Thread of an older Root message.
- `truncated` is `true` when you shortened the body to fit your messenger (see
  [Rendering the envelope](#rendering-the-envelope)).

### `editMessage`

Replaces the whole message with the envelope of its new state. An edit is always Quiet and never carries Mentions, so
its body has no `channel_id`, `kind`, `mentions` or `notify`. An empty `buttons` removes the buttons. Editing to the
state that the message already shows is a success.

```http
PATCH /v1/messages/m-77 HTTP/1.1
Authorization: Bearer <token>
Content-Type: application/json
```

```json
{
  "status": "acknowledged",
  "color": "#f57c00",
  "emoji": "🟠",
  "title": "#42 HighErrorRate",
  "link": {
    "url": "https://muster.example.org/alert-groups/AGK7M3QX9P2RTA",
    "label": "Open in Muster"
  },
  "body": "prod · started 14:03\n\n> **namespace** payments\n\n- `api-7f9c` error rate 12 %\n- `api-5d2a` error rate 9 %",
  "buttons": [
    { "label": "Unack", "style": "neutral", "data": "a3.k2.VGhpcmRTaWduYXR1cmVFeGFtcGxl" },
    { "label": "Resolve", "style": "success", "data": "a2.k2.U2Vjb25kU2lnbmF0dXJlRXhhbXBsZQ" }
  ]
}
```

```json
{ "truncated": false }
```

A message that no longer exists is `gone`. An edit that the messenger refuses because the message is older than it
allows is `gone` with the `reason` `edit_window_closed` (see [Edit windows](#edit-windows)).

### `replyInThread`

Posts a reply in the Thread of a message, usually a Root message. Muster sends the last `thread_ref` it received for
that message, or `null` when it has none, and the bridge creates the Thread if its messenger needs that.

```http
POST /v1/messages/m-77/thread-replies HTTP/1.1
Authorization: Bearer <token>
Idempotency-Key: <key>
Content-Type: application/json
```

```json
{
  "thread_ref": null,
  "body": "New alert: `api-1c3e` error rate 14 %",
  "buttons": [],
  "mentions": [],
  "notify": false
}
```

```json
{
  "message_id": "m-78",
  "thread_ref": "t-77",
  "truncated": false,
  "replayed": false
}
```

`message_id` of the answer identifies the reply. A press on its buttons names it. A Thread that no longer
exists, or a message that was deleted, is `gone`. A reply may carry buttons, such as "Still on it" on a
Reminder, when the bridge declares `buttons`. A reply can also carry [ordered blocks](#render-the-structured-layout).
Use the returned `message_id` and `thread_ref` when [editing that reply](#editing-a-thread-reply).

### Events and `answerEvent`

The rest of the required protocol is the way a person's actions reach Muster, and the way Muster answers them:

- `pollEvents`, `GET /v1/events`, returns the events after a cursor, and the `bridgeEvent` push posts each event,
  signed, to Muster's callback address. A bridge offers either or both; the Admin chooses one per Connection. See
  [Events](#events).
- `answerEvent`, `POST /v1/answers`, shows Muster's answer to the person behind an event. See
  [Presses within 3 seconds, and answers later](#presses-within-3-seconds-and-answers-later).

### Optional: `deleteMessage`, `findUsers` and `sendDirectMessage`

- `DELETE /v1/messages/{message_id}` is offered when `capabilities.delete` is declared. Muster L1 never deletes
  messages; the operation is reserved so that a later version of Muster can remove its test messages without a new
  protocol version. A message that no longer exists is a success, `204`.
- `GET /v1/users?handle=alice` is offered when `user_lookup` is not `none`. Muster calls it when a person asks to link
  an account by a code. The answer lists the one account with that handle, or none; a handle you cannot search for is
  `invalid`.
- `POST /v1/direct-messages` sends [Pages](#pages-by-direct-message) with `direct_messages.pages`. With
  `direct_messages.bot_can_start`, it sends the code of an Account link. An account that cannot receive a message from the bot is `forbidden`.

```http
GET /v1/users?handle=alice HTTP/1.1
Authorization: Bearer <token>
```

```json
{ "items": [ { "external_id": "u-alice", "display_name": "Alice Smith", "handle": "alice" } ] }
```

```http
POST /v1/direct-messages HTTP/1.1
Authorization: Bearer <token>
Idempotency-Key: <key>
Content-Type: application/json
```

```json
{
  "user_external_id": "u-alice",
  "body": "You requested a link to Muster. Do not share this code.\n\n**K7M3Q9XT**"
}
```

```json
{ "message_id": "dm-12", "replayed": false }
```

### Pages by direct message

The optional `pages` flag in version 1 lets a messenger bridge deliver [Pages](../concepts/notification-rules.md#direct-messages).
For the Page check, use the example and library from the same revision. The `v0.1.2` examples above send
Account link codes only. The following changes add both `DirectMessenger` support for Pages and the separate
`DirectMessageEditor`.

- [Go #34](https://github.com/muster-io/muster-bridge-go/pull/34) enables Pages in `examples/minimal`.
- [Python #45](https://github.com/muster-io/muster-bridge-python/pull/45) enables Pages in `examples/memory_bridge.py`.

With their default features, run [the check](#muster-bridge-check) with `--handle alice` against either updated
example. Expect `PASS direct_message_page`. Go's `examples/chat` still sends only codes for Account links, even
with the updated library. Its check skips `direct_message_page`.

```json
{ "capabilities": { "direct_messages": { "bot_can_start": true, "pages": true } } }
```

Declare this in `info` only if the bot can send **and edit** Pages. Use `bot_can_start: false` if the person must
write first. Then Muster needs proof that this person sent an Account link token to this bot. After a bot change,
link again by token. A bridge that only serves as a Notification gateway cannot deliver these Pages.

1. **Send.** A `layout` in `sendDirectMessage` identifies a Page. Render the CommonMark `body` or the plain text
   of the layout. For the layout, show the first two notices (three on an edit), title, sole link and remaining
   notices, each on its own line. If you declare `buttons`, show the supplied buttons in order and keep their
   signed `data` unchanged. Answer `201` with `chat_id`, `message_id` and `replayed: false`. Reusing the same
   `Idempotency-Key` returns both ids and `replayed: true`. A code needs no chat id.
2. **Press.** Confirm the press to the messenger within its deadline. Report a `press` with `direct_chat_id`
   equal to the returned `chat_id`, the original `message_id`, the actual person and the unchanged button data.
   Keep the answer private. Without an ephemeral answer or pop-up, show it in that person's direct chat.
3. **Edit.** `editDirectMessage` uses `PUT /v1/direct-messages/{message_id}` with `chat_id`, `body` and `layout`.
   Replace the content, remove all buttons and avoid another notification where possible. Return `204` even on
   a repeat. Return `gone` for a deleted Page. Never report a deleted direct message as `message_deleted`.

**Go.** Set `Capabilities.DirectMessages.Pages` to `new(true)`. In `SendDirectMessage(ctx, bot, in)`, return
`DirectMessageSent` with `MessageId` and `ChatId` for a Page. Call `b.Press(ctx, bot, press)` with `DirectChatId`,
`MessageID`, `User` and `Data`. Implement `EditDirectMessage(ctx, bot, messageID, in)` using `in.ChatId` and the
separate message id.

**Python.** Configure `CapabilitiesDirectMessages(bot_can_start=True, pages=True)`. In
`send_direct_message(bot, message)`, return `DirectMessageSent(chat_id=chat_id, message_id=message_id)`.
Report `await bridge.press(bot, direct_chat_id=chat_id, message_id=message_id, user=person, data=button.data)`.
Implement `async def edit_direct_message(self, bot, message_id, message)` using `message.chat_id`.

For a Page refused with `403` and class `forbidden`, set the problem's `reason` to `bot_blocked` or
`account_unavailable` when known. Use `bridge.ForbiddenError(detail, bridge.ReasonBotBlocked)` in Go or
`raise Forbidden(detail, reason="bot_blocked")` in Python for a blocked bot. Omit the reason for other refusals.
Muster records those as `direct_messages_not_accepted`. No Destination becomes Broken.

## Required and optional features

The `capabilities` of `info` declare the optional features. A missing member means the feature is not offered, and
Muster adapts:

`buttons`
:   Without it: Muster sends no buttons. When the bridge has `thread_messages`, a Root message that is not resolved ends
    with the commands line, such as "Reply in the Thread: ack · resolve · snooze 1h", and people write **Text
    commands** in the Thread. Without either, the link to Muster is the only way to act.

`thread_messages`
:   Without it: Muster receives no Text commands. `all` reports every message of a person in a Thread of a message of
    the bot, `mentions_only` only those that mention the bot (the commands line then says "mentioning the bot").

`direct_messages` with `bot_can_start`, and a `user_lookup` other than `none`
:   Without it: Account links work by token only: the person sends the token to the bot. With both, a person can also
    link by a code that the bot sends.

`private_answers`
:   Without it, channel presses are answered in the Thread. A direct message always gets a private answer. `ephemeral` is a
    message only the person sees, `popup` a short plain-text pop-up.

`native_mentions`
:   Without it: a Mention marker of a person is rendered as the person's name in plain text, which notifies nobody.

`group_mentions`
:   Declares that the bridge renders a mention of a group of its messenger. Without it: Muster offers no group entry or
    Team mention for the Connection's Destinations and sends no `group` entry; a group an entry still names is left out
    of the message.

`everyone_mentions`
:   Lists the mentions of everyone in the chat the messenger has, by the symbolic names `channel`, `here`, `all` and
    `everyone`. Without a name: Muster offers no such entry for it and sends none; one an entry still names is left
    out of the message.

`quiet_messages`
:   Without it: a Quiet message (`notify: false`) is posted as an ordinary message, without Mentions.

`status_color`
:   Without it: the bridge shows the `emoji` of the status instead of the `color`.

`deletion_events`
:   Without it: Muster learns that a Root message was deleted from `gone` on its next edit or Thread reply, instead of
    at once.

`delete`
:   Without it: Muster L1 never deletes messages, so nothing changes.

`link_url_template`
:   Without it: the profile shows the Account link token without a link that opens the bot.

`edit_max_age_seconds`
:   Without it: a value of `null` means Muster edits a Root message for as long as its Alert Group changes.

A bridge sends `press` events only with `buttons`, `thread_message` events only with `thread_messages`, and
`message_deleted` events only with `deletion_events`. Muster handles every event type whatever its copy of `info`
says, so an event sent just after a feature was switched on is not lost.

## Rendering the envelope

For a Root message or test, Muster sends `status`, `color`, `emoji`, `title`, `link`, `body` and `buttons`.
An optional [structured layout](#render-the-structured-layout) can accompany the complete body.
**The bridge renders it in its messenger's markup.**
Muster never writes a messenger's markup for a bridge.

**The body is CommonMark 0.31 with one extension, strikethrough** (`~~text~~`) as GitHub Flavored Markdown writes it.

- Muster uses paragraphs, hard line breaks, emphasis, strong emphasis, strikethrough, code spans, links, bullet lists
  and block quotes.
- Muster never uses headings, tables, images or raw HTML.

Use a CommonMark parser rather than patterns, and map each construct to the closest thing your messenger has. The
`title` is plain text. Show it as the heading of the message, linked to `link`. Alert data in the body is already
escaped for CommonMark, and it cannot mention anyone or form a link.

**Links** are `http` and `https` links, plus Mention markers.

**Mention markers** are links of the form `[@Display Name](muster-mention:<ref>)`, where `ref` names an entry of
`mentions`. A bridge with `native_mentions` renders the marker as its messenger's mention of the entry's `external_id`,
which notifies that person. Any other bridge renders the link text alone, as plain text. Each entry of `mentions` has a
`kind`: `user`, the default and what Muster sends when it omits the field, `group`, which a bridge that declares
`group_mentions` renders as its messenger's group mention, with the group's name as `external_id`, and `everyone`, which
a bridge renders as the mention of everyone in the chat named by `external_id`, one of `channel`, `here`, `all` and
`everyone` that it lists in `everyone_mentions`. Muster sends a `group` or an `everyone` only while its copy of `info`
declares it, but that copy may be up to `bridge.info_max_age` old: a bridge that receives a kind it no longer declares
never refuses the message, and shows the marker's link text, which notifies nobody. The Mentions of a Loud message form
the first line of its body, which keeps the whole Mentions that fit half of `limits.max_body_length`; see
[Whom a message mentions](../concepts/mentions.md#what-each-messenger-supports). The `external_id` is the account's id
in the messenger as the bridge reported it when the account was linked.

**Colours and emoji.** Use the supplied `color` and `emoji` for the status. The Organization can change
both. Show the emoji once and link the plain `title` as supplied. It can contain a custom heading.
With ordered blocks, `layout.show_number` and `layout.show_status_word` describe the composed heading.
Appending a number or status word can reveal a value the author hid.

**Loud and Quiet.** `notify: true` is a **Loud** message: it should notify people as the messenger's new messages do,
and it carries the `mentions` of the envelope. `notify: false` is **Quiet**: with `quiet_messages` declared, send it
without a notification. Edits are always Quiet. Do not make an edit ring anyone.

**Buttons.** Each button has a `label` (up to 64 characters), a `style` hint (`primary`, `danger`, `neutral` or
`success`), and `data`. The data is opaque and signed by Muster; return it unchanged with the press. Map a style that
your messenger lacks to the closest one, or show a plain button. Muster sends at most `max_per_message` buttons, and
drops Snooze buttons first: the preset of the first day of the week ("Until Monday 09:00"), then the preset of the next
morning ("Until tomorrow 09:00"), then the durations from the longest. A firing Root message on a Paging Route has
seven buttons, Ack, Resolve, three durations and the two presets, so a bridge that declares `max_per_message: 5` gets
Ack, Resolve and the three durations.

**Length and safe truncation.** Muster keeps the `body` within `limits.max_body_length` code points of the CommonMark it
sends. Choose that limit so that a body of that length fits your messenger after your rendering. When the rendered
message is still too long, you make the final cut where your markup needs it, and answer `truncated: true`. Cut by
whole code points, never inside an entity, a tag or a surrogate pair, and close any markup you opened. A request whose
body exceeds `max_body_length` is `invalid`.

### Render the structured layout

Use one representation per message. A body-only bridge can keep rendering CommonMark. A bridge that uses
the old four-block layout can still get it where it faithfully describes the message. For example, two
independent Labels blocks in [Detailed](../configure/message-profiles.md#choose-a-starting-point) cannot
be collapsed into the old list. The layout can be absent on earlier senders, Storm summaries and messages
with custom templates. Always support the complete `body`.

Advertise optional capabilities independently under `capabilities` in `GET /v1/info`. An omitted flag
is false. Support for deleting a message is a separate choice.

| Ordered blocks | Reply edits | What to accept |
|---|---|---|
| Off | Off | Body and an optional compatible layout on a Root, body on a reply |
| On | Off | Also `layout.blocks` on a Root or reply |
| Off | On | Also a reply edit with its body |
| On | On | Ordered blocks on both, including reply edits |

Set `structured_blocks` only if you can handle the following rules.

1. Validate the required envelope separately. Malformed required fields are errors. Isolate the optional
   layout and check the entire array before displaying any part of it. A layout can contain just blocks
   or also the earlier fields. A Thread layout has no Root heading. A
   [Page by direct message](#pages-by-direct-message) keeps its own schema.
2. For a valid array, keep the given order and use the stable `id` for each occurrence. Repeated kinds
   can carry different origins, values and links. Escape plain fields for your messenger, preserve resolved
   rows and their `resolved_emoji` and keep links beside the Alert they belong to. Render buttons once.
   Only a Mention marker with a matching entry in `mentions` can trigger a Mention.
3. For an unfamiliar `kind` or `format`, display that block's CommonMark `fallback` at its position and
   continue with its neighbours. If a block is damaged, an ID repeats, or a fallback is missing or blank,
   discard the entire optional layout and render the complete `body` once. Do the same when the layout is absent.

With SDKs that support these capabilities, set `Capabilities.StructuredBlocks` in Go and use
`bridge.RenderBlocks`. Return `false` for an unfamiliar block. In Python set `structured_blocks=True` and
use `render_blocks`, returning `None` from your callback for an unfamiliar block. Existing Messenger
implementations can keep both flags off. The complete escaped UTF-8 JSON request for a post, edit, reply
or reply edit can occupy up to 4,194,304 bytes, including the layout. The body has the separate
`limits.max_body_length` limit. A plain Root title can occupy up to 512 Unicode code points.

#### Editing a Thread reply

Set `edit_thread_replies` only with the optional `ThreadReplyEditor` handler in Go or Python.
For `PATCH /v1/thread-replies/{reply_id}` (`editThreadReply`), use the exact ID returned by
`replyInThread`. Check the original bot, channel, parent `message_id` and `thread_ref` before replacing
the reply's content. An edit is Quiet with no Mentions. An empty list removes the buttons. Repeating
the same edit succeeds. If the capability is withdrawn, edits stop.

For a deleted reply or lost Thread, return the problem class `gone`. For an expired edit window,
include `reason` equal to `edit_window_closed`. This ends the edit. Never post a replacement
automatically. An HTTP 404 alone does not establish `gone`. Root edits and `deleteMessage` are independent.

#### Fields of the earlier layout

Use these fields only when the earlier representation is present.

`number` and `title`
:   The Alert Group's number alone, such as `1287`, and its title without it. `#1287` written in text becomes a hashtag
    in some messengers, so the number is a field of its own: write it as your messenger writes a number that is not a
    tag, or as a field.

`status`
:   `key` (`firing`, `acknowledged`, `snoozed` or `resolved`) for your colour or emoji, and `word`, the status in the
    Route's language.

`order`
:   The four movable blocks — `fields`, `text` (the summary and the description), `labels` and `alerts` — in the order of
    the Route's [message layout](../configure/messages-and-templates.md#message-layout), each once. See
    [The order of the blocks](#the-order-of-the-blocks).

`fields`
:   A list of `name` and `value`, in the order of the Route's message layout: by default Severity, Route, Teams (left
    out when the Alert Group has none) and Started. A Route may add "Firing / total", such as `2 / 3`, and any label by
    its name, with its value, "3 values" when the firing Alerts differ, left out when no Alert has it. Write them as
    they come.

`summary` and `description`
:   Two texts, empty when there is none.

`labels`
:   The key labels of the Route's [Labels in the message](../configure/messages-and-templates.md#labels-in-the-message),
    each a `key` and a `value`: the value of a label whose Alerts differ is "3 values", in the Route's language.

`alerts`
:   `null` for an Alert Group of one Alert. Otherwise the `label` that tells the Alerts apart, `values` — each with
    `resolved`, firing ones first — and `total`, how many Alerts the Alert Group has. Muster sends no "…and 7 more":
    count the Alerts you do not show yourself, as `total` minus the values you listed, because you may cut more than
    Muster did.

`notices`
:   The notices that apply, such as "Reopened ×2", then the footer, as lines: who snoozed or resolved the Alert Group, or
    why Muster resolved it. A test message has the mark of a test as its first notice, which is localized ("🧪 Test message" is the English form), and a bridge shows it before the
    rest of the message, so that nobody takes a test for an Alert Group.

`owner` and `assignees`
:   People, each with a `name`, their name in Muster, and a `ref`. `owner` is who acknowledged the Alert Group, while it
    is acknowledged, and `null` otherwise; it has no `team`, and "Escalation chains stopped" after an acknowledgement
    that stopped running chains is the last line of `notices`. `assignees` are the people whom Muster's
    [Escalation chains](../concepts/escalation-chains.md#assignees) Paged last and reached, before an acknowledgement,
    and are empty until Muster Pages people; each has the owning Team of their chain in `team`, an object with a `name`,
    where it has one. Write them as a line of their own, such as "Assignees: @ivan (devops), @petr (payments)", not as
    part of the `notices`. A `ref` names the entry of the same `ref` in the envelope's `mentions`, which has the
    person's `external_id` in your messenger, so that you mention them by your own user id. It is `null` where the
    message carries no Mention of them: in every edit, which carries no Mentions at all, and in a message to a bridge
    without `native_mentions` or for a person whose account is not linked. Then write the `name`. A person who
    snoozed or resolved the Alert Group is no `owner`: they appear only as text in a line of `notices`, with no `ref`,
    so that a bridge cannot mention them from `layout`.

`links`
:   A list of `label` and `url`, "Open in Muster" first. A `url` is an absolute `http` or `https` address as the Route
    gives it, and may be an IRI, with characters outside ASCII in its host or path: a messenger that needs ASCII
    encodes it.

The buttons are not in `layout`: they stay in the envelope's `buttons`.

**The values are plain text, never CommonMark.** `Queue *full* on #1` arrives as it is, and the bridge escapes it for its
messenger. Alert data in them cannot mention anyone, and a value that contains markup is data, not markup. This is the
one rule that decides whether the bridge is safe: escape every value you write. A link's `url` is a link target, not
text: do not escape it like text, but give it to your messenger as a link, and let your messenger refuse what it cannot
open.

**When Muster shortens the `body`**, the layout describes the same visible content. Preserve the heading,
status, link and required actions if your messenger needs a further cut.

**A `layout` that does not match the protocol** is no reason to refuse the message, and an `order` that does not match
it — a block other than the four, one twice, or fewer or more than four — makes the whole `layout` one that does not.
The libraries for Go and Python, from 0.1.1, drop such a layout, and so do the library releases that carry `order`:
they accept the message and give your code `Layout` nil, or `layout` `None`, so that you render the `body`, and log one
warning with the place and the reason, never the content. A bridge without a library does the same: it treats a
`layout` it cannot read as absent.

### The order of the blocks

An Admin chooses the order of the blocks of a Route's message in
[the message layout editor](../configure/messages-and-templates.md#message-layout), and `order` carries it. Muster sends
`order` with the earlier representation, in Muster's default order `fields`, `text`, `labels`, `alerts` when the Route has no layout
of its own:

```json
{ "order": ["alerts", "fields", "text", "labels"] }
```

- The names are the four movable blocks, each once, in the layout's order. They sit between the title with the status
  and the notices.
- **A block that the Route hides keeps its place in `order` and is empty in `layout`**: `fields` or `labels` is an empty
  list, `summary` and `description` are empty texts, `alerts` is `null`. Skip the empty block and write the rest in
  order.
- The title with the status, the notices, the people, the links and the buttons are not in `order`: they never move.
- **A bridge that renders `layout` natively follows `order`**; one that ignores it keeps its own order, and nothing
  breaks. A `layout` without `order`, from an earlier version of Muster, is in the default order. A bridge that renders
  `body` gets it in the layout's order already.

The Go library's `Layout.Order` is a pointer to a slice of `bridge.LayoutBlock`, nil when Muster sends none, and the
Python library's `layout.order` is a list of `LayoutBlock`, `None` when Muster sends none. `LayoutBlock` is a string
type, so the examples below compare its values with `"fields"`, `"text"`, `"labels"` and `"alerts"`. The libraries
drop a `layout` whose `order` does not match the protocol before your code runs, as they drop any other invalid
`layout`.
The library releases that carry `order` are the ones whose notes say so; an earlier release does not give your code the
field.

### Examples

Keep `structured_blocks` off for a renderer that supports only the earlier four-block layout.

The examples below render that layout for Parley, the fictional messenger of [Start with a library](#start-with-a-library).
Parley reads `*bold*`, `~strikethrough~`, `` `code` `` and `<@id>` mentions, so a hashtag `#42` and the other
characters it reads are escaped. They lay the movable blocks out by `order`, and print the same lines for the same
message; for the default order they are:

```text
*Acknowledged* KubernetesContainerOOMKilled
Alert Group 1287
Severity: warning
Route: Infrastructure
Teams: payments
Started: 2026-10-04 03:12 UTC
Container killed for memory
The container exceeded its limit.
system=kubernetes · team=payments · namespace=checkout
pod: checkout-api-5b2c1, checkout-api-7d9f4, ~checkout-worker-8e6a0~
Acknowledged by <@u-olga>
Open in Muster: https://muster.example.org/alert-groups/AGK7M3QX9P2RTA
Runbook: https://wiki.example.org/runbooks/oom
```

In an edit, which carries no Mentions, the same message names the owner by `name`: "Acknowledged by Olga Petrova".

**In Go**, `bridge.MessageInput` and `bridge.MessageContent` have `Layout *bridge.Layout`, nil when Muster sends none. The
library has checked it against the protocol before it calls your code.

```go
// parleyEscape makes plain text safe for Parley, which reads *bold*, ~strikethrough~, `code`, <@id> mentions and #tags.
var parleyEscape = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `~`, `\~`, "`", "\\`", `<`, `\<`, `#`, `\#`).Replace

// renderLayout writes the structured layout of a Root message or a test message as text for Parley. mentions is the
// envelope's list, which an edit leaves empty.
func renderLayout(l *bridge.Layout, kind bridge.MessageKind, mentions []bridge.Mention) string {
	byRef := map[string]bridge.Mention{}
	for _, m := range mentions {
		byRef[m.Ref] = m
	}
	person := func(p bridge.LayoutPerson) string {
		if p.Ref != nil {
			if m, ok := byRef[*p.Ref]; ok {
				return "<@" + m.ExternalId + ">"
			}
		}
		return parleyEscape(p.Name)
	}
	var lines []string
	add := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }

	// The mark of a test message is its first notice, and it comes before everything else.
	notices := l.Notices
	if kind == bridge.MessageKindTest && len(notices) > 0 {
		add("*%s*", parleyEscape(notices[0]))
		notices = notices[1:]
	}
	add("*%s* %s", parleyEscape(l.Status.Word), parleyEscape(l.Title))
	add("Alert Group %d", l.Number)
	// The four movable blocks come in the layout's order. A bridge that ignores order keeps an order of its own, which
	// is also what this one does for a layout from a version of Muster that sends none.
	order := []string{"fields", "text", "labels", "alerts"}
	if l.Order != nil {
		order = order[:0]
		for _, block := range *l.Order {
			order = append(order, string(block))
		}
	}
	for _, block := range order {
		lines = append(lines, renderBlock(l, block)...)
	}
	for _, notice := range notices {
		lines = append(lines, parleyEscape(notice))
	}
	if l.Owner != nil {
		add("Acknowledged by %s", person(*l.Owner))
	}
	if len(l.Assignees) > 0 {
		names := make([]string, len(l.Assignees))
		for i, p := range l.Assignees {
			names[i] = person(p)
		}
		add("Paged: %s", strings.Join(names, ", "))
	}
	for _, link := range l.Links {
		add("%s: %s", parleyEscape(link.Label), link.Url)
	}
	return strings.Join(lines, "\n")
}

// renderBlock writes the lines of one movable block. A block that the Route hides keeps its place in order and is empty
// in the layout, so it writes no line.
func renderBlock(l *bridge.Layout, block string) []string {
	var lines []string
	switch block {
	case "fields":
		for _, f := range l.Fields {
			lines = append(lines, parleyEscape(f.Name)+": "+parleyEscape(f.Value))
		}
	case "text":
		for _, text := range []string{l.Summary, l.Description} {
			if text != "" {
				lines = append(lines, parleyEscape(text))
			}
		}
	case "labels":
		if len(l.Labels) > 0 {
			pairs := make([]string, len(l.Labels))
			for i, label := range l.Labels {
				pairs[i] = parleyEscape(label.Key) + "=" + parleyEscape(label.Value)
			}
			lines = append(lines, strings.Join(pairs, " · "))
		}
	case "alerts":
		if a := l.Alerts; a != nil {
			values := make([]string, len(a.Values))
			for i, v := range a.Values {
				values[i] = parleyEscape(v.Value)
				if v.Resolved {
					values[i] = "~" + values[i] + "~"
				}
			}
			line := parleyEscape(a.Label) + ": " + strings.Join(values, ", ")
			// The bridge counts what it does not show: Muster sends the total, not "…and K more".
			if more := a.Total - len(a.Values); more > 0 {
				line += fmt.Sprintf(" …and %d more", more)
			}
			lines = append(lines, line)
		}
	}
	return lines
}
```

`PostMessage` and `EditMessage` choose between the two, as the sketch of [The Go library](#the-go-library) renders the
`body`:

```go
func (m *parleyMessenger) PostMessage(ctx context.Context, bot string, in bridge.MessageInput) (
	bridge.MessagePosted, error) {
	text := render(in.Title, bridge.ReplaceMentions(in.Body, in.Mentions, mention))
	if in.Layout != nil {
		text = renderLayout(in.Layout, in.Kind, in.Mentions)
	}
	id, err := m.api.Send(ctx, in.ChannelId, text)
	if err != nil {
		return bridge.MessagePosted{}, classify(err)
	}
	return bridge.MessagePosted{MessageId: id}, nil
}

func (m *parleyMessenger) EditMessage(ctx context.Context, bot, messageID string, in bridge.MessageContent) (
	bridge.MessageEdited, error) {
	text := render(in.Title, in.Body)
	if in.Layout != nil {
		text = renderLayout(in.Layout, bridge.MessageKindRoot, nil)
	}
	if err := m.api.Edit(ctx, messageID, text); err != nil {
		return bridge.MessageEdited{}, classify(err)
	}
	return bridge.MessageEdited{}, nil
}
```

**In Python**, `MessageInput` and `MessageContent` have `layout`, `None` when Muster sends none:

```python
import re

from muster_bridge import Layout, LayoutPerson, Mention, MessageKind


def parley_escape(text: str) -> str:
    """Make plain text safe for Parley, which reads *bold*, ~strikethrough~, `code`, <@id> mentions and #tags."""
    return re.sub(r"([\\*~`<#])", r"\\\1", text)


def render_layout(layout: Layout, kind: MessageKind, mentions: list[Mention]) -> str:
    """Write the structured layout of a Root message or a test message as text for Parley.

    `mentions` is the envelope's list, which an edit leaves empty."""
    by_ref = {m.ref: m for m in mentions}

    def person(who: LayoutPerson) -> str:
        mention = by_ref.get(who.ref) if who.ref else None
        return f"<@{mention.external_id}>" if mention else parley_escape(who.name)

    lines: list[str] = []
    notices = list(layout.notices)
    # The mark of a test message is its first notice, and it comes before everything else.
    if kind == MessageKind.test and notices:
        lines.append(f"*{parley_escape(notices.pop(0))}*")
    lines.append(f"*{parley_escape(layout.status.word)}* {parley_escape(layout.title)}")
    lines.append(f"Alert Group {layout.number}")
    # The four movable blocks come in the layout's order. A bridge that ignores `order` keeps an order of its own, which
    # is also what this one does for a layout from a version of Muster that sends none.
    order = [str(block) for block in layout.order] if layout.order else ["fields", "text", "labels", "alerts"]
    for block in order:
        lines += render_block(layout, block)
    lines += [parley_escape(notice) for notice in notices]
    if layout.owner:
        lines.append(f"Acknowledged by {person(layout.owner)}")
    if layout.assignees:
        lines.append("Paged: " + ", ".join(person(who) for who in layout.assignees))
    lines += [f"{parley_escape(link.label)}: {link.url}" for link in layout.links]
    return "\n".join(lines)


def render_block(layout: Layout, block: str) -> list[str]:
    """Write the lines of one movable block. A block that the Route hides keeps its place in `order` and is empty in
    the layout, so it writes no line."""
    match block:
        case "fields":
            return [f"{parley_escape(f.name)}: {parley_escape(f.value)}" for f in layout.fields]
        case "text":
            return [parley_escape(text) for text in (layout.summary, layout.description) if text]
        case "labels":
            if not layout.labels:
                return []
            return [" · ".join(f"{parley_escape(l.key)}={parley_escape(l.value)}" for l in layout.labels)]
        case "alerts":
            if not layout.alerts:
                return []
            values = [f"~{parley_escape(v.value)}~" if v.resolved else parley_escape(v.value) for v in layout.alerts.values]
            line = f"{parley_escape(layout.alerts.label)}: {', '.join(values)}"
            # The bridge counts what it does not show: Muster sends the total, not "…and K more".
            if (more := layout.alerts.total - len(values)) > 0:
                line += f" …and {more} more"
            return [line]
    return []
```

```python
    async def post_message(self, bot: str, message: MessageInput) -> MessagePosted:
        body = replace_mentions(message.body, message.mentions, mention)
        text = render(message.title, body)
        if message.layout is not None:
            text = render_layout(message.layout, message.kind, message.mentions)
        try:
            message_id = await self.api.send(message.channel_id, text)
        except ParleyError as error:
            raise classify(error) from error
        return MessagePosted(message_id=message_id)

    async def edit_message(self, bot: str, message_id: str, content: MessageContent) -> MessageEdited:
        text = render(content.title, content.body)
        if content.layout is not None:
            text = render_layout(content.layout, MessageKind.root, [])
        try:
            await self.api.edit(message_id, text)
        except ParleyError as error:
            raise classify(error) from error
        return MessageEdited()
```

Without a library, read `layout` from the same JSON as `body`, with the schema `Layout` of the
[Bridge protocol](../reference/bridge-protocol.md); the example above is its whole use. Check a bridge that renders
`layout` with [`muster bridge check`](#muster-bridge-check): its test messages carry a `layout`, as Root messages do, and
it judges the bridge's answers whether the bridge renders `layout` or `body`.

## `Idempotency-Key`

Every request that creates something carries an `Idempotency-Key` header: `postMessage`, `replyInThread`,
`sendDirectMessage` and `answerEvent`. The key is one to 255 printable ASCII characters without spaces. Muster reuses a
key when it retries a request, also after a crash or a timeout.

The bridge must:

- store each key **per token**: the same key sent with another Connection's token is another request;
- keep each key with its **successful** (`2xx`) result for **at least 24 hours**, because Muster may retry long after
  the first attempt, and a bridge that forgot the key would post a second message;
- answer a repeated key with that first result and `replayed: true`, whatever the body of the repeated request, without
  creating anything again;
- store nothing for a failed request, so that its retry is a new attempt;
- answer a repeated key whose first request is still running with `transient`;
- pass the key on to the messenger when the messenger has an idempotency mechanism of its own.

Muster treats a `postMessage` whose answer says `replayed` as the same message, and follows it with an `editMessage` of
its current state, because the retry may carry a newer state than the request whose answer was lost. If the bridge did
not know the key, the retry posts a second message, and Muster records a **possible duplicate** in the Alert Group's
Timeline.

```mermaid
sequenceDiagram
  autonumber
  participant M as Muster
  participant B as Bridge
  participant X as Messenger

  M->>B: POST /v1/messages with Idempotency-Key K1
  B->>X: post the message
  X-->>B: posted
  Note over B: stores K1 with its result for 24 hours, per token
  B--xM: the answer is lost, Muster times out
  M->>B: POST /v1/messages with the same Idempotency-Key K1
  B-->>M: 201 with message_id and replayed true, nothing is posted again
  M->>B: PATCH /v1/messages/message_id with the current state
  B->>X: edit the message
  B-->>M: 200 truncated false
  M->>B: POST /v1/messages/message_id/thread-replies with Idempotency-Key K2 and thread_ref null
  B->>X: reply in the Thread
  B-->>M: 201 with thread_ref
  M->>B: POST the next reply with Idempotency-Key K3 and that thread_ref
  B-->>M: 201 with the same thread_ref
```

## `thread_ref`

The messenger decides how a Thread is named, and some messengers need a Thread to be created before the first reply.
The `thread_ref` carries that between calls, so that the bridge needs no store of its own that maps messages to Threads:

- `postMessage` may return a `thread_ref` when the Thread's id is known at once, and may leave it out or return
  `null`.
- `replyInThread` carries the last `thread_ref` Muster received for that message, from `postMessage` or from an earlier
  reply, or `null` when it has none. When it is `null`, create the Thread if your messenger needs that.
- `replyInThread` always returns a `thread_ref`. Muster stores it and sends it with the next reply of the same Thread.

A `thread_ref` is opaque to Muster, up to 512 characters, and it may equal the message id. In a `thread_message` event,
the `thread_ref` is the same value, or `null`.

## Presses within 3 seconds, and answers later

The bridge confirms a press to its messenger itself, within the messenger's deadline and **at most 3 seconds after the
press**, before Muster has seen it. Messengers expect that quick answer; Muster would be too late. Only then does the
bridge report the press to Muster as an event.

When Muster has something to say to the person, it answers with a separate `answerEvent` call, made before it
acknowledges the event: before it answers a push with `204`, or polls with the next cursor. Muster makes the call within
a few seconds of receiving the event, or not at all. A press that works is not answered; the edited Root message shows
its result. A refusal, a failure, a press from an account without an Account link and a press on a test message are
answered.

```http
POST /v1/answers HTTP/1.1
Authorization: Bearer <token>
Idempotency-Key: <key>
Content-Type: application/json
```

```json
{ "event_id": "ev-1001", "text": "Done: Acknowledged #42" }
```

```json
{ "shown_as": "ephemeral", "replayed": false }
```

The bridge shows `text` to the person who caused the event `event_id`, as plain text of at most 500 characters, and
answers where:

A `press`
:   Privately (`ephemeral` or `popup`) when the messenger allows it, with `private_answers`, and the press is recent
    enough. Otherwise, for a press with `direct_chat_id`, answer in the direct chat with the person who pressed
    (`direct`). Only a channel press can fall back to the Thread of the message (`thread`).

A `thread_message`
:   In that Thread (`thread`), never as a pop-up.

An `account_link`
:   In the direct chat it came from (`direct`).

A `notification_acknowledged`
:   In the call, or in the reply to the message of the notification (`notification`); see [Answering during a
    call](#answering-during-a-call).

An event that the bridge no longer knows, or can no longer answer anywhere, is `gone`.

```mermaid
sequenceDiagram
  autonumber
  actor P as Person
  participant X as Messenger
  participant B as Bridge
  participant M as Muster

  P->>X: presses a button on a Root message
  X->>B: callback with the button's data
  B->>X: confirms the press at once, within 3 seconds
  B->>B: queues a press event
  alt Poll mode
    M->>B: GET /v1/events with the cursor
    B-->>M: the events and next_cursor
  else Push mode
    B->>M: POST the signed event to the callback address
  end
  M->>M: verifies the button's data and runs the Command
  opt Muster has something to say
    M->>B: POST /v1/answers with event_id and text
    B->>X: shows the text to the person
    X-->>P: privately (ephemeral or pop-up), or in the Thread
    B-->>M: 200 with shown_as
  end
  alt Poll mode
    M->>B: the next GET /v1/events with next_cursor
  else Push mode
    M-->>B: 204
  end
  Note over M: A press that works is not answered, the edited Root message shows the result
```

Muster ignores, without answering, a press or a Thread message about a message that it did not post through that
Connection. It drops a press or a Text command whose `occurred_at` is more than an hour old.

## Error classes

Errors are RFC 9457 problems (`application/problem+json`) with a `class` member that **the bridge chooses**, because
only the bridge knows what its messenger's codes mean. For [Pages by direct message](#pages-by-direct-message),
`rate_limited` holds the Connection and a refusal affects the individual Page. A direct message has no Destination
to mark Broken, and a failed edit never causes another send.

For delivery to a Destination, Muster acts on the class as follows.

`transient`
:   A temporary failure: the messenger is down, a timeout.

    Muster retries with exponential backoff; repeated failures make the Destination Broken.

`rate_limited`
:   The messenger or the bridge throttles; send `Retry-After` in seconds.

    Muster waits exactly that long, for the channel, or for every channel of the bot when `scope` is `bot`; not counted
    as a failure; a wait longer than 15 minutes (`bridge.retry_after_max`), or none given, is treated as `transient`.

`gone`
:   The message no longer exists: deleted, or its Thread is gone.

    Muster publishes the Alert Group again once; with `reason` `edit_window_closed`, treats the message as past its edit
    window.

`forbidden`
:   The channel is missing, the bot was removed from it or lacks a right, the bot was blocked.

    Muster marks the Destination Broken until a check succeeds.

`invalid`
:   The request cannot succeed as sent: too long, malformed, an unknown id.

    Muster ends that delivery as Not delivered, without retrying.

The problem members are `title`, `status`, an optional `detail`, the `class`, and for `rate_limited` a `scope` of
`channel` (the default) or `bot`. The `detail` is shown to the Admin as the reason, as untrusted text, so write it for a
person and never put a secret in it.

```json
{ "title": "The messenger is not available.", "status": 503, "class": "transient" }
```

```json
{ "title": "Too many requests", "status": 429, "class": "rate_limited", "scope": "channel" }
```

The `429` carries `Retry-After: 7`, for example.

```json
{ "title": "The message no longer exists.", "status": 404, "class": "gone" }
```

```json
{ "title": "The message is too long for this messenger.", "status": 400, "class": "invalid" }
```

**Who decides `gone`.** Only the bridge. Muster never treats a message as gone because of a status code, and a `404`
without the class `gone` is `invalid`. A bridge that means `gone` says so in `class`. Use it for a message, a Thread or
an event that no longer exists. For a missing Root message, Muster publishes the Alert Group again once.

**Why a missing channel is `forbidden`.** A channel that does not exist, or that the bot cannot see, is
**`forbidden`, never `gone`**. `gone` makes Muster post the message again, and that would fail again at once.
`forbidden` marks the Destination Broken with your `detail`, which the Admin reads ("The bot is not a member of this
channel."), and Muster probes it with `checkChannel` until the channel works again.

**An answer without a `class`.** Muster still classifies a problem without a `class`, or an answer that is not a
problem, by its status, so a plain framework error does no harm:

`401`, `403`
:   class: `forbidden`

`408`
:   class: `transient`

`429`, and `503` with `Retry-After`
:   class: `rate_limited`

Other `5xx`, timeouts and network errors
:   class: `transient`

`404`, `410`, a redirect and everything else
:   class: `invalid`

No status is ever read as `gone`. Muster also follows no redirects, and treats one as a configuration error.

**An example mapping.** Parley, a fictional messenger, answers its own error codes. The bridge for Parley maps them
like this, as the `classify` function above does:

`502`, a timeout, `unavailable`
:   class: `transient` · why: the messenger is down

`slow_down`, with `retry_in` seconds
:   class: `rate_limited` · why: send `Retry-After`; use `scope` `bot` if the limit holds for the whole account

`message_not_found`, `thread_removed`
:   class: `gone` · why: the message or its Thread is deleted

`edit_too_old`
:   class: `gone` with `reason` `edit_window_closed` · why: the message exists, but cannot be edited any more

`channel_not_found`, `not_a_member`, `bot_banned`, `no_permission`
:   class: `forbidden` · why: the channel is unusable until somebody fixes it

`text_too_long`, `bad_request`
:   class: `invalid` · why: this request cannot succeed

`user_blocked_bot` on a direct message
:   class: `forbidden` with `reason` `bot_blocked` for a [Page](#pages-by-direct-message)

### Edit windows

Some messengers let a bot edit a message only for a while. Declare how long in `limits.edit_max_age_seconds`. Muster
then stops editing a Root message once it is as old as that, less 60 seconds, measured from its publication on Muster's
clock, without sending a failing request. If the messenger refuses an edit earlier than declared, answer `gone` with
`reason` `edit_window_closed`:

```json
{
  "title": "The message can no longer be edited.",
  "status": 404,
  "class": "gone",
  "reason": "edit_window_closed"
}
```

This is not a deletion. Muster marks the Root message as past its window. When the status of the Alert Group changes
after that, Muster posts a new Root message, Quietly, to the same channel, and replies under the old Thread: "This
message is no longer updated. The current one: {link}", where the link is the new message's `url` when you returned one,
and the Alert Group page otherwise. Later Thread replies go under the new Root message. Any other change leaves the old
Root message as it is. The old message keeps working: a press on its buttons, and a Text command in its Thread, act on
the Alert Group as on the current one, so the bridge must keep reporting them.

```mermaid
sequenceDiagram
  autonumber
  actor P as Person
  participant M as Muster
  participant B as Bridge
  participant X as Messenger

  M->>B: PATCH /v1/messages/old_id after a change of status
  B->>X: edit the message
  X-->>B: refused, the message is too old
  B-->>M: 404 with class gone and reason edit_window_closed
  Note over M: marks the Root message as past its edit window
  M->>B: POST /v1/messages with the new state, Quiet, new Idempotency-Key
  B->>X: post the new Root message
  B-->>M: 201 with the new message_id and url
  M->>B: POST /v1/messages/old_id/thread-replies, a pointer to the new message
  B->>X: reply in the old Thread
  B-->>M: 201
  Note over M: later Thread replies go under the new Root message
  P->>X: presses a button of the old message
  X->>B: callback
  B->>M: press event with the old message_id
  M->>M: runs the Command on the Alert Group as for the current message
```

## Events

The bridge reports what people do in the messenger as events. Every event has a stable `id`, a `type` and
`occurred_at`; Muster handles each `id` of a Connection once. An `id` is up to 200 printable ASCII characters without
spaces, because it travels as the `webhook-id` header of a push. A bridge delivers every event at least once, so
Muster deduplicates.

`press`
:   needs: `buttons`

    A person pressed a button of a message of the bot, already confirmed to the messenger. Include
    `direct_chat_id` only for a [press on a direct message](#pages-by-direct-message).

`thread_message`
:   needs: `thread_messages`

    A person, never the bot itself, wrote in the Thread of a message of the bot.

`account_link`
:   needs: always

    A person sent the bot an Account link token, or opened the `link_url_template` link.

`message_deleted`
:   needs: `deletion_events`

    A message of the bot was deleted in a channel. Never report deletion of a direct message.

```json
{
  "id": "ev-1001",
  "type": "press",
  "occurred_at": "2026-10-18T14:05:12Z",
  "message_id": "m-77",
  "user": { "external_id": "u-alice", "display_name": "Alice Smith", "handle": "alice" },
  "data": "a1.k2.QmFzZTY0U2lnbmF0dXJlRXhhbXBsZQ"
}
```

```json
{
  "id": "ev-1002",
  "type": "thread_message",
  "occurred_at": "2026-10-18T14:07:40Z",
  "message_id": "m-77",
  "thread_ref": "t-77",
  "user": { "external_id": "u-alice", "display_name": "Alice Smith", "handle": "alice" },
  "text": "ack"
}
```

`message_id` of a `thread_message` is the message whose Thread it is in, as in the path of `replyInThread`, usually the
Root message, never the id of a reply. `text` is plain text of at most 4000 characters, with mentions of the bot
removed.

```json
{
  "id": "ev-1003",
  "type": "account_link",
  "occurred_at": "2026-10-18T14:09:03Z",
  "token": "0123456789abcdefghijklmnopqrstuvwxyzABCDEFG",
  "user": { "external_id": "u-alice", "display_name": "Alice Smith", "handle": "alice" }
}
```

```json
{
  "id": "ev-1004",
  "type": "message_deleted",
  "occurred_at": "2026-10-18T14:11:30Z",
  "message_id": "m-77"
}
```

### Polling

Offer `poll` in `event_delivery` and implement `pollEvents`. Muster, on the Leader, calls it in a loop:

```http
GET /v1/events?cursor=<next_cursor>&wait=25 HTTP/1.1
Authorization: Bearer <token>
```

```json
{
  "events": [
    {
      "id": "ev-1001",
      "type": "press",
      "occurred_at": "2026-10-18T14:05:12Z",
      "message_id": "m-77",
      "user": { "external_id": "u-alice", "display_name": "Alice Smith", "handle": "alice" },
      "data": "a1.k2.QmFzZTY0U2lnbmF0dXJlRXhhbXBsZQ"
    }
  ],
  "next_cursor": "c-5"
}
```

- Return the events after `cursor`, oldest first, at once when there are any. Without `cursor`, return all of them.
  When there are none, hold the request open until one arrives or until `wait` seconds have passed, and then return an
  empty list. `wait` is 0 to 60, 25 by default (`bridge.poll_wait` is the 25 that Muster sends). Muster waits for your answer up to `wait` plus 15 seconds.
- `next_cursor` is opaque to Muster. Muster handles the batch and sends the `next_cursor` with its next call; only
  then may you forget the events before that cursor. Keep events that Muster has not passed for at least 24 hours.
- A cursor that you do not know is `invalid`; Muster then polls again without one. Return only the events of the
  token's bot.
- Only one Muster replica polls a Connection at a time, but after a handover two calls may overlap. That is why events
  are deduplicated by `id`.

### Push

Offer `push` in `event_delivery`. The Admin chooses it on the Connection and enters a **push secret**. The bridge posts
each event, one per request, to the callback address that the Connection shows:

```text
<MUSTER_INGEST_URL>/api/v1/callbacks/bridge/<connection id>
```

The request is signed as [Standard Webhooks](https://www.standardwebhooks.com/) specifies:

`webhook-id`
:   The event's `id`, kept across retries.

`webhook-timestamp`
:   The Unix time of this attempt, in seconds.

`webhook-signature`
:   `v1,` followed by the base64 of HMAC-SHA256 over `<webhook-id>.<webhook-timestamp>.<body>`.

The push secret is `whsec_` followed by the base64 of at least 24 random bytes. The HMAC key is **the decoded bytes**:
strip the prefix `whsec_` and base64-decode the rest. The signed content is the three values joined with full stops,
followed by the exact body that you send. `webhook-signature` may hold several signatures separated by spaces, which is
how a secret is rotated. Muster refuses a `webhook-timestamp` more than 5 minutes away from its own clock, so keep your
clock right, and sign each attempt with the time of that attempt.

Generate a secret and enter it on both sides:

```sh
printf 'whsec_%s\n' "$(head -c 32 /dev/urandom | base64)"
```

Muster answers:

| Answer | Means | The bridge |
|---|---|---|
| `204` | Muster handled the event, now or before | forgets the event |
| `400` | the event can never be handled | drops it |
| `401` | the signature, the Connection or its mode is wrong | keeps the event, retries after fixing its configuration |
| anything else, a timeout | a temporary failure | retries with backoff for at least an hour, same `webhook-id` |

Muster answers `401` for a bad signature, an unknown Connection and a Connection in poll mode alike, so the endpoint
reveals nothing about which Connections exist.

**In the protocol the bridge signs and Muster verifies.** The snippets below show both sides: the signer is what your
bridge needs, and the verifier is what Muster checks, which is useful in your tests. Both were run against Muster's own
code.

```go
package pushsig

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// timestampPattern is what Muster accepts as webhook-timestamp: Unix seconds, digits only.
var timestampPattern = regexp.MustCompile(`^[0-9]{1,12}$`)

// key decodes a push secret: whsec_ and the standard base64 of the key.
func key(secret string) ([]byte, error) {
	encoded, ok := strings.CutPrefix(secret, "whsec_")
	if !ok {
		return nil, errors.New("the push secret does not start with whsec_")
	}
	k, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(k) == 0 {
		return nil, errors.New("the push secret is not whsec_ and base64")
	}
	return k, nil
}

// signature is v1, a comma and the base64 HMAC-SHA256 of "<id>.<timestamp>.<body>".
func signature(k []byte, id, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, k)
	mac.Write([]byte(id + "." + timestamp + "."))
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// Sign returns the value of webhook-timestamp and of webhook-signature for the event with this id, sent now.
// The bridge sets webhook-id to the id of the event, and retries the event with the same webhook-id, with a new
// timestamp and signature.
func Sign(secret, id string, now time.Time, body []byte) (timestamp, sig string, err error) {
	k, err := key(secret)
	if err != nil {
		return "", "", err
	}
	timestamp = strconv.FormatInt(now.Unix(), 10)
	return timestamp, signature(k, id, timestamp, body), nil
}

// Verify checks the three headers of a pushed event the way Muster does. The header may hold several
// signatures separated by spaces; one that matches is enough.
func Verify(secret, id, timestamp string, body []byte, header string, now time.Time) error {
	k, err := key(secret)
	if err != nil {
		return err
	}
	want := []byte(signature(k, id, timestamp, body))
	matched := false
	for _, part := range strings.Fields(header) {
		if hmac.Equal([]byte(part), want) {
			matched = true
		}
	}
	if !matched {
		return errors.New("no signature matches")
	}
	if !timestampPattern.MatchString(timestamp) {
		return errors.New("the timestamp is not Unix seconds")
	}
	sent, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return err
	}
	if d := now.Sub(time.Unix(sent, 0)); d > 5*time.Minute || d < -5*time.Minute {
		return errors.New("the timestamp is more than 5 minutes from the clock")
	}
	return nil
}
```

For a bridge in Python:

```python
import base64
import hashlib
import hmac
import re
import time


def _key(secret: str) -> bytes:
    """Decode a push secret: whsec_ and the standard base64 of the key."""
    if not secret.startswith("whsec_"):
        raise ValueError("the push secret does not start with whsec_")
    key = base64.b64decode(secret.removeprefix("whsec_"), validate=True)
    if not key:
        raise ValueError("the push secret is not whsec_ and base64")
    return key


def _signature(secret: str, msg_id: str, timestamp: str, body: bytes) -> str:
    mac = hmac.new(_key(secret), f"{msg_id}.{timestamp}.".encode() + body, hashlib.sha256)
    return "v1," + base64.b64encode(mac.digest()).decode()


def sign(secret: str, msg_id: str, body: bytes, now: float | None = None) -> tuple[str, str]:
    """Return the values of webhook-timestamp and webhook-signature."""
    timestamp = str(int(now if now is not None else time.time()))
    return timestamp, _signature(secret, msg_id, timestamp, body)


def verify(secret: str, msg_id: str, timestamp: str, body: bytes, header: str,
           now: float | None = None) -> bool:
    """Check the three headers of a pushed event the way Muster does."""
    if not re.fullmatch(r"[0-9]{1,12}", timestamp):
        return False
    want = _signature(secret, msg_id, timestamp, body).encode()
    matched = False
    for part in header.split():
        if hmac.compare_digest(part.encode(), want):
            matched = True
    drift = (now if now is not None else time.time()) - int(timestamp)
    return matched and abs(drift) <= 300
```

Verification compares in constant time, so that the time it takes tells nothing about the signature. It accepts a
header with several signatures when one of them matches, and refuses a timestamp more than 5 minutes from the clock.
Sign and send the exact bytes of the body: a re-serialized body has another signature.

### Account links

An **Account link** ties a Muster User to their account in the messenger. A press, a Text command or a Mention names a
person only through it, and it is started in the person's Muster profile, never from the messenger. Every bridge takes
a **token**; a bridge that can look people up and write to them also offers a **code**. See
[Link your messenger accounts](account-links.md) for what the person sees.

- **By token.** The profile shows a token of 43 characters of base64url, valid for 10 minutes and for one use. The
  person sends it to the bot in a direct message, or opens your `link_url_template` link, which hands it to the bot. The
  bridge sends an `account_link` event. The token is the whole text of the direct message, trimmed and after an
  optional `/start `. Muster links the sender's account and answers with `answerEvent`, which you show in the direct
  chat the event came from: "Linked to Muster user …".
- **By code.** It is offered only with `direct_messages` and `bot_can_start`, and a `user_lookup` other than `none`. The
  person enters their handle, of the kind `user_lookup` declares, in their Muster profile. Muster calls `findUsers`,
  then `sendDirectMessage` with the code and a warning, and the person types the code into the profile. The bot sends
  no confirmation.

```mermaid
sequenceDiagram
  autonumber
  actor P as Person
  participant W as Muster profile
  participant M as Muster
  participant B as Bridge
  participant X as Messenger

  alt By token
    P->>W: selects Link and chooses the Connection
    W-->>P: a token of 43 characters, and the link from link_url_template
    P->>X: sends the token to the bot in a direct message
    X->>B: the direct message
    B->>B: the text is a token, so it queues an account_link event
    B-->>M: the event, by poll or push
    M->>M: links the sender's account to the User
    M->>B: POST /v1/answers with event_id, Linked to Muster user
    B->>X: shows the answer in the direct chat
  else By code
    P->>W: enters the handle, such as a login
    W->>M: asks for a code
    M->>B: GET /v1/users with handle
    B-->>M: items with the account
    M->>B: POST /v1/direct-messages with the code and a warning
    B->>X: sends the direct message
    X-->>P: the code
    P->>W: types the code
    W->>M: confirms, and the link is made
  end
```

## A gateway bridge

A bridge in the role `gateway` is a **Notification gateway**: it reaches a person outside a messenger, by phone call or
SMS for example, through a provider of your choice. Muster ships none. This section is for the authors of one; to
connect a gateway that already exists, read [Notification gateways](notification-gateways.md). A gateway is the
same kind of service as a messenger bridge, with the same token, the same `info`, the same
[`Idempotency-Key`](#idempotency-key) and the same events, and fewer operations:

```mermaid
sequenceDiagram
  autonumber
  actor P as Person
  participant R as Provider
  participant G as Gateway bridge
  participant M as Muster

  M->>G: POST /v1/notifications, with the contact, the text and the action
  G->>R: places the call, or sends the SMS
  G-->>M: 201 with notification_id
  R-->>P: rings and reads the text out
  P->>R: presses 1
  R->>G: the provider's callback
  G->>G: queues notification_acknowledged with the action's data
  G->>M: push mode: POST the signed event to the callback address
  M->>M: verifies the data and acknowledges as the person
  M->>G: POST /v1/answers with event_id and text
  G->>R: reads the answer out
  R-->>P: "Acknowledged: #42"
  G-->>M: 200 with shown_as
  M-->>G: 204 to the push
```

The libraries do the protocol's part, as for a messenger bridge: validate every request, keep the idempotency of
`sendNotification`, keep the action data of each notification for 24 hours and queue, poll and push the events. You write
the calls to your provider and the callback of your provider that says the person pressed.

!!! note "Library versions"
    The gateway role is in the libraries from `0.1.2`: use `go get github.com/muster-io/muster-bridge-go@v0.1.2`, or
    `pip install 'muster-bridge>=0.1.2'`. `0.1.1` and earlier have no gateway
    role.

### The role in `info`

A bridge declares its role in `info`, with `roles`. A bridge without `roles` is a messenger. A gateway that is not also a
messenger still sends every required member of `info`, with the members that are a messenger's empty:

```json
{
  "protocol_version": "1",
  "bridge": { "name": "parley-calls", "version": "0.1.0" },
  "roles": ["gateway"],
  "messenger": { "name": "Parley Voice" },
  "capabilities": {},
  "limits": { "max_body_length": 1000, "edit_max_age_seconds": null },
  "user_lookup": "none",
  "event_delivery": ["poll", "push"]
}
```

`messenger.name` names your provider; it is shown on the Connection. `capabilities` is empty, `user_lookup` is `none`
and there is no `link_url_template`. A bridge of both roles has `"roles": ["messenger", "gateway"]` and declares
everything of a messenger too. Muster reads the roles when it checks the Connection: a bridge whose only role is
`gateway` cannot be a Destination ([Roles](bridge.md#roles)), and Muster calls `sendNotification` only on a bridge that
declares `gateway`. A bridge that does not declare it answers `invalid` to the call.

In Go, set `Config.Roles` to `[]bridge.Role{bridge.RoleGateway}` (or both roles), give the implementation as
`Config.Gateway`, and pass a nil `Messenger` to `bridge.New`. `bridge.New` refuses a role without its implementation and
an implementation without its role, and a gateway-only `Config` that declares a messenger's capabilities. In Python, set
`roles=["gateway"]` and `gateway=` in `Config`, and give `BridgeApp(config)` no `Messenger`; `BridgeApp` raises
`ConfigError` for what does not fit.

### `sendNotification`

Muster reaches a person through your gateway with one request:

```http
POST /v1/notifications HTTP/1.1
Authorization: Bearer <token>
Idempotency-Key: calls/<id of the call>
Content-Type: application/json
```

```json
{
  "contact": "+10000000001",
  "text": "Muster: 1 Alert Group needs you. #42 DiskFull, critical. Press 1 to acknowledge.",
  "language": "en",
  "action": { "data": "a1.k2.QmFzZTY0U2lnbmF0dXJlRXhhbXBsZQ", "label": "Press 1 to acknowledge" }
}
```

```json
{ "notification_id": "n-1001", "replayed": false }
```

`contact`
:   Where the person is reached, as they entered it in Muster and as your provider understands it, such as a phone
    number: 1 to 200 characters. Muster does not check it, so you do: a contact your provider refuses for good is
    `invalid`.

`text`
:   Plain text of 1 to 1,000 characters, which you read out or send, as your provider can.

`language`
:   `en` or `ru`: the language of the person, which `text` and `action.label` are in. Pick the voice of a call by it.

`action`
:   How the person acknowledges: `label` tells them ("Press 1 to acknowledge"), and `data` is opaque, up to 64 printable
    ASCII characters, signed by Muster. Return it unchanged in `notification_acknowledged`. Without `action` there is
    nothing to acknowledge, as for the code that confirms a contact.

The answer's `notification_id` is yours, 1 to 512 characters, and names the notification in `notification_acknowledged`.
Make it unique per bot, as the id your provider gives the call, for example.

**`Idempotency-Key`.** Muster sends the same key, `calls/<id of the call>`, on every attempt of a call. Answer a repeated
key with the first result and `replayed: true` and place no second call, or the person's phone rings twice after a
restart of a Muster replica. The libraries do this for you. A failed request stores nothing, so its retry is a new
attempt ([`Idempotency-Key`](#idempotency-key)).

The text and the contact are personal data: never log them.

### Answering during a call

When the person acknowledges, you report `notification_acknowledged`, Muster acknowledges the Alert Groups as them, and
Muster answers with `answerEvent` — "Acknowledged: #42", "Already taken by Alice", "Already resolved" — which you show
to the person: in a call, you read it out. The answer must come while the person is still on the line, and that needs
the **push** mode: Muster answers a pushed event **before** it answers the push, with an `answerEvent` request within a
few seconds of receiving the event. Keep the call open for a short wait after the press, read out what `answerEvent`
brings, and then end the call. In the poll mode the time of the answer depends on Muster's next read of the event, so
it may come after the person has hung up; use the push mode for calls.

```http
POST /v1/answers HTTP/1.1
Authorization: Bearer <token>
Idempotency-Key: <key>
Content-Type: application/json
```

```json
{ "event_id": "ev-2001", "text": "Acknowledged: #42" }
```

```json
{ "shown_as": "notification", "replayed": false }
```

`shown_as` is `notification` for the answer in a call, or in the reply to the message of a notification. Muster sends
`answerEvent` within a few seconds of receiving the event, or not at all. An event that you no longer know, or can no longer
answer anywhere, is `gone`. The answer is in the language of the person's profile.

### `notification_acknowledged`

The event of a person who acknowledged a notification that carried an `action`, only from a bridge in the role `gateway`
and only for a `sendNotification` of Muster:

```json
{
  "id": "ev-2001",
  "type": "notification_acknowledged",
  "occurred_at": "2026-10-18T02:14:40Z",
  "notification_id": "n-1001",
  "data": "a1.k2.QmFzZTY0U2lnbmF0dXJlRXhhbXBsZQ"
}
```

`notification_id` is the one you answered, `data` is the notification's `action.data`, unchanged. Muster verifies the
data, which names the call and its Connection, and acknowledges each Alert Group of the call as the person the call was
for, with the Transport `gateway`, only while nobody owns it; see [Acknowledging from a
call](notification-gateways.md#acknowledging-from-a-call). Report an acknowledgement as soon as it happens: Muster drops
one that comes more than an hour after it happened (`bridge.event_max_age`). Muster handles each event `id` once, so
report it with the same `id` if you are not sure it arrived. The events are delivered as for any bridge, by
[polling or push](#events).

### The error classes of calls

Muster acts on the class of the answer to `sendNotification` as for any bridge ([Error classes](#error-classes)):

`invalid`
:   The call cannot succeed as sent: a contact the provider refuses for good, a text it cannot take. That call ends
    Not delivered, without a retry, and the gateway stays healthy.

`forbidden`
:   Your provider refuses your credentials, or its account is blocked. Muster treats it, like a `401` or `403`, as a Fatal
    error and the gateway becomes **Broken**.

`transient`
:   A temporary failure of the provider. Muster retries the call, with the same `Idempotency-Key`, within its retry
    budget (`delivery.transient_budget`). When the budget runs out the call ends Not delivered, and the gateway becomes
    Broken.

`rate_limited`
:   The provider throttles: answer with `Retry-After`. Muster waits exactly that long, and the waits count toward the
    time of the retry budget. A wait longer than 15 minutes (`bridge.retry_after_max`), or none given, is treated as
    `transient`.

A gateway is **Broken** after a Fatal error or an exhausted retry budget; no call is sent while it is Broken, and the
calls that came due meanwhile are lost for good. Muster reads `info` every 5 minutes and ends the state at the first
success. A passing `info` does not prove that calls go through, since a bridge answers it also while its provider
refuses its credentials: run [`muster bridge check`](#muster-bridge-check) with `--contact` before you trust a
recovery. See [Broken gateways](notification-gateways.md#broken-gateways) and its
[runbook](../operations/runbooks/MusterNotificationGatewayBroken.md).

### With the Go library

Implement `bridge.Gateway`. It has two methods, each given the name of the bot whose token Muster sent:
`SendNotification` and `Answer`. The sketch is for Parley Voice, a fictional provider; its client `parleyVoice` stands
for whatever library your provider has.

```go
// parleyGateway is the bridge's calls to the fictional provider Parley Voice.
type parleyGateway struct{ api *parleyVoice }

func (g *parleyGateway) SendNotification(ctx context.Context, bot string, in bridge.NotificationInput) (
	bridge.NotificationSent, error) {
	callID, err := g.api.Call(ctx, in.Contact, in.Text, string(in.Language), in.Action != nil)
	switch {
	case errors.Is(err, errBadNumber):
		return bridge.NotificationSent{}, bridge.InvalidError("The number cannot be called.")
	case errors.Is(err, errCredentials):
		return bridge.NotificationSent{}, bridge.ForbiddenError("Parley Voice refused the credentials of the bridge.")
	case err != nil:
		return bridge.NotificationSent{}, err // anything else is answered transient
	}
	return bridge.NotificationSent{NotificationId: callID}, nil
}

// Answer reads out what Muster answers the person who pressed 1, while they are still on the line.
func (g *parleyGateway) Answer(ctx context.Context, bot string, ev bridge.ReportedEvent, text string) (
	bridge.AnswerShownShownAs, error) {
	if err := g.api.Say(ctx, ev.NotificationID, text); err != nil {
		return "", bridge.GoneError("The call has ended.")
	}
	return bridge.AnswerShownShownAsNotification, nil
}
```

A method returns the protocol's answer, or an error: an `*bridge.Error` answers its class, and any other error is answered
`transient` with a generic detail. The library validates every request before it calls your method and every answer
before it sends it, keeps the `Idempotency-Key` and refuses a text over 1,000 characters and action data over 64 bytes
as `invalid` before your code runs. `SendNotification` returns the `NotificationId`, 1 to 512 characters and unique per
bot; the library keeps the action of the first notification of an id for 24 hours in the `Store`.

Build the bridge with a nil `Messenger`, push its events to Muster and serve it:

```go
b, err := bridge.New(bridge.Config{
	Name:          "parley-calls",
	Version:       "0.1.0",
	MessengerName: "Parley Voice",
	Roles:         []bridge.Role{bridge.RoleGateway},
	Gateway:       &parleyGateway{api: voice},
	Bots: []bridge.Bot{{
		Name:  "main",
		Token: token,
		Push:  &bridge.PushTarget{URL: callbackURL, Secret: pushSecret},
	}},
	Limits: bridge.Limits{MaxBodyLength: 1000},
}, nil)
if err != nil {
	log.Fatal(err)
}
mux := http.NewServeMux()
mux.Handle("/v1/", b.Handler())
// ... serve mux, and on shutdown call b.Close(ctx), which stops the pushers
```

When your provider's callback says the person pressed 1, report it:

```go
switch err := b.Acknowledge(ctx, "main", callID); {
case errors.Is(err, bridge.ErrNoAction), errors.Is(err, bridge.ErrUnknownNotification):
	// a notification without an action, or one the bridge did not send or no longer keeps
case err != nil:
	// report again: the event was not queued
}
```

`Acknowledge` queues `notification_acknowledged` with the data of the notification's action, for polling and push, and
returns once it is queued. Acknowledging a notification twice queues one event. Then `Gateway.Answer` is called with the
event, in `ev.NotificationID`, when Muster answers.

`examples/gateway` of `muster-io/muster-bridge-go` is a whole gateway in one file, with a provider in memory that logs
each notification, and the page `/demo/acknowledge` that stands in for the person pressing 1:

```sh
printf example-token > /tmp/bt
go run ./examples/gateway -token-file /tmp/bt
```

It listens on `127.0.0.1:18095`. Check it with your contact, and acknowledge from its page when the check asks:

```sh
docker run --rm --network host -v /tmp/bt:/token:ro ghcr.io/muster-io/muster:edge bridge check \
  http://127.0.0.1:18095 --token-file /token --contact +10000000001
```

### With the Python library

Implement the protocol `Gateway`, two coroutines: `send_notification(bot, notification)` and `answer(bot, event,
text)`. The sketch is for the same provider; `ParleyVoice` stands for its asynchronous client.

```python
from muster_bridge import (
    AcknowledgedNotification,
    Bot,
    BridgeApp,
    Config,
    Forbidden,
    Invalid,
    Limits,
    NotificationInput,
    NotificationSent,
    PushTarget,
    UnknownNotificationError,
)


class ParleyGateway:
    """The bridge's calls to the fictional provider Parley Voice."""

    def __init__(self, api: ParleyVoice) -> None:
        self.api = api

    async def send_notification(self, bot: str, notification: NotificationInput) -> NotificationSent:
        try:
            call_id = await self.api.call(
                notification.contact, notification.text, notification.language.value, notification.action is not None
            )
        except BadNumber:
            raise Invalid("The number cannot be called.") from None
        except BadCredentials:
            raise Forbidden("Parley Voice refused the credentials of the bridge.") from None
        return NotificationSent(notification_id=call_id, replayed=False)

    async def answer(self, bot: str, event: AcknowledgedNotification, text: str) -> None:
        """Read out what Muster answers the person who pressed 1, while they are still on the line."""
        await self.api.say(event.notification_id, text)
```

A method raises a `BridgeError` subclass to answer its class, and any other exception is answered `transient` with a
generic detail. The library validates every request and answer, keeps the `Idempotency-Key`, and refuses a text over
1,000 characters and action data over 64 bytes as `invalid` before your code runs. `notification_id` is 1 to 512
characters and unique per bot. The library keeps the action of each notification for 24 hours in the `Store`:
`MemoryStore`, the default, does; a `Store` of your own also implements `NotificationStore`, with `save_notification`
and `find_notification`, which `Config` checks when the role is declared.

```python
config = Config(
    name="parley-calls",
    version="0.1.0",
    messenger_name="Parley Voice",
    bots=[Bot(name="main", token=token, push=PushTarget(url=callback_url, secret=push_secret))],
    limits=Limits(max_body_length=1000, edit_max_age_seconds=None),
    roles=["gateway"],  # ["messenger", "gateway"] for a bridge of both, with a Messenger as before
    gateway=ParleyGateway(voice),
)
bridge = BridgeApp(config)
```

`BridgeApp(config, messenger=None)` is an ASGI application: serve it with uvicorn, or mount it under a path of a
Starlette application, with `lifespan=bridge.lifespan`. When your provider's callback says the person pressed 1,
report it:

```python
try:
    await bridge.acknowledge("main", call_id, chat=call_id)
except UnknownNotificationError:
    ...  # a notification the bridge did not send, no longer keeps, or that carried no action
```

`acknowledge` queues `notification_acknowledged` with the `action.data` of the notification, delivered by polling and by
push, and returns once it is queued. `chat`, such as a call id, comes back in `AcknowledgedNotification.chat` when Muster's
answer reaches `Gateway.answer`, and is never sent to Muster; `update_id` makes an update reported twice queue one event.
`UnknownNotificationError` is a `ValueError`; `NotOfferedError` is raised without the role `gateway`.

`examples/gateway_bridge.py` of `muster-io/muster-bridge-python` is a whole gateway in one file, which prints each
notification and acknowledges one from `POST /demo/acknowledge` with `{"notification_id": "n1"}`:

```sh
printf example-token > /tmp/bt
python examples/gateway_bridge.py --token-file /tmp/bt
```

### A gateway without a library

A gateway in another language implements, with the conventions of [The protocol without a library](#the-protocol-without-a-library):

1. [`getInfo`](#getinfo) with `roles` containing `gateway`, as [above](#the-role-in-info);
2. `sendNotification`, `POST /v1/notifications`, with the `Idempotency-Key` semantics of [`Idempotency-Key`](#idempotency-key),
   answering `201` with `notification_id` and `replayed`;
3. `answerEvent`, `POST /v1/answers`, which shows the answer to the person who caused the event;
4. events in at least one delivery mode, with `notification_acknowledged` in the [events](#events) of poll and push, and
   the push mode if the answer must reach a person still on the line;
5. the error classes of [Error classes](#error-classes).

Check the result with [`muster bridge check`](#muster-bridge-check) and its `--contact` flag: it runs the steps
`notification` and `notification_acknowledged`, and skips the steps of a messenger for a bridge whose only role is
`gateway`.

## Test your bridge

### `muster bridge check`

`muster bridge check <url>` runs the protocol against a bridge, without a Muster database, master key or configuration.
It writes no file and stores nothing, and never changes the bridge's configuration. It does post, edit and reply in the
channel of `--channel`, delete its own message there when the bridge offers deletion, and write to the person of
`--handle`.

```sh
muster bridge check http://127.0.0.1:18095 --token-file ./token --channel alerts \
  --forbidden-channel nobot --handle alice --no-interactive
```

`--token-file <file>`
:   The bridge's token, alone in the file (required).

`--channel <id>`
:   A channel the bot can post to; a bridge in the role `messenger` needs it, and without it the check stops after
    `info` with exit status `2`. A bridge whose only role is `gateway` needs none.

`--forbidden-channel <id>`
:   A channel the bot cannot use, which must answer `forbidden`; without it the step `forbidden_channel` is skipped.

`--handle <handle>`
:   A person to look up and write to; without it `user_lookup`, `direct_message` and `direct_message_page` are skipped.

`--contact <contact>`
:   Where a bridge in the role `gateway` reaches you, such as your phone number; without it `notification` and
    `notification_acknowledged` are skipped.

`--push-listen <addr>`
:   Where the push listener listens, `127.0.0.1:0` by default.

`--push-url <url>`
:   Where the bridge reaches the push listener, the listener's own address by default.

`--push-secret-file <file>`
:   The push secret, `whsec_` and the base64 of at least 24 bytes, instead of a generated one.

`--no-interactive`
:   Skip `press`, `push` and `notification_acknowledged`, which need a person.

With `direct_messages.pages`, `bot_can_start` and a person found by `--handle`, expect
`PASS direct_message_page`. The check sends a Page with a layout and any buttons, then edits it in the returned
chat. It skips this step when the bot cannot start a chat.

Flags may come before or after the URL. The check prints one line per step as it ends: `PASS <step>`,
`FAIL <step>: <reason>` or `SKIP <step>: <why>`. The steps run in this order: `info`, `channel_check`, `post`,
`replayed_key`, `buttons`, `edit`, `thread_reply`, `thread_ref`, `forbidden_channel`, `user_lookup`, `direct_message`,
`direct_message_page`, `structured_blocks`, `edit_thread_reply`, `delete`, `poll`, `press`, `push`, `answer`,
`notification` and `notification_acknowledged`. A failed `info` ends the
run; after it, `ROLES <role>…` names the roles the bridge declares, and the steps of a role it lacks are skipped: from
`channel_check` to `delete`, `press` and `push` are the role `messenger`'s, `notification` and
`notification_acknowledged` the role `gateway`'s. `replayed_key` posts the same request again with its
`Idempotency-Key`, which must return the same `message_id` with `replayed`. `notification` sends a test notification to
`--contact`, with 64 bytes of action data, and the same request again, which must answer `replayed`;
`notification_acknowledged` waits for you to acknowledge it and answers the event.

With ordered blocks, `muster bridge check` sends two Labels blocks around an unfamiliar kind. Check
that its fallback appears between them. With reply edits, check that the original reply changed in
its Thread. The checker refreshes capabilities before these operations.

For example, with a checker that supports these steps, the [example chat](#the-example-bridge) at
`v0.1.2` with `--handle alice` and `--no-interactive` skips the Page, ordered block and reply edit steps.

```text
PASS info
ROLES messenger
PASS channel_check
PASS post
PASS replayed_key
PASS buttons
PASS edit
PASS thread_reply
PASS thread_ref
PASS forbidden_channel
PASS user_lookup
PASS direct_message
SKIP direct_message_page: the bridge does not offer direct_messages.pages
SKIP structured_blocks: the bridge does not offer structured_blocks
SKIP edit_thread_reply: the bridge does not offer edit_thread_replies
PASS delete
PASS poll
SKIP press: --no-interactive
SKIP push: --no-interactive
PASS answer
SKIP notification: the bridge is not in the role gateway
SKIP notification_acknowledged: the bridge is not in the role gateway
```

It exits `0` when no step failed, `1` when one did, and `2` on a usage error. A step for an optional feature that the
bridge does not declare is skipped.

Without `--no-interactive`, the check also needs a person. For a bridge that offers push, it opens a push listener and
prints `PUSH <url> <secret>` (or `PUSH <url>` with `--push-secret-file`): point your bridge's push target there with
that secret. Before it waits, up to five minutes, for a press, it prints `WAIT press: …, message_id <id>`; press a
button of that message in your messenger, or play the person in a script.

The check runs from the `muster` binary, or from Muster's image:

```sh
docker run --rm --network host -v "$PWD/token:/token:ro" ghcr.io/muster-io/muster:latest bridge check \
  http://127.0.0.1:18095 --token-file /token --channel alerts --forbidden-channel nobot --handle alice \
  --no-interactive
```

(`--network host` gives the container your loopback on Linux only.)

### The fake bridge of `muster dev`

`muster dev` starts a fake bridge on `127.0.0.1:18094` with both event delivery modes. By default the fake offers
Account link codes and leaves `direct_messages.pages` off. Muster creates a Bridge Connection "Example Bridge"
to it in poll mode, with the token `muster-dev-bridge-token`. The fake
serves a second bot with the token `muster-dev-bridge-token-b`, which `muster dev` creates no Connection for, so you can
run the check against it without touching the demo. Its channels are `ch-alerts` and `ch-alerts-prod`, and `ch-nobot` is
one it refuses with `forbidden`. It records every request at `/_fake/requests` and takes scripted faults at
`/_fake/faults`. It is for Muster's own tests and for trying Muster; it is not a messenger.

### The example bridge

With `--handle alice` and the default features the [example bridge](#the-example-bridge) passes `direct_message`
and skips `direct_message_page`. It also skips optional steps for features you switch off with `BRIDGE_FEATURES`.
For the Page step use the updated [Go or Python example](#pages-by-direct-message).

### Check a bridge before saving it

The Admin can check a bridge before saving the Connection. **Check connection** in the form of a Bridge Connection runs
the steps `info` and `event_delivery` against the base URL and token typed in the form, and stores nothing; see
[Check before saving](bridge.md#check-before-saving).

### See what Muster sent

The **Request log** tab of the Bridge Connection (**Connections → a Connection → Request log**) shows the recent
requests that Muster sent to your bridge and the answers it got, and the events that reached Muster's callback address,
with secrets masked. Open a record for the request with its headers and body, and the problem your bridge answered. See
[Request log](../operations/request-log.md).

## Run your bridge

- **The token and the push secret.** One token is one bot. Keep both in a secret store or a file with restricted
  access, not in the image or on a command line. To change the push secret without a refused push, sign with both the
  old and the new secret while it changes in Muster: `webhook-signature` may hold both signatures, separated by a
  space, and Muster accepts the header when one of them matches. The Go library's `PushTarget` holds one secret, so it
  signs with one: between the change in Muster and `b.SetPush` with the new secret, Muster answers its pushes `401`.
  The library keeps those events and retries them, for at least an hour and at once after `b.SetPush`, so none is lost
  when the bridge gets the new secret within that hour.
- **Logs.** Never log a token, a push secret, an Account link token, or an `Authorization` header. The Account link
  token is a credential until it is used. A `detail` that you answer is shown to the Admin, so keep secrets out of it
  too.
- **Who calls you.** Muster sends `User-Agent: Muster/<version>` on every request, only to the base URL saved on the
  Connection, and follows no redirects. Serve the bridge over HTTPS when it is reachable from beyond a trusted
  network. A bridge that cannot reach Muster should use polling.
- **Timeouts.** Answer quickly, and return an error class rather than hang: Muster waits only so long for an answer, and
  treats a timeout as `transient`. A `pollEvents` call may be held for up to 60 seconds, so do not put a shorter
  timeout in front of it.
- **Monitoring.** Muster monitors your bridge through the health of its Destinations. A Destination that the bridge
  refuses with `forbidden`, or that keeps failing for the whole Transient budget (10 attempts within 30 minutes),
  becomes **Broken**, with your `detail` as the reason. A bridge that asks Muster to wait does not make a Destination
  Broken unless it asks for more than 15 minutes. While a Destination is Broken, Muster probes it every 5 minutes, with
  `checkChannel` when nothing waits, and the first success ends the state. The Internal alert `MusterDestinationBroken`
  tells the operators; its runbook is [MusterDestinationBroken](../operations/runbooks/MusterDestinationBroken.md). A
  Bridge Connection whose bridge cannot be reached does not become Broken itself: its Destinations do.

## Licence

- **The protocol**, `api/bridge.yaml`, is MIT licensed. A bridge may stay closed: nothing in the protocol obliges you to
  publish your bridge, or to license it under Muster's licence.
- **The bridge libraries** and the **example bridge** are MIT licensed. They are developed in their own repositories,
  which take contributions under the MIT licence and without a CLA.
- **Muster** itself is AGPL-3.0-only. A contribution to `api/bridge.yaml` in Muster's repository is a contribution to
  Muster and falls under the CLA that Muster's repository asks for.
