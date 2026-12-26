// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package connections holds the Connections of C-13.FR-1, FR-6, C-14.FR-1, C-22.FR-1 and C-24.FR-1: a messenger server,
// bot or bridge that Destinations post through. A Mattermost Connection has a name, the server URL, a bot token
// (encrypted, write-only), a proxy and its limiter; a Telegram Connection has a name, a bot token, the Bot API base
// URL, a proxy, its limiter and its update mode, long polling or webhook; a Bridge Connection has a name, the bridge's
// base URL, a token, its event delivery mode, poll or push, a push secret in push mode, a proxy, its limiter and the
// last info its check read; a Slack Connection has a name, a bot token, the event mode, socket or http, an app-level
// token in socket mode and a Slack signing secret in http mode, a proxy and its limiter, and what its check learned.
// The package checks a Connection — the token of a Mattermost one, the steps with the dry probe of a Telegram one, the
// info of a Bridge, the tokens and scopes of a Slack one (slack.go) — lists the channels a Mattermost bot sees, and
// runs the Destination check of a Mattermost channel for the Destination write path, each on the interactive path
// (C-11.FR-2); it also checks a draft of a Connection before it is saved, storing nothing (C-13.FR-14, draft.go). It
// sets and deletes the webhook of a Telegram Connection when its update mode changes, and serves the Telegram
// Connections to the Leader's poller and to the webhook endpoint. A Connection used by a Destination that is not
// deleted cannot be deleted; deleting one wipes its secrets and abandons the final edits still pending for its deleted
// Destinations (C-11.FR-14). Every change is recorded in the Audit log and announced with the live hint connection.
package connections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/connections/dbgen"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/managedby"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/proxyconf"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/slack"
	"github.com/muster-io/muster/internal/telegram"
)

// The Connection types; TypeBridge is in bridge.go.
const (
	TypeMattermost = "mattermost"
	TypeTelegram   = "telegram"
)

// The Audit log actions and resource type, and the live hint, of Connections (C-03.FR-14).
const (
	ActionCreated      = "connection.created"
	ActionUpdated      = "connection.updated"
	ActionDeleted      = "connection.deleted"
	ResourceConnection = "connection"
	Hint               = "connection"
)

// CallbackPath is where Mattermost calls Muster for the button presses of a Connection, under MUSTER_INGEST_URL, with
// the Connection's public_id after it (C-13.FR-13).
const CallbackPath = mattermost.CallbackPath

// The default limiter of a Mattermost Connection (connection.mattermost.limiter): 5 requests per second, half of the
// 10 that Mattermost's rate limit allows per client address when an admin turns it on (F-030).
const (
	DefaultLimit      = 5
	DefaultPerSeconds = 1
)

// The default limiter of a Telegram Connection (connection.telegram.limiter): 15 messages per second (P-28).
const (
	TelegramDefaultLimit      = 15
	TelegramDefaultPerSeconds = 1
)

// The update modes of a Telegram Connection (C-14.FR-1); connection.telegram.update_mode is long polling.
const (
	ModeLongPolling = "long_polling"
	ModeWebhook     = "webhook"
)

// The secret fields of a Connection, as the Keyring binds them.
const (
	fieldBotToken      = "connections.bot_token"
	fieldProxyPassword = "connections.proxy_password"
	fieldWebhookSecret = "connections.telegram_webhook_secret"
)

// The steps of the Connection check.
const StepToken = "token"

const (
	// maxNameLength bounds the name of a Connection, in characters.
	maxNameLength = 200
	// uniqueViolation is the SQLSTATE of a unique index that refused a row, and nameIndex the index of the names of
	// the Connections that are not deleted.
	uniqueViolation = "23505"
	nameIndex       = "connections_name_key"
	// demoLock is the advisory lock of the demo start-up step.
	demoLock = 0x6d75737465720039
)

var (
	// ErrNotFound is a Connection that does not exist in the Organization or is deleted.
	ErrNotFound = errors.New("no such connection")
	// ErrNameTaken is a name another Connection that is not deleted has.
	ErrNameTaken = errors.New("another connection has this name")
	// ErrVersionMismatch is an If-Match that names another version of the Connection.
	ErrVersionMismatch = errors.New("the connection changed since it was read")
	// ErrInUse is the deletion of a Connection that a Destination that is not deleted uses (C-13.FR-6).
	ErrInUse = errors.New("destinations use the connection")
	// ErrTeamMentionsChanged is the deletion of a Connection that Teams kept giving a first Team mention while it ran,
	// deletionAttempts times: each attempt found a Team with a Team mention for the Connection that it had not locked.
	ErrTeamMentionsChanged = errors.New("teams kept adding team mentions for the connection while it was deleted")
	// ErrNotMattermost is a Mattermost operation, such as the channel list, on a Telegram, Bridge or Slack Connection.
	ErrNotMattermost = errors.New("the connection is not a mattermost connection")
	// errNotTelegram is a Telegram operation on a Mattermost Connection.
	errNotTelegram = errors.New("the connection is not a telegram connection")
	// errNotSlack is a Slack operation, such as the Slack channel list, on a Connection of another type.
	errNotSlack = errors.New("the connection is not a slack connection")
)

// MessengerError is a call to the messenger that failed for a reason other than its limiter, such as a channel list
// that the server refused: the messenger that refused it, Mattermost when it is empty, and its text, masked of secrets
// and untrusted.
type MessengerError struct {
	Messenger string
	Text      string
}

func (e *MessengerError) Error() string { return "the messenger refused the call: " + e.Text }

// FieldError is a field of a request that is not valid, at a JSON pointer of the request body, with a stable code of
// the validation-failed problem.
type FieldError struct {
	Pointer string
	Code    string
	Detail  string
}

func (e *FieldError) Error() string { return e.Pointer + ": " + e.Detail }

// The codes of FieldError.
const (
	CodeRequired      = "required"
	CodeInvalidFormat = "invalid_format"
	CodeTooLong       = "too_long"
	CodeTooShort      = "too_short"
	CodeUnsupported   = "unsupported"
	// CodeUnknownID is a connection_id of a draft that names no Connection of the draft's type.
	CodeUnknownID = "unknown_id"
	// CodeWebhookCallFailed is a save of a Telegram Connection whose setWebhook or deleteWebhook failed; nothing was
	// saved.
	CodeWebhookCallFailed = "webhook_call_failed"
)

// Limiter is a rate limit of Limit calls per PerSeconds.
type Limiter struct {
	Limit      int64 `json:"limit"`
	PerSeconds int64 `json:"per_seconds"`
}

// Connection is a Connection as the API reads it; its secrets show only their status. ServerURL is a Mattermost
// Connection's; BotAPIBaseURL and UpdateMode are a Telegram Connection's; Warnings are a Telegram or a Bridge
// Connection's; BridgeBaseURL, EventDelivery, PushSecret, BridgeInfo — the last info its check read, as the bridge sent
// it, nil before — and BridgeInfoReadAt are a Bridge Connection's; EventMode, AppToken, SlackSigningSecret, what its
// last passing check learned — SlackTeamID, SlackTeamName and SlackAppID, nil before — and SlackSocket — what the last
// hello of its Socket Mode connection counted, nil in http mode and before the first hello after a save — are a Slack
// Connection's. SlackUsergroupsRead and MattermostGroupsRead are what the last passing check of a Slack or a
// Mattermost Connection found of its groups, nil before one (C-25.FR-8).
type Connection struct {
	ID                 int64
	PublicID           string
	Type               string
	Name               string
	ServerURL          string
	BotAPIBaseURL      string
	UpdateMode         string
	Warnings           []string
	BridgeBaseURL      string
	EventDelivery      string
	PushSecret         keyring.SecretStatus
	BridgeInfo         json.RawMessage
	BridgeInfoReadAt   *time.Time
	EventMode          string
	AppToken           keyring.SecretStatus
	SlackSigningSecret keyring.SecretStatus
	SlackTeamID        *string
	SlackTeamName      *string
	SlackAppID         *string
	SlackSocket        *SlackSocket
	// SlackUsergroupsRead is whether the bot token of a Slack Connection has usergroups:read (C-24.FR-1 revised).
	SlackUsergroupsRead *bool
	// MattermostGroupsRead is whether the bot of a Mattermost Connection may read the groups (C-25.FR-8).
	MattermostGroupsRead *bool
	BotToken             keyring.SecretStatus
	BotUsername          *string
	BotUserID            *string
	Proxy                proxyconf.Config
	ProxyPassword        keyring.SecretStatus
	Limiter              Limiter
	DestinationCount     int64
	CreatedAt            time.Time
	// Version is the version of the configuration, which the Leader's sockets and pollers, the cached clients and the
	// version-guarded writes follow; ManagedByVersion counts the saves of the mark alone, which keep Version
	// (C-33.FR-11). The ETag names their sum, Tag.
	Version          int64
	ManagedByVersion int64
	// ManagedBy is the tool that keeps the Connection as code, nil for none (C-33.FR-11).
	ManagedBy *string
	// Gateway is the state of a Notification gateway (C-30.FR-8), nil for a Connection that is none: a Bridge
	// Connection whose stored info declares the role gateway, or that is Broken.
	Gateway *GatewayState
}

// Tag is the version that the ETag of the Connection names and that If-Match is compared with: Version plus
// ManagedByVersion. Every save moves one of them and neither goes back, so a save of the mark alone gives a new ETag
// without a new Version.
func (c Connection) Tag() int64 { return c.Version + c.ManagedByVersion }

// GatewayState is the state of a Notification gateway: Broken since BrokenSince with the masked Reason, which a probe
// through info checks again at NextProbeAt, all three nil while it is in order (C-30.FR-8).
type GatewayState struct {
	BrokenSince *time.Time
	Reason      *string
	NextProbeAt *time.Time
}

// Input is what createConnection and updateConnection write. An omitted bot token keeps the stored one on an update and
// is required on a creation. ServerURL is a Mattermost Connection's; BotAPIBaseURL and UpdateMode a Telegram one's;
// BridgeBaseURL, EventDelivery and PushSecret a Bridge Connection's, whose omitted push secret keeps the stored one;
// EventMode, AppToken and SlackSigningSecret a Slack Connection's, whose omitted secrets keep the stored ones.
type Input struct {
	Type               string
	Name               string
	ServerURL          string
	BotAPIBaseURL      string
	UpdateMode         string
	BridgeBaseURL      string
	EventDelivery      string
	PushSecret         keyring.SecretInput
	EventMode          string
	AppToken           keyring.SecretInput
	SlackSigningSecret keyring.SecretInput
	BotToken           keyring.SecretInput
	Proxy              proxyconf.Input
	Limiter            Limiter
	// ManagedBy is the mark of the tool that keeps the Connection as code (C-33.FR-11).
	ManagedBy managedby.Input
}

// ListFilter selects a page of Connections, of a type and of a role (bridge.RoleMessenger or bridge.RoleGateway) when
// set, in the order they were created, after the id After.
type ListFilter struct {
	Type  *string
	Role  *string
	After *int64
	Limit int
}

// Page is a page of Connections; Next, the id to continue after, is nil on the last page.
type Page struct {
	Connections []Connection
	Next        *int64
}

// Requester is who asks for a change and how: the actor and the Transport of the Audit log entry, and the client
// address.
type Requester struct {
	Actor     audit.Actor
	Transport audit.Transport
	Address   netip.Addr
}

// Queries are the queries of the package, with the insert of the Audit log and the live hint.
type Queries interface {
	ListConnections(ctx context.Context, arg dbgen.ListConnectionsParams) ([]dbgen.ListConnectionsRow, error)
	GetConnection(ctx context.Context, arg dbgen.GetConnectionParams) (dbgen.GetConnectionRow, error)
	LockConnection(ctx context.Context, arg dbgen.LockConnectionParams) (dbgen.LockConnectionRow, error)
	FindConnectionByName(ctx context.Context, arg dbgen.FindConnectionByNameParams) (int64, error)
	InsertConnection(ctx context.Context, arg dbgen.InsertConnectionParams) (int64, error)
	UpdateConnection(ctx context.Context, arg dbgen.UpdateConnectionParams) error
	SetConnectionMark(ctx context.Context, arg dbgen.SetConnectionMarkParams) error
	RenameConnection(ctx context.Context, arg dbgen.RenameConnectionParams) error
	SetBotIdentity(ctx context.Context, arg dbgen.SetBotIdentityParams) error
	SetGroupsRead(ctx context.Context, arg dbgen.SetGroupsReadParams) (int64, error)
	LockConnectionTeams(ctx context.Context, arg dbgen.LockConnectionTeamsParams) ([]int64, error)
	ListConnectionTeams(ctx context.Context, arg dbgen.ListConnectionTeamsParams) ([]int64, error)
	ListConnectionTeamMentions(ctx context.Context, arg dbgen.ListConnectionTeamMentionsParams) (
		[]dbgen.ListConnectionTeamMentionsRow, error)
	DeleteConnectionTeamMentions(ctx context.Context, arg dbgen.DeleteConnectionTeamMentionsParams) error
	BumpTeamVersions(ctx context.Context, arg dbgen.BumpTeamVersionsParams) error
	SetBridgeInfo(ctx context.Context, arg dbgen.SetBridgeInfoParams) (int64, error)
	SetSlackIdentity(ctx context.Context, arg dbgen.SetSlackIdentityParams) (int64, error)
	CountConnectionDestinations(ctx context.Context, arg dbgen.CountConnectionDestinationsParams) (int64, error)
	MarkConnectionDeleted(ctx context.Context, arg dbgen.MarkConnectionDeletedParams) error
	ListPollingConnections(ctx context.Context, orgID int64) ([]dbgen.ListPollingConnectionsRow, error)
	LockUpdates(ctx context.Context, arg dbgen.LockUpdatesParams) error
	GetUpdateOffset(ctx context.Context, arg dbgen.GetUpdateOffsetParams) (dbgen.GetUpdateOffsetRow, error)
	GetOutage(ctx context.Context) (dbgen.GetOutageRow, error)
	StoreUpdateOffset(ctx context.Context, arg dbgen.StoreUpdateOffsetParams) error
	LockDemo(ctx context.Context, key int64) error
	GetDestinationTarget(ctx context.Context, arg dbgen.GetDestinationTargetParams) (dbgen.GetDestinationTargetRow,
		error)
	GetTelegramDestinationTarget(ctx context.Context, arg dbgen.GetTelegramDestinationTargetParams) (
		dbgen.GetTelegramDestinationTargetRow, error)
	GetBridgeDestinationTarget(ctx context.Context, arg dbgen.GetBridgeDestinationTargetParams) (
		dbgen.GetBridgeDestinationTargetRow, error)
	GetSlackDestinationTarget(ctx context.Context, arg dbgen.GetSlackDestinationTargetParams) (
		dbgen.GetSlackDestinationTargetRow, error)
	bridgeEventQueries
	slackSocketQueries
	audit.Store
	Notify(ctx context.Context, h db.Hint) error
	// DB is the pool or transaction the queries run in, which the Abandon hook writes through.
	DB() dbgen.DBTX
}

// Store runs the queries alone or in one transaction.
type Store interface {
	Queries
	InTx(ctx context.Context, f func(Queries) error) error
}

// NewStore is the Store over the main pool.
func NewStore(pool *pgxpool.Pool) Store {
	return pgStore{pgQueries: newQueries(pool), pool: pool}
}

type pgQueries struct {
	*dbgen.Queries
	audit.Store
	exec dbgen.DBTX
}

func newQueries(d dbgen.DBTX) pgQueries {
	return pgQueries{Queries: dbgen.New(d), Store: audit.NewStore(d), exec: d}
}

func (q pgQueries) Notify(ctx context.Context, h db.Hint) error { return db.NotifyHint(ctx, q.exec, h) }

func (q pgQueries) DB() dbgen.DBTX { return q.exec }

type pgStore struct {
	pgQueries
	pool *pgxpool.Pool
}

func (s pgStore) InTx(ctx context.Context, f func(Queries) error) error {
	return db.Write(ctx, s.pool, func(tx pgx.Tx) error { return f(newQueries(tx)) })
}

// Interactive is the interactive path, declared by its consumer; *delivery.Interactive implements it.
type Interactive interface {
	Do(ctx context.Context, s delivery.Subject, op delivery.Op) (delivery.Outcome, error)
}

// Abandon is delivery's hook that the deletion of the Connection connectionID runs in its transaction tx: the final
// edits still pending for its deleted Destinations end as Not delivered. The returned function runs once tx committed.
type Abandon func(ctx context.Context, tx dbgen.DBTX, connectionID int64) (func(context.Context), error)

// Gateways are the hooks of internal/gateways for the Broken state of Notification gateways (C-30.FR-8): Checked ends
// it after a successful check of the Connection connectionID, in a transaction of its own; Renamed renames its open
// Internal alert, and Deleted ends it and resolves the alert, in the transaction tx of the change, which locked the
// Connection's row. A nil hook does nothing.
type Gateways struct {
	Checked func(ctx context.Context, connectionID int64) error
	Renamed func(ctx context.Context, tx dbgen.DBTX, publicID, name string) error
	Deleted func(ctx context.Context, tx dbgen.DBTX, connectionID int64) error
}

// Config is what a Service needs.
type Config struct {
	OrgID   int64
	Store   Store
	Keyring *keyring.Keyring
	Audit   *audit.Writer
	// Clocks: the business clock dates the rows, the real clock measures the latency of a check.
	Clocks clock.Clocks
	// Network is what the Mattermost, Telegram, Bridge and Slack clients need: the outbound address policy, the logger
	// and a resolver.
	Network mattermost.Network
	// SlackRoute is, under muster dev, where a Slack Connection's requests go instead of Slack by its bot token: the
	// fake Slack server for its published tokens; nil sends every request to Slack.
	SlackRoute slack.Route
	// TelegramRoute, MattermostRoute and BridgeRoute are, under muster dev, where a Connection's requests go instead of
	// its address, by that address and its token: the fake servers for realistic addresses with their published
	// tokens; nil sends every request to the Connection's address.
	TelegramRoute   telegram.Route
	MattermostRoute mattermost.Route
	BridgeRoute     bridge.Route
	// Interactive is the interactive path, which the checks and the channel list take their limiter tokens from.
	Interactive Interactive
	// IngestURL is MUSTER_INGEST_URL, the base of the callback address and of the webhook of a Telegram Connection.
	IngestURL *url.URL
	Abandon   Abandon
	// Gateways keep the Broken state of the Bridge Connections that are Notification gateways.
	Gateways Gateways
	Log      *logging.Logger
}

// Service holds the Connections of the Organization, and the clients the adapter posts through, built once per
// version of their Connection, and the info of the Bridge Connections.
type Service struct {
	cfg  Config
	info *bridge.InfoCache

	mu            sync.Mutex
	clients       map[int64]cachedClient
	tgClients     map[int64]cachedTelegram
	bridgeClients map[int64]cachedBridge
	slackClients  map[int64]cachedSlack

	// groupPeopleBudget replaces telegram.GroupPeopleBudget when set, which only tests do.
	groupPeopleBudget time.Duration
}

// cachedClient is the client of a version of a Connection.
type cachedClient struct {
	version int64
	client  *mattermost.Client
}

// New returns the Service of the Organization in cfg.
func New(cfg Config) *Service {
	s := &Service{cfg: cfg, clients: map[int64]cachedClient{}, tgClients: map[int64]cachedTelegram{},
		bridgeClients: map[int64]cachedBridge{}, slackClients: map[int64]cachedSlack{}}
	s.info = bridge.NewInfoCache(s, cfg.Clocks.Business, bridge.DefaultInfoMaxAge, cfg.Log)
	return s
}

// CallbackURL is the read-only callback address of the Connection publicID: MUSTER_INGEST_URL followed by
// /api/v1/callbacks/mattermost/<public_id> (C-13.FR-13).
func (s *Service) CallbackURL(publicID string) string {
	base := ""
	if s.cfg.IngestURL != nil {
		base = strings.TrimSuffix(s.cfg.IngestURL.String(), "/")
	}
	return base + CallbackPath + publicID
}

// List reads a page of the Connections that are not deleted, in id order.
func (s *Service) List(ctx context.Context, f ListFilter) (Page, error) {
	limit := min(max(f.Limit, 1), 1000)
	rows, err := s.cfg.Store.ListConnections(ctx, dbgen.ListConnectionsParams{OrgID: s.cfg.OrgID,
		Type: text(f.Type), Role: text(f.Role), AfterID: nullInt(f.After), PageSize: int32(limit) + 1})
	if err != nil {
		return Page{}, fmt.Errorf("list the connections: %w", err)
	}
	page := Page{Connections: make([]Connection, 0, min(len(rows), limit))}
	for i, r := range rows {
		if i == limit {
			last := page.Connections[limit-1].ID
			page.Next = &last
			break
		}
		c, err := connectionOf(dbgen.GetConnectionRow(r))
		if err != nil {
			return Page{}, err
		}
		page.Connections = append(page.Connections, s.withBridgeWarnings(c, dbgen.GetConnectionRow(r)))
	}
	return page, nil
}

// Get reads the Connection publicID; a deleted or unknown one is ErrNotFound.
func (s *Service) Get(ctx context.Context, publicID string) (Connection, error) {
	row, err := s.row(ctx, s.cfg.Store, publicID)
	if err != nil {
		return Connection{}, err
	}
	c, err := connectionOf(row)
	return s.withBridgeWarnings(c, row), err
}

// row reads the Connection publicID with its secrets as stored.
func (s *Service) row(ctx context.Context, q Queries, publicID string) (dbgen.GetConnectionRow, error) {
	id, err := publicid.Parse(publicid.Connection, publicID)
	if err != nil {
		return dbgen.GetConnectionRow{}, ErrNotFound
	}
	r, err := q.GetConnection(ctx, dbgen.GetConnectionParams{OrgID: s.cfg.OrgID,
		PublicID: pgtype.Text{String: id, Valid: true}})
	if errors.Is(err, pgx.ErrNoRows) {
		return dbgen.GetConnectionRow{}, ErrNotFound
	}
	if err != nil {
		return dbgen.GetConnectionRow{}, fmt.Errorf("read the connection %s: %w", id, err)
	}
	return r, nil
}

// view is what the Audit log diff of a Connection shows; the secrets only as changed or not.
type view struct {
	Name          string           `json:"name"`
	ServerURL     string           `json:"server_url,omitempty"`
	BotAPIBaseURL string           `json:"bot_api_base_url,omitempty"`
	UpdateMode    string           `json:"update_mode,omitempty"`
	BaseURL       string           `json:"base_url,omitempty"`
	EventDelivery string           `json:"event_delivery,omitempty"`
	EventMode     string           `json:"event_mode,omitempty"`
	Proxy         proxyconf.Config `json:"proxy"`
	Limiter       Limiter          `json:"limiter"`
	ManagedBy     *string          `json:"managed_by"`
}

func viewOf(c Connection) view {
	return view{Name: c.Name, ServerURL: c.ServerURL, BotAPIBaseURL: c.BotAPIBaseURL, UpdateMode: c.UpdateMode,
		BaseURL: c.BridgeBaseURL, EventDelivery: c.EventDelivery, EventMode: c.EventMode, Proxy: c.Proxy,
		Limiter: c.Limiter, ManagedBy: c.ManagedBy}
}

func resourceOf(c Connection) audit.Resource {
	return audit.Resource{Type: ResourceConnection, PublicID: c.PublicID, Name: c.Name}
}

// check validates the fields of in other than its secrets and its proxy, and normalizes them; stored is nil on a
// creation.
func check(in *Input, stored *Connection) error {
	switch {
	case in.Type != TypeMattermost && in.Type != TypeTelegram && in.Type != TypeBridge && in.Type != TypeSlack:
		return &FieldError{Pointer: "/type", Code: CodeInvalidFormat,
			Detail: "The type is not mattermost, telegram, bridge or slack."}
	case stored != nil && stored.Type != in.Type:
		return &FieldError{Pointer: "/type", Code: CodeInvalidFormat, Detail: "The type of a Connection cannot change."}
	case in.ManagedBy.Check() != nil:
		return &FieldError{Pointer: managedby.Pointer, Code: CodeInvalidFormat, Detail: managedby.Detail}
	}
	in.Name = strings.TrimSpace(in.Name)
	switch {
	case in.Name == "":
		return &FieldError{Pointer: "/name", Code: CodeRequired, Detail: "The name is empty."}
	case utf8.RuneCountInString(in.Name) > maxNameLength:
		return &FieldError{Pointer: "/name", Code: CodeTooLong,
			Detail: fmt.Sprintf("The name is longer than %d characters.", maxNameLength)}
	}
	if err := checkAddress(in); err != nil {
		return err
	}
	if in.Limiter.Limit < 1 || in.Limiter.PerSeconds < 1 {
		return &FieldError{Pointer: "/limiter", Code: CodeInvalidFormat,
			Detail: "The limiter needs a limit and a period of at least 1."}
	}
	if stored == nil && !in.BotToken.Given {
		return &FieldError{Pointer: "/bot_token", Code: CodeRequired, Detail: "A new Connection needs its bot token."}
	}
	if in.BotToken.Null {
		return &FieldError{Pointer: "/bot_token", Code: CodeRequired, Detail: "The bot token cannot be cleared."}
	}
	// The stored token is sent only to the server it was entered for.
	switch {
	case stored != nil && in.Type == TypeMattermost && in.ServerURL != stored.ServerURL && !in.BotToken.Given:
		return &FieldError{Pointer: "/bot_token", Code: CodeRequired,
			Detail: "A new server URL needs the bot token again."}
	case stored != nil && in.Type == TypeTelegram && in.BotAPIBaseURL != stored.BotAPIBaseURL && !in.BotToken.Given:
		return &FieldError{Pointer: "/bot_token", Code: CodeRequired,
			Detail: "A new Bot API base URL needs the bot token again."}
	case stored != nil && in.Type == TypeBridge && in.BridgeBaseURL != stored.BridgeBaseURL && !in.BotToken.Given:
		return &FieldError{Pointer: "/bot_token", Code: CodeRequired, Detail: "A new base URL needs the bot token again."}
	}
	switch in.Type {
	case TypeBridge:
		return checkPushSecret(*in, stored)
	case TypeSlack:
		return checkSlackSecrets(*in, stored)
	}
	return nil
}

// checkAddress validates and normalizes where the Connection of in calls: the server URL of a Mattermost Connection;
// the Bot API base URL (C-14.FR-10), stored without its trailing slashes, and the update mode of a Telegram one; the
// base URL and the event delivery mode of a Bridge (checkBridgeAddress); the event mode of a Slack Connection, whose
// address is Slack's (checkSlackAddress).
func checkAddress(in *Input) error {
	if in.Type == TypeSlack {
		return checkSlackAddress(in)
	}
	in.EventMode = ""
	if in.Type == TypeBridge {
		return checkBridgeAddress(in)
	}
	in.BridgeBaseURL, in.EventDelivery = "", ""
	if in.Type == TypeTelegram {
		in.ServerURL = ""
		base, err := telegram.ParseBaseURL(in.BotAPIBaseURL)
		if err != nil {
			return &FieldError{Pointer: "/bot_api_base_url", Code: CodeInvalidFormat,
				Detail: "The Bot API base URL is not an absolute http or https URL without user information, query or " +
					"fragment."}
		}
		in.BotAPIBaseURL = base
		if in.UpdateMode != ModeLongPolling && in.UpdateMode != ModeWebhook {
			return &FieldError{Pointer: "/update_mode", Code: CodeInvalidFormat,
				Detail: "The update mode is not long_polling or webhook."}
		}
		return nil
	}
	in.BotAPIBaseURL, in.UpdateMode = "", ""
	in.ServerURL = strings.TrimSpace(in.ServerURL)
	u, err := url.Parse(in.ServerURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" ||
		u.ForceQuery || u.Fragment != "" || strings.Contains(in.ServerURL, "#") {
		return &FieldError{Pointer: "/server_url", Code: CodeInvalidFormat,
			Detail: "The server URL is not an absolute http or https URL without user information, query or fragment."}
	}
	return nil
}

// secrets applies the bot token and the proxy password of in to their stored values at now; it returns the fields to
// store and the Audit log changes of the secrets.
func (s *Service) secrets(in Input, token, password keyring.StoredSecret, now time.Time) (keyring.StoredSecret,
	keyring.StoredSecret, []audit.Change, error) {
	var diff []audit.Change
	token, changed, err := s.cfg.Keyring.ApplySecret(fieldBotToken, token, in.BotToken, now)
	if errors.Is(err, keyring.ErrEmptySecret) {
		return token, password, nil, &FieldError{Pointer: "/bot_token", Code: CodeTooShort,
			Detail: "The bot token is empty."}
	}
	if err != nil {
		return token, password, nil, err
	}
	if changed {
		diff = append(diff, audit.Change{Pointer: "/bot_token", SecretChanged: true})
	}
	password, changed, err = s.cfg.Keyring.ApplySecret(fieldProxyPassword, password, in.Proxy.Password, now)
	if errors.Is(err, keyring.ErrEmptySecret) {
		return token, password, nil, &FieldError{Pointer: "/proxy/password", Code: CodeTooShort,
			Detail: "The proxy password is empty; send null to clear it."}
	}
	if err != nil {
		return token, password, nil, err
	}
	if changed {
		diff = append(diff, audit.Change{Pointer: "/proxy/password", SecretChanged: true})
	}
	return token, password, diff, nil
}

// proxy applies the proxy of in to the stored one.
func proxy(in proxyconf.Input, stored proxyconf.Config) (proxyconf.Config, error) {
	p, err := in.Apply(stored)
	if fe, ok := errors.AsType[*proxyconf.FieldError](err); ok {
		return p, &FieldError{Pointer: "/proxy" + fe.Pointer, Code: fe.Code, Detail: fe.Detail}
	}
	return p, err
}

// Create creates a Mattermost Connection (C-13.FR-1), a Telegram one (C-14.FR-1), a Bridge (C-22.FR-1) or a Slack one
// (C-24.FR-1). The bot token, the push secret of a Bridge and the app-level token and Slack signing secret of a Slack
// Connection are encrypted with the active key and never returned. A Telegram Connection created in the webhook mode
// gets a new secret token and its webhook is set before the creation commits; when setWebhook fails, nothing is
// created. A Bridge has its info read once the creation committed (readSavedInfo), which never fails it.
func (s *Service) Create(ctx context.Context, r Requester, in Input) (Connection, error) {
	if err := check(&in, nil); err != nil {
		return Connection{}, err
	}
	p, err := proxy(in.Proxy, proxyconf.Config{})
	if err != nil {
		return Connection{}, err
	}
	var created Connection
	var hooked string
	err = s.cfg.Store.InTx(ctx, func(q Queries) error {
		var err error
		var secret logging.Secret
		created, secret, err = s.insert(ctx, q, in, p)
		if err != nil {
			return err
		}
		if secret != "" {
			if hooked, err = s.setWebhook(ctx, q, created.PublicID, secret, true); err != nil {
				return err
			}
		}
		diff := append(audit.Created(viewOf(created)), audit.Change{Pointer: "/bot_token", SecretChanged: true})
		if created.ProxyPassword.Set {
			diff = append(diff, audit.Change{Pointer: "/proxy/password", SecretChanged: true})
		}
		if created.PushSecret.Set {
			diff = append(diff, audit.Change{Pointer: "/push_secret", SecretChanged: true})
		}
		diff = append(diff, slackSecretsCreated(created)...)
		return s.record(ctx, q, r, ActionCreated, created, diff)
	})
	if err != nil {
		return Connection{}, err
	}
	s.webhookSet(ctx, created.PublicID, hooked)
	if created.Type == TypeBridge {
		created = s.readSavedInfo(ctx, created)
	}
	return created, nil
}

// insert stores a new Connection; in the webhook mode it returns the new secret token, which setWebhook registers.
func (s *Service) insert(ctx context.Context, q Queries, in Input, p proxyconf.Config) (Connection, logging.Secret,
	error) {
	now := s.cfg.Clocks.Business.Now().UTC()
	token, password, _, err := s.secrets(in, keyring.StoredSecret{}, keyring.StoredSecret{}, now)
	if err != nil {
		return Connection{}, "", err
	}
	hook, secret, err := s.webhookSecret(in, nil, keyring.StoredSecret{}, now)
	if err != nil {
		return Connection{}, "", err
	}
	push, _, err := s.pushSecret(in, keyring.StoredSecret{}, now)
	if err != nil {
		return Connection{}, "", err
	}
	app, signing, _, err := s.slackSecrets(in, keyring.StoredSecret{}, keyring.StoredSecret{}, now)
	if err != nil {
		return Connection{}, "", err
	}
	id := publicid.New(publicid.Connection)
	if _, err := q.InsertConnection(ctx, dbgen.InsertConnectionParams{OrgID: s.cfg.OrgID, PublicID: id, Type: in.Type,
		Name: in.Name, ServerUrl: nonEmpty(in.ServerURL), BotApiBaseUrl: nonEmpty(in.BotAPIBaseURL),
		UpdateMode: nonEmpty(in.UpdateMode), WebhookSecretCiphertext: hook.Ciphertext,
		WebhookSecretKeyID: nonEmpty(hook.KeyID), WebhookSecretUpdatedAt: timestamp(hook.UpdatedAt),
		BridgeBaseUrl: nonEmpty(in.BridgeBaseURL), EventDelivery: nonEmpty(in.EventDelivery),
		PushSecretCiphertext: push.Ciphertext, PushSecretKeyID: nonEmpty(push.KeyID),
		PushSecretUpdatedAt: timestamp(push.UpdatedAt), SlackEventMode: nonEmpty(in.EventMode),
		SlackAppTokenCiphertext: app.Ciphertext, SlackAppTokenKeyID: nonEmpty(app.KeyID),
		SlackAppTokenUpdatedAt: timestamp(app.UpdatedAt), SlackSigningSecretCiphertext: signing.Ciphertext,
		SlackSigningSecretKeyID: nonEmpty(signing.KeyID), SlackSigningSecretUpdatedAt: timestamp(signing.UpdatedAt),
		BotTokenCiphertext: token.Ciphertext, BotTokenKeyID: nonEmpty(token.KeyID), BotTokenUpdatedAt: now,
		Proxy: p.JSON(), ProxyPasswordCiphertext: password.Ciphertext, ProxyPasswordKeyID: nonEmpty(password.KeyID),
		ProxyPasswordUpdatedAt: timestamp(password.UpdatedAt), LimiterLimit: in.Limiter.Limit,
		LimiterPerSeconds: in.Limiter.PerSeconds, ManagedBy: managedby.Text(in.ManagedBy.Apply(nil)),
		Now: now}); err != nil {
		return Connection{}, "", fmt.Errorf("create the connection: %w", nameTaken(err))
	}
	row, err := s.row(ctx, q, id)
	if err != nil {
		return Connection{}, "", err
	}
	c, err := connectionOf(row)
	return c, secret, err
}

// Update replaces the configured fields of the Connection publicID; a non-nil version must be its current Tag
// (If-Match). An omitted bot token, proxy password, push secret, app-level token or Slack signing secret keeps the
// stored one, except that a new server URL, Bot API base URL or bridge base URL needs the bot token again, so that the
// stored one never reaches another server; a new address or bot token forgets the bot that the last check found, a
// Bridge's info and events cursor, and the workspace and app that a Slack check found. An update that changes nothing
// writes nothing. A Telegram Connection that enters the webhook mode, or changes its base URL or bot token in it, gets
// a new secret token and setWebhook; one that leaves it gets deleteWebhook; both run before the update commits, and
// when they fail nothing is saved. A Bridge given a new base URL or bot token has its info read once the update
// committed (readSavedInfo), which never fails it; a save of its other fields calls nothing. A save that changes only
// the mark managed_by (C-33.FR-11) writes the mark alone (saveMark).
func (s *Service) Update(ctx context.Context, r Requester, publicID string, version *int64, in Input) (Connection,
	error) {
	var out Connection
	var hooked string
	// forgot is a save that forgot the bot: a new address or bot token.
	var forgot bool
	err := s.cfg.Store.InTx(ctx, func(q Queries) error {
		forgot = false
		id, err := publicid.Parse(publicid.Connection, publicID)
		if err != nil {
			return ErrNotFound
		}
		lock, err := q.LockConnection(ctx, dbgen.LockConnectionParams{OrgID: s.cfg.OrgID, PublicID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock the connection %s: %w", id, err)
		}
		if version != nil && *version != lock.Version+lock.ManagedByVersion {
			return ErrVersionMismatch
		}
		row, err := s.row(ctx, q, id)
		if err != nil {
			return err
		}
		before, err := connectionOf(row)
		if err != nil {
			return err
		}
		if err := check(&in, &before); err != nil {
			return err
		}
		p, err := proxy(in.Proxy, before.Proxy)
		if err != nil {
			return err
		}
		now := s.cfg.Clocks.Business.Now().UTC()
		token, password, secretDiff, err := s.secrets(in, storedToken(row), storedPassword(row), now)
		if err != nil {
			return err
		}
		hook, secret, err := s.webhookSecret(in, &before, storedHook(row), now)
		if err != nil {
			return err
		}
		push, pushChanged, err := s.pushSecret(in, storedPushSecret(row), now)
		if err != nil {
			return err
		}
		if pushChanged {
			secretDiff = append(secretDiff, audit.Change{Pointer: "/push_secret", SecretChanged: true})
		}
		app, signing, slackDiff, err := s.slackSecrets(in, storedSlackAppToken(row), storedSlackSigningSecret(row), now)
		if err != nil {
			return err
		}
		secretDiff = append(secretDiff, slackDiff...)
		after := before
		after.Name, after.ServerURL, after.BotAPIBaseURL, after.UpdateMode = in.Name, in.ServerURL, in.BotAPIBaseURL,
			in.UpdateMode
		after.BridgeBaseURL, after.EventDelivery, after.EventMode = in.BridgeBaseURL, in.EventDelivery, in.EventMode
		after.Proxy, after.Limiter = p, in.Limiter
		after.ManagedBy = in.ManagedBy.Apply(before.ManagedBy)
		diff := append(audit.Diff(viewOf(before), viewOf(after)), secretDiff...)
		if len(diff) == 0 {
			out = s.withBridgeWarnings(before, row)
			return nil
		}
		// secret == "" is defensive: every Connection in the webhook mode has its secret token, so a new one comes only
		// with a change the diff already shows.
		if managedby.Only(diff) && secret == "" {
			out, err = s.saveMark(ctx, q, r, row, after.ManagedBy, diff, now)
			return err
		}
		tokenAt := row.BotTokenUpdatedAt
		if token.UpdatedAt != nil {
			tokenAt = *token.UpdatedAt
		}
		// The webhook that is left is the one of the saved bot and base URL, so it goes before the update.
		if before.UpdateMode == ModeWebhook && in.UpdateMode == ModeLongPolling {
			if err := s.deleteWebhook(ctx, row); err != nil {
				return err
			}
		}
		forgot = in.ServerURL != before.ServerURL || in.BotAPIBaseURL != before.BotAPIBaseURL ||
			in.BridgeBaseURL != before.BridgeBaseURL || in.BotToken.Given
		if err := q.UpdateConnection(ctx, dbgen.UpdateConnectionParams{OrgID: s.cfg.OrgID, ID: row.ID, Name: in.Name,
			ServerUrl: nonEmpty(in.ServerURL), BotApiBaseUrl: nonEmpty(in.BotAPIBaseURL),
			UpdateMode: nonEmpty(in.UpdateMode), WebhookSecretCiphertext: hook.Ciphertext,
			WebhookSecretKeyID: nonEmpty(hook.KeyID), WebhookSecretUpdatedAt: timestamp(hook.UpdatedAt),
			BridgeBaseUrl: nonEmpty(in.BridgeBaseURL), EventDelivery: nonEmpty(in.EventDelivery),
			PushSecretCiphertext: push.Ciphertext, PushSecretKeyID: nonEmpty(push.KeyID),
			PushSecretUpdatedAt: timestamp(push.UpdatedAt), SlackEventMode: nonEmpty(in.EventMode),
			SlackAppTokenCiphertext: app.Ciphertext, SlackAppTokenKeyID: nonEmpty(app.KeyID),
			SlackAppTokenUpdatedAt: timestamp(app.UpdatedAt), SlackSigningSecretCiphertext: signing.Ciphertext,
			SlackSigningSecretKeyID: nonEmpty(signing.KeyID), SlackSigningSecretUpdatedAt: timestamp(signing.UpdatedAt),
			BotTokenCiphertext: token.Ciphertext, BotTokenKeyID: nonEmpty(token.KeyID), BotTokenUpdatedAt: tokenAt,
			ForgetBot: forgot, ForgetUpdates: in.BotToken.Given,
			Proxy: p.JSON(), ProxyPasswordCiphertext: password.Ciphertext,
			ProxyPasswordKeyID: nonEmpty(password.KeyID), ProxyPasswordUpdatedAt: timestamp(password.UpdatedAt),
			LimiterLimit: in.Limiter.Limit, LimiterPerSeconds: in.Limiter.PerSeconds,
			ManagedBy: managedby.Text(after.ManagedBy), Now: now}); err != nil {
			return fmt.Errorf("update the connection %s: %w", id, nameTaken(err))
		}
		if row, err = s.row(ctx, q, id); err != nil {
			return err
		}
		if out, err = connectionOf(row); err != nil {
			return err
		}
		out = s.withBridgeWarnings(out, row)
		if s.cfg.Gateways.Renamed != nil && row.GatewayBrokenSince.Valid && out.Name != before.Name {
			if err := s.cfg.Gateways.Renamed(ctx, q.DB(), out.PublicID, out.Name); err != nil {
				return err
			}
		}
		if secret != "" {
			if hooked, err = s.setWebhook(ctx, q, out.PublicID, secret, false); err != nil {
				return err
			}
		}
		return s.record(ctx, q, r, ActionUpdated, out, diff)
	})
	if err != nil {
		return Connection{}, err
	}
	s.webhookSet(ctx, out.PublicID, hooked)
	if forgot && out.Type == TypeBridge {
		out = s.readSavedInfo(ctx, out)
	}
	return out, nil
}

// saveMark saves the mark of the Connection row, locked in q, for a save whose diff changes the mark and nothing else
// (C-33.FR-11): it writes mark and moves ManagedByVersion, so that the ETag changes, and records the change with its
// live hint. The mark changes no behaviour, so the save keeps Version, which the Leader's sockets and pollers, the
// cached clients, the copy of a bridge's info and the writes guarded by the version follow — no socket reconnects and
// no poller starts again — and it forgets nothing, the last hello of a Slack socket included, and calls nothing.
func (s *Service) saveMark(ctx context.Context, q Queries, r Requester, row dbgen.GetConnectionRow, mark *string,
	diff []audit.Change, now time.Time) (Connection, error) {
	if err := q.SetConnectionMark(ctx, dbgen.SetConnectionMarkParams{OrgID: s.cfg.OrgID, ID: row.ID,
		ManagedBy: managedby.Text(mark), Now: now}); err != nil {
		return Connection{}, fmt.Errorf("mark the connection %s: %w", row.PublicID, err)
	}
	row, err := s.row(ctx, q, row.PublicID)
	if err != nil {
		return Connection{}, err
	}
	out, err := connectionOf(row)
	if err != nil {
		return Connection{}, err
	}
	out = s.withBridgeWarnings(out, row)
	return out, s.record(ctx, q, r, ActionUpdated, out, diff)
}

// Delete deletes the Connection publicID (C-13.FR-6); a non-nil version must be its current Tag. While a Destination
// that is not deleted uses it the deletion is ErrInUse. Otherwise, in one transaction, it is marked deleted and its
// secrets are wiped, delivery abandons the final edits still pending for its deleted Destinations (C-11.FR-14), its
// Team mentions are deleted, each in the Audit log diff of its Team (C-25.FR-11), and the Audit log entry
// connection.deleted is written. A Team that gives the Connection its first Team mention while the deletion waits for
// the Teams it locked makes it run again, up to deletionAttempts times, after which it is ErrTeamMentionsChanged. A Telegram Connection in the webhook update mode then has its
// webhook removed as a best effort (unhook).
func (s *Service) Delete(ctx context.Context, r Requester, publicID string, version *int64) error {
	id, err := publicid.Parse(publicid.Connection, publicID)
	if err != nil {
		return ErrNotFound
	}
	var done func(context.Context)
	var deleted dbgen.GetConnectionRow
	for attempt := 1; ; attempt++ {
		done, deleted, err = s.delete(ctx, r, id, version)
		if !errors.Is(err, ErrTeamMentionsChanged) || attempt == deletionAttempts {
			break
		}
	}
	if err != nil {
		return err
	}
	if done != nil {
		done(ctx)
	}
	s.forgetBridgeClient(deleted.ID)
	s.unhook(ctx, deleted)
	return nil
}

// deletionAttempts is how often the deletion of a Connection runs before ErrTeamMentionsChanged is returned.
const deletionAttempts = 3

// delete deletes the Connection id in one transaction (Delete). It locks the Teams of the Connection's Team mentions
// before the Connection, the order of every path that takes both (LockConnectionTeams); a Team that gave the
// Connection its first Team mention after that set was read and before the Connection was locked, which no save can do
// once it is, makes it end with ErrTeamMentionsChanged, so that it is run again with that Team: locking the Team after
// the Connection would invert the order.
func (s *Service) delete(ctx context.Context, r Requester, id string, version *int64) (func(context.Context),
	dbgen.GetConnectionRow, error) {
	var done func(context.Context)
	var deleted dbgen.GetConnectionRow
	err := s.cfg.Store.InTx(ctx, func(q Queries) error {
		teams, err := q.LockConnectionTeams(ctx, dbgen.LockConnectionTeamsParams{OrgID: s.cfg.OrgID, PublicID: id})
		if err != nil {
			return fmt.Errorf("lock the teams of the connection %s: %w", id, err)
		}
		lock, err := q.LockConnection(ctx, dbgen.LockConnectionParams{OrgID: s.cfg.OrgID, PublicID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock the connection %s: %w", id, err)
		}
		if version != nil && *version != lock.Version+lock.ManagedByVersion {
			return ErrVersionMismatch
		}
		n, err := q.CountConnectionDestinations(ctx, dbgen.CountConnectionDestinationsParams{OrgID: s.cfg.OrgID,
			ConnectionID: pgtype.Int8{Int64: lock.ID, Valid: true}})
		if err != nil {
			return fmt.Errorf("count the destinations of the connection %s: %w", id, err)
		}
		if n > 0 {
			return ErrInUse
		}
		current, err := q.ListConnectionTeams(ctx, dbgen.ListConnectionTeamsParams{OrgID: s.cfg.OrgID,
			ConnectionID: lock.ID})
		if err != nil {
			return fmt.Errorf("list the teams of the connection %s: %w", id, err)
		}
		for _, t := range current {
			if !slices.Contains(teams, t) {
				return ErrTeamMentionsChanged
			}
		}
		row, err := s.row(ctx, q, id)
		if err != nil {
			return err
		}
		deleted = row
		c, err := connectionOf(row)
		if err != nil {
			return err
		}
		now := s.cfg.Clocks.Business.Now().UTC()
		// The Teams read under the Connection's lock, all locked: a Team whose save removed its last Team mention for
		// the Connection while the deletion waited is left as it is.
		if err := s.deleteTeamMentions(ctx, q, r, c, current, now); err != nil {
			return err
		}
		if err := q.MarkConnectionDeleted(ctx, dbgen.MarkConnectionDeletedParams{OrgID: s.cfg.OrgID, ID: lock.ID,
			Now: now}); err != nil {
			return fmt.Errorf("delete the connection %s: %w", id, err)
		}
		if s.cfg.Abandon != nil {
			if done, err = s.cfg.Abandon(ctx, q.DB(), lock.ID); err != nil {
				return fmt.Errorf("abandon the final edits of the connection %s: %w", id, err)
			}
		}
		if s.cfg.Gateways.Deleted != nil && row.GatewayBrokenSince.Valid {
			if err := s.cfg.Gateways.Deleted(ctx, q.DB(), lock.ID); err != nil {
				return fmt.Errorf("end the broken state of the connection %s: %w", id, err)
			}
		}
		return s.record(ctx, q, r, ActionDeleted, c, []audit.Change{{Pointer: "/deleted_at", After: now}})
	})
	return done, deleted, err
}

// The Audit log action, resource type and live hint of a Team, as internal/teams names them.
const (
	actionTeamUpdated = "team.updated"
	resourceTeam      = "team"
	hintTeam          = "team"
)

// teamMentionView is a Team mention as the Audit log diff of its Team shows it, as internal/teams writes it.
type teamMentionView struct {
	ConnectionID string `json:"connection_id"`
	Group        string `json:"group"`
	GroupID      string `json:"group_id,omitempty"`
}

// deleteTeamMentions deletes the Team mentions of the Connection c that is being deleted of the Teams locked — those
// with one for c once c is locked, each of which its deletion locked before c — in the transaction q of the deletion
// (C-25.FR-11): Teams and Connections are deleted softly, so no foreign key cascades. Each such Team gets a new
// version, an Audit log entry team.updated by the requester with its Team mentions before and after, read under the
// Team's lock, and its live hint.
func (s *Service) deleteTeamMentions(ctx context.Context, q Queries, r Requester, c Connection, locked []int64,
	now time.Time) error {
	if len(locked) == 0 {
		return nil
	}
	rows, err := q.ListConnectionTeamMentions(ctx, dbgen.ListConnectionTeamMentionsParams{OrgID: s.cfg.OrgID,
		ConnectionID: c.ID, TeamIds: locked})
	if err != nil {
		return fmt.Errorf("list the team mentions of the connection %s: %w", c.PublicID, err)
	}
	if len(rows) == 0 {
		return nil
	}
	if err := q.DeleteConnectionTeamMentions(ctx, dbgen.DeleteConnectionTeamMentionsParams{OrgID: s.cfg.OrgID,
		ConnectionID: c.ID, TeamIds: locked}); err != nil {
		return fmt.Errorf("delete the team mentions of the connection %s: %w", c.PublicID, err)
	}
	type team struct {
		resource      audit.Resource
		before, after []teamMentionView
	}
	var ids []int64
	teams := map[int64]*team{}
	for _, m := range rows {
		t, ok := teams[m.TeamID]
		if !ok {
			t = &team{resource: audit.Resource{Type: resourceTeam, PublicID: m.TeamPublicID, Name: m.TeamName},
				before: []teamMentionView{}, after: []teamMentionView{}}
			teams[m.TeamID] = t
			ids = append(ids, m.TeamID)
		}
		v := teamMentionView{ConnectionID: m.ConnectionPublicID, Group: m.GroupName,
			GroupID: m.SlackUsergroupID.String}
		t.before = append(t.before, v)
		if m.ConnectionID != c.ID {
			t.after = append(t.after, v)
		}
	}
	if err := q.BumpTeamVersions(ctx, dbgen.BumpTeamVersionsParams{OrgID: s.cfg.OrgID, TeamIds: ids,
		Now: now}); err != nil {
		return fmt.Errorf("change the version of the teams of the connection %s: %w", c.PublicID, err)
	}
	for _, id := range ids {
		t := teams[id]
		if err := s.cfg.Audit.Record(ctx, q, audit.Entry{OrgID: s.cfg.OrgID, Actor: r.Actor, Transport: r.Transport,
			Action: actionTeamUpdated, Resource: t.resource,
			Diff:          []audit.Change{{Pointer: "/team_mentions", Before: t.before, After: t.after}},
			Details:       map[string]any{"reason": "connection_deleted", "connection": c.PublicID},
			SourceAddress: r.Address}); err != nil {
			return err
		}
		if err := q.Notify(ctx, db.Hint{OrgID: s.cfg.OrgID, Type: hintTeam, ID: t.resource.PublicID}); err != nil {
			return err
		}
	}
	return nil
}

// record writes the Audit log entry of a change of c and its live hint.
func (s *Service) record(ctx context.Context, q Queries, r Requester, action string, c Connection,
	diff []audit.Change) error {
	if err := s.cfg.Audit.Record(ctx, q, audit.Entry{OrgID: s.cfg.OrgID, Actor: r.Actor, Transport: r.Transport,
		Action: action, Resource: resourceOf(c), Diff: diff, SourceAddress: r.Address}); err != nil {
		return err
	}
	return q.Notify(ctx, db.Hint{OrgID: s.cfg.OrgID, Type: Hint, ID: c.PublicID})
}

// client builds the Mattermost client of the stored Connection row, with its decrypted bot token and proxy password;
// its requests go to the Request log of the Connection.
func (s *Service) client(row dbgen.GetConnectionRow) (*mattermost.Client, error) {
	if row.Type != TypeMattermost {
		return nil, ErrNotMattermost
	}
	token, err := s.cfg.Keyring.OpenSecret(fieldBotToken, storedToken(row))
	if err != nil {
		return nil, fmt.Errorf("open the bot token of the connection %s: %w", row.PublicID, err)
	}
	password, err := s.cfg.Keyring.OpenSecret(fieldProxyPassword, storedPassword(row))
	if err != nil {
		return nil, fmt.Errorf("open the proxy password of the connection %s: %w", row.PublicID, err)
	}
	p, err := proxyconf.Parse(row.Proxy)
	if err != nil {
		return nil, err
	}
	return mattermost.NewClient(s.cfg.Network, mattermost.Settings{ServerURL: row.MattermostServerUrl.String,
		Token: token, Proxy: p.Outbound(password), Owner: outbound.Owner{Connection: row.ID, PublicID: row.PublicID},
		Route: s.cfg.MattermostRoute, Business: s.cfg.Clocks.Business})
}

// Target is where the Mattermost Destination destinationID posts, for the adapter: its team and channel and the client
// of its Connection, which is kept, with its outbound transports, until the Connection changes. A deleted Destination
// still has one, for its final edit. A Destination that is unknown, not a Mattermost one, or whose Connection is deleted
// is mattermost.ErrNoTarget.
func (s *Service) Target(ctx context.Context, destinationID int64) (mattermost.Target, error) {
	r, err := s.cfg.Store.GetDestinationTarget(ctx, dbgen.GetDestinationTargetParams{OrgID: s.cfg.OrgID,
		DestinationID: destinationID})
	if errors.Is(err, pgx.ErrNoRows) {
		return mattermost.Target{}, mattermost.ErrNoTarget
	}
	if err != nil {
		return mattermost.Target{}, fmt.Errorf("read the connection of the destination %d: %w", destinationID, err)
	}
	c, err := s.cachedClient(dbgen.GetConnectionRow{ID: r.ID, PublicID: r.PublicID, Type: r.Type, Name: r.Name,
		MattermostServerUrl: r.MattermostServerUrl, BotTokenCiphertext: r.BotTokenCiphertext,
		BotTokenKeyID: r.BotTokenKeyID, BotTokenUpdatedAt: r.BotTokenUpdatedAt, Proxy: r.Proxy,
		ProxyPasswordCiphertext: r.ProxyPasswordCiphertext, ProxyPasswordKeyID: r.ProxyPasswordKeyID,
		ProxyPasswordUpdatedAt: r.ProxyPasswordUpdatedAt, Version: r.Version})
	if errors.Is(err, ErrNotMattermost) {
		return mattermost.Target{}, mattermost.ErrNoTarget
	}
	if err != nil {
		return mattermost.Target{}, err
	}
	return mattermost.Target{Client: c, ConnectionID: r.ID, ConnectionPublicID: r.PublicID,
		TeamID: r.MattermostTeamID.String, TeamName: r.MattermostTeamName.String,
		ChannelID: r.MattermostChannelID.String, BotUserID: r.BotUserID.String}, nil
}

// Connection is the Mattermost Connection publicID with its client and the user id of its bot, for the callback of its
// button presses; a Connection that is unknown, deleted or not a Mattermost one is mattermost.ErrNoConnection.
func (s *Service) Connection(ctx context.Context, publicID string) (mattermost.Connection, error) {
	r, err := s.row(ctx, s.cfg.Store, publicID)
	if errors.Is(err, ErrNotFound) {
		return mattermost.Connection{}, mattermost.ErrNoConnection
	}
	if err != nil {
		return mattermost.Connection{}, err
	}
	c, err := s.cachedClient(r)
	if errors.Is(err, ErrNotMattermost) {
		return mattermost.Connection{}, mattermost.ErrNoConnection
	}
	if err != nil {
		return mattermost.Connection{}, err
	}
	return mattermost.Connection{ID: r.ID, PublicID: r.PublicID, BotUserID: r.BotUserID.String, Client: c}, nil
}

// cachedClient is the client of the Connection of r, built again when the Connection's version changed.
func (s *Service) cachedClient(r dbgen.GetConnectionRow) (*mattermost.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cc, ok := s.clients[r.ID]; ok && cc.version == r.Version {
		return cc.client, nil
	}
	c, err := s.client(r)
	if err != nil {
		return nil, err
	}
	s.clients[r.ID] = cachedClient{version: r.Version, client: c}
	return c, nil
}

// Step is a step of a Connection check: whether it passed or was skipped, its latency and path, and when it failed
// what answered, in English, with its code, which clients translate (ConnectionCheckStep.code), and with missing_scope
// the scopes the bot token lacks, which clients name in their own words (D396). The step scopes of a Slack check also
// reports its optional scopes as present or missing (C-24.FR-2 revised); a step that passed may have a message, as the
// step groups of a Mattermost check has when the server did not list the groups.
type Step struct {
	Name           string
	OK             bool
	Skipped        bool
	Latency        time.Duration
	Via            string
	Message        string
	Code           string
	MissingScopes  []string
	OptionalScopes []slack.OptionalScope
}

// Called reports whether the step made a call, so that its Latency is that call's: not when it was skipped, nor for
// StepEventDelivery, which only reads the info that the step info read, nor for StepScopes, which reads the header of
// the answer of the step token.
func (s Step) Called() bool { return !s.Skipped && s.Name != StepEventDelivery && s.Name != StepScopes }

// CheckResult is the result of a Connection check: its steps and the bot's username once the token works; for a
// Telegram Connection, once getWebhookInfo answered, whether a webhook is set and how many updates wait; for a Bridge,
// marked by Bridge, the info that its step info read, as the bridge sent it, nil when that step failed; for a Slack
// Connection, what the step token found, with the app of the step app_token, nil when token failed.
type CheckResult struct {
	OK      bool
	Steps   []Step
	BotName string
	// Warnings are hints that do not fail the check, such as WarningPressAnswersInThread.
	Warnings []string
	// BotRoles are the system roles of a Mattermost bot that Muster read, set only with WarningPressAnswersInThread:
	// none of them grants ephemeral posts; empty, not nil, when the bot has none.
	BotRoles       []string
	WebhookSet     *bool
	PendingUpdates *int64
	Bridge         bool
	Info           json.RawMessage
	Slack          *SlackIdentity
	// Run is the check run its requests share in the Request log (C-23.FR-5).
	Run string
}

// WarningPressAnswersInThread is the warning of a Connection whose bot may not make ephemeral messages: answers to
// button presses then show in the Thread of the Root message, not in the channel view (D284, F-063).
const WarningPressAnswersInThread = "press_answers_in_thread"

// Check runs the Connection check of the Connection publicID on the interactive path, limited by the Connection. A
// Telegram Connection is checked in steps by checkTelegram, against the unsaved baseURL when it is set, a Bridge by
// checkBridge and a Slack Connection by checkSlack, which take no baseURL. A Mattermost one (C-13.FR-2), which takes no
// baseURL either, is checked with GET /api/v4/users/me with the bot token. A token that works records the bot's
// username and user id on the Connection; a 401 fails with "The bot token is not valid." and
// mattermost.CodeTokenInvalid, any other failure with the code of mattermost.Result.FailureCode. No limiter token
// within the budget is a *delivery.LimitedError. Once the token works, a read of the bot's roles tells whether it may
// make ephemeral posts; when it may not, the check passes with WarningPressAnswersInThread and the roles it read
// (D284, F-064); a failed read adds nothing. Then the step groups reads the groups (mattermost.CheckGroups): the
// server's answer never fails it, a limiter error does, and the check records on the Connection whether the server
// listed them (C-25.FR-8). Its requests are
// recorded as the kind connection_check under one check run, which the result names (C-23.FR-2, FR-5).
func (s *Service) Check(ctx context.Context, publicID string, baseURL *string) (CheckResult, error) {
	ctx, run := outbound.StartCheck(ctx, outbound.CheckConnection, 0)
	res, err := s.check(ctx, publicID, baseURL)
	if err != nil {
		return CheckResult{}, err
	}
	res.Run = run
	return res, nil
}

func (s *Service) check(ctx context.Context, publicID string, baseURL *string) (CheckResult, error) {
	row, err := s.row(ctx, s.cfg.Store, publicID)
	if err != nil {
		return CheckResult{}, err
	}
	switch row.Type {
	case TypeTelegram:
		return s.checkTelegram(ctx, row, baseURL)
	case TypeBridge:
		return s.checkBridge(ctx, row, baseURL)
	case TypeSlack:
		return s.checkSlack(ctx, row, baseURL)
	}
	if baseURL != nil {
		return CheckResult{}, &FieldError{Pointer: "/base_url", Code: CodeUnsupported,
			Detail: "Only a Telegram Connection takes an unsaved base URL."}
	}
	c, err := s.client(row)
	if err != nil {
		return CheckResult{}, err
	}
	id := row.ID
	run := mattermost.Interactive(s.cfg.Interactive, delivery.Subject{Connection: &id})
	step, user, err := s.mattermostToken(ctx, c, run)
	if err != nil {
		return CheckResult{}, err
	}
	if !step.OK {
		return CheckResult{Steps: []Step{step}}, nil
	}
	groups, err := mattermost.CheckGroups(ctx, c, run, s.cfg.Clocks.Real)
	if err != nil {
		return CheckResult{}, err
	}
	if err := s.cfg.Store.InTx(ctx, func(q Queries) error {
		if err := q.SetBotIdentity(ctx, dbgen.SetBotIdentityParams{OrgID: s.cfg.OrgID, ID: row.ID,
			BotUserID: nonEmpty(user.ID), BotUsername: nonEmpty(user.Username)}); err != nil {
			return fmt.Errorf("record the bot of the connection %s: %w", row.PublicID, err)
		}
		if _, err := q.SetGroupsRead(ctx, dbgen.SetGroupsReadParams{OrgID: s.cfg.OrgID, ID: row.ID,
			Version: row.Version, GroupsRead: groups.Read}); err != nil {
			return fmt.Errorf("record the groups of the connection %s: %w", row.PublicID, err)
		}
		return q.Notify(ctx, db.Hint{OrgID: s.cfg.OrgID, Type: Hint, ID: row.PublicID})
	}); err != nil {
		return CheckResult{}, err
	}
	warnings, roles := pressWarnings(ctx, c, run, user)
	steps := []Step{step, {Name: mattermost.StepGroups, OK: true, Latency: groups.Latency, Via: c.Via(),
		Message: groups.Message}}
	return CheckResult{OK: true, Steps: steps, BotName: user.Username, Warnings: warnings, BotRoles: roles}, nil
}

// mattermostToken is the step token of a Mattermost check: GET /api/v4/users/me with the bot token of c through run,
// timed on the real clock, and the bot it found; a 401 fails with MessageTokenInvalid and mattermost.CodeTokenInvalid,
// any other failure with the code of mattermost.Result.FailureCode. Its error is the runner's own.
func (s *Service) mattermostToken(ctx context.Context, c *mattermost.Client, run mattermost.Runner) (Step,
	mattermost.User, error) {
	var user mattermost.User
	var r mattermost.Result
	var latency time.Duration
	if _, err := run(ctx, func(ctx context.Context, call delivery.Call) delivery.Outcome {
		start := s.cfg.Clocks.Real.Now()
		user, r = c.Me(ctx, call.Class)
		latency = s.cfg.Clocks.Real.Now().Sub(start)
		return r.Outcome
	}); err != nil {
		return Step{}, mattermost.User{}, err
	}
	step := Step{Name: StepToken, OK: r.OK(), Latency: latency, Via: c.Via()}
	if !r.OK() {
		step.Message, step.Code = string(r.Outcome.Error), r.FailureCode()
		if r.Status == http.StatusUnauthorized {
			step.Message, step.Code = mattermost.MessageTokenInvalid, mattermost.CodeTokenInvalid
		}
	}
	return step, user, nil
}

// pressWarnings reads the roles of the bot through run: when they do not grant ephemeral posts it warns with
// WarningPressAnswersInThread and returns the roles it read (D284, F-064); a failed read adds nothing.
func pressWarnings(ctx context.Context, c *mattermost.Client, run mattermost.Runner, bot mattermost.User) ([]string,
	[]string) {
	var granted bool
	var r mattermost.Result
	if _, err := run(ctx, func(ctx context.Context, call delivery.Call) delivery.Outcome {
		granted, r = c.Grants(ctx, call.Class, bot, mattermost.PermissionEphemeralPosts)
		return r.Outcome
	}); err == nil && r.OK() && !granted {
		return []string{WarningPressAnswersInThread}, append([]string{}, bot.RoleNames()...)
	}
	return nil, nil
}

// Channel is a channel the bot of a Mattermost Connection is a member of, with its team.
type Channel struct {
	mattermost.Channel
	TeamName string
}

// Channels lists the channels the bot of the Mattermost Connection publicID belongs to, team by team, through the
// interactive path: the bot's teams, the team teamID only when it is set, then the bot's channels of each, those whose
// name or display name contains q when it is set, case-insensitively. A Telegram, Bridge or Slack Connection is
// ErrNotMattermost; a refused call a *MessengerError.
func (s *Service) Channels(ctx context.Context, publicID, teamID, q string) ([]Channel, error) {
	row, err := s.row(ctx, s.cfg.Store, publicID)
	if err != nil {
		return nil, err
	}
	c, err := s.client(row)
	if err != nil {
		return nil, err
	}
	id := row.ID
	run := mattermost.Interactive(s.cfg.Interactive, delivery.Subject{Connection: &id})
	var teams []mattermost.Team
	if err := read(ctx, run, func(ctx context.Context, call delivery.Call) mattermost.Result {
		var r mattermost.Result
		teams, r = c.Teams(ctx, call.Class)
		return r
	}); err != nil {
		return nil, err
	}
	q = strings.ToLower(strings.TrimSpace(q))
	out := []Channel{}
	for _, t := range teams {
		if teamID != "" && t.ID != teamID {
			continue
		}
		var chans []mattermost.Channel
		if err := read(ctx, run, func(ctx context.Context, call delivery.Call) mattermost.Result {
			var r mattermost.Result
			chans, r = c.Channels(ctx, call.Class, t.ID)
			return r
		}); err != nil {
			return nil, err
		}
		for _, ch := range chans {
			if q != "" && !strings.Contains(strings.ToLower(ch.Name), q) &&
				!strings.Contains(strings.ToLower(ch.DisplayName), q) {
				continue
			}
			out = append(out, Channel{Channel: ch, TeamName: t.Name})
		}
	}
	slices.SortStableFunc(out, func(a, b Channel) int {
		return strings.Compare(a.TeamName+"\x00"+a.Name, b.TeamName+"\x00"+b.Name)
	})
	return out, nil
}

// read makes one read of the channel list through run; a refused call is a *MessengerError.
func read(ctx context.Context, run mattermost.Runner,
	f func(ctx context.Context, c delivery.Call) mattermost.Result) error {
	var r mattermost.Result
	if _, err := run(ctx, func(ctx context.Context, c delivery.Call) delivery.Outcome {
		r = f(ctx, c)
		return r.Outcome
	}); err != nil {
		return err
	}
	if !r.OK() {
		return &MessengerError{Text: string(r.Outcome.Error)}
	}
	return nil
}

// CheckChannel runs the Destination check of a Mattermost Destination being saved or checked, for the Destination
// write path (C-13.FR-2, FR-10): through the Mattermost Connection that ChannelCheck names, on the interactive path.
// Every request of the check — the bot, its membership, the channel and its team — posts nothing to the channel, so
// only the Connection's limiter limits it: the Destination's bucket is for the sends and edits in its channel, which a
// check must neither starve nor wait for. A Connection that is missing, deleted or not a Mattermost one is
// destinations.ErrUnknownConnection.
func (s *Service) CheckChannel(ctx context.Context, in destinations.ChannelCheck) (destinations.ChannelChecked, error) {
	row, err := s.row(ctx, s.cfg.Store, in.Connection)
	if errors.Is(err, ErrNotFound) || (err == nil && row.Type != TypeMattermost) {
		return destinations.ChannelChecked{}, destinations.ErrUnknownConnection
	}
	if err != nil {
		return destinations.ChannelChecked{}, err
	}
	c, err := s.client(row)
	if err != nil {
		return destinations.ChannelChecked{}, err
	}
	conn := row.ID
	res, err := mattermost.CheckDestination(ctx, c, mattermost.Interactive(s.cfg.Interactive,
		delivery.Subject{Connection: &conn}), in.TeamID, in.ChannelID)
	if err != nil {
		return destinations.ChannelChecked{}, err
	}
	if err := s.learnBot(ctx, row, res.Bot); err != nil {
		return destinations.ChannelChecked{}, err
	}
	return destinations.ChannelChecked{ConnectionID: row.ID, Check: res}, nil
}

// learnBot records the bot that the token of the Mattermost Connection row belongs to when a Destination check found
// another one than recorded, as a Connection check does: the callback of button presses tells the bot's own press of
// a test message by its user id (C-16.FR-3), so every Destination knows it from its first check.
func (s *Service) learnBot(ctx context.Context, row dbgen.GetConnectionRow, bot mattermost.User) error {
	if bot.ID == "" || (bot.ID == row.BotUserID.String && bot.Username == row.BotUsername.String) {
		return nil
	}
	return s.cfg.Store.InTx(ctx, func(q Queries) error {
		if err := q.SetBotIdentity(ctx, dbgen.SetBotIdentityParams{OrgID: s.cfg.OrgID, ID: row.ID,
			BotUserID: nonEmpty(bot.ID), BotUsername: nonEmpty(bot.Username)}); err != nil {
			return fmt.Errorf("record the bot of the connection %s: %w", row.PublicID, err)
		}
		return q.Notify(ctx, db.Hint{OrgID: s.cfg.OrgID, Type: Hint, ID: row.PublicID})
	})
}

// Demo is a demo Connection of `muster dev`: a Mattermost Connection to the fake server, or, with the type telegram, a
// Telegram one to the fake Bot API in the long-polling mode, or, with the type bridge, a Bridge to the fake bridge
// (BaseURL) in poll mode, or, with the type slack, a Slack Connection in socket mode with the fake Slack server's bot
// token and app-level token (AppToken), such as "Example Slack", whose requests the route of `muster dev` sends to the
// fake server. Was is the name an earlier version gave it, such as "Dev Slack".
type Demo struct {
	Type      string
	Name      string
	Was       string
	ServerURL string
	BaseURL   string
	BotToken  logging.Secret
	AppToken  logging.Secret
}

// EnsureDemo creates the demo Connection d unless a Connection that is not deleted has its name, as a start-up step of
// `muster dev` that replicas starting together run once. A Connection of d's type with its earlier name (Was), kept in
// a development database from an earlier version, is renamed instead, with its id and secrets; one of another type
// with that name is left alone and nothing is created.
func (s *Service) EnsureDemo(ctx context.Context, d Demo) error {
	by := Requester{Actor: audit.System, Transport: audit.TransportSystem}
	return s.cfg.Store.InTx(ctx, func(q Queries) error {
		if err := q.LockDemo(ctx, demoLock); err != nil {
			return fmt.Errorf("lock the demo connection: %w", err)
		}
		_, err := q.FindConnectionByName(ctx, dbgen.FindConnectionByNameParams{OrgID: s.cfg.OrgID, Name: d.Name})
		if err == nil {
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("find the demo connection: %w", err)
		}
		if done, err := s.renameDemo(ctx, q, d); done || err != nil {
			return err
		}
		in := Input{Type: TypeMattermost, Name: d.Name, ServerURL: d.ServerURL, BotToken: keyring.Replace(d.BotToken),
			Limiter: Limiter{Limit: DefaultLimit, PerSeconds: DefaultPerSeconds}}
		switch d.Type {
		case TypeTelegram:
			in = Input{Type: TypeTelegram, Name: d.Name, BotAPIBaseURL: d.BaseURL, UpdateMode: ModeLongPolling,
				BotToken: keyring.Replace(d.BotToken),
				Limiter:  Limiter{Limit: TelegramDefaultLimit, PerSeconds: TelegramDefaultPerSeconds}}
		case TypeBridge:
			in = Input{Type: TypeBridge, Name: d.Name, BridgeBaseURL: d.BaseURL, EventDelivery: EventDeliveryPoll,
				BotToken: keyring.Replace(d.BotToken),
				Limiter:  Limiter{Limit: BridgeDefaultLimit, PerSeconds: BridgeDefaultPerSeconds}}
		case TypeSlack:
			in = Input{Type: TypeSlack, Name: d.Name, EventMode: EventModeSocket, BotToken: keyring.Replace(d.BotToken),
				AppToken: keyring.Replace(d.AppToken),
				Limiter:  Limiter{Limit: SlackDefaultLimit, PerSeconds: SlackDefaultPerSeconds}}
		}
		if err := check(&in, nil); err != nil {
			return err
		}
		c, _, err := s.insert(ctx, q, in, proxyconf.Config{})
		if err != nil {
			return err
		}
		diff := append(audit.Created(viewOf(c)), audit.Change{Pointer: "/bot_token", SecretChanged: true})
		diff = append(diff, slackSecretsCreated(c)...)
		if err := s.cfg.Audit.Record(ctx, q, audit.Entry{OrgID: s.cfg.OrgID, Actor: by.Actor, Transport: by.Transport,
			Action: ActionCreated, Resource: resourceOf(c), Diff: diff,
			Details: map[string]any{"development_demo": true}}); err != nil {
			return err
		}
		return q.Notify(ctx, db.Hint{OrgID: s.cfg.OrgID, Type: Hint, ID: c.PublicID})
	})
}

// renameDemo gives the Connection with the earlier name of the demo d its current name, recorded in the Audit log as
// done by the system; done reports that a Connection with the earlier name exists, renamed or, of another type, left
// alone.
func (s *Service) renameDemo(ctx context.Context, q Queries, d Demo) (bool, error) {
	if d.Was == "" {
		return false, nil
	}
	id, err := q.FindConnectionByName(ctx, dbgen.FindConnectionByNameParams{OrgID: s.cfg.OrgID, Name: d.Was})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find the earlier demo connection: %w", err)
	}
	row, err := q.GetConnection(ctx, dbgen.GetConnectionParams{OrgID: s.cfg.OrgID, ID: pgtype.Int8{Int64: id,
		Valid: true}})
	if err != nil {
		return false, fmt.Errorf("read the earlier demo connection: %w", err)
	}
	want := d.Type
	if want == "" {
		want = TypeMattermost
	}
	if row.Type != want {
		return true, nil
	}
	before, err := connectionOf(row)
	if err != nil {
		return false, err
	}
	if err := q.RenameConnection(ctx, dbgen.RenameConnectionParams{OrgID: s.cfg.OrgID, ID: row.ID, Name: d.Name,
		Now: s.cfg.Clocks.Business.Now().UTC()}); err != nil {
		return false, fmt.Errorf("rename the demo connection %s: %w", row.PublicID, nameTaken(err))
	}
	after := before
	after.Name = d.Name
	if err := s.cfg.Audit.Record(ctx, q, audit.Entry{OrgID: s.cfg.OrgID, Actor: audit.System,
		Transport: audit.TransportSystem, Action: ActionUpdated, Resource: resourceOf(after),
		Diff: audit.Diff(viewOf(before), viewOf(after)), Details: map[string]any{"development_demo": true}}); err != nil {
		return false, err
	}
	return true, q.Notify(ctx, db.Hint{OrgID: s.cfg.OrgID, Type: Hint, ID: after.PublicID})
}

// connectionOf is the Connection of a row.
func connectionOf(r dbgen.GetConnectionRow) (Connection, error) {
	p, err := proxyconf.Parse(r.Proxy)
	if err != nil {
		return Connection{}, err
	}
	var warnings []string
	if r.Type == TypeTelegram {
		warnings = telegram.BaseURLWarnings(r.TelegramBotApiBaseUrl.String)
	}
	c := Connection{ID: r.ID, PublicID: r.PublicID, Type: r.Type, Name: r.Name,
		ServerURL: r.MattermostServerUrl.String, BotAPIBaseURL: r.TelegramBotApiBaseUrl.String,
		UpdateMode: r.TelegramUpdateMode.String, Warnings: warnings, BridgeBaseURL: r.BridgeBaseUrl.String,
		EventDelivery: r.BridgeEventDelivery.String, PushSecret: storedPushSecret(r).Status(),
		EventMode: r.SlackEventMode.String, AppToken: storedSlackAppToken(r).Status(),
		SlackSigningSecret: storedSlackSigningSecret(r).Status(), SlackTeamID: textOf(r.SlackTeamID),
		SlackTeamName: textOf(r.SlackTeamName), SlackAppID: textOf(r.SlackAppID),
		BotToken: storedToken(r).Status(), BotUsername: textOf(r.BotUsername),
		BotUserID: textOf(r.BotUserID), Proxy: p, ProxyPassword: storedPassword(r).Status(),
		Limiter:          Limiter{Limit: r.LimiterLimit, PerSeconds: r.LimiterPerSeconds},
		DestinationCount: r.DestinationCount, CreatedAt: r.CreatedAt.UTC(), Version: r.Version,
		ManagedByVersion: r.ManagedByVersion, ManagedBy: managedby.Of(r.ManagedBy)}
	if len(r.BridgeInfo) > 0 && r.BridgeInfoReadAt.Valid {
		at := r.BridgeInfoReadAt.Time.UTC()
		c.BridgeInfo, c.BridgeInfoReadAt = json.RawMessage(r.BridgeInfo), &at
	}
	c.SlackSocket = slackSocketOf(r)
	c.Gateway = gatewayOf(r)
	c.SlackUsergroupsRead, c.MattermostGroupsRead = boolOf(r.SlackUsergroupsRead), boolOf(r.MattermostGroupsRead)
	return c, nil
}

func boolOf(b pgtype.Bool) *bool {
	if !b.Valid {
		return nil
	}
	return &b.Bool
}

// gatewayOf is the state of the Connection of r as a Notification gateway, nil when it is none.
func gatewayOf(r dbgen.GetConnectionRow) *GatewayState {
	if r.Type != TypeBridge || (!r.GatewayBrokenSince.Valid && !slices.Contains(bridge.StoredRoles(r.BridgeInfo),
		bridge.RoleGateway)) {
		return nil
	}
	g := &GatewayState{Reason: textOf(r.GatewayBrokenReason)}
	if r.GatewayBrokenSince.Valid {
		since := r.GatewayBrokenSince.Time.UTC()
		g.BrokenSince = &since
	}
	if r.GatewayNextProbeAt.Valid {
		next := r.GatewayNextProbeAt.Time.UTC()
		g.NextProbeAt = &next
	}
	return g
}

func storedToken(r dbgen.GetConnectionRow) keyring.StoredSecret {
	at := r.BotTokenUpdatedAt.UTC()
	return keyring.StoredSecret{Ciphertext: r.BotTokenCiphertext, KeyID: r.BotTokenKeyID.String, UpdatedAt: &at}
}

func storedHook(r dbgen.GetConnectionRow) keyring.StoredSecret {
	s := keyring.StoredSecret{Ciphertext: r.TelegramWebhookSecretCiphertext, KeyID: r.TelegramWebhookSecretKeyID.String}
	if r.TelegramWebhookSecretUpdatedAt.Valid {
		at := r.TelegramWebhookSecretUpdatedAt.Time.UTC()
		s.UpdatedAt = &at
	}
	return s
}

func storedPassword(r dbgen.GetConnectionRow) keyring.StoredSecret {
	s := keyring.StoredSecret{Ciphertext: r.ProxyPasswordCiphertext, KeyID: r.ProxyPasswordKeyID.String}
	if r.ProxyPasswordUpdatedAt.Valid {
		at := r.ProxyPasswordUpdatedAt.Time.UTC()
		s.UpdatedAt = &at
	}
	return s
}

// nameTaken turns the refusal of the unique index of the names into ErrNameTaken.
func nameTaken(err error) error {
	if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == uniqueViolation && pe.ConstraintName == nameIndex {
		return ErrNameTaken
	}
	return err
}

func timestamp(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func nonEmpty(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: s, Valid: true}
}

func textOf(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

func text(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}

func nullInt(v *int64) pgtype.Int8 {
	if v == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *v, Valid: true}
}

// TestBinding is read under the Connection lock. Address includes the regular
// dev route. Bot is a keyed binding to the value, independent of re-encryption.
// Bridge v1 identifies a bot by its token and returns no stable ID in info.
type TestBinding struct {
	ID, Version, ManagedByVersion int64
	PublicID, Name, Type          string
	BaseURL, Address              string
	Proxied                       bool
	Bot                           logging.Secret `json:"-"`
}

// TestClient keeps the exact client used for the interactive checks. None of
// these clients learn an identity or use the cache keyed by Connection version.
type TestClient struct {
	Mattermost *mattermost.Client
	Telegram   *telegram.Client
	Slack      *slack.Client
	Bridge     *bridge.Client
	// Mask removes a bot token echoed in the chat name by a messenger.
	Mask func(string) string
}

// MessageTestConnection reads the locked row again even for a recheck at
// the same revision. Only the initial check needs a client.
func (s *Service) MessageTestConnection(ctx context.Context, tx pgx.Tx, id, keyID string, build bool) (TestBinding, TestClient, error) {
	row, err := s.row(ctx, newQueries(tx), id)
	if err != nil {
		return TestBinding{}, TestClient{}, err
	}
	var c TestClient
	b, err := s.testBinding(row, keyID, &c)
	if err != nil || !build {
		return b, c, err
	}
	switch b.Type {
	case TypeMattermost:
		c.Mattermost, err = s.client(row)
	case TypeTelegram:
		c.Telegram, err = s.telegramClient(row)
	case TypeSlack:
		c.Slack, err = s.slackClient(row)
	case TypeBridge:
		c.Bridge, err = s.bridgeClient(row)
	}
	return b, c, err
}

func (s *Service) testBinding(row dbgen.GetConnectionRow, keyID string, c *TestClient) (TestBinding, error) {
	p, err := proxyconf.Parse(row.Proxy)
	if err != nil {
		return TestBinding{}, err
	}
	token, err := s.cfg.Keyring.OpenSecret(fieldBotToken, storedToken(row))
	if err != nil {
		return TestBinding{}, err
	}
	if token == "" {
		return TestBinding{}, errors.New("missing bot token")
	}
	c.Mask = func(name string) string { return strings.ReplaceAll(name, string(token), token.String()) }
	tag, err := s.cfg.Keyring.SignWith(keyring.PurposeMessageTestBot, keyID, []byte(token))
	if err != nil {
		return TestBinding{}, err
	}
	b := TestBinding{ID: row.ID, PublicID: row.PublicID, Name: row.Name, Type: row.Type, Version: row.Version,
		ManagedByVersion: row.ManagedByVersion, Proxied: p.Enabled, Bot: logging.Secret(tag)}
	var route func(string, logging.Secret) string
	switch row.Type {
	case TypeMattermost:
		b.BaseURL, route = row.MattermostServerUrl.String, s.cfg.MattermostRoute
	case TypeTelegram:
		b.BaseURL, route = row.TelegramBotApiBaseUrl.String, s.cfg.TelegramRoute
	case TypeBridge:
		b.BaseURL, route = row.BridgeBaseUrl.String, s.cfg.BridgeRoute
	case TypeSlack:
		b.BaseURL = slack.BaseURL
		if s.cfg.SlackRoute != nil {
			b.Address = s.cfg.SlackRoute(token)
		}
	default:
		return TestBinding{}, errors.New("unknown messenger")
	}
	if route != nil {
		b.Address = route(b.BaseURL, token)
	}
	if b.Address == "" {
		b.Address = b.BaseURL
	}
	return b, nil
}
