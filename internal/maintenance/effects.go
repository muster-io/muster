// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package maintenance

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/maintenance/dbgen"
)

// Effects is what the batches of a window's work rows need of the window (C-34.FR-5, FR-16, FR-22): groups declares
// the interface (groups.WindowEffects) and walks the Alert Groups, and internal/runtime wires Effects into its update
// worker, so that groups imports no maintenance (ADR-0016). It reads the window in the batch's transaction under its
// lock and, once the last batch of a row committed, logs the window's start or end.
//
// Lock order: object, then window. The deletion of an Integration locks it FOR UPDATE, those of a Route and of a Team
// FOR NO KEY UPDATE, each before it locks its windows FOR UPDATE in id order (CloseOnDelete). A batch locks the
// window's object first in the mode that meets its deletion — the Integration FOR KEY SHARE, which leaves a Snapshot's
// update of its Integration row alone, the Route and the Team FOR SHARE — and only then the window FOR SHARE. So the
// deletion of the object and the batch serialize at the object: neither holds a window of the object while it waits
// for the other, and a batch that later decides an Alert Group under another window of the same object never waits
// for a deletion that waits for the batch.
type Effects struct {
	s       *Service
	log     *logging.Logger
	queries func(DBTX) effectsQueries
}

// effectsQueries are the queries Effects runs in the batch's transaction.
type effectsQueries interface {
	GetWindowObject(ctx context.Context, arg dbgen.GetWindowObjectParams) (dbgen.GetWindowObjectRow, error)
	ShareIntegrations(ctx context.Context, arg dbgen.ShareIntegrationsParams) ([]int64, error)
	LockRoute(ctx context.Context, arg dbgen.LockRouteParams) (dbgen.LockRouteRow, error)
	LockTeam(ctx context.Context, arg dbgen.LockTeamParams) (dbgen.LockTeamRow, error)
	ShareWindows(ctx context.Context, arg dbgen.ShareWindowsParams) ([]dbgen.ShareWindowsRow, error)
}

// NewEffects returns the Effects of the windows of s, which log through log.
func NewEffects(s *Service, log *logging.Logger) *Effects {
	return &Effects{s: s, log: log, queries: func(tx DBTX) effectsQueries { return dbgen.New(tx) }}
}

// Window locks the window id in the batch's transaction tx, its object first and then the window FOR SHARE, and reads
// it at the business clock, taken once the lock is held (groups.WindowEffects): a window active at that time whose
// release was not queued keeps Alert Groups back; its updated_at is when it last changed. False when the window no
// longer exists.
func (e *Effects) Window(ctx context.Context, tx groups.DBTX, id int64) (groups.MaintenanceWindow, bool, error) {
	q := e.queries(tx)
	o, err := q.GetWindowObject(ctx, dbgen.GetWindowObjectParams{OrgID: e.s.orgID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return groups.MaintenanceWindow{}, false, nil
	}
	if err != nil {
		return groups.MaintenanceWindow{}, false, fmt.Errorf("read the maintenance window %d: %w", id, err)
	}
	if err := e.lockObject(ctx, q, o); err != nil {
		return groups.MaintenanceWindow{}, false, err
	}
	rows, err := q.ShareWindows(ctx, dbgen.ShareWindowsParams{OrgID: e.s.orgID, Ids: []int64{id}})
	if err != nil {
		return groups.MaintenanceWindow{}, false, fmt.Errorf("lock the maintenance window %s: %w", o.PublicID, err)
	}
	if len(rows) == 0 {
		return groups.MaintenanceWindow{}, false, nil
	}
	r, now := rows[0], e.s.now()
	return groups.MaintenanceWindow{ID: id, PublicID: o.PublicID, ObjectType: o.ObjectType, ObjectID: o.ObjectID,
		ObjectPublicID: o.ObjectPublicID, Released: r.ReleasedAt.Valid, UrgentPasses: r.UrgentPasses,
		Active:    !r.ReleasedAt.Valid && StateAt(r.StartsAt, r.EndsAt, r.ClosedAt.Valid, now) == StateActive,
		ChangedAt: r.UpdatedAt}, true, nil
}

// lockObject locks the object o of a window before the window, in the mode that its deletion meets (Effects). An object
// already deleted is not locked: its deletion committed and closed the window.
func (e *Effects) lockObject(ctx context.Context, q effectsQueries, o dbgen.GetWindowObjectRow) error {
	var err error
	switch o.ObjectType {
	case ObjectIntegration:
		_, err = q.ShareIntegrations(ctx, dbgen.ShareIntegrationsParams{OrgID: e.s.orgID, Ids: []int64{o.ObjectID}})
	case ObjectRoute:
		_, err = q.LockRoute(ctx, dbgen.LockRouteParams{OrgID: e.s.orgID, PublicID: o.ObjectPublicID})
	case ObjectTeam:
		_, err = q.LockTeam(ctx, dbgen.LockTeamParams{OrgID: e.s.orgID, PublicID: o.ObjectPublicID})
	default:
		return fmt.Errorf("the maintenance window %s covers an object of the unknown type %q", o.PublicID,
			o.ObjectType)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("lock the %s %s of the maintenance window %s: %w", o.ObjectType, o.ObjectPublicID,
			o.PublicID, err)
	}
	return nil
}

// Started logs maintenance_window_started for the window w with the Alert Groups its start kept back
// (groups.WindowEffects), once the last batch of its keep_back row committed.
func (e *Effects) Started(ctx context.Context, w groups.MaintenanceWindow, affected int64) {
	e.log.Log(ctx, logging.MaintenanceWindowStarted, logging.F("window", w.PublicID),
		logging.F("object_type", w.ObjectType), logging.F("object", w.ObjectPublicID),
		logging.F("affected_count", affected))
}

// Ended logs maintenance_window_ended for the window w, by cause, with the Alert Groups its release stopped keeping
// back (groups.WindowEffects), once the last batch of its release row committed.
func (e *Effects) Ended(ctx context.Context, w groups.MaintenanceWindow, cause groups.MaintenanceCause,
	affected int64) {
	e.log.Log(ctx, logging.MaintenanceWindowEnded, logging.F("window", w.PublicID),
		logging.F("object_type", w.ObjectType), logging.F("object", w.ObjectPublicID),
		logging.F("cause", string(cause)), logging.F("affected_count", affected))
}
