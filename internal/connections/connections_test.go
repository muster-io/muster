// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package connections_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	auditdb "github.com/muster-io/muster/internal/audit/dbgen"
	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/connections"
	"github.com/muster-io/muster/internal/connections/dbgen"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeproxy"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/keyring"
	kdb "github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/managedby"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/proxyconf"
	"github.com/muster-io/muster/internal/telegram"
)

const (
	botToken   = "mm-bot-token-0123456789"
	otherToken = "mm-bot-token-replaced-987"
)

var (
	t0 = time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	by = connections.Requester{Actor: audit.User(1, "SRAAAAAAAAAAAA"), Transport: audit.TransportAPI}
)

// memRow is a stored Connection, whether it is deleted and, for a Bridge, the cursor of its events.
type memRow struct {
	row     dbgen.GetConnectionRow
	deleted bool
	cursor  *string
}

// memStore is the connections table in memory, with the Destinations counted per Connection, the Audit log and the
// hints; a transaction is undone when its function fails. fail makes a query fail by its name.
type memStore struct {
	rows    map[int64]*memRow
	next    int64
	dests   map[int64]int64
	audit   []auditdb.InsertAuditEntryParams
	hints   []db.Hint
	updates []dbgen.UpdateConnectionParams
	// marks are the writes of the mark alone; onMark, when set, runs after each on the row written.
	marks     []dbgen.SetConnectionMarkParams
	onMark    func(r *memRow)
	bots      []dbgen.SetBotIdentityParams
	infos     []dbgen.SetBridgeInfoParams
	slackIDs  []dbgen.SetSlackIdentityParams
	fail      map[string]error
	tx        int
	committed int
	// targets are the Mattermost Destinations by id, as GetDestinationTarget reads them, tgTargets the Telegram ones,
	// as GetTelegramDestinationTarget reads them, brTargets the Bridge ones, as GetBridgeDestinationTarget reads
	// them and muster doctor lists them, and slTargets the Slack ones, as GetSlackDestinationTarget reads them.
	targets   map[int64]memTarget
	tgTargets map[int64]memTGTarget
	brTargets map[int64]memBRTarget
	slTargets map[int64]memBRTarget
	// outage is what GetOutage reads.
	outage dbgen.GetOutageRow
	// seen are the recorded Bridge event ids, by Connection and event id, with when they were seen, and locks the
	// claim locks taken.
	seen  map[memEvent]time.Time
	locks []dbgen.LockBridgeEventParams
	// mentions are the Team mentions, as ListConnectionTeamMentions reads them, bumps the Teams that got a new version
	// and groupsRead what SetGroupsRead recorded (groups_test.go).
	mentions    []dbgen.ListConnectionTeamMentionsRow
	bumps       []dbgen.BumpTeamVersionsParams
	groupsRead  []dbgen.SetGroupsReadParams
	lockedTeams [][]int64
	newTeams    []int64
	// afterCommit runs once a transaction committed, as another save would right after it.
	afterCommit func()
}

// memEvent is an event id of a Bridge Connection.
type memEvent struct {
	connection int64
	id         string
}

// memTGTarget is a Telegram Destination: its Connection, its channel as entered and the ids its check learned.
type memTGTarget struct {
	connection         int64
	channel            string
	channelID, groupID int64
	people             []dbgen.ListTelegramDestinationPeopleRow
}

// memBRTarget is a Bridge or a Slack Destination: its Connection and its channel id.
type memBRTarget struct {
	connection int64
	channel    string
}

// memTarget is a Mattermost Destination: its Connection, team and channel.
type memTarget struct {
	connection                  int64
	teamID, teamName, channelID string
}

func newMemStore() *memStore {
	return &memStore{rows: map[int64]*memRow{}, dests: map[int64]int64{}, fail: map[string]error{},
		targets: map[int64]memTarget{}, tgTargets: map[int64]memTGTarget{}, brTargets: map[int64]memBRTarget{},
		slTargets: map[int64]memBRTarget{}, seen: map[memEvent]time.Time{}}
}

// txHandle stands for the transaction that the Abandon hook writes through.
type txHandle struct{ n int }

func (txHandle) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("no database")
}

func (txHandle) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("no database")
}

func (txHandle) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

func (s *memStore) InTx(_ context.Context, f func(connections.Queries) error) error {
	s.tx++
	rows := map[int64]*memRow{}
	for id, r := range s.rows {
		c := *r
		rows[id] = &c
	}
	nAudit, nHints, nUpdates, nBots, nInfos, next := len(s.audit), len(s.hints), len(s.updates), len(s.bots),
		len(s.infos), s.next
	nSlack, nMarks := len(s.slackIDs), len(s.marks)
	seen := maps.Clone(s.seen)
	mentions, nBumps, nGroups := slices.Clone(s.mentions), len(s.bumps), len(s.groupsRead)
	if err := f(s); err != nil {
		s.rows, s.audit, s.hints, s.updates, s.bots, s.infos, s.next = rows, s.audit[:nAudit], s.hints[:nHints],
			s.updates[:nUpdates], s.bots[:nBots], s.infos[:nInfos], next
		s.seen, s.slackIDs, s.marks = seen, s.slackIDs[:nSlack], s.marks[:nMarks]
		s.mentions, s.bumps, s.groupsRead = mentions, s.bumps[:nBumps], s.groupsRead[:nGroups]
		return err
	}
	s.committed++
	if s.afterCommit != nil {
		s.afterCommit()
	}
	return nil
}

func (s *memStore) DB() dbgen.DBTX { return txHandle{n: s.tx} }

func (s *memStore) live(match func(r dbgen.GetConnectionRow) bool) *memRow {
	for _, id := range slices.Sorted(maps.Keys(s.rows)) {
		if r := s.rows[id]; !r.deleted && match(r.row) {
			return r
		}
	}
	return nil
}

func (s *memStore) withCount(r dbgen.GetConnectionRow) dbgen.GetConnectionRow {
	r.DestinationCount = s.dests[r.ID]
	return r
}

func (s *memStore) ListConnections(_ context.Context, arg dbgen.ListConnectionsParams) ([]dbgen.ListConnectionsRow,
	error) {
	if err := s.fail["ListConnections"]; err != nil {
		return nil, err
	}
	var out []dbgen.ListConnectionsRow
	for _, id := range slices.Sorted(maps.Keys(s.rows)) {
		r := s.rows[id]
		if r.deleted || arg.Type.Valid && r.row.Type != arg.Type.String ||
			arg.AfterID.Valid && id <= arg.AfterID.Int64 || !hasRole(r.row, arg.Role) {
			continue
		}
		if len(out) == int(arg.PageSize) {
			break
		}
		out = append(out, dbgen.ListConnectionsRow(s.withCount(r.row)))
	}
	return out, nil
}

// hasRole is the role filter of ListConnections: a Connection that is no Bridge Connection is a messenger, and a
// Bridge Connection has the roles its stored info lists, messenger when it lists none.
func hasRole(r dbgen.GetConnectionRow, role pgtype.Text) bool {
	var info struct {
		Roles *[]string `json:"roles"`
	}
	_ = json.Unmarshal(r.BridgeInfo, &info)
	switch {
	case !role.Valid:
		return true
	case r.Type != connections.TypeBridge:
		return role.String == bridge.RoleMessenger
	case info.Roles == nil:
		return role.String == bridge.RoleMessenger
	}
	return slices.Contains(*info.Roles, role.String)
}

func (s *memStore) GetConnection(_ context.Context, arg dbgen.GetConnectionParams) (dbgen.GetConnectionRow, error) {
	if err := s.fail["GetConnection"]; err != nil {
		return dbgen.GetConnectionRow{}, err
	}
	r := s.live(func(r dbgen.GetConnectionRow) bool {
		return arg.PublicID.Valid && r.PublicID == arg.PublicID.String || !arg.PublicID.Valid && r.ID == arg.ID.Int64
	})
	if r == nil {
		return dbgen.GetConnectionRow{}, pgx.ErrNoRows
	}
	return s.withCount(r.row), nil
}

func (s *memStore) LockConnection(_ context.Context, arg dbgen.LockConnectionParams) (dbgen.LockConnectionRow,
	error) {
	if err := s.fail["LockConnection"]; err != nil {
		return dbgen.LockConnectionRow{}, err
	}
	r := s.live(func(r dbgen.GetConnectionRow) bool { return r.PublicID == arg.PublicID })
	if r == nil {
		return dbgen.LockConnectionRow{}, pgx.ErrNoRows
	}
	return dbgen.LockConnectionRow{ID: r.row.ID, PublicID: r.row.PublicID, Type: r.row.Type, Version: r.row.Version,
		ManagedByVersion: r.row.ManagedByVersion}, nil
}

func (s *memStore) FindConnectionByName(_ context.Context, arg dbgen.FindConnectionByNameParams) (int64, error) {
	if err := s.fail["FindConnectionByName"]; err != nil {
		return 0, err
	}
	r := s.live(func(r dbgen.GetConnectionRow) bool { return r.Name == arg.Name })
	if r == nil {
		return 0, pgx.ErrNoRows
	}
	return r.row.ID, nil
}

// taken is the refusal of the unique index of the names, or another error when fail names one.
func (s *memStore) taken(name string, id int64) error {
	if r := s.live(func(r dbgen.GetConnectionRow) bool { return r.Name == name && r.ID != id }); r != nil {
		return &pgconn.PgError{Code: "23505", ConstraintName: "connections_name_key"}
	}
	return nil
}

func (s *memStore) InsertConnection(_ context.Context, a dbgen.InsertConnectionParams) (int64, error) {
	if err := s.fail["InsertConnection"]; err != nil {
		return 0, err
	}
	if err := s.taken(a.Name, 0); err != nil {
		return 0, err
	}
	s.next++
	s.rows[s.next] = &memRow{row: dbgen.GetConnectionRow{ID: s.next, PublicID: a.PublicID,
		Type: a.Type, Name: a.Name, MattermostServerUrl: a.ServerUrl, TelegramBotApiBaseUrl: a.BotApiBaseUrl,
		TelegramUpdateMode: a.UpdateMode, TelegramWebhookSecretCiphertext: a.WebhookSecretCiphertext,
		TelegramWebhookSecretKeyID: a.WebhookSecretKeyID, TelegramWebhookSecretUpdatedAt: a.WebhookSecretUpdatedAt,
		BridgeBaseUrl: a.BridgeBaseUrl, BridgeEventDelivery: a.EventDelivery,
		BridgePushSecretCiphertext: a.PushSecretCiphertext, BridgePushSecretKeyID: a.PushSecretKeyID,
		BridgePushSecretUpdatedAt: a.PushSecretUpdatedAt, SlackEventMode: a.SlackEventMode,
		SlackAppTokenCiphertext: a.SlackAppTokenCiphertext, SlackAppTokenKeyID: a.SlackAppTokenKeyID,
		SlackAppTokenUpdatedAt: a.SlackAppTokenUpdatedAt, SlackSigningSecretCiphertext: a.SlackSigningSecretCiphertext,
		SlackSigningSecretKeyID: a.SlackSigningSecretKeyID, SlackSigningSecretUpdatedAt: a.SlackSigningSecretUpdatedAt,
		BotTokenCiphertext: a.BotTokenCiphertext, BotTokenKeyID: a.BotTokenKeyID, BotTokenUpdatedAt: a.BotTokenUpdatedAt,
		Proxy: a.Proxy, ProxyPasswordCiphertext: a.ProxyPasswordCiphertext, ProxyPasswordKeyID: a.ProxyPasswordKeyID,
		ProxyPasswordUpdatedAt: a.ProxyPasswordUpdatedAt, LimiterLimit: a.LimiterLimit,
		LimiterPerSeconds: a.LimiterPerSeconds, ManagedBy: a.ManagedBy, CreatedAt: a.Now, Version: 1}}
	return s.next, nil
}

func (s *memStore) RenameConnection(_ context.Context, a dbgen.RenameConnectionParams) error {
	if err := s.fail["RenameConnection"]; err != nil {
		return err
	}
	if err := s.taken(a.Name, a.ID); err != nil {
		return err
	}
	r := &s.rows[a.ID].row
	r.Name = a.Name
	r.Version++
	return nil
}

func (s *memStore) UpdateConnection(_ context.Context, a dbgen.UpdateConnectionParams) error {
	if err := s.fail["UpdateConnection"]; err != nil {
		return err
	}
	if err := s.taken(a.Name, a.ID); err != nil {
		return err
	}
	s.updates = append(s.updates, a)
	r := &s.rows[a.ID].row
	r.Name, r.MattermostServerUrl, r.Proxy = a.Name, a.ServerUrl, a.Proxy
	r.TelegramBotApiBaseUrl, r.TelegramUpdateMode = a.BotApiBaseUrl, a.UpdateMode
	r.TelegramWebhookSecretCiphertext, r.TelegramWebhookSecretKeyID, r.TelegramWebhookSecretUpdatedAt =
		a.WebhookSecretCiphertext, a.WebhookSecretKeyID, a.WebhookSecretUpdatedAt
	r.BridgeBaseUrl, r.BridgeEventDelivery = a.BridgeBaseUrl, a.EventDelivery
	r.BridgePushSecretCiphertext, r.BridgePushSecretKeyID, r.BridgePushSecretUpdatedAt = a.PushSecretCiphertext,
		a.PushSecretKeyID, a.PushSecretUpdatedAt
	r.SlackEventMode = a.SlackEventMode
	r.SlackAppTokenCiphertext, r.SlackAppTokenKeyID, r.SlackAppTokenUpdatedAt = a.SlackAppTokenCiphertext,
		a.SlackAppTokenKeyID, a.SlackAppTokenUpdatedAt
	r.SlackSigningSecretCiphertext, r.SlackSigningSecretKeyID, r.SlackSigningSecretUpdatedAt =
		a.SlackSigningSecretCiphertext, a.SlackSigningSecretKeyID, a.SlackSigningSecretUpdatedAt
	r.BotTokenCiphertext, r.BotTokenKeyID, r.BotTokenUpdatedAt = a.BotTokenCiphertext, a.BotTokenKeyID,
		a.BotTokenUpdatedAt
	r.ProxyPasswordCiphertext, r.ProxyPasswordKeyID, r.ProxyPasswordUpdatedAt = a.ProxyPasswordCiphertext,
		a.ProxyPasswordKeyID, a.ProxyPasswordUpdatedAt
	r.LimiterLimit, r.LimiterPerSeconds, r.ManagedBy = a.LimiterLimit, a.LimiterPerSeconds, a.ManagedBy
	if a.ForgetBot {
		r.BotUserID, r.BotUsername = pgtype.Text{}, pgtype.Text{}
		r.BridgeInfo, r.BridgeInfoReadAt = nil, pgtype.Timestamptz{}
		r.SlackTeamID, r.SlackTeamName, r.SlackTeamUrl, r.SlackAppID, r.SlackBotID = pgtype.Text{}, pgtype.Text{},
			pgtype.Text{}, pgtype.Text{}, pgtype.Text{}
		r.SlackUsergroupsRead, r.MattermostGroupsRead = pgtype.Bool{}, pgtype.Bool{}
		s.rows[a.ID].cursor = nil
	}
	if a.ForgetUpdates {
		r.TelegramUpdateOffset = pgtype.Int8{}
	}
	r.SlackSocketHelloAt, r.SlackSocketOtherConnections = pgtype.Timestamptz{}, pgtype.Int4{}
	r.Version++
	return nil
}

// SetConnectionMark writes the mark alone and moves managed_by_version, as the query does.
func (s *memStore) SetConnectionMark(_ context.Context, a dbgen.SetConnectionMarkParams) error {
	if err := s.fail["SetConnectionMark"]; err != nil {
		return err
	}
	s.marks = append(s.marks, a)
	r := s.rows[a.ID]
	if r == nil || r.deleted || a.OrgID != 1 {
		return nil
	}
	r.row.ManagedBy = a.ManagedBy
	r.row.ManagedByVersion++
	if s.onMark != nil {
		s.onMark(r)
	}
	return nil
}

func (s *memStore) SetBotIdentity(_ context.Context, a dbgen.SetBotIdentityParams) error {
	if err := s.fail["SetBotIdentity"]; err != nil {
		return err
	}
	s.bots = append(s.bots, a)
	r := &s.rows[a.ID].row
	r.BotUserID, r.BotUsername = a.BotUserID, a.BotUsername
	return nil
}

func (s *memStore) SetBridgeInfo(_ context.Context, a dbgen.SetBridgeInfoParams) (int64, error) {
	if err := s.fail["SetBridgeInfo"]; err != nil {
		return 0, err
	}
	s.infos = append(s.infos, a)
	r := s.rows[a.ID]
	if r == nil || r.deleted || r.row.Type != connections.TypeBridge || r.row.Version != a.Version {
		return 0, nil
	}
	if !bytes.Equal(r.row.BridgeInfo, a.PreviousInfo) || r.row.BridgeInfoReadAt.Valid != a.PreviousReadAt.Valid ||
		!r.row.BridgeInfoReadAt.Time.Equal(a.PreviousReadAt.Time) {
		return 0, nil
	}
	r.row.BridgeInfo, r.row.BridgeInfoReadAt = a.Info, pgtype.Timestamptz{Time: a.ReadAt, Valid: true}
	return 1, nil
}

func (s *memStore) SetSlackIdentity(_ context.Context, a dbgen.SetSlackIdentityParams) (int64, error) {
	if err := s.fail["SetSlackIdentity"]; err != nil {
		return 0, err
	}
	s.slackIDs = append(s.slackIDs, a)
	r := s.rows[a.ID]
	if r == nil || r.deleted || r.row.Type != connections.TypeSlack || r.row.Version != a.Version {
		return 0, nil
	}
	r.row.SlackTeamID, r.row.SlackTeamName, r.row.SlackTeamUrl, r.row.SlackBotID = a.TeamID, a.TeamName, a.TeamUrl,
		a.BotID
	r.row.BotUserID, r.row.BotUsername = a.BotUserID, a.BotUsername
	r.row.SlackUsergroupsRead = pgtype.Bool{Bool: a.UsergroupsRead, Valid: true}
	if a.AppID.Valid {
		r.row.SlackAppID = a.AppID
	}
	return 1, nil
}

func (s *memStore) CountConnectionDestinations(_ context.Context, a dbgen.CountConnectionDestinationsParams) (int64,
	error) {
	if err := s.fail["CountConnectionDestinations"]; err != nil {
		return 0, err
	}
	return s.dests[a.ConnectionID.Int64], nil
}

func (s *memStore) MarkConnectionDeleted(_ context.Context, a dbgen.MarkConnectionDeletedParams) error {
	if err := s.fail["MarkConnectionDeleted"]; err != nil {
		return err
	}
	r := s.rows[a.ID]
	r.deleted = true
	r.row.BotTokenCiphertext, r.row.BotTokenKeyID = nil, pgtype.Text{}
	r.row.ProxyPasswordCiphertext, r.row.ProxyPasswordKeyID = nil, pgtype.Text{}
	r.row.TelegramWebhookSecretCiphertext, r.row.TelegramWebhookSecretKeyID = nil, pgtype.Text{}
	r.row.BridgePushSecretCiphertext, r.row.BridgePushSecretKeyID = nil, pgtype.Text{}
	r.row.SlackAppTokenCiphertext, r.row.SlackAppTokenKeyID = nil, pgtype.Text{}
	r.row.SlackSigningSecretCiphertext, r.row.SlackSigningSecretKeyID = nil, pgtype.Text{}
	r.row.Version++
	return nil
}

func (s *memStore) ListPollingConnections(_ context.Context, org int64) ([]dbgen.ListPollingConnectionsRow, error) {
	if err := s.fail["ListPollingConnections"]; err != nil || org != 1 {
		return nil, err
	}
	var out []dbgen.ListPollingConnectionsRow
	for _, id := range slices.Sorted(maps.Keys(s.rows)) {
		r := s.rows[id]
		if r.deleted || r.row.Type != connections.TypeTelegram ||
			r.row.TelegramUpdateMode.String != connections.ModeLongPolling {
			continue
		}
		c := r.row
		out = append(out, dbgen.ListPollingConnectionsRow{ID: c.ID, PublicID: c.PublicID,
			TelegramBotApiBaseUrl: c.TelegramBotApiBaseUrl, TelegramUpdateOffset: c.TelegramUpdateOffset,
			BotTokenCiphertext: c.BotTokenCiphertext, BotTokenKeyID: c.BotTokenKeyID,
			BotTokenUpdatedAt: c.BotTokenUpdatedAt, Proxy: c.Proxy, ProxyPasswordCiphertext: c.ProxyPasswordCiphertext,
			ProxyPasswordKeyID: c.ProxyPasswordKeyID, ProxyPasswordUpdatedAt: c.ProxyPasswordUpdatedAt,
			Version: c.Version})
	}
	return out, nil
}

func (s *memStore) LockUpdates(_ context.Context, a dbgen.LockUpdatesParams) error {
	if a.LockClass != db.TelegramUpdateLockClass {
		return errors.New("the wrong lock class")
	}
	return s.fail["LockUpdates"]
}

func (s *memStore) GetOutage(context.Context) (dbgen.GetOutageRow, error) {
	if err := s.fail["GetOutage"]; err != nil {
		return dbgen.GetOutageRow{}, err
	}
	return s.outage, nil
}

func (s *memStore) GetUpdateOffset(_ context.Context, a dbgen.GetUpdateOffsetParams) (dbgen.GetUpdateOffsetRow,
	error) {
	if err := s.fail["GetUpdateOffset"]; err != nil {
		return dbgen.GetUpdateOffsetRow{}, err
	}
	r := s.rows[a.ID]
	if r == nil || r.deleted || r.row.Type != connections.TypeTelegram || a.OrgID != 1 {
		return dbgen.GetUpdateOffsetRow{}, pgx.ErrNoRows
	}
	return dbgen.GetUpdateOffsetRow{TelegramUpdateOffset: r.row.TelegramUpdateOffset,
		BotTokenUpdatedAt: r.row.BotTokenUpdatedAt}, nil
}

func (s *memStore) StoreUpdateOffset(_ context.Context, a dbgen.StoreUpdateOffsetParams) error {
	if err := s.fail["StoreUpdateOffset"]; err != nil {
		return err
	}
	r := &s.rows[a.ID].row
	if !r.BotTokenUpdatedAt.Equal(a.TokenUpdatedAt) {
		return nil
	}
	if !r.TelegramUpdateOffset.Valid || r.TelegramUpdateOffset.Int64 < a.Next {
		r.TelegramUpdateOffset = pgtype.Int8{Int64: a.Next, Valid: true}
	}
	return nil
}

func (s *memStore) LockDemo(context.Context, int64) error { return s.fail["LockDemo"] }

func (s *memStore) GetDestinationTarget(_ context.Context, a dbgen.GetDestinationTargetParams) (
	dbgen.GetDestinationTargetRow, error) {
	if err := s.fail["GetDestinationTarget"]; err != nil {
		return dbgen.GetDestinationTargetRow{}, err
	}
	d, ok := s.targets[a.DestinationID]
	r := s.rows[d.connection]
	if !ok || r == nil || r.deleted || a.OrgID != 1 {
		return dbgen.GetDestinationTargetRow{}, pgx.ErrNoRows
	}
	c := r.row
	return dbgen.GetDestinationTargetRow{MattermostTeamID: pgtype.Text{String: d.teamID, Valid: true},
		MattermostTeamName:  pgtype.Text{String: d.teamName, Valid: d.teamName != ""},
		MattermostChannelID: pgtype.Text{String: d.channelID, Valid: true}, ID: c.ID, PublicID: c.PublicID,
		Type: c.Type, Name: c.Name, MattermostServerUrl: c.MattermostServerUrl, BotTokenCiphertext: c.BotTokenCiphertext,
		BotTokenKeyID: c.BotTokenKeyID, BotTokenUpdatedAt: c.BotTokenUpdatedAt, Proxy: c.Proxy,
		ProxyPasswordCiphertext: c.ProxyPasswordCiphertext, ProxyPasswordKeyID: c.ProxyPasswordKeyID,
		ProxyPasswordUpdatedAt: c.ProxyPasswordUpdatedAt, Version: c.Version}, nil
}

func (s *memStore) GetTelegramDestinationTarget(_ context.Context, a dbgen.GetTelegramDestinationTargetParams) (
	dbgen.GetTelegramDestinationTargetRow, error) {
	if err := s.fail["GetTelegramDestinationTarget"]; err != nil {
		return dbgen.GetTelegramDestinationTargetRow{}, err
	}
	d, ok := s.tgTargets[a.DestinationID]
	r := s.rows[d.connection]
	if !ok || r == nil || r.deleted || a.OrgID != 1 {
		return dbgen.GetTelegramDestinationTargetRow{}, pgx.ErrNoRows
	}
	c := r.row
	return dbgen.GetTelegramDestinationTargetRow{TelegramChannelID: pgtype.Text{String: d.channel, Valid: true},
		TelegramChannelChatID:    pgtype.Int8{Int64: d.channelID, Valid: d.channelID != 0},
		TelegramDiscussionChatID: pgtype.Int8{Int64: d.groupID, Valid: d.groupID != 0}, ID: c.ID,
		PublicID: c.PublicID, Type: c.Type, Name: c.Name, TelegramBotApiBaseUrl: c.TelegramBotApiBaseUrl,
		BotTokenCiphertext: c.BotTokenCiphertext, BotTokenKeyID: c.BotTokenKeyID, BotTokenUpdatedAt: c.BotTokenUpdatedAt,
		Proxy: c.Proxy, ProxyPasswordCiphertext: c.ProxyPasswordCiphertext, ProxyPasswordKeyID: c.ProxyPasswordKeyID,
		ProxyPasswordUpdatedAt: c.ProxyPasswordUpdatedAt, Version: c.Version}, nil
}

func (s *memStore) GetBridgeDestinationTarget(_ context.Context, a dbgen.GetBridgeDestinationTargetParams) (
	dbgen.GetBridgeDestinationTargetRow, error) {
	if err := s.fail["GetBridgeDestinationTarget"]; err != nil {
		return dbgen.GetBridgeDestinationTargetRow{}, err
	}
	d, ok := s.brTargets[a.DestinationID]
	r := s.rows[d.connection]
	if !ok || r == nil || r.deleted || a.OrgID != 1 {
		return dbgen.GetBridgeDestinationTargetRow{}, pgx.ErrNoRows
	}
	c := r.row
	return dbgen.GetBridgeDestinationTargetRow{BridgeChannelID: pgtype.Text{String: d.channel, Valid: true}, ID: c.ID,
		PublicID: c.PublicID, Type: c.Type, Name: c.Name, BridgeBaseUrl: c.BridgeBaseUrl,
		BotTokenCiphertext: c.BotTokenCiphertext, BotTokenKeyID: c.BotTokenKeyID, BotTokenUpdatedAt: c.BotTokenUpdatedAt,
		BridgePushSecretCiphertext: c.BridgePushSecretCiphertext, BridgePushSecretKeyID: c.BridgePushSecretKeyID,
		BridgePushSecretUpdatedAt: c.BridgePushSecretUpdatedAt, Proxy: c.Proxy,
		ProxyPasswordCiphertext: c.ProxyPasswordCiphertext, ProxyPasswordKeyID: c.ProxyPasswordKeyID,
		ProxyPasswordUpdatedAt: c.ProxyPasswordUpdatedAt, Version: c.Version}, nil
}

func (s *memStore) GetSlackDestinationTarget(_ context.Context, a dbgen.GetSlackDestinationTargetParams) (
	dbgen.GetSlackDestinationTargetRow, error) {
	if err := s.fail["GetSlackDestinationTarget"]; err != nil {
		return dbgen.GetSlackDestinationTargetRow{}, err
	}
	d, ok := s.slTargets[a.DestinationID]
	r := s.rows[d.connection]
	if !ok || r == nil || r.deleted || a.OrgID != 1 {
		return dbgen.GetSlackDestinationTargetRow{}, pgx.ErrNoRows
	}
	c := r.row
	return dbgen.GetSlackDestinationTargetRow{SlackChannelID: pgtype.Text{String: d.channel, Valid: true}, ID: c.ID,
		PublicID: c.PublicID, Type: c.Type, Name: c.Name, BotTokenCiphertext: c.BotTokenCiphertext,
		BotTokenKeyID: c.BotTokenKeyID, BotTokenUpdatedAt: c.BotTokenUpdatedAt,
		SlackAppTokenCiphertext: c.SlackAppTokenCiphertext, SlackAppTokenKeyID: c.SlackAppTokenKeyID,
		SlackAppTokenUpdatedAt: c.SlackAppTokenUpdatedAt, SlackSigningSecretCiphertext: c.SlackSigningSecretCiphertext,
		SlackSigningSecretKeyID: c.SlackSigningSecretKeyID, SlackSigningSecretUpdatedAt: c.SlackSigningSecretUpdatedAt,
		Proxy: c.Proxy, ProxyPasswordCiphertext: c.ProxyPasswordCiphertext, ProxyPasswordKeyID: c.ProxyPasswordKeyID,
		ProxyPasswordUpdatedAt: c.ProxyPasswordUpdatedAt, Version: c.Version, SlackTeamUrl: c.SlackTeamUrl,
		BotUsername: c.BotUsername}, nil
}

func (s *memStore) ListBridgePollingConnections(_ context.Context, org int64) (
	[]dbgen.ListBridgePollingConnectionsRow, error) {
	if err := s.fail["ListBridgePollingConnections"]; err != nil || org != 1 {
		return nil, err
	}
	var out []dbgen.ListBridgePollingConnectionsRow
	for _, id := range slices.Sorted(maps.Keys(s.rows)) {
		r := s.rows[id]
		if r.deleted || r.row.Type != connections.TypeBridge ||
			r.row.BridgeEventDelivery.String != connections.EventDeliveryPoll {
			continue
		}
		c := r.row
		row := dbgen.ListBridgePollingConnectionsRow{ID: c.ID, PublicID: c.PublicID, BridgeBaseUrl: c.BridgeBaseUrl,
			BotTokenCiphertext: c.BotTokenCiphertext, BotTokenKeyID: c.BotTokenKeyID,
			BotTokenUpdatedAt: c.BotTokenUpdatedAt, Proxy: c.Proxy, ProxyPasswordCiphertext: c.ProxyPasswordCiphertext,
			ProxyPasswordKeyID: c.ProxyPasswordKeyID, ProxyPasswordUpdatedAt: c.ProxyPasswordUpdatedAt,
			Version: c.Version}
		if r.cursor != nil {
			row.BridgeEventsCursor = pgtype.Text{String: *r.cursor, Valid: true}
		}
		out = append(out, row)
	}
	return out, nil
}

func (s *memStore) StoreBridgeEventsCursor(_ context.Context, a dbgen.StoreBridgeEventsCursorParams) (int64, error) {
	if err := s.fail["StoreBridgeEventsCursor"]; err != nil {
		return 0, err
	}
	r := s.rows[a.ID]
	if r == nil || r.deleted || r.row.Type != connections.TypeBridge || r.row.Version != a.Version || a.OrgID != 1 {
		return 0, nil
	}
	r.cursor = nil
	if a.Cursor.Valid {
		r.cursor = &a.Cursor.String
	}
	return 1, nil
}

func (s *memStore) LockBridgeEvent(_ context.Context, a dbgen.LockBridgeEventParams) error {
	if a.LockClass != 0x6d75_0007 {
		return errors.New("the wrong lock class")
	}
	s.locks = append(s.locks, a)
	return s.fail["LockBridgeEvent"]
}

func (s *memStore) BridgeEventSeen(_ context.Context, a dbgen.BridgeEventSeenParams) (bool, error) {
	if err := s.fail["BridgeEventSeen"]; err != nil {
		return false, err
	}
	_, ok := s.seen[memEvent{connection: a.ConnectionID, id: a.EventID}]
	return ok && a.OrgID == 1, nil
}

func (s *memStore) RecordBridgeEvent(_ context.Context, a dbgen.RecordBridgeEventParams) error {
	if err := s.fail["RecordBridgeEvent"]; err != nil {
		return err
	}
	if k := (memEvent{connection: a.ConnectionID, id: a.EventID}); a.OrgID == 1 {
		if _, ok := s.seen[k]; !ok {
			s.seen[k] = a.SeenAt
		}
	}
	return nil
}

func (s *memStore) PruneBridgeEventsSeen(_ context.Context, a dbgen.PruneBridgeEventsSeenParams) (int64, error) {
	if err := s.fail["PruneBridgeEventsSeen"]; err != nil || a.OrgID != 1 {
		return 0, err
	}
	var n int64
	for k, at := range s.seen {
		if at.Before(a.Before) && n < int64(a.BatchSize) {
			delete(s.seen, k)
			n++
		}
	}
	return n, nil
}

func (s *memStore) InsertAuditEntry(_ context.Context, a auditdb.InsertAuditEntryParams) error {
	if err := s.fail["InsertAuditEntry"]; err != nil {
		return err
	}
	s.audit = append(s.audit, a)
	return nil
}

func (s *memStore) Notify(_ context.Context, h db.Hint) error {
	if err := s.fail["Notify"]; err != nil {
		return err
	}
	s.hints = append(s.hints, h)
	return nil
}

// telegramID is the Telegram Connection that addTelegram stores.
const telegramID = "CNAAAAAAAAAAT1"

// addTelegram stores a Telegram Connection directly, without a bot token, to a Bot API base URL where nothing listens.
func (s *memStore) addTelegram() {
	publicID := telegramID
	s.next++
	s.rows[s.next] = &memRow{row: dbgen.GetConnectionRow{ID: s.next, PublicID: publicID, Type: connections.TypeTelegram,
		Name: "tg-" + publicID, TelegramBotApiBaseUrl: pgtype.Text{String: "http://127.0.0.1:1", Valid: true},
		TelegramUpdateMode: pgtype.Text{String: connections.ModeWebhook, Valid: true},
		Proxy:              []byte(`{"enabled":false}`), LimiterLimit: 30, LimiterPerSeconds: 1,
		CreatedAt: t0, BotTokenUpdatedAt: t0, Version: 1}}
}

// keyStore keeps the keyring state that Establish writes.
type keyStore struct {
	state *kdb.GetKeyringStateRow
}

func (s *keyStore) GetKeyringState(context.Context) (kdb.GetKeyringStateRow, error) {
	if s.state == nil {
		return kdb.GetKeyringStateRow{}, pgx.ErrNoRows
	}
	return *s.state, nil
}

func (s *keyStore) CreateKeyringState(_ context.Context, a kdb.CreateKeyringStateParams) (int64, error) {
	s.state = &kdb.GetKeyringStateRow{ActiveKeyID: a.ActiveKeyID, ActivatedAt: a.ActivatedAt,
		CanaryCiphertext: a.CanaryCiphertext, CanaryKeyID: a.ActiveKeyID}
	return 1, nil
}

func (s *keyStore) GetActiveKeyID(context.Context) (string, error)               { return "", nil }
func (s *keyStore) RecordReplica(context.Context, kdb.RecordReplicaParams) error { return nil }
func (s *keyStore) DeleteReplica(context.Context, string) error                  { return nil }
func (s *keyStore) ListLiveReplicas(context.Context, time.Time) ([]kdb.Replica, error) {
	return nil, nil
}

func openKeyring(t *testing.T, log *logging.Logger) *keyring.Keyring {
	t.Helper()
	k, err := keyring.New([][]byte{bytes.Repeat([]byte{'k'}, keyring.KeySize)}, false)
	if err != nil {
		t.Fatal(err)
	}
	st, err := k.Establish(t.Context(), &keyStore{}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Open(t.Context(), log, st); err != nil {
		t.Fatal(err)
	}
	return k
}

// ticking is a real clock that moves by step on every read, so that a check measures a latency of one step.
type ticking struct {
	mu   sync.Mutex
	at   time.Time
	step time.Duration
}

func (c *ticking) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(c.step)
	return c.at
}

// recordingPath is an interactive path that records the subject of every call before it hands it on, or refuses it as
// limited when limited is set.
type recordingPath struct {
	next     connections.Interactive
	subjects []delivery.Subject
	limited  bool
}

func (p *recordingPath) Do(ctx context.Context, s delivery.Subject, op delivery.Op) (delivery.Outcome, error) {
	p.subjects = append(p.subjects, s)
	if p.limited {
		return delivery.Outcome{}, &delivery.LimitedError{RetryAfter: 3 * time.Second}
	}
	return p.next.Do(ctx, s, op)
}

type env struct {
	svc      *connections.Service
	business *clock.Manual
	store    *memStore
	fake     *fakemattermost.Fake
	path     *recordingPath
	log      *bytes.Buffer
	abandon  []int64
	txs      []dbgen.DBTX
	done     []bool
	abandonE error
	// gateways record the calls of the hooks of the Broken state of Notification gateways, which fail with gatewayE.
	gateways []string
	gatewayE error
	keys     *keyring.Keyring
	// slackBase is where the requests of a Slack Connection go instead of Slack, the fake Slack server once a test
	// starts one.
	slackBase string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	f := fakemattermost.New()
	if err := f.Start(t.Context(), "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close(context.WithoutCancel(t.Context())) })
	var log bytes.Buffer
	logger := logging.New(&log, logging.LevelInfo)
	policy, err := outbound.ParsePolicy("standard", []string{"127.0.0.0/8"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	business := clock.NewManual(t0)
	clocks := clock.Clocks{Business: business, Real: &ticking{at: t0, step: 7 * time.Millisecond}}
	e := &env{business: business, store: newMemStore(), fake: f, log: &log, keys: openKeyring(t, logger),
		path: &recordingPath{next: deliverytest.Unlimited(1, clocks)}}
	e.svc = connections.New(connections.Config{OrgID: 1, Store: e.store, Keyring: e.keys,
		Audit: audit.NewWriter(logger, clocks.Business), Clocks: clocks,
		Network:     mattermost.Network{Policy: outbound.StaticPolicy(policy), Log: logger, Real: clock.Real{}},
		Interactive: e.path, IngestURL: &url.URL{Scheme: "http", Host: "localhost:8081", Path: "/"}, Log: logger,
		SlackRoute: func(logging.Secret) string { return e.slackBase },
		Abandon: func(_ context.Context, tx dbgen.DBTX, id int64) (func(context.Context), error) {
			e.abandon, e.txs = append(e.abandon, id), append(e.txs, tx)
			if e.abandonE != nil {
				return nil, e.abandonE
			}
			committed := e.store.committed
			return func(context.Context) { e.done = append(e.done, e.store.committed == committed+1) }, nil
		},
		Gateways: connections.Gateways{
			Checked: func(_ context.Context, id int64) error {
				e.gateways = append(e.gateways, fmt.Sprintf("checked %d", id))
				return e.gatewayE
			},
			Renamed: func(_ context.Context, tx dbgen.DBTX, publicID, name string) error {
				e.gateways = append(e.gateways, fmt.Sprintf("renamed %s %s %t", publicID, name, tx != nil))
				return e.gatewayE
			},
			Deleted: func(_ context.Context, tx dbgen.DBTX, id int64) error {
				e.gateways = append(e.gateways, fmt.Sprintf("deleted %d %t", id, tx != nil))
				return e.gatewayE
			}}})
	t.Cleanup(func() {
		for _, s := range []string{botToken, otherToken} {
			if strings.Contains(log.String(), s) {
				t.Errorf("a bot token reached the log: %s", log.String())
			}
		}
	})
	return e
}

func input(name, serverURL string) connections.Input {
	return connections.Input{Type: connections.TypeMattermost, Name: name, ServerURL: serverURL,
		BotToken: keyring.Replace(botToken), Limiter: connections.Limiter{Limit: 5, PerSeconds: 1}}
}

func (e *env) create(t *testing.T, name string) connections.Connection {
	t.Helper()
	c, err := e.svc.Create(t.Context(), by, input(name, e.fake.URL()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// configure changes the configuration of the fake Mattermost server, such as its revoked tokens.
func (e *env) configure(t *testing.T, body string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, e.fake.URL()+"/_fake/config",
		strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatalf("PUT /_fake/config = %d", resp.StatusCode)
	}
}

func diffOf(t *testing.T, a auditdb.InsertAuditEntryParams) []audit.Change {
	t.Helper()
	var d []audit.Change
	if err := json.Unmarshal(a.Diff, &d); err != nil {
		t.Fatalf("diff %s: %v", a.Diff, err)
	}
	return d
}

func secretChanged(d []audit.Change, pointer string) bool {
	return slices.ContainsFunc(d, func(c audit.Change) bool { return c.Pointer == pointer && c.SecretChanged })
}

func fieldError(err error) *connections.FieldError {
	fe, _ := errors.AsType[*connections.FieldError](err)
	return fe
}

// TestCreate is C-13.FR-1: a Mattermost Connection with its name, server URL, write-only bot token, proxy and limiter;
// the token is stored encrypted, shown only as its status, and the Audit log shows it only as secret_changed.
func TestCreate(t *testing.T) {
	e := newEnv(t)
	in := input("mm", e.fake.URL())
	in.Proxy = proxyconf.Input{Enabled: true, Type: new("http"), Address: new("127.0.0.1:3128"), UsernameSet: true,
		Username: new("muster"), Password: keyring.Replace("proxy-pass")}
	c, err := e.svc.Create(t.Context(), by, in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(c.PublicID, "CN") || c.Type != connections.TypeMattermost || c.Name != "mm" ||
		c.ServerURL != e.fake.URL() || !c.BotToken.Set || c.BotUsername != nil || !c.Proxy.Enabled ||
		c.Proxy.Address != "127.0.0.1:3128" || !c.ProxyPassword.Set || c.Limiter.Limit != 5 || c.Version != 1 ||
		!c.CreatedAt.Equal(t0) || c.DestinationCount != 0 {
		t.Errorf("created %+v", c)
	}
	row := e.store.rows[c.ID].row
	if bytes.Contains(row.BotTokenCiphertext, []byte(botToken)) || len(row.BotTokenCiphertext) == 0 ||
		!row.BotTokenKeyID.Valid {
		t.Errorf("the token is not encrypted: %+v", row)
	}
	if len(e.store.audit) != 1 || len(e.store.hints) != 1 || e.store.hints[0].Type != connections.Hint ||
		e.store.hints[0].ID != c.PublicID {
		t.Fatalf("audit %d, hints %+v", len(e.store.audit), e.store.hints)
	}
	a := e.store.audit[0]
	d := diffOf(t, a)
	if a.Action != connections.ActionCreated || a.ResourceType.String != connections.ResourceConnection ||
		!secretChanged(d, "/bot_token") || !secretChanged(d, "/proxy/password") ||
		bytes.Contains(a.Diff, []byte(botToken)) || bytes.Contains(a.Diff, []byte("proxy-pass")) {
		t.Errorf("audit %s %s", a.Action, a.Diff)
	}
	if _, err := e.svc.Create(t.Context(), by, input("mm", e.fake.URL())); !errors.Is(err, connections.ErrNameTaken) {
		t.Errorf("a taken name = %v", err)
	}
	e.store.fail["InsertConnection"] = &pgconn.PgError{Code: "23505", ConstraintName: "other_key"}
	if _, err := e.svc.Create(t.Context(), by, input("mm2", e.fake.URL())); err == nil ||
		errors.Is(err, connections.ErrNameTaken) {
		t.Errorf("another unique index = %v", err)
	}
	delete(e.store.fail, "InsertConnection")
	e.store.fail["GetConnection"] = errors.New("down")
	if _, err := e.svc.Create(t.Context(), by, input("mm3", e.fake.URL())); err == nil {
		t.Error("a failed read after the insert")
	}
	delete(e.store.fail, "GetConnection")
	e.store.fail["InsertAuditEntry"] = errors.New("down")
	if _, err := e.svc.Create(t.Context(), by, input("mm4", e.fake.URL())); err == nil || len(e.store.rows) != 1 {
		t.Errorf("a failed Audit log entry = %v, %d rows", err, len(e.store.rows))
	}
}

// TestCreateValidation: every field of a Connection is validated at its JSON pointer.
func TestCreateValidation(t *testing.T) {
	e := newEnv(t)
	base := input("mm", "http://127.0.0.1:1")
	cases := []struct {
		name    string
		change  func(in *connections.Input)
		pointer string
		code    string
	}{
		{"unknown type", func(in *connections.Input) { in.Type = "matrix" }, "/type", connections.CodeInvalidFormat},
		{"empty name", func(in *connections.Input) { in.Name = "  " }, "/name", connections.CodeRequired},
		{"long name", func(in *connections.Input) { in.Name = strings.Repeat("я", 201) }, "/name",
			connections.CodeTooLong},
		{"not http", func(in *connections.Input) { in.ServerURL = "ftp://mm.example.org" }, "/server_url",
			connections.CodeInvalidFormat},
		{"relative", func(in *connections.Input) { in.ServerURL = "mm.example.org" }, "/server_url",
			connections.CodeInvalidFormat},
		{"no host", func(in *connections.Input) { in.ServerURL = "http://" }, "/server_url",
			connections.CodeInvalidFormat},
		{"userinfo", func(in *connections.Input) { in.ServerURL = "https://u:p@mm.example.org" }, "/server_url",
			connections.CodeInvalidFormat},
		{"query", func(in *connections.Input) { in.ServerURL = "https://mm.example.org/?a=1" }, "/server_url",
			connections.CodeInvalidFormat},
		{"empty query", func(in *connections.Input) { in.ServerURL = "https://mm.example.org/?" }, "/server_url",
			connections.CodeInvalidFormat},
		{"fragment", func(in *connections.Input) { in.ServerURL = "https://mm.example.org/#x" }, "/server_url",
			connections.CodeInvalidFormat},
		{"empty fragment", func(in *connections.Input) { in.ServerURL = "https://mm.example.org/#" }, "/server_url",
			connections.CodeInvalidFormat},
		{"unparsable", func(in *connections.Input) { in.ServerURL = "http://[::1" }, "/server_url",
			connections.CodeInvalidFormat},
		{"no limit", func(in *connections.Input) { in.Limiter.Limit = 0 }, "/limiter", connections.CodeInvalidFormat},
		{"no period", func(in *connections.Input) { in.Limiter.PerSeconds = 0 }, "/limiter",
			connections.CodeInvalidFormat},
		{"missing token", func(in *connections.Input) { in.BotToken = keyring.Keep }, "/bot_token",
			connections.CodeRequired},
		{"cleared token", func(in *connections.Input) { in.BotToken = keyring.Clear }, "/bot_token",
			connections.CodeRequired},
		{"empty token", func(in *connections.Input) { in.BotToken = keyring.Replace("") }, "/bot_token",
			connections.CodeTooShort},
		{"proxy without type", func(in *connections.Input) {
			in.Proxy = proxyconf.Input{Enabled: true, Address: new("127.0.0.1:3128")}
		}, "/proxy/type", "required"},
		{"proxy address", func(in *connections.Input) {
			in.Proxy = proxyconf.Input{Enabled: true, Type: new("http"), Address: new("proxy")}
		}, "/proxy/address", "invalid_format"},
		{"empty proxy password", func(in *connections.Input) {
			in.Proxy = proxyconf.Input{Enabled: true, Type: new("http"), Address: new("127.0.0.1:3128"),
				Password: keyring.Replace("")}
		}, "/proxy/password", connections.CodeTooShort},
	}
	for _, tc := range cases {
		in := base
		tc.change(&in)
		_, err := e.svc.Create(t.Context(), by, in)
		if fe := fieldError(err); fe == nil || fe.Pointer != tc.pointer || fe.Code != tc.code || fe.Detail == "" ||
			fe.Error() != fe.Pointer+": "+fe.Detail {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	if len(e.store.rows) != 0 || len(e.store.audit) != 0 {
		t.Errorf("an invalid Connection was written: %d rows", len(e.store.rows))
	}
}

// TestGetAndList: a Connection by public_id, and the pages of the Connections that are not deleted in the order they
// were created, of a type when asked, with the count of their Destinations.
func TestGetAndList(t *testing.T) {
	e := newEnv(t)
	a, b := e.create(t, "a"), e.create(t, "b")
	e.store.addTelegram()
	e.create(t, "c")
	e.store.dests[a.ID] = 2
	got, err := e.svc.Get(t.Context(), a.PublicID)
	if err != nil || got.Name != "a" || got.DestinationCount != 2 {
		t.Errorf("get = %+v, %v", got, err)
	}
	for _, id := range []string{"CN000000000000", "bad", b.PublicID[:5]} {
		if _, err := e.svc.Get(t.Context(), id); !errors.Is(err, connections.ErrNotFound) {
			t.Errorf("get %s = %v", id, err)
		}
	}
	page, err := e.svc.List(t.Context(), connections.ListFilter{Limit: 2})
	if err != nil || len(page.Connections) != 2 || page.Connections[0].Name != "a" ||
		page.Connections[0].DestinationCount != 2 || page.Next == nil || *page.Next != b.ID {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	page, err = e.svc.List(t.Context(), connections.ListFilter{Limit: 2, After: page.Next})
	if err != nil || len(page.Connections) != 2 || page.Connections[0].Type != connections.TypeTelegram ||
		page.Connections[1].Name != "c" || page.Next != nil {
		t.Errorf("second page = %+v, %v", page, err)
	}
	mm := connections.TypeMattermost
	page, err = e.svc.List(t.Context(), connections.ListFilter{Limit: 10, Type: &mm})
	if err != nil || len(page.Connections) != 3 {
		t.Errorf("mattermost = %+v, %v", page, err)
	}
	page, err = e.svc.List(t.Context(), connections.ListFilter{})
	if err != nil || len(page.Connections) != 1 || page.Next == nil {
		t.Errorf("limit 0 = %+v, %v", page, err)
	}
	e.store.fail["ListConnections"] = errors.New("down")
	if _, err := e.svc.List(t.Context(), connections.ListFilter{Limit: 2}); err == nil {
		t.Error("a failed list")
	}
	delete(e.store.fail, "ListConnections")
	e.store.fail["GetConnection"] = errors.New("down")
	if _, err := e.svc.Get(t.Context(), a.PublicID); err == nil || errors.Is(err, connections.ErrNotFound) {
		t.Errorf("a failed read = %v", err)
	}
	delete(e.store.fail, "GetConnection")
	e.store.rows[a.ID].row.Proxy = []byte("{")
	if _, err := e.svc.Get(t.Context(), a.PublicID); err == nil {
		t.Error("an unreadable proxy")
	}
	if _, err := e.svc.List(t.Context(), connections.ListFilter{Limit: 2}); err == nil {
		t.Error("a list with an unreadable proxy")
	}
}

// TestUpdate: an omitted bot token keeps the stored one, a new one replaces it and forgets the bot; If-Match, an
// unknown Connection, a taken name and an update that changes nothing.
func TestUpdate(t *testing.T) {
	e := newEnv(t)
	c := e.create(t, "mm")
	other := e.create(t, "other")
	ctx := t.Context()
	if _, err := e.svc.Check(ctx, c.PublicID, nil); err != nil {
		t.Fatal(err)
	}
	stored := e.store.rows[c.ID].row
	in := input("mm-renamed", e.fake.URL())
	in.BotToken = keyring.Keep
	v := int64(1)
	u, err := e.svc.Update(ctx, by, c.PublicID, &v, in)
	row := e.store.rows[c.ID].row
	if err != nil || u.Name != "mm-renamed" || u.Version != 2 || u.BotUsername == nil ||
		!bytes.Equal(row.BotTokenCiphertext, stored.BotTokenCiphertext) || e.store.updates[0].ForgetBot {
		t.Fatalf("rename = %+v, %v", u, err)
	}
	if d := diffOf(t, e.store.audit[len(e.store.audit)-1]); len(d) != 1 || d[0].Pointer != "/name" ||
		e.store.audit[len(e.store.audit)-1].Action != connections.ActionUpdated {
		t.Errorf("rename diff %+v", d)
	}
	n := len(e.store.updates)
	if u, err := e.svc.Update(ctx, by, c.PublicID, nil, in); err != nil || u.Version != 2 || len(e.store.updates) != n {
		t.Errorf("no change = %+v, %v, %d updates", u, err, len(e.store.updates))
	}
	in.BotToken = keyring.Replace(otherToken)
	u, err = e.svc.Update(ctx, by, c.PublicID, nil, in)
	last := e.store.audit[len(e.store.audit)-1]
	if err != nil || u.BotUsername != nil || !e.store.updates[len(e.store.updates)-1].ForgetBot ||
		bytes.Equal(e.store.rows[c.ID].row.BotTokenCiphertext, stored.BotTokenCiphertext) ||
		!secretChanged(diffOf(t, last), "/bot_token") || bytes.Contains(last.Diff, []byte(otherToken)) {
		t.Errorf("replace = %+v, %v, %s", u, err, last.Diff)
	}
	in.BotToken = keyring.Keep
	in.ServerURL = "http://127.0.0.1:2"
	if fe := fieldError(e.update(t, c.PublicID, in)); fe == nil || fe.Pointer != "/bot_token" || fe.Code != "required" {
		t.Errorf("a new server URL kept the stored token: %v", fe)
	}
	in.BotToken = keyring.Replace(otherToken)
	if u, err := e.svc.Update(ctx, by, c.PublicID, nil, in); err != nil ||
		!e.store.updates[len(e.store.updates)-1].ForgetBot || u.ServerURL != "http://127.0.0.1:2" {
		t.Errorf("new server URL = %+v, %v", u, err)
	}
	in.BotToken = keyring.Keep
	if _, err := e.svc.Update(ctx, by, c.PublicID, &v, in); !errors.Is(err, connections.ErrVersionMismatch) {
		t.Errorf("stale = %v", err)
	}
	for _, id := range []string{"CN000000000000", "nope"} {
		if _, err := e.svc.Update(ctx, by, id, nil, in); !errors.Is(err, connections.ErrNotFound) {
			t.Errorf("update %s = %v", id, err)
		}
	}
	in.Name = "other"
	if _, err := e.svc.Update(ctx, by, c.PublicID, nil, in); !errors.Is(err, connections.ErrNameTaken) {
		t.Errorf("taken = %v", err)
	}
	in.Name = "mm"
	in.Limiter.Limit = 0
	if fe := fieldError(e.update(t, c.PublicID, in)); fe == nil || fe.Pointer != "/limiter" {
		t.Errorf("invalid = %v", fe)
	}
	in.Limiter.Limit = 5
	in.Proxy = proxyconf.Input{Enabled: true}
	if fe := fieldError(e.update(t, c.PublicID, in)); fe == nil || fe.Pointer != "/proxy/type" {
		t.Errorf("invalid proxy = %v", fe)
	}
	in.Proxy = proxyconf.Input{Enabled: true, Type: new("http"), Address: new("127.0.0.1:3128"),
		Password: keyring.Replace("")}
	if fe := fieldError(e.update(t, c.PublicID, in)); fe == nil || fe.Pointer != "/proxy/password" {
		t.Errorf("empty proxy password = %v", fe)
	}
	in.Proxy = proxyconf.Input{Enabled: true, Type: new("http"), Address: new("127.0.0.1:3128"),
		Password: keyring.Replace("pw")}
	if _, err := e.svc.Update(ctx, by, c.PublicID, nil, in); err != nil ||
		!secretChanged(diffOf(t, e.store.audit[len(e.store.audit)-1]), "/proxy/password") {
		t.Errorf("proxy password = %v", err)
	}
	in.BotToken = keyring.Replace("")
	if fe := fieldError(e.update(t, c.PublicID, in)); fe == nil || fe.Pointer != "/bot_token" ||
		fe.Code != connections.CodeTooShort {
		t.Errorf("empty token = %v", fe)
	}
	e.store.addTelegram()
	if fe := fieldError(e.update(t, telegramID, input("tg", e.fake.URL()))); fe == nil || fe.Pointer != "/type" {
		t.Errorf("a changed type = %v", fe)
	}
	for _, q := range []string{"LockConnection", "GetConnection", "UpdateConnection"} {
		e.store.fail[q] = errors.New("down")
		if err := e.update(t, other.PublicID, input("other-2", e.fake.URL())); err == nil ||
			errors.Is(err, connections.ErrNotFound) {
			t.Errorf("%s failed = %v", q, err)
		}
		delete(e.store.fail, q)
	}
	e.store.rows[other.ID].row.Proxy = []byte("{")
	if err := e.update(t, other.PublicID, input("other-2", e.fake.URL())); err == nil {
		t.Error("an unreadable proxy")
	}
}

func (e *env) update(t *testing.T, id string, in connections.Input) error {
	t.Helper()
	_, err := e.svc.Update(t.Context(), by, id, nil, in)
	return err
}

// markChange is the change of /managed_by in the diff of the Audit log entry a, if any.
func markChange(t *testing.T, a auditdb.InsertAuditEntryParams) (audit.Change, bool) {
	t.Helper()
	for _, c := range diffOf(t, a) {
		if c.Pointer == managedby.Pointer {
			return c, true
		}
	}
	return audit.Change{}, false
}

func markOf(c connections.Connection) string {
	if c.ManagedBy == nil {
		return "<none>"
	}
	return *c.ManagedBy
}

// TestManagedBy is C-33.FR-11 on Connections: a creation stores the mark or none, a read and the list carry it, an
// update that omits it keeps it, null clears it, and a value outside the format is refused at /managed_by before
// anything is written; the Audit log diff shows each change. A save that changes only the mark writes it alone: it
// keeps the version, moves the ETag (Tag) and is recorded, and keeps the bot token and what the last check learned;
// the webhook of a Telegram Connection, the info of a Bridge and the secrets of a Slack Connection stay as they are,
// and nothing is called. A demo renamed at start keeps its mark.
func TestManagedBy(t *testing.T) {
	e := newTGEnv(t)
	ctx := t.Context()
	in := input("mm", e.fake.URL())
	in.ManagedBy = managedby.Set("terraform")
	c, err := e.svc.Create(ctx, by, in)
	if err != nil || markOf(c) != "terraform" {
		t.Fatalf("create with terraform = %s, %v", markOf(c), err)
	}
	if ch, ok := markChange(t, e.store.audit[0]); !ok || ch.After != "terraform" || ch.Before != nil {
		t.Errorf("the Audit log of the creation: %s", e.store.audit[0].Diff)
	}
	plain := e.create(t, "plain")
	if markOf(plain) != "<none>" {
		t.Errorf("create without = %s", markOf(plain))
	}
	if _, ok := markChange(t, e.store.audit[1]); ok {
		t.Errorf("a creation without the mark records it: %s", e.store.audit[1].Diff)
	}
	if got, err := e.svc.Get(ctx, c.PublicID); err != nil || markOf(got) != "terraform" {
		t.Errorf("read = %s, %v", markOf(got), err)
	}
	page, err := e.svc.List(ctx, connections.ListFilter{Limit: 10})
	if err != nil || len(page.Connections) != 2 || markOf(page.Connections[0]) != "terraform" ||
		markOf(page.Connections[1]) != "<none>" {
		t.Errorf("list = %+v, %v", page.Connections, err)
	}
	for _, v := range []string{"Terraform", strings.Repeat("a", 33), ""} {
		bad := input("bad", e.fake.URL())
		bad.ManagedBy = managedby.Set(v)
		if fe := fieldError(func() error { _, err := e.svc.Create(ctx, by, bad); return err }()); fe == nil ||
			fe.Pointer != "/managed_by" || fe.Code != connections.CodeInvalidFormat || fe.Detail != managedby.Detail {
			t.Errorf("create with %q = %v", v, fe)
		}
	}
	if len(e.store.rows) != 2 {
		t.Fatalf("a refused mark created a Connection: %d rows", len(e.store.rows))
	}
	if _, err := e.svc.Check(ctx, c.PublicID, nil); err != nil {
		t.Fatal(err)
	}
	stored := e.store.rows[c.ID].row
	keep := input("mm", e.fake.URL())
	keep.BotToken = keyring.Keep

	// An update that leaves the mark out keeps it.
	renamed := keep
	renamed.Name = "mm-2"
	if u, err := e.svc.Update(ctx, by, c.PublicID, nil, renamed); err != nil || markOf(u) != "terraform" {
		t.Errorf("update without = %s, %v", markOf(u), err)
	}
	if _, ok := markChange(t, e.store.audit[len(e.store.audit)-1]); ok {
		t.Error("an update without the mark recorded a change of it")
	}
	keep.Name = "mm-2"

	// A refused value changes nothing.
	for _, v := range []string{"Terraform", strings.Repeat("a", 33)} {
		bad := keep
		bad.Name, bad.ManagedBy = "mm-3", managedby.Set(v)
		version, entries := e.store.rows[c.ID].row.Version, len(e.store.audit)
		if fe := fieldError(e.update(t, c.PublicID, bad)); fe == nil || fe.Pointer != "/managed_by" ||
			fe.Code != connections.CodeInvalidFormat {
			t.Errorf("update with %q = %v", v, fe)
		}
		if r := e.store.rows[c.ID].row; r.Version != version || r.Name != "mm-2" || len(e.store.audit) != entries {
			t.Errorf("a refused %q wrote: version %d, name %s, %d entries", v, r.Version, r.Name, len(e.store.audit))
		}
	}

	// A save of the mark alone writes the mark alone: it keeps the version, the secrets and what the check learned,
	// and moves the ETag.
	only := keep
	only.ManagedBy = managedby.Set("opentofu")
	got, err := e.svc.Get(ctx, c.PublicID)
	if err != nil {
		t.Fatal(err)
	}
	updates := len(e.store.updates)
	u, err := e.svc.Update(ctx, by, c.PublicID, new(got.Tag()), only)
	row := e.store.rows[c.ID].row
	if err != nil || markOf(u) != "opentofu" || u.Version != got.Version || u.Tag() != got.Tag()+1 ||
		u.BotUsername == nil || len(e.store.updates) != updates || len(e.store.marks) != 1 ||
		!bytes.Equal(row.BotTokenCiphertext, stored.BotTokenCiphertext) ||
		!row.BotTokenUpdatedAt.Equal(stored.BotTokenUpdatedAt) {
		t.Fatalf("mark only = %+v, %v", u, err)
	}
	a := e.store.audit[len(e.store.audit)-1]
	if d := diffOf(t, a); len(d) != 1 || d[0].Pointer != "/managed_by" || d[0].Before != "terraform" ||
		d[0].After != "opentofu" || a.Action != connections.ActionUpdated {
		t.Errorf("the Audit log of the mark alone: %s %s", a.Action, a.Diff)
	}
	if !managedby.Only(diffOf(t, a)) || len(e.gateways) != 0 {
		t.Errorf("a save of the mark alone called the gateways: %v", e.gateways)
	}

	// Null clears it.
	cleared := keep
	cleared.ManagedBy = managedby.Clear
	if u, err := e.svc.Update(ctx, by, c.PublicID, nil, cleared); err != nil || u.ManagedBy != nil {
		t.Errorf("update with null = %s, %v", markOf(u), err)
	}
	if ch, ok := markChange(t, e.store.audit[len(e.store.audit)-1]); !ok || ch.Before != "opentofu" || ch.After != nil {
		t.Errorf("the Audit log of clearing: %s", e.store.audit[len(e.store.audit)-1].Diff)
	}

	// A Telegram Connection in the webhook mode keeps its webhook and its secret token, and calls nothing.
	tg, err := e.svc.Create(ctx, by, e.input("tg", connections.ModeWebhook))
	if err != nil {
		t.Fatal(err)
	}
	_, secret, err := e.svc.Hooked(ctx, tg.PublicID)
	if err != nil || secret == "" {
		t.Fatalf("hooked = %v", err)
	}
	calls := len(e.tg.Requests())
	tgMark := e.input("tg", connections.ModeWebhook)
	tgMark.BotToken, tgMark.ManagedBy = keyring.Keep, managedby.Set("terraform")
	updates = len(e.store.updates)
	if u, err := e.svc.Update(ctx, by, tg.PublicID, nil, tgMark); err != nil || markOf(u) != "terraform" ||
		u.Version != tg.Version || u.Tag() != tg.Tag()+1 {
		t.Fatalf("mark the Telegram Connection = %+v, %v", u, err)
	}
	if _, again, _ := e.svc.Hooked(ctx, tg.PublicID); again != secret || len(e.tg.Requests()) != calls ||
		len(e.store.updates) != updates {
		t.Errorf("a save of the mark alone called Telegram (%d calls) or changed the secret token",
			len(e.tg.Requests())-calls)
	}

	// A demo renamed at start keeps its mark.
	if err := e.svc.EnsureDemo(ctx, connections.Demo{Name: "Dev Mattermost", ServerURL: e.fake.URL(),
		BotToken: botToken}); err != nil {
		t.Fatal(err)
	}
	demo := e.store.live(func(r dbgen.GetConnectionRow) bool { return r.Name == "Dev Mattermost" }).row
	if demo.ManagedBy.Valid {
		t.Errorf("the demo starts marked %s", demo.ManagedBy.String)
	}
	markDemo := input("Dev Mattermost", e.fake.URL())
	markDemo.BotToken, markDemo.ManagedBy = keyring.Keep, managedby.Set("terraform")
	if err := e.update(t, demo.PublicID, markDemo); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.EnsureDemo(ctx, connections.Demo{Name: "Example Mattermost", Was: "Dev Mattermost",
		ServerURL: e.fake.URL(), BotToken: botToken}); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.Get(ctx, demo.PublicID); err != nil || got.Name != "Example Mattermost" ||
		markOf(got) != "terraform" {
		t.Errorf("the renamed demo = %s %s, %v", got.Name, markOf(got), err)
	}
	if _, ok := markChange(t, e.store.audit[len(e.store.audit)-1]); ok {
		t.Error("the rename of the demo recorded a change of the mark")
	}
}

// TestManagedByBridgeAndSlack: a save of the mark alone of a Bridge Connection in the push mode keeps its token and push
// secret and reads no info, and one of a Slack Connection in the http mode keeps its tokens and Slack signing secret
// and calls nothing (C-33.FR-11).
func TestManagedByBridgeAndSlack(t *testing.T) {
	e, b := newBridgeEnv(t)
	ctx := t.Context()
	br := e.createBridge(t, "br", b.srv.URL, connections.EventDeliveryPush)
	stored, requests := e.store.rows[br.ID].row, len(b.seen())
	in := bridgeInput("br", b.srv.URL, connections.EventDeliveryPush)
	in.BotToken, in.PushSecret, in.ManagedBy = keyring.Keep, keyring.Keep, managedby.Set("terraform")
	u, err := e.svc.Update(ctx, by, br.PublicID, nil, in)
	row := e.store.rows[br.ID].row
	if err != nil || markOf(u) != "terraform" || len(b.seen()) != requests || u.BridgeInfo == nil ||
		!bytes.Equal(row.BotTokenCiphertext, stored.BotTokenCiphertext) ||
		!bytes.Equal(row.BridgePushSecretCiphertext, stored.BridgePushSecretCiphertext) ||
		len(e.store.updates) != 0 || u.Version != br.Version {
		t.Errorf("mark the Bridge = %s, %v, %d requests", markOf(u), err, len(b.seen())-requests)
	}

	s, f := newSlackEnv(t)
	sl := s.createSlack(t, slackInput("sl", connections.EventModeHTTP))
	slStored, slCalls := s.store.rows[sl.ID].row, len(f.Requests())
	slIn := slackInput("sl", connections.EventModeHTTP)
	slIn.BotToken, slIn.SlackSigningSecret, slIn.ManagedBy = keyring.Keep, keyring.Keep, managedby.Set("terraform")
	u, err = s.svc.Update(ctx, by, sl.PublicID, nil, slIn)
	slRow := s.store.rows[sl.ID].row
	if err != nil || markOf(u) != "terraform" || len(f.Requests()) != slCalls ||
		!bytes.Equal(slRow.BotTokenCiphertext, slStored.BotTokenCiphertext) ||
		!bytes.Equal(slRow.SlackSigningSecretCiphertext, slStored.SlackSigningSecretCiphertext) {
		t.Errorf("mark the Slack Connection = %s, %v, %d calls", markOf(u), err, len(f.Requests())-slCalls)
	}
	if d := diffOf(t, s.store.audit[len(s.store.audit)-1]); !managedby.Only(d) {
		t.Errorf("the Audit log of the Slack mark: %+v", d)
	}
}

// TestDelete is C-13.FR-6: a Connection that a Destination that is not deleted uses is in use; otherwise it is
// soft-deleted with its secrets wiped, delivery's Abandon hook runs in the transaction and its function after the
// commit, and an Abandon that fails undoes the deletion.
func TestDelete(t *testing.T) {
	e := newEnv(t)
	c := e.create(t, "mm")
	ctx := t.Context()
	e.store.dests[c.ID] = 1
	if err := e.svc.Delete(ctx, by, c.PublicID, nil); !errors.Is(err, connections.ErrInUse) || len(e.abandon) != 0 ||
		e.store.rows[c.ID].deleted {
		t.Fatalf("in use = %v", err)
	}
	e.store.dests[c.ID] = 0
	stale := int64(7)
	if err := e.svc.Delete(ctx, by, c.PublicID, &stale); !errors.Is(err, connections.ErrVersionMismatch) {
		t.Errorf("stale = %v", err)
	}
	e.abandonE = errors.New("abandon failed")
	if err := e.svc.Delete(ctx, by, c.PublicID, nil); !errors.Is(err, e.abandonE) || e.store.rows[c.ID].deleted ||
		len(e.done) != 0 || len(e.store.rows[c.ID].row.BotTokenCiphertext) == 0 {
		t.Fatalf("a failed abandon = %v, %+v", err, e.store.rows[c.ID])
	}
	e.abandonE = nil
	nAudit := len(e.store.audit)
	current := int64(1)
	if err := e.svc.Delete(ctx, by, c.PublicID, &current); err != nil {
		t.Fatal(err)
	}
	r := e.store.rows[c.ID]
	if !r.deleted || r.row.BotTokenCiphertext != nil || r.row.BotTokenKeyID.Valid || len(e.abandon) != 2 ||
		e.abandon[1] != c.ID || e.txs[1] != (txHandle{n: e.store.tx}) || !slices.Equal(e.done, []bool{true}) {
		t.Errorf("deleted %+v, abandon %v %v, done %v", r, e.abandon, e.txs, e.done)
	}
	if len(e.store.audit) != nAudit+1 || e.store.audit[nAudit].Action != connections.ActionDeleted ||
		diffOf(t, e.store.audit[nAudit])[0].Pointer != "/deleted_at" {
		t.Errorf("audit %+v", e.store.audit)
	}
	if _, err := e.svc.Get(ctx, c.PublicID); !errors.Is(err, connections.ErrNotFound) {
		t.Errorf("read after the deletion = %v", err)
	}
	for _, id := range []string{c.PublicID, "nope"} {
		if err := e.svc.Delete(ctx, by, id, nil); !errors.Is(err, connections.ErrNotFound) {
			t.Errorf("delete %s again = %v", id, err)
		}
	}
	d := e.create(t, "mm-2")
	for _, q := range []string{"LockConnection", "CountConnectionDestinations", "GetConnection",
		"MarkConnectionDeleted", "InsertAuditEntry"} {
		e.store.fail[q] = errors.New("down")
		if err := e.svc.Delete(ctx, by, d.PublicID, nil); err == nil || e.store.rows[d.ID].deleted {
			t.Errorf("%s failed = %v", q, err)
		}
		delete(e.store.fail, q)
	}
	e.store.rows[d.ID].row.Proxy = []byte("{")
	if err := e.svc.Delete(ctx, by, d.PublicID, nil); err == nil {
		t.Error("an unreadable proxy")
	}
}

// TestDeleteWithoutAbandon: a Service without the Abandon hook deletes all the same.
func TestDeleteWithoutAbandon(t *testing.T) {
	e := newEnv(t)
	c := e.create(t, "mm")
	svc := connections.New(connections.Config{OrgID: 1, Store: e.store, Keyring: e.keys,
		Audit:  audit.NewWriter(logging.New(e.log, logging.LevelInfo), clock.NewManual(t0)),
		Clocks: clock.Clocks{Business: clock.NewManual(t0), Real: clock.NewManual(t0)}})
	if err := svc.Delete(t.Context(), by, c.PublicID, nil); err != nil || !e.store.rows[c.ID].deleted {
		t.Errorf("delete = %v", err)
	}
}

// TestStepCalled: a step that ran made a call, whose latency it has, unless it was skipped or is event_delivery, which
// only reads the info that the step info read, or scopes, which reads the header of the answer of the step token.
func TestStepCalled(t *testing.T) {
	for _, tc := range []struct {
		step connections.Step
		want bool
	}{
		{connections.Step{Name: connections.StepToken, OK: true}, true},
		{connections.Step{Name: mattermost.StepDryProbe}, true},
		{connections.Step{Name: connections.StepInfo, OK: true}, true},
		{connections.Step{Name: connections.StepToken, Skipped: true}, false},
		{connections.Step{Name: connections.StepEventDelivery, OK: true}, false},
		{connections.Step{Name: connections.StepEventDelivery, Code: "event_delivery_not_offered"}, false},
		{connections.Step{Name: connections.StepEventDelivery, Skipped: true}, false},
		{connections.Step{Name: connections.StepScopes, OK: true}, false},
		{connections.Step{Name: connections.StepScopes, Code: "missing_scope"}, false},
		{connections.Step{Name: connections.StepAppToken, OK: true}, true},
	} {
		if got := tc.step.Called(); got != tc.want {
			t.Errorf("%+v.Called() = %v, want %v", tc.step, got, tc.want)
		}
	}
}

// TestCheck is C-13.FR-2: the Connection check on the interactive path, limited by the Connection, returns the bot's
// name and records the bot, with the warning press_answers_in_thread and the roles it read while the bot's roles do
// not grant create_post_ephemeral (D284) and without either once they do; a revoked token fails with "The bot token is not
// valid."; no limiter token in time is a *delivery.LimitedError. The step groups follows token (C-25.FR-8,
// TestMattermostCheckGroups).
func TestCheck(t *testing.T) {
	e := newEnv(t)
	c := e.create(t, "mm")
	ctx := t.Context()
	res, err := e.svc.Check(ctx, c.PublicID, nil)
	if err != nil || !res.OK || res.BotName != fakemattermost.BotUsername || len(res.Steps) != 2 ||
		res.Steps[1].Name != mattermost.StepGroups || res.Steps[0].Name != connections.StepToken || !res.Steps[0].OK || res.Steps[0].Via != mattermost.ViaDirect ||
		res.Steps[0].Latency != 7*time.Millisecond || res.Steps[0].Message != "" || res.Steps[0].Code != "" ||
		!slices.Equal(res.Warnings, []string{connections.WarningPressAnswersInThread}) ||
		!slices.Equal(res.BotRoles, []string{"system_user"}) {
		t.Fatalf("check = %+v, %v", res, err)
	}
	got, _ := e.svc.Get(ctx, c.PublicID)
	if got.BotUsername == nil || *got.BotUsername != fakemattermost.BotUsername || got.BotUserID == nil ||
		*got.BotUserID != fakemattermost.BotUserID || got.Version != 1 {
		t.Errorf("bot = %+v", got)
	}
	if len(e.path.subjects) != 3 || e.path.subjects[1].Connection == nil || *e.path.subjects[1].Connection != c.ID ||
		e.path.subjects[1].Destination != nil {
		t.Errorf("subjects %+v", e.path.subjects)
	}
	reqs := e.fake.Requests()
	if len(reqs) != 3 || reqs[0].Path != "/api/v4/users/me" || reqs[0].Headers["Authorization"][0] != "Bearer "+botToken ||
		reqs[1].Path != "/api/v4/groups" || reqs[2].Path != "/api/v4/roles/names" || reqs[2].Body != `["system_user"]` {
		t.Errorf("requests %+v", reqs)
	}
	e.configure(t, `{"bot_system_admin":true}`)
	if res, err := e.svc.Check(ctx, c.PublicID, nil); err != nil || !res.OK || len(res.Warnings) != 0 ||
		res.BotRoles != nil {
		t.Errorf("an admin bot = %+v, %v", res, err)
	}
	e.configure(t, `{"bot_system_admin":false}`)
	if err := e.fake.SetFault(fakeserver.Fault{Path: "/api/v4/roles/names", Status: 503, Times: 1}); err != nil {
		t.Fatal(err)
	}
	if res, err := e.svc.Check(ctx, c.PublicID, nil); err != nil || !res.OK || len(res.Warnings) != 0 ||
		res.BotRoles != nil {
		t.Errorf("roles unreadable = %+v, %v", res, err)
	}
	if err := e.fake.SetFault(fakeserver.Fault{Path: "/api/v4/users/me", Status: http.StatusOK, Times: 1,
		ContentType: "application/json", Body: `{"id":"` + fakemattermost.BotUserID + `","username":"` +
			fakemattermost.BotUsername + `","is_bot":true,"roles":""}`}); err != nil {
		t.Fatal(err)
	}
	if res, err := e.svc.Check(ctx, c.PublicID, nil); err != nil || !res.OK ||
		!slices.Equal(res.Warnings, []string{connections.WarningPressAnswersInThread}) || res.BotRoles == nil ||
		len(res.BotRoles) != 0 {
		t.Errorf("a bot without roles = %+v, %v", res, err)
	}
	e.configure(t, `{"revoked_tokens":["`+botToken+`"]}`)
	nBots := len(e.store.bots)
	res, err = e.svc.Check(ctx, c.PublicID, nil)
	if err != nil || res.OK || res.BotName != "" || res.Steps[0].OK ||
		res.Steps[0].Message != mattermost.MessageTokenInvalid || res.Steps[0].Code != mattermost.CodeTokenInvalid ||
		len(e.store.bots) != nBots {
		t.Errorf("revoked = %+v, %v", res, err)
	}
	e.configure(t, `{"revoked_tokens":[]}`)
	if err := e.fake.SetFault(fakeserver.Fault{Path: "/api/v4/users/me", Status: 503, Times: 1}); err != nil {
		t.Fatal(err)
	}
	res, err = e.svc.Check(ctx, c.PublicID, nil)
	if err != nil || res.OK || !strings.Contains(res.Steps[0].Message, "answered 503") ||
		res.Steps[0].Code != delivery.CodeRequestFailed {
		t.Errorf("unavailable = %+v, %v", res, err)
	}
	e.path.limited = true
	if _, err := e.svc.Check(ctx, c.PublicID, nil); !isLimited(err) {
		t.Errorf("limited = %v", err)
	}
	e.path.limited = false
	e.store.fail["SetBotIdentity"] = errors.New("down")
	if _, err := e.svc.Check(ctx, c.PublicID, nil); err == nil {
		t.Error("a failed record of the bot")
	}
	delete(e.store.fail, "SetBotIdentity")
	base := "http://127.0.0.1:1"
	if fe := fieldError(func() error { _, err := e.svc.Check(ctx, c.PublicID, &base); return err }()); fe == nil ||
		fe.Pointer != "/base_url" || fe.Code != connections.CodeUnsupported {
		t.Errorf("a base URL for a Mattermost Connection = %v", fe)
	}
	if _, err := e.svc.Check(ctx, "CN000000000000", nil); !errors.Is(err, connections.ErrNotFound) {
		t.Errorf("unknown = %v", err)
	}
	e.store.rows[c.ID].row.BotTokenCiphertext = []byte("garbage")
	if _, err := e.svc.Check(ctx, c.PublicID, nil); err == nil || strings.Contains(err.Error(), botToken) {
		t.Errorf("an unreadable token = %v", err)
	}
}

func isLimited(err error) bool {
	l, ok := errors.AsType[*delivery.LimitedError](err)
	return ok && l.RetryAfter == 3*time.Second
}

// TestCheckThroughProxy is C-13.AC-7: with an HTTP proxy on the Connection, the check reports the path proxy and every
// request of the check, the channel list and the Destination check reaches the fake only through the proxy.
func TestCheckThroughProxy(t *testing.T) {
	e := newEnv(t)
	p, err := fakeproxy.Start(t.Context(), fakeproxy.HTTP, "127.0.0.1:0", fakeproxy.Options{Username: "muster",
		Password: "proxy-pass"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	in := input("mm", e.fake.URL())
	in.Proxy = proxyconf.Input{Enabled: true, Type: new("http"), Address: new(p.Addr()), UsernameSet: true,
		Username: new("muster"), Password: keyring.Replace("proxy-pass")}
	c, err := e.svc.Create(t.Context(), by, in)
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.Check(t.Context(), c.PublicID, nil)
	if err != nil || !res.OK || res.Steps[0].Via != mattermost.ViaProxy {
		t.Fatalf("check = %+v, %v", res, err)
	}
	if _, err := e.svc.Channels(t.Context(), c.PublicID, "", ""); err != nil {
		t.Fatal(err)
	}
	checked, err := e.svc.CheckChannel(t.Context(), destinations.ChannelCheck{Connection: c.PublicID,
		TeamID: fakemattermost.TeamID, ChannelID: fakemattermost.ChannelAlerts})
	if err != nil || !checked.Check.OK() {
		t.Fatalf("destination check = %+v, %v", checked, err)
	}
	reqs, targets := e.fake.Requests(), p.Targets()
	if len(reqs) != 9 || len(targets) != len(reqs) || p.Refused() != 0 {
		t.Errorf("%d requests reached the fake, %d through the proxy, %d refused", len(reqs), len(targets),
			p.Refused())
	}
	for _, tg := range targets {
		if "http://"+tg != e.fake.URL() {
			t.Errorf("the proxy connected to %s", tg)
		}
	}
}

// TestChannels: the channels the bot belongs to, team by team, filtered by team and by name; a Telegram Connection is
// not a Mattermost one, and a refused call is a *MessengerError.
func TestChannels(t *testing.T) {
	e := newEnv(t)
	c := e.create(t, "mm")
	ctx := t.Context()
	names := func(cs []connections.Channel) []string {
		var out []string
		for _, ch := range cs {
			out = append(out, ch.Name)
		}
		return out
	}
	all, err := e.svc.Channels(ctx, c.PublicID, "", "")
	if err != nil || !slices.Equal(names(all), []string{"alerts", "alerts-prod", "infra-critical", "infra-notice",
		"payments-critical", "payments-notice", "search-notice"}) || all[0].TeamName != "dev" ||
		all[0].TeamID != fakemattermost.TeamID || all[0].DisplayName != "Alerts" {
		t.Fatalf("channels = %+v, %v", all, err)
	}
	for _, tc := range []struct {
		team, q string
		want    []string
	}{
		{fakemattermost.TeamID, "alerts", []string{"alerts", "alerts-prod"}},
		{"", "PROD", []string{"alerts-prod"}},
		{"", " Alerts prod ", []string{"alerts-prod"}},
		{"", "nothing", nil},
		{"team-other", "", nil},
	} {
		got, err := e.svc.Channels(ctx, c.PublicID, tc.team, tc.q)
		if err != nil || got == nil || !slices.Equal(names(got), tc.want) {
			t.Errorf("team %q q %q = %+v, %v", tc.team, tc.q, got, err)
		}
	}
	for _, s := range e.path.subjects {
		if s.Connection == nil || *s.Connection != c.ID {
			t.Errorf("subject %+v", s)
		}
	}
	e.store.addTelegram()
	if _, err := e.svc.Channels(ctx, telegramID, "", ""); !errors.Is(err, connections.ErrNotMattermost) {
		t.Errorf("telegram = %v", err)
	}
	if _, err := e.svc.Channels(ctx, "CN000000000000", "", ""); !errors.Is(err, connections.ErrNotFound) {
		t.Errorf("unknown = %v", err)
	}
	e.configure(t, `{"revoked_tokens":["`+botToken+`"]}`)
	_, err = e.svc.Channels(ctx, c.PublicID, "", "")
	if me, ok := errors.AsType[*connections.MessengerError](err); !ok || !strings.Contains(me.Error(), "answered 401") ||
		strings.Contains(me.Error(), botToken) {
		t.Errorf("revoked = %v", err)
	}
	e.configure(t, `{"revoked_tokens":[]}`)
	if err := e.fake.SetFault(fakeserver.Fault{Path: "/api/v4/users/me/teams/team-dev/channels", Status: 500,
		Times: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Channels(ctx, c.PublicID, "", ""); !isMessenger(err) {
		t.Errorf("channels failed = %v", err)
	}
	e.path.limited = true
	if _, err := e.svc.Channels(ctx, c.PublicID, "", ""); !isLimited(err) {
		t.Errorf("limited = %v", err)
	}
	e.path.limited = false
	calls := 0
	e.path.next = interactiveFunc(func(ctx context.Context, s delivery.Subject, op delivery.Op) (delivery.Outcome,
		error) {
		calls++
		if calls == 2 {
			return delivery.Outcome{}, &delivery.LimitedError{RetryAfter: 3 * time.Second}
		}
		return deliverytest.Unlimited(1, clock.Clocks{Business: clock.NewManual(t0), Real: clock.NewManual(t0)}).Do(
			ctx, s, op)
	})
	if _, err := e.svc.Channels(ctx, c.PublicID, "", ""); !isLimited(err) {
		t.Errorf("limited on the channels = %v", err)
	}
	e.store.rows[c.ID].row.Proxy = []byte(`{"enabled":true,"type":"ftp","address":"127.0.0.1:1"}`)
	if _, err := e.svc.Channels(ctx, c.PublicID, "", ""); err == nil {
		t.Error("a proxy the client refuses")
	}
	e.store.rows[c.ID].row.Proxy = []byte("{")
	if _, err := e.svc.Channels(ctx, c.PublicID, "", ""); err == nil {
		t.Error("an unreadable proxy")
	}
}

type interactiveFunc func(ctx context.Context, s delivery.Subject, op delivery.Op) (delivery.Outcome, error)

func (f interactiveFunc) Do(ctx context.Context, s delivery.Subject, op delivery.Op) (delivery.Outcome, error) {
	return f(ctx, s, op)
}

func isMessenger(err error) bool {
	_, ok := errors.AsType[*connections.MessengerError](err)
	return ok
}

// TestCheckChannel is the Destination check for the Destination write path (C-13.FR-2, FR-10): through the Mattermost
// Connection, limited by the Connection alone, since none of its requests posts to the channel; a missing, deleted or
// Telegram Connection is destinations.ErrUnknownConnection.
func TestCheckChannel(t *testing.T) {
	e := newEnv(t)
	c := e.create(t, "mm")
	ctx := t.Context()
	res, err := e.svc.CheckChannel(ctx, destinations.ChannelCheck{Connection: c.PublicID, TeamID: fakemattermost.TeamID,
		ChannelID: fakemattermost.ChannelAlerts})
	if err != nil || res.ConnectionID != c.ID || !res.Check.OK() || res.Check.TeamName != "dev" ||
		res.Check.ChannelName != "alerts" || len(e.path.subjects) != 4 || e.path.subjects[0].Destination != nil ||
		*e.path.subjects[0].Connection != c.ID {
		t.Fatalf("check = %+v, %v, %+v", res, err, e.path.subjects)
	}
	// The check learns the bot, which the callback tells a press of a test message by, once (C-16.FR-3).
	if len(e.store.bots) != 1 || e.store.bots[0].BotUserID.String != fakemattermost.BotUserID ||
		res.Check.Bot.ID != fakemattermost.BotUserID {
		t.Errorf("bot = %+v %+v", e.store.bots, res.Check.Bot)
	}
	e.path.subjects = nil
	res, err = e.svc.CheckChannel(ctx, destinations.ChannelCheck{Connection: c.PublicID, TeamID: fakemattermost.TeamID,
		ChannelID: fakemattermost.ChannelNoBot})
	if err != nil || res.Check.OK() || res.Check.Steps[1].Message != mattermost.MessageNotMember ||
		len(e.path.subjects) != 2 {
		t.Errorf("no bot = %+v, %v, %+v", res, err, e.path.subjects)
	}
	for i, s := range e.path.subjects {
		if s.Destination != nil || s.NoLimiter || s.Connection == nil || *s.Connection != c.ID {
			t.Errorf("request %d limited by %+v", i, s)
		}
	}
	e.store.addTelegram()
	for _, id := range []string{"CN000000000000", telegramID, "bad"} {
		if _, err := e.svc.CheckChannel(ctx, destinations.ChannelCheck{Connection: id, TeamID: "t",
			ChannelID: "c"}); !errors.Is(err, destinations.ErrUnknownConnection) {
			t.Errorf("connection %s = %v", id, err)
		}
	}
	if len(e.store.bots) != 1 {
		t.Errorf("the same bot was recorded again: %+v", e.store.bots)
	}
	e.store.rows[c.ID].row.BotUserID = pgtype.Text{}
	e.store.fail["SetBotIdentity"] = errors.New("down")
	if _, err := e.svc.CheckChannel(ctx, destinations.ChannelCheck{Connection: c.PublicID,
		TeamID: fakemattermost.TeamID, ChannelID: fakemattermost.ChannelAlerts}); err == nil {
		t.Error("a failed record of the bot")
	}
	delete(e.store.fail, "SetBotIdentity")
	e.path.limited = true
	if _, err := e.svc.CheckChannel(ctx, destinations.ChannelCheck{Connection: c.PublicID,
		TeamID: fakemattermost.TeamID, ChannelID: fakemattermost.ChannelAlerts}); !isLimited(err) {
		t.Errorf("limited = %v", err)
	}
	e.path.limited = false
	e.store.rows[c.ID].row.Proxy = []byte("{")
	if _, err := e.svc.CheckChannel(ctx, destinations.ChannelCheck{Connection: c.PublicID, TeamID: "t",
		ChannelID: "c"}); err == nil || errors.Is(err, destinations.ErrUnknownConnection) {
		t.Errorf("an unreadable proxy = %v", err)
	}
	e.store.fail["GetConnection"] = errors.New("down")
	if _, err := e.svc.CheckChannel(ctx, destinations.ChannelCheck{Connection: c.PublicID, TeamID: "t",
		ChannelID: "c"}); err == nil || errors.Is(err, destinations.ErrUnknownConnection) {
		t.Errorf("a failed read = %v", err)
	}
}

// TestEnsureDemo is C-01.FR-13: `muster dev` creates the demo Connection once, recorded as a development demo; a
// second start finds it by its name.
func TestEnsureDemo(t *testing.T) {
	e := newEnv(t)
	d := connections.Demo{Name: "Example Mattermost", ServerURL: e.fake.URL(), BotToken: botToken}
	for range 2 {
		if err := e.svc.EnsureDemo(t.Context(), d); err != nil {
			t.Fatal(err)
		}
	}
	if len(e.store.rows) != 1 || len(e.store.audit) != 1 || len(e.store.hints) != 1 {
		t.Fatalf("%d rows, %d audit entries", len(e.store.rows), len(e.store.audit))
	}
	a := e.store.audit[0]
	c := e.store.rows[1].row
	if c.Name != "Example Mattermost" || c.LimiterLimit != connections.DefaultLimit ||
		c.LimiterPerSeconds != connections.DefaultPerSeconds || a.ActorKind != "system" ||
		!bytes.Contains(a.Details, []byte(`"development_demo":true`)) || !secretChanged(diffOf(t, a), "/bot_token") {
		t.Errorf("demo %+v, audit %s %s", c, a.Details, a.Diff)
	}
	if res, err := e.svc.Check(t.Context(), c.PublicID, nil); err != nil || res.BotName != fakemattermost.BotUsername {
		t.Errorf("check of the demo = %+v, %v", res, err)
	}
	other := newEnv(t)
	for _, q := range []string{"LockDemo", "FindConnectionByName", "InsertConnection", "InsertAuditEntry", "Notify"} {
		other.store.fail[q] = errors.New("down")
		if err := other.svc.EnsureDemo(t.Context(), d); err == nil || len(other.store.rows) != 0 {
			t.Errorf("%s failed = %v", q, err)
		}
		delete(other.store.fail, q)
	}
	if err := other.svc.EnsureDemo(t.Context(), connections.Demo{Name: "x", ServerURL: "ftp://x",
		BotToken: botToken}); fieldError(err) == nil {
		t.Errorf("an invalid demo = %v", err)
	}
}

// TestEnsureDemoRenamesEarlierName: a development database of an earlier version keeps its demo Connection under the
// earlier name; the start renames it, with its id and bot token, and records that as done by the system, once. A
// Connection with the current name stays as it is; one of another type with the earlier name is left alone, and
// nothing is created.
func TestEnsureDemoRenamesEarlierName(t *testing.T) {
	e := newEnv(t)
	if err := e.svc.EnsureDemo(t.Context(), connections.Demo{Name: "Dev Mattermost", ServerURL: e.fake.URL(),
		BotToken: botToken}); err != nil {
		t.Fatal(err)
	}
	old := e.store.rows[1].row
	d := connections.Demo{Name: "Example Mattermost", Was: "Dev Mattermost", ServerURL: e.fake.URL(),
		BotToken: botToken}
	for range 2 {
		if err := e.svc.EnsureDemo(t.Context(), d); err != nil {
			t.Fatal(err)
		}
	}
	c := e.store.rows[1].row
	if len(e.store.rows) != 1 || c.Name != "Example Mattermost" || c.PublicID != old.PublicID ||
		!bytes.Equal(c.BotTokenCiphertext, old.BotTokenCiphertext) || c.Version != old.Version+1 {
		t.Fatalf("%d rows, renamed %+v", len(e.store.rows), c)
	}
	if len(e.store.audit) != 2 || e.store.audit[1].Action != connections.ActionUpdated ||
		e.store.audit[1].ActorKind != "system" || !bytes.Contains(e.store.audit[1].Details,
		[]byte(`"development_demo":true`)) || !bytes.Contains(e.store.audit[1].Diff,
		[]byte(`{"pointer":"/name","before":"Dev Mattermost","after":"Example Mattermost"}`)) {
		t.Errorf("audit %d, %s %s", len(e.store.audit), e.store.audit[len(e.store.audit)-1].Details,
			e.store.audit[len(e.store.audit)-1].Diff)
	}

	// Both names: nothing changes.
	both := newEnv(t)
	for _, name := range []string{"Dev Mattermost", "Example Mattermost"} {
		if err := both.svc.EnsureDemo(t.Context(), connections.Demo{Name: name, ServerURL: both.fake.URL(),
			BotToken: botToken}); err != nil {
			t.Fatal(err)
		}
	}
	if err := both.svc.EnsureDemo(t.Context(), d); err != nil || len(both.store.rows) != 2 ||
		both.store.rows[1].row.Name != "Dev Mattermost" || len(both.store.audit) != 2 {
		t.Errorf("both names: %v, %d rows, %d audit entries", err, len(both.store.rows), len(both.store.audit))
	}

	// The earlier name on a Connection of another type: left alone, nothing created.
	other := newEnv(t)
	if err := other.svc.EnsureDemo(t.Context(), connections.Demo{Type: connections.TypeTelegram,
		Name: "Dev Mattermost", BaseURL: "http://127.0.0.1:18081", BotToken: "123:x"}); err != nil {
		t.Fatal(err)
	}
	if err := other.svc.EnsureDemo(t.Context(), d); err != nil || len(other.store.rows) != 1 ||
		other.store.rows[1].row.Name != "Dev Mattermost" || len(other.store.audit) != 1 {
		t.Errorf("another type: %v, %d rows", err, len(other.store.rows))
	}

	// A failed rename changes nothing.
	failing := newEnv(t)
	if err := failing.svc.EnsureDemo(t.Context(), connections.Demo{Name: "Dev Mattermost",
		ServerURL: failing.fake.URL(), BotToken: botToken}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"GetConnection", "RenameConnection", "InsertAuditEntry", "Notify"} {
		failing.store.fail[q] = errors.New("down")
		if err := failing.svc.EnsureDemo(t.Context(), d); err == nil || failing.store.rows[1].row.Name != "Dev Mattermost" {
			t.Errorf("%s failed = %v", q, err)
		}
		delete(failing.store.fail, q)
	}
}

// TestCallbackURL is C-13.FR-13: the callback address is MUSTER_INGEST_URL followed by
// /api/v1/callbacks/mattermost/<public_id>, with or without a trailing slash on the base.
func TestCallbackURL(t *testing.T) {
	for base, want := range map[string]string{
		"http://localhost:8081/":         "http://localhost:8081/api/v1/callbacks/mattermost/CNAAAAAAAAAAA1",
		"http://localhost:8081":          "http://localhost:8081/api/v1/callbacks/mattermost/CNAAAAAAAAAAA1",
		"https://muster.example.org/in/": "https://muster.example.org/in/api/v1/callbacks/mattermost/CNAAAAAAAAAAA1",
	} {
		u, err := url.Parse(base)
		if err != nil {
			t.Fatal(err)
		}
		svc := connections.New(connections.Config{IngestURL: u})
		if got := svc.CallbackURL("CNAAAAAAAAAAA1"); got != want {
			t.Errorf("%s: %s", base, got)
		}
	}
	if got := connections.New(connections.Config{}).CallbackURL("CNAAAAAAAAAAA1"); got !=
		"/api/v1/callbacks/mattermost/CNAAAAAAAAAAA1" {
		t.Errorf("without MUSTER_INGEST_URL: %s", got)
	}
}

// TestMessengerError: the text of a refused call is kept for the API.
func TestMessengerError(t *testing.T) {
	err := &connections.MessengerError{Text: "answered 500"}
	if err.Error() != "the messenger refused the call: answered 500" {
		t.Error(err.Error())
	}
}

// TestNotifyFailure: a failed hint of a Connection check fails the check.
func TestNotifyFailure(t *testing.T) {
	e := newEnv(t)
	c := e.create(t, "mm")
	e.store.fail["Notify"] = errors.New("down")
	if _, err := e.svc.Check(t.Context(), c.PublicID, nil); err == nil {
		t.Error("a failed hint")
	}
	if _, err := e.svc.Create(t.Context(), by, input("mm2", e.fake.URL())); err == nil {
		t.Error("a failed hint on create")
	}
}

// TestTarget is where a Mattermost Destination posts for the adapter: its team and channel and the client of its
// Connection, kept until the Connection changes; without a Connection that is not deleted, or for a Telegram one, it
// is mattermost.ErrNoTarget.
func TestTarget(t *testing.T) {
	e := newEnv(t)
	c := e.create(t, "mm")
	ctx := t.Context()
	e.store.targets[7] = memTarget{connection: c.ID, teamID: fakemattermost.TeamID, teamName: fakemattermost.TeamName,
		channelID: fakemattermost.ChannelAlerts}
	first, err := e.svc.Target(ctx, 7)
	if err != nil || first.Client == nil || first.ConnectionID != c.ID || first.ConnectionPublicID != c.PublicID ||
		first.TeamID != fakemattermost.TeamID || first.TeamName != "dev" ||
		first.ChannelID != fakemattermost.ChannelAlerts {
		t.Fatalf("target = %+v, %v", first, err)
	}
	if u, r := first.Client.Me(ctx, outbound.ClassDelivery); !r.OK() || u.ID != fakemattermost.BotUserID {
		t.Errorf("the target's client = %+v, %+v", u, r)
	}
	if again, err := e.svc.Target(ctx, 7); err != nil || again.Client != first.Client {
		t.Errorf("the client is not kept: %+v, %v", again, err)
	}
	in := input("mm", e.fake.URL())
	in.Limiter.Limit = 9
	if _, err := e.svc.Update(ctx, by, c.PublicID, nil, in); err != nil {
		t.Fatal(err)
	}
	if changed, err := e.svc.Target(ctx, 7); err != nil || changed.Client == first.Client {
		t.Errorf("the client is not built again for a changed connection: %+v, %v", changed, err)
	}
	if _, err := e.svc.Target(ctx, 8); !errors.Is(err, mattermost.ErrNoTarget) {
		t.Errorf("an unknown destination = %v", err)
	}
	e.store.addTelegram()
	e.store.targets[9] = memTarget{connection: e.store.next, teamID: "t", channelID: "c"}
	if _, err := e.svc.Target(ctx, 9); !errors.Is(err, mattermost.ErrNoTarget) {
		t.Errorf("a telegram connection = %v", err)
	}
	e.store.rows[c.ID].row.Proxy = []byte("{")
	e.store.rows[c.ID].row.Version++
	if _, err := e.svc.Target(ctx, 7); err == nil || errors.Is(err, mattermost.ErrNoTarget) {
		t.Errorf("an unreadable proxy = %v", err)
	}
	e.store.fail["GetDestinationTarget"] = errors.New("down")
	if _, err := e.svc.Target(ctx, 7); err == nil || errors.Is(err, mattermost.ErrNoTarget) {
		t.Errorf("a failed read = %v", err)
	}
	delete(e.store.fail, "GetDestinationTarget")
	e.store.rows[c.ID].deleted = true
	if _, err := e.svc.Target(ctx, 7); !errors.Is(err, mattermost.ErrNoTarget) {
		t.Errorf("a deleted connection = %v", err)
	}
}

// TestCallbackConnection: the callback of button presses finds a Mattermost Connection by public_id with the client
// the adapter posts through; an unknown, deleted or Telegram Connection is mattermost.ErrNoConnection.
func TestCallbackConnection(t *testing.T) {
	e := newEnv(t)
	c := e.create(t, "mm")
	ctx := t.Context()
	e.store.targets[7] = memTarget{connection: c.ID, teamID: fakemattermost.TeamID, channelID: fakemattermost.ChannelAlerts}
	target, err := e.svc.Target(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := e.svc.Connection(ctx, c.PublicID)
	if err != nil || conn.ID != c.ID || conn.PublicID != c.PublicID || conn.Client != target.Client {
		t.Fatalf("Connection = %+v, %v; the target's client %p", conn, err, target.Client)
	}
	for _, id := range []string{"CN000000000000", "not-an-id"} {
		if _, err := e.svc.Connection(ctx, id); !errors.Is(err, mattermost.ErrNoConnection) {
			t.Errorf("Connection(%q) = %v", id, err)
		}
	}
	e.store.addTelegram()
	if _, err := e.svc.Connection(ctx, telegramID); !errors.Is(err, mattermost.ErrNoConnection) {
		t.Errorf("a telegram connection = %v", err)
	}
	e.store.rows[c.ID].row.Proxy = []byte("{")
	e.store.rows[c.ID].row.Version++
	if _, err := e.svc.Connection(ctx, c.PublicID); err == nil || errors.Is(err, mattermost.ErrNoConnection) {
		t.Errorf("an unreadable proxy = %v", err)
	}
	e.store.fail["GetConnection"] = errors.New("down")
	if _, err := e.svc.Connection(ctx, c.PublicID); err == nil || errors.Is(err, mattermost.ErrNoConnection) {
		t.Errorf("a failed read = %v", err)
	}
	delete(e.store.fail, "GetConnection")
	e.store.rows[c.ID].deleted = true
	if _, err := e.svc.Connection(ctx, c.PublicID); !errors.Is(err, mattermost.ErrNoConnection) {
		t.Errorf("a deleted connection = %v", err)
	}
}

// devRoutes are the routes of muster dev that a routed service takes, nil for none.
type devRoutes struct {
	tg telegram.Route
	mm mattermost.Route
	br bridge.Route
}

// routedService is a Service over the store, keyring and interactive path of e with the routes r, an outbound address
// policy that allows the networks allowed, and a resolver that resolves no name, so that a request that is not routed
// never leaves the machine and its host is recorded.
func routedService(t *testing.T, e *env, r devRoutes, allowed ...string) (*connections.Service, *noDNS) {
	t.Helper()
	logger := logging.New(e.log, logging.LevelInfo)
	policy, err := outbound.ParsePolicy("standard", allowed, nil)
	if err != nil {
		t.Fatal(err)
	}
	dns := &noDNS{}
	clocks := clock.Clocks{Business: e.business, Real: &ticking{at: t0, step: 7 * time.Millisecond}}
	return connections.New(connections.Config{OrgID: 1, Store: e.store, Keyring: e.keys,
		Audit: audit.NewWriter(logger, clocks.Business), Clocks: clocks,
		Network: mattermost.Network{Policy: outbound.StaticPolicy(policy), Log: logger, Real: clock.Real{},
			Resolver: dns},
		Interactive: e.path, IngestURL: &url.URL{Scheme: "http", Host: "localhost:8081", Path: "/"}, Log: logger,
		TelegramRoute: r.tg, MattermostRoute: r.mm, BridgeRoute: r.br}), dns
}

// TestMattermostDevRoute is the Mattermost route of muster dev (C-21.FR-10): a Connection on https://chat.example.org
// whose token the route publishes reaches the fake server through the client that its check and delivery share;
// another token goes to the address the Connection names, as does every token without the route; and a routed request
// still passes the outbound address policy, which blocks it without the loopback network.
func TestMattermostDevRoute(t *testing.T) {
	e := newEnv(t)
	const server = "https://chat.example.org"
	routed, err := e.svc.Create(t.Context(), by, input("chat", server))
	if err != nil {
		t.Fatal(err)
	}
	in := input("chat-other", server)
	in.BotToken = keyring.Replace(otherToken)
	other, err := e.svc.Create(t.Context(), by, in)
	if err != nil {
		t.Fatal(err)
	}
	route := devRoutes{mm: func(serverURL string, token logging.Secret) string {
		if serverURL == server && token == botToken {
			return e.fake.URL()
		}
		return ""
	}}
	svc, dns := routedService(t, e, route, "127.0.0.0/8")
	res, err := svc.Check(t.Context(), routed.PublicID, nil)
	if err != nil || !res.OK || res.BotName != fakemattermost.BotUsername {
		t.Fatalf("routed check = %+v, %v", res, err)
	}
	if hosts := dns.take(); len(hosts) != 0 {
		t.Fatalf("a routed check resolved %v", hosts)
	}
	n := len(e.fake.Requests())
	if n == 0 {
		t.Fatal("the fake got no request")
	}

	res, err = svc.Check(t.Context(), other.PublicID, nil)
	if err != nil || res.OK || res.Steps[0].Code != delivery.CodeDNSFailed {
		t.Fatalf("unrouted check = %+v, %v", res, err)
	}
	if hosts := dns.take(); !slices.Equal(hosts, []string{"chat.example.org"}) {
		t.Fatalf("the unrouted check resolved %v", hosts)
	}
	unrouted, dns := routedService(t, e, devRoutes{}, "127.0.0.0/8")
	if res, err := unrouted.Check(t.Context(), routed.PublicID, nil); err != nil || res.OK {
		t.Fatalf("check outside muster dev = %+v, %v", res, err)
	}
	if hosts := dns.take(); !slices.Equal(hosts, []string{"chat.example.org"}) {
		t.Fatalf("the check outside muster dev resolved %v", hosts)
	}
	if got := len(e.fake.Requests()); got != n {
		t.Fatalf("unrouted requests reached the fake: %d, want %d", got, n)
	}

	blocked, _ := routedService(t, e, route)
	res, err = blocked.Check(t.Context(), routed.PublicID, nil)
	if err != nil || res.OK || res.Steps[0].Code != delivery.CodeBlocked {
		t.Fatalf("routed check without loopback = %+v, %v", res, err)
	}
	if got := len(e.fake.Requests()); got != n {
		t.Fatalf("a blocked request reached the fake: %d, want %d", got, n)
	}
}

func TestMessageTestBindingRedaction(t *testing.T) {
	b := connections.TestBinding{PublicID: "CNAAAAAAAAAAA1", Type: connections.TypeBridge, Bot: logging.Secret(botToken)}
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("Bot")) || bytes.Contains(data, []byte(botToken)) ||
		strings.Contains(fmt.Sprintf("%+v %#v", b, b), botToken) {
		t.Fatal("a private bot binding was exposed")
	}
}
