// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package faketelegram

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/muster-io/muster/internal/fakes/fakeserver"
)

// The chats of the fake (C-01.FR-13): the channel @muster_alerts with comments enabled and its discussion group, and the
// channel @no_comments without (F-002). Both bots are admins allowed to post and edit in all three.
const (
	ChannelID       int64 = -1001000000001
	ChannelUsername       = "muster_alerts"
	ChannelTitle          = "Muster alerts"
	GroupID         int64 = -1001000000002
	GroupTitle            = "Muster alerts Chat"
	NoCommentsID    int64 = -1001000000003
	NoCommentsName        = "no_comments"
	NoCommentsTitle       = "No comments"
)

// The types of chats.
const (
	TypeChannel    = "channel"
	TypeSupergroup = "supergroup"
)

// The statuses of a chat member.
const (
	StatusCreator       = "creator"
	StatusAdministrator = "administrator"
	StatusMember        = "member"
	StatusRestricted    = "restricted"
	StatusLeft          = "left"
	StatusKicked        = "kicked"
)

// DescriptionParticipantInvalid is how getChatMember in a supergroup answers, with 400, about a person who is not one
// of the fake's bots and has no membership there: a subscriber of the channel who was never in its discussion group
// (F-128).
const DescriptionParticipantInvalid = "Bad Request: PARTICIPANT_ID_INVALID"

// The accounts whose notifications the fake records (F-012): member joined the discussion group and subscribed to the
// channel; subscriber only subscribed to the channel.
const (
	AccountMember     = "member"
	AccountSubscriber = "subscriber"
)

// ChatBudget is how many sends and edits a chat takes from one bot per ChatWindow before the next one answers 429
// (F-016); each bot has its own budget, as Telegram's limits are a bot's.
const (
	ChatBudget = 20
	ChatWindow = time.Minute
)

// MaxTextLength is the longest text of a message, in UTF-16 code units after entities are parsed.
const MaxTextLength = 4096

// The descriptions of the errors of chats and messages, as the Bot API words them.
const (
	DescriptionChatNotFound    = "Bad Request: chat not found"
	DescriptionNotModified     = "Bad Request: message is not modified: specified new message content and reply markup are exactly the same as a current content and reply markup of the message"
	DescriptionEditNotFound    = "Bad Request: message to edit not found"
	DescriptionReplyNotFound   = "Bad Request: message to be replied not found"
	DescriptionTextEmpty       = "Bad Request: message text is empty"
	DescriptionTooLong         = "Bad Request: message is too long"
	DescriptionNeedAdmin       = "Bad Request: need administrator rights in the channel chat"
	DescriptionButtonData      = "Bad Request: BUTTON_DATA_INVALID"
	DescriptionButtonStyle     = "Bad Request: can't parse InlineKeyboardButton: Invalid button style specified"
	DescriptionCantBeEdited    = "Bad Request: message can't be edited"
	descriptionNotMember       = "Forbidden: bot is not a member of the %s chat"
	descriptionKicked          = "Forbidden: bot was kicked from the %s chat"
	descriptionTooManyRequests = "Too Many Requests: retry after "
	descriptionParse           = "Bad Request: can't parse entities: "
)

// Chat is a chat as getChat answers it; LinkedChatID is set only for a channel with comments and for its discussion
// group (F-002).
type Chat struct {
	ID           int64  `json:"id"`
	Type         string `json:"type"`
	Title        string `json:"title"`
	Username     string `json:"username,omitempty"`
	LinkedChatID int64  `json:"linked_chat_id,omitempty"`
}

// Member is a member of a chat as getChatMember answers it, without its user: is_member for a restricted member and
// is_anonymous for an admin. With ErrorCode set getChatMember answers that error with Description instead, a failure
// the scripted faults cannot aim at one person.
type Member struct {
	Status            string `json:"status"`
	CanPostMessages   bool   `json:"can_post_messages,omitempty"`
	CanEditMessages   bool   `json:"can_edit_messages,omitempty"`
	CanDeleteMessages bool   `json:"can_delete_messages,omitempty"`
	IsMember          *bool  `json:"is_member,omitempty"`
	IsAnonymous       bool   `json:"is_anonymous,omitempty"`
	ErrorCode         int    `json:"error_code,omitempty"`
	Description       string `json:"description,omitempty"`
}

// Message is a message of a chat, as GET /_fake/messages lists it: one the bot sent, the automatic copy of a channel
// post in its discussion group, or a person's comment (copies.go). It carries its sender, the text, parse mode and
// keyboard it has now, what it was sent with — disable_notification on every message, true for a Quiet one and false
// otherwise, so that a check can tell a Quiet Thread reply from a Loud one (C-36.FR-3) — and its edits. Bot is the bot
// of a private chat's conversation.
type Message struct {
	ID                  int64           `json:"message_id"`
	Chat                int64           `json:"chat"`
	Date                int64           `json:"date"`
	EditDate            int64           `json:"edit_date,omitempty"`
	From                *Sender         `json:"from,omitempty"`
	SenderChat          *ChatRef        `json:"sender_chat,omitempty"`
	IsAutomaticForward  bool            `json:"is_automatic_forward,omitempty"`
	ForwardOrigin       *ForwardOrigin  `json:"forward_origin,omitempty"`
	Text                string          `json:"text"`
	ParseMode           string          `json:"parse_mode,omitempty"`
	ReplyMarkup         json.RawMessage `json:"reply_markup,omitempty"`
	ReplyParameters     json.RawMessage `json:"reply_parameters,omitempty"`
	MessageThreadID     int64           `json:"message_thread_id,omitempty"`
	DisableNotification bool            `json:"disable_notification"`
	Edits               []Edit          `json:"edits"`
	Bot                 int64           `json:"bot,omitempty"`

	// token is the token that sent a channel post, which receives the updates of its copy and its comments; replyTo
	// is the message a message replies to; copyID is the automatic copy of a channel post in its discussion group, 0
	// until it exists; withheld says that the updates of a copy are kept back from every bot, withheldFrom from the
	// bots it names.
	token        string
	replyTo      int64
	copyID       int64
	withheld     bool
	withheldFrom []int64
}

// Edit is one editMessageText of a message: the text, parse mode and keyboard it set — none removes the keyboard
// (F-011) — and the bot that made it, 0 for Telegram's own edit of an automatic copy.
type Edit struct {
	By          int64           `json:"by,omitempty"`
	Date        int64           `json:"date"`
	Text        string          `json:"text"`
	ParseMode   string          `json:"parse_mode,omitempty"`
	ReplyMarkup json.RawMessage `json:"reply_markup,omitempty"`
}

// Notification is what an account was notified of: a message in a chat, with or without sound (F-012).
type Notification struct {
	Account   string `json:"account"`
	Chat      int64  `json:"chat"`
	MessageID int64  `json:"message_id"`
	Sound     bool   `json:"sound"`
}

// chats is the state of the chats: shared by every token, as the chats of one Telegram are.
type chats struct {
	mu            sync.Mutex
	byID          map[int64]*Chat
	members       map[int64]map[int64]Member
	messages      map[int64][]*Message
	calls         map[budgetKey][]time.Time
	notifications []Notification
	next          map[int64]int64
	now           func() time.Time
}

func newChats() *chats {
	c := &chats{byID: map[int64]*Chat{}, members: map[int64]map[int64]Member{}, messages: map[int64][]*Message{},
		calls: map[budgetKey][]time.Time{}, next: map[int64]int64{}, now: time.Now}
	admin := Member{Status: StatusAdministrator, CanPostMessages: true, CanEditMessages: true}
	for _, ch := range []Chat{
		{ID: ChannelID, Type: TypeChannel, Title: ChannelTitle, Username: ChannelUsername, LinkedChatID: GroupID},
		{ID: GroupID, Type: TypeSupergroup, Title: GroupTitle, LinkedChatID: ChannelID},
		{ID: NoCommentsID, Type: TypeChannel, Title: NoCommentsTitle, Username: NoCommentsName},
	} {
		c.byID[ch.ID] = &ch
		c.members[ch.ID] = map[int64]Member{BotID: admin, SecondBotID: admin}
	}
	return c
}

// SetClock replaces the clock of the per-chat budget and of the message dates; nil is the system's.
func (f *Fake) SetClock(now func() time.Time) {
	if now == nil {
		now = time.Now
	}
	f.chats.mu.Lock()
	defer f.chats.mu.Unlock()
	f.chats.now = now
}

// resolve is the chat named by an id or an @username; c.mu is held.
func (c *chats) resolve(name string) (*Chat, bool) {
	name = strings.TrimSpace(name)
	if u, ok := strings.CutPrefix(name, "@"); ok {
		for _, ch := range c.byID {
			if ch.Username != "" && strings.EqualFold(ch.Username, u) {
				return ch, true
			}
		}
		return nil, false
	}
	id, err := strconv.ParseInt(name, 10, 64)
	if err != nil {
		return nil, false
	}
	ch, ok := c.byID[id]
	return ch, ok
}

// chatParam is the chat_id parameter as text: an integer or an @username.
func chatParam(p params) string {
	switch v := p["chat_id"].(type) {
	case json.Number:
		return v.String()
	case string:
		return v
	}
	return ""
}

// member is the membership of a user, such as a bot, in the chat; c.mu is held.
func (c *chats) member(chat, user int64) Member {
	if m, ok := c.members[chat][user]; ok {
		return m
	}
	return Member{Status: StatusLeft}
}

// Chat is the chat id, false when the fake has none.
func (f *Fake) Chat(id int64) (Chat, bool) {
	f.chats.mu.Lock()
	defer f.chats.mu.Unlock()
	ch, ok := f.chats.byID[id]
	if !ok {
		return Chat{}, false
	}
	return *ch, true
}

// SetLinkedChat links the channel to the discussion group, or unlinks it with 0, as enabling or disabling comments
// does (F-002).
func (f *Fake) SetLinkedChat(channel, group int64) error {
	c := f.chats
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.byID[channel]
	if !ok {
		return errors.New("no such chat")
	}
	if old, ok := c.byID[ch.LinkedChatID]; ok && old.LinkedChatID == channel {
		old.LinkedChatID = 0
	}
	ch.LinkedChatID = group
	if g, ok := c.byID[group]; ok {
		if other, ok := c.byID[g.LinkedChatID]; ok && other.ID != channel {
			other.LinkedChatID = 0
		}
		g.LinkedChatID = channel
	}
	return nil
}

// SetMember sets the membership of the user in the chat.
func (f *Fake) SetMember(chat, user int64, m Member) error {
	c := f.chats
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.byID[chat]; !ok {
		return errors.New("no such chat")
	}
	c.members[chat][user] = m
	return nil
}

// Messages are the messages of the chat, 0 for every chat, in the order they were sent: the bot's, the automatic
// copies and the comments.
func (f *Fake) Messages(chat int64) []Message {
	c := f.chats
	c.mu.Lock()
	defer c.mu.Unlock()
	var ids []int64
	if chat != 0 {
		ids = []int64{chat}
	} else {
		for id := range c.messages {
			ids = append(ids, id)
		}
		slices.Sort(ids)
	}
	out := []Message{}
	for _, id := range ids {
		for _, m := range c.messages[id] {
			cp := *m
			cp.Edits = slices.Clone(m.Edits)
			out = append(out, cp)
		}
	}
	return out
}

// Notifications are the notifications of the accounts, in order.
func (f *Fake) Notifications() []Notification {
	f.chats.mu.Lock()
	defer f.chats.mu.Unlock()
	return slices.Clone(f.chats.notifications)
}

// handleChats adds the control endpoints of the chats.
func (f *Fake) handleChats() {
	f.HandleControl("GET /_fake/chats", func(w http.ResponseWriter, _ *http.Request) {
		c := f.chats
		c.mu.Lock()
		out := make([]Chat, 0, len(c.byID))
		for _, ch := range c.byID {
			out = append(out, *ch)
		}
		c.mu.Unlock()
		slices.SortFunc(out, func(a, b Chat) int { return int(b.ID - a.ID) })
		fakeserver.WriteJSON(w, http.StatusOK, out)
	})
	f.HandleControl("PUT /_fake/chats/{chat}", f.putChat)
	f.HandleControl("PUT /_fake/chats/{chat}/members/{user}", f.putMember)
	f.HandleControl("GET /_fake/messages", func(w http.ResponseWriter, r *http.Request) {
		var chat, bot int64
		if q := r.URL.Query().Get("bot"); q != "" {
			var err error
			if bot, err = strconv.ParseInt(q, 10, 64); err != nil {
				fakeserver.WriteError(w, http.StatusBadRequest, "the bot is not an integer id")
				return
			}
		}
		if q := r.URL.Query().Get("chat"); q != "" {
			f.chats.mu.Lock()
			ch, ok := f.chats.resolve(q)
			f.chats.mu.Unlock()
			if !ok {
				fakeserver.WriteError(w, http.StatusNotFound, "no such chat")
				return
			}
			chat = ch.ID
		}
		msgs := f.Messages(chat)
		if bot != 0 {
			msgs = slices.DeleteFunc(msgs, func(m Message) bool { return m.Bot != bot })
		}
		fakeserver.WriteJSON(w, http.StatusOK, msgs)
	})
	f.HandleControl("GET /_fake/notifications", func(w http.ResponseWriter, _ *http.Request) {
		fakeserver.WriteJSON(w, http.StatusOK, f.Notifications())
	})
	f.handleCopies()
}

type chatPatch struct {
	LinkedChatID *int64 `json:"linked_chat_id"`
}

// putChat enables comments on a channel with {"linked_chat_id": <group>} and disables them with 0.
func (f *Fake) putChat(w http.ResponseWriter, r *http.Request) {
	var p chatPatch
	if err := decodeControl(w, r, &p); err != nil {
		return
	}
	f.chats.mu.Lock()
	ch, ok := f.chats.resolve(r.PathValue("chat"))
	f.chats.mu.Unlock()
	if !ok {
		fakeserver.WriteError(w, http.StatusNotFound, "no such chat")
		return
	}
	if p.LinkedChatID != nil {
		if err := f.SetLinkedChat(ch.ID, *p.LinkedChatID); err != nil {
			fakeserver.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	got, _ := f.Chat(ch.ID)
	fakeserver.WriteJSON(w, http.StatusOK, got)
}

// putMember sets a membership, which getChatMember answers at once: {"status", "can_post_messages",
// "can_edit_messages", "can_delete_messages", "is_member", "is_anonymous"}, or {"error_code", "description"} for an error to answer instead.
func (f *Fake) putMember(w http.ResponseWriter, r *http.Request) {
	var m Member
	if err := decodeControl(w, r, &m); err != nil {
		return
	}
	switch {
	case m.ErrorCode != 0 && (m.ErrorCode < 400 || m.ErrorCode > 599 || m.Description == ""):
		fakeserver.WriteError(w, http.StatusBadRequest, "error_code is between 400 and 599, with a description")
		return
	case m.ErrorCode != 0:
	case m.Status == StatusCreator, m.Status == StatusAdministrator, m.Status == StatusMember,
		m.Status == StatusRestricted, m.Status == StatusLeft, m.Status == StatusKicked:
	default:
		fakeserver.WriteError(w, http.StatusBadRequest,
			"status is creator, administrator, member, restricted, left or kicked")
		return
	}
	user, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
	if err != nil {
		fakeserver.WriteError(w, http.StatusBadRequest, "the user is not an integer id")
		return
	}
	f.chats.mu.Lock()
	ch, ok := f.chats.resolve(r.PathValue("chat"))
	f.chats.mu.Unlock()
	if !ok {
		fakeserver.WriteError(w, http.StatusNotFound, "no such chat")
		return
	}
	_ = f.SetMember(ch.ID, user, m)
	fakeserver.WriteJSON(w, http.StatusOK, m)
}

// getChat answers the chat, with linked_chat_id only when comments are enabled (F-002).
func (f *Fake) getChat(w http.ResponseWriter, p params) {
	c := f.chats
	c.mu.Lock()
	ch, ok := c.resolve(chatParam(p))
	var out Chat
	if ok {
		out = *ch
	}
	c.mu.Unlock()
	if !ok {
		writeFailure(w, http.StatusBadRequest, DescriptionChatNotFound)
		return
	}
	writeOK(w, out)
}

// chatMember is the answer of getChatMember.
type chatMember struct {
	Member
	User User `json:"user"`
}

// getChatMember answers a membership. The calling bot outside a supergroup gets 403 (F-003); outside a channel it is
// left (F-001), which is also how a bot added to a channel without admin rights stays. In a supergroup a person who is
// not one of the fake's bots and has no membership there gets 400 PARTICIPANT_ID_INVALID (F-128); in a channel such a
// person is left. A membership with an error answers that error.
func (f *Fake) getChatMember(w http.ResponseWriter, p params, caller int64) {
	user, ok, err := p.int("user_id")
	if err != nil || !ok {
		writeFailure(w, http.StatusBadRequest, "Bad Request: invalid user_id specified")
		return
	}
	c := f.chats
	c.mu.Lock()
	ch, found := c.resolve(chatParam(p))
	var m, bot Member
	var kind string
	var known bool
	if found {
		m, bot, kind = c.member(ch.ID, user), c.member(ch.ID, caller), ch.Type
		_, known = c.members[ch.ID][user]
	}
	c.mu.Unlock()
	_, isBot := botUser(user)
	switch {
	case !found:
		writeFailure(w, http.StatusBadRequest, DescriptionChatNotFound)
		return
	case kind == TypeSupergroup && (bot.Status == StatusLeft || bot.Status == StatusKicked):
		writeFailure(w, http.StatusForbidden, strings.Replace(descriptionNotMember, "%s", kind, 1))
		return
	case m.ErrorCode != 0:
		writeFailure(w, m.ErrorCode, m.Description)
		return
	case kind == TypeSupergroup && !known && !isBot:
		writeFailure(w, http.StatusBadRequest, DescriptionParticipantInvalid)
		return
	}
	u := User{ID: user}
	if b, isBot := botUser(user); isBot {
		u = User{ID: b.ID, IsBot: true, FirstName: b.FirstName, Username: b.Username}
	}
	if m.Status != StatusAdministrator {
		m.CanPostMessages, m.CanEditMessages, m.CanDeleteMessages = false, false, false
	}
	if m.Status != StatusRestricted {
		m.IsMember = nil
	} else if m.IsMember == nil {
		m.IsMember = new(bool)
	}
	if m.Status != StatusCreator && m.Status != StatusAdministrator {
		m.IsAnonymous = false
	}
	writeOK(w, chatMember{Member: m, User: u})
}

// budgetKey is the budget of sends and edits of one bot in one chat.
type budgetKey struct{ chat, bot int64 }

// take counts one send or edit of the bot in the chat at now against its budget (F-016): the delay until a call fits
// again when the budget is spent, and 0 when the call is taken; c.mu is held.
func (c *chats) take(chat, bot int64, now time.Time) time.Duration {
	k := budgetKey{chat: chat, bot: bot}
	calls := slices.DeleteFunc(c.calls[k], func(t time.Time) bool { return now.Sub(t) >= ChatWindow })
	c.calls[k] = calls
	if len(calls) >= ChatBudget {
		return calls[0].Add(ChatWindow).Sub(now)
	}
	c.calls[k] = append(calls, now)
	return 0
}

// refusal is why the bot may not write to the chat, empty when it may; edit asks for the right to edit. A private chat
// the person opened with another bot is not found. c.mu is held.
func (c *chats) refusal(ch *Chat, bot int64, edit bool) (int, string) {
	m := c.member(ch.ID, bot)
	if ch.Type == TypePrivate {
		switch m.Status {
		case StatusLeft:
			return http.StatusBadRequest, DescriptionChatNotFound
		case StatusKicked:
			return http.StatusForbidden, "Forbidden: bot was blocked by the user"
		case StatusRestricted:
			return http.StatusForbidden, "Forbidden: bot can't initiate conversation with a user"
		}
	}
	switch m.Status {
	case StatusLeft:
		return http.StatusForbidden, strings.Replace(descriptionNotMember, "%s", ch.Type, 1)
	case StatusKicked:
		return http.StatusForbidden, strings.Replace(descriptionKicked, "%s", ch.Type, 1)
	}
	if ch.Type != TypeChannel || m.Status == StatusCreator {
		return 0, ""
	}
	if m.Status != StatusAdministrator || (!edit && !m.CanPostMessages) || (edit && !m.CanEditMessages) {
		return http.StatusBadRequest, DescriptionNeedAdmin
	}
	return 0, ""
}

// tooMany answers 429 with the exact delay, rounded up to a second.
func tooMany(w http.ResponseWriter, wait time.Duration) {
	secs := int((wait + time.Second - 1) / time.Second)
	fakeserver.WriteJSON(w, http.StatusTooManyRequests, answer{ErrorCode: http.StatusTooManyRequests,
		Description: descriptionTooManyRequests + strconv.Itoa(secs), Parameters: &parameters{RetryAfter: secs}})
}

// content is the text, parse mode and keyboard of a send or an edit, checked as the Bot API checks them.
type content struct {
	text      string
	parseMode string
	markup    json.RawMessage
}

// buttonStyles are the styles an inline button takes: the three of F-066 and the undocumented default (F-067). The
// fake also refuses an empty or null style, which was not checked against Telegram and which Muster never sends.
var buttonStyles = []string{"primary", "danger", "success", "default"}

// contentOf reads and checks the content of a call: a text that is not empty, HTML that parses, at most MaxTextLength
// after entities, and buttons whose style, when they have one, is one of buttonStyles (F-067) and whose callback_data
// has at most 64 bytes. The failure is the description to answer.
func contentOf(p params) (content, string) {
	c := content{text: p.string("text"), parseMode: p.string("parse_mode")}
	if raw, ok := p["reply_markup"]; ok && raw != nil {
		b, err := markupJSON(raw)
		if err != nil {
			return content{}, "Bad Request: can't parse reply keyboard markup JSON object"
		}
		c.markup = b
	}
	visible := c.text
	if strings.EqualFold(c.parseMode, "HTML") {
		v, err := parseHTML(c.text)
		if err != nil {
			return content{}, descriptionParse + err.Error()
		}
		visible = v
	}
	switch {
	case strings.TrimSpace(visible) == "":
		return content{}, DescriptionTextEmpty
	case len(utf16.Encode([]rune(visible))) > MaxTextLength:
		return content{}, DescriptionTooLong
	}
	if c.markup != nil {
		var kb struct {
			InlineKeyboard [][]struct {
				Text         string          `json:"text"`
				CallbackData string          `json:"callback_data"`
				Style        json.RawMessage `json:"style"`
			} `json:"inline_keyboard"`
		}
		if err := json.Unmarshal(c.markup, &kb); err != nil {
			return content{}, "Bad Request: can't parse reply keyboard markup JSON object"
		}
		for _, row := range kb.InlineKeyboard {
			for _, b := range row {
				var style string
				if b.Style != nil && (json.Unmarshal(b.Style, &style) != nil || !slices.Contains(buttonStyles, style)) {
					return content{}, DescriptionButtonStyle
				}
				if len(b.CallbackData) == 0 || len(b.CallbackData) > 64 {
					return content{}, DescriptionButtonData
				}
			}
		}
	}
	return c, ""
}

// markupJSON is reply_markup as compact JSON, given as an object or as its JSON text.
func markupJSON(v any) (json.RawMessage, error) {
	if s, ok := v.(string); ok {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			return nil, err
		}
		v = m
	}
	return json.Marshal(v)
}

// sentMessage is the answer of sendMessage and editMessageText.
type sentMessage struct {
	MessageID       int64           `json:"message_id"`
	Date            int64           `json:"date"`
	EditDate        int64           `json:"edit_date,omitempty"`
	Chat            Chat            `json:"chat"`
	Text            string          `json:"text"`
	ReplyMarkup     json.RawMessage `json:"reply_markup,omitempty"`
	MessageThreadID int64           `json:"message_thread_id,omitempty"`
}

// sendMessage sends a message to a chat within its budget, from the bot, with notifications for the accounts in it: a
// channel post notifies member and subscriber, a group message member, without sound with disable_notification
// (F-012). A reply to the automatic copy of a post, or within its comment Thread, is in that Thread (F-007); a reply to
// a message that is gone fails (F-008). A channel post gets its automatic copy in the discussion group (copies.go):
// without a copy delay, before the answer.
func (f *Fake) sendMessage(ctx context.Context, w http.ResponseWriter, token string, p params) {
	write, post := f.chats.send(token, p)
	if post != nil {
		f.copyLater(ctx, post)
	}
	write(w)
}

// send stores a message the bot of token sends and returns the answer to write and, for a channel post, the post; c.mu
// is taken.
func (c *chats) send(token string, p params) (func(http.ResponseWriter), *Message) {
	bot := botOf(token)
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.resolve(chatParam(p))
	if !ok {
		return failed(http.StatusBadRequest, DescriptionChatNotFound), nil
	}
	now := c.now()
	if wait := c.take(ch.ID, bot.ID, now); wait > 0 {
		return func(w http.ResponseWriter) { tooMany(w, wait) }, nil
	}
	if status, d := c.refusal(ch, bot.ID, false); status != 0 {
		return failed(status, d), nil
	}
	body, failure := contentOf(p)
	if failure != "" {
		return failed(http.StatusBadRequest, failure), nil
	}
	sender := senderOf(bot)
	m := &Message{Chat: ch.ID, Date: now.Unix(), From: &sender, Text: body.text, ParseMode: body.parseMode,
		ReplyMarkup: body.markup, DisableNotification: p.bool("disable_notification"), Edits: []Edit{}, token: token}
	if ch.Type == TypePrivate {
		m.Bot = bot.ID
	}
	if raw, ok := p["reply_parameters"]; ok && raw != nil {
		b, err := markupJSON(raw)
		if err != nil {
			return failed(http.StatusBadRequest, "Bad Request: can't parse reply parameters JSON object"), nil
		}
		var rp struct {
			MessageID int64 `json:"message_id"`
		}
		_ = json.Unmarshal(b, &rp)
		target := c.find(ch.ID, rp.MessageID)
		if target == nil {
			return failed(http.StatusBadRequest, DescriptionReplyNotFound), nil
		}
		m.ReplyParameters, m.replyTo, m.MessageThreadID = b, target.ID, threadOf(target)
	}
	if thread, ok, _ := p.int("message_thread_id"); ok {
		m.MessageThreadID = thread
	}
	c.next[ch.ID]++
	m.ID = c.next[ch.ID]
	c.messages[ch.ID] = append(c.messages[ch.ID], m)
	accounts := []string{AccountMember}
	if ch.Type == TypeChannel {
		accounts = append(accounts, AccountSubscriber)
	}
	for _, a := range accounts {
		c.notifications = append(c.notifications, Notification{Account: a, Chat: ch.ID, MessageID: m.ID,
			Sound: !m.DisableNotification})
	}
	answer := sentMessage{MessageID: m.ID, Date: m.Date, Chat: *ch, Text: body.text, ReplyMarkup: m.ReplyMarkup,
		MessageThreadID: m.MessageThreadID}
	write := func(w http.ResponseWriter) { writeOK(w, answer) }
	if ch.Type == TypeChannel {
		return write, m
	}
	return write, nil
}

// failed writes a Bot API failure.
func failed(status int, description string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { writeFailure(w, status, description) }
}

// threadOf is the comment Thread that a reply to m joins: the Thread of the automatic copy m, or the Thread m is in.
func threadOf(m *Message) int64 {
	if m.IsAutomaticForward {
		return m.ID
	}
	return m.MessageThreadID
}

// find is the message id of the chat; c.mu is held.
func (c *chats) find(chat, id int64) *Message {
	for _, m := range c.messages[chat] {
		if m.ID == id {
			return m
		}
	}
	return nil
}

// editMessageText edits a message within the chat's budget: the edit sets its keyboard, and one without reply_markup
// removes it (F-011); an edit that changes nothing fails with "message is not modified" (F-017). An edit notifies
// nobody (F-012). The edit of a channel post edits its automatic copy too, which sends an edited_message for the copy
// (F-006) to every bot that receives the copy. A channel admin allowed to edit messages edits any post; in a group or
// a private chat a bot edits only its own messages.
func (f *Fake) editMessageText(ctx context.Context, w http.ResponseWriter, token string, p params) {
	write, edited := f.chats.edit(token, p, f.receivers())
	if edited != nil {
		for _, t := range edited.tokens {
			f.send(ctx, t, "edited_message", edited.update)
		}
	}
	write(w)
}

// editedCopy is an update about a copy, or a comment under it, to deliver to the bots of tokens.
type editedCopy struct {
	tokens []string
	update map[string]any
}

// edit edits a message as the bot of token and returns the answer to write and the edited_message of its copy to
// deliver, if any; others are the tokens that receive updates; c.mu is taken.
func (c *chats) edit(token string, p params, others []string) (func(http.ResponseWriter), *editedCopy) {
	bot := botOf(token).ID
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.resolve(chatParam(p))
	if !ok {
		return failed(http.StatusBadRequest, DescriptionChatNotFound), nil
	}
	now := c.now()
	if wait := c.take(ch.ID, bot, now); wait > 0 {
		return func(w http.ResponseWriter) { tooMany(w, wait) }, nil
	}
	if status, d := c.refusal(ch, bot, true); status != 0 {
		return failed(status, d), nil
	}
	id, _, err := p.int("message_id")
	m := c.find(ch.ID, id)
	if err != nil || m == nil {
		return failed(http.StatusBadRequest, DescriptionEditNotFound), nil
	}
	if ch.Type != TypeChannel && (m.From == nil || m.From.ID != bot) {
		return failed(http.StatusBadRequest, DescriptionCantBeEdited), nil
	}
	body, failure := contentOf(p)
	if failure != "" {
		return failed(http.StatusBadRequest, failure), nil
	}
	if body.text == m.Text && body.parseMode == m.ParseMode && jsonEqual(body.markup, m.ReplyMarkup) {
		return failed(http.StatusBadRequest, DescriptionNotModified), nil
	}
	m.Text, m.ParseMode, m.ReplyMarkup = body.text, body.parseMode, body.markup
	m.Edits = append(m.Edits, Edit{By: bot, Date: now.Unix(), Text: body.text, ParseMode: body.parseMode,
		ReplyMarkup: body.markup})
	answer := sentMessage{MessageID: m.ID, Date: m.Date, EditDate: now.Unix(), Chat: *ch, Text: body.text,
		ReplyMarkup: m.ReplyMarkup, MessageThreadID: m.MessageThreadID}
	return func(w http.ResponseWriter) { writeOK(w, answer) }, c.editCopy(ch, m, now, others)
}

// jsonEqual reports whether two keyboards are the same, an empty one being the same as none.
func jsonEqual(a, b json.RawMessage) bool {
	norm := func(r json.RawMessage) string {
		var v struct {
			InlineKeyboard [][]map[string]any `json:"inline_keyboard"`
		}
		if len(r) == 0 || json.Unmarshal(r, &v) != nil || len(v.InlineKeyboard) == 0 {
			return ""
		}
		out, _ := json.Marshal(v)
		return string(out)
	}
	return norm(a) == norm(b)
}

// The tags of Telegram HTML.
var htmlTags = []string{"b", "strong", "i", "em", "u", "ins", "s", "strike", "del", "span", "tg-spoiler", "a",
	"tg-emoji", "code", "pre", "blockquote"}

// parseHTML checks text as Telegram HTML — known tags, closed in order, and the entities &lt; &gt; &amp; &quot; or
// numeric ones — and returns its visible text.
func parseHTML(text string) (string, error) {
	var out strings.Builder
	var open []string
	for i := 0; i < len(text); {
		switch text[i] {
		case '<':
			end := strings.IndexByte(text[i:], '>')
			if end < 0 {
				return "", errors.New("unclosed start tag at byte offset " + strconv.Itoa(i))
			}
			tag := text[i+1 : i+end]
			closing := strings.HasPrefix(tag, "/")
			name, _, _ := strings.Cut(strings.TrimPrefix(tag, "/"), " ")
			name = strings.ToLower(name)
			if !slices.Contains(htmlTags, name) {
				return "", errors.New("unsupported start tag \"" + name + "\" at byte offset " + strconv.Itoa(i))
			}
			if closing {
				if len(open) == 0 || open[len(open)-1] != name {
					return "", errors.New("unmatched end tag at byte offset " + strconv.Itoa(i) +
						", expected \"</" + last(open) + ">\", found \"</" + name + ">\"")
				}
				open = open[:len(open)-1]
			} else {
				open = append(open, name)
			}
			i += end + 1
		case '>':
			return "", errors.New("character '>' is reserved at byte offset " + strconv.Itoa(i))
		case '&':
			end := strings.IndexByte(text[i:], ';')
			if end < 0 {
				return "", errors.New("unsupported entity at byte offset " + strconv.Itoa(i))
			}
			r, ok := entity(text[i+1 : i+end])
			if !ok {
				return "", errors.New("unsupported entity at byte offset " + strconv.Itoa(i))
			}
			out.WriteRune(r)
			i += end + 1
		default:
			out.WriteByte(text[i])
			i++
		}
	}
	if len(open) > 0 {
		return "", errors.New("can't find end tag corresponding to start tag \"" + last(open) + "\"")
	}
	return out.String(), nil
}

func last(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[len(s)-1]
}

// entity is the character of a named or numeric HTML entity Telegram supports.
func entity(name string) (rune, bool) {
	switch name {
	case "lt":
		return '<', true
	case "gt":
		return '>', true
	case "amp":
		return '&', true
	case "quot":
		return '"', true
	}
	digits, ok := strings.CutPrefix(name, "#")
	if !ok {
		return 0, false
	}
	base := 10
	if hex, isHex := strings.CutPrefix(strings.ToLower(digits), "x"); isHex {
		digits, base = hex, 16
	}
	n, err := strconv.ParseInt(digits, base, 32)
	if err != nil || n <= 0 {
		return 0, false
	}
	return rune(n), true
}

// decodeControl reads the JSON body of a control request, answering 400 when it is not valid.
func decodeControl(w http.ResponseWriter, r *http.Request, v any) error {
	if err := fakeserver.DecodeJSON(w, r, v); err != nil {
		fakeserver.WriteError(w, http.StatusBadRequest, err.Error())
		return err
	}
	return nil
}

// putPerson sets the state of a private chat with one bot. Sending a real
// message through /_fake/private restores membership as usual.
func (f *Fake) putPerson(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
	if err != nil || id <= 0 {
		fakeserver.WriteError(w, http.StatusBadRequest, "expected a positive user id")
		return
	}
	var p struct {
		Bot     int64 `json:"bot"`
		Started *bool `json:"started"`
		Blocked bool  `json:"blocked"`
	}
	if decodeControl(w, r, &p) != nil {
		return
	}
	if p.Bot == 0 {
		p.Bot = BotID
	}
	if _, ok := botUser(p.Bot); !ok {
		fakeserver.WriteError(w, http.StatusBadRequest, "no such bot")
		return
	}
	status := StatusMember
	if p.Blocked {
		status = StatusKicked
	} else if p.Started != nil && !*p.Started {
		status = StatusRestricted
	}
	c := f.chats
	c.mu.Lock()
	if c.byID[id] == nil {
		c.byID[id] = &Chat{ID: id, Type: TypePrivate}
		c.members[id] = map[int64]Member{}
	}
	c.members[id][p.Bot] = Member{Status: status}
	c.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// remove checks the bot's current membership and the message in the same
// chat. A discussion copy requires permission to delete others' messages.
func (c *chats) remove(token string, p params) func(http.ResponseWriter) {
	bot := botOf(token).ID
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.resolve(chatParam(p))
	if !ok || ch.Type != TypeChannel && ch.Type != TypeSupergroup {
		return failed(http.StatusBadRequest, DescriptionChatNotFound)
	}
	member := c.member(ch.ID, bot)
	if member.Status != StatusCreator && (member.Status != StatusAdministrator || ch.Type == TypeChannel && !member.CanPostMessages) {
		return failed(http.StatusForbidden, DescriptionNeedAdmin)
	}
	id, _, err := p.int("message_id")
	m := c.find(ch.ID, id)
	if err != nil || m == nil {
		return failed(http.StatusBadRequest, "Bad Request: message to delete not found")
	}
	if m.token != token || c.now().Sub(time.Unix(m.Date, 0)) >= 48*time.Hour ||
		m.IsAutomaticForward && member.Status != StatusCreator && !member.CanDeleteMessages ||
		!m.IsAutomaticForward && (m.From == nil || m.From.ID != bot) {
		return failed(http.StatusBadRequest, "Bad Request: message can't be deleted")
	}
	c.messages[ch.ID] = slices.DeleteFunc(c.messages[ch.ID], func(post *Message) bool { return post == m })
	return func(w http.ResponseWriter) { writeOK(w, true) }
}
