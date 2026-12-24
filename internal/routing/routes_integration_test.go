// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package routing_test

import (
	"errors"
	"io"
	"testing"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/templates"
)

// TestIntegrationRouteMessageProfile keeps the old columns independent,
// exercises a race on one ETag and verifies transactional failure on a used
// block. setup provides the October audit partition and the Default route.
func TestIntegrationRouteMessageProfile(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		store := messageprofiles.NewStore(e.d.Pool)
		if err := messageprofiles.Ensure(ctx, store, e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		// This fixture exercises profile-aware Route reads and writes after
		// activation. The mixed phase reads only the old columns.
		if _, err := e.d.Pool.Exec(ctx, "UPDATE message_profile_upgrade SET phase='active' WHERE org_id=$1", e.orgID); err != nil {
			t.Fatal(err)
		}
		c := clock.NewManual(t0)
		profiles := messageprofiles.New(e.orgID, store).WithWrites(audit.NewWriter(logging.New(io.Discard, logging.LevelInfo), c), c, templates.New(c, clock.Real{}))
		e.svc.SetMessageProfiles(profiles)
		page, err := profiles.List(ctx, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		actor := messageprofiles.Requester{Actor: by.Actor, Transport: by.Transport}
		p, err := profiles.Create(ctx, actor, messageprofiles.Creation{Input: messageprofiles.Input{Name: new("Custom")}, SourceID: page.DefaultID})
		if err != nil {
			t.Fatal(err)
		}
		var id string
		for _, b := range p.Document.Blocks {
			if b.Kind == "alerts" {
				id = b.ID
			}
		}
		edit := func(n int) routing.Input {
			in := input("Profile Route", routing.Matcher{Label: "team", Op: "=", Value: "ops"})
			in.MessageProfile = &routing.MessageProfileInput{ProfileID: &p.PublicID,
				Route:    &messageprofiles.Override{Changes: []messageprofiles.Change{{ID: id, Settings: map[string]any{"limit": n}}}},
				Channels: map[string]messageprofiles.Override{"telegram": {Thread: map[string]any{"limit": 4}}}}
			return in
		}
		rt, err := e.svc.Create(ctx, by, edit(6))
		if err != nil || rt.MessageProfile == nil || rt.MessageProfile.ProfileID != p.PublicID || rt.CompatibilityView().MessageLayout.AlertsListed != 6 {
			t.Fatalf("create: %+v %v", rt, err)
		}
		if got, err := e.svc.Update(ctx, by, rt.PublicID, &rt.Version, edit(6)); err != nil || got.Version != rt.Version {
			t.Fatalf("round trip: %+v %v", got, err)
		}
		done := make(chan error, 2)
		start := make(chan struct{})
		for _, limit := range []int{7, 9} {
			go func() {
				<-start
				_, err := e.svc.Update(ctx, by, rt.PublicID, &rt.Version, edit(limit))
				done <- err
			}()
		}
		close(start)
		var successes, conflicts int
		for range 2 {
			err := <-done
			switch {
			case err == nil:
				successes++
			case errors.Is(err, routing.ErrVersionMismatch):
				conflicts++
			default:
				t.Errorf("race: %v", err)
			}
		}
		if successes != 1 || conflicts != 1 {
			t.Fatalf("successes %d, conflicts %d", successes, conflicts)
		}
		now, err := e.svc.Get(ctx, rt.PublicID)
		if err != nil || now.Version != rt.Version+1 {
			t.Fatalf("winner: %+v %v", now, err)
		}
		in := edit(8)
		in.MessageProfile = nil
		in.OwnMessageLabels = new(true)
		in.MessageLabels = []string{}
		changed, err := e.svc.Update(ctx, by, rt.PublicID, &now.Version, in)
		if err != nil || !changed.OwnMessageLabels || changed.MessageLabels == nil || len(changed.MessageLabels) > 0 || changed.MessageProfile.ProfileID != p.PublicID {
			t.Fatalf("old update: %+v %v", changed, err)
		}
		doc := p.Document
		doc.Blocks = doc.Blocks[:1]
		if _, err := profiles.Update(ctx, actor, p.PublicID, &p.Version, messageprofiles.Input{Document: &doc}); !errors.Is(err, organization.ErrProfileImpactRequired) {
			t.Fatalf("dropped referenced block: %v", err)
		}
		var ok bool
		err = e.d.Pool.QueryRow(ctx, `SELECT cardinality(r.message_labels)=0 AND r.message_layout IS NULL
            AND r.message_overrides->'route_channels'->'telegram'->'thread'->>'limit'='4'
            AND p.public_id=$3 AND p.version=1
            AND (SELECT count(*) FROM audit_log WHERE org_id=$1 AND action='route.updated' AND resource_public_id=$2)=2
            FROM routes r JOIN message_profiles p ON p.org_id=r.org_id AND p.id=r.message_profile_id
            WHERE r.org_id=$1 AND r.public_id=$2`, e.orgID, rt.PublicID, p.PublicID).Scan(&ok)
		if err != nil || !ok {
			t.Fatalf("inconsistent assignments or audit: %v", err)
		}
		// The previous production writer leaves the candidate fields alone.
		e.svc.SetMessageProfiles(nil)
		in.Description = new("Old replica")
		if _, err := e.svc.Update(ctx, by, rt.PublicID, &changed.Version, in); err != nil {
			t.Fatal(err)
		}
		e.svc.SetMessageProfiles(profiles)
		reread, err := e.svc.Get(ctx, rt.PublicID)
		if err != nil || reread.MessageProfile.ProfileID != p.PublicID || reread.CompatibilityView().MessageLayout.AlertsListed != now.CompatibilityView().MessageLayout.AlertsListed {
			t.Fatalf("old replica lost selection: %v", err)
		}
	})
}
