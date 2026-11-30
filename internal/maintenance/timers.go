// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package maintenance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/maintenance/dbgen"
	"github.com/muster-io/muster/internal/timers"
	timersdb "github.com/muster-io/muster/internal/timers/dbgen"
)

// The timer kinds of the start and the end of a window, whose subject is the window (schema.md §4.10): the timer
// worker of any replica claims them on the business clock and hands them to FireStart and FireEnd.
const (
	TimerStart = "maintenance_window_start"
	TimerEnd   = "maintenance_window_end"
)

// The kinds of the work rows of open_group_updates that the moments of a window leave for the Alert Groups it covers
// (C-34.FR-16, schema.md §5): a keep_back row at its start, a release row at its end, its early close, a change that
// can only release and the deletion of its object, each with its cause.
const (
	UpdateKeepBack = "maintenance_window_keep_back"
	UpdateRelease  = "maintenance_window_release"
)

// The causes of a release row.
const (
	CauseEnded   = "window_ended"
	CauseClosed  = "window_closed"
	CauseChanged = "window_changed"
	CauseDeleted = "window_deleted"
)

// The channels the moments wake the workers of every replica on: the timer workers after a timer of a window was set,
// the open Alert Group update workers after a work row was inserted.
const (
	TimersChannel           = "muster_timers"
	OpenGroupUpdatesChannel = "muster_open_group_updates"
)

// RetentionBatch is the most windows one delete of the retention of ended windows removes.
const RetentionBatch = 1000

// FireStart is the handler of the timer maintenance_window_start (a timers.Handler). In the timer's transaction tx it
// locks the window and, only while the window is active at the business clock and its release is not queued, inserts
// one row maintenance_window_keep_back with a NOTIFY (C-34.FR-1, FR-16). A timer of a window moved, closed or deleted
// meanwhile, or of another Organization, changes nothing.
func (s *Service) FireStart(ctx context.Context, tx timersdb.DBTX, orgID int64, t timers.Timer) (
	func(context.Context), error) {
	q := s.store.On(tx)
	w, now, ok, err := s.lockForTimer(ctx, q, orgID, t)
	if err != nil || !ok || w.ReleasedAt.Valid || StateAt(w.StartsAt, w.EndsAt, w.ClosedAt.Valid, now) != StateActive {
		return nil, err
	}
	return nil, s.queue(ctx, q, w.ID, UpdateKeepBack, "", now)
}

// FireEnd is the handler of the timer maintenance_window_end (a timers.Handler). In the timer's transaction tx it locks
// the window FOR UPDATE and, once the window has ended at the business clock and while its release is not queued,
// stamps released_at under that lock, removes its timers and inserts one row maintenance_window_release with the cause
// window_ended and a NOTIFY (C-34.FR-16). A timer of a window moved, closed or deleted meanwhile, or of another
// Organization, changes nothing.
func (s *Service) FireEnd(ctx context.Context, tx timersdb.DBTX, orgID int64, t timers.Timer) (
	func(context.Context), error) {
	q := s.store.On(tx)
	w, now, ok, err := s.lockForTimer(ctx, q, orgID, t)
	if err != nil || !ok || w.ReleasedAt.Valid || StateAt(w.StartsAt, w.EndsAt, w.ClosedAt.Valid, now) != StateEnded {
		return nil, err
	}
	return nil, s.release(ctx, q, w.ID, now, CauseEnded)
}

// lockForTimer locks the window of the timer t FOR UPDATE and reads it with the business clock's now, taken once the
// lock is held; false when the timer is of another Organization or its window is gone.
func (s *Service) lockForTimer(ctx context.Context, q Queries, orgID int64, t timers.Timer) (
	dbgen.LockWindowByIDRow, time.Time, bool, error) {
	if orgID != s.orgID || t.MaintenanceWindowID == nil {
		return dbgen.LockWindowByIDRow{}, time.Time{}, false, nil
	}
	w, err := q.LockWindowByID(ctx, dbgen.LockWindowByIDParams{OrgID: s.orgID, ID: *t.MaintenanceWindowID})
	if errors.Is(err, pgx.ErrNoRows) {
		return dbgen.LockWindowByIDRow{}, time.Time{}, false, nil
	}
	if err != nil {
		return dbgen.LockWindowByIDRow{}, time.Time{}, false, fmt.Errorf("lock the maintenance window %d of the %s "+
			"timer: %w", *t.MaintenanceWindowID, t.Kind, err)
	}
	return w, s.now(), true, nil
}

// setTimers sets the timers of the window w in the transaction of its change, due at its start and its end on the
// business clock, and wakes the timer workers: the start only while withStart, that is for a window created or
// changed while planned; an active window moves its end alone. A start that is now is due at once.
func (s *Service) setTimers(ctx context.Context, q Queries, w Window, withStart bool, now time.Time) error {
	set := func(kind string, deadline time.Time) error {
		if err := q.SetWindowTimer(ctx, dbgen.SetWindowTimerParams{OrgID: s.orgID, MaintenanceWindowID: w.ID,
			Kind: kind, Deadline: deadline, Now: now}); err != nil {
			return fmt.Errorf("set the %s timer of the maintenance window %s: %w", kind, w.PublicID, err)
		}
		return nil
	}
	if withStart {
		if err := set(TimerStart, w.Start); err != nil {
			return err
		}
	}
	if err := set(TimerEnd, w.End); err != nil {
		return err
	}
	if err := q.NotifyWorkers(ctx, TimersChannel); err != nil {
		return fmt.Errorf("wake the timer workers: %w", err)
	}
	return nil
}

// release queues the release of the window id, which the caller locked FOR UPDATE: under that lock and in the caller's
// transaction it stamps released_at, removes the window's timers and inserts its release row of cause (C-34.FR-16).
func (s *Service) release(ctx context.Context, q Queries, id int64, now time.Time, cause string) error {
	if err := q.ReleaseWindow(ctx, dbgen.ReleaseWindowParams{OrgID: s.orgID, ID: id, Now: now}); err != nil {
		return fmt.Errorf("release the maintenance window %d: %w", id, err)
	}
	if err := q.DeleteWindowTimers(ctx, dbgen.DeleteWindowTimersParams{OrgID: s.orgID,
		MaintenanceWindowID: id}); err != nil {
		return fmt.Errorf("remove the timers of the maintenance window %d: %w", id, err)
	}
	return s.queue(ctx, q, id, UpdateRelease, cause, now)
}

// queue inserts the work row of kind for the window id, with cause for a release row, unless one of the window, kind
// and cause still waits, and wakes the open Alert Group update workers of every replica once the transaction commits.
func (s *Service) queue(ctx context.Context, q Queries, id int64, kind, cause string, now time.Time) error {
	p := dbgen.InsertWindowUpdateParams{OrgID: s.orgID, Kind: kind, MaintenanceWindowID: id, RequestedAt: now}
	if cause != "" {
		p.Cause = pgtype.Text{String: cause, Valid: true}
	}
	if err := q.InsertWindowUpdate(ctx, p); err != nil {
		return fmt.Errorf("queue the %s row of the maintenance window %d: %w", kind, id, err)
	}
	if err := q.NotifyWorkers(ctx, OpenGroupUpdatesChannel); err != nil {
		return fmt.Errorf("wake the open alert group update workers: %w", err)
	}
	return nil
}

// closeEarly closes the active window before at now, which the caller locked FOR UPDATE: its end and closed_at become
// now, so it reads ended at once, and the release of what it kept back is queued with cause under the same lock.
func (s *Service) closeEarly(ctx context.Context, q Queries, before Window, now time.Time, cause string) (Window,
	error) {
	next := before
	next.End, next.ClosedAt = now, &now
	// A window opened from now and closed at the same business time still ends after it starts.
	if !next.End.After(next.Start) {
		next.End = next.Start.Add(time.Microsecond)
	}
	closed, err := s.write(ctx, q, before, next, now)
	if err != nil {
		return Window{}, err
	}
	return closed, s.release(ctx, q, closed.ID, now, cause)
}

// CloseOnDelete is the cascade of the deletion of the object objectID of objectType, an Integration, a Route or a
// Team of the Organization orgID, in the transaction tx of that deletion (C-34.FR-3, FR-5): it locks the object's
// windows that have not ended, in id order, closes each active one as an early close does, with the release row
// window_deleted, and deletes each planned one with its timers; each is recorded in the Audit log with a before/after
// diff, the actor and the Transport of the deletion in r. An ended window stays. The owning domain locks the object
// before, so that a window created meanwhile either is seen here or finds the object deleted.
func (s *Service) CloseOnDelete(ctx context.Context, tx DBTX, orgID int64, objectType string, objectID int64,
	r Requester) error {
	if orgID != s.orgID {
		return fmt.Errorf("the maintenance windows of organization %d are kept by another service", orgID)
	}
	q := s.store.On(tx)
	now := s.now()
	ids, err := s.lockObjectWindows(ctx, q, objectType, objectID, now)
	if err != nil {
		return fmt.Errorf("lock the maintenance windows of the %s %d: %w", objectType, objectID, err)
	}
	for _, id := range ids {
		before, err := s.get(ctx, q, id, now)
		if err != nil {
			return err
		}
		switch before.State {
		case StateActive:
			closed, err := s.closeEarly(ctx, q, before, now, CauseDeleted)
			if err != nil {
				return err
			}
			if err := s.record(ctx, q, r, ActionUpdated, closed, audit.Diff(viewOf(before), viewOf(closed))); err != nil {
				return err
			}
		case StatePlanned:
			if err := q.DeleteWindow(ctx, dbgen.DeleteWindowParams{OrgID: s.orgID, ID: before.ID}); err != nil {
				return fmt.Errorf("delete the maintenance window %s: %w", before.PublicID, err)
			}
			if err := s.record(ctx, q, r, ActionDeleted, before, deleted(viewOf(before))); err != nil {
				return err
			}
		}
	}
	return nil
}

// lockObjectWindows locks the windows of the object objectID of objectType that have not ended at now, with the query
// of that type, so that the index of its object column serves the read.
func (s *Service) lockObjectWindows(ctx context.Context, q Queries, objectType string, objectID int64,
	now time.Time) ([]string, error) {
	switch objectType {
	case ObjectIntegration:
		return q.LockIntegrationWindows(ctx, dbgen.LockIntegrationWindowsParams{OrgID: s.orgID, ObjectID: objectID,
			Now: now})
	case ObjectRoute:
		return q.LockRouteWindows(ctx, dbgen.LockRouteWindowsParams{OrgID: s.orgID, ObjectID: objectID, Now: now})
	case ObjectTeam:
		return q.LockTeamWindows(ctx, dbgen.LockTeamWindowsParams{OrgID: s.orgID, ObjectID: objectID, Now: now})
	}
	return nil, fmt.Errorf("an object of the unknown type %q", objectType)
}

// PruneEnded deletes, in batches of at most RetentionBatch, the windows of the Organization that ended
// retention.audit_log before now, on the business clock, and whose release is done — released_at set and no work row
// waiting — with their timers (C-34.FR-3), until a batch comes back short, and returns how many it deleted. A window
// whose release still waits stays until a later run. Running it twice deletes nothing more.
func (s *Service) PruneEnded(ctx context.Context, now time.Time) (int64, error) {
	days, err := s.store.GetRetentionAuditLogDays(ctx, s.orgID)
	if err != nil {
		return 0, fmt.Errorf("read retention.audit_log: %w", err)
	}
	cutoff := now.UTC().Add(-time.Duration(days) * 24 * time.Hour)
	var total int64
	for {
		n, err := s.store.DeleteEndedWindows(ctx, dbgen.DeleteEndedWindowsParams{OrgID: s.orgID, Cutoff: cutoff,
			BatchSize: RetentionBatch})
		total += n
		if err != nil {
			return total, fmt.Errorf("delete the ended maintenance windows: %w", err)
		}
		if n < RetentionBatch {
			return total, nil
		}
	}
}
