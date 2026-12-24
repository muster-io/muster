// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration && e2e

package upgrade

import (
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakealertmanager"
	"github.com/muster-io/muster/internal/keyring"
)

// TestPresentationActivationUpgrade starts with a real previous publication.
// Both HTTP writers edit its Route, in reverse support order. The old
// transaction below reaches its first guarded statement after activation.
func TestPresentationActivationUpgrade(t *testing.T) {
	forEachServer(t, func(t *testing.T, server dbtest.Server) {
		f := openFixture(t, server)
		old, oldID := f.start(previous, true)
		f.org = scalar[int64](f, "SELECT id FROM organizations")
		a := login(t, old)
		dest := f.destination(a)
		route := a.route(t, "activation", dest)
		path := "/api/v1/routes/" + route
		tests := "/api/v1/destinations/" + dest + "/tests"
		draft := object{"profile_draft": object{"channel": "mattermost", "destination_id": dest, "document": object{"blocks": []object{
			{"id": "MB000000000001", "kind": "heading", "settings": object{}},
			{"id": "MB000000000002", "kind": "alerts", "settings": object{"format": "a"}},
		}}}}
		a.request(t, http.MethodPost, tests, draft, http.StatusBadRequest)
		if len(f.sends()) != 0 {
			t.Fatal("old executable sent a draft")
		}
		if err := devmode.RegisterReceiver(f.h.InProcess.Alertmanager, old.Ingest); err != nil {
			t.Fatal(err)
		}
		f.notify("Activation", "activation", 1)
		f.until("previous Root", func() bool {
			return scalar[int](f, "SELECT count(*) FROM deliveries WHERE org_id=$1 AND state='delivered'", f.org) == 1
		})
		root := scalar[string](f, "SELECT message_id FROM deliveries WHERE org_id=$1", f.org)
		current, id := f.start(candidate, false)
		next := a
		next.base = current.App
		f.waitForPresentations(next)
		if !slices.Equal(f.sends(), []int{http.StatusCreated}) {
			t.Fatal("expansion sent a message")
		}
		next.request(t, http.MethodGet, "/api/v1/message-profiles", nil, http.StatusNotImplemented)
		next.request(t, http.MethodPost, tests, draft, http.StatusNotImplemented)
		if next.request(t, http.MethodGet, "/api/v1/me", nil, http.StatusOK).body["message_profiles_ready"] != false ||
			!slices.Equal(f.sends(), []int{http.StatusCreated}) {
			t.Fatal("draft or UI ready in a mixed installation")
		}
		if res := <-f.write(next, route, "").done; res.status != http.StatusOK || res.err != nil {
			t.Fatalf("candidate write: %d %v", res.status, res.err)
		}
		f.waitForPresentations(next)
		f.assertLegacy("activation", 1)
		read := a.request(t, http.MethodGet, path, nil, http.StatusOK)
		if read.body["message_layout"].(object)["alerts_listed"] != float64(3) {
			t.Fatal("the previous writer did not see the new limit")
		}
		for _, field := range []string{"id", "position", "etag"} {
			delete(read.body, field)
		}
		read.body["own_message_labels"], read.body["message_labels"] = true, []string{}
		layout := read.body["message_layout"].(object)
		layout["alerts_listed"], layout["show_description"] = 7, false
		saved := a.call(t.Context(), http.MethodPut, path, read.body, read.etag)
		if saved.err != nil || saved.status != http.StatusOK {
			t.Fatalf("last 0.2.5 write: %d %v", saved.status, saved.err)
		}
		f.waitForPresentations(next)
		f.until("both old-format jobs committed", func() bool { return f.updates() == 0 && f.pending() == 0 })
		if !scalar[bool](f, "SELECT message_overrides IS NULL FROM routes WHERE org_id=$1 AND public_id=$2", f.org, route) {
			t.Fatal("a sparse candidate override would supersede the old write")
		}
		check := func(active bool) {
			t.Helper()
			r := next.request(t, http.MethodGet, path, nil, http.StatusOK)
			l := r.body["message_layout"].(object)
			if r.etag != saved.etag || (r.body["message_profile"] != nil) != active || l["alerts_listed"] != float64(7) ||
				l["show_description"] != false || r.body["own_message_labels"] != true || len(r.body["message_labels"].([]any)) != 0 {
				t.Fatalf("incorrect compatibility view, active=%t etag %s", active, r.etag)
			}
			if !scalar[bool](f, `SELECT p.legacy AND p.document->'message_labels'='[]'::jsonb
                AND (SELECT count(*) FROM jsonb_each(p.document->'channels') c
                    WHERE c.value#>>'{thread,limit}'='7'
                      AND p.document->'layouts'->c.key->>'show_description'='false'
                      AND EXISTS (SELECT FROM jsonb_array_elements(c.value->'blocks') b
                           WHERE b->>'kind'='alerts' AND b#>>'{settings,limit}'='7'))=4
                FROM alert_group_presentations p WHERE p.org_id=$1`, f.org) {
				t.Fatal("last 0.2.5 edit missing from one or more channels")
			}
		}
		check(false)
		before := f.sends()
		version := scalar[int64](f, "SELECT desired_version FROM deliveries WHERE org_id=$1", f.org)
		stale := f.hold("SELECT id FROM routes WHERE org_id=$1 AND public_id=$2", f.org, route)
		oldRefresh := scalar[time.Time](f, "SELECT refreshed_at FROM replicas WHERE replica_id=$1 AND message_profile_phase=0", oldID)
		writer := scalar[time.Time](f, "SELECT writer_since FROM message_profile_upgrade WHERE org_id=$1", f.org)
		status := f.profileStatus(next)
		if status["phase"] != "backfill" || status["legacy_replicas"] != float64(1) || status["draining"] != float64(1) ||
			!scalar[bool](f, "SELECT started_at <= $2 AND $2 <= refreshed_at FROM replicas WHERE replica_id=$1 AND message_profile_phase=2", id, writer) {
			t.Fatalf("live barrier %v", status)
		}
		t.Logf("support 0 refreshed=%v, support 2 writer_since=%v, status=%v", oldRefresh, writer, status)
		old.Interrupt(t)
		old.WaitExit(t)
		drain := scalar[time.Time](f, "SELECT refreshed_at FROM message_profile_drain WHERE registered")
		status = f.profileStatus(next)
		if drain.Before(oldRefresh) || status["phase"] != "backfill" || status["legacy_replicas"] != float64(0) || status["draining"] != float64(1) {
			t.Fatalf("lost old registration: %v %v", drain, status)
		}
		t.Logf("after 0.2.5 exit drain=%v, status=%v", drain, status)
		// This database is disposable. Age just the two real-clock
		// timestamps. Keep an ordinary lock, all work and all leases.
		barrier := f.hold("SELECT org_id FROM message_profile_upgrade WHERE org_id=$1 FOR KEY SHARE", f.org)
		seconds := int(keyring.LiveExpiry.Seconds()) + 1
		f.exec("UPDATE message_profile_upgrade SET writer_since=writer_since-make_interval(secs=>$2) WHERE org_id=$1", f.org, seconds)
		if got := f.profileStatus(next); got["draining"] != float64(1) || got["phase"] != "backfill" {
			t.Fatalf("writer age bypassed old drain: %v", got)
		}
		f.exec("UPDATE message_profile_drain SET refreshed_at=refreshed_at-make_interval(secs=>$1) WHERE registered", seconds)
		status = f.profileStatus(next)
		if status["phase"] != "backfill" || status["draining"] != float64(0) || status["legacy_leases"] != float64(0) {
			t.Fatalf("barrier after expiry: %v", status)
		}
		t.Logf("aged only writer_since and drain by %d real seconds, KEY SHARE held, status=%v", seconds, status)
		barrier.release()
		f.until("candidate worker to commit activation", func() bool { return f.profileStatus(next)["phase"] == "active" })
		_, err := stale.tx.Exec(t.Context(), "UPDATE routes SET name='lost' WHERE org_id=$1 AND public_id=$2", f.org, route)
		if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.ConstraintName != "message_profile_writer_check" {
			t.Fatalf("late old write: %v", err)
		}
		stale.release()
		check(true)
		next.request(t, http.MethodGet, "/api/v1/message-profiles", nil, http.StatusOK)
		if next.request(t, http.MethodGet, "/api/v1/me", nil, http.StatusOK).body["message_profiles_ready"] != true ||
			!slices.Equal(before, f.sends()) || f.pending() != 0 || f.updates() != 0 {
			t.Fatal("incomplete activation or spurious delivery")
		}
		current.Interrupt(t)
		current.WaitExit(t)
		resumed, _ := f.start(candidate, false)
		next.base = resumed.App
		check(true)
		if f.profileStatus(next)["phase"] != "active" || !slices.Equal(before, f.sends()) ||
			!scalar[bool](f, "SELECT message_id=$2 AND desired_version=$3 AND actual_version=$3 FROM deliveries WHERE org_id=$1", f.org, root, version) {
			t.Fatal("restart regressed or republished the previous Root")
		}
		if err := devmode.RegisterReceiver(f.h.InProcess.Alertmanager, resumed.Ingest); err != nil {
			t.Fatal(err)
		}
		f.changeActivationGroup(root, version, resumed.Internal)
	})
}

func (f *fixture) changeActivationGroup(root string, version int64, internal string) {
	am := f.h.InProcess.Alertmanager
	for _, status := range []string{"firing", "resolved"} {
		alert := fakealertmanager.AlertSpec{Status: status, Labels: map[string]string{
			"batch_key": "0", "team": "activation", "severity": "warning", "instance": "added"}}
		if err := am.PutAlert("Activation", "added", alert); err != nil {
			f.t.Fatal(err)
		}
		report, err := am.Notify(f.t.Context(), "Activation", fakealertmanager.NotifyOptions{Reason: "changed"})
		if err != nil || len(report.Sent) != 1 || report.Sent[0].Status/100 != 2 {
			f.t.Fatalf("fake Alertmanager: %v %v", report.Sent, err)
		}
		f.until("Quiet update to old Root: "+status, func() bool {
			return scalar[int](f, `SELECT count(*) FROM deliveries WHERE org_id=$1 AND message_id=$2
                AND desired_version > $3 AND desired_version=actual_version AND state='delivered'`, f.org, root, version) == 1
		})
		version = scalar[int64](f, "SELECT desired_version FROM deliveries WHERE org_id=$1", f.org)
		if status == "firing" {
			(api{base: internal}).request(f.t, http.MethodPost, devmode.ClockPath, object{"advance_seconds": 125}, http.StatusOK)
			f.until("new Alert reply under previous Root", func() bool {
				for _, post := range f.h.InProcess.Mattermost.Posts() {
					if post.RootID == root {
						return true
					}
				}
				return false
			})
		}
	}
	for _, post := range f.h.InProcess.Mattermost.Posts() {
		if post.ID != root && post.RootID != root {
			f.t.Fatal("replacement publication or Thread on a different Root")
		}
	}
	f.t.Logf("0.2.5 Root=%s final desired=actual=%d HTTP=%v", root, version, f.sends())
}
