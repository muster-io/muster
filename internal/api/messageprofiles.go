// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/templates"
)

// MessageProfiles is the Organization's catalogue. A nil service keeps these
// operations unavailable outside development mode until the transition.
type MessageProfiles interface {
	List(ctx context.Context, after int64, limit int) (messageprofiles.Page, error)
	Get(ctx context.Context, id string) (messageprofiles.Profile, error)
}

const messageProfilesCursor = "message-profiles"

// ListMessageProfiles returns one page and the presentation defaults from the same read.
func (s *Server) ListMessageProfiles(ctx context.Context, req gen.ListMessageProfilesRequestObject) (
	gen.ListMessageProfilesResponseObject, error) {
	if s.messageProfiles == nil {
		return nil, errNotImplemented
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
	styles := page.Styles
	out := gen.MessageProfileList{
		Items: make([]gen.MessageProfileSummary, 0, len(page.Items)), DefaultMessageProfileId: page.DefaultID,
		MessageLabelExclusions: page.LabelExclusions,
		MessageStatusStyles: gen.MessageStatusStyles{
			Firing:       gen.StatusStyle{Emoji: styles.Firing.Emoji, Color: styles.Firing.Color},
			Acknowledged: gen.StatusStyle{Emoji: styles.Acknowledged.Emoji, Color: styles.Acknowledged.Color},
			Snoozed:      gen.StatusStyle{Emoji: styles.Snoozed.Emoji, Color: styles.Snoozed.Color},
			Resolved:     gen.StatusStyle{Emoji: styles.Resolved.Emoji, Color: styles.Resolved.Color},
			Storm:        gen.StatusStyle{Emoji: styles.Storm.Emoji, Color: styles.Storm.Color},
		},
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
	if s.messageProfiles == nil {
		return nil, errNotImplemented
	}
	p, err := s.messageProfiles.Get(ctx, req.ProfileId)
	if err != nil {
		return nil, err
	}
	v := messageProfileSummaryOf(p.Summary)
	out := gen.MessageProfile{
		Id: v.Id, Name: v.Name, SystemKey: v.SystemKey, OwningTeamId: v.OwningTeamId,
		ManagedBy: v.ManagedBy, CreatedAt: v.CreatedAt, Etag: v.Etag,
		FormatVersion: p.FormatVersion, ContentRevision: p.ContentRevision,
	}
	out.Document.Blocks = make([]gen.MessageBlock, 0, len(p.Document.Blocks))
	for _, b := range p.Document.Blocks {
		out.Document.Blocks = append(out.Document.Blocks, gen.MessageBlock{Id: b.ID, Kind: b.Kind, Settings: b.Settings})
	}
	return gen.GetMessageProfile200JSONResponse{Body: out,
		Headers: gen.GetMessageProfile200ResponseHeaders{ETag: v.Etag}}, nil
}

// PreviewMessageProfile checks all resource permissions before looking up a
// referenced object. No read uses the permissions of a token's owner instead.
func (s *Server) PreviewMessageProfile(ctx context.Context, req gen.PreviewMessageProfileRequestObject) (
	gen.PreviewMessageProfileResponseObject, error) {
	if s.messageProfiles == nil {
		return nil, errNotImplemented
	}
	b := req.Body
	if b == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	id, err := identity(ctx)
	if err != nil {
		return nil, err
	}
	realSample := b.AlertGroupId != nil || b.StoredSnapshotId != nil
	for _, check := range []struct {
		needed     bool
		permission gen.Permission
	}{
		{true, gen.TemplatesPreview},
		{b.ProfileId != nil, gen.MessageProfilesRead},
		{b.RouteId != nil, gen.RoutesRead},
		{b.DestinationId != nil, gen.DestinationsRead},
		{realSample, gen.AlertGroupsRead},
		{realSample, gen.AlertsRead},
		{b.StoredSnapshotId != nil, gen.StoredSnapshotsRead},
	} {
		if check.needed && !id.Can(auth.Permission(check.permission)) {
			return nil, forbidden(check.permission)
		}
	}
	if b.AlertGroupId != nil && b.StoredSnapshotId != nil {
		return nil, fieldProblem(http.StatusUnprocessableEntity, "/stored_snapshot_id", fieldInvalidFormat, "Choose a single sample.")
	}
	var out gen.MessageProfilePreview
	draft, err := s.profileDraft(ctx, b, &out)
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
	for _, rule := range rules {
		if _, err := s.links.GetRule(ctx, rule); err != nil {
			return nil, err
		}
	}
	target, err := s.previewTarget(ctx, deref(b.DestinationId), false)
	if err != nil {
		return nil, err
	}
	format := map[gen.MessageProfileDraftChannel]messages.Markup{
		"telegram": messages.MarkupHTML, "mattermost": messages.MarkupMarkdown,
		"slack": messages.MarkupMrkdwn, "bridge": messages.MarkupCommonMark,
	}[b.Channel]
	input := messages.ProfileRequest{
		PreviewRequest: messages.PreviewRequest{RouteID: deref(b.RouteId), AlertGroupID: deref(b.AlertGroupId),
			SnapshotID: deref(b.StoredSnapshotId), Language: string(draftValue(b.Language)), Format: format, Buttons: &target.buttons},
		Blocks: resolved.Blocks, Event: string(draftValue(b.Event)),
	}
	preview, err := s.templates.PreviewProfile(ctx, input)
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
	out.Output, out.Format, out.Sample = preview.Output, gen.MessageProfilePreviewFormat(format), gen.MessageProfilePreviewSample(preview.Sample)
	out.Thread, out.ThreadSources = resolved.Thread, profileSources(resolved.ThreadSources)
	for _, block := range resolved.Blocks {
		out.Blocks = append(out.Blocks, gen.MessageBlock{Id: block.ID, Kind: block.Kind, Settings: block.Settings})
		src := resolved.Sources[block.ID]
		out.Sources = append(out.Sources, gen.BlockSource{Id: block.ID, Presence: gen.ProfileLayer(src.Presence),
			Position: gen.ProfileLayer(src.Position), Settings: profileSources(src.Settings)})
	}
	for _, section := range preview.Sections {
		item := gen.ProfilePreviewSection{Id: section.ID, Status: gen.ProfilePreviewSectionStatus(section.Status), Output: section.Output}
		if section.Diagnostic != "" {
			item.Diagnostic = &section.Diagnostic
		}
		out.Sections = append(out.Sections, item)
	}
	return gen.PreviewMessageProfile200JSONResponse(out), nil
}

// profileDraft reads only explicit parents. Their validators remain independent
// of each other and of the draft.
func (s *Server) profileDraft(ctx context.Context, b *gen.MessageProfileDraft, out *gen.MessageProfilePreview) (messageprofiles.Draft, error) {
	d := messageprofiles.Draft{Thread: draftValue(b.Thread), Route: profileOverride(draftValue(b.RouteOverride)),
		ProfileChannels: profileChannels(b.ProfileChannels), RouteChannels: profileChannels(b.RouteChannels)}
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
		out.ProfileEtag = &tag
		d.Document = p.Document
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
		out.RouteEtag = &tag
	}
	if b.Document != nil {
		d.Document.Blocks = profileBlocks(b.Document.Blocks)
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
	out := make(map[string]messageprofiles.Override)
	for k, v := range draftValue(in) {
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
