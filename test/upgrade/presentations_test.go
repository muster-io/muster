// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration && e2e

package upgrade

import (
	"net/http"
	"testing"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/groups"
)

func (f *fixture) profileStatus(a api) object {
	return a.request(f.t, http.MethodGet, "/api/v1/message-profile-upgrade", nil, http.StatusOK).body
}

func (f *fixture) waitForPresentations(a api) {
	f.t.Helper()
	var status object
	f.until("backfill and late writes", func() bool {
		status = f.profileStatus(a)
		return status["missing_presentations"] == float64(0) && status["dirty_sources"] == float64(0)
	})
	total := scalar[int](f, "SELECT count(*) FROM alert_groups WHERE org_id=$1", f.org)
	saved := scalar[int](f, "SELECT count(*) FROM alert_group_presentations WHERE org_id=$1", f.org)
	missing := scalar[int](f, `SELECT count(*) FROM alert_groups g WHERE g.org_id=$1 AND NOT EXISTS
        (SELECT FROM alert_group_presentations p WHERE p.org_id=$1 AND p.alert_group_id=g.id)`, f.org)
	if missing != 0 || saved != total || status["alert_groups"] != float64(total) || status["phase"] != "backfill" || len(status) != 7 {
		f.t.Fatalf("saved %d/%d missing=%d status=%v", saved, total, missing, status)
	}
	f.t.Logf("presentations=%d/%d missing=%d status=%v", saved, total, missing, status)
}

func (f *fixture) assertLegacy(route string, want int) {
	f.t.Helper()
	got := scalar[int](f, `SELECT count(*) FROM alert_group_presentations p
        JOIN routes r ON r.org_id=$1 AND r.id=p.route_id
        JOIN organizations o ON o.id=$1
        WHERE p.org_id=$1 AND r.name=$2 AND p.legacy AND p.route_revision=r.version
          AND p.organization_revision=o.version AND p.document->>'time_zone'=o.time_zone
          AND p.document->'instance_labels'=to_jsonb(o.instance_labels)
          AND p.document->>'own_message_layout'='true'
          AND (SELECT count(*) FROM jsonb_each(p.document->'channels') c
               WHERE c.value#>>'{thread,limit}'='3'
               AND ARRAY(SELECT b->>'kind' FROM jsonb_array_elements(c.value->'blocks') WITH ORDINALITY AS x(b,n)
                         WHERE b->>'kind'<>'annotations' ORDER BY n)
                   = ARRAY['heading','information','labels','alerts','summary','description','links','service','buttons']
               AND EXISTS (SELECT FROM jsonb_array_elements(c.value->'blocks') b
                           WHERE b->>'kind'='links' AND b#>>'{settings,placement}'='shared')
               AND EXISTS (SELECT FROM jsonb_array_elements(c.value->'blocks') b
                           WHERE b->>'kind'='alerts' AND b#>>'{settings,limit}'='3'))=4`, f.org, route)
	if got != want {
		f.t.Fatalf("%s: 0.2.5 presentations with shared links after Text, limit 3 and current revisions %d/%d", route, got, want)
	}
}

// TestPresentationBackfillUpgrade pauses the second batch on its actual
// summary lock. The previous binary changes both a shared input and a local
// one while the candidate is down. All requests go to the same installation.
func TestPresentationBackfillUpgrade(t *testing.T) {
	forEachServer(t, func(t *testing.T, server dbtest.Server) {
		f := openFixture(t, server)
		old, oldID := f.start(previous, true)
		checkSchema(t, f.pool, baselineSchema)
		f.org = scalar[int64](f, "SELECT id FROM organizations")
		a := login(t, old)
		f.watchClaims()
		route := a.route(t, "backfill")
		if err := devmode.RegisterReceiver(f.h.InProcess.Alertmanager, old.Ingest); err != nil {
			t.Fatal(err)
		}
		const n = groups.PresentationBatch + 1
		total := func() int { return scalar[int](f, "SELECT count(*) FROM alert_groups WHERE org_id=$1", f.org) }
		f.notify("BeforeUpgrade", "backfill", n)
		f.until("0.2.5 groups before expansion", func() bool { return total() == n && f.updates() == 0 })
		before := f.observe("0.2.5 before presentation expansion", 0)
		migrate(t, candidate, f.h.DatabaseURL)
		checkSchema(t, f.pool, schemaTip(t))
		ids := scalar[[]int64](f, "SELECT ARRAY(SELECT id FROM alert_groups WHERE org_id=$1 ORDER BY id)", f.org)
		last := f.hold("SELECT id FROM alert_groups WHERE org_id=$1 AND id=$2 FOR UPDATE", f.org, ids[n-1])
		current, currentID := f.start(candidate, false)
		last.observe("upgrade-candidate", "PresentationGroups")
		// The executable identities were verified and recorded above. Equalize
		// only the two displayed labels, never the support column or commit.
		f.exec("UPDATE replicas SET version='dev' WHERE replica_id IN ($1,$2)", oldID, currentID)
		next := a
		next.base = current.App
		status := f.profileStatus(next)
		cursor := scalar[int64](f, `SELECT after_group_id FROM message_profile_dirty
            WHERE org_id=$1 AND source='organization'`, f.org)
		if !scalar[bool](f, `SELECT a.version=b.version AND a.replica_id<>b.replica_id
             AND a.message_profile_phase=0 AND b.message_profile_phase=2
             FROM replicas a,replicas b WHERE a.replica_id=$1 AND b.replica_id=$2`, oldID, currentID) ||
			cursor != ids[n-2] || status["legacy_replicas"] != float64(1) || status["draining"] != float64(1) ||
			status["missing_presentations"] != float64(1) || status["alert_groups"] != float64(n) ||
			scalar[int](f, "SELECT count(*) FROM alert_group_presentations WHERE org_id=$1", f.org) != n-1 {
			t.Fatalf("cursor=%d, registrations and committed batch: %v", cursor, status)
		}
		t.Logf("same label dev, support 0/2, checkpoint=%d, status=%v", cursor, status)
		current.Crash(t)
		last.release()
		if f.observe("after candidate crash", 0) != before {
			t.Fatal("backfill changed delivery")
		}
		org := a.request(t, http.MethodGet, "/api/v1/organization", nil, http.StatusOK)
		delete(org.body, "id")
		delete(org.body, "etag")
		org.body["outgoing_heartbeat"] = object{"proxy": object{"enabled": false}}
		org.body["time_zone"] = "Asia/Tokyo"
		org.body["instance_labels"] = []string{"zone", "instance"}
		if res := a.call(t.Context(), http.MethodPut, "/api/v1/organization", org.body, org.etag); res.status != http.StatusOK || res.err != nil {
			t.Fatalf("old Organization write: %d %v", res.status, res.err)
		}
		w := f.write(a, route, "")
		if res := <-w.done; res.status != http.StatusOK || res.err != nil {
			t.Fatalf("old Route write: %d %v", res.status, res.err)
		}
		if !scalar[bool](f, `SELECT count(*)=2 FROM message_profile_dirty WHERE org_id=$1
            AND source IN ('organization','route') AND after_group_id=0`, f.org) {
			t.Fatal("old edits did not reset both source cursors")
		}
		// An old insert also needs a durable work item, including when its
		// ID might already lie behind an in-flight cursor.
		f.notify("DuringUpgrade", "backfill", 1)
		f.until("legacy insert", func() bool { return total() == n+1 && f.updates() == 0 })
		if scalar[int](f, "SELECT count(*) FROM message_profile_dirty WHERE org_id=$1 AND source='group'", f.org) != 1 {
			t.Fatal("untracked group from previous binary")
		}
		resumed, resumedID := f.start(candidate, false)
		next.base = resumed.App
		if resumedID == currentID {
			t.Fatal("missing replacement registration")
		}
		f.waitForPresentations(next)
		f.assertLegacy("backfill", n+1)
		if scalar[string](f, "SELECT time_zone FROM organizations WHERE id=$1", f.org) != "Asia/Tokyo" || f.observe("presentation resume", 0) != before {
			t.Fatal("lost a dependency or changed delivery on resume")
		}
	})
}
