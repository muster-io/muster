// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/destinations/dbgen"
	"github.com/muster-io/muster/internal/publicid"
)

// The play of Escalation chains from a Destination (C-42.FR-8 to FR-10): the Destination resolves the source and the
// Severity level as a test run takes them, and chooses the source's Routes and nothing else; escalation plays the
// chains of the request in a read-only transaction. Playing writes nothing, the Audit log included, sends nothing and
// counts nothing. This package does not import escalation, which imports gateways, whose tests import connections,
// which imports this package: the API handler hands the source on to the play.

// DBTX is the transaction a play uses for its reads.
type DBTX = dbgen.DBTX

// PlaySource is what a play of Escalation chains takes from its Destination: the Severity level of the Alert Group —
// the request's, else the source's — and Route, the public_id of the source's Route, whose Destinations a Team's chain
// Pages in where the Team's reach none, empty for none.
type PlaySource struct {
	Level string
	Route string
}

// PlaySource resolves the source src and the Severity level severity of a play of Escalation chains from the
// Destination publicID (C-42.FR-8): an unknown Destination is ErrNotFound; a source that is not an Alert Group of one
// of its Routes, or a Severity level that is none, a FieldError, as for a test run. The level is the source's when
// severity is empty; the Route is the Alert Group's, and for the example the first Route by name that names the
// Destination, as a test run takes its Route (C-42.FR-11). All reads use the play's snapshot.
func (s *Service) PlaySource(ctx context.Context, tx DBTX, publicID string, src Source, severity string) (
	PlaySource, error) {
	return New(s.orgID, dbgen.New(tx)).playSource(ctx, publicID, src, severity)
}

func (s *Service) playSource(ctx context.Context, publicID string, src Source, severity string) (PlaySource, error) {
	d, err := s.Get(ctx, publicID)
	if err != nil {
		return PlaySource{}, err
	}
	if severity != "" && !slices.Contains(severityLevels, severity) {
		return PlaySource{}, &FieldError{Pointer: pointerSeverity, Code: CodeInvalidFormat,
			Detail: "The Severity level is critical, warning or info."}
	}
	// TestExample and TestSample render Link rules and count template evaluations. A play needs neither.
	switch src.Kind {
	case SourceExample:
		out := PlaySource{Level: cmp.Or(severity, "warning")}
		if len(d.Routes) > 0 {
			out.Route = d.Routes[0].PublicID
		}
		return out, nil
	case SourceAlertGroup:
		id := strings.TrimSpace(src.AlertGroupID)
		if id == "" {
			return PlaySource{}, &FieldError{Pointer: pointerSourceGroup, Code: CodeRequired,
				Detail: "The source alert_group needs an alert_group_id."}
		}
		unknown := &FieldError{Pointer: pointerSourceGroup, Code: CodeUnknownID,
			Detail: "No such Alert Group of a Route of this Destination."}
		id, err = publicid.Parse(publicid.AlertGroup, id)
		if err != nil {
			return PlaySource{}, unknown
		}
		g, err := s.store.GetPlaySource(ctx, dbgen.GetPlaySourceParams{OrgID: s.orgID, PublicID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return PlaySource{}, unknown
		}
		if err != nil {
			return PlaySource{}, fmt.Errorf("read the source of the play: %w", err)
		}
		if !slices.ContainsFunc(d.Routes, func(r RouteRef) bool { return r.PublicID == g.RoutePublicID }) {
			return PlaySource{}, unknown
		}
		return PlaySource{Level: cmp.Or(severity, g.SeverityLevel, "warning"), Route: g.RoutePublicID}, nil
	default:
		return PlaySource{}, &FieldError{Pointer: pointerSourceKind, Code: CodeInvalidFormat,
			Detail: "The source is alert_group or example."}
	}
}
