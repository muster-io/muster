// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"testing"

	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages/dbgen"
)

func TestProfileAttemptVersionAndRetirement(t *testing.T) {
	src := source("firing", 1)
	r := newRenderer(t)
	p := &Presentation{ProfileID: "MP0000000000AA", Legacy: true, ContentRevision: 7, Revision: 4}
	src.usePresentation(p)
	if got, err := r.BeginProfileAttempt(t.Context(), nil, src); err != nil || got != nil {
		t.Fatalf("template-free render: %+v, %v", got, err)
	}
	p.Channels = map[string]messageprofiles.Channel{}
	for _, name := range []string{"mattermost", "telegram"} {
		p.Channels[name] = messageprofiles.Channel{Blocks: []messageprofiles.Block{
			{ID: "one", Kind: "custom_text", Settings: map[string]any{"template": "a"}},
			{ID: "two", Kind: "custom_text", Settings: map[string]any{"template": "b"}},
		}}
	}
	a := &ProfileAttempt{src: src, serial: 42, results: map[templatePart]templateResult{}}
	v := dbgen.CurrentProfileAttemptRow{RouteID: src.Route.ID, ProfileID: p.ProfileID, Legacy: p.Legacy, ContentRevision: p.ContentRevision, Revision: p.Revision}
	if !a.current(v) {
		t.Fatal("lost current identity")
	}
	for _, mutate := range []func(*dbgen.CurrentProfileAttemptRow){
		func(v *dbgen.CurrentProfileAttemptRow) { v.RouteID++ }, func(v *dbgen.CurrentProfileAttemptRow) { v.ProfileID += "x" },
		func(v *dbgen.CurrentProfileAttemptRow) { v.Legacy = false }, func(v *dbgen.CurrentProfileAttemptRow) { v.ContentRevision++ },
		func(v *dbgen.CurrentProfileAttemptRow) { v.Revision++ }, func(v *dbgen.CurrentProfileAttemptRow) { v.DocumentHash = []byte("new") },
	} {
		other := v
		mutate(&other)
		if a.current(other) {
			t.Fatalf("accepted stale identity %+v", other)
		}
	}
	one := templatePart{"mattermost", "one", "custom_text"}
	two := templatePart{"mattermost", "two", "custom_text"}
	other := templatePart{"telegram", "one", "custom_text"}
	a.record(one, "a", true)
	a.record(two, "b", true)
	a.record(other, "a", true)
	a.record(one, "a", false)
	changes := a.changes(1, t0, nil)
	if len(changes.started) != 3 || len(changes.failed) != 3 || len(changes.save) != 3 || changes.started[0].Detail() == changes.started[1].Detail() {
		t.Fatalf("lost causes %+v", changes)
	}
	rows := make([]dbgen.ProfileTemplateFailure, len(changes.save))
	for i, row := range changes.save {
		rows[i] = dbgen.ProfileTemplateFailure(row)
	}
	checkStale := func() {
		t.Helper()
		c := a.changes(1, t0, rows)
		if len(c.save)+len(c.retire)+len(c.transfer)+len(c.failed)+len(c.started)+len(c.routes) > 0 {
			t.Fatalf("stale %+v", c)
		}
	}
	checkStale()
	a.serial--
	a.results = map[templatePart]templateResult{one: {sourceHash("a"), false}}
	checkStale()
	a.serial = 43
	p.Revision++
	src.Route.ID++
	changes = a.changes(1, t0, rows)
	if len(changes.transfer) != 2 || len(changes.save) != 1 || changes.save[0].Since.Valid || len(changes.routes) != 6 {
		t.Fatalf("move or overlay: %+v", changes)
	}
	p.Channels["telegram"].Blocks[0].Settings["enabled"] = false
	changes = a.changes(1, t0, rows)
	if len(changes.retire) != 1 || changes.retire[0].Channel != "telegram" || len(changes.transfer) != 1 {
		t.Fatalf("retirement: %+v", changes)
	}
	a.results = map[templatePart]templateResult{one: {sourceHash("a"), true}}
	changes = a.changes(1, t0, rows)
	if len(changes.started) != 0 || len(changes.failed) != 1 {
		t.Fatalf("retry duplicate: %+v", changes)
	}
	p.Unreadable = true
	if got := a.changes(1, t0, rows); len(got.retire) != 0 {
		t.Fatalf("unreadable dropped a cause: %+v", got)
	}
}
