// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/groups"
)

// Commands is what the API needs of the command layer of internal/groups (ADR-0016): the Commands of C-10, Add Note
// and "Still on it" included, and bulk commands, each checked by the dispatcher, Permission included.
type Commands interface {
	Acknowledge(ctx context.Context, c groups.Caller, publicID string) (groups.Result, error)
	Unacknowledge(ctx context.Context, c groups.Caller, publicID string) (groups.Result, error)
	Resolve(ctx context.Context, c groups.Caller, publicID string, note *string) (groups.Result, error)
	Unresolve(ctx context.Context, c groups.Caller, publicID string) (groups.Result, error)
	Snooze(ctx context.Context, c groups.Caller, publicID string, end groups.SnoozeEnd) (groups.Result, error)
	Unsnooze(ctx context.Context, c groups.Caller, publicID string) (groups.Result, error)
	AnswerReminder(ctx context.Context, c groups.Caller, publicID string) (groups.Result, error)
	Attach(ctx context.Context, c groups.Caller, publicID, mainPublicID string) (groups.Result, error)
	Detach(ctx context.Context, c groups.Caller, publicID string) (groups.Result, error)
	AddNote(ctx context.Context, c groups.Caller, publicID, body string) (groups.NoteView, error)
	Bulk(ctx context.Context, c groups.Caller, r groups.BulkRequest) ([]groups.BulkItem, error)
}

// caller is the identity of the request as the command layer takes it: a session's User with the Transport ui, a
// Personal access token's User or a Service account with api, the Permissions of the request and the client address.
func caller(ctx context.Context) (groups.Caller, error) {
	id, err := identity(ctx)
	if err != nil {
		return groups.Caller{}, err
	}
	return groups.Caller{Actor: id.Actor(), Transport: id.Transport, Permissions: id.Permissions,
		Address: clientAddress(ctx)}, nil
}

// command runs one Command for the caller and answers its outcome with the Alert Group.
func (s *Server) command(ctx context.Context, run func(groups.Caller) (groups.Result, error)) (gen.CommandResult,
	error) {
	c, err := caller(ctx)
	if err != nil {
		return gen.CommandResult{}, err
	}
	r, err := run(c)
	if err != nil {
		return gen.CommandResult{}, err
	}
	chains, err := s.groupChains(ctx, r.Group.PublicID)
	if err != nil {
		return gen.CommandResult{}, err
	}
	return gen.CommandResult{Outcome: gen.CommandOutcome(r.Outcome), AlertGroup: alertGroupOf(r.Group, c,
		chains[r.Group.PublicID])}, nil
}

// AcknowledgeAlertGroup is acknowledgeAlertGroup.
func (s *Server) AcknowledgeAlertGroup(ctx context.Context, req gen.AcknowledgeAlertGroupRequestObject) (
	gen.AcknowledgeAlertGroupResponseObject, error) {
	out, err := s.command(ctx, func(c groups.Caller) (groups.Result, error) {
		return s.commands.Acknowledge(ctx, c, req.AlertGroupId)
	})
	if err != nil {
		return nil, err
	}
	return gen.AcknowledgeAlertGroup200JSONResponse(out), nil
}

// UnacknowledgeAlertGroup is unacknowledgeAlertGroup.
func (s *Server) UnacknowledgeAlertGroup(ctx context.Context, req gen.UnacknowledgeAlertGroupRequestObject) (
	gen.UnacknowledgeAlertGroupResponseObject, error) {
	out, err := s.command(ctx, func(c groups.Caller) (groups.Result, error) {
		return s.commands.Unacknowledge(ctx, c, req.AlertGroupId)
	})
	if err != nil {
		return nil, err
	}
	return gen.UnacknowledgeAlertGroup200JSONResponse(out), nil
}

// ResolveAlertGroup is resolveAlertGroup, with an optional Note that the command layer records after the resolve.
func (s *Server) ResolveAlertGroup(ctx context.Context, req gen.ResolveAlertGroupRequestObject) (
	gen.ResolveAlertGroupResponseObject, error) {
	var note *string
	if req.Body != nil {
		note = req.Body.Note
	}
	out, err := s.command(ctx, func(c groups.Caller) (groups.Result, error) {
		return s.commands.Resolve(ctx, c, req.AlertGroupId, note)
	})
	if err != nil {
		return nil, err
	}
	return gen.ResolveAlertGroup200JSONResponse(out), nil
}

// UnresolveAlertGroup is unresolveAlertGroup.
func (s *Server) UnresolveAlertGroup(ctx context.Context, req gen.UnresolveAlertGroupRequestObject) (
	gen.UnresolveAlertGroupResponseObject, error) {
	out, err := s.command(ctx, func(c groups.Caller) (groups.Result, error) {
		return s.commands.Unresolve(ctx, c, req.AlertGroupId)
	})
	if err != nil {
		return nil, err
	}
	return gen.UnresolveAlertGroup200JSONResponse(out), nil
}

// SnoozeAlertGroup is snoozeAlertGroup: the request names until, no_end or a Snooze preset with its optional time
// zone, which the command layer checks and resolves.
func (s *Server) SnoozeAlertGroup(ctx context.Context, req gen.SnoozeAlertGroupRequestObject) (
	gen.SnoozeAlertGroupResponseObject, error) {
	out, err := s.command(ctx, func(c groups.Caller) (groups.Result, error) {
		return s.commands.Snooze(ctx, c, req.AlertGroupId, snoozeEndOf(req.Body))
	})
	if err != nil {
		return nil, err
	}
	return gen.SnoozeAlertGroup200JSONResponse(out), nil
}

// UnsnoozeAlertGroup is unsnoozeAlertGroup.
func (s *Server) UnsnoozeAlertGroup(ctx context.Context, req gen.UnsnoozeAlertGroupRequestObject) (
	gen.UnsnoozeAlertGroupResponseObject, error) {
	out, err := s.command(ctx, func(c groups.Caller) (groups.Result, error) {
		return s.commands.Unsnooze(ctx, c, req.AlertGroupId)
	})
	if err != nil {
		return nil, err
	}
	return gen.UnsnoozeAlertGroup200JSONResponse(out), nil
}

// AnswerReminder is answerReminder, "Still on it" (C-17.FR-10): the dispatcher checks the Permission and refuses
// anyone but the Owner — a Service account first — and an Alert Group without a Reminder waiting for an answer.
func (s *Server) AnswerReminder(ctx context.Context, req gen.AnswerReminderRequestObject) (
	gen.AnswerReminderResponseObject, error) {
	out, err := s.command(ctx, func(c groups.Caller) (groups.Result, error) {
		return s.commands.AnswerReminder(ctx, c, req.AlertGroupId)
	})
	if err != nil {
		return nil, err
	}
	return gen.AnswerReminder200JSONResponse(out), nil
}

// attachProblem maps the rolling update conflict for both forms of Attach. It applies to the whole request.
func attachProblem(err error) error {
	if errors.Is(err, groups.ErrAttachmentUpgradeInProgress) {
		return problem(http.StatusConflict, typeConflict, groups.CodeAttachmentUpgradeInProgress,
			"Retry Attach two minutes after the last earlier replica stops.")
	}
	return err
}

// AttachAlertGroup is attachAlertGroup (C-37.FR-1, FR-2): the dispatcher checks the Permission, then answers a main
// Alert Group that does not exist with 404 and refuses with the first check of C-37.FR-2 that fails.
func (s *Server) AttachAlertGroup(ctx context.Context, req gen.AttachAlertGroupRequestObject) (
	gen.AttachAlertGroupResponseObject, error) {
	out, err := s.command(ctx, func(c groups.Caller) (groups.Result, error) {
		return s.commands.Attach(ctx, c, req.AlertGroupId, req.Body.MainAlertGroupId)
	})
	if err != nil {
		return nil, attachProblem(err)
	}
	return gen.AttachAlertGroup200JSONResponse(out), nil
}

// DetachAlertGroup is detachAlertGroup (C-37.FR-8): refused with not_attached for an Alert Group that is not attached.
func (s *Server) DetachAlertGroup(ctx context.Context, req gen.DetachAlertGroupRequestObject) (
	gen.DetachAlertGroupResponseObject, error) {
	out, err := s.command(ctx, func(c groups.Caller) (groups.Result, error) {
		return s.commands.Detach(ctx, c, req.AlertGroupId)
	})
	if err != nil {
		return nil, err
	}
	return gen.DetachAlertGroup200JSONResponse(out), nil
}

// snoozeEndOf is the end of a Snooze as the request gives it.
func snoozeEndOf(r *gen.SnoozeRequest) groups.SnoozeEnd {
	if r == nil {
		return groups.SnoozeEnd{}
	}
	end := groups.SnoozeEnd{Until: r.Until, NoEnd: r.NoEnd != nil && bool(*r.NoEnd), TimeZone: r.TimeZone}
	if r.Preset != nil {
		end.Preset = groups.SnoozePreset(*r.Preset)
	}
	return end
}

// RunBulkCommand is runBulkCommand: one outcome per Alert Group, in the order of the request.
func (s *Server) RunBulkCommand(ctx context.Context, req gen.RunBulkCommandRequestObject) (
	gen.RunBulkCommandResponseObject, error) {
	c, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	b := req.Body
	r := groups.BulkRequest{Command: groups.Command(b.Command), IDs: b.AlertGroupIds, Note: b.Note,
		Main: b.MainAlertGroupId}
	if b.Snooze != nil {
		end := snoozeEndOf(b.Snooze)
		r.Snooze = &end
	}
	items, err := s.commands.Bulk(ctx, c, r)
	if err != nil {
		return nil, attachProblem(err)
	}
	out := gen.BulkCommandResult{Results: make([]gen.BulkCommandItem, 0, len(items))}
	for _, it := range items {
		item := gen.BulkCommandItem{AlertGroupId: it.PublicID, Outcome: gen.BulkOutcome(it.Outcome)}
		if it.Number != nil {
			item.Number.Set(int(*it.Number))
		} else {
			item.Number.SetNull()
		}
		if it.Code != "" {
			item.Code.Set(it.Code)
			item.Message.Set(it.Message)
		} else {
			item.Code.SetNull()
			item.Message.SetNull()
		}
		out.Results = append(out.Results, item)
	}
	return gen.RunBulkCommand200JSONResponse(out), nil
}
