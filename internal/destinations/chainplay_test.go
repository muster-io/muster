// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"errors"
	"testing"
)

// TestPlaySource is C-42.FR-8 at the service: the source and the Severity level of a play are taken as a test run
// takes them, the level the source's when the request has none, else warning; the Route of a Team's chain's fallback
// is the Alert Group's, or for the example the first Route by name that names the Destination, none without one; an
// unsaved layout is ignored. Resolving it records nothing in the Audit log and logs nothing.
func TestPlaySource(t *testing.T) {
	e := newTestEnv(t)
	e.samples.groups["AGAAAAAAAAAA21"].SeverityLevel = "critical"
	for _, c := range []struct {
		name     string
		id       string
		src      Source
		severity string
		want     PlaySource
	}{
		{"the example", "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "",
			PlaySource{Level: "warning", Route: "RTAAAAAAAAAAA1"}},
		{"an Alert Group", "DSAAAAAAAAAAA1", Source{Kind: SourceAlertGroup, AlertGroupID: "AGAAAAAAAAAA21",
			Layout: unsavedLayout(), RouteID: "RTAAAAAAAAAAA9"}, "", PlaySource{Level: "critical",
			Route: "RTAAAAAAAAAAA1"}},
		{"a level given", "DSAAAAAAAAAAA1", Source{Kind: SourceAlertGroup, AlertGroupID: "AGAAAAAAAAAA21"}, "info",
			PlaySource{Level: "info", Route: "RTAAAAAAAAAAA1"}},
		{"a Destination without a Route", "DSAAAAAAAAAAA3", Source{Kind: SourceExample}, "critical",
			PlaySource{Level: "critical"}},
	} {
		got, err := e.s.PlaySource(t.Context(), c.id, c.src, c.severity)
		if err != nil || got != c.want {
			t.Errorf("%s: %+v %v, want %+v", c.name, got, err, c.want)
		}
	}
	if len(e.samples.as) != 0 || len(e.w.audit) != 0 || e.log.Len() != 0 {
		t.Errorf("as %v, audit %+v, log %s", e.samples.as, e.w.audit, e.log)
	}
}

// TestPlaySourceRefusals: an unknown Destination is ErrNotFound; a Severity level that is none, or a source that is
// not an Alert Group of a Route of the Destination, a FieldError; a read of the source that fails is its error.
func TestPlaySourceRefusals(t *testing.T) {
	e := newTestEnv(t)
	example := Source{Kind: SourceExample}
	if _, err := e.s.PlaySource(t.Context(), "DSAAAAAAAAAAZZ", example, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown destination: %v", err)
	}
	if _, err := e.s.PlaySource(t.Context(), "DSAAAAAAAAAAA1", example, "major"); fieldPointer(err) !=
		pointerSeverity {
		t.Errorf("severity: %v", err)
	}
	other := Source{Kind: SourceAlertGroup, AlertGroupID: "AGAAAAAAAAAA22"}
	if _, err := e.s.PlaySource(t.Context(), "DSAAAAAAAAAAA1", other, ""); fieldPointer(err) != pointerSourceGroup {
		t.Errorf("an Alert Group of another Route: %v", err)
	}
	if _, err := e.s.PlaySource(t.Context(), "DSAAAAAAAAAAA1", Source{Kind: "nope"}, ""); fieldPointer(err) !=
		pointerSourceKind {
		t.Errorf("a kind: %v", err)
	}
	e.samples.err = errBoom
	if _, err := e.s.PlaySource(t.Context(), "DSAAAAAAAAAAA1", example, ""); !errors.Is(err, errBoom) {
		t.Errorf("samples: %v", err)
	}
	e.s.writer.Samples = nil
	if _, err := e.s.PlaySource(t.Context(), "DSAAAAAAAAAAA1", example, ""); !errors.Is(err, errNoSamples) {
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
