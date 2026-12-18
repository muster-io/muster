// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

// Allowed is allowed_commands of the Alert Group for the caller (C-10.FR-16): the Commands its status allows for the
// caller's Permissions and identity, in the order of CommandName. Acknowledge of an Alert Group another user owns is a
// Takeover, and is not offered to the Owner, for whom it would change nothing; a Service account is never offered
// Acknowledge. Unresolve is offered only while every precondition holds: a person resolved the Alert Group, its Route
// was not deleted, no newer open Alert Group of its Route and key takes part in grouping, and one of its Alerts still
// fires — the API still refuses it when that changes before the command arrives. still_on_it is offered only to the
// Owner, never to a Service account, while a Reminder waits for an answer (C-17.FR-10); add_note in every status to a
// caller with alert-groups:note. Attach is offered to a caller with alert-groups:attach on an Alert Group that is open,
// not attached and has none attached to it, Detach on an attached one; an attached Alert Group offers only add_note and
// detach (C-37.FR-1, FR-2, C-10.FR-16 as revised).
func (v View) Allowed(c Caller) []Command {
	ack, resolve, snooze := c.can(PermissionAcknowledge), c.can(PermissionResolve), c.can(PermissionSnooze)
	attach := c.can(PermissionAttach)
	user := c.user()
	out := []Command{}
	add := func(ok bool, cmd Command) {
		if ok {
			out = append(out, cmd)
		}
	}
	if v.AttachedTo != nil {
		add(c.can(PermissionNote), CommandAddNote)
		add(attach, CommandDetach)
		return out
	}
	switch v.Status {
	case StatusFiring:
		add(ack && user != 0, CommandAcknowledge)
		add(resolve, CommandResolve)
		add(snooze, CommandSnooze)
	case StatusAcknowledged:
		add(ack && user != 0 && v.ownerID != user, CommandAcknowledge)
		add(ack, CommandUnacknowledge)
		add(resolve, CommandResolve)
		add(snooze, CommandSnooze)
		add(ack && user != 0 && v.ownerID == user && v.reminderPending, CommandStillOnIt)
	case StatusSnoozed:
		add(ack && user != 0, CommandAcknowledge)
		add(resolve, CommandResolve)
		add(snooze, CommandSnooze)
		add(snooze, CommandUnsnooze)
	case StatusResolved:
		add(resolve && v.unresolvable(), CommandUnresolve)
	}
	add(c.can(PermissionNote), CommandAddNote)
	add(attach && v.Status != StatusResolved && v.AttachedCount == 0, CommandAttach)
	return out
}

// unresolvable reports whether every precondition of Unresolve holds as the Alert Group was read.
func (v View) unresolvable() bool {
	return v.Resolution != nil && v.Resolution.By == ResolvedByUser && !v.routeDeleted && v.Newer == nil &&
		v.stillFiring > 0
}
