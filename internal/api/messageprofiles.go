// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/buildinfo"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/requestlog"
	"github.com/muster-io/muster/internal/slack"
	"github.com/muster-io/muster/internal/telegram"
	"github.com/muster-io/muster/internal/templates"
)

// MessageProfiles is the Organization's catalogue.
type MessageProfiles interface {
	Ready(context.Context) (bool, error)
	CheckDraft(context.Context, messageprofiles.DraftAccess) error
	ChangeProfile(context.Context, messageprofiles.ImpactRequest) (messageprofiles.Impact, error)
	Create(context.Context, messageprofiles.Requester, messageprofiles.Creation) (messageprofiles.Profile, error)
	Update(context.Context, messageprofiles.Requester, string, *int64, messageprofiles.Input) (messageprofiles.Profile, error)
	List(ctx context.Context, after int64, limit int) (messageprofiles.Page, error)
	Get(ctx context.Context, id string) (messageprofiles.Profile, error)
}

// A successful check is stable for the remainder of the request because
// activation is one-way. Never cache a negative result across requests.
func (s *Server) requireProfiles(ctx context.Context) error {
	if s.messageProfiles == nil {
		return errNotImplemented
	}
	ready, err := s.messageProfiles.Ready(ctx)
	if err != nil {
		return err
	}
	if !ready {
		return errNotImplemented
	}
	return nil
}

const messageProfilesCursor = "message-profiles"

// ListMessageProfiles returns one page and the presentation defaults from the same read.
func (s *Server) ListMessageProfiles(ctx context.Context, req gen.ListMessageProfilesRequestObject) (
	gen.ListMessageProfilesResponseObject, error) {
	if err := s.requireProfiles(ctx); err != nil {
		return nil, err
	}
	var after idKey
	if ok, err := decodeCursor(req.Params.Cursor, messageProfilesCursor, &after); err != nil {
		return nil, err
	} else if ok && after.ID <= 0 {
		return nil, errInvalidCursor
	}
	page, err := s.messageProfiles.List(ctx, after.ID, pageSize(req.Params.Limit))
	if err != nil {
		return nil, err
	}
	out := gen.MessageProfileList{
		Items: make([]gen.MessageProfileSummary, 0, len(page.Items)), DefaultMessageProfileId: page.DefaultID,
		MessageLabelExclusions: page.LabelExclusions,
		MessageStatusStyles:    messageStylesOf(page.Styles),
	}
	for _, p := range page.Items {
		out.Items = append(out.Items, messageProfileSummaryOf(p))
	}
	out.NextCursor.SetNull()
	if page.Next != 0 {
		out.NextCursor.Set(encodeCursor(messageProfilesCursor, idKey{ID: page.Next}))
	}
	return gen.ListMessageProfiles200JSONResponse(out), nil
}

func messageProfileSummaryOf(p messageprofiles.Summary) gen.MessageProfileSummary {
	tag := etag(p.Version)
	v := gen.MessageProfileSummary{Id: p.PublicID, Name: p.Name, CreatedAt: p.CreatedAt, Etag: &tag}
	setNullable(&v.ManagedBy, p.ManagedBy)
	setNullable(&v.SystemKey, p.SystemKey)
	setNullable(&v.OwningTeamId, p.OwningTeamID)
	return v
}

// GetMessageProfile returns the saved document, with the same ETag as the summary.
func (s *Server) GetMessageProfile(ctx context.Context, req gen.GetMessageProfileRequestObject) (
	gen.GetMessageProfileResponseObject, error) {
	if err := s.requireProfiles(ctx); err != nil {
		return nil, err
	}
	p, err := s.messageProfiles.Get(ctx, req.ProfileId)
	if err != nil {
		return nil, err
	}
	out := messageProfileOf(p)
	return gen.GetMessageProfile200JSONResponse{Body: out,
		Headers: gen.GetMessageProfile200ResponseHeaders{ETag: out.Etag}}, nil
}

func messageProfileOf(p messageprofiles.Profile) gen.MessageProfile {
	v := messageProfileSummaryOf(p.Summary)
	out := gen.MessageProfile{
		Id: v.Id, Name: v.Name, SystemKey: v.SystemKey, OwningTeamId: v.OwningTeamId,
		ManagedBy: v.ManagedBy, CreatedAt: v.CreatedAt, Etag: v.Etag,
		FormatVersion: p.FormatVersion, ContentRevision: p.ContentRevision,
	}
	out.Document.Blocks = messageBlocksOf(p.Document.Blocks)
	out.Document.AckTimeoutNotice = p.Document.AckTimeoutNotice
	if p.Document.Thread != nil {
		out.Document.Thread = &p.Document.Thread
	}
	out.Document.ProfileChannels = profileChannelsOf(p.Document.ProfileChannels)
	return out
}

func profileChannelsOf(in map[string]messageprofiles.Override) *gen.ProfileChannels {
	if len(in) == 0 {
		return nil
	}
	channels := gen.ProfileChannels{}
	for ch, o := range in {
		channels[ch] = profileOverrideOf(o)
	}
	return &channels
}

func profileOverrideOf(o messageprofiles.Override) gen.ProfileOverride {
	var edit gen.ProfileOverride
	if len(o.Blocks) > 0 {
		edit.Blocks = new(messageBlocksOf(o.Blocks))
	}
	if len(o.Order) > 0 {
		edit.Order = &o.Order
	}
	if len(o.Thread) > 0 {
		edit.Thread = &o.Thread
	}
	if len(o.ResetThread) > 0 {
		edit.ResetThread = &o.ResetThread
	}
	if len(o.Changes) > 0 {
		changes := make([]gen.MessageBlockChange, 0, len(o.Changes))
		for _, c := range o.Changes {
			v := gen.MessageBlockChange{Id: c.ID}
			if c.After != "" {
				v.After = &c.After
			}
			if c.Before != "" {
				v.Before = &c.Before
			}
			if len(c.Settings) > 0 {
				v.Settings = &c.Settings
			}
			if len(c.Reset) > 0 {
				v.Reset = &c.Reset
			}
			changes = append(changes, v)
		}
		edit.Changes = &changes
	}
	return edit
}

func messageBlocksOf(blocks []messageprofiles.Block) []gen.MessageBlock {
	out := make([]gen.MessageBlock, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, gen.MessageBlock{Id: b.ID, Kind: b.Kind, Settings: b.Settings})
	}
	return out
}

func documentInput(v *gen.MessageProfileDocument) *messageprofiles.Document {
	if v == nil {
		return nil
	}
	return &messageprofiles.Document{Blocks: profileBlocks(v.Blocks), ProfileChannels: profileChannels(v.ProfileChannels),
		Thread: draftValue(v.Thread), AckTimeoutNotice: v.AckTimeoutNotice}
}

func profileRequester(ctx context.Context, read bool) (messageprofiles.Requester, error) {
	id, err := identity(ctx)
	if err != nil {
		return messageprofiles.Requester{}, err
	}
	if !id.Can(auth.Permission(gen.MessageProfilesWrite)) {
		return messageprofiles.Requester{}, forbidden(gen.MessageProfilesWrite)
	}
	if read && !id.Can(auth.Permission(gen.MessageProfilesRead)) {
		return messageprofiles.Requester{}, forbidden(gen.MessageProfilesRead)
	}
	return messageprofiles.Requester{Actor: id.Actor(), Transport: id.Transport, Address: clientAddress(ctx),
		CanReadRules: id.Can(auth.Permission(gen.LinkRulesRead))}, nil
}

// CreateMessageProfile creates a new document or copies an authorized source.
func (s *Server) CreateMessageProfile(ctx context.Context, req gen.CreateMessageProfileRequestObject) (gen.CreateMessageProfileResponseObject, error) {
	if err := s.requireProfiles(ctx); err != nil {
		return nil, err
	}
	b := req.Body
	if b == nil {
		return nil, errBodyMissing
	}
	by, err := profileRequester(ctx, b.SourceId != nil)
	if err != nil {
		return nil, err
	}
	in := messageprofiles.Creation{SourceID: deref(b.SourceId), Input: messageprofiles.Input{Name: &b.Name,
		OwningTeamID: owningTeamOf(b.OwningTeamId), ManagedBy: managedByIn(b.ManagedBy), Document: documentInput(b.Document)}}
	if b.SourceEtag != nil {
		if in.SourceVersion, err = ifMatch(*b.SourceEtag); err != nil || in.SourceVersion == nil {
			return nil, errPreconditionFailed
		}
	}
	p, err := s.messageProfiles.Create(ctx, by, in)
	if err != nil {
		return nil, err
	}
	out := messageProfileOf(p)
	location := BasePath + "/message-profiles/" + p.PublicID
	return gen.CreateMessageProfile201JSONResponse{Body: out, Headers: gen.CreateMessageProfile201ResponseHeaders{ETag: out.Etag, Location: &location}}, nil
}

// UpdateMessageProfile also reads the document, including on metadata-only writes.
func (s *Server) UpdateMessageProfile(ctx context.Context, req gen.UpdateMessageProfileRequestObject) (gen.UpdateMessageProfileResponseObject, error) {
	if err := s.requireProfiles(ctx); err != nil {
		return nil, err
	}
	by, err := profileRequester(ctx, true)
	if err != nil {
		return nil, err
	}
	version, err := ifMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	b := req.Body
	if b == nil {
		return nil, errBodyMissing
	}
	p, err := s.messageProfiles.Update(ctx, by, req.ProfileId, version, messageprofiles.Input{Name: b.Name,
		OwningTeamID: owningTeamOf(b.OwningTeamId), ManagedBy: managedByIn(b.ManagedBy), Document: documentInput(b.Document)})
	if err != nil {
		return nil, err
	}
	out := messageProfileOf(p)
	return gen.UpdateMessageProfile200JSONResponse{Body: out, Headers: gen.UpdateMessageProfile200ResponseHeaders{ETag: out.Etag}}, nil
}

// PreviewMessageProfile checks all resource permissions before looking up a
// referenced object. No read uses the permissions of a token's owner instead.
func (s *Server) PreviewMessageProfile(ctx context.Context, req gen.PreviewMessageProfileRequestObject) (
	gen.PreviewMessageProfileResponseObject, error) {
	draft, err := s.renderDraft(ctx, req.Body, "")
	if err != nil {
		return nil, err
	}
	out, resolved, preview, format := draft.out, draft.resolved, draft.preview, draft.format
	out.Thread, out.ThreadSources = resolved.Thread, profileSources(resolved.ThreadSources)
	for _, block := range resolved.Blocks {
		out.Blocks = append(out.Blocks, gen.MessageBlock{Id: block.ID, Kind: block.Kind, Settings: block.Settings})
		src := resolved.Sources[block.ID]
		out.Sources = append(out.Sources, gen.BlockSource{Id: block.ID, Presence: gen.ProfileLayer(src.Presence),
			Position: gen.ProfileLayer(src.Position), Settings: profileSources(src.Settings)})
	}
	profileResult(&out, preview, format)
	if out.Technical == nil {
		return gen.PreviewMessageProfile200JSONResponse(out), nil
	}
	// The same URL may appear in the body, a structured section, the
	// draft settings and both outgoing requests. Mask the entire response.
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	safe, err := requestlog.Preview(raw)
	if err != nil {
		return nil, err
	}
	raw, err = json.Marshal(safe)
	if err != nil {
		return nil, err
	}
	var response gen.PreviewMessageProfile200JSONResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, err
	}
	return response, nil
}

func profileResult(out *gen.MessageProfilePreview, preview messages.ProfilePreview, format messages.Markup) {
	out.Output, out.Format, out.Sample = preview.Output, gen.MessageProfilePreviewFormat(format), gen.MessageProfilePreviewSample(preview.Sample)
	budget := preview.Budget
	out.Budget = gen.ProfileRenderBudget{Basis: budget.Basis, Limit: budget.Limit, Used: budget.Used, Unit: budget.Unit,
		Minimum: budget.Minimum, Fits: budget.Fits}
	if format == messages.MarkupMrkdwn {
		out.Budget.Blocks = &budget.Blocks
	}
	if format == messages.MarkupCommonMark {
		out.Budget.RequestBytes = &budget.RequestBytes
		if preview.ThreadEvent == nil {
			out.Budget.TitleLength = &budget.TitleLength
		}
	}
	out.Diagnostics = make([]gen.BlockDiagnostic, 0, len(preview.Diagnostics))
	for _, d := range preview.Diagnostics {
		out.Diagnostics = append(out.Diagnostics, gen.BlockDiagnostic{BlockId: d.BlockID, Stage: d.Stage, Reason: d.Reason})
	}
	out.RequiredService = profileServiceBlock(preview.Message.RequiredService)
	if t := preview.ThreadEvent; t != nil {
		var item gen.ProfilePreviewSection
		setProfileContent(&item, messages.ProfileBlock{Buttons: t.Buttons})
		out.ThreadEvent = &gen.ThreadPresentation{Kind: t.Kind, Notice: t.Notice, Degraded: t.Degraded, Buttons: item.Buttons}
		if t.TimelineEntryID != "" {
			out.ThreadEvent.TimelineEntryId = &t.TimelineEntryID
		}
	}
	for _, section := range preview.Sections {
		item := gen.ProfilePreviewSection{Id: section.ID, Status: gen.ProfilePreviewSectionStatus(section.Status), Output: section.Output}
		setProfileContent(&item, section.Block)
		if section.TemplateSlot != "" {
			item.Template = &gen.TemplateBlock{Slot: section.TemplateSlot, Substituted: section.Diagnostic != ""}
		}
		if list := section.Alerts; list != nil {
			item.Alerts = profileAlertList(section.Block, list)
		}
		if set := section.Links; set != nil {
			item.Links = profileLinkBlock(set)
		}
		if section.Diagnostic != "" {
			item.Diagnostic = &section.Diagnostic
		}
		out.Sections = append(out.Sections, item)
	}
}

type renderedDraft struct {
	out      gen.MessageProfilePreview
	resolved messageprofiles.Resolved
	preview  messages.ProfilePreview
	format   messages.Markup
	access   messageprofiles.DraftAccess
}

// draftInputs is also the early permission check before looking up the
// actual messenger target of an editor request.
func draftInputs(id *auth.Identity, b *gen.MessageProfileDraft, send bool) (messageprofiles.DraftAccess, messageprofiles.Draft, error) {
	groupID := b.AlertGroupId
	if b.Source != nil {
		groupID = b.Source.AlertGroupId
	}
	access := messageprofiles.DraftAccess{Actor: id.Actor(), SessionID: id.Session.ID, Channel: string(b.Channel),
		AlertGroup: publicid.Normalize(deref(groupID)), Snapshot: publicid.Normalize(deref(b.StoredSnapshotId)), Rules: map[string]int64{}}
	realSample := groupID != nil || b.StoredSnapshotId != nil
	supplied := messageprofiles.Draft{Thread: draftValue(b.Thread), Route: profileOverride(draftValue(b.RouteOverride)),
		ProfileChannels: profileChannels(b.ProfileChannels), RouteChannels: profileChannels(b.RouteChannels)}
	if b.Document != nil {
		supplied.Document = *documentInput(b.Document)
	}
	for _, check := range []struct {
		needed     bool
		permission gen.Permission
	}{
		{true, gen.TemplatesPreview},
		{send, gen.DestinationsTest},
		{b.ProfileId != nil, gen.MessageProfilesRead},
		{b.RouteId != nil, gen.RoutesRead},
		{send || b.DestinationId != nil || (b.TimelineEntryId != nil && string(draftValue(b.Event)) == messages.EventPaged), gen.DestinationsRead},
		{realSample, gen.AlertGroupsRead},
		{realSample, gen.AlertsRead},
		{b.StoredSnapshotId != nil, gen.StoredSnapshotsRead},
		{len(supplied.RuleIDs()) > 0, gen.LinkRulesRead},
	} {
		if !check.needed {
			continue
		}
		access.Required = append(access.Required, string(check.permission))
		if !id.Can(auth.Permission(check.permission)) {
			return access, supplied, forbidden(check.permission)
		}
	}
	return access, supplied, nil
}

// renderDraft shares the reference checks, samples, layer resolution and
// renderer. Only a test binds the preview to a specific posting address.
func (s *Server) renderDraft(ctx context.Context, b *gen.MessageProfileDraft, sendTo string) (*renderedDraft, error) {
	return s.renderProfileDraft(ctx, b, sendTo, "", nil)
}

func (s *Server) renderProfileDraft(ctx context.Context, b *gen.MessageProfileDraft, sendTo, editorSlot string, info json.RawMessage) (*renderedDraft, error) {
	if err := s.requireProfiles(ctx); err != nil {
		return nil, err
	}
	if b == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	id, err := identity(ctx)
	if err != nil {
		return nil, err
	}
	send, editor := sendTo != "", editorSlot != ""
	simulation, err := previewSimulation(b)
	if err != nil {
		return nil, err
	}
	access, supplied, err := draftInputs(id, b, send)
	if err != nil {
		return nil, err
	}
	groupID := b.AlertGroupId
	if b.Source != nil {
		groupID = b.Source.AlertGroupId
	}
	if send {
		if b.Event != nil || b.TimelineEntryId != nil || b.Republication != nil {
			return nil, fieldProblem(http.StatusUnprocessableEntity, "", fieldInvalidFormat, "Only a Root message can be tested.")
		}
		if b.DestinationId != nil && publicid.Normalize(*b.DestinationId) != publicid.Normalize(sendTo) {
			return nil, fieldProblem(http.StatusUnprocessableEntity, "/destination_id", fieldInvalidFormat, "Select the Destination in the request path.")
		}
		if b.Channel != "mattermost" && b.Channel != "telegram" && b.Channel != "slack" && b.Channel != "bridge" {
			return nil, errNoTester
		}
	}
	if b.AlertGroupId != nil && b.StoredSnapshotId != nil {
		return nil, fieldProblem(http.StatusUnprocessableEntity, "/stored_snapshot_id", fieldInvalidFormat, "Choose a single sample.")
	}
	event := string(draftValue(b.Event))
	if draftValue(b.Republication) {
		if b.Event != nil || b.TimelineEntryId != nil {
			return nil, fieldProblem(http.StatusUnprocessableEntity, "/republication", fieldInvalidFormat, "Choose a pointer or a lifecycle event.")
		}
		event = messages.Republication
	}
	var entry string
	if b.TimelineEntryId != nil {
		entry, err = publicid.Parse(publicid.TimelineEntry, *b.TimelineEntryId)
		if b.AlertGroupId == nil || b.Event == nil || !messages.ThreadSupported(event) || err != nil {
			return nil, fieldProblem(http.StatusUnprocessableEntity, "/timeline_entry_id", fieldInvalidFormat, "Select an Alert Group and its Timeline entry.")
		}
	}
	var out gen.MessageProfilePreview
	draft, err := s.profileDraft(ctx, b, supplied, &out, &access)
	if err != nil {
		return nil, err
	}
	resolved, err := messageprofiles.Resolve(draft, string(b.Channel))
	if err != nil {
		return nil, err
	}
	rules := draft.RuleIDs()
	if len(rules) > 0 && !id.Can(auth.Permission(gen.LinkRulesRead)) {
		return nil, forbidden(gen.LinkRulesRead)
	}
	if len(rules) > 0 && !slices.Contains(access.Required, string(gen.LinkRulesRead)) {
		access.Required = append(access.Required, string(gen.LinkRulesRead))
	}
	for _, rule := range rules {
		current, err := s.links.GetRule(ctx, rule)
		if err != nil {
			return nil, err
		}
		access.Rules[rule] = current.Version
	}
	destination := deref(b.DestinationId)
	if send {
		destination = sendTo
	}
	if b.DestinationEtag != nil && destination == "" {
		return nil, fieldProblem(http.StatusUnprocessableEntity, "/destination_id", fieldRequired, "Select a Destination.")
	}
	// Read the Organization version before any inherited buttons. They
	// must agree with the styles and exclusions in the render snapshot.
	var target previewTarget
	if send || simulation != nil {
		organization, err := s.organization.Get(ctx)
		if err != nil {
			return nil, err
		}
		access.OrganizationVersion = organization.Version
		target.buttons = organization.Buttons
	}
	if destination != "" || simulation == nil {
		target, err = s.previewTarget(ctx, destination, !editor && b.Channel == "bridge")
		if err != nil {
			return nil, err
		}
	}
	if editor {
		target.info = info
		if simulation != nil && editorSlot == "root" {
			// Editing the root never addresses the selected simulated reply.
			simulation.Event = ""
		}
	}
	// The channel can change without a Route edit. Bind the browser's choice
	// to the same version that DraftAccess checks again before dispatch.
	if b.DestinationEtag != nil && *b.DestinationEtag != etag(target.destination.Version) {
		return nil, errPreconditionFailed
	}
	if simulation != nil && destination != "" && target.destination.Type != string(b.Channel) {
		return nil, fieldProblem(http.StatusUnprocessableEntity, "/destination_id", fieldInvalidFormat, "Select a Destination of this messenger.")
	}
	format := map[gen.MessageProfileDraftChannel]messages.Markup{
		"telegram": messages.MarkupHTML, "mattermost": messages.MarkupMarkdown,
		"slack": messages.MarkupMrkdwn, "bridge": messages.MarkupCommonMark,
	}[b.Channel]
	input := messages.ProfileRequest{
		BridgeLimit: bridge.PreviewBodyLimit(target.info), Simulation: simulation,
		PreviewRequest: messages.PreviewRequest{RouteID: deref(b.RouteId), AlertGroupID: deref(groupID),
			SnapshotID: deref(b.StoredSnapshotId), Language: string(draftValue(b.Language)), Format: format, Buttons: &target.buttons},
		Blocks: resolved.Blocks, Event: event, TimelineEntryID: entry, DestinationID: publicid.Normalize(destination), Test: send && !editor, Thread: resolved.Thread, AckTimeoutNotice: draft.Document.AckTimeoutNotice, Draft: &draft,
	}
	d := target.destination
	originalInfo := target.info
	if send {
		access.Chat, access.Discussion = d.ProfileAddress()
		if d.Type != access.Channel || d.Connection == nil || access.Chat == "" {
			return nil, fieldProblem(http.StatusUnprocessableEntity, "/channel", fieldInvalidFormat, "Select a matching messenger Destination.")
		}
		if access.Route != "" && !slices.ContainsFunc(d.Routes, func(r destinations.RouteRef) bool { return r.PublicID == access.Route }) {
			return nil, fieldProblem(http.StatusUnprocessableEntity, "/route_id", fieldUnknownID, "No such Route of this Destination.")
		}
		connection, err := s.connections.Get(ctx, *d.Connection)
		if err != nil {
			return nil, err
		}
		access.ConnectionID, access.ConnectionVersion = connection.ID, connection.Version
		access.DestinationID, access.DestinationVersion = d.ID, d.Version
	}
	switch {
	case simulation != nil && !editor:
		switch b.Channel {
		case gen.MessageProfileDraftChannelMattermost:
			input.NativePayload = mattermost.SimulationPayload(buildinfo.Version, s.publicURL, deref(d.MattermostChannelID))
		case gen.MessageProfileDraftChannelTelegram:
			input.NativePayload = telegram.SimulationPayload(deref(d.TelegramChannelChatID), deref(d.TelegramDiscussionGroupID))
		case gen.MessageProfileDraftChannelBridge:
			if input.BridgeLimit < 500 {
				target.info, input.BridgeLimit = nil, 0
			}
			input.NativePayload = bridge.SimulationPayload(target.info, deref(d.BridgeChannelID))
		case gen.MessageProfileDraftChannelSlack:
			input.NativePayload = slack.SimulationPayload(buildinfo.Version, deref(d.SlackChannelID))
		}
	case b.Channel == "mattermost" && event == "":
		input.NativePayload = mattermost.ProfilePayload(buildinfo.Version, s.publicURL, deref(d.MattermostChannelID), send)
	case b.Channel == "telegram":
		input.NativePayload = telegram.ProfilePayload(deref(d.TelegramChannelChatID), send)
	case b.Channel == "bridge" && d.BridgeChannelID != nil:
		input.NativePayload = bridge.ProfilePayload(target.info, *d.BridgeChannelID, send)
	case b.Channel == "slack":
		input.NativePayload = slack.ProfilePayload(buildinfo.Version, deref(d.SlackChannelID), send)
	}
	if editor && input.NativePayload != nil {
		measure := input.NativePayload
		input.NativePayload = func(p messages.ProfilePreview) messages.ProfilePayload {
			p.Message = delivery.EditorMessage(p.Message)
			return measure(p)
		}
	}
	preview, err := s.templates.PreviewProfile(ctx, input)
	if simulation != nil && errors.Is(err, messages.ErrDetailsRemoved) {
		return nil, fieldProblem(http.StatusUnprocessableEntity, "/source/alert_group_id", fieldUnknownID, "The Alert Group details are past retention.")
	}
	if errors.Is(err, messages.ErrThreadDestination) {
		return nil, fieldProblem(http.StatusUnprocessableEntity, "/destination_id", fieldInvalidFormat, "Select one Destination for this Page.")
	}
	if errors.Is(err, templates.ErrNotWebhook) {
		return nil, fieldProblem(http.StatusUnprocessableEntity, "/stored_snapshot_id", fieldInvalidFormat,
			"The Stored Snapshot is not an Alertmanager webhook.")
	}
	if err != nil {
		return nil, previewError(err)
	}
	// The Route's settings are read again by the renderer. Never tag a mixed result.
	if b.RouteId != nil {
		rt, err := s.routes.Get(ctx, *b.RouteId)
		if err != nil {
			return nil, err
		}
		if etag(rt.Version) != *out.RouteEtag {
			return nil, errPreconditionFailed
		}
	}

	if simulation != nil && !editor {
		if b.ProfileId != nil {
			current, err := s.messageProfiles.Get(ctx, *b.ProfileId)
			if err != nil {
				return nil, err
			}
			if current.Version != access.ProfileVersion {
				return nil, errPreconditionFailed
			}
		}
		if destination != "" {
			current, err := s.previewTarget(ctx, destination, b.Channel == "bridge")
			if err != nil {
				return nil, err
			}
			if current.destination.Version != d.Version || !bytes.Equal(current.info, originalInfo) {
				return nil, errPreconditionFailed
			}
		}
		current, err := s.organization.Get(ctx)
		if err != nil {
			return nil, err
		}
		if current.Version != access.OrganizationVersion {
			return nil, errPreconditionFailed
		}
		if err := simulationResults(&out, &preview, input, target.info); err != nil {
			return nil, err
		}
	} else if (b.Channel == "telegram" || b.Channel == "slack" || b.Channel == "bridge") && !send && input.NativePayload != nil {
		if b.Channel == "bridge" {
			bridge.ProfilePreviewButtons(target.info, &preview)
		}
		preview.Output = input.NativePayload(preview).Body
		// A Bridge carries the linked title outside the CommonMark body.
		if b.Channel == "bridge" && len(preview.Message.Blocks) != 0 && preview.Message.Blocks[0].Header != nil {
			title := preview.Message.ProfileText(preview.Message.Blocks[0], format)
			if preview.Output != "" {
				title += "\n\n" + preview.Output
			}
			preview.Output = title
		}
	}
	return &renderedDraft{out, resolved, preview, format, access}, nil
}

func profileLinkBlock(set *messages.ProfileLinkBlock) *gen.ProfileLinkBlock {
	out := &gen.ProfileLinkBlock{Placement: gen.ProfileLinkBlockPlacement(set.Placement), Items: make([]gen.ProfileLink, 0, len(set.Items))}
	for _, v := range set.Items {
		item := gen.ProfileLink{Kind: gen.ProfileLinkKind(v.Kind), Href: v.Href, Name: v.Name, Inline: v.Inline,
			BlockId: v.BlockID, RowIndex: v.RowIndex, LabelIndex: v.LabelIndex, ValueIndex: v.ValueIndex}
		if v.RuleID != "" {
			item.LinkRuleId = &v.RuleID
		}
		out.Items = append(out.Items, item)
	}
	return out
}

func profileAlertList(b messages.ProfileBlock, list *messages.AlertListBlock) *gen.AlertListBlock {
	out := &gen.AlertListBlock{Format: b.Format, ResolvedStyle: b.ResolvedStyle, ResolvedEmoji: list.ResolvedEmoji,
		MoreFiring: list.MoreFiring, MoreResolved: list.MoreResolved, Rows: make([]gen.AlertDisplayRow, 0, len(list.Rows))}
	if list.MoreURL != "" {
		out.MoreUrl = &list.MoreURL
	}
	for _, row := range list.Rows {
		out.Rows = append(out.Rows, gen.AlertDisplayRow{RowIndex: row.RowIndex, Output: row.Output})
	}
	return out
}

func profileServiceBlock(b *messages.ServiceBlock) *gen.ServiceBlock {
	if b == nil {
		return nil
	}
	out := &gen.ServiceBlock{Items: make([]gen.ProfileNotice, 0, len(b.Items))}
	for _, v := range b.Items {
		out.Items = append(out.Items, gen.ProfileNotice(v))
	}
	return out
}

// The internal membership ID never leaves the renderer. Examples and Stored
// Snapshots have no membership and do not acquire an invented episode.
func setProfileContent(item *gen.ProfilePreviewSection, b messages.ProfileBlock) {
	if h := b.Header; h != nil {
		item.Heading = &gen.HeaderBlock{Text: h.Text, Url: h.URL, ShowNumber: h.ShowNumber, ShowTitle: h.ShowTitle,
			Status: h.Status, StatusWord: h.StatusWord, Emoji: h.Emoji, Color: h.Color}
	}
	if info := b.Information; info != nil {
		item.Information = &gen.InformationBlock{Caption: info.Caption, Fields: make([]gen.ProfileInformationField, 0, len(info.Fields))}
		for _, f := range info.Fields {
			item.Information.Fields = append(item.Information.Fields, gen.ProfileInformationField{Field: f.Field, Caption: f.Caption, Icon: f.Icon, Value: f.Value})
		}
	}
	item.Service = profileServiceBlock(b.Service)
	if set := b.Buttons; set != nil {
		item.Buttons = &gen.ButtonBlock{Items: make([]gen.ProfileButton, 0, len(set.Items))}
		for _, button := range set.Items {
			item.Buttons.Items = append(item.Buttons.Items, gen.ProfileButton{Command: button.Command, Argument: button.Argument, Label: button.Label})
		}
	}
	switch b.Kind {
	case "summary", "description":
		if text := b.BodyText; text != nil {
			item.Text = &gen.TextBlock{Source: text.Source, Bold: text.Bold, Values: text.Values}
		}
	case "labels":
		item.Labels = &gen.ProfileLabelBlock{Source: b.Source, Items: profileValues(b.Items)}
	case "annotations":
		item.Annotations = &gen.ProfileAnnotationBlock{Items: profileValues(b.Items)}
	case "alerts":
		item.FiringCount, item.ResolvedCount = &b.Firing, &b.Resolved
	default:
		return
	}
	if b.Kind != "alerts" && len(b.Rows) == 0 {
		return
	}
	rows := make([]gen.ProfileAlertRow, 0, len(b.Rows))
	for _, row := range b.Rows {
		v := gen.ProfileAlertRow{Fingerprint: row.Fingerprint, Resolved: row.Resolved}
		if row.IntegrationID != "" {
			v.IntegrationId, v.Episode = &row.IntegrationID, &row.Episode
		}
		if len(row.Labels) > 0 {
			v.Labels = new(profileValues(row.Labels))
		}
		if len(row.Annotations) > 0 {
			v.Annotations = new(profileValues(row.Annotations))
		}
		rows = append(rows, v)
	}
	item.Rows = &rows
}

func profileValues(in []messages.ProfileValue) []gen.ProfileDisplayValue {
	out := make([]gen.ProfileDisplayValue, 0, len(in))
	for _, v := range in {
		item := gen.ProfileDisplayValue{Key: v.Key, Values: append([]string{}, v.Values...)}
		if v.Alias != "" {
			item.Alias = &v.Alias
		}
		if v.Count > 0 {
			item.Count = &v.Count
		}
		if v.Remaining > 0 {
			item.Remaining = &v.Remaining
		}
		out = append(out, item)
	}
	return out
}

// profileDraft reads only explicit parents. Their validators remain independent
// of each other and of the draft.
func (s *Server) profileDraft(ctx context.Context, b *gen.MessageProfileDraft, d messageprofiles.Draft, out *gen.MessageProfilePreview, access *messageprofiles.DraftAccess) (messageprofiles.Draft, error) {
	switch {
	case b.ProfileId == nil && b.ProfileEtag != nil:
		return d, fieldProblem(http.StatusUnprocessableEntity, "/profile_id", fieldRequired, "Name the parent Message profile.")
	case b.ProfileId == nil && b.Document == nil:
		return d, fieldProblem(http.StatusUnprocessableEntity, "/document", fieldRequired, "Supply a document or a Message profile ID.")
	case b.ProfileId != nil && b.Document != nil && b.ProfileEtag == nil:
		return d, fieldProblem(http.StatusUnprocessableEntity, "/profile_etag", fieldRequired, "Supply the parent Message profile ETag.")
	case b.RouteId == nil && b.RouteEtag != nil:
		return d, fieldProblem(http.StatusUnprocessableEntity, "/route_id", fieldRequired, "Name the Route.")
	}
	if b.ProfileId != nil {
		p, err := s.messageProfiles.Get(ctx, *b.ProfileId)
		if err != nil {
			return d, err
		}
		tag := etag(p.Version)
		if b.ProfileEtag != nil && *b.ProfileEtag != tag {
			return d, errPreconditionFailed
		}
		access.Profile, access.ProfileVersion = p.PublicID, p.Version
		out.ProfileEtag = &tag
		if b.Document == nil {
			d.Document = p.Document
		}
	}
	if b.RouteId != nil {
		rt, err := s.routes.Get(ctx, *b.RouteId)
		if err != nil {
			return d, err
		}
		tag := etag(rt.Version)
		if b.RouteEtag != nil && *b.RouteEtag != tag {
			return d, errPreconditionFailed
		}
		access.Route, access.RouteVersion = rt.PublicID, rt.Version
		out.RouteEtag = &tag
	}
	return d, nil
}

func draftValue[T any](p *T) T {
	if p != nil {
		return *p
	}
	var zero T
	return zero
}

func profileChannels(in *gen.ProfileChannels) map[string]messageprofiles.Override {
	if in == nil {
		return nil // Inherit the saved profile channels.
	}
	out := make(map[string]messageprofiles.Override)
	for k, v := range *in {
		out[k] = profileOverride(v)
	}
	return out
}

func profileBlocks(blocks []gen.MessageBlock) []messageprofiles.Block {
	out := make([]messageprofiles.Block, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, messageprofiles.Block{ID: b.Id, Kind: b.Kind, Settings: b.Settings})
	}
	return out
}

func profileOverride(v gen.ProfileOverride) messageprofiles.Override {
	out := messageprofiles.Override{Order: draftValue(v.Order), Blocks: profileBlocks(draftValue(v.Blocks)),
		Thread: draftValue(v.Thread), ResetThread: draftValue(v.ResetThread)}
	for _, c := range draftValue(v.Changes) {
		out.Changes = append(out.Changes, messageprofiles.Change{ID: c.Id, Settings: draftValue(c.Settings),
			Reset: draftValue(c.Reset), After: deref(c.After), Before: deref(c.Before)})
	}
	return out
}

func profileSources(in map[string]messageprofiles.Layer) gen.ProfileSources {
	result := make(gen.ProfileSources, len(in))
	for k, v := range in {
		result[k] = gen.ProfileLayer(v)
	}
	return result
}

// AnalyzeMessageProfileChange lists the actual choices before any write.
func (s *Server) AnalyzeMessageProfileChange(ctx context.Context, req gen.AnalyzeMessageProfileChangeRequestObject) (gen.AnalyzeMessageProfileChangeResponseObject, error) {
	if err := s.requireProfiles(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, errBodyMissing
	}
	v, err := optionalVersion(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	out, err := s.profileChange(ctx, *req.Body, messageprofiles.ImpactRequest{Version: v})
	if err != nil {
		return nil, err
	}
	return gen.AnalyzeMessageProfileChange200JSONResponse(out), nil
}

// ApplyMessageProfileChange recomputes the analysis inside the write transaction.
func (s *Server) ApplyMessageProfileChange(ctx context.Context, req gen.ApplyMessageProfileChangeRequestObject) (gen.ApplyMessageProfileChangeResponseObject, error) {
	if err := s.requireProfiles(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, errBodyMissing
	}
	v, err := ifMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	out, err := s.profileChange(ctx, req.Body.Change, messageprofiles.ImpactRequest{Version: v, Apply: true, Confirmation: deref(req.Body.Confirmation)})
	if err != nil {
		return nil, err
	}
	return gen.ApplyMessageProfileChange200JSONResponse(out), nil
}

func (s *Server) profileChange(ctx context.Context, b gen.ProfileChange, in messageprofiles.ImpactRequest) (gen.ProfileImpact, error) {
	var out gen.ProfileImpact
	id, err := identity(ctx)
	if err != nil {
		return out, err
	}
	p := messageprofiles.Proposal{Action: string(b.Action), ProfileID: owningTeamOf(b.ProfileId), Owner: owningTeamOf(b.OwningTeamId),
		RouteID: deref(b.RouteId), DefaultProfileID: deref(b.DefaultProfileId), BlockID: deref(b.BlockId),
		ManagedBy: managedByIn(b.ManagedBy), ResetRouteIDs: draftValue(b.ResetRouteIds)}
	if b.Replacements != nil {
		p.Replacements = make([]messageprofiles.Replacement, len(*b.Replacements))
		for i, r := range *b.Replacements {
			p.Replacements[i] = messageprofiles.Replacement{RouteID: r.RouteId, ProfileID: deref(owningTeamOf(r.ProfileId))}
		}
	}
	required := []string{string(gen.MessageProfilesRead), p.InitiatingRight()}
	if p.RouteID != "" || len(p.Replacements)+len(p.ResetRouteIDs) > 0 {
		required = append(required, string(gen.RoutesRead))
	}
	for _, right := range required {
		if !id.Can(auth.Permission(right)) {
			return out, forbidden(right)
		}
	}
	in.Proposal = p
	in.Requester = messageprofiles.Requester{Actor: id.Actor(), Transport: id.Transport, Address: clientAddress(ctx)}
	in.SessionID = id.Session.ID
	for _, right := range id.Permissions {
		in.Permissions = append(in.Permissions, string(right))
	}
	result, err := s.messageProfiles.ChangeProfile(ctx, in)
	if err != nil {
		return out, err
	}
	// The same JSON that is bound into the confirmation carries the optional
	// old layout, explicit null selections and sparse profile layers.
	raw, err := json.Marshal(result)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(raw, &out)
	return out, err
}

// ProfileUpgrade is available to operators even while the catalogue is private.
type ProfileUpgrade interface {
	UpgradeStatus(context.Context, time.Time) (messageprofiles.UpgradeStatus, error)
}

// GetMessageProfileUpgradeStatus returns the scoped counts from one read.
// The operation's system-status:read permission is checked by the dispatcher.
func (s *Server) GetMessageProfileUpgradeStatus(ctx context.Context, _ gen.GetMessageProfileUpgradeStatusRequestObject) (gen.GetMessageProfileUpgradeStatusResponseObject, error) {
	if s.profileUpgrade == nil {
		return nil, errNotImplemented
	}
	status, err := s.profileUpgrade.UpgradeStatus(ctx, s.real.Now())
	if err != nil {
		return nil, err
	}
	return gen.GetMessageProfileUpgradeStatus200JSONResponse{
		Phase:       gen.MessageProfileUpgradeStatusPhase(status.Phase),
		AlertGroups: status.Total, MissingPresentations: status.Missing, DirtySources: status.DirtySources,
		LegacyReplicas: status.LegacyReplicas, Draining: status.Draining, LegacyLeases: status.LegacyLeases,
	}, nil
}

// previewSimulation leaves the legacy default, sample and event selection untouched.
func previewSimulation(b *gen.MessageProfileDraft) (*messages.Simulation, error) {
	if b.Source == nil {
		if b.Simulation != nil {
			return nil, fieldProblem(http.StatusUnprocessableEntity, "/simulation", fieldInvalidFormat, "Choose a source before simulating.")
		}
		return nil, nil
	}
	// The schema sees the last repeated JSON member. encoding/json can
	// merge several source objects, so enforce one choice after decoding.
	choices := 0
	for _, set := range []bool{b.Source.Example != nil, b.Source.AlertGroupId != nil, b.Source.Alertmanager != nil} {
		if set {
			choices++
		}
	}
	if choices != 1 {
		return nil, fieldProblem(http.StatusBadRequest, "/source", fieldInvalidFormat, "Choose exactly one preview source.")
	}
	for _, selector := range []struct {
		path string
		set  bool
	}{
		{"/alert_group_id", b.AlertGroupId != nil},
		{"/stored_snapshot_id", b.StoredSnapshotId != nil},
		{"/event", b.Event != nil},
		{"/timeline_entry_id", b.TimelineEntryId != nil},
		{"/republication", b.Republication != nil},
	} {
		if selector.set {
			return nil, fieldProblem(http.StatusUnprocessableEntity, selector.path, fieldInvalidFormat, "Use only source and simulation to select the sample and event.")
		}
	}
	v := draftValue(b.Simulation)
	if v.ResolvedCount != nil && v.ResolvedIndices != nil {
		return nil, fieldProblem(http.StatusUnprocessableEntity, "/simulation/resolved_indices", fieldInvalidFormat, "Choose resolved_count or resolved_indices.")
	}
	in := &messages.Simulation{Example: string(draftValue(b.Source.Example)), Event: string(draftValue(v.Event)),
		StartedAt: v.StartedAt, ResolvedAt: v.ResolvedAt, Status: string(draftValue(v.Status)), AlertCount: v.AlertCount,
		ResolvedCount: v.ResolvedCount, ResolvedIndices: draftValue(v.ResolvedIndices)}
	if w := b.Source.Alertmanager; w != nil {
		data, err := previewWebhook(w)
		if err != nil {
			return nil, err
		}
		in.Webhook = data
	}
	return in, nil
}

// endsAt is a string in the shared webhook schema. time.Parse alone also
// accepts single-digit hours, comma fractions and out-of-range offsets.
var previewEndTime = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-](?:[01]\d|2[0-3]):[0-5]\d)$`)

// Use the generated webhook types and the shared template data. Ingestion,
// routing and Stored Snapshots are deliberately absent from this path.
func previewWebhook(w *gen.AlertmanagerWebhook) (*templates.Data, error) {
	const root = "/source/alertmanager"
	invalid := func(path, detail string) error {
		return fieldProblem(http.StatusUnprocessableEntity, root+path, fieldInvalidFormat, detail)
	}
	if strings.TrimSpace(w.GroupKey) == "" {
		return nil, invalid("/groupKey", "Supply a group key.")
	}
	if len(w.Alerts) == 0 {
		return nil, invalid("/alerts", "Supply at least one Alert.")
	}
	names := func(path string, values gen.Labels) error {
		for name := range values {
			if strings.TrimSpace(name) == "" {
				return invalid(path+"/"+name, "Supply a nonblank name.")
			}
		}
		return nil
	}
	for _, field := range []struct {
		path string
		data *gen.Labels
	}{
		{"/groupLabels", w.GroupLabels}, {"/commonLabels", w.CommonLabels}, {"/commonAnnotations", w.CommonAnnotations},
	} {
		if err := names(field.path, draftValue(field.data)); err != nil {
			return nil, err
		}
	}
	data := &templates.Data{Status: string(w.Status), Receiver: deref(w.Receiver), ExternalURL: deref(w.ExternalURL),
		GroupLabels: templates.KV(draftValue(w.GroupLabels)), CommonLabels: templates.KV(draftValue(w.CommonLabels)),
		CommonAnnotations: templates.KV(draftValue(w.CommonAnnotations))}
	for i, a := range w.Alerts {
		path := fmt.Sprintf("/alerts/%d/", i)
		if len(a.Labels) == 0 {
			return nil, invalid(path+"labels", "Supply at least one label.")
		}
		if err := names(path+"labels", a.Labels); err != nil {
			return nil, err
		}
		if err := names(path+"annotations", draftValue(a.Annotations)); err != nil {
			return nil, err
		}
		if a.StartsAt.IsZero() {
			return nil, invalid(path+"startsAt", "Supply the Alert start time.")
		}
		var end time.Time
		if a.EndsAt != nil {
			var err error
			end, err = time.Parse(time.RFC3339, *a.EndsAt)
			if err != nil || !previewEndTime.MatchString(*a.EndsAt) ||
				end.Before(a.StartsAt) && (a.Status != "firing" || !end.IsZero()) {
				return nil, invalid(path+"endsAt", "Supply an RFC 3339 timestamp at or after startsAt, or a zero end for a firing Alert.")
			}
		}
		data.Alerts = append(data.Alerts, templates.Alert{Status: string(a.Status), Labels: templates.KV(a.Labels),
			Annotations: templates.KV(draftValue(a.Annotations)), StartsAt: a.StartsAt.UTC(), EndsAt: end.UTC(),
			GeneratorURL: deref(a.GeneratorURL), Fingerprint: deref(a.Fingerprint)})
	}
	return data, nil
}

func simulationResults(out *gen.MessageProfilePreview, root *messages.ProfilePreview, in messages.ProfileRequest, info json.RawMessage) error {
	state := root.State
	if state == nil || in.NativePayload == nil {
		return errors.New("missing message preview state or adapter")
	}
	out.State = &gen.MessagePreviewState{Language: gen.Language(state.Language), Status: gen.AlertGroupStatus(state.Status),
		FiringCount: state.Firing, ResolvedCount: state.Resolved, StartedAt: state.StartedAt, ResolvedAt: state.ResolvedAt}
	if state.Example != "" {
		out.State.Example = new(gen.MessagePreviewExample(state.Example))
	}
	if state.AlertGroupID != "" {
		out.State.AlertGroupId = &state.AlertGroupID
	}
	technical, err := simulationPayload(root, in, info)
	if err != nil {
		return err
	}
	out.Technical = &technical
	if reply := root.Reply; reply != nil {
		technical, err := simulationPayload(reply, in, info)
		if err != nil {
			return err
		}
		var result gen.MessageProfilePreview
		profileResult(&result, *reply, in.Format)
		out.Reply = &gen.MessagePreviewReply{Output: result.Output, Sections: result.Sections, Diagnostics: result.Diagnostics,
			Budget: result.Budget, ThreadEvent: *result.ThreadEvent, Technical: technical}
	}
	return nil
}

// Measure before masking. For Mattermost the attachment title is outside
// the body. Keep the composed preview, including that title.
func simulationPayload(result *messages.ProfilePreview, in messages.ProfileRequest, info json.RawMessage) (gen.MessagePreviewTechnical, error) {
	var technical gen.MessagePreviewTechnical
	payload := in.NativePayload(*result)
	if err := json.Unmarshal(payload.Request, &technical.Payload); err != nil {
		return technical, errors.New("invalid message preview payload")
	}
	if in.Format != messages.MarkupMarkdown || result.ThreadEvent != nil {
		result.Output = payload.Body
	}
	if in.Format == messages.MarkupCommonMark {
		bridge.ProfilePreviewButtons(info, result)
		assumed, reason := bridge.PreviewLayout(info, technical.Payload)
		technical.AssumedLimits = assumed
		if reason != "" {
			technical.LayoutUnavailableReason = new(gen.MessagePreviewTechnicalLayoutUnavailableReason(reason))
		}
		if result.ThreadEvent == nil {
			title := result.Message.ProfileText(result.Message.Blocks[0], in.Format)
			if result.Output != "" {
				title += "\n\n" + result.Output
			}
			result.Output = title
		}
	}
	return technical, nil
}

// A syntactically valid date-time may name a day that does not exist.
// After a strict decoding error only, revisit the bounded body retained
// by the OpenAPI validator. Use the same time decoder as the generated
// request and report the field without echoing the supplied value.
func previewTimeError(r *http.Request, operation string) string {
	switch operation {
	case "previewMessageProfile", "createMessageTestSession", "createMessageTestOperation":
	default:
		return ""
	}
	if r.GetBody == nil {
		return ""
	}
	body, err := r.GetBody()
	if err != nil {
		return ""
	}
	defer func() { _ = body.Close() }()
	type draftTimes struct {
		Source struct {
			Alertmanager struct {
				Alerts []struct {
					StartsAt json.RawMessage `json:"startsAt"`
				} `json:"alerts"`
			} `json:"alertmanager"`
		} `json:"source"`
		Simulation struct {
			StartedAt  json.RawMessage `json:"started_at"`
			ResolvedAt json.RawMessage `json:"resolved_at"`
		} `json:"simulation"`
	}
	var fields draftTimes
	prefix := ""
	var target any = &fields
	if operation != "previewMessageProfile" {
		target = &struct {
			Draft *draftTimes `json:"draft"`
		}{Draft: &fields}
		prefix = "/draft"
	}
	if json.NewDecoder(body).Decode(target) != nil {
		return ""
	}
	invalid := func(raw json.RawMessage) bool {
		return len(raw) != 0 && json.Unmarshal(raw, new(time.Time)) != nil
	}
	for i, a := range fields.Source.Alertmanager.Alerts {
		if invalid(a.StartsAt) {
			return prefix + fmt.Sprintf("/source/alertmanager/alerts/%d/startsAt", i)
		}
	}
	if invalid(fields.Simulation.StartedAt) {
		return prefix + "/simulation/started_at"
	}
	if invalid(fields.Simulation.ResolvedAt) {
		return prefix + "/simulation/resolved_at"
	}
	return ""
}
