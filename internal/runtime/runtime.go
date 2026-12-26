// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package runtime wires the process: the server command, `muster migrate` and Muster inside `muster dev`. It owns the
// start-up order — settings, logger, the Keyring, connections and checks, migrations when enabled, the schema version
// check, the key canary and the start-up ensure steps (the partitions among them) under the migration lock, the
// replica key record, the listeners, then the Leader lock keeper, the clock skew check and the live updates — and the
// graceful shutdown on SIGTERM (C-02.FR-16).
package runtime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/muster-io/muster/internal/accountlinks"
	"github.com/muster-io/muster/internal/api"
	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	authdb "github.com/muster-io/muster/internal/auth/dbgen"
	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/buildinfo"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/config"
	"github.com/muster-io/muster/internal/connections"
	connectionsdb "github.com/muster-io/muster/internal/connections/dbgen"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	destinationsdb "github.com/muster-io/muster/internal/destinations/dbgen"
	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/escalation"
	"github.com/muster-io/muster/internal/gateways"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/heartbeat"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/integrations"
	integrationsdb "github.com/muster-io/muster/internal/integrations/dbgen"
	"github.com/muster-io/muster/internal/keyring"
	kdb "github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/leader"
	leaderdb "github.com/muster-io/muster/internal/leader/dbgen"
	"github.com/muster-io/muster/internal/links"
	"github.com/muster-io/muster/internal/live"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/maintenance"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/messagetests"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/notificationrules"
	"github.com/muster-io/muster/internal/oidc"
	oidcdb "github.com/muster-io/muster/internal/oidc/dbgen"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/outgoingheartbeat"
	"github.com/muster-io/muster/internal/partitions"
	"github.com/muster-io/muster/internal/requestlog"
	"github.com/muster-io/muster/internal/routing"
	routingdb "github.com/muster-io/muster/internal/routing/dbgen"
	"github.com/muster-io/muster/internal/schedules"
	"github.com/muster-io/muster/internal/server"
	"github.com/muster-io/muster/internal/slack"
	"github.com/muster-io/muster/internal/systemstatus"
	"github.com/muster-io/muster/internal/teams"
	teamsdb "github.com/muster-io/muster/internal/teams/dbgen"
	"github.com/muster-io/muster/internal/telegram"
	"github.com/muster-io/muster/internal/templates"
	"github.com/muster-io/muster/internal/timers"
	timersdb "github.com/muster-io/muster/internal/timers/dbgen"
	"github.com/muster-io/muster/internal/tokens"
	"github.com/muster-io/muster/internal/totp"
	"github.com/muster-io/muster/internal/users"
	usersdb "github.com/muster-io/muster/internal/users/dbgen"
	"github.com/muster-io/muster/internal/webhooks"
	"github.com/muster-io/muster/web"
)

// InfoRefreshInterval is how often muster_integration_info and muster_route_info are read again from the database
// besides the hints of changes, which repairs a refresh that failed.
const InfoRefreshInterval = time.Minute

// ShutdownGrace is process.shutdown_grace: from SIGTERM to exit, inside the chart's 30 s termination grace period.
const ShutdownGrace = 20 * time.Second

// Options are what the process gives the runtime.
type Options struct {
	// Environ is the environment in the form of os.Environ; only MUSTER_* variables are read.
	Environ []string
	// Stdout receives the log lines.
	Stdout io.Writer
	// Development is `muster dev`: the schema is migrated on start whatever MUSTER_MIGRATE_ON_START says, and the
	// published development key is accepted.
	Development bool

	// The fields below are replaced by tests.
	open             func(context.Context, config.Config) (database, error)
	grace            time.Duration
	serving          func(server.Addresses)
	keyRecordRefresh time.Duration
	// every makes the ticks of the Leader lock keeper, the clock skew check and the live updates.
	every func(time.Duration) (<-chan time.Time, func())
}

// database is what the runtime needs of internal/db; tests give a fake.
type database interface {
	Check(ctx context.Context, log *logging.Logger) error
	Migrate(ctx context.Context, log *logging.Logger) error
	CheckSchema(ctx context.Context, log *logging.Logger) error
	Ping(ctx context.Context) error
	RegisterMetrics()
	Close()
	WithMigrationLock(ctx context.Context, f func(context.Context) error) error
	KeyringStore() keyring.Store
	// KeyringStatus reads the Keyring status and KeyringRotation runs `muster secrets rotate-key`.
	KeyringStatus() keyring.StatusQueries
	KeyringRotation() keyring.RotationStore
	OrganizationStore() organization.Store
	UsersStore() users.Store
	AdminStore() users.AdminStore
	AuditReader() audit.ListQueries
	AuthStore() auth.Store
	TOTPStore() totp.Store
	SettingsStore() organization.SettingsStore
	OIDCStore() oidc.Store
	TokensStore() tokens.Store
	IntegrationsStore() integrations.Store
	RoutingStore() routing.Store
	// TeamsStore serves the Teams.
	TeamsStore() teams.Store
	// SchedulesStore serves the Schedules and IcalFeedsStore their personal iCal feeds.
	SchedulesStore() schedules.Store
	IcalFeedsStore() schedules.FeedStore
	// HeartbeatStore serves the Heartbeat endpoint and the Heartbeat check.
	HeartbeatStore() heartbeat.Store
	IngestStore() ingest.Store
	// ProcessStore serves Snapshot processing and the Alerts view; ClockStore the development clock.
	ProcessStore() ingest.ProcessStore
	// ReplayStore serves muster ingest replay.
	ReplayStore() ingest.ReplayStore
	ClockStore() devmode.ClockStore
	// GroupsStore serves the Alert Group lifecycle; TimersStore the timer worker.
	GroupsStore() groups.Store
	TimersStore() timers.Store
	// DeliveryStore serves delivery and its worker; DestinationsStore the reads of Destinations and DestinationsWriter
	// their changes.
	DeliveryStore() *delivery.Store
	// MessagesDB is the main pool that previews and dry runs of templates read, and that Mention settings are read
	// from; the Request log is written through it, outside any transaction of the request it records, and read and
	// pruned through it. LinksStore serves Lookup tables and Link rules.
	MessagesDB() messages.Pool
	LinksStore() links.Store
	MessageProfilesStore() messageprofiles.Store
	DestinationsStore() destinations.Store
	DestinationsWriter() destinations.Writer
	// WebhooksStore serves the outgoing webhooks and WebhooksWriter the changes of their secrets.
	WebhooksStore() webhooks.Store
	WebhooksWriter() webhooks.Writer
	// ConnectionsStore serves the Connections; AccountLinksDB is the main pool the Account links are kept in.
	ConnectionsStore() connections.Store
	AccountLinksDB() accountlinks.Pool
	// SessionListenConn opens a session connection for the LISTEN of the live-update hints.
	SessionListenConn(ctx context.Context) (db.ListenConn, error)
	// LeaderSession opens a session connection for the Leader lock; PartitionSession one for partition maintenance.
	LeaderSession(ctx context.Context) (leader.Session, error)
	PartitionSession(ctx context.Context) (partitions.Session, error)
	LeaderStore() leader.Store
	ReplicaPruner() keyring.Pruner
	AuthPruner() auth.PruneQueries
	UsersPruner() users.PruneQueries
	OIDCPruner() oidc.PruneQueries
	// OIDCClaimer claims the due background re-checks of OIDC users with lease.
	OIDCClaimer(lease db.Lease) oidc.Claimer
	// OIDCExpiryStore serves the OIDC client secret expiry check, OutgoingHeartbeatStore the outgoing heartbeat and
	// SystemStatusQueries the System status.
	OIDCExpiryStore() oidc.ExpiryStore
	OutgoingHeartbeatStore() outgoingheartbeat.Store
	SystemStatusQueries() systemstatus.Queries
	// Clock reads the database clock, for the clock skew check.
	Clock() rowQuerier
}

// pgDatabase is internal/db with the stores of the domain packages over its main pool.
type pgDatabase struct {
	*db.DB
}

func (d pgDatabase) KeyringStore() keyring.Store { return keyring.NewStore(d.Pool) }

func (d pgDatabase) KeyringStatus() keyring.StatusQueries { return keyring.NewStatusQueries(d.Pool) }

func (d pgDatabase) KeyringRotation() keyring.RotationStore { return keyring.NewRotationStore(d.Pool) }

func (d pgDatabase) OrganizationStore() organization.Store { return organization.NewStore(d.Pool) }

func (d pgDatabase) UsersStore() users.Store { return users.NewStore(d.Pool) }

func (d pgDatabase) AdminStore() users.AdminStore { return users.NewAdminStore(d.Pool) }

func (d pgDatabase) AuditReader() audit.ListQueries { return audit.NewListQueries(d.Pool) }

func (d pgDatabase) AuthStore() auth.Store { return auth.NewStore(d.Pool) }

func (d pgDatabase) TOTPStore() totp.Store { return totp.NewStore(d.Pool) }

func (d pgDatabase) SettingsStore() organization.SettingsStore {
	return organization.NewSettingsStore(d.Pool)
}

func (d pgDatabase) OIDCStore() oidc.Store { return oidc.NewStore(d.Pool) }

func (d pgDatabase) TokensStore() tokens.Store { return tokens.NewStore(d.Pool) }

func (d pgDatabase) IntegrationsStore() integrations.Store { return integrations.NewStore(d.Pool) }

func (d pgDatabase) RoutingStore() routing.Store { return routing.NewStore(d.Pool) }

func (d pgDatabase) TeamsStore() teams.Store { return teams.NewStore(d.Pool) }

func (d pgDatabase) SchedulesStore() schedules.Store { return schedules.NewStore(d.Pool) }

func (d pgDatabase) IcalFeedsStore() schedules.FeedStore { return schedules.NewFeedStore(d.Pool) }

func (d pgDatabase) HeartbeatStore() heartbeat.Store { return heartbeat.NewStore(d.Pool) }

func (d pgDatabase) IngestStore() ingest.Store { return ingest.NewStore(d.Pool) }

func (d pgDatabase) ProcessStore() ingest.ProcessStore { return ingest.NewProcessStore(d.Pool) }

func (d pgDatabase) ReplayStore() ingest.ReplayStore { return ingest.NewReplayStore(d.Pool) }

func (d pgDatabase) ClockStore() devmode.ClockStore { return devmode.NewClockStore(d.Pool) }

func (d pgDatabase) GroupsStore() groups.Store { return groups.NewStore(d.Pool) }

func (d pgDatabase) TimersStore() timers.Store { return timers.NewStore(d.Pool) }

func (d pgDatabase) DeliveryStore() *delivery.Store { return delivery.NewStore(d.Pool, d.Pool) }

func (d pgDatabase) MessagesDB() messages.Pool { return d.Pool }

func (d pgDatabase) MessageProfilesStore() messageprofiles.Store {
	return messageprofiles.NewStore(d.Pool)
}

func (d pgDatabase) LinksStore() links.Store { return links.NewStore(d.Pool) }

func (d pgDatabase) DestinationsStore() destinations.Store { return destinations.NewStore(d.Pool) }

func (d pgDatabase) DestinationsWriter() destinations.Writer { return destinations.NewWriter(d.Pool) }

func (d pgDatabase) WebhooksStore() webhooks.Store { return webhooks.NewStore(d.Pool) }

func (d pgDatabase) WebhooksWriter() webhooks.Writer { return webhooks.NewWriter(d.Pool) }

func (d pgDatabase) ConnectionsStore() connections.Store { return connections.NewStore(d.Pool) }

func (d pgDatabase) AccountLinksDB() accountlinks.Pool { return d.Pool }

func (d pgDatabase) LeaderSession(ctx context.Context) (leader.Session, error) {
	return leader.Dial(d.ConnectSession, leader.ServerBound)(ctx)
}

func (d pgDatabase) PartitionSession(ctx context.Context) (partitions.Session, error) {
	c, err := d.ConnectSession(ctx)
	if err != nil {
		return nil, err
	}
	if err := leader.BoundSession(ctx, c, leader.ServerBound); err != nil {
		_ = c.Close(ctx)
		return nil, err
	}
	return c, nil
}

func (d pgDatabase) LeaderStore() leader.Store { return leader.NewStore(d.Pool) }

func (d pgDatabase) ReplicaPruner() keyring.Pruner { return kdb.New(d.Pool) }

func (d pgDatabase) AuthPruner() auth.PruneQueries { return authdb.New(d.Pool) }

func (d pgDatabase) UsersPruner() users.PruneQueries { return usersdb.New(d.Pool) }

func (d pgDatabase) OIDCPruner() oidc.PruneQueries { return oidcdb.New(d.Pool) }

func (d pgDatabase) OIDCClaimer(lease db.Lease) oidc.Claimer { return oidc.NewClaimer(d.Pool, lease) }

func (d pgDatabase) OIDCExpiryStore() oidc.ExpiryStore { return oidc.NewExpiryStore(d.Pool) }

func (d pgDatabase) OutgoingHeartbeatStore() outgoingheartbeat.Store {
	return outgoingheartbeat.NewStore(d.Pool)
}

func (d pgDatabase) SystemStatusQueries() systemstatus.Queries {
	return systemstatus.NewQueries(d.Pool)
}

func (d pgDatabase) Clock() rowQuerier { return d.Pool }

func openDB(ctx context.Context, cfg config.Config) (database, error) {
	d, err := db.Open(ctx, cfg.Database, cfg.Session)
	if err != nil {
		return nil, err
	}
	return pgDatabase{d}, nil
}

// Run is the server: it starts in order and serves until ctx ends, then shuts down within the grace period and
// returns nil. A failure during startup or a listener that stops is returned; the caller exits non-zero.
func Run(ctx context.Context, opts Options) error {
	p, err := begin(ctx, opts)
	if errors.Is(err, errStopped) {
		return nil
	}
	if err != nil {
		return err
	}
	return p.serve(ctx)
}

// Migrate is `muster migrate`: settings, logger, the master keys, connections and checks, then the migrations under
// the migration lock. It refuses keys the server refuses, except the development key, which only the server command
// checks for. It takes no --actor (C-02.FR-15).
func Migrate(ctx context.Context, opts Options) error {
	cfg, log, err := setup(ctx, opts)
	if err != nil {
		return err
	}
	if _, err := loadKeyring(ctx, cfg, true); err != nil {
		return failed(ctx, log, err)
	}
	d, err := connect(ctx, opts, cfg, log)
	if err != nil {
		return err
	}
	defer d.Close()
	return failed(ctx, log, d.Migrate(ctx, log))
}

// PasswordReset is what `muster admin reset-password` asks for: the --actor name, the login and the new password.
type PasswordReset struct {
	Actor    string
	Login    string
	Password logging.Secret
}

// ResetPassword is `muster admin reset-password` (C-03.FR-11): settings, logger, connections and checks and the schema
// version check, then the reset of the account's password in the Organization, recorded in the Audit log with the
// --actor name. It returns the public_id of the account. It needs no master key: the Keyring is not opened.
func ResetPassword(ctx context.Context, opts Options, r PasswordReset) (string, error) {
	cfg, log, err := setup(ctx, opts)
	if err != nil {
		return "", err
	}
	d, err := connect(ctx, opts, cfg, log)
	if err != nil {
		return "", err
	}
	defer d.Close()
	if err := d.CheckSchema(ctx, log); err != nil {
		return "", failed(ctx, log, err)
	}
	org, err := d.OrganizationStore().GetOrganization(ctx)
	if err != nil {
		return "", failed(ctx, log, fmt.Errorf("read the organization: %w", err))
	}
	clocks, err := commandClocks(ctx, opts, d, log)
	if err != nil {
		return "", failed(ctx, log, err)
	}
	admin := users.NewAdmin(org.ID, d.AdminStore(), audit.NewWriter(log, clocks.Business), clocks.Business,
		cfg.PublicURL)
	return admin.ResetPassword(ctx, r.Actor, r.Login, string(r.Password))
}

// TOTPReset is what `muster admin reset-totp` asks for: the --actor name and the login.
type TOTPReset struct {
	Actor string
	Login string
}

// ResetTOTP is `muster admin reset-totp` (C-03.FR-11): settings, logger, connections and checks and the schema version
// check, then the removal of the account's TOTP and recovery codes in the Organization, which ends its sessions and
// is recorded in the Audit log with the --actor name. It returns the public_id of the account and whether it had
// TOTP. It needs no master key: the Keyring is not opened.
func ResetTOTP(ctx context.Context, opts Options, r TOTPReset) (string, bool, error) {
	cfg, log, err := setup(ctx, opts)
	if err != nil {
		return "", false, err
	}
	d, err := connect(ctx, opts, cfg, log)
	if err != nil {
		return "", false, err
	}
	defer d.Close()
	if err := d.CheckSchema(ctx, log); err != nil {
		return "", false, failed(ctx, log, err)
	}
	org, err := d.OrganizationStore().GetOrganization(ctx)
	if err != nil {
		return "", false, failed(ctx, log, fmt.Errorf("read the organization: %w", err))
	}
	clocks, err := commandClocks(ctx, opts, d, log)
	if err != nil {
		return "", false, failed(ctx, log, err)
	}
	factors := totp.New(org.ID, d.TOTPStore(), nil, audit.NewWriter(log, clocks.Business), clocks, nil)
	return factors.ResetByLogin(ctx, r.Actor, r.Login)
}

// IngestReplay is what `muster ingest replay` asks for: the period, as a duration and as given, the name of one
// Integration or empty for all, and the --actor name.
type IngestReplay struct {
	Since       time.Duration
	SinceText   string
	Integration string
	Actor       string
}

// ReplayIngest is `muster ingest replay` (C-06.FR-17, C-02.FR-15): settings, logger, connections and checks and the
// schema version check, then the Stored Snapshots of the period set back to pending in one transaction, recorded in
// the Audit log with the --actor name; the processing workers of the running replicas process them again. It needs no
// master key: the Keyring is not opened.
func ReplayIngest(ctx context.Context, opts Options, r IngestReplay) (ingest.Replayed, error) {
	cfg, log, err := setup(ctx, opts)
	if err != nil {
		return ingest.Replayed{}, err
	}
	d, err := connect(ctx, opts, cfg, log)
	if err != nil {
		return ingest.Replayed{}, err
	}
	defer d.Close()
	if err := d.CheckSchema(ctx, log); err != nil {
		return ingest.Replayed{}, failed(ctx, log, err)
	}
	org, err := d.OrganizationStore().GetOrganization(ctx)
	if err != nil {
		return ingest.Replayed{}, failed(ctx, log, fmt.Errorf("read the organization: %w", err))
	}
	clocks, err := commandClocks(ctx, opts, d, log)
	if err != nil {
		return ingest.Replayed{}, failed(ctx, log, err)
	}
	replayer := ingest.Replayer{OrgID: org.ID, Store: d.ReplayStore(), Audit: audit.NewWriter(log, clocks.Business),
		Log: log, Business: clocks.Business}
	return replayer.Replay(ctx, ingest.Replay{Since: r.Since, SinceText: r.SinceText, Integration: r.Integration,
		Actor: r.Actor})
}

// KeyRotation is what `muster secrets rotate-key` asks for: the id of the key to activate and the --actor name.
type KeyRotation struct {
	KeyID string
	Actor string
}

// RotateKey is `muster secrets rotate-key` (C-20.FR-7, C-02.FR-15): settings, logger, the master keys — refused as the
// server refuses them — connections and checks and the schema version check, then, under the migration lock, the
// key canary check and the activation of the key (keyring.Rotation). The refusals — a key this process does not hold
// (keyring.ErrKeyNotHeld) and live replicas that lack it (*keyring.ReplicasLackKeyError) — are returned as they are.
// The command renders nothing: the Leader of the running replicas re-renders the open Root messages.
func RotateKey(ctx context.Context, opts Options, r KeyRotation) (keyring.Rotated, error) {
	cfg, log, err := setup(ctx, opts)
	if err != nil {
		return keyring.Rotated{}, err
	}
	k, err := loadKeyring(ctx, cfg, opts.Development)
	if err != nil {
		return keyring.Rotated{}, failed(ctx, log, err)
	}
	d, err := connect(ctx, opts, cfg, log)
	if err != nil {
		return keyring.Rotated{}, err
	}
	defer d.Close()
	if err := d.CheckSchema(ctx, log); err != nil {
		return keyring.Rotated{}, failed(ctx, log, err)
	}
	clocks, err := commandClocks(ctx, opts, d, log)
	if err != nil {
		return keyring.Rotated{}, failed(ctx, log, err)
	}
	var out keyring.Rotated
	err = d.WithMigrationLock(ctx, func(ctx context.Context) error {
		row, err := d.KeyringStore().GetKeyringState(ctx)
		if err != nil {
			return fmt.Errorf("read the key canary: %w", err)
		}
		if err := k.Open(ctx, log, keyring.State{ActiveKeyID: row.ActiveKeyID, CanaryKeyID: row.CanaryKeyID,
			Canary: row.CanaryCiphertext}); err != nil {
			return err
		}
		out, err = keyring.Rotation{Store: d.KeyringRotation(), Keys: k, Audit: audit.NewWriter(log, clocks.Business),
			Log: log, Business: clocks.Business, Real: clocks.Real}.Activate(ctx, r.KeyID, r.Actor)
		return err
	})
	if _, lacking := errors.AsType[*keyring.ReplicasLackKeyError](err); lacking || errors.Is(err, keyring.ErrKeyNotHeld) {
		return keyring.Rotated{}, err
	}
	if err != nil {
		return keyring.Rotated{}, failed(ctx, log, err)
	}
	return out, nil
}

// commandClocks are the clocks of a subcommand: under `muster dev` the business clock runs on the development clock
// that the replicas of the database share, so that what the command writes agrees with them.
func commandClocks(ctx context.Context, opts Options, d database, log *logging.Logger) (clock.Clocks, error) {
	clocks, business := clock.System()
	if !opts.Development {
		return clocks, nil
	}
	dev := devmode.NewClock(d.ClockStore(), business, func(context.Context, time.Time) error { return nil }, nil)
	if err := dev.Load(ctx); err != nil {
		return clocks, err
	}
	log.Log(ctx, logging.DevClockLoaded, logging.F("offset_seconds", dev.OffsetSeconds()))
	return clocks, nil
}

type process struct {
	opts         Options
	cfg          config.Config
	log          *logging.Logger
	db           database
	clocks       clock.Clocks
	keyring      *keyring.Keyring
	replica      *keyring.Recorder
	partitions   *partitions.Maintainer
	keeper       *leader.Keeper
	api          http.Handler
	messageTests *messagetests.Service
	// hub, notices and listener carry the live-update hints to the streams of this replica.
	hub      *live.Hub
	notices  *live.Notices
	listener *db.Listener
	// orgID and signIn are the Organization and its OIDC service, for the background re-checks.
	orgID  int64
	signIn *oidc.Service
	// policies is the Organization's outbound address policy as this replica caches it for every outbound client;
	// a notification on organization.OutboundPolicyChannel drops it.
	policies *organization.OutboundPolicies
	// integrations and snapshots serve ingestion on the ingest listener besides the API, and signals the Heartbeat
	// endpoint; worker processes the Stored Snapshots, and scanner runs the Leader's Stale scan.
	integrations *integrations.Service
	// routes holds the Routes, and router routes the newly firing Alerts of processing with them.
	routes *routing.Service
	router *routing.Router
	// teams holds the Teams, which own Routes and Destinations.
	teams *teams.Service
	// maintenance holds the Maintenance windows (C-34), kept in the main pool, whose timers start and end them and
	// which the deletion of their Integration, Route or Team closes.
	maintenance *maintenance.Service
	// schedules holds the Schedules of the Teams, and icalFeeds the personal iCal feeds of their On-call times.
	schedules *schedules.Service
	// chains holds the Escalation chains (C-32), kept in the main pool, and chainRuns their runs on Alert Groups.
	chains    *escalation.Service
	chainRuns *escalation.Runs
	// pages makes the Pages of the steps, and ruleRuns runs the Notification rules of the people they Page (C-31.FR-3).
	pages     *escalation.Pages
	ruleRuns  *notificationrules.Runs
	icalFeeds *schedules.Feeds
	snapshots *ingest.Service
	signals   *heartbeat.Service
	worker    *ingest.Worker
	scanner   *ingest.Processor
	// groups is the Alert Group lifecycle, which groups the Alerts after routing, timers fires its timers, and openUpdates
	// applies the changes of configuration that reach the open Alert Groups (C-26.FR-9).
	groups      *groups.Service
	timers      *timers.Worker
	openUpdates *groups.UpdateWorker
	// delivery is the delivery of the Organization, which the dispatcher's re-render step fills, and deliverer the
	// delivery worker of this replica; destinations reads the Destinations, and connections holds the Connections
	// that the Mattermost adapter posts through.
	delivery     *delivery.Service
	deliverer    *delivery.Worker
	renderer     *messages.Renderer
	mentions     *mentions.Service
	destinations *destinations.Service
	testRuns     *destinations.TestRuns
	chainPlays   *escalation.Player
	webhooks     *webhooks.Service
	// requests sends the requests of outgoing webhooks in both modes, renders the Desired state of the template mode
	// and previews request templates.
	requests *webhooks.Adapter
	// requestLog records the requests of the Connections and the outgoing webhooks (C-23.FR-1).
	requestLog  *requestlog.Writer
	sandbox     *templates.Sandbox
	connections *connections.Service
	// interactive is the interactive path and roles the Permissions of each Role, which the callback of Mattermost
	// button presses answers through and runs Commands with.
	interactive *delivery.Interactive
	roles       auth.Roles
	// links are the Account links, which map the presses of both messengers to their Users.
	links *accountlinks.Service
	// gatewayContacts are the contacts of people at the Notification gateways, whose codes go through the gateway on
	// the interactive path (C-30.FR-3).
	gatewayContacts *gateways.Service
	// calls queues the calls through Notification gateways and gatewaySender sends them, on every replica (C-30.FR-4).
	calls         *gateways.Calls
	gatewaySender *gateways.Sender
	// gatewayBroken keeps the Broken state of the Notification gateways: the sender breaks and probes them, a
	// Connection check ends the state, and the Leader exports its gauge (C-30.FR-8).
	gatewayBroken *gateways.Broken
	// mattermost, telegram, bridge and slack are the adapters of the messenger Destinations, which the delivery worker
	// and the Destination tests share; testPresses connect the bot's press of a Mattermost test message, reported by
	// the callback of any replica, with the test that waits for it; runPresses record the presses on the Test messages
	// of the step-by-step tests that the interactive path of each messenger receives (C-42.FR-5).
	mattermost  *mattermost.Adapter
	telegram    *telegram.Adapter
	bridge      *bridge.Adapter
	slack       *slack.Adapter
	testPresses *mattermost.PressWaits
	runPresses  *destinations.TestPresses
	// updates routes the updates of Telegram Connections, from the Leader's poller or the webhook endpoint, and poller
	// is the long polling the Leader task telegram_polling runs.
	updates *telegram.Router
	poller  *telegram.Poller
	// bridgeEvents handles the events of Bridge Connections, from the Leader's bridgePoller in poll mode or the push
	// callback of the ingest listener; bridgePoller is the polling the Leader task bridge_polling runs.
	bridgeEvents *bridge.Events
	bridgePoller *bridge.Poller
	// slackPresses handles the presses of Slack Connections, from the callback of the ingest listener in http mode
	// and from the Leader's Socket Mode connections, one semaphore of slack.parallel_presses for the process.
	slackPresses *slack.Presses
	// slackSockets are the Socket Mode connections that the Leader task slack_socket_mode holds; their presses go to
	// slackPresses in the process's context, as the callback's do.
	slackSockets *slack.Sockets
	// devClock is the development clock of `muster dev`, nil outside development mode; clockMoved wakes the
	// Leader's Heartbeat check and Stale scan when it moves.
	devClock   *devmode.Clock
	clockMoved *leader.Wakes
	// keyringChanged wakes the Leader's re-render after a rotation when a key was activated.
	keyringChanged *leader.Wakes
}

func setup(ctx context.Context, opts Options) (config.Config, *logging.Logger, error) {
	cfg, err := config.Load(opts.Environ)
	if err != nil {
		return config.Config{}, nil, err
	}
	log := logging.New(opts.Stdout, cfg.LogLevel)
	log.CaptureStdlib(ctx)
	log.Log(ctx, logging.ProcessStarted, logging.F("version", buildinfo.Version), logging.F("commit", buildinfo.Commit))
	for _, c := range cfg.Conflicts {
		log.Log(ctx, logging.DatabaseSettingsConflict, logging.F("used", c.Used), logging.F("ignored", c.Ignored))
	}
	return cfg, log, nil
}

func loadKeyring(ctx context.Context, cfg config.Config, allowDevelopmentKey bool) (*keyring.Keyring, error) {
	return keyring.Load(ctx, keyring.Env{Keys: cfg.SecretKeys, Source: cfg.SecretKeysSource}, allowDevelopmentKey)
}

func connect(ctx context.Context, opts Options, cfg config.Config, log *logging.Logger) (database, error) {
	open := opts.open
	if open == nil {
		open = openDB
	}
	d, err := open(ctx, cfg)
	if err != nil {
		return nil, failed(ctx, log, err)
	}
	if err := d.Check(ctx, log); err != nil {
		d.Close()
		return nil, failed(ctx, log, err)
	}
	return d, nil
}

// begin runs the start-up order up to the listeners.
func begin(ctx context.Context, opts Options) (*process, error) {
	cfg, log, err := setup(ctx, opts)
	if err != nil {
		return nil, err
	}
	if !config.SecureContext(cfg.PublicURL) {
		log.Log(ctx, logging.PublicURLInsecure, logging.F("host", cfg.PublicURL.Host))
	}
	// Development mode accepts the published development key: muster dev, also with --replica.
	k, err := loadKeyring(ctx, cfg, opts.Development)
	if err != nil {
		return nil, failed(ctx, log, err)
	}
	d, err := connect(ctx, opts, cfg, log)
	if err != nil {
		return nil, err
	}
	if cfg.MigrateOnStart || opts.Development {
		if err := d.Migrate(ctx, log); err != nil {
			d.Close()
			return nil, failed(ctx, log, err)
		}
	}
	if err := d.CheckSchema(ctx, log); err != nil {
		d.Close()
		return nil, failed(ctx, log, err)
	}
	clocks, business := clock.System()
	p := &process{opts: opts, cfg: cfg, log: log, db: d, clocks: clocks, keyring: k, keyringChanged: &leader.Wakes{}}
	p.partitions = partitions.New(d.PartitionSession, clocks.Business, log)
	p.worker = &ingest.Worker{Log: log, Real: clocks.Real}
	p.timers = &timers.Worker{Log: log}
	p.openUpdates = &groups.UpdateWorker{Log: log}
	p.deliverer = &delivery.Worker{Log: log}
	p.gatewaySender = &gateways.Sender{Log: log}
	p.gatewayBroken = &gateways.Broken{Log: log}
	if opts.Development {
		// The development clock comes before anything reads the business clock, the partitions among them. A move
		// wakes the processing worker, the timer worker, the open Alert Group update worker and the delivery worker,
		// which re-read their due times at the new time.
		p.devClock = devmode.NewClock(d.ClockStore(), business, func(ctx context.Context, at time.Time) error {
			return partitions.New(d.PartitionSession, clock.NewManual(at), log).Maintain(ctx)
		}, p.worker.Wake, p.timers.Wake, p.openUpdates.Wake, p.deliverer.Wake, p.gatewaySender.Wake)
		if err := p.devClock.Load(ctx); err != nil {
			d.Close()
			return nil, failed(ctx, log, err)
		}
		p.clockMoved = &leader.Wakes{}
		log.Log(ctx, logging.DevClockLoaded, logging.F("offset_seconds", p.devClock.OffsetSeconds()))
	}
	if err := p.bootstrap(ctx); err != nil {
		d.Close()
		return nil, failed(ctx, log, err)
	}
	if p.api, err = p.newAPI(ctx); err != nil {
		d.Close()
		return nil, failed(ctx, log, err)
	}
	if err := p.startReplica(ctx); err != nil {
		d.Close()
		return nil, failed(ctx, log, err)
	}
	p.configureWorker()
	return p, nil
}

// onHint handles a change hint of the listener: it forwards it to the live-update streams of this replica and
// refreshes what the change concerns. A change of a Destination or a Connection, whose limiter may have been raised,
// also wakes the delivery worker, which may sleep until a token its memo of refused limiters waits for, and whose
// round reads them again by the current limits.
func (p *process) onHint(h db.Hint) {
	p.hub.Receive(h)
	switch h.Type {
	case integrations.Hint:
		p.integrations.InfoChanged()
	case routing.Hint:
		p.router.Invalidate()
		p.routes.InfoChanged()
	case destinations.Hint:
		p.destinations.InfoChanged()
		p.deliverer.Wake()
	case teams.Hint:
		p.teams.InfoChanged()
	case schedules.Hint:
		p.schedules.InfoChanged()
	case escalation.Hint:
		p.chains.InfoChanged()
	case connections.Hint:
		p.poller.Wake()
		p.bridgePoller.Wake()
		p.slackSockets.Wake()
		p.deliverer.Wake()
	}
}

// serve starts the listeners and serves until ctx ends or a listener stops.
func (p *process) serve(ctx context.Context) error {
	defer p.db.Close()
	p.db.RegisterMetrics()
	// The Slack presses that the callback answered 200, and those whose envelope the Leader's socket confirmed, outlive
	// their requests and the Leader in a context of their own, which the start of a shutdown does not end, and the end
	// of its grace period does (drainSlackPresses).
	presses, endPresses := context.WithCancelCause(context.WithoutCancel(ctx))
	defer endPresses(nil)
	p.slackSockets.Base = presses
	p.keeper = p.newKeeper()
	leader.Register(p.keeper)
	health := server.NewHealth(p.db.Ping)
	// Requests keep their context through the shutdown, so that the drain lets them finish.
	srv, err := server.Start(context.WithoutCancel(ctx), server.Addresses{
		App: p.cfg.ListenApp, Ingest: p.cfg.ListenIngest, Internal: p.cfg.ListenInternal,
	}, server.Handlers{
		App: server.App(p.api, api.NewIcalHandler(p.icalFeeds, p.log), web.Dist(),
			p.cfg.PublicURL.Scheme == "https"),
		Ingest: server.Ingest(ingest.NewHandler(ingest.HandlerConfig{
			Auth: p.integrations, Snapshots: p.snapshots, Log: p.log, Real: p.clocks.Real,
			TrustedProxies: p.cfg.TrustedProxies,
		}), heartbeat.NewHandler(heartbeat.HandlerConfig{
			Auth: p.integrations, Signals: p.signals, Log: p.log, TrustedProxies: p.cfg.TrustedProxies,
		}), p.callbacks(presses)),
		Internal: p.internalHandler(health),
	})
	if err != nil {
		p.stopReplica(ctx)
		return failed(ctx, p.log, err)
	}
	addrs := srv.Addrs()
	p.log.Log(ctx, logging.ListenersStarted, logging.F("app", addrs.App), logging.F("ingest", addrs.Ingest),
		logging.F("internal", addrs.Internal))
	if p.opts.serving != nil {
		p.opts.serving(addrs)
	}

	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	keys := make(chan error, 1)
	go func() { keys <- p.watchKeys(watchCtx) }()
	stopWork := p.startWork(ctx)

	grace := cmp.Or(p.opts.grace, ShutdownGrace)
	var stopped error
	watching := true
	select {
	case <-ctx.Done():
	case stopped = <-srv.Errors():
		p.log.Log(ctx, logging.ListenerFailed, logging.F("listener", listenerOf(stopped)),
			logging.F("error", stopped.Error()))
	case stopped = <-keys:
		// The watch logged active_key_not_held; it ends without an error only when ctx ended.
		watching = false
	}
	// When ctx ends, the select takes either its Done or the key watch that ended with it; both are a requested
	// shutdown.
	if stopped == nil {
		p.log.Log(ctx, logging.ShutdownRequested, logging.F("grace_seconds", grace.Seconds()))
	}
	stopWatch()
	// The grace period counts from here: stopping the Leader work, the replica record and the drain all fit in it.
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()
	if watching {
		// A key watch that stopped the replica just as ctx ended still decides the exit.
		if err := <-keys; errors.Is(err, keyring.ErrKeyMismatch) {
			stopped = err
		}
	}
	// The Leader tasks stop and the lock goes at once, so that another replica takes over without waiting for a bound.
	stopWork(shutdownCtx)
	// The record goes before the drain, so that a refresh never writes it back.
	p.stopReplica(ctx)
	health.ShuttingDown()
	// Workers that later stories register stop claiming here and finish or release their rows within the grace.
	drained := srv.Shutdown(shutdownCtx) == nil
	// No callback hands over a press any more, and the Leader's sockets closed with the Leader work: the Slack presses
	// still being handled finish within the grace, before the pool closes.
	if !drainSlackPresses(shutdownCtx, p.slackPresses, endPresses) {
		drained = false
	}
	if !drained {
		p.log.Log(ctx, logging.ShutdownGraceExceeded, logging.F("grace_seconds", grace.Seconds()))
	}
	if stopped != nil {
		return stopped
	}
	p.log.Log(ctx, logging.ProcessStopped)
	return nil
}

// messengerAdapters makes the adapters of the Mattermost, Telegram, Bridge and Slack Destinations once, over the
// Connections, with the public and ingest addresses of the configuration: the delivery worker and the Destination tests
// share them.
func (p *process) messengerAdapters() {
	if p.mattermost == nil {
		p.mattermost = &mattermost.Adapter{Targets: p.connections, Conns: p.connections, PublicURL: p.cfg.PublicURL.String(),
			IngestURL: p.cfg.IngestURL.String(), Version: buildinfo.Version, Keys: p.keyring}
	}
	if p.telegram == nil {
		p.telegram = &telegram.Adapter{Targets: p.connections, Clock: p.clocks.Real, Conns: p.connections, Holds: p.delivery}
	}
	if p.bridge == nil {
		p.bridge = &bridge.Adapter{Targets: p.connections, Log: p.log}
	}
	if p.slack == nil {
		p.slack = &slack.Adapter{Targets: p.connections, Conns: p.connections, Version: buildinfo.Version}
	}
}

// Callbacks is the callback mux of the ingest listener: the button presses of Mattermost Connections (C-13.FR-4), on
// every method, since the callback answers each request 200 with an empty JSON object; the webhook of Telegram
// Connections in the webhook update mode (C-14.FR-1), on POST; the events of Bridge Connections in push mode
// (bridgeEvent, C-22.FR-11), on POST; and the presses of Slack Connections in http mode (slackInteraction, C-24.FR-9),
// on POST. The API's request validation never sees them: each handler decides every answer. Each of the four
// callbacks is wrapped by requestlog.Inbound, which hands to rec, timed on realClock, every request its handler
// annotates with a known Connection, refused ones included, once the answer is sent (C-23.FR-1).
func Callbacks(rec requestlog.InboundRecorder, realClock clock.Clock, mm mattermost.CallbackConfig,
	tg telegram.WebhookConfig, br bridge.PushConfig, sl slack.CallbackConfig) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(mattermost.CallbackPattern,
		requestlog.Inbound(rec, realClock, requestlog.OperationPress, mattermost.NewCallback(mm)))
	mux.Handle(telegram.WebhookPattern,
		requestlog.Inbound(rec, realClock, requestlog.OperationUpdate, telegram.NewWebhook(tg)))
	mux.Handle(bridge.PushPattern, requestlog.Inbound(rec, realClock, requestlog.OperationPush, bridge.NewPush(br)))
	mux.Handle(slack.CallbackPattern,
		requestlog.Inbound(rec, realClock, requestlog.OperationInteractive, slack.NewCallback(sl)))
	return mux
}

// callbacks is Callbacks with the services of the process. A Slack press confirmed by its callback is handled in
// presses, a context of the process that the start of a shutdown does not end, so that the shutdown drains the press
// within its grace period and ends presses only when that is over (drainSlackPresses).
func (p *process) callbacks(presses context.Context) http.Handler {
	return Callbacks(p.requestLog, p.clocks.Real, mattermost.CallbackConfig{
		Connections: p.connections, Bindings: p.delivery, Links: p.links,
		Commands: p.groups, Roles: p.roles, Keys: p.keyring, Refresh: p.delivery, Path: p.interactive,
		Business: p.clocks.Business, PublicURL: p.cfg.PublicURL.String(), BodyLimit: ingest.BodyLimit,
		TestPresses: p.testPresses, RunPresses: p.runPresses, Log: p.log},
		telegram.WebhookConfig{Connections: p.connections, Router: p.updates, Outages: p.connections,
			Clock: p.clocks.Business, BodyLimit: ingest.BodyLimit, Log: p.log},
		bridge.PushConfig{Connections: p.connections, Events: p.bridgeEvents, Real: p.clocks.Real, Log: p.log},
		slack.CallbackConfig{Connections: p.connections, Presses: p.slackPresses, Real: p.clocks.Real,
			Base: presses, Log: p.log})
}

// pressesEnd bounds the wait for the Slack presses whose context the end of the grace period ended: a cancelled wait
// for a slot, query or call returns at once, so that this only lets them log that they failed before the pool closes.
const pressesEnd = time.Second

// errGraceEnded is why the Slack presses still being handled at the end of the shutdown's grace period fail.
var errGraceEnded = errors.New("the grace period of the shutdown ended")

// drainSlackPresses waits until the Slack presses handed to presses have ended, within the grace period of shutdown,
// and reports whether they did. When the grace period ends first, end ends their context with errGraceEnded, so that
// each press still waiting for a slot or running ends as failed, unanswered, and they are waited for pressesEnd more at
// most.
func drainSlackPresses(shutdown context.Context, presses *slack.Presses, end context.CancelCauseFunc) bool {
	if presses.Wait(shutdown) == nil {
		return true
	}
	end(errGraceEnded)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(shutdown), pressesEnd)
	defer cancel()
	_ = presses.Wait(ctx)
	return false
}

// internalHandler serves health and metrics, and in development mode the development clock and the hook that queues
// calls through a Notification gateway.
func (p *process) internalHandler(health *server.Health) http.Handler {
	internal := server.Internal(health, metrics.Handler(p.keeper.Leading))
	if p.devClock == nil {
		return internal
	}
	mux := http.NewServeMux()
	mux.Handle(devmode.ClockPath, p.devClock.Handler())
	store := gateways.NewCallStore(p.db.AccountLinksDB())
	mux.Handle(devmode.GatewayCallsPath, devmode.GatewayCallsHandler(func(ctx context.Context, user, gateway string,
		groups []string) error {
		return p.calls.DevPage(ctx, store, user, gateway, groups)
	}, gateways.ErrNoPage))
	mux.Handle("/", internal)
	return mux
}

func listenerOf(err error) string {
	if le, ok := errors.AsType[*server.ListenerError](err); ok {
		return le.Listener
	}
	return "unknown"
}

// errStopped is a startup that SIGTERM or an interrupt ended; the server then exits 0.
var errStopped = errors.New("stopped by a signal during startup")

// failed logs startup_failed for err and returns it; when ctx ended first, a signal stopped the startup and failed
// logs the shutdown instead and returns errStopped.
func failed(ctx context.Context, log *logging.Logger, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		log.Log(ctx, logging.ShutdownRequested, logging.F("grace_seconds", ShutdownGrace.Seconds()))
		log.Log(ctx, logging.ProcessStopped)
		return errStopped
	}
	log.Log(ctx, logging.StartupFailed, logging.F("error", err.Error()))
	return err
}

// newAPI builds the API of the app listener for the Organization, with the Roles loaded from role_permissions.
func (p *process) newAPI(ctx context.Context) (http.Handler, error) {
	orgID, err := p.organizationID(ctx)
	if err != nil {
		return nil, err
	}
	authStore := p.db.AuthStore()
	roles, err := auth.LoadRoles(ctx, authStore)
	if err != nil {
		return nil, err
	}
	w := audit.NewWriter(p.log, p.clocks.Business)
	sessions := auth.NewService(orgID, authStore, p.keyring, w, p.clocks.Business, roles)
	factors := totp.New(orgID, p.db.TOTPStore(), p.keyring, w, p.clocks, sessions)
	sessions.UseSecondFactor(factors)
	p.hub = live.NewHub(orgID, sessions.LiveSessions)
	leaderStore := p.db.LeaderStore()
	p.notices = live.NewNotices(func(ctx context.Context, now time.Time) ([]organization.Notice, error) {
		return leader.Notices(ctx, leaderStore, now)
	}, p.clocks.Business, p.hub, p.log)
	p.listener = db.NewListener(p.db.SessionListenConn, p.log)
	p.policies = organization.NewOutboundPolicies(p.db.OrganizationStore(), orgID, p.clocks.Real)
	// The Maintenance windows are kept in the main pool (C-34), their state read at the business clock; the deletion of
	// an Integration, a Route or a Team closes or deletes its windows in its transaction (C-34.FR-3).
	p.maintenance = maintenance.New(maintenance.Config{OrgID: orgID, Store: maintenance.NewStore(p.db.AccountLinksDB()),
		Audit: w, Business: p.clocks.Business})
	p.teams = teams.New(teams.Config{OrgID: orgID, Store: p.db.TeamsStore(), Audit: w, Business: p.clocks.Business,
		Windows: windowCloser[teamsdb.DBTX]{windows: p.maintenance, objectType: maintenance.ObjectTeam}})
	// Every OIDC sign-in, link and successful re-check follows the identity provider entries of the Teams (C-25.FR-4).
	signIn := oidc.NewService(oidc.Config{
		OrgID: orgID, Store: p.db.OIDCStore(), Keyring: p.keyring, Audit: w, Clocks: p.clocks, Log: p.log,
		Sessions: sessions, PublicURL: p.cfg.PublicURL, Membership: p.teams,
		Network: oidc.Network{
			Policy: p.policies,
			Log:    p.log, Real: p.clocks.Real,
		},
	})
	p.orgID, p.signIn = orgID, signIn
	p.integrations = integrations.New(integrations.Config{
		OrgID: orgID, Store: p.db.IntegrationsStore(), Audit: w, Business: p.clocks.Business, IngestURL: p.cfg.IngestURL,
		RunbookBase: p.cfg.RunbookBaseURL.String(),
		Windows: windowCloser[integrationsdb.DBTX]{windows: p.maintenance,
			objectType: maintenance.ObjectIntegration},
	})
	p.snapshots = ingest.New(orgID, p.db.IngestStore(), p.clocks.Business)
	p.signals = heartbeat.New(heartbeat.Config{OrgID: orgID, Store: p.db.HeartbeatStore(), Business: p.clocks.Business,
		Log: p.log, RunbookBase: p.cfg.RunbookBaseURL.String()})
	alerts := ingest.NewAlertsView(orgID, p.db.ProcessStore(), p.clocks.Business)
	p.router = routing.NewRouter(orgID)
	p.routes = routing.New(routing.Config{OrgID: orgID, Store: p.db.RoutingStore(), Audit: w,
		Business: p.clocks.Business, Real: p.clocks.Real, Router: p.router, Snapshots: p.snapshots, Log: p.log,
		Windows: windowCloser[routingdb.DBTX]{windows: p.maintenance, objectType: maintenance.ObjectRoute}})
	p.schedules = schedules.New(schedules.Config{OrgID: orgID, Store: p.db.SchedulesStore(), Audit: w,
		Business: p.clocks.Business})
	p.icalFeeds = schedules.NewFeeds(schedules.FeedsConfig{OrgID: orgID, Store: p.db.IcalFeedsStore(), Audit: w,
		Business: p.clocks.Business, Schedules: p.schedules, PublicURL: p.cfg.PublicURL.String()})
	p.chains = escalation.New(escalation.Config{OrgID: orgID, Store: escalation.NewStore(p.db.AccountLinksDB()),
		Audit: w, Business: p.clocks.Business})
	p.groups = groups.New(groups.Config{OrgID: orgID, Store: p.db.GroupsStore(), Audit: w,
		CapturePresentations: true,
		Business:             p.clocks.Business, Real: p.clocks.Real, Log: p.log,
		Restamp: func(ctx context.Context, tx groups.DBTX, alertIDs []int64, routeID int64) error {
			return routing.RestampAlerts(ctx, tx, orgID, alertIDs, routeID)
		}})
	// Lookup tables and Link rules give every Alert Group its links (C-12.FR-9); Mention entries name users by their
	// Account links (C-12.FR-8, FR-12), Teams by their Team mentions and the On-call by the Teams' main Schedules on the
	// business clock (C-28.FR-3), which mentions imports neither for (ADR-0016).
	linkService := links.New(links.Config{OrgID: orgID, Store: p.db.LinksStore(), Audit: w, Business: p.clocks.Business,
		Real: p.clocks.Real, PublicURL: p.cfg.PublicURL.String(), Log: p.log})
	p.mentions = mentions.New(orgID, p.db.MessagesDB())
	p.mentions.Wire(p.schedules, p.teams, p.clocks.Business)
	p.groups.SetLinks(linkService.ForGroup)
	// Messages are rendered in the sandbox, with the buttons signed by the Keyring (C-12, ADR-0012); Route templates
	// are dry-run on save.
	p.renderer = messages.New(messages.Config{OrgID: orgID, DB: p.db.MessagesDB(), PublicURL: p.cfg.PublicURL.String(),
		Business: p.clocks.Business, Real: p.clocks.Real, Keys: p.keyring, Log: p.log,
		RunbookBase: p.cfg.RunbookBaseURL.String(), Links: linkService, Names: p.mentions})
	p.routes.SetTemplates(routing.TemplateHooks{Check: p.renderer.CheckTemplate,
		Saved: func(ctx context.Context, tx routingdb.DBTX, routeID int64, publicID string, kinds []string) error {
			return p.renderer.TemplateSaved(ctx, tx, routeID, publicID, kinds)
		}})
	// Outgoing webhooks keep their Secrets and Signing secrets through the Keyring and render their request templates in
	// the sandbox (C-15, ADR-0011, ADR-0012); the bodies of their events are rendered when the events are queued.
	p.sandbox = templates.New(p.clocks.Business, p.clocks.Real)
	// The requests of the Connections and the outgoing webhooks are recorded in the Request log, one INSERT on the main
	// pool after each attempt, and the requests that reach the callbacks of the Connections (C-23.FR-1, FR-4); OIDC, the
	// outgoing heartbeat, muster doctor and muster bridge check build their clients without it.
	p.requestLog = requestlog.NewWriter(requestlog.Config{OrgID: orgID, DB: p.db.MessagesDB(),
		Business: p.clocks.Business, Log: p.log})
	p.webhooks = webhooks.New(orgID, webhooks.Config{Store: p.db.WebhooksStore(), Writer: p.db.WebhooksWriter(),
		Keyring: p.keyring, Audit: w, Business: p.clocks.Business, PublicURL: p.cfg.PublicURL.String()})
	p.requests = &webhooks.Adapter{Service: p.webhooks, Sandbox: p.sandbox,
		Network: webhooks.Network{Policy: p.policies, Log: p.log, Real: p.clocks.Real, Recorder: p.requestLog}}
	p.renderer.SetRequests(p.requests)
	// The dispatcher's re-render step sets the Desired state of each Root message — the rendered "update" request of an
	// outgoing webhook in the template mode — and queues the events of outgoing webhooks (ADR-0005).
	p.delivery = delivery.New(delivery.Config{OrgID: orgID, Store: p.db.DeliveryStore(), Business: p.clocks.Business,
		Renderer: delivery.MessageRenderer{Renderer: p.renderer}, Log: p.log,
		ProfileTarget: func(d delivery.Destination) messages.ProfileRequest {
			var in messages.ProfileRequest
			switch d.Type {
			case delivery.TypeMattermost:
				in.NativePayload = mattermost.DeliveryProfilePayload(buildinfo.Version, p.cfg.PublicURL.String(), mentions.IdentitySpace(d.Type, d.Connection))
			case delivery.TypeTelegram:
				in.NativePayload = telegram.DeliveryProfilePayload
			case delivery.TypeBridge:
				return bridge.DeliveryProfileRequest(d)
			case delivery.TypeSlack:
				in.NativePayload = slack.DeliveryProfilePayload(buildinfo.Version, mentions.IdentitySpace(d.Type, d.Connection))
			}
			return in
		},
		RunbookBase: p.cfg.RunbookBaseURL.String(), Real: p.clocks.Real, Bodies: p.webhooks, Mentions: p.mentions,
		Requests: p.requests, TeamMentions: p.teams, BridgePageOmissions: bridge.PageOmissions})
	p.groups.SetRerender(p.delivery.Enqueue)
	// The dispatcher asks the Maintenance windows whether they keep an Alert Group back after its creation, a move, a
	// joining Alert or Team and a rise, in its transaction (C-34.FR-6 to FR-9); groups declares the interface and imports
	// no maintenance (ADR-0016).
	p.groups.SetKeepBack(p.maintenance)
	// The dispatcher starts and stops the runs of the Escalation chains in its transaction, and each step of a run is a
	// system transition of the dispatcher (C-32.FR-5, ADR-0016). A step Pages people by runs of their Notification
	// rules and a Team by its Team mention, in the Threads of its chain's Destinations, which delivery finds and fans
	// the paged events out into (C-32.FR-8, C-31.FR-3). A call step and the call actions of the rules queue calls
	// through Notification gateways, which the gateway sender makes with their stop checks (C-32.FR-3, C-30.FR-4).
	p.ruleRuns = notificationrules.New(notificationrules.Config{OrgID: orgID,
		Store: notificationrules.NewStore(p.db.AccountLinksDB()), Business: p.clocks.Business}).Runs(
		notificationrules.RunsConfig{Business: p.clocks.Business, TimersChannel: groups.TimersChannel})
	p.calls = gateways.NewCalls(orgID, p.clocks.Business, p.log)
	p.pages = escalation.NewPages(escalation.PagesConfig{OnCalls: p.schedules, Rules: p.ruleRuns,
		Targets: p.delivery, Calls: p.calls, Hours: p.chains, Business: p.clocks.Business,
		Links: p.ruleRuns, Directs: p.delivery})
	p.groups.SetPageTargets(p.delivery)
	p.chainRuns = p.chains.Runs(escalation.RunsConfig{DB: p.db.AccountLinksDB(), Groups: p.groups,
		OnCalls: p.schedules, Pages: p.pages, Directs: p.delivery, Log: p.log})
	p.groups.SetChainRuns(p.chainRuns)
	p.groups.SetReminderReached(p.delivery.ReminderReached)
	// Destinations that a change of a Route's or a Team's Destination entries adds to the reach of the open Alert
	// Groups publish there Quietly, and those that no entry names any more, or that are deleted, get their final edit
	// (C-11.FR-14, C-26.FR-6).
	p.groups.SetFinalEdits(p.delivery)
	p.routes.SetMembership(func(ctx context.Context, tx routingdb.DBTX, c routing.MembershipChange) error {
		return p.delivery.RouteDestinationsChanged(ctx, tx, c)
	})
	// The Storm summary of a Route's active Storm names the Route in its language (C-12.FR-10): a rename or a new
	// language edits it Quietly (C-11.FR-6).
	p.routes.SetStormSummaries(func(ctx context.Context, tx routingdb.DBTX, routeID int64) error {
		return p.delivery.StormRouteChanged(ctx, tx, routeID)
	})
	// Connections and Mattermost and Telegram Destinations check their bot on the interactive path, which takes the tokens of the
	// same limiters as the delivery worker (C-11.FR-2).
	interactive := &delivery.Interactive{OrgID: orgID, Store: p.db.DeliveryStore(), Clocks: p.clocks}
	// The Broken state of Notification gateways is kept on their Connections, apart from the Destinations' health; its
	// lease owner is this replica, known once the worker is configured (C-30.FR-8).
	p.gatewayBroken.OrgID, p.gatewayBroken.Store = orgID, gateways.NewBrokenStore(p.db.AccountLinksDB())
	p.gatewayBroken.Lease = db.Lease{Duration: gateways.SenderLease, Clocks: p.clocks}
	p.gatewayBroken.RunbookBase = p.cfg.RunbookBaseURL.String()
	connsCfg := connections.Config{OrgID: orgID, Store: p.db.ConnectionsStore(), Keyring: p.keyring,
		Audit: w, Clocks: p.clocks, Interactive: interactive, IngestURL: p.cfg.IngestURL, Log: p.log,
		Network: mattermost.Network{Policy: p.policies, Log: p.log, Real: p.clocks.Real, Recorder: p.requestLog},
		Abandon: func(ctx context.Context, tx connectionsdb.DBTX, id int64) (func(context.Context), error) {
			return p.delivery.AbandonConnection(ctx, tx, id)
		},
		Gateways: connections.Gateways{Checked: p.gatewayBroken.EndBroken,
			Renamed: func(ctx context.Context, tx connectionsdb.DBTX, publicID, name string) error {
				return p.gatewayBroken.Renamed(ctx, tx, publicID, name)
			},
			Deleted: func(ctx context.Context, tx connectionsdb.DBTX, id int64) error {
				return p.gatewayBroken.Deleted(ctx, tx, id)
			}}}
	// Under muster dev a Slack Connection of the fake Slack server's published tokens calls the fake server instead of
	// Slack (C-01.FR-13), and a Telegram, Mattermost or Bridge Connection on the realistic address of its route with a
	// fake's published token calls that fake (C-21.FR-10); outside it every request goes where its Connection points.
	if p.opts.Development {
		connsCfg.SlackRoute = devmode.SlackRoute
		connsCfg.TelegramRoute, connsCfg.MattermostRoute = devmode.TelegramRoute, devmode.MattermostRoute
		connsCfg.BridgeRoute = devmode.BridgeRoute
	}
	conns := connections.New(connsCfg)
	p.connections, p.interactive, p.roles = conns, interactive, roles
	p.gatewayBroken.Prober = conns
	// Account links start in the profile and finish through the bots on the interactive path (C-18, ADR-0013,
	// C-22.FR-15, C-24.FR-12).
	p.links = accountlinks.New(accountlinks.Config{OrgID: orgID, Store: accountlinks.NewStore(p.db.AccountLinksDB()),
		Audit: w, Business: p.clocks.Business, Log: p.log, Telegram: telegram.Bots{Conns: conns, Path: interactive},
		Mattermost: mattermost.LinkBots{Conns: conns, Path: interactive},
		Bridge:     bridge.LinkBots{Conns: conns, Path: interactive},
		Slack:      slack.LinkBots{Conns: conns, Path: interactive}})
	p.messengerAdapters()
	// The contacts at Notification gateways are kept in the main pool, as the Account links are (C-30.FR-3).
	p.gatewayContacts = gateways.New(gateways.Config{OrgID: orgID, Store: gateways.NewStore(p.db.AccountLinksDB()),
		Keys: p.keyring, Audit: w, Business: p.clocks.Business, Log: p.log, Gateway: p.bridge, Path: interactive})
	pool := p.db.MessagesDB()
	p.testPresses = &mattermost.PressWaits{Business: p.clocks.Business,
		Notify: func(ctx context.Context, channel, payload string) error {
			_, err := pool.Exec(ctx, "SELECT pg_notify($1, $2)", channel, payload)
			return err
		}}
	// A press on the Test message of a step-by-step test changes nothing and is recorded on its run, which the main
	// pool keeps (C-42.FR-5).
	p.runPresses = destinations.NewTestPresses(orgID, destinationsdb.New(pool), p.clocks.Business, p.log)
	// The updates of Telegram Connections reach one router, from the Leader's poller or from the webhook endpoint;
	// delivery learns the automatic copies of channel posts from the messages of channels and groups, and presses and
	// Account links register their handlers on it.
	p.updates = &telegram.Router{Offsets: conns, Log: p.log}
	p.updates.Handle(telegram.KindChatMessage, telegram.Copies{Learner: p.delivery}.Handle)
	p.updates.Handle(telegram.KindCallbackQuery, (&telegram.Presses{Bindings: p.delivery,
		Links: p.links, Commands: p.groups, Roles: roles, Keys: p.keyring,
		Path: interactive, Business: p.clocks.Business, PublicURL: p.cfg.PublicURL.String(), Runs: p.runPresses,
		Log: p.log}).Handle)
	p.updates.Handle(telegram.KindPrivateMessage, (&telegram.Start{Links: p.links, Path: interactive, Holds: p.delivery}).Handle)
	p.poller = &telegram.Poller{Source: conns, Router: p.updates, Outages: conns, Clock: p.clocks.Business,
		Log: p.log}
	// The events of Bridge Connections reach one handler, from the Leader's poller or from the push callback, which
	// claims each event id once per Connection (C-22.FR-11), runs the Commands of presses as the linked Users through
	// the dispatcher, links the accounts that send a token to the bot and answers the people behind them on the
	// interactive path (C-22.FR-12, FR-13, FR-15); a notification_acknowledged of a Notification gateway runs
	// Acknowledge as the person the call was for, with the Transport gateway (C-30.FR-6).
	p.bridgeEvents = &bridge.Events{Store: conns, Bindings: p.delivery, Links: p.links, Linker: p.links,
		Commands: p.groups, Roles: roles, Keys: p.keyring, Path: interactive, PublicURL: p.cfg.PublicURL.String(),
		Clocks: p.clocks, Runs: p.runPresses, Log: p.log,
		Acknowledgements: &gateways.Acknowledgements{OrgID: orgID,
			Queries: gateways.NewAckQueries(p.db.AccountLinksDB()), Commands: p.groups, Roles: roles,
			Keys: p.keyring, Business: p.clocks.Business, Log: p.log}}
	p.bridgePoller = &bridge.Poller{Source: conns, Events: p.bridgeEvents, Log: p.log}
	// The presses of Slack Connections reach one handler, which runs their Commands as the linked Users through the
	// dispatcher and answers the people who pressed on the interactive path (C-24.FR-10, FR-11).
	p.slackPresses = &slack.Presses{Bindings: p.delivery, Links: p.links, Commands: p.groups, Roles: roles,
		Keys: p.keyring, Path: interactive, Business: p.clocks.Business, PublicURL: p.cfg.PublicURL.String(),
		Runs: p.runPresses, Log: p.log}
	// The Leader holds the Socket Mode connections of the Slack Connections in socket mode (C-24.FR-9), records their
	// envelopes in the Request log and hands their presses to the same handler; serve gives them the presses' context.
	p.slackSockets = &slack.Sockets{Source: conns, Presses: p.slackPresses, Recorder: p.requestLog,
		Real: p.clocks.Real, Log: p.log}
	p.destinations = destinations.New(orgID, p.db.DestinationsStore())
	p.destinations.SetWriter(destinations.WriterConfig{Writer: p.db.DestinationsWriter(), Audit: w,
		Business: p.clocks.Business,
		Routes: func(ctx context.Context, tx destinationsdb.DBTX, id int64) error {
			return p.routes.DestinationDeleted(ctx, tx, id)
		},
		Retire: func(ctx context.Context, tx destinationsdb.DBTX, id int64) error {
			return p.delivery.RetireDestination(ctx, tx, id)
		},
		Renamed: func(ctx context.Context, tx destinationsdb.DBTX, publicID, name string) error {
			return p.delivery.DestinationRenamed(ctx, tx, publicID, name)
		},
		Mentions: p.mentions, Mattermost: conns, Telegram: conns, Bridge: conns, Slack: conns,
		TestHealthy: func(ctx context.Context, tx destinationsdb.DBTX, id int64) (func(context.Context), error) {
			return p.delivery.MarkHealthy(ctx, tx, id)
		},
		Healthy: p.delivery.EndBroken, Probe: p.delivery.ProbeNow, Keyring: p.keyring, Templates: p.sandbox,
		// Destination tests and previews of every type go through the interactive path (C-16).
		Samples: p.renderer, Log: p.log, Testers: map[string]destinations.Tester{
			destinations.TypeMattermost: &mattermost.Tester{Adapter: p.mattermost, Path: interactive,
				Renderer: p.renderer, Waits: p.testPresses, Real: p.clocks.Real},
			destinations.TypeTelegram: &telegram.Tester{Adapter: p.telegram, Path: interactive, Renderer: p.renderer,
				Real: p.clocks.Real},
			destinations.TypeBridge: &bridge.Tester{Adapter: p.bridge, Path: interactive, Renderer: p.renderer,
				Real: p.clocks.Real},
			destinations.TypeSlack: &slack.Tester{Adapter: p.slack, Path: interactive, Renderer: p.renderer,
				Real: p.clocks.Real},
			destinations.TypeWebhook: &webhooks.Tester{Adapter: p.requests, Path: interactive, Data: p.renderer,
				DB: pool},
		}})
	// The step-by-step tests of Destinations go through the interactive path too; every Destination type has its steps
	// (C-42), a Telegram step's Thread reply under the copy of its post that the update path learned into the copy
	// buffer.
	p.testRuns = destinations.NewTestRuns(p.destinations, destinations.NewRunStore(pool),
		map[string]delivery.Stepper{
			destinations.TypeMattermost: &mattermost.Stepper{Adapter: p.mattermost, Path: interactive,
				Renderer: p.renderer, Waits: p.testPresses, Real: p.clocks.Real},
			destinations.TypeTelegram: &telegram.Tester{Adapter: p.telegram, Path: interactive, Renderer: p.renderer,
				Steps: p.renderer, Copies: p.delivery, Real: p.clocks.Real},
			destinations.TypeBridge: &bridge.Tester{Adapter: p.bridge, Path: interactive, Renderer: p.renderer,
				Steps: p.renderer, Real: p.clocks.Real},
			destinations.TypeSlack: &slack.Tester{Adapter: p.slack, Path: interactive, Renderer: p.renderer,
				Steps: p.renderer, Real: p.clocks.Real},
			destinations.TypeWebhook: &webhooks.Tester{Adapter: p.requests, Path: interactive, Data: p.renderer,
				DB: pool},
		})
	// Playing the Escalation chains from a Destination reads the chains, Schedules, Notification rules, Account links
	// and gateway contacts in one read-only transaction of the main pool, by the decisions of the running engine, and
	// writes, sends and counts nothing (C-42.FR-8, FR-9).
	p.chainPlays = p.chains.Player(escalation.PlayerConfig{DB: p.db.AccountLinksDB(), OnCalls: p.schedules,
		Calls: p.calls, Targets: p.delivery, Rules: p.ruleRuns, Links: p.ruleRuns})
	if p.opts.Development {
		if err := conns.EnsureDemo(ctx, devmode.ConnectionDemo()); err != nil {
			return nil, fmt.Errorf("the demo connection: %w", err)
		}
		if err := conns.EnsureDemo(ctx, devmode.TelegramDemo()); err != nil {
			return nil, fmt.Errorf("the demo telegram connection: %w", err)
		}
		if err := conns.EnsureDemo(ctx, devmode.BridgeDemo()); err != nil {
			return nil, fmt.Errorf("the demo bridge connection: %w", err)
		}
		if err := conns.EnsureDemo(ctx, devmode.GatewayDemo()); err != nil {
			return nil, fmt.Errorf("the demo gateway connection: %w", err)
		}
		if err := conns.EnsureDemo(ctx, devmode.SlackDemo()); err != nil {
			return nil, fmt.Errorf("the demo slack connection: %w", err)
		}
		if err := signIn.EnsureDemo(ctx, devmode.OIDCDemo()); err != nil {
			return nil, fmt.Errorf("the demo OIDC configuration: %w", err)
		}
		if err := p.integrations.EnsureDemo(ctx, devmode.IntegrationDemo()); err != nil {
			return nil, fmt.Errorf("the demo integration: %w", err)
		}
		// Checked at start, so that it reads the role gateway of its info at once (C-30.FR-1); after the demo OIDC
		// configuration, which allows the loopback network the fakes listen on, so that the check and the outbound
		// address policy it loads see it.
		if err := conns.CheckDemo(ctx, devmode.GatewayConnectionName); err != nil {
			return nil, fmt.Errorf("the check of the demo gateway connection: %w", err)
		}
	}
	// The Admin of the API releases the acknowledgements of the users it disables or deletes, and removes the Account
	// links of those it deletes (C-03.FR-13).
	admin := users.NewAdmin(orgID, p.db.AdminStore(), w, p.clocks.Business, p.cfg.PublicURL)
	admin.SetOwnerReleaser(p.groups)
	admin.SetLinkRemover(p.links)
	admin.SetTeamRemover(p.teams)
	admin.SetFeedRemover(p.icalFeeds)
	admin.SetContactRemover(p.gatewayContacts)
	rules := notificationrules.New(notificationrules.Config{OrgID: orgID,
		Store: notificationrules.NewStore(p.db.AccountLinksDB()), Audit: w, Business: p.clocks.Business})
	admin.SetRuleRemover(rules)
	// A change of the outbound address policy applies on this replica as soon as it commits.
	settings := organization.NewService(orgID, p.db.SettingsStore(), w, p.clocks.Business).WithKeyring(p.keyring).
		WithLog(p.log).WithOutboundPolicyChanged(p.policies.Invalidate)
	// Every replica has both paths before registration. Each request or
	// transaction follows the committed phase of its Organization.
	profiles := messageprofiles.New(orgID, p.db.MessageProfilesStore()).WithWrites(w, p.clocks.Business, p.sandbox).WithImpact(p.keyring)
	// Use the checked Connection and its ordinary outbound policy. In
	// development additionally require a direct route to a local fake.
	allow := func(connections.TestBinding) bool { return true }
	if p.opts.Development {
		allow = devMessageTestTarget
	}
	// Registration follows API construction and precedes serving.
	replicaID := func() string {
		if p.replica == nil {
			return ""
		}
		return p.replica.ID()
	}
	p.messageTests = &messagetests.Service{OrgID: orgID, Pool: pool, Business: p.clocks.Business, Keys: p.keyring,
		Real: p.clocks.Real, ReplicaID: replicaID,
		Connections: conns, Interactive: interactive, Allow: allow, Audit: w, Holds: p.delivery}
	p.routes.SetMessageProfiles(profiles)
	p.routes.SetPresentationChanges(p.groups.SaveRoutePresentation)
	settings.SetPresentationChanges(p.groups.SaveOrganizationPresentation)
	p.renderer.SetPinnedPresentations(func(ctx context.Context, tx messages.DBTX, id int64) (*messages.Presentation, error) {
		pin, _, err := groups.ReadPresentation(ctx, tx, orgID, id)
		return pin, err
	})
	return api.New(api.Config{
		Sessions:     sessions,
		Users:        users.NewService(orgID, p.db.UsersStore(), w, p.clocks.Business),
		Admin:        admin,
		AuditLog:     audit.NewReader(orgID, p.db.AuditReader()),
		TOTP:         factors,
		Organization: settings,
		Keyring:      keyring.NewStatusReader(p.db.KeyringStatus(), p.keyring, p.clocks),
		Notices:      p.notices,
		Live:         p.hub,
		OIDC:         signIn,
		Tokens: tokens.New(orgID, p.db.TokensStore(), w, p.clocks.Business, roles,
			tokens.NewLimiter(p.clocks.Real)),
		Integrations:    p.integrations,
		Snapshots:       p.snapshots,
		Alerts:          alerts,
		Routes:          p.routes,
		AlertGroups:     p.groups,
		Commands:        p.groups,
		Directory:       users.NewDirectory(orgID, p.db.AdminStore()),
		Connections:     conns,
		Destinations:    p.destinations,
		Webhooks:        p.webhooks,
		Deliveries:      p.delivery,
		Templates:       p.renderer,
		Links:           linkService,
		MessageProfiles: profiles,
		MessageTests:    p.messageTests,
		ProfileUpgrade:  profiles,
		AccountLinks:    p.links,
		GatewayContacts: p.gatewayContacts,
		// The Notification rules are kept in the main pool, as the contacts they call are (C-31).
		NotificationRules: rules,
		SystemStatus: systemstatus.New(systemstatus.Config{OrgID: orgID, Queries: p.db.SystemStatusQueries(),
			Replicas: func(ctx context.Context) ([]keyring.Replica, error) {
				return keyring.LiveReplicas(ctx, p.db.KeyringStore(), p.clocks.Real.Now())
			},
			Business: p.clocks.Business, LeaderAbsence: leader.AbsenceNotice, Version: buildinfo.Version,
			Commit: buildinfo.Commit}),
		RequestLog: requestlog.NewReader(orgID, p.db.MessagesDB(), p.clocks.Business),
		Teams:      p.teams,
		Schedules:  p.schedules,
		IcalFeeds:  p.icalFeeds,
		// The Escalation chains are kept in the main pool (C-32), with their runs.
		EscalationChains:   p.chains,
		ChainRuns:          p.chainRuns,
		MaintenanceWindows: p.maintenance,
		TrustedProxies:     p.cfg.TrustedProxies,
		Log:                p.log,
		Real:               p.clocks.Real,
		PublicURL:          p.cfg.PublicURL.String(),
		// The step-by-step tests of the Destinations and the plays of the Escalation chains from them (C-42).
		DestinationTestRuns:   p.testRuns,
		DestinationChainPlays: p.chainPlays,
	})
}

// alertGroupRetention is the Leader task alert_group_retention: the Alert Group retention of the Organization orgID at
// now, then the deliveries of the Alert Groups resolved retention.alert_details ago, counted with the details, then
// the ended calls through Notification gateways whose Alert Groups it deleted (C-09.FR-16, C-30.FR-4). It returns
// what the Alert Group retention and the retention of deliveries deleted; the calls follow it, unlogged.
func (p *process) alertGroupRetention(ctx context.Context, orgID int64, now time.Time) (int64, int64, error) {
	if p.renderer != nil && orgID == p.orgID {
		if err := p.renderer.ExpireProfileAttempts(ctx, now); err != nil {
			return 0, 0, err
		}
	}
	details, summaries, err := groups.RetentionTask(p.db.GroupsStore())(ctx, orgID, now)
	if err != nil {
		return details, summaries, err
	}
	if orgID == p.orgID {
		n, err := p.delivery.PruneDeliveries(ctx, now)
		details += n
		if err != nil {
			return details, summaries, err
		}
	}
	_, err = gateways.NewCallPruner(p.db.AccountLinksDB()).Calls(ctx, orgID, now)
	return details, summaries, err
}

// newKeeper is the Leader lock keeper of this replica with the Leader tasks of tasks.go.
func (p *process) newKeeper() *leader.Keeper {
	id := p.replica.ID()
	authPruner := auth.NewPruner(p.db.AuthPruner())
	editorPruner := &messagetests.Service{Pool: p.db.MessagesDB(), Real: p.clocks.Real,
		Audit: audit.NewWriter(p.log, p.clocks.Business)}
	gapScan := &schedules.GapScan{Store: p.db.SchedulesStore(), Business: p.clocks.Business, Log: p.log,
		RunbookBase: p.cfg.RunbookBaseURL.String()}
	return leader.NewKeeper(p.db.LeaderSession, p.clocks.Real, p.log, id, leader.Tasks(leader.Work{
		Alive: leader.NewAlive(p.db.LeaderStore(), p.clocks, p.log, id).OnDowntime(
			func(ctx context.Context, tx leaderdb.DBTX, orgID int64, d leader.Downtime) error {
				if orgID != p.orgID {
					return nil
				}
				return p.groups.RecordDowntime(ctx, tx, d.Start, d.End)
			}),
		MaintainPartitions: p.partitions.Maintain,
		PruneReplicas: func(ctx context.Context) error {
			return keyring.PruneReplicas(ctx, p.db.ReplicaPruner(), p.log, p.clocks.Real.Now())
		},
		Organizations: func(ctx context.Context) ([]int64, error) {
			return p.db.LeaderStore().ListOrganizationIDs(ctx)
		},
		Business: p.clocks.Business,
		Log:      p.log,
		IngestBacklog: func(ctx context.Context, orgs []int64) error {
			return ingest.Backlog(ctx, p.db.ProcessStore(), orgs)
		},
		AlertRetention: func(ctx context.Context, orgID int64, now time.Time) (int64, error) {
			return ingest.PruneAlerts(ctx, p.db.ProcessStore(), orgID, now)
		},
		HeartbeatCheck: (&heartbeat.Checker{Store: p.db.HeartbeatStore(), Business: p.clocks.Business, Log: p.log,
			RunbookBase: p.cfg.RunbookBaseURL.String()}).Check,
		StaleScan: func(ctx context.Context, orgID int64) error {
			if orgID != p.orgID {
				return nil
			}
			return p.scanner.StaleScan(ctx)
		},
		AlertGroupGauges: func(ctx context.Context, orgID int64) error {
			if orgID != p.orgID {
				return nil
			}
			return p.groups.ExportGauges(ctx)
		},
		AlertGroupRetention:        p.alertGroupRetention,
		DeliveryQueue:              p.deliveryQueue,
		ThreadReplyRetention:       p.threadReplyRetention,
		MaintenanceWindowRetention: p.maintenanceWindowRetention,
		WebhookEventRetention: func(ctx context.Context, orgID int64, now time.Time) (int64, error) {
			if orgID != p.orgID {
				return 0, nil
			}
			return p.delivery.PruneWebhookEvents(ctx, now)
		},
		TelegramPolling: func(ctx context.Context, orgID int64) error {
			if orgID != p.orgID {
				return nil
			}
			return p.poller.Run(ctx)
		},
		OIDCSecretExpiry: oidc.ExpiryCheck{Store: p.db.OIDCExpiryStore(), Business: p.clocks.Business, Log: p.log,
			RunbookBase: p.cfg.RunbookBaseURL.String()}.Check,
		OutgoingHeartbeat: (&outgoingheartbeat.Sender{Store: p.db.OutgoingHeartbeatStore(), Keyring: p.keyring,
			Business: p.clocks.Business, Log: p.log, Network: outgoingheartbeat.Network{
				Policy: func(orgID int64) outbound.PolicySource {
					if orgID == p.orgID && p.policies != nil {
						return p.policies
					}
					return organization.NewOutboundPolicies(p.db.OrganizationStore(), orgID, p.clocks.Real)
				}, Log: p.log, Real: p.clocks.Real}}).Send,
		ClockMoved:            p.clockMoved,
		KeyringChanged:        p.keyringChanged,
		RerenderAfterRotation: p.rerenderAfterRotation,
		BridgePolling: func(ctx context.Context, orgID int64) error {
			if orgID != p.orgID {
				return nil
			}
			return p.bridgePoller.Run(ctx)
		},
		RequestLogPruning: func(ctx context.Context, orgID int64, now time.Time) (int64, error) {
			return requestlog.Prune(ctx, p.db.MessagesDB(), orgID, now)
		},
		SlackSocketMode: func(ctx context.Context, orgID int64) error {
			if orgID != p.orgID {
				return nil
			}
			return p.slackSockets.Run(ctx)
		},
		ScheduleGapScan:   gapScan.Scan,
		ScheduleGapForget: gapScan.Forget,
		PruneAuth: []leader.PruneTable{
			{Name: "sessions", Delete: authPruner.Sessions},
			{Name: "sign_in_throttles", Delete: authPruner.SignInThrottles},
		},
		PruneUsers: []leader.PruneTable{
			{Name: "password_setups", Delete: users.NewPruner(p.db.UsersPruner()).PasswordSetups},
		},
		PruneOIDC: []leader.PruneTable{
			{Name: "oidc_auth_requests", Delete: oidc.NewPruner(p.db.OIDCPruner()).AuthRequests},
		},
		PruneDelivery: []leader.PruneTable{
			{Name: "telegram_post_copies", Delete: p.prunePostCopies},
			{Name: "telegram_chat_holds", Delete: p.delivery.PruneTelegramHolds},
			{Name: "message_test_sessions", Delete: editorPruner.Prune},
		},
		PruneAccountLinks: []leader.PruneTable{
			{Name: "account_link_requests", Delete: accountlinks.NewPruner(p.db.AccountLinksDB()).Requests},
			{Name: "gateway_contact_codes", Delete: gateways.NewPruner(p.db.AccountLinksDB()).Codes},
		},
		PruneConnections: []leader.PruneTable{
			{Name: "bridge_events_seen", Delete: p.pruneBridgeEvents},
		},
	}))
}

// deliveryQueue is the Leader task delivery_queue for the Organization orgID, which this process serves:
// muster_delivery_queue, muster_destination_broken, muster_storm_active and muster_notification_gateway_broken, and
// the reconciliation of the Broken state of the Notification gateways with their calls and their Internal alerts
// (C-30.FR-8), which goes before the gauge so that the gauge shows it.
func (p *process) deliveryQueue(ctx context.Context, orgID int64) error {
	if orgID != p.orgID {
		return nil
	}
	return errors.Join(p.delivery.ExportQueue(ctx), p.delivery.ExportBroken(ctx), p.delivery.ExportStorms(ctx),
		p.gatewayBroken.Reconcile(ctx), p.gatewayBroken.Export(ctx))
}

// rerenderAfterRotation is the Leader task rerender_after_rotation for the Organization orgID: this replica switches
// to the active key first, so that its renderer signs with it, then the open Root messages signed by another key are
// re-rendered (C-20.FR-7). A replica that does not hold the active key is woken to stop.
func (p *process) rerenderAfterRotation(ctx context.Context, orgID int64) error {
	if orgID != p.orgID {
		return nil
	}
	switchKey := func(ctx context.Context) error {
		err := p.replica.Switch(ctx)
		if err != nil {
			p.replica.Wake()
		}
		return err
	}
	return rerenderAfterSwitch(ctx, switchKey, p.keyring.ActiveKeyID, p.delivery.RerenderOpen)
}

// rerenderAfterSwitch switches to the active key, then re-renders with it. When the renderer signed with another key,
// because a newer activation committed between the switch and the render, it switches again and retries once rather
// than leave the open Root messages for the next maintenance interval.
func rerenderAfterSwitch(ctx context.Context, switchKey func(context.Context) error, active func() string,
	rerender func(context.Context, string) (int, error),
) error {
	var err error
	for range 2 {
		if err = switchKey(ctx); err != nil {
			return err
		}
		if _, err = rerender(ctx, active()); !errors.Is(err, delivery.ErrButtonKeyNotActive) {
			return err
		}
	}
	return err
}

// prunePostCopies deletes the buffered copies of Telegram posts of the Organization orgID, for short-lived pruning.
func (p *process) prunePostCopies(ctx context.Context, orgID int64, now time.Time, limit int32) (int64, error) {
	if orgID != p.orgID {
		return 0, nil
	}
	return p.delivery.PrunePostCopies(ctx, now, limit)
}

// pruneBridgeEvents deletes the ids of the Bridge events of the Organization orgID handled longer than
// bridge.event_dedup_window before now, for short-lived pruning.
func (p *process) pruneBridgeEvents(ctx context.Context, orgID int64, now time.Time, limit int32) (int64, error) {
	if orgID != p.orgID {
		return 0, nil
	}
	return p.connections.PruneEventsSeen(ctx, now, limit)
}

// threadReplyRetention is the Leader task thread_reply_retention for the Organization orgID.
func (p *process) threadReplyRetention(ctx context.Context, orgID int64, now time.Time) (int64, error) {
	if orgID != p.orgID {
		return 0, nil
	}
	return p.delivery.PruneReplies(ctx, now)
}

// maintenanceWindowRetention is the Leader task maintenance_window_retention for the Organization orgID.
func (p *process) maintenanceWindowRetention(ctx context.Context, orgID int64, now time.Time) (int64, error) {
	if orgID != p.orgID {
		return 0, nil
	}
	return p.maintenance.PruneEnded(ctx, now)
}

// windowCloser closes the Maintenance windows of an Integration, a Route or a Team, objectType, that its domain
// deletes, in the transaction of the deletion (C-34.FR-3). Each domain declares the interface with the transaction type
// of its own queries, T, so that maintenance imports none of them and they import no maintenance (ADR-0016).
type windowCloser[T maintenance.DBTX] struct {
	windows    *maintenance.Service
	objectType string
}

func (c windowCloser[T]) CloseOnDelete(ctx context.Context, tx T, orgID, objectID int64, actor audit.Actor,
	transport audit.Transport, address netip.Addr) error {
	return c.windows.CloseOnDelete(ctx, tx, orgID, c.objectType, objectID,
		maintenance.Requester{Actor: actor, Transport: transport, Address: address})
}

// startWork starts the Leader lock keeper, the clock skew check, the live updates — the Hub's session check, the
// notice watcher and the LISTEN of the hints — the worker of the OIDC re-checks, the writer of the use of Integration
// tokens and the refresh of muster_integration_info; the function it returns stops them all and waits for them until
// its context ends.
func (p *process) startWork(ctx context.Context) func(context.Context) {
	every := p.opts.every
	if every == nil {
		every = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	leaderTicks, stopLeaderTicks := every(leader.PingInterval)
	skewTicks, stopSkewTicks := every(SkewInterval)
	sessionTicks, stopSessionTicks := every(live.CheckInterval)
	noticeTicks, stopNoticeTicks := every(live.CheckInterval)
	infoTicks, stopInfoTicks := every(InfoRefreshInterval)
	routeInfoTicks, stopRouteInfoTicks := every(InfoRefreshInterval)
	destinationInfoTicks, stopDestinationInfoTicks := every(InfoRefreshInterval)
	teamInfoTicks, stopTeamInfoTicks := every(InfoRefreshInterval)
	scheduleInfoTicks, stopScheduleInfoTicks := every(InfoRefreshInterval)
	chainInfoTicks, stopChainInfoTicks := every(InfoRefreshInterval)
	wg.Go(func() {
		defer stopLeaderTicks()
		p.keeper.Run(ctx, leaderTicks)
	})
	wg.Go(func() {
		defer stopSkewTicks()
		skewCheck{q: p.db.Clock(), real: p.clocks.Real, log: p.log}.run(ctx, skewTicks)
	})
	// The live-updates streams end when ctx does: the Hub closes them before the listeners drain.
	wg.Go(func() {
		defer stopSessionTicks()
		p.hub.Run(ctx, sessionTicks)
	})
	wg.Go(func() {
		defer stopNoticeTicks()
		p.notices.Run(ctx, noticeTicks)
	})
	// A hint about an Integration, a Route or a Destination, maybe changed on another replica, refreshes its info
	// metric and its counter series; so does a LISTEN that is back after a loss, which may have missed hints. A stored
	// Snapshot wakes the processing worker, and in development mode a change of the development clock reloads it; each
	// LISTEN in place does both, in case a notification was missed.
	p.listener.Listen(ingest.SnapshotChannel, func(string) { p.worker.Wake() })
	p.listener.Listen(groups.TimersChannel, func(string) { p.timers.Wake() })
	p.listener.Listen(groups.OpenGroupUpdatesChannel, func(string) { p.openUpdates.Wake() })
	p.listener.Listen(delivery.Channel, func(string) { p.deliverer.Wake() })
	p.listener.Listen(gateways.CallsChannel, func(string) { p.gatewaySender.Wake() })
	p.listener.Listen(mattermost.TestPressChannel, p.testPresses.Arrived)
	// A change of the outbound address policy, maybe on another replica, applies here at once (C-20.FR-3).
	p.listener.Listen(organization.OutboundPolicyChannel, func(string) { p.policies.Invalidate() })
	// A key activated by `muster secrets rotate-key` switches this replica's key and wakes the Leader's re-render
	// (C-20.FR-7).
	p.listener.Listen(keyring.Channel, func(string) {
		p.replica.Wake()
		p.keyringChanged.Wake()
	})
	if p.devClock != nil {
		p.listener.Listen(devmode.ClockChannel, func(string) {
			p.loadDevClock(ctx)
			p.clockMoved.Wake()
		})
	}
	wg.Go(func() {
		p.listener.Run(ctx, p.onHint, func(restored bool) {
			p.hub.Listening(restored)
			if restored {
				p.policies.Invalidate()
				p.integrations.InfoChanged()
				p.router.Invalidate()
				p.routes.InfoChanged()
				p.destinations.InfoChanged()
				p.teams.InfoChanged()
				p.schedules.InfoChanged()
				p.chains.InfoChanged()
				p.poller.Wake()
				p.bridgePoller.Wake()
				p.slackSockets.Wake()
				p.loadDevClock(ctx)
				p.replica.Wake()
				p.keyringChanged.Wake()
			}
			p.worker.Wake()
			p.timers.Wake()
			p.openUpdates.Wake()
			p.deliverer.Wake()
			p.gatewaySender.Wake()
		})
	})
	wg.Go(func() { p.worker.Run(ctx) })
	wg.Go(func() { p.timers.Run(ctx) })
	wg.Go(func() { p.openUpdates.Run(ctx) })
	presentationTicks, stopPresentationTicks := every(time.Second)
	wg.Go(func() {
		defer stopPresentationTicks()
		p.groups.RunPresentationBackfill(ctx, presentationTicks, p.renderer, p.replica.ID(), p.messageTests.Activate)
	})
	wg.Go(func() { p.deliverer.Run(ctx) })
	wg.Go(func() { p.gatewaySender.Run(ctx) })
	wg.Go(func() { p.rechecker().Run(ctx) })
	wg.Go(func() { p.integrations.RunTouches(ctx) })
	wg.Go(func() {
		defer stopInfoTicks()
		p.integrations.RunInfo(ctx, infoTicks)
	})
	wg.Go(func() {
		defer stopRouteInfoTicks()
		p.routes.RunInfo(ctx, routeInfoTicks)
	})
	wg.Go(func() {
		defer stopDestinationInfoTicks()
		p.destinations.RunInfo(ctx, destinationInfoTicks)
	})
	wg.Go(func() {
		defer stopTeamInfoTicks()
		p.teams.RunInfo(ctx, teamInfoTicks)
	})
	wg.Go(func() {
		defer stopScheduleInfoTicks()
		p.schedules.RunInfo(ctx, scheduleInfoTicks)
	})
	wg.Go(func() {
		defer stopChainInfoTicks()
		p.chains.RunInfo(ctx, chainInfoTicks)
	})
	return func(wait context.Context) {
		cancel()
		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-wait.Done():
		}
	}
}

// loadDevClock reads the development clock again after a change on any replica.
func (p *process) loadDevClock(ctx context.Context) {
	if p.devClock == nil {
		return
	}
	if err := p.devClock.Load(ctx); err != nil {
		p.log.Log(ctx, logging.DevClockLoadFailed, logging.F("error", err.Error()))
		return
	}
	p.log.Log(ctx, logging.DevClockLoaded, logging.F("offset_seconds", p.devClock.OffsetSeconds()))
}

// configureWorker completes the processing worker of this replica (C-06.FR-1) over the Organization, with leases held
// by this replica's id, once both are known and before anything serves or runs that could wake it. Its Sink routes
// the newly firing Alerts, then groups them, in each Snapshot's transaction; the timer worker fires the timers of
// the Alert Groups and the calm checks of Storms; the delivery worker delivers to the Destinations through the adapters
// of their types, which the type capabilities register here (S-039 onward).
func (p *process) configureWorker() {
	sink := ingest.Chain(p.router, p.groups)
	processor := ingest.NewProcessor(ingest.ProcessorConfig{OrgID: p.orgID, Store: p.db.ProcessStore(),
		Business: p.clocks.Business, Log: p.log, RunbookBase: p.cfg.RunbookBaseURL.String(), Sink: sink,
		Lease: db.Lease{Owner: p.replica.ID(), Duration: ingest.Lease, Clocks: p.clocks}})
	// The Stale scan claims Integrations under a lease of its own, so that it never takes over one that this replica's
	// worker processes.
	p.scanner = ingest.NewProcessor(ingest.ProcessorConfig{OrgID: p.orgID, Store: p.db.ProcessStore(),
		Business: p.clocks.Business, Log: p.log, RunbookBase: p.cfg.RunbookBaseURL.String(), Sink: sink,
		Lease: db.Lease{Owner: p.replica.ID() + "/stale-scan", Duration: ingest.Lease, Clocks: p.clocks}})
	p.worker.Organizations = func(context.Context) ([]int64, error) { return []int64{p.orgID}, nil }
	p.worker.Processor = func(orgID int64) (*ingest.Processor, bool) { return processor, orgID == p.orgID }
	p.timers.Store = p.db.TimersStore()
	p.timers.Lease = db.Lease{Owner: p.replica.ID(), Duration: timers.Lease, Clocks: p.clocks}
	p.timers.Organizations = func(context.Context) ([]int64, error) { return []int64{p.orgID}, nil }
	// The open Alert Group updates run on every replica, under leases of their own; they are not a Leader task.
	p.openUpdates.Service = p.groups
	p.openUpdates.Lease = db.Lease{Owner: p.replica.ID(), Duration: groups.UpdateLease, Clocks: p.clocks}
	// The same worker walks the rows of a Maintenance window's start and end, reading the window and logging its
	// moments through maintenance, which groups does not import (C-34.FR-16, ADR-0016).
	p.openUpdates.Windows = maintenance.NewEffects(p.maintenance, p.log)
	p.deliverer.Store = p.db.DeliveryStore()
	p.deliverer.Lease = db.Lease{Owner: p.replica.ID(), Duration: delivery.Lease, Clocks: p.clocks}
	p.deliverer.Organizations = func(context.Context) ([]int64, error) { return []int64{p.orgID}, nil }
	p.messengerAdapters()
	p.deliverer.Adapters = delivery.Adapters{delivery.TypeMattermost: p.mattermost, delivery.TypeTelegram: p.telegram,
		delivery.TypeBridge: p.bridge, delivery.TypeSlack: p.slack, delivery.TypeWebhook: p.requests}
	p.deliverer.RunbookBase = p.cfg.RunbookBaseURL.String()
	p.deliverer.PublicURL = p.cfg.PublicURL.String()
	p.deliverer.Renderer = delivery.MessageRenderer{Renderer: p.renderer}
	p.deliverer.Mentions = p.mentions
	p.deliverer.TeamMentions = p.teams
	p.deliverer.Pages = p.groups
	p.deliverer.DirectKeys, p.deliverer.DirectPages = p.keyring, p.groups
	p.deliverer.Events = p.requests
	p.deliverer.Published = p.groups.MarkPublished
	// The gateway sender runs on every replica, under leases of its own, as the delivery worker does; it is not a
	// Leader task (C-30.FR-4, NFR-4).
	p.gatewaySender.OrgID = p.orgID
	p.gatewaySender.Store = gateways.NewCallStore(p.db.AccountLinksDB())
	p.gatewaySender.Lease = db.Lease{Owner: p.replica.ID(), Duration: gateways.SenderLease, Clocks: p.clocks}
	p.gatewaySender.Gateway = p.bridge
	p.gatewaySender.Keys = p.keyring
	p.gatewaySender.Pages = p.groups
	p.gatewayBroken.Lease.Owner = p.replica.ID()
	p.gatewaySender.Broken = p.gatewayBroken
	p.timers.Handlers = map[string]timers.Handler{
		delivery.TimerStormCalmCheck: func(ctx context.Context, tx timersdb.DBTX, org int64, t timers.Timer) (
			func(context.Context), error) {
			if org != p.orgID || t.StormID == nil {
				return nil, nil
			}
			return p.delivery.CheckStormCalm(ctx, tx, *t.StormID)
		},
		groups.TimerReopenWindowEnd: groupTimer(p.orgID, func(ctx context.Context, tx timersdb.DBTX, id int64) (
			func(context.Context), error) {
			return nil, p.groups.EndReopenWindow(ctx, tx, id)
		}),
		groups.TimerGracePeriodEnd: groupTimer(p.orgID, func(ctx context.Context, tx timersdb.DBTX, id int64) (
			func(context.Context), error) {
			r, err := p.groups.EndGracePeriod(ctx, tx, id)
			return r.Committed, err
		}),
		groups.TimerSnoozeEnd: groupTimer(p.orgID, func(ctx context.Context, tx timersdb.DBTX, id int64) (
			func(context.Context), error) {
			return p.groups.EndSnooze(ctx, tx, id)
		}),
		groups.TimerAckTimeout: groupTimer(p.orgID, func(ctx context.Context, tx timersdb.DBTX, id int64) (
			func(context.Context), error) {
			return p.groups.FireAckTimeout(ctx, tx, id)
		}),
		groups.TimerReminder: func(ctx context.Context, tx timersdb.DBTX, org int64, t timers.Timer) (
			func(context.Context), error) {
			if org != p.orgID || t.AlertGroupID == nil {
				return nil, nil
			}
			return p.groups.FireReminder(ctx, tx, *t.AlertGroupID, t.Deadline)
		},
		// The timer of a run names the run, not its Alert Group (schema.md §4.10).
		escalation.TimerKind: func(ctx context.Context, tx timersdb.DBTX, org int64, t timers.Timer) (
			func(context.Context), error) {
			if org != p.orgID || t.EscalationRunID == nil {
				return nil, nil
			}
			return p.chainRuns.FireStep(ctx, tx, *t.EscalationRunID, t.Deadline)
		},
		// The timer of a Notification rule's next action names its rule run, not its Alert Group (schema.md §4.10).
		notificationrules.TimerKind: func(ctx context.Context, tx timersdb.DBTX, org int64, t timers.Timer) (
			func(context.Context), error) {
			if org != p.orgID || t.NotificationRuleRunID == nil {
				return nil, nil
			}
			return p.pages.FireRule(ctx, p.groups, tx, *t.NotificationRuleRunID, t.Deadline)
		},
		// The timers of a Maintenance window's start and end name the window (schema.md §4.10); each leaves a work row
		// for its Alert Groups in open_group_updates (C-34.FR-1, FR-16).
		maintenance.TimerStart: p.maintenance.FireStart,
		maintenance.TimerEnd:   p.maintenance.FireEnd,
	}
}

// groupTimer is the timer handler that fires the timer of an Alert Group of the Organization orgID with fire; a timer
// of another Organization, or without an Alert Group, changes nothing.
func groupTimer(orgID int64, fire func(ctx context.Context, tx timersdb.DBTX, groupID int64) (func(context.Context),
	error)) timers.Handler {
	return func(ctx context.Context, tx timersdb.DBTX, org int64, t timers.Timer) (func(context.Context), error) {
		if org != orgID || t.AlertGroupID == nil {
			return nil, nil
		}
		return fire(ctx, tx, *t.AlertGroupID)
	}
}

// rechecker is the worker of the background re-checks of OIDC users on this replica (C-03.FR-30): it claims the due
// re-checks of the Organization with a lease held by this replica's id.
func (p *process) rechecker() oidc.Rechecker {
	id := p.replica.ID()
	leaderStore := p.db.LeaderStore()
	return oidc.Rechecker{
		Claim:         p.db.OIDCClaimer(db.Lease{Owner: id, Duration: oidc.RecheckLease, Clocks: p.clocks}),
		Owner:         id,
		Organizations: leaderStore.ListOrganizationIDs,
		Service: func(orgID int64) (*oidc.Service, bool) {
			return p.signIn, p.signIn != nil && orgID == p.orgID
		},
		Log: p.log,
	}
}

// devMessageTestTarget runs before the first interactive read. Only direct
// requests to the local fakes are allowed, after applying the usual dev routes.
func devMessageTestTarget(b connections.TestBinding) bool {
	if b.Proxied {
		return false
	}
	address := strings.TrimSuffix(b.Address, "/")
	switch b.Type {
	case connections.TypeMattermost:
		return address == "http://"+devmode.MattermostAddr || address == "http://"+devmode.MattermostSecondAddr
	case connections.TypeTelegram:
		return address == "http://"+devmode.TelegramAddr
	case connections.TypeSlack:
		return b.Address == devmode.SlackBaseURL
	case connections.TypeBridge:
		return address == "http://"+devmode.BridgeAddr
	default:
		return false
	}
}
