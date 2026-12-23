// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package messages

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/db/dbtest/migrated"
	"github.com/muster-io/muster/internal/integrations"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/routing"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(context.Background(), m)) }

// Two independent attempts start in order but finish in reverse. The test
// controls completion directly, without assuming relative scheduler speed.
func TestIntegrationProfileTemplateRecovery(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		pool, err := pgxpool.New(ctx, migrated.NewDatabase(t, s))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		log := logging.New(io.Discard, logging.LevelInfo)
		orgs := organization.NewStore(pool)
		if err := organization.Ensure(ctx, orgs, log, t0); err != nil {
			t.Fatal(err)
		}
		org, err := orgs.GetOrganization(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := routing.EnsureDefault(ctx, routing.NewStore(pool), org.ID, t0); err != nil {
			t.Fatal(err)
		}
		if err := integrations.EnsureBuiltin(ctx, integrations.NewStore(pool), org.ID, t0); err != nil {
			t.Fatal(err)
		}
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := pool.Exec(ctx, sql, args...); err != nil {
				t.Fatal(err)
			}
		}
		number := func(sql string, args ...any) int64 {
			t.Helper()
			var n int64
			if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		fallback := number("SELECT id FROM routes WHERE org_id=$1 AND is_default", org.ID)
		route := number(`INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
            grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
            storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
            reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
            VALUES ($1,'RT0000000000AA','profile',1,false,'{alertname}',0,0,true,'{}',0,10,'en',true,900,
                false,60,60,false,$2,$2) RETURNING id`, org.ID, t0)
		group := number(`INSERT INTO alert_groups (org_id,public_id,number,route_id,group_key_labels,group_key_values,
            group_key_sha256,title,common_labels,common_annotations,integration_ids,status,severity_level,
            urgent,firing_alert_count,created_at,last_changed_at)
        SELECT $1,'AG0000000000AA',1,$2,'{alertname}','{"alertname":"Pods"}',sha256('Pods'::bytea),'Pods',
            '{}','{}',ARRAY[i.id],'firing','warning',false,1,$3,$3 FROM integrations i WHERE i.org_id=$1 AND i.builtin RETURNING id`, org.ID, route, t0)
		exec(`INSERT INTO alert_group_presentations (org_id,alert_group_id,legacy,route_id,route_revision,organization_revision,
        profile_id,profile_revision,content_revision,format_version,document)
        VALUES ($1,$2,true,$3,1,1,'MP0000000000AA',1,1,1,'{"channels":{"mattermost":{},"telegram":{},"slack":{},"bridge":{}}}')`, org.ID, group, route)
		manual := clock.NewManual(t0)
		r := New(Config{OrgID: org.ID, DB: pool, Log: log, Business: manual, Real: manual, PublicURL: "https://muster.example.org"})
		src := source("firing", 1)
		src.ID, src.Route.ID, src.Route.PublicID = group, route, "RT0000000000AA"
		pin := &Presentation{ProfileID: "MP0000000000AA", Legacy: true, ContentRevision: 1, Channels: map[string]messageprofiles.Channel{}}
		src.usePresentation(pin)
		for _, ch := range []string{"mattermost", "telegram"} {
			pin.Channels[ch] = messageprofiles.Channel{Blocks: []messageprofiles.Block{
				{ID: "MB0000000000AA", Kind: "custom_text", Settings: map[string]any{"template": "a"}},
				{ID: "MB0000000000AB", Kind: "custom_text", Settings: map[string]any{"template": "b"}},
			}}
		}
		one := templatePart{"mattermost", "MB0000000000AA", "custom_text"}
		two := templatePart{"mattermost", "MB0000000000AB", "custom_text"}
		other := templatePart{"telegram", "MB0000000000AA", "custom_text"}
		start := func(parts ...templatePart) *ProfileAttempt {
			t.Helper()
			copyOf := *src
			p := *pin
			copyOf.presentation = &p
			a, err := r.BeginProfileAttempt(ctx, pool, &copyOf)
			if err != nil || a == nil {
				t.Fatalf("attempt: %+v %v", a, err)
			}
			for _, part := range parts {
				a.record(part, pin.sources()[part], true)
			}
			return a
		}
		rollback := errors.New("rollback")
		finish := func(a *ProfileAttempt, entries int, abort bool) {
			t.Helper()
			var after func(context.Context)
			err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
				var failures []Failure
				var err error
				failures, after, err = r.SettleProfile(ctx, tx, a)
				if err != nil {
					return err
				}
				if len(failures) != entries {
					t.Errorf("new Timeline entries %+v, want %d", failures, entries)
				}
				if abort {
					return rollback
				}
				return nil
			})
			if abort && errors.Is(err, rollback) {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			after(ctx)
		}
		check := func(n int64, target int64) {
			t.Helper()
			if got := number("SELECT count(*) FROM profile_template_failures WHERE org_id=$1 AND since IS NOT NULL", org.ID); got != n {
				t.Fatalf("%d causes, want %d", got, n)
			}
			if got := number("SELECT coalesce(sum(id),0)::bigint FROM routes WHERE org_id=$1 AND template_error_template='root_message'", org.ID); got != target {
				t.Fatalf("Route %d, want %d", got, target)
			}
		}
		finish(start(one, two, other), 3, true)
		check(0, 0)
		if number("SELECT count(*) FROM stored_snapshots WHERE org_id=$1", org.ID) != 0 {
			t.Fatal("rolled-back raise")
		}
		delayed := start()
		delayed.record(one, "a", false)
		first := start(one, two, other)
		finish(first, 3, false)
		pin.Tracked = true
		finish(first, 0, false)
		finish(delayed, 0, false)
		check(3, route)
		if err := r.TemplateSaved(ctx, pool, route, src.Route.PublicID, []string{TemplateRootMessage}); err != nil {
			t.Fatal(err)
		}
		check(3, route)
		lateFailure := start(one)
		recovered := start()
		recovered.record(one, "a", false)
		finish(recovered, 0, false)
		finish(lateFailure, 0, false)
		check(2, route)
		stale := start()
		stale.record(two, "b", false)
		exec(`INSERT INTO alert_group_presentation_changes(org_id,alert_group_id,work_route_id,desired_revision,fields,document)
        SELECT org_id,alert_group_id,route_id,1,'{"language":"ru"}',document FROM alert_group_presentations WHERE org_id=$1`, org.ID)
		pin.Revision = 1
		finish(stale, 0, false)
		check(2, route)
		finish(start(two), 0, false)
		if number("SELECT count(*) FROM profile_template_failures WHERE org_id=$1 AND since IS NOT NULL AND revision=1 AND legacy", org.ID) != 2 {
			t.Fatal("unchanged parts lost on an overlay")
		}
		exec("UPDATE alert_groups SET route_id=$2 WHERE org_id=$1 AND id=$3", org.ID, fallback, group)
		src.Route.ID = fallback
		finish(start(), 0, false)
		check(2, fallback)
		pin.Channels["mattermost"].Blocks[1].Settings["enabled"] = false
		finish(start(), 0, false)
		check(1, fallback)
		last := start()
		last.record(other, "a", false)
		finish(last, 0, false)
		check(0, 0)
		finish(start(other), 1, false)
		check(1, fallback)
		exec("UPDATE alert_groups SET status='resolved',resolved_at=$2,resolved_by_kind='system',resolve_reason='resolved',firing_alert_count=0 WHERE org_id=$1 AND id=$3", org.ID, t0, group)
		for range 2 {
			if err := r.ExpireProfileAttempts(ctx, t0.Add(180*24*time.Hour)); err != nil {
				t.Fatal(err)
			}
			check(0, 0)
		}
	})
}
