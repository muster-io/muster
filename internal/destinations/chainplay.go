// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"cmp"
	"context"
	"errors"
	"slices"
)

// The play of Escalation chains from a Destination (C-42.FR-8 to FR-10): the Destination resolves the source and the
// Severity level as a test run takes them, and chooses the source's Routes and nothing else; escalation plays the
// chains of the request in a read-only transaction. Playing writes nothing, the Audit log included, sends nothing and
// counts nothing. This package does not import escalation, which imports gateways, whose tests import connections,
// which imports this package: the API handler hands the source on to the play.

// PlaySource is what a play of Escalation chains takes from its Destination: the Severity level of the Alert Group —
// the request's, else the source's — and Route, the public_id of the source's Route, whose Destinations a Team's chain
// Pages in where the Team's reach none, empty for none.
type PlaySource struct {
	Level string
	Route string
}

// errNoSamples is a Service without the reads of the sources of tests.
var errNoSamples = errors.New("no samples for the play of the escalation chains")

// PlaySource resolves the source src and the Severity level severity of a play of Escalation chains from the
// Destination publicID (C-42.FR-8): an unknown Destination is ErrNotFound; a source that is not an Alert Group of one
// of its Routes, or a Severity level that is none, a FieldError, as for a test run. The level is the source's when
// severity is empty; the Route is the Alert Group's, and for the example the first Route by name that names the
// Destination, as a test run takes its Route (C-42.FR-11). It reads only.
func (s *Service) PlaySource(ctx context.Context, publicID string, src Source, severity string) (PlaySource,
	error) {
	d, err := s.Get(ctx, publicID)
	if err != nil {
		return PlaySource{}, err
	}
	if severity != "" && !slices.Contains(severityLevels, severity) {
		return PlaySource{}, &FieldError{Pointer: pointerSeverity, Code: CodeInvalidFormat,
			Detail: "The Severity level is critical, warning or info."}
	}
	if s.writer.Samples == nil {
		return PlaySource{}, errNoSamples
	}
	src.Layout, src.RouteID = nil, ""
	in, err := s.input(ctx, d, src)
	if err != nil {
		return PlaySource{}, err
	}
	out := PlaySource{Level: cmp.Or(severity, in.Source.SeverityLevel, "warning"), Route: in.Source.Route.PublicID}
	if src.Kind == SourceExample {
		out.Route = ""
		if len(d.Routes) > 0 {
			out.Route = d.Routes[0].PublicID
		}
	}
	return out, nil
}
