// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration && e2e

package upgrade

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakealertmanager"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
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
		f.linkPreviousAccount()
		f.notifyWithLabels("Activation", "activation", 1, map[string]string{"region": "displaybeta"})
		f.until("previous Root", func() bool {
			return scalar[int](f, "SELECT count(*) FROM deliveries WHERE org_id=$1 AND state='delivered'", f.org) == 1
		})
		root := scalar[string](f, "SELECT message_id FROM deliveries WHERE org_id=$1", f.org)
		button := f.publishedSnooze(root, "Snooze 1 h")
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
		f.finishActivationDrain(next)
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
		f.resetPreviousLabels(next, route, root, resumed.Ingest, button)
	})
}

// The compatibility walk has finished but the messenger is still showing
// the old duration. Both actions carry the same unversioned index.
func TestPresentationDeferredSnoozeUpgrade(t *testing.T) {
	forEachServer(t, func(t *testing.T, server dbtest.Server) {
		f := openFixture(t, server)
		old, _ := f.start(previous, true)
		f.org = scalar[int64](f, "SELECT id FROM organizations")
		a := login(t, old)
		path := "/api/v1/routes/" + a.route(t, "deferred", f.destination(a))
		f.linkPreviousAccount()
		duration := func(seconds int) {
			t.Helper()
			r := a.request(t, http.MethodGet, path, nil, http.StatusOK)
			for _, field := range []string{"id", "position", "etag"} {
				delete(r.body, field)
			}
			r.body["policy"].(object)["snooze_durations_seconds"] = []int{seconds}
			if res := a.call(t.Context(), http.MethodPut, path, r.body, r.etag); res.err != nil || res.status != http.StatusOK {
				t.Fatalf("0.2.5 duration %d: %d %v", seconds, res.status, res.err)
			}
		}
		duration(300)
		f.until("initial Route settings", func() bool { return f.updates() == 0 })
		if err := devmode.RegisterReceiver(f.h.InProcess.Alertmanager, old.Ingest); err != nil {
			t.Fatal(err)
		}
		f.notify("Deferred", "deferred", 1)
		f.until("previous publication", func() bool {
			return scalar[int](f, "SELECT count(*) FROM deliveries WHERE org_id=$1 AND state='delivered'", f.org) == 1
		})
		root := scalar[string](f, "SELECT message_id FROM deliveries WHERE org_id=$1", f.org)
		button := f.publishedSnooze(root, "Snooze 5 min")
		current, _ := f.start(candidate, false)
		next := a
		next.base = current.App
		f.waitForPresentations(next)
		if err := f.h.InProcess.Mattermost.SetFault(fakeserver.Fault{Path: postsPath + "/" + root + "/patch",
			Status: http.StatusTooManyRequests, Times: 1, RetryAfterSeconds: 120, Body: "held"}); err != nil {
			t.Fatal(err)
		}
		duration(3600)
		deferred := func() bool {
			return scalar[bool](f, `SELECT d.message_id=$2 AND d.state='pending' AND d.lease_owner IS NULL
				AND d.lease_until IS NULL AND d.desired_version>d.actual_version AND d.desired_hash<>d.actual_hash
				AND d.desired_payload->'buttons' @> '[{"command":"snooze","label":"Snooze 1 h"}]'::jsonb
				FROM deliveries d WHERE d.org_id=$1`, f.org, root)
		}
		f.until("old walk finished, edit deferred", func() bool {
			return f.updates() == 0 && slices.Equal(f.sends(), []int{201, 429}) && deferred()
		})
		f.waitForPresentations(next)
		old.Interrupt(t)
		old.WaitExit(t)
		f.finishActivationDrain(next)
		if !deferred() || !slices.Equal(f.sends(), []int{201, 429}) ||
			!scalar[bool](f, `SELECT legacy AND document->'snooze_durations_seconds'='[3600]'::jsonb
				AND NOT (coalesce(document->'snooze_button_revisions','{}'::jsonb) ? '0')
				FROM alert_group_presentations WHERE org_id=$1`, f.org) ||
			!reflect.DeepEqual(button, f.publishedSnooze(root, "Snooze 5 min")) {
			t.Fatal("activation changed the deferred edit, pinned duration or original offer")
		}
		f.pressSnooze(current.Ingest, root, button)
		line, _ := current.WaitLogLine(t, "mattermost_press")
		if line["command"] != "snooze" || line["outcome"] != "not_verified" || !deferred() ||
			!scalar[bool](f, "SELECT status='firing' AND snooze_until IS NULL FROM alert_groups WHERE org_id=$1", f.org) {
			t.Fatalf("old five-minute press during retry: %v", line["outcome"])
		}
		(api{base: current.Internal}).request(t, http.MethodPost, devmode.ClockPath, object{"advance_seconds": 125}, http.StatusOK)
		f.until("confirmed edit of the same Root", func() bool {
			return scalar[bool](f, `SELECT state='delivered' AND message_id=$2 AND publications=1
				AND actual_version=desired_version AND actual_hash=desired_hash FROM deliveries WHERE org_id=$1`, f.org, root)
		})
		edited := f.publishedSnooze(root, "Snooze 1 h")
		if len(f.pressSnooze(current.Ingest, root, edited)) != 0 {
			t.Fatal("confirmed Snooze was refused")
		}
		f.until("one hour from the confirmed button", func() bool {
			return scalar[bool](f, `SELECT status='snoozed' AND abs(extract(epoch FROM (snooze_until-last_changed_at))-3600)<2
				FROM alert_groups WHERE org_id=$1`, f.org) && f.pending() == 0
		})
		t.Logf("Root=%s previous 300s rejected after 429, confirmed 3600s applied, HTTP=%v", root, f.sends())
	})
}

func (f *fixture) changeActivationGroup(root string, version int64, internal string) {
	am := f.h.InProcess.Alertmanager
	for _, status := range []string{"firing", "resolved"} {
		alert := fakealertmanager.AlertSpec{Status: status, Labels: map[string]string{
			"batch_key": "0", "team": "activation", "severity": "warning", "instance": "added", "region": "displaybeta"}}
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

func (f *fixture) linkPreviousAccount() {
	f.t.Helper()
	f.exec(`INSERT INTO account_links (org_id, public_id, user_id, messenger, connection_id, external_id, username, created_at)
		SELECT u.org_id,'AK0000000000B1',u.id,'mattermost',c.id,'u-bob','bob',u.created_at FROM users u
		JOIN connections c ON c.org_id=u.org_id WHERE u.org_id=$1 AND u.source='bootstrap' AND c.name='upgrade'`, f.org)
}

func (f *fixture) finishActivationDrain(next api) {
	t := f.t
	t.Helper()
	// This database is disposable. Age just the two real-clock
	// timestamps. Keep an ordinary lock, all work and all leases.
	barrier := f.hold("SELECT org_id FROM message_profile_upgrade WHERE org_id=$1 FOR KEY SHARE", f.org)
	seconds := int(keyring.LiveExpiry.Seconds()) + 1
	f.exec("UPDATE message_profile_upgrade SET writer_since=writer_since-make_interval(secs=>$2) WHERE org_id=$1", f.org, seconds)
	if got := f.profileStatus(next); got["draining"] != float64(1) || got["phase"] != "backfill" {
		t.Fatalf("writer age bypassed old drain: %v", got)
	}
	f.exec("UPDATE message_profile_drain SET refreshed_at=refreshed_at-make_interval(secs=>$1) WHERE registered", seconds)
	status := f.profileStatus(next)
	if status["phase"] != "backfill" || status["draining"] != float64(0) || status["legacy_leases"] != float64(0) {
		t.Fatalf("barrier after expiry: %v", status)
	}
	t.Logf("aged only writer_since and drain by %d real seconds, KEY SHARE held, status=%v", seconds, status)
	barrier.release()
	f.until("candidate worker to commit activation", func() bool { return f.profileStatus(next)["phase"] == "active" })
}

func (f *fixture) pressSnooze(ingest, root string, button object) object {
	f.t.Helper()
	conn := scalar[string](f, "SELECT public_id FROM connections WHERE org_id=$1 AND name='upgrade'", f.org)
	press := (api{base: ingest}).request(f.t, http.MethodPost, "/api/v1/callbacks/mattermost/"+conn,
		object{"post_id": root, "channel_id": "ch-alerts", "user_id": "u-bob", "context": button}, http.StatusOK)
	return press.body
}

func (f *fixture) publishedSnooze(root, label string) object {
	f.t.Helper()
	for _, post := range f.h.InProcess.Mattermost.Posts() {
		if post.ID != root {
			continue
		}
		var props struct {
			Attachments []struct {
				Actions []struct {
					ID, Name    string
					Integration struct{ Context object }
				}
			}
		}
		if err := json.Unmarshal(post.Props, &props); err != nil {
			f.t.Fatal(err)
		}
		for _, a := range props.Attachments {
			for _, b := range a.Actions {
				if b.ID == "snooze0" && b.Name == label && b.Integration.Context != nil {
					return b.Integration.Context
				}
			}
		}
	}
	f.t.Fatalf("missing Snooze button %q on %s", label, root)
	return nil
}

// This Route already owns a layout and an empty label list from 0.2.5.
// Replacing its parent requires confirmation of the loss of both choices.
func (a api) replacePreviousProfile(t *testing.T, route, profile string) object {
	t.Helper()
	path := "/api/v1/routes/" + route
	r := a.request(t, http.MethodGet, path, nil, http.StatusOK)
	direct := maps.Clone(r.body)
	for _, k := range []string{"id", "position", "etag"} {
		delete(direct, k)
	}
	direct["message_profile"] = object{"profile_id": profile}
	if res := a.call(t.Context(), http.MethodPut, path, direct, r.etag); res.err != nil || res.status != http.StatusConflict {
		t.Fatalf("unconfirmed profile assignment %d %v", res.status, res.err)
	}
	const changes = "/api/v1/message-profile-changes"
	change := object{"action": "assign_route", "route_id": route, "profile_id": profile}
	plan := a.request(t, http.MethodPost, changes+"/preview", change, http.StatusOK).body
	token, _ := plan["confirmation"].(string)
	routes := plan["routes"].([]any)
	if plan["complete"] != true || plan["applied"] != false || plan["target_id"] != route ||
		plan["etag"] != r.etag || token == "" || len(routes) != 1 {
		t.Fatal("expected a complete preview for just the unchanged 0.2.5 Route")
	}
	effect := routes[0].(object)
	before, after := effect["before"].(object), effect["after"].(object)
	if effect["id"] != route || effect["effect"] != "replace" || before["profile_id"] != nil ||
		!reflect.DeepEqual(before["message_layout"], r.body["message_layout"]) || !reflect.DeepEqual(before["message_labels"], []any{}) ||
		after["profile_id"] != profile || after["message_layout"] != nil || after["message_labels"] != nil {
		t.Fatal("preview did not identify the previous layout and explicit empty labels")
	}
	res := a.call(t.Context(), http.MethodPost, changes, object{"change": change, "confirmation": token}, plan["etag"].(string))
	if res.err != nil || res.status != http.StatusOK || res.body["applied"] != true || res.body["confirmation"] != nil ||
		!reflect.DeepEqual(res.body["routes"], routes) || !reflect.DeepEqual(res.body["profiles"], plan["profiles"]) {
		t.Fatalf("confirmed assignment differs from preview: %d %v", res.status, res.err)
	}
	return r.body
}

// Queue an explicit reset on the historical presentation. While the
// real claim waits, press the actual button issued by the previous writer.
// Both the event and the later wake-up must see the same per-channel choice.
func (f *fixture) resetPreviousLabels(a api, route, root, ingest string, button object) {
	t := f.t
	const profiles = "/api/v1/message-profiles"
	var compact any
	for _, v := range a.request(t, http.MethodGet, profiles, nil, http.StatusOK).body["items"].([]any) {
		if m := v.(object); m["system_key"] == "compact" {
			compact = m["id"]
		}
	}
	p := a.request(t, http.MethodPost, profiles, object{"name": "Channel labels", "source_id": compact}, http.StatusCreated)
	doc := p.body["document"].(object)
	for _, v := range doc["blocks"].([]any) {
		if block := v.(object); block["kind"] == "labels" {
			doc["profile_channels"] = object{"mattermost": object{"changes": []object{{"id": block["id"], "settings": object{"labels": []string{"region"}}}}}}
		}
	}
	if res := a.call(t.Context(), http.MethodPut, profiles+"/"+p.body["id"].(string), object{"document": doc}, p.body["etag"].(string)); res.err != nil || res.status != http.StatusOK {
		t.Fatalf("edit profile %d %v", res.status, res.err)
	}
	path := "/api/v1/routes/" + route
	original := a.replacePreviousProfile(t, route, p.body["id"].(string))
	save := func(ownLabels bool) {
		t.Helper()
		r := a.request(t, http.MethodGet, path, nil, http.StatusOK)
		restored := !ownLabels
		if r.body["message_profile"].(object)["profile_id"] != p.body["id"] ||
			r.body["own_message_labels"] != restored || r.body["own_message_layout"] != restored {
			t.Fatal("unexpected parent or local choices before the legacy edit")
		}
		for _, k := range []string{"id", "position", "etag", "message_profile"} {
			delete(r.body, k)
		}
		if ownLabels {
			// Reapply the previous choices through the old API before
			// resetting only labels to the new Mattermost parent.
			r.body["own_message_layout"], r.body["message_layout"] = true, original["message_layout"]
			r.body["message_labels"] = original["message_labels"]
		}
		r.body["own_message_labels"] = ownLabels
		if res := a.call(t.Context(), http.MethodPut, path, r.body, r.etag); res.err != nil || res.status != http.StatusOK {
			t.Fatalf("change labels own=%t: %d %v", ownLabels, res.status, res.err)
		}
	}
	save(true)
	f.until("previous explicit empty labels", func() bool { return f.updates() == 0 && f.pending() == 0 })
	check := func(want bool) int64 {
		t.Helper()
		got := a.request(t, http.MethodGet, path, nil, http.StatusOK).body
		ownLabels := !want
		if got["message_profile"].(object)["profile_id"] != p.body["id"] || got["own_message_labels"] != ownLabels ||
			ownLabels && !reflect.DeepEqual(got["message_labels"], []any{}) {
			t.Fatalf("wrong Route label selection, region=%t", want)
		}
		for _, field := range []string{"policy", "group_key", "matchers", "destination_entries", "own_message_layout", "message_layout"} {
			if !reflect.DeepEqual(got[field], original[field]) {
				t.Fatalf("changed previous Route %s, region=%t", field, want)
			}
		}
		ok := scalar[bool](f, `SELECT message_id=$2 AND state='delivered' AND desired_version=actual_version
			AND CASE WHEN $3 THEN jsonb_array_length(desired_payload->'key_labels')=1
				AND desired_payload#>>'{key_labels,0,name}'='region' AND desired_payload#>>'{key_labels,0,value}'='displaybeta'
			ELSE coalesce(desired_payload->'key_labels','[]'::jsonb)='[]'::jsonb END FROM deliveries WHERE org_id=$1`, f.org, root, want)
		if !ok {
			t.Fatalf("wrong Desired state on previous Root, region=%t", want)
		}
		var roots int
		for _, post := range f.h.InProcess.Mattermost.Posts() {
			if post.RootID != "" {
				continue
			}
			roots++
			if post.ID != root || strings.Contains(string(post.Props), "region=displaybeta") != want {
				t.Fatalf("wrong historical Root %s, region=%t", post.ID, want)
			}
		}
		if roots != 1 {
			t.Fatalf("%d Roots", roots)
		}
		return scalar[int64](f, "SELECT desired_version FROM deliveries WHERE org_id=$1", f.org)
	}
	before := check(false)
	f.exec(`CREATE FUNCTION pause_presentation_claim() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM pg_advisory_xact_lock(301,1); RETURN NEW; END; $$;
		CREATE TRIGGER pause_presentation_claim BEFORE UPDATE OF leased_by ON open_group_updates
		FOR EACH ROW WHEN (NEW.presentation_work AND NEW.leased_by IS NOT NULL)
		EXECUTE FUNCTION pause_presentation_claim()`)
	held := f.hold("SELECT pg_advisory_xact_lock(301,1)")
	save(false)
	held.observe("upgrade-candidate", "ClaimOpenGroupUpdate")
	if !scalar[bool](f, `SELECT p.legacy AND c.desired_revision>c.applied_revision AND c.fields->'/message_labels'->>'reset'='true'
		AND c.fields->'/message_labels'->'value'->'mattermost'='["region"]'::jsonb
		AND c.document->>'own_message_labels'='false' AND EXISTS (SELECT FROM jsonb_array_elements(c.document#>'{channels,mattermost,blocks}') b
		  WHERE b->>'kind'='labels' AND b#>'{settings,labels}'='["region"]'::jsonb)
		FROM alert_group_presentations p JOIN alert_group_presentation_changes c ON c.org_id=p.org_id AND c.alert_group_id=p.alert_group_id
		WHERE p.org_id=$1`, f.org) {
		t.Fatal("missing committed parent labels for the previous Root")
	}
	if len(f.pressSnooze(ingest, root, button)) != 0 {
		t.Fatal("0.2.5 action refused")
	}
	f.until("old Snooze before the queue", func() bool {
		return scalar[bool](f, `SELECT status='snoozed'
		AND abs(extract(epoch from (snooze_until-last_changed_at))-3600)<2 FROM alert_groups WHERE org_id=$1`, f.org) && f.pending() == 0
	})
	if version := check(true); version <= before {
		t.Fatal("old Snooze did not edit the original Root")
	}
	held.release()
	f.until("previous group reset applied", func() bool { return f.updates() == 0 && f.pending() == 0 })
	check(true)
}
