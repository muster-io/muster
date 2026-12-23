// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/managedby"
	"github.com/muster-io/muster/internal/messageprofiles/dbgen"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/publicid"
)

var (
	ErrBuiltinImmutable = errors.New("built-in Message profiles cannot be changed")
	ErrVersionMismatch  = errors.New("the Message profile changed")
	ErrNameTaken        = errors.New("the Message profile name is already in use")
	ErrRuleRead         = errors.New("reading the referenced Link rules requires link-rules:read")
)

// Requester identifies the caller and the token's effective right on explicit Link rules.
// For a copy or rename those references become known only after loading the saved document.
type Requester struct {
	Actor        audit.Actor
	Transport    audit.Transport
	Address      netip.Addr
	CanReadRules bool
}

// Input distinguishes omitted fields from replacements. An empty owning Team clears the owner.
type Input struct {
	Name         *string
	OwningTeamID *string
	ManagedBy    managedby.Input
	Document     *Document
}

// Creation takes either an independent document or an optional revision of a source.
type Creation struct {
	Input
	SourceID      string
	SourceVersion *int64
}

// Create starts a new profile without inheriting the source's owner or management mark.
func (s *Service) Create(ctx context.Context, by Requester, in Creation) (Profile, error) {
	if (in.Document == nil) == (in.SourceID == "") {
		return Profile{}, fieldError("/document", "one_of_required", "Supply either a document or a source profile.")
	}
	if in.SourceVersion != nil && in.SourceID == "" {
		return Profile{}, fieldError("/source_id", "required", "Name the source Message profile.")
	}
	return s.write(ctx, by, "", nil, in)
}

// Update replaces only the supplied fields. Ownership changes need the impact operation.
func (s *Service) Update(ctx context.Context, by Requester, id string, version *int64, in Input) (Profile, error) {
	if id == "" {
		return Profile{}, ErrNotFound
	}
	return s.write(ctx, by, id, version, Creation{Input: in})
}

// A document is one configured value. Comparing its canonical JSON keeps a typed
// input and a read from jsonb identical, including an explicit false or empty list.
type profileView struct {
	Name      string          `json:"name"`
	Owner     *string         `json:"owning_team_id"`
	ManagedBy *string         `json:"managed_by"`
	Document  json.RawMessage `json:"document"`
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (s *Service) write(ctx context.Context, by Requester, id string, version *int64, in Creation) (Profile, error) {
	var out Profile
	err := s.store.InTx(ctx, func(q Queries) error {
		// Serialize with startup and Organization changes before reading a
		// source, comparing revisions or deciding whether a reset is safe.
		if _, err := q.LockOrganization(ctx, s.orgID); err != nil {
			return fmt.Errorf("lock the Organization for a Message profile: %w", err)
		}
		var before Profile
		var err error
		if id != "" {
			before, err = s.get(ctx, q, id)
			if err != nil {
				return err
			}
			if version != nil && *version != before.Version {
				return ErrVersionMismatch
			}
			if before.SystemKey != "" {
				return ErrBuiltinImmutable
			}
		}
		doc := before.Document
		if in.SourceID != "" {
			source, err := s.get(ctx, q, in.SourceID)
			if err != nil {
				return err
			}
			if in.SourceVersion != nil && *in.SourceVersion != source.Version {
				return ErrVersionMismatch
			}
			doc = source.Document
		} else if in.Document != nil {
			doc = *in.Document
		}
		name := before.Name
		if in.Name != nil {
			name = strings.TrimSpace(*in.Name)
		}
		if name == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return invalid("/name", "Supply a nonempty Message profile name without control characters.")
		}
		if err := in.ManagedBy.Check(); err != nil {
			return invalid(managedby.Pointer, managedby.Detail)
		}
		owner := before.OwningTeamID
		if in.OwningTeamID != nil {
			owner = publicid.Normalize(*in.OwningTeamID)
		}
		var team pgtype.Int8
		if owner != "" {
			team.Int64, err = q.LockProfileTeam(ctx, dbgen.LockProfileTeamParams{OrgID: s.orgID, PublicID: owner})
			if errors.Is(err, pgx.ErrNoRows) {
				return fieldError("/owning_team_id", "unknown_id", "No such Team.")
			}
			if err != nil {
				return fmt.Errorf("check the owning Team: %w", err)
			}
			team.Valid = true
		}
		if id != "" && (owner != before.OwningTeamID || losesDependentBlock(before.Document, doc)) {
			return organization.ErrProfileImpactRequired
		}
		data, err := s.prepareDocument(ctx, q, by, doc, in.SourceID != "")
		if err != nil {
			return err
		}
		after := profileView{Name: name, Owner: optional(owner), ManagedBy: in.ManagedBy.Apply(optional(before.ManagedBy)), Document: data}
		now := s.business.Now().UTC()
		action := "message_profile.created"
		var diff []audit.Change
		savedID := before.PublicID
		if id == "" {
			savedID = publicid.New(publicid.MessageProfile)
			diff = audit.Created(after)
			err = q.InsertProfile(ctx, dbgen.InsertProfileParams{OrgID: s.orgID, PublicID: savedID, Name: name,
				OwningTeamID: team, ManagedBy: managedby.Text(after.ManagedBy), Document: data, FormatVersion: formatVersion, Now: now})
		} else {
			action = "message_profile.updated"
			previous, errEncode := json.Marshal(before.Document)
			if errEncode != nil {
				return errEncode
			}
			diff = audit.Diff(profileView{before.Name, optional(before.OwningTeamID), optional(before.ManagedBy), previous}, after)
			if len(diff) == 0 {
				out = before
				return nil
			}
			if !sameValue(before.Document, doc) {
				if err := s.checkDependents(ctx, q, before, doc); err != nil {
					return err
				}
			}
			var count int64
			count, err = q.UpdateProfile(ctx, dbgen.UpdateProfileParams{OrgID: s.orgID, PublicID: savedID, Name: name,
				ManagedBy: managedby.Text(after.ManagedBy), Document: data, Expected: before.Version, Now: now})
			if err == nil && count != 1 {
				return ErrVersionMismatch
			}
		}
		if e, ok := errors.AsType[*pgconn.PgError](err); ok && e.Code == "23505" && e.ConstraintName == "message_profiles_name_key" {
			return ErrNameTaken
		}
		if err != nil {
			return fmt.Errorf("save the Message profile: %w", err)
		}
		out, err = s.get(ctx, q, savedID)
		if err != nil {
			return err
		}
		return s.audit.Record(ctx, q, audit.Entry{OrgID: s.orgID, Actor: by.Actor, Transport: by.Transport, SourceAddress: by.Address,
			Action: action, Resource: audit.Resource{Type: ResourceType, PublicID: out.PublicID, Name: out.Name}, Diff: diff})
	})
	if err != nil {
		return Profile{}, err
	}
	return out, nil
}

// Even removing the referring overrides in the same PUT cannot bypass confirmation.
func losesDependentBlock(before, after Document) bool {
	for channel, o := range before.ProfileChannels {
		exists := map[string]bool{}
		for _, b := range after.Blocks {
			exists[publicid.Normalize(b.ID)] = true
		}
		for _, b := range after.ProfileChannels[channel].Blocks {
			exists[publicid.Normalize(b.ID)] = true
		}
		removed := map[string]bool{}
		for _, b := range before.Blocks {
			removed[b.ID] = !exists[b.ID]
		}
		for _, b := range o.Blocks {
			removed[b.ID] = !exists[b.ID]
		}
		for _, id := range o.Order {
			if removed[id] {
				return true
			}
		}
		for _, c := range o.Changes {
			if removed[c.ID] || removed[c.After] || removed[c.Before] {
				return true
			}
		}
	}
	return false
}

func (s *Service) prepareDocument(ctx context.Context, q Queries, by Requester, doc Document, copying bool) ([]byte, error) {
	draft := Draft{Document: doc}
	rules := draft.RuleIDs()
	if len(rules) > 0 && !by.CanReadRules {
		return nil, ErrRuleRead
	}
	if err := s.validateDocument(draft); err != nil {
		return nil, err
	}
	if len(rules) > 0 {
		found, err := q.LockProfileRules(ctx, dbgen.LockProfileRulesParams{OrgID: s.orgID, Ids: rules})
		if err != nil {
			return nil, fmt.Errorf("check the profile's Link rules: %w", err)
		}
		if len(found) != len(rules) {
			return nil, fieldError(rulePointer(draft, found), "unknown_id", "No such Link rule.")
		}
	}
	return encodeDocument(doc, copying)
}

// walkSettings visits common and channel-local fields, including sparse edits.
// A reset discards a simultaneous value before it is stored or checked for references.
func walkSettings(d Document, visit func(string, map[string]any, []string)) {
	walkOverride("/document", Override{Blocks: d.Blocks}, visit)
	for _, ch := range channels {
		walkOverride("/document/profile_channels/"+ch, d.ProfileChannels[ch], visit)
	}
}

func walkOverride(path string, o Override, visit func(string, map[string]any, []string)) {
	for i, b := range o.Blocks {
		visit(fmt.Sprintf("%s/blocks/%d/settings", path, i), b.Settings, nil)
	}
	for i, c := range o.Changes {
		visit(fmt.Sprintf("%s/changes/%d/settings", path, i), c.Settings, c.Reset)
	}
	visit(path+"/thread", o.Thread, o.ResetThread)
}

func rulePointer(d Draft, found []string) string {
	var pointer string
	check := func(path string, settings map[string]any, reset []string) {
		if pointer != "" || slices.Contains(reset, "rules") {
			return
		}
		ids, _ := stringList(settings["rules"])
		for i, id := range ids {
			if !slices.Contains(found, publicid.Normalize(id)) {
				pointer = fmt.Sprintf("%s/rules/%d", path, i)
				return
			}
		}
	}
	walkSettings(d.Document, check)
	walkOverride("/route_override", d.Route, check)
	for _, ch := range channels {
		walkOverride("/route_channels/"+ch, d.RouteChannels[ch], check)
	}
	return pointer
}

// encodeDocument never changes its input. One mapping covers all channel additions,
// order, edits and both anchor directions, even a missing neighbour. External IDs
// (such as Link rules) and free text are independent of the block identity space.
func encodeDocument(input Document, copying bool) ([]byte, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	var doc Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	ids := map[string]string{}
	remap := func(raw string) string {
		id := publicid.Normalize(raw)
		if !copying || id == "" {
			return id
		}
		if ids[id] == "" {
			ids[id] = publicid.New(publicid.MessageBlock)
		}
		return ids[id]
	}
	blocks := func(list []Block) {
		for i := range list {
			list[i].ID = remap(list[i].ID)
		}
	}
	blocks(doc.Blocks)
	for _, o := range doc.ProfileChannels {
		blocks(o.Blocks)
		for i, id := range o.Order {
			o.Order[i] = remap(id)
		}
		for i := range o.Changes {
			c := &o.Changes[i]
			c.ID, c.Before, c.After = remap(c.ID), remap(c.Before), remap(c.After)
		}
	}
	walkSettings(doc, func(_ string, settings map[string]any, reset []string) {
		for _, key := range reset {
			delete(settings, key)
		}
		if ids, ok := stringList(settings["rules"]); ok {
			for i := range ids {
				ids[i] = publicid.Normalize(ids[i])
			}
			settings["rules"] = ids
		}
	})
	return json.Marshal(doc)
}
