// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package messagetests checks the actual target of an Editor test session.
package messagetests

import (
	"cmp"
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/connections"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/messageprofiles"
	profiledb "github.com/muster-io/muster/internal/messageprofiles/dbgen"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/messagetests/dbgen"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/slack"
	"github.com/muster-io/muster/internal/telegram"
)

var (
	ErrChanged     = errors.New("the confirmed message test target changed")
	ErrUnavailable = errors.New("the message test target is unavailable")
)

// Request identifies the authenticated credential as well as the editor.
type Request struct {
	Actor                                 audit.Actor
	Permissions                           []string
	Transport                             audit.Transport
	Address                               netip.Addr
	SessionID                             int64
	DestinationID, EditorID, Confirmation string
}

// Target is the warning the editor can show. No bot credential or internal
// identity is returned. The chat IDs are the ones used by the messenger.
type Target struct {
	DestinationID, DestinationName   string
	DestinationVersion               int64
	ConnectionID, Channel, TeamID    string
	ChatID, ChatName                 string
	DiscussionChatID, DiscussionName string
	IsTest                           bool
	Capabilities                     Capabilities
	Confirmation                     string
}

// Capabilities apply to a new message. A known address, current permissions
// and the age at the operation are still required for an edit or removal.
type Capabilities struct {
	Publish, Reply, EditRoot, EditReply           bool
	DeleteRoot, DeleteReply, DeleteDiscussionCopy bool
	EditMaxAgeSeconds, DeleteMaxAgeSeconds        *int64
}

// Service uses the same clocks, interactive path and clients as a Destination
// check. In development Allow restricts the route to local fakes.
type Service struct {
	OrgID       int64
	Pool        messages.Pool
	Business    clock.Clock
	Real        clock.Clock
	ReplicaID   func() string
	Keys        *keyring.Keyring
	Connections *connections.Service
	Interactive delivery.TestPath
	Audit       *audit.Writer
	Holds       telegram.ChatHolds
	Allow       func(connections.TestBinding) bool
}

// Require applies both to the API identity and the current database grants.
func Require(can func(string) bool) error {
	for _, permission := range []string{"destinations:test", "destinations:read", "templates:preview"} {
		if !can(permission) {
			return messageprofiles.Denied(permission)
		}
	}
	return nil
}

type binding struct {
	Destination dbgen.LockMessageTestDestinationRow
	Connection  connections.TestBinding
}

// load holds the same principal and credential locks as a Message profile
// change. No locks survive a wait for a limiter or a messenger request.
func (w *work) load(ctx context.Context, build bool, act func(pgx.Tx) error) error {
	s := w.s
	var b binding
	var client connections.TestClient
	err := w.transaction(ctx, func(tx pgx.Tx) error {
		if w.editor {
			if err := w.lock(ctx, tx); err != nil {
				return err
			}
		}
		r := w.r
		authorize := func() error {
			grants, err := profiledb.New(tx).ImpactPermissions(ctx, profiledb.ImpactPermissionsParams{
				OrgID: s.OrgID, ActorID: r.Actor.ID, ActorPublicID: r.Actor.PublicID, TokenID: r.Actor.TokenID,
				SessionID: r.SessionID, Now: s.Business.Now().UTC()})
			if err != nil {
				return err
			}
			return Require(func(p string) bool { return slices.Contains(grants, p) })
		}
		if err := authorize(); err != nil {
			return err
		}
		id, err := publicid.Parse(publicid.Destination, r.DestinationID)
		if err != nil {
			return destinations.ErrNotFound
		}
		q := dbgen.New(tx)
		d, err := q.LockMessageTestDestination(ctx, dbgen.LockMessageTestDestinationParams{OrgID: s.OrgID, PublicID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			if !build || r.Confirmation != "" || w.id != "" {
				return ErrChanged
			}
			return destinations.ErrNotFound
		}
		if err != nil {
			return err
		}
		if d.Type == destinations.TypeWebhook {
			return &destinations.FieldError{Pointer: "/destination_id", Code: destinations.CodeUnsupported,
				Detail: "An editor test requires a messenger Destination."}
		}
		cid, err := q.LockMessageTestConnection(ctx, dbgen.LockMessageTestConnectionParams{
			OrgID: s.OrgID, ConnectionID: d.ConnectionID.Int64, Channel: d.Type})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnavailable
		}
		if err != nil {
			return err
		}
		b.Destination = d
		b.Connection, client, err = s.Connections.MessageTestConnection(ctx, tx, cid, w.keyID, build)
		if w.claiming && startLockUnavailable(err) {
			return errStartContended
		}
		if err != nil || b.Connection.ID != d.ConnectionID.Int64 || b.Connection.Type != d.Type {
			return ErrUnavailable
		}
		// The first read locks the credential before the target. Its
		// expiry can pass during either wait. Read the business clock
		// again with all the permission and target rows already held.
		if err := authorize(); err != nil {
			return err
		}
		if build {
			w.b, w.client = b, client
		} else if b != w.b {
			return ErrChanged
		}
		if w.editor {
			if err := w.check(ctx, tx); err != nil {
				return err
			}
		}
		if act == nil {
			return nil
		}
		if err := act(tx); err != nil {
			return err
		}
		// Reads can write an outcome when they find an expired claim.
		// Recheck authorization after any such insert, just as we do
		// after recording acceptance, regardless of the operation state.
		if len(w.entries) > 0 {
			w.beforeCommit = func() error { return w.check(ctx, tx) }
		}
		if err := w.check(ctx, tx); err != nil {
			return err
		}
		if w.claimed {
			// Check both clocks again after even a brief wait in the
			// final permission or source query.
			if err := authorize(); err != nil {
				return err
			}
			if err := w.checkIdle(); err != nil {
				return err
			}
			if w.windowClosed() || !s.Real.Now().Before(w.op.ClaimUntil.Time) {
				return errStartContended
			}
		}
		return nil
	})
	if err != nil || w.claimed {
		return err
	}
	// Commit and audit publication can take time too. A committed
	// start must proceed to dispatch and record its own outcome.
	return w.checkIdle()
}

// Preview checks the local part of a previous proof before contacting any
// messenger. Each interactive read is guarded after its limiter wait. A final
// read rejects changes that committed during the last messenger request.
func (s *Service) Preview(ctx context.Context, r Request) (Target, error) {
	w := &work{s: s, r: r}
	return w.preview(ctx)
}

func (w *work) preview(ctx context.Context) (Target, error) {
	s, r := w.s, w.r
	keyID := s.Keys.ActiveKeyID()
	var previous string
	if r.Confirmation != "" {
		var rest string
		keyID, rest, _ = strings.Cut(r.Confirmation, ".")
		previous, _, _ = strings.Cut(rest, ".")
		if !s.Keys.Holds(keyID) || previous == "" {
			return Target{}, ErrChanged
		}
	}
	w.keyID = keyID
	if err := w.load(ctx, true, nil); err != nil {
		return Target{}, err
	}
	b, client := w.b, w.client
	keyID = w.keyID
	local, err := s.sign(keyID, struct {
		Organization, Session int64
		Actor                 audit.Actor
		Editor                string
		Binding               binding
	}{s.OrgID, r.SessionID, r.Actor, r.EditorID, b}, string(b.Connection.Bot))
	if err != nil {
		return Target{}, err
	}
	if previous != "" && !hmac.Equal([]byte(previous), []byte(local)) {
		return Target{}, ErrChanged
	}
	if s.Allow == nil || !s.Allow(b.Connection) {
		return Target{}, ErrUnavailable
	}
	guard := delivery.ProfileTest{Check: func(ctx context.Context) error {
		return w.load(ctx, false, nil)
	}}
	d := b.Destination
	ctx, _ = outbound.StartCheck(ctx, outbound.CheckDestination, d.ID)
	p := probe{path: guard.Guard(s.Interactive), connection: b.Connection.ID, d: d,
		target: Target{DestinationID: d.PublicID, DestinationName: d.Name, DestinationVersion: d.Version,
			ConnectionID: b.Connection.PublicID, Channel: d.Type, IsTest: d.IsTest}}
	if err := p.check(ctx, client); err != nil {
		return Target{}, err
	}
	if err := guard.Check(ctx); err != nil {
		return Target{}, err
	}
	p.target.ChatName = client.Mask(p.target.ChatName)
	p.target.DiscussionName = client.Mask(p.target.DiscussionName)
	remote, err := s.sign(keyID, struct {
		Local  string
		Bot    bot
		Target Target
	}{local, p.bot, p.target}, "")
	if err != nil {
		return Target{}, err
	}
	if w.editor {
		if err := w.verifyBinding(p); err != nil {
			return Target{}, err
		}
	}
	p.target.Confirmation = keyID + "." + local + "." + remote
	if r.Confirmation != "" && !hmac.Equal([]byte(r.Confirmation), []byte(p.target.Confirmation)) {
		return Target{}, ErrChanged
	}
	w.probe = p
	return p.target, nil
}

// The bot tag is kept out of JSON and fed only to the MAC. The two payloads
// have distinct schemas, and the second includes the first signature.
func (s *Service) sign(keyID string, value any, tag string) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	mac, err := s.Keys.SignWith(keyring.PurposeMessageTestTarget, keyID, append(data, tag...))
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(mac), nil
}

type bot struct {
	ID, UserID, AppID string
}

type probe struct {
	path       delivery.TestPath
	connection int64
	d          dbgen.LockMessageTestDestinationRow
	target     Target
	bot        bot
	info       bridge.Info
}

func (p *probe) read(ctx context.Context, f func(context.Context, outbound.Class) delivery.Outcome) error {
	out, err := p.path.Do(ctx, delivery.Subject{Connection: &p.connection},
		delivery.ReadOp(func(ctx context.Context, call delivery.Call) delivery.Outcome { return f(ctx, call.Class) }))
	if err != nil {
		return err
	}
	if out.Kind != delivery.OutcomeOK {
		return ErrUnavailable
	}
	return nil
}

func (p *probe) check(ctx context.Context, c connections.TestClient) error {
	switch p.d.Type {
	case destinations.TypeMattermost:
		return p.mattermost(ctx, c.Mattermost)
	case destinations.TypeSlack:
		return p.slack(ctx, c.Slack)
	case destinations.TypeTelegram:
		return p.telegram(ctx, c.Telegram)
	case destinations.TypeBridge:
		return p.bridge(ctx, c.Bridge)
	default:
		return ErrUnavailable
	}
}

func (p *probe) mattermost(ctx context.Context, c *mattermost.Client) error {
	id := p.d.MattermostChannelID.String
	var me mattermost.User
	if err := p.read(ctx, func(ctx context.Context, class outbound.Class) delivery.Outcome {
		var r mattermost.Result
		me, r = c.Me(ctx, class)
		return r.Outcome
	}); err != nil {
		return err
	}
	if !me.IsBot || me.ID == "" || me.DeleteAt != 0 || id == "" {
		return ErrUnavailable
	}
	if err := p.read(ctx, func(ctx context.Context, class outbound.Class) delivery.Outcome {
		return c.Member(ctx, class, id).Outcome
	}); err != nil {
		return err
	}
	var ch mattermost.Channel
	if err := p.read(ctx, func(ctx context.Context, class outbound.Class) delivery.Outcome {
		var r mattermost.Result
		ch, r = c.Channel(ctx, class, id)
		return r.Outcome
	}); err != nil {
		return err
	}
	if ch.ID != id || ch.TeamID != p.d.MattermostTeamID.String {
		return ErrChanged
	}
	if ch.TeamID == "" || ch.DeleteAt != 0 || ch.Type != mattermost.ChannelOpen && ch.Type != mattermost.ChannelPrivate {
		return ErrUnavailable
	}
	p.bot.ID = me.ID
	p.target.ChatID, p.target.TeamID, p.target.ChatName = ch.ID, ch.TeamID, cmp.Or(ch.DisplayName, ch.Name)
	p.target.Capabilities = ownMessages()
	// A Mattermost root deletion also removes replies. There is no
	// conditional delete that excludes a concurrent reply.
	p.target.Capabilities.DeleteRoot = false
	return nil
}

func (p *probe) slack(ctx context.Context, c *slack.Client) error {
	id := p.d.SlackChannelID.String
	var me slack.AuthTest
	var write bool
	if err := p.read(ctx, func(ctx context.Context, class outbound.Class) delivery.Outcome {
		var r slack.Result
		me, r = c.AuthTest(ctx, class)
		write = slices.Contains(r.Scopes, "chat:write")
		return r.Outcome()
	}); err != nil {
		return err
	}
	if !write || me.BotID == "" || me.UserID == "" || me.TeamID == "" || !slack.ValidChannelID(id) {
		return ErrUnavailable
	}
	var ch slack.Channel
	if err := p.read(ctx, func(ctx context.Context, class outbound.Class) delivery.Outcome {
		var r slack.Result
		ch, r = c.ConversationsInfo(ctx, class, id)
		return r.Outcome()
	}); err != nil {
		return err
	}
	if ch.ID != id {
		return ErrChanged
	}
	if !ch.IsMember || ch.IsArchived {
		return ErrUnavailable
	}
	p.bot = bot{ID: me.BotID, UserID: me.UserID, AppID: me.AppID}
	p.target.ChatID, p.target.TeamID, p.target.ChatName = ch.ID, me.TeamID, ch.Name
	p.target.Capabilities = ownMessages()
	return nil
}

// Mattermost and Slack permit operations on the bot's own messages subject
// to server policy. Neither check confers history access or a replay guarantee.
func ownMessages() Capabilities {
	return Capabilities{Publish: true, Reply: true, EditRoot: true, EditReply: true, DeleteRoot: true, DeleteReply: true}
}

func (p *probe) telegram(ctx context.Context, c *telegram.Client) error {
	var me telegram.User
	if err := p.read(ctx, func(ctx context.Context, class outbound.Class) delivery.Outcome {
		var r telegram.Result
		me, r = c.GetMe(ctx, class)
		return r.Outcome
	}); err != nil {
		return err
	}
	if !me.IsBot || me.ID <= 0 {
		return ErrUnavailable
	}
	p.bot.ID = strconv.FormatInt(me.ID, 10)
	var ch, discussion telegram.ChatInfo
	get := func(id string, chat *telegram.ChatInfo) error {
		return p.read(ctx, func(ctx context.Context, class outbound.Class) delivery.Outcome {
			var r telegram.Result
			*chat, r = c.GetChat(ctx, class, id)
			return r.Outcome
		})
	}
	if err := get(p.d.TelegramChannelID.String, &ch); err != nil {
		return err
	}
	if ch.Type != "channel" || ch.ID == 0 || ch.LinkedChatID == 0 || ch.ID == ch.LinkedChatID ||
		ch.ID != p.d.TelegramChannelChatID.Int64 || ch.LinkedChatID != p.d.TelegramDiscussionChatID.Int64 {
		return ErrChanged
	}
	p.target.ChatID, p.target.ChatName = strconv.FormatInt(ch.ID, 10), ch.Title
	p.target.DiscussionChatID = strconv.FormatInt(ch.LinkedChatID, 10)
	if err := get(p.target.DiscussionChatID, &discussion); err != nil {
		return err
	}
	if discussion.ID != ch.LinkedChatID || discussion.Type != "supergroup" || discussion.LinkedChatID != ch.ID {
		return ErrChanged
	}
	p.target.DiscussionName = discussion.Title
	var post, reply telegram.ChatMember
	member := func(id string, rights *telegram.ChatMember) error {
		return p.read(ctx, func(ctx context.Context, class outbound.Class) delivery.Outcome {
			var r telegram.Result
			*rights, r = c.GetChatMember(ctx, class, id, me.ID)
			return r.Outcome
		})
	}
	if err := member(p.target.ChatID, &post); err != nil {
		return err
	}
	creator := post.Status == telegram.StatusCreator
	if !creator && (post.Status != telegram.StatusAdministrator || !post.CanPostMessages) {
		return ErrUnavailable
	}
	if err := member(p.target.DiscussionChatID, &reply); err != nil {
		return err
	}
	if reply.Status != telegram.StatusCreator && reply.Status != telegram.StatusAdministrator {
		return ErrUnavailable
	}
	p.target.Capabilities = ownMessages()
	p.target.Capabilities.EditRoot = creator || post.CanEditMessages
	p.target.Capabilities.DeleteDiscussionCopy = reply.Status == telegram.StatusCreator || reply.CanDeleteMessages
	p.target.Capabilities.DeleteMaxAgeSeconds = new(int64(48 * time.Hour / time.Second))
	return nil
}

func (p *probe) bridge(ctx context.Context, c *bridge.Client) error {
	var info bridge.Info
	if err := p.read(ctx, func(ctx context.Context, class outbound.Class) delivery.Outcome {
		var r bridge.Result
		info, r = c.GetInfo(ctx, class)
		return r.Outcome()
	}); err != nil {
		return err
	}
	p.info = info
	id := p.d.BridgeChannelID.String
	if id == "" || !info.HasRole(bridge.RoleMessenger) {
		return ErrUnavailable
	}
	if err := p.read(ctx, func(ctx context.Context, class outbound.Class) delivery.Outcome {
		var r bridge.Result
		p.target.ChatName, r = c.CheckChannel(ctx, class, id)
		return r.Outcome()
	}); err != nil {
		return err
	}
	p.target.ChatID = id
	caps := Capabilities{Publish: true, Reply: true, EditRoot: true}
	if flag := info.Capabilities.EditThreadReplies; flag != nil {
		caps.EditReply = *flag
	}
	if age, err := info.Limits.EditMaxAgeSeconds.Get(); err == nil {
		caps.EditMaxAgeSeconds = new(int64(age) - int64(delivery.EditWindowMargin/time.Second))
	}
	if del := info.Capabilities.Delete; del != nil {
		caps.DeleteRoot, caps.DeleteReply = true, true
		if age, err := del.MaxAgeSeconds.Get(); err == nil {
			caps.DeleteMaxAgeSeconds = new(int64(age))
		}
	}
	p.target.Capabilities = caps
	return nil
}
