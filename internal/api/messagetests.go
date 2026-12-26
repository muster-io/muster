// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"net/http"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/messagetests"
)

// MessageTests checks a Destination independently of the simulated preview.
type MessageTests interface {
	Preview(context.Context, messagetests.Request) (messagetests.Target, error)
}

// PreviewMessageTestTarget verifies all permissions before looking up a target.
func (s *Server) PreviewMessageTestTarget(ctx context.Context, req gen.PreviewMessageTestTargetRequestObject) (
	gen.PreviewMessageTestTargetResponseObject, error) {
	if s.messageTests == nil {
		return nil, errNotImplemented
	}
	id, err := identity(ctx)
	if err != nil {
		return nil, err
	}
	if err := messagetests.Require(func(p string) bool { return id.Can(auth.Permission(p)) }); err != nil {
		return nil, err
	}
	b := req.Body
	if b == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	t, err := s.messageTests.Preview(ctx, messagetests.Request{Actor: id.Actor(), SessionID: id.Session.ID,
		DestinationID: b.DestinationId, EditorID: b.EditorId, Confirmation: deref(b.Confirmation)})
	if err != nil {
		return nil, err
	}
	c := t.Capabilities
	return gen.PreviewMessageTestTarget200JSONResponse{
		DestinationId: t.DestinationID, DestinationName: t.DestinationName, DestinationEtag: etag(t.DestinationVersion),
		ConnectionId: t.ConnectionID, Channel: gen.MessageTestTargetChannel(t.Channel), TeamId: optional(t.TeamID),
		ChatId: t.ChatID, ChatName: optional(t.ChatName), DiscussionChatId: optional(t.DiscussionChatID),
		DiscussionName: optional(t.DiscussionName), IsTest: t.IsTest, ConfirmationRequired: !t.IsTest,
		Confirmation: t.Confirmation, Capabilities: gen.MessageTestCapabilities{
			Publish: c.Publish, Reply: c.Reply, EditRoot: c.EditRoot, EditReply: c.EditReply,
			DeleteRoot: c.DeleteRoot, DeleteReply: c.DeleteReply,
			EditMaxAgeSeconds: c.EditMaxAgeSeconds, DeleteMaxAgeSeconds: c.DeleteMaxAgeSeconds,
		},
	}, nil
}
