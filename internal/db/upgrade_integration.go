// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration && e2e

package db

import (
	"context"
	"io"

	"github.com/muster-io/muster/internal/logging"
)

// ReverseExpansion exercises down files under the normal migration lock,
// only on the disposable database of the upgrade suite. Neither the CLI
// nor the running product supports a downgrade.
func (d *DB) ReverseExpansion(ctx context.Context, target uint) error {
	return d.locked(ctx, func(ctx context.Context, c conn) error {
		driver, err := newDriver(ctx, logging.New(io.Discard, logging.LevelInfo), c)
		if err != nil {
			return err
		}
		m, err := migrateWith(migrationFiles, migrationsDir, driver)
		if err != nil {
			return err
		}
		defer m.Close()
		return m.Migrate(target)
	})
}
