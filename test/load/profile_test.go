// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/db/dbtest/migrated"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/messages/dbgen"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/routing"
)

func TestMain(m *testing.M) {
	os.Exit(dbtest.Main(context.Background(), m))
}

// Capture precisely the statement and bindings sqlc issued, including the
// production limit. Do not maintain a second copy of either query here.
type profileRead struct {
	*pgxpool.Pool
	sql  string
	args []any
}

func (q *profileRead) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.sql, q.args = sql, args
	return q.Pool.Query(ctx, sql, args...)
}

func (q *profileRead) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	q.sql, q.args = sql, args
	return q.Pool.QueryRow(ctx, sql, args...)
}

func (q *profileRead) measure(t *testing.T, name string, read func() error) {
	t.Helper()
	if err := read(); err != nil {
		t.Fatal(err)
	}
	rows, err := q.Pool.Query(t.Context(), "EXPLAIN (ANALYZE, BUFFERS) "+q.sql, q.args...)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s\n%s", name, strings.Join(plan, "\n"))
	var failure error
	result := testing.Benchmark(func(b *testing.B) {
		for b.Loop() {
			if failure = read(); failure != nil {
				return
			}
		}
	})
	if failure != nil {
		t.Fatal(failure)
	}
	t.Logf("%s %s %s (client allocations for the sqlc read)", name, result.String(), result.MemString())
}

// TestIntegrationProfileReadCost compares both sqlc reads on the same
// migrated database. EXPLAIN reports the database work separately from Go
// allocations. Neither measure represents whole-installation peak memory.
func TestIntegrationProfileReadCost(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		ctx := t.Context()
		pool, err := pgxpool.New(ctx, migrated.NewDatabase(t, server))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
		orgs := organization.NewStore(pool)
		if err := organization.Ensure(ctx, orgs, logging.New(io.Discard, logging.LevelInfo), now); err != nil {
			t.Fatal(err)
		}
		org, err := orgs.GetOrganization(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := routing.EnsureDefault(ctx, routing.NewStore(pool), org.ID, now); err != nil {
			t.Fatal(err)
		}
		var groupID int64
		if err := pool.QueryRow(ctx, `WITH i AS (
			INSERT INTO integrations (org_id,public_id,name,connection_mode,static_labels,duplicate_window_seconds,
				heartbeat_enabled,heartbeat_timeout_seconds,heartbeat_state,created_at,updated_at)
			VALUES ($1,'NT0000000000AA','load','webhook_only','{}',45,false,300,'not_configured',$2,$2) RETURNING id)
			INSERT INTO alert_groups (org_id,public_id,number,route_id,group_key_labels,group_key_values,
				group_key_sha256,title,common_labels,common_annotations,integration_ids,status,severity_level,
				urgent,firing_alert_count,created_at,last_changed_at)
			SELECT $1,'AG0000000000AA',1,r.id,'{alertname}','{"alertname":"Pods"}',sha256('Pods'::bytea),'Pods',
				'{}','{}',ARRAY[i.id],'firing','warning',false,1001,$2,$2
			FROM i,routes r WHERE r.org_id=$1 AND r.is_default RETURNING id`, org.ID, now).Scan(&groupID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `WITH added AS (
			INSERT INTO alerts (org_id,integration_id,fingerprint,labels,annotations,status,starts_at,fired_at,
				first_seen_at,last_seen_at,severity_level,updated_at)
			SELECT $1,i.id,'fp-'||n,jsonb_build_object('alertname','Pods','pod','pod-'||n,
				'node',CASE WHEN n=1001 THEN 'B' ELSE 'A' END),
				jsonb_build_object('detail',CASE WHEN n=1001 THEN 'different' ELSE 'same' END,
					'message',CASE WHEN n=1001 THEN 'available' ELSE '' END),
				'firing',$2::timestamptz-n*interval '1 second',$2,$2,$2,'warning',$2
			FROM integrations i CROSS JOIN generate_series(1,1001) n
			WHERE i.org_id=$1 AND i.public_id='NT0000000000AA' RETURNING id,starts_at,annotations)
			INSERT INTO alert_group_alerts (org_id,alert_group_id,alert_id,episode,state,joined_at,starts_at,annotations)
			SELECT $1,$3,id,1,'firing',$2,starts_at,annotations FROM added`, org.ID, now, groupID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, "ANALYZE alerts; ANALYZE alert_group_alerts; ANALYZE integrations"); err != nil {
			t.Fatal(err)
		}
		read := &profileRead{Pool: pool}
		q := dbgen.New(read)
		var old []dbgen.ListRenderAlertsRow
		measureContext := func(name string) {
			t.Helper()
			for _, latest := range []bool{false, true} {
				read.measure(t, fmt.Sprintf("%s/check_latest=%t", name, latest), func() error {
					old, err = q.ListRenderAlerts(ctx, dbgen.ListRenderAlertsParams{OrgID: org.ID, AlertGroupID: groupID, Lim: messages.ReadAlerts, CheckLatest: latest})
					return err
				})
				if len(old) != messages.ReadAlerts || old[0].Total != 1001 || old[len(old)-1].Fingerprint != "fp-1000" || old[0].Superseded {
					t.Fatal("wrong template sample")
				}
			}
		}
		measureContext("ListRenderAlerts")
		var got dbgen.GetProfileAlertsRow
		params := dbgen.GetProfileAlertsParams{OrgID: org.ID, AlertGroupID: groupID, Lim: 5, ShowResolved: true,
			ActiveOrder: "identifier", InstanceLabels: []string{"pod"}, ResolvedOrder: "latest",
			LabelLimit: 5, AnnotationKeys: []string{"detail", "message"}, TextKeys: []string{"message"}, UniqueAnnotationKeys: []string{}}
		measureProfile := func(name string) {
			t.Helper()
			read.measure(t, name, func() error {
				got, err = q.GetProfileAlerts(ctx, params)
				return err
			})
			t.Logf("%s Pairs=%d bytes Alerts=%d bytes", name, len(got.Pairs), len(got.Alerts))
		}
		measureProfile("GetProfileAlerts")
		var rows []messages.SourceAlert
		var pairs []struct {
			Key       string
			Distinct  int     `json:"distinct_count"`
			First     *string `json:"first_value"`
			FirstText *string `json:"first_text"`
			Samples   []string
		}
		if err := json.Unmarshal(got.Alerts, &rows); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(got.Pairs, &pairs); err != nil {
			t.Fatal(err)
		}
		distinct := map[string]int{}
		for _, p := range pairs {
			distinct[p.Key] = p.Distinct
			if p.Key == "pod" && (p.First != nil || strings.Join(p.Samples, ",") != "pod-1,pod-2,pod-3,pod-4,pod-5") {
				t.Fatalf("label samples: %+v", p)
			}
			if p.Key == "detail" && (p.First == nil || *p.First != "same") {
				t.Fatalf("first annotation: %+v", p)
			}
			if p.Key == "message" && (p.First == nil || *p.First != "" || p.FirstText == nil || *p.FirstText != "available") {
				t.Fatalf("first nonempty text outside the display limit: %+v", p)
			}
		}
		if got.Firing != 1001 || len(rows) != 5 || distinct["node"] != 2 || distinct["message"] != 2 || distinct["detail"] != 2 || distinct["pod"] != 1001 {
			t.Fatalf("wrong sample: %d firing, %d rows, distinct %v", got.Firing, len(rows), distinct)
		}
		for i, row := range rows {
			if row.Fingerprint != fmt.Sprintf("fp-%d", i+1) {
				t.Fatalf("natural identifier order: %s at %d", row.Fingerprint, i)
			}
		}

		// The oldest Alert is absent from the legacy read. The same row must
		// supply the first annotation, even when only one row is requested.
		params.ActiveOrder = "oldest"
		for _, limit := range []int32{1, 20} {
			params.Lim = limit
			got, err = q.GetProfileAlerts(ctx, params)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(got.Alerts, &rows); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(got.Pairs, &pairs); err != nil {
				t.Fatal(err)
			}
			if got.Firing != 1001 || len(rows) != int(limit) || rows[0].Fingerprint != "fp-1001" ||
				rows[len(rows)-1].Fingerprint != fmt.Sprintf("fp-%d", 1002-limit) {
				t.Fatalf("limit %d applied before oldest: %s", limit, got.Alerts)
			}
			first := ""
			for _, p := range pairs {
				if p.Key == "detail" && p.First != nil {
					first = *p.First
				}
			}
			if first != "different" {
				t.Fatalf("limit %d first detail: %q", limit, first)
			}
		}
		params.Lim, params.ActiveOrder, params.TextKeys = 5, "identifier", nil

		// With a single selected key the unselected 8 KiB values must not
		// become a second, unbounded copy of the memberships in Pairs.
		if _, err := pool.Exec(ctx, `UPDATE alert_group_alerts
			SET annotations = jsonb_build_object('reason','shared','large',lpad(alert_id::text,8192,'x'))
			WHERE org_id=$1 AND alert_group_id=$2`, org.ID, groupID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, "ANALYZE alert_group_alerts"); err != nil {
			t.Fatal(err)
		}
		measureContext("ListRenderAlerts/large")
		for _, keys := range [][]string{{"reason"}, {}} {
			params.AnnotationKeys, params.UniqueAnnotationKeys = keys, keys
			measureProfile(fmt.Sprintf("GetProfileAlerts/unique%v", keys))
			if len(got.Pairs) >= 8192 {
				t.Fatalf("unselected text in %d bytes of aggregates", len(got.Pairs))
			}
			if err := json.Unmarshal(got.Pairs, &pairs); err != nil {
				t.Fatal(err)
			}
			distinct = map[string]int{}
			for _, p := range pairs {
				distinct[p.Key] = p.Distinct
				switch {
				case p.Key == "reason" && len(keys) != 0:
					if p.First == nil || *p.First != "shared" || !slices.Equal(p.Samples, []string{"shared"}) {
						t.Fatalf("selected reason: %+v", p)
					}
				case p.Key == "reason" || p.Key == "large":
					if p.First != nil || len(p.Samples) != 0 {
						t.Fatalf("unselected text for %s", p.Key)
					}
				}
			}
			if got.Firing != 1001 || distinct["reason"] != 1 || distinct["large"] != 1001 {
				t.Fatalf("wrong aggregate counts for %v: %d firing, %v", keys, got.Firing, distinct)
			}
		}
	})
}
