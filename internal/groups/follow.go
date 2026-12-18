// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/groups/dbgen"
)

// followState is what following compares before and after a change of an Alert Group: its status, Owner and Snooze
// end, which its attached Alert Groups take (C-37.FR-5), the title their Root messages name (FR-10) and the main
// Alert Group it is attached to itself, 0 for none.
type followState struct {
	title      string
	status     Status
	owner      int64
	until      time.Time
	noEnd      bool
	attachedTo int64
}

func followStateOf(g *Group) followState {
	s := followState{title: g.Title, status: g.Status, noEnd: g.SnoozeNoEnd}
	if g.OwnerUserID != nil {
		s.owner = *g.OwnerUserID
	}
	if g.SnoozeUntil != nil {
		s.until = *g.SnoozeUntil
	}
	if g.AttachedToID != nil {
		s.attachedTo = *g.AttachedToID
	}
	return s
}

// same reports whether two states have the same status, Owner and Snooze end.
func (s followState) same(o followState) bool {
	return s.status == o.status && s.owner == o.owner && s.until.Equal(o.until) && s.noEnd == o.noEnd
}

// endsAttachment ends the attachment of g, attached before its change (before), when the change resolved it by its own
// Alerts (C-37.FR-6): the system resolves it as any other (C-09.FR-3), and it lives on its own from then on. It returns
// the main Alert Group, which then records alert_group_detached, 0 when the attachment goes on or ended otherwise —
// the endings of following clear it themselves.
func endsAttachment(g *Group, before followState) int64 {
	if before.attachedTo == 0 || g.AttachedToID == nil || g.Status != StatusResolved || before.status == StatusResolved {
		return 0
	}
	main := *g.AttachedToID
	g.AttachedToID = nil
	return main
}

// follow applies the change of the main Alert Group m, whose state before it was before, to the Alert Groups attached
// to it, after the change was recorded and saved, in its transaction (C-37.FR-3, FR-5, FR-6), when it changed m's
// status, Owner, Snooze end or title. They are read under m's lock, which every Attach and Detach of one takes first,
// and locked after it by id. While m is not resolved each takes its new status (followChange); resolved by a person,
// each is resolved with it (resolvedWith); resolved by the system, each, which still has firing Alerts, is detached
// (detachedBySystem) and m records alert_group_detached for them. The entries of following name the person behind the
// change, actor, when a User or a Service account made it (causedBy). An Alert Group attached itself, one created by
// the change, one that was resolved — a resolve ended every attachment to it — and a change that left that state as it
// was have nothing to follow, and read nothing.
func (d *dispatcher) follow(ctx context.Context, q Queries, m *Group, before followState, c *change, actor Actor,
	after *committed) error {
	same := before.same(followStateOf(m))
	if before.attachedTo != 0 || m.AttachedToID != nil || before.status == "" || before.status == StatusResolved ||
		(same && before.title == m.Title) {
		return nil
	}
	ids, err := q.ListAttachedGroups(ctx, dbgen.ListAttachedGroupsParams{OrgID: d.orgID, ID: m.ID})
	if err != nil {
		return fmt.Errorf("list the alert groups attached to alert group #%d: %w", m.Number, err)
	}
	if len(ids) == 0 {
		return nil
	}
	locked, err := lock(ctx, q, d.orgID, ids)
	if err != nil {
		return err
	}
	if same {
		// Only the title changed. Refresh the lines without recording a status change (C-37.FR-10).
		var lines []*Group
		for _, id := range ids {
			if g := locked[id]; g != nil && followsMain(g, m) == nil {
				lines = append(lines, g)
			}
		}
		return d.rerenderQuietly(ctx, q, lines, after)
	}
	reason, now, cause := mainReason(c, m), d.clock.Now().UTC(), causedBy(actor)
	var detached []int64
	for _, id := range slices.Sorted(slices.Values(ids)) {
		g := locked[id]
		if g == nil {
			continue
		}
		var t transition
		switch {
		case m.Status != StatusResolved:
			t = &followChange{main: m, reason: reason, cause: cause, now: now}
		case m.ResolvedByKind != nil && *m.ResolvedByKind == ResolvedByUser:
			r, err := q.GetRoutePolicy(ctx, dbgen.GetRoutePolicyParams{OrgID: d.orgID, ID: g.RouteID})
			if err != nil {
				return fmt.Errorf("read route %d: %w", g.RouteID, err)
			}
			t = resolvedWith{main: m, reason: reason, cause: cause, now: now, grace: seconds(r.GracePeriodSeconds),
				orgID: d.orgID}
		default:
			t = detachedBySystem{main: m, now: now}
		}
		seq := g.EventSeq
		err := d.dispatch(ctx, q, g, System, t, after)
		if errors.Is(err, errNotDue) {
			continue
		}
		if err != nil {
			return err
		}
		if g.EventSeq != seq {
			// It took the change: the answer to the press of a Command says so (C-37.FR-11).
			followedOne(ctx)
		}
		if _, ok := t.(detachedBySystem); ok {
			detached = append(detached, g.ID)
		}
	}
	if len(detached) == 0 {
		return nil
	}
	return d.dispatch(ctx, q, m, System, pairEntry{event: EventAlertGroupDetached, system: SystemAlertGroupDetached,
		others: detached}, after)
}

// recordDetached records alert_group_detached on the main Alert Group main for the Alert Groups others, whose
// attachment ended without following: they resolved by their own Alerts (endsAttachment). It is locked through lock,
// which holds it already where grouping locked it with them; one gone meanwhile records nothing.
func (d *dispatcher) recordDetached(ctx context.Context, q Queries, main int64, others []int64,
	after *committed) error {
	locked, err := lock(ctx, q, d.orgID, []int64{main})
	if err != nil {
		return err
	}
	m := locked[main]
	if m == nil {
		return nil
	}
	return d.dispatch(ctx, q, m, System, pairEntry{event: EventAlertGroupDetached, system: SystemAlertGroupDetached,
		others: others}, after)
}

// causedBy is the person behind a change made by actor, whom status_followed names (C-37.FR-5, FR-6): the User or the
// Service account of a Command, a Personal access token acting as its User; nobody for a change the system made, whose
// reason the entry carries.
func causedBy(actor Actor) audit.Actor {
	switch actor.Person.Kind {
	case audit.ActorUser, audit.ActorServiceAccount:
		return audit.Actor{Kind: actor.Person.Kind, ID: actor.Person.ID, PublicID: actor.Person.PublicID}
	case audit.ActorSystem, audit.ActorBootstrap, audit.ActorCLI:
	}
	return audit.Actor{}
}

// A status_followed entry needs the cause even when the main Alert Group's own event names it (C-37.FR-5).
const (
	reasonSnoozeEnded   = "Snooze ended"
	reasonUrgencyRaised = "Became Urgent"
)

// mainReason takes the entry that actually changed status. A later Quiet urgency_raised can have the same
// destination status as the alerts_added that removed the acknowledgement, without causing the change.
func mainReason(c *change, m *Group) string {
	for i := len(c.entries) - 1; i >= 0; i-- {
		e := c.entries[i]
		if e.From == "" || e.From == e.To || e.To != m.Status {
			continue
		}
		switch e.Event {
		case EventSnoozeEnded:
			return reasonSnoozeEnded
		case EventUrgencyRaised:
			return reasonUrgencyRaised
		default:
			return e.Reason
		}
	}
	return ""
}

// followsMain is the precondition of the transitions of following: the Alert Group is still attached to main and
// open; any other is not due.
func followsMain(g, main *Group) error {
	if g.AttachedToID == nil || *g.AttachedToID != main.ID || g.Status == StatusResolved {
		return errNotDue
	}
	return nil
}

// followChange is the change by which an Alert Group attached to main takes main's new status with its Owner and
// Snooze end (C-37.FR-5), as Attach takes them (takeStatus): a system transition recorded as status_followed, Quiet
// as every event of an attached Alert Group, naming main, the Owner after it, the Owner it lost, the person behind
// main's change, cause, and reason, the reason of a change the system made. It starts no chain, ack timeout, Reminder
// or end of a Snooze of its own (change.follows); what leaving a status stops still stops, and its Assignees are
// cleared and Unclaimed ends as its status leaves firing. An Alert Group that already has main's state records nothing.
type followChange struct {
	main   *Group
	reason string
	cause  audit.Actor
	now    time.Time
}

func (t *followChange) precondition(g *Group) error { return followsMain(g, t.main) }

func (t *followChange) apply(_ context.Context, _ Queries, g *Group, c *change) error {
	before, from := followStateOf(g), g.Status
	lost := takeStatus(g, t.main, t.now)
	if before.same(followStateOf(g)) {
		return nil
	}
	c.follows, c.noChains, c.reason = true, true, string(EventStatusFollowed)
	c.add(entry{Event: EventStatusFollowed, From: from, To: g.Status, OwnerUserID: g.OwnerUserID, PreviousOwner: lost,
		SnoozeUntil: g.SnoozeUntil, Reason: t.reason, Other: ptr(t.main.ID), CausedBy: t.cause})
	return nil
}

// resolvedWith is the resolve of an Alert Group attached to main, which a person resolved (C-37.FR-6): resolved with
// the same resolver, recorded as status_followed naming that person, cause, the attachment ended and resolved_with_id
// set to main; while Alerts still fire in it, the Grace period of its own Route starts (C-09.FR-5), after which they
// are grouped again as after any manual resolve.
type resolvedWith struct {
	main   *Group
	reason string
	cause  audit.Actor
	now    time.Time
	grace  time.Duration
	orgID  int64
}

func (t resolvedWith) precondition(g *Group) error { return followsMain(g, t.main) }

func (t resolvedWith) apply(ctx context.Context, q Queries, g *Group, c *change) error {
	m, from, previous := t.main, g.Status, g.OwnerUserID
	clearSnooze(g)
	g.Status, g.OwnerUserID, g.AcknowledgedAt = StatusResolved, nil, nil
	g.ResolvedAt, g.ResolvedByKind = ptr(t.now), ptr(ResolvedByUser)
	g.ResolvedByUserID, g.ResolvedByServiceAccount = copyID(m.ResolvedByUserID), copyID(m.ResolvedByServiceAccount)
	g.ResolveReason, g.ResolveReasonText, g.ReopenDeadline, g.Prior = nil, nil, nil, nil
	if g.FiringCount > 0 {
		deadline := t.now.Add(t.grace)
		g.GraceDeadline = &deadline
		if err := setTimer(ctx, q, t.orgID, g.ID, TimerGracePeriodEnd, deadline, t.now); err != nil {
			return err
		}
	}
	g.AttachedToID, g.ResolvedWithID = nil, ptr(m.ID)
	c.follows, c.noChains, c.reason = true, true, string(EventStatusFollowed)
	c.add(entry{Event: EventStatusFollowed, From: from, To: StatusResolved, Reason: t.reason, Other: ptr(m.ID),
		PreviousOwner: previous, CausedBy: t.cause})
	return nil
}

// detachedBySystem is the Detach by the system of an Alert Group attached to main, which the system resolved
// (C-37.FR-6): it still has firing Alerts, since one whose Alerts are gone resolved already, and lives on its own as
// after a Detach, with the status, Owner and Snooze end it followed last (C-37.FR-8), recording detached with the
// reason "#{M} resolved by itself"; main records alert_group_detached for it (follow). Firing, its chain starts at
// step 1, or its ack timeout where no chain applies, as after any Detach (livesOnItsOwn).
type detachedBySystem struct {
	main *Group
	now  time.Time
}

func (t detachedBySystem) precondition(g *Group) error { return followsMain(g, t.main) }

func (t detachedBySystem) apply(_ context.Context, _ Queries, g *Group, c *change) error {
	livesOnItsOwn(g, t.now, c)
	c.add(entry{Event: EventDetached, From: g.Status, To: g.Status, OwnerUserID: g.OwnerUserID,
		SnoozeUntil: g.SnoozeUntil, Reason: ReasonMainResolved(t.main.Number), Other: ptr(t.main.ID)})
	return nil
}

// ReasonMainResolved is the reason of the detached that the system records when the main Alert Group #number resolved
// by itself (C-37.FR-6).
func ReasonMainResolved(number int64) string {
	return fmt.Sprintf("#%d resolved by itself", number)
}
