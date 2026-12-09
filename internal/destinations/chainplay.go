// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/muster-io/muster/internal/escalation"
)

// The play of Escalation chains from a Destination (C-42.FR-8 to FR-10): the request names the chains, each with the
// Route or the Team whose naming of it makes it run, the source and the Severity level as a test run takes them, and a
// start; the Destination chooses the source's Routes and nothing else, and escalation computes the timeline in a
// read-only transaction. Playing writes nothing, the Audit log included, sends nothing and counts nothing.

// ChainPlayer plays Escalation chains: (*escalation.Player).
type ChainPlayer interface {
	Play(ctx context.Context, in escalation.PlayInput) (escalation.Play, error)
}

// ChainPlays are the plays of the Escalation chains of the Destinations of the Service.
type ChainPlays struct {
	s      *Service
	player ChainPlayer
}

// NewChainPlays are the plays of the Destinations of s, computed by player.
func NewChainPlays(s *Service, player ChainPlayer) *ChainPlays {
	return &ChainPlays{s: s, player: player}
}

// ChainPlayRequest is a play as the API takes it (DestinationChainPlayRequest): the source and the Severity level as a
// test run takes them, the level the source's when empty; the chains with their origins; and the start, nil for the
// business clock's now.
type ChainPlayRequest struct {
	Source   Source
	Severity string
	Plays    []escalation.PlayChain
	Start    *time.Time
}

// errNoSamples is a Service without the reads of the sources of tests.
var errNoSamples = errors.New("no samples for the play of the escalation chains")

// Play plays the chains of in from a Destination publicID (C-42.FR-8): an unknown Destination is ErrNotFound; a
// source that is not an Alert Group of one of its Routes, or a Severity level that is none, a FieldError, as for a
// test run. The Severity level is the source's when the request has none, and a Team's chain falls back to the
// Destinations of the source's Route: the Alert Group's, and for the example the first Route by name that names the
// Destination, as a test run takes its Route (C-42.FR-11). The start is the business clock's now when the request has
// none; the chains, their origins and the timeline are escalation's.
func (c *ChainPlays) Play(ctx context.Context, publicID string, in ChainPlayRequest) (escalation.Play, error) {
	d, err := c.s.Get(ctx, publicID)
	if err != nil {
		return escalation.Play{}, err
	}
	if in.Severity != "" && !slices.Contains(severityLevels, in.Severity) {
		return escalation.Play{}, &FieldError{Pointer: pointerSeverity, Code: CodeInvalidFormat,
			Detail: "The Severity level is critical, warning or info."}
	}
	if c.s.writer.Samples == nil {
		return escalation.Play{}, errNoSamples
	}
	in.Source.Layout, in.Source.RouteID = nil, ""
	src, err := c.s.input(ctx, d, in.Source)
	if err != nil {
		return escalation.Play{}, err
	}
	route := src.Source.Route.PublicID
	if in.Source.Kind == SourceExample {
		route = ""
		if len(d.Routes) > 0 {
			route = d.Routes[0].PublicID
		}
	}
	start := c.s.writer.Business.Now().UTC()
	if in.Start != nil {
		start = in.Start.UTC()
	}
	p, err := c.player.Play(ctx, escalation.PlayInput{Plays: in.Plays,
		Level: cmp.Or(in.Severity, src.Source.SeverityLevel, "warning"), Start: start, Route: route})
	if err != nil {
		return escalation.Play{}, fmt.Errorf("play the escalation chains from destination %s: %w", d.PublicID, err)
	}
	return p, nil
}
