// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration && e2e

package upgrade

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/config"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/logging"
)

// Inspect both executables before dbtest starts even its first container.
// Report bad input as a failed test, including when selecting a single case.
var previous, candidate artifact
var inputError error

func TestMain(m *testing.M) {
	ctx := context.Background()
	previous, candidate, inputError = inputs(ctx)
	if inputError != nil {
		os.Exit(m.Run())
	}
	os.Exit(dbtest.Main(ctx, m))
}

func forEachServer(t *testing.T, run func(*testing.T, dbtest.Server)) {
	t.Helper()
	if previous.digest != "" && candidate.digest != "" {
		t.Logf("previous=%s candidate=%s", previous, candidate)
	}
	if inputError != nil {
		t.Fatalf("refused before PostgreSQL startup: %v", inputError)
	}
	dbtest.ForEach(t, run)
}

func migrate(t *testing.T, exe artifact, url string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	//nolint:gosec // G204: the executable passed the upgrade preflight in TestMain.
	cmd := exec.CommandContext(ctx, exe.path, "dev", "migrate")
	cmd.Env = []string{"MUSTER_DATABASE_URL=" + url}
	if err := cmd.Run(); err != nil {
		t.Fatalf("migrate with %s: %v", exe.revision, err)
	}
}

// TestUpgradeMigrations never reverses the shared running installation.
func TestUpgradeMigrations(t *testing.T) {
	forEachServer(t, func(t *testing.T, server dbtest.Server) {
		url := server.NewDatabase(t)
		cfg := config.Database{URL: logging.Secret(url), SSLMode: "disable"}
		d, err := db.Open(t.Context(), cfg, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		tip := schemaTip(t)
		check := func(want uint) {
			t.Helper()
			checkSchema(t, d.Pool, want)
			var profiles, choices bool
			var validated uint
			err := d.Pool.QueryRow(t.Context(), `SELECT to_regclass('message_profiles') IS NOT NULL,
                EXISTS(SELECT FROM pg_attribute WHERE attrelid='routes'::regclass AND attname='message_overrides' AND NOT attisdropped),
                (SELECT count(*) FROM pg_constraint WHERE convalidated AND conname IN
                  ('organizations_message_profile_fk','organizations_message_styles_check',
                   'routes_message_profile_fk','routes_message_overrides_check'))`).Scan(&profiles, &choices, &validated)
			var guards, metadata int
			if err := d.Pool.QueryRow(t.Context(), `SELECT
                (SELECT count(*) FROM pg_trigger WHERE tgname='message_profile_guard' AND tgenabled='O'),
                (SELECT count(*) FROM pg_class WHERE relname IN ('message_profile_upgrade','message_profile_dirty',
                    'message_profile_drain','alert_group_presentations'))`).Scan(&guards, &metadata); err != nil {
				t.Fatal(err)
			}
			if want >= 90 && (guards != 11 || metadata != 4) || want < 90 && (guards != 0 || metadata != 0) {
				t.Fatalf("schema %d guards=%d metadata=%d", want, guards, metadata)
			}
			checkPresentationChanges(t, d.Pool, want)
			var causes, attempts, results, projections, generation, observed bool
			if err := d.Pool.QueryRow(t.Context(), `SELECT to_regclass('profile_template_failures') IS NOT NULL,
                to_regclass('profile_template_attempt') IS NOT NULL, to_regclass('profile_template_results') IS NOT NULL,
                to_regclass('profile_template_projections') IS NOT NULL,
                EXISTS(SELECT FROM pg_attribute WHERE attrelid='routes'::regclass AND attname='template_error_generation'
                    AND atttypid='bigint'::regtype AND NOT attnotnull AND NOT attisdropped),
                EXISTS(SELECT FROM pg_attribute WHERE attrelid=to_regclass('profile_template_results')
                    AND attname='observed_generation' AND NOT attisdropped)`).Scan(&causes, &attempts, &results, &projections, &generation, &observed); err != nil ||
				causes != (want >= 92) || attempts != (want >= 92) || results != (want >= 92) || projections != (want >= 92) ||
				generation != (want >= 92) || observed != (want >= 92) {
				t.Fatalf("schema %d template causes=%t attempts=%t results=%t projections=%t generation=%t observed=%t: %v", want, causes, attempts, results, projections, generation, observed, err)
			}
			var threadColumns int
			if err := d.Pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_attribute
                WHERE (attrelid, attname) IN (('thread_replies'::regclass,'event_data'),('timeline_entries'::regclass,'thread_notice'))
                  AND atttypid='jsonb'::regtype AND NOT attnotnull AND NOT attisdropped`).Scan(&threadColumns); err != nil ||
				want >= 93 && threadColumns != 2 || want < 93 && threadColumns != 0 {
				t.Fatalf("schema %d thread columns=%d: %v", want, threadColumns, err)
			}
			expected := 2 * (min(want, 89) - baselineSchema)
			if err != nil || profiles != (want >= 88) || choices != (want >= 89) || validated != expected {
				t.Fatalf("schema %d: profiles=%t route columns=%t validated=%d: %v", want, profiles, choices, validated, err)
			}
		}
		migrate(t, previous, url)
		check(baselineSchema)
		migrate(t, candidate, url)
		check(tip)
		for step := tip; step > baselineSchema; step-- {
			if err := d.ReverseExpansion(t.Context(), step-1); err != nil {
				t.Fatalf("down from %d: %v", step, err)
			}
			check(step - 1)
		}
		migrate(t, candidate, url)
		check(tip)
	})
}
