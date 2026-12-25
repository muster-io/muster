// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package groups_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/keyring"
	keydb "github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messageprofiles"
	profiledb "github.com/muster-io/muster/internal/messageprofiles/dbgen"
	"github.com/muster-io/muster/internal/routing"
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
            VALUES ('current','dev','{}',$1,$1,2), ('old','dev','{}',$1,$1,0), ('backfill','dev','{}',$1,$1,1)`, t0)
		for _, tc := range []struct {
			owner string
			want  int64
		}{
			{"", 1}, {"current", 0}, {"old", 1}, {"old/stale-scan", 1}, {"backfill", 1}, {"backfill/stale-scan", 1},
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
            VALUES ('current','dev','{}',$1,$1,2)`, t0)
		check(0)
		e.real.Advance(keyring.LiveExpiry)
		check(2)
		e.real.Advance(time.Second)
		check(0)
	})
}

func registerPresentationReplica(t *testing.T, e *env, id string, phase int32) {
	t.Helper()
	now := e.real.Now().UTC()
	if err := keydb.New(e.d.Pool).RecordReplica(t.Context(), keydb.RecordReplicaParams{
		ReplicaID: id, Version: "dev", KeyIds: []string{}, StartedAt: now, RefreshedAt: now, MessageProfilePhase: phase,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationPresentationDrainBoundary(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := setup(t, s), t.Context()
		pool := e.d.Pool
		if err := messageprofiles.Ensure(ctx, messageprofiles.NewStore(pool), e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		registerPresentationReplica(t, e, "retiring", 1)
		registerPresentationReplica(t, e, "current", 2)
		if _, err := pool.Exec(ctx, "DELETE FROM replicas WHERE replica_id='retiring'"); err != nil {
			t.Fatal(err)
		}
		reconcilePresentations(t, e)
		start := e.real.Now()
		svc := messageprofiles.New(e.orgID, messageprofiles.NewStore(pool))
		for _, delta := range []time.Duration{-time.Microsecond, 0, time.Microsecond} {
			e.real.Set(start.Add(keyring.LiveExpiry + delta))
			registerPresentationReplica(t, e, "current", 2)
			status, err := svc.UpgradeStatus(ctx, e.real.Now())
			if err != nil || (status.Draining == 1) != (delta < 0) || status.LegacyReplicas != 0 {
				t.Fatalf("expiry %v: %+v %v", delta, status, err)
			}
			if active, err := e.groups.ActivatePresentations(ctx, "current"); err != nil || active != (delta >= 0) {
				t.Fatalf("expiry %v: active %v, %v", delta, active, err)
			}
		}
	})
}

func TestIntegrationPresentationActivation(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := setup(t, s), t.Context()
		pool := e.d.Pool
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := pool.Exec(ctx, sql, args...); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		check := func(want bool) {
			t.Helper()
			if got, err := e.groups.ActivatePresentations(ctx, "current"); err != nil || got != want {
				t.Fatalf("activation = %t, want %t: %v", got, want, err)
			}
			if got, err := profiledb.New(pool).ProfilesReady(ctx, e.orgID); err != nil || got != want {
				t.Fatalf("committed readiness = %t, want %t: %v", got, want, err)
			}
		}
		if err := messageprofiles.Ensure(ctx, messageprofiles.NewStore(pool), e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		exec("UPDATE message_profile_upgrade SET writer_since=NULL WHERE org_id=$1", e.orgID)
		registerPresentationReplica(t, e, "old", 0)
		registerPresentationReplica(t, e, "backfill", 1)
		e.process(t, gk, alert("firing", "2026-10-07T11:00:00Z", "alertname", "DiskFull"))
		reconcilePresentations(t, e)
		registerPresentationReplica(t, e, "current", 2)
		e.clock.Advance(24 * time.Hour)
		check(false)
		e.real.Advance(keyring.LiveExpiry)
		check(false) // even the activating replica's own registration is stale
		registerPresentationReplica(t, e, "current", 2)
		registerPresentationReplica(t, e, "old", 0)
		check(false)
		registerPresentationReplica(t, e, "backfill", 1)
		exec("DELETE FROM replicas WHERE replica_id='old'")
		check(false)
		e.real.Advance(keyring.LiveExpiry)
		registerPresentationReplica(t, e, "current", 2)
		registerPresentationReplica(t, e, "backfill", 1)
		check(false) // the support-0 record and its drain have expired
		exec("DELETE FROM replicas WHERE replica_id='backfill'")
		check(false)
		e.real.Advance(keyring.LiveExpiry - time.Microsecond)
		check(false)
		e.real.Advance(time.Microsecond)
		registerPresentationReplica(t, e, "current", 2)

		// Reconstruct a checkpoint lost before migration. The scan must
		// restart the sweep and return without publishing a partial set.
		exec("DELETE FROM alert_group_presentations WHERE org_id=$1", e.orgID)
		check(false)
		exec("DELETE FROM message_profile_dirty WHERE org_id=$1", e.orgID)
		check(false)
		if e.count(t, "SELECT count(*) FROM message_profile_dirty WHERE org_id=$1 AND source='organization'", e.orgID) != 1 {
			t.Fatal("missing pin did not restart the sweep")
		}
		reconcilePresentations(t, e)
		if e.count(t, "SELECT count(*) FROM alert_group_presentations WHERE org_id=$1 AND legacy", e.orgID) != 1 {
			t.Fatal("missing pin was not repaired")
		}

		// A compatibility walk has no deadline, including when its last
		// lease has expired. A different kind only holds up the switch
		// while its owner is unknown and the lease is still live.
		exec("INSERT INTO open_group_updates(org_id,kind,requested_at) VALUES ($1,'organization_message_settings',$2)", e.orgID, t0)
		check(false)
		exec("DELETE FROM open_group_updates WHERE org_id=$1 AND kind='organization_message_settings'", e.orgID)
		exec(`INSERT INTO open_group_updates(org_id,kind,requested_at,leased_by,lease_until)
            VALUES ($1,'organization_buttons',$2,'current/stale-scan',$3)`, e.orgID, t0, e.real.Now().Add(time.Minute))
		check(false)
		exec("UPDATE open_group_updates SET leased_by='current' WHERE org_id=$1", e.orgID)
		exec(`UPDATE ingest_claims SET lease_owner='missing',lease_until=$2 WHERE org_id=$1`, e.orgID, e.real.Now().Add(time.Minute))
		check(false)
		exec("UPDATE ingest_claims SET lease_owner='current/stale-scan' WHERE org_id=$1", e.orgID)
		check(true)
		check(true)
		if e.count(t, "SELECT count(*) FROM deliveries") != 0 ||
			e.count(t, "SELECT count(*) FROM open_group_updates WHERE org_id=$1 AND leased_by='current'", e.orgID) != 1 {
			t.Fatal("activation enqueued a delivery or advanced a live cursor")
		}
		// Provisioning still executes INSERT ... ON CONFLICT after restart.
		if err := routing.EnsureDefault(ctx, routing.NewStore(pool), e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		if err := messageprofiles.Ensure(ctx, messageprofiles.NewStore(pool), e.orgID, t0); err != nil {
			t.Fatal(err)
		}
	})
}

func TestIntegrationPresentationSwitchOrder(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := setup(t, s), t.Context()
		pool := e.d.Pool
		registerPresentationReplica(t, e, "current", 2)
		if err := messageprofiles.Ensure(ctx, messageprofiles.NewStore(pool), e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		e.process(t, gk, alert("firing", "2026-10-07T11:00:00Z", "alertname", "DiskFull"))
		reconcilePresentations(t, e)
		// The old write has already taken KEY SHARE. The new replica
		// times out, then sees the dirty work after the old commit.
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "UPDATE routes SET language='ru' WHERE org_id=$1 AND is_default", e.orgID); err != nil {
				return err
			}
			limited, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if active, err := e.groups.ActivatePresentations(limited, "current"); err != nil || active {
				t.Fatalf("crossed a writer: %t %v", active, err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if active, err := e.groups.ActivatePresentations(ctx, "current"); err != nil || active {
			t.Fatalf("ignored dirty work: %t %v", active, err)
		}
		reconcilePresentations(t, e)
		if e.count(t, "SELECT count(*) FROM alert_group_presentations WHERE org_id=$1 AND document->>'language'='ru'", e.orgID) != 1 {
			t.Fatal("committed old change missing from the pin")
		}

		// In the reverse order, issue the old SQL before the phase
		// transaction commits. Only the old request waits. The same
		// physical connection checks SET LOCAL after rollback and commit.
		conn, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Release()
		rollback := errors.New("interrupt the switch")
		late := make(chan error, 1)
		for _, abort := range []bool{true, false} {
			err := db.Write(ctx, conn, func(tx pgx.Tx) error {
				q := dbgen.New(tx)
				if _, err := q.LockPresentationActivation(ctx, e.orgID); err != nil {
					return err
				}
				now := e.real.Now()
				n, err := q.ActivatePresentations(ctx, dbgen.ActivatePresentationsParams{
					OrgID: e.orgID, ReplicaID: "current", RealNow: now, Retained: []byte("{}"),
					LiveSince: pgtype.Timestamptz{Time: now.Add(-keyring.LiveExpiry), Valid: true},
				})
				if err != nil || n != 1 {
					t.Fatalf("switch affected %d: %v", n, err)
				}
				if ready, err := profiledb.New(pool).ProfilesReady(ctx, e.orgID); err != nil || ready {
					t.Fatalf("uncommitted readiness %v %v", ready, err)
				}
				if abort {
					return rollback
				}
				go func() {
					_, err := pool.Exec(ctx, `-- name: LateProfileWrite :exec
                        UPDATE routes SET language='en' WHERE org_id=$1 AND is_default`, e.orgID)
					late <- err
				}()
				e.waitForLock(t, "LateProfileWrite")
				return nil
			})
			if abort && !errors.Is(err, rollback) || !abort && err != nil {
				t.Fatal(err)
			}
			var marker string
			if err := conn.QueryRow(ctx, "SELECT coalesce(current_setting('muster.message_profile_writer',true),'')").Scan(&marker); err != nil || marker != "" {
				t.Fatalf("transaction marker leaked: %q %v", marker, err)
			}
		}
		if err := <-late; !presentationConstraint(err, "message_profile_writer_check") {
			t.Fatalf("unmarked late write: %v", err)
		}
		if _, err := conn.Exec(ctx, "UPDATE routes SET language='en' WHERE org_id=$1", e.orgID); !presentationConstraint(err, "message_profile_writer_check") {
			t.Fatalf("write on the previous writer connection: %v", err)
		}
		if _, err := pool.Exec(ctx, "UPDATE replicas SET message_profile_phase=1 WHERE replica_id='current'"); !presentationConstraint(err, "message_profile_replica_check") {
			t.Fatalf("late support downgrade: %v", err)
		}
		registerPresentationReplica(t, e, "current", 2)
		if e.count(t, "SELECT count(*) FROM routes WHERE org_id=$1 AND language='ru' AND is_default", e.orgID) != 1 {
			t.Fatal("late write changed the Route")
		}
	})
}

func retainedClaimDestination(t *testing.T, e *pruneEnv) int64 {
	t.Helper()
	c := e.count(t, `INSERT INTO connections (org_id,public_id,type,name,mattermost_server_url,
            bot_token_ciphertext,bot_token_key_id,bot_token_updated_at,limiter_limit,limiter_per_seconds,created_at,updated_at)
            VALUES ($1,'CNAAAAAAAAAAA1','mattermost','bot','https://mm.example.org',
            'x','k1',$2,1000,1,$2,$2) RETURNING id`, e.orgID, t0)
	return e.count(t, `INSERT INTO destinations (org_id,public_id,type,name,connection_id,mattermost_team_id,
            mattermost_channel_id,mentions,limiter_limit,limiter_per_seconds,health,created_at,updated_at)
            VALUES ($1,'DSAAAAAAAAAAA1','mattermost','ops',$2,'team','ch','{}',1000,1,'healthy',$3,$3) RETURNING id`, e.orgID, c, t0)
}

func TestIntegrationPresentationGapRewind(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx, e := t.Context(), setupPrune(t, s)
		pool := e.d.Pool
		registerPresentationReplica(t, e.env, "current", 2)
		if err := messageprofiles.Ensure(ctx, messageprofiles.NewStore(pool), e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		g := e.group(t, e.orgID, "Gap", nil)
		dest := retainedClaimDestination(t, e)
		until := e.real.Now().Add(2 * time.Second)
		if _, err := pool.Exec(ctx, `INSERT INTO deliveries(org_id,destination_id,alert_group_id,state,next_attempt_at,created_at,
            updated_at,lease_owner,lease_until) VALUES($1,$2,$3,'withheld',$4,$4,$4,'missing',$5)`, e.orgID, dest, g, t0, until); err != nil {
			t.Fatal(err)
		}
		reconcilePresentations(t, e.env)
		// A gap without a checkpoint can survive from an earlier writer.
		for _, stmt := range []string{"DELETE FROM alert_group_presentations WHERE org_id=$1", "DELETE FROM message_profile_dirty WHERE org_id=$1"} {
			if _, err := pool.Exec(ctx, stmt, e.orgID); err != nil {
				t.Fatal(err)
			}
		}
		attempt := e.groups.ActivationAttempts("current")
		revision := e.count(t, "SELECT claim_revision FROM message_profile_upgrade WHERE org_id=$1", e.orgID)
		check := func(offset time.Duration, want bool) {
			t.Helper()
			e.real.Set(until.Add(offset))
			if active, err := attempt(ctx); err != nil || active != want {
				t.Fatalf("lease deadline %v: active %v, want %v: %v", offset, active, want, err)
			}
			if ready, err := profiledb.New(pool).ProfilesReady(ctx, e.orgID); err != nil || ready != want ||
				e.count(t, "SELECT claim_revision FROM message_profile_upgrade WHERE org_id=$1", e.orgID) != revision {
				t.Fatalf("unexpected readiness or claim revision at %v: %v %v", offset, ready, err)
			}
		}
		check(time.Second, false)
		if e.count(t, "SELECT count(*) FROM message_profile_dirty WHERE org_id=$1 AND source='organization'", e.orgID) != 1 {
			t.Fatal("first attempt did not restart the missing presentation sweep")
		}
		reconcilePresentations(t, e.env)
		check(-time.Second, false)
		check(-time.Microsecond, false)
		check(0, true)
	})
}

// A lease survives some state changes. Check the snapshot taken outside
// the lock against a second connection that changes the queue or removes
// a previously supporting owner before the final statement.
func TestIntegrationPresentationRetainedClaims(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := setupPrune(t, s), t.Context()
		pool := e.d.Pool
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := pool.Exec(ctx, sql, args...); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		registerPresentationReplica(t, e.env, "current", 2)
		registerPresentationReplica(t, e.env, "departing", 2)
		if err := messageprofiles.Ensure(ctx, messageprofiles.NewStore(pool), e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		g := e.group(t, e.orgID, "Retained", nil)
		reconcilePresentations(t, e.env)
		dest := retainedClaimDestination(t, e)
		until := t0.Add(time.Minute)
		id := e.count(t, `INSERT INTO deliveries(org_id,destination_id,alert_group_id,state,next_attempt_at,created_at,
            updated_at,lease_owner,lease_until) VALUES($1,$2,$3,'pending',$4,$4,$4,'missing',$5) RETURNING id`, e.orgID, dest, g, t0, until)
		revision := func() int64 {
			return e.count(t, "SELECT claim_revision FROM message_profile_upgrade WHERE org_id=$1", e.orgID)
		}
		before := revision()
		race := func(action func()) {
			t.Helper()
			err := db.Write(ctx, pool, func(tx pgx.Tx) error {
				q := dbgen.New(tx)
				since := t0.Add(-keyring.LiveExpiry)
				candidate, err := q.PresentationCandidate(ctx, dbgen.PresentationCandidateParams{
					OrgID: e.orgID, ReplicaID: "current", LiveSince: since,
				})
				if err != nil || !candidate.Eligible {
					t.Fatalf("candidate %+v: %v", candidate, err)
				}
				held, err := q.RetainedPresentationClaims(ctx, dbgen.RetainedPresentationClaimsParams{
					OrgID: e.orgID, RealNow: t0, LiveSince: since,
				})
				if err != nil || !held.Supported {
					t.Fatalf("scan %+v: %v", held, err)
				}
				action()
				if _, err := q.LockPresentationActivation(ctx, e.orgID); err != nil {
					return err
				}
				n, err := q.ActivatePresentations(ctx, dbgen.ActivatePresentationsParams{
					OrgID: e.orgID, ReplicaID: "current", RealNow: t0,
					LiveSince:     pgtype.Timestamptz{Time: since, Valid: true},
					ClaimRevision: candidate.ClaimRevision, Retained: held.Retained,
				})
				if err != nil || n != 0 {
					t.Fatalf("stale switch affected %d: %v", n, err)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		race(func() {
			exec("UPDATE deliveries SET state='withheld' WHERE org_id=$1", e.orgID)
		})
		if revision() != before+1 {
			t.Fatal("pending lease escaped the scan")
		}
		if ok, err := e.groups.ActivatePresentations(ctx, "current"); ok || err != nil {
			t.Fatalf("unknown withheld claimant: %v %v", ok, err)
		}
		exec("UPDATE deliveries SET state='retired',lease_owner='departing' WHERE org_id=$1", e.orgID)
		before = revision()
		race(func() {
			exec("DELETE FROM replicas WHERE replica_id='departing'")
		})
		if revision() != before {
			t.Fatal("registration changed the queue revision")
		}
		exec("UPDATE deliveries SET lease_owner='current' WHERE org_id=$1", e.orgID)
		race(func() {
			exec("UPDATE deliveries SET state='pending' WHERE org_id=$1", e.orgID)
		})
		race(func() {
			exec(`INSERT INTO thread_replies(org_id,delivery_id,alert_group_id,destination_id,event,event_seqs,loudness,
                state,next_attempt_at,created_at,lease_owner,lease_until)
                VALUES ($1,$2,$3,$4,'alerts_added','{1}','quiet','dropped',$5,$5,'current',$6)`, e.orgID, id, g, dest, t0, until)
		})
		race(func() {
			exec("DELETE FROM thread_replies WHERE org_id=$1", e.orgID)
		})
		exec("UPDATE deliveries SET state='retired',lease_owner='gone' WHERE org_id=$1", e.orgID)
		if ok, err := e.groups.ActivatePresentations(ctx, "current"); ok || err != nil {
			t.Fatalf("unknown retired claimant: %v %v", ok, err)
		}
		e.real.Advance(time.Minute)
		if ok, err := e.groups.ActivatePresentations(ctx, "current"); !ok || err != nil {
			t.Fatalf("expired retained claim: %v %v", ok, err)
		}
		before = revision()
		err := db.Write(ctx, pool, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "DELETE FROM deliveries WHERE org_id=$1", e.orgID)
			return err
		})
		if err != nil || revision() != before {
			t.Fatalf("active writer still tracks claim revision: %v", err)
		}
	})
}

// Stop the actual worker in the retained scan after a nonempty batch.
// Two writers overlap that scan and the phase lock. No idle tick or
// second scan can rescue a worker that skips the phase row or the tail.
func TestIntegrationPresentationTraffic(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e, ctx := setupPrune(t, s), t.Context()
		pool := e.d.Pool
		if err := messageprofiles.Ensure(ctx, messageprofiles.NewStore(pool), e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		registerPresentationReplica(t, e.env, "current", 2)
		reconcilePresentations(t, e.env)
		e.group(t, e.orgID, "Initial", nil)
		begin := func() pgx.Tx {
			t.Helper()
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tx.Rollback(context.WithoutCancel(ctx)) })
			if err := db.MarkWriter(ctx, tx); err != nil {
				t.Fatal(err)
			}
			return tx
		}
		scan := begin()
		if _, err := scan.Exec(ctx, "LOCK TABLE thread_replies IN ACCESS EXCLUSIVE MODE"); err != nil {
			t.Fatal(err)
		}
		worker, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			e.groups.RunPresentationBackfill(worker, nil, nil, "current")
		}()
		defer func() { stop(); <-done }()
		e.waitForLock(t, "RetainedPresentationClaims")
		writer := func(name string) pgx.Tx {
			t.Helper()
			id := e.group(t, e.orgID, name, nil)
			tx := begin()
			if err := groups.PinFixturePresentation(ctx, tx, e.orgID, id); err != nil {
				t.Fatal(err)
			}
			return tx
		}
		first, second := writer("During scan"), writer("Another writer")
		if err := scan.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		e.waitForLock(t, "LockPresentationActivation")
		if err := first.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := second.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for e.count(t, "SELECT count(*) FROM message_profile_upgrade WHERE org_id=$1 AND phase='active'", e.orgID) != 1 {
			if time.Now().After(deadline) {
				t.Fatal("a clean interval was required for activation")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if e.count(t, "SELECT count(*) FROM alert_group_presentations WHERE org_id=$1 AND legacy", e.orgID) != 3 ||
			e.count(t, "SELECT count(*) FROM message_profile_dirty WHERE org_id=$1", e.orgID) != 0 ||
			e.count(t, "SELECT count(*) FROM deliveries WHERE org_id=$1", e.orgID) != 0 {
			t.Fatal("partial or observable switch")
		}
	})
}
