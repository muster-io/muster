// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"errors"
	"fmt"

	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/publicid"
)

// BulkMax is alert_group.bulk_max: the most Alert Groups of one bulk command.
const BulkMax = 100

// BulkOutcome is the outcome of a bulk command for one Alert Group (BulkOutcome).
type BulkOutcome string

// The outcomes of a bulk command per Alert Group.
const (
	BulkDone      BulkOutcome = "done"
	BulkUnchanged BulkOutcome = "unchanged"
	BulkRefused   BulkOutcome = "refused"
	BulkSkipped   BulkOutcome = "skipped"
	BulkFailed    BulkOutcome = "failed"
)

// BulkRequest is a bulk command (C-10.FR-14): Acknowledge, Resolve, Snooze, Unsnooze or Attach on the Alert Groups
// IDs, with the end of a Snooze, the Note of a Resolve, or the public_id of the main Alert Group of an Attach, Main
// (C-37.FR-13).
type BulkRequest struct {
	Command Command
	IDs     []string
	Snooze  *SnoozeEnd
	Note    *string
	Main    *string
}

// BulkItem is the result of a bulk command for one Alert Group: its #N when it exists, the outcome and, for refused,
// skipped and failed, a code and a message.
type BulkItem struct {
	PublicID string
	Number   *int64
	Outcome  BulkOutcome
	Code     string
	Message  string
}

// Bulk runs a bulk command (C-10.FR-14): the caller needs the Permission of the command, checked once before the
// arguments and any Alert Group; the end of a Snooze preset is computed once, so every Alert Group gets the same end
// (C-10.FR-18), and the main Alert Group of an Attach is found once (C-37.FR-13); then each Alert Group, in the order
// of the request, goes through the dispatcher in a transaction of its own, with its own Audit log and Timeline
// entries, and a refusal of one never stops the others. A bulk Acknowledge skips an Alert Group another user owns, so
// it never makes a Takeover; an Alert Group attached to a main one is refused with alert_group_attached by every
// command but Attach (C-37.FR-9); an id that names no Alert Group fails with not found.
func (s *Service) Bulk(ctx context.Context, c Caller, r BulkRequest) ([]BulkItem, error) {
	switch r.Command {
	case CommandAcknowledge, CommandResolve, CommandSnooze, CommandUnsnooze, CommandAttach:
	case CommandUnacknowledge, CommandUnresolve, CommandStillOnIt, CommandAddNote, CommandDetach:
		return nil, &FieldError{Pointer: "/command", Code: CodeInvalid, Detail: "This command has no bulk form."}
	default:
		return nil, &FieldError{Pointer: "/command", Code: CodeInvalid, Detail: "No such command."}
	}
	if err := s.permit(ctx, c, r.Command, "", len(r.IDs)); err != nil {
		return nil, err
	}
	if err := s.permitNote(ctx, c, r.Command, args{note: r.Note}, "", len(r.IDs)); err != nil {
		return nil, err
	}
	if len(r.IDs) == 0 || len(r.IDs) > BulkMax {
		return nil, &FieldError{Pointer: "/alert_group_ids", Code: CodeOutOfRange,
			Detail: fmt.Sprintf("Give from 1 to %d Alert Groups.", BulkMax)}
	}
	if r.Main != nil && r.Command != CommandAttach {
		return nil, &FieldError{Pointer: "/main_alert_group_id", Code: CodeUnsupported,
			Detail: "Only a bulk Attach takes a main Alert Group."}
	}
	a := args{bulk: true, checked: true}
	var main attachMain
	switch r.Command {
	case CommandSnooze:
		if r.Snooze == nil {
			return nil, &FieldError{Pointer: "/snooze", Code: CodeRequired, Detail: "A bulk Snooze needs its end."}
		}
		a.end = r.Snooze
	case CommandResolve:
		a.note = r.Note
	case CommandAttach:
		if r.Main == nil {
			return nil, &FieldError{Pointer: "/main_alert_group_id", Code: CodeRequired,
				Detail: "A bulk Attach needs its main Alert Group."}
		}
		if err := s.checkAttachmentSupport(ctx, c, "", len(r.IDs)); err != nil {
			return nil, err
		}
		row, err := s.mainGroup(ctx, *r.Main, "/main_alert_group_id")
		if err != nil {
			return nil, err
		}
		main.bulk = &row
	case CommandAcknowledge, CommandUnacknowledge, CommandUnresolve, CommandUnsnooze, CommandStillOnIt, CommandAddNote,
		CommandDetach:
	}
	if err := a.check("/snooze", s.clock.Now()); err != nil {
		return nil, err
	}
	var err error
	if a.end, err = s.resolveEnd(ctx, c, a.end); err != nil {
		return nil, err
	}
	out := make([]BulkItem, 0, len(r.IDs))
	for _, id := range r.IDs {
		var (
			outcome Outcome
			number  int64
			err     error
		)
		if r.Command == CommandAttach {
			if number, err = s.runPair(ctx, c, CommandAttach, id, main); err == nil {
				outcome = OutcomeDone
			}
		} else {
			outcome, number, err = s.run(ctx, c, r.Command, id, a)
		}
		if canonical, parseErr := publicid.Parse(publicid.AlertGroup, id); parseErr == nil {
			id = canonical
		}
		item := BulkItem{PublicID: id, Outcome: BulkOutcome(outcome)}
		if number != 0 {
			item.Number = ptr(number)
		}
		if err != nil {
			if err := s.bulkFailure(ctx, &item, err); err != nil {
				return nil, err
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// bulkFailure fills in the outcome of an Alert Group that a bulk command did not change; an error it does not know
// fails the request.
func (s *Service) bulkFailure(ctx context.Context, item *BulkItem, err error) error {
	if r, ok := errors.AsType[*RefusedError](err); ok {
		item.Outcome, item.Code, item.Message = BulkRefused, r.Code, r.Message
		return nil
	}
	if sk, ok := errors.AsType[*skippedError](err); ok {
		name, err := s.userName(ctx, sk.owner)
		if err != nil {
			return err
		}
		item.Outcome, item.Code, item.Message = BulkSkipped, CodeOwnedByOther, "skipped: owned by "+name
		return nil
	}
	if errors.Is(err, ErrNotFound) {
		item.Outcome, item.Code, item.Message = BulkFailed, CodeNotFound, "not found"
		return nil
	}
	return err
}

// userName is the name of a User, "another user" for one without a row.
func (s *Service) userName(ctx context.Context, id int64) (string, error) {
	rows, err := s.store.ListUserRefs(ctx, dbgen.ListUserRefsParams{OrgID: s.orgID, Ids: []int64{id}})
	if err != nil {
		return "", fmt.Errorf("read the owner: %w", err)
	}
	if len(rows) == 0 {
		return "another user", nil
	}
	return rows[0].Name, nil
}
