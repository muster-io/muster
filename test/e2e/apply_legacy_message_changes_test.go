// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/groups"
)

// Pause the worker during the actual claim, before it can process the first
// recipient. The pending row remains visible to subsequent writers. Another
// worker skips its locked row. Neither writer needs a lock held by this test.
func pausePresentationClaim(t *testing.T, h *Harness) (wait, resume func()) {
	t.Helper()
	ctx := t.Context()
	h.exec(t, `CREATE FUNCTION pause_presentation_claim() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            PERFORM pg_advisory_xact_lock(301,1);
            RETURN NEW;
        END; $$;
        CREATE TRIGGER pause_presentation_claim BEFORE UPDATE OF leased_by ON open_group_updates
        FOR EACH ROW WHEN (NEW.presentation_work AND NEW.leased_by IS NOT NULL)
        EXECUTE FUNCTION pause_presentation_claim()`)
	conn, err := pgx.Connect(ctx, h.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var holder int64
	if err := tx.QueryRow(ctx, "SELECT pg_backend_pid() FROM pg_advisory_xact_lock(301,1)").Scan(&holder); err != nil {
		t.Fatal(err)
	}
	return func() {
			t.Helper()
			eventually(t, "a real claim at the database barrier", func() bool {
				return h.count(t, fmt.Sprintf(`SELECT count(*) FROM pg_stat_activity WHERE datname=current_database()
                AND wait_event_type='Lock' AND position('ClaimOpenGroupUpdate' IN query)>0
                AND %d=ANY(pg_blocking_pids(pid))`, holder)) == 1
			})
		}, func() {
			t.Helper()
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
}

// Read exactly what the isolated Renderer reads, using a connection other
// than the writer's. A draft preview would take its own presentation.
func effectivePresentation(t *testing.T, h *Harness, id string, revision int64, limit int) *groups.Presentation {
	t.Helper()
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, h.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var org, group int64
	if err := conn.QueryRow(ctx, "SELECT org_id,id FROM alert_groups WHERE public_id=$1", id).Scan(&org, &group); err != nil {
		t.Fatal(err)
	}
	p, got, err := groups.ReadPresentation(ctx, conn, org, group)
	if err != nil || p == nil || got != revision {
		t.Fatalf("group %s revision %d, want %d: %v", id, got, revision, err)
	}
	for _, ch := range []string{"mattermost", "telegram", "slack", "bridge"} {
		count := 0
		for _, b := range p.Channels[ch].Blocks {
			if b.Kind == "alerts" && b.Settings["limit"] == float64(limit) {
				count++
			}
		}
		if count != 1 || p.Layouts[ch].AlertsListed != limit || p.Channels[ch].Thread["limit"] != float64(limit) {
			t.Fatalf("group %s %s revision %d: expected %d in the pinned root, layout and Thread", id, ch, got, limit)
		}
	}
	return p
}

func changeLegacyLimit(n int) func(profileJSON) {
	return func(m profileJSON) {
		delete(m, "message_profile")
		m["own_message_layout"] = true
		m["message_layout"].(profileJSON)["alerts_listed"] = n
	}
}

func legacyEffects(t *testing.T, h *Harness) string {
	t.Helper()
	return impactSnapshot(t, h) + h.text(t, `SELECT jsonb_build_array(
        (SELECT jsonb_agg(to_jsonb(c) ORDER BY alert_group_id) FROM alert_group_presentation_changes c),
        (SELECT jsonb_agg(to_jsonb(u) ORDER BY id) FROM open_group_updates u),
        (SELECT jsonb_agg(jsonb_build_array(id,desired_version,encode(desired_hash,'hex'),message_id) ORDER BY id)
         FROM deliveries))::text`)
}

func TestApplyLegacyMessageChanges(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	api := c.api
	presets := readBuiltinProfiles(t, api)
	admin := newAgentSignedIn(t, h.Replicas[0])
	writer := patClient{t: t, base: h.Replicas[0].App, token: admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
		`{"name":"Legacy writer","permissions":["routes:write"]}`, http.StatusCreated)["value"].(string)}
	rt := impactRoute(t, h, api, c.routeOf("Legacy", "legacy", []string{"alertname"}, dests[:1], ""))
	c.routeOf("Independent", "other", []string{"alertname"}, []string{}, "")
	other := c.fire("other", "Independent", nil, map[string]string{"category": "other", "pod": "other"})
	const labels = `{"category":"legacy","pod":"a"}`
	a := c.fire("first", "First", nil, map[string]string{"category": "legacy", "pod": "a"})
	c.root(c.number(a))
	c.settled()
	base := pinnedPresentation(t, h, a)
	wait, resume := pausePresentationClaim(t, h)
	if a := profileRoutePut(rt, writer, changeLegacyLimit(3)); a.status != http.StatusOK || strings.Contains(string(a.body), "message_profile") {
		t.Fatalf("legacy writer: %d %s", a.status, a.body)
	}
	wait()
	if p := effectivePresentation(t, h, a, 1, 3); p.Language != "en" {
		t.Fatal("initial language changed")
	}
	assign := func(key string) {
		change := profileJSON{"action": "assign_route", "route_id": rt.id, "profile_id": presets[key]["id"]}
		applyImpact(api, change, analyzeImpact(api, change))
	}
	assign("detailed")
	b := c.fire("second", "Second", nil, map[string]string{"category": "legacy", "pod": "b"})
	c.root(c.number(b))
	second := pinnedPresentation(t, h, b)
	effectivePresentation(t, h, b, 0, 10)
	c.alert("first", "first-0", labels, `,"status":"resolved"`)
	c.notify("first", "resolved")
	eventually(t, "first group resolved", func() bool { return c.alertGroup(a)["status"] == "resolved" })
	savedProfileRoute(rt, func(m profileJSON) {
		delete(m, "message_profile")
		m["policy"].(profileJSON)["language"] = "ru"
	})
	c.alert("first", "first-0", labels, "")
	c.notify("first", "firing again")
	eventually(t, "Reopen while the claim waits", func() bool {
		return h.count(t, fmt.Sprintf("SELECT count(*) FROM alert_groups WHERE public_id='%s' AND reopen_count=1 AND status='firing'", a)) == 1
	})
	if effectivePresentation(t, h, a, 1, 3).Language != "en" || effectivePresentation(t, h, b, 1, 10).Language != "ru" {
		t.Fatal("a closed group inherited a later language or a new group inherited an older limit")
	}

	// Detailed contains two Labels. The current Compact Route has exactly
	// one. Reject the edit even if the first recipient was already writable.
	assign("compact")
	waitForDelivery := func() {
		t.Helper()
		eventually(t, "lifecycle deliveries and Thread replies", func() bool {
			return h.count(t, `SELECT (SELECT count(*) FROM deliveries WHERE state='pending')
                + (SELECT count(*) FROM thread_replies WHERE state='pending')`) == 0
		})
	}
	waitForDelivery()
	fakes := &layoutPreview{compact: c, h: h}
	before, sent := legacyEffects(t, h), fakes.sends()
	_, tag := rt.read()
	bad := profileRoutePut(rt, writer, func(m profileJSON) {
		delete(m, "message_profile")
		m["own_message_layout"] = true
		m["message_layout"].(profileJSON)["show_labels"] = false
		m["policy"].(profileJSON)["language"] = "en"
	})
	if bad.status != http.StatusUnprocessableEntity || strings.Contains(string(bad.body), presets["detailed"]["id"].(string)) || strings.Contains(string(bad.body), b) || !strings.Contains(string(bad.body), "ambiguous_message_profile_field") ||
		!strings.Contains(string(bad.body), "/message_layout/show_labels") || !strings.Contains(string(bad.body), "Message profile editor") {
		t.Fatalf("ambiguous write %d %s", bad.status, bad.body)
	}
	if _, now := rt.read(); now != tag || legacyEffects(t, h) != before || fakes.sends() != sent {
		t.Fatal("a rejected edit changed the Route, audit, recipients, work or deliveries")
	}

	// Both groups are now open. Distinct changes accumulate and the last
	// limit wins, with an independent revision on every field.
	savedProfileRoute(rt, func(m profileJSON) {
		changeLegacyLimit(4)(m)
		m["policy"].(profileJSON)["templates"] = profileJSON{"root_message": "Saved {{ .AlertGroup.Title }}"}
	})
	savedProfileRoute(rt, changeLegacyLimit(2))
	for id, lang := range map[string]string{a: "en", b: "ru"} {
		if p := effectivePresentation(t, h, id, 3, 2); p.Language != lang || p.Root != "Saved {{ .AlertGroup.Title }}" {
			t.Fatalf("lost earlier field of %s", id)
		}
	}
	effectivePresentation(t, h, other, 0, 5)
	if h.count(t, `SELECT count(*) FROM alert_group_presentation_changes
        WHERE applied_revision=0 AND desired_revision=3
          AND fields->'/policy/templates/root_message'->>'revision'='2'
          AND fields->'/message_layout/alerts_listed'->>'revision'='3'`) != 2 ||
		h.count(t, "SELECT count(*) FROM open_group_updates WHERE presentation_work") != 1 || pinnedPresentation(t, h, a) != base || pinnedPresentation(t, h, b) != second {
		t.Fatal("incorrect progress, coalescing or immutable base")
	}
	// An independent lifecycle render must already use the desired result.
	c.alert("second", "second-1", `{"category":"legacy","pod":"b2"}`, "")
	c.notify("second", "new alerts added")
	eventually(t, "a later event sees the overlay before the worker", func() bool {
		return h.count(t, fmt.Sprintf(`SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.id=d.alert_group_id AND g.org_id=d.org_id
            WHERE g.public_id='%s' AND (d.desired_text LIKE '%%Saved Second%%' OR d.desired_payload::text LIKE '%%Saved Second%%')`, b)) > 0
	})
	resume()
	c.settled()
	waitForDelivery()
	if h.count(t, "SELECT count(*) FROM alert_group_presentation_changes WHERE desired_revision=3 AND applied_revision=3") != 2 {
		t.Fatal("pending revisions remained")
	}
	before, sent = legacyEffects(t, h), fakes.sends()
	h.exec(t, fmt.Sprintf(`INSERT INTO open_group_updates(org_id,kind,route_id,requested_at,presentation_work)
        SELECT org_id,'route_message_settings',id,updated_at,true FROM routes WHERE public_id='%s';
        NOTIFY muster_open_group_updates`, rt.id))
	c.settled()
	if legacyEffects(t, h) != before || fakes.sends() != sent {
		t.Fatal("a repeated claim wrote another Desired state or sent an edit")
	}
}

func TestLegacyResetAndMove(t *testing.T) {
	h := Start(t, DevProcess)
	c, _ := newCompact(t, h, h.Replicas[0])
	api := c.api
	presets := readBuiltinProfiles(t, api)
	p := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Mutable parent", "source_id": presets["compact"]["id"]}), http.StatusCreated)
	setLimit := func(limit int) {
		doc := readProfile(api, p)["document"].(profileJSON)
		_, a := profileBlock(t, doc, "alerts")
		a["settings"].(profileJSON)["limit"] = limit
		p = api.json(http.MethodPut, profileURL(p), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", p["etag"].(string))
	}
	setLimit(7)
	rt := impactRoute(t, h, api, c.routeOf("Reset", "reset", []string{"alertname"}, []string{}, ""))
	savedProfileRoute(rt, func(m profileJSON) { m["message_profile"] = profileJSON{"profile_id": p["id"]} })
	id := c.fire("reset", "Reset", nil, map[string]string{"category": "reset", "pod": "p"})
	base := pinnedPresentation(t, h, id)
	wait, resume := pausePresentationClaim(t, h)
	savedProfileRoute(rt, func(m profileJSON) {
		changeLegacyLimit(3)(m)
		m["own_message_labels"], m["message_labels"] = true, []string{}
	})
	wait()
	effectivePresentation(t, h, id, 1, 3)
	savedProfileRoute(rt, func(m profileJSON) { delete(m, "message_profile"); m["own_message_layout"] = false })
	setLimit(9)
	if a := putOrganization(api, func(m profileJSON) { m["time_zone"] = "Asia/Tokyo" }); a.status != http.StatusOK {
		t.Fatalf("settings %d %s", a.status, a.body)
	}
	if h.count(t, `SELECT count(*) FROM alert_group_presentation_changes
        WHERE desired_revision=3 AND applied_revision=0
          AND fields->'/message_layout/alerts_listed'->>'reset'='true'
          AND fields->'/message_layout/alerts_listed'->>'revision'='2'
          AND fields->'/message_layout/alerts_listed'->'value'->>'bridge'='7'
          AND fields->'/message_labels'->>'revision'='1'
          AND fields->'/time_zone'->>'revision'='3'`) != 1 {
		t.Fatal("reset rebound or removed another field")
	}
	if n := api.json(http.MethodPost, rt.path+"/move-open-alert-groups", "", http.StatusOK)["moved"]; n != float64(1) {
		t.Fatalf("moved %v", n)
	}
	if a := api.do(http.MethodDelete, rt.path, ""); a.status != http.StatusNoContent {
		t.Fatalf("delete %d %s", a.status, a.body)
	}
	check := func() {
		t.Helper()
		got := effectivePresentation(t, h, id, 3, 7)
		if got.Route != rt.id || got.TimeZone != "Asia/Tokyo" || !got.OwnLabels || got.Labels == nil || len(got.Labels) != 0 || pinnedPresentation(t, h, id) != base {
			t.Fatal("move changed the base, reset the explicit empty label list or lost an Organization setting")
		}
	}
	check()
	if h.count(t, `SELECT count(*) FROM alert_group_presentation_changes c JOIN routes r
        ON r.org_id=c.org_id AND r.id=c.work_route_id WHERE r.is_default`) != 1 {
		t.Fatal("lost pending work on move")
	}
	resume()
	c.settled()
	check()
	if h.count(t, "SELECT count(*) FROM alert_group_presentation_changes WHERE desired_revision=applied_revision") != 1 {
		t.Fatal("moved work was not completed")
	}
	def := impactRoute(t, h, api, h.text(t, "SELECT public_id FROM routes WHERE is_default AND deleted_at IS NULL"))
	savedProfileRoute(def, changeLegacyLimit(4))
	c.settled()
	effectivePresentation(t, h, id, 4, 4)
}
