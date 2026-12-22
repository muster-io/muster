# Link your messenger accounts

An **Account link** ties your Telegram account, your account on a Mattermost server, your account in a Slack workspace,
or your account on a messenger that Muster reaches through a [Bridge](bridge.md), to your Muster User. With it, a button
you press under an Alert Group in a messenger runs as you — the Timeline names you and shows the messenger you pressed
in — and Mentions in the messenger name you, as does the footer of a Root message you acknowledged, snoozed or
resolved, which mentions you there in the messenger's own form.

A Telegram account belongs to one User across every Telegram Connection. A Mattermost account belongs to one User per
Mattermost Connection, since each Connection is its own server, and so does a Slack account, per Slack Connection,
and an account reached through a Bridge, per Bridge Connection. You have at
most one Telegram account and one account per Mattermost, Slack or Bridge Connection; linking another one replaces the
earlier link, and linking the same account again keeps its link and updates its username and name.

## Why links start in your profile

Every link starts in your signed-in Muster session, and the secret travels from there to your messenger account —
never the other way. Nobody can link your account by typing your name into a chat, and nobody can link their account
to your User: only the account that receives the secret Muster gave you in your own session gets linked. That is why
linking needs no extra password or TOTP code, and why an API token, an Admin's included, cannot start, confirm or
remove a link of its own User.

## Link Telegram

1. In your profile, open **Messenger accounts** and select **Link Telegram** — or **Relink Telegram** once you have a
   Telegram link, which the new link replaces.
2. Choose the Telegram **Connection**, when there are several, and select **Get link**. Muster shows a link `https://t.me/<bot>?start=<token>` as **Open Telegram** and as a QR code
   to scan with your phone. Open it on the device where you use Telegram, within 10 minutes
   (`account_link.telegram_token_ttl`); the link works once.

    ![The dialog Link Telegram: Open Telegram, the QR code, covered here, and the time the link expires](../assets/screenshots/messengers/account-links/01-link-telegram.png){ .screenshot }

3. Telegram opens a chat with the bot. Press **Start**.
4. The bot answers "Linked to Muster user {your name} ({your login})", and your profile shows the link at once.

If the bot answers "This link is invalid or expired. Start again from your Muster profile.", the link was used
already, expired, belongs to another Telegram bot of Muster, or was never issued: start again from your profile. If it
answers "This account is linked to another user. Its owner or an admin can unlink it.", that Telegram account is
linked to someone else; nothing changed.

## Link Mattermost

1. In your profile, open **Messenger accounts** and select **Link Mattermost**. Choose the **Connection**, enter
   **Your Mattermost username** — with or without the `@` — and select **Send code**.

    ![The dialog Link Mattermost: the Connection chat.example.org and the username alice](../assets/screenshots/messengers/account-links/02-link-mattermost.png){ .screenshot }

2. The Connection's bot sends you a direct message: "You requested a link to Muster. Do not share this code." with an
   8-character code. If you did not ask for it, ignore it.
3. Type the code into your profile within 10 minutes (`account_link.mattermost_code`); capital and small letters are
   the same. Select **Link**. The bot confirms "Linked to Muster user {your name}".

    ![The code entry of Link Mattermost: Enter the code the bot sent you in Mattermost, 5 attempts left](../assets/screenshots/messengers/account-links/03-mattermost-code.png){ .screenshot }


A code allows 5 attempts; after five wrong codes it stops working, even with the right code, and you request a new one.
A new request replaces your earlier one. You can request 5 codes an hour, and 3 an hour for one Mattermost account
(`account_link.mattermost_code_requests`); beyond that, wait until your oldest request is an hour old. What others ask
for never refuses your request: one account receives at most 10 codes an hour whoever asks, and a request beyond them
is answered as if its code were sent, but nothing is sent, so that the answer never tells of other people's requests.
A username the server does not know, a bot account and a deactivated account cannot be linked. An account that is
linked to another User is refused.

The bot must be allowed to open direct messages with you; see [Direct messages](mattermost.md#direct-messages).

## Link Slack

1. In your profile, open **Messenger accounts** and select **Link Slack**. Choose the **Connection**, enter **Your
   Slack email or name** and select **Send code**. An email finds your account for sure; a name is compared with the
   name and the display name of each account, regardless of case.

    ![The dialog Link Slack: the Connection Example workspace and the email alice@example.org](../assets/screenshots/messengers/account-links/04-link-slack.png){ .screenshot }

2. The Connection's bot sends you a direct message: "You requested a link to Muster. Do not share this code." with an
   8-character code. It shows in the **Messages** tab of the bot's app, which is read-only, so you can read the code and
   cannot write to the bot. If you did not ask for it, ignore it.
3. Type the code into your profile within 10 minutes (`account_link.slack_code`); capital and small letters are the
   same, and select **Link**. The bot confirms "Linked to Muster user {your name}".

If Muster answers "No Slack account with this email or name was found.", check what you typed. If it answers "Several
Slack accounts have this name. Enter the email instead.", do. A bot, a deleted account and Slackbot cannot be linked,
and an account that is linked to another User is refused.

A code allows 5 attempts; after five wrong codes it stops working, even with the right code, and you request a new one.
A new request replaces your earlier one. You can request 5 codes an hour, and 3 an hour for one Slack account
(`account_link.slack_code_requests`); beyond that, wait until your oldest request is an hour old. As in Mattermost, one
account receives at most 10 codes an hour whoever asks, and a request beyond them is answered as if its code were sent,
but nothing is sent.

The bot can send the code only while the Messages tab of its app is on. With it off, Slack refuses the direct message
(F-152), and then Muster answers that the Messages tab of the Slack app is turned off; the problem is
`messages_tab_disabled`. Ask the admin of the Slack app to turn the tab on under **App Home**, then request a new code.
The refused request still counts toward the limits above, so if you tried several times before the tab was on, you may
have to wait up to an hour. See [Connect Slack](slack.md#what-the-manifest-sets).

## Link through a Bridge

A Bridge Connection reaches a messenger through a bridge, which tells Muster in its info what it can do for Account
links. Every bridge takes a **token** that you send to its bot. A bridge that can look people up and start a direct
chat with them also offers a **code** that its bot sends you, as Mattermost does. Your profile offers what the
Connection's bridge declares.

Once linked, a Mention of you in a message of that Connection names you by the name the bridge reported for your
account, which a bridge with native mentions turns into its messenger's mention. The footer of a Root message you
acknowledged, snoozed or resolved mentions you the same way when Muster posts it to a bridge with native mentions; an
edit carries no Mentions, so there, and through any other bridge, the footer names you by that name. Without a link, a
Mention entry that names you leaves you out of the message, and a footer names you by your Muster name as plain text,
which notifies nobody. When you link, change or remove an account, the open
Root messages whose footer names you are edited Quietly to show the new link. When a Mattermost, Slack or Bridge
Destination moves to another Connection, its open Root messages whose footer names you are edited once, Quietly, when
you have a link in either Connection, so that the footer names you by your link of the new Connection, or by your
Muster name without one; a move between Telegram Connections edits none. Details are in
[Messages and templates](../configure/messages-and-templates.md).

### By a token sent to the bot

1. In your profile, open **Messenger accounts** and select **Link through {Connection}** of the Bridge Connection.
2. On the tab **Token**, Muster shows a token of 43 characters, with **Copy**, and, when the bridge declares a link that
   opens a chat with its bot, that link as well. Within 10 minutes (`account_link.bridge_token_ttl`), send the token
   to the bot of that Connection in a direct message, or open the link, which hands the token to the bot. The token
   works once, and only with the bot of the Connection you chose.

    ![The dialog Link through Team chat on its tab Token: the token, Copy and the time it expires](../assets/screenshots/messengers/account-links/05-bridge-token.png){ .screenshot }

3. The bot answers "Linked to Muster user {your name} ({your login})", and your profile shows the link with the name
   and the handle the bridge reported for your account.

If the bot answers "This link is invalid or expired. Start again from your Muster profile.", the token was used
already, expired, was started for another Connection — another bridge, or another bot of the same bridge — or was
never issued: start again from your profile. If it answers "This account is linked to another user. Its owner or an
admin can unlink it.", that account is linked to someone else; nothing changed.

### By a code by direct message

The code is offered only when the bridge declares how it finds people — its **lookup kind**, one of email address,
login, username or user id — and that its bot can start a direct chat. Your profile names the field after that kind:
**Email**, **Login**, **Username** or **User id**.

1. In your profile, select **Link through {Connection}** of the Bridge Connection and the tab **Code**. Enter your
   email address, login, username or user id in the messenger, as the field asks, and select **Send code**.
2. The bot sends you a direct message: "You requested a link to Muster. Do not share this code." with an 8-character
   code. If you did not ask for it, ignore it.
3. Type the code into your profile within 10 minutes (`account_link.bridge_code`); capital and small letters are the
   same. Select **Link**: the link is made at once, and the bot sends no confirmation.

    ![The tab Code of Link through Team chat after Send code: the login alice, the code entry and 5 attempts left](../assets/screenshots/messengers/account-links/06-bridge-code.png){ .screenshot }


If the bridge finds no one, Muster answers "No account with this email was found." — or login, username or user id. If
the bot may not write to you, Muster answers "The bot cannot send you a direct message. Send it the token instead."
The limits are those of Mattermost: 5 attempts per code, a new request replaces your earlier one, 5 code requests an
hour for you and 3 an hour for you for one account, and at most 10 codes an hour to one account whoever asks, beyond
which a request is answered as if its code were sent and nothing is sent (`account_link.bridge_code_requests`). An
account that is linked to another User is refused.

## Several Connections of one messenger

An Organization may have several Connections of one messenger, such as two Mattermost bots on one server, two Slack apps
or a second Telegram bot. What a link covers differs by messenger:

- **Mattermost links are per Connection.** Each Mattermost Connection is its own Identity space, even when two
  Connections use bots on the same server: two bots on one server need two links, made one after the other from
  **Link Mattermost** with each Connection. Your profile lists one row per Connection.
- **Slack links are per Connection.** Each Slack Connection is its own Identity space, even when two Connections serve
  the same workspace with two apps: two Connections need two links, made one after the other from **Link Slack** with
  each Connection. Your profile lists one row per Connection.
- **Bridge links are per Connection.** Each Bridge Connection is its own Identity space, also when two Connections reach
  the same bridge with two bots: two Connections need two links, made one after the other, and a token started for one
  of them links nothing when you send it to the other's bot. Your profile lists one row per Connection.
- **A Telegram link is valid for all Telegram bots.** Telegram has one Identity space, so the link you make through any
  Telegram Connection lets you press buttons sent by every Telegram bot of Muster. Your profile shows it as "Telegram ·
  @<username> · for all Telegram bots", with "linked via <Connection>" below.

One chat reached through two Connections is two Destinations, and each posts its own message for every Alert Group. This
is allowed, but the Route editor warns when two or more of a Route's Destinations deliver to the same chat — one
Telegram chat, or one Mattermost server and channel — since their messages appear twice. The Destinations list, the
Route editor and the Alert Group page name each Destination's Connection and channel, so you can tell them apart.

## Direct messages { #direct-messages }

To receive a Page in a private chat, add **Direct message** to a [personal Notification
rule](../concepts/notification-rules.md#direct-messages). Linking alone sends no Pages. A Mention needs a link in
the Destination's Identity space. A direct message goes through the bot of the Connection on the chosen link.

- In [Telegram](telegram.md#direct-messages), press **Start** in the bot when linking. Unblock that bot if needed.
- In [Slack](slack.md#direct-messages), the app needs `im:write` and its Messages tab enabled.
- In [Mattermost](mattermost.md#direct-messages), the bot that sends the link code can Page you. With the Member
  role it cannot show a refusal of a button press in the direct channel. Check the Alert Group in Muster.
- A [bridge](write-a-bridge.md#pages-by-direct-message) must offer Pages. If its bot cannot start a chat, link by
  sending a token to that bot.

**Profile → Linked accounts** shows when the bot is blocked, the account is unavailable or the messenger refuses
direct messages. The [Schedule](../concepts/schedules.md#unreachable-on-calls) warns about a link your rules use.
The editor offers no new action through an unreachable link. An existing action still tries it on the next Page.
Unblock the bot or fix the account. The warning clears on successful delivery through that link, a verified button
press from it or linking again. An unsupported link, such as a bridge without Page support, cannot send Pages.

![Linked accounts after Telegram refused a Page because the person blocked the bot, with the warning and Learn more link](../assets/screenshots/concepts/notification-rules/04-unreachable.png){ .screenshot }

Do Not Disturb and your messenger's notification settings still apply. A title can carry label values such as
`cluster=prod, namespace=payments`. Your devices can keep it and your messenger applies its own retention.
Remove the action from both rules to stop future Pages by direct message. Unlinking stops edits and leaves
existing messages in your chat.

## Unlink

Nothing can be unlinked from a chat. Removing a link, like making one, is recorded in the Audit log with who did it and
from where.

1. In your profile, open **Messenger accounts**. It lists each link with the messenger, the Connection, the account,
   when it was last used and when it was linked.

    ![Messenger accounts with four links: through the Bridge Team chat, Mattermost, Slack and Telegram for all Telegram bots](../assets/screenshots/messengers/account-links/07-linked-accounts.png){ .screenshot }

2. Select **Unlink** on the row, and **Unlink** again in the dialog. Presses from that account no longer act as you.

    ![The dialog that confirms unlinking @oncall_admin](../assets/screenshots/messengers/account-links/08-unlink.png){ .screenshot }


## What Admins can do

Admins see the links of every User on the user page, under **Account links**, and can remove any of them — their own
from the web session only, as above. They cannot create a link for someone else. Deleting a User removes their links and voids the links they had started.

## What a press answers

| Who pressed | What happens | The private answer |
|---|---|---|
| An account without a link | Nothing changes | "Your Telegram account is not linked to Muster. Link it in your profile: {link}" — or the same for Mattermost or Slack, and "Your account is not linked to Muster. Link it in your profile: {link}" through a Bridge; the link goes to your profile and carries no secret |
| A linked Viewer | Nothing changes | "You are not permitted to do this" |
| A linked User who is disabled | Nothing changes | "Your Muster account is disabled" |
| A linked Responder or Admin | The Command runs as that User | "Done: {command}", or why it was refused |

The Audit log records `account_link.link`, `account_link.unlink` and `account_link.link_rejected` with the User, the
messenger, the account's id and username, and the Connection; a rejection says why: `token_unknown`, `token_used`,
`token_expired`, `wrong_connection`, `wrong_code` or `conflict`.
