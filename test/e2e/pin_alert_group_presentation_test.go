// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/db"
)

const profileProgress = "/api/v1/message-profile-upgrade"

// Only writes preparing test data use a current writer transaction. Leave
// h.exec, ordinary reads and the previous executable's connections alone.
func (h *Harness) changeFixture(t *testing.T, change func(pgx.Tx) error) {
	t.Helper()
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, h.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if err := db.Write(ctx, conn, change); err != nil {
		t.Fatal(err)
	}
}

func (h *Harness) fixtureWrite(t *testing.T, query string) {
	t.Helper()
	h.changeFixture(t, func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), query)
		return err
	})
}

func (h *Harness) fixtureChangeCount(t *testing.T, query string) int64 {
	t.Helper()
	var n int64
	h.changeFixture(t, func(tx pgx.Tx) error {
		return tx.QueryRow(t.Context(), query).Scan(&n)
	})
	return n
}

func TestPresentationStatusScopes(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	admin := newAgent(t, r.App)
	if a := admin.signIn(devAdmin, devAdminPassword); a.status != http.StatusCreated {
		t.Fatal(a.status)
	}
	token := func(permission string) patClient {
		body := draftJSON(t, profileJSON{"name": permission, "permissions": []string{permission}})
		return patClient{t: t, base: r.App, token: admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens", body, http.StatusCreated)["value"].(string)}
	}
	limited := token("message-profiles:read")
	if me := limited.json(http.MethodGet, "/api/v1/me", "", http.StatusOK); me["message_profiles_ready"] != true {
		t.Fatal("profile reader cannot tell whether profiles are active")
	}
	for _, denied := range []patClient{limited, saToken(t, r, "status-viewer", "viewer")} {
		if a := denied.do(http.MethodGet, profileProgress, ""); a.status != http.StatusForbidden {
			t.Fatalf("status read: %d", a.status)
		}
	}
	reader := token("system-status:read")
	status := reader.json(http.MethodGet, profileProgress, "", http.StatusOK)
	if len(status) != 7 || status["phase"] != "active" || status["legacy_replicas"] != float64(0) ||
		status["missing_presentations"] != float64(0) || status["draining"] != float64(0) {
		t.Fatalf("status %+v", status)
	}
	if a := reader.do(http.MethodGet, messageProfilesURL, ""); a.status != http.StatusForbidden {
		t.Fatal("status permission exposed profiles")
	}
}

// Hold the first SavePresentation before commit, after the single MVCC
// source read. The group and its presentation must still be invisible.
func pausePresentation(t *testing.T, c *compact) func() {
	t.Helper()
	h := c.h
	h.exec(t, `CREATE FUNCTION pause_presentation() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            PERFORM pg_advisory_xact_lock(262,1);
            RETURN NEW;
        END; $$;
        CREATE TRIGGER pause_presentation AFTER INSERT ON alert_group_presentations
        FOR EACH ROW WHEN (NOT NEW.legacy) EXECUTE FUNCTION pause_presentation()`)
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, h.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(262,1)"); err != nil {
		t.Fatal(err)
	}
	c.group("race", "ProfileRace")
	c.alert("race", "race-0", `{"category":"pin","pod":"p1"}`, "")
	if a := call(t, http.MethodPost, c.fam+"/groups/race/notify", `{"reason":"first notification"}`); a.status != http.StatusOK {
		t.Fatal(a.status)
	}
	eventually(t, "SavePresentation at the transaction barrier", func() bool {
		return h.count(t, fmt.Sprintf(`SELECT count(*) FROM pg_stat_activity WHERE datname=current_database()
            AND wait_event_type='Lock' AND %d=ANY(pg_blocking_pids(pid)) AND strpos(query,'SavePresentation')>0`, conn.PgConn().PID())) == 1
	})
	if h.count(t, "SELECT count(*) FROM alert_groups WHERE title='ProfileRace'") != 0 {
		t.Fatal("the group committed without its presentation")
	}
	return func() {
		t.Helper()
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

// An Organization write locks settings for update. Observe it waiting on
// the creating transaction before letting either operation return.
func racePresentationPalette(t *testing.T, c *compact, release func()) {
	t.Helper()
	api := c.api
	const path = "/api/v1/organization"
	read := api.do(http.MethodGet, path, "")
	var body profileJSON
	decode(t, read, &body)
	delete(body, "id")
	delete(body, "etag")
	body["outgoing_heartbeat"] = profileJSON{"proxy": profileJSON{"enabled": false}}
	body["message_label_exclusions"] = []string{"secret_*"}
	body["message_status_styles"].(profileJSON)["firing"] = profileJSON{"emoji": "🔥", "color": "#ef2200"}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, api.base+path, strings.NewReader(draftJSON(t, body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+api.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", read.header.Get("ETag"))
	done := make(chan int, 1)
	go func() {
		resp, err := noFollow.Do(req)
		if err != nil {
			done <- 0
			return
		}
		_ = resp.Body.Close()
		done <- resp.StatusCode
	}()
	eventually(t, "Organization settings racing Alert Group creation", func() bool {
		select {
		case code := <-done:
			t.Fatalf("palette returned before releasing the Alert Group: %d", code)
		default:
		}
		return c.h.count(t, `SELECT count(*) FROM pg_stat_activity w JOIN pg_stat_activity g
            ON g.pid=ANY(pg_blocking_pids(w.pid)) WHERE w.datname=current_database()
            AND strpos(w.query,'LockSettings')>0 AND strpos(g.query,'SavePresentation')>0`) == 1
	})
	release()
	if code := <-done; code != http.StatusOK {
		t.Fatalf("palette save: %d", code)
	}
}

func pinnedPresentation(t *testing.T, h *Harness, id string) string {
	t.Helper()
	return h.text(t, fmt.Sprintf(`SELECT to_jsonb(p)::text FROM alert_group_presentations p
        JOIN alert_groups g ON g.org_id=p.org_id AND g.id=p.alert_group_id WHERE g.public_id='%s'`, id))
}

func checkPinnedPresentation(t *testing.T, raw string, profile, org profileJSON, limit float64) {
	t.Helper()
	var row profileJSON
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		t.Fatal(err)
	}
	doc := row["document"].(profileJSON)
	if row["legacy"] != false || row["profile_id"] != profile["id"] || row["content_revision"] != profile["content_revision"] ||
		fmt.Sprintf(`"%.0f"`, row["profile_revision"]) != profile["etag"] ||
		fmt.Sprintf(`"%.0f"`, row["organization_revision"]) != org["etag"] ||
		!reflect.DeepEqual(doc["status_styles"], org["message_status_styles"]) ||
		!reflect.DeepEqual(doc["label_exclusions"], org["message_label_exclusions"]) || doc["template_root_message"] != "Root {{ .AlertGroup.Title }}" {
		t.Fatal("mixed source revisions or settings")
	}
	channels := doc["channels"].(profileJSON)
	if len(channels) != 4 {
		t.Fatal("missing channel")
	}
	_, saved := profileBlock(t, profile["document"].(profileJSON), "alerts")
	for _, name := range []string{"mattermost", "telegram", "slack", "bridge"} {
		ch := channels[name].(profileJSON)
		_, alerts := profileBlock(t, ch, "alerts")
		_, links := profileBlock(t, ch, "links")
		thread := limit
		if name == "telegram" {
			thread = limit - 1
		}
		rules, ok := links["settings"].(profileJSON)["rules"].([]any)
		if alerts["id"] != saved["id"] || alerts["settings"].(profileJSON)["limit"] != limit ||
			ch["thread"].(profileJSON)["limit"] != thread || ch["ack_timeout_notice"] != fmt.Sprintf("Ack %.0f", limit) || !ok || len(rules) == 0 {
			t.Fatalf("inconsistent %s presentation", name)
		}
	}
}

func TestPinAlertGroupPresentation(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, destinations := newCompact(t, h, r)
	api := c.api
	presets := readBuiltinProfiles(t, api)
	initial := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Pinned", "source_id": presets["detailed"]["id"]}), http.StatusCreated)
	edit := func(p profileJSON, limit int) profileJSON {
		doc := readProfile(api, p)["document"].(profileJSON)
		_, a := profileBlock(t, doc, "alerts")
		a["settings"].(profileJSON)["limit"] = limit
		doc["profile_channels"] = profileJSON{"telegram": profileJSON{"thread": profileJSON{"limit": limit - 1}}}
		doc["ack_timeout_notice"] = fmt.Sprintf("Ack %d", limit)
		return api.json(http.MethodPut, profileURL(p), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", p["etag"].(string))
	}
	old := edit(initial, 8)
	rt := impactRoute(t, h, api, c.routeOf("pin", "pin", []string{"alertname"}, destinations[:1], "Root {{ .AlertGroup.Title }}"))
	savedProfileRoute(rt, func(m profileJSON) { m["message_profile"] = profileJSON{"profile_id": old["id"]} })
	organization := func() profileJSON { return api.json(http.MethodGet, "/api/v1/organization", "", http.StatusOK) }
	before := organization()
	release := pausePresentation(t, c)
	current := edit(old, 12)
	racePresentationPalette(t, c, release)
	eventually(t, "the first committed presentation", func() bool {
		return h.count(t, "SELECT count(*) FROM alert_groups WHERE title='ProfileRace'") == 1
	})
	group := c.groupByName("ProfileRace")
	c.root(c.number(group))
	first := pinnedPresentation(t, h, group)
	checkPinnedPresentation(t, first, old, before, 8)
	next := c.fire("later", "Later", nil, map[string]string{"category": "pin", "pod": "p2"})
	checkPinnedPresentation(t, pinnedPresentation(t, h, next), current, organization(), 12)
	c.root(c.number(next))
	c.settled()
	fakes := &layoutPreview{compact: c, h: h}
	prior := fakes.sends()
	remove := profileJSON{"action": "delete_profile", "profile_id": old["id"],
		"replacements": []profileJSON{{"route_id": rt.id, "profile_id": nil}}}
	applyImpact(api, remove, analyzeImpact(api, remove))
	eventually(t, "all candidate source changes reconciled", func() bool {
		status := api.json(http.MethodGet, profileProgress, "", http.StatusOK)
		return status["dirty_sources"] == float64(0) && status["missing_presentations"] == float64(0)
	})
	if api.do(http.MethodGet, profileURL(old), "").status != http.StatusNotFound || pinnedPresentation(t, h, group) != first || fakes.sends() != prior {
		t.Fatal("deletion or backfill changed an existing presentation or sent a message")
	}
	savedProfileRoute(rt, func(m profileJSON) {
		delete(m, "destination_entries")
		m["destination_ids"] = destinations
	})
	eventually(t, "the same Alert Group published to all four Destinations", func() bool {
		return h.count(t, fmt.Sprintf(`SELECT count(*) FROM deliveries d JOIN alert_groups g
            ON g.org_id=d.org_id AND g.id=d.alert_group_id WHERE g.public_id='%s' AND d.state='delivered'`, group)) == 4
	})
	const labels = `{"category":"pin","pod":"p1"}`
	c.alert("race", "race-0", labels, `,"status":"resolved"`)
	c.notify("race", "resolved")
	eventually(t, "resolution", func() bool { return c.alertGroup(group)["status"] == "resolved" })
	c.alert("race", "race-0", labels, "")
	c.notify("race", "firing again")
	eventually(t, "Reopen in the same Alert Group", func() bool {
		return h.count(t, fmt.Sprintf("SELECT count(*) FROM alert_groups WHERE public_id='%s' AND reopen_count=1 AND status='firing'", group)) == 1
	})
	if pinnedPresentation(t, h, group) != first {
		t.Fatal("a later Destination or Reopen rebound a deleted source")
	}
}
