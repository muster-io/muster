// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestMain runs the suite and drops the template database that its harnesses copied. A failed drop leaves the
// template on the server, as a failed drop of a harness's database leaves that one; the server that failed it fails
// the drops of the harnesses' databases too, which their tests report.
func TestMain(m *testing.M) {
	code := m.Run()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	_ = dropTemplate(ctx)
	cancel()
	os.Exit(code)
}
