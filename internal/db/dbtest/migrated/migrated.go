// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

// Package migrated gives an integration test a database with every migration applied: a copy of a dbtest.Template
// that db.Migrate migrated once per server and test process. The tests of the migrations themselves take an empty
// database from dbtest.Server.NewDatabase instead.
package migrated

import (
	"context"
	"io"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/config"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/logging"
)

// template is a database with every migration applied.
var template = With("migrated")

// NewDatabase creates a database with every migration applied for the test on s and drops it when the test ends; it
// returns its URL.
func NewDatabase(t testing.TB, s dbtest.Server) string {
	t.Helper()
	return s.NewDatabaseFrom(t, template)
}

// With returns a template, named name, with every migration applied and then each of steps run on it in order, for a
// package whose tests all need more than the migrations: steps make no row that depends on the time or differs from
// test to test.
func With(name string, steps ...func(ctx context.Context, pool *pgxpool.Pool) error) *dbtest.Template {
	return dbtest.NewTemplate(name, func(ctx context.Context, url string) error {
		conn := config.Database{URL: logging.Secret(url), SSLMode: "disable"}
		d, err := db.Open(ctx, conn, conn)
		if err != nil {
			return err
		}
		defer d.Close()
		if err := d.Migrate(ctx, logging.New(io.Discard, logging.LevelInfo)); err != nil {
			return err
		}
		for _, step := range steps {
			if err := step(ctx, d.Pool); err != nil {
				return err
			}
		}
		return nil
	})
}
