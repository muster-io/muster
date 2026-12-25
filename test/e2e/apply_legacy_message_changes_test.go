// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/groups"
)

// Pause the worker during the actual claim, before it can process the first
// recipient. The pending row remains visible to subsequent writers. Another
// worker skips its locked row. Neither writer needs a lock held by this test.
func pausePresentationClaim(t *testing.T, h *Harness) (wait, resume func()) {
	t.Helper()
	return pauseRouteClaim(t, h, true)
}

func pauseRouteClaim(t *testing.T, h *Harness, active bool) (wait, resume func()) {
	t.Helper()
	ctx := t.Context()
	trigger := "FOR EACH ROW WHEN (NEW.presentation_work AND NEW.leased_by IS NOT NULL)"
	if !active {
		// The old Route writer takes FOR UPDATE on its pending item when
		// coalescing saves. Pause each worker before it can lock that row.
		trigger = "FOR EACH STATEMENT"
	}
	h.exec(t, `CREATE FUNCTION pause_presentation_claim() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_LEVEL = 'STATEMENT' THEN
                IF EXISTS (SELECT FROM open_group_updates WHERE NOT presentation_work
                        AND kind='route_message_settings' AND leased_by IS NULL) THEN
                    PERFORM pg_advisory_xact_lock_shared(301,1);
                END IF;
                RETURN NULL;
            END IF;
            PERFORM pg_advisory_xact_lock(301,1);
            RETURN NEW;
        END; $$;
        CREATE TRIGGER pause_presentation_claim BEFORE UPDATE OF leased_by ON open_group_updates
        `+trigger+` EXECUTE FUNCTION pause_presentation_claim()`)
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
				blocked := h.count(t, fmt.Sprintf(`SELECT count(*) FROM pg_stat_activity WHERE datname=current_database()
                AND wait_event_type='Lock' AND position('ClaimOpenGroupUpdate' IN query)>0
                AND %d=ANY(pg_blocking_pids(pid))`, holder))
				return blocked == 1 || !active && blocked > 1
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
	h.fixtureWrite(t, fmt.Sprintf(`INSERT INTO open_group_updates(org_id,kind,route_id,requested_at,presentation_work)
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

// On reset the Mattermost parent supplies its own labels. All other channels
// follow the Route. Render a new event while the saved wake-up is still held.
func TestLegacyChannelLabelReset(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	api := c.api
	compact := readBuiltinProfiles(t, api)["compact"]
	p := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Channel labels", "source_id": compact["id"]}), http.StatusCreated)
	doc := p["document"].(profileJSON)
	_, labels := profileBlock(t, doc, "labels")
	doc["profile_channels"] = profileJSON{"mattermost": profileJSON{"changes": []profileJSON{{"id": labels["id"], "settings": profileJSON{"labels": []string{"region"}}}}}}
	api.json(http.MethodPut, profileURL(p), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", p["etag"].(string))
	rt := impactRoute(t, h, api, c.routeOf("Label reset", "reset", []string{"alertname", "system"}, dests, ""))
	savedProfileRoute(rt, func(m profileJSON) { m["message_profile"] = profileJSON{"profile_id": p["id"]} })
	savedProfileRoute(rt, func(m profileJSON) {
		delete(m, "message_profile")
		m["own_message_labels"], m["message_labels"] = true, []string{}
	})
	id := c.fire("reset", "LabelReset", nil, map[string]string{"category": "reset", "system": "displayalpha", "region": "displaybeta", "pod": "one"})
	c.root(c.number(id))
	c.settled()
	wait, resume := pausePresentationClaim(t, h)
	savedProfileRoute(rt, func(m profileJSON) { delete(m, "message_profile"); m["own_message_labels"] = false })
	wait()
	got := effectivePresentation(t, h, id, 1, 5)
	if got.OwnLabels {
		t.Fatal("retained explicit empty labels")
	}
	c.alert("reset", "reset-1", `{"category":"reset","system":"displayalpha","region":"displaybeta","pod":"two"}`, "")
	c.notify("reset", "new alerts added")
	for i, ch := range []string{"mattermost", "telegram", "slack", "bridge"} {
		want := []string{"system", "team", "namespace"}
		present, absent := "displayalpha", "displaybeta"
		if ch == "mattermost" {
			want = []string{"region"}
			present, absent = absent, present
		}
		if effective := got.Channels[ch].LegacyLabels(got.Labels); !slices.Equal(effective, want) {
			t.Fatalf("%s effective labels %v", ch, effective)
		}
		if h.count(t, fmt.Sprintf(`SELECT count(*) FROM alert_group_presentation_changes
		WHERE applied_revision=0 AND fields->'/message_labels'->>'reset'='true'
		AND fields->'/message_labels'->'value'->'%s'='%s'::jsonb`, ch, draftJSON(t, want))) != 1 {
			t.Fatalf("%s stored labels", ch)
		}
		desired := h.text(t, fmt.Sprintf(`SELECT coalesce(d.desired_text,'')||coalesce(d.desired_payload::text,'')
			FROM deliveries d JOIN destinations x ON x.org_id=d.org_id AND x.id=d.destination_id
			JOIN alert_groups g ON g.org_id=d.org_id AND g.id=d.alert_group_id
			WHERE x.public_id='%s' AND g.public_id='%s'`, dests[i], id))
		if !strings.Contains(desired, present) || strings.Contains(desired, absent) {
			t.Fatalf("%s Desired state after reset: %s", ch, desired)
		}
	}
	resume()
	c.settled()
}

func TestLegacyGroupKeyAndTeamLabel(t *testing.T) {
	h := Start(t, FakesInProcess)
	first := h.StartReplica(t, ReplicaOptions{})
	second := h.StartReplica(t, ReplicaOptions{ListenApp: ":8080", ListenIngest: ":8081", ListenInternal: ":8082"})
	c, dests := newCompact(t, h, first)
	api := c.api
	rt := impactRoute(t, h, api, c.routeOf("Before", "derived", []string{"alertname", "system"}, dests[:2], ""))
	api.json(http.MethodPost, "/api/v1/teams", `{"name":"Operations","slug":"ops","own_working_hours":false}`, http.StatusCreated)
	c.settled()
	id := c.fire("derived", "Derived", nil, map[string]string{"category": "derived", "system": "old", "cluster": "west", "owner": "ops", "pod": "one"})
	n := c.number(id)
	rootID := c.root(n).ID
	c.tgText(n)
	tgID := c.tgPost(n).ID
	c.settled()
	before := c.edits(n)[n]
	notified, tgNotified := len(c.notifications()), len(c.tg.notifications())
	grouping := func() string {
		return h.text(t, fmt.Sprintf(`SELECT jsonb_build_array(group_key_values,group_key_labels,group_key_sha256)::text FROM alert_groups WHERE public_id='%s'`, id))
	}
	key := grouping()
	// Install both triggers before pausing a claim. CREATE TRIGGER needs a
	// table lock that the blocked claim would hold until we release it.
	// Hold only the independent evaluation, on both replicas. The original
	// Route wake-up must join the new Team and render in one transaction.
	h.exec(t, `CREATE FUNCTION hold_evaluation() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		NEW.leased_by:='paused';
		NEW.lease_until:='2099-01-01 00:00:00+00';
		RETURN NEW;
	END; $$;
	CREATE TRIGGER hold_evaluation BEFORE INSERT ON open_group_updates
	FOR EACH ROW WHEN (NEW.kind='team_evaluation') EXECUTE FUNCTION hold_evaluation()`)
	wait, resume := pausePresentationClaim(t, h)
	savedProfileRoute(rt, func(m profileJSON) {
		delete(m, "message_profile")
		m["name"] = "After"
		m["policy"].(profileJSON)["language"] = "ru"
	})
	wait()
	if h.count(t, `SELECT count(*) FROM open_group_updates`) != 1 ||
		h.count(t, `SELECT count(*) FROM open_group_updates WHERE presentation_work AND kind='route_message_labels'`) != 1 {
		t.Fatal("the name with a language must enqueue just one Route wake-up")
	}
	savedProfileRoute(rt, func(m profileJSON) { delete(m, "message_profile"); m["group_key"] = []string{"alertname", "cluster"} })
	check := func(rev int64, team string) {
		t.Helper()
		p := effectivePresentation(t, h, id, rev, 5)
		if p.OwnLabels || !slices.Equal(p.Labels, []string{"cluster", team, "namespace"}) || grouping() != key {
			t.Fatalf("display labels %v, original grouping %s, now %s", p.Labels, key, grouping())
		}
	}
	check(2, "team")
	// A Snapshot classified with the old stamp can still attach an Alert.
	// Its shared barrier precedes both the save and the resumed batch.
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, h.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	snapshot, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var holder int64
	if err := snapshot.QueryRow(ctx, `SELECT pg_backend_pid() FROM alert_groups g,
		LATERAL pg_advisory_xact_lock_shared($1::int,hashint8(g.org_id)) WHERE g.public_id=$2`,
		db.TeamEvaluationLockClass, id).Scan(&holder); err != nil {
		t.Fatal(err)
	}
	other := api
	other.base = second.App
	if a := putOrganization(other, func(m profileJSON) { m["team_label"] = "owner" }); a.status != http.StatusOK {
		t.Fatalf("update %d %s", a.status, a.body)
	}
	check(3, "owner")
	if h.count(t, `SELECT count(*) FROM open_group_updates WHERE presentation_work`) != 1 ||
		h.count(t, `SELECT count(*) FROM alert_group_presentation_changes WHERE fields->'/group_key'->>'revision'='2'
		AND fields->'/team_label'->>'revision'='3' AND applied_revision=0`) != 1 {
		t.Fatal("lost the coalesced key or Team label")
	}
	resume()
	eventually(t, "the marked batch waits for the in-flight Snapshot", func() bool {
		return h.count(t, fmt.Sprintf(`SELECT count(*) FROM pg_stat_activity WHERE datname=current_database()
		AND wait_event_type='Lock' AND position('LockTeamEvaluation' IN query)>0
		AND %d=ANY(pg_blocking_pids(pid))`, holder)) == 1
	})
	// A save that already holds the Route must not be blocked on work
	// held by this waiting worker.
	if _, err := snapshot.Exec(ctx, `SELECT org_id FROM message_profile_upgrade FOR NO KEY UPDATE NOWAIT`); err != nil {
		t.Fatal(err)
	}
	if h.count(t, `SELECT count(*) FROM alert_group_presentation_changes WHERE desired_revision=3 AND applied_revision=0`) != 1 ||
		c.edits(n)[n] != before {
		t.Fatal("work committed before the Snapshot finished")
	}
	if err := snapshot.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the coalesced Route edit without the Team walk", func() bool {
		return h.count(t, `SELECT count(*) FROM open_group_updates WHERE presentation_work`) == 0 &&
			h.count(t, `SELECT count(*) FROM deliveries WHERE state='pending'`) == 0
	})
	quiet := func(explicitTeams bool) {
		t.Helper()
		after := c.edits(n)[n]
		if after.mm != before.mm+1 || after.tg != before.tg+1 || len(c.notifications()) != notified || len(c.tg.notifications()) != tgNotified ||
			c.root(n).ID != rootID || c.tgPost(n).ID != tgID {
			t.Fatalf("expected one Quiet edit per original Root message, before %+v after %+v", before, after)
		}
		if h.count(t, fmt.Sprintf(`SELECT count(*) FROM alert_group_teams a
			JOIN teams t ON a.org_id=t.org_id AND a.team_id=t.id
			JOIN alert_groups g ON a.org_id=g.org_id AND a.alert_group_id=g.id
			WHERE g.public_id='%s' AND a.rule='label' AND t.slug='ops' AND t.name='Operations'`, id)) != 1 {
			t.Fatal("the Route worker did not join Operations through the changed Team label")
		}
		for _, body := range []string{c.root(n).attachment(t).Text, c.tgText(n)} {
			if strings.Count(body, "cluster: west · owner: ops") != 1 || strings.Contains(body, "system: old") ||
				!strings.Contains(body, "Начало: ") || strings.Contains(body, "Operations") != explicitTeams ||
				strings.Contains(body, "Команды: Operations") != explicitTeams {
				t.Fatalf("explicit Teams %v, intermediate edit: %s", explicitTeams, body)
			}
		}
	}
	quiet(false)
	if h.count(t, `SELECT count(*) FROM open_group_updates WHERE kind='team_evaluation' AND leased_by='paused'`) != 1 {
		t.Fatal("missing independent evaluation")
	}
	h.fixtureWrite(t, `UPDATE open_group_updates SET leased_by=NULL,lease_until=NULL WHERE kind='team_evaluation'; NOTIFY muster_open_group_updates`)
	c.settled()
	quiet(false)
	check(3, "owner")

	// The built-in shows only Started. Select Teams explicitly through
	// the old layout API and check the already joined Team by name.
	before = c.edits(n)[n]
	savedProfileRoute(rt, selectTeamField)
	c.settled()
	quiet(true)
}

func TestLegacyPinnedCombinationRefused(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	api := c.api
	compact := readBuiltinProfiles(t, api)["compact"]
	p := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Private layout", "source_id": compact["id"]}), http.StatusCreated)
	doc := p["document"].(profileJSON)
	_, description := profileBlock(t, doc, "description")
	settings := description["settings"].(profileJSON)
	settings["enabled"] = false
	change := func(value string) {
		t.Helper()
		settings["differences"] = value
		p = api.json(http.MethodPut, profileURL(p), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", p["etag"].(string))
	}
	change("per_alert")
	rt := impactRoute(t, h, api, c.routeOf("Private", "private", []string{"alertname"}, dests[:1], ""))
	savedProfileRoute(rt, func(m profileJSON) { m["message_profile"] = profileJSON{"profile_id": p["id"]} })
	id := c.fire("private", "PrivateLayout", nil, map[string]string{"category": "private", "pod": "one"})
	c.root(c.number(id))
	c.settled()
	change("first")
	admin := newAgentSignedIn(t, h.Replicas[0])
	writer := patClient{t: t, base: h.Replicas[0].App, token: admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
		`{"name":"Legacy writer","permissions":["routes:write"]}`, http.StatusCreated)["value"].(string)}
	fakes := &layoutPreview{compact: c, h: h}
	before, sent := legacyEffects(t, h), fakes.sends()
	_, tag := rt.read()
	bad := profileRoutePut(rt, writer, func(m profileJSON) {
		delete(m, "message_profile")
		m["own_message_layout"] = true
		m["message_layout"].(profileJSON)["show_description"] = true
	})
	profileFieldError(t, bad, "/message_layout/show_description")
	for _, secret := range []string{p["id"].(string), id, description["id"].(string), "per_alert", "differences", "/document", "Private layout"} {
		if strings.Contains(string(bad.body), secret) {
			t.Fatalf("private diagnostic %s", bad.body)
		}
	}
	if _, now := rt.read(); now != tag || legacyEffects(t, h) != before || fakes.sends() != sent {
		t.Fatal("a rejected presentation changed the Route, audit, queue or deliveries")
	}
	// The same write is valid on the current parent alone.
	c.alert("private", "private-0", `{"category":"private","pod":"one"}`, `,"status":"resolved"`)
	c.notify("private", "resolved")
	eventually(t, "old variant closed", func() bool { return c.alertGroup(id)["status"] == "resolved" })
	savedProfileRoute(rt, func(m profileJSON) {
		delete(m, "message_profile")
		m["own_message_layout"] = true
		m["message_layout"].(profileJSON)["show_description"] = true
	})
}

func TestLegacyDisplayKey(t *testing.T) {
	h := Start(t, DevProcess)
	c, _ := newCompact(t, h, h.Replicas[0])
	api := c.api
	key := []string{"alertname", "system", "team"}
	rt := impactRoute(t, h, api, c.routeOf("Display", "display", key, []string{}, ""))
	setKey := func(names []string) {
		t.Helper()
		savedProfileRoute(rt, func(m profileJSON) { delete(m, "message_profile"); m["group_key"] = names })
	}
	labels := map[string]string{"category": "display", "system": "api", "severity": "warning", "pod": "one", "cluster": "west"}
	id := c.fire("first", "DisplayFirst", nil, labels)
	c.settled()
	base := pinnedPresentation(t, h, id)
	wait, resume := pausePresentationClaim(t, h)
	key = append(key, "severity")
	setKey(key)
	noWork := effectivePresentation(t, h, id, 0, 5)
	if !slices.Equal(noWork.DisplayGroupKey, key) || !slices.Equal(noWork.Labels, []string{"system", "team", "namespace"}) ||
		h.count(t, `SELECT count(*) FROM alert_group_presentation_changes WHERE desired_revision=0 AND applied_revision=0 AND fields='{}'`) != 1 ||
		h.count(t, `SELECT count(*) FROM open_group_updates`) != 0 {
		t.Fatal("adding the Severity label requested a delivery revision")
	}
	if a := putOrganization(api, func(m profileJSON) { m["severity_label"] = "priority" }); a.status != http.StatusOK {
		t.Fatalf("severity %d %s", a.status, a.body)
	}
	wait()
	key = append(key, "priority")
	setKey(key)
	pending := effectivePresentation(t, h, id, 1, 5)
	if !slices.Equal(pending.DisplayGroupKey, key) || !slices.Equal(pending.Labels, []string{"system", "team", "severity", "namespace"}) ||
		h.count(t, `SELECT count(*) FROM alert_group_presentation_changes WHERE desired_revision=1 AND applied_revision=0 AND
		fields->'/severity_label'->>'revision'='1' AND NOT (fields ? '/group_key')`) != 1 ||
		h.count(t, `SELECT count(*) FROM open_group_updates WHERE presentation_work`) != 1 ||
		pinnedPresentation(t, h, id) != base {
		t.Fatal("a key-only update lost the pending field, changed its revision or replaced the base")
	}
	resume()
	c.settled()
	// This group misses a Team label change, then reopens on the same key.
	second := c.fire("second", "DisplaySecond", nil, labels)
	raw := draftJSON(t, labels)
	c.alert("second", "second-0", raw, `,"status":"resolved"`)
	c.notify("second", "resolved")
	eventually(t, "the second recipient is closed", func() bool { return c.alertGroup(second)["status"] == "resolved" })
	if a := putOrganization(api, func(m profileJSON) { m["team_label"] = "owner" }); a.status != http.StatusOK {
		t.Fatalf("team %d %s", a.status, a.body)
	}
	c.settled()
	c.alert("second", "second-0", raw, "")
	c.notify("second", "firing again")
	eventually(t, "the second recipient reopens", func() bool {
		return h.count(t, fmt.Sprintf(`SELECT count(*) FROM alert_groups WHERE public_id='%s' AND reopen_count=1 AND status='firing'`, second)) == 1
	})
	setKey([]string{"alertname", "cluster"})
	c.settled()
	for _, tc := range []struct {
		id    string
		rev   int64
		label string
	}{{id, 3, "owner"}, {second, 1, "team"}} {
		got := effectivePresentation(t, h, tc.id, tc.rev, 5)
		if got.TeamLabel != tc.label || !slices.Equal(got.Labels, []string{"cluster", tc.label, "namespace"}) {
			t.Fatalf("group %s leaked another recipient's label: %v", tc.id, got.Labels)
		}
	}
}

func TestLegacyPinnedTemplatesRefused(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	api := c.api
	preset := readBuiltinProfiles(t, api)["compact"]
	p := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Private templates", "source_id": preset["id"]}), http.StatusCreated)
	doc := p["document"].(profileJSON)
	// Give the active Thread a separate valid line before disabling Alerts.
	doc["thread"] = profileJSON{"template": "{{ .Labels.pod }}"}
	kinds := []string{"summary", "description", "alerts"}
	change := func(text string) {
		t.Helper()
		for _, kind := range kinds {
			_, block := profileBlock(t, doc, kind)
			settings := block["settings"].(profileJSON)
			settings["enabled"], settings["template"] = false, text
		}
		p = api.json(http.MethodPut, profileURL(p), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", p["etag"].(string))
	}
	change("{{ index .Alerts 99 }}")
	rt := impactRoute(t, h, api, c.routeOf("Template check", "templates", []string{"alertname"}, dests[:1], ""))
	savedProfileRoute(rt, func(m profileJSON) { m["message_profile"] = profileJSON{"profile_id": p["id"]} })
	id := c.fire("templates", "PrivateTemplates", nil, map[string]string{"category": "templates", "pod": "one"})
	c.root(c.number(id))
	c.settled()
	change("{{ .AlertGroup.Title }}")
	admin := newAgentSignedIn(t, h.Replicas[0])
	writer := patClient{t: t, base: h.Replicas[0].App, token: admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
		`{"name":"Legacy writer","permissions":["routes:write"]}`, http.StatusCreated)["value"].(string)}
	fakes := &layoutPreview{compact: c, h: h}
	before, sent := legacyEffects(t, h), fakes.sends()
	_, tag := rt.read()
	enable := func(m profileJSON, kinds ...string) {
		delete(m, "message_profile")
		m["own_message_layout"] = true
		for _, kind := range kinds {
			m["message_layout"].(profileJSON)["show_"+kind] = true
		}
	}
	for _, kind := range kinds {
		bad := profileRoutePut(rt, writer, func(m profileJSON) { enable(m, kind) })
		profileFieldError(t, bad, "/message_layout/show_"+kind)
		_, block := profileBlock(t, doc, kind)
		for _, secret := range []string{p["id"].(string), id, block["id"].(string), "index", ".Alerts", "/document", "Private templates", "template_execution", `"line":`, `"column":`} {
			if strings.Contains(string(bad.body), secret) {
				t.Fatalf("private diagnostic %s", bad.body)
			}
		}
		if _, now := rt.read(); now != tag || legacyEffects(t, h) != before || fakes.sends() != sent {
			t.Fatalf("refused %s changed the Route, audit, work or deliveries", kind)
		}
	}
	c.alert("templates", "templates-0", `{"category":"templates","pod":"one"}`, `,"status":"resolved"`)
	c.notify("templates", "resolved")
	eventually(t, "old templates closed", func() bool { return c.alertGroup(id)["status"] == "resolved" })
	savedProfileRoute(rt, func(m profileJSON) { enable(m, kinds...) })
}
