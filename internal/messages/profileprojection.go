// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"encoding/json"
	"errors"
	"hash/crc32"
	"reflect"
	"slices"

	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/templates"
)

// A plan is compiled once per markup, while the exact comparison set and
// successful Line results (including empty strings) are still available.
// It contains only the resulting semantic blocks. Optional removal is a
// finite sequence independent of the target: removing a consumer can
// release a pair for a later occurrence or change a link's owner.
type profilePlan struct {
	Version         int
	Format          Markup
	Number          int64
	Steps           [][]blockChange `json:",omitempty"`
	Counted         string          `json:",omitempty"`
	Minimum         string          `json:",omitempty"`
	Attachment      string          `json:",omitempty"`
	AttachmentIndex int             `json:",omitempty"`
	Event           string          `json:",omitempty"`
	Page            *PageInput      `json:",omitempty"`
	Route           string          `json:",omitempty"`
	frameNotices    int
	required        *ServiceBlock
	first, last     []ProfileBlock
	initial         *ProfilePreview
}

// A change replaces a block, removes it or keeps a prefix of the Alert
// list. The latter avoids copying up to twenty rows at every reduction.
type blockChange struct {
	ID    string
	At    int           `json:",omitempty"`
	Keep  int           `json:",omitempty"`
	Value *ProfileBlock `json:",omitempty"`
}

func findBlock(blocks []ProfileBlock, id string) int {
	return slices.IndexFunc(blocks, func(b ProfileBlock) bool { return b.ID == id })
}

func changes(from, to []ProfileBlock) []blockChange {
	var out []blockChange
	for _, b := range from {
		if findBlock(to, b.ID) < 0 {
			out = append(out, blockChange{ID: b.ID})
		}
	}
	for i, b := range to {
		c := blockChange{ID: b.ID, At: i, Value: &b}
		if j := findBlock(from, b.ID); j >= 0 {
			prev := from[j]
			trim := len(b.Rows) > 0 && len(b.Rows) < len(prev.Rows)
			if trim {
				prev.Rows = prev.Rows[:len(b.Rows)]
			}
			if reflect.DeepEqual(prev, b) {
				if !trim {
					continue
				}
				c.Keep, c.Value = len(b.Rows), nil
			}
		}
		out = append(out, c)
	}
	return out
}

var errProfileState = errors.New("invalid stored Message profile")

func applyChanges(blocks []ProfileBlock, step []blockChange) ([]ProfileBlock, error) {
	for _, c := range step {
		i := findBlock(blocks, c.ID)
		switch {
		case c.Value != nil:
			if c.Value.ID != c.ID || c.At < 0 || c.At > len(blocks) {
				return nil, errProfileState
			}
			if i >= 0 {
				blocks[i] = *c.Value
			} else {
				blocks = slices.Insert(blocks, c.At, *c.Value)
			}
		case i < 0 || c.Keep < 0 || c.Keep > len(blocks[i].Rows):
			return nil, errProfileState
		case c.Keep != 0:
			blocks[i].Rows = blocks[i].Rows[:c.Keep]
		default:
			blocks = slices.Delete(blocks, i, i+1)
		}
	}
	return blocks, nil
}

func (p *profilePlan) capture(v *ProfilePreview) {
	if !v.Budget.Fits {
		return
	}
	blocks := slices.DeleteFunc(slices.Clone(v.Message.Blocks), func(b ProfileBlock) bool { return b.Kind == "buttons" })
	if p.initial == nil {
		initial := *v
		initial.Sections = slices.Clone(v.Sections)
		initial.Diagnostics = slices.Clone(v.Diagnostics)
		p.initial, p.first, p.required = &initial, blocks, v.Message.RequiredService
	} else if step := changes(p.last, blocks); len(step) > 0 {
		p.Steps = append(p.Steps, step)
	}
	p.last = blocks
}

func (f *profileFit) shortAssignees(minimum bool) string {
	if f.replay != nil {
		if minimum {
			return f.replay.Minimum
		}
		return f.replay.Counted
	}
	if !minimum && len(f.src.Assignees) < 2 {
		return ""
	}
	return briefAssignees(f.src, minimum)
}

// Prune only candidates that already exceed the channel's ceiling
// without any controls, Mention line, heading or transport wrapper.
// A Connection limit, the JSON of the private plan and the approximation
// of a preview are never used as ceilings. Controls come from the
// actual frame at projection time.
func (f *profileFit) prepareProfile() {
	plan := &profilePlan{Version: 1, Format: f.in.Format, Number: f.src.Number}
	// Internal tokens can be longer than their native replacement (or
	// disappear). A linked person's handle can also be shorter than their
	// display name. Leave both costs to the exact target measurement.
	lowerBound := func(s string) string {
		return templates.ReplaceTokens(s, func(token templates.Token) string {
			if plan.Format == MarkupMarkdown || plan.Format == MarkupHTML {
				// Mattermost and Telegram keep the neutral text in the body on every post.
				// The extra line of a Loud post is counted only by the adapter.
				return Neutralize(tokenText(token))
			}
			return ""
		})
	}
	linked := len(f.frame.Footers) > 0
	f.in.NativePayload = func(v ProfilePreview) ProfilePayload {
		m := v.Message
		if linked {
			m.RequiredService = nil
			m.Blocks = slices.DeleteFunc(slices.Clone(m.Blocks), func(b ProfileBlock) bool { return b.Service != nil })
		}
		payload := ProfilePayload{Body: lowerBound(m.ProfileBody(plan.Format))}
		if plan.Format == MarkupMrkdwn {
			for _, s := range v.Sections {
				if info := s.Block.Information; info != nil {
					// The caption is section text. Each field has its own limit.
					caption, fields := info.Parts(plan.Format)
					payload.Sections = append(payload.Sections, caption)
					payload.Fields = append(payload.Fields, fields...)
					continue
				}
				if s.Block.Header == nil && s.Block.Buttons == nil && (!linked || s.Block.Service == nil) {
					payload.Sections = append(payload.Sections, lowerBound(s.Output))
				}
			}
		}
		return payload
	}
	f.in.BridgeLimit = bridgeMaximum
	f.Budget = f.in.measure(*f.ProfilePreview)
	plan.capture(f.ProfilePreview)
	f.recorder = plan
	f.optional()
	f.recorder = nil
	if plan.initial == nil {
		f.finish()
		plan.capture(f.ProfilePreview)
		if plan.initial == nil {
			return
		}
	}
	*f.ProfilePreview = *plan.initial
	f.Message.plan = plan
	plan.initial, plan.last = nil, nil
	if s, _ := f.serviceArea(); s != nil {
		for i, item := range s.Items {
			if item.Field == "assignees" {
				plan.Counted = f.shortAssignees(false)
				plan.Minimum = f.shortAssignees(true)
			}
			if f.src.AttachedTo != nil && item.Field == "warning" && item.Text == attachedNotice(f.src, false) {
				plan.AttachmentIndex, plan.Attachment = i, attachedNotice(f.src, true)
			}
		}
	}
	if f.thread != nil {
		if pg := f.thread.page; pg != nil {
			plan.Route, _ = fitGraphemes(f.src.Route.Name, 32, 0)
			plan.Page = &PageInput{Step: pg.Step, Source: pg.Source, ChainTeam: pg.ChainTeam, Unlinked: pg.Unlinked, Messenger: pg.Messenger,
				Importance: pg.Importance, Again: pg.Again, AgainSeconds: pg.AgainSeconds}
		} else {
			plan.Event = f.essentialEvent()
		}
	}
}

func copyService(s *ServiceBlock) *ServiceBlock {
	if s == nil {
		return nil
	}
	return &ServiceBlock{Items: slices.Clone(s.Items)}
}

// HasProfile reports that this value carries a reusable post-template input.
func (m Message) HasProfile() bool { return m.plan != nil }

// ProjectProfile uses the current controls, notes and Lead. The immutable
// plan can be shared by all Destinations of one markup and reused after
// restart, with a different envelope or a different Connection limit.
func (m Message) ProjectProfile(in ProfileRequest) (Message, ProfileRenderBudget, error) {
	p := m.plan
	if p == nil {
		return m, ProfileRenderBudget{}, nil
	}
	if in.Format != "" && in.Format != p.Format {
		return Message{}, ProfileRenderBudget{}, errProfileState
	}
	in.Format = p.Format
	if p.frameNotices > 0 {
		m.Notices = slices.Clone(m.Notices[p.frameNotices:])
		ready := *p
		ready.frameNotices = 0
		m.plan = &ready
	}
	if m.Kind == KindRoot {
		m.Fields, m.Links, m.Order = nil, nil, nil
		// Service carries the display names. Keep the trusted tokens and
		// Account links for a retry in the Connection's current identity space.
		m.Footer = ""
		m.Owner, m.Assignees, m.ChainsStopped = "", nil, false
	}
	blocks := slices.Clone(p.first)
	for i := 0; ; i++ {
		f, err := p.candidate(m, in, blocks)
		if err != nil {
			return Message{}, ProfileRenderBudget{}, err
		}
		f.compose()
		if f.Budget.Fits || i == len(p.Steps) {
			if !f.Budget.Fits {
				f.finish()
			}
			if !f.Budget.Fits {
				return Message{}, f.Budget, errors.New("protected Message profile exceeds the target budget")
			}
			return f.Message, f.Budget, nil
		}
		if p.Format == MarkupHTML && f.shortenBeforeRemoval(p.Steps[i]) {
			return f.Message, f.Budget, nil
		}
		blocks, err = applyChanges(blocks, p.Steps[i])
		if err != nil {
			return Message{}, ProfileRenderBudget{}, err
		}
	}
}

func (p *profilePlan) candidate(m Message, in ProfileRequest, blocks []ProfileBlock) (*profileFit, error) {
	if len(blocks) == 0 {
		return nil, errProfileState
	}
	in.Blocks = nil
	m.RequiredService = copyService(p.required)
	m.Body, m.Lines, m.Links = nil, nil, nil
	if m.Heading != nil {
		h := *m.Heading
		m.Heading = &h
	}
	v := &ProfilePreview{Message: m}
	f := &profileFit{in: in, ProfilePreview: v, frame: m, replay: p, src: &Source{Number: p.Number, Route: RouteRef{Language: m.Language, Name: p.Route}}}
	if m.Kind == KindReply {
		f.event = blocks[0]
		if f.event.Kind != "thread_event" {
			return nil, errProfileState
		}
		f.thread = &threadInput{page: p.Page}
		f.ThreadEvent = &ThreadPresentation{Kind: f.event.Source, Buttons: f.event.Buttons}
		blocks = blocks[1:]
		if f.event.Source == EventAckTimeout {
			for _, l := range f.event.Links {
				v.Message.Links = append(v.Message.Links, Link{Text: l.Name, URL: l.Href})
			}
			if len(f.event.Links) > 1 {
				blocks = []ProfileBlock{{Kind: "links", ID: "links", Links: f.event.Links[1:]}}
			}
		}
	} else if blocks[0].Header == nil {
		return nil, errProfileState
	}
	for _, b := range blocks {
		if b.Header != nil {
			h := *b.Header
			b.Header = &h
		}
		b.Service = copyService(b.Service)
		s := ProfileSection{ID: b.ID, Block: b, Output: m.ProfileText(b, in.Format)}
		if b.Kind == "links" {
			s.Links = &ProfileLinkBlock{Items: make([]ProfileLinkTarget, len(b.Links))}
		}
		f.Sections = append(f.Sections, s)
		f.in.Blocks = append(f.in.Blocks, messageprofiles.Block{ID: b.ID, Kind: b.Kind})
	}
	return f, nil
}

// The private column codec uses the visible message as a dictionary.
// Store only the changes needed to get back to the widest candidate.
// The ordinary Message JSON (including Bridge layouts) has no such key.
type storedPlan struct {
	profilePlan
	Checksum uint32
	Reset    []blockChange `json:",omitempty"`
	Required *ServiceBlock `json:",omitempty"`
}

type storedMessage struct {
	Message
	Plan *storedPlan `json:"_profile,omitempty"`
}

// Checksum the typed JSON, whose member order does not depend on JSONB.
// Include the shared fields, so losing an occurrence or a private step
// is distinguishable from a legitimately empty reduction.
func (p storedPlan) checksum(m Message) uint32 {
	p.Checksum = 0
	data, _ := json.Marshal(struct {
		Plan     storedPlan
		Blocks   []ProfileBlock
		Required *ServiceBlock
	}{p, m.Blocks, m.RequiredService})
	return crc32.ChecksumIEEE(data)
}

// StoredMessage encodes only for the delivery and Thread JSONB columns.
func (m Message) StoredMessage() []byte {
	s := storedMessage{Message: m}
	if p := m.plan; p != nil {
		s.Plan = &storedPlan{profilePlan: *p, Reset: changes(m.Blocks, p.first)}
		if !reflect.DeepEqual(m.RequiredService, p.required) {
			s.Plan.Required = p.required
		}
		s.Plan.Checksum = s.Plan.checksum(m)
	}
	data, _ := json.Marshal(s)
	return data
}

// ReadStoredMessage accepts the original JSON. A present but damaged
// extension must never fall back to the old path and silently lose data.
func ReadStoredMessage(data []byte) (Message, error) {
	var s struct {
		Message
		Plan json.RawMessage `json:"_profile"`
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return Message{}, err
	}
	if len(s.Plan) == 0 {
		return s.Message, nil
	}
	var saved storedPlan
	if err := json.Unmarshal(s.Plan, &saved); err != nil || saved.Version != 1 || saved.Checksum != saved.checksum(s.Message) {
		return Message{}, errProfileState
	}
	p := &saved.profilePlan
	first, err := applyChanges(slices.Clone(s.Blocks), saved.Reset)
	if err != nil || len(first) == 0 {
		return Message{}, errProfileState
	}
	p.first, p.required = first, s.RequiredService
	if saved.Required != nil {
		p.required = saved.Required
	}
	s.plan = p
	return s.Message, nil
}
