// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/messageprofiles"
)

// BlockDiagnostic is local to a preview. A repeated kind is identified
// by occurrence, never by its human-readable caption or array position.
type BlockDiagnostic struct {
	BlockID, Stage, Reason string
}

// Keep the original comparison set, template results and link owners.
// Fitting makes no calls to the database, sandbox or delivery.
type profileFit struct {
	*ProfilePreview
	src   *Source
	in    ProfileRequest
	data  profileData
	set   settings
	frame Message
	event ProfileBlock
}

func (p *ProfilePreview) fitProfile(src *Source, in ProfileRequest, data profileData, set settings, frame Message) {
	for _, section := range p.Sections {
		if section.Diagnostic != "" {
			id := section.ID
			if section.Block.ID == "thread_event" {
				id = section.Block.ID
			}
			p.Diagnostics = append(p.Diagnostics, BlockDiagnostic{id, "render", section.Diagnostic})
		}
	}
	p.Budget = in.measure(*p)
	if p.Budget.Fits {
		return
	}
	in.Blocks = slices.Clone(in.Blocks)
	f := profileFit{ProfilePreview: p, src: src, in: in, data: data, set: set, frame: frame}
	if p.ThreadEvent != nil {
		f.event = p.Message.Blocks[0]
	}
	// Required areas have no removal step. They remain in every candidate,
	// so the first fit includes the space they actually need.
	if f.optional() || f.links() || f.assignees() || f.notices() || f.title() {
		return
	}
	f.minimum()
}

// compose works only on safe semantic values. A Thread retains the same
// event, recipients, Lead and restricted buttons, without a root heading.
func (f *profileFit) compose() {
	p := f.ProfilePreview
	p.compose(f.in, f.frame)
	if t := p.ThreadEvent; t != nil {
		m := &p.Message
		m.Blocks = append([]ProfileBlock{f.event}, m.Blocks...)
		t.Notice = f.event.Text
		if t.Kind == EventAckTimeout && f.event.Format != "" {
			m.Blocks = m.Blocks[:1]
			m.Body = &Body{Text: t.Notice, Markup: f.in.Format}
			p.Output = t.Notice
		} else {
			text := Escaper(f.in.Format)(t.Notice)
			if p.Output != "" {
				text += "\n" + p.Output
			}
			m.Lines = nil
			m.Body = &Body{Text: text, Markup: f.in.Format}
			p.Output = text
		}
	}
	p.Budget = f.in.measure(*p)
}

func (f *profileFit) changed(id, stage, reason string) bool {
	f.Diagnostics = append(f.Diagnostics, BlockDiagnostic{id, stage, reason})
	f.compose()
	return f.Budget.Fits
}

// Removing a label, annotation or shared field can release its original
// pair for another occurrence. Forget only display positions. A discarded
// occurrence stays disabled, and every Alert keeps its original identity.
func (f *profileFit) rebuild() {
	if set := f.in.links; set != nil {
		clear(set.values)
	}
	f.profileContent(f.src, f.in, f.data, f.set, f.frameURL())
	f.bindLinks(f.src, f.in, f.data)
}

func (f *profileFit) frameURL() string {
	if f.frame.Heading != nil {
		return f.frame.Heading.URL
	}
	for _, s := range f.Sections {
		if s.Alerts != nil {
			return s.Block.GroupURL
		}
	}
	return ""
}

func optionalPriority(b messageprofiles.Block) int {
	switch b.Settings["priority"] {
	case "low":
		return 0
	case "high":
		return 2
	}
	return 1
}

func (f *profileFit) optional() bool {
	var order []int
	for i, b := range f.in.Blocks {
		switch b.Kind {
		case "heading", "links", "service", "buttons":
			continue
		}
		if b.Settings["enabled"] != false {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(i, j int) int {
		return cmp.Compare(optionalPriority(f.in.Blocks[i]), optionalPriority(f.in.Blocks[j]))
	})
	for {
		// A formerly empty consumer can now have a value. Visit it in
		// priority order, without ever reconsidering a removed occurrence.
		pos := slices.IndexFunc(order, func(i int) bool {
			s := f.Sections[i]
			return s.Output != "" && s.Block.ID != "thread_event" && (s.Alerts == nil || len(s.Alerts.Rows) > 0)
		})
		if pos < 0 {
			return false
		}
		i := order[pos]
		b := &f.in.Blocks[i]
		part := &f.Sections[i]
		reason := "block_removed"
		if list := part.Alerts; list != nil {
			// The last rendered index may precede empty input rows.
			// Never decrease either category in the exact comparison set.
			last := list.Rows[len(list.Rows)-1].RowIndex
			f.in.rowLimit = &last
			reason = "alert_removed"
		} else {
			b.Settings = map[string]any{"enabled": false}
			order = slices.Delete(order, pos, pos+1)
			part.Output, part.Status, part.Block = "", "hidden", ProfileBlock{}
		}
		before := 0
		if f.in.links != nil {
			before = len(f.in.links.Links)
		}
		f.rebuild()
		if before > 0 && len(f.in.links.Links) < before {
			f.Diagnostics = append(f.Diagnostics, BlockDiagnostic{part.ID, "optional", reason})
			part = &f.Sections[linkBlock(f.in.Blocks)]
			reason = "link_owner_removed"
		}
		if f.changed(part.ID, "optional", reason) {
			return true
		}
	}
}

func (f *profileFit) links() bool {
	i := linkBlock(f.in.Blocks)
	if i < 0 {
		return false
	}
	part := &f.Sections[i]
	for part.Links != nil && len(part.Links.Items) > 0 {
		if f.ThreadEvent != nil && f.ThreadEvent.Kind == EventAckTimeout {
			n := len(part.Links.Items) - 1
			part.Links.Items = part.Links.Items[:n]
			part.Block.Links = part.Block.Links[:n]
			part.Output = namedProfileLinks(part.Block.Links, f.in.Format)
			if n == 0 {
				part.Status = "empty"
			}
			f.event.Links = f.event.Links[:n+1]
			f.Message.Links = f.Message.Links[:n+1]
		} else {
			set := f.in.links
			set.Links = set.Links[:len(set.Links)-1]
			f.rebuild()
		}
		if f.changed(part.ID, "links", "link_removed") {
			return true
		}
	}
	return false
}

func (f *profileFit) assignees() bool {
	s, id := f.serviceArea()
	if s == nil || len(f.src.Assignees) < 2 {
		return false
	}
	for i, item := range s.Items {
		if item.Field == "assignees" {
			s.Items[i].Text = briefAssignees(f.src, false)
			f.refreshService(f.in.Format)
			return f.changed(id, "assignees", "assignees_counted")
		}
	}
	return false
}

func (f *profileFit) notices() bool {
	if t := f.ThreadEvent; t != nil {
		// A preformatted notice is atomic. Never cut a template's tags,
		// link, Mention token or strike to make a shorter notice.
		text := f.essentialEvent()
		if text == f.event.Text {
			return false
		}
		f.setEvent(text)
		return f.changed("thread_event", "notices", "event_shortened")
	}
	s, id := f.serviceArea()
	if s == nil {
		return false
	}
	for i := len(s.Items) - 1; i >= 0; i-- {
		if s.Items[i].Required {
			continue
		}
		s.Items = slices.Delete(s.Items, i, i+1)
		f.refreshService(f.in.Format)
		if f.changed(id, "notices", "notice_removed") {
			return true
		}
	}
	for i := range s.Items {
		item := &s.Items[i]
		before := *item
		item.Icon = ""
		if f.src.AttachedTo != nil && item.Field == "warning" && item.Text == attachedNotice(f.src, false) {
			item.Text = attachedNotice(f.src, true)
		}
		if before != *item {
			f.refreshService(f.in.Format)
			if f.changed(id, "notices", "notice_shortened") {
				return true
			}
		}
	}
	return false
}

func (f *profileFit) essentialEvent() string {
	lang := f.Message.Language
	if f.event.Source == Republication {
		// The essential event is the original pointer itself.
		return f.event.Text
	}
	if f.event.Source == EventAckTimeout {
		return T(lang, "profile.timeout", Args{"number": strconv.FormatInt(f.src.Number, 10)})
	}
	// Do not borrow names, times or labels from a later episode.
	sample := &Source{Number: f.src.Number, Route: RouteRef{Language: lang}}
	return strings.Join((threadInput{degraded: true}).lines(sample, f.event.Source, f.frameURL()), "\n")
}

func (f *profileFit) setEvent(text string) {
	if f.event.Format != "" {
		text = Escaper(f.in.Format)(text)
	}
	f.event.Text = text
	for i := range f.Sections {
		s := &f.Sections[i]
		if s.Block.ID == "thread_event" {
			s.Output, s.Block.Text = text, text
		}
	}
}

// Search only within the plain title. The number, emoji and URL are
// independent of that text and the channel always measures the final link.
func (f *profileFit) title() bool {
	for i := range f.Sections {
		s := &f.Sections[i]
		h := s.Block.Header
		if h == nil || !h.ShowTitle {
			continue
		}
		prefix := ""
		if h.ShowNumber {
			prefix = "#" + strconv.FormatInt(f.src.Number, 10) + " "
		}
		title, ok := strings.CutPrefix(h.Text, prefix)
		if !ok {
			continue
		}
		n := utf8.RuneCountInString(title)
		if n <= 1 {
			return false
		}
		best := ellipsis
		for lo, hi := 1, n-1; lo <= hi; {
			mid := (lo + hi) / 2
			short := shortNeutral(title, mid)
			h.Text = prefix + short
			s.Output = h.output(f.in.Format)
			f.compose()
			if f.Budget.Fits {
				best, lo = short, mid+1
			} else {
				hi = mid - 1
			}
		}
		h.Text = prefix + best
		s.Output = h.output(f.in.Format)
		return f.changed(s.ID, "title", "title_shortened")
	}
	return false
}

// A minimum never consults the source labels, an optional template or a
// button set. Preserve the already restricted controls and required areas.
func (f *profileFit) minimum() {
	id := "thread_event"
	if f.ThreadEvent != nil {
		f.setEvent(f.essentialEvent())
	}
	for i := range f.Sections {
		s := &f.Sections[i]
		switch {
		case s.Block.Header != nil:
			h := s.Block.Header
			id = s.ID
			h.Text = T(f.Message.Language, "link.open", nil)
			if h.ShowNumber {
				h.Text = "#" + strconv.FormatInt(f.src.Number, 10)
			}
			h.ShowTitle = false
			s.Output = h.output(f.in.Format)
		case s.Block.Service != nil, s.Block.Buttons != nil, s.Block.ID == "thread_event", s.Output == "":
		default:
			f.Diagnostics = append(f.Diagnostics, BlockDiagnostic{s.ID, "minimum", "block_removed"})
			s.Output, s.Status, s.Alerts, s.Links, s.Block = "", "hidden", nil, nil, ProfileBlock{}
		}
	}
	if s, _ := f.serviceArea(); s != nil {
		for i, item := range s.Items {
			if item.Field == "assignees" {
				s.Items[i].Text = briefAssignees(f.src, true)
			}
		}
		f.refreshService(f.in.Format)
	}
	f.changed(id, "minimum", "protected_minimum")
	f.Budget.Minimum = true
}
