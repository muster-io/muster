// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package routing

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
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
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/managedby"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/routing/dbgen"
	teamsdb "github.com/muster-io/muster/internal/teams/dbgen"
	"github.com/muster-io/muster/internal/templates"
)

const orgID = 7

var t0 = time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)

var by = Requester{Actor: audit.User(1, "SRAAAAAAAAAAAA"), Transport: audit.TransportUI}

var errUnique = &pgconn.PgError{Code: "23505", ConstraintName: "routes_name_key"}

var errBoom = errors.New("boom")

type routeRow struct {
	dbgen.ListRoutesRow
	deleted bool
}

// fakeStore is the database of the package in memory: the Routes, their Matchers, the version of the list and the
// Alerts that routing reads and writes. InTx rolls back what a failed transaction changed.
type fakeStore struct {
	mu       sync.Mutex
	rows     []*routeRow
	matchers map[int64][]dbgen.ListRouteMatchersRow
	order    int64
	audit    []auditdb.InsertAuditEntryParams
	hints    []db.Hint
	fail     map[string]error
	nextID   int64
	calls    map[string]int

	// The Organization's Severity level settings, the labels of the Alerts by id and what routing recorded.
	severityLabel string
	mapping       []byte
	alerts        map[int64][]byte
	routed        map[int64]dbgen.SetAlertRoutesParams

	// The Integrations with a Heartbeat, every Integration, every Schedule, every Notification gateway, and the Route
	// suggestions each User dismissed.
	heartbeats   []dbgen.ListHeartbeatIntegrationsRow
	integrations []dbgen.ListAlertingIntegrationsRow
	schedules    []dbgen.ListAlertingSchedulesRow
	gateways     []dbgen.ListAlertingGatewaysRow
	dismissals   map[int64][]string

	// open are the open Alert Groups of each Route by id, and updates the open_group_updates rows inserted, with the
	// channels notified.
	open     map[int64]int64
	updates  []dbgen.InsertOpenGroupUpdateParams
	notified []string

	// suggestions are the label suggestions of each Route by id, and suggested the reads of them.
	suggestions map[int64][]dbgen.ListRouteLabelSuggestionsRow
	suggested   []dbgen.ListRouteLabelSuggestionsParams

	// dests are the Destinations by public_id, deleted the deleted ones, and links the Destinations of each Route with
	// when they were added.
	dests   map[string]int64
	deleted map[string]bool
	links   map[int64][]link

	// membershipLocks are the Routes whose membership lock was taken, in order; teamDests are the Destinations of each
	// Team by id, and teamLocks the Teams whose membership lock was taken, in order.
	membershipLocks []int64
	teamDests       map[int64][]int64
	teamLocks       []int64

	// teams are the Teams that are not deleted by public_id, and userTeams the public_ids of the Teams of each User.
	teams     map[string]dbgen.LockOwningTeamRow
	userTeams map[int64][]string

	// chains are the Escalation chains by public_id, and routeChains the chains each Route names (chains_test.go).
	chains      map[string]fakeChain
	routeChains map[int64][]routeChain
	// failHint is a type of live hint that Notify refuses.
	failHint string

	// The classification by Teams (evaluate_test.go): the Team label and teams_version, the Teams and Team matchers it
	// reads, and the Teams and the unknown value that routing recorded on each Alert.
	teamLabel     string
	teamsVersion  int64
	classTeams    []teamsdb.ListClassifiedTeamsRow
	classMatchers []teamsdb.ListClassifiedMatchersRow
	alertTeams    map[int64][]string
	unknown       map[int64]string

	// The reads of the preview "Where alerts go": the Teams with their names, the Destination entries of the Teams
	// and the Destinations with their names.
	previewTeams []dbgen.ListPreviewTeamsRow
	teamEntries  []dbgen.ListPreviewTeamEntriesRow
	previewDests []dbgen.ListPreviewDestinationsRow
}

// link is a row of route_destinations; an empty condition is any.
type link struct {
	dest      int64
	added     time.Time
	condition string
}

func newStore() *fakeStore {
	return &fakeStore{matchers: map[int64][]dbgen.ListRouteMatchersRow{}, order: 1, fail: map[string]error{},
		calls: map[string]int{}, severityLabel: "severity",
		mapping: []byte(`[{"value":"critical","level":"critical"},{"value":"warning","level":"warning"},` +
			`{"value":"info","level":"info"},{"value":"none","level":"info"}]`),
		alerts: map[int64][]byte{}, routed: map[int64]dbgen.SetAlertRoutesParams{}, dismissals: map[int64][]string{},
		open: map[int64]int64{}, dests: map[string]int64{}, deleted: map[string]bool{}, links: map[int64][]link{},
		teams: map[string]dbgen.LockOwningTeamRow{}, userTeams: map[int64][]string{}, teamLabel: "team",
		alertTeams: map[int64][]string{}, unknown: map[int64]string{}}
}

func (s *fakeStore) call(name string) error {
	s.calls[name]++
	return s.fail[name]
}

func (s *fakeStore) find(publicID string) *routeRow {
	for _, r := range s.rows {
		if r.PublicID == publicID && !r.deleted {
			return r
		}
	}
	return nil
}

func (s *fakeStore) live() []*routeRow {
	var out []*routeRow
	for _, r := range s.rows {
		if !r.deleted {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b *routeRow) int {
		if a.IsDefault != b.IsDefault {
			if a.IsDefault {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(a.Position, b.Position), cmp.Compare(a.ID, b.ID))
	})
	return out
}

func (s *fakeStore) nameTaken(name string, except int64) bool {
	return slices.ContainsFunc(s.rows, func(r *routeRow) bool { return !r.deleted && r.Name == name && r.ID != except })
}

func (s *fakeStore) ListRoutes(_ context.Context, org int64) ([]dbgen.ListRoutesRow, error) {
	if err := s.call("ListRoutes"); err != nil || org != orgID {
		return nil, err
	}
	var out []dbgen.ListRoutesRow
	for _, r := range s.live() {
		out = append(out, s.withLabels(r.ListRoutesRow))
	}
	return out, nil
}

// withLabels is the row r with the Organization's severity and Team labels, as the reads of the Routes join them.
func (s *fakeStore) withLabels(r dbgen.ListRoutesRow) dbgen.ListRoutesRow {
	r.SeverityLabel, r.TeamLabel = s.severityLabel, s.teamLabel
	return r
}

func (s *fakeStore) GetRoute(_ context.Context, arg dbgen.GetRouteParams) (dbgen.GetRouteRow, error) {
	if err := s.call("GetRoute"); err != nil {
		return dbgen.GetRouteRow{}, err
	}
	for i, r := range s.live() {
		if r.PublicID == arg.PublicID && arg.OrgID == orgID {
			return getRowOf(s.withLabels(r.ListRoutesRow), int64(i)), nil
		}
	}
	return dbgen.GetRouteRow{}, pgx.ErrNoRows
}

func (s *fakeStore) LockRoute(_ context.Context, arg dbgen.LockRouteParams) (int64, error) {
	if err := s.call("LockRoute"); err != nil {
		return 0, err
	}
	if r := s.find(arg.PublicID); r != nil && arg.OrgID == orgID {
		return r.ID, nil
	}
	return 0, pgx.ErrNoRows
}

func (s *fakeStore) ListRouteMatchers(_ context.Context, arg dbgen.ListRouteMatchersParams) (
	[]dbgen.ListRouteMatchersRow, error) {
	if err := s.call("ListRouteMatchers"); err != nil {
		return nil, err
	}
	var out []dbgen.ListRouteMatchersRow
	for _, id := range slices.Sorted(slices.Values(arg.RouteIds)) {
		out = append(out, s.matchers[id]...)
	}
	return out, nil
}

func (s *fakeStore) BumpRouteOrder(_ context.Context, arg dbgen.BumpRouteOrderParams) (int64, error) {
	if err := s.call("BumpRouteOrder"); err != nil {
		return 0, err
	}
	if arg.Expected.Valid && arg.Expected.Int64 != s.order {
		return 0, pgx.ErrNoRows
	}
	s.order++
	return s.order, nil
}

func (s *fakeStore) GetRouteOrderVersion(context.Context, int64) (int64, error) {
	if err := s.call("GetRouteOrderVersion"); err != nil {
		return 0, err
	}
	return s.order, nil
}

func (s *fakeStore) InsertRoute(_ context.Context, arg dbgen.InsertRouteParams) (int64, error) {
	if err := s.call("InsertRoute"); err != nil {
		return 0, err
	}
	if s.nameTaken(arg.Name, 0) {
		return 0, errUnique
	}
	var positions []int64
	for _, r := range s.live() {
		if !r.IsDefault {
			positions = append(positions, r.Position)
		}
	}
	position := int64(0)
	switch {
	case len(positions) == 0:
	case arg.First:
		position = slices.Min(positions) - 1
	default:
		position = slices.Max(positions) + 1
	}
	s.nextID++
	s.rows = append(s.rows, &routeRow{ListRoutesRow: dbgen.ListRoutesRow{
		ID: s.nextID, PublicID: arg.PublicID, Name: arg.Name, Description: arg.Description, Position: position,
		MinimumSeverity: arg.MinimumSeverity, GroupKey: arg.GroupKey, ReopenWindowSeconds: arg.ReopenWindowSeconds,
		GracePeriodSeconds: arg.GracePeriodSeconds, UrgentRiseRemovesAck: arg.UrgentRiseRemovesAck,
		SnoozeDurationsSeconds: arg.SnoozeDurationsSeconds, ThreadBatchingWindowSeconds: arg.ThreadBatchingWindowSeconds,
		StormThreshold: arg.StormThreshold, Language: arg.Language, TemplateRootMessage: arg.TemplateRootMessage,
		TemplateLine: arg.TemplateLine, TemplateAckTimeoutNotice: arg.TemplateAckTimeoutNotice,
		AckTimeoutEnabled: arg.AckTimeoutEnabled, AckTimeoutFirstIntervalSeconds: arg.AckTimeoutFirstIntervalSeconds,
		RemindersEnabled: arg.RemindersEnabled, RemindersFirstIntervalSeconds: arg.RemindersFirstIntervalSeconds,
		RemindersCapSeconds: arg.RemindersCapSeconds, AutoUnacknowledge: arg.AutoUnacknowledge, CreatedAt: arg.Now,
		Version: 1, MessageLabels: arg.MessageLabels, DeliverToTeams: arg.DeliverToTeams,
		RunTeamChains: arg.RunTeamChains, ManagedBy: arg.ManagedBy, LoudEvents: arg.LoudEvents,
		NewAlertsRemoveAck: arg.NewAlertsRemoveAck, MessageLayout: arg.MessageLayout,
	}})
	s.own(&s.rows[len(s.rows)-1].ListRoutesRow, arg.OwningTeamID)
	return s.nextID, nil
}

// own sets the owning Team of the row r to the Team id, none when it is not valid.
func (s *fakeStore) own(r *dbgen.ListRoutesRow, id pgtype.Int8) {
	r.OwningTeamID, r.OwningTeamPublicID, r.OwningTeamName, r.OwningTeamSlug = id, pgtype.Text{}, pgtype.Text{},
		pgtype.Text{}
	for _, t := range s.teams {
		if id.Valid && t.ID == id.Int64 {
			r.OwningTeamPublicID = pgtype.Text{String: t.PublicID, Valid: true}
			r.OwningTeamName = pgtype.Text{String: t.Name, Valid: true}
			r.OwningTeamSlug = pgtype.Text{String: t.Slug, Valid: true}
		}
	}
}

func (s *fakeStore) LockOwningTeam(_ context.Context, arg dbgen.LockOwningTeamParams) (dbgen.LockOwningTeamRow,
	error) {
	if err := s.call("LockOwningTeam"); err != nil {
		return dbgen.LockOwningTeamRow{}, err
	}
	if t, ok := s.teams[arg.PublicID]; ok && arg.OrgID == orgID {
		return t, nil
	}
	return dbgen.LockOwningTeamRow{}, pgx.ErrNoRows
}

func (s *fakeStore) ListUserTeams(_ context.Context, arg dbgen.ListUserTeamsParams) ([]string, error) {
	if err := s.call("ListUserTeams"); err != nil || arg.OrgID != orgID {
		return nil, err
	}
	return s.userTeams[arg.UserID], nil
}

func (s *fakeStore) EnsureDefaultRoute(_ context.Context, arg dbgen.EnsureDefaultRouteParams) (string, error) {
	if err := s.call("EnsureDefaultRoute"); err != nil {
		return "", err
	}
	if slices.ContainsFunc(s.rows, func(r *routeRow) bool { return r.IsDefault }) {
		return "", pgx.ErrNoRows
	}
	if s.nameTaken(arg.Name, 0) {
		return "", errUnique
	}
	s.nextID++
	s.rows = append(s.rows, &routeRow{ListRoutesRow: dbgen.ListRoutesRow{
		ID: s.nextID, PublicID: arg.PublicID, Name: arg.Name, Description: arg.Description, IsDefault: true,
		MinimumSeverity: arg.MinimumSeverity, GroupKey: arg.GroupKey, ReopenWindowSeconds: arg.ReopenWindowSeconds,
		GracePeriodSeconds: arg.GracePeriodSeconds, UrgentRiseRemovesAck: arg.UrgentRiseRemovesAck,
		SnoozeDurationsSeconds: arg.SnoozeDurationsSeconds, ThreadBatchingWindowSeconds: arg.ThreadBatchingWindowSeconds,
		StormThreshold: arg.StormThreshold, Language: arg.Language, AckTimeoutEnabled: arg.AckTimeoutEnabled,
		AckTimeoutFirstIntervalSeconds: arg.AckTimeoutFirstIntervalSeconds, RemindersEnabled: arg.RemindersEnabled,
		RemindersFirstIntervalSeconds: arg.RemindersFirstIntervalSeconds, RemindersCapSeconds: arg.RemindersCapSeconds,
		AutoUnacknowledge: arg.AutoUnacknowledge, CreatedAt: arg.Now, Version: 1, RunTeamChains: true,
		LoudEvents: arg.LoudEvents, NewAlertsRemoveAck: arg.NewAlertsRemoveAck,
	}})
	return arg.PublicID, nil
}

func (s *fakeStore) UpdateRoute(_ context.Context, arg dbgen.UpdateRouteParams) error {
	if err := s.call("UpdateRoute"); err != nil {
		return err
	}
	if s.nameTaken(arg.Name, arg.ID) {
		return errUnique
	}
	for _, r := range s.rows {
		if r.ID == arg.ID && arg.OrgID == orgID {
			r.Name, r.Description, r.GroupKey = arg.Name, arg.Description, arg.GroupKey
			r.MinimumSeverity = arg.MinimumSeverity
			r.ReopenWindowSeconds, r.GracePeriodSeconds = arg.ReopenWindowSeconds, arg.GracePeriodSeconds
			r.UrgentRiseRemovesAck, r.SnoozeDurationsSeconds = arg.UrgentRiseRemovesAck, arg.SnoozeDurationsSeconds
			r.ThreadBatchingWindowSeconds, r.StormThreshold = arg.ThreadBatchingWindowSeconds, arg.StormThreshold
			r.Language, r.TemplateRootMessage, r.TemplateLine = arg.Language, arg.TemplateRootMessage, arg.TemplateLine
			r.TemplateAckTimeoutNotice, r.AckTimeoutEnabled = arg.TemplateAckTimeoutNotice, arg.AckTimeoutEnabled
			r.AckTimeoutFirstIntervalSeconds, r.RemindersEnabled = arg.AckTimeoutFirstIntervalSeconds, arg.RemindersEnabled
			r.RemindersFirstIntervalSeconds, r.RemindersCapSeconds = arg.RemindersFirstIntervalSeconds,
				arg.RemindersCapSeconds
			r.AutoUnacknowledge, r.MessageLabels = arg.AutoUnacknowledge, arg.MessageLabels
			r.DeliverToTeams, r.RunTeamChains = arg.DeliverToTeams, arg.RunTeamChains
			r.ManagedBy, r.LoudEvents, r.NewAlertsRemoveAck = arg.ManagedBy, arg.LoudEvents, arg.NewAlertsRemoveAck
			r.MessageLayout = arg.MessageLayout
			s.own(&r.ListRoutesRow, arg.OwningTeamID)
			r.Version++
		}
	}
	return nil
}

func (s *fakeStore) DeleteRouteMatchers(_ context.Context, arg dbgen.DeleteRouteMatchersParams) error {
	if err := s.call("DeleteRouteMatchers"); err != nil {
		return err
	}
	delete(s.matchers, arg.RouteID)
	return nil
}

func (s *fakeStore) InsertRouteMatcher(_ context.Context, arg dbgen.InsertRouteMatcherParams) error {
	if err := s.call("InsertRouteMatcher"); err != nil {
		return err
	}
	s.matchers[arg.RouteID] = append(s.matchers[arg.RouteID], dbgen.ListRouteMatchersRow{RouteID: arg.RouteID,
		Label: arg.Label, Op: arg.Op, Value: arg.Value})
	return nil
}

func (s *fakeStore) DeleteRoute(_ context.Context, arg dbgen.DeleteRouteParams) error {
	if err := s.call("DeleteRoute"); err != nil {
		return err
	}
	for _, r := range s.rows {
		if r.ID == arg.ID && !r.IsDefault {
			r.deleted = true
			r.Version++
		}
	}
	return nil
}

func (s *fakeStore) CountOpenAlertGroups(_ context.Context, arg dbgen.CountOpenAlertGroupsParams) (int64, error) {
	if err := s.call("CountOpenAlertGroups"); err != nil {
		return 0, err
	}
	return s.open[arg.RouteID], nil
}

func (s *fakeStore) HasOpenAlertGroups(_ context.Context, arg dbgen.HasOpenAlertGroupsParams) (bool, error) {
	if err := s.call("HasOpenAlertGroups"); err != nil {
		return false, err
	}
	return arg.OrgID == orgID && s.open[arg.RouteID] > 0, nil
}

func (s *fakeStore) InsertOpenGroupUpdate(_ context.Context, arg dbgen.InsertOpenGroupUpdateParams) error {
	if err := s.call("InsertOpenGroupUpdate"); err != nil {
		return err
	}
	s.updates = append(s.updates, arg)
	return nil
}

func (s *fakeStore) ListRouteLabelSuggestions(_ context.Context, arg dbgen.ListRouteLabelSuggestionsParams) (
	[]dbgen.ListRouteLabelSuggestionsRow, error) {
	if err := s.call("ListRouteLabelSuggestions"); err != nil || arg.OrgID != orgID {
		return nil, err
	}
	s.suggested = append(s.suggested, arg)
	return s.suggestions[arg.RouteID], nil
}

func (s *fakeStore) NotifyOpenGroupUpdates(_ context.Context, channel string) error {
	if err := s.call("NotifyOpenGroupUpdates"); err != nil {
		return err
	}
	s.notified = append(s.notified, channel)
	return nil
}

func (s *fakeStore) ListOpenAlertGroupCounts(context.Context, int64) ([]dbgen.ListOpenAlertGroupCountsRow, error) {
	if err := s.call("ListOpenAlertGroupCounts"); err != nil {
		return nil, err
	}
	var out []dbgen.ListOpenAlertGroupCountsRow
	for id, n := range s.open {
		out = append(out, dbgen.ListOpenAlertGroupCountsRow{RouteID: id, Count: n})
	}
	return out, nil
}

func (s *fakeStore) SetRoutePositions(_ context.Context, arg dbgen.SetRoutePositionsParams) error {
	if err := s.call("SetRoutePositions"); err != nil {
		return err
	}
	for i, id := range arg.Ids {
		for _, r := range s.rows {
			if r.ID == id {
				r.Position = arg.Positions[i]
			}
		}
	}
	return nil
}

func (s *fakeStore) ListRouteInfo(context.Context, int64) ([]dbgen.ListRouteInfoRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.call("ListRouteInfo"); err != nil {
		return nil, err
	}
	var out []dbgen.ListRouteInfoRow
	for _, r := range s.live() {
		out = append(out, dbgen.ListRouteInfoRow{PublicID: r.PublicID, Name: r.Name})
	}
	return out, nil
}

func (s *fakeStore) InsertAuditEntry(_ context.Context, arg auditdb.InsertAuditEntryParams) error {
	if err := s.call("InsertAuditEntry"); err != nil {
		return err
	}
	s.audit = append(s.audit, arg)
	return nil
}

func (s *fakeStore) Notify(_ context.Context, h db.Hint) error {
	if err := s.call("Notify"); err != nil {
		return err
	}
	if h.Type == s.failHint && h.Type != "" {
		return errBoom
	}
	s.hints = append(s.hints, h)
	return nil
}

// InTx runs f and undoes what it changed when it fails, as a rolled back transaction would.
func (s *fakeStore) InTx(_ context.Context, f func(Queries) error) error {
	rows := make([]*routeRow, len(s.rows))
	for i, r := range s.rows {
		c := *r
		rows[i] = &c
	}
	ms, order, audits, hints, next := maps.Clone(s.matchers), s.order, len(s.audit), len(s.hints), s.nextID
	links, updates, notified := maps.Clone(s.links), len(s.updates), len(s.notified)
	routeChains := maps.Clone(s.routeChains)
	if err := f(s); err != nil {
		s.rows, s.matchers, s.order, s.audit, s.hints, s.nextID = rows, ms, order, s.audit[:audits], s.hints[:hints], next
		s.links, s.updates, s.notified, s.routeChains = links, s.updates[:updates], s.notified[:notified], routeChains
		return err
	}
	return nil
}

func (s *fakeStore) ResolveDestinations(_ context.Context, arg dbgen.ResolveDestinationsParams) (
	[]dbgen.ResolveDestinationsRow, error) {
	if err := s.call("ResolveDestinations"); err != nil {
		return nil, err
	}
	var out []dbgen.ResolveDestinationsRow
	for _, id := range arg.PublicIds {
		if internal, ok := s.dests[id]; ok && !s.deleted[id] && arg.OrgID == orgID {
			out = append(out, dbgen.ResolveDestinationsRow{ID: internal, PublicID: id})
		}
	}
	return out, nil
}

func (s *fakeStore) publicOf(id int64) string {
	for p, internal := range s.dests {
		if internal == id {
			return p
		}
	}
	return ""
}

func (s *fakeStore) ListRouteDestinationIDs(_ context.Context, arg dbgen.ListRouteDestinationIDsParams) (
	[]dbgen.ListRouteDestinationIDsRow, error) {
	if err := s.call("ListRouteDestinationIDs"); err != nil {
		return nil, err
	}
	var out []dbgen.ListRouteDestinationIDsRow
	for _, route := range slices.Sorted(slices.Values(arg.RouteIds)) {
		var rows []dbgen.ListRouteDestinationIDsRow
		for _, l := range s.links[route] {
			if p := s.publicOf(l.dest); !s.deleted[p] {
				rows = append(rows, dbgen.ListRouteDestinationIDsRow{RouteID: route, DestinationID: l.dest, PublicID: p,
					SeverityCondition: cmp.Or(l.condition, "any")})
			}
		}
		slices.SortFunc(rows, func(a, b dbgen.ListRouteDestinationIDsRow) int { return cmp.Compare(a.PublicID, b.PublicID) })
		out = append(out, rows...)
	}
	return out, nil
}

func (s *fakeStore) InsertRouteDestinations(_ context.Context, arg dbgen.InsertRouteDestinationsParams) error {
	if err := s.call("InsertRouteDestinations"); err != nil {
		return err
	}
	links := slices.Clone(s.links[arg.RouteID])
	for i, d := range arg.DestinationIds {
		links = append(links, link{dest: d, added: arg.Now, condition: arg.Conditions[i]})
	}
	s.links[arg.RouteID] = links
	return nil
}

func (s *fakeStore) SetRouteDestinationConditions(_ context.Context,
	arg dbgen.SetRouteDestinationConditionsParams) error {
	if err := s.call("SetRouteDestinationConditions"); err != nil || arg.OrgID != orgID {
		return err
	}
	links := slices.Clone(s.links[arg.RouteID])
	for i, d := range arg.DestinationIds {
		for j := range links {
			if links[j].dest == d {
				links[j].condition = arg.Conditions[i]
			}
		}
	}
	s.links[arg.RouteID] = links
	return nil
}

func (s *fakeStore) DeleteRouteDestinations(_ context.Context, arg dbgen.DeleteRouteDestinationsParams) error {
	if err := s.call("DeleteRouteDestinations"); err != nil {
		return err
	}
	s.links[arg.RouteID] = slices.DeleteFunc(slices.Clone(s.links[arg.RouteID]), func(l link) bool {
		return slices.Contains(arg.DestinationIds, l.dest)
	})
	return nil
}

func (s *fakeStore) DB() dbgen.DBTX { return nil }

func (s *fakeStore) On(dbgen.DBTX) Queries { return s }

func (s *fakeStore) DropDeletedRouteDestinations(_ context.Context, arg dbgen.DropDeletedRouteDestinationsParams) error {
	if err := s.call("DropDeletedRouteDestinations"); err != nil {
		return err
	}
	s.links[arg.RouteID] = slices.DeleteFunc(slices.Clone(s.links[arg.RouteID]), func(l link) bool {
		for id, internal := range s.dests {
			if internal == l.dest && s.deleted[id] {
				return true
			}
		}
		return false
	})
	return nil
}

func (s *fakeStore) LockRouteMembership(_ context.Context, arg dbgen.LockRouteMembershipParams) error {
	if err := s.call("LockRouteMembership"); err != nil {
		return err
	}
	if arg.LockClass != db.RouteMembershipLockClass {
		return errors.New("not the membership lock")
	}
	s.membershipLocks = append(s.membershipLocks, arg.RouteID)
	return nil
}

func (s *fakeStore) ListTeamsOfDestination(_ context.Context, arg dbgen.ListTeamsOfDestinationParams) ([]int64,
	error) {
	if err := s.call("ListTeamsOfDestination"); err != nil {
		return nil, err
	}
	var out []int64
	for team, dests := range s.teamDests {
		if slices.Contains(dests, arg.DestinationID) {
			out = append(out, team)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (s *fakeStore) LockTeamMembership(_ context.Context, arg dbgen.LockTeamMembershipParams) error {
	if err := s.call("LockTeamMembership"); err != nil {
		return err
	}
	if arg.LockClass != db.TeamMembershipLockClass {
		return errors.New("not the team membership lock")
	}
	s.teamLocks = append(s.teamLocks, arg.TeamID)
	return nil
}

func (s *fakeStore) DeleteDestinationTeams(_ context.Context, arg dbgen.DeleteDestinationTeamsParams) error {
	if err := s.call("DeleteDestinationTeams"); err != nil {
		return err
	}
	for team, dests := range s.teamDests {
		s.teamDests[team] = slices.DeleteFunc(dests, func(d int64) bool { return d == arg.DestinationID })
	}
	return nil
}

func (s *fakeStore) BumpRoutesOfDestination(_ context.Context, arg dbgen.BumpRoutesOfDestinationParams) (
	[]dbgen.BumpRoutesOfDestinationRow, error) {
	if err := s.call("BumpRoutesOfDestination"); err != nil {
		return nil, err
	}
	var out []dbgen.BumpRoutesOfDestinationRow
	for _, r := range s.rows {
		if !r.deleted && slices.ContainsFunc(s.links[r.ID], func(l link) bool { return l.dest == arg.DestinationID }) {
			r.Version++
			out = append(out, dbgen.BumpRoutesOfDestinationRow{ID: r.ID, PublicID: r.PublicID})
		}
	}
	// The order of RETURNING is not guaranteed; the caller sorts.
	slices.Reverse(out)
	return out, nil
}

// getRowOf is a row of ListRoutes with its place in evaluation order, as GetRoute reads it.
func getRowOf(r dbgen.ListRoutesRow, place int64) dbgen.GetRouteRow {
	return dbgen.GetRouteRow{ID: r.ID, PublicID: r.PublicID, Name: r.Name, Description: r.Description,
		Position: r.Position, IsDefault: r.IsDefault, MinimumSeverity: r.MinimumSeverity,
		GroupKey:            r.GroupKey,
		ReopenWindowSeconds: r.ReopenWindowSeconds, GracePeriodSeconds: r.GracePeriodSeconds,
		UrgentRiseRemovesAck: r.UrgentRiseRemovesAck, SnoozeDurationsSeconds: r.SnoozeDurationsSeconds,
		ThreadBatchingWindowSeconds: r.ThreadBatchingWindowSeconds, StormThreshold: r.StormThreshold,
		Language: r.Language, TemplateRootMessage: r.TemplateRootMessage, TemplateLine: r.TemplateLine,
		TemplateAckTimeoutNotice: r.TemplateAckTimeoutNotice, AckTimeoutEnabled: r.AckTimeoutEnabled,
		AckTimeoutFirstIntervalSeconds: r.AckTimeoutFirstIntervalSeconds, RemindersEnabled: r.RemindersEnabled,
		RemindersFirstIntervalSeconds: r.RemindersFirstIntervalSeconds, RemindersCapSeconds: r.RemindersCapSeconds,
		AutoUnacknowledge: r.AutoUnacknowledge, CreatedAt: r.CreatedAt, Version: r.Version, Place: place,
		TemplateErrorSince: r.TemplateErrorSince, TemplateError: r.TemplateError,
		StormSince: r.StormSince, StormAlertGroupCount: r.StormAlertGroupCount, OwningTeamID: r.OwningTeamID,
		OwningTeamPublicID: r.OwningTeamPublicID, OwningTeamName: r.OwningTeamName, OwningTeamSlug: r.OwningTeamSlug,
		OwningTeamDeleted: r.OwningTeamDeleted, MessageLabels: r.MessageLabels, SeverityLabel: r.SeverityLabel,
		TeamLabel: r.TeamLabel, DeliverToTeams: r.DeliverToTeams, RunTeamChains: r.RunTeamChains,
		ManagedBy: r.ManagedBy, LoudEvents: r.LoudEvents, NewAlertsRemoveAck: r.NewAlertsRemoveAck,
		MessageLayout: r.MessageLayout}
}

func newService(t *testing.T) (*Service, *fakeStore, *clock.Manual) {
	t.Helper()
	store := newStore()
	c := clock.NewManual(t0)
	if err := EnsureDefault(t.Context(), store, orgID, t0); err != nil {
		t.Fatal(err)
	}
	logger := logging.New(nilWriter{}, logging.LevelInfo)
	return New(Config{OrgID: orgID, Store: store, Audit: audit.NewWriter(logger, c), Business: c, Real: c,
		Log: logger}), store, c
}

type nilWriter struct{}

func (nilWriter) Write(p []byte) (int, error) { return len(p), nil }

// input is a Route named name with the Matchers, the Paging profile's Group key and policy.
func input(name string, ms ...Matcher) Input {
	p := paging()
	return Input{Name: name, Matchers: ms, GroupKey: p.GroupKey, Policy: p.Policy}
}

func ptr[T any](v T) *T { return &v }

// infoSeries is the muster_route_info series of the Route id, as /metrics shows it.
func infoSeries(t *testing.T, id string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	metrics.Handler(nil).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	var out []string
	for line := range strings.Lines(rec.Body.String()) {
		if strings.HasPrefix(line, `muster_route_info{route="`+id+`"`) {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return strings.Join(out, "\n")
}

func fieldError(t *testing.T, err error) *FieldError {
	t.Helper()
	f, ok := errors.AsType[*FieldError](err)
	if !ok {
		t.Fatalf("err = %v, want a FieldError", err)
	}
	return f
}

func names(list List) string {
	var out []string
	for _, r := range list.Routes {
		out = append(out, r.Name)
	}
	return strings.Join(out, ",")
}

// TestEnsureDefault is C-08.FR-3: the start-up step creates "Default" once, without Matchers and with the Paging
// profile; it changes nothing when the Default route exists, and a Route that has its name stops the start.
func TestEnsureDefault(t *testing.T) {
	svc, store, _ := newService(t)
	if err := EnsureDefault(t.Context(), store, orgID, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	list, err := svc.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Routes) != 1 {
		t.Fatalf("routes %+v", list.Routes)
	}
	d := list.Routes[0]
	pg := paging()
	if d.Name != DefaultName || !d.IsDefault || len(d.Matchers) != 0 || d.Position != 0 || d.Urgent ||
		!slices.Equal(d.GroupKey, pg.GroupKey) || !d.CreatedAt.Equal(t0) || d.Version != 1 ||
		d.Policy.Language != LanguageEnglish || !slices.Equal(d.Policy.SnoozeDurationsSeconds, pg.Policy.SnoozeDurationsSeconds) ||
		d.Policy.AckTimeout != pg.Policy.AckTimeout || d.Policy.Reminders != pg.Policy.Reminders ||
		d.Policy.Templates != (Templates{}) {
		t.Errorf("default %+v", d)
	}

	taken := newStore()
	taken.rows = append(taken.rows, &routeRow{ListRoutesRow: dbgen.ListRoutesRow{ID: 1, Name: DefaultName}})
	if err := EnsureDefault(t.Context(), taken, orgID, t0); !errors.Is(err, ErrNameTaken) {
		t.Errorf("name taken = %v", err)
	}
	broken := newStore()
	broken.fail["EnsureDefaultRoute"] = errBoom
	if err := EnsureDefault(t.Context(), broken, orgID, t0); !errors.Is(err, errBoom) {
		t.Errorf("failed = %v", err)
	}
}

// TestCreate is C-08.FR-1 and FR-4: a Route is stored with its name, description, Matchers, Minimum severity, Group
// key and every policy field, before the Default route; routes.urgent is written as the Minimum severity critical, and
// the urgent mark of the input, as a 0.1 client sends it, sets the Minimum severity critical only without an explicit
// one (C-26.FR-10); the list ETag moves, the Audit log has the creation with its
// values, the live hint names it and muster_route_info exports it.
func TestCreate(t *testing.T) {
	svc, store, _ := newService(t)
	in := input("payments", Matcher{Label: "team", Op: "=", Value: "payments"},
		Matcher{Label: "pod", Op: "=~", Value: "api-.*"})
	in.Description, in.MinimumSeverity = ptr("Payments on call"), ptr(MinimumCritical)
	in.Policy = informational().Policy
	created, err := svc.Create(t.Context(), by, in)
	if err != nil {
		t.Fatal(err)
	}
	if store.rows[len(store.rows)-1].MinimumSeverity != MinimumCritical {
		t.Errorf("stored %+v", store.rows[len(store.rows)-1])
	}
	if created.Name != "payments" || created.Description != "Payments on call" || !created.Urgent ||
		created.MinimumSeverity != MinimumCritical ||
		created.IsDefault || created.Position != 0 || created.Version != 1 || len(created.Matchers) != 2 ||
		created.Matchers[1] != (Matcher{Label: "pod", Op: "=~", Value: "api-.*"}) ||
		!slices.Equal(created.Policy.SnoozeDurationsSeconds, []int64{day, 3 * day, 7 * day}) ||
		created.Policy.AckTimeout.Enabled || created.Policy.Reminders.Enabled || !strings.HasPrefix(created.PublicID, "RT") {
		t.Errorf("created %+v", created)
	}
	list, err := svc.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if names(list) != "payments,Default" || list.Version != 2 || list.Routes[1].Position != 1 {
		t.Errorf("list %s version %d", names(list), list.Version)
	}
	e := store.audit[0]
	var diff []audit.Change
	if err := json.Unmarshal(e.Diff, &diff); err != nil {
		t.Fatal(err)
	}
	pointers := make([]string, len(diff))
	for i, c := range diff {
		pointers[i] = c.Pointer
	}
	if e.Action != ActionCreated || e.ResourceType.String != ResourceRoute || e.ResourcePublicID.String != created.PublicID ||
		e.ResourceName.String != "payments" || !slices.Contains(pointers, "/matchers") ||
		!slices.Contains(pointers, "/policy/snooze_durations_seconds") || slices.Contains(pointers, "/policy/templates/line") ||
		!slices.Contains(pointers, "/minimum_severity") || !slices.Contains(pointers, "/urgent") {
		t.Errorf("audit %+v %v", e, pointers)
	}
	if len(store.hints) != 1 || store.hints[0] != (db.Hint{OrgID: orgID, Type: Hint, ID: created.PublicID}) {
		t.Errorf("hints %+v", store.hints)
	}
	if got := infoSeries(t, created.PublicID); got != `muster_route_info{route="`+created.PublicID+`",name="payments"} 1` {
		t.Errorf("info %q", got)
	}

	urgentOnly := input(" second ")
	urgentOnly.Urgent = true
	second, err := svc.Create(t.Context(), by, urgentOnly)
	if err != nil {
		t.Fatal(err)
	}
	if second.Name != "second" || second.Position != 1 || second.Description != "" || len(second.Matchers) != 0 ||
		second.MinimumSeverity != MinimumCritical || !second.Urgent ||
		store.rows[len(store.rows)-1].MinimumSeverity != MinimumCritical {
		t.Errorf("second, with a 0.1 client's urgent mark %+v", second)
	}
	// The urgent mark beside an explicit Minimum severity, or false, changes nothing: the explicit value wins.
	both := input("both")
	both.Urgent, both.MinimumSeverity = true, ptr(MinimumWarning)
	if got, err := svc.Create(t.Context(), by, both); err != nil || got.MinimumSeverity != MinimumWarning || got.Urgent {
		t.Errorf("urgent beside warning %+v, %v", got, err)
	}
	if got, err := svc.Create(t.Context(), by, input("neither")); err != nil || got.MinimumSeverity != MinimumNone {
		t.Errorf("neither %+v, %v", got, err)
	}
	if _, err := svc.Create(t.Context(), by, input("payments")); !errors.Is(err, ErrNameTaken) {
		t.Errorf("taken = %v", err)
	}
	if list, _ := svc.List(t.Context()); names(list) != "payments,second,both,neither,Default" || list.Version != 5 {
		t.Errorf("after a refused creation %s %d", names(list), list.Version)
	}
}

// TestCheck is C-08.FR-1, FR-2 and FR-4: what a Route is refused with, at the pointer of the field.
func TestCheck(t *testing.T) {
	svc, _, _ := newService(t)
	for name, c := range map[string]struct {
		change  func(*Input)
		pointer string
		code    string
	}{
		"empty name":   {func(in *Input) { in.Name = "  " }, "/name", CodeInvalidFormat},
		"long name":    {func(in *Input) { in.Name = strings.Repeat("é", 201) }, "/name", CodeTooLong},
		"empty label":  {func(in *Input) { in.Matchers = []Matcher{{Op: "=", Value: "x"}} }, "/matchers/0/label", CodeInvalidFormat},
		"bad operator": {func(in *Input) { in.Matchers = []Matcher{{Label: "a", Op: "==", Value: "x"}} }, "/matchers/0/op", CodeInvalidFormat},
		"invalid regex": {func(in *Input) {
			in.Matchers = []Matcher{{Label: "a", Op: "=", Value: "("}, {Label: "pod", Op: "!~", Value: "api-("}}
		}, "/matchers/1/value", CodeInvalidRegex},
		"empty key":     {func(in *Input) { in.GroupKey = []string{"alertname", ""} }, "/group_key/1", CodeInvalidFormat},
		"duplicate key": {func(in *Input) { in.GroupKey = []string{"alertname", "cluster", "alertname"} }, "/group_key/2", CodeDuplicate},
		"destination":   {func(in *Input) { in.DestinationIDs = []string{"DSAAAAAAAAAAAA"} }, "/destination_ids/0", CodeUnknownID},
		"reopen":        {func(in *Input) { in.Policy.ReopenWindowSeconds = -1 }, "/policy/reopen_window_seconds", CodeOutOfRange},
		"grace":         {func(in *Input) { in.Policy.GracePeriodSeconds = -1 }, "/policy/grace_period_seconds", CodeOutOfRange},
		"batching":      {func(in *Input) { in.Policy.ThreadBatchingWindowSeconds = -1 }, "/policy/thread_batching_window_seconds", CodeOutOfRange},
		"storm":         {func(in *Input) { in.Policy.StormThreshold = 0 }, "/policy/storm_threshold", CodeOutOfRange},
		"ack timeout":   {func(in *Input) { in.Policy.AckTimeout.FirstIntervalSeconds = 0 }, "/policy/ack_timeout/first_interval_seconds", CodeOutOfRange},
		"reminders":     {func(in *Input) { in.Policy.Reminders.FirstIntervalSeconds = 0 }, "/policy/reminders/first_interval_seconds", CodeOutOfRange},
		"snooze":        {func(in *Input) { in.Policy.SnoozeDurationsSeconds = []int64{60, 0} }, "/policy/snooze_durations_seconds/1", CodeOutOfRange},
		"cap":           {func(in *Input) { in.Policy.Reminders.CapSeconds = 60 }, "/policy/reminders/cap_seconds", CodeOutOfRange},
		"language":      {func(in *Input) { in.Policy.Language = "de" }, "/policy/language", CodeInvalidFormat},
		"loud event":    {func(in *Input) { in.Policy.LoudEvents = []string{"reopen", "shout"} }, "/policy/loud_events/1", CodeInvalidFormat},
		"loud twice": {func(in *Input) { in.Policy.LoudEvents = []string{"reopen", "new_alerts", "reopen"} },
			"/policy/loud_events/2", CodeDuplicate},
	} {
		in := input("r")
		c.change(&in)
		_, err := svc.Create(t.Context(), by, in)
		if f := fieldError(t, err); f.Pointer != c.pointer || f.Code != c.code || f.Error() == "" {
			t.Errorf("%s: %+v", name, f)
		}
	}
	in := input("r", Matcher{Label: "pod", Op: "=~", Value: "api-("})
	f := fieldError(t, func() error { _, err := svc.Create(t.Context(), by, in); return err }())
	if f.Detail != "error parsing regexp: missing closing ): `api-(`" {
		t.Errorf("the regexp error names the anchored expression: %q", f.Detail)
	}
	valid := input("r", Matcher{Label: "a", Op: "!=", Value: ""}, Matcher{Label: "b", Op: "=~", Value: ".*"})
	valid.Policy.ReopenWindowSeconds, valid.Policy.Language, valid.Policy.SnoozeDurationsSeconds = 0, LanguageRussian, nil
	valid.Policy.Reminders.CapSeconds = valid.Policy.Reminders.FirstIntervalSeconds
	if _, err := svc.Create(t.Context(), by, valid); err != nil {
		t.Errorf("valid = %v", err)
	}
}

// TestTemplates is C-12.FR-2, FR-5 and C-08.FR-1: a template is dry-run on save and one that fails is refused at its
// pointer with the code and position of the sandbox; an update keeps a template it leaves out, resets one given as
// null and dry-runs only a template that changed, against the Route's own Stored Snapshots; saving a changed template
// clears the Route's template error; a Route reads its template error state. Without the hooks nothing is dry-run.
func TestTemplates(t *testing.T) {
	svc, store, _ := newService(t)
	in := input("r")
	in.Policy.Templates = Templates{RootMessage: ptr("{{ .AlertGroup.Title }}"), Line: ptr("{{ .Labels.pod }}")}
	if _, err := svc.Create(t.Context(), by, in); err != nil {
		t.Fatalf("without hooks = %v", err)
	}
	type check struct {
		route        int64
		kind, source string
		lang         string
	}
	var checks []check
	var saved [][]string
	svc.SetTemplates(TemplateHooks{
		Check: func(_ context.Context, routeID int64, kind, source, lang string) error {
			checks = append(checks, check{routeID, kind, source, lang})
			switch source {
			case "{{ env }}":
				return &templates.Error{Code: templates.CodeUnknownFunction, Line: 1, Column: 4, Detail: "env"}
			case "boom":
				return errBoom
			}
			return nil
		},
		Saved: func(_ context.Context, _ dbgen.DBTX, routeID int64, publicID string, kinds []string) error {
			saved = append(saved, kinds)
			if routeID == 0 || publicID == "" {
				t.Errorf("saved %d %q", routeID, publicID)
			}
			if slices.Contains(kinds, "ack_timeout_notice") {
				return errBoom
			}
			return nil
		}})
	in = input("t")
	in.Policy.Templates.RootMessage = ptr("{{ env }}")
	f := fieldError(t, func() error { _, err := svc.Create(t.Context(), by, in); return err }())
	if f.Pointer != "/policy/templates/root_message" || f.Code != "unknown_function" || f.Line != 1 || f.Column != 4 ||
		len(checks) != 1 || checks[0] != (check{0, "root_message", "{{ env }}", "en"}) {
		t.Errorf("refused %+v, checks %+v", f, checks)
	}
	in.Policy.Templates.RootMessage = ptr("boom")
	if _, err := svc.Create(t.Context(), by, in); !errors.Is(err, errBoom) {
		t.Errorf("a failed check = %v", err)
	}
	in.Policy.Templates = Templates{Line: ptr("{{ .Labels.pod }}"), AckTimeoutNotice: ptr("late")}
	rt, err := svc.Create(t.Context(), by, in)
	if err != nil || *rt.Policy.Templates.Line != "{{ .Labels.pod }}" || rt.Policy.Templates.RootMessage != nil {
		t.Fatalf("created %+v, %v", rt.Policy.Templates, err)
	}
	// Absent keeps, null resets, a changed template is dry-run with the Route's id; an unchanged one is not.
	checks, saved = nil, nil
	up := input("t")
	up.Policy.Templates = Templates{RootMessage: ptr("{{ .Status }}")}
	up.Keep = KeepTemplates{Line: true}
	if _, err := svc.Update(t.Context(), by, rt.PublicID, nil, up); !errors.Is(err, errBoom) {
		t.Fatalf("resetting the ack timeout notice = %v; Saved fails for it", err)
	}
	up.Keep.AckTimeoutNotice = true
	rt, err = svc.Update(t.Context(), by, rt.PublicID, nil, up)
	if err != nil || *rt.Policy.Templates.Line != "{{ .Labels.pod }}" || *rt.Policy.Templates.RootMessage !=
		"{{ .Status }}" || *rt.Policy.Templates.AckTimeoutNotice != "late" {
		t.Fatalf("updated %+v, %v", rt.Policy.Templates, err)
	}
	if len(checks) != 2 || checks[1] != (check{rt.ID, "root_message", "{{ .Status }}", "en"}) ||
		!slices.Equal(saved[len(saved)-1], []string{"root_message"}) {
		t.Errorf("checks %+v, saved %v", checks, saved)
	}
	up = input("t")
	up.Keep = KeepTemplates{RootMessage: true, AckTimeoutNotice: true}
	rt, err = svc.Update(t.Context(), by, rt.PublicID, nil, up)
	if err != nil || rt.Policy.Templates.Line != nil || *rt.Policy.Templates.RootMessage != "{{ .Status }}" ||
		len(checks) != 2 || !slices.Equal(saved[len(saved)-1], []string{"line"}) {
		t.Errorf("reset %+v, %v, checks %d, saved %v", rt.Policy.Templates, err, len(checks), saved)
	}
	up.Policy.Templates.Line = ptr("{{ env }}")
	up.Keep.Line = false
	f = fieldError(t, func() error { _, err := svc.Update(t.Context(), by, rt.PublicID, nil, up); return err }())
	if f.Pointer != "/policy/templates/line" || f.Line != 1 {
		t.Errorf("update refused %+v", f)
	}
	if _, err := svc.Update(t.Context(), by, "RTZZZZZZZZZZZZ", nil, up); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown route = %v", err)
	}
	// The template error state of the row.
	row := store.find(rt.PublicID)
	row.TemplateErrorSince = pgtype.Timestamptz{Time: t0, Valid: true}
	row.TemplateError = pgtype.Text{String: "root_message template failed: line 1: x", Valid: true}
	got, err := svc.Get(t.Context(), rt.PublicID)
	if err != nil || got.TemplateError == nil || got.TemplateError.Error != row.TemplateError.String ||
		!got.TemplateError.Since.Equal(t0) {
		t.Errorf("template error %+v, %v", got.TemplateError, err)
	}
	list, _ := svc.List(t.Context())
	if list.Routes[1].TemplateError == nil {
		t.Errorf("list %+v", list.Routes[1])
	}
	if changedTemplates(Templates{Line: ptr("a")}, Templates{Line: ptr("a")}) != nil ||
		!slices.Equal(changedTemplates(Templates{Line: ptr("a")}, Templates{Line: ptr("b")}), []string{"line"}) {
		t.Error("changed templates")
	}
}

// TestUpdate is C-08.FR-1, FR-8 and FR-10: an edit replaces the fields and the Matchers as a whole and needs the
// current version; an edit that changes nothing writes nothing; the Default route can be edited except for its
// Matchers.
func TestUpdate(t *testing.T) {
	svc, store, c := newService(t)
	created, err := svc.Create(t.Context(), by, input("a", Matcher{Label: "severity", Op: "=", Value: "critical"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(t.Context(), by, created.PublicID, ptr(int64(7)), input("a")); !errors.Is(err,
		ErrVersionMismatch) {
		t.Errorf("stale = %v", err)
	}
	same := input("a", Matcher{Label: "severity", Op: "=", Value: "critical"})
	got, err := svc.Update(t.Context(), by, created.PublicID, ptr(int64(1)), same)
	if err != nil || got.Version != 1 || len(store.audit) != 1 {
		t.Errorf("no change = %+v %v, %d entries", got, err, len(store.audit))
	}
	c.Advance(time.Minute)
	in := input("a2", Matcher{Label: "team", Op: "!=", Value: "x"})
	in.MinimumSeverity, in.GroupKey, in.Description = ptr(MinimumCritical), []string{"alertname"}, ptr("now urgent")
	got, err = svc.Update(t.Context(), by, strings.ToLower(created.PublicID), ptr(int64(1)), in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "a2" || !got.Urgent || got.MinimumSeverity != MinimumCritical || got.Version != 2 ||
		got.Description != "now urgent" ||
		len(got.Matchers) != 1 || got.Matchers[0].Label != "team" || !slices.Equal(got.GroupKey, []string{"alertname"}) {
		t.Errorf("updated %+v", got)
	}
	e := store.audit[len(store.audit)-1]
	var diff []audit.Change
	_ = json.Unmarshal(e.Diff, &diff)
	pointers := make([]string, len(diff))
	for i, ch := range diff {
		pointers[i] = ch.Pointer
	}
	if e.Action != ActionUpdated || !slices.Equal(pointers, []string{"/name", "/description", "/matchers",
		"/minimum_severity", "/urgent", "/group_key"}) || store.hints[len(store.hints)-1].ID != created.PublicID {
		t.Errorf("audit %s %v", e.Action, pointers)
	}
	if infoSeries(t, created.PublicID) != `muster_route_info{route="`+created.PublicID+`",name="a2"} 1` {
		t.Errorf("info %q", infoSeries(t, created.PublicID))
	}
	// An omitted Minimum severity is kept, and urgent: false changes nothing (C-26.FR-10).
	in.Description, in.MinimumSeverity, in.Urgent = nil, nil, false
	in.Matchers = []Matcher{{Label: "team", Op: "!=", Value: "x"}}
	in.Policy.StormThreshold = 50
	if got, err = svc.Update(t.Context(), by, created.PublicID, nil, in); err != nil || got.Description != "now urgent" ||
		got.Policy.StormThreshold != 50 || store.calls["DeleteRouteMatchers"] != 1 ||
		got.MinimumSeverity != MinimumCritical || !got.Urgent {
		t.Errorf("kept description = %+v %v, matcher rewrites %d", got, err, store.calls["DeleteRouteMatchers"])
	}

	list, _ := svc.List(t.Context())
	def := list.Routes[len(list.Routes)-1]
	dIn := input("Everything else", Matcher{Label: "a", Op: "=", Value: "b"})
	if f := fieldError(t, func() error {
		_, err := svc.Update(t.Context(), by, def.PublicID, nil, dIn)
		return err
	}()); f.Pointer != "/matchers" || f.Code != CodeUnsupported {
		t.Errorf("default matchers %+v", f)
	}
	dIn.Matchers = nil
	if got, err := svc.Update(t.Context(), by, def.PublicID, ptr(def.Version), dIn); err != nil || got.Name != "Everything else" ||
		!got.IsDefault {
		t.Errorf("default edit %+v %v", got, err)
	}
	if _, err := svc.Create(t.Context(), by, input("b")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(t.Context(), by, created.PublicID, nil, input("b")); !errors.Is(err, ErrNameTaken) {
		t.Errorf("taken = %v", err)
	}
	for _, id := range []string{"RTAAAAAAAAAAAA", "not-an-id", "NTAAAAAAAAAAAA"} {
		if _, err := svc.Update(t.Context(), by, id, nil, input("x")); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s = %v", id, err)
		}
		if _, err := svc.Get(t.Context(), id); !errors.Is(err, ErrNotFound) {
			t.Errorf("get %s = %v", id, err)
		}
	}
	if _, err := svc.Update(t.Context(), by, created.PublicID, nil, Input{}); fieldError(t, err).Pointer != "/name" {
		t.Errorf("invalid = %v", err)
	}
}

// lastDiff is the diff of the last Audit log entry by pointer, each change as "before -> after".
func lastDiff(t *testing.T, store *fakeStore) map[string]string {
	t.Helper()
	var diff []audit.Change
	if err := json.Unmarshal(store.audit[len(store.audit)-1].Diff, &diff); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, c := range diff {
		out[c.Pointer] = fmt.Sprint(c.Before) + " -> " + fmt.Sprint(c.After)
	}
	return out
}

// TestLoudAndQuiet is C-36.FR-1, FR-8 to FR-10, AC-1 and AC-8 in the domain: the Default route has the Loud and Quiet
// settings of Paging; a creation without them takes those of Paging, and one from the Informational profile stores
// its own; the Loud events are stored once each in the order of mentions.Events, an empty list included, so that
// another order is no change; an update without them keeps the stored values, "New Alerts remove the
// acknowledgement" on included, and turning the ack timeout off or on changes no Loud event, ack_timeout included; a
// Loud event listed twice or unknown is refused at its pointer and changes nothing; the Audit log diff has both fields
// before and after.
func TestLoudAndQuiet(t *testing.T) {
	svc, store, _ := newService(t)
	all := []string{"new_alert_group", "new_alerts", "reopen", "ack_timeout", "snooze_ended", "rise_to_urgent",
		"storm_started"}
	list, err := svc.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if def := list.Routes[0]; !def.IsDefault || !slices.Equal(def.Policy.LoudEvents, all) || def.Policy.NewAlertsRemoveAck {
		t.Errorf("default %+v", def.Policy)
	}
	left := input("left")
	left.Policy.LoudEvents, left.Policy.NewAlertsRemoveAck, left.KeepNewAlertsRemoveAck = nil, true, true
	got, err := svc.Create(t.Context(), by, left)
	if row := store.rows[len(store.rows)-1]; err != nil || !slices.Equal(got.Policy.LoudEvents, all) ||
		got.Policy.NewAlertsRemoveAck || !slices.Equal(row.LoudEvents, all) || row.NewAlertsRemoveAck {
		t.Errorf("created without them %+v %v, stored %v %v", got.Policy, err, row.LoudEvents, row.NewAlertsRemoveAck)
	}
	if d := lastDiff(t, store); d["/policy/loud_events"] != "<nil> -> "+fmt.Sprint(all) ||
		d["/policy/new_alerts_remove_ack"] != "" {
		t.Errorf("creation diff %v", d)
	}
	info := input("certificates")
	info.Policy = informational().Policy
	created, err := svc.Create(t.Context(), by, info)
	if err != nil || !slices.Equal(created.Policy.LoudEvents, []string{"new_alert_group"}) ||
		created.Policy.NewAlertsRemoveAck || created.Policy.AckTimeout.Enabled ||
		!slices.Equal(store.rows[len(store.rows)-1].LoudEvents, []string{"new_alert_group"}) {
		t.Errorf("informational %+v %v", created.Policy, err)
	}

	in := input("certificates")
	in.Policy = created.Policy
	in.Policy.LoudEvents, in.Policy.NewAlertsRemoveAck = []string{"storm_started", "ack_timeout", "new_alert_group"}, true
	updated, err := svc.Update(t.Context(), by, created.PublicID, ptr(created.Version), in)
	want := []string{"new_alert_group", "ack_timeout", "storm_started"}
	if err != nil || !slices.Equal(updated.Policy.LoudEvents, want) || !updated.Policy.NewAlertsRemoveAck ||
		updated.Version != created.Version+1 || updated.Policy.AckTimeout.Enabled {
		t.Fatalf("updated %+v %v", updated.Policy, err)
	}
	if d := lastDiff(t, store); len(d) != 2 ||
		d["/policy/loud_events"] != "[new_alert_group] -> [new_alert_group ack_timeout storm_started]" ||
		d["/policy/new_alerts_remove_ack"] != "false -> true" {
		t.Errorf("update diff %v", d)
	}
	entries := len(store.audit)
	in.Policy.LoudEvents = []string{"ack_timeout", "storm_started", "new_alert_group"}
	if same, err := svc.Update(t.Context(), by, created.PublicID, ptr(updated.Version), in); err != nil ||
		same.Version != updated.Version || len(store.audit) != entries {
		t.Errorf("another order = %+v %v, %d entries", same.Policy, err, len(store.audit)-entries)
	}

	// A client of 0.2.0 sends the policy it knows: both fields left out keep the stored values.
	keep := input("certificates")
	keep.Policy = updated.Policy
	keep.Policy.LoudEvents, keep.Policy.NewAlertsRemoveAck, keep.KeepNewAlertsRemoveAck = nil, false, true
	keep.Policy.StormThreshold = 30
	kept, err := svc.Update(t.Context(), by, created.PublicID, ptr(updated.Version), keep)
	if err != nil || !slices.Equal(kept.Policy.LoudEvents, want) || !kept.Policy.NewAlertsRemoveAck ||
		kept.Policy.StormThreshold != 30 {
		t.Errorf("kept %+v %v", kept.Policy, err)
	}
	if d := lastDiff(t, store); len(d) != 1 || d["/policy/storm_threshold"] != "20 -> 30" {
		t.Errorf("kept diff %v", d)
	}

	// The ack timeout turned on and off again leaves the stored Loud events as they are, ack_timeout included.
	toggle := keep
	for _, enabled := range []bool{true, false, true} {
		toggle.Policy.AckTimeout.Enabled = enabled
		toggled, err := svc.Update(t.Context(), by, created.PublicID, nil, toggle)
		if row := store.rows[len(store.rows)-1]; err != nil || toggled.Policy.AckTimeout.Enabled != enabled ||
			!slices.Equal(toggled.Policy.LoudEvents, want) || !slices.Equal(row.LoudEvents, want) {
			t.Errorf("ack timeout %v: %+v %v, stored %v", enabled, toggled.Policy, err, row.LoudEvents)
		}
		if d := lastDiff(t, store); len(d) != 1 || d["/policy/ack_timeout/enabled"] == "" {
			t.Errorf("ack timeout %v: diff %v", enabled, d)
		}
	}

	version := store.rows[len(store.rows)-1].Version
	for events, wantErr := range map[string]*FieldError{
		"reopen,reopen":                         {Pointer: "/policy/loud_events/1", Code: CodeDuplicate},
		"new_alert_group,new_alerts,shout":      {Pointer: "/policy/loud_events/2", Code: CodeInvalidFormat},
		"new_alerts,storm_started,new_alerts,x": {Pointer: "/policy/loud_events/2", Code: CodeDuplicate},
	} {
		bad := keep
		bad.Policy.LoudEvents = strings.Split(events, ",")
		_, err := svc.Update(t.Context(), by, created.PublicID, nil, bad)
		if f := fieldError(t, err); f.Pointer != wantErr.Pointer || f.Code != wantErr.Code {
			t.Errorf("%s: %+v", events, f)
		}
	}
	if row := store.rows[len(store.rows)-1]; row.Version != version || !slices.Equal(row.LoudEvents, want) {
		t.Errorf("a refused update changed the Route: version %d, %v", row.Version, row.LoudEvents)
	}

	quiet := keep
	quiet.Policy.LoudEvents = []string{}
	if got, err := svc.Update(t.Context(), by, created.PublicID, nil, quiet); err != nil ||
		got.Policy.LoudEvents == nil || len(got.Policy.LoudEvents) != 0 ||
		len(store.rows[len(store.rows)-1].LoudEvents) != 0 {
		t.Errorf("none Loud %+v %v", got.Policy, err)
	}
	if d := lastDiff(t, store); d["/policy/loud_events"] != fmt.Sprint(want)+" -> []" {
		t.Errorf("none Loud diff %v", d)
	}
}

// TestLoudEventsOfMentions is C-36.FR-1: the Loud events of a Route are checked against mentions.Events itself, the
// list of Mention entries, so that every name of it is accepted, a name added there is accepted at once, and any other
// is refused.
func TestLoudEventsOfMentions(t *testing.T) {
	if err := checkLoudEvents(mentions.Events); err != nil {
		t.Errorf("mentions.Events = %v", err)
	}
	if err := checkLoudEvents(nil); err != nil {
		t.Errorf("left out = %v", err)
	}
	// It replaces the package variable mentions.Events, so neither it nor any test of this package runs in parallel.
	saved := mentions.Events
	t.Cleanup(func() { mentions.Events = saved })
	mentions.Events = append(slices.Clone(saved), "added_event")
	if err := checkLoudEvents([]string{"added_event", "reopen"}); err != nil {
		t.Errorf("a name added to mentions.Events = %v", err)
	}
	mentions.Events = saved
	if f := fieldError(t, checkLoudEvents([]string{"added_event"})); f.Pointer != "/policy/loud_events/0" ||
		f.Code != CodeInvalidFormat {
		t.Errorf("a name outside mentions.Events = %+v", f)
	}
}

// TestMinimumSeverity is C-26.FR-8 to FR-10: a Minimum severity that is not none, warning or critical is refused at
// its pointer; a changed Minimum severity of a Route with open Alert Groups writes one open_group_updates row of the
// kind route_minimum_severity, requested at the business time, with a notification on the workers' channel, in the
// update's transaction, which a failure rolls back; an unchanged one, or a Route without open Alert Groups, writes
// none. The Default route takes the Minimum severity of the Paging profile, none.
func TestMinimumSeverity(t *testing.T) {
	svc, store, c := newService(t)
	bad := input("bad")
	bad.MinimumSeverity = ptr("info")
	if f := fieldError(t, func() error { _, err := svc.Create(t.Context(), by, bad); return err }()); f.Pointer !=
		"/minimum_severity" || f.Code != CodeInvalidFormat {
		t.Errorf("info = %+v", f)
	}
	r, err := svc.Create(t.Context(), by, input("db"))
	if err != nil || r.MinimumSeverity != MinimumNone || r.Urgent {
		t.Fatalf("created %+v, %v", r, err)
	}
	in := input("db")
	in.MinimumSeverity = ptr(MinimumWarning)
	if _, err := svc.Update(t.Context(), by, r.PublicID, nil, in); err != nil || len(store.updates) != 0 ||
		store.calls["HasOpenAlertGroups"] != 1 {
		t.Errorf("without open alert groups: %v, %+v", err, store.updates)
	}
	store.open[r.ID] = 2
	c.Advance(time.Hour)
	in.MinimumSeverity = ptr(MinimumCritical)
	got, err := svc.Update(t.Context(), by, r.PublicID, nil, in)
	want := dbgen.InsertOpenGroupUpdateParams{OrgID: orgID, Kind: KindMinimumSeverity,
		RouteID: pgtype.Int8{Int64: r.ID, Valid: true}, RequestedAt: c.Now().UTC()}
	if err != nil || !got.Urgent || got.MinimumSeverity != MinimumCritical || len(store.updates) != 1 ||
		store.updates[0] != want || !slices.Equal(store.notified, []string{OpenGroupUpdatesChannel}) {
		t.Errorf("raised: %+v, %v, rows %+v, notified %v", got, err, store.updates, store.notified)
	}
	in.Description = ptr("unchanged severity")
	if _, err := svc.Update(t.Context(), by, r.PublicID, nil, in); err != nil || len(store.updates) != 1 {
		t.Errorf("unchanged: %v, %+v", err, store.updates)
	}
	for _, query := range []string{"HasOpenAlertGroups", "InsertOpenGroupUpdate", "NotifyOpenGroupUpdates"} {
		store.fail[query] = errBoom
		in.MinimumSeverity = ptr(MinimumNone)
		if _, err := svc.Update(t.Context(), by, r.PublicID, nil, in); !errors.Is(err, errBoom) ||
			len(store.updates) != 1 || len(store.notified) != 1 {
			t.Errorf("%s failing = %v, rows %+v", query, err, store.updates)
		}
		if now, _ := svc.Get(t.Context(), r.PublicID); now.MinimumSeverity != MinimumCritical {
			t.Errorf("%s failing kept %s", query, now.MinimumSeverity)
		}
		delete(store.fail, query)
	}
	list, _ := svc.List(t.Context())
	if def := list.Routes[len(list.Routes)-1]; def.MinimumSeverity != MinimumNone || def.Urgent {
		t.Errorf("default %+v", def)
	}
	// A 0.1 client's update: urgent true without a Minimum severity is critical; false keeps it (C-26.FR-10).
	reset := input("db")
	reset.MinimumSeverity = ptr(MinimumNone)
	if got, err := svc.Update(t.Context(), by, r.PublicID, nil, reset); err != nil || got.MinimumSeverity != MinimumNone {
		t.Fatalf("reset = %+v, %v", got, err)
	}
	old := input("db")
	old.Urgent = true
	if got, err := svc.Update(t.Context(), by, r.PublicID, nil, old); err != nil ||
		got.MinimumSeverity != MinimumCritical || !got.Urgent {
		t.Errorf("urgent true = %+v, %v", got, err)
	}
	old.Urgent = false
	if got, err := svc.Update(t.Context(), by, r.PublicID, nil, old); err != nil ||
		got.MinimumSeverity != MinimumCritical {
		t.Errorf("urgent false = %+v, %v", got, err)
	}
}

// TestDelete is C-08.FR-9: a deleted Route leaves the list and the evaluation order at once and muster_route_info;
// the Default route cannot be deleted.
func TestDelete(t *testing.T) {
	svc, store, _ := newService(t)
	a, _ := svc.Create(t.Context(), by, input("a"))
	b, _ := svc.Create(t.Context(), by, input("b"))
	list, _ := svc.List(t.Context())
	def := list.Routes[2]
	if err := svc.Delete(t.Context(), by, def.PublicID, nil); !errors.Is(err, ErrDefaultImmutable) {
		t.Errorf("default = %v", err)
	}
	if err := svc.Delete(t.Context(), by, a.PublicID, ptr(int64(9))); !errors.Is(err, ErrVersionMismatch) {
		t.Errorf("stale = %v", err)
	}
	if err := svc.Delete(t.Context(), by, "RTAAAAAAAAAAAA", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown = %v", err)
	}
	// C-09.FR-19: a Route with open Alert Groups is refused with their count, counted after the lock, and shows it.
	store.open[a.ID] = 2
	var open *OpenAlertGroupsError
	if err := svc.Delete(t.Context(), by, a.PublicID, nil); !errors.As(err, &open) || open.Count != 2 ||
		err.Error() != "the route has 2 open alert groups" {
		t.Errorf("open alert groups = %v", err)
	}
	if store.calls["LockRoute"] == 0 {
		t.Error("counted without the lock")
	}
	if got, _ := svc.Get(t.Context(), a.PublicID); got.OpenAlertGroupCount != 2 {
		t.Errorf("get: %d open alert groups", got.OpenAlertGroupCount)
	}
	if got, _ := svc.List(t.Context()); got.Routes[0].OpenAlertGroupCount != 2 || got.Routes[1].OpenAlertGroupCount != 0 {
		t.Errorf("list: %+v", got.Routes)
	}
	delete(store.open, a.ID)
	if after, _ := svc.List(t.Context()); after.Version != list.Version {
		t.Errorf("refused deletions moved the version to %d", after.Version)
	}
	if err := svc.Delete(t.Context(), by, a.PublicID, ptr(int64(1))); err != nil {
		t.Fatal(err)
	}
	after, _ := svc.List(t.Context())
	if names(after) != "b,Default" || after.Version != list.Version+1 || after.Routes[0].Position != 0 {
		t.Errorf("after %s %d", names(after), after.Version)
	}
	e := store.audit[len(store.audit)-1]
	if e.Action != ActionDeleted || e.ResourcePublicID.String != a.PublicID ||
		!strings.Contains(string(e.Diff), `"pointer":"/deleted_at"`) {
		t.Errorf("audit %+v", e)
	}
	if infoSeries(t, a.PublicID) != "" || infoSeries(t, b.PublicID) == "" {
		t.Errorf("info %q %q", infoSeries(t, a.PublicID), infoSeries(t, b.PublicID))
	}
	if _, err := svc.Get(t.Context(), a.PublicID); !errors.Is(err, ErrNotFound) {
		t.Errorf("get deleted = %v", err)
	}
	if _, err := svc.Create(t.Context(), by, input("a")); err != nil {
		t.Errorf("the name of a deleted route = %v", err)
	}
}

// fakeWindows records the closes of the Maintenance windows of deleted Routes.
type fakeWindows struct {
	closed []int64
	by     Requester
	err    error
}

func (w *fakeWindows) CloseOnDelete(_ context.Context, _ dbgen.DBTX, org, id int64, actor audit.Actor,
	transport audit.Transport, address netip.Addr) error {
	if org != orgID {
		return errors.New("another organization")
	}
	w.closed, w.by = append(w.closed, id), Requester{Actor: actor, Transport: transport, Address: address}
	return w.err
}

// TestDeleteClosesItsMaintenanceWindows is C-34.FR-3: the deletion of a Route closes its Maintenance windows in the
// transaction of the deletion, after the Route's lock, with the actor and the Transport of the deletion; a failure
// there fails the deletion.
func TestDeleteClosesItsMaintenanceWindows(t *testing.T) {
	svc, _, _ := newService(t)
	windows := &fakeWindows{err: errBoom}
	svc.windows = windows
	r, err := svc.Create(t.Context(), by, input("databases"))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(t.Context(), by, r.PublicID, nil); !errors.Is(err, errBoom) {
		t.Errorf("a failed close = %v", err)
	}
	if _, err := svc.Get(t.Context(), r.PublicID); err != nil {
		t.Errorf("the Route is gone after a failed close: %v", err)
	}
	windows.err = nil
	if err := svc.Delete(t.Context(), by, r.PublicID, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(windows.closed, []int64{r.ID, r.ID}) || windows.by != by {
		t.Errorf("closed %v by %+v", windows.closed, windows.by)
	}
}

// TestManagedBy is C-33.FR-11: a Route created with a mark reads it back and one without reads none, an update that
// leaves it out keeps it and null clears it, a value outside the format is refused at /managed_by with nothing
// changed, the Default route takes it like any Route, each change is in the Audit log diff, and a marked Route is
// reordered as any other.
func TestManagedBy(t *testing.T) {
	svc, store, _ := newService(t)
	ctx := t.Context()
	in := input("tf")
	in.ManagedBy = managedby.Set("terraform")
	marked, err := svc.Create(ctx, by, in)
	if err != nil || marked.ManagedBy == nil || *marked.ManagedBy != "terraform" {
		t.Fatalf("create marked = %v, %v", marked.ManagedBy, err)
	}
	if d := string(store.audit[len(store.audit)-1].Diff); !strings.Contains(d, `{"pointer":"/managed_by","after":"terraform"}`) {
		t.Errorf("creation diff %s", d)
	}
	plain, err := svc.Create(ctx, by, input("plain"))
	if err != nil || plain.ManagedBy != nil {
		t.Errorf("create without = %v, %v", plain.ManagedBy, err)
	}
	kept, err := svc.Update(ctx, by, marked.PublicID, nil, input("tf-2"))
	if err != nil || kept.ManagedBy == nil || *kept.ManagedBy != "terraform" {
		t.Errorf("update without = %v, %v", kept.ManagedBy, err)
	}
	bad := input("tf-3")
	bad.ManagedBy = managedby.Set("Terraform")
	if f := fieldError(t, func() error { _, err := svc.Update(ctx, by, marked.PublicID, nil, bad); return err }()); f.Pointer !=
		"/managed_by" || f.Code != CodeInvalidFormat {
		t.Errorf("Terraform = %+v", f)
	}
	if got, _ := svc.Get(ctx, marked.PublicID); got.Name != "tf-2" || got.Version != kept.Version {
		t.Errorf("a refused update changed the Route: %+v", got)
	}
	null := input("tf-2")
	null.ManagedBy = managedby.Clear
	store.open[marked.ID] = 2
	cleared, err := svc.Update(ctx, by, marked.PublicID, nil, null)
	if err != nil || cleared.ManagedBy != nil || cleared.Version != kept.Version+1 {
		t.Errorf("update with null = %v, %v", cleared.ManagedBy, err)
	}
	if len(store.updates) != 0 || len(store.notified) != 0 {
		t.Errorf("a change of the mark alone asked the open Alert Groups for %+v, %v", store.updates, store.notified)
	}
	if d := string(store.audit[len(store.audit)-1].Diff); d != `[{"pointer":"/managed_by","before":"terraform"}]` {
		t.Errorf("clearing diff %s", d)
	}
	list, _ := svc.List(ctx)
	def := list.Routes[len(list.Routes)-1]
	defIn := input(def.Name)
	defIn.Matchers, defIn.ManagedBy = nil, managedby.Set("terraform")
	if got, err := svc.Update(ctx, by, def.PublicID, nil, defIn); err != nil || got.ManagedBy == nil ||
		*got.ManagedBy != "terraform" || !got.IsDefault {
		t.Errorf("default route = %+v, %v", got.ManagedBy, err)
	}
	again := input("tf-2")
	again.ManagedBy = managedby.Set("terraform")
	if _, err := svc.Update(ctx, by, marked.PublicID, nil, again); err != nil {
		t.Fatal(err)
	}
	list, _ = svc.List(ctx)
	got, err := svc.Reorder(ctx, by, ptr(list.Version), []string{plain.PublicID, marked.PublicID})
	if err != nil || names(got) != "plain,tf-2,Default" || got.Routes[1].ManagedBy == nil ||
		got.Routes[2].ManagedBy == nil {
		t.Errorf("reorder a marked Route = %s, %v", names(got), err)
	}
}

// TestReorder is C-08.FR-3 and FR-10: a reorder replaces the positions of every Route except the Default route under
// the list ETag; a stale ETag, a list naming the Default route and a different set change nothing.
func TestReorder(t *testing.T) {
	svc, store, _ := newService(t)
	a, _ := svc.Create(t.Context(), by, input("a"))
	b, _ := svc.Create(t.Context(), by, input("b"))
	c, _ := svc.Create(t.Context(), by, input("c"))
	list, _ := svc.List(t.Context())
	def := list.Routes[3]
	v := list.Version
	if _, err := svc.Reorder(t.Context(), by, ptr(v-1), []string{c.PublicID, b.PublicID, a.PublicID}); !errors.Is(err,
		ErrVersionMismatch) {
		t.Errorf("stale = %v", err)
	}
	if _, err := svc.Reorder(t.Context(), by, ptr(v), []string{c.PublicID, b.PublicID, a.PublicID,
		def.PublicID}); !errors.Is(err, ErrDefaultImmutable) {
		t.Errorf("default = %v", err)
	}
	for name, ids := range map[string][]string{
		"missing":   {c.PublicID, b.PublicID},
		"duplicate": {c.PublicID, b.PublicID, b.PublicID},
		"unknown":   {c.PublicID, b.PublicID, "RTAAAAAAAAAAAA"},
		"malformed": {c.PublicID, b.PublicID, "x"},
		"extra":     {c.PublicID, b.PublicID, a.PublicID, "RTAAAAAAAAAAAA"},
	} {
		_, err := svc.Reorder(t.Context(), by, ptr(v), ids)
		if f := fieldError(t, err); f.Pointer != "/route_ids" || f.Code != CodeRouteSetMismatch {
			t.Errorf("%s: %+v", name, f)
		}
	}
	if now, _ := svc.List(t.Context()); now.Version != v || names(now) != "a,b,c,Default" {
		t.Errorf("refused reorders changed the list: %s %d", names(now), now.Version)
	}
	audits := len(store.audit)
	got, err := svc.Reorder(t.Context(), by, ptr(v), []string{c.PublicID, strings.ToLower(a.PublicID), b.PublicID})
	if err != nil {
		t.Fatal(err)
	}
	if names(got) != "c,a,b,Default" || got.Version != v+1 || got.Routes[1].Position != 1 || got.Routes[3].Position != 3 {
		t.Errorf("reordered %s %d", names(got), got.Version)
	}
	e := store.audit[audits]
	if e.Action != ActionReordered || e.ResourceType.String != ResourceRoute || e.ResourcePublicID.Valid ||
		string(e.Diff) != `[{"pointer":"/route_ids","before":["`+a.PublicID+`","`+b.PublicID+`","`+c.PublicID+
			`"],"after":["`+c.PublicID+`","`+a.PublicID+`","`+b.PublicID+`"]}]` {
		t.Errorf("audit %s %s", e.Action, e.Diff)
	}
	if h := store.hints[len(store.hints)-1]; h != (db.Hint{OrgID: orgID, Type: Hint}) {
		t.Errorf("hint %+v", h)
	}
	if got, err = svc.Reorder(t.Context(), by, nil, []string{c.PublicID, a.PublicID, b.PublicID}); err != nil ||
		got.Version != v+2 || store.audit[len(store.audit)-1].Diff == nil ||
		string(store.audit[len(store.audit)-1].Diff) != "[]" {
		t.Errorf("same order with If-Match * = %v %d %s", err, got.Version, store.audit[len(store.audit)-1].Diff)
	}
	ab, err := svc.Get(t.Context(), a.PublicID)
	if err != nil || ab.Position != 1 {
		t.Errorf("get after reorder %+v %v", ab, err)
	}
}

// TestFailures: a failing query fails the operation, which changes nothing.
func TestFailures(t *testing.T) {
	ops := map[string]func(*Service, *testing.T, Route) error{
		"list": func(svc *Service, t *testing.T, _ Route) error { _, err := svc.List(t.Context()); return err },
		"get": func(svc *Service, t *testing.T, r Route) error {
			_, err := svc.Get(t.Context(), r.PublicID)
			return err
		},
		"create": func(svc *Service, t *testing.T, _ Route) error {
			_, err := svc.Create(t.Context(), by, input("new", Matcher{Label: "a", Op: "=", Value: "b"}))
			return err
		},
		"update": func(svc *Service, t *testing.T, r Route) error {
			_, err := svc.Update(t.Context(), by, r.PublicID, nil, input("renamed", Matcher{Label: "c", Op: "=", Value: "d"}))
			return err
		},
		"delete": func(svc *Service, t *testing.T, r Route) error { return svc.Delete(t.Context(), by, r.PublicID, nil) },
		"reorder": func(svc *Service, t *testing.T, r Route) error {
			_, err := svc.Reorder(t.Context(), by, nil, []string{r.PublicID})
			return err
		},
	}
	queries := []string{"GetRouteOrderVersion", "ListRoutes", "ListRouteMatchers", "GetRoute", "LockRoute",
		"BumpRouteOrder", "InsertRoute", "InsertRouteMatcher", "UpdateRoute", "DeleteRouteMatchers", "DeleteRoute",
		"SetRoutePositions", "InsertAuditEntry", "Notify", "CountOpenAlertGroups", "ListOpenAlertGroupCounts"}
	for name, op := range ops {
		for _, query := range queries {
			svc, store, _ := newService(t)
			r, err := svc.Create(t.Context(), by, input("r", Matcher{Label: "x", Op: "=", Value: "y"}))
			if err != nil {
				t.Fatal(err)
			}
			before := store.order
			store.calls = map[string]int{}
			store.fail[query] = errBoom
			err = op(svc, t, r)
			if store.calls[query] > 0 && !errors.Is(err, errBoom) {
				t.Errorf("%s with %s failing = %v", name, query, err)
			}
			if err != nil && store.order != before {
				t.Errorf("%s with %s failing moved the version", name, query)
			}
		}
	}
}

// The Destinations of the fake: two that exist and one deleted.
const (
	destA    = "DSAAAAAAAAAAA1"
	destB    = "DSAAAAAAAAAAA2"
	destGone = "DSAAAAAAAAAAA3"
)

func withDestinations(t *testing.T) (*Service, *fakeStore, *clock.Manual, *[]MembershipChange) {
	t.Helper()
	svc, store, c := newService(t)
	store.dests[destA], store.dests[destB], store.dests[destGone] = 51, 52, 53
	store.deleted[destGone] = true
	store.teamDests = map[int64][]int64{}
	var calls []MembershipChange
	svc.SetMembership(func(_ context.Context, tx dbgen.DBTX, c MembershipChange) error {
		if tx != nil {
			t.Error("the hook runs outside the transaction")
		}
		calls = append(calls, c)
		return store.fail["membership"]
	})
	return svc, store, c, &calls
}

// TestRouteDestinations is C-08.FR-1, C-11.FR-14 and C-26.FR-6: createRoute and updateRoute write destination_ids in
// the Route's transaction — added, kept with their added_at, or removed — and updateRoute runs delivery's membership
// hook with the entries before and after and "Also to the Teams from the label" before and after; a creation, whose
// Route has no open Alert Group, runs none, and an unchanged save none either; an edit that changes only
// destination_ids is saved with a new version and records route.updated with /destination_ids and
// /destination_entries in its diff; an id that names no Destination, a deleted one or a malformed one is a 422
// unknown_id at its pointer. An empty list removes every Destination.
func TestRouteDestinations(t *testing.T) {
	svc, store, c, calls := withDestinations(t)
	in := input("r")
	in.DestinationIDs = []string{destB, strings.ToLower(destA), destB}
	created, err := svc.Create(t.Context(), by, in)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(created.DestinationIDs, []string{destA, destB}) || len(*calls) != 0 {
		t.Fatalf("created %+v, hook %+v", created.DestinationIDs, *calls)
	}
	var diff []audit.Change
	_ = json.Unmarshal(store.audit[len(store.audit)-1].Diff, &diff)
	if !slices.ContainsFunc(diff, func(ch audit.Change) bool { return ch.Pointer == "/destination_ids" }) {
		t.Errorf("creation diff %+v", diff)
	}
	firstAdded := store.links[created.ID][0].added

	c.Advance(time.Minute)
	in.DestinationIDs = []string{destA}
	got, err := svc.Update(t.Context(), by, created.PublicID, ptr(created.Version), in)
	if err != nil {
		t.Fatal(err)
	}
	e := store.audit[len(store.audit)-1]
	diff = nil
	_ = json.Unmarshal(e.Diff, &diff)
	if got.Version != created.Version+1 || !slices.Equal(got.DestinationIDs, []string{destA}) ||
		e.Action != ActionUpdated || len(diff) != 2 || diff[0].Pointer != "/destination_ids" ||
		diff[1].Pointer != "/destination_entries" ||
		store.hints[len(store.hints)-1].ID != created.PublicID {
		t.Errorf("updated %+v, audit %s %+v", got, e.Action, diff)
	}
	anyOf := ConditionAny
	if len(*calls) != 1 || (*calls)[0].RouteID != created.ID || (*calls)[0].Added() != nil ||
		!slices.Equal((*calls)[0].Removed(), []int64{52}) ||
		!slices.Equal((*calls)[0].Before, []Entry{{DestinationID: 51, Condition: anyOf}, {DestinationID: 52,
			Condition: anyOf}}) || !slices.Equal((*calls)[0].After, []Entry{{DestinationID: 51, Condition: anyOf}}) ||
		(*calls)[0].ToTeamsBefore || (*calls)[0].ToTeamsAfter {
		t.Errorf("hook %+v", *calls)
	}
	// Each change of the Destinations takes the Route's membership lock, which an Enqueue on the Route takes shared.
	if !slices.Equal(store.membershipLocks, []int64{created.ID, created.ID}) {
		t.Errorf("membership locks %v", store.membershipLocks)
	}
	if l := store.links[created.ID]; len(l) != 1 || l[0].dest != 51 || !l[0].added.Equal(firstAdded) {
		t.Errorf("kept destination %+v", l)
	}
	in.DestinationIDs = []string{destB, destA}
	if got, err = svc.Update(t.Context(), by, created.PublicID, nil, in); err != nil || len(*calls) != 2 ||
		!slices.Equal((*calls)[1].Added(), []int64{52}) || (*calls)[1].Removed() != nil {
		t.Errorf("added again %+v %v %+v", got, err, *calls)
	}
	if got, err = svc.Update(t.Context(), by, created.PublicID, nil, in); err != nil || len(*calls) != 2 {
		t.Errorf("no change = %+v %v, %d calls", got, err, len(*calls))
	}

	// A changed condition is a change of the entries: the hook gets them before and after, with nothing added or
	// removed. The option alone is one too, under the membership lock, with the entries unchanged.
	in.DestinationIDs = nil
	in.DestinationEntries = &[]DestinationEntry{{DestinationID: destA, Condition: ConditionCritical},
		{DestinationID: destB, Condition: ConditionAny}}
	if _, err = svc.Update(t.Context(), by, created.PublicID, nil, in); err != nil || len(*calls) != 3 ||
		(*calls)[2].Added() != nil || (*calls)[2].Removed() != nil ||
		!slices.Equal((*calls)[2].After, []Entry{{DestinationID: 51, Condition: ConditionCritical},
			{DestinationID: 52, Condition: anyOf}}) || (*calls)[2].Before[0].Condition != anyOf {
		t.Errorf("a changed condition: %v %+v", err, *calls)
	}
	locks := len(store.membershipLocks)
	in.DeliverToTeams = ptr(true)
	if _, err = svc.Update(t.Context(), by, created.PublicID, nil, in); err != nil || len(*calls) != 4 ||
		!(*calls)[3].ToTeamsAfter || (*calls)[3].ToTeamsBefore ||
		!slices.Equal((*calls)[3].Before, (*calls)[3].After) || len(store.membershipLocks) != locks+1 {
		t.Errorf("the option on: %v %+v, locks %v", err, *calls, store.membershipLocks)
	}
	in.DeliverToTeams, in.DestinationEntries = nil, nil
	in.DestinationIDs = []string{destB, destA}

	for name, ids := range map[string][]string{"unknown": {destA, "DSZZZZZZZZZZZZ"}, "deleted": {destA, destGone},
		"malformed": {destA, "nope"}} {
		in.DestinationIDs = ids
		if f := fieldError(t, func() error {
			_, err := svc.Update(t.Context(), by, created.PublicID, nil, in)
			return err
		}()); f.Pointer != "/destination_ids/1" || f.Code != CodeUnknownID {
			t.Errorf("%s update: %+v", name, f)
		}
		cIn := input("other-" + name)
		cIn.DestinationIDs = ids
		if f := fieldError(t, func() error { _, err := svc.Create(t.Context(), by, cIn); return err }()); f.Pointer !=
			"/destination_ids/1" || f.Code != CodeUnknownID {
			t.Errorf("%s create: %+v", name, f)
		}
	}

	// A failing hook rolls the change back; so does a failing write.
	in.DestinationIDs = []string{}
	store.fail["membership"] = errBoom
	if _, err := svc.Update(t.Context(), by, created.PublicID, nil, in); !errors.Is(err, errBoom) ||
		len(store.links[created.ID]) != 2 {
		t.Errorf("failed hook = %v, links %+v", err, store.links[created.ID])
	}
	delete(store.fail, "membership")
	for _, q := range []string{"ResolveDestinations", "LockRouteMembership", "DropDeletedRouteDestinations",
		"ListRouteDestinationIDs", "DeleteRouteDestinations", "InsertRouteDestinations"} {
		store.fail[q] = errBoom
		in.DestinationIDs = []string{destA}
		if q == "InsertRouteDestinations" {
			in.DestinationIDs = []string{destA, destB}
			store.links[created.ID] = nil
		}
		if _, err := svc.Update(t.Context(), by, created.PublicID, nil, in); !errors.Is(err, errBoom) {
			t.Errorf("%s = %v", q, err)
		}
		delete(store.fail, q)
	}
	svc.SetMembership(nil)
	in.DestinationIDs = []string{destB}
	if got, err := svc.Update(t.Context(), by, created.PublicID, nil, in); err != nil ||
		!slices.Equal(got.DestinationIDs, []string{destB}) {
		t.Errorf("without a hook = %+v %v", got, err)
	}
}

// TestDestinationDeleted is C-11.FR-14 on the Routes: a Destination being deleted leaves each Route it belongs to, so
// each Route that is not deleted gets a new version and its hint, and its membership lock is taken in id order; a
// Route without it is untouched. It leaves each Team it belongs to after the Routes' locks, under the Teams' membership
// locks in id order (C-26.FR-6); a Team without it is untouched, and a Destination of no Team takes no Team's lock.
func TestDestinationDeleted(t *testing.T) {
	svc, store, _, _ := withDestinations(t)
	store.teamDests[9] = []int64{51, 52}
	store.teamDests[4] = []int64{51}
	store.teamDests[6] = []int64{52}
	var ids []int64
	for _, name := range []string{"one", "two", "three"} {
		in := input(name)
		in.DestinationIDs = []string{destA}
		if name == "three" {
			in.DestinationIDs = []string{destB}
		}
		r, err := svc.Create(t.Context(), by, in)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	versions := map[int64]int64{}
	for _, r := range store.rows {
		versions[r.ID] = r.Version
	}
	store.membershipLocks, store.hints = nil, nil
	if err := svc.DestinationDeleted(t.Context(), nil, 51); err != nil {
		t.Fatal(err)
	}
	for _, r := range store.rows {
		want := versions[r.ID]
		if r.ID == ids[0] || r.ID == ids[1] {
			want++
		}
		if r.Version != want {
			t.Errorf("route %s version %d, want %d", r.Name, r.Version, want)
		}
	}
	if !slices.Equal(store.membershipLocks, ids[:2]) || len(store.hints) != 2 ||
		store.hints[0] != (db.Hint{OrgID: orgID, Type: Hint, ID: store.rows[1].PublicID}) {
		t.Errorf("locks %v, hints %+v", store.membershipLocks, store.hints)
	}
	if !slices.Equal(store.teamLocks, []int64{4, 9}) || !slices.Equal(store.teamDests[9], []int64{52}) ||
		len(store.teamDests[4]) != 0 || !slices.Equal(store.teamDests[6], []int64{52}) {
		t.Errorf("team locks %v, team destinations %v", store.teamLocks, store.teamDests)
	}
	store.teamLocks = nil
	if err := svc.DestinationDeleted(t.Context(), nil, 51); err != nil || len(store.teamLocks) != 0 {
		t.Errorf("a destination of no team: %v, team locks %v", err, store.teamLocks)
	}
	store.teamDests[4] = []int64{51}
	for _, q := range []string{"BumpRoutesOfDestination", "LockRouteMembership", "Notify", "ListTeamsOfDestination",
		"LockTeamMembership", "DeleteDestinationTeams"} {
		store.fail[q] = errBoom
		if err := svc.DestinationDeleted(t.Context(), nil, 51); !errors.Is(err, errBoom) {
			t.Errorf("%s = %v", q, err)
		}
		delete(store.fail, q)
	}
}

// TestRouteStorm is C-11.FR-6 on the Route: its active Storm, since when and how many new Alert Groups it counted,
// read with the Route and the list; none when no Storm is active.
func TestRouteStorm(t *testing.T) {
	svc, store, _ := newService(t)
	created, err := svc.Create(t.Context(), by, input("r"))
	if err != nil {
		t.Fatal(err)
	}
	if created.Storm != nil {
		t.Errorf("storm %+v", created.Storm)
	}
	r := store.find(created.PublicID)
	r.StormSince = pgtype.Timestamptz{Time: t0, Valid: true}
	r.StormAlertGroupCount = pgtype.Int8{Int64: 12, Valid: true}
	got, err := svc.Get(t.Context(), created.PublicID)
	if err != nil || got.Storm == nil || !got.Storm.Since.Equal(t0) || got.Storm.AlertGroupCount != 12 {
		t.Errorf("get %+v %v", got.Storm, err)
	}
	list, err := svc.List(t.Context())
	if err != nil || list.Routes[0].Storm == nil || list.Routes[1].Storm != nil {
		t.Errorf("list %+v %v", list.Routes, err)
	}
}

// TestProfiles is C-08.FR-7: Paging and Informational with the values of defaults.md.
func TestProfiles(t *testing.T) {
	ps := Profiles()
	if len(ps) != 2 || ps[0].ID != ProfilePaging || ps[0].Name != "Paging" || ps[1].ID != ProfileInformational ||
		ps[1].Name != "Informational" {
		t.Fatalf("profiles %+v", ps)
	}
	for _, p := range ps {
		pol := p.Policy
		if p.MinimumSeverity != MinimumNone ||
			!slices.Equal(p.GroupKey, []string{"alertname", "severity", "cluster"}) ||
			pol.ReopenWindowSeconds != 900 || pol.GracePeriodSeconds != 900 || !pol.UrgentRiseRemovesAck ||
			pol.ThreadBatchingWindowSeconds != 60 || pol.StormThreshold != 20 || pol.Language != "en" ||
			pol.Templates != (Templates{}) || pol.AckTimeout.FirstIntervalSeconds != 900 ||
			pol.Reminders.FirstIntervalSeconds != 4*3600 || pol.Reminders.CapSeconds != 24*3600 || pol.AutoUnacknowledge {
			t.Errorf("%s %+v", p.ID, p)
		}
		if err := checkPolicy(pol); err != nil {
			t.Errorf("%s does not pass its own checks: %v", p.ID, err)
		}
	}
	if !slices.Equal(ps[0].Policy.SnoozeDurationsSeconds, []int64{3600, 14400, 86400}) || !ps[0].Policy.AckTimeout.Enabled ||
		!ps[0].Policy.Reminders.Enabled {
		t.Errorf("paging %+v", ps[0].Policy)
	}
	if !slices.Equal(ps[1].Policy.SnoozeDurationsSeconds, []int64{86400, 259200, 604800}) ||
		ps[1].Policy.AckTimeout.Enabled || ps[1].Policy.Reminders.Enabled {
		t.Errorf("informational %+v", ps[1].Policy)
	}
	ps[0].Policy.SnoozeDurationsSeconds[0] = 1
	if Profiles()[0].Policy.SnoozeDurationsSeconds[0] != 3600 {
		t.Error("a caller changed the built-in profile")
	}
}

// TestRefreshInfo is C-08.FR-12: muster_route_info lists exactly the Routes that are not deleted in the database, the
// Default route included, also those another replica changed; RunInfo refreshes at once, on InfoChanged and per tick.
func TestRefreshInfo(t *testing.T) {
	svc, store, _ := newService(t)
	a, _ := svc.Create(t.Context(), by, input("a"))
	list, _ := svc.List(t.Context())
	def := list.Routes[1]
	// Another replica deletes a and creates b.
	store.mu.Lock()
	store.find(a.PublicID).deleted = true
	b := Route{PublicID: "RTBBBBBBBBBBBB"}
	if _, err := store.InsertRoute(t.Context(), dbgen.InsertRouteParams{PublicID: b.PublicID, Name: "b2"}); err != nil {
		t.Fatal(err)
	}
	store.mu.Unlock()
	if err := svc.RefreshInfo(t.Context()); err != nil {
		t.Fatal(err)
	}
	if infoSeries(t, a.PublicID) != "" || infoSeries(t, def.PublicID) == "" ||
		infoSeries(t, b.PublicID) != `muster_route_info{route="`+b.PublicID+`",name="b2"} 1` {
		t.Errorf("info a %q default %q b %q", infoSeries(t, a.PublicID), infoSeries(t, def.PublicID),
			infoSeries(t, b.PublicID))
	}
	store.mu.Lock()
	store.fail["ListRouteInfo"] = errBoom
	store.mu.Unlock()
	if err := svc.RefreshInfo(t.Context()); !errors.Is(err, errBoom) {
		t.Errorf("failed = %v", err)
	}
	store.mu.Lock()
	delete(store.fail, "ListRouteInfo")
	store.find(b.PublicID).Name = "b3"
	store.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		svc.RunInfo(ctx, ticks)
		close(done)
	}()
	svc.InfoChanged()
	svc.InfoChanged()
	ticks <- t0
	deadline := time.Now().Add(5 * time.Second)
	for infoSeries(t, b.PublicID) != `muster_route_info{route="`+b.PublicID+`",name="b3"} 1` {
		if time.Now().After(deadline) {
			t.Fatalf("info %q", infoSeries(t, b.PublicID))
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
}

// templateSeries are the muster_template_errors_total series of the Route id with their values, as /metrics shows
// them.
func templateSeries(t *testing.T, id string) []string {
	t.Helper()
	rec := httptest.NewRecorder()
	metrics.Handler(nil).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	var out []string
	for line := range strings.Lines(rec.Body.String()) {
		if strings.HasPrefix(line, `muster_template_errors_total{route="`+id+`"`) {
			out = append(out, strings.TrimSpace(line))
		}
	}
	slices.Sort(out)
	return out
}

// zeroTemplateSeries are the series of muster_template_errors_total a Route has before any template error.
func zeroTemplateSeries(id string) []string {
	var out []string
	for _, template := range []string{"ack_timeout_notice", "line", "link_rule", "root_message"} {
		out = append(out, `muster_template_errors_total{route="`+id+`",destination="",template="`+template+`"} 0`)
	}
	return out
}

// TestTemplateErrorSeries: every Route that is not deleted has its series of muster_template_errors_total at zero
// before its first template error — the Default route, stored when the replica starts, and a Route created later — so
// that increase() sees the first error; a rename keeps the counts and a deletion, here or on another replica, removes
// the series.
func TestTemplateErrorSeries(t *testing.T) {
	svc, store, _ := newService(t)
	list, _ := svc.List(t.Context())
	def := list.Routes[0].PublicID
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		svc.RunInfo(ctx, nil)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !slices.Equal(templateSeries(t, def), zeroTemplateSeries(def)) {
		if time.Now().After(deadline) {
			t.Fatalf("the Default route at the start: %q", templateSeries(t, def))
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done

	a, err := svc.Create(t.Context(), by, input("a"))
	if err != nil {
		t.Fatal(err)
	}
	if got := templateSeries(t, a.PublicID); !slices.Equal(got, zeroTemplateSeries(a.PublicID)) {
		t.Errorf("after the creation = %q", got)
	}
	metrics.TemplateErrors.With(a.PublicID, "", "line").Inc()
	if _, err := svc.Update(t.Context(), by, a.PublicID, nil, input("a2")); err != nil {
		t.Fatal(err)
	}
	if err := svc.RefreshInfo(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := templateSeries(t, a.PublicID); len(got) != 4 || !slices.Contains(got,
		`muster_template_errors_total{route="`+a.PublicID+`",destination="",template="line"} 1`) {
		t.Errorf("after the rename = %q", got)
	}
	if err := svc.Delete(t.Context(), by, a.PublicID, nil); err != nil {
		t.Fatal(err)
	}
	if got := templateSeries(t, a.PublicID); len(got) != 0 {
		t.Errorf("after the deletion = %q", got)
	}

	b, err := svc.Create(t.Context(), by, input("b"))
	if err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	store.find(b.PublicID).deleted = true // on another replica
	store.mu.Unlock()
	if err := svc.RefreshInfo(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := templateSeries(t, b.PublicID); len(got) != 0 {
		t.Errorf("after a deletion elsewhere = %q", got)
	}
}

// execRecorder is a connection that records the statements it runs; it answers nothing else.
type execRecorder struct {
	dbgen.DBTX
	args [][]any
	err  error
}

func (r *execRecorder) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	r.args = append(r.args, args)
	return pgconn.CommandTag{}, r.err
}

// TestRestampAlerts: grouping records the Default route on Alerts whose Route was deleted while their Snapshot waited
// for it, in the Snapshot's transaction.
func TestRestampAlerts(t *testing.T) {
	tx := &execRecorder{}
	if err := RestampAlerts(t.Context(), tx, orgID, []int64{3, 4}, 9); err != nil {
		t.Fatal(err)
	}
	if len(tx.args) != 1 || tx.args[0][1] != int64(orgID) || !slices.Equal(tx.args[0][2].([]int64), []int64{3, 4}) {
		t.Errorf("restamped %v", tx.args)
	}
	tx.err = errBoom
	if err := RestampAlerts(t.Context(), tx, orgID, []int64{3}, 9); !errors.Is(err, errBoom) {
		t.Errorf("a failed restamp = %v", err)
	}
}

// TestOwningTeam is C-25.FR-2 and C-08.FR-1 revised: a Route names the Team that owns it, read back with its name and
// slug and recorded in the Audit log diff; an update that leaves it out keeps it and an empty one clears it; an
// unknown, malformed or deleted Team is unknown_id at /owning_team_id; and ListOwned returns the Routes of one Team or
// of the Teams of a User.
func TestOwningTeam(t *testing.T) {
	svc, store, _ := newService(t)
	ctx := t.Context()
	store.teams["TM0000000000PA"] = dbgen.LockOwningTeamRow{ID: 41, PublicID: "TM0000000000PA", Name: "Payments",
		Slug: "payments"}
	store.teams["TM0000000000SE"] = dbgen.LockOwningTeamRow{ID: 42, PublicID: "TM0000000000SE", Name: "Search",
		Slug: "search"}
	store.userTeams[5] = []string{"TM0000000000PA"}

	in := input("pay", Matcher{Label: "team", Op: "=", Value: "payments"})
	in.OwningTeamID = ptr("tm0000000000pa")
	pay, err := svc.Create(ctx, by, in)
	if err != nil {
		t.Fatal(err)
	}
	if o := pay.OwningTeam; o == nil || o.PublicID != "TM0000000000PA" || o.Name != "Payments" ||
		o.Slug != "payments" || o.ID != 41 || o.Deleted {
		t.Fatalf("owning team %+v", pay.OwningTeam)
	}
	if diff := string(store.audit[len(store.audit)-1].Diff); !strings.Contains(diff,
		`{"pointer":"/owning_team_id","after":"TM0000000000PA"}`) {
		t.Errorf("created diff %s", diff)
	}
	search := input("search")
	search.OwningTeamID = ptr("TM0000000000SE")
	if _, err := svc.Create(ctx, by, search); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, by, input("nobody's")); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"TM0000000000ZZ", "RT0000000000PA", "x"} {
		bad := input("bad")
		bad.OwningTeamID = ptr(id)
		_, err := svc.Create(ctx, by, bad)
		if f := fieldError(t, err); f.Pointer != "/owning_team_id" || f.Code != CodeUnknownID {
			t.Errorf("%s: %+v", id, f)
		}
		_, err = svc.Update(ctx, by, pay.PublicID, nil, bad)
		if f := fieldError(t, err); f.Pointer != "/owning_team_id" || f.Code != CodeUnknownID {
			t.Errorf("update %s: %+v", id, f)
		}
	}
	store.fail["LockOwningTeam"] = errBoom
	if _, err := svc.Create(ctx, by, search); !errors.Is(err, errBoom) {
		t.Errorf("failed lock = %v", err)
	}
	delete(store.fail, "LockOwningTeam")

	kept := input("pay renamed", Matcher{Label: "team", Op: "=", Value: "payments"})
	updated, err := svc.Update(ctx, by, pay.PublicID, &pay.Version, kept)
	if err != nil || updated.OwningTeam == nil || updated.OwningTeam.PublicID != "TM0000000000PA" {
		t.Fatalf("an update without the owner = %+v, %v", updated.OwningTeam, err)
	}
	kept.OwningTeamID = ptr("TM0000000000SE")
	moved, err := svc.Update(ctx, by, pay.PublicID, nil, kept)
	if err != nil || moved.OwningTeam == nil || moved.OwningTeam.Name != "Search" ||
		moved.Version != updated.Version+1 {
		t.Fatalf("moved = %+v, %v", moved, err)
	}
	if diff := string(store.audit[len(store.audit)-1].Diff); diff !=
		`[{"pointer":"/owning_team_id","before":"TM0000000000PA","after":"TM0000000000SE"}]` {
		t.Errorf("moved diff %s", diff)
	}
	kept.OwningTeamID = ptr("")
	cleared, err := svc.Update(ctx, by, pay.PublicID, nil, kept)
	if err != nil || cleared.OwningTeam != nil {
		t.Fatalf("cleared = %+v, %v", cleared.OwningTeam, err)
	}
	kept.OwningTeamID = ptr("TM0000000000PA")
	if _, err := svc.Update(ctx, by, pay.PublicID, nil, kept); err != nil {
		t.Fatal(err)
	}

	owned := func(f OwnerFilter) string {
		t.Helper()
		list, err := svc.ListOwned(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return names(list)
	}
	if got := owned(OwnerFilter{Team: "tm0000000000se"}); got != "search" {
		t.Errorf("owned by search: %s", got)
	}
	if got := owned(OwnerFilter{UserID: 5}); got != "pay renamed" {
		t.Errorf("my teams: %s", got)
	}
	if got := owned(OwnerFilter{UserID: 6}) + owned(OwnerFilter{Team: "nonsense"}); got != "" {
		t.Errorf("no teams: %s", got)
	}
	store.fail["ListUserTeams"] = errBoom
	if _, err := svc.ListOwned(ctx, OwnerFilter{UserID: 5}); !errors.Is(err, errBoom) {
		t.Errorf("failed teams = %v", err)
	}
	delete(store.fail, "ListUserTeams")
	store.fail["ListRoutes"] = errBoom
	if _, err := svc.ListOwned(ctx, OwnerFilter{Team: "TM0000000000PA"}); !errors.Is(err, errBoom) {
		t.Errorf("failed list = %v", err)
	}
}

// TestMessageLabels is C-29.FR-2: "Labels in the message" is computed from the current Group key without alertname
// and the severity label, then the Team label and namespace, until the Route has a list of its own; an omitted choice
// or list keeps the stored one, a list of its own needs a list, and names are label names given once. A change of the
// effective list — of its own, or of the Group key while it is computed — on a Route with open Alert Groups writes a
// row of route_message_labels; one that leaves the list as it was writes none.
func TestMessageLabels(t *testing.T) {
	if got := MessageLabels(nil, []string{"alertname", "system", "team", "severity"}, "severity", "team"); !slices.Equal(
		got, []string{"system", "team", "namespace"}) {
		t.Errorf("computed %v", got)
	}
	if got := MessageLabels(nil, []string{"namespace", "level"}, "level", "squad"); !slices.Equal(got,
		[]string{"namespace", "squad"}) {
		t.Errorf("computed with other labels %v", got)
	}
	if got := MessageLabels([]string{}, []string{"system"}, "severity", "team"); got == nil || len(got) != 0 {
		t.Errorf("an empty list of its own %v", got)
	}
	svc, store, c := newService(t)
	in := input("infra")
	in.GroupKey = []string{"alertname", "system", "team"}
	r, err := svc.Create(t.Context(), by, in)
	if err != nil || r.OwnMessageLabels || !slices.Equal(r.MessageLabels, []string{"system", "team", "namespace"}) {
		t.Fatalf("created %+v, %v", r, err)
	}
	store.open[r.ID] = 1
	c.Advance(time.Minute)
	// The Group key changes while the list is computed: the list follows it.
	in.GroupKey = []string{"alertname", "system", "team", "severity"}
	if got, err := svc.Update(t.Context(), by, r.PublicID, nil, in); err != nil || len(store.updates) != 0 ||
		!slices.Equal(got.MessageLabels, []string{"system", "team", "namespace"}) {
		t.Errorf("severity in the key: %+v, %v, rows %+v", got.MessageLabels, err, store.updates)
	}
	in.GroupKey = []string{"alertname", "cluster"}
	got, err := svc.Update(t.Context(), by, r.PublicID, nil, in)
	want := dbgen.InsertOpenGroupUpdateParams{OrgID: orgID, Kind: KindMessageLabels,
		RouteID: pgtype.Int8{Int64: r.ID, Valid: true}, RequestedAt: c.Now().UTC()}
	if err != nil || !slices.Equal(got.MessageLabels, []string{"cluster", "team", "namespace"}) ||
		len(store.updates) != 1 || store.updates[0] != want {
		t.Errorf("a new key: %+v, %v, rows %+v", got.MessageLabels, err, store.updates)
	}
	// A list of its own: cluster joins the labels.
	in.OwnMessageLabels, in.MessageLabels = ptr(true), []string{"system", "team", "namespace", "cluster"}
	if got, err = svc.Update(t.Context(), by, r.PublicID, nil, in); err != nil || !got.OwnMessageLabels ||
		!slices.Equal(got.MessageLabels, in.MessageLabels) || len(store.updates) != 2 ||
		store.updates[1].Kind != KindMessageLabels {
		t.Errorf("own list: %+v, %v, rows %+v", got, err, store.updates)
	}
	// Omitted, the choice and the list are kept, and the Group key no longer changes the list.
	keep := input("infra")
	keep.GroupKey = []string{"alertname"}
	if got, err = svc.Update(t.Context(), by, r.PublicID, nil, keep); err != nil || !got.OwnMessageLabels ||
		!slices.Equal(got.MessageLabels, []string{"system", "team", "namespace", "cluster"}) || len(store.updates) != 2 {
		t.Errorf("kept: %+v, %v, rows %+v", got, err, store.updates)
	}
	keep.OwnMessageLabels, keep.MessageLabels = ptr(true), []string{}
	if got, err = svc.Update(t.Context(), by, r.PublicID, nil, keep); err != nil || len(got.MessageLabels) != 0 ||
		!got.OwnMessageLabels || len(store.updates) != 3 {
		t.Errorf("an empty list of its own: %+v, %v", got, err)
	}
	// Back to the computed list, which ignores a list given beside it.
	keep.OwnMessageLabels, keep.MessageLabels = ptr(false), []string{"ignored"}
	if got, err = svc.Update(t.Context(), by, r.PublicID, nil, keep); err != nil || got.OwnMessageLabels ||
		!slices.Equal(got.MessageLabels, []string{"team", "namespace"}) || len(store.updates) != 4 {
		t.Errorf("computed again: %+v, %v", got, err)
	}
	if got, _ := svc.Get(t.Context(), r.PublicID); got.OwnMessageLabels {
		t.Errorf("read %+v", got)
	}
	// A list of its own needs a list; its names are not empty, each once, and at most 50.
	required := input("infra")
	required.OwnMessageLabels = ptr(true)
	if f := fieldError(t, func() error {
		_, err := svc.Update(t.Context(), by, r.PublicID, nil, required)
		return err
	}()); f.Pointer != "/message_labels" || f.Code != CodeRequired {
		t.Errorf("own without a list: %+v", f)
	}
	if f := fieldError(t, func() error { _, err := svc.Create(t.Context(), by, required); return err }()); f.Code !=
		CodeRequired {
		t.Errorf("created own without a list: %+v", f)
	}
	for _, tc := range []struct {
		labels  []string
		pointer string
		code    string
	}{
		{[]string{"system", ""}, "/message_labels/1", CodeInvalidFormat},
		{[]string{""}, "/message_labels/0", CodeInvalidFormat},
		{[]string{"system", "system"}, "/message_labels/1", CodeDuplicate},
		{slices.Repeat([]string{"x"}, 51), "/message_labels", CodeTooLong},
	} {
		bad := input("infra")
		bad.OwnMessageLabels, bad.MessageLabels = ptr(true), tc.labels
		if f := fieldError(t, func() error { _, err := svc.Create(t.Context(), by, bad); return err }()); f.Pointer !=
			tc.pointer || f.Code != tc.code {
			t.Errorf("%v: %+v", tc.labels, f)
		}
	}
	// A name a Group key takes is taken in a list of its own.
	odd := input("odd")
	odd.OwnMessageLabels, odd.MessageLabels = ptr(true), []string{"app-name", "k8s.app"}
	if r, err := svc.Create(t.Context(), by, odd); err != nil || !slices.Equal(r.MessageLabels, odd.MessageLabels) {
		t.Errorf("odd names of its own: %+v, %v", r, err)
	}
	created := input("own")
	created.OwnMessageLabels, created.MessageLabels = ptr(true), []string{"cluster"}
	if r, err := svc.Create(t.Context(), by, created); err != nil || !r.OwnMessageLabels ||
		!slices.Equal(r.MessageLabels, []string{"cluster"}) {
		t.Errorf("created with its own list: %+v, %v", r, err)
	}
}

// TestMessageLabelsRoundTrip is C-29.FR-2 at the boundary of the API: a Route whose Group key holds a label name
// outside Prometheus's form, `app-name`, reads with the computed list that holds it, and an update that sends the Route
// back as it was read — own_message_labels false beside that list — is taken and changes nothing; only a list of its
// own is checked.
func TestMessageLabelsRoundTrip(t *testing.T) {
	svc, store, _ := newService(t)
	in := input("apps")
	in.GroupKey = []string{"alertname", "app-name", "k8s.app"}
	r, err := svc.Create(t.Context(), by, in)
	if err != nil {
		t.Fatal(err)
	}
	read, err := svc.Get(t.Context(), r.PublicID)
	if err != nil || !slices.Equal(read.MessageLabels, []string{"app-name", "k8s.app", "team", "namespace"}) {
		t.Fatalf("read %+v, %v", read.MessageLabels, err)
	}
	store.open[r.ID] = 1
	back := in
	back.OwnMessageLabels, back.MessageLabels = ptr(read.OwnMessageLabels), read.MessageLabels
	got, err := svc.Update(t.Context(), by, r.PublicID, &read.Version, back)
	if err != nil || got.Version != read.Version || got.OwnMessageLabels || len(store.updates) != 0 {
		t.Errorf("sent back: %+v, %v, rows %+v", got, err, store.updates)
	}
}

// TestRenameRerenders is C-29.FR-1: the field Route of every open Root message names the Route, so renaming a Route
// with open Alert Groups writes a row of route_message_labels, whose run re-renders them; a Route without open Alert
// Groups writes none.
func TestRenameRerenders(t *testing.T) {
	svc, store, _ := newService(t)
	r, err := svc.Create(t.Context(), by, input("infra"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(t.Context(), by, r.PublicID, nil, input("quiet")); err != nil || len(store.updates) != 0 {
		t.Errorf("renamed without open alert groups: %v, rows %+v", err, store.updates)
	}
	store.open[r.ID] = 2
	if _, err := svc.Update(t.Context(), by, r.PublicID, nil, input("Infrastructure")); err != nil ||
		len(store.updates) != 1 || store.updates[0].Kind != KindMessageLabels || store.updates[0].RouteID.Int64 != r.ID {
		t.Errorf("renamed: %v, rows %+v", err, store.updates)
	}
}

// TestMessageSettingsRerender is C-12.FR-2, FR-3 and C-10.FR-6 for the open Root messages: a change of a Route's
// language, Snooze durations, root_message template or line template, a reset to the built-in one included, on a Route
// with open Alert Groups writes one row of route_message_settings at the business time of the change, whose run
// re-renders them; a change of the ack_timeout_notice template, which renders only a Thread reply, a second save of the
// same values and a change on a Route without open Alert Groups write none, and a save that also changes the labels or
// the name writes only the row of route_message_labels, which renders with every setting.
func TestMessageSettingsRerender(t *testing.T) {
	svc, store, c := newService(t)
	r, err := svc.Create(t.Context(), by, input("infra"))
	if err != nil {
		t.Fatal(err)
	}
	in := input("infra")
	in.Policy.Language = LanguageRussian
	if _, err := svc.Update(t.Context(), by, r.PublicID, nil, in); err != nil || len(store.updates) != 0 {
		t.Errorf("a new language without open alert groups: %v, rows %+v", err, store.updates)
	}
	store.open[r.ID] = 2
	for _, tc := range []struct {
		name   string
		change func(in *Input)
		rows   int
	}{
		{"language", func(in *Input) { in.Policy.Language = LanguageEnglish }, 1},
		{"the same language", func(in *Input) { in.Policy.Language = LanguageEnglish }, 0},
		{"snooze durations", func(in *Input) { in.Policy.SnoozeDurationsSeconds = []int64{3600, 7200} }, 1},
		{"the same snooze durations", func(in *Input) { in.Policy.SnoozeDurationsSeconds = []int64{3600, 7200} }, 0},
		{"root_message", func(in *Input) { in.Policy.Templates.RootMessage = ptr("{{ .Title }}") }, 1},
		{"line", func(in *Input) { in.Policy.Templates.Line = ptr("{{ .Labels.pod }}") }, 1},
		{"the same templates", func(*Input) {}, 0},
		{"root_message reset", func(in *Input) { in.Policy.Templates.RootMessage = nil }, 1},
		{"ack_timeout_notice", func(in *Input) { in.Policy.Templates.AckTimeoutNotice = ptr("late") }, 0},
		{"the name with a language", func(in *Input) { in.Name, in.Policy.Language = "Infra", LanguageRussian }, 1},
	} {
		c.Advance(time.Minute)
		before := len(store.updates)
		tc.change(&in)
		if _, err := svc.Update(t.Context(), by, r.PublicID, nil, in); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := len(store.updates) - before; got != tc.rows {
			t.Errorf("%s: %d rows, want %d", tc.name, got, tc.rows)
			continue
		}
		if tc.rows == 0 {
			continue
		}
		kind := KindMessageSettings
		if in.Name != "infra" {
			kind = KindMessageLabels
		}
		if u := store.updates[len(store.updates)-1]; u != (dbgen.InsertOpenGroupUpdateParams{OrgID: orgID, Kind: kind,
			RouteID: pgtype.Int8{Int64: r.ID, Valid: true}, RequestedAt: c.Now().UTC()}) {
			t.Errorf("%s: the row %+v", tc.name, u)
		}
	}
}

// ownLayout is a layout of a Route's own: Severity, Started, "Firing / total" and the label cluster, the description
// hidden and the Alert list before the key labels (C-38.AC-2).
func ownLayout() MessageLayout {
	return MessageLayout{Order: []string{BlockFields, BlockText, BlockAlerts, BlockLabels},
		Fields: []LayoutField{{Field: FieldSeverity}, {Field: FieldStarted}, {Field: FieldFiringTotal},
			{Field: FieldLabel, Label: "cluster"}},
		ShowSummary: true, ShowLabels: true, ShowAlerts: true, AlertsListed: 5, ShowLinks: true}
}

// layoutChange is the change of the last Audit log entry at /message_layout, its layouts decoded, and the pointers of
// that entry's diff.
func layoutChange(t *testing.T, store *fakeStore) (before, after *MessageLayout, pointers []string) {
	t.Helper()
	var diff []struct {
		Pointer string          `json:"pointer"`
		Before  json.RawMessage `json:"before"`
		After   json.RawMessage `json:"after"`
	}
	if err := json.Unmarshal(store.audit[len(store.audit)-1].Diff, &diff); err != nil {
		t.Fatal(err)
	}
	decode := func(raw json.RawMessage) *MessageLayout {
		if raw == nil {
			return nil
		}
		var l MessageLayout
		if err := json.Unmarshal(raw, &l); err != nil {
			t.Fatal(err)
		}
		return &l
	}
	for _, c := range diff {
		pointers = append(pointers, c.Pointer)
		if c.Pointer == messageLayoutField {
			before, after = decode(c.Before), decode(c.After)
		}
	}
	return before, after, pointers
}

// storedLayoutOf is the layout stored in the row of the Route publicID, nil while it follows Muster's default.
func storedLayoutOf(t *testing.T, store *fakeStore, publicID string) *MessageLayout {
	t.Helper()
	raw := store.find(publicID).MessageLayout
	if raw == nil {
		return nil
	}
	var l MessageLayout
	if err := json.Unmarshal(raw, &l); err != nil {
		t.Fatal(err)
	}
	return &l
}

// TestRouteMessageLayout is C-38.FR-1, FR-2, FR-4, FR-5, FR-15, AC-1 and AC-4 in the domain: a new Route and the
// Default route follow Muster's default, which a read resolves and nothing stores, so that a change of the default in
// a later release changes no Route's version; a read sent back unchanged, or with an older default, beside
// own_message_layout false stores nothing and keeps the version; a layout of its own is stored as given and recorded
// with Muster's default before it; an update that omits the choice keeps it, and omits the layout keeps it too; a
// layout that the checks refuse, or a stale version, changes nothing; a choice of its own without a layout to keep is
// required; and the reset stores null again, records the layout it leaves, and leaves "Labels in the message" and their
// own setting as they are.
func TestRouteMessageLayout(t *testing.T) {
	svc, store, _ := newService(t)
	def := DefaultMessageLayout()
	in := input("infra")
	in.OwnMessageLabels, in.MessageLabels = ptr(true), []string{"cluster", "namespace"}
	r, err := svc.Create(t.Context(), by, in)
	if err != nil || r.OwnMessageLayout || !r.MessageLayout.Equal(def) || storedLayoutOf(t, store, r.PublicID) != nil {
		t.Fatalf("created %+v, %v", r.MessageLayout, err)
	}
	if _, after, _ := layoutChange(t, store); after == nil || !after.Equal(def) {
		t.Errorf("the creation records the layout %+v", after)
	}
	list, err := svc.List(t.Context())
	if err != nil || list.Routes[1].OwnMessageLayout || !list.Routes[1].IsDefault ||
		!list.Routes[1].MessageLayout.Equal(def) || !list.Routes[0].MessageLayout.Equal(def) {
		t.Errorf("listed %+v, %v", list.Routes, err)
	}

	// Sent back as read, or with the default of an earlier release, beside own_message_layout false: nothing changes.
	read, err := svc.Get(t.Context(), r.PublicID)
	if err != nil {
		t.Fatal(err)
	}
	audits := len(store.audit)
	older := def
	older.AlertsListed, older.Fields = 3, def.Fields[:3]
	for name, l := range map[string]MessageLayout{"as read": read.MessageLayout, "an older default": older} {
		back := in
		back.OwnMessageLayout, back.MessageLayout = ptr(false), &l
		got, err := svc.Update(t.Context(), by, r.PublicID, &read.Version, back)
		if err != nil || got.Version != read.Version || got.OwnMessageLayout || !got.MessageLayout.Equal(def) ||
			len(store.audit) != audits || storedLayoutOf(t, store, r.PublicID) != nil {
			t.Errorf("sent back %s: version %d, %+v, %v", name, got.Version, got.MessageLayout, err)
		}
	}

	// A layout of its own is stored as given, and recorded with Muster's default before it.
	mine := ownLayout()
	save := in
	save.OwnMessageLayout, save.MessageLayout = ptr(true), &mine
	got, err := svc.Update(t.Context(), by, r.PublicID, &read.Version, save)
	if err != nil || !got.OwnMessageLayout || !got.MessageLayout.Equal(mine) || got.Version != read.Version+1 ||
		len(store.audit) != audits+1 {
		t.Fatalf("saved %+v, version %d, %v", got.MessageLayout, got.Version, err)
	}
	if stored := storedLayoutOf(t, store, r.PublicID); stored == nil || !stored.Equal(mine) {
		t.Errorf("stored %+v", stored)
	}
	before, after, pointers := layoutChange(t, store)
	if before == nil || !before.Equal(def) || after == nil || !after.Equal(mine) ||
		!slices.Equal(pointers, []string{"/own_message_layout", "/message_layout"}) {
		t.Errorf("the diff %v: %+v -> %+v", pointers, before, after)
	}
	if d := lastDiff(t, store); d["/own_message_layout"] != "false -> true" {
		t.Errorf("the diff of the choice %v", d)
	}

	// Omitted, the choice and the layout are kept; a layout without the choice replaces the Route's own.
	keep := in
	if got, err = svc.Update(t.Context(), by, r.PublicID, nil, keep); err != nil || !got.OwnMessageLayout ||
		!got.MessageLayout.Equal(mine) || got.Version != read.Version+1 {
		t.Errorf("kept: %+v, %v", got.MessageLayout, err)
	}
	keep.OwnMessageLayout = ptr(true)
	if got, err = svc.Update(t.Context(), by, r.PublicID, nil, keep); err != nil || !got.MessageLayout.Equal(mine) ||
		got.Version != read.Version+1 {
		t.Errorf("own without a layout kept: %+v, %v", got.MessageLayout, err)
	}
	three := mine
	three.AlertsListed = 3
	keep.OwnMessageLayout, keep.MessageLayout = nil, &three
	if got, err = svc.Update(t.Context(), by, r.PublicID, nil, keep); err != nil || !got.MessageLayout.Equal(three) ||
		got.Version != read.Version+2 {
		t.Errorf("a layout without the choice: %+v, %v", got.MessageLayout, err)
	}

	// The refusals change nothing.
	version := got.Version
	for _, tc := range []struct {
		name          string
		change        func(*MessageLayout)
		pointer, code string
	}{
		{"a field twice", func(l *MessageLayout) { l.Fields = append(l.Fields, LayoutField{Field: FieldSeverity}) },
			"/message_layout/fields/4", CodeDuplicate},
		{"a bad label", func(l *MessageLayout) { l.Fields[3].Label = "bad name!" }, "/message_layout/fields/3/label",
			CodeInvalidFormat},
		{"eleven fields", func(l *MessageLayout) {
			for _, name := range []string{"a", "b", "c", "d", "e", "f", "g"} {
				l.Fields = append(l.Fields, LayoutField{Field: FieldLabel, Label: name})
			}
		}, "/message_layout/fields", CodeTooLong},
		{"no values", func(l *MessageLayout) { l.AlertsListed = 0 }, "/message_layout/alerts_listed", CodeOutOfRange},
		{"21 values", func(l *MessageLayout) { l.AlertsListed = 21 }, "/message_layout/alerts_listed", CodeOutOfRange},
	} {
		bad := ownLayout()
		tc.change(&bad)
		refused := in
		refused.OwnMessageLayout, refused.MessageLayout = ptr(true), &bad
		if f := fieldError(t, func() error {
			_, err := svc.Update(t.Context(), by, r.PublicID, &version, refused)
			return err
		}()); f.Pointer != tc.pointer || f.Code != tc.code {
			t.Errorf("%s: %+v", tc.name, f)
		}
		if f := fieldError(t, func() error { _, err := svc.Create(t.Context(), by, refused); return err }()); f.Pointer !=
			tc.pointer || f.Code != tc.code {
			t.Errorf("%s on a creation: %+v", tc.name, f)
		}
	}
	stale := version - 1
	if _, err := svc.Update(t.Context(), by, r.PublicID, &stale, save); !errors.Is(err, ErrVersionMismatch) {
		t.Errorf("a stale version: %v", err)
	}
	if now, _ := svc.Get(t.Context(), r.PublicID); now.Version != version || !now.MessageLayout.Equal(three) {
		t.Errorf("after the refusals: version %d, %+v", now.Version, now.MessageLayout)
	}

	// The reset stores null again and records the layout it leaves; "Labels in the message" stay their own.
	reset := input("infra")
	reset.OwnMessageLayout, reset.MessageLayout = ptr(false), &three
	if got, err = svc.Update(t.Context(), by, r.PublicID, &version, reset); err != nil || got.OwnMessageLayout ||
		!got.MessageLayout.Equal(def) || storedLayoutOf(t, store, r.PublicID) != nil || !got.OwnMessageLabels ||
		!slices.Equal(got.MessageLabels, []string{"cluster", "namespace"}) {
		t.Errorf("reset: %+v, labels %v, %v", got.MessageLayout, got.MessageLabels, err)
	}
	if before, after, pointers := layoutChange(t, store); before == nil || !before.Equal(three) || after == nil ||
		!after.Equal(def) || !slices.Equal(pointers, []string{"/own_message_layout", "/message_layout"}) {
		t.Errorf("the diff of the reset %v: %+v -> %+v", pointers, before, after)
	}

	// A layout of its own needs a layout, unless the Route has one; a creation may give one.
	required := input("infra")
	required.OwnMessageLayout = ptr(true)
	if f := fieldError(t, func() error {
		_, err := svc.Update(t.Context(), by, r.PublicID, nil, required)
		return err
	}()); f.Pointer != "/message_layout" || f.Code != CodeRequired {
		t.Errorf("own without a layout: %+v", f)
	}
	required.Name = "new"
	if f := fieldError(t, func() error { _, err := svc.Create(t.Context(), by, required); return err }()); f.Code !=
		CodeRequired {
		t.Errorf("created own without a layout: %+v", f)
	}
	required.MessageLayout = &mine
	if c, err := svc.Create(t.Context(), by, required); err != nil || !c.OwnMessageLayout ||
		!c.MessageLayout.Equal(mine) || storedLayoutOf(t, store, c.PublicID) == nil {
		t.Errorf("created with a layout: %+v, %v", c.MessageLayout, err)
	}
}

// TestRouteMessageLayoutUnreadable: a stored layout that does not parse, or that parses but the checks refuse — a JSON
// null, a field or a block of a later version, an Alert list of 0 values, an order without a block — never takes the
// Routes down nor breaks the API's enums: the Route and the list read it as Muster's default marked as the Route's
// own, and sent back unchanged it writes nothing; the reset stores null, which repairs the Route, with the Audit log of
// the choice; and a new layout replaces the value.
func TestRouteMessageLayoutUnreadable(t *testing.T) {
	svc, store, _ := newService(t)
	def := DefaultMessageLayout()
	r, err := svc.Create(t.Context(), by, input("infra"))
	if err != nil {
		t.Fatal(err)
	}
	valid := `"show_summary":true,"show_description":true,"show_labels":true,"show_alerts":true,"show_links":true}`
	four := `{"order":["fields","text","labels","alerts"],`
	var read Route
	for name, bad := range map[string]string{
		"not JSON":       `{"order":`,
		"a JSON null":    `null`,
		"a later field":  four + `"fields":[{"field":"owner"}],"alerts_listed":5,` + valid,
		"a later block":  `{"order":["fields","text","labels","alerts","footer"],"fields":[],"alerts_listed":5,` + valid,
		"no values":      four + `"fields":[],"alerts_listed":0,` + valid,
		"a block absent": `{"order":["fields","text","labels"],"fields":[],"alerts_listed":5,` + valid,
	} {
		store.find(r.PublicID).MessageLayout = []byte(bad)
		if read, err = svc.Get(t.Context(), r.PublicID); err != nil || !read.OwnMessageLayout ||
			!read.MessageLayout.Equal(def) {
			t.Fatalf("%s: get %+v, %v", name, read.MessageLayout, err)
		}
		if list, err := svc.List(t.Context()); err != nil || !list.Routes[0].OwnMessageLayout ||
			!list.Routes[0].MessageLayout.Equal(def) {
			t.Errorf("%s: list %+v, %v", name, list.Routes, err)
		}
		audits := len(store.audit)
		back := input("infra")
		back.OwnMessageLayout, back.MessageLayout = ptr(true), &read.MessageLayout
		if got, err := svc.Update(t.Context(), by, r.PublicID, &read.Version, back); err != nil ||
			got.Version != read.Version || len(store.audit) != audits ||
			string(store.find(r.PublicID).MessageLayout) != bad {
			t.Errorf("%s: sent back version %d, %v, stored %s", name, got.Version, err,
				store.find(r.PublicID).MessageLayout)
		}
	}
	bad := []byte(`{"order":`)
	store.find(r.PublicID).MessageLayout = bad
	reset := input("infra")
	reset.OwnMessageLayout = ptr(false)
	got, err := svc.Update(t.Context(), by, r.PublicID, &read.Version, reset)
	if err != nil || got.OwnMessageLayout || !got.MessageLayout.Equal(def) || got.Version != read.Version+1 ||
		store.find(r.PublicID).MessageLayout != nil {
		t.Fatalf("reset: %+v, %v, stored %s", got, err, store.find(r.PublicID).MessageLayout)
	}
	if d := lastDiff(t, store); len(d) != 1 || d["/own_message_layout"] != "true -> false" {
		t.Errorf("the reset recorded %v", d)
	}
	if again, err := svc.Get(t.Context(), r.PublicID); err != nil || again.OwnMessageLayout {
		t.Errorf("read after the reset: %+v, %v", again.OwnMessageLayout, err)
	}

	store.find(r.PublicID).MessageLayout = bad
	mine := ownLayout()
	replace := input("infra")
	replace.OwnMessageLayout, replace.MessageLayout = ptr(true), &mine
	if got, err := svc.Update(t.Context(), by, r.PublicID, nil, replace); err != nil || !got.MessageLayout.Equal(mine) ||
		storedLayoutOf(t, store, r.PublicID) == nil || !storedLayoutOf(t, store, r.PublicID).Equal(mine) {
		t.Errorf("replaced: %+v, %v", got.MessageLayout, err)
	}
}

// TestRouteMessageLayoutRerender is C-38.FR-9, FR-14 and AC-12 in the domain: on a Route with open Alert Groups, a
// save that changes the stored layout — a first layout of its own, even one equal to Muster's default, another layout
// or the reset — writes one row of route_message_settings at the business time of the save; a save of the same layout
// and a read sent back write none, nor does a change on a Route without open Alert Groups; a save that also renames
// the Route writes only the row of route_message_labels, which renders with every setting; and one save of a layout
// that also removes the Route's Root message template writes both with one Audit log entry naming both.
func TestRouteMessageLayoutRerender(t *testing.T) {
	svc, store, c := newService(t)
	in := input("infra")
	in.Policy.Templates.RootMessage = ptr("{{ .Title }}")
	r, err := svc.Create(t.Context(), by, in)
	if err != nil {
		t.Fatal(err)
	}
	mine, def := ownLayout(), DefaultMessageLayout()
	in.OwnMessageLayout, in.MessageLayout = ptr(true), &def
	if _, err := svc.Update(t.Context(), by, r.PublicID, nil, in); err != nil || len(store.updates) != 0 {
		t.Errorf("a layout without open alert groups: %v, rows %+v", err, store.updates)
	}
	in.OwnMessageLayout = ptr(false)
	if _, err := svc.Update(t.Context(), by, r.PublicID, nil, in); err != nil || len(store.updates) != 0 {
		t.Errorf("reset without open alert groups: %v, rows %+v", err, store.updates)
	}
	store.open[r.ID] = 2
	three := mine
	three.AlertsListed = 3
	for _, tc := range []struct {
		name   string
		change func(in *Input)
		rows   int
	}{
		{"the default as its own", func(in *Input) { in.OwnMessageLayout, in.MessageLayout = ptr(true), &def }, 1},
		{"the same layout", func(*Input) {}, 0},
		{"a layout of its own", func(in *Input) { in.MessageLayout = &mine }, 1},
		{"the same layout again", func(in *Input) { in.MessageLayout = &mine }, 0},
		{"omitted", func(in *Input) { in.OwnMessageLayout, in.MessageLayout = nil, nil }, 0},
		{"another layout", func(in *Input) { in.MessageLayout = &three }, 1},
		{"reset", func(in *Input) { in.OwnMessageLayout, in.MessageLayout = ptr(false), &three }, 1},
		{"sent back", func(in *Input) { in.MessageLayout = &def }, 0},
		{"a layout with a rename", func(in *Input) {
			in.Name, in.OwnMessageLayout, in.MessageLayout = "Infra", ptr(true), &mine
		}, 1},
	} {
		c.Advance(time.Minute)
		before := len(store.updates)
		tc.change(&in)
		if _, err := svc.Update(t.Context(), by, r.PublicID, nil, in); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := len(store.updates) - before; got != tc.rows {
			t.Errorf("%s: %d rows, want %d", tc.name, got, tc.rows)
			continue
		}
		if tc.rows == 0 {
			continue
		}
		kind := KindMessageSettings
		if in.Name != "infra" {
			kind = KindMessageLabels
		}
		if u := store.updates[len(store.updates)-1]; u != (dbgen.InsertOpenGroupUpdateParams{OrgID: orgID, Kind: kind,
			RouteID: pgtype.Int8{Int64: r.ID, Valid: true}, RequestedAt: c.Now().UTC()}) {
			t.Errorf("%s: the row %+v", tc.name, u)
		}
	}

	// "Remove the template" with a layout: one save, one Audit log entry, one row.
	c.Advance(time.Minute)
	rows, audits := len(store.updates), len(store.audit)
	removed := input("Infra")
	removed.OwnMessageLayout, removed.MessageLayout = ptr(true), &three
	removed.Policy.Templates.RootMessage = nil
	got, err := svc.Update(t.Context(), by, r.PublicID, nil, removed)
	if err != nil || got.Policy.Templates.RootMessage != nil || !got.MessageLayout.Equal(three) ||
		len(store.audit) != audits+1 || len(store.updates) != rows+1 || store.updates[rows].Kind != KindMessageSettings {
		t.Fatalf("removed the template with a layout: %+v, %v, %d entries, rows %+v", got.MessageLayout, err,
			len(store.audit)-audits, store.updates[rows:])
	}
	if _, _, pointers := layoutChange(t, store); !slices.Equal(pointers,
		[]string{"/message_layout", "/policy/templates/root_message"}) {
		t.Errorf("the diff names %v", pointers)
	}
}

// TestStormSummariesHook is C-11.FR-6 and C-12.FR-10 (#542): a save that renames the Route or changes its language runs
// the hook of delivery with the Route, which brings the Storm summary of an active Storm current, whether or not the
// Route has open Alert Groups; a save that changes neither runs none, and a failing hook fails the save.
func TestStormSummariesHook(t *testing.T) {
	svc, store, _ := newService(t)
	r, err := svc.Create(t.Context(), by, input("infra"))
	if err != nil {
		t.Fatal(err)
	}
	var calls []int64
	svc.SetStormSummaries(func(_ context.Context, _ dbgen.DBTX, routeID int64) error {
		calls = append(calls, routeID)
		return store.fail["storm summaries"]
	})
	in := input("infra")
	for _, tc := range []struct {
		name   string
		change func(in *Input)
		calls  int
	}{
		{"snooze durations", func(in *Input) { in.Policy.SnoozeDurationsSeconds = []int64{3600} }, 0},
		{"language", func(in *Input) { in.Policy.Language = LanguageRussian }, 1},
		{"the same language", func(*Input) {}, 0},
		{"name", func(in *Input) { in.Name = "Infra" }, 1},
		{"name and language", func(in *Input) { in.Name, in.Policy.Language = "infra", LanguageEnglish }, 1},
	} {
		before := len(calls)
		tc.change(&in)
		if _, err := svc.Update(t.Context(), by, r.PublicID, nil, in); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := len(calls) - before; got != tc.calls || (got > 0 && calls[len(calls)-1] != r.ID) {
			t.Errorf("%s: calls %v, want %d of route %d", tc.name, calls[before:], tc.calls, r.ID)
		}
	}
	store.fail["storm summaries"] = errBoom
	in.Name = "renamed"
	if _, err := svc.Update(t.Context(), by, r.PublicID, nil, in); !errors.Is(err, errBoom) {
		t.Errorf("a failing hook: %v", err)
	}
}

// TestRouteDestinationEntries is C-26.FR-1, FR-2 and C-08.FR-1 revised: a Route takes destination_entries with their
// Severity conditions, any by default; destination_ids alone keeps the stored condition of each Destination it keeps
// and gives a new one any; both together take the entries; neither keeps the stored entries. A changed condition is
// written without the membership hook, a Destination named twice in the entries is a duplicate and an unknown condition
// is refused. deliver_to_teams is off and run_team_chains on by default, an update that omits them keeps them, and every
// change is in the Audit log diff.
func TestRouteDestinationEntries(t *testing.T) {
	svc, store, _, calls := withDestinations(t)
	ctx := t.Context()
	diffOf := func() map[string]audit.Change {
		var diff []audit.Change
		_ = json.Unmarshal(store.audit[len(store.audit)-1].Diff, &diff)
		out := map[string]audit.Change{}
		for _, ch := range diff {
			out[ch.Pointer] = ch
		}
		return out
	}
	in := input("teams")
	in.DestinationEntries = &[]DestinationEntry{{DestinationID: destA, Condition: ConditionCritical},
		{DestinationID: destB}}
	created, err := svc.Create(ctx, by, in)
	if err != nil {
		t.Fatal(err)
	}
	want := []DestinationEntry{{DestinationID: destA, Condition: ConditionCritical},
		{DestinationID: destB, Condition: ConditionAny}}
	if !slices.Equal(created.DestinationEntries, want) || !slices.Equal(created.DestinationIDs, []string{destA, destB}) ||
		created.DeliverToTeams || !created.RunTeamChains || len(*calls) != 0 {
		t.Fatalf("created %+v %v, hook %+v", created.DestinationEntries, created.DestinationIDs, *calls)
	}
	if d := diffOf(); d["/destination_entries"].After == nil || d["/run_team_chains"].After != true {
		t.Errorf("creation diff %+v", d)
	}

	// destination_ids alone keeps the condition of A and gives the new one any.
	upd := input("teams")
	upd.DestinationIDs = []string{destA}
	got, err := svc.Update(ctx, by, created.PublicID, nil, upd)
	if err != nil || !slices.Equal(got.DestinationEntries, want[:1]) {
		t.Fatalf("destination_ids alone %+v, %v", got.DestinationEntries, err)
	}
	upd.DestinationIDs = []string{destB, destA}
	if got, err = svc.Update(ctx, by, created.PublicID, nil, upd); err != nil || !slices.Equal(got.DestinationEntries, want) {
		t.Fatalf("destination_ids adding B %+v, %v", got.DestinationEntries, err)
	}

	// Both: the entries win; changed conditions and the option turned on run the hook once, which publishes the open
	// Alert Groups where they now reach (C-26.FR-6), and the options change.
	hooks := len(*calls)
	upd.DestinationEntries = &[]DestinationEntry{{DestinationID: destA, Condition: ConditionBelowCritical},
		{DestinationID: destB, Condition: ConditionCritical}}
	upd.DestinationIDs = []string{destA}
	upd.DeliverToTeams, upd.RunTeamChains = new(true), new(false)
	if got, err = svc.Update(ctx, by, created.PublicID, nil, upd); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.DestinationEntries, *upd.DestinationEntries) || !got.DeliverToTeams || got.RunTeamChains ||
		len(*calls) != hooks+1 || !(*calls)[hooks].ToTeamsAfter || (*calls)[hooks].ToTeamsBefore ||
		(*calls)[hooks].After[0].Condition != ConditionBelowCritical || (*calls)[hooks].Added() != nil ||
		store.calls["SetRouteDestinationConditions"] != 1 {
		t.Errorf("both %+v %v %v, hooks %d", got.DestinationEntries, got.DeliverToTeams, got.RunTeamChains,
			len(*calls)-hooks)
	}
	d := diffOf()
	if _, ok := d["/destination_ids"]; ok {
		t.Errorf("a change of conditions only changed the ids: %+v", d)
	}
	for _, p := range []string{"/destination_entries", "/deliver_to_teams", "/run_team_chains"} {
		if _, ok := d[p]; !ok {
			t.Errorf("no %s in the diff %+v", p, d)
		}
	}

	// Neither: the entries and the options are kept, and nothing changes.
	keep := input("teams")
	version := got.Version
	if got, err = svc.Update(ctx, by, created.PublicID, nil, keep); err != nil || got.Version != version ||
		!slices.Equal(got.DestinationEntries, *upd.DestinationEntries) || !got.DeliverToTeams || got.RunTeamChains {
		t.Errorf("neither %+v, %v", got, err)
	}

	for name, c := range map[string]struct {
		entries []DestinationEntry
		pointer string
		code    string
	}{
		"twice":     {[]DestinationEntry{{DestinationID: destA}, {DestinationID: strings.ToLower(destA)}}, "/destination_entries/1/destination_id", CodeDuplicate},
		"unknown":   {[]DestinationEntry{{DestinationID: destA}, {DestinationID: destGone}}, "/destination_entries/1/destination_id", CodeUnknownID},
		"malformed": {[]DestinationEntry{{DestinationID: "nope"}}, "/destination_entries/0/destination_id", CodeUnknownID},
		"condition": {[]DestinationEntry{{DestinationID: destA, Condition: "warning"}}, "/destination_entries/0/severity_condition", CodeInvalidFormat},
	} {
		bad := input("teams")
		bad.DestinationEntries = &c.entries
		if f := fieldError(t, func() error {
			_, err := svc.Update(ctx, by, created.PublicID, nil, bad)
			return err
		}()); f.Pointer != c.pointer || f.Code != c.code {
			t.Errorf("%s: %+v", name, f)
		}
	}
	store.fail["SetRouteDestinationConditions"] = errBoom
	upd.DestinationEntries = &[]DestinationEntry{{DestinationID: destA}, {DestinationID: destB}}
	if _, err := svc.Update(ctx, by, created.PublicID, nil, upd); !errors.Is(err, errBoom) {
		t.Errorf("a failing write of the conditions: %v", err)
	}
}

// TestRouteDropsDeletedDestinations: an entry of a deleted Destination, which a save that raced the Destination's
// deletion may leave behind and no read returns, is dropped by the next save of the Route's entries.
func TestRouteDropsDeletedDestinations(t *testing.T) {
	svc, store, _, _ := withDestinations(t)
	in := input("r")
	in.DestinationIDs = []string{destA, destB}
	created, err := svc.Create(t.Context(), by, in)
	if err != nil {
		t.Fatal(err)
	}
	store.deleted[destB] = true
	in.DestinationIDs = nil
	in.DestinationEntries = &[]DestinationEntry{{DestinationID: destA, Condition: ConditionCritical}}
	if _, err := svc.Update(t.Context(), by, created.PublicID, nil, in); err != nil {
		t.Fatal(err)
	}
	if l := store.links[created.ID]; len(l) != 1 || l[0].dest != 51 {
		t.Errorf("the entries after the save %+v", l)
	}
}
