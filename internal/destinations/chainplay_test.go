// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/escalation"
)

// fakePlayer records the plays it is given and answers a timeline, or fails with err.
type fakePlayer struct {
	ins []escalation.PlayInput
	err error
}

func (f *fakePlayer) Play(_ context.Context, in escalation.PlayInput) (escalation.Play, error) {
	f.ins = append(f.ins, in)
	if f.err != nil {
		return escalation.Play{}, f.err
	}
	return escalation.Play{Start: in.Start, Moments: []escalation.PlayMoment{}}, nil
}

// TestChainPlay is C-42.FR-8 and FR-10 at the service: the source and the Severity level are taken as a test run
// takes them, the level the source's when the request has none; the start the business clock's now when it has none,
// any other kept, in UTC; the Route of a Team's chain's fallback is the Alert Group's, or for the example the first
// Route by name that names the Destination; the plays go to escalation as given. Playing records nothing in the Audit
// log and logs nothing.
func TestChainPlay(t *testing.T) {
	e := newTestEnv(t)
	player := &fakePlayer{}
	c := NewChainPlays(e.s, player)
	plays := []escalation.PlayChain{{Chain: "EC0000000000A1", Route: "RTAAAAAAAAAAA1"}}
	e.samples.groups["AGAAAAAAAAAA21"].SeverityLevel = "critical"
	p, err := c.Play(t.Context(), "DSAAAAAAAAAAA1", ChainPlayRequest{Source: Source{Kind: SourceExample},
		Plays: plays})
	if err != nil || !p.Start.Equal(t0) {
		t.Fatalf("play %+v %v", p, err)
	}
	in := player.ins[0]
	if in.Level != "warning" || !in.Start.Equal(t0) || in.Route != "RTAAAAAAAAAAA1" || len(in.Plays) != 1 ||
		in.Plays[0] != plays[0] {
		t.Errorf("the example: %+v", in)
	}
	berlin := time.FixedZone("CET", 3600)
	saturday := time.Date(2026, 11, 28, 3, 0, 0, 0, berlin)
	if _, err := c.Play(t.Context(), "DSAAAAAAAAAAA1", ChainPlayRequest{Source: Source{Kind: SourceAlertGroup,
		AlertGroupID: "AGAAAAAAAAAA21", Layout: unsavedLayout(), RouteID: "RTAAAAAAAAAAA9"}, Plays: plays,
		Start: &saturday}); err != nil {
		t.Fatal(err)
	}
	in = player.ins[1]
	if in.Level != "critical" || !in.Start.Equal(saturday) || in.Start.Location() != time.UTC ||
		in.Route != "RTAAAAAAAAAAA1" || len(e.samples.as) != 0 {
		t.Errorf("an Alert Group: %+v, as %v", in, e.samples.as)
	}
	if _, err := c.Play(t.Context(), "DSAAAAAAAAAAA1", ChainPlayRequest{Source: Source{Kind: SourceAlertGroup,
		AlertGroupID: "AGAAAAAAAAAA21"}, Severity: "info", Plays: plays}); err != nil || player.ins[2].Level != "info" {
		t.Errorf("a level given: %v %+v", err, player.ins[2])
	}
	if len(e.w.audit) != 0 || e.log.Len() != 0 {
		t.Errorf("audit %+v, log %s", e.w.audit, e.log)
	}
}

// TestChainPlayRefusals: an unknown Destination is ErrNotFound; a Severity level that is none, or a source that is not
// an Alert Group of a Route of the Destination, a FieldError, before anything is played; the example of a Destination
// that no Route names has no Route; an error of the play is the play's.
func TestChainPlayRefusals(t *testing.T) {
	e := newTestEnv(t)
	player := &fakePlayer{}
	c := NewChainPlays(e.s, player)
	ok := ChainPlayRequest{Source: Source{Kind: SourceExample},
		Plays: []escalation.PlayChain{{Chain: "EC0000000000A1", Route: "RTAAAAAAAAAAA1"}}}
	if _, err := c.Play(t.Context(), "DSAAAAAAAAAAZZ", ok); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown destination: %v", err)
	}
	bad := ok
	bad.Severity = "major"
	if _, err := c.Play(t.Context(), "DSAAAAAAAAAAA1", bad); fieldPointer(err) != pointerSeverity {
		t.Errorf("severity: %v", err)
	}
	bad = ok
	bad.Source = Source{Kind: SourceAlertGroup, AlertGroupID: "AGAAAAAAAAAA22"}
	if _, err := c.Play(t.Context(), "DSAAAAAAAAAAA1", bad); fieldPointer(err) != pointerSourceGroup {
		t.Errorf("an Alert Group of another Route: %v", err)
	}
	bad.Source = Source{Kind: "nope"}
	if _, err := c.Play(t.Context(), "DSAAAAAAAAAAA1", bad); fieldPointer(err) != pointerSourceKind {
		t.Errorf("a kind: %v", err)
	}
	if len(player.ins) != 0 {
		t.Errorf("played %+v", player.ins)
	}
	if _, err := c.Play(t.Context(), "DSAAAAAAAAAAA3", ok); err != nil || player.ins[0].Route != "" {
		t.Errorf("a Destination without a Route: %v %+v", err, player.ins)
	}
	player.err = &escalation.FieldError{Pointer: "/plays/0/chain_id", Code: escalation.CodeUnknownID}
	if _, err := c.Play(t.Context(), "DSAAAAAAAAAAA1", ok); !errors.Is(err, player.err) {
		t.Errorf("the play's error: %v", err)
	}
	e.samples.err = errBoom
	if _, err := c.Play(t.Context(), "DSAAAAAAAAAAA1", ok); !errors.Is(err, errBoom) {
		t.Errorf("samples: %v", err)
	}
	e.s.writer.Samples = nil
	if _, err := c.Play(t.Context(), "DSAAAAAAAAAAA1", ok); !errors.Is(err, errNoSamples) {
		t.Errorf("without samples: %v", err)
	}
}

// fieldPointer is the pointer of err as a FieldError, empty for another error.
func fieldPointer(err error) string {
	if f, ok := errors.AsType[*FieldError](err); ok {
		return f.Pointer
	}
	return ""
}
