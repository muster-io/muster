// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/messageprofiles/dbgen"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/publicid"
)

// Differences are the two Route layers. Legacy records only the settings an old
// writer owns, so resetting an old layout cannot drop an unrelated local edit.
type Differences struct {
	Route    Override             `json:"route_override,omitzero"`
	Channels map[string]Override  `json:"route_channels,omitempty"`
	Legacy   map[LegacyField]bool `json:"legacy,omitempty"`
	// LegacyPositions holds the original inputs to the order merge, since
	// neither a resolved order nor a list of extra pins can recover them.
	LegacyPositions map[string]orderState `json:"legacy_positions,omitempty"`
}

// Reconstructing a presentation combines persisted layers. A caller taking
// fresh settings must select draft validation for the submitted layers.
func (d Differences) draft(doc Document) Draft {
	return Draft{Document: doc, Route: d.Route, RouteChannels: d.Channels,
		profileSettings: storedSettings, routeSettings: storedSettings, channelSettings: storedSettings}
}

func (d Differences) clone() (Differences, error) {
	var out Differences
	data, err := json.Marshal(d)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(data, &out)
	return out, err
}

func normalizeOverride(o *Override) {
	clean := func(settings map[string]any, reset []string) {
		for _, key := range reset {
			delete(settings, key)
		}
		if rules, ok := stringList(settings["rules"]); ok {
			for i, id := range rules {
				rules[i] = publicid.Normalize(id)
			}
			settings["rules"] = rules
		}
	}
	clean(o.Thread, o.ResetThread)
	o.ResetThread = nil
	if len(o.Thread) == 0 {
		o.Thread = nil
	}
	for i := range o.Blocks {
		b := &o.Blocks[i]
		b.ID = publicid.Normalize(b.ID)
		clean(b.Settings, nil)
	}
	for i, id := range o.Order {
		o.Order[i] = publicid.Normalize(id)
	}
	for i := range o.Changes {
		c := &o.Changes[i]
		c.ID, c.After, c.Before = publicid.Normalize(c.ID), publicid.Normalize(c.After), publicid.Normalize(c.Before)
		clean(c.Settings, c.Reset)
		c.Reset = nil
	}
	o.Changes = slices.DeleteFunc(o.Changes, func(c Change) bool { return len(c.Settings) == 0 && c.Before == "" && c.After == "" })
	if len(o.Changes) == 0 {
		o.Changes = nil
	}
}

// Encode stores only explicit differences. Empty layers and reset markers have
// already served their purpose. Compare the canonical bytes for no-op writes.
func (d Differences) Encode() ([]byte, error) {
	clean, err := d.clone()
	if err != nil {
		return nil, err
	}
	normalizeOverride(&clean.Route)
	for ch, o := range clean.Channels {
		normalizeOverride(&o)
		if sameValue(o, Override{}) {
			delete(clean.Channels, ch)
		} else {
			clean.Channels[ch] = o
		}
	}
	raw, err := json.Marshal(clean)
	if string(raw) == "{}" {
		return nil, nil
	}
	return raw, err
}

// LockAssignments serializes a Route save with changes to the Organization
// default and to profile documents. Always acquire it before a Team or Route.
func (s *Service) LockAssignments(ctx context.Context, tx dbgen.DBTX) error {
	if _, err := dbgen.New(tx).LockOrganization(ctx, s.orgID); err != nil {
		return fmt.Errorf("lock profile assignments: %w", err)
	}
	return nil
}

// Parent is the selected profile as read inside the Route transaction.
type Parent struct {
	ID       int64
	Key      string
	Document Document
}

// RouteParent checks the final owner, not a Team chosen by a Matcher's labels.
func (s *Service) RouteParent(ctx context.Context, tx dbgen.DBTX, choice string, owner int64, retained bool) (Parent, error) {
	p, err := dbgen.New(tx).RouteProfile(ctx, dbgen.RouteProfileParams{OrgID: s.orgID, Choice: choice})
	const pointer = "/message_profile/profile_id"
	if errors.Is(err, pgx.ErrNoRows) {
		return Parent{}, fieldError(pointer, "unknown_id", "No such Message profile.")
	}
	if err != nil {
		return Parent{}, fmt.Errorf("read the Route's Message profile: %w", err)
	}
	if p.OwningTeamID.Valid && p.OwningTeamID.Int64 != owner {
		if retained {
			return Parent{}, organization.ErrProfileImpactRequired
		}
		return Parent{}, invalid(pointer, "Choose a Message profile available to the Route's owning Team.")
	}
	parent := Parent{ID: p.ID, Key: p.SystemKey.String}
	if err := json.Unmarshal(p.Document, &parent.Document); err != nil {
		return Parent{}, fmt.Errorf("read the assigned profile: %w", err)
	}
	return parent, nil
}

// CheckRoute validates every effective channel using the same sandbox as
// profile writes. Only new explicit references need the Link rule permission.
func (s *Service) CheckRoute(ctx context.Context, tx dbgen.DBTX, doc Document, d, submitted Differences, canReadRules bool) error {
	local := submitted.draft(Document{})
	rules := local.RuleIDs()
	if len(rules) > 0 && !canReadRules {
		return ErrRuleRead
	}
	// Validate new formats at their input layer. A previously accepted
	// format in the parent must not prevent fixing the Route, or vice versa.
	draft := d.draft(doc)
	if len(submitted.Route.Blocks) > 0 || len(submitted.Route.Changes) > 0 {
		draft.routeSettings = draftSettings
	}
	if submitted.Channels != nil {
		draft.channelSettings = draftSettings
	}
	if err := s.validateDocument(draft); err != nil {
		return err
	}
	if len(rules) == 0 {
		return nil
	}
	found, err := dbgen.New(tx).LockProfileRules(ctx, dbgen.LockProfileRulesParams{OrgID: s.orgID, Ids: rules})
	if err != nil {
		return fmt.Errorf("check the Route's Link rules: %w", err)
	}
	if len(found) != len(rules) {
		return fieldError(rulePointer(local, found), "unknown_id", "No such Link rule.")
	}
	return nil
}

// RouteError keeps paths relative to the submitted Route. Old requests must
// never receive a private template diagnostic or a path in an unseen parent.
func RouteError(err error, changed []LegacyChange) error {
	f, ok := errors.AsType[*FieldError](err)
	if !ok {
		return err
	}
	if strings.HasPrefix(f.Pointer, "/message_") {
		return f
	}
	if len(changed) > 0 {
		return invalid(string(changed[0].Field), "The resulting presentation is invalid. Use the Message profile editor.")
	}
	if !strings.HasPrefix(f.Pointer, "/route_") {
		return invalid("/message_profile", "The overrides are incompatible with the selected Message profile.")
	}
	result := *f
	result.Pointer = "/message_profile" + f.Pointer
	return &result
}

// A reference matters only where its target existed before the edit. An
// intentionally absent anchor, including one in another channel, is harmless.
type removedBlocks map[string]map[string]bool

func removedProfileBlocks(before, after Document) removedBlocks {
	removed := removedBlocks{}
	for _, ch := range channels {
		lost := map[string]bool{}
		for _, blocks := range [][]Block{before.Blocks, before.ProfileChannels[ch].Blocks} {
			for _, b := range blocks {
				lost[publicid.Normalize(b.ID)] = true
			}
		}
		for _, blocks := range [][]Block{after.Blocks, after.ProfileChannels[ch].Blocks} {
			for _, b := range blocks {
				delete(lost, publicid.Normalize(b.ID))
			}
		}
		if len(lost) != 0 {
			removed[ch] = lost
		}
	}
	return removed
}

// blockReferences includes both anchors even when only one currently wins.
// The active layers and the saved inputs of a later reset use the same IDs.
func blockReferences(order []string, changes []Change) iter.Seq[string] {
	return func(yield func(string) bool) {
		for _, id := range order {
			if !yield(publicid.Normalize(id)) {
				return
			}
		}
		for _, c := range changes {
			for _, id := range []string{c.ID, c.After, c.Before} {
				if id != "" && !yield(publicid.Normalize(id)) {
					return
				}
			}
		}
	}
}

func (removed removedBlocks) referencedBy(ch string, order []string, changes []Change) bool {
	for id := range blockReferences(order, changes) {
		if removed[ch][id] {
			return true
		}
	}
	return false
}

func (removed removedBlocks) affectsRoute(d Differences) bool {
	for ch := range removed {
		for _, key := range []string{"", ch} {
			active := d.layer(key)
			saved := d.LegacyPositions[key]
			if removed.referencedBy(ch, active.Order, active.Changes) || removed.referencedBy(ch, saved.Order, saved.Changes) {
				return true
			}
		}
	}
	return false
}

func (s *Service) checkDependents(ctx context.Context, q Queries, profileID string, doc Document, removed removedBlocks) error {
	rows, err := q.DependentRouteOverrides(ctx, dbgen.DependentRouteOverridesParams{OrgID: s.orgID, PublicID: profileID})
	if err != nil {
		return fmt.Errorf("read dependent Route overrides: %w", err)
	}
	for _, raw := range rows {
		var d Differences
		if err := json.Unmarshal(raw, &d); err != nil {
			return fmt.Errorf("read Route overrides: %w", err)
		}
		if removed.affectsRoute(d) {
			return organization.ErrProfileImpactRequired
		}
		if err := s.validateDocument(d.draft(doc)); err != nil {
			return organization.ErrProfileImpactRequired
		}
	}
	return nil
}
