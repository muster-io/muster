// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/accountlinks"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/messages"
)

// ErrNotBound is a button press whose post is not the Root message, or a Reminder, of the Alert Group in a Destination
// of the Connection.
var ErrNotBound = errors.New("the post is not a message of the alert group")

// TestPress is a press on a button of a Test message, or a Text command in the Thread of a Bridge's Test message, as
// the interactive path of a messenger hands it to the step-by-step tests (C-42.FR-5), which record it on the run whose
// message it names; it changes nothing else, and is answered as a press on the one-message test of C-16 is. A button
// of a Test message names its Destination in its signed data (buttons.SubjectTest); a Text command names none.
type TestPress struct {
	// ConnectionID is the Connection the press came through.
	ConnectionID int64
	// Destination is the public_id the signed data of the button name; empty for a Text command, whose run any
	// Destination of the Connection may have.
	Destination string
	// StartingRun is the run in the nonce of a first Mattermost post. It only identifies a transaction to
	// wait for. The Connection, Destination and message still have to match.
	StartingRun string
	// Message is the identifier of the message pressed, or of the message whose Thread the Text command is in, as its
	// messenger names it: a Mattermost post id, a Slack ts, a Telegram message id, a bridge's message id.
	Message string
	// Chat is, for Telegram, the chat of the message in decimal — the channel of a Root message, the discussion group
	// of a Thread reply — whose message ids are counted per chat; empty for the other messengers.
	Chat string
	// Action is the Command of the button or of the Text command.
	Action string
	// IdentitySpace and ExternalID are the account that pressed, which its Account link maps to a User.
	IdentitySpace string
	ExternalID    string
	// Name is the messenger's own name of the account, which names the press when the account has no Account link.
	Name string
}

// SnoozeOffer binds only Root buttons. Bridge Text commands take the
// durations and calendar independently of button visibility. A previous
// reader and a Page have no offer and keep their existing checks.
type SnoozeOffer struct {
	calendar  groups.SnoozeCalendar
	revisions map[int]uint64
	set       *buttons.Set
	legacy    bool
	confirmed *publishedSnooze
}

// The published payload is known only when the current message and
// its applied version, hash and button key all agree with the Desired state.
type publishedSnooze struct {
	KeyID    string            `json:"key_id"`
	Language string            `json:"language"`
	TimeZone string            `json:"time_zone"`
	Buttons  []messages.Button `json:"buttons"`
	Seconds  []int64           `json:"snooze_seconds"`
}

func rootSnooze(raw []byte, previous []int64) (*SnoozeOffer, []int64) {
	if raw == nil {
		return nil, previous
	}
	var pin struct {
		groups.SnoozeCalendar
		Seconds             []int64          `json:"seconds"`
		Revisions           map[int]uint64   `json:"revisions"`
		Legacy              bool             `json:"legacy"`
		Confirmed           *publishedSnooze `json:"confirmed"`
		Visible             bool             `json:"visible"`
		Buttons             json.RawMessage  `json:"buttons"`
		OrganizationButtons json.RawMessage  `json:"organization_buttons"`
	}
	// A missing or damaged active pin must never select the live Route.
	if json.Unmarshal(raw, &pin) != nil || pin.TimeZone == "" || pin.WorkdayStart == "" || pin.WeekStart == "" {
		return &SnoozeOffer{}, nil
	}
	offer := &SnoozeOffer{calendar: pin.SnoozeCalendar, revisions: pin.Revisions, legacy: pin.Legacy, confirmed: pin.Confirmed}
	if pin.Visible && len(pin.Buttons) != 0 && len(pin.OrganizationButtons) != 0 {
		offer.set = buttonSetOf(pin.Buttons, pin.OrganizationButtons)
	}
	return offer, pin.Seconds
}

// Accepts verifies both the signed meaning and the current button set.
// Mixed installations and direct messages retain their own bounds checks.
func (o *SnoozeOffer) Accepts(a buttons.Action, seconds []int64) bool {
	if o == nil {
		return a.Revision == 0
	}
	valid := a.Argument >= 0 && a.Argument < min(buttons.MaxSnoozeDurations, len(seconds)) || buttons.IsPreset(a.Argument) && len(seconds) > 0
	b := buttons.Button{Command: a.Command, Argument: a.Argument}
	if !valid || a.Subject != buttons.SubjectRoot || a.Command != buttons.CommandSnooze ||
		o.set == nil || a.Revision != o.revisions[a.Argument] || !o.set.Shows(b, seconds) {
		return false
	}
	// The old writer signed only an index. Its last edit can still be
	// waiting for a retry when the compatibility walk has finished.
	return !o.legacy || a.Revision != 0 || o.confirmed.matches(b, seconds, o.calendar)
}

func (p *publishedSnooze) matches(b buttons.Button, seconds []int64, calendar groups.SnoozeCalendar) bool {
	if p == nil || p.KeyID == "" || p.Language != messages.LanguageEnglish && p.Language != messages.LanguageRussian {
		return false
	}
	if buttons.IsPreset(b.Argument) {
		if p.TimeZone != calendar.TimeZone {
			return false
		}
	} else if p.Seconds != nil && (b.Argument >= len(p.Seconds) || p.Seconds[b.Argument] != seconds[b.Argument]) {
		// Slack and Bridge also store the durations for menus and commands.
		return false
	}
	label := messages.RootButtonLabel(p.Language, b, seconds, calendar.WorkdayStart, calendar.WeekStart)
	found := false
	for _, shown := range p.Buttons {
		if shown.Command == b.Command && shown.Argument == b.Argument {
			if found || shown.ActionID == "" || shown.KeyID != p.KeyID || shown.Label != label {
				return false
			}
			found = true
		}
	}
	return found
}

// Calendar supplies only the Organization fallback for a preset.
func (o *SnoozeOffer) Calendar() *groups.SnoozeCalendar {
	if o == nil {
		return nil
	}
	return &o.calendar
}

// Binding is what a button press on a Root message or a Reminder is bound to (C-13.FR-4): the Destination the message
// was delivered to, its channel, and the language and Snooze durations of the Alert Group's Route. RootMessageID is,
// for a press on a Reminder in Mattermost, the Root message it replies to, whose Thread the answers go to; empty for a
// press on a Root message and in Telegram.
type Binding struct {
	Destination   Destination
	ChannelID     string
	RootMessageID string
	Language      string
	SnoozeSeconds []int64
	Snooze        *SnoozeOffer
	// AlertGroup is the internal id of the bound delivery's Alert Group, for the Request log (C-23.FR-2); 0 where the
	// binding does not read it.
	AlertGroup int64
	// Direct names the recipient and Alert Group for a Page in a private chat.
	Direct *DirectPress
}

// DirectPress retains the exact original message, never just a chat or person.
type DirectPress struct {
	PublicID       string
	UserID, LinkID int64
	GroupPublicID  string
	message        dbgen.GetDirectBindingParams
}

// DirectBinding lets the messenger give a private refusal even after unlinking.
// Only the subsequent check under the dispatcher's locks can authorize a Command.
func (s *Service) DirectBinding(ctx context.Context, connection int64, publicID, chatID, messageID string) (Binding, error) {
	return s.directBinding(ctx, dbgen.GetDirectBindingParams{OrgID: s.orgID, ConnectionID: connection, PublicID: publicID, ChatID: chatID, MessageID: messageID})
}

// ErrDirectPending keeps the event unrecorded until the original bot's
// send has settled and the chat and message ids can be checked.
var ErrDirectPending = errors.New("the Bridge Page is awaiting settlement")

// BridgeDirectBinding binds by chat and message. A verified signedID also
// identifies a possible press while the send is still outstanding.
func (s *Service) BridgeDirectBinding(ctx context.Context, connection int64, chatID, messageID, signedID string) (Binding, error) {
	return s.directBinding(ctx, dbgen.GetDirectBindingParams{OrgID: s.orgID, ConnectionID: connection,
		BridgeChat: true, ChatID: chatID, MessageID: messageID, PublicID: signedID})
}

func (s *Service) directBinding(ctx context.Context, params dbgen.GetDirectBindingParams) (Binding, error) {
	r, err := s.store.q().GetDirectBinding(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return Binding{}, ErrNotBound
	}
	if err != nil {
		return Binding{}, fmt.Errorf("read the direct message: %w", err)
	}
	if r.Pending {
		return Binding{}, ErrDirectPending
	}
	if params.BridgeChat {
		params.PublicID = r.PublicID
	}
	return Binding{AlertGroup: r.AlertGroupID, Language: r.Language, SnoozeSeconds: r.SnoozeDurationsSeconds,
		Direct: &DirectPress{PublicID: params.PublicID, UserID: r.UserID, LinkID: r.AccountLinkID.Int64, GroupPublicID: r.GroupPublicID, message: params}}, nil
}

// ErrDirectDisabled is a User disabled since the messenger resolved the account.
var ErrDirectDisabled = errors.New("the recipient is disabled")

// CheckDirect verifies the current Account link, User, Connection and message
// in the dispatcher's transaction. The signed index must still name the
// duration that the original message offered, including after a Route change.
func (b Binding) CheckDirect(space, account string, userID int64, roles auth.Roles, index int) func(context.Context, groups.DBTX, *groups.Group, auth.Permission) error {
	return func(ctx context.Context, tx groups.DBTX, g *groups.Group, p auth.Permission) error {
		d := b.Direct
		if d == nil || d.LinkID == 0 || d.UserID != userID || b.AlertGroup != g.ID || d.GroupPublicID != g.PublicID {
			return ErrNotBound
		}
		m := d.message
		q := dbgen.New(tx)
		version, err := q.LockDirectRecipient(ctx, dbgen.LockDirectRecipientParams{
			OrgID: m.OrgID, ID: d.LinkID, UserID: userID, ConnectionID: m.ConnectionID, ExternalID: account,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotBound
		}
		if err != nil {
			return fmt.Errorf("lock the direct message recipient: %w", err)
		}
		r, err := q.LockDirectPress(ctx, dbgen.LockDirectPressParams{
			OrgID: m.OrgID, PublicID: m.PublicID, ConnectionID: m.ConnectionID, ChatID: m.ChatID, MessageID: m.MessageID,
			IdentitySpace: space, ExternalID: account, LinkID: d.LinkID, UserID: userID, AlertGroupID: g.ID, RouteID: g.RouteID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotBound
		}
		if err != nil {
			return fmt.Errorf("verify the direct message press: %w", err)
		}
		if r.Status != "active" {
			return ErrDirectDisabled
		}
		if !roles.Has(r.Role, p) {
			return &groups.ForbiddenError{Permission: p}
		}
		if p == groups.PermissionSnooze && (index < 0 || index >= len(b.SnoozeSeconds) ||
			index >= len(r.ButtonSeconds) || index >= len(r.SnoozeDurationsSeconds) ||
			b.SnoozeSeconds[index] != r.ButtonSeconds[index] || r.ButtonSeconds[index] != r.SnoozeDurationsSeconds[index]) {
			return ErrNotBound
		}
		// A press on an earlier message can still run the Command. Only a
		// known match can clear a mark, and a refused Command rolls that back.
		if !r.DirectLinkVersion.Valid || r.DirectLinkVersion.Int64 != version || !r.DirectBotVersion.Valid {
			return nil
		}
		// A native save can commit while LockDirectPress waits on the message.
		current, err := lockDirectSender(ctx, q, m.OrgID, m.ConnectionID, r.DirectBotVersion.Int64)
		if err != nil || !current {
			return err
		}
		return accountlinks.ClearUnreachable(ctx, tx, m.OrgID, d.LinkID)
	}
}

// PressBinding reads the binding of a press on the post postID of the Connection connectionID that names the Alert
// Group groupPublicID: the delivery of that Alert Group to a Mattermost Destination of the Connection, not deleted,
// whose Root message is postID; ErrNotBound when there is none.
func (s *Service) PressBinding(ctx context.Context, connectionID int64, groupPublicID, postID string) (Binding,
	error) {
	conn := pgtype.Int8{Int64: connectionID, Valid: true}
	r, err := s.store.q().GetPressBinding(ctx, dbgen.GetPressBindingParams{OrgID: s.orgID, ConnectionID: conn,
		GroupPublicID: groupPublicID, MessageID: postID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Binding{}, ErrNotBound
	}
	if err != nil {
		return Binding{}, fmt.Errorf("read the binding of a press on the alert group %s: %w", groupPublicID, err)
	}
	offer, seconds := rootSnooze(r.SnoozePin, r.SnoozeDurationsSeconds)
	return Binding{Destination: Destination{ID: r.DestinationID, PublicID: r.DestinationPublicID,
		Name: r.DestinationName, Type: TypeMattermost, Connection: &connectionID}, ChannelID: r.ChannelID,
		Language: r.Language, SnoozeSeconds: seconds, Snooze: offer, AlertGroup: r.AlertGroupID}, nil
}

// ReplyBinding reads the binding of a press on the post postID of the Connection connectionID that names the Alert
// Group groupPublicID in a Reminder's action id (C-13.FR-4): a sent Reminder of that Alert Group whose message id is
// postID, delivered to a Mattermost Destination of the Connection, not deleted; ErrNotBound when there is none.
func (s *Service) ReplyBinding(ctx context.Context, connectionID int64, groupPublicID, postID string) (Binding,
	error) {
	r, err := s.store.q().GetReplyPressBinding(ctx, dbgen.GetReplyPressBindingParams{OrgID: s.orgID,
		ConnectionID: pgtype.Int8{Int64: connectionID, Valid: true}, GroupPublicID: groupPublicID, MessageID: postID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Binding{}, ErrNotBound
	}
	if err != nil {
		return Binding{}, fmt.Errorf("read the binding of a press on a reminder of the alert group %s: %w",
			groupPublicID, err)
	}
	return Binding{Destination: Destination{ID: r.DestinationID, PublicID: r.DestinationPublicID,
		Name: r.DestinationName, Type: TypeMattermost, Connection: &connectionID}, ChannelID: r.ChannelID,
		RootMessageID: r.RootMessageID, Language: r.Language, SnoozeSeconds: r.SnoozeDurationsSeconds,
		AlertGroup: r.AlertGroupID}, nil
}

// TelegramReplyBinding reads the binding of a press on the message messageID of the chat chatID of the Telegram
// Connection connectionID that names the Alert Group groupPublicID in a Reminder's data (C-14.FR-4): a sent Reminder of
// that Alert Group whose message is messageID in the discussion group chatID of a Telegram Destination of the
// Connection, not deleted; ErrNotBound when there is none. Its ChannelID is the chat id in decimal.
func (s *Service) TelegramReplyBinding(ctx context.Context, connectionID int64, groupPublicID string, chatID,
	messageID int64) (Binding, error) {
	r, err := s.store.q().GetTelegramReplyPressBinding(ctx, dbgen.GetTelegramReplyPressBindingParams{OrgID: s.orgID,
		ConnectionID: pgtype.Int8{Int64: connectionID, Valid: true}, ChatID: chatID, GroupPublicID: groupPublicID,
		MessageID: strconv.FormatInt(messageID, 10)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Binding{}, ErrNotBound
	}
	if err != nil {
		return Binding{}, fmt.Errorf("read the binding of a press on a reminder of the alert group %s: %w",
			groupPublicID, err)
	}
	return Binding{Destination: Destination{ID: r.DestinationID, PublicID: r.DestinationPublicID,
		Name: r.DestinationName, Type: TypeTelegram, Connection: &connectionID},
		ChannelID: strconv.FormatInt(chatID, 10), Language: r.Language, SnoozeSeconds: r.SnoozeDurationsSeconds}, nil
}

// PostDestination reads the Mattermost Destination of the Connection connectionID, not deleted, whose channel is
// channelID and to which a delivery posted postID, and whether there is one: a press that cannot be verified is
// answered only on such a post.
func (s *Service) PostDestination(ctx context.Context, connectionID int64, postID, channelID string) (Destination,
	bool, error) {
	r, err := s.store.q().GetPostDestination(ctx, dbgen.GetPostDestinationParams{OrgID: s.orgID,
		ConnectionID: pgtype.Int8{Int64: connectionID, Valid: true}, ChannelID: channelID, MessageID: postID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Destination{}, false, nil
	}
	if err != nil {
		return Destination{}, false, fmt.Errorf("read the destination of a post of the connection %d: %w",
			connectionID, err)
	}
	return Destination{ID: r.ID, PublicID: r.PublicID, Name: r.Name, Type: TypeMattermost,
		Connection: &connectionID}, true, nil
}

// TelegramPressBinding reads the binding of a press on the message messageID of the chat chatID of the Telegram
// Connection connectionID that names the Alert Group groupPublicID (C-14.FR-4): the delivery of that Alert Group to a
// Telegram Destination of the Connection, not deleted, whose channel is chatID and whose Root message is the channel
// post messageID; ErrNotBound when there is none. Its ChannelID is the chat id in decimal.
func (s *Service) TelegramPressBinding(ctx context.Context, connectionID int64, groupPublicID string, chatID,
	messageID int64) (Binding, error) {
	r, err := s.store.q().GetTelegramPressBinding(ctx, dbgen.GetTelegramPressBindingParams{OrgID: s.orgID,
		ConnectionID: pgtype.Int8{Int64: connectionID, Valid: true}, ChatID: chatID, GroupPublicID: groupPublicID,
		MessageID: strconv.FormatInt(messageID, 10)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Binding{}, ErrNotBound
	}
	if err != nil {
		return Binding{}, fmt.Errorf("read the binding of a press on the alert group %s: %w", groupPublicID, err)
	}
	offer, seconds := rootSnooze(r.SnoozePin, r.SnoozeDurationsSeconds)
	return Binding{Destination: Destination{ID: r.DestinationID, PublicID: r.DestinationPublicID,
		Name: r.DestinationName, Type: TypeTelegram, Connection: &connectionID},
		ChannelID: strconv.FormatInt(chatID, 10), Language: r.Language, SnoozeSeconds: seconds, Snooze: offer}, nil
}

// TestDestination reads the Mattermost Destination publicID of the Connection connectionID, not deleted, whose channel
// is channelID, and whether there is one: the Destination whose test message a person pressed, which limits the
// private answer (C-16.FR-3).
func (s *Service) TestDestination(ctx context.Context, connectionID int64, publicID, channelID string) (Destination,
	bool, error) {
	r, err := s.store.q().GetTestDestination(ctx, dbgen.GetTestDestinationParams{OrgID: s.orgID,
		ConnectionID: pgtype.Int8{Int64: connectionID, Valid: true}, PublicID: publicID, ChannelID: channelID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Destination{}, false, nil
	}
	if err != nil {
		return Destination{}, false, fmt.Errorf("read the destination %s of the connection %d: %w", publicID,
			connectionID, err)
	}
	return Destination{ID: r.ID, PublicID: r.PublicID, Name: r.Name, Type: TypeMattermost,
		Connection: &connectionID}, true, nil
}

// bridgePressQueries are the reads of what an event about a message of a Bridge Connection is bound to, and the lock of
// the delivery whose Root message a message_deleted event names.
type bridgePressQueries interface {
	GetBridgeRootBinding(ctx context.Context, arg dbgen.GetBridgeRootBindingParams) (dbgen.GetBridgeRootBindingRow,
		error)
	GetBridgeSupersededBinding(ctx context.Context, arg dbgen.GetBridgeSupersededBindingParams) (
		dbgen.GetBridgeSupersededBindingRow, error)
	GetBridgeReminderBinding(ctx context.Context, arg dbgen.GetBridgeReminderBindingParams) (
		dbgen.GetBridgeReminderBindingRow, error)
	LockBridgeDeletedRoot(ctx context.Context, arg dbgen.LockBridgeDeletedRootParams) (dbgen.LockBridgeDeletedRootRow,
		error)
}

// BridgeBinding is what a press or a Thread message on a message of a Bridge Connection is bound to (C-22.FR-12,
// FR-14): the kind of the message — a Root message, buttons.SubjectRoot, or a sent Reminder, buttons.SubjectReply — the
// Alert Group, by public_id, its Route's language and Snooze durations, and organization.week_start, monday to sunday,
// which the Snooze presets of Text commands name. An older Root message that a republication past the bridge's edit
// window replaced (C-22.FR-9) is bound as the current one is: a press or a Text command there acts on the Alert Group
// as on the current one, and nothing ever edits it again, since the worker reconciles only the current Root message of
// a delivery.
type BridgeBinding struct {
	Kind          buttons.Subject
	GroupPublicID string
	Language      string
	SnoozeSeconds []int64
	Snooze        *SnoozeOffer
	WeekStart     string
}

// bridgeBound is the binding of a message of the kind kind from the columns its reads share.
func bridgeBound(kind buttons.Subject, r dbgen.GetBridgeRootBindingRow) BridgeBinding {
	offer, seconds := rootSnooze(r.SnoozePin, r.SnoozeDurationsSeconds)
	if offer != nil {
		r.WeekStart = offer.calendar.WeekStart
	}
	return BridgeBinding{Kind: kind, GroupPublicID: r.GroupPublicID, Language: r.Language,
		SnoozeSeconds: seconds, Snooze: offer, WeekStart: r.WeekStart}
}

// BridgePressBinding reads the binding of a press on the message messageID of the Bridge Connection connectionID
// (C-22.FR-12): the delivery of an Alert Group to a Bridge Destination of the Connection, not deleted, whose current
// Root message it is, else whose older Root message it is, else a sent Reminder of such a Destination whose message it
// is; ErrNotBound when there is none, as for a message Muster did not post through the Connection, a test message or a
// Storm summary.
func (s *Service) BridgePressBinding(ctx context.Context, connectionID int64, messageID string) (BridgeBinding,
	error) {
	b, err := s.bridgeRootBinding(ctx, connectionID, messageID, "a press")
	if !errors.Is(err, ErrNotBound) {
		return b, err
	}
	r, err := s.store.q().GetBridgeReminderBinding(ctx, dbgen.GetBridgeReminderBindingParams{OrgID: s.orgID,
		ConnectionID: pgtype.Int8{Int64: connectionID, Valid: true}, MessageID: messageID})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return BridgeBinding{}, ErrNotBound
	case err != nil:
		return BridgeBinding{}, fmt.Errorf("read the binding of a press on a reminder of the connection %d: %w",
			connectionID, err)
	}
	return bridgeBound(buttons.SubjectReply, dbgen.GetBridgeRootBindingRow(r)), nil
}

// BridgeThreadBinding reads the binding of a Thread message in the Thread of the message messageID of the Bridge
// Connection connectionID (C-22.FR-14): the delivery of an Alert Group to a Bridge Destination of the Connection, not
// deleted, whose current Root message it is, else whose older Root message it is; ErrNotBound when there is none, as
// for a Thread reply, a message Muster did not post through the Connection, a test message or a Storm summary.
func (s *Service) BridgeThreadBinding(ctx context.Context, connectionID int64, messageID string) (BridgeBinding,
	error) {
	return s.bridgeRootBinding(ctx, connectionID, messageID, "a thread message")
}

// bridgeRootBinding reads the binding of the current Root message messageID of the Bridge Connection connectionID,
// else of the older Root message messageID, for what — a press or a Thread message; ErrNotBound when there is none.
// The two are separate reads, each through its own index: one with an OR would scan the deliveries.
func (s *Service) bridgeRootBinding(ctx context.Context, connectionID int64, messageID, what string) (BridgeBinding,
	error) {
	conn := pgtype.Int8{Int64: connectionID, Valid: true}
	q := s.store.q()
	failed := func(which string, err error) (BridgeBinding, error) {
		return BridgeBinding{}, fmt.Errorf("read the binding of %s on %s of the connection %d: %w", what, which,
			connectionID, err)
	}
	r, err := q.GetBridgeRootBinding(ctx, dbgen.GetBridgeRootBindingParams{OrgID: s.orgID, ConnectionID: conn,
		MessageID: messageID})
	switch {
	case err == nil:
		return bridgeBound(buttons.SubjectRoot, r), nil
	case !errors.Is(err, pgx.ErrNoRows):
		return failed("a root message", err)
	}
	o, err := q.GetBridgeSupersededBinding(ctx, dbgen.GetBridgeSupersededBindingParams{OrgID: s.orgID,
		ConnectionID: conn, MessageID: messageID})
	switch {
	case err == nil:
		return bridgeBound(buttons.SubjectRoot, dbgen.GetBridgeRootBindingRow(o)), nil
	case !errors.Is(err, pgx.ErrNoRows):
		return failed("an older root message", err)
	}
	return BridgeBinding{}, ErrNotBound
}

// slackPressQueries are the reads of what a press on a message of a Slack Connection is bound to.
type slackPressQueries interface {
	GetSlackRootBinding(ctx context.Context, arg dbgen.GetSlackRootBindingParams) (dbgen.GetSlackRootBindingRow,
		error)
	GetSlackReminderBinding(ctx context.Context, arg dbgen.GetSlackReminderBindingParams) (
		dbgen.GetSlackReminderBindingRow, error)
	GetSlackTestDestination(ctx context.Context, arg dbgen.GetSlackTestDestinationParams) (
		dbgen.GetSlackTestDestinationRow, error)
}

// SlackBinding is what a press on a message of a Slack Connection is bound to (C-24.FR-10): the kind of the message —
// a Root message, buttons.SubjectRoot, or a sent Reminder, buttons.SubjectReply — the Alert Group, by public_id and by
// its internal id for the Request log, the Destination the message was delivered to, its Route's Snooze durations, and
// for a Reminder the ts of the Root message it replies to, whose Thread the answers go to. It has no language: a Slack
// press is answered in the profile language of the person who pressed (C-24.FR-11).
type SlackBinding struct {
	Kind          buttons.Subject
	GroupPublicID string
	AlertGroup    int64
	Destination   Destination
	SnoozeSeconds []int64
	Snooze        *SnoozeOffer
	RootTS        string
}

// SlackPressBinding reads the binding of a press on the message ts of the channel channelID of the Slack Connection
// connectionID (C-24.FR-10): the delivery of an Alert Group to a Slack Destination of the Connection, not deleted, on
// that channel, whose Root message it is, else a sent Reminder of such a Destination whose message it is; ErrNotBound
// when there is none, as for a message of another channel, a test message or a Storm summary. A ts names one message
// within its channel only, so both are read.
func (s *Service) SlackPressBinding(ctx context.Context, connectionID int64, channelID, ts string) (SlackBinding,
	error) {
	conn := pgtype.Int8{Int64: connectionID, Valid: true}
	q := s.store.q()
	dest := func(id int64, publicID, name string) Destination {
		return Destination{ID: id, PublicID: publicID, Name: name, Type: TypeSlack, Connection: &connectionID}
	}
	r, err := q.GetSlackRootBinding(ctx, dbgen.GetSlackRootBindingParams{OrgID: s.orgID, ConnectionID: conn,
		ChannelID: channelID, MessageID: ts})
	switch {
	case err == nil:
		offer, seconds := rootSnooze(r.SnoozePin, r.SnoozeDurationsSeconds)
		return SlackBinding{Kind: buttons.SubjectRoot, GroupPublicID: r.GroupPublicID, AlertGroup: r.AlertGroupID,
			Destination:   dest(r.DestinationID, r.DestinationPublicID, r.DestinationName),
			SnoozeSeconds: seconds, Snooze: offer}, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return SlackBinding{}, fmt.Errorf("read the binding of a press on a root message of the connection %d: %w",
			connectionID, err)
	}
	p, err := q.GetSlackReminderBinding(ctx, dbgen.GetSlackReminderBindingParams{OrgID: s.orgID, ConnectionID: conn,
		ChannelID: channelID, MessageID: ts})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return SlackBinding{}, ErrNotBound
	case err != nil:
		return SlackBinding{}, fmt.Errorf("read the binding of a press on a reminder of the connection %d: %w",
			connectionID, err)
	}
	return SlackBinding{Kind: buttons.SubjectReply, GroupPublicID: p.GroupPublicID, AlertGroup: p.AlertGroupID,
		Destination:   dest(p.DestinationID, p.DestinationPublicID, p.DestinationName),
		SnoozeSeconds: p.SnoozeDurationsSeconds, RootTS: p.RootMessageID}, nil
}

// SlackTestDestination reads the Slack Destination publicID of the Connection connectionID, not deleted, whose channel
// is channelID, and whether there is one: the Destination whose test message a person pressed (C-24.FR-13).
func (s *Service) SlackTestDestination(ctx context.Context, connectionID int64, publicID, channelID string) (
	Destination, bool, error) {
	r, err := s.store.q().GetSlackTestDestination(ctx, dbgen.GetSlackTestDestinationParams{OrgID: s.orgID,
		ConnectionID: pgtype.Int8{Int64: connectionID, Valid: true}, PublicID: publicID, ChannelID: channelID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Destination{}, false, nil
	}
	if err != nil {
		return Destination{}, false, fmt.Errorf("read the destination %s of the connection %d: %w", publicID,
			connectionID, err)
	}
	return Destination{ID: r.ID, PublicID: r.PublicID, Name: r.Name, Type: TypeSlack, Connection: &connectionID},
		true, nil
}

// DoneText is the answer, in lang, to a press or a Text command whose Command ran with the result res: with attached
// Alert Groups that followed it, "Acknowledged #1287 and 2 attached Alert Groups" (C-37.FR-11); otherwise "Done:
// {command}". The adapters answer it in the language they answer every press in.
func DoneText(lang, command string, res groups.Result) string {
	return messages.DoneFor(lang, command, res.Takeover, res.Group.Number, res.Attached)
}

// RefusalText is the answer, in lang, to a press or a Text command that the dispatcher refused with r: the text of
// alert_group_attached in lang — "#1288 follows #1287; act on #1287, or detach it first" (C-37.FR-9) — and the
// refusal's detail otherwise (C-10.FR-2).
func RefusalText(lang string, r *groups.RefusedError) string {
	if r.Code == groups.CodeOwnedByOther {
		if r.OwnerName == "" {
			return messages.T(lang, "gatewayAck.takenByOther", nil)
		}
		return messages.T(lang, "gatewayAck.takenBy", messages.Args{"name": r.OwnerName})
	}
	if r.Code == groups.CodeAlertGroupAttached && r.Related != nil && r.Number != 0 {
		return messages.T(lang, "refused.alertGroupAttached", messages.Args{
			"number": strconv.FormatInt(r.Number, 10), "main": strconv.FormatInt(r.Related.Number, 10)})
	}
	return r.Detail()
}
