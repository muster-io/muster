// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"slices"
	"sort"
	"strconv"
	"strings"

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
	src      *Source
	in       ProfileRequest
	data     profileData
	set      settings
	frame    Message
	event    ProfileBlock
	thread   *threadInput
	recorder *profilePlan
	replay   *profilePlan
}

func (p *ProfilePreview) fitProfile(src *Source, in ProfileRequest, data profileData, set settings, frame Message, thread *threadInput) {
	for _, section := range p.Sections {
		if section.Diagnostic != "" {
			id := section.ID
			if section.Block.ID == "thread_event" {
				id = section.Block.ID
			}
			p.Diagnostics = append(p.Diagnostics, BlockDiagnostic{id, "render", section.Diagnostic})
		}
	}

	in.Blocks = slices.Clone(in.Blocks)
	f := profileFit{ProfilePreview: p, src: src, in: in, data: data, set: set, frame: frame, thread: thread}
	if p.ThreadEvent != nil {
		f.event = p.Message.Blocks[0]
	}
	if in.prepare {
		f.prepareProfile()
		return
	}
	if in.Test && (in.Format == MarkupHTML || in.Format == MarkupMrkdwn || in.Format == MarkupCommonMark) && in.NativePayload != nil {
		// On retry Telegram needs room for resolved emoji and Slack
		// limits text alone to 3,000 bytes. A bridge can change its limits
		// while waiting for the limiter. Keep the same post-template
		// candidates as the delivery worker for the second fit.
		f.prepareProfile()
		if p.Message.HasProfile() {
			msg, budget, err := p.Message.ProjectProfile(in)
			p.Budget = budget
			if err == nil {
				p.Message = msg
			}
		}
		return
	}
	p.Budget = in.measure(*p)
	if p.Budget.Fits {
		return
	}
	// Required areas have no removal step. They remain in every candidate,
	// so the first fit includes the space they actually need.
	if !f.optional() {
		f.finish()
	}
}

func (f *profileFit) finish() {
	if f.links() || f.assignees() || f.notices() || f.title() {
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
	if f.replay != nil {
		if len(p.Message.Blocks) > 0 && p.Message.Blocks[0].Header != nil && p.Message.Heading != nil {
			applyHeader(&p.Message, p.Message.Blocks[0].Header)
		}
		p.Message.Body = &Body{Text: p.Message.ProfileBody(f.in.Format), Markup: f.in.Format}
	}
	p.Budget = f.in.measure(*p)
}

func (f *profileFit) changed(id, stage, reason string) bool {
	f.Diagnostics = append(f.Diagnostics, BlockDiagnostic{id, stage, reason})
	f.compose()
	if f.recorder != nil && stage == "optional" {
		f.recorder.capture(f.ProfilePreview)
		return false
	}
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
			if f.shortenTelegramRow(i, last) {
				return true
			}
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
	// The optional stage has already removed every visible row and value.
	// Keep its remainder counts, annotations and URL owners frozen. Rebinding
	// after dropping a shared link would release its URL into Annotations.
	links := part.Block.Links
	if len(links) == 0 {
		return false
	}
	items := part.Links.Items
	apply := func(n int) {
		part.Links.Items = items[:n]
		part.Block.Links = links[:n]
		part.Output = namedProfileLinks(part.Block.Links, f.in.Format)
		part.Status = "rendered"
		if n == 0 {
			part.Status = "empty"
		}
		if f.event.Source == EventAckTimeout {
			// The Alert Group link is mandatory and outside Links.
			f.event.Links = f.event.Links[:n+1]
			f.Message.Links = f.Message.Links[:n+1]
		}
	}
	// Only whole links and their separators vary, so prefix size is
	// monotonic. The full list already failed. Measure the real candidate,
	// including its envelope, at most logarithmically many times.
	keep := sort.Search(len(links)-1, func(i int) bool {
		apply(i + 1)
		f.compose()
		return !f.Budget.Fits
	})
	apply(keep)
	return f.changed(part.ID, "links", "link_removed")
}

func (f *profileFit) assignees() bool {
	s, id := f.serviceArea()
	if s == nil || f.shortAssignees(false) == "" {
		return false
	}
	for i, item := range s.Items {
		if item.Field == "assignees" {
			s.Items[i].Text = f.shortAssignees(false)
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
		if t.Kind == EventPaged && f.thread.page != nil {
			return f.briefPage(*f.thread.page)
		}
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
		if f.replay != nil && f.replay.Attachment != "" && i == f.replay.AttachmentIndex {
			item.Text = f.replay.Attachment
		} else if f.src.AttachedTo != nil && item.Field == "warning" && item.Text == attachedNotice(f.src, false) {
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
	if f.replay != nil {
		return f.replay.Event
	}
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
	input := threadInput{degraded: true}
	if f.event.Source == EventAlertsAdded {
		input = *f.thread
		input.bodies = nil
		input.entry.OwnerName, _ = fitGraphemes(input.entry.OwnerName, 32, 0)
	}
	return strings.Join(input.lines(sample, f.event.Source, f.frameURL()), "\n")
}

// The Page and its Route come from the same saved event. Keep the step,
// source and failure reason, then as many whole logins as fit. The Lead
// still belongs to delivery, independently of this plain text.
func (f *profileFit) briefPage(page PageInput) bool {
	lang := f.Message.Language
	route, _ := fitGraphemes(f.src.Route.Name, 32, 0)
	page.ChainTeam, _ = fitGraphemes(page.ChainTeam, 32, 0)
	// Drop verbose targets first. Where possible, retain each person's
	// original warning and the chain's importance and repeat interval.
	lines := PageMessage(lang, route, "", "", PageInput{Source: page.Source, ChainTeam: page.ChainTeam,
		Unlinked: page.Unlinked, Messenger: page.Messenger, Importance: page.Importance, Again: page.Again, AgainSeconds: page.AgainSeconds}).Lines
	step := T(lang, "page.leadBefore", Args{"step": strconv.Itoa(page.Step)}) + lines[len(lines)-1]
	lines[len(lines)-1] = step
	f.setEvent(strings.Join(lines, "\n"))
	f.compose()
	if f.Budget.Fits || len(page.Unlinked) == 0 {
		return f.changed("thread_event", "notices", "event_shortened")
	}

	names := make([]string, len(page.Unlinked))
	for i, login := range page.Unlinked {
		names[i] = Value("@" + login)
	}
	messenger := cmp.Or(messengerNames[page.Messenger], page.Messenger)
	apply := func(n int) {
		people := strings.Join(names[:n], ", ")
		if n < len(names) {
			people = strings.TrimSpace(people + " " + T(lang, "alerts.more", Args{"count": strconv.Itoa(len(names) - n)}))
		}
		f.setEvent(T(lang, "page.notDeliveredMany", Args{"people": people, "messenger": messenger}) + "\n" + step)
	}
	// Showing everyone avoids the count and can cost less than omitting
	// just one short login. Check the complete list separately.
	apply(len(names))
	f.compose()
	if !f.Budget.Fits {
		keep := sort.Search(len(names)-1, func(i int) bool {
			apply(i + 1)
			f.compose()
			return !f.Budget.Fits
		})
		apply(keep)
	}
	return f.changed("thread_event", "notices", "event_shortened")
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
		if title == "" {
			return false
		}
		best := fitShorterTitle(title, func(short string) bool {
			h.Text = prefix + short
			s.Output = h.output(f.in.Format)
			f.compose()
			return f.Budget.Fits
		})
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
	if s, serviceID := f.serviceArea(); s != nil {
		for i, item := range s.Items {
			if item.Field == "assignees" {
				if text := f.shortAssignees(true); text != "" && text != item.Text {
					s.Items[i].Text = text
					f.Diagnostics = append(f.Diagnostics, BlockDiagnostic{serviceID, "minimum", "assignee_shortened"})
				}
			}
		}
		f.refreshService(f.in.Format)
	}
	f.changed(id, "minimum", "protected_minimum")
	f.Budget.Minimum = true
}
