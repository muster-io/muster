// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package messages

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/db/dbtest/migrated"
	"github.com/muster-io/muster/internal/integrations"
	"github.com/muster-io/muster/internal/internalalerts"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/routing"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(context.Background(), m)) }

type profileFixture struct {
	t                           *testing.T
	pool                        *pgxpool.Pool
	org, group, route, fallback int64
	r                           *Renderer
	src                         *Source
	pin                         *Presentation
	exec                        func(string, ...any)
	number                      func(string, ...any) int64
}

func newProfileFixture(t *testing.T, s dbtest.Server) *profileFixture {
	t.Helper()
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
	// Exercise both the render date and the later retention pass.
	exec("CREATE TABLE profile_internal_snapshots PARTITION OF stored_snapshots DEFAULT")
	exec("CREATE TABLE profile_internal_bodies PARTITION OF snapshot_bodies DEFAULT")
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
        VALUES ($1,$2,false,$3,1,1,'MP0000000000AA',1,1,1,'{"channels":{"mattermost":{},"telegram":{},"slack":{},"bridge":{}}}')`, org.ID, group, route)
	src := source("firing", 1)
	src.ID, src.Route.ID, src.Route.PublicID = group, route, "RT0000000000AA"
	pin := &Presentation{ProfileID: "MP0000000000AA", Root: "valid", AckTimeout: "notice", ContentRevision: 1, Channels: map[string]messageprofiles.Channel{}}
	src.usePresentation(pin)
	for _, ch := range []string{"mattermost", "telegram"} {
		pin.Channels[ch] = messageprofiles.Channel{Blocks: []messageprofiles.Block{
			{ID: "MB0000000000AA", Kind: "custom_text", Settings: map[string]any{"template": "a"}},
			{ID: "MB0000000000AB", Kind: "custom_text", Settings: map[string]any{"template": "b"}},
		}}
	}

	pin.Channels["bridge"] = messageprofiles.Channel{}
	pin.Channels["slack"] = messageprofiles.Channel{}
	f := &profileFixture{t: t, pool: pool, org: org.ID, group: group, route: route, fallback: fallback, src: src, pin: pin, exec: exec, number: number}
	f.savePin()
	f.restart()
	return f
}

func (f *profileFixture) savePin() {
	f.t.Helper()
	doc, err := json.Marshal(f.pin)
	if err != nil {
		f.t.Fatal(err)
	}
	sql := "UPDATE alert_group_presentations SET document=$2 WHERE org_id=$1"
	if f.pin.Revision > 0 {
		sql = "UPDATE alert_group_presentation_changes SET document=$2 WHERE org_id=$1"
	}
	if err = f.pool.QueryRow(f.t.Context(), sql+" RETURNING sha256(convert_to(document::text,'UTF8'))", f.org, doc).Scan(&f.pin.DocumentHash); err != nil {
		f.t.Fatal(err)
	}
}

func (f *profileFixture) restart() {
	manual := clock.NewManual(t0)
	f.r = New(Config{OrgID: f.org, DB: f.pool, Log: logging.New(io.Discard, logging.LevelInfo), Business: manual, Real: manual, PublicURL: "https://muster.example.org"})
	f.r.SetPinnedPresentations(func(context.Context, DBTX, int64) (*Presentation, error) { return f.pin, nil })
}

func (f *profileFixture) start(parts ...templatePart) *ProfileAttempt {
	t, src, pin := f.t, f.src, f.pin
	t.Helper()
	copyOf := *src
	p := *pin
	copyOf.presentation = &p
	a, err := f.r.BeginProfileAttempt(t.Context(), f.pool, &copyOf)
	if err != nil || a == nil {
		t.Fatalf("attempt: %+v %v", a, err)
	}
	for _, part := range parts {
		a.record(part, pin.sources()[part], true)
	}
	return a
}

func (f *profileFixture) queue(a *ProfileAttempt) {
	f.t.Helper()
	ctx := f.t.Context()
	if err := db.Write(ctx, f.pool, func(tx pgx.Tx) error {
		return f.r.QueueProfileAttempt(ctx, tx, a)
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *profileFixture) drain(entries int) {
	f.t.Helper()
	got := 0
	n, err := f.r.ApplyProfileResults(f.t.Context(), 1, func(_ context.Context, _ DBTX, id int64, at time.Time, detail string) error {
		if id != f.group || !at.Equal(t0) || detail == "" {
			f.t.Fatalf("bad Timeline entry %d %s %q", id, at, detail)
		}
		got++
		return nil
	})
	if err != nil || n != 1 || got != entries {
		f.t.Fatalf("applied %d, %d entries, want %d: %v", n, got, entries, err)
	}
}

func (f *profileFixture) finish(a *ProfileAttempt, entries int) {
	f.t.Helper()
	f.queue(a)
	f.drain(entries)
}

func (f *profileFixture) templateEvents(status string) int64 {
	f.t.Helper()
	return f.number(`SELECT count(*) FROM stored_snapshots s JOIN snapshot_bodies b
        ON b.org_id=s.org_id AND b.body_sha256=s.body_sha256 AND b.body_day=s.body_day
        WHERE s.org_id=$1 AND convert_from(b.body,'UTF8')::jsonb->>'status'=$2`, f.org, status)
}

func (f *profileFixture) previousWarning(tx pgx.Tx, slot string, since time.Time) error {
	ctx := f.t.Context()
	if _, err := tx.Exec(ctx, `UPDATE routes SET template_error_since=$2,template_error='template_execution_failed',
        template_error_template=$3 WHERE org_id=$1 AND id=$4`, f.org, since, slot, f.route); err != nil {
		return err
	}
	return f.r.internal.Raise(ctx, f.r.q(tx), t0, internalalerts.TemplateError,
		internalalerts.Entity{ID: f.src.Route.PublicID, Name: "profile"}, map[string]string{"template": slot})
}

func TestIntegrationProfileTemplateRecovery(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		f := newProfileFixture(t, s)
		ctx := t.Context()
		number, exec, start, finish := f.number, f.exec, f.start, f.finish
		org, group, route, fallback, pin, src := f.org, f.group, f.route, f.fallback, f.pin, f.src
		one := templatePart{"mattermost", "MB0000000000AA", "custom_text"}
		two := templatePart{"mattermost", "MB0000000000AB", "custom_text"}
		other := templatePart{"telegram", "MB0000000000AA", "custom_text"}
		check := func(n int64, target int64) {
			t.Helper()
			if got := number("SELECT count(*) FROM profile_template_failures WHERE org_id=$1 AND since IS NOT NULL", org); got != n {
				t.Fatalf("%d causes, want %d", got, n)
			}
			if got := number("SELECT coalesce(sum(id),0)::bigint FROM routes WHERE org_id=$1 AND template_error_template='root_message'", org); got != target {
				t.Fatalf("Route %d, want %d", got, target)
			}
			if got := number("SELECT coalesce(sum(route_id),0)::bigint FROM profile_template_projections WHERE org_id=$1", org); got != target {
				t.Fatalf("marked Route %d, want %d", got, target)
			}
		}

		rollback := errors.New("rollback")
		counter := metrics.TemplateErrors.With(src.Route.PublicID, "", TemplateRootMessage)
		before := counter.Get()
		err := pgx.BeginTxFunc(ctx, f.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
			if err := f.r.QueueProfileAttempt(ctx, tx, start(one, two, other)); err != nil {
				return err
			}
			return rollback
		})
		if !errors.Is(err, rollback) || number("SELECT count(*) FROM profile_template_results WHERE org_id=$1", org) != 0 {
			t.Fatalf("delivery rollback: %v", err)
		}
		f.queue(start(other))
		_, err = f.r.ApplyProfileResults(ctx, 1, func(context.Context, DBTX, int64, time.Time, string) error { return rollback })
		if !errors.Is(err, rollback) || counter.Get() != before || number("SELECT count(*) FROM profile_template_results WHERE org_id=$1", org) != 1 {
			t.Fatalf("consumer rollback: %v", err)
		}
		check(0, 0)
		if number("SELECT count(*) FROM stored_snapshots WHERE org_id=$1", org) != 0 {
			t.Fatal("rolled-back raise")
		}
		f.restart()
		f.drain(1)
		if counter.Get() != before+1 {
			t.Fatal("missing Telegram metric after restart")
		}
		recoveredOther := start()
		recoveredOther.record(other, "a", false)
		finish(recoveredOther, 0)
		check(0, 0)
		delayed := start()
		delayed.record(one, "a", false)
		first := start(one, two, other)
		finish(first, 3)
		pin.Tracked = true
		finish(first, 0)
		finish(delayed, 0)
		check(3, route)
		if err := f.r.TemplateSaved(ctx, f.pool, route, src.Route.PublicID, []string{TemplateRootMessage}); err != nil {
			t.Fatal(err)
		}
		check(3, route)
		lateFailure := start(one)
		recovered := start()
		recovered.record(one, "a", false)
		finish(recovered, 0)
		finish(lateFailure, 0)
		check(2, route)
		stale := start()
		stale.record(two, "b", false)
		exec(`INSERT INTO alert_group_presentation_changes(org_id,alert_group_id,work_route_id,desired_revision,fields,document)
        SELECT org_id,alert_group_id,route_id,1,'{"language":"ru"}',document FROM alert_group_presentations WHERE org_id=$1`, org)
		pin.Revision = 1
		finish(stale, 0)
		check(2, route)
		finish(start(two), 0)
		if number("SELECT count(*) FROM profile_template_failures WHERE org_id=$1 AND since IS NOT NULL AND revision=1 AND NOT legacy", org) != 2 {
			t.Fatal("unchanged parts lost on an overlay")
		}
		exec("UPDATE alert_groups SET route_id=$2 WHERE org_id=$1 AND id=$3", org, fallback, group)
		src.Route.ID = fallback
		exec("UPDATE routes SET deleted_at=$2 WHERE org_id=$1 AND id=$3", org, t0, route)
		if number("SELECT count(*) FROM profile_template_projections WHERE org_id=$1", org) != 0 {
			t.Fatal("deleted Route retained projection marker")
		}
		finish(start(), 0)
		check(2, fallback)
		pin.Channels["mattermost"].Blocks[1].Settings["enabled"] = false
		f.savePin()
		finish(start(), 0)
		check(1, fallback)
		last := start()
		last.record(other, "a", false)
		finish(last, 0)
		check(0, 0)
		finish(start(other), 1)
		check(1, fallback)
		exec("UPDATE alert_groups SET status='resolved',resolved_at=$2,resolved_by_kind='system',resolve_reason='resolved',firing_alert_count=0 WHERE org_id=$1 AND id=$3", org, t0, group)
		// More retired attempts than a cleanup transaction can delete.
		exec(`INSERT INTO profile_template_failures (org_id,alert_group_id,route_id,profile_id,
            content_revision,legacy,revision,channel,block_id,slot,source_hash,attempt)
            SELECT org_id,alert_group_id,route_id,profile_id,content_revision,legacy,revision,
            channel,'retired-' || i,slot,source_hash,attempt
            FROM profile_template_failures CROSS JOIN generate_series(1,101) i
            WHERE org_id=$1 AND since IS NOT NULL`, org)
		f.queue(start(other))
		f.r.business = clock.NewManual(t0.Add(180 * 24 * time.Hour))
		for range 2 {
			if err := f.r.ExpireProfileAttempts(ctx, t0.Add(180*24*time.Hour)); err != nil {
				t.Fatal(err)
			}
			check(0, 0)
		}
		f.drain(0)
		check(0, 0)
		if number("SELECT count(*) FROM profile_template_failures WHERE org_id=$1", org) != 0 {
			t.Fatal("retention allowed late failure")
		}
	})
}

func TestIntegrationProfileMigratedNotice(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, order := range []string{"root-success-only", "root-first", "notice-first", "previous-writer"} {
			t.Run(order, func(t *testing.T) {
				f := newProfileFixture(t, s)
				ctx := t.Context()
				markers := func() int64 {
					return f.number("SELECT count(*) FROM profile_template_projections WHERE org_id=$1", f.org)
				}
				if markers() != 0 {
					t.Fatal("ordinary Route was marked")
				}
				root := templatePart{"mattermost", "", TemplateRootMessage}
				if order == "previous-writer" {
					f.finish(f.start(root), 1)
					if markers() != 1 {
						t.Fatal("missing initial profile marker")
					}
				}
				// An earlier binary can write the same diagnostic text.
				since := t0.Add(-time.Hour)
				if err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
					return f.previousWarning(tx, TemplateAckTimeoutNotice, since)
				}); err != nil {
					t.Fatal(err)
				}
				if order == "root-success-only" {
					// The row inherited at expansion has no generation yet.
					f.exec("UPDATE routes SET template_error_generation=NULL WHERE org_id=$1 AND id=$2", f.org, f.route)
				}
				success := func(slot string) {
					t.Helper()
					a := f.start()
					k := templatePart{"mattermost", "", slot}
					a.record(k, f.pin.sources()[k], false)
					f.finish(a, 0)
				}
				resolved := func() int64 { return f.templateEvents("resolved") }
				inherited := func() {
					t.Helper()
					if f.number("SELECT count(*) FROM routes WHERE org_id=$1 AND template_error_template='ack_timeout_notice' AND template_error_since=$2", f.org, since) != 1 || markers() != 0 || resolved() != 0 {
						t.Fatal("inherited warning lost or marked as a projection")
					}
				}
				inherited()
				if order != "previous-writer" && order != "root-success-only" {
					f.finish(f.start(root), 1)
				}
				f.pin.Tracked = order != "root-success-only"
				inherited()
				if order == "notice-first" {
					success(TemplateAckTimeoutNotice)
					if markers() != 1 || resolved() != 0 || f.number("SELECT count(*) FROM routes WHERE org_id=$1 AND template_error_template='root_message' AND template_error_since=$2", f.org, t0) != 1 {
						t.Fatal("root failure was not promoted")
					}
					success(TemplateRootMessage)
				} else {
					success(TemplateRootMessage)
					f.pin.Tracked = true
					inherited()
					success(TemplateAckTimeoutNotice)
				}
				success(TemplateAckTimeoutNotice)
				if markers() != 0 || resolved() != 1 || f.number("SELECT count(*) FROM routes WHERE org_id=$1 AND template_error_since IS NOT NULL", f.org) != 0 {
					t.Fatal("warning and Internal alert did not resolve exactly once")
				}
			})
		}
	})
}

func TestIntegrationProfileRetireWithoutDestinations(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, order := range []string{"before-move-result", "after-move-result"} {
			t.Run(order, func(t *testing.T) {
				f := newProfileFixture(t, s)
				reconcile := func() {
					t.Helper()
					if err := f.r.ReconcileProfileAttempts(t.Context(), f.pool, f.group, f.fallback); err != nil {
						t.Fatal(err)
					}
				}
				reconcile()
				if f.number("SELECT count(*) FROM profile_template_results WHERE org_id=$1", f.org) != 0 {
					t.Fatal("untracked render added work")
				}
				f.finish(f.start(templatePart{"mattermost", "", TemplateRootMessage}), 1)
				f.pin.Tracked = true
				f.exec("UPDATE alert_groups SET route_id=$2 WHERE org_id=$1", f.org, f.fallback)
				reconcile()
				if order == "after-move-result" {
					f.drain(0)
					if f.number("SELECT count(*) FROM profile_template_projections WHERE org_id=$1 AND route_id=$2", f.org, f.fallback) != 1 {
						t.Fatal("move lost projection")
					}
				}
				f.pin.Root, f.pin.AckTimeout = "", ""
				for channel := range f.pin.Channels {
					f.pin.Channels[channel] = messageprofiles.Channel{}
				}
				f.savePin()
				reconcile()
				if order == "before-move-result" {
					f.drain(0)
				}
				f.drain(0)
				for _, sql := range []string{
					"SELECT count(*) FROM profile_template_projections WHERE org_id=$1",
					"SELECT count(*) FROM profile_template_failures WHERE org_id=$1 AND since IS NOT NULL",
					"SELECT count(*) FROM routes WHERE org_id=$1 AND template_error_since IS NOT NULL",
					"SELECT count(*) FROM deliveries WHERE org_id=$1",
				} {
					if f.number(sql, f.org) != 0 {
						t.Fatal(sql)
					}
				}
			})
		}
	})
}

func TestIntegrationProfileLegacyIdentity(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		f := newProfileFixture(t, s)
		f.exec("UPDATE alert_group_presentations SET legacy=true WHERE org_id=$1", f.org)
		f.pin.Legacy = true
		slot := templatePart{"mattermost", "", TemplateRootMessage}
		f.finish(f.start(slot), 0)
		old := f.start(slot)
		f.pin.Root = "replaced by compatibility writer"
		f.savePin()
		f.exec("UPDATE message_profile_upgrade SET phase='active' WHERE org_id=$1", f.org)
		// Same profile, content revision and overlay. Only the digest changes.
		f.finish(old, 0)
		if f.number("SELECT count(*) FROM profile_template_failures WHERE org_id=$1", f.org) != 0 {
			t.Fatal("stale legacy render accepted")
		}
	})
}

func TestIntegrationProfileObservedWarning(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, start := range []string{"no-warning", "same-warning"} {
			t.Run(start, func(t *testing.T) {
				f := newProfileFixture(t, s)
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				const slot = TemplateAckTimeoutNotice
				if start == "same-warning" {
					if err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
						return f.previousWarning(tx, slot, t0)
					}); err != nil {
						t.Fatal(err)
					}
				}
				success := func() *ProfileAttempt {
					a := f.start()
					a.record(templatePart{"mattermost", "", slot}, f.pin.AckTimeout, false)
					return a
				}
				generation := func() int64 {
					return f.number("SELECT coalesce(template_error_generation,0) FROM routes WHERE org_id=$1 AND id=$2", f.org, f.route)
				}
				a := success()
				first := generation()
				if a.observed.Valid != (start == "same-warning") || a.observed.Valid && a.observed.Int64 != first {
					t.Fatalf("observed %+v, generation %d", a.observed, first)
				}
				f.queue(a)
				// Block application behind an old writer. In the replacement case
				// even the business time, template kind and diagnostic are identical.
				tx := f.transaction(ctx)
				if err := f.previousWarning(tx, slot, t0); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() {
					n, err := f.r.ApplyProfileResults(ctx, 1, nil)
					if n != 1 && err == nil {
						err = errors.New("expected one queued success")
					}
					done <- err
				}()
				waitProfileLock(ctx, t, tx, 0)
				if err := tx.Commit(ctx); err != nil {
					t.Fatal(err)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				second := generation()
				if second <= first || f.templateEvents("resolved") != 0 ||
					f.number("SELECT count(*) FROM routes WHERE org_id=$1 AND template_error_template=$2 AND template_error_since=$3", f.org, slot, t0) != 1 {
					t.Fatal("delayed success cleared a later warning")
				}
				f.queue(success())
				f.exec("UPDATE routes SET description='unrelated',version=version+1 WHERE org_id=$1 AND id=$2", f.org, f.route)
				if generation() != second {
					t.Fatal("configuration edit replaced the warning")
				}
				f.drain(0)
				if generation() != 0 || f.templateEvents("resolved") != 1 {
					t.Fatal("the next successful notice did not resolve the warning")
				}
			})
		}
	})
}

func TestIntegrationProfileRetireInheritedRoot(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		f := newProfileFixture(t, s)
		ctx := t.Context()
		if err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "UPDATE routes SET template_root_message=$3 WHERE org_id=$1 AND id=$2", f.org, f.route, f.pin.Root); err != nil {
				return err
			}
			return f.previousWarning(tx, TemplateRootMessage, t0.Add(-time.Hour))
		}); err != nil {
			t.Fatal(err)
		}
		part := templatePart{"mattermost", "MB0000000000AA", "custom_text"}
		f.finish(f.start(part), 1)
		markers := func() int64 {
			return f.number("SELECT count(*) FROM profile_template_projections WHERE org_id=$1", f.org)
		}
		if markers() != 0 {
			t.Fatal("lost the earlier Root warning")
		}
		if err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "UPDATE routes SET template_root_message=NULL WHERE org_id=$1 AND id=$2", f.org, f.route); err != nil {
				return err
			}
			return f.r.TemplateSaved(ctx, tx, f.route, f.src.Route.PublicID, []string{TemplateRootMessage})
		}); err != nil {
			t.Fatal(err)
		}
		if markers() != 1 || f.templateEvents("resolved") != 0 || f.templateEvents("firing") != 1 ||
			f.number("SELECT count(*) FROM routes WHERE org_id=$1 AND template_error_since=$2 AND template_error_template='root_message'", f.org, t0) != 1 {
			t.Fatal("retiring Root dropped Custom text or left the inherited warning")
		}
		f.pin.Root = ""
		f.savePin()
		a := f.start()
		a.record(part, f.pin.sources()[part], false)
		f.finish(a, 0)
		if markers() != 0 || f.templateEvents("resolved") != 1 ||
			f.number("SELECT count(*) FROM routes WHERE org_id=$1 AND template_error_since IS NOT NULL", f.org) != 0 {
			t.Fatal("last recovery left the old Root warning")
		}
	})
}

func TestIntegrationProfileRestoreProjection(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		f := newProfileFixture(t, s)
		ctx := t.Context()
		part := templatePart{"mattermost", "MB0000000000AA", "custom_text"}
		f.finish(f.start(part), 1)
		// The preceding binary clears only the legacy fields and resolves
		// the Internal alert. Its transaction cannot see the per-slot cause.
		if err := pgx.BeginFunc(ctx, f.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE routes SET template_error_since=NULL,template_error=NULL,template_error_template=NULL
                WHERE org_id=$1 AND id=$2 AND template_error_template='root_message'`, f.org, f.route); err != nil {
				return err
			}
			return f.r.internal.Resolve(ctx, f.r.q(tx), t0, internalalerts.TemplateError, f.src.Route.PublicID)
		}); err != nil {
			t.Fatal(err)
		}
		if f.number("SELECT count(*) FROM profile_template_projections WHERE org_id=$1", f.org) != 0 || f.templateEvents("resolved") != 1 {
			t.Fatal("legacy clear did not remove projection")
		}
		for range 2 {
			f.finish(f.start(part), 0)
			if f.number(`SELECT count(*) FROM profile_template_projections p JOIN routes r ON r.org_id=p.org_id AND r.id=p.route_id
                WHERE p.org_id=$1 AND r.template_error_since=$2 AND r.template_error_template='root_message'`, f.org, t0) != 1 ||
				f.templateEvents("firing") != 2 || f.templateEvents("resolved") != 1 {
				t.Fatal("missing or repeated warning restoration")
			}
		}
	})
}
