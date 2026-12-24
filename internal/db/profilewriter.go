// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// MarkWriter identifies a transaction that observes the message profile
// boundary. The guard still reads and locks the phase in the database.
// A session setting would also authorize the next borrower of the connection.
func MarkWriter(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, "SET LOCAL muster.message_profile_writer = '2'"); err != nil {
		return fmt.Errorf("identify the message profile writer: %w", err)
	}
	return nil
}

// Write marks the transaction before any queries can read or change state.
func Write(ctx context.Context, b Beginner, f func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, b, func(tx pgx.Tx) error {
		if err := MarkWriter(ctx, tx); err != nil {
			return err
		}
		return f(tx)
	})
}

// WriteOne also covers a single statement over the pool, such as a renewal.
// The caller can act on the returned row only after a successful commit.
func WriteOne[T any](ctx context.Context, b Beginner, f func(pgx.Tx) (T, error)) (T, error) {
	var result T
	err := Write(ctx, b, func(tx pgx.Tx) error {
		var err error
		result, err = f(tx)
		return err
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return result, nil
}
