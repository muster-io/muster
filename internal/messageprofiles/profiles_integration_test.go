// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package messageprofiles

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/db/dbtest/migrated"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/managedby"
	"github.com/muster-io/muster/internal/organization"
)

func TestMain(m *testing.M) {
	os.Exit(dbtest.Main(context.Background(), m))
}

func profileDB(t *testing.T, s dbtest.Server) (*pgxpool.Pool, int64) {
	t.Helper()
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, migrated.NewDatabase(t, s))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	orgs := organization.NewStore(pool)
	if err := organization.Ensure(ctx, orgs, logging.New(io.Discard, logging.LevelInfo), t0); err != nil {
		t.Fatal(err)
	}
	org, err := orgs.GetOrganization(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return pool, org.ID
}

// TestIntegrationConcurrentMessageProfiles races two startup transactions without
// relying on the outer migration lock. An existing choice or style survives a retry.
func TestIntegrationConcurrentMessageProfiles(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		pool, orgID := profileDB(t, s)
		store := NewStore(pool)
		ready := make(chan struct{}, 2)
		start := make(chan struct{})
		done := make(chan error, 2)
		for range 2 {
			go func() {
				ready <- struct{}{}
				<-start
				done <- Ensure(ctx, store, orgID, t0)
			}()
		}
		<-ready
		<-ready
		close(start)
		if err := errors.Join(<-done, <-done); err != nil {
			t.Fatal(err)
		}
		catalogue := New(orgID, store)
		page, err := catalogue.List(ctx, 0, 10)
		if err != nil || len(page.Items) != 2 || page.Items[0].SystemKey != Compact || page.Items[1].SystemKey != Detailed ||
			page.DefaultID != page.Items[0].PublicID || page.Styles != defaultStyles() || len(page.LabelExclusions) != 0 {
			t.Fatalf("first page %+v, %v", page, err)
		}
		before, err := catalogue.Get(ctx, page.Items[0].PublicID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE organizations o SET default_message_profile_id = p.id,
			message_status_styles = jsonb_set(message_status_styles, '{resolved,emoji}', '"✅"'),
			message_label_exclusions = ARRAY['pod_*'], version = o.version + 1
			FROM message_profiles p WHERE o.id = $1 AND p.org_id = $1 AND p.system_key = 'detailed'`, orgID); err != nil {
			t.Fatal(err)
		}
		if err := Ensure(ctx, store, orgID, t0.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		again, err := catalogue.List(ctx, 0, 10)
		if err != nil || !slices.Equal(again.Items, page.Items) || again.DefaultID != page.Items[1].PublicID ||
			again.Styles.Resolved.Emoji != "✅" || !slices.Equal(again.LabelExclusions, []string{"pod_*"}) {
			t.Fatalf("restart replaced an ID or setting: %+v, %v", again, err)
		}
		after, err := catalogue.Get(ctx, before.PublicID)
		if err != nil || !reflect.DeepEqual(after, before) {
			t.Fatalf("restart changed the document: %+v, %v", after, err)
		}
		var version, updates int64
		if err := pool.QueryRow(ctx, `SELECT version, (SELECT count(*) FROM open_group_updates WHERE org_id = $1)
			FROM organizations WHERE id = $1`, orgID).Scan(&version, &updates); err != nil || version != 2 || updates != 0 {
			t.Errorf("Organization version %d, open group updates %d, %v", version, updates, err)
		}
	})
}

// TestIntegrationMessageProfileIsolation also checks a SQL failure on the second
// insert. The first built-in and the settings commit only on the successful retry.
func TestIntegrationMessageProfileIsolation(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		pool, orgID := profileDB(t, s)
		store := NewStore(pool)
		if err := Ensure(ctx, store, orgID, t0); err != nil {
			t.Fatal(err)
		}
		var other int64
		if err := pool.QueryRow(ctx, `INSERT INTO organizations (public_id, name, time_zone, severity_label,
			severity_mapping, severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
			retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days,
			totp_required, oidc_token_grace_seconds, created_at, updated_at)
			SELECT 'RG0000000000BB', 'Other', time_zone, severity_label, severity_mapping, severity_styles,
				critical_is_urgent, instance_labels, 14, 90, 730, 365, totp_required, oidc_token_grace_seconds,
				created_at, updated_at FROM organizations WHERE id = $1 RETURNING id`, orgID).Scan(&other); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO message_profiles (org_id, public_id, name, format_version,
			document, created_at, updated_at) VALUES ($1, 'MP0000000000BB', 'Detailed', 1, '{"blocks":[]}', $2, $2)`,
			other, t0); err != nil {
			t.Fatal(err)
		}
		if err := Ensure(ctx, store, other, t0); err == nil {
			t.Fatal("expected name conflict")
		}
		var clean bool
		if err := pool.QueryRow(ctx, `SELECT default_message_profile_id IS NULL AND message_status_styles IS NULL
			AND NOT EXISTS (SELECT 1 FROM message_profiles WHERE org_id = $1 AND system_key IS NOT NULL)
			FROM organizations WHERE id = $1`, other).Scan(&clean); err != nil || !clean {
			t.Fatalf("failed startup left partial settings or profiles: %v", err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM message_profiles WHERE org_id = $1 AND system_key IS NULL`, other); err != nil {
			t.Fatal(err)
		}
		if err := Ensure(ctx, store, other, t0); err != nil {
			t.Fatal(err)
		}
		foreign, err := New(other, store).List(ctx, 0, 10)
		if err != nil || len(foreign.Items) != 2 || foreign.DefaultID != foreign.Items[0].PublicID {
			t.Fatalf("other Organization: %+v, %v", foreign, err)
		}
		local := New(orgID, store)
		first, err := local.List(ctx, 0, 1)
		if err != nil || len(first.Items) != 1 || first.Next == 0 || first.DefaultID == foreign.DefaultID {
			t.Fatalf("first page %+v, %v", first, err)
		}
		second, err := local.List(ctx, first.Next, 1)
		if err != nil || len(second.Items) != 1 || second.Items[0].SystemKey != Detailed || second.Next != 0 {
			t.Fatalf("second page %+v, %v", second, err)
		}
		for _, item := range foreign.Items {
			if _, err := local.Get(ctx, item.PublicID); !errors.Is(err, ErrNotFound) {
				t.Errorf("foreign ID: %v", err)
			}
		}
	})
}

// TestIntegrationMessageProfileWrites exercises real jsonb equality, the
// If-Match race, and rollback after the SQL write but before audit commit.
func TestIntegrationMessageProfileWrites(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		pool, orgID := profileDB(t, s)
		store := NewStore(pool)
		if err := Ensure(ctx, store, orgID, t0); err != nil {
			t.Fatal(err)
		}
		// The migrated test database has no Leader to create the Audit log partition for t0.
		if _, err := pool.Exec(ctx, `CREATE TABLE audit_log_p202610 PARTITION OF audit_log
			FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00')`); err != nil {
			t.Fatal(err)
		}
		svc := profileWriter(orgID, store)
		list, err := svc.List(ctx, 0, 10)
		if err != nil || len(list.Items) != 2 {
			t.Fatalf("catalogue %+v, %v", list, err)
		}
		source := list.Items[1]
		in := Creation{SourceID: source.PublicID, SourceVersion: &source.Version,
			Input: Input{Name: new("Operations"), ManagedBy: managedby.Set("terraform")}}
		duplicate, err := svc.Create(ctx, author, in)
		if err != nil || duplicate.ContentRevision != 1 || duplicate.Version != 1 {
			t.Fatalf("copy %+v, %v", duplicate, err)
		}
		if _, err := svc.Create(ctx, author, in); !errors.Is(err, ErrNameTaken) {
			t.Fatalf("duplicate: %v", err)
		}
		unchanged, err := svc.Update(ctx, author, duplicate.PublicID, &duplicate.Version, Input{Document: &duplicate.Document})
		if err != nil || !reflect.DeepEqual(duplicate, unchanged) {
			t.Fatalf("no-op %+v, %v", unchanged, err)
		}
		start := make(chan struct{})
		results := make(chan error, 2)
		for _, title := range []string{"First", "Second"} {
			go func() {
				<-start
				d := duplicate.Document
				d.AckTimeoutNotice = &title
				_, err := svc.Update(ctx, author, duplicate.PublicID, &duplicate.Version, Input{Document: &d})
				results <- err
			}()
		}
		close(start)
		a, b := <-results, <-results
		if a != nil {
			a, b = b, a
		}
		if a != nil || !errors.Is(b, ErrVersionMismatch) {
			t.Fatalf("concurrent writers: %v / %v", a, b)
		}
		badActor := author
		badActor.Actor = audit.CLI("")
		if _, err := svc.Update(ctx, badActor, duplicate.PublicID, new(int64(2)), Input{Name: new("Partial")}); err == nil {
			t.Fatal("committed without an audit entry")
		}
		got, err := svc.Get(ctx, duplicate.PublicID)
		if err != nil || got.Version != 2 || got.ContentRevision != 2 || got.Document.AckTimeoutNotice == nil ||
			got.ManagedBy != "terraform" || got.Name != duplicate.Name {
			t.Fatalf("after rollback %+v, %v", got, err)
		}
		renamed, err := svc.Update(ctx, author, duplicate.PublicID, &got.Version, Input{Name: new("Renamed")})
		if err != nil || renamed.Version != 3 || renamed.ContentRevision != 2 {
			t.Fatalf("rename %+v, %v", renamed, err)
		}
		var created, updated int
		if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE action='message_profile.created'),
				count(*) FILTER (WHERE action='message_profile.updated')
			FROM audit_log WHERE org_id=$1 AND resource_public_id=$2`, orgID, duplicate.PublicID).Scan(&created, &updated); err != nil || created != 1 || updated != 2 {
			t.Fatalf("created %d, updated %d: %v", created, updated, err)
		}
	})
}
