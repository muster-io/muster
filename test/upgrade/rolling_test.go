// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration && e2e

package upgrade

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakealertmanager"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/test/e2e"
)

type object = map[string]any

// The same user drives both listeners. No session or receiver credentials
// go in the evidence, including on an unexpected HTTP response.
type api struct {
	base    string
	csrf    string
	cookies []*http.Cookie
}

type response struct {
	status  int
	body    object
	etag    string
	cookies []*http.Cookie
	err     error
}

func (a api) call(ctx context.Context, method, path string, body object, etag string) response {
	var input io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return response{err: err}
		}
		input = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, input)
	if err != nil {
		return response{err: err}
	}
	for _, c := range a.cookies {
		req.AddCookie(c)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.csrf != "" {
		req.Header.Set("X-CSRF-Token", a.csrf)
	}
	if etag != "" {
		req.Header.Set("If-Match", etag)
	}
	client := http.Client{Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return response{err: err}
	}
	defer res.Body.Close()
	result := response{status: res.StatusCode, etag: res.Header.Get("ETag"), cookies: res.Cookies()}
	if res.StatusCode/100 == 2 && path != "/health/ready" {
		result.err = json.NewDecoder(res.Body).Decode(&result.body)
	}
	return result
}

func (a api) request(t *testing.T, method, path string, body object, want int) response {
	t.Helper()
	res := a.call(t.Context(), method, path, body, "")
	if res.err != nil || res.status != want {
		t.Fatalf("%s %s: status=%d want=%d err=%v", method, path, res.status, want, res.err)
	}
	return res
}

func login(t *testing.T, r *e2e.Replica) api {
	a := api{base: r.App}
	res := a.request(t, http.MethodPost, "/api/v1/sessions", object{"login": devmode.AdminEmail, "password": devmode.AdminPassword}, http.StatusCreated)
	a.csrf, a.cookies = res.body["csrf_token"].(string), res.cookies
	return a
}

func (a api) team(t *testing.T, name string) string {
	return a.request(t, http.MethodPost, "/api/v1/teams", object{"name": name, "slug": name, "own_working_hours": false}, http.StatusCreated).body["id"].(string)
}

func noMentions() object {
	mentions := object{}
	for _, event := range []string{"new_alert_group", "new_alerts", "reopen", "ack_timeout", "snooze_ended", "rise_to_urgent"} {
		mentions[event] = object{"everyone": "none", "user_ids": []string{}, "groups": []string{}}
	}
	return mentions
}

func (f *fixture) destination(a api) string {
	conn := a.request(f.t, http.MethodPost, "/api/v1/connections", object{"type": "mattermost", "name": "upgrade",
		"server_url": f.h.Fakes.Mattermost, "bot_token": "mm-dev-token", "proxy": object{"enabled": false},
		"limiter": object{"limit": 50, "per_seconds": 1}}, http.StatusCreated)
	return a.request(f.t, http.MethodPost, "/api/v1/destinations", object{"type": "mattermost", "name": "upgrade", "team_id": fakemattermost.TeamID,
		"connection_id": conn.body["id"], "channel_id": fakemattermost.ChannelAlerts, "mentions": noMentions(), "limiter": object{"limit": 50, "per_seconds": 1}},
		http.StatusCreated).body["destination"].(object)["id"].(string)
}

func (a api) route(t *testing.T, team string, destinations ...string) string {
	profiles := a.request(t, http.MethodGet, "/api/v1/route-profiles", nil, http.StatusOK)
	var policy object
	for _, item := range profiles.body["items"].([]any) {
		if p := item.(object); p["id"] == "paging" {
			policy = p["policy"].(object)
		}
	}
	if policy == nil {
		t.Fatal("missing Paging Route profile")
	}
	body := object{"name": team, "group_key": []string{"alertname", "batch_key"}, "policy": policy,
		"matchers": []object{{"label": "team", "op": "=", "value": team}}}
	if len(destinations) > 0 {
		body["destination_ids"] = destinations
	}
	return a.request(t, http.MethodPost, "/api/v1/routes", body, http.StatusCreated).body["id"].(string)
}

func (f *fixture) notify(name, team string, count int) {
	f.notifyWithLabels(name, team, count, nil)
}

func (f *fixture) notifyWithLabels(name, team string, count int, extra map[string]string) {
	am := f.h.InProcess.Alertmanager
	if _, err := am.PutGroup(name, fakealertmanager.GroupSpec{Receiver: devmode.IntegrationReceiver, Route: "{}", Labels: map[string]string{"alertname": name}}); err != nil {
		f.t.Fatal(err)
	}
	for i := range count {
		key := fmt.Sprint(i)
		labels := map[string]string{"batch_key": key, "team": team, "severity": "warning"}
		maps.Copy(labels, extra)
		if err := am.PutAlert(name, key, fakealertmanager.AlertSpec{Labels: labels}); err != nil {
			f.t.Fatal(err)
		}
	}
	report, err := am.Notify(f.t.Context(), name, fakealertmanager.NotifyOptions{Reason: "first notification"})
	if err != nil || len(report.Sent) != 1 || report.Sent[0].Status/100 != 2 || report.Sent[0].Listed != count {
		f.t.Fatalf("fake Alertmanager: %v %v", report.Sent, err)
	}
}

const postsPath = "/api/v4/posts"

// Capture every committed acquisition, even if a 429 releases the lease
// before the caller can sample it. This probe never writes a product row.
func (f *fixture) watchClaims() {
	f.exec(`CREATE TABLE upgrade_claims (
        seq bigserial PRIMARY KEY, org_id bigint, delivery_id bigint, owner text, deadline timestamptz
    );
    CREATE FUNCTION observe_claim() RETURNS trigger LANGUAGE plpgsql AS $$
    BEGIN
        INSERT INTO upgrade_claims(org_id,delivery_id,owner,deadline)
        VALUES (NEW.org_id,NEW.id,NEW.lease_owner,NEW.lease_until);
        RETURN NEW;
    END; $$;
    CREATE TRIGGER observe_claim AFTER UPDATE OF lease_owner ON deliveries
        FOR EACH ROW WHEN (NEW.lease_owner IS NOT NULL)
        EXECUTE FUNCTION observe_claim()`)
}

func (f *fixture) sends() []int {
	var codes []int
	for _, req := range f.h.InProcess.Mattermost.Requests() {
		if strings.HasPrefix(req.Path, postsPath) && req.Method != http.MethodGet {
			codes = append(codes, req.Status)
		}
	}
	return codes
}

func (f *fixture) pending() int {
	return scalar[int](f, `SELECT count(*) FROM deliveries WHERE org_id=$1 AND state='pending'`, f.org)
}

func (f *fixture) updates() int {
	return scalar[int](f, `SELECT count(*) FROM open_group_updates WHERE org_id=$1`, f.org)
}

func (f *fixture) observe(stage string, wantPending int, codes ...int) string {
	f.t.Helper()
	data := scalar[string](f, `SELECT coalesce(jsonb_agg(jsonb_build_array(id,alert_group_id,state,message_id,desired_version,
        encode(desired_hash,'hex'),actual_version,lease_owner) ORDER BY id)::text,'[]') FROM deliveries WHERE org_id=$1`, f.org)
	claims := scalar[string](f, `SELECT coalesce(jsonb_agg(jsonb_build_array(delivery_id,owner,deadline) ORDER BY seq)::text,'[]')
        FROM upgrade_claims WHERE org_id=$1`, f.org)
	leased := scalar[int](f, `SELECT count(*) FROM deliveries WHERE org_id=$1 AND lease_until IS NOT NULL`, f.org)
	pending := f.pending()
	calls := f.sends()
	roots := f.h.InProcess.Mattermost.Posts()
	f.t.Logf("%s registrations=%v updates=%d pending=%d leased=%d claims=%s deliveries=%s fake_requests=%v roots=%d",
		stage, f.registrations(), f.updates(), pending, leased, claims, data, calls, len(roots))
	published := 0
	for _, code := range codes {
		if code == http.StatusCreated {
			published++
		}
	}
	if pending != wantPending || leased != 0 || !slices.Equal(calls, codes) || len(roots) != published {
		f.t.Fatalf("%s: unexpected queue, delivery leases or fake requests", stage)
	}
	for _, root := range roots {
		if root.RootID != "" || len(root.Edits) != 0 || root.DeleteAt != 0 || root.ID == "" ||
			!scalar[bool](f, `SELECT EXISTS(SELECT FROM deliveries WHERE org_id=$1 AND message_id=$2 AND state='delivered'
                AND desired_version=actual_version AND desired_hash=actual_hash)`, f.org, root.ID) {
			f.t.Fatalf("unexpected root or mismatched delivery for %s", root.ID)
		}
	}
	return data
}

func (f *fixture) seed(a api, r *e2e.Replica, oldID string) string {
	f.watchClaims()
	a.route(f.t, "send", f.destination(a))
	if err := devmode.RegisterReceiver(f.h.InProcess.Alertmanager, r.Ingest); err != nil {
		f.t.Fatal(err)
	}
	f.notify("Delivered", "send", 1)
	f.until("the old Root message", func() bool {
		return scalar[int](f, "SELECT count(*) FROM deliveries WHERE org_id=$1 AND state='delivered'", f.org) == 1
	})
	if err := f.h.InProcess.Mattermost.SetFault(fakeserver.Fault{Path: postsPath, Status: http.StatusTooManyRequests,
		Times: 1, RetryAfterSeconds: 120, Body: "held"}); err != nil {
		f.t.Fatal(err)
	}
	f.notify("Queued", "send", 1)
	f.until("a pending delivery released for retry", func() bool {
		return slices.Equal(f.sends(), []int{201, 429}) && scalar[int](f, `SELECT count(*) FROM deliveries
            WHERE org_id=$1 AND state='pending' AND lease_owner IS NULL AND next_attempt_at>created_at`, f.org) == 1
	})
	if scalar[int](f, "SELECT count(DISTINCT delivery_id) FROM upgrade_claims WHERE org_id=$1 AND owner=$2 AND deadline IS NOT NULL", f.org, oldID) != 2 {
		f.t.Fatal("previous replica did not claim both deliveries")
	}
	return f.observe("before expansion", 1, 201, 429)
}

type writer struct {
	id, etag, owner string
	done            chan response
}

// The first request changes the owner and waits on LockOwningTeam before
// accessing routes in its transaction. The other reaches the AFTER trigger
// on the expanded schema. Neither request uses a candidate-only field.
func (f *fixture) write(a api, id, owner string) writer {
	path := "/api/v1/routes/" + id
	current := a.request(f.t, http.MethodGet, path, nil, http.StatusOK)
	body := current.body
	for _, field := range []string{"id", "etag", "position"} {
		delete(body, field)
	}
	if owner != "" {
		body["owning_team_id"] = owner
	}
	body["own_message_layout"] = true
	body["message_layout"].(object)["alerts_listed"] = 3
	body["message_layout"].(object)["order"] = []string{"fields", "labels", "alerts", "text"}
	w := writer{id: id, etag: current.etag, owner: owner, done: make(chan response, 1)}
	ctx := f.t.Context()
	go func() { w.done <- a.call(ctx, http.MethodPut, path, body, w.etag) }()
	return w
}

func (f *fixture) waitingFor(w writer, b *barrier, op string) {
	f.t.Helper()
	if b.waiter != b.blocked("upgrade-previous", op) {
		f.t.Fatal("lost the original blocked writer")
	}
	select {
	case res := <-w.done:
		f.t.Fatalf("early HTTP response for %s: %d %v", w.id, res.status, res.err)
	default:
	}
	var before bool
	err := f.pool.QueryRow(f.t.Context(), `SELECT r.message_layout IS NULL AND r.owning_team_id IS NULL
        AND NOT EXISTS(SELECT FROM audit_log a WHERE a.org_id=$1 AND a.action='route.updated' AND a.resource_public_id=r.public_id)
        FROM routes r WHERE r.org_id=$1 AND r.public_id=$2`, f.org, w.id).Scan(&before)
	if err != nil || !before {
		f.t.Fatalf("Route %s changed before commit: %v", w.id, err)
	}
}

func (f *fixture) finish(a api, w writer, b *barrier) {
	f.t.Helper()
	b.release()
	var res response
	select {
	case res = <-w.done:
	case <-time.After(10 * time.Second):
		f.t.Fatalf("late PUT %s did not complete", w.id)
	}
	if res.err != nil || res.status != http.StatusOK || res.etag == w.etag || res.etag == "" {
		f.t.Fatalf("PUT %s: status=%d ETag=%s err=%v", w.id, res.status, res.etag, res.err)
	}
	saved := a.request(f.t, http.MethodGet, "/api/v1/routes/"+w.id, nil, http.StatusOK)
	if saved.etag != res.etag || saved.body["own_message_layout"] != true || saved.body["message_layout"].(object)["alerts_listed"] != float64(3) ||
		w.owner != "" && saved.body["owning_team_id"] != w.owner ||
		!scalar[bool](f, `SELECT r.message_layout->>'alerts_listed'='3' AND
            (SELECT count(*) FROM audit_log a WHERE a.org_id=$1 AND a.action='route.updated' AND a.resource_public_id=r.public_id)=1
            FROM routes r WHERE r.org_id=$1 AND r.public_id=$2`, f.org, w.id) {
		f.t.Fatalf("missing late Route write or its audit for %s", w.id)
	}
	f.t.Logf("late commit route=%s writer_backend=%d HTTP=%d etag=%s -> %s alerts_listed=3 audit=1", w.id, b.waiter, res.status, w.etag, res.etag)
}

// TestRollingUpgrade uses the normal drain of v0.2.5. Its registration
// disappears before its HTTP server has finished the two outstanding PUTs.
func TestRollingUpgrade(t *testing.T) {
	forEachServer(t, func(t *testing.T, server dbtest.Server) {
		f := openFixture(t, server)
		old, oldID := f.start(previous, true)
		checkSchema(t, f.pool, baselineSchema)
		f.org = scalar[int64](f, "SELECT id FROM organizations")
		a := login(t, old)
		owner := a.team(t, "barrier")
		late := a.route(t, "late")
		advanced := a.route(t, "advanced")
		batch := a.route(t, "resume")
		before := f.seed(a, old, oldID)
		f.notify("BeforeGuard", "late", 1)
		f.notify("AfterGuard", "advanced", 1)
		f.until("groups of the two retiring Route writers", func() bool {
			return scalar[int](f, `SELECT count(*) FROM alert_groups g JOIN routes r ON r.org_id=$1 AND r.id=g.route_id
                WHERE g.org_id=$1 AND r.public_id IN ($2,$3)`, f.org, late, advanced) == 2
		})
		f.until("old configuration work to settle", func() bool { return f.updates() == 0 })

		// Holding a Route here would block the expand DDL itself. This Team
		// row is checked by the old Route transaction before LockRoute.
		first := f.hold("SELECT id FROM teams WHERE org_id=$1 AND public_id=$2 FOR UPDATE", f.org, owner)
		w1 := f.write(a, late, owner)
		first.observe("upgrade-previous", "LockOwningTeam")
		f.waitingFor(w1, first, "LockOwningTeam")
		checkSchema(t, f.pool, baselineSchema)
		current, newID := f.start(candidate, false)
		checkSchema(t, f.pool, schemaTip(t))
		if !slices.Contains(f.registrations(), oldID) || !old.Running() {
			t.Fatal("previous replica missing after expansion")
		}
		next := a
		next.base = current.App
		f.waitForPresentations(next)
		pause := f.hold("SELECT org_id FROM message_profile_upgrade WHERE org_id=$1 FOR NO KEY UPDATE", f.org)
		f.waitingFor(w1, first, "LockOwningTeam")
		f.exec(`CREATE FUNCTION pause_old_route() RETURNS trigger LANGUAGE plpgsql AS $$
            BEGIN
                PERFORM pg_advisory_xact_lock(300,1);
                RETURN NEW;
            END; $$;
            CREATE TRIGGER pause_old_route AFTER UPDATE OF message_layout ON routes
                FOR EACH ROW WHEN (NEW.name='advanced') EXECUTE FUNCTION pause_old_route()`)
		second := f.hold("SELECT pg_advisory_xact_lock(300,1)")
		w2 := f.write(a, advanced, "")
		second.observe("upgrade-previous", "UpdateRoute")
		if first.waiter == second.waiter {
			t.Fatal("expected two independent transactions")
		}
		f.waitingFor(w2, second, "UpdateRoute")
		(api{base: old.Internal}).request(t, http.MethodGet, "/health/ready", nil, http.StatusOK)
		if f.observe("both ready", 1, 201, 429) != before {
			t.Fatal("expansion changed queued or delivered work")
		}
		old.Interrupt(t)
		f.until("old registration to disappear", func() bool { return slices.Equal(f.registrations(), []string{newID}) })
		if !old.Running() {
			t.Fatal("old replica exited without draining its requests")
		}
		f.waitingFor(w1, first, "LockOwningTeam")
		f.waitingFor(w2, second, "UpdateRoute")
		(api{base: current.Internal}).request(t, http.MethodGet, "/health/ready", nil, http.StatusOK)
		if f.observe("old registration gone, both PUTs blocked", 1, 201, 429) != before {
			t.Fatal("shutdown changed delivery state")
		}
		status := f.profileStatus(next)
		if status["legacy_replicas"] != float64(0) || status["draining"] != float64(1) {
			t.Fatalf("lost retiring replica: %v", status)
		}
		f.finish(next, w2, second)
		f.waitingFor(w1, first, "LockOwningTeam")
		f.finish(next, w1, first)
		if scalar[int](f, `SELECT count(*) FROM message_profile_dirty d JOIN routes r ON r.org_id=$1 AND r.id=d.source_id
            WHERE d.org_id=$1 AND d.source='route' AND r.public_id IN ($2,$3)`, f.org, late, advanced) != 2 {
			t.Fatal("a late commit bypassed reconciliation")
		}
		pause.release()
		f.waitForPresentations(next)
		f.assertLegacy("late", 1)
		f.assertLegacy("advanced", 1)
		old.WaitExit(t)
		if _, _, ok := old.LogLine("shutdown_grace_exceeded"); ok {
			t.Fatal("graceful drain failed")
		}
		f.until("late Route jobs to drain", func() bool { return f.updates() == 0 })
		if f.observe("old stopped", 1, 201, 429) != before {
			t.Fatal("an unrelated late write changed delivery state")
		}

		(api{base: current.Internal}).request(t, http.MethodPost, devmode.ClockPath, object{"advance_seconds": 125}, http.StatusOK)
		f.until("candidate to deliver the queued retry", func() bool { return f.pending() == 0 && slices.Equal(f.sends(), []int{201, 429, 201}) })
		after := f.observe("candidate delivered retry", 0, 201, 429, 201)
		if !scalar[bool](f, `SELECT EXISTS(SELECT FROM upgrade_claims old JOIN upgrade_claims next
            ON next.org_id=$1 AND next.delivery_id=old.delivery_id AND next.seq>old.seq
            WHERE old.org_id=$1 AND old.owner=$2 AND next.owner=$3)`, f.org, oldID, newID) {
			t.Fatal("no delivery lease handover")
		}
		f.interruptBatch(current, newID, next, batch)
		if f.observe("after resume", 0, 201, 429, 201) != after {
			t.Fatal("restart changed an unrelated Root message")
		}
	})
}

// Also exercise a real resumable batch of open Alert Group updates. Team
// evaluation walks open groups by ID and commits its cursor with each
// batch. Neither the HTTP fixture nor the test copies any group rows.
func (f *fixture) interruptBatch(r *e2e.Replica, worker string, a api, batch string) {
	const total = groups.UpdateBatch + 1
	if err := devmode.RegisterReceiver(f.h.InProcess.Alertmanager, r.Ingest); err != nil {
		f.t.Fatal(err)
	}
	route := scalar[int64](f, "SELECT id FROM routes WHERE org_id=$1 AND public_id=$2", f.org, batch)
	members := func() []int64 {
		return scalar[[]int64](f, `SELECT ARRAY(SELECT id FROM alert_groups WHERE org_id=$1 AND route_id=$2 ORDER BY id)`, f.org, route)
	}
	f.notify("Restart", "resume", total)
	f.until("multiple batches of open Alert Groups", func() bool { return len(members()) == total && f.updates() == 0 })
	ids := members()
	last := f.hold("SELECT id FROM alert_groups WHERE org_id=$1 AND id=$2 FOR UPDATE", f.org, ids[len(ids)-1])
	f.exec(`CREATE TABLE upgrade_batches (org_id bigint, job bigint, worker text, checkpoint bigint);
        CREATE FUNCTION observe_batch() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            INSERT INTO upgrade_batches VALUES (NEW.org_id, NEW.id, NEW.leased_by, NEW.after_alert_group_id);
            RETURN NEW;
        END; $$;
        CREATE TRIGGER observe_batch AFTER UPDATE OF leased_by ON open_group_updates
            FOR EACH ROW WHEN (NEW.kind='team_evaluation' AND NEW.leased_by IS NOT NULL)
            EXECUTE FUNCTION observe_batch()`)
	teamID := a.team(f.t, "resume")
	team := scalar[int64](f, "SELECT id FROM teams WHERE org_id=$1 AND public_id=$2", f.org, teamID)
	last.observe("upgrade-candidate", "LockGroups")
	var job, cursor int64
	var lease time.Time
	err := f.pool.QueryRow(f.t.Context(), `SELECT id,after_alert_group_id,lease_until FROM open_group_updates
        WHERE org_id=$1 AND kind='team_evaluation' AND leased_by=$2`, f.org, worker).Scan(&job, &cursor, &lease)
	if err != nil || cursor < ids[0] || cursor >= ids[len(ids)-1] {
		f.t.Fatalf("missing checkpoint %d: %v", cursor, err)
	}
	events := func(through int64) []string {
		return scalar[[]string](f, `SELECT ARRAY(SELECT e.public_id FROM timeline_entries e
            WHERE e.org_id=$1 AND e.event='team_joined' AND e.team_id=$2 AND e.alert_group_id<=$3 ORDER BY e.id)`, f.org, team, through)
	}
	first := events(cursor)
	if len(first) == 0 || len(first) >= total || len(first) != len(events(ids[len(ids)-1])) {
		f.t.Fatalf("partial progress=%d", len(first))
	}
	f.t.Logf("checkpoint job=%d after_group=%d joined=%d/%d leased_by=%s until=%s", job, cursor, len(first), total, worker, lease)
	r.Crash(f.t)
	last.release()
	// Only after the worker is dead. A development clock jump cannot
	// expire a real-clock lease. No cursor or business row is rewritten.
	if !scalar[bool](f, `UPDATE open_group_updates SET lease_until='epoch'
        WHERE org_id=$1 AND id=$2 AND leased_by=$3 AND after_alert_group_id=$4 AND lease_until=$5 RETURNING true`,
		f.org, job, worker, cursor, lease) {
		f.t.Fatal("lost the committed batch")
	}
	if !slices.Equal(first, events(ids[len(ids)-1])) {
		f.t.Fatal("the interrupted batch committed")
	}
	f.observe("interrupted with checkpoint", 0, 201, 429, 201)
	_, replacement := f.start(candidate, false)
	checkSchema(f.t, f.pool, schemaTip(f.t))
	f.until("resumed Team evaluation", func() bool { return f.updates() == 0 })
	if !scalar[bool](f, `SELECT count(*)=2 AND count(*) FILTER(WHERE worker=$3 AND checkpoint=0)=1
        AND count(*) FILTER(WHERE worker=$4 AND checkpoint=$5)=1 FROM upgrade_batches WHERE org_id=$1 AND job=$2`,
		f.org, job, worker, replacement, cursor) {
		f.t.Fatal("the replacement did not reclaim the same job at the committed cursor")
	}
	if !slices.Equal(members(), ids) || !slices.Equal(first, events(cursor)) || len(events(ids[len(ids)-1])) != total ||
		scalar[int](f, `SELECT count(*) FROM alert_group_teams m
            WHERE m.org_id=$1 AND m.team_id=$2 AND m.alert_group_id=ANY($3::bigint[]) AND m.rule='label'
            AND (SELECT count(*) FROM timeline_entries e WHERE e.org_id=$1 AND e.alert_group_id=m.alert_group_id
                AND e.team_id=m.team_id AND e.event='team_joined')=1`, f.org, team, ids) != total {
		f.t.Fatal("a group or its single Team membership did not survive restart")
	}
	f.t.Logf("resumed job=%d from=%d by=%s joined=%d/%d", job, cursor, replacement, total, total)
}
