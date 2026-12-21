// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/accountlinks"
	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/leader"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/requestlog"
)

// PressMaxAge is telegram.press_max_age (C-14.FR-4): a press whose update arrives after the Connection received no
// updates for longer is dropped.
const PressMaxAge = time.Hour

// MaxAnswerLength is the longest text of an answer to a press, in characters (C-14.FR-5).
const MaxAnswerLength = 200

// Outage is when Muster was last known not to run, as the Leader recorded it: its alive mark, and the start and end
// of the latest downtime period; the zero time for none.
type Outage struct {
	AliveAt       time.Time
	DowntimeStart time.Time
	DowntimeEnd   time.Time
}

// Outages read the Outage; *connections.Service implements it.
type Outages interface {
	Outage(ctx context.Context) (Outage, error)
}

// quietSince is when the updates of a Connection were last received, for a replica that starts receiving them at
// start without having received one before, and whether Muster was not running just before start: then it is the
// start of that outage — a downtime that ended no earlier than leader.AbsenceNotice before start, which the Leader
// records when it takes over, or, before it recorded it, an alive mark older than that. Otherwise it is start: Muster
// was running and receiving.
func (o Outage) quietSince(start time.Time) (time.Time, bool) {
	since, out := start, false
	if !o.DowntimeEnd.IsZero() && !o.DowntimeEnd.Before(start.Add(-leader.AbsenceNotice)) &&
		o.DowntimeStart.Before(since) {
		since, out = o.DowntimeStart, true
	}
	if !o.AliveAt.IsZero() && o.AliveAt.Before(start.Add(-leader.AbsenceNotice)) && o.AliveAt.Before(since) {
		since, out = o.AliveAt, true
	}
	return since, out
}

// Bindings are delivery's read of what a press is bound to; *delivery.Service implements it.
type Bindings interface {
	DirectBinding(ctx context.Context, connectionID int64, publicID, chatID, messageID string) (delivery.Binding, error)
	TelegramPressBinding(ctx context.Context, connectionID int64, groupPublicID string, chatID, messageID int64) (
		delivery.Binding, error)
	TelegramReplyBinding(ctx context.Context, connectionID int64, groupPublicID string, chatID, messageID int64) (
		delivery.Binding, error)
}

// RunPresses record a press on the Test message of a step-by-step test on its run (C-42.FR-5) and say whether there
// was such a run; *destinations.TestPresses implements them.
type RunPresses interface {
	TestPress(ctx context.Context, p delivery.TestPress) (bool, error)
}

// Links map a Telegram account to its User; *accountlinks.Service implements it.
type Links interface {
	Lookup(ctx context.Context, identitySpace, externalID string) (accountlinks.User, error)
}

// Commands are the Commands a button runs; *groups.Service implements it.
type Commands interface {
	Acknowledge(ctx context.Context, c groups.Caller, publicID string) (groups.Result, error)
	Unacknowledge(ctx context.Context, c groups.Caller, publicID string) (groups.Result, error)
	Resolve(ctx context.Context, c groups.Caller, publicID string, note *string) (groups.Result, error)
	Snooze(ctx context.Context, c groups.Caller, publicID string, end groups.SnoozeEnd) (groups.Result, error)
	Unsnooze(ctx context.Context, c groups.Caller, publicID string) (groups.Result, error)
	AnswerReminder(ctx context.Context, c groups.Caller, publicID string) (groups.Result, error)
}

// Presses is the handler of button presses, the callback_query updates of the router (C-14.FR-4, FR-5).
type Presses struct {
	Bindings Bindings
	Links    Links
	Commands Commands
	// Roles are the Permissions of each Role, which the linked User presses with.
	Roles auth.Roles
	// Keys verify the signed button data: the Keyring.
	Keys buttons.Keys
	// Path answers the presses on the interactive path.
	Path Path
	// Business is the business clock, from which a Snooze lasts its duration.
	Business clock.Clock
	// PublicURL is MUSTER_PUBLIC_URL, the base of the profile link.
	PublicURL string
	// Runs record a press on the Test message of a step-by-step test on its run (C-42.FR-5); nil records none.
	Runs RunPresses
	Log  *logging.Logger
}

// The outcomes of a press, as telegram_press logs them, besides the outcomes of a Command that ran.
const (
	outcomeRefused     = "refused"
	outcomeForbidden   = "forbidden"
	outcomeNotLinked   = "not_linked"
	outcomeDisabled    = "disabled"
	outcomeOtherUser   = "other_user"
	outcomeNotVerified = "not_verified"
	outcomeExpired     = "expired"
	outcomeFailed      = "failed"
	// outcomeTest is a press of a test message, answered that nothing changed (C-16.FR-3).
	outcomeTest = "test"
)

// errUnverifiable is a verified button that names no Command of its Route: a Snooze duration that no longer exists,
// or a Snooze preset of a Route that no longer has Snooze durations.
var errUnverifiable = errors.New("the button names no command of its route")

// snoozePresets are the Snooze presets by the argument of their buttons (C-10.FR-18).
var snoozePresets = map[int]groups.SnoozePreset{
	buttons.ArgumentTomorrow:  groups.PresetTomorrow,
	buttons.ArgumentWeekStart: groups.PresetWeekStart,
}

// pressed is what a press led to, as telegram_press logs it.
type pressed struct {
	group, command, outcome, direct string
	err                             error
	private                         bool
	secrets                         []logging.Secret
}

// Handle handles one callback_query of the Connection c (C-14.FR-4, FR-5). A press whose update arrived after the
// Connection received no updates for longer than PressMaxAge is dropped unanswered and logged telegram_press_dropped.
// Otherwise the button data — at most 64 bytes: the compact action id, the key id and the signature — is verified
// with any key of the Keyring and must name the Alert Group whose Root message is the channel post pressed, in the
// channel of a Telegram Destination of the Connection, or whose Reminder is the message pressed in its discussion
// group, or a direct message delivered by the same Connection in the same private chat. Any other press is answered "This button could not be verified; nothing was changed." A press on a Reminder
// whose key left the Keyring is answered "This button has expired; use the buttons on the Alert Group's message"
// (C-17.FR-6). The Telegram account from.id is mapped to its User through its Account link in the one
// identity space of Telegram; the Command runs as that User through the dispatcher with the Transport telegram, and
// the press is answered with answerCallbackQuery — "Done: {command}" ("Done: Still on it" for a Reminder's answer),
// the refusal, or for an account without a link
// the link to the profile — cut to MaxAnswerLength characters, in the language of the Route. The Root message is
// edited through delivery, never here, and only after the answer: the handler runs under the Connection's update
// lock, which the delivery worker tries before an edit, rescheduling the edit while it is held. The update is
// confirmed whatever the press led to, so that a press never runs twice; only a cancelled context leaves it
// unconfirmed. A press of a test message, whose verified data name the Destination under test, changes nothing and is
// answered "This is a test message; nothing was changed" (C-16.FR-3); a press on the Test message of a step-by-step
// test going on is also recorded on its run, found by the chat and the id of the message pressed (C-42.FR-5).
func (p *Presses) Handle(ctx context.Context, c Conn, u Update) error {
	q := u.CallbackQuery
	if q == nil || q.ID == "" {
		p.Log.Log(ctx, logging.TelegramPress, logging.F("connection", c.PublicID), logging.F("group", ""),
			logging.F("command", ""), logging.F("outcome", outcomeNotVerified), logging.F("direct_message", ""))
		return nil
	}
	if u.Gap > PressMaxAge {
		p.Log.Log(ctx, logging.TelegramPressDropped, logging.F("connection", c.PublicID),
			logging.F("gap_seconds", int64(u.Gap/time.Second)))
		return nil
	}
	r := p.handle(ctx, c, u)
	fields := []logging.Field{logging.F("connection", c.PublicID), logging.F("group", r.group),
		logging.F("command", r.command), logging.F("outcome", r.outcome), logging.F("direct_message", r.direct)}
	if r.err != nil {
		detail := "could not handle a direct message press"
		if !r.private {
			detail = r.err.Error()
		}
		fields = append(fields, logging.F("error", detail))
	}
	p.Log.Log(ctx, logging.TelegramPress, fields...)
	return ctx.Err()
}

// handle verifies, binds and runs one press and answers it.
func (p *Presses) handle(ctx context.Context, c Conn, u Update) pressed {
	q := u.CallbackQuery
	// A repeated field can remove the message or change its chat type.
	// Classify the press for logging independently of its verification.
	private, secrets := requestlog.TelegramPressSecrets(u.Raw)
	a, err := buttons.Verify(p.Keys, q.Data, "")
	r := pressed{private: private || a.Subject == buttons.SubjectDirect || q.Message != nil && q.Message.Chat.Type == "private",
		secrets: secrets}
	if len(q.Data) <= buttons.MaxLen && err == nil && a.Subject == buttons.SubjectTest {
		r.command, r.outcome, r.err = a.Command, outcomeTest, p.recordTest(ctx, c, q, a)
		p.answer(ctx, c, q, &r, messages.T(messages.LanguageEnglish, "press.test", nil))
		return r
	}
	if len(q.Data) <= buttons.MaxLen && errors.Is(err, buttons.ErrExpired) && a.Subject == buttons.SubjectReply &&
		q.Message != nil {
		return p.expired(ctx, c, q, a, r)
	}
	if len(q.Data) > buttons.MaxLen || err != nil || q.Message == nil ||
		(a.Subject != buttons.SubjectRoot && a.Subject != buttons.SubjectReply && a.Subject != buttons.SubjectDirect) {
		return p.notVerified(ctx, c, q, r)
	}
	r.group, r.command = a.PublicID, a.Command
	var b delivery.Binding
	switch a.Subject {
	case buttons.SubjectDirect:
		r.group, r.direct = "", a.PublicID
		if q.Message.Chat.Type != "private" || q.Message.Chat.ID <= 0 || q.Message.MessageID <= 0 || q.From.ID <= 0 || q.From.IsBot || !onSubject(a) {
			return p.notVerified(ctx, c, q, r)
		}
		b, err = p.Bindings.DirectBinding(ctx, c.ID, a.PublicID, strconv.FormatInt(q.Message.Chat.ID, 10), strconv.FormatInt(q.Message.MessageID, 10))
		if err == nil {
			if b.Direct == nil {
				return p.notVerified(ctx, c, q, r)
			}
			a.PublicID, r.group = b.Direct.GroupPublicID, b.Direct.GroupPublicID
		}
	case buttons.SubjectReply:
		b, err = p.Bindings.TelegramReplyBinding(ctx, c.ID, a.PublicID, q.Message.Chat.ID, q.Message.MessageID)
	default:
		b, err = p.Bindings.TelegramPressBinding(ctx, c.ID, a.PublicID, q.Message.Chat.ID, q.Message.MessageID)
	}
	if errors.Is(err, delivery.ErrNotBound) {
		return p.notVerified(ctx, c, q, r)
	}
	if err != nil {
		r.outcome, r.err = outcomeFailed, err
		p.answer(ctx, c, q, &r, messages.T(messages.LanguageEnglish, "press.failed", nil))
		return r
	}
	p.answer(ctx, c, q, &r, p.run(ctx, q, a, b, &r))
	return r
}

// recordTest records the press q on a test message, whose verified data a name the Destination, on the step-by-step
// test whose Test message it is, if one is going on (C-42.FR-5): by the chat and the id of the message pressed, the
// channel post or a Thread reply in the discussion group, and the account by its Telegram username, else its first
// name, when it has no Account link. The error is what failed to record it, which the answer does not wait for.
func (p *Presses) recordTest(ctx context.Context, c Conn, q *CallbackQuery, a buttons.Action) error {
	if p.Runs == nil || q.Message == nil {
		return nil
	}
	_, err := p.Runs.TestPress(ctx, delivery.TestPress{ConnectionID: c.ID, Destination: a.PublicID,
		Message: strconv.FormatInt(q.Message.MessageID, 10), Chat: strconv.FormatInt(q.Message.Chat.ID, 10),
		Action: a.Command, IdentitySpace: accountlinks.SpaceTelegram, ExternalID: strconv.FormatInt(q.From.ID, 10),
		Name: cmp.Or(q.From.Username, q.From.FirstName)})
	return err
}

// run maps the account that pressed to its User, runs the Command as that User and returns the answer's text.
func (p *Presses) run(ctx context.Context, q *CallbackQuery, a buttons.Action, b delivery.Binding, r *pressed) string {
	u, err := p.Links.Lookup(ctx, accountlinks.SpaceTelegram, strconv.FormatInt(q.From.ID, 10))
	switch {
	case errors.Is(err, accountlinks.ErrNotLinked):
		r.outcome = outcomeNotLinked
		return messages.T(b.Language, "press.telegramNotLinked",
			messages.Args{"link": strings.TrimSuffix(p.PublicURL, "/") + "/profile"})
	case err != nil:
		r.outcome, r.err = outcomeFailed, err
		return messages.T(b.Language, "press.failed", nil)
	case b.Direct != nil && u.ID != b.Direct.UserID:
		r.outcome = outcomeOtherUser
		return messages.T(b.Language, "press.otherUser", nil)
	case u.Status == accountlinks.StatusDisabled:
		r.outcome = outcomeDisabled
		return messages.T(b.Language, "press.disabled", nil)
	}
	caller := groups.Caller{Actor: audit.User(u.ID, u.PublicID), Transport: audit.TransportTelegram,
		Permissions: p.Roles.Permissions(u.Role)}
	if b.Direct != nil {
		if b.Direct.LinkID == 0 || q.From.ID != q.Message.Chat.ID {
			r.outcome = outcomeNotVerified
			return messages.T(b.Language, "press.notVerified", nil)
		}
		caller.NoTakeover = true
		caller.CheckPress = b.CheckDirect(accountlinks.SpaceTelegram, strconv.FormatInt(q.From.ID, 10), u.ID, p.Roles, a.Argument)
	}
	res, err := p.dispatch(ctx, caller, a, b)
	var forbidden *groups.ForbiddenError
	var refused *groups.RefusedError
	switch {
	case err == nil:
		r.outcome = string(res.Outcome)
		return delivery.DoneText(b.Language, a.Command, res)
	case errors.Is(err, delivery.ErrDirectDisabled):
		r.outcome = outcomeDisabled
		return messages.T(b.Language, "press.disabled", nil)
	case errors.Is(err, errUnverifiable), errors.Is(err, delivery.ErrNotBound):
		r.outcome = outcomeNotVerified
		return messages.T(b.Language, "press.notVerified", nil)
	case errors.As(err, &forbidden):
		r.outcome = outcomeForbidden
		return messages.T(b.Language, "press.forbidden", nil)
	case errors.As(err, &refused):
		r.outcome = outcomeRefused
		return delivery.RefusalText(b.Language, refused)
	}
	r.outcome, r.err = outcomeFailed, err
	return messages.T(b.Language, "press.failed", nil)
}

// dispatch runs the Command of the button a as c; a Snooze lasts the duration of the Route at the button's index, or
// ends at its Snooze preset in the time zone of the User c acts as, else the Organization's, while the Route has
// Snooze durations (C-10.FR-18). A Reminder carries only "Still on it" and Unacknowledge, and only a Reminder carries
// "Still on it".
func (p *Presses) dispatch(ctx context.Context, c groups.Caller, a buttons.Action, b delivery.Binding) (
	groups.Result, error) {
	if !onSubject(a) {
		return groups.Result{}, errUnverifiable
	}
	switch a.Command {
	case buttons.CommandStillOnIt:
		return p.Commands.AnswerReminder(ctx, c, a.PublicID)
	case buttons.CommandAcknowledge:
		return p.Commands.Acknowledge(ctx, c, a.PublicID)
	case buttons.CommandUnacknowledge:
		return p.Commands.Unacknowledge(ctx, c, a.PublicID)
	case buttons.CommandResolve:
		return p.Commands.Resolve(ctx, c, a.PublicID, nil)
	case buttons.CommandUnsnooze:
		return p.Commands.Unsnooze(ctx, c, a.PublicID)
	case buttons.CommandSnooze:
		if preset, ok := snoozePresets[a.Argument]; ok && len(b.SnoozeSeconds) > 0 {
			return p.Commands.Snooze(ctx, c, a.PublicID, groups.SnoozeEnd{Preset: preset})
		}
		if a.Argument >= len(b.SnoozeSeconds) {
			return groups.Result{}, errUnverifiable
		}
		until := p.Business.Now().Add(time.Duration(b.SnoozeSeconds[a.Argument]) * time.Second)
		return p.Commands.Snooze(ctx, c, a.PublicID, groups.SnoozeEnd{Until: &until})
	}
	return groups.Result{}, errUnverifiable
}

// onSubject is whether the Command of a is one its subject carries: "Still on it" and Unacknowledge on a Reminder,
// any other on a Root message.
func onSubject(a buttons.Action) bool {
	if a.Subject == buttons.SubjectDirect {
		return a.Command == buttons.CommandAcknowledge && a.Argument == 0 || a.Command == buttons.CommandSnooze && a.Argument >= 0 && a.Argument < buttons.MaxSnoozeDurations
	}
	if a.Subject == buttons.SubjectReply {
		return a.Command == buttons.CommandStillOnIt || a.Command == buttons.CommandUnacknowledge
	}
	return a.Command != buttons.CommandStillOnIt
}

// expired answers a press on a Reminder whose data name a key that is no longer in the Keyring (C-17.FR-6): it changes
// nothing and, when the message pressed is a sent Reminder of the Alert Group the data name in the discussion group of
// a Telegram Destination of the Connection, is answered that the button has expired; otherwise it is not verified. The
// data are not verified, so neither their Alert Group nor their Command is logged.
func (p *Presses) expired(ctx context.Context, c Conn, q *CallbackQuery, a buttons.Action, r pressed) pressed {
	b, err := p.Bindings.TelegramReplyBinding(ctx, c.ID, a.PublicID, q.Message.Chat.ID, q.Message.MessageID)
	if errors.Is(err, delivery.ErrNotBound) {
		return p.notVerified(ctx, c, q, r)
	}
	if err != nil {
		r.outcome, r.err = outcomeFailed, err
		p.answer(ctx, c, q, &r, messages.T(messages.LanguageEnglish, "press.failed", nil))
		return r
	}
	r.outcome = outcomeExpired
	p.answer(ctx, c, q, &r, messages.T(b.Language, "press.expired", nil))
	return r
}

// notVerified answers a press whose data or binding does not hold: it changes nothing.
func (p *Presses) notVerified(ctx context.Context, c Conn, q *CallbackQuery, r pressed) pressed {
	r.outcome = outcomeNotVerified
	p.answer(ctx, c, q, &r, messages.T(messages.LanguageEnglish, "press.notVerified", nil))
	return r
}

// answer answers the press q with text, cut to MaxAnswerLength characters, through the interactive path, limited by
// the Connection's limiter only: an answer posts nothing to the channel, so it spends no token of the Destination's
// (C-14.FR-5, D295), and a RetryAfter it gets holds the Connection. An answer that failed, Telegram's refusal of a
// late one included, is r's error.
func (p *Presses) answer(ctx context.Context, c Conn, q *CallbackQuery, r *pressed, text string) {
	if r.private {
		r.secrets = append(r.secrets, logging.Secret(q.ID), logging.Secret(q.Data))
		if q.From.ID != 0 {
			r.secrets = append(r.secrets, logging.Secret(strconv.FormatInt(q.From.ID, 10)))
		}
		if q.Message != nil && q.Message.Chat.ID != 0 {
			r.secrets = append(r.secrets, logging.Secret(strconv.FormatInt(q.Message.Chat.ID, 10)))
		}
		ctx = outbound.WithSecrets(ctx, r.secrets...)
	}
	text = cut(text, MaxAnswerLength)
	id := c.ID
	out, err := p.Path.Do(ctx, delivery.Subject{Connection: &id}, delivery.AnswerOp(
		func(ctx context.Context, call delivery.Call) delivery.Outcome {
			o := c.Client.answerCallbackQuery(ctx, call.Class, q.ID, text).Outcome
			if r.private && o.Error != "" {
				o.Error = "could not answer a direct message press"
			}
			if o.Kind == delivery.OutcomeRetryAfter {
				o.Scope = delivery.ScopeConnection
			}
			return o
		}))
	switch {
	case err != nil:
		r.err = errors.Join(r.err, errors.New("the press was not answered: "+err.Error()))
	case out.Kind != delivery.OutcomeOK:
		r.err = errors.Join(r.err, errors.New("the press was not answered: "+string(out.Error)))
	}
}

// cut is s cut to at most n characters.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
