// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/messageprofiles"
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
