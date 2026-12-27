// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/buildinfo"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messagetests"
)

// MessageTests checks a Destination independently of the simulated preview.
type MessageTests interface {
	Ready(context.Context) bool
	Preview(context.Context, messagetests.Request) (messagetests.Target, error)
	Open(context.Context, messagetests.Request, bool, messagetests.Render) (messagetests.Session, error)
	Session(context.Context, messagetests.Request, string) (messagetests.Session, error)
	Run(context.Context, messagetests.Request, string, messagetests.Input, messagetests.Render) (messagetests.Operation, error)
	Operation(context.Context, messagetests.Request, string, string) (messagetests.Operation, error)
	Cleanup(context.Context, messagetests.Request, string, string, string) (messagetests.Cleanup, error)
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
	return gen.PreviewMessageTestTarget200JSONResponse(targetView(t)), nil
}

func targetView(t messagetests.Target) gen.MessageTestTarget {
	c := t.Capabilities
	var copyRight *bool
	if t.Channel == "telegram" {
		copyRight = &c.DeleteDiscussionCopy
	}
	return gen.MessageTestTarget{
		DestinationId: t.DestinationID, DestinationName: t.DestinationName, DestinationEtag: etag(t.DestinationVersion),
		ConnectionId: t.ConnectionID, Channel: gen.MessageTestTargetChannel(t.Channel), TeamId: optional(t.TeamID),
		ChatId: t.ChatID, ChatName: optional(t.ChatName), DiscussionChatId: optional(t.DiscussionChatID),
		DiscussionName: optional(t.DiscussionName), IsTest: t.IsTest, ConfirmationRequired: !t.IsTest,
		Confirmation: t.Confirmation, Capabilities: gen.MessageTestCapabilities{
			Publish: c.Publish, Reply: c.Reply, EditRoot: c.EditRoot, EditReply: c.EditReply,
			DeleteRoot: c.DeleteRoot, DeleteReply: c.DeleteReply, DeleteDiscussionCopy: copyRight,
			EditMaxAgeSeconds: c.EditMaxAgeSeconds, DeleteMaxAgeSeconds: c.DeleteMaxAgeSeconds,
		},
	}
}

func (s *Server) editorRequest(ctx context.Context, editor string, b *gen.MessageProfileDraft) (messagetests.Request, error) {
	var r messagetests.Request
	if s.messageTests == nil {
		return r, errNotImplemented
	}
	id, err := identity(ctx)
	if err != nil {
		return r, err
	}
	if err := messagetests.Require(func(p string) bool { return id.Can(auth.Permission(p)) }); err != nil {
		return r, err
	}
	if b != nil {
		if _, _, err := draftInputs(id, b, true); err != nil {
			return r, s.editorDraftProblem(ctx, err)
		}
	}
	permissions := make([]string, len(id.Permissions))
	for i, p := range id.Permissions {
		permissions[i] = string(p)
	}
	return messagetests.Request{Actor: id.Actor(), SessionID: id.Session.ID, Transport: id.Transport, Permissions: permissions,
		Address: clientAddress(ctx), EditorID: editor}, nil
}

// The preview accepts the draft at the root. Both editor requests
// embed that same draft and return pointers into the supplied document.
func (s *Server) editorDraftProblem(ctx context.Context, err error) error {
	p := *s.problemFor(ctx, "previewMessageProfile", err)
	p.Errors = slices.Clone(p.Errors)
	for i := range p.Errors {
		p.Errors[i].Pointer = "/draft" + p.Errors[i].Pointer
	}
	return &p
}

// Only a selection from the explicit simulation can address a reply.
func editorSelection(b *gen.MessageProfileDraft, slot string) error {
	if slot == "root" {
		return nil
	}
	if b.Source == nil {
		return fieldProblem(http.StatusUnprocessableEntity, "/draft/source", fieldRequired, "Select the source for this reply.")
	}
	if b.Simulation == nil || b.Simulation.Event == nil {
		return fieldProblem(http.StatusUnprocessableEntity, "/draft/simulation/event", fieldRequired, "Select the event for this reply.")
	}
	if string(*b.Simulation.Event) != slot {
		return messagetests.ErrEventMismatch
	}
	return nil
}

func (s *Server) editorRender(b *gen.MessageProfileDraft, slot string) messagetests.Render {
	return func(ctx context.Context, destination string, info json.RawMessage) (delivery.EditorRoot, messageprofiles.DraftAccess, error) {
		d, err := s.renderProfileDraft(ctx, b, destination, slot, info)
		if err != nil {
			return delivery.EditorRoot{}, messageprofiles.DraftAccess{}, s.editorDraftProblem(ctx, err)
		}
		selected := &d.preview
		if slot != "root" {
			selected = d.preview.Reply
			if selected == nil || selected.ThreadEvent == nil || selected.ThreadEvent.Kind != slot {
				return delivery.EditorRoot{}, messageprofiles.DraftAccess{}, messagetests.ErrEventMismatch
			}
		}
		if !selected.Budget.Fits {
			return delivery.EditorRoot{}, messageprofiles.DraftAccess{}, fieldProblem(http.StatusUnprocessableEntity,
				"/draft", fieldInvalidFormat, "The required parts exceed the messenger limit.")
		}
		return delivery.EditorRoot{Message: selected.Message, Version: buildinfo.Version, PublicURL: s.publicURL}, d.access, nil
	}
}

func sessionView(v messagetests.Session) gen.MessageTestSession {
	out := gen.MessageTestSession{Id: v.ID, Target: targetView(v.Target), CreatedAt: v.CreatedAt, CleanupRevision: v.CleanupRevision,
		LastActivityAt: v.LastActivityAt, ExpiresAt: v.ExpiresAt, RemainingSeconds: v.RemainingSeconds,
		KnownMessageCount: v.KnownMessageCount, RootGeneration: v.RootGeneration, RootRevision: v.RootRevision}
	if v.Cleanup != nil {
		cleanup := cleanupView(*v.Cleanup)
		out.Cleanup = &cleanup
	}
	if v.LastOperation != nil {
		op := operationView(*v.LastOperation)
		out.LastOperation = &op
	}
	if len(v.ReplyOperations) != 0 {
		replies := make([]gen.MessageTestOperation, len(v.ReplyOperations))
		for i, reply := range v.ReplyOperations {
			replies[i] = operationView(reply)
		}
		out.ReplyOperations = &replies
	}
	return out
}

func operationView(v messagetests.Operation) gen.MessageTestOperation {
	out := gen.MessageTestOperation{Id: v.ID, SessionId: v.SessionID, Intent: gen.MessageTestIntent(v.Intent),
		Slot: gen.MessageTestSlot(v.Slot), State: gen.MessageTestOperationState(v.State),
		RootGeneration: v.RootGeneration, SlotRevision: v.SlotRevision, AcceptedAt: v.AcceptedAt,
		StartedAt: v.StartedAt, FinishedAt: v.FinishedAt, ReplacementAvailable: v.ReplacementAvailable,
		DuplicateRisk: v.DuplicateRisk}
	if v.Reason != "" {
		reason := gen.MessageTestOperationReason(v.Reason)
		out.Reason = &reason
	}
	return out
}

// CreateMessageTestSession validates the current sample and target without sending.
func (s *Server) CreateMessageTestSession(ctx context.Context, req gen.CreateMessageTestSessionRequestObject) (
	gen.CreateMessageTestSessionResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	r, err := s.editorRequest(ctx, b.EditorId, &b.Draft)
	if err != nil {
		return nil, err
	}
	r.DestinationID, r.Confirmation = b.DestinationId, b.Confirmation
	v, err := s.messageTests.Open(ctx, r, draftValue(b.AcknowledgeOrdinary), s.editorRender(&b.Draft, "root"))
	if err != nil {
		return nil, err
	}
	return gen.CreateMessageTestSession201JSONResponse(sessionView(v)), nil
}

// GetMessageTestSession never extends the session's idle time.
func (s *Server) GetMessageTestSession(ctx context.Context, req gen.GetMessageTestSessionRequestObject) (
	gen.GetMessageTestSessionResponseObject, error) {
	r, err := s.editorRequest(ctx, req.Params.EditorId, nil)
	if err != nil {
		return nil, err
	}
	v, err := s.messageTests.Session(ctx, r, req.SessionId)
	if err != nil {
		return nil, err
	}
	return gen.GetMessageTestSession200JSONResponse(sessionView(v)), nil
}

// CreateMessageTestOperation fingerprints the typed request before rendering.
// The draft fingerprint excludes the operation key and replacement intent.
func (s *Server) CreateMessageTestOperation(ctx context.Context, req gen.CreateMessageTestOperationRequestObject) (
	gen.CreateMessageTestOperationResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	r, err := s.editorRequest(ctx, b.EditorId, &b.Draft)
	if err != nil {
		return nil, err
	}
	slot := string(b.Slot)
	if err := editorSelection(&b.Draft, slot); err != nil {
		return nil, err
	}
	request, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	content, err := json.Marshal(b.Draft)
	if err != nil {
		return nil, err
	}
	in := messagetests.Input{Key: b.OperationKey, Slot: slot, Intent: string(b.Intent), Replaces: deref(b.ReplacesOperationId),
		Generation: b.RootGeneration, Revision: b.SlotRevision, Acknowledged: draftValue(b.AcknowledgeDuplicate),
		RequestDigest: sha256.Sum256(request), ContentDigest: sha256.Sum256(content)}
	v, err := s.messageTests.Run(ctx, r, req.SessionId, in, s.editorRender(&b.Draft, slot))
	if err != nil {
		return nil, err
	}
	return gen.CreateMessageTestOperation200JSONResponse(operationView(v)), nil
}

// GetMessageTestOperation reads a recorded outcome without claiming work.
func (s *Server) GetMessageTestOperation(ctx context.Context, req gen.GetMessageTestOperationRequestObject) (
	gen.GetMessageTestOperationResponseObject, error) {
	r, err := s.editorRequest(ctx, req.Params.EditorId, nil)
	if err != nil {
		return nil, err
	}
	v, err := s.messageTests.Operation(ctx, r, req.SessionId, req.OperationId)
	if err != nil {
		return nil, err
	}
	return gen.GetMessageTestOperation200JSONResponse(operationView(v)), nil
}

func cleanupView(v messagetests.Cleanup) gen.MessageTestCleanup {
	out := gen.MessageTestCleanup{SessionId: v.SessionID, RemainingCount: v.RemainingCount, UnlocatedCount: v.UnlocatedCount,
		Items: make([]gen.MessageTestRemoval, len(v.Items))}
	for i, item := range v.Items {
		out.Items[i] = gen.MessageTestRemoval{Slot: gen.MessageTestSlot(item.Slot), State: gen.MessageTestRemovalState(item.State),
			RootGeneration: item.RootGeneration, SlotRevision: item.SlotRevision, Current: item.Current, DiscussionCopy: item.DiscussionCopy}
	}
	return out
}

// CleanupMessageTests selects all addresses on the server, after checking
// the caller's editor and access to the session and its sources.
func (s *Server) CleanupMessageTests(ctx context.Context, req gen.CleanupMessageTestsRequestObject) (
	gen.CleanupMessageTestsResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	r, err := s.editorRequest(ctx, b.EditorId, nil)
	if err != nil {
		return nil, err
	}
	v, err := s.messageTests.Cleanup(ctx, r, req.SessionId, b.OperationKey, b.CleanupRevision)
	if err != nil {
		return nil, err
	}
	return gen.CleanupMessageTests200JSONResponse(cleanupView(v)), nil
}
