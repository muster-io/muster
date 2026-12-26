// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/accountlinks"
	"github.com/muster-io/muster/internal/audit"
	auditdb "github.com/muster-io/muster/internal/audit/dbgen"
	"github.com/muster-io/muster/internal/auth"
	adb "github.com/muster-io/muster/internal/auth/dbgen"
	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/config"
	"github.com/muster-io/muster/internal/connections"
	connectionsdb "github.com/muster-io/muster/internal/connections/dbgen"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	destdb "github.com/muster-io/muster/internal/destinations/dbgen"
	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/escalation"
	"github.com/muster-io/muster/internal/gateways"
	"github.com/muster-io/muster/internal/groups"
	groupsdb "github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/heartbeat"
	"github.com/muster-io/muster/internal/ingest"
	ingestdb "github.com/muster-io/muster/internal/ingest/dbgen"
	"github.com/muster-io/muster/internal/integrations"
	idb "github.com/muster-io/muster/internal/integrations/dbgen"
	"github.com/muster-io/muster/internal/keyring"
	kdb "github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/leader"
	ldb "github.com/muster-io/muster/internal/leader/dbgen"
	"github.com/muster-io/muster/internal/links"
	linksdb "github.com/muster-io/muster/internal/links/dbgen"
	"github.com/muster-io/muster/internal/live"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/maintenance"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/messageprofiles"
	profilesdb "github.com/muster-io/muster/internal/messageprofiles/dbgen"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/notificationrules"
	"github.com/muster-io/muster/internal/oidc"
	oidcdb "github.com/muster-io/muster/internal/oidc/dbgen"
	"github.com/muster-io/muster/internal/organization"
	odb "github.com/muster-io/muster/internal/organization/dbgen"
	"github.com/muster-io/muster/internal/outgoingheartbeat"
	"github.com/muster-io/muster/internal/partitions"
	"github.com/muster-io/muster/internal/routing"
	rdb "github.com/muster-io/muster/internal/routing/dbgen"
	"github.com/muster-io/muster/internal/schedules"
	schedulesdb "github.com/muster-io/muster/internal/schedules/dbgen"
	"github.com/muster-io/muster/internal/server"
	"github.com/muster-io/muster/internal/slack"
	"github.com/muster-io/muster/internal/systemstatus"
	"github.com/muster-io/muster/internal/teams"
	teamsdb "github.com/muster-io/muster/internal/teams/dbgen"
	"github.com/muster-io/muster/internal/telegram"
	"github.com/muster-io/muster/internal/timers"
	timersdb "github.com/muster-io/muster/internal/timers/dbgen"
	"github.com/muster-io/muster/internal/tokens"
	"github.com/muster-io/muster/internal/totp"
	tdb "github.com/muster-io/muster/internal/totp/dbgen"
	"github.com/muster-io/muster/internal/users"
	udb "github.com/muster-io/muster/internal/users/dbgen"
	"github.com/muster-io/muster/internal/webhooks"
)

type fakeDB struct {
	mu                                 sync.Mutex
	checkErr, migrateErr, schemaErr    error
	pingErr, lockErr                   error
	checked, migrated, schema, metrics bool
	closed, locked                     int
	keys                               fakeKeyringStore
	org                                fakeOrgStore
	// partitionErr fails the partition maintenance session; ddl counts its statements.
	partitionErr error
	ddl          int
	// admin answers the administration of users and totp the TOTP of users; nil without a test that needs them.
	admin    users.AdminStore
	totp     totp.Store
	oidc     fakeOIDCStore
	integ    fakeIntegrationsStore
	conns    fakeConnectionsStore
	profiles fakeMessageProfilesStore
	route    fakeRoutingStore
	// devOffset is the offset of the development clock in runtime_state; nil has no row. devErr fails its read.
	devOffset *int64
	devErr    error
	// replayAudit records the Audit log entries of muster ingest replay.
	replayAudit []auditdb.InsertAuditEntryParams
	// rotation runs the transaction of muster secrets rotate-key.
	rotation keyring.RotationStore
}

// fakeIntegrationsStore records the demo Integration of development mode: the Integration once, then its token.
type fakeIntegrationsStore struct {
	integrations.Store
	mu      sync.Mutex
	created []idb.InsertIntegrationParams
	tokens  []idb.EnsureIntegrationTokenParams
	audited []string
	// builtin records the ensures of the built-in Integration; only the first creates it.
	builtin []idb.EnsureBuiltinParams
}

func (s *fakeIntegrationsStore) EnsureBuiltin(_ context.Context, arg idb.EnsureBuiltinParams) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.builtin = append(s.builtin, arg)
	if len(s.builtin) > 1 {
		return "", pgx.ErrNoRows
	}
	return arg.PublicID, nil
}

func (s *fakeIntegrationsStore) CountTruncatedGroupsOf(context.Context, idb.CountTruncatedGroupsOfParams) (
	[]idb.CountTruncatedGroupsOfRow, error) {
	return nil, nil
}

func (s *fakeIntegrationsStore) ListFailedLatestSnapshots(context.Context, idb.ListFailedLatestSnapshotsParams) (
	[]idb.ListFailedLatestSnapshotsRow, error) {
	return nil, nil
}

func (s *fakeIntegrationsStore) ListLongRepeatRoutes(context.Context, idb.ListLongRepeatRoutesParams) (
	[]idb.ListLongRepeatRoutesRow, error) {
	return nil, nil
}

func (s *fakeIntegrationsStore) InTx(_ context.Context, f func(integrations.Queries) error) error {
	return f(s)
}

func (s *fakeIntegrationsStore) FindIntegrationByName(context.Context, idb.FindIntegrationByNameParams) (string,
	error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.created) == 0 {
		return "", pgx.ErrNoRows
	}
	return s.created[0].PublicID, nil
}

func (s *fakeIntegrationsStore) InsertIntegration(_ context.Context, arg idb.InsertIntegrationParams) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.created = append(s.created, arg)
	return 1, nil
}

func (s *fakeIntegrationsStore) GetIntegration(context.Context, idb.GetIntegrationParams) (idb.GetIntegrationRow,
	error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return idb.GetIntegrationRow{ID: 1, PublicID: s.created[0].PublicID, Name: s.created[0].Name,
		ConnectionMode: s.created[0].ConnectionMode, StaticLabels: s.created[0].StaticLabels, Version: 1}, nil
}

func (s *fakeIntegrationsStore) LastSnapshotTimes(context.Context, idb.LastSnapshotTimesParams) (
	[]idb.LastSnapshotTimesRow, error) {
	return nil, nil
}

func (s *fakeIntegrationsStore) EnsureIntegrationToken(_ context.Context, arg idb.EnsureIntegrationTokenParams) (
	string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = append(s.tokens, arg)
	return arg.PublicID, nil
}

func (s *fakeIntegrationsStore) LockDemo(context.Context, int64) error { return nil }

func (s *fakeIntegrationsStore) ListIntegrationInfo(context.Context, int64) ([]idb.ListIntegrationInfoRow, error) {
	return nil, nil
}

func (s *fakeIntegrationsStore) InsertAuditEntry(_ context.Context, arg auditdb.InsertAuditEntryParams) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audited = append(s.audited, arg.Action)
	return nil
}

// fakeRoutingStore records the ensures of the Default route; only the first creates it.
type fakeRoutingStore struct {
	routing.Store
	mu       sync.Mutex
	defaults []rdb.EnsureDefaultRouteParams
}

func (s *fakeRoutingStore) EnsureDefaultRoute(_ context.Context, arg rdb.EnsureDefaultRouteParams) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.defaults = append(s.defaults, arg)
	if len(s.defaults) > 1 {
		return "", pgx.ErrNoRows
	}
	return arg.PublicID, nil
}

func (s *fakeRoutingStore) ListRouteInfo(context.Context, int64) ([]rdb.ListRouteInfoRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.defaults) == 0 {
		return nil, nil
	}
	return []rdb.ListRouteInfoRow{{PublicID: s.defaults[0].PublicID, Name: s.defaults[0].Name}}, nil
}

// fakeOIDCStore records the demo OIDC configuration of development mode.
type fakeOIDCStore struct {
	oidc.Store
	mu      sync.Mutex
	demo    []oidcdb.InsertDemoSettingsParams
	allowed []string
	audited []string
}

func (s *fakeOIDCStore) InTx(_ context.Context, f func(oidc.Queries) error) error { return f(s) }

func (s *fakeOIDCStore) InsertDemoSettings(_ context.Context, arg oidcdb.InsertDemoSettingsParams) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.demo = append(s.demo, arg)
	if len(s.demo) > 1 {
		return 0, nil
	}
	return 1, nil
}

func (s *fakeOIDCStore) AllowNetwork(_ context.Context, arg oidcdb.AllowNetworkParams) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.allowed = append(s.allowed, arg.Network)
	return 1, nil
}

func (s *fakeOIDCStore) InsertAuditEntry(_ context.Context, arg auditdb.InsertAuditEntryParams) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audited = append(s.audited, arg.Action)
	return nil
}

func (f *fakeDB) LeaderSession(context.Context) (leader.Session, error) {
	return nil, errors.New("the fake database has no Leader lock")
}

func (f *fakeDB) PartitionSession(context.Context) (partitions.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.partitionErr != nil {
		return nil, f.partitionErr
	}
	return fakeSession{f}, nil
}

// LeaderStore lists the Organizations at startup and reads a runtime state without notices.
func (f *fakeDB) LeaderStore() leader.Store { return fakeLeaderStore{} }

type fakeLeaderStore struct{ leader.Store }

func (fakeLeaderStore) ListOrganizationIDs(context.Context) ([]int64, error) {
	return []int64{1, 2}, nil
}

func (fakeLeaderStore) GetRuntimeState(context.Context) (ldb.GetRuntimeStateRow, error) {
	return ldb.GetRuntimeStateRow{AliveAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}}, nil
}

func (fakeLeaderStore) LatestDowntimeEnd(context.Context) (time.Time, error) {
	return time.Time{}, pgx.ErrNoRows
}

func (f *fakeDB) TOTPStore() totp.Store { return f.totp }

func (f *fakeDB) SettingsStore() organization.SettingsStore { return nil }

// SessionListenConn listens without a notification ever arriving.
func (f *fakeDB) SessionListenConn(context.Context) (db.ListenConn, error) {
	return fakeListenConn{}, nil
}

type fakeListenConn struct{}

func (fakeListenConn) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (fakeListenConn) WaitForNotification(ctx context.Context) (*pgconn.Notification, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (fakeListenConn) Close(context.Context) error { return nil }

func (f *fakeDB) ReplicaPruner() keyring.Pruner { return nil }

func (f *fakeDB) AuthPruner() auth.PruneQueries { return nil }

func (f *fakeDB) UsersPruner() users.PruneQueries { return nil }

func (f *fakeDB) OIDCPruner() oidc.PruneQueries { return nil }

func (f *fakeDB) OIDCExpiryStore() oidc.ExpiryStore { return nil }

func (f *fakeDB) OutgoingHeartbeatStore() outgoingheartbeat.Store { return nil }

func (f *fakeDB) SystemStatusQueries() systemstatus.Queries { return nil }

func (f *fakeDB) OIDCClaimer(db.Lease) oidc.Claimer {
	return func(context.Context, int64, int32) ([]int64, error) { return nil, nil }
}

func (f *fakeDB) OIDCStore() oidc.Store { return &f.oidc }

func (f *fakeDB) AdminStore() users.AdminStore { return f.admin }

func (f *fakeDB) AuditReader() audit.ListQueries { return nil }

func (f *fakeDB) Clock() rowQuerier { return fakeClockRow{} }

// fakeSession is a partition maintenance session on a database without partitions: every query returns no rows.
type fakeSession struct{ db *fakeDB }

func (s fakeSession) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	s.db.mu.Lock()
	defer s.db.mu.Unlock()
	s.db.ddl++
	return pgconn.CommandTag{}, nil
}

func (fakeSession) Query(context.Context, string, ...any) (pgx.Rows, error) { return noRows{}, nil }

func (fakeSession) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

func (fakeSession) Close(context.Context) error { return nil }

type noRows struct{}

func (noRows) Close()                                       {}
func (noRows) Err() error                                   { return nil }
func (noRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (noRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (noRows) Next() bool                                   { return false }
func (noRows) Scan(...any) error                            { return errors.New("no rows") }
func (noRows) Values() ([]any, error)                       { return nil, nil }
func (noRows) RawValues() [][]byte                          { return nil }
func (noRows) Conn() *pgx.Conn                              { return nil }
func (noRows) TypeMap() *pgtype.Map                         { return nil }

// fakeClockRow is a database clock that agrees with the system clock.
type fakeClockRow struct{}

func (fakeClockRow) QueryRow(context.Context, string, ...any) pgx.Row { return clockRow{} }

type clockRow struct{}

func (clockRow) Scan(dest ...any) error {
	*dest[0].(*time.Time) = time.Now()
	return nil
}

func (f *fakeDB) WithMigrationLock(ctx context.Context, fn func(context.Context) error) error {
	f.mu.Lock()
	f.locked++
	err := f.lockErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return fn(ctx)
}

func (f *fakeDB) KeyringStore() keyring.Store { return &f.keys }

func (f *fakeDB) KeyringStatus() keyring.StatusQueries { return nil }

func (f *fakeDB) KeyringRotation() keyring.RotationStore { return f.rotation }

// fakeRotation answers the transaction of an activation with err without running it.
type fakeRotation struct{ err error }

func (r fakeRotation) InTx(context.Context, func(keyring.RotationQueries) error) error { return r.err }

func (f *fakeDB) OrganizationStore() organization.Store { return &f.org }

func (f *fakeDB) UsersStore() users.Store { return fakeUsersStore{} }

func (f *fakeDB) AuthStore() auth.Store { return fakeAuthStore{} }

func (f *fakeDB) TokensStore() tokens.Store { return nil }

func (f *fakeDB) IntegrationsStore() integrations.Store { return &f.integ }

func (f *fakeDB) RoutingStore() routing.Store { return &f.route }

func (f *fakeDB) IngestStore() ingest.Store { return nil }

func (f *fakeDB) HeartbeatStore() heartbeat.Store { return nil }

// ProcessStore has no pending Stored Snapshots.
func (f *fakeDB) ProcessStore() ingest.ProcessStore { return fakeProcessStore{} }

func (f *fakeDB) ReplayStore() ingest.ReplayStore { return &fakeReplayStore{f: f} }

// fakeReplayStore replays two Stored Snapshots of every Integration and records the Audit log entry.
type fakeReplayStore struct {
	ingest.ReplayQueries
	f *fakeDB
}

func (s *fakeReplayStore) InTx(_ context.Context, fn func(ingest.ReplayQueries) error) error {
	return fn(s)
}

func (s *fakeReplayStore) GetRetention(context.Context, int64) (int64, error) { return 14, nil }

func (s *fakeReplayStore) ReplaySnapshots(context.Context, ingestdb.ReplaySnapshotsParams) ([]int64, error) {
	return []int64{1, 2}, nil
}

func (s *fakeReplayStore) NotifySnapshot(context.Context, ingestdb.NotifySnapshotParams) error {
	return nil
}

func (s *fakeReplayStore) InsertAuditEntry(_ context.Context, arg auditdb.InsertAuditEntryParams) error {
	s.f.replayAudit = append(s.f.replayAudit, arg)
	return nil
}

type fakeProcessStore struct{ ingest.ProcessStore }

func (fakeProcessStore) GetRetention(context.Context, int64) (int64, error) { return 14, nil }

func (fakeProcessStore) ListPendingIntegrations(context.Context, ingestdb.ListPendingIntegrationsParams) ([]int64,
	error) {
	return nil, nil
}

// GroupsStore is the Alert Group lifecycle without Alert Groups; nothing groups in these tests, and the open Alert
// Group update worker finds no row to claim.
func (f *fakeDB) GroupsStore() groups.Store { return fakeGroupsStore{} }

// fakeGroupsStore answers only the claim of the open Alert Group update worker, with no row; any other query is a
// nil-interface call, as nothing else reaches it here.
type fakeGroupsStore struct{ groups.Store }

func (fakeGroupsStore) LockPresentationBatch(context.Context, int64) (int64, error) {
	return 0, pgx.ErrNoRows
}

func (fakeGroupsStore) BeginPresentationActivation(context.Context) error { return nil }

func (fakeGroupsStore) PresentationCandidate(context.Context, groupsdb.PresentationCandidateParams) (groupsdb.PresentationCandidateRow, error) {
	return groupsdb.PresentationCandidateRow{Phase: "backfill"}, nil
}

func (s fakeGroupsStore) InTx(_ context.Context, f func(groups.Queries) error) error { return f(s) }

func (fakeGroupsStore) ClaimOpenGroupUpdate(context.Context, groupsdb.ClaimOpenGroupUpdateParams) (
	[]groupsdb.ClaimOpenGroupUpdateRow, error) {
	return nil, nil
}

func (fakeGroupsStore) NextOpenGroupUpdate(context.Context, groupsdb.NextOpenGroupUpdateParams) (time.Time, error) {
	return time.Time{}, nil
}

// The Alert Group retention reads its periods and finds nothing to delete.
func (fakeGroupsStore) GetRetentionPeriods(context.Context, int64) (groupsdb.GetRetentionPeriodsRow, error) {
	return groupsdb.GetRetentionPeriodsRow{RetentionAlertDetailsDays: 90, RetentionAlertGroupSummariesDays: 730}, nil
}

func (fakeGroupsStore) DeleteExpiredMemberships(context.Context, groupsdb.DeleteExpiredMembershipsParams) (int64,
	error) {
	return 0, nil
}

func (fakeGroupsStore) DeleteExpiredRunSteps(context.Context, groupsdb.DeleteExpiredRunStepsParams) (int64, error) {
	return 0, nil
}

func (fakeGroupsStore) DeleteExpiredGroups(context.Context, groupsdb.DeleteExpiredGroupsParams) (int64, error) {
	return 0, nil
}

// TimersStore has no timers.
func (f *fakeDB) TimersStore() timers.Store { return fakeTimersStore{} }

type fakeTimersStore struct{}

func (fakeTimersStore) Claim(context.Context, db.Lease, int64, []string, int32) ([]timers.Timer, error) {
	return nil, nil
}

func (fakeTimersStore) Fire(context.Context, db.Lease, int64, timers.Timer, timers.Handler) (func(context.Context),
	error) {
	return nil, nil
}

func (fakeTimersStore) Next(_ context.Context, _ db.Lease, _ int64, _ []string, limit time.Duration) (time.Duration,
	error) {
	return limit, nil
}

// DeliveryStore has no database: every claim fails, and the delivery worker backs off.
func (f *fakeDB) DeliveryStore() *delivery.Store { return delivery.NewStore(noDB{}, noDB{}) }

// MessagesDB has no database: every preview fails.
func (f *fakeDB) MessagesDB() messages.Pool { return noDB{} }

// AccountLinksDB has no database: every lookup fails.
func (f *fakeDB) AccountLinksDB() accountlinks.Pool { return noDB{} }

func (f *fakeDB) MessageProfilesStore() messageprofiles.Store { return &f.profiles }

func (*fakeMessageProfilesStore) ProfilesReady(context.Context, int64) (bool, error) {
	return false, nil
}

type fakeMessageProfilesStore struct {
	messageprofiles.Store
	orgs []int64
}

func (s *fakeMessageProfilesStore) InTx(_ context.Context, fn func(messageprofiles.Queries) error) error {
	return fn(s)
}

func (*fakeMessageProfilesStore) LockOrganization(_ context.Context, id int64) (int64, error) {
	return id, nil
}

func (*fakeMessageProfilesStore) EnsureBuiltin(context.Context, profilesdb.EnsureBuiltinParams) error {
	return nil
}

func (s *fakeMessageProfilesStore) EnsureSettings(_ context.Context, p profilesdb.EnsureSettingsParams) error {
	s.orgs = append(s.orgs, p.OrgID)
	return nil
}

// LinksStore has the built-in Link rule only; nothing else reads it in these tests.
func (f *fakeDB) LinksStore() links.Store { return fakeLinksStore{} }

type fakeLinksStore struct{ links.Store }

func (fakeLinksStore) EnsureExploreRule(context.Context, linksdb.EnsureExploreRuleParams) (
	linksdb.EnsureExploreRuleRow, error) {
	return linksdb.EnsureExploreRuleRow{}, pgx.ErrNoRows
}

func (fakeLinksStore) LockLinkRules(context.Context, linksdb.LockLinkRulesParams) error { return nil }

func (s fakeLinksStore) InTx(_ context.Context, f func(links.Queries) error) error { return f(s) }

// DestinationsStore has no Destinations.
func (f *fakeDB) DestinationsStore() destinations.Store { return fakeDestinationsStore{} }

// ConnectionsStore records the demo Connection of development mode.
func (f *fakeDB) ConnectionsStore() connections.Store { return &f.conns }

// fakeConnectionsStore records the demo Connection of development mode; it has no other Connection.
type fakeConnectionsStore struct {
	connections.Queries
	created []connectionsdb.InsertConnectionParams
	audited []string
}

func (s *fakeConnectionsStore) InTx(_ context.Context, f func(connections.Queries) error) error {
	return f(s)
}

func (s *fakeConnectionsStore) LockDemo(context.Context, int64) error { return nil }

func (s *fakeConnectionsStore) FindConnectionByName(context.Context, connectionsdb.FindConnectionByNameParams) (int64,
	error) {
	if len(s.created) == 0 {
		return 0, pgx.ErrNoRows
	}
	return 1, nil
}

func (s *fakeConnectionsStore) InsertConnection(_ context.Context, arg connectionsdb.InsertConnectionParams) (int64,
	error) {
	s.created = append(s.created, arg)
	return 1, nil
}

func (s *fakeConnectionsStore) GetConnection(context.Context, connectionsdb.GetConnectionParams) (
	connectionsdb.GetConnectionRow, error) {
	if len(s.created) == 0 {
		return connectionsdb.GetConnectionRow{}, pgx.ErrNoRows
	}
	c := s.created[0]
	return connectionsdb.GetConnectionRow{ID: 1, PublicID: c.PublicID, Type: connections.TypeMattermost, Name: c.Name,
		MattermostServerUrl: c.ServerUrl, BotTokenCiphertext: c.BotTokenCiphertext, BotTokenKeyID: c.BotTokenKeyID,
		BotTokenUpdatedAt: c.BotTokenUpdatedAt, Proxy: c.Proxy, LimiterLimit: c.LimiterLimit,
		LimiterPerSeconds: c.LimiterPerSeconds, CreatedAt: c.Now, Version: 1}, nil
}

func (s *fakeConnectionsStore) InsertAuditEntry(_ context.Context, arg auditdb.InsertAuditEntryParams) error {
	s.audited = append(s.audited, arg.Action)
	return nil
}

func (s *fakeConnectionsStore) Notify(context.Context, db.Hint) error { return nil }

// DestinationsWriter has no database: every change fails.
func (f *fakeDB) DestinationsWriter() destinations.Writer { return noDestinationsWriter{} }

// WebhooksStore and WebhooksWriter have no database: every read and change fails.
func (f *fakeDB) WebhooksStore() webhooks.Store { return webhooks.NewStore(noDB{}) }

func (f *fakeDB) WebhooksWriter() webhooks.Writer { return noWebhooksWriter{} }

type noWebhooksWriter struct{}

func (noWebhooksWriter) InTx(context.Context, func(webhooks.TxQueries) error) error { return errNoDB }

type noDestinationsWriter struct{}

func (noDestinationsWriter) InTx(context.Context, func(destinations.TxQueries) error) error {
	return errNoDB
}

var errNoDB = errors.New("no database in this test")

// noDB is a database that answers every statement with errNoDB.
type noDB struct{}

func (noDB) Begin(context.Context) (pgx.Tx, error) { return nil, errNoDB }

func (noDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return nil, errNoDB }

func (noDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errNoDB
}

func (noDB) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, errNoDB }

func (noDB) QueryRow(context.Context, string, ...any) pgx.Row { return noRow{} }

type noRow struct{}

func (noRow) Scan(...any) error { return errNoDB }

type fakeDestinationsStore struct{}

func (fakeDestinationsStore) ListDestinations(context.Context, destdb.ListDestinationsParams) (
	[]destdb.ListDestinationsRow, error) {
	return nil, nil
}

func (fakeDestinationsStore) GetDestination(context.Context, destdb.GetDestinationParams) (destdb.GetDestinationRow,
	error) {
	return destdb.GetDestinationRow{}, pgx.ErrNoRows
}

func (fakeDestinationsStore) GetPlaySource(context.Context, destdb.GetPlaySourceParams) (destdb.GetPlaySourceRow, error) {
	return destdb.GetPlaySourceRow{}, pgx.ErrNoRows
}

func (fakeDestinationsStore) ListDestinationRoutes(context.Context, destdb.ListDestinationRoutesParams) (
	[]destdb.ListDestinationRoutesRow, error) {
	return nil, nil
}

func (fakeDestinationsStore) ListDestinationTeams(context.Context, destdb.ListDestinationTeamsParams) (
	[]destdb.ListDestinationTeamsRow, error) {
	return nil, nil
}

func (fakeDestinationsStore) ListRouteDestinationRefs(context.Context, destdb.ListRouteDestinationRefsParams) (
	[]destdb.ListRouteDestinationRefsRow, error) {
	return nil, nil
}

func (fakeDestinationsStore) ListDestinationInfo(context.Context, int64) ([]destdb.ListDestinationInfoRow, error) {
	return nil, nil
}

// ListMentionWarnings answers no warnings.
func (fakeDestinationsStore) ListMentionWarnings(context.Context, destdb.ListMentionWarningsParams) (
	[]destdb.ListMentionWarningsRow, error) {
	return nil, nil
}

// ClockStore reads the development clock of devOffset.
func (f *fakeDB) ClockStore() devmode.ClockStore { return fakeClockStore{f: f} }

type fakeClockStore struct {
	devmode.ClockStore
	f *fakeDB
}

func (s fakeClockStore) GetDevClockOffset(context.Context) (int64, error) {
	if s.f.devErr != nil {
		return 0, s.f.devErr
	}
	if s.f.devOffset == nil {
		return 0, pgx.ErrNoRows
	}
	return *s.f.devOffset, nil
}

// fakeUsersStore has an Admin, so the bootstrap step creates nothing.
type fakeUsersStore struct{ users.Store }

func (fakeUsersStore) CountAdmins(context.Context, int64) (int64, error) { return 1, nil }

// fakeAuthStore holds the allocation of Permissions to Roles.
type fakeAuthStore struct{ auth.Store }

func (fakeAuthStore) ListRolePermissions(context.Context) ([]adb.RolePermission, error) {
	return []adb.RolePermission{{Role: "admin", Permission: "users:read"}, {Role: "responder", Permission: "alerts:read"},
		{Role: "viewer", Permission: "alerts:read"}}, nil
}

// fakeKeyringStore keeps keyring_state and replicas in memory; err fails every call, recordErr the replica records.
type fakeKeyringStore struct {
	mu        sync.Mutex
	state     *kdb.GetKeyringStateRow
	replicas  map[string]kdb.RecordReplicaParams
	err       error
	recordErr error
}

func (s *fakeKeyringStore) GetKeyringState(context.Context) (kdb.GetKeyringStateRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return kdb.GetKeyringStateRow{}, s.err
	}
	if s.state == nil {
		return kdb.GetKeyringStateRow{}, pgx.ErrNoRows
	}
	return *s.state, nil
}

func (s *fakeKeyringStore) CreateKeyringState(_ context.Context, arg kdb.CreateKeyringStateParams) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != nil {
		return 0, nil
	}
	s.state = &kdb.GetKeyringStateRow{ActiveKeyID: arg.ActiveKeyID, ActivatedAt: arg.ActivatedAt,
		CanaryCiphertext: arg.CanaryCiphertext, CanaryKeyID: arg.ActiveKeyID}
	return 1, nil
}

func (s *fakeKeyringStore) GetActiveKeyID(context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.ActiveKeyID, nil
}

func (s *fakeKeyringStore) setActive(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.ActiveKeyID, s.state.CanaryKeyID = id, id
}

func (s *fakeKeyringStore) RecordReplica(_ context.Context, arg kdb.RecordReplicaParams) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recordErr != nil {
		return s.recordErr
	}
	if s.replicas == nil {
		s.replicas = map[string]kdb.RecordReplicaParams{}
	}
	s.replicas[arg.ReplicaID] = arg
	return nil
}

func (s *fakeKeyringStore) DeleteReplica(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.replicas, id)
	return nil
}

func (s *fakeKeyringStore) ListLiveReplicas(context.Context, time.Time) ([]kdb.Replica, error) {
	return nil, errors.New("not used by the runtime")
}

func (s *fakeKeyringStore) replicaCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.replicas)
}

// fakeOrgStore keeps the Organization and its outbound address policy in memory; err fails every call.
type fakeOrgStore struct {
	mu     sync.Mutex
	org    *odb.CreateOrganizationParams
	policy *odb.CreateOutboundPolicyParams
	err    error
}

func (s *fakeOrgStore) GetOrganization(context.Context) (odb.GetOrganizationRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return odb.GetOrganizationRow{}, s.err
	}
	if s.org == nil {
		return odb.GetOrganizationRow{}, pgx.ErrNoRows
	}
	return odb.GetOrganizationRow{ID: 1, PublicID: s.org.PublicID, Name: s.org.Name}, nil
}

func (s *fakeOrgStore) CreateOrganization(_ context.Context, arg odb.CreateOrganizationParams) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.org = &arg
	return 1, nil
}

func (s *fakeOrgStore) CreateOutboundPolicy(_ context.Context, arg odb.CreateOutboundPolicyParams) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.policy != nil {
		return 0, nil
	}
	s.policy = &arg
	return 1, nil
}

func (s *fakeOrgStore) GetOutboundPolicy(context.Context, int64) (odb.GetOutboundPolicyRow, error) {
	return odb.GetOutboundPolicyRow{}, errors.New("not used by the runtime")
}

func (f *fakeDB) Check(context.Context, *logging.Logger) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checked = true
	return f.checkErr
}

func (f *fakeDB) Migrate(context.Context, *logging.Logger) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.migrated = true
	return f.migrateErr
}

func (f *fakeDB) CheckSchema(context.Context, *logging.Logger) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.schema = true
	return f.schemaErr
}

func (f *fakeDB) Ping(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pingErr
}

func (f *fakeDB) RegisterMetrics() { f.metrics = true }

func (f *fakeDB) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++
}

// syncBuffer collects log lines written while the test reads them.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) events(t *testing.T) []map[string]any {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var lines []map[string]any
	for line := range strings.Lines(b.buf.String()) {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		lines = append(lines, m)
	}
	return lines
}

func names(lines []map[string]any) []string {
	var out []string
	for _, l := range lines {
		out = append(out, l["event"].(string))
	}
	return out
}

// testKey is a master key for the tests: 32 bytes of "k" in base64. otherKey is another.
const (
	testKey  = "a2tra2tra2tra2tra2tra2tra2tra2tra2tra2tra2s="
	otherKey = "b29vb29vb29vb29vb29vb29vb29vb29vb29vb29vb28="
)

func env(extra ...string) []string {
	return append([]string{
		"MUSTER_DATABASE_URL=postgres://muster:pw@127.0.0.1:1/muster?sslmode=disable&connect_timeout=1",
		"MUSTER_SECRET_KEYS=" + testKey,
		"MUSTER_PUBLIC_URL=http://localhost:8080",
		"MUSTER_LISTEN_APP=127.0.0.1:0",
		"MUSTER_LISTEN_INGEST=127.0.0.1:0",
		"MUSTER_LISTEN_INTERNAL=127.0.0.1:0",
	}, extra...)
}

func options(fake *fakeDB, out io.Writer, environ []string) Options {
	return Options{
		Environ: environ,
		Stdout:  out,
		open:    func(context.Context, config.Config) (database, error) { return fake, nil },
		grace:   2 * time.Second,
	}
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func post(t *testing.T, url, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// running starts Run in the background and returns the addresses once it serves.
func running(t *testing.T, opts Options) (server.Addresses, context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	addrs := make(chan server.Addresses, 1)
	opts.serving = func(a server.Addresses) { addrs <- a }
	done := make(chan error, 1)
	go func() { done <- Run(ctx, opts) }()
	select {
	case a := <-addrs:
		return a, cancel, done
	case err := <-done:
		cancel()
		t.Fatalf("Run returned before serving: %v", err)
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("Run did not serve within 10s")
	}
	return server.Addresses{}, cancel, done
}

func TestRunAndShutdown(t *testing.T) {
	fake := &fakeDB{}
	var out syncBuffer
	addrs, cancel, done := running(t, options(fake, &out, env("MUSTER_DATABASE_HOST=ignored")))
	if addrs.App != addrs.Ingest {
		t.Errorf("app %s and ingest %s are on the same address and must share one port", addrs.App, addrs.Ingest)
	}
	internal := "http://" + addrs.Internal
	if code, body := get(t, internal+"/health/ready"); code != http.StatusOK || body != "ok\n" {
		t.Errorf("ready = %d %q", code, body)
	}
	if code, _ := get(t, internal+"/health/live"); code != http.StatusOK {
		t.Errorf("live = %d", code)
	}
	// The clock skew check runs at once in the background.
	_, metrics := get(t, internal+"/metrics")
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(metrics, "\nmuster_clock_skew_seconds ") &&
		time.Now().Before(deadline); _, metrics = get(t, internal+"/metrics") {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(metrics, "muster_build_info{") || !strings.Contains(metrics, "\nmuster_leader 0\n") ||
		!strings.Contains(metrics, "\nmuster_clock_skew_seconds ") {
		t.Errorf("/metrics lacks muster_build_info, muster_leader or muster_clock_skew_seconds:\n%s", metrics)
	}
	if code, _ := get(t, "http://"+addrs.App+"/api/v1/ingest"); code != http.StatusNotFound {
		t.Errorf("the ingest handler answered %d, want 404 until the ingestion route exists", code)
	}
	if code, body := get(t, "http://"+addrs.App+"/api/v1/callbacks/mattermost/CN000000000000"); code != http.StatusOK ||
		body != "{}" {
		t.Errorf("the Mattermost callback answered %d %q, want 200 {}", code, body)
	}
	if code, _ := get(t, "http://"+addrs.App+"/"); code != http.StatusOK && code != http.StatusServiceUnavailable {
		t.Errorf("the SPA answered %d", code)
	}

	fake.mu.Lock()
	fake.pingErr = errors.New("down")
	fake.mu.Unlock()
	if code, body := get(t, internal+"/health/ready"); code != http.StatusServiceUnavailable || body != "database unavailable\n" {
		t.Errorf("ready without the database = %d %q", code, body)
	}

	begin := time.Now()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v after the shutdown", err)
	}
	if elapsed := time.Since(begin); elapsed > 2*time.Second {
		t.Errorf("the shutdown took %v", elapsed)
	}
	if !fake.checked || fake.migrated || !fake.schema || !fake.metrics || fake.closed != 1 {
		t.Errorf("database %+v: want checked, not migrated, schema checked, metrics, closed once", fake)
	}
	lines := out.events(t)
	want := []string{"process_started", "database_settings_conflict", "keyring_loaded", "organization_created",
		"partitions_maintained", "listeners_started", "mattermost_press", "shutdown_requested", "process_stopped"}
	if strings.Join(names(lines), " ") != strings.Join(want, " ") {
		t.Fatalf("events %v, want %v", names(lines), want)
	}
	if lines[1]["used"] != "MUSTER_DATABASE_URL" || lines[1]["level"] != "WARN" ||
		lines[6]["outcome"] != "invalid_request" ||
		lines[7]["level"] != "WARN" || lines[7]["grace_seconds"] != float64(2) {
		t.Errorf("lines %v", lines)
	}
	d := net.Dialer{Timeout: time.Second}
	if conn, err := d.DialContext(t.Context(), "tcp", addrs.Internal); err == nil {
		_ = conn.Close()
		t.Error("the internal listener still accepts connections")
	}
}

func TestMigrateOnStart(t *testing.T) {
	for _, tt := range []struct {
		name string
		opts func(Options) Options
		want bool
	}{
		{"off", func(o Options) Options { return o }, false},
		{"MUSTER_MIGRATE_ON_START", func(o Options) Options {
			o.Environ = append(o.Environ, "MUSTER_MIGRATE_ON_START=true")
			return o
		}, true},
		{"development", func(o Options) Options {
			o.Development = true
			return o
		}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeDB{}
			_, cancel, done := running(t, tt.opts(options(fake, io.Discard, env())))
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if fake.migrated != tt.want {
				t.Errorf("migrated %v, want %v", fake.migrated, tt.want)
			}
		})
	}
}

func TestPublicURLInsecure(t *testing.T) {
	for _, tt := range []struct {
		url  string
		want bool
	}{
		{"http://192.0.2.10:8080", true},
		{"http://muster.example.org", true},
		{"http://localhost:8080", false},
		{"http://127.0.0.1:8080", false},
		{"https://192.0.2.10:8443", false},
	} {
		t.Run(tt.url, func(t *testing.T) {
			var out syncBuffer
			_, cancel, done := running(t, options(&fakeDB{}, &out, env("MUSTER_PUBLIC_URL="+tt.url)))
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			var warned []map[string]any
			for _, l := range out.events(t) {
				if l["event"] == "public_url_insecure" {
					warned = append(warned, l)
				}
			}
			switch {
			case !tt.want && len(warned) != 0:
				t.Errorf("logged %v", warned)
			case tt.want && (len(warned) != 1 || warned[0]["level"] != "WARN" ||
				warned[0]["host"] != strings.TrimPrefix(tt.url, "http://")):
				t.Errorf("public_url_insecure lines %v, want one WARN with the host", warned)
			}
		})
	}
	// The other commands serve no pages, so they do not warn.
	var out syncBuffer
	if err := Migrate(t.Context(), options(&fakeDB{}, &out, env("MUSTER_PUBLIC_URL=http://192.0.2.10:8080"))); err != nil {
		t.Fatal(err)
	}
	if got := names(out.events(t)); slices.Contains(got, "public_url_insecure") {
		t.Errorf("muster migrate logged %v", got)
	}
}

func TestStartupFailures(t *testing.T) {
	var lc net.ListenConfig
	busy, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	tests := []struct {
		name       string
		fake       *fakeDB
		environ    []string
		openErr    error
		want       string
		wantClosed int
	}{
		{name: "open", fake: &fakeDB{}, openErr: errors.New("bad URL"), want: "bad URL"},
		{name: "check", fake: &fakeDB{checkErr: errors.New("PostgreSQL 13.x is not supported")},
			want: "PostgreSQL 13.x is not supported", wantClosed: 1},
		{name: "migrate", fake: &fakeDB{migrateErr: errors.New("syntax error")}, environ: []string{"MUSTER_MIGRATE_ON_START=true"},
			want: "syntax error", wantClosed: 1},
		{name: "schema", fake: &fakeDB{schemaErr: errors.New("database schema version 999 is newer")},
			want: "database schema version 999 is newer", wantClosed: 1},
		{name: "listen", fake: &fakeDB{}, environ: []string{"MUSTER_LISTEN_INTERNAL=" + busy.Addr().String()},
			want: "(MUSTER_LISTEN_INTERNAL)", wantClosed: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out syncBuffer
			opts := options(tt.fake, &out, env(tt.environ...))
			if tt.openErr != nil {
				opts.open = func(context.Context, config.Config) (database, error) { return nil, tt.openErr }
			}
			err := Run(t.Context(), opts)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Run = %v, want %q", err, tt.want)
			}
			lines := out.events(t)
			last := lines[len(lines)-1]
			if last["event"] != "startup_failed" || last["level"] != "ERROR" || !strings.Contains(last["error"].(string), tt.want) {
				t.Errorf("last line %v", last)
			}
			if tt.fake.closed != tt.wantClosed {
				t.Errorf("closed %d times, want %d", tt.fake.closed, tt.wantClosed)
			}
		})
	}
}

func TestConfigError(t *testing.T) {
	var out syncBuffer
	err := Run(t.Context(), options(&fakeDB{}, &out, env("MUSTER_DATABASE_PORT=abc")))
	if err == nil || err.Error() != `invalid MUSTER_DATABASE_PORT: "abc" is not a port number` {
		t.Errorf("Run = %v", err)
	}
	if err := Migrate(t.Context(), options(&fakeDB{}, &out, nil)); err == nil ||
		!strings.Contains(err.Error(), "MUSTER_PUBLIC_URL is required") {
		t.Errorf("Migrate = %v", err)
	}
	if lines := out.events(t); len(lines) != 0 {
		t.Errorf("logged before the logger exists: %v", lines)
	}
}

func TestMigrate(t *testing.T) {
	fake := &fakeDB{}
	var out syncBuffer
	if err := Migrate(t.Context(), options(fake, &out, env())); err != nil {
		t.Fatal(err)
	}
	if !fake.checked || !fake.migrated || fake.schema || fake.closed != 1 {
		t.Errorf("database %+v", fake)
	}
	fake = &fakeDB{migrateErr: errors.New("database schema version 999 is newer than this binary knows (1)")}
	if err := Migrate(t.Context(), options(fake, &out, env())); err == nil || fake.closed != 1 {
		t.Errorf("Migrate = %v, closed %d", err, fake.closed)
	}
	fake = &fakeDB{}
	if err := Migrate(t.Context(), options(fake, &out, env("MUSTER_SECRET_KEYS="))); err == nil ||
		!strings.Contains(err.Error(), "MUSTER_SECRET_KEYS is empty") || fake.checked {
		t.Errorf("Migrate without a key = %v, database checked %v", err, fake.checked)
	}
	fake = &fakeDB{}
	if err := Migrate(t.Context(), options(fake, &out, env("MUSTER_SECRET_KEYS="+keyring.DevelopmentKey))); err != nil {
		t.Errorf("Migrate with the development key = %v", err)
	}
	fake = &fakeDB{checkErr: errors.New("pooler")}
	if err := Migrate(t.Context(), options(fake, &out, env())); err == nil || fake.migrated {
		t.Errorf("Migrate after a failed check = %v, migrated %v", err, fake.migrated)
	}
}

// TestRealDatabaseUnreachable runs the real internal/db against an address where nothing listens.
func TestRealDatabaseUnreachable(t *testing.T) {
	var out syncBuffer
	err := Run(t.Context(), Options{Environ: env(), Stdout: &out})
	if err == nil || !strings.HasPrefix(err.Error(), "connect to the database (main connection)") {
		t.Fatalf("Run = %v", err)
	}
	if strings.Contains(err.Error(), ":pw@") {
		t.Errorf("the error carries the password: %v", err)
	}
}

func TestListenerOf(t *testing.T) {
	if got := listenerOf(&server.ListenerError{Listener: "app", Err: io.EOF}); got != "app" {
		t.Errorf("listenerOf = %q", got)
	}
	if got := listenerOf(io.EOF); got != "unknown" {
		t.Errorf("listenerOf = %q", got)
	}
}

// TestReadinessDuringShutdown holds a request in progress on the app listener through the shutdown: meanwhile
// readiness answers 503, and the process ends once the request goes away.
func TestReadinessDuringShutdown(t *testing.T) {
	var out syncBuffer
	addrs, cancel, done := running(t, options(&fakeDB{}, &out, env("MUSTER_LISTEN_INGEST=127.0.0.1:0")))
	var d net.Dialer
	conn, err := d.DialContext(t.Context(), "tcp", addrs.App)
	if err != nil {
		t.Fatal(err)
	}
	// A request whose headers have not ended keeps its connection active.
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: muster\r\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	cancel()
	deadline := time.Now().Add(5 * time.Second)
	for {
		code, body := get(t, "http://"+addrs.Internal+"/health/ready")
		if code == http.StatusServiceUnavailable && body == "shutting down\n" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("readiness during the shutdown: %d %q", code, body)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if code, _ := get(t, "http://"+addrs.Internal+"/health/live"); code != http.StatusOK {
		t.Errorf("liveness during the shutdown: %d", code)
	}
	select {
	case err := <-done:
		t.Fatalf("Run returned while a request was in progress: %v", err)
	default:
	}
	_ = conn.Close()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
}

// blockingDB waits in Check until its context ends, like a migration lock held by another replica.
type blockingDB struct{ fakeDB }

func (b *blockingDB) Check(ctx context.Context, _ *logging.Logger) error {
	<-ctx.Done()
	return ctx.Err()
}

// TestSignalDuringStartup ends the context while startup waits: the server stops cleanly and exits 0, muster migrate
// reports that it was stopped.
func TestSignalDuringStartup(t *testing.T) {
	for _, run := range []struct {
		name string
		f    func(context.Context, Options) error
		want error
	}{{"server", Run, nil}, {"migrate", Migrate, errStopped}} {
		t.Run(run.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			var out syncBuffer
			opts := options(nil, &out, env())
			opts.open = func(context.Context, config.Config) (database, error) { return &blockingDB{}, nil }
			done := make(chan error, 1)
			go func() { done <- run.f(ctx, opts) }()
			time.Sleep(20 * time.Millisecond)
			cancel()
			if err := <-done; !errors.Is(err, run.want) {
				t.Fatalf("got %v, want %v", err, run.want)
			}
			got := names(out.events(t))
			want := []string{"process_started", "shutdown_requested", "process_stopped"}
			if strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("events %v, want %v", got, want)
			}
		})
	}
}

// TestStartupCreatesRuntimeRows: a first start writes the active key with its canary, the Organization with its
// outbound address policy and the replica record under the migration lock; the record goes at the shutdown, and a
// second start changes nothing.
func TestStartupCreatesRuntimeRows(t *testing.T) {
	fake := &fakeDB{}
	_, cancel, done := running(t, options(fake, io.Discard, env()))
	if fake.keys.replicaCount() != 1 {
		t.Errorf("%d replica records while serving, want 1", fake.keys.replicaCount())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if fake.locked != 1 || fake.keys.state == nil || fake.org.org == nil || fake.org.policy == nil {
		t.Fatalf("after the first start: locked %d, state %v, organization %v, policy %v", fake.locked,
			fake.keys.state, fake.org.org, fake.org.policy)
	}
	if fake.keys.replicaCount() != 0 {
		t.Errorf("%d replica records after the shutdown, want 0", fake.keys.replicaCount())
	}
	if want := keyring.KeyID([]byte(strings.Repeat("k", 32))); fake.keys.state.ActiveKeyID != want {
		t.Errorf("active key %s, want the first key %s", fake.keys.state.ActiveKeyID, want)
	}
	if fake.org.org.Name != "Muster" || fake.org.policy.Policy != "standard" {
		t.Errorf("organization %+v, policy %+v", fake.org.org, fake.org.policy)
	}
	state, org := *fake.keys.state, *fake.org.org

	var out syncBuffer
	_, cancel, done = running(t, options(fake, &out, env("MUSTER_SECRET_KEYS="+otherKey+","+testKey)))
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fake.profiles.orgs, []int64{1, 2, 1, 2}) {
		t.Errorf("Message profile bootstrap across two starts for Organizations %v", fake.profiles.orgs)
	}
	if !sameState(*fake.keys.state, state) || fake.org.org.PublicID != org.PublicID {
		t.Errorf("a second start changed the rows")
	}
	if got := names(out.events(t)); slices.Contains(got, "organization_created") {
		t.Errorf("a second start logged organization_created: %v", got)
	}
}

func sameState(a, b kdb.GetKeyringStateRow) bool {
	return a.ActiveKeyID == b.ActiveKeyID && a.CanaryKeyID == b.CanaryKeyID &&
		bytes.Equal(a.CanaryCiphertext, b.CanaryCiphertext)
}

func TestKeyringRefusals(t *testing.T) {
	tests := []struct {
		name        string
		environ     []string
		development bool
		want        string
	}{
		{"empty", []string{"MUSTER_SECRET_KEYS="}, false,
			"MUSTER_SECRET_KEYS is empty: generate a key with `openssl rand -base64 32`"},
		{"placeholder", []string{"MUSTER_SECRET_KEYS=" + keyring.Placeholder}, false,
			"MUSTER_SECRET_KEYS still holds the placeholder of the compose example: generate a key with " +
				"`openssl rand -base64 32`"},
		{"development key", []string{"MUSTER_SECRET_KEYS=" + keyring.DevelopmentKey}, false,
			"MUSTER_SECRET_KEYS holds the published development key"},
		{"not a key", []string{"MUSTER_SECRET_KEYS=" + testKey + ",a2V5"}, true,
			"MUSTER_SECRET_KEYS: key 2 is not a base64-encoded key of 32 bytes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeDB{}
			var out syncBuffer
			opts := options(fake, &out, env(tt.environ...))
			opts.Development = tt.development
			err := Run(t.Context(), opts)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Run = %v, want %q", err, tt.want)
			}
			if fake.checked {
				t.Error("the database was opened before the Keyring was checked")
			}
			if last := out.events(t)[len(out.events(t))-1]; last["event"] != "startup_failed" {
				t.Errorf("last line %v", last)
			}
		})
	}
}

// TestDevelopmentKeyInDevelopmentMode: muster dev, also with --replica, runs with the development key and stores the
// demo OIDC configuration, which allows loopback; outside development mode there is no demo.
func TestDevelopmentKeyInDevelopmentMode(t *testing.T) {
	fake := &fakeDB{}
	opts := options(fake, io.Discard, env("MUSTER_SECRET_KEYS="+keyring.DevelopmentKey))
	opts.Development = true
	_, cancel, done := running(t, opts)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(fake.oidc.demo) != 1 || fake.oidc.demo[0].IssuerUrl != "http://127.0.0.1:18090" ||
		fake.oidc.demo[0].DisplayName.String != "Example SSO" || len(fake.oidc.demo[0].ClientSecretCiphertext) == 0 {
		t.Errorf("demo = %+v", fake.oidc.demo)
	}
	if len(fake.oidc.allowed) != 1 || fake.oidc.allowed[0] != "127.0.0.0/8" {
		t.Errorf("allowed = %v", fake.oidc.allowed)
	}
	if len(fake.oidc.audited) != 1 || fake.oidc.audited[0] != "oidc_settings.updated" {
		t.Errorf("audited = %v", fake.oidc.audited)
	}
	if len(fake.integ.created) != 1 || fake.integ.created[0].Name != "dev-alertmanager" ||
		string(fake.integ.created[0].StaticLabels) != `{"cluster":"dev"}` {
		t.Errorf("demo integration = %+v", fake.integ.created)
	}
	if len(fake.conns.created) != 1 || fake.conns.created[0].Name != "Example Mattermost" ||
		fake.conns.created[0].ServerUrl.String != "http://127.0.0.1:18065" ||
		!slices.Equal(fake.conns.audited, []string{"connection.created"}) {
		t.Errorf("demo connection = %+v, audited %v", fake.conns.created, fake.conns.audited)
	}
	if len(fake.integ.tokens) != 1 || len(fake.integ.tokens[0].TokenHash) != 32 {
		t.Errorf("demo integration token = %+v", fake.integ.tokens)
	}
	if !slices.Equal(fake.integ.audited, []string{"integration.created", "integration_token.created"}) {
		t.Errorf("integration audited = %v", fake.integ.audited)
	}
	if len(fake.route.defaults) != 1 || fake.route.defaults[0].Name != routing.DefaultName ||
		!slices.Equal(fake.route.defaults[0].GroupKey, []string{"alertname", "severity", "cluster"}) {
		t.Errorf("default route = %+v", fake.route.defaults)
	}

	plain := &fakeDB{}
	_, cancel, done = running(t, options(plain, io.Discard, env()))
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(plain.oidc.demo) != 0 || len(plain.oidc.allowed) != 0 || len(plain.integ.created) != 0 {
		t.Errorf("a server outside development mode stored the demo: %v, %v, %v", plain.oidc.demo, plain.oidc.allowed,
			plain.integ.created)
	}
}

func TestKeyCanaryFailed(t *testing.T) {
	fake := &fakeDB{}
	_, cancel, done := running(t, options(fake, io.Discard, env()))
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	fake.closed = 0
	var out syncBuffer
	err := Run(t.Context(), options(fake, &out, env("MUSTER_SECRET_KEYS="+otherKey)))
	if !errors.Is(err, keyring.ErrKeyMismatch) || err.Error() != "master key does not match the database" {
		t.Fatalf("Run = %v", err)
	}
	lines := out.events(t)
	got := names(lines)
	if want := []string{"process_started", "key_canary_failed", "startup_failed"}; strings.Join(got, " ") !=
		strings.Join(want, " ") {
		t.Fatalf("events %v, want %v", got, want)
	}
	if lines[1]["level"] != "ERROR" || lines[1]["error"] != "master key does not match the database" {
		t.Errorf("line %v", lines[1])
	}
	if fake.closed != 1 || fake.keys.replicaCount() != 0 {
		t.Errorf("closed %d, replica records %d", fake.closed, fake.keys.replicaCount())
	}
}

// TestActiveKeyNotHeld: a running replica that sees an active key it does not hold stops with the canary error and
// removes its record.
func TestActiveKeyNotHeld(t *testing.T) {
	fake := &fakeDB{}
	var out syncBuffer
	opts := options(fake, &out, env())
	opts.keyRecordRefresh = 10 * time.Millisecond
	_, cancel, done := running(t, opts)
	defer cancel()
	fake.keys.setActive("k-unknown")
	select {
	case err := <-done:
		if !errors.Is(err, keyring.ErrKeyMismatch) {
			t.Fatalf("Run = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the replica did not stop")
	}
	got := names(out.events(t))
	if !slices.Contains(got, "active_key_not_held") || slices.Contains(got, "process_stopped") {
		t.Errorf("events %v", got)
	}
	if fake.keys.replicaCount() != 0 {
		t.Errorf("%d replica records after the stop", fake.keys.replicaCount())
	}
}

func TestBootstrapFailures(t *testing.T) {
	tests := []struct {
		name string
		fake *fakeDB
		want string
	}{
		{"lock", &fakeDB{lockErr: errors.New("take the migration lock: boom")}, "take the migration lock: boom"},
		{"keyring state", &fakeDB{keys: fakeKeyringStore{err: errors.New("boom")}}, "read the key canary: boom"},
		{"organization", &fakeDB{org: fakeOrgStore{err: errors.New("boom")}},
			"start-up step organization: read the organization: boom"},
		{"replica record", &fakeDB{keys: fakeKeyringStore{recordErr: errors.New("boom")}}, "record the keys of replica"},
		{"partitions", &fakeDB{partitionErr: errors.New("boom")}, "start-up step partitions: boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Run(t.Context(), options(tt.fake, io.Discard, env()))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Run = %v, want %q", err, tt.want)
			}
			if tt.fake.closed != 1 {
				t.Errorf("closed %d times", tt.fake.closed)
			}
		})
	}
}

// fakeAdminStore finds the account bob and records the password reset of the CLI.
type fakeAdminStore struct {
	users.AdminStore
	audit []auditdb.InsertAuditEntryParams
}

func (s *fakeAdminStore) GetUserByLogin(_ context.Context, arg udb.GetUserByLoginParams) (udb.GetUserByLoginRow,
	error) {
	if arg.Login != "bob" || arg.OrgID != 1 {
		return udb.GetUserByLoginRow{}, pgx.ErrNoRows
	}
	return udb.GetUserByLoginRow{ID: 2, PublicID: "SRBBBBBBBBBBBB", Name: "Bob", Status: "active"}, nil
}

func (s *fakeAdminStore) InTx(_ context.Context, f func(users.AdminQueries) error) error { return f(s) }

func (s *fakeAdminStore) LockUser(context.Context, udb.LockUserParams) (int64, error) { return 2, nil }

func (s *fakeAdminStore) GetUser(context.Context, udb.GetUserParams) (udb.GetUserRow, error) {
	return udb.GetUserRow{ID: 2, PublicID: "SRBBBBBBBBBBBB", Name: "Bob", Status: "active", HasPassword: true}, nil
}

func (s *fakeAdminStore) ResetUserPassword(context.Context, udb.ResetUserPasswordParams) (int64, error) {
	return 1, nil
}

func (s *fakeAdminStore) EndSessionsOfUser(context.Context, udb.EndSessionsOfUserParams) (int64, error) {
	return 1, nil
}

func (s *fakeAdminStore) RevokeTokensOfUser(context.Context, udb.RevokeTokensOfUserParams) (int64, error) {
	return 0, nil
}

func (s *fakeAdminStore) SupersedePasswordSetups(context.Context, udb.SupersedePasswordSetupsParams) (int64, error) {
	return 0, nil
}

func (s *fakeAdminStore) InsertAuditEntry(_ context.Context, arg auditdb.InsertAuditEntryParams) error {
	s.audit = append(s.audit, arg)
	return nil
}

// TestResetPassword is the runtime of `muster admin reset-password` (C-03.FR-11): settings, connection and schema
// checks, the Organization, then the reset recorded by the CLI actor; it needs no master key.
// TestDevClockServed: in development mode the internal listener serves the development clock, read from the database
// at start; outside it the path does not exist.
func TestDevClockServed(t *testing.T) {
	offset := int64(3600)
	fake := &fakeDB{devOffset: &offset}
	opts := options(fake, io.Discard, env("MUSTER_SECRET_KEYS="+keyring.DevelopmentKey))
	opts.Development = true
	addrs, cancel, done := running(t, opts)
	code, body := get(t, "http://"+addrs.Internal+devmode.ClockPath)
	if code != http.StatusOK || !strings.Contains(body, `"offset_seconds":3600`) {
		t.Errorf("dev clock = %d %s", code, body)
	}
	if code, _ := get(t, "http://"+addrs.Internal+"/health/live"); code != http.StatusOK {
		t.Errorf("health under the dev clock = %d", code)
	}
	if code, body := post(t, "http://"+addrs.Internal+devmode.GatewayCallsPath, `{`); code != http.StatusBadRequest {
		t.Errorf("the gateway calls hook in development mode = %d %s", code, body)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	addrs, cancel, done = running(t, options(&fakeDB{}, io.Discard, env()))
	if code, _ := get(t, "http://"+addrs.Internal+devmode.ClockPath); code != http.StatusNotFound {
		t.Errorf("dev clock outside development mode = %d", code)
	}
	if code, _ := post(t, "http://"+addrs.Internal+devmode.GatewayCallsPath,
		`{"user_id":"SR1","connection_id":"CN1","alert_group_ids":["AG1"]}`); code != http.StatusNotFound {
		t.Errorf("the gateway calls hook outside development mode = %d", code)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestResetPasswordUnderDev is D245: under muster dev the command runs on the development clock of the database, so
// that what it writes agrees with the replicas.
func TestResetPasswordUnderDev(t *testing.T) {
	admin := &fakeAdminStore{}
	offset := int64(86400)
	fake := &fakeDB{admin: admin, devOffset: &offset}
	fake.org.org = &odb.CreateOrganizationParams{PublicID: "RG0000000000AA", Name: "Muster"}
	opts := options(fake, io.Discard, env())
	opts.Development = true
	if _, err := ResetPassword(t.Context(), opts, PasswordReset{Actor: "ops", Login: "bob",
		Password: "bob-new-password"}); err != nil {
		t.Fatal(err)
	}
	if len(admin.audit) != 1 || time.Until(admin.audit[0].At) < 23*time.Hour {
		t.Errorf("audit at %v, want a day ahead", admin.audit[0].At)
	}
	fake.devErr = errors.New("down")
	if _, err := ResetPassword(t.Context(), opts, PasswordReset{Actor: "ops", Login: "bob",
		Password: "bob-new-password"}); err == nil {
		t.Error("reset-password without the development clock: no error")
	}
	tf := &fakeDB{totp: &fakeTOTPStore{}, devErr: errors.New("down")}
	tf.org.org = fake.org.org
	topts := options(tf, io.Discard, env())
	topts.Development = true
	if _, _, err := ResetTOTP(t.Context(), topts, TOTPReset{Actor: "ops", Login: "bob"}); err == nil {
		t.Error("reset-totp without the development clock: no error")
	}
	tf.devErr = nil
	if _, _, err := ResetTOTP(t.Context(), topts, TOTPReset{Actor: "ops", Login: "bob"}); err != nil {
		t.Errorf("reset-totp under dev: %v", err)
	}
}

// TestReplayIngest is muster ingest replay in the runtime: the checks, the Organization and the business clock, then
// the replay recorded with the --actor name; under muster dev the development clock dates it.
func TestReplayIngest(t *testing.T) {
	offset := int64(86400)
	fake := &fakeDB{devOffset: &offset}
	fake.org.org = &odb.CreateOrganizationParams{PublicID: "RG0000000000AA", Name: "Muster"}
	var out syncBuffer
	opts := options(fake, &out, env())
	opts.Development = true
	replay := IngestReplay{Since: time.Hour, SinceText: "1h", Actor: "ops-alice"}
	got, err := ReplayIngest(t.Context(), opts, replay)
	if err != nil || got.Count != 2 || !fake.checked || !fake.schema || fake.closed != 1 {
		t.Fatalf("= %+v, %v, database %+v", got, err, fake)
	}
	if len(fake.replayAudit) != 1 || fake.replayAudit[0].ActorName.String != "ops-alice" ||
		fake.replayAudit[0].Action != "ingest.replayed" || time.Until(fake.replayAudit[0].At) < 23*time.Hour {
		t.Errorf("audit = %+v", fake.replayAudit)
	}
	for name, f := range map[string]*fakeDB{
		"check":        {checkErr: errors.New("pooler")},
		"schema":       {schemaErr: errors.New("newer")},
		"organization": {},
		"dev clock":    {devErr: errors.New("down")},
	} {
		if name == "dev clock" {
			f.org.org = fake.org.org
		}
		o := options(f, &out, env())
		o.Development = true
		if _, err := ReplayIngest(t.Context(), o, replay); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := ReplayIngest(t.Context(), options(fake, &out, nil), replay); err == nil {
		t.Error("without settings")
	}
}

func TestResetPassword(t *testing.T) {
	admin := &fakeAdminStore{}
	fake := &fakeDB{admin: admin}
	fake.org.org = &odb.CreateOrganizationParams{PublicID: "RG0000000000AA", Name: "Muster"}
	var out syncBuffer
	reset := PasswordReset{Actor: "ops", Login: "bob", Password: "bob-new-password"}
	id, err := ResetPassword(t.Context(), options(fake, &out, env("MUSTER_SECRET_KEYS=")), reset)
	if err != nil || id != "SRBBBBBBBBBBBB" || !fake.checked || !fake.schema || fake.migrated || fake.closed != 1 {
		t.Fatalf("= %s, %v, database %+v", id, err, fake)
	}
	if len(admin.audit) != 1 || admin.audit[0].ActorName.String != "ops" || admin.audit[0].Transport != "cli" {
		t.Errorf("audit = %+v", admin.audit)
	}
	out.mu.Lock()
	log := out.buf.String()
	out.mu.Unlock()
	if strings.Contains(log, "bob-new-password") || !strings.Contains(log, `"actor_kind":"cli"`) {
		t.Errorf("log %s", log)
	}
	reset.Login = "nobody"
	if _, err := ResetPassword(t.Context(), options(fake, &out, env()), reset); !errors.Is(err, users.ErrNotFound) {
		t.Errorf("an unknown login: %v", err)
	}
	for name, f := range map[string]*fakeDB{
		"check":        {checkErr: errors.New("pooler"), admin: admin},
		"schema":       {schemaErr: errors.New("newer"), admin: admin},
		"organization": {admin: admin},
	} {
		if _, err := ResetPassword(t.Context(), options(f, &out, env()), reset); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := ResetPassword(t.Context(), options(fake, &out, nil), reset); err == nil {
		t.Error("without settings")
	}
}

// fakeTOTPStore finds the account bob, who has TOTP, and records the reset of the CLI.
type fakeTOTPStore struct {
	totp.Store
	audit []auditdb.InsertAuditEntryParams
	ended int
}

func (s *fakeTOTPStore) GetTOTPUserByLogin(_ context.Context, arg tdb.GetTOTPUserByLoginParams) (
	tdb.GetTOTPUserByLoginRow, error) {
	if arg.Login != "bob" || arg.OrgID != 1 {
		return tdb.GetTOTPUserByLoginRow{}, pgx.ErrNoRows
	}
	return tdb.GetTOTPUserByLoginRow{ID: 2, PublicID: "SRBBBBBBBBBBBB", Login: "bob", Name: "Bob", Status: "active"}, nil
}

func (s *fakeTOTPStore) InTx(_ context.Context, f func(totp.Queries) error) error { return f(s) }

func (s *fakeTOTPStore) DeleteTOTP(context.Context, tdb.DeleteTOTPParams) (int64, error) {
	return 1, nil
}

func (s *fakeTOTPStore) DeleteRecoveryCodes(context.Context, tdb.DeleteRecoveryCodesParams) (int64, error) {
	return 10, nil
}

func (s *fakeTOTPStore) EndSessionsOfUser(context.Context, tdb.EndSessionsOfUserParams) (int64, error) {
	s.ended++
	return 1, nil
}

func (s *fakeTOTPStore) InsertAuditEntry(_ context.Context, arg auditdb.InsertAuditEntryParams) error {
	s.audit = append(s.audit, arg)
	return nil
}

// TestResetTOTP is the runtime of `muster admin reset-totp` (C-03.FR-11): settings, connection and schema checks, the
// Organization, then the removal of the TOTP recorded by the CLI actor; it needs no master key.
func TestResetTOTP(t *testing.T) {
	store := &fakeTOTPStore{}
	fake := &fakeDB{totp: store}
	fake.org.org = &odb.CreateOrganizationParams{PublicID: "RG0000000000AA", Name: "Muster"}
	var out syncBuffer
	reset := TOTPReset{Actor: "ops", Login: "bob"}
	id, removed, err := ResetTOTP(t.Context(), options(fake, &out, env("MUSTER_SECRET_KEYS=")), reset)
	if err != nil || id != "SRBBBBBBBBBBBB" || !removed || !fake.checked || !fake.schema || fake.migrated ||
		fake.closed != 1 {
		t.Fatalf("= %s, %v, %v, database %+v", id, removed, err, fake)
	}
	if len(store.audit) != 1 || store.audit[0].Action != totp.ActionReset || store.audit[0].ActorName.String != "ops" ||
		store.audit[0].Transport != "cli" || store.ended != 1 {
		t.Errorf("audit = %+v, sessions ended %d times", store.audit, store.ended)
	}
	reset.Login = "nobody"
	if _, _, err := ResetTOTP(t.Context(), options(fake, &out, env()), reset); !errors.Is(err, totp.ErrUserNotFound) {
		t.Errorf("an unknown login: %v", err)
	}
	for name, f := range map[string]*fakeDB{
		"check":        {checkErr: errors.New("pooler"), totp: store},
		"schema":       {schemaErr: errors.New("newer"), totp: store},
		"organization": {totp: store},
	} {
		if _, _, err := ResetTOTP(t.Context(), options(f, &out, env()), reset); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, _, err := ResetTOTP(t.Context(), options(fake, &out, nil), reset); err == nil {
		t.Error("without settings")
	}
}

// TestGroupTimer: the handler of an Alert Group's timer fires only the timers of this Organization that name an
// Alert Group, and hands over what fire returns.
func TestGroupTimer(t *testing.T) {
	var fired []int64
	committed := func(context.Context) {}
	h := groupTimer(7, func(_ context.Context, _ timersdb.DBTX, id int64) (func(context.Context), error) {
		fired = append(fired, id)
		return committed, nil
	})
	id := int64(42)
	for _, c := range []struct {
		org int64
		t   timers.Timer
	}{{8, timers.Timer{AlertGroupID: &id}}, {7, timers.Timer{}}} {
		if after, err := h(t.Context(), nil, c.org, c.t); after != nil || err != nil {
			t.Errorf("%+v = %v", c, err)
		}
	}
	if after, err := h(t.Context(), nil, 7, timers.Timer{AlertGroupID: &id}); after == nil || err != nil ||
		len(fired) != 1 || fired[0] != 42 {
		t.Errorf("fire = %v, fired %v", err, fired)
	}
}

// TestAlertGroupRetentionDeliveries: the Leader task alert_group_retention removes the deliveries of this process's
// Organization after its Alert Group retention (#660), and stops at their failure; another Organization goes on to
// the calls through Notification gateways.
func TestAlertGroupRetentionDeliveries(t *testing.T) {
	business := clock.NewManual(time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC))
	p := &process{orgID: 1, db: &fakeDB{}, delivery: delivery.New(delivery.Config{OrgID: 1,
		Store: delivery.NewStore(noDB{}, noDB{}), Business: business})}
	if _, _, err := p.alertGroupRetention(t.Context(), 1, business.Now()); !errors.Is(err, errNoDB) ||
		!strings.Contains(err.Error(), "retention.alert_details") {
		t.Errorf("this organization = %v", err)
	}
	if _, _, err := p.alertGroupRetention(t.Context(), 2, business.Now()); err == nil ||
		strings.Contains(err.Error(), "retention.alert_details") {
		t.Errorf("another organization = %v", err)
	}
}

// TestDeliveryLeaderTasks: the Leader tasks of delivery act on this process's Organization only.
func TestDeliveryLeaderTasks(t *testing.T) {
	business := clock.NewManual(time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC))
	p := &process{orgID: 1, delivery: delivery.New(delivery.Config{OrgID: 1, Store: delivery.NewStore(noDB{}, noDB{}),
		Business: business}),
		// The gauge of Broken Notification gateways and their reconciliation run in delivery_queue (C-30.FR-8).
		gatewayBroken: &gateways.Broken{OrgID: 1, Store: gateways.NewBrokenStore(noDB{}),
			Lease: db.Lease{Clocks: clock.Clocks{Business: business, Real: business}}}}
	if err := p.deliveryQueue(t.Context(), 2); err != nil {
		t.Errorf("another organization = %v", err)
	}
	if err := p.deliveryQueue(t.Context(), 1); !errors.Is(err, errNoDB) {
		t.Errorf("queue = %v", err)
	}
	if n, err := p.threadReplyRetention(t.Context(), 2, time.Now()); n != 0 || err != nil {
		t.Errorf("another organization = %d, %v", n, err)
	}
	if _, err := p.threadReplyRetention(t.Context(), 1, time.Now()); !errors.Is(err, errNoDB) {
		t.Errorf("retention = %v", err)
	}
	if n, err := p.prunePostCopies(t.Context(), 2, time.Now(), 10); n != 0 || err != nil {
		t.Errorf("another organization = %d, %v", n, err)
	}
	if _, err := p.prunePostCopies(t.Context(), 1, time.Now(), 10); !errors.Is(err, errNoDB) {
		t.Errorf("copies = %v", err)
	}
}

// TestMaintenanceWindowWiring: the Leader task maintenance_window_retention prunes this process's Organization only, and
// the deletion of an Integration, a Route or a Team closes the Maintenance windows of its own object type, in the
// transaction of the deletion and as its actor and Transport (C-34.FR-3).
func TestMaintenanceWindowWiring(t *testing.T) {
	business := clock.NewManual(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
	p := &process{orgID: 1, maintenance: maintenance.New(maintenance.Config{OrgID: 1,
		Store: maintenance.NewStore(noDB{}), Business: business})}
	if n, err := p.maintenanceWindowRetention(t.Context(), 2, business.Now()); n != 0 || err != nil {
		t.Errorf("another organization = %d, %v", n, err)
	}
	if _, err := p.maintenanceWindowRetention(t.Context(), 1, business.Now()); !errors.Is(err, errNoDB) ||
		!strings.Contains(err.Error(), "retention.audit_log") {
		t.Errorf("retention = %v", err)
	}
	actor := audit.User(1, "SR0000000000AD")
	var team teams.WindowCloser = windowCloser[teamsdb.DBTX]{windows: p.maintenance,
		objectType: maintenance.ObjectTeam}
	var route routing.WindowCloser = windowCloser[rdb.DBTX]{windows: p.maintenance,
		objectType: maintenance.ObjectRoute}
	var integration integrations.WindowCloser = windowCloser[idb.DBTX]{windows: p.maintenance,
		objectType: maintenance.ObjectIntegration}
	if err := team.CloseOnDelete(t.Context(), noDB{}, 1, 9, actor, audit.TransportAPI, netip.Addr{}); !errors.Is(err,
		errNoDB) || !strings.Contains(err.Error(), "team 9") {
		t.Errorf("the team's windows = %v", err)
	}
	if err := route.CloseOnDelete(t.Context(), noDB{}, 1, 4, actor, audit.TransportAPI, netip.Addr{}); !errors.Is(err,
		errNoDB) || !strings.Contains(err.Error(), "route 4") {
		t.Errorf("the route's windows = %v", err)
	}
	if err := integration.CloseOnDelete(t.Context(), noDB{}, 2, 4, actor, audit.TransportAPI,
		netip.Addr{}); err == nil {
		t.Error("the windows of another organization were closed")
	}
	// The dispatcher decides through the Maintenance windows whether they keep an Alert Group back, in its
	// transaction (C-34.FR-6 to FR-9): the decision runs on the transaction it is given, and with no database the
	// first query, whether any window is active, fails.
	var keep groups.KeepBack = p.maintenance
	if _, err := keep.Decide(t.Context(), noDB{}, &groups.Group{ID: 1, RouteID: 1}); !errors.Is(err, errNoDB) ||
		!strings.Contains(err.Error(), "maintenance window is active") {
		t.Errorf("the decision = %v", err)
	}
}

// TestHintWakesDelivery: the listener's hint of a change of a Destination or a Connection wakes the delivery worker,
// which may sleep until a token of a limiter that refused and reads the limiters again in its round; other hints do
// not.
func TestHintWakesDelivery(t *testing.T) {
	for typ, want := range map[string]bool{destinations.Hint: true, connections.Hint: true, schedules.Hint: false} {
		w := &delivery.Worker{Log: logging.New(io.Discard, logging.LevelInfo),
			Organizations: func(context.Context) ([]int64, error) { return nil, nil }}
		p := &process{deliverer: w, hub: live.NewHub(1, nil), destinations: &destinations.Service{},
			schedules: &schedules.Service{}, poller: &telegram.Poller{}, bridgePoller: &bridge.Poller{},
			slackSockets: &slack.Sockets{}}
		p.onHint(db.Hint{OrgID: 2, Type: typ})
		ctx, cancel := context.WithCancel(t.Context())
		woken := false
		w.Wait = func(_ context.Context, _ time.Duration, wake <-chan struct{}) {
			select {
			case <-wake:
				woken = true
			default:
			}
			cancel()
		}
		w.Run(ctx)
		if woken != want {
			t.Errorf("the hint %s woke the delivery worker: %v, want %v", typ, woken, want)
		}
	}
}

// TestConfigureWorker: the delivery worker posts to Mattermost Destinations through the Mattermost adapter, with the
// public and ingest addresses of the configuration, and the timer handlers fire the timers of this Organization only,
// each in the timer's transaction.
func TestConfigureWorker(t *testing.T) {
	public, _ := url.Parse("https://muster.example.org")
	ingestURL, _ := url.Parse("https://ingest.example.org")
	business := clock.NewManual(time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC))
	log := logging.New(io.Discard, logging.LevelInfo)
	realClock := clock.NewManual(time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC))
	p := &process{orgID: 1, db: &fakeDB{}, log: log, clocks: clock.Clocks{Business: business, Real: realClock},
		cfg:     config.Config{PublicURL: public, IngestURL: ingestURL, RunbookBaseURL: public},
		replica: keyring.NewRecorder(nil, nil, business, log, "r-1", "host", "v1"),
		worker:  &ingest.Worker{Log: log}, timers: &timers.Worker{Log: log}, deliverer: &delivery.Worker{Log: log},
		openUpdates: &groups.UpdateWorker{Log: log}, gatewaySender: &gateways.Sender{Log: log},
		gatewayBroken: &gateways.Broken{Log: log},
		groups:        groups.New(groups.Config{OrgID: 1, Business: business, Log: log}),
		delivery: delivery.New(delivery.Config{OrgID: 1, Store: delivery.NewStore(noDB{}, noDB{}),
			Business: business}),
		maintenance: maintenance.New(maintenance.Config{OrgID: 1, Store: maintenance.NewStore(noDB{}),
			Business: business})}
	p.chainRuns = escalation.New(escalation.Config{OrgID: 1, Store: escalation.NewStore(noDB{}),
		Business: business}).Runs(escalation.RunsConfig{DB: noDB{}, Groups: p.groups})
	p.ruleRuns = notificationrules.New(notificationrules.Config{OrgID: 1}).Runs(notificationrules.RunsConfig{
		Business: business, TimersChannel: groups.TimersChannel})
	p.pages = escalation.NewPages(escalation.PagesConfig{Rules: p.ruleRuns, Business: business})
	p.configureWorker()
	// The sender keeps the Broken state of the gateways, whose probes this replica leases (C-30.FR-8).
	if b := p.gatewaySender.Broken; b != p.gatewayBroken || b.Lease.Owner != "r-1" {
		t.Errorf("broken gateways = %+v", b)
	}
	// The gateway sender of every replica sends through the Bridge adapter and records page_not_delivered through
	// the dispatcher (C-30.FR-4).
	if s := p.gatewaySender; s.OrgID != 1 || s.Lease.Owner != "r-1" || s.Lease.Duration != gateways.SenderLease ||
		s.Gateway != delivery.Gateway(p.bridge) || s.Pages != gateways.PageRecorder(p.groups) || s.Store == nil {
		t.Errorf("gateway sender = %+v", s)
	}
	if u := p.openUpdates; u.Service != p.groups || u.Lease.Owner != "r-1" || u.Lease.Duration != groups.UpdateLease ||
		u.Lease.Clocks.Real != realClock {
		t.Errorf("open alert group updates = %+v", u)
	}
	// The worker walks the rows of the Maintenance windows' moments, reading each window in the batch's transaction
	// through maintenance (C-34.FR-16): with no database, the read of the window fails.
	if fx, ok := p.openUpdates.Windows.(*maintenance.Effects); !ok {
		t.Errorf("the effects of the maintenance windows = %T", p.openUpdates.Windows)
	} else if _, _, err := fx.Window(t.Context(), noDB{}, 9); !errors.Is(err, errNoDB) ||
		!strings.Contains(err.Error(), "maintenance window 9") {
		t.Errorf("the window of a batch = %v", err)
	}
	a, ok := p.deliverer.Adapters[delivery.TypeMattermost].(*mattermost.Adapter)
	if !ok || a.PublicURL != "https://muster.example.org" || a.IngestURL != "https://ingest.example.org" ||
		a.Targets != mattermost.Targets(p.connections) {
		t.Fatalf("adapters = %+v", p.deliverer.Adapters)
	}
	if tg, ok := p.deliverer.Adapters[delivery.TypeTelegram].(*telegram.Adapter); !ok ||
		tg.Targets != telegram.Targets(p.connections) || tg.Clock != realClock {
		t.Fatalf("telegram adapter = %+v", p.deliverer.Adapters[delivery.TypeTelegram])
	}
	id := int64(9)
	for name, h := range p.timers.Handlers {
		for _, org := range []int64{2, 1} {
			after, err := h(t.Context(), noDB{}, org, timers.Timer{AlertGroupID: &id, StormID: &id,
				EscalationRunID: &id, NotificationRuleRunID: &id, MaintenanceWindowID: &id})
			if after != nil || (org == 1) != errors.Is(err, errNoDB) {
				t.Errorf("%s in organization %d = %v", name, org, err)
			}
		}
	}
	// The start and the end of the Maintenance windows fire with their window (C-34.FR-1).
	if p.timers.Handlers[maintenance.TimerStart] == nil || p.timers.Handlers[maintenance.TimerEnd] == nil {
		t.Errorf("no handlers of the maintenance windows' timers")
	}
	if len(p.timers.Handlers) != 10 || p.deliverer.Published == nil || p.deliverer.Pages == nil {
		t.Errorf("handlers %v", slices.Collect(maps.Keys(p.timers.Handlers)))
	}
}

// TestPGDatabaseStores: every store of the database is built over its main pool, and the Account links, the messages
// and the clock skew check read that pool itself.
func TestPGDatabaseStores(t *testing.T) {
	d := pgDatabase{&db.DB{}}
	stores := []any{d.KeyringStore(), d.OrganizationStore(), d.UsersStore(), d.AdminStore(), d.AuditReader(),
		d.AuthStore(), d.TOTPStore(), d.SettingsStore(), d.OIDCStore(), d.TokensStore(), d.IntegrationsStore(),
		d.RoutingStore(), d.HeartbeatStore(), d.IngestStore(), d.ProcessStore(), d.ReplayStore(), d.ClockStore(),
		d.GroupsStore(), d.TimersStore(), d.DeliveryStore(), d.LinksStore(), d.MessageProfilesStore(), d.DestinationsStore(),
		d.DestinationsWriter(), d.ConnectionsStore(), d.LeaderStore(), d.ReplicaPruner(), d.AuthPruner(),
		d.UsersPruner(), d.OIDCPruner(), d.OIDCClaimer(db.Lease{}), d.OIDCExpiryStore(), d.OutgoingHeartbeatStore(),
		d.SystemStatusQueries()}
	for i, s := range stores {
		if s == nil {
			t.Errorf("store %d is nil", i)
		}
	}
	if d.MessagesDB() != messages.Pool(d.Pool) || d.AccountLinksDB() != accountlinks.DBTX(d.Pool) ||
		d.Clock() != rowQuerier(d.Pool) {
		t.Error("a direct read is not over the main pool")
	}
}

// TestRotateKey is muster secrets rotate-key in the runtime: the checks, the key canary under the migration lock, then
// the activation; the refusals come back as they are, other failures are logged as startup_failed.
func TestRotateKey(t *testing.T) {
	material := bytes.Repeat([]byte("k"), keyring.KeySize)
	id := keyring.KeyID(material)
	newFake := func(err error) *fakeDB {
		f := &fakeDB{rotation: fakeRotation{err: err}}
		k, kerr := keyring.New([][]byte{bytes.Clone(material)}, false)
		if kerr != nil {
			t.Fatal(kerr)
		}
		if _, kerr := k.Establish(t.Context(), &f.keys, time.Now()); kerr != nil {
			t.Fatal(kerr)
		}
		return f
	}
	var out syncBuffer
	fake := newFake(nil)
	got, err := RotateKey(t.Context(), options(fake, &out, env()), KeyRotation{KeyID: id, Actor: "ops"})
	if err != nil || got.AlreadyActive || !fake.checked || !fake.schema || fake.locked != 1 || fake.closed != 1 {
		t.Fatalf("= %+v, %v, database %+v", got, err, fake)
	}
	refusal := &keyring.ReplicasLackKeyError{KeyID: id, Replicas: []string{"ghost-1"}}
	out.mu.Lock()
	out.buf.Reset()
	out.mu.Unlock()
	if _, err := RotateKey(t.Context(), options(newFake(refusal), &out, env()), KeyRotation{KeyID: id,
		Actor: "ops"}); !errors.Is(err, refusal) {
		t.Errorf("a refusal = %v", err)
	}
	if _, err := RotateKey(t.Context(), options(newFake(nil), &out, env()), KeyRotation{KeyID: "k-unknown",
		Actor: "ops"}); !errors.Is(err, keyring.ErrKeyNotHeld) {
		t.Errorf("a key not held = %v", err)
	}
	out.mu.Lock()
	logged := out.buf.String()
	out.mu.Unlock()
	if strings.Contains(logged, "startup_failed") {
		t.Errorf("a refusal was logged as a failure: %s", logged)
	}
	failing := newFake(errors.New("deadlock"))
	noCanary := &fakeDB{rotation: fakeRotation{}}
	otherCanary := newFake(nil)
	otherCanary.keys.state.ActiveKeyID = "k-other"
	for name, f := range map[string]*fakeDB{
		"check":      {checkErr: errors.New("pooler")},
		"schema":     {schemaErr: errors.New("newer")},
		"dev clock":  {devErr: errors.New("down")},
		"lock":       {lockErr: errors.New("busy")},
		"no canary":  noCanary,
		"mismatch":   otherCanary,
		"activation": failing,
	} {
		o := options(f, &out, env())
		o.Development = name == "dev clock"
		if _, err := RotateKey(t.Context(), o, KeyRotation{KeyID: id, Actor: "ops"}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := RotateKey(t.Context(), options(fake, &out, env("MUSTER_SECRET_KEYS=")), KeyRotation{KeyID: id,
		Actor: "ops"}); err == nil {
		t.Error("without master keys")
	}
	if _, err := RotateKey(t.Context(), options(fake, &out, nil), KeyRotation{KeyID: id, Actor: "ops"}); err == nil {
		t.Error("without settings")
	}
}

// TestRerenderAfterRotationSwitchesFirst: the Leader task serves only this process's Organization, and a replica
// that does not hold the active key stops instead of re-rendering.
func TestRerenderAfterRotationSwitchesFirst(t *testing.T) {
	k, err := keyring.New([][]byte{bytes.Repeat([]byte("k"), keyring.KeySize)}, false)
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeKeyringStore{}
	if _, err := k.Establish(t.Context(), store, time.Now()); err != nil {
		t.Fatal(err)
	}
	store.setActive("k-unknown")
	p := &process{orgID: 1, replica: keyring.NewRecorder(k, store, clock.Real{},
		logging.New(&bytes.Buffer{}, logging.LevelInfo), "r1", "", "dev")}
	if err := p.rerenderAfterRotation(t.Context(), 2); err != nil {
		t.Errorf("another organization = %v", err)
	}
	if err := p.rerenderAfterRotation(t.Context(), 1); !errors.Is(err, keyring.ErrKeyMismatch) {
		t.Errorf("an active key not held = %v", err)
	}
}

// TestRerenderAfterSwitchRetriesOnce: a render signed with another key than the one switched to, because an activation
// committed between the switch and the render, switches again and retries once; a second mismatch, a failed switch or
// another error is returned as it is.
func TestRerenderAfterSwitchRetriesOnce(t *testing.T) {
	stale := fmt.Errorf("render: %w", delivery.ErrButtonKeyNotActive)
	boom := errors.New("boom")
	for _, tc := range []struct {
		name      string
		results   []error
		switchErr error
		want      error
		switches  int
		renders   []string
	}{
		{"first try", []error{nil}, nil, nil, 1, []string{"k1"}},
		{"retried", []error{stale, nil}, nil, nil, 2, []string{"k1", "k2"}},
		{"twice stale", []error{stale, stale}, nil, delivery.ErrButtonKeyNotActive, 2, []string{"k1", "k2"}},
		{"another error", []error{boom}, nil, boom, 1, []string{"k1"}},
		{"failed switch", nil, keyring.ErrKeyMismatch, keyring.ErrKeyMismatch, 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			switches := 0
			var renders []string
			err := rerenderAfterSwitch(t.Context(),
				func(context.Context) error { switches++; return tc.switchErr },
				func() string { return fmt.Sprintf("k%d", switches) },
				func(_ context.Context, active string) (int, error) {
					renders = append(renders, active)
					return 0, tc.results[len(renders)-1]
				})
			if !errors.Is(err, tc.want) || (tc.want == nil && err != nil) || switches != tc.switches ||
				!slices.Equal(renders, tc.renders) {
				t.Errorf("err %v, %d switches, renders %v", err, switches, renders)
			}
		})
	}
}

// drainLinks are the Account links of drained Slack presses: each lookup tells entered, then fails once release is
// closed — never when it is nil — or its context ends.
type drainLinks struct {
	entered chan<- struct{}
	release <-chan struct{}
}

func (l drainLinks) Lookup(ctx context.Context, _, _ string) (accountlinks.User, error) {
	l.entered <- struct{}{}
	select {
	case <-l.release:
		return accountlinks.User{}, errors.New("released")
	case <-ctx.Done():
		return accountlinks.User{}, ctx.Err()
	}
}

// failingPath fails every answer to a press.
type failingPath struct{}

func (failingPath) Do(context.Context, delivery.Subject, delivery.Op) (delivery.Outcome, error) {
	return delivery.Outcome{}, errors.New("no answers here")
}

// TestDrainSlackPresses is C-02.FR-16 for the Slack presses answered 200: the shutdown waits, within its grace period,
// for the presses in flight to end and leaves their context alone; when the grace period ends first, it ends their
// context with errGraceEnded, so that they end as failed and unanswered before the pool closes, and reports that the
// grace was exceeded.
func TestDrainSlackPresses(t *testing.T) {
	var out syncBuffer
	log := logging.New(&out, logging.LevelInfo)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	presses := &slack.Presses{Links: drainLinks{entered: entered, release: release}, Path: failingPath{}, Log: log}
	conn := slack.Conn{ID: 1, PublicID: "CNAAAAAAAAAAA1", Mode: slack.EventModeHTTP}
	payload := []byte(`{"type":"block_actions","user":{"id":"U1"},"container":{"channel_id":"C1",` +
		`"message_ts":"1.000001"},"actions":[{"value":"v"}]}`)
	base, end := context.WithCancelCause(t.Context())
	defer end(nil)
	if !drainSlackPresses(t.Context(), presses, end) {
		t.Fatal("nothing in flight was not drained")
	}
	presses.Go(base, conn, payload)
	<-entered
	drained := make(chan bool, 1)
	go func() { drained <- drainSlackPresses(t.Context(), presses, end) }()
	close(release)
	if !<-drained || base.Err() != nil {
		t.Fatal("a press that ended within the grace period was not drained, or its context ended")
	}

	stuck := &slack.Presses{Links: drainLinks{entered: entered}, Path: failingPath{}, Log: log}
	stuck.Go(base, conn, payload)
	<-entered
	grace, over := context.WithCancel(t.Context())
	over()
	if drainSlackPresses(grace, stuck, end) {
		t.Fatal("a press still running at the end of the grace period was drained")
	}
	if !errors.Is(context.Cause(base), errGraceEnded) {
		t.Errorf("the presses' context ended with %v", context.Cause(base))
	}
	var lines []map[string]any
	for _, l := range out.events(t) {
		if l["event"] == "slack_press" {
			lines = append(lines, l)
		}
	}
	if len(lines) != 2 || lines[0]["outcome"] != "failed" || lines[1]["outcome"] != "failed" ||
		lines[1]["answer"] != nil || !strings.Contains(fmt.Sprint(lines[1]["error"]), context.Canceled.Error()) ||
		strings.Contains(fmt.Sprint(lines[1]["error"]), "no answers here") {
		t.Errorf("slack_press lines %v", lines)
	}
}

func (f *fakeDB) TeamsStore() teams.Store { return fakeTeamsStore{} }

// fakeTeamsStore has no Teams.
type fakeTeamsStore struct{ teams.Store }

func (fakeTeamsStore) ListTeamInfo(context.Context, int64) ([]teamsdb.ListTeamInfoRow, error) {
	return nil, nil
}

func (f *fakeDB) SchedulesStore() schedules.Store { return fakeSchedulesStore{} }

func (f *fakeDB) IcalFeedsStore() schedules.FeedStore { return fakeIcalFeedsStore{} }

// fakeIcalFeedsStore has no iCal feeds.
type fakeIcalFeedsStore struct{ schedules.FeedStore }

// fakeSchedulesStore has no Schedules.
type fakeSchedulesStore struct{ schedules.Store }

func (fakeSchedulesStore) ListScheduleInfo(context.Context, int64) ([]schedulesdb.ListScheduleInfoRow, error) {
	return nil, nil
}

func TestDirectMessageConnections(t *testing.T) {
	public, _ := url.Parse("https://muster.example.org")
	p := &process{cfg: config.Config{PublicURL: public, IngestURL: public}, connections: &connections.Service{}}
	p.messengerAdapters()
	if p.mattermost.Conns != p.connections || p.slack.Conns != p.connections || p.telegram.Conns != p.connections {
		t.Fatal("the messenger cannot look up its Connection without a Destination")
	}
}

func TestDevMessageTestTarget(t *testing.T) {
	for _, b := range []connections.TestBinding{
		{Type: connections.TypeMattermost, Address: "http://" + devmode.MattermostAddr},
		{Type: connections.TypeMattermost, Address: "http://" + devmode.MattermostSecondAddr + "/"},
		{Type: connections.TypeTelegram, Address: devmode.TelegramRoute("https://api.telegram.org", devmode.TelegramConnectionBotToken)},
		{Type: connections.TypeSlack, Address: devmode.SlackBaseURL},
		{Type: connections.TypeBridge, Address: devmode.BridgeRoute(devmode.BridgeRouteURL, devmode.BridgeConnectionBotToken)},
	} {
		if !devMessageTestTarget(b) {
			t.Errorf("refused %s fake at %q", b.Type, b.Address)
		}
		for _, address := range []string{"", "https://example.org", b.Address + "@example.org", b.Address + "/gateway"} {
			if devMessageTestTarget(connections.TestBinding{Address: address, Type: b.Type}) {
				t.Errorf("accepted %s at %q", b.Type, address)
			}
		}
		b.Proxied = true
		if devMessageTestTarget(b) {
			t.Errorf("accepted a proxy for %s", b.Type)
		}
	}
	if devMessageTestTarget(connections.TestBinding{Type: connections.TypeBridge, Address: "http://" + devmode.MattermostAddr}) {
		t.Error("accepted the wrong fake")
	}
}
