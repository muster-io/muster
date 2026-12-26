// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/managedby"
	"github.com/muster-io/muster/internal/messageprofiles/dbgen"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/publicid"
)

type impactQueries interface {
	CheckDraftReferences(context.Context, dbgen.CheckDraftReferencesParams) (bool, error)
	ImpactOrganization(context.Context, int64) (dbgen.ImpactOrganizationRow, error)
	ImpactPermissions(context.Context, dbgen.ImpactPermissionsParams) ([]string, error)
	ImpactTeams(context.Context, int64) ([]dbgen.ImpactTeamsRow, error)
	ImpactProfiles(context.Context, int64) ([]dbgen.ImpactProfilesRow, error)
	ImpactRoutes(context.Context, dbgen.ImpactRoutesParams) ([]dbgen.ImpactRoutesRow, error)
	ApplyRouteChoice(context.Context, dbgen.ApplyRouteChoiceParams) (int64, error)
	ApplyProfileDefault(context.Context, dbgen.ApplyProfileDefaultParams) (int64, error)
	ApplyProfileChange(context.Context, dbgen.ApplyProfileChangeParams) (int64, error)
	ReleaseDeletedRoutes(context.Context, dbgen.ReleaseDeletedRoutesParams) error
	RemoveProfile(context.Context, dbgen.RemoveProfileParams) (int64, error)
	Notify(context.Context, db.Hint) error
}

// WithImpact supplies the replica's Keyring for confirmations.
func (s *Service) WithImpact(keys *keyring.Keyring) *Service {
	s.keys = keys
	return s
}

// ImpactRequest carries the authenticated principal and credential. Permissions
// from request authentication are an upper bound even if a Role has just changed.
type ImpactRequest struct {
	Requester
	SessionID    int64
	Permissions  []string
	Proposal     Proposal
	Version      *int64
	Apply        bool
	Confirmation string
}

// ChangeProfile shares the entire read and planning path. Neither a preview
// nor an incomplete proposal reaches the writer.
func (s *Service) ChangeProfile(ctx context.Context, in ImpactRequest) (Impact, error) {
	var out Impact
	var afterCommit func()
	err := s.store.InTx(ctx, func(q Queries) error {
		if _, err := q.LockOrganization(ctx, s.orgID); err != nil {
			return fmt.Errorf("lock the Organization for analysis: %w", err)
		}
		p, err := s.analyze(ctx, q, in)
		if err != nil {
			// A once-valid selection or dependency can have disappeared or
			// become incompatible. Require another preview in either case.
			if _, bad := errors.AsType[*FieldError](err); in.Apply && (bad || errors.Is(err, ErrNotFound) || errors.Is(err, ErrBuiltinImmutable)) {
				return organization.ErrProfileImpactRequired
			}
			return err
		}
		if !p.Complete {
			if in.Apply {
				return organization.ErrProfileImpactRequired
			}
			out = p.Impact
			return nil
		}
		payload, err := json.Marshal(struct {
			Organization, Session int64
			Actor                 audit.Actor
			Proposal              Proposal
			Impact                Impact
		}{s.orgID, in.SessionID, in.Actor, in.Proposal, p.Impact})
		if err != nil {
			return fmt.Errorf("encode Message profile analysis: %w", err)
		}
		if !in.Apply {
			mac, id, err := s.keys.Sign(keyring.PurposeMessageProfileChange, payload)
			if err != nil {
				return errors.New("cannot confirm Message profile changes")
			}
			out = p.Impact
			out.Confirmation = id + "." + base64.RawURLEncoding.EncodeToString(mac)
			return nil
		}
		if !s.confirmed(in.Confirmation, payload) {
			return organization.ErrProfileImpactRequired
		}
		if afterCommit, err = s.apply(ctx, q, p, in.Requester); err != nil {
			return err
		}
		out = p.Impact
		out.Applied = true
		return nil
	})
	if err != nil {
		return Impact{}, err
	}
	if afterCommit != nil {
		afterCommit()
	}
	return out, nil
}

func (s *Service) confirmed(proof string, data []byte) bool {
	id, encoded, ok := strings.Cut(proof, ".")
	if !ok || !s.keys.Holds(id) {
		return false
	}
	mac, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || strings.ContainsAny(encoded, "\r\n") {
		return false
	}
	valid, err := s.keys.Verify(keyring.PurposeMessageProfileChange, id, data, mac)
	return valid && err == nil
}

func (s *Service) analyze(ctx context.Context, q Queries, in ImpactRequest) (*plan, error) {
	permissions, err := q.ImpactPermissions(ctx, dbgen.ImpactPermissionsParams{
		OrgID: s.orgID, ActorID: in.Actor.ID, ActorPublicID: in.Actor.PublicID, TokenID: in.Actor.TokenID, SessionID: in.SessionID, Now: s.business.Now().UTC()})
	if err != nil {
		return nil, fmt.Errorf("check current Message profile permissions: %w", err)
	}
	var rights []string
	for _, right := range permissions {
		if slices.Contains(in.Permissions, right) {
			rights = append(rights, right)
		}
	}
	for _, right := range []string{profileRead, in.Proposal.InitiatingRight()} {
		if !slices.Contains(rights, right) {
			return nil, Denied(right)
		}
	}
	if err := in.Proposal.validate(); err != nil {
		return nil, err
	}
	if in.Apply && in.Confirmation == "" {
		return nil, organization.ErrProfileImpactRequired
	}
	g, err := s.loadGraph(ctx, q, in.Proposal)
	if err != nil {
		return nil, err
	}
	p, err := s.planChange(g, in.Proposal, in.Version, rights)
	if err != nil {
		return nil, err
	}
	if p.Action == deleteBlock {
		if err := s.lockRetainedRules(ctx, q, p, slices.Contains(rights, "link-rules:read")); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// A block deletion rewrites the profile and only the Route layers it
// affects. Check the references that survive, including hidden channels,
// under the same share locks as an ordinary document write.
func (s *Service) lockRetainedRules(ctx context.Context, q Queries, p *plan, canRead bool) error {
	ids := Draft{Document: p.nextDoc}.RuleIDs()
	for _, e := range p.Routes {
		if e.Effect == "remove_block" {
			ids = append(ids, e.After.draft(Document{}).RuleIDs()...)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if !canRead {
		return ErrRuleRead
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	found, err := q.LockProfileRules(ctx, dbgen.LockProfileRulesParams{OrgID: s.orgID, Ids: ids})
	if err != nil {
		return fmt.Errorf("check retained Link rules: %w", err)
	}
	if len(found) != len(ids) {
		return fieldError("/block_id", "unknown_id", "Remove missing Link rule references before deleting the block.")
	}
	return nil
}

func (s *Service) loadGraph(ctx context.Context, q Queries, in Proposal) (*graph, error) {
	org, err := q.ImpactOrganization(ctx, s.orgID)
	if err != nil {
		return nil, fmt.Errorf("read Organization for analysis: %w", err)
	}
	teams, err := q.ImpactTeams(ctx, s.orgID)
	if err != nil {
		return nil, fmt.Errorf("read Team revisions: %w", err)
	}
	profiles, err := q.ImpactProfiles(ctx, s.orgID)
	if err != nil {
		return nil, fmt.Errorf("read Message profile revisions: %w", err)
	}
	g := &graph{org: org, teams: map[string]dbgen.ImpactTeamsRow{}, profiles: map[string]dbgen.ImpactProfilesRow{}}
	for _, t := range teams {
		g.teams[t.PublicID] = t
	}
	for _, row := range profiles {
		g.profiles[row.PublicID] = row
	}
	if in.InitiatingRight() == profileWrite {
		if g.subject, err = s.get(ctx, q, value(in.ProfileID)); err != nil {
			return nil, err
		}
	}
	g.routes, err = q.ImpactRoutes(ctx, dbgen.ImpactRoutesParams{OrgID: s.orgID, AllRoutes: in.Action == changeDefault,
		RouteID: publicid.Normalize(in.RouteID), ProfileID: g.subject.PublicID, Inherited: org.DefaultProfile})
	if err != nil {
		return nil, fmt.Errorf("read affected Routes: %w", err)
	}
	return g, nil
}

// Persist the final choices before making the old profile unavailable. No
// Alert Group, delivery or independent template is part of these updates.
func (s *Service) apply(ctx context.Context, q Queries, p *plan, by Requester) (func(), error) {
	now := s.business.Now().UTC()
	var entries []audit.Entry
	for i, r := range p.graph.routes {
		e := p.Routes[i]
		if e.Effect == "follow" || e.Effect == "unchanged" && (p.TargetID != r.PublicID || !p.proposal.ManagedBy.Given) {
			continue
		}
		entry, err := s.applyRoute(ctx, q, p, r, e, now)
		if err != nil {
			return nil, err
		}
		if len(entry.Diff) > 0 {
			entries = append(entries, entry)
		}
	}
	if p.Action == changeDefault || p.DefaultProfileID != value(p.NewDefaultProfileID) {
		entry, err := s.applyDefault(ctx, q, p, now)
		if err != nil {
			return nil, err
		}
		if len(entry.Diff) > 0 {
			entries = append(entries, entry)
		}
	}
	if p.graph.subject.PublicID != "" {
		entry, err := s.applySubject(ctx, q, p, now)
		if err != nil {
			return nil, err
		}
		if len(entry.Diff) > 0 {
			entries = append(entries, entry)
		}
	}
	for i := range entries {
		e := &entries[i]
		e.OrgID, e.Actor, e.Transport, e.SourceAddress = s.orgID, by.Actor, by.Transport, by.Address
	}
	return s.audit.RecordBatch(ctx, q, entries)
}

func (p *plan) mark(id string, previous *string) *string {
	if p.TargetID != id {
		return previous
	}
	return p.proposal.ManagedBy.Apply(previous)
}

func rowChanged(n int64, err error) error {
	if err != nil {
		return fmt.Errorf("apply Message profile change: %w", err)
	}
	if n != 1 {
		return organization.ErrProfileImpactRequired
	}
	return nil
}

type choiceView struct {
	Owner     *string         `json:"owning_team_id"`
	Labels    *[]string       `json:"message_labels"`
	OwnLayout bool            `json:"own_message_layout"`
	Layout    json.RawMessage `json:"message_layout"`
	Profile   any             `json:"message_profile"`
	ManagedBy *string         `json:"managed_by"`
}

func (r RouteState) auditView(mark *string) choiceView {
	v := choiceView{Owner: r.Owner, Labels: r.Labels, OwnLayout: r.Layout != nil, Layout: r.Layout, ManagedBy: mark}
	if r.ProfileID != nil || !sameValue(r.Differences, Differences{}) {
		v.Profile = struct {
			ID *string `json:"profile_id,omitempty"`
			Differences
		}{r.ProfileID, r.Differences}
	}
	return v
}

func dbID(id int64) pgtype.Int8 { return pgtype.Int8{Int64: id, Valid: id != 0} }

func (s *Service) applyRoute(ctx context.Context, q Queries, p *plan, r dbgen.ImpactRoutesRow, e RouteEffect, now time.Time) (audit.Entry, error) {
	old := managedby.Of(r.ManagedBy)
	next := p.mark(e.ID, old)
	entry := audit.Entry{Action: "route.updated", Resource: audit.Resource{Type: "route", PublicID: r.PublicID, Name: r.Name},
		Diff: audit.Diff(e.Before.auditView(old), e.After.auditView(next))}
	if len(entry.Diff) == 0 {
		return entry, nil
	}
	a := e.After
	raw, err := a.Encode()
	if err != nil {
		return entry, err
	}
	var labels []string
	if a.Labels != nil {
		labels = *a.Labels
	}
	if err := rowChanged(q.ApplyRouteChoice(ctx, dbgen.ApplyRouteChoiceParams{OrgID: s.orgID, PublicID: r.PublicID, Expected: r.Version,
		ManagedBy: managedby.Text(next), OwningTeamID: dbID(p.graph.teams[value(a.Owner)].ID),
		MessageProfileID: dbID(p.graph.profiles[value(a.ProfileID)].ID),
		MessageOverrides: raw, MessageLabels: labels, MessageLayout: a.Layout, Now: now})); err != nil {
		return entry, err
	}
	return entry, q.Notify(ctx, db.Hint{OrgID: s.orgID, Type: "route", ID: r.PublicID})
}

func (s *Service) applyDefault(ctx context.Context, q Queries, p *plan, now time.Time) (audit.Entry, error) {
	org := p.graph.org
	type view struct {
		Default   string  `json:"default_message_profile_id"`
		ManagedBy *string `json:"managed_by"`
	}
	old := view{p.DefaultProfileID, managedby.Of(org.ManagedBy)}
	next := view{value(p.NewDefaultProfileID), p.mark(org.PublicID, old.ManagedBy)}
	entry := audit.Entry{Action: organization.ActionUpdated, Resource: audit.Resource{Type: organization.ResourceType, PublicID: org.PublicID, Name: org.Name},
		Diff: audit.Diff(old, next)}
	if len(entry.Diff) == 0 {
		return entry, nil
	}
	if err := rowChanged(q.ApplyProfileDefault(ctx, dbgen.ApplyProfileDefaultParams{OrgID: s.orgID, Expected: org.Version,
		ProfileID: p.graph.profiles[next.Default].ID, ManagedBy: managedby.Text(next.ManagedBy), Now: now})); err != nil {
		return entry, err
	}
	return entry, q.Notify(ctx, db.Hint{OrgID: s.orgID, Type: organization.HintOrganization})
}

func (s *Service) applySubject(ctx context.Context, q Queries, p *plan, now time.Time) (audit.Entry, error) {
	before := p.graph.subject
	entry := audit.Entry{Action: "message_profile.updated", Resource: audit.Resource{Type: ResourceType, PublicID: before.PublicID, Name: before.Name}}
	raw, err := json.Marshal(before.Document)
	if err != nil {
		return entry, err
	}
	old := profileView{before.Name, optional(before.OwningTeamID), optional(before.ManagedBy), raw}
	if p.Action == deleteProfile {
		entry.Action = "message_profile.deleted"
		entry.Diff = audit.Diff(old, profileView{})
		id := p.graph.profiles[before.PublicID].ID
		if err := q.ReleaseDeletedRoutes(ctx, dbgen.ReleaseDeletedRoutesParams{OrgID: s.orgID, ProfileID: id}); err != nil {
			return entry, err
		}
		return entry, rowChanged(q.RemoveProfile(ctx, dbgen.RemoveProfileParams{OrgID: s.orgID, ID: id, Expected: before.Version}))
	}
	data, err := json.Marshal(p.nextDoc)
	if err != nil {
		return entry, err
	}
	next := profileView{before.Name, optional(p.nextOwner), p.mark(before.PublicID, old.ManagedBy), data}
	entry.Diff = audit.Diff(old, next)
	if len(entry.Diff) == 0 {
		return entry, nil
	}
	return entry, rowChanged(q.ApplyProfileChange(ctx, dbgen.ApplyProfileChangeParams{OrgID: s.orgID, Expected: before.Version,
		PublicID: before.PublicID, OwningTeamID: dbID(p.graph.teams[p.nextOwner].ID), Document: data, ManagedBy: managedby.Text(next.ManagedBy), Now: now}))
}

// DraftAccess records the credential and revisions that authorized one
// render. It contains neither a bearer token nor the rendered message.
type DraftAccess struct {
	Actor                                audit.Actor
	SessionID                            int64
	Required                             []string
	OrganizationVersion                  int64
	DestinationID, DestinationVersion    int64
	ConnectionID, ConnectionVersion      int64
	Channel, Chat, Discussion            string
	Profile, Route, AlertGroup, Snapshot string
	ProfileVersion, RouteVersion         int64
	Rules                                map[string]int64
}

// CheckDraft repeats every permission at the end of a limiter wait. The
// permission query also checks expiry, the owner and the credential itself.
// Release the transaction before the messenger call.
func (s *Service) CheckDraft(ctx context.Context, a DraftAccess) error {
	return s.store.InTx(ctx, func(q Queries) error {
		return checkDraft(ctx, q, s.orgID, s.business.Now().UTC(), a)
	})
}

// CheckDraftInTx applies the same draft checks to an existing transaction.
// The caller supplies business time after acquiring its other locks.
func CheckDraftInTx(ctx context.Context, tx dbgen.DBTX, orgID int64, now time.Time, a DraftAccess) error {
	return checkDraft(ctx, queriesFor(tx), orgID, now, a)
}

func checkDraft(ctx context.Context, q Queries, orgID int64, now time.Time, a DraftAccess) error {
	rights, err := q.ImpactPermissions(ctx, dbgen.ImpactPermissionsParams{OrgID: orgID, ActorID: a.Actor.ID, ActorPublicID: a.Actor.PublicID, TokenID: a.Actor.TokenID, SessionID: a.SessionID, Now: now})
	if err != nil {
		return fmt.Errorf("check Message profile test access: %w", err)
	}
	for _, p := range a.Required {
		if !slices.Contains(rights, p) {
			return Denied(p)
		}
	}
	if a.Rules == nil {
		a.Rules = map[string]int64{}
	}
	rules, _ := json.Marshal(a.Rules)
	current, err := q.CheckDraftReferences(ctx, dbgen.CheckDraftReferencesParams{
		OrgID: orgID, Now: now, OrganizationVersion: a.OrganizationVersion,
		DestinationID: a.DestinationID, DestinationVersion: a.DestinationVersion,
		ConnectionID: a.ConnectionID, ConnectionVersion: a.ConnectionVersion, Channel: a.Channel, Chat: a.Chat, Discussion: a.Discussion,
		Profile: a.Profile, ProfileVersion: a.ProfileVersion, Route: a.Route, RouteVersion: a.RouteVersion,
		AlertGroup: a.AlertGroup, Snapshot: a.Snapshot, Rules: rules,
	})
	if err != nil {
		return fmt.Errorf("check Message profile test references: %w", err)
	}
	if !current {
		return ErrVersionMismatch
	}
	return nil
}
