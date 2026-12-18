// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/publicid"
)

// AttachMax is alert_group.attach_max: the most Alert Groups attached to one main Alert Group (C-37.FR-16), so that a
// Command on it, which changes each attached one in its transaction, changes a bounded number of Alert Groups.
const AttachMax = 100

// ErrAttachmentUpgradeInProgress blocks Attach while a live or draining replica can resolve a main Alert Group without
// resolving its attached Alert Groups (NFR-11, C-37.FR-6).
var ErrAttachmentUpgradeInProgress = errors.New("a live or draining replica does not support attachments")

// CodeAttachmentUpgradeInProgress is the conflict code for ErrAttachmentUpgradeInProgress.
const CodeAttachmentUpgradeInProgress = "attachment_upgrade_in_progress"

// attachQueries are the queries of Attach and Detach.
type attachQueries interface {
	AttachmentUpgradeInProgress(ctx context.Context, liveSince time.Time) (bool, error)
	CountAttachedGroups(ctx context.Context, arg dbgen.CountAttachedGroupsParams) (int64, error)
	PeekAttachedTo(ctx context.Context, arg dbgen.PeekAttachedToParams) (int64, error)
	ListAttachedGroups(ctx context.Context, arg dbgen.ListAttachedGroupsParams) ([]int64, error)
}

// The SQLSTATE of a transaction PostgreSQL ended to break a deadlock and the bound on attempts for transactions
// that can deadlock on a pair of Alert Groups (C-37.FR-3).
const (
	deadlockDetected = "40P01"
	pairAttempts     = 3
)

// errMainChanged is a Detach that found the Alert Group attached to another main Alert Group than the one it locked
// first: it runs again from its unlocked read.
var errMainChanged = errors.New("the alert group was attached to another main alert group meanwhile")

// errOwnerChanged makes Attach read the main Alert Group again to lock its new Owner before either Alert Group.
var errOwnerChanged = errors.New("the owner of the main alert group changed meanwhile")

// Attach is the Command Attach (C-37.FR-1 to FR-4, FR-16): the Alert Group publicID is attached to the main Alert Group
// mainPublicID and takes its status with its Owner and Snooze end. A main Alert Group that does not exist in the
// Organization is ErrNotFound; otherwise the first refusal of C-37.FR-2 that applies, in its order. The main Alert
// Group is locked first and then the Alert Group (C-37.FR-3), so that every Command on the main Alert Group, which
// changes its attached ones after it, is serialized with the Attach; two Attaches that cross lock the pair in opposite
// orders, and the one PostgreSQL ends to break the deadlock runs again and is refused by the other's commit.
func (s *Service) Attach(ctx context.Context, c Caller, publicID, mainPublicID string) (Result, error) {
	return s.pair(ctx, c, CommandAttach, publicID, mainPublicID)
}

// Detach is the Command Detach (C-37.FR-8): the attached Alert Group publicID lives on its own again, with the status,
// Owner and Snooze end it took last; one that is not attached is refused with not_attached. Its main Alert Group, read
// without a lock, is locked first and then the Alert Group, which is checked again.
func (s *Service) Detach(ctx context.Context, c Caller, publicID string) (Result, error) {
	return s.pair(ctx, c, CommandDetach, publicID, "")
}

// pair is the dispatcher's entry for Attach and Detach, which change two Alert Groups in one transaction: the
// Permission, then the transaction, run again after a deadlock, then the counter, the log line and the read of the
// Alert Group after it, as run does for a Command on one Alert Group.
func (s *Service) pair(ctx context.Context, c Caller, cmd Command, publicID, mainPublicID string) (Result, error) {
	if err := s.permit(ctx, c, cmd, publicID, 1); err != nil {
		return Result{}, err
	}
	if cmd == CommandAttach {
		if err := s.checkAttachmentSupport(ctx, c, publicID, 1); err != nil {
			return Result{}, err
		}
	}
	if _, err := s.runPair(ctx, c, cmd, publicID, attachMain{publicID: mainPublicID}); err != nil {
		return Result{}, err
	}
	v, err := s.Get(ctx, publicID)
	if err != nil {
		return Result{}, err
	}
	return Result{Outcome: OutcomeDone, Group: v}, nil
}

// checkAttachmentSupport runs once per request after the Permission check, before any item or retry.
func (s *Service) checkAttachmentSupport(ctx context.Context, c Caller, group string, n int) error {
	upgrading, err := s.store.AttachmentUpgradeInProgress(ctx, s.real.Now().Add(-keyring.LiveExpiry))
	if err != nil {
		return fmt.Errorf("check the live replicas for attachment support: %w", err)
	}
	if upgrading {
		s.refused(ctx, c, CommandAttach, group, CodeAttachmentUpgradeInProgress, n)
		return ErrAttachmentUpgradeInProgress
	}
	return nil
}

// attachMain names the main Alert Group by public_id for a single Attach. A bulk Attach resolves it once before
// the items and keeps its id and candidate Owner across them. Detach discovers the main Alert Group itself.
type attachMain struct {
	publicID string
	bulk     *dbgen.GetGroupIDRow
}

// runPair runs Attach or Detach after its Permission, for pair and for each item of a bulk Attach (C-37.FR-13): the
// transaction, run again after a deadlock, then the counter and the log line. It returns the #N of the Alert Group,
// 0 when there is none.
func (s *Service) runPair(ctx context.Context, c Caller, cmd Command, publicID string, main attachMain) (int64, error) {
	var (
		after  committed
		number int64
		err    error
	)
	for attempt := 1; ; attempt++ {
		after, number, err = s.transactPair(ctx, c, cmd, publicID, main)
		if !runsAgain(err) || attempt == pairAttempts {
			break
		}
	}
	if r, ok := errors.AsType[*RefusedError](err); ok {
		s.refused(ctx, c, cmd, publicID, r.Code, 1)
		return number, err
	}
	// An Alert Group that is not found, and a run that still deadlocked or found the main Alert Group changed after the
	// last attempt, count as failed; the latter stays an error of the server, as other failures of a Command do.
	if errors.Is(err, ErrNotFound) || runsAgain(err) {
		metrics.Commands.With(string(cmd), string(c.Transport), "failed").Inc()
	}
	if err != nil {
		return 0, err
	}
	after.run(ctx)
	metrics.Commands.With(string(cmd), string(c.Transport), string(OutcomeDone)).Inc()
	s.log.Log(ctx, logging.CommandExecuted, logging.F("command", string(cmd)), logging.F("group", publicID),
		logging.F("actor", c.Actor.PublicID), logging.F("transport", string(c.Transport)),
		logging.F("outcome", string(OutcomeDone)))
	return number, nil
}

// runsAgain reports an end of the transaction of Attach or Detach that a new run may get past: a deadlock PostgreSQL
// broke, a change of Owner during Attach or a change of main Alert Group during Detach.
func runsAgain(err error) bool {
	return errors.Is(err, errMainChanged) || errors.Is(err, errOwnerChanged) || deadlocked(err)
}

// deadlocked reports a transaction PostgreSQL ended to break a deadlock (C-37.FR-3).
func deadlocked(err error) bool {
	pe, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pe.Code == deadlockDetected
}

// transactPair locks both Alert Groups in the order of C-37.FR-3 and dispatches the change of each. Each attempt
// returns its own item number and work to run after commit.
func (s *Service) transactPair(ctx context.Context, c Caller, cmd Command, publicID string, target attachMain) (
	committed, int64, error) {
	key, err := publicid.Parse(publicid.AlertGroup, publicID)
	if err != nil {
		return nil, 0, ErrNotFound
	}
	var mainKey string
	if cmd == CommandAttach && target.bulk == nil {
		if mainKey, err = publicid.Parse(publicid.AlertGroup, target.publicID); err != nil {
			return nil, 0, ErrNotFound
		}
	}
	var after committed
	var number int64
	err = s.store.InTx(ctx, func(q Queries) error {
		after, number = nil, 0
		ctx := withHeld(ctx, nil)
		row, err := s.lookupGroup(ctx, q, key)
		if err != nil {
			return err
		}
		if cmd == CommandDetach {
			return s.detach(ctx, q, c, row.ID, &after, &number)
		}
		if target.bulk != nil {
			return s.attach(ctx, q, c, row.ID, target.bulk, &after, &number)
		}
		main, err := s.lookupGroup(ctx, q, mainKey)
		if err != nil {
			return err
		}
		return s.attach(ctx, q, c, row.ID, &main, &after, &number)
	})
	return after, number, err
}

// lookupGroup reads an Alert Group's id and candidate Owner without a lock, ErrNotFound when there is none.
func (s *Service) lookupGroup(ctx context.Context, q Queries, key string) (dbgen.GetGroupIDRow, error) {
	row, err := q.GetGroupID(ctx, dbgen.GetGroupIDParams{OrgID: s.orgID, PublicID: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return row, ErrNotFound
	}
	if err != nil {
		return row, fmt.Errorf("read alert group %s: %w", key, err)
	}
	return row, nil
}

// lockOne locks the Alert Group id, ErrNotFound when it is gone.
func (s *Service) lockOne(ctx context.Context, q Queries, id int64) (*Group, error) {
	locked, err := lock(ctx, q, s.orgID, []int64{id})
	if err != nil {
		return nil, err
	}
	g := locked[id]
	if g == nil {
		return nil, ErrNotFound
	}
	return g, nil
}

// attached counts the Alert Groups attached to the Alert Group id.
func (s *Service) attached(ctx context.Context, q Queries, id int64) (int64, error) {
	n, err := q.CountAttachedGroups(ctx, dbgen.CountAttachedGroupsParams{OrgID: s.orgID, ID: id})
	if err != nil {
		return 0, fmt.Errorf("count the alert groups attached to alert group %d: %w", id, err)
	}
	return n, nil
}

// attach attaches the Alert Group id to the main Alert Group main: the main Alert Group locked first, then the Alert
// Group, the refusals checked on both, then attached recorded on the Alert Group, with the Audit log entry, and
// alert_group_attached on the main Alert Group, both by the caller. The limit is the Service's alert_group.attach_max
// as it is when the Attach runs.
func (s *Service) attach(ctx context.Context, q Queries, c Caller, id int64, main *dbgen.GetGroupIDRow,
	after *committed, number *int64) error {
	// A Snooze can name a User or Service account in the footer. As in SettlePage, a rename or an Account link
	// change must list the newly attached Alert Group or finish its batch before we render it (C-12.FR-12).
	if err := q.ShareTeamEvaluation(ctx, dbgen.ShareTeamEvaluationParams{LockClass: db.TeamEvaluationLockClass,
		OrgID: s.orgID}); err != nil {
		return fmt.Errorf("wait for the open alert group updates in flight: %w", err)
	}
	// Disable and Delete lock the User before listing the Alert Groups they own. They must either find the new
	// acknowledgement or release the Owner before we take the main Alert Group's status (C-03.FR-13).
	active := true
	if main.OwnerUserID.Valid {
		var err error
		active, err = s.lockActive(ctx, q, main.OwnerUserID.Int64)
		if err != nil {
			return err
		}
	}
	m, err := s.lockOne(ctx, q, main.ID)
	if err != nil {
		return err
	}
	// Keep the Owner seen under the lock as the candidate for the next attempt or bulk item. Each transaction
	// must still lock that User before the pair and check the Owner again.
	owner := nullInt(m.OwnerUserID)
	ownerChanged := !active || main.OwnerUserID != owner
	main.OwnerUserID = owner
	if id == main.ID {
		*number = m.Number
		return refusal(CodeAttachToItself)
	}
	g, err := s.lockOne(ctx, q, id)
	if err != nil {
		return err
	}
	*number = g.Number
	t := &attachTo{main: m, limit: s.attachMax, now: s.clock.Now().UTC(), ownerChanged: ownerChanged}
	if t.attachedToGroup, err = s.attached(ctx, q, g.ID); err != nil {
		return err
	}
	if t.attachedToMain, err = s.attached(ctx, q, m.ID); err != nil {
		return err
	}
	if m.AttachedToID != nil {
		r, err := q.GetGroupRef(ctx, dbgen.GetGroupRefParams{OrgID: s.orgID, ID: *m.AttachedToID})
		if err != nil {
			return fmt.Errorf("read the main alert group of #%d: %w", m.Number, err)
		}
		t.mainOfMain = &GroupRef{PublicID: r.PublicID, Number: r.Number}
	}
	if err := s.d.dispatch(ctx, q, g, c.actor(), t, after); err != nil {
		return err
	}
	return s.d.dispatch(ctx, q, m, c.actor(), pairEntry{event: EventAlertGroupAttached,
		system: SystemAlertGroupAttached, others: []int64{g.ID}}, after)
}

// detach detaches the Alert Group id from its main Alert Group: that one, read without a lock, locked first, then the
// Alert Group, checked again; detached recorded on the Alert Group, with the Audit log entry, and alert_group_detached
// on the main Alert Group, both by the caller.
func (s *Service) detach(ctx context.Context, q Queries, c Caller, id int64, after *committed, number *int64) error {
	mainID, err := q.PeekAttachedTo(ctx, dbgen.PeekAttachedToParams{OrgID: s.orgID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("read the main alert group of alert group %d: %w", id, err)
	}
	var m *Group
	if mainID != 0 {
		locked, err := lock(ctx, q, s.orgID, []int64{mainID})
		if err != nil {
			return err
		}
		m = locked[mainID]
	}
	g, err := s.lockOne(ctx, q, id)
	if err != nil {
		return err
	}
	*number = g.Number
	if g.AttachedToID != nil && (m == nil || *g.AttachedToID != m.ID) {
		return errMainChanged
	}
	if err := s.d.dispatch(ctx, q, g, c.actor(), detachFrom{main: m, now: s.clock.Now().UTC()}, after); err != nil {
		return err
	}
	return s.d.dispatch(ctx, q, m, c.actor(), pairEntry{event: EventAlertGroupDetached,
		system: SystemAlertGroupDetached, others: []int64{g.ID}}, after)
}

// attachTo is Attach of the locked Alert Group to the locked main Alert Group main: its refusals in the order of
// C-37.FR-2 — with the Alert Groups attached to it, attachedToGroup, those attached to the main Alert Group,
// attachedToMain, against limit, and the main Alert Group of an attached main Alert Group, mainOfMain — and the
// transition, which takes the main Alert Group's status at now.
type attachTo struct {
	main            *Group
	ownerChanged    bool
	attachedToGroup int64
	attachedToMain  int64
	limit           int64
	mainOfMain      *GroupRef
	now             time.Time
}

func (t *attachTo) precondition(g *Group) error {
	m := t.main
	switch {
	case g.Status == StatusResolved:
		return refusal(CodeAlreadyResolved)
	case g.AttachedToID != nil:
		return refusal(CodeAlreadyAttached)
	case t.attachedToGroup > 0:
		return refusal(CodeHasAttachedGroups)
	case m.Status == StatusResolved:
		return refusal(CodeMainResolved)
	case m.AttachedToID != nil:
		r := &RefusedError{Code: CodeMainIsAttached, Related: t.mainOfMain,
			Message: fmt.Sprintf("#%d is attached to a main Alert Group itself", m.Number)}
		if t.mainOfMain != nil {
			r.Message = fmt.Sprintf("#%d is attached to #%d itself; attach to #%d instead", m.Number,
				t.mainOfMain.Number, t.mainOfMain.Number)
		}
		return r
	case t.attachedToMain >= t.limit:
		return &RefusedError{Code: CodeAttachLimitReached,
			Message: fmt.Sprintf("#%d has %d attached Alert Groups, as many as alert_group.attach_max allows",
				m.Number, t.attachedToMain)}
	case t.ownerChanged:
		// Only an Attach that would otherwise succeed needs the Owner. Preserve the refusals of C-37.FR-2.
		return errOwnerChanged
	}
	return nil
}

// apply makes the Alert Group take the main Alert Group's status with its Owner and Snooze end, through the fields
// Acknowledge, a Takeover and Snooze set, even when that ends its own acknowledgement or Snooze (C-37.FR-4); an
// acknowledged status taken sets its first acknowledgement, when it has none, to the main Alert Group's Owner
// (C-09.FR-27, journal D764). The dispatcher clears its Assignees and ends Unclaimed when it stops being firing; it
// stops its chains, ack timeout, Reminders and end of its Snooze, since it is attached now (timerState.attached), and
// gives it the main Alert Group's keeping back (keepBackWith, C-37.FR-7).
func (t *attachTo) apply(_ context.Context, _ Queries, g *Group, c *change) error {
	m := t.main
	from := g.Status
	lost := takeStatus(g, m, t.now)
	c.add(entry{Event: EventAttached, From: from, To: g.Status, OwnerUserID: g.OwnerUserID, PreviousOwner: lost,
		SnoozeUntil: g.SnoozeUntil, Other: &m.ID})
	g.AttachedToID = ptr(m.ID)
	c.action, c.details, c.keepBackWith = ActionAttached, mainDetails(m), m
	return nil
}

// takeStatus makes the Alert Group g take the status of its main Alert Group m, which is not resolved, with its Owner
// and Snooze end, at now, through the fields Acknowledge, a Takeover and Snooze set, even when that ends its own
// acknowledgement or Snooze: Attach (C-37.FR-4) and following (C-37.FR-5). An acknowledged status taken sets its first
// acknowledgement, when it has none, to the main Alert Group's Owner (C-09.FR-27, journal D764), and a new Owner or a
// new acknowledgement sets acknowledged_at to now. It returns the Owner g lost, if any.
func takeStatus(g, m *Group, now time.Time) *int64 {
	previous := g.OwnerUserID
	switch m.Status {
	case StatusAcknowledged:
		owner := *m.OwnerUserID
		if g.Status != StatusAcknowledged || *g.OwnerUserID != owner {
			g.AcknowledgedAt = ptr(now)
		}
		clearSnooze(g)
		g.Status, g.OwnerUserID = StatusAcknowledged, ptr(owner)
		if g.FirstAcknowledgedAt == nil {
			g.FirstAcknowledgedAt, g.FirstAcknowledgedBy = ptr(now), ptr(owner)
		}
	case StatusSnoozed:
		if g.Status != StatusSnoozed {
			g.SnoozedWhileUrgent = urgentOf(g.Severity)
		}
		g.Status, g.OwnerUserID, g.AcknowledgedAt = StatusSnoozed, nil, nil
		g.SnoozeUntil, g.SnoozeNoEnd = copyTime(m.SnoozeUntil), m.SnoozeNoEnd
		g.SnoozedByUserID, g.SnoozedByServiceAccount = copyID(m.SnoozedByUserID), copyID(m.SnoozedByServiceAccount)
	default:
		if g.Status != StatusFiring {
			clearSnooze(g)
			g.Status, g.OwnerUserID, g.AcknowledgedAt = StatusFiring, nil, nil
		}
	}
	if previous != nil && (g.OwnerUserID == nil || *g.OwnerUserID != *previous) {
		return previous
	}
	return nil
}

// detachFrom is Detach of the locked Alert Group from the locked main Alert Group main, at now: refused with
// not_attached when it is not attached; otherwise it keeps its status, Owner and Snooze end (C-37.FR-8).
type detachFrom struct {
	main *Group
	now  time.Time
}

func (detachFrom) precondition(g *Group) error {
	if g.AttachedToID == nil {
		return refusal(CodeNotAttached)
	}
	return nil
}

func (t detachFrom) apply(_ context.Context, _ Queries, g *Group, c *change) error {
	livesOnItsOwn(g, t.now, c)
	c.add(entry{Event: EventDetached, From: g.Status, To: g.Status, OwnerUserID: g.OwnerUserID,
		SnoozeUntil: g.SnoozeUntil, Other: &t.main.ID})
	c.action, c.details = ActionDetached, mainDetails(t.main)
	return nil
}

// livesOnItsOwn ends the attachment of g at now, by a person's Detach or the system's (C-37.FR-8): it keeps the status,
// Owner and Snooze end it followed last, and the dispatcher starts what that status runs as at any point where it
// becomes so — its chains over at their first step, or its ack timeout, when firing; its Reminders for the Owner from
// the Detach, which acknowledged_at names, when acknowledged; the end of its Snooze when snoozed — and decides again
// whether Maintenance windows keep it back, by its own windows (change.detached, C-34.FR-8).
func livesOnItsOwn(g *Group, now time.Time, c *change) {
	g.AttachedToID = nil
	if g.Status == StatusAcknowledged {
		g.AcknowledgedAt = ptr(now)
	}
	c.detached = true
}

// pairEntry records on the main Alert Group the event of each Alert Group attached to it or detached from it, others,
// in their order, without changing it otherwise and without an Audit log entry of its own: a Command's is on the Alert
// Group, and the system records none.
type pairEntry struct {
	event  Event
	system SystemEvent
	others []int64
}

func (pairEntry) precondition(*Group) error { return nil }

func (t pairEntry) apply(_ context.Context, _ Queries, _ *Group, c *change) error {
	for _, other := range t.others {
		c.add(entry{Event: t.event, System: t.system, Other: ptr(other)})
	}
	return nil
}

// mainDetails name the main Alert Group in the details of the Audit log entry of Attach or Detach (C-37.FR-1).
func mainDetails(m *Group) map[string]any {
	return map[string]any{"main_alert_group": m.PublicID, "main_alert_group_number": m.Number}
}

// copyTime and copyID copy what a pointer points to, so that the Alert Group never shares a field with its main one.
func copyTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	return ptr(*t)
}

func copyID(id *int64) *int64 {
	if id == nil {
		return nil
	}
	return ptr(*id)
}
