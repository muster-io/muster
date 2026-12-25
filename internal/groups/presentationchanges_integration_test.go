// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package groups_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/templates"
)

func TestIntegrationPresentationChanges(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		ctx, e := t.Context(), setup(t, server)
		pool := e.d.Pool
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := pool.Exec(ctx, sql, args...); err != nil {
				t.Fatal(err)
			}
		}
		store := messageprofiles.NewStore(pool)
		if err := messageprofiles.Ensure(ctx, store, e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		registerPresentationReplica(t, e, "current", 2)
		reconcilePresentations(t, e)
		if ready, err := e.groups.ActivatePresentations(ctx, "current"); err != nil || !ready {
			t.Fatalf("fresh activation %v: %v", ready, err)
		}
		log := logging.New(e.log, logging.LevelInfo)
		writer := audit.NewWriter(log, e.clock)
		e.groups = groups.New(groups.Config{OrgID: e.orgID, Store: groups.NewStore(pool), Business: e.clock, Real: e.real,
			Log: log, Audit: writer, CapturePresentations: true,
			Restamp: func(ctx context.Context, tx groups.DBTX, ids []int64, routeID int64) error {
				return routing.RestampAlerts(ctx, tx, e.orgID, ids, routeID)
			}})
		e.sink = ingest.Chain(e.router, e.groups)
		e.routes.SetMessageProfiles(messageprofiles.New(e.orgID, store))
		e.routes.SetPresentationChanges(e.groups.SaveRoutePresentation)
		r := e.route(t, "db", "db", "alertname", "pod")
		e.route(t, "other", "other", "alertname")
		example := func(status, team, pod string) string {
			return alert(status, "2026-10-07T11:00:00Z", "team", team, "pod", pod, "alertname", "Probe")
		}
		e.process(t, gk, example("firing", "db", "one"), example("firing", "db", "two"), example("firing", "db", "closed"), example("firing", "other", "third"))
		e.process(t, gk, example("resolved", "db", "closed"))
		id := func(pod string) int64 {
			t.Helper()
			return e.count(t, "SELECT id FROM alert_groups WHERE public_id=$1", e.groupOf(t, pod))
		}
		first, second, closed, other := id("one"), id("two"), id("closed"), id("third")
		assert := func(id, rev int64, lang string) {
			t.Helper()
			p, n, err := groups.ReadPresentation(ctx, pool, e.orgID, id)
			if err != nil || p == nil || n != rev || p.Language != lang {
				t.Fatalf("group %d revision %d presentation %+v: %v", id, n, p, err)
			}
			if leak, _, err := groups.ReadPresentation(ctx, pool, e.orgID+1, id); err != nil || leak != nil {
				t.Fatalf("foreign read: %+v %v", leak, err)
			}
		}
		settings := organization.NewService(e.orgID, organization.NewSettingsStore(pool), writer, e.clock)
		settings.SetPresentationChanges(e.groups.SaveOrganizationPresentation)
		org, err := settings.Get(ctx)
		if err != nil {
			t.Fatal(err)
		}
		after := org
		after.TimeZone = "Asia/Tokyo"
		// The write transaction really conflicts with creation, Reopen,
		// moves and Resolve. An independent reader cannot see its results.
		rollback := errors.New("rollback ordered write")
		err = db.Write(ctx, pool, func(tx pgx.Tx) error {
			ok, err := e.groups.SaveOrganizationPresentation(ctx, tx, org, after)
			if err != nil || !ok {
				t.Fatalf("capture %t %v", ok, err)
			}
			for _, sql := range []string{
				"SELECT id FROM routes WHERE org_id=$1 FOR SHARE NOWAIT",
				"SELECT id FROM alert_groups WHERE org_id=$1 AND status<>'resolved' FOR NO KEY UPDATE NOWAIT",
			} {
				_, err := pool.Exec(ctx, sql, e.orgID)
				if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "55P03" {
					t.Fatalf("%s: %v", sql, err)
				}
			}
			assert(first, 0, "en")
			return rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatal(err)
		}
		in := routing.Input{Name: r.Name, Matchers: r.Matchers, GroupKey: r.GroupKey, Policy: r.Policy}
		in.Policy.Language = "ru"
		save := func() error { _, err := e.routes.Update(ctx, by, r.PublicID, nil, in); return err }
		// Fail the second recipient. A previous ID, audit, Route and wake-up
		// must roll back as one unit.
		audits := e.count(t, "SELECT count(*) FROM audit_log WHERE org_id=$1", e.orgID)
		exec(`CREATE FUNCTION reject_second() RETURNS trigger LANGUAGE plpgsql AS $$
            BEGIN
                IF EXISTS(SELECT FROM alert_group_presentation_changes WHERE org_id=NEW.org_id) THEN
                    RAISE EXCEPTION 'stop after first recipient';
                END IF;
                RETURN NEW;
            END; $$;
            CREATE TRIGGER reject_second BEFORE INSERT ON alert_group_presentation_changes
            FOR EACH ROW EXECUTE FUNCTION reject_second()`)
		if err := save(); err == nil || !strings.Contains(err.Error(), "stop after first recipient") || e.count(t, "SELECT count(*) FROM alert_group_presentation_changes") != 0 ||
			e.count(t, "SELECT count(*) FROM open_group_updates") != 0 || e.count(t, "SELECT count(*) FROM audit_log WHERE org_id=$1", e.orgID) != audits ||
			e.count(t, "SELECT count(*) FROM routes WHERE id=$1 AND language='en' AND version=$2", r.ID, r.Version) != 1 {
			t.Fatalf("partial or successful failed write: %v", err)
		}
		exec("DROP TRIGGER reject_second ON alert_group_presentation_changes")
		if err := save(); err != nil {
			t.Fatal(err)
		}
		assert(first, 1, "ru")
		assert(second, 1, "ru")
		assert(closed, 0, "en")
		assert(other, 0, "en")

		q := dbgen.New(pool)
		claims, err := db.WriteOne(ctx, pool, func(tx pgx.Tx) ([]dbgen.ClaimOpenGroupUpdateRow, error) {
			return dbgen.New(tx).ClaimOpenGroupUpdate(ctx, dbgen.ClaimOpenGroupUpdateParams{OrgID: e.orgID, Kinds: []string{groups.KindRouteMessageSettings},
				Owner: "lost", Now: e.real.Now(), LeaseUntil: e.real.Now().Add(groups.UpdateLease)})
		})
		if err != nil || len(claims) != 1 || !claims[0].PresentationWork {
			t.Fatalf("claim %+v %v", claims, err)
		}
		// A rename plus language must reuse even a leased presentation
		// wake-up. No worker is running to hide a second ordinary walk.
		in.Name, in.Policy.Language = r.Name+" renamed", "en"
		if err := save(); err != nil {
			t.Fatal(err)
		}
		if n, err := db.WriteOne(ctx, pool, func(tx pgx.Tx) (int64, error) {
			return dbgen.New(tx).FinishPresentationChange(ctx, dbgen.FinishPresentationChangeParams{OrgID: e.orgID, RouteID: r.ID, AlertGroupID: first, Revision: 1})
		}); err != nil || n != 0 {
			t.Fatalf("stale claim acknowledged revision 1: %d %v", n, err)
		}
		if e.count(t, "SELECT count(*) FROM open_group_updates") != 1 ||
			e.count(t, "SELECT count(*) FROM open_group_updates WHERE presentation_work AND leased_by='lost'") != 1 {
			t.Fatal("rename and language did not share the claimed wake-up")
		}
		input := inputOf(org)
		input.TimeZone = after.TimeZone
		input.TeamLabel = &org.TeamLabel
		if _, err := settings.Update(ctx, audit.System, audit.TransportAPI, netip.Addr{}, nil, input); err != nil {
			t.Fatal(err)
		}
		assert(first, 3, "en")
		assert(second, 3, "en")
		assert(closed, 0, "en")
		assert(other, 1, "en")
		if e.count(t, `SELECT count(*) FROM alert_group_presentations WHERE document->>'time_zone'='Asia/Tokyo'`) != 0 ||
			e.count(t, `SELECT count(*) FROM alert_group_presentation_changes WHERE fields->'/policy/language'->>'revision'='2'
                AND fields->'/time_zone'->>'revision'='3' AND document->>'time_zone'='Asia/Tokyo'`) != 2 {
			t.Fatal("changed a base or lost earlier fields")
		}
		n, err := e.groups.MoveOpenAlertGroups(ctx, groups.Requester{Actor: audit.System, Transport: audit.TransportSystem}, r.PublicID)
		if err != nil || n != 2 {
			t.Fatalf("move %d: %v", n, err)
		}
		if err := e.routes.Delete(ctx, by, r.PublicID, nil); err != nil {
			t.Fatal(err)
		}
		if e.count(t, `SELECT count(*) FROM alert_group_presentation_changes c JOIN routes r ON r.id=c.work_route_id
            AND r.org_id=c.org_id WHERE r.is_default AND c.desired_revision=3 AND c.applied_revision=0`) != 2 {
			t.Fatal("moved targets lost their pending revisions")
		}

		e.real.Advance(groups.UpdateLease + time.Second)
		if _, err := q.LockOpenGroupUpdate(ctx, dbgen.LockOpenGroupUpdateParams{OrgID: e.orgID, ID: claims[0].ID, Owner: "lost", Now: e.real.Now()}); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("expired owner: %v", err)
		}
		rendered := map[int64]int{}
		e.groups.SetRerender(func(ctx context.Context, tx groups.DBTX, r groups.Rendering) error {
			p, rev, err := groups.ReadPresentation(ctx, tx, e.orgID, r.Group.ID)
			if err != nil || p == nil || rev == 0 || !r.Configuration || len(r.Events) > 0 || p.TimeZone != "Asia/Tokyo" {
				t.Fatalf("render: %+v %d %v", p, rev, err)
			}
			rendered[r.Group.ID]++
			r.Changed()
			return nil
		})
		worker := &groups.UpdateWorker{Service: e.groups, Batch: 1, Log: log, Lease: db.Lease{Owner: "replacement", Duration: groups.UpdateLease, Clocks: clock.Clocks{Business: e.clock, Real: e.real}}}
		for range 2 {
			if _, err := worker.Round(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if len(rendered) != 3 || rendered[first] != 1 || rendered[second] != 1 || rendered[other] != 1 ||
			e.count(t, "SELECT count(*) FROM open_group_updates") != 0 ||
			e.count(t, "SELECT count(*) FROM alert_group_presentation_changes WHERE desired_revision=applied_revision") != 3 {
			t.Fatalf("worker progress %v %s", rendered, e.log)
		}
	})
}

func TestIntegrationPresentationLegacyRead(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupPrune(t, s).env
		ctx, pool := t.Context(), e.d.Pool
		if err := messageprofiles.Ensure(ctx, messageprofiles.NewStore(pool), e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		r := e.route(t, "db", "db", "alertname")
		e.process(t, gk, alert("firing", "2026-10-07T11:00:00Z", "alertname", "DiskFull", "team", "db", "pod", "a"))
		reconcilePresentations(t, e)
		id := e.count(t, "SELECT id FROM alert_group_presentations p JOIN alert_groups g ON g.id=p.alert_group_id WHERE p.org_id=$1 AND p.legacy AND p.route_id=$2", e.orgID, r.ID)
		e.route(t, "cache", "cache", "alertname")
		e.process(t, gk, alert("firing", "2026-10-07T11:01:00Z", "alertname", "CacheFull", "team", "cache", "pod", "b"))
		reconcilePresentations(t, e)
		sample := e.count(t, "SELECT id FROM alert_groups WHERE org_id=$1 AND public_id=$2", e.orgID, e.groupOf(t, "b"))
		renderer := messages.New(messages.Config{OrgID: e.orgID, DB: pool, Business: e.clock, Real: e.real, PublicURL: "https://muster.example.org"})
		renderer.SetPinnedPresentations(func(ctx context.Context, db messages.DBTX, id int64) (*messages.Presentation, error) {
			pin, _, err := groups.ReadPresentation(ctx, db, e.orgID, id)
			return pin, err
		})
		render := func(active bool) string {
			t.Helper()
			src, err := renderer.Load(ctx, pool, sample)
			if err != nil || src.HasPresentation() != active {
				t.Fatalf("visible pin %t: %v", active, err)
			}
			got, err := renderer.RootWithoutAttempt(ctx, pool, src, messages.MarkupMarkdown)
			if err != nil || got.Message.HasProfile() || len(got.Message.Blocks) != 0 {
				t.Fatalf("legacy Root: %v", err)
			}
			raw, err := json.Marshal(got.Message)
			if err != nil {
				t.Fatal(err)
			}
			return string(raw)
		}
		before := render(false)
		// An old writer commits while the next sweep is paused.
		if _, err := pool.Exec(ctx, "UPDATE routes SET template_root_message='replacement',version=version+1 WHERE org_id=$1 AND id=$2", e.orgID, r.ID); err != nil {
			t.Fatal(err)
		}
		if p, _, err := groups.ReadPresentation(ctx, pool, e.orgID, id); err != nil || p != nil {
			t.Fatalf("temporary legacy document visible: %+v %v", p, err)
		}
		reconcilePresentations(t, e)
		if _, err := pool.Exec(ctx, "UPDATE message_profile_upgrade SET phase='active' WHERE org_id=$1", e.orgID); err != nil {
			t.Fatal(err)
		}
		p, rev, err := groups.ReadPresentation(ctx, pool, e.orgID, id)
		if err != nil || p == nil || !p.Legacy || rev != 0 || p.Root != "replacement" || len(p.DocumentHash) != 32 {
			t.Fatalf("published legacy pin: %+v %v", p, err)
		}
		if after := render(true); after != before {
			t.Fatalf("activation changed legacy Desired state: %s -> %s", before, after)
		}
	})
}

func TestIntegrationPresentationDelayedResult(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupPrune(t, s)
		ctx, pool := t.Context(), e.d.Pool
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := pool.Exec(ctx, sql, args...); err != nil {
				t.Fatal(err)
			}
		}
		if err := messageprofiles.Ensure(ctx, messageprofiles.NewStore(pool), e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		first, second := e.group(t, e.orgID, "First", nil), e.group(t, e.orgID, "Second", nil)
		reconcilePresentations(t, e.env)
		old := t0.AddDate(-3, 0, 0)
		exec(`CREATE TABLE timeline_entries_p202310 PARTITION OF timeline_entries
        FOR VALUES FROM ('2023-10-01 00:00:00+00') TO ('2023-11-01 00:00:00+00')`)
		exec("UPDATE alert_groups SET created_at=$2 WHERE org_id=$1", e.orgID, old)
		exec(`UPDATE alert_group_presentations SET legacy=false,
        document=document || '{"template_root_message":"{{ index .Alerts 90 }}"}'::jsonb WHERE org_id=$1`, e.orgID)
		exec("UPDATE message_profile_upgrade SET phase='active' WHERE org_id=$1", e.orgID)
		e.clock.Set(old)
		r := messages.New(messages.Config{OrgID: e.orgID, DB: pool, Log: logging.New(e.log, logging.LevelInfo), Business: e.clock, Real: e.real, PublicURL: "https://muster.example.org"})
		r.SetPinnedPresentations(func(ctx context.Context, db messages.DBTX, id int64) (*messages.Presentation, error) {
			p, _, err := groups.ReadPresentation(ctx, db, e.orgID, id)
			return p, err
		})
		for _, id := range []int64{first, first, second} {
			src, err := r.Load(ctx, pool, id)
			if err != nil {
				t.Fatal(err)
			}
			attempt, err := r.BeginProfileAttempt(ctx, pool, src)
			if err != nil || attempt == nil {
				t.Fatalf("attempt %v %v", attempt, err)
			}
			if _, err = r.ProfileRoot(ctx, pool, attempt, messages.MarkupMarkdown); err != nil {
				t.Fatal(err)
			}
			if err = db.Write(ctx, pool, func(tx pgx.Tx) error {
				return r.QueueProfileAttempt(ctx, tx, attempt)
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := pool.Exec(ctx, "DELETE FROM profile_template_results WHERE org_id=$1", e.orgID); !presentationConstraint(err, "message_profile_writer_check") {
			t.Fatalf("old worker discarded delayed results: %v", err)
		}
		e.clock.Set(t0)
		exec("DROP TABLE timeline_entries_p202310")
		blocked := errors.New("one unavailable group")
		apply := func(block bool) (int, error) {
			return r.ApplyProfileResults(ctx, 10, func(ctx context.Context, tx messages.DBTX, id int64, at time.Time, detail string) error {
				if block && id == first {
					return blocked
				}
				return groups.RecordSystemEntry(ctx, tx, groups.SystemEntry{OrgID: e.orgID, AlertGroupID: id, At: at, System: groups.SystemFallbackTemplateUsed, Detail: detail})
			})
		}
		if n, err := apply(true); n != 1 || !errors.Is(err, blocked) ||
			e.count(t, "SELECT count(*) FROM profile_template_results WHERE org_id=$1 AND alert_group_id=$2", e.orgID, first) != 2 ||
			e.count(t, "SELECT count(*) FROM timeline_entries WHERE org_id=$1 AND alert_group_id=$2 AND at=$3", e.orgID, second, t0) != 1 {
			t.Fatalf("blocked group held up another or lost its order: %d %v", n, err)
		}
		if n, err := apply(false); n != 2 || err != nil ||
			e.count(t, "SELECT count(*) FROM timeline_entries WHERE org_id=$1 AND system_event='fallback_template_used' AND at=$2", e.orgID, t0) != 2 ||
			e.count(t, "SELECT count(*) FROM profile_template_failures WHERE org_id=$1 AND since=$2", e.orgID, old) != 2 {
			t.Fatalf("lost original failure time or delayed Timeline: %d %v", n, err)
		}
		if _, err := pool.Exec(ctx, "DELETE FROM profile_template_failures WHERE org_id=$1", e.orgID); !presentationConstraint(err, "message_profile_writer_check") {
			t.Fatalf("old worker removed failure evidence: %v", err)
		}
	})
}

// The language save commits while A is closed. A reopens before any
// recipient is claimed. Both later edits must still apply independently.
func TestIntegrationPresentationLayers(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, server dbtest.Server) {
		ctx, e := t.Context(), setup(t, server)
		pool := e.d.Pool
		store := messageprofiles.NewStore(pool)
		if err := messageprofiles.Ensure(ctx, store, e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		registerPresentationReplica(t, e, "current", 2)
		reconcilePresentations(t, e)
		if ready, err := e.groups.ActivatePresentations(ctx, "current"); err != nil || !ready {
			t.Fatalf("activation %t %v", ready, err)
		}
		log := logging.New(e.log, logging.LevelInfo)
		writer := audit.NewWriter(log, e.clock)
		e.groups = groups.New(groups.Config{OrgID: e.orgID, Store: groups.NewStore(pool), Business: e.clock, Real: e.real,
			Log: log, Audit: writer, CapturePresentations: true})
		e.sink = ingest.Chain(e.router, e.groups)
		profiles := messageprofiles.New(e.orgID, store).WithWrites(writer, e.clock, templates.New(e.clock, e.real))
		e.routes.SetMessageProfiles(profiles)
		e.routes.SetPresentationChanges(e.groups.SaveRoutePresentation)
		page, err := profiles.List(ctx, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		actor := messageprofiles.Requester{Actor: by.Actor, Transport: by.Transport}
		profile, err := profiles.Create(ctx, actor, messageprofiles.Creation{Input: messageprofiles.Input{Name: new("Copy")}, SourceID: page.DefaultID})
		if err != nil {
			t.Fatal(err)
		}
		parent := func(limit int) {
			t.Helper()
			doc := profile.Document
			for _, block := range doc.Blocks {
				if block.Kind == "alerts" {
					block.Settings["limit"] = limit
				}
			}
			profile, err = profiles.Update(ctx, actor, profile.PublicID, &profile.Version, messageprofiles.Input{Document: &doc})
			if err != nil {
				t.Fatal(err)
			}
		}
		parent(3)
		rt := e.route(t, "limits", "limits", "alertname", "pod")
		in := routing.Input{Name: rt.Name, Matchers: rt.Matchers, GroupKey: rt.GroupKey, Policy: rt.Policy}
		save := func() {
			t.Helper()
			rt, err = e.routes.Update(ctx, by, rt.PublicID, &rt.Version, in)
			if err != nil {
				t.Fatal(err)
			}
		}
		in.MessageProfile = &routing.MessageProfileInput{ProfileID: &profile.PublicID}
		save()
		in.MessageProfile = nil
		input := func(pod, state, start string) string {
			return alert(state, start, "team", "limits", "pod", pod, "alertname", "Disk")
		}
		const start = "2026-10-07T11:00:00Z"
		e.process(t, gk, input("a", "firing", start))
		id := func(pod string) int64 {
			return e.count(t, "SELECT id FROM alert_groups WHERE org_id=$1 AND public_id=$2", e.orgID, e.groupOf(t, pod))
		}
		a := id("a")
		// A is an unmodified copy of Compact except for a representable
		// limit. It must still prepare the full post-template input.
		renderer := messages.New(messages.Config{OrgID: e.orgID, DB: pool, Business: e.clock, Real: e.real,
			PublicURL: "https://muster.example.org"})
		renderer.SetPinnedPresentations(func(ctx context.Context, tx messages.DBTX, id int64) (*messages.Presentation, error) {
			pin, _, err := groups.ReadPresentation(ctx, tx, e.orgID, id)
			return pin, err
		})
		src, err := renderer.Load(ctx, pool, a)
		if err != nil {
			t.Fatal(err)
		}
		for _, mk := range []messages.Markup{messages.MarkupMarkdown, messages.MarkupHTML, messages.MarkupMrkdwn, messages.MarkupCommonMark} {
			got, err := renderer.RootWithoutAttempt(ctx, pool, src, mk)
			if err != nil || !got.Message.HasProfile() || len(got.Message.Blocks) == 0 || got.Message.Blocks[0].Kind != "heading" {
				t.Fatalf("Compact bypassed profile delivery on %s: %v", mk, err)
			}
		}
		e.clock.Advance(time.Minute)
		e.process(t, gk, input("a", "resolved", start))
		parent(10)
		bAlert := input("b", "firing", start)
		e.process(t, gk, bAlert)
		b := id("b")
		if a == b || e.count(t, "SELECT count(*) FROM open_group_updates WHERE org_id=$1", e.orgID) != 0 {
			t.Fatal("a profile edit enqueued work or merged the groups")
		}
		in.Policy.Language = "ru"
		save()
		e.clock.Advance(time.Minute)
		e.process(t, gk, bAlert, input("a", "firing", "2026-10-07T11:02:00Z"))
		if id("a") != a || e.count(t, "SELECT reopen_count FROM alert_groups WHERE org_id=$1 AND id=$2", e.orgID, a) != 1 {
			t.Fatal("the original group did not reopen")
		}
		check := func(id, rev int64, lang string, limit int, ownLabels bool) {
			t.Helper()
			pin, n, err := groups.ReadPresentation(ctx, pool, e.orgID, id)
			if err != nil || pin == nil || pin.Legacy || n != rev || pin.Language != lang || pin.OwnLabels != ownLabels || len(pin.Channels) != 4 {
				t.Fatalf("group %d expected revision %d language %s: %+v %v", id, rev, lang, pin, err)
			}
			for ch, channel := range pin.Channels {
				if pin.Layouts[ch].AlertsListed != limit || channel.Thread["limit"] != float64(limit) ||
					ownLabels && len(channel.LegacyLabels([]string{"unexpected"})) != 0 {
					t.Fatalf("group %d channel %s at revision %d expected limit %d: %+v", id, ch, n, limit, channel)
				}
			}
		}
		check(a, 0, "en", 3, false)
		check(b, 1, "ru", 10, false)
		in.Policy.Language = "en"
		save()
		check(a, 1, "en", 3, false)
		check(b, 2, "en", 10, false)

		// One legacy label edit and one layout edit are separate. On
		// reset ignore a bogus echo and bind to the current parent's 10.
		in.OwnMessageLabels, in.MessageLabels = new(true), []string{}
		layout := rt.CompatibilityView().MessageLayout
		layout.AlertsListed = 6
		in.OwnMessageLayout, in.MessageLayout = new(true), &layout
		save()
		check(a, 2, "en", 6, true)
		check(b, 3, "en", 6, true)
		in.OwnMessageLayout = new(false)
		layout.AlertsListed = 14
		save()
		parent(12)
		check(a, 3, "en", 10, true)
		check(b, 4, "en", 10, true)
		in.OwnMessageLabels = new(false)
		in.MessageLabels = []string{"ignored"}
		save()
		check(a, 4, "en", 10, false)
		check(b, 5, "en", 10, false)
		if e.count(t, `SELECT count(*) FROM open_group_updates WHERE org_id=$1 AND presentation_work`, e.orgID) != 1 {
			t.Fatal("pending updates lost their shared Route wake-up")
		}
		rendered := map[int64]int{}
		e.groups.SetRerender(func(_ context.Context, _ groups.DBTX, r groups.Rendering) error {
			rendered[r.Group.ID]++
			r.Changed()
			return nil
		})
		worker := &groups.UpdateWorker{Service: e.groups, Batch: 1, Log: log, Lease: db.Lease{Owner: "current", Duration: groups.UpdateLease, Clocks: clock.Clocks{Business: e.clock, Real: e.real}}}
		for range 3 {
			if _, err := worker.Round(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if rendered[a] != 1 || rendered[b] != 1 || len(rendered) != 2 || e.count(t, "SELECT count(*) FROM open_group_updates WHERE org_id=$1", e.orgID) != 0 {
			t.Fatalf("repeat claims changed recipients: %v", rendered)
		}
	})
}
