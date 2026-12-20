// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package escalation

import (
	"testing"

	"github.com/muster-io/muster/internal/escalation/dbgen"
	"github.com/muster-io/muster/internal/groups"
)

func TestStoppedDirectMessagePerson(t *testing.T) {
	row := dbgen.ListRunPagesRow{Kind: groups.PageKindDirectMessage, State: groups.PageNotDelivered}
	row.UserOutcome.String, row.UserOutcome.Valid = groups.PagePending, true
	if p := personOf(row); p.Outcome != groups.PagePending || p.Reason != "" {
		t.Errorf("stopped direct message: %+v", p)
	}
	row.Kind = groups.PageKindCall
	if p := personOf(row); p.Outcome != groups.PageNotDelivered || p.Reason != "" {
		t.Errorf("stopped call: %+v", p)
	}
}
