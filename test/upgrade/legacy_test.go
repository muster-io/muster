// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration && e2e

package upgrade

import (
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/devmode"
)

func checkPresentationChanges(t *testing.T, pool *pgxpool.Pool, version uint) {
	t.Helper()
	var changes, marker, pending bool
	err := pool.QueryRow(t.Context(), `SELECT to_regclass('alert_group_presentation_changes') IS NOT NULL,
        EXISTS(SELECT FROM pg_attribute WHERE attrelid='open_group_updates'::regclass
               AND attname='presentation_work' AND NOT attisdropped),
        to_regclass('presentation_changes_pending') IS NOT NULL`).Scan(&changes, &marker, &pending)
	want := version >= 91
	if err != nil || changes != want || marker != want || pending != want {
		t.Fatalf("schema %d changes=%t marker=%t pending=%t: %v", version, changes, marker, pending, err)
	}
}

// During coexistence both binaries must still understand every committed
// wake-up. A queued old claim and a second edit through the candidate must
// finish as ordinary work. Backfill alone never contacts a messenger.
func TestLegacyPresentationUpgrade(t *testing.T) {
	forEachServer(t, func(t *testing.T, server dbtest.Server) {
		f := openFixture(t, server)
		old, _ := f.start(previous, true)
		f.org = scalar[int64](f, "SELECT id FROM organizations")
		a := login(t, old)
		f.watchClaims()
		id := a.route(t, "legacy")
		if err := devmode.RegisterReceiver(f.h.InProcess.Alertmanager, old.Ingest); err != nil {
			t.Fatal(err)
		}
		f.notify("Legacy", "legacy", 1)
		f.until("previous group", func() bool {
			return scalar[int](f, "SELECT count(*) FROM alert_groups WHERE org_id=$1", f.org) == 1 && f.updates() == 0
		})
		before := f.observe("before 0091", 0)
		migrate(t, candidate, f.h.DatabaseURL)
		checkSchema(t, f.pool, schemaTip(t))
		current, _ := f.start(candidate, false)
		next := a
		next.base = current.App
		f.waitForPresentations(next)

		lock := f.hold("SELECT id FROM alert_groups WHERE org_id=$1 FOR UPDATE", f.org)
		w := f.write(a, id, "")
		if res := <-w.done; res.status != http.StatusOK || res.err != nil {
			t.Fatalf("previous edit: %d %v", res.status, res.err)
		}
		f.until("a leased, old-format wake-up", func() bool {
			return scalar[int](f, `SELECT count(*) FROM open_group_updates WHERE org_id=$1
                AND NOT presentation_work AND leased_by IS NOT NULL AND kind='route_message_settings'`, f.org) == 1
		})
		path := "/api/v1/routes/" + id
		read := next.request(t, http.MethodGet, path, nil, http.StatusOK)
		for _, k := range []string{"id", "etag", "position", "message_profile"} {
			delete(read.body, k)
		}
		read.body["policy"].(object)["language"] = "ru"
		if res := next.call(t.Context(), http.MethodPut, path, read.body, read.etag); res.err != nil || res.status != http.StatusOK {
			t.Fatalf("candidate edit: %d %v", res.status, res.err)
		}
		if scalar[int](f, "SELECT count(*) FROM open_group_updates WHERE org_id=$1 AND presentation_work", f.org) != 0 ||
			scalar[int](f, "SELECT count(*) FROM alert_group_presentation_changes WHERE org_id=$1", f.org) != 0 {
			t.Fatal("candidate work escaped during a rolling upgrade")
		}
		lock.release()
		f.until("both compatible edits drained", func() bool { return f.updates() == 0 })
		f.waitForPresentations(next)
		f.assertLegacy("legacy", 1)
		if scalar[string](f, "SELECT document->>'language' FROM alert_group_presentations WHERE org_id=$1", f.org) != "ru" ||
			f.observe("two mixed-version edits", 0) != before {
			t.Fatal("mixed writers lost an edit or affected delivery")
		}
	})
}

// The retiring executable must still scan, report and clear Route warnings
// after expansion, without treating them as configuration changes.
func TestLegacyTemplateWarningUpgrade(t *testing.T) {
	forEachServer(t, func(t *testing.T, server dbtest.Server) {
		f := openFixture(t, server)
		old, _ := f.start(previous, true)
		f.org = scalar[int64](f, "SELECT id FROM organizations")
		a := login(t, old)
		id := a.route(t, "warning", f.destination(a))
		path := "/api/v1/routes/" + id
		set := func(source any) string {
			t.Helper()
			read := a.request(t, http.MethodGet, path, nil, http.StatusOK)
			for _, k := range []string{"id", "etag", "position"} {
				delete(read.body, k)
			}
			read.body["policy"].(object)["templates"].(object)["root_message"] = source
			saved := a.call(t.Context(), http.MethodPut, path, read.body, read.etag)
			if saved.err != nil || saved.status != http.StatusOK {
				t.Fatalf("previous template save: %d %v", saved.status, saved.err)
			}
			return saved.etag
		}
		tag := set("second {{ (index .Alerts 1).Labels.disk }}")
		f.until("previous settings saved", func() bool { return f.updates() == 0 })
		migrate(t, candidate, f.h.DatabaseURL)
		checkSchema(t, f.pool, schemaTip(t))
		if err := devmode.RegisterReceiver(f.h.InProcess.Alertmanager, old.Ingest); err != nil {
			t.Fatal(err)
		}
		f.notify("PreviousTemplate", "warning", 1)
		const generation = "SELECT coalesce(template_error_generation,0) FROM routes WHERE org_id=$1 AND public_id=$2"
		f.until("previous writer sets warning", func() bool {
			return scalar[int64](f, generation, f.org, id) > 0
		})
		before := scalar[int64](f, generation, f.org, id)
		read := a.request(t, http.MethodGet, path, nil, http.StatusOK)
		if read.etag != tag || read.body["template_error"] == nil {
			t.Fatalf("previous read lost its warning or changed ETag: %s -> %s", tag, read.etag)
		}
		a.request(t, http.MethodGet, "/api/v1/routes", nil, http.StatusOK)
		w := f.write(a, id, "")
		if res := <-w.done; res.status != http.StatusOK || res.err != nil || scalar[int64](f, generation, f.org, id) != before {
			t.Fatalf("unrelated previous edit: %d %v", res.status, res.err)
		}
		f.until("previous layout edit drained", func() bool { return f.updates() == 0 })
		set(nil)
		if read := a.request(t, http.MethodGet, path, nil, http.StatusOK); read.body["template_error"] != nil ||
			!scalar[bool](f, "SELECT template_error_generation IS NULL FROM routes WHERE org_id=$1 AND public_id=$2", f.org, id) {
			t.Fatal("previous writer could not clear its warning")
		}
	})
}
