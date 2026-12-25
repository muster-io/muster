// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package routing

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/routing/dbgen"
)

// MessageProfile is the local configuration. Inheritance is stored as an empty
// choice. Never include the parent's document in an Audit log diff or ETag.
type MessageProfile struct {
	ProfileID string `json:"profile_id,omitempty"`
	messageprofiles.Differences
}

// MessageProfileInput distinguishes an omitted choice from explicit inheritance
// and an omitted override layer from a deliberate empty replacement.
type MessageProfileInput struct {
	ProfileID    *string
	Route        *messageprofiles.Override
	Channels     map[string]messageprofiles.Override
	CanReadRules bool
}

type presentation struct {
	id     pgtype.Int8
	raw    []byte
	parent messageprofiles.Parent
	edits  []messageprofiles.LegacyChange
}

// SetMessageProfiles enables development reads and writes before delivery cutover.
func (s *Service) SetMessageProfiles(profiles *messageprofiles.Service) { s.profiles = profiles }

// A production write preserves candidate columns byte for byte. In development
// read the parent in the Route query, including for every item of a list.
func (s *Service) readPresentation(rt *Route, row dbgen.GetRouteRow) error {
	rt.presentation = presentation{id: row.MessageProfileID, raw: row.MessageOverrides}
	if s.profiles == nil || !row.ProfilePublicID.Valid {
		return nil
	}
	p := &MessageProfile{}
	if row.MessageProfileID.Valid {
		p.ProfileID = row.ProfilePublicID.String
	}
	if len(row.MessageOverrides) > 0 {
		if err := json.Unmarshal(row.MessageOverrides, &p.Differences); err != nil {
			return fmt.Errorf("read Route differences: %w", err)
		}
	}
	parent := messageprofiles.Parent{Key: row.ProfileKey.String}
	if err := json.Unmarshal(row.ProfileDocument, &parent.Document); err != nil {
		return fmt.Errorf("read Route presentation: %w", err)
	}
	rt.presentation.parent = parent
	rt.MessageProfile = p
	// Before expansion the whole saved C-38 layout was explicit. Bind the
	// old columns in memory only, so a GET never backfills or bumps an ETag.
	if len(row.MessageOverrides) == 0 && parent.Key == messageprofiles.Compact && (rt.OwnMessageLabels || rt.OwnMessageLayout) {
		edits := rt.legacy().Changes(messageprofiles.Legacy{}, true, nil)
		d, err := messageprofiles.ApplyLegacy(parent.Document, p.Differences, p.Differences, edits)
		if err != nil {
			return err
		}
		raw, err := d.Encode()
		if err != nil {
			return err
		}
		rt.presentation.raw = raw
		if err := json.Unmarshal(raw, &p.Differences); err != nil {
			return err
		}
	}
	return nil
}

func (r Route) legacy() messageprofiles.Legacy {
	layout := r.MessageLayout
	v := messageprofiles.Legacy{OwnLabels: r.OwnMessageLabels, Labels: r.MessageLabels, OwnLayout: r.OwnMessageLayout, Order: layout.Order,
		Summary: layout.ShowSummary, Description: layout.ShowDescription, ShowLabels: layout.ShowLabels, Alerts: layout.ShowAlerts,
		Links: layout.ShowLinks, Limit: layout.AlertsListed, Fields: make([]string, 0, len(layout.Fields))}
	for _, f := range layout.Fields {
		name := f.Field
		switch name {
		case FieldLabel:
			name = "label:" + f.Label
		case FieldStarted:
			name = "started_at"
		}
		v.Fields = append(v.Fields, name)
	}
	return v
}

// CompatibilityView projects only the old catalogue. Free text, references,
// templates, aliases and arbitrary profile settings never enter old fields.
func (r Route) CompatibilityView() Route {
	p := r.MessageProfile
	if p == nil {
		return r
	}
	parent := r.presentation.parent
	// The stored legacy layout can contain a prior parent's values. When
	// the parent removes a property, fall back to the current default.
	defaults := Route{MessageLayout: DefaultMessageLayout(), MessageLabels: MessageLabels(nil, r.GroupKey, r.labels.severity, r.labels.team)}
	draft := messageprofiles.Draft{Document: parent.Document, Route: p.Route, RouteChannels: p.Channels}
	v := messageprofiles.Project(draft, r.legacy(), defaults.legacy(), parent.Key == messageprofiles.Compact)
	if checkMessageLabels(v.Labels) == nil {
		r.MessageLabels = v.Labels
	}
	r.MessageLayout = layoutFromLegacy(v, r.MessageLayout)
	return r
}

func layoutFromLegacy(v messageprofiles.Legacy, fallback MessageLayout) MessageLayout {
	layout := MessageLayout{Order: v.Order, Fields: layoutFields(v.Fields), ShowSummary: v.Summary, ShowDescription: v.Description, ShowLabels: v.ShowLabels, ShowAlerts: v.Alerts, ShowLinks: v.Links, AlertsListed: v.Limit}
	if layout.Validate() != nil {
		layout.Fields = fallback.Fields
	}
	return layout
}

// CanShowProfileFields checks the original Information list before the
// compatibility view can skip unsupported fields or substitute a fallback.
func (l MessageLayout) CanShowProfileFields(names []string) bool {
	l.Fields = layoutFields(names)
	return len(l.Fields) == len(names) && l.Validate() == nil
}

func layoutFields(names []string) []LayoutField {
	fields := make([]LayoutField, 0, len(names))
	for _, name := range names {
		f := LayoutField{Field: name}
		switch {
		case name == "started_at":
			f.Field = FieldStarted
		case strings.HasPrefix(name, "label:"):
			f.Field = FieldLabel
			f.Label = strings.TrimPrefix(name, "label:")
		case name != FieldSeverity && name != FieldRoute && name != FieldTeams && name != FieldFiringTotal:
			continue
		}
		fields = append(fields, f)
	}
	return fields
}

func profileSelection(before Route, in *MessageProfileInput) (MessageProfile, messageprofiles.Differences, error) {
	var p MessageProfile
	if before.MessageProfile != nil {
		p = *before.MessageProfile
	}
	var submitted messageprofiles.Differences
	if in == nil {
		return p, submitted, nil
	}
	if in.ProfileID != nil {
		choice := publicid.Normalize(*in.ProfileID)
		if p.ProfileID != choice && (len(before.presentation.raw) > 0 || before.OwnMessageLayout || before.OwnMessageLabels) {
			return p, submitted, organization.ErrProfileImpactRequired
		}
		p.ProfileID = choice
	}
	if in.Route != nil {
		p.Route = *in.Route
		submitted.Route = *in.Route
	}
	if in.Channels != nil {
		p.Channels = in.Channels
		submitted.Channels = in.Channels
	}
	return p, submitted, nil
}

// A read returned unchanged must not copy a changed parent's values into
// the previous writer's columns or enqueue old delivery work.
func (in *Input) keepProjection(before Route) {
	if before.MessageProfile == nil {
		return
	}
	projected := before.CompatibilityView()
	if before.OwnMessageLabels && slices.Equal(in.MessageLabels, projected.MessageLabels) {
		in.MessageLabels = nil
	}
	if before.OwnMessageLayout && in.MessageLayout != nil && in.MessageLayout.Equal(projected.MessageLayout) {
		in.MessageLayout = nil
	}
}

func (s *Service) savePresentation(ctx context.Context, q Queries, before Route, next *Route, input Input) error {
	if s.profiles == nil {
		return nil
	}
	in := input.MessageProfile
	p, submitted, err := profileSelection(before, in)
	if err != nil {
		return err
	}
	var previous MessageProfile
	if before.MessageProfile != nil {
		previous = *before.MessageProfile
	}
	// Replacing an incompatible Team profile in the same request must not
	// bypass the impact preview, even on a Route without differences.
	if previous.ProfileID != "" && p.ProfileID != previous.ProfileID && ownerID(before.OwningTeam) != ownerID(next.OwningTeam) {
		if _, err := s.profiles.RouteParent(ctx, q.DB(), previous.ProfileID, ownerID(next.OwningTeam).Int64, true); err != nil {
			return err
		}
	}
	parent, err := s.profiles.RouteParent(ctx, q.DB(), p.ProfileID, ownerID(next.OwningTeam).Int64,
		before.ID != 0 && previous.ProfileID == p.ProfileID)
	if err != nil {
		return err
	}
	// An old, wholly explicit layout must be bound in its entirety, while a
	// sparse edit to an extended document affects only the changed fields.
	base := before.CompatibilityView()
	if before.ID == 0 {
		base = Route{MessageLayout: DefaultMessageLayout(), MessageProfile: &MessageProfile{}, presentation: presentation{parent: parent}}
		base = base.CompatibilityView()
	}
	whole := parent.Key == messageprofiles.Compact && p.legacyOnly()
	requested := *next
	if requested.OwnMessageLayout && input.MessageLayout == nil {
		requested.MessageLayout = base.MessageLayout
	}
	if requested.OwnMessageLabels && input.MessageLabels == nil {
		requested.MessageLabels = base.MessageLabels
	}
	changes := requested.legacy().Changes(base.legacy(), whole, previous.Legacy)
	// A legacy client need not inspect or resubmit private templates or
	// Link rules. Validate its effective edits below, without private paths.
	if in == nil && len(changes) == 0 {
		return nil
	}
	if in != nil {
		if err := s.profiles.CheckRoute(ctx, q.DB(), parent.Document, p.Differences, submitted, in.CanReadRules); err != nil {
			return messageprofiles.RouteError(err, nil)
		}
	}
	p.Differences, err = messageprofiles.ApplyLegacy(parent.Document, previous.Differences, p.Differences, changes)
	if err != nil {
		return messageprofiles.RouteError(err, changes)
	}
	if len(changes) > 0 {
		if err := s.profiles.CheckRoute(ctx, q.DB(), parent.Document, p.Differences, messageprofiles.Differences{}, false); err != nil {
			return messageprofiles.RouteError(err, changes)
		}
	}
	raw, err := p.Encode()
	if err != nil {
		return fmt.Errorf("encode Route overrides: %w", err)
	}
	// The old storage format takes a whole layout on first ownership. An
	// existing group receives only the fields the writer actually changed.
	state := presentation{parent: parent, raw: raw, edits: requested.legacy().Changes(base.legacy(), false, previous.Legacy)}
	if p.ProfileID != "" {
		state.id = pgtype.Int8{Int64: parent.ID, Valid: true}
	}
	next.presentation = state
	next.MessageProfile = &MessageProfile{ProfileID: p.ProfileID}
	if len(raw) > 0 {
		return json.Unmarshal(raw, &next.MessageProfile.Differences)
	}
	return nil
}

// A Route with only its independent legacy label choice still accepts
// a wholly explicit layout under the original rules.
func (p MessageProfile) legacyOnly() bool {
	if len(p.Channels) > 0 || len(p.Route.Blocks)+len(p.Route.Order)+len(p.Route.Thread) > 0 {
		return false
	}
	for _, c := range p.Route.Changes {
		if len(c.Settings) != 1 || c.Settings["labels"] == nil || c.After != "" || c.Before != "" {
			return false
		}
	}
	return true
}

// LegacyPresentation reads the two nullable columns exactly as the Route
// reader does. An explicit empty label list remains different from inheritance.
func LegacyPresentation(layout []byte, labels, groupKey []string, severity, team string) messageprofiles.Legacy {
	l, own := layoutOf(layout)
	return Route{MessageLayout: l, OwnMessageLayout: own, OwnMessageLabels: labels != nil,
		MessageLabels: MessageLabels(labels, groupKey, severity, team)}.legacy()
}

// LegacyEdits binds the submitted old fields to the current presentation.
// A reset reads the effective settings after the independent reset, with
// profile-channel differences, before the transaction releases the Route.
func (r Route) LegacyEdits() (messageprofiles.LegacyEdits, error) {
	changes := r.presentation.edits
	if len(changes) == 0 {
		return nil, nil
	}
	current, err := messageprofiles.Freeze(r.presentation.parent.Document, r.MessageProfile.Differences, nil)
	if err != nil {
		return nil, messageprofiles.RouteError(err, changes)
	}
	var compact *messageprofiles.Differences
	if r.presentation.parent.Key == messageprofiles.Compact {
		compact = &r.MessageProfile.Differences
	}
	fallback := r.CompatibilityView().legacy()
	// A channel that resets an explicit selection to inheritance needs the
	// computed Route list, even if the common profile chose its own labels.
	fallback.Labels = r.MessageLabels
	return messageprofiles.ResolveLegacyEdits(current, changes, fallback, compact)
}

// PinnedLayout keeps the representable C-38 settings while profile-aware
// rendering is staged.
func PinnedLayout(c messageprofiles.Channel, name string, previous messageprofiles.Legacy, compact *messageprofiles.Differences) MessageLayout {
	v := messageprofiles.ProjectChannel(c, name, previous, compact)
	return layoutFromLegacy(v, layoutFromLegacy(previous, DefaultMessageLayout()))
}

// WithLegacy applies the same delta to the preceding renderer's four parts.
func (l MessageLayout) WithLegacy(changes []messageprofiles.LegacyChange) MessageLayout {
	v := Route{MessageLayout: l}.legacy()
	v.ApplyValues(changes)
	return layoutFromLegacy(v, l)
}
