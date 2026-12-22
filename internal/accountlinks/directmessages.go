// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package accountlinks

import (
	"context"
	"fmt"
	"time"

	"github.com/muster-io/muster/internal/accountlinks/dbgen"
)

// MarkUnreachable records the messenger's final refusal in the Page's transaction.
// The caller holds the original link for no key update and has checked its version.
func MarkUnreachable(ctx context.Context, tx DBTX, org, link int64, at time.Time, reason string) error {
	if err := dbgen.New(tx).MarkUnreachable(ctx, dbgen.MarkUnreachableParams{
		OrgID: org, ID: link, At: at, Reason: reason,
	}); err != nil {
		return fmt.Errorf("mark the account link unreachable: %w", err)
	}
	return nil
}

// ClearUnreachable removes the mark under the same lock on delivery or a verified press.
func ClearUnreachable(ctx context.Context, tx DBTX, org, link int64) error {
	if err := dbgen.New(tx).ClearUnreachable(ctx, dbgen.ClearUnreachableParams{OrgID: org, ID: link}); err != nil {
		return fmt.Errorf("clear the account link's unreachable mark: %w", err)
	}
	return nil
}
