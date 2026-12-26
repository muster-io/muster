// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/muster-io/muster/internal/managedby"
	"github.com/muster-io/muster/internal/messageprofiles/dbgen"
	"github.com/muster-io/muster/internal/publicid"
)

const (
	changeDefault   = "change_default"
	assignRoute     = "assign_route"
	changeOwner     = "change_route_owner"
	transferProfile = "transfer_profile"
	deleteProfile   = "delete_profile"
	deleteBlock     = "delete_block"
)

// Proposal is an exact intent. A nil ProfileID or Owner is omitted, an empty
// value is an explicit return to inheritance or removal of the Team.
type Proposal struct {
	Action, RouteID, DefaultProfileID, BlockID string
	ProfileID, Owner                           *string
	Replacements                               []Replacement
	ResetRouteIDs                              []string
	ManagedBy                                  managedby.Input
}

// Replacement resolves one incompatible choice. Empty ProfileID means inheritance.
type Replacement struct{ RouteID, ProfileID string }

// Impact is both the preview and the plan executed after checking the confirmation.
type Impact struct {
	Action              string          `json:"action"`
	TargetID            string          `json:"target_id"`
	ETag                string          `json:"etag"`
	OrganizationID      string          `json:"organization_id"`
	OrganizationETag    string          `json:"organization_etag"`
	DefaultProfileID    string          `json:"default_profile_id"`
	NewDefaultProfileID *string         `json:"new_default_profile_id"`
	DefaultRequired     bool            `json:"default_required"`
	Complete            bool            `json:"complete"`
	Applied             bool            `json:"applied"`
	Confirmation        string          `json:"confirmation,omitempty"`
	Profiles            []ProfileEffect `json:"profiles"`
	Teams               []Revision      `json:"teams"`
	Routes              []RouteEffect   `json:"routes"`
}

// Revision includes metadata and ownership changes as well as edits.
type Revision struct {
	ID   string `json:"id"`
	ETag string `json:"etag"`
}

// ProfileEffect carries the two documents only when removing a block.
type ProfileEffect struct {
	Revision
	ContentRevision int64     `json:"content_revision"`
	Owner           *string   `json:"owning_team_id"`
	NewOwner        *string   `json:"new_owning_team_id"`
	Deleted         bool      `json:"deleted"`
	Before          *Document `json:"before,omitempty"`
	After           *Document `json:"after,omitempty"`
}

// RouteEffect includes compatible, unchanged choices in the confirmation.
type RouteEffect struct {
	Revision
	Effect       string      `json:"effect"`
	Before       RouteState  `json:"before"`
	After        *RouteState `json:"after,omitempty"`
	LostBlockIDs []string    `json:"lost_block_ids,omitempty"`
}

// RouteState separates a local selection from its effective parent. An empty
// local label list stays distinguishable from inheritance.
type RouteState struct {
	ProfileID *string `json:"profile_id"`
	Effective string  `json:"effective_profile_id"`
	Owner     *string `json:"owning_team_id"`
	Differences
	Labels *[]string       `json:"message_labels,omitempty"`
	Layout json.RawMessage `json:"message_layout,omitempty"`
}

// Denied names just the missing right, never the hidden object.
type Denied string

func (d Denied) Error() string { return "missing permission " + string(d) }

const (
	profileRead  = "message-profiles:read"
	profileWrite = "message-profiles:write"
	routeRead    = "routes:read"
	routeWrite   = "routes:write"
	orgWrite     = "organization:write"
)

// InitiatingRight is checked on entry and again under the Organization lock.
func (p Proposal) InitiatingRight() string {
	switch p.Action {
	case changeDefault:
		return orgWrite
	case assignRoute, changeOwner:
		return routeWrite
	default:
		return profileWrite
	}
}

func value(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (p Proposal) validate() error {
	if p.ManagedBy.Check() != nil || p.Action == deleteProfile && p.ManagedBy.Given {
		return invalid("/managed_by", "Set a valid management mark on a resource that will remain.")
	}
	var route, profile, owner, block, def, choices, resets bool
	switch p.Action {
	case changeDefault:
		def, resets = true, true
	case assignRoute:
		profile, route = true, true
	case changeOwner:
		route, owner, choices = true, true, true
	case transferProfile, deleteProfile:
		profile, owner, choices, resets = true, p.Action == transferProfile, true, true
	case deleteBlock:
		profile, block = true, true
	default:
		return invalid("/action", "Choose a Message profile action.")
	}
	for _, f := range []struct {
		key         string
		want, given bool
	}{
		{"route_id", route, p.RouteID != ""},
		{"profile_id", profile, p.ProfileID != nil},
		{"owning_team_id", owner, p.Owner != nil},
		{"block_id", block, p.BlockID != ""},
		{"default_profile_id", def, p.DefaultProfileID != "" && p.Action != deleteProfile && p.Action != transferProfile},
		{"replacements", false, !choices && p.Replacements != nil},
		{"reset_route_ids", false, !resets && p.ResetRouteIDs != nil},
	} {
		if f.want != f.given {
			return invalid("/"+f.key, "Supply exactly the fields of the selected action.")
		}
	}
	if profile && p.Action != assignRoute && value(p.ProfileID) == "" {
		return invalid("/profile_id", "Select a Message profile.")
	}
	return nil
}

type graph struct {
	org      dbgen.ImpactOrganizationRow
	teams    map[string]dbgen.ImpactTeamsRow
	profiles map[string]dbgen.ImpactProfilesRow
	routes   []dbgen.ImpactRoutesRow
	// Only a profile mutation needs its saved document.
	subject Profile
}

type plan struct {
	Impact
	proposal    Proposal
	graph       *graph
	used        map[string]bool
	choices     map[string]Replacement
	reset       map[string]bool
	removed     removedBlocks
	removedKind string
	nextDoc     Document
	nextOwner   string
}

func tag(v int64) string { return strconv.Quote(strconv.FormatInt(v, 10)) }

// planChange projects the final owner and default first. Every subsequent
// compatibility check (including a replacement) sees this same graph.
func (s *Service) planChange(g *graph, in Proposal, version *int64, rights []string) (*plan, error) {
	current := g.org.DefaultProfile
	p := &plan{proposal: in, graph: g, used: map[string]bool{current: true}, choices: map[string]Replacement{}, reset: map[string]bool{},
		Impact: Impact{Action: in.Action, OrganizationID: g.org.PublicID, OrganizationETag: tag(g.org.Version),
			DefaultProfileID: current, NewDefaultProfileID: &current, Complete: true,
			Teams: []Revision{}, Routes: []RouteEffect{}},
	}
	var v int64
	switch in.Action {
	case changeDefault:
		p.TargetID, v = g.org.PublicID, g.org.Version
	case assignRoute, changeOwner:
		if len(g.routes) != 1 {
			return nil, ErrNotFound
		}
		p.TargetID, v = g.routes[0].PublicID, g.routes[0].Version
	default:
		p.TargetID, v = g.subject.PublicID, g.subject.Version
		p.nextOwner = g.subject.OwningTeamID
		p.nextDoc = g.subject.Document
		p.used[p.TargetID] = true
	}
	if version != nil && v != *version {
		return nil, ErrVersionMismatch
	}
	p.ETag = tag(v)
	if len(g.routes) > 0 && !slices.Contains(rights, routeRead) {
		return nil, Denied(routeRead)
	}
	if g.subject.SystemKey != "" {
		return nil, ErrBuiltinImmutable
	}
	owner := publicid.Normalize(value(in.Owner))
	if owner != "" && g.teams[owner].ID == 0 {
		return nil, fieldError("/owning_team_id", "unknown_id", "No such Team.")
	}
	if in.Action == transferProfile {
		p.nextOwner = owner
	}
	if in.Action == deleteBlock {
		if err := p.removeBlock(); err != nil {
			return nil, err
		}
		if err := s.validateDocument(Draft{Document: p.nextDoc, profileSettings: storedSettings}); err != nil {
			return nil, err
		}
	}
	if err := p.chooseDefault(rights); err != nil {
		return nil, err
	}
	if err := p.indexChoices(); err != nil {
		return nil, err
	}
	for _, r := range g.routes {
		e, err := p.routeEffect(r)
		if err != nil {
			return nil, err
		}
		if e.After == nil {
			p.Complete = false
		} else {
			p.used[e.After.Effective] = true
			if in.Action == deleteBlock && !sameValue(e.After.Differences, Differences{}) {
				if err := s.checkAfterRemoval(p.nextDoc, e.After.Differences); err != nil {
					return nil, err
				}
			}
		}
		if e.Effect != "unchanged" && e.Effect != "follow" && !slices.Contains(rights, routeWrite) {
			return nil, Denied(routeWrite)
		}
		p.Routes = append(p.Routes, e)
	}
	if len(p.reset) > 0 {
		return nil, invalid("/reset_route_ids", "Select customized inheritors affected by the new default.")
	}
	if len(p.choices) > 0 {
		return nil, invalid("/replacements", "Only replace incompatible assignments.")
	}
	p.revisions()
	return p, nil
}

// A fallback anchor can become active only on reset of the old layout.
// Exercise that exact edit, then check the restored order in every channel
// before offering a confirmation.
func (s *Service) checkAfterRemoval(doc Document, d Differences) error {
	if err := s.validateDocument(d.draft(doc)); err != nil {
		return err
	}
	if len(d.LegacyPositions) == 0 {
		return nil
	}
	changes := Legacy{}.Changes(Legacy{OwnLayout: true}, false, d.Legacy)
	restored, err := ApplyLegacy(doc, d, d, changes)
	if err != nil || len(restored.LegacyPositions) != 0 || s.validateDocument(restored.draft(doc)) != nil {
		return invalid("/block_id", "Reset or edit the affected Route layout before deleting this block. Its saved order would become invalid.")
	}
	return nil
}

func (p *plan) chooseDefault(rights []string) error {
	supplied := p.proposal.DefaultProfileID
	required := p.Action == changeDefault || !p.compatible(p.DefaultProfileID, "")
	if !required {
		if supplied != "" {
			return invalid("/default_profile_id", "The current default remains available.")
		}
		return nil
	}
	if !slices.Contains(rights, orgWrite) {
		return Denied(orgWrite)
	}
	id := publicid.Normalize(supplied)
	p.NewDefaultProfileID = optional(id)
	if id == "" {
		p.DefaultRequired = true
		p.Complete = false
		return nil
	}
	if !p.compatible(id, "") {
		return invalid("/default_profile_id", "Choose an available Organization or built-in profile.")
	}
	p.used[id] = true
	return nil
}

func (p *plan) compatible(id, team string) bool {
	row, ok := p.graph.profiles[id]
	if !ok {
		return false
	}
	owner := row.TeamID.String
	if id == p.graph.subject.PublicID {
		if p.Action == deleteProfile {
			return false
		}
		owner = p.nextOwner
	}
	return owner == "" || owner == team
}

func (p *plan) indexChoices() error {
	for _, r := range p.proposal.Replacements {
		id := publicid.Normalize(r.RouteID)
		if _, ok := p.choices[id]; ok {
			return invalid("/replacements", "Choose one replacement per Route.")
		}
		p.choices[id] = r
	}
	for _, raw := range p.proposal.ResetRouteIDs {
		id := publicid.Normalize(raw)
		if _, ok := p.choices[id]; ok || p.reset[id] {
			return invalid("/reset_route_ids", "Choose one action per Route.")
		}
		p.reset[id] = true
	}
	return nil
}

func (p *plan) revisions() {
	owners := map[string]bool{}
	for _, id := range slices.Sorted(maps.Keys(p.used)) {
		row := p.graph.profiles[id]
		e := ProfileEffect{Revision: Revision{id, tag(row.Version)}, ContentRevision: row.ContentRevision,
			Owner: optional(row.TeamID.String), NewOwner: optional(row.TeamID.String)}
		if id == p.graph.subject.PublicID {
			e.Deleted = p.Action == deleteProfile
			e.NewOwner = optional(p.nextOwner)
			if e.Deleted {
				e.NewOwner = nil
			}
			if p.Action == deleteBlock {
				e.Before = &p.graph.subject.Document
				e.After = &p.nextDoc
			}
		}
		owners[value(e.Owner)] = true
		owners[value(e.NewOwner)] = true
		p.Profiles = append(p.Profiles, e)
	}
	for _, r := range p.Routes {
		owners[value(r.Before.Owner)] = true
		if r.After != nil {
			owners[value(r.After.Owner)] = true
		}
	}
	delete(owners, "")
	for _, id := range slices.Sorted(maps.Keys(owners)) {
		p.Teams = append(p.Teams, Revision{id, tag(p.graph.teams[id].Version)})
	}
}

func (p *plan) routeEffect(r dbgen.ImpactRoutesRow) (RouteEffect, error) {
	before := RouteState{ProfileID: optional(r.ProfileID.String), Owner: optional(r.TeamID.String),
		Effective: cmp.Or(r.ProfileID.String, p.DefaultProfileID), Layout: r.MessageLayout}
	if r.MessageLabels != nil {
		before.Labels = &r.MessageLabels
	}
	if len(r.MessageOverrides) > 0 {
		if err := json.Unmarshal(r.MessageOverrides, &before.Differences); err != nil {
			return RouteEffect{}, fmt.Errorf("read Route differences: %w", err)
		}
	}
	p.used[before.Effective] = true
	after := before
	effect := RouteEffect{Revision: Revision{r.PublicID, tag(r.Version)}, Before: before, After: &after, Effect: "unchanged"}
	in := p.proposal
	if p.Action == deleteBlock {
		if p.removed.affectsRoute(before.Differences) {
			if err := p.pruneRoute(&after); err != nil {
				return RouteEffect{}, err
			}
			effect.Effect = "remove_block"
			effect.LostBlockIDs = []string{publicid.Normalize(in.BlockID)}
		}
		return effect, nil
	}
	choice := r.ProfileID.String
	switch p.Action {
	case changeOwner:
		owner := publicid.Normalize(value(in.Owner))
		if owner != r.TeamID.String {
			effect.Effect = "owner"
			after.Owner = optional(owner)
		}
	case assignRoute:
		id := publicid.Normalize(value(in.ProfileID))
		if id == choice {
			return effect, nil
		}
		if id != "" && !p.compatible(id, value(after.Owner)) {
			return RouteEffect{}, invalid("/profile_id", "Choose a profile available to the Route's owning Team.")
		}
		return p.reassign(effect, id, "replace"), nil
	}
	if choice == "" {
		if p.DefaultProfileID == value(p.NewDefaultProfileID) {
			return effect, nil
		}
		switch {
		case p.reset[r.PublicID] && before.customized():
			delete(p.reset, r.PublicID)
			return p.reassign(effect, "", "reset"), nil
		case !before.customized():
			effect.Effect = "follow"
			after.Effective = value(p.NewDefaultProfileID)
			if after.Effective == "" {
				effect.After = nil
			}
			return effect, nil
		case p.compatible(p.DefaultProfileID, value(after.Owner)):
			effect.Effect = "pin"
			after.ProfileID = optional(p.DefaultProfileID)
			return effect, nil
		}
	} else if p.compatible(choice, value(after.Owner)) {
		return effect, nil
	}
	replacement, ok := p.choices[r.PublicID]
	if !ok {
		effect.Effect = "needs_replacement"
		effect.LostBlockIDs = localIDs(before.Differences)
		effect.After = nil
		return effect, nil
	}
	delete(p.choices, r.PublicID)
	id := publicid.Normalize(replacement.ProfileID)
	if id != "" && !p.compatible(id, value(after.Owner)) {
		return RouteEffect{}, invalid("/replacements", "Choose profiles available to the final owning Teams.")
	}
	return p.reassign(effect, id, "replace"), nil
}

func (r RouteState) customized() bool {
	return r.Labels != nil || r.Layout != nil || !sameValue(r.Differences, Differences{})
}

// A clean inheritor only follows the default. A real change of local choice
// also resets order, channel additions, Thread settings and the old columns.
func (p *plan) reassign(e RouteEffect, id, effect string) RouteEffect {
	e.Effect = effect
	e.LostBlockIDs = localIDs(e.Before.Differences)
	parent := cmp.Or(id, value(p.NewDefaultProfileID))
	if parent == "" {
		e.After = nil
	} else {
		e.After = &RouteState{ProfileID: optional(id), Effective: parent, Owner: e.After.Owner}
	}
	return e
}

func localIDs(d Differences) []string {
	ids := map[string]bool{}
	for _, key := range append([]string{""}, channels...) {
		o := d.layer(key)
		for _, b := range o.Blocks {
			ids[b.ID] = true
		}
		// A lost move belongs to its subject. An anchor may have been
		// absent all along and is not itself an overridden block.
		saved := d.LegacyPositions[key]
		for _, order := range [][]string{o.Order, saved.Order} {
			for _, id := range order {
				ids[id] = true
			}
		}
		for _, change := range o.Changes {
			ids[change.ID] = true
		}
		for _, change := range saved.Changes {
			if change.After != "" || change.Before != "" {
				ids[change.ID] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(ids))
}

// Only the layers that could reference the original occurrence are pruned.
// For example, an absent Telegram anchor is independent of a Slack-only block.
func (p *plan) removeBlock() error {
	id := publicid.Normalize(p.proposal.BlockID)
	doc := p.graph.subject.Document
	remove := func(b Block) bool {
		if b.ID != id {
			return false
		}
		p.removedKind = b.Kind
		return true
	}
	doc.Blocks = slices.DeleteFunc(slices.Clone(doc.Blocks), remove)
	doc.ProfileChannels = maps.Clone(doc.ProfileChannels)
	for ch, o := range doc.ProfileChannels {
		o.Blocks = slices.DeleteFunc(slices.Clone(o.Blocks), remove)
		doc.ProfileChannels[ch] = o
	}
	if p.removedKind == "" {
		return fieldError("/block_id", "unknown_id", "No such Message block.")
	}
	if p.removedKind == "heading" {
		return invalid("/block_id", "Keep the Heading.")
	}
	p.removed = removedProfileBlocks(p.graph.subject.Document, doc)
	for ch := range p.removed {
		if o, ok := doc.ProfileChannels[ch]; ok {
			o.Order, o.Changes = prunePositions(o.Order, o.Changes, id, false)
			if sameValue(o, Override{}) {
				delete(doc.ProfileChannels, ch)
			} else {
				doc.ProfileChannels[ch] = o
			}
		}
	}
	p.nextDoc = doc
	return nil
}

func prunePositions(order []string, changes []Change, id string, saved bool) ([]string, []Change) {
	out := slices.DeleteFunc(slices.Clone(order), func(v string) bool { return v == id })
	var kept []Change
	for _, c := range changes {
		if c.ID == id {
			continue
		}
		removedAnchor := c.After == id || c.Before == id
		if c.After == id {
			c.After = ""
		}
		if c.Before == id {
			c.Before = ""
		}
		// Saved positions also remember the original sequence of IDs.
		if !removedAnchor || saved || c.After != "" || c.Before != "" || len(c.Settings)+len(c.Reset) > 0 {
			kept = append(kept, c)
		}
	}
	return out, kept
}

func (p *plan) pruneRoute(after *RouteState) error {
	id := publicid.Normalize(p.proposal.BlockID)
	d, err := after.clone()
	if err != nil {
		return err
	}
	for _, key := range append([]string{""}, channels...) {
		if key != "" && p.removed[key] == nil {
			continue
		}
		o := d.layer(key)
		o.Order, o.Changes = prunePositions(o.Order, o.Changes, id, false)
		switch {
		case key == "":
			d.Route = o
		case sameValue(o, Override{}):
			delete(d.Channels, key)
		default:
			d.Channels[key] = o
		}
		if saved, ok := d.LegacyPositions[key]; ok {
			saved.Order, saved.Changes = prunePositions(saved.Order, saved.Changes, id, true)
			d.LegacyPositions[key] = saved
		}
	}
	for field, slot := range slots {
		if slot.kind != p.removedKind || !d.Legacy[field] {
			continue
		}
		// A different occurrence in another channel can still own this field.
		retained := false
		for _, key := range append([]string{""}, channels...) {
			for _, change := range d.layer(key).Changes {
				if _, ok := change.Settings[slot.setting]; ok && p.kindOf(d, key, change.ID) == slot.kind {
					retained = true
				}
			}
		}
		if !retained {
			delete(d.Legacy, field)
			if field == labelsField {
				after.Labels = nil
			}
		}
	}
	after.Differences = d
	return nil
}

func (p *plan) kindOf(d Differences, key, id string) string {
	for _, blocks := range [][]Block{p.nextDoc.Blocks, p.nextDoc.ProfileChannels[key].Blocks, d.Route.Blocks, d.Channels[key].Blocks} {
		for _, b := range blocks {
			if b.ID == id {
				return b.Kind
			}
		}
	}
	return ""
}
