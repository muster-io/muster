// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration && e2e

package upgrade

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
)

func checkEditorExpansion(t *testing.T, pool *pgxpool.Pool, schema uint) {
	t.Helper()
	var columns, triggers, constraints, tables int
	err := pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM pg_attribute WHERE NOT attisdropped AND
			(attrelid,attname) IN ((to_regclass('destinations'),'is_test'),
				(to_regclass('message_profile_upgrade'),'editor_ready'),
				(to_regclass('message_profile_upgrade'),'editor_since'),
				(to_regclass('message_profile_drain'),'editor_legacy_at'),
				(to_regclass('message_profile_drain'),'editor_claim_revision'))),
		(SELECT count(*) FROM pg_trigger WHERE tgenabled='O'
			AND tgname IN ('replica_editor_history','editor_retained_claim','replica_profile_drain')),
		(SELECT count(*) FROM pg_constraint WHERE convalidated
			AND conname IN ('editor_ready_check','destinations_test_messenger_check')),
		(SELECT count(*) FROM pg_class WHERE relname IN
			('message_test_sessions','message_test_operations','message_test_posts'))`).
		Scan(&columns, &triggers, &constraints, &tables)
	if err != nil || schema < editorSchema && tables != 0 || schema >= editorSchema && tables != 3 ||
		schema >= markerSchema && (columns != 5 || triggers != 4 || constraints != 2) ||
		schema < markerSchema && (columns != 0 || triggers != 0 || constraints != 0) {
		t.Fatalf("schema %d editor columns=%d triggers=%d validated=%d session tables=%d: %v",
			schema, columns, triggers, constraints, tables, err)
	}
}

// A Destination on a separate Connection remains available while the
// Mattermost retry keeps its limiter on hold. Only the candidate knows
// is_test. Each process writes through its own version of the API.
func (f *fixture) markAcrossVersions(old, next api, id string, original response) string {
	t := f.t
	t.Helper()
	path := "/api/v1/destinations/" + id
	first := next.request(t, http.MethodGet, path, nil, http.StatusOK)
	if first.body["is_test"] != false || first.etag != original.etag || first.body["connection_id"] != original.body["connection_id"] {
		t.Fatal("expansion did not preserve an ordinary Destination")
	}
	const preview = "/api/v1/message-test-targets/preview"
	input := object{"destination_id": id, "editor_id": "upgrade"}
	warning := next.request(t, http.MethodPost, preview, input, http.StatusOK).body
	if warning["confirmation_required"] != true || warning["chat_id"] != fakebridge.ChannelAlerts ||
		warning["destination_etag"] != first.etag || warning["destination_name"] != original.body["name"] {
		t.Fatal("ordinary warning did not match the previous Destination")
	}
	input["confirmation"] = warning["confirmation"]
	next.request(t, http.MethodPost, preview, input, http.StatusOK)
	body := object{"type": "bridge", "connection_id": original.body["connection_id"], "channel_id": original.body["channel_id"],
		"name": original.body["name"], "limiter": original.body["limiter"], "mentions": noMentions(), "is_test": true}
	marked := next.call(t.Context(), http.MethodPut, path, body, first.etag)
	if marked.err != nil || marked.status != http.StatusOK || marked.body["is_test"] != true || marked.etag == first.etag {
		t.Fatalf("candidate mark: status %d, %v", marked.status, marked.err)
	}
	read := old.request(t, http.MethodGet, path, nil, http.StatusOK)
	if _, exposed := read.body["is_test"]; exposed || read.etag != marked.etag {
		t.Fatal("previous process lost the revision or exposed a new field")
	}
	delete(body, "is_test")
	body["name"] = "changed-by-previous"
	updated := old.call(t.Context(), http.MethodPut, path, body, read.etag)
	if updated.err != nil || updated.status != http.StatusOK || updated.body["name"] != body["name"] ||
		updated.etag == marked.etag || updated.etag == "" {
		t.Fatalf("previous PUT after expansion: status %d, %v", updated.status, updated.err)
	}
	again := next.request(t, http.MethodGet, path, nil, http.StatusOK)
	if again.body["is_test"] != true || again.body["name"] != body["name"] || again.etag != updated.etag ||
		!scalar[bool](f, "SELECT is_test AND name=$3 FROM destinations WHERE org_id=$1 AND public_id=$2", f.org, id, body["name"]) {
		t.Fatal("previous PUT lost the mark")
	}
	next.request(t, http.MethodPost, preview, input, http.StatusConflict)
	t.Logf("ordinary %s, marked %s, old GET/PUT 200, retained is_test=true %s, old confirmation 409",
		first.etag, marked.etag, updated.etag)
	return updated.etag
}

func (f *fixture) editorClosed(next api, replica, id string, profiles bool) {
	t := f.t
	t.Helper()
	me := next.request(t, http.MethodGet, "/api/v1/me", nil, http.StatusOK).body
	if me["message_tests_ready"] != false || me["message_profiles_ready"] != profiles ||
		!scalar[bool](f, `SELECT NOT u.editor_ready AND u.editor_since IS NULL AND (u.phase='active')=$3
			AND r.message_profile_phase=2 AND h.editor_legacy_at >= r.refreshed_at
			FROM message_profile_upgrade u JOIN replicas r ON r.replica_id=$2
			CROSS JOIN message_profile_drain h WHERE u.org_id=$1 AND h.singleton`, f.org, replica, profiles) {
		t.Fatalf("expected editor gate closed and Message profile readiness=%t for %s", profiles, replica)
	}
	// Use a checked target and a real built-in, even during backfill. An
	// invalid body could be refused by validation before reaching the gate.
	in := object{"destination_id": id, "editor_id": "upgrade"}
	proof := next.request(t, http.MethodPost, "/api/v1/message-test-targets/preview", in, http.StatusOK)
	in["confirmation"], in["acknowledge_ordinary"] = proof.body["confirmation"], true
	in["draft"] = object{"channel": "bridge", "source": object{"example": "single_alert"},
		"profile_id": scalar[string](f, "SELECT public_id FROM message_profiles WHERE org_id=$1 AND system_key='compact'", f.org)}
	next.request(t, http.MethodPost, "/api/v1/message-test-sessions", in, http.StatusNotImplemented)
	checkEditorExpansion(t, f.pool, editorSchema)
	if scalar[int](f, `SELECT (SELECT count(*) FROM message_test_sessions WHERE org_id=$1)
		+ (SELECT count(*) FROM message_test_operations WHERE org_id=$1)
		+ (SELECT count(*) FROM message_test_posts WHERE org_id=$1)`, f.org) != 0 ||
		f.deliverySnapshot().calls[1] != 0 || len(f.h.InProcess.Bridge.Messages()) != 0 ||
		scalar[int](f, "SELECT count(*) FROM thread_replies WHERE org_id=$1", f.org) != 0 ||
		scalar[int](f, "SELECT count(*) FROM audit_log WHERE org_id=$1 AND action='destination.tested'", f.org) != 0 {
		t.Fatal("editor checks caused a messenger write, Thread reply or Destination test")
	}
	t.Logf("support=2 profiles_ready=%t editor_ready=false editor operations=0 bridge sends=0", profiles)
}

// TestEditorUpgrade starts with real old work, a successful Publication
// and a second one waiting after a 429. The old API remains in use across
// expansion and a candidate restart. Only the dev clock advances the retry.
func TestEditorUpgrade(t *testing.T) {
	forUpgradePair(t, false, func(t *testing.T, server dbtest.Server) {
		f := openFixture(t, server)
		old, oldID := f.start(previous, true)
		start := previous.previousSchema()
		checkSchema(t, f.pool, start)
		checkEditorExpansion(t, f.pool, start)
		f.org = scalar[int64](f, "SELECT id FROM organizations")
		a := login(t, old)
		profiles := start == profileSchema
		oldSupport := 0
		if profiles {
			oldSupport = 2
			f.until("C-44 activation before expansion", func() bool { return f.profileStatus(a)["phase"] == "active" })
			if a.request(t, http.MethodGet, "/api/v1/me", nil, http.StatusOK).body["message_profiles_ready"] != true {
				t.Fatal("previous Message profiles not ready")
			}
		}
		id := f.bridgeDestination(a)
		path := "/api/v1/destinations/" + id
		original := a.request(t, http.MethodGet, path, nil, http.StatusOK)
		if _, exposed := original.body["is_test"]; exposed || original.etag == "" {
			t.Fatal("unexpected previous Destination shape")
		}
		before := f.seed(a, old, oldID)
		checkSchema(t, f.pool, start)
		current, currentID := f.start(candidate, false)
		checkSchema(t, f.pool, schemaTip(t))
		next := a
		next.base = current.App
		if !old.Running() || !slices.Contains(f.registrations(), oldID) ||
			scalar[int](f, "SELECT message_profile_phase FROM replicas WHERE replica_id=$1", oldID) != oldSupport {
			t.Fatalf("lost previous support %d during expansion", oldSupport)
		}
		if !profiles {
			f.waitForPresentations(next)
		}
		f.editorClosed(next, currentID, id, profiles)
		tag := f.markAcrossVersions(a, next, id, original)
		if f.observe("mixed marker writes", 1, 201, 429) != before || f.updates() != 0 {
			t.Fatal("marker writes changed old work")
		}
		current.Interrupt(t)
		current.WaitExit(t)
		if !slices.Equal(f.registrations(), []string{oldID}) || a.request(t, http.MethodGet, path, nil, http.StatusOK).etag != tag {
			t.Fatal("previous API did not remain usable without the candidate")
		}
		resumed, newID := f.start(candidate, false)
		next.base = resumed.App
		checkSchema(t, f.pool, editorSchema)
		d := next.request(t, http.MethodGet, path, nil, http.StatusOK)
		if d.body["is_test"] != true || d.etag != tag || d.body["name"] != "changed-by-previous" ||
			f.observe("candidate restart", 1, 201, 429) != before {
			t.Fatal("restart lost previous work or the marker")
		}
		f.editorClosed(next, newID, id, profiles)
		refresh := scalar[time.Time](f, "SELECT refreshed_at FROM replicas WHERE replica_id=$1", oldID)
		old.Interrupt(t)
		old.WaitExit(t)
		if !slices.Equal(f.registrations(), []string{newID}) ||
			!scalar[bool](f, "SELECT editor_legacy_at >= $1 FROM message_profile_drain WHERE singleton", refresh) {
			t.Fatal("old registration or its removal was not recorded")
		}
		if !profiles {
			f.finishActivationDrain(next)
		}
		(api{base: resumed.Internal}).request(t, http.MethodPost, devmode.ClockPath, object{"advance_seconds": 125}, http.StatusOK)
		f.until("candidate retry of the previous delivery", func() bool {
			return f.pending() == 0 && slices.Equal(f.sends(), []int{201, 429, 201})
		})
		f.observe("original work finished", 0, 201, 429, 201)
		if !scalar[bool](f, `SELECT EXISTS(SELECT FROM upgrade_claims old JOIN upgrade_claims next
			ON next.org_id=$1 AND next.delivery_id=old.delivery_id AND next.seq>old.seq
			WHERE old.org_id=$1 AND old.owner=$2 AND next.owner=$3)`, f.org, oldID, newID) ||
			f.updates() != 0 || scalar[int](f, "SELECT count(*) FROM deliveries WHERE org_id=$1", f.org) != 2 {
			t.Fatal("expected a handover of the same delivery and no extra work")
		}
		f.editorClosed(next, newID, id, true)
	})
}
