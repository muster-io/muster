// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/muster-io/muster/internal/links"
	"github.com/muster-io/muster/internal/messageprofiles"
)

// ProfileLink travels with its visible value, Alert or shared block. It has
// no source label, template, editor position or diagnostic to leak on send.
type ProfileLink struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
	Href string `json:"href"`
}

// ProfileLinkBlock locates visible links in the editor's ordered sections.
type ProfileLinkBlock struct {
	Placement string
	Items     []ProfileLinkTarget
}

type ProfileLinkTarget struct {
	ProfileLink
	RuleID                           string
	BlockID                          string
	RowIndex, LabelIndex, ValueIndex *int
	Inline                           bool
}

// Stored Snapshots and examples have no membership ID. Keep the original
// ordinal through their stable display sort, even for equal fingerprints.
type linkOwner struct {
	id, episode int64
	sample      int
}

func ownerOf(a SourceAlert) linkOwner {
	return linkOwner{a.AlertID, a.Episode, a.sampleIndex}
}

type linkValue struct {
	owner linkOwner
	pair  profilePair
}

type valuePosition struct {
	block        string
	label, value int
}

type profileLinks struct {
	links.ProfileResult
	placement string
	owners    []linkOwner
	values    map[linkValue]valuePosition
	bound     map[string]bool
}

func linkBlock(blocks []messageprofiles.Block) int {
	return slices.IndexFunc(blocks, func(b messageprofiles.Block) bool {
		return b.Kind == "links" && b.Settings["enabled"] != false
	})
}

// Keep the Link rule context independent of the user's display limit and
// order. A live document always supplies a concrete list, even when empty.
func (r *Renderer) readProfileLinks(ctx context.Context, db DBTX, labels profileLabels, blocks []messageprofiles.Block, preview bool) (*profileLinks, error) {
	return r.readBatchLinks(ctx, db, labels, ProfileRequest{Blocks: blocks}, preview, nil)
}

func (r *Renderer) readBatchLinks(ctx context.Context, db DBTX, labels profileLabels, request ProfileRequest, preview bool, batch *links.Batch) (*profileLinks, error) {
	src, blocks := labels.src, request.Blocks
	index := linkBlock(blocks)
	if index < 0 {
		return nil, nil
	}
	s := blocks[index].Settings
	ids := profileNames(s["rules"])
	if !preview && ids == nil {
		ids = []string{}
	}
	out := &profileLinks{placement: cmp.Or(profileString(s["placement"]), "beside_alert")}
	if r.links == nil {
		return out, nil
	}
	// Thread settings also apply in a notice-only profile without an Alerts block.
	showResolved := request.Thread["show_resolved"] != false && !slices.ContainsFunc(blocks, func(b messageprofiles.Block) bool {
		return b.Kind == "alerts" && b.Settings["show_resolved"] == false
	})
	sample := *src
	sample.Alerts = make([]SourceAlert, 0, len(src.Alerts))
	for i := range src.Alerts {
		a := &src.Alerts[i]
		if a.superseded || !a.Firing && !showResolved {
			continue
		}
		sample.Alerts = append(sample.Alerts, *a)
	}
	var tail []SourceAlert
	if src.ID == 0 {
		legacySnapshotOrder(&sample)
		tail = sample.Alerts[min(len(sample.Alerts), links.ReadAlerts):]
		sample.Alerts = sample.Alerts[:min(len(sample.Alerts), links.ReadAlerts)]
	}
	var displayed []SourceAlert
	if slices.ContainsFunc(blocks, func(b messageprofiles.Block) bool { return b.Kind == "alerts" && b.Settings["enabled"] != false }) {
		displayed = labels.data.rows
	}
	out.owners = make([]linkOwner, 0, len(sample.Alerts)+len(displayed))
	for _, a := range sample.Alerts {
		out.owners = append(out.owners, ownerOf(a))
	}
	in := r.linkInput(&sample)
	selection := links.Selection{IDs: ids, Preview: preview, Batch: batch}
	// Count before superseded and resolved filtering. A full read can
	// leave fewer than 1000 eligible rows while still omitting others.
	if len(tail) > 0 || src.ID != 0 && src.TotalAlerts > int64(len(src.Alerts)) {
		// Annotation URLs always belong to the displayed Alert. Label
		// rules need the first owner in the independent C-12 order.
		loc := location(src.TimeZone)
		in.Targets = in.Data.Alerts
		for _, a := range displayed {
			owner := ownerOf(a)
			if owner == (linkOwner{}) || slices.Contains(out.owners, owner) {
				continue
			}
			out.owners = append(out.owners, owner)
			in.Targets = append(in.Targets, alertData(a, loc))
		}
		selection.Owners = func(keys []string) (map[string][]links.LabelOwner, error) {
			missing := labels.missingPairs(keys, displayed, sample.Alerts, blocks, out.placement)
			return out.resolveOwners(ctx, r.q(db), r.orgID, src.ID, showResolved, tail, missing)
		}
	}
	result, err := r.links.EvaluateProfile(ctx, db, in, selection)
	if err != nil {
		return nil, err
	}
	out.ProfileResult = result
	if out.placement == "label" {
		out.values = make(map[linkValue]valuePosition)
	}
	return out, nil
}

// A successful legacy Root, Compact projection or Ack Timeout notice has
// one shared line. Include the original distinguishing value where C-38
// may display it. Never reveal a filtered label in a link caption.
func (p *profileLinks) shared(src *Source, markup Markup) []links.Link {
	return p.sharedCaptions(func(key string) bool {
		return src.profileLabelAllowed(markup, "labels", key) && src.profileLabelAllowed(markup, "alerts", key)
	})
}

func (in ProfileRequest) threadCaptions(exclusions []string) []links.Link {
	labels := profileLabels{exclusions: exclusions}
	return in.links.sharedCaptions(func(key string) bool {
		return labels.allowed(in.Thread, key) && labels.allowedIn(in.Blocks, "labels", key)
	})
}

func (p *profileLinks) sharedCaptions(allowed func(string) bool) []links.Link {
	if p == nil {
		return nil
	}
	var out []links.Link
	seen := make(map[string]bool)
	for _, c := range p.Links {
		if !seen[c.URL] {
			seen[c.URL] = true
			l := c.Link
			if c.Label != "" && allowed(c.Label) {
				l.Name += ": " + profileSingleLine(c.Value)
			}
			out = append(out, l)
		}
	}
	return out
}

// Remember positions only while creating visible values. Neither a count
// nor an excluded value can claim a link. A repeated pair keeps its first
// occurrence in label precedence order.
func (p *profileLinks) remember(owner linkOwner, pair profilePair, at valuePosition) {
	if p == nil || p.values == nil {
		return
	}
	key := linkValue{owner, pair}
	if _, exists := p.values[key]; !exists {
		p.values[key] = at
	}
}

func namedProfileLinks(items []ProfileLink, format Markup) string {
	parts := make([]string, 0, len(items))
	for _, l := range items {
		parts = append(parts, link(format, l.Name, l.Href))
	}
	return strings.Join(parts, " · ")
}

func (v ProfileValue) linkedText(index int, text string, format Markup) string {
	if index >= len(v.Links) || len(v.Links[index]) == 0 {
		return Escaper(format)(text)
	}
	items := v.Links[index]
	out := link(format, text, items[0].Href)
	if len(items) > 1 {
		out += " " + namedProfileLinks(items[1:], format)
	}
	return out
}

type profileLinkTargets struct {
	section *ProfileSection
	byID    map[string]*ProfileBlock
	alerts  *ProfileBlock
	rows    map[linkOwner]int
}

// Bind only after a successful custom Line has replaced its structured
// fields. It may retain a named link, but no part of its text is a label.
func (p *ProfilePreview) linkTargets(index int, data profileData) profileLinkTargets {
	targets := profileLinkTargets{section: &p.Sections[index], byID: make(map[string]*ProfileBlock), rows: make(map[linkOwner]int)}
	for i := range p.Sections {
		part := &p.Sections[i]
		targets.byID[part.ID] = &part.Block
		if part.Alerts != nil {
			targets.alerts = &part.Block
			for j, a := range data.rows[:len(part.Block.Rows)] {
				if owner := ownerOf(a); owner != (linkOwner{}) {
					targets.rows[owner] = j
				}
			}
		}
	}
	return targets
}

func (t profileLinkTargets) place(set *profileLinks, c links.Candidate, item *ProfileLinkTarget, format Markup) bool {
	shared := func() bool {
		if set.bound[c.URL] {
			return false
		}
		t.section.Block.Links = append(t.section.Block.Links, item.ProfileLink)
		return true
	}
	if c.Index < 0 || set.placement == "shared" {
		return shared()
	}
	owner := set.owners[c.Index]
	pair := profilePair{c.Label, c.Value}
	if at, ok := set.values[linkValue{pair: pair}]; ok && c.Label != "" && t.byID[at.block].Kind == "labels" {
		item.attach(&t.byID[at.block].Items[at.label], at)
		return true
	}
	if t.alerts == nil {
		return shared()
	}
	i, ok := t.rows[owner]
	if !ok {
		// A row beyond the limit cannot give its links to a sibling.
		return false
	}
	row := &t.alerts.Rows[i]
	if row.Line == "" && len(row.Labels)+len(row.Annotations) == 0 {
		return shared()
	}
	item.RowIndex, item.BlockID = &i, t.alerts.ID
	if at, ok := set.values[linkValue{owner, pair}]; ok && c.Label != "" && at.label < len(row.Labels) {
		item.attach(&row.Labels[at.label], at)
		return true
	}
	if set.bound[c.URL] {
		// Removing an inline value also removes its named alternatives.
		// Only the same original pair may inherit these URLs.
		return false
	}
	// A legacy Line can already print this Alert's GeneratorURL. Do not
	// append the same URL again or try to turn custom text into a label.
	if row.Line != "" && slices.Contains(strings.Fields(row.Line), Escaper(format)(c.URL)) {
		return false
	}
	row.Links = append(row.Links, item.ProfileLink)
	return true
}

func (p *ProfilePreview) bindLinks(src *Source, in ProfileRequest, data profileData) {
	set := in.links
	if set == nil {
		return
	}
	targets := p.linkTargets(linkBlock(in.Blocks), data)
	section := targets.section
	section.Block = ProfileBlock{ID: section.ID, Kind: "links"}
	section.Links = &ProfileLinkBlock{Placement: set.placement}
	seen := make(map[string]bool)
	var placed []links.Candidate
	for _, candidate := range set.Links {
		if seen[candidate.URL] {
			continue
		}
		item := ProfileLinkTarget{BlockID: section.ID, RuleID: candidate.Rule, ProfileLink: ProfileLink{Kind: candidate.Kind,
			Name: profileSingleLine(Value(candidate.Name)), Href: candidate.URL}}
		if candidate.Kind != links.KindRule {
			item.Name = T(src.Route.Language, "link."+candidate.Kind, nil)
		}
		if !targets.place(set, candidate, &item, in.Format) {
			continue
		}
		section.Links.Items = append(section.Links.Items, item)
		if item.LabelIndex != nil {
			if set.bound == nil {
				set.bound = make(map[string]bool)
			}
			set.bound[candidate.URL] = true
		}
		placed = append(placed, candidate)
		seen[candidate.URL] = true
	}
	// Only surviving candidates may be rebound after a reduction. A
	// duplicate URL on another Alert cannot replace a discarded owner.
	set.Links = placed
	section.rendered(namedProfileLinks(section.Block.Links, in.Format))
	if len(section.Links.Items) > 0 {
		section.Status = "rendered"
	}
	if set.Failed {
		section.Diagnostic = "link_rule_failed"
	}
	if len(set.Links) == 0 {
		return
	}
	emoji := Message{Colour: ColourResolved, StatusStyles: p.Message.StatusStyles}.profileEmoji()
	for i := range p.Sections {
		part := &p.Sections[i]
		switch part.Block.Kind {
		case "labels":
			part.Output = profileItemsText(part.Block, src.Route.Language, in.Format, emoji)
		case "annotations":
			part.Block.removeLinkedAnnotations(seen)
			part.rendered(profileItemsText(part.Block, src.Route.Language, in.Format, emoji))
		case "alerts":
			part.Block.removeLinkedAnnotations(seen)
			part.Alerts, part.Output = profileAlertText(part.Block, src.Route.Language, in.Format, emoji)
			if part.Output == "" {
				part.Status = "empty"
			}
		}
	}
}

func (item *ProfileLinkTarget) attach(v *ProfileValue, at valuePosition) {
	if v.Links == nil {
		v.Links = make([][]ProfileLink, len(v.Values))
	}
	item.BlockID, item.LabelIndex, item.ValueIndex = at.block, &at.label, &at.value
	item.Inline = len(v.Links[at.value]) == 0
	visible := item.ProfileLink
	if item.Inline {
		// Only the displayed value supplies the link text.
		// Preserve the name in the preview target only.
		visible.Name = ""
	}
	v.Links[at.value] = append(v.Links[at.value], visible)
}
