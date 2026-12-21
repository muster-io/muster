// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build lint

package delivery

import "context"

// ProbeDirect exercises the worker's send and edit calls for the lint 5 privacy check.
func ProbeDirect(ctx context.Context, sender DirectMessenger, content DirectContent) DirectOutcome {
	return sendDirect(ctx, sender, content, content.MessageID != "")
}
