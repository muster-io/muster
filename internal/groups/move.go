// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"errors"
	"fmt"
	"net/netip"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/publicid"
)

// ActionOpenAlertGroupsMoved is the Audit log action of moveOpenAlertGroups.
const ActionOpenAlertGroupsMoved = "route.open_alert_groups_moved"

// Requester is who asks for a change through the API and how: the actor and the Transport of the Audit log entry,
// and the client address.
type Requester struct {
	Actor     audit.Actor
	Transport audit.Transport
	Address   netip.Addr
}

// moveToDefault is the system transition of an open Alert Group whose Route is to be deleted (C-09.FR-19): it moves
// to the Default route and keeps its Group key values, but leaves the open-key index, so it takes no new Alerts and
// never reopens. Its Severity level is that of its firing Alerts, alerts, raised to the Default route's Minimum
// severity (C-26.FR-8): a rise records the Quiet entry of the Minimum severity, a fall nothing.
type moveToDefault struct {
	from, to int64
	route    *routeInfo
	alerts   organization.SeverityLevel
}

func (t moveToDefault) precondition(g *Group) error {
	if g.Status == StatusResolved || g.RouteID != t.from || g.MovedFromRouteID != nil {
		return errNotMoved
	}
	return nil
}

func (t moveToDefault) apply(_ context.Context, _ Queries, g *Group, c *change) error {
	g.RouteID, g.MovedFromRouteID = t.to, &t.from
	c.add(entry{Event: EventMovedToDefaultRoute, System: SystemMovedToDefaultRoute})
	before := g.Severity
	g.Severity = t.route.raise(t.alerts)
	g.Urgent = urgentOf(g.Severity)
	minimumRise(c, g, before)
	return nil
}

// errNotMoved is an Alert Group that was resolved or moved since the list of the Route's open ones was read.
var errNotMoved = errors.New("the alert group is no longer an open alert group of the route")

// MoveOpenAlertGroups moves the open Alert Groups of the Route publicID to the Default route (C-09.FR-19), each with
// a moved_to_default_route entry, and records one Audit log entry with their count, which it returns. The Route is
// locked against grouping meanwhile, so no Alert Group of it opens while they move. An unknown or deleted Route is
// ErrRouteNotFound, the Default route ErrDefaultRoute.
func (s *Service) MoveOpenAlertGroups(ctx context.Context, r Requester, publicID string) (int, error) {
	id, err := publicid.Parse(publicid.Route, publicID)
	if err != nil {
		return 0, ErrRouteNotFound
	}
	var moved int
	var after committed
	move := func(q Queries) error {
		// The move and a change of keeping back through a main Alert Group must change the same locked copy.
		ctx := withHeld(ctx, nil)
		moved, after = 0, nil
		// The Default route is locked FOR SHARE first, as grouping locks it, so that its Minimum severity holds
		// meanwhile: Routes are locked in id order elsewhere (BumpRoutesOfDestination), and the Default route usually
		// has the lowest id.
		policy, err := q.LockDefaultRoute(ctx, s.orgID)
		if err != nil {
			return fmt.Errorf("lock the default route: %w", err)
		}
		def := policy.ID
		route, err := q.LockRouteForMove(ctx, dbgen.LockRouteForMoveParams{OrgID: s.orgID, PublicID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRouteNotFound
		}
		if err != nil {
			return fmt.Errorf("lock the route %s: %w", id, err)
		}
		if route.IsDefault {
			return ErrDefaultRoute
		}
		transfer := false
		if s.capturePresentations {
			legacy, err := q.StartPresentation(ctx, s.orgID)
			if err != nil {
				return err
			}
			transfer = !legacy
		}
		if transfer {
			if _, err := dbgen.New(q.DB()).LockPresentationWork(ctx, s.orgID); err != nil {
				return err
			}
		}
		ids, err := q.ListOpenGroupsOfRoute(ctx, dbgen.ListOpenGroupsOfRouteParams{OrgID: s.orgID,
			RouteID: route.ID})
		if err != nil {
			return fmt.Errorf("list the open alert groups of the route %s: %w", id, err)
		}
		locked, err := lock(ctx, q, s.orgID, ids)
		if err != nil {
			return err
		}
		levels, err := firingLevels(ctx, q, s.orgID, ids)
		if err != nil {
			return err
		}
		for _, gid := range ids {
			g := locked[gid]
			if g == nil {
				continue
			}
			err := s.d.dispatch(ctx, q, g, System, moveToDefault{from: route.ID, to: def, route: policyOf(dbgen.GetRoutePolicyRow(policy)),
				alerts: levels[gid]}, &after)
			if errors.Is(err, errNotMoved) {
				continue
			}
			if err != nil {
				return err
			}
			moved++
		}
		if transfer && moved != 0 {
			dbq := dbgen.New(q.DB())
			n, err := dbq.TransferPresentationWork(ctx, dbgen.TransferPresentationWorkParams{
				OrgID: s.orgID, FromRouteID: route.ID, ToRouteID: def})
			if err != nil {
				return err
			}
			if n != 0 {
				if err := s.wakePresentation(ctx, dbq, def, KindRouteMessageSettings); err != nil {
					return err
				}
			}
		}
		return s.audit.Record(ctx, q, audit.Entry{OrgID: s.orgID, Actor: r.Actor, Transport: r.Transport,
			Action: ActionOpenAlertGroupsMoved, Resource: audit.Resource{Type: "route", PublicID: route.PublicID,
				Name: route.Name}, Details: map[string]any{"count": moved}, SourceAddress: r.Address})
	}
	// An Attach or Detach locks the main Alert Group first, even when it has the larger id. If PostgreSQL ends
	// this move to break a deadlock with it, read and lock the Routes and Alert Groups again in a new transaction.
	for attempt := 1; ; attempt++ {
		err := s.store.InTx(ctx, move)
		if deadlocked(err) && attempt < pairAttempts {
			continue
		}
		if err != nil {
			return 0, err
		}
		after.run(ctx)
		return moved, nil
	}
}
