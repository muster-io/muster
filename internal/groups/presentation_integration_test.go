// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package groups_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messageprofiles"
)

func reconcilePresentations(t *testing.T, e *env) {
	t.Helper()
	for range 20 {
		work, err := e.groups.BackfillPresentations(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !work {
			return
		}
	}
	t.Fatal("presentation work did not finish")
}

// TestIntegrationPresentationBackfill covers late old writers, closed groups,
// a move, deleted Route, Link rule identity, retention and Organization isolation.
func TestIntegrationPresentationBackfill(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		p := setupPrune(t, s)
		e, ctx := p.env, t.Context()
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := e.d.Pool.Exec(ctx, sql, args...); err != nil {
				t.Fatal(err)
			}
		}
		if err := messageprofiles.Ensure(ctx, messageprofiles.NewStore(e.d.Pool), e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		p.group(t, p.other, "Other", nil)
		closed := p.group(t, e.orgID, "Closed", &t0)
		r := e.route(t, "db", "db", "alertname")
		e.process(t, gk, alert("firing", "2026-10-07T11:00:00Z", "alertname", "DiskFull", "team", "db", "pod", "a"))
		exec(`INSERT INTO link_rules (org_id,public_id,name,scope_type,url_template,created_at,updated_at)
            VALUES ($1,'KR0000000000AA','Rule','alert_group','https://example.org',$2,$2)`, e.orgID, t0)
		reconcilePresentations(t, e)
		if e.count(t, `SELECT count(*) FROM alert_group_presentations WHERE org_id=$1 AND legacy
             AND (SELECT count(*) FROM jsonb_each(document->'channels') c
                  WHERE EXISTS (SELECT FROM jsonb_array_elements(c.value->'blocks') b
                                WHERE b->>'kind'='links' AND b#>>'{settings,placement}'='shared'
                                  AND b#>>'{settings,rules,0}'='KR0000000000AA'))=4`, e.orgID) != 2 ||
			e.count(t, `SELECT count(*) FROM alert_group_presentations WHERE org_id=$1`, p.other) != 0 {
			t.Fatal("wrong selection or scope")
		}
		exec("DELETE FROM link_rules WHERE org_id=$1 AND public_id='KR0000000000AA'", e.orgID)
		exec("UPDATE organizations SET time_zone='Asia/Tokyo',version=version+1 WHERE id=$1", e.orgID)
		exec("UPDATE routes SET language='ru',message_labels='{}',version=version+1 WHERE org_id=$1 AND id=$2", e.orgID, r.ID)
		reconcilePresentations(t, e)
		if e.count(t, `SELECT count(*) FROM alert_group_presentations WHERE org_id=$1 AND document->>'time_zone'='Asia/Tokyo'
            AND EXISTS (SELECT FROM jsonb_array_elements(document#>'{channels,slack,blocks}') b
                WHERE b->>'kind'='links' AND b#>'{settings,rules}'='[]'::jsonb)`, e.orgID) != 2 ||
			e.count(t, `SELECT count(*) FROM alert_group_presentations WHERE route_id=$1 AND document->>'language'='ru'
            AND document->'message_labels'='[]'::jsonb`, r.ID) != 1 {
			t.Fatal("a changed dependency was lost")
		}
		n, err := e.groups.MoveOpenAlertGroups(ctx, groups.Requester{Actor: audit.System, Transport: audit.TransportSystem}, r.PublicID)
		if err != nil || n != 1 {
			t.Fatalf("move %d: %v", n, err)
		}
		if err := e.routes.Delete(ctx, by, r.PublicID, nil); err != nil {
			t.Fatal(err)
		}
		reconcilePresentations(t, e)
		if e.count(t, `SELECT count(*) FROM alert_group_presentations p JOIN routes r ON r.org_id=p.org_id AND r.id=p.route_id
            WHERE r.is_default AND p.org_id=$1`, e.orgID) != 2 {
			t.Fatal("incomplete move")
		}
		exec("DELETE FROM alert_groups WHERE org_id=$1 AND id=$2", e.orgID, closed)
		if e.count(t, "SELECT count(*) FROM alert_group_presentations") != 1 ||
			e.count(t, "SELECT count(*) FROM deliveries") != 0 {
			t.Fatal("retention or unsolicited delivery")
		}
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO alert_group_presentations
            SELECT $1,alert_group_id,legacy,route_id,route_revision,organization_revision,profile_id,profile_revision,
            content_revision,format_version,document FROM alert_group_presentations WHERE org_id=$2`, p.other, e.orgID); !presentationConstraint(err, "presentation_group_scope") {
			t.Fatalf("foreign group accepted: %v", err)
		}
	})
}

func presentationConstraint(err error, name string) bool {
	pe, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pe.ConstraintName == name
}

func TestIntegrationPresentationFence(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := setup(t, s), t.Context()
		pool := e.d.Pool
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, "UPDATE routes SET language='ru' WHERE org_id=$1", e.orgID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, "SELECT org_id FROM message_profile_upgrade WHERE org_id=$1 FOR UPDATE NOWAIT", e.orgID); err == nil {
			t.Fatal("uncommitted writer did not hold the phase")
		} else if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "55P03" {
			t.Fatal(err)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		// A claim has a real deadline. A business clock jump cannot expire it,
		// and deleting the owning registration cannot make the claim disappear.
		if _, err := pool.Exec(ctx, `INSERT INTO ingest_claims(org_id,integration_id,lease_owner,lease_until)
            VALUES ($1,$2,'gone',$3) ON CONFLICT (integration_id) DO UPDATE
            SET lease_owner=excluded.lease_owner,lease_until=excluded.lease_until`, e.orgID, e.intID, t0.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		service := messageprofiles.New(e.orgID, messageprofiles.NewStore(pool))
		e.clock.Advance(time.Hour)
		for _, want := range []int64{1, 0} {
			status, err := service.UpgradeStatus(ctx, e.real.Now())
			if err != nil || status.LegacyLeases != want {
				t.Fatalf("leases %+v %v", status, err)
			}
			e.real.Advance(time.Minute)
		}
		// Simulate the future release publishing its phase, only in this
		// disposable database. Neither an old registration nor a first write
		// from an already running, unmarked request can cross that boundary.
		if _, err := pool.Exec(ctx, "UPDATE message_profile_upgrade SET phase='active' WHERE org_id=$1", e.orgID); err != nil {
			t.Fatal(err)
		}
		for _, sql := range []string{
			"UPDATE organizations SET time_zone='Asia/Tokyo' WHERE id=$1",
			"UPDATE routes SET language='ru' WHERE org_id=$1",
			"UPDATE ingest_claims SET lease_owner='late' WHERE org_id=$1",
		} {
			if _, err := pool.Exec(ctx, sql, e.orgID); !presentationConstraint(err, "message_profile_writer_check") {
				t.Fatalf("late write %s: %v", sql, err)
			}
		}
		if _, err := pool.Exec(ctx, `INSERT INTO replicas(replica_id,version,key_ids,started_at,refreshed_at)
            VALUES ('old','dev','{}',$1,$1)`, t0); !presentationConstraint(err, "message_profile_replica_check") {
			t.Fatal(err)
		}
		if e.count(t, `SELECT count(*) FROM routes WHERE language='ru'`) != 0 {
			t.Fatal("part of a refused write survived")
		}
	})
}

func TestIntegrationPresentationCreationRollback(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := setup(t, s), t.Context()
		if err := messageprofiles.Ensure(ctx, messageprofiles.NewStore(e.d.Pool), e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		log := logging.New(e.log, logging.LevelInfo)
		svc := groups.New(groups.Config{OrgID: e.orgID, Store: groups.NewStore(e.d.Pool), Business: e.clock, Real: e.real, Log: log,
			Audit: audit.NewWriter(log, e.clock), CapturePresentations: true})
		sink := ingest.Chain(e.router, svc)
		e.route(t, "db", "db", "alertname")
		if _, err := e.d.Pool.Exec(ctx, `ALTER TABLE alert_group_presentations ADD CONSTRAINT fail_insert CHECK (false)`); err != nil {
			t.Fatal(err)
		}
		err := e.snapshot(t, sink, gk, alert("firing", "2026-10-07T11:00:00Z", "team", "db", "alertname", "Probe"))
		if err == nil && e.count(t, "SELECT count(*) FROM stored_snapshots WHERE state='failed'") != 1 {
			t.Fatal("injected failure was ignored")
		}
		if e.count(t, "SELECT count(*) FROM alert_groups") != 0 || e.count(t, "SELECT count(*) FROM timeline_entries") != 0 {
			t.Fatalf("creation survived failure: %v", err)
		}
		if _, err := e.d.Pool.Exec(ctx, "ALTER TABLE alert_group_presentations DROP CONSTRAINT fail_insert"); err != nil {
			t.Fatal(err)
		}
		if err := e.snapshot(t, sink, gk, alert("firing", "2026-10-07T11:30:00Z", "team", "db", "alertname", "AfterFailure")); err != nil {
			t.Fatal(err)
		}
		if e.count(t, `SELECT count(*) FROM alert_groups g JOIN alert_group_presentations p
            ON p.org_id=g.org_id AND p.alert_group_id=g.id WHERE g.org_id=$1 AND g.number=1 AND p.legacy`, e.orgID) != 1 {
			t.Fatal("the next successful creation lost its number or presentation")
		}
		if e.count(t, `SELECT count(*) FROM message_profile_dirty d JOIN alert_groups g
            ON g.org_id=$1 AND g.id=d.source_id WHERE d.org_id=$1 AND d.source='group' AND g.number=1`, e.orgID) != 1 {
			t.Fatal("a provisional creation can miss a concurrent source sweep")
		}
		reconcilePresentations(t, e)
		if e.count(t, "SELECT count(*) FROM alert_group_presentations WHERE org_id=$1", e.orgID) != 1 {
			t.Fatal("reconciliation did not preserve the provisional creation")
		}
	})
}

func TestIntegrationPresentationCheckpoint(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := setup(t, s), t.Context()
		pool := e.d.Pool
		if _, err := pool.Exec(ctx, "UPDATE organizations SET time_zone='UTC' WHERE id=$1", e.orgID); err != nil {
			t.Fatal(err)
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		q := dbgen.New(tx)
		if _, err := q.LockPresentationBatch(ctx, e.orgID); err != nil {
			t.Fatal(err)
		}
		d, err := q.NextPresentationSource(ctx, e.orgID)
		if err != nil || d.Source != "organization" {
			t.Fatalf("source %+v: %v", d, err)
		}
		if work, err := e.groups.BackfillPresentations(ctx); err != nil || work {
			t.Fatalf("second owner: %v, %v", work, err)
		}
		if _, err := pool.Exec(ctx, "UPDATE organizations SET time_zone='Asia/Tokyo' WHERE id=$1", e.orgID); err != nil {
			t.Fatal(err)
		}
		if err := q.CheckpointPresentation(ctx, dbgen.CheckpointPresentationParams{
			OrgID: e.orgID, Source: d.Source, SourceID: d.SourceID, Revision: d.Revision, Finished: true,
		}); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if e.count(t, `SELECT count(*) FROM message_profile_dirty WHERE org_id=$1 AND source='organization'
            AND revision>$2 AND after_group_id=0`, e.orgID, d.Revision) != 1 {
			t.Fatal("stale checkpoint consumed a newer source")
		}
	})
}

func TestIntegrationPresentationLeaseOwners(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := setup(t, s), t.Context()
		service := messageprofiles.New(e.orgID, messageprofiles.NewStore(e.d.Pool))
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := e.d.Pool.Exec(ctx, sql, args...); err != nil {
				t.Fatal(err)
			}
		}
		check := func(want int64) {
			t.Helper()
			status, err := service.UpgradeStatus(ctx, e.real.Now())
			if err != nil || status.LegacyLeases != want {
				t.Fatalf("want %d old leases, got %+v, %v", want, status, err)
			}
		}
		until := t0.Add(keyring.LiveExpiry + time.Second)
		exec(`INSERT INTO replicas(replica_id,version,key_ids,started_at,refreshed_at,message_profile_phase)
            VALUES ('current','dev','{}',$1,$1,1), ('old','dev','{}',$1,$1,0)`, t0)
		for _, tc := range []struct {
			owner string
			want  int64
		}{
			{"current", 0}, {"old", 1}, {"old/stale-scan", 1},
			{"current/other", 1}, {"current/stale-scan/other", 1}, {"current/stale-scan", 0},
		} {
			exec(`INSERT INTO ingest_claims(org_id,integration_id,lease_owner,lease_until)
                VALUES ($1,$2,$3,$4) ON CONFLICT (integration_id) DO UPDATE
                SET lease_owner=excluded.lease_owner,lease_until=excluded.lease_until`, e.orgID, e.intID, tc.owner, until)
			check(tc.want)
		}
		// Only ingest has a stale scanner. The same suffix on a different
		// queue must never make its unknown owner count as supported.
		exec(`INSERT INTO open_group_updates(org_id,kind,requested_at,leased_by,lease_until)
            VALUES ($1,'organization_buttons',$2,'current/stale-scan',$3)`, e.orgID, t0, until)
		check(1)
		exec(`UPDATE open_group_updates SET leased_by='current' WHERE org_id=$1 AND leased_by='current/stale-scan'`, e.orgID)
		e.clock.Advance(time.Hour)
		check(0)
		exec("DELETE FROM replicas WHERE replica_id='current'")
		check(2)
		exec(`INSERT INTO replicas(replica_id,version,key_ids,started_at,refreshed_at,message_profile_phase)
            VALUES ('current','dev','{}',$1,$1,1)`, t0)
		check(0)
		e.real.Advance(keyring.LiveExpiry)
		check(2)
		e.real.Advance(time.Second)
		check(0)
	})
}
