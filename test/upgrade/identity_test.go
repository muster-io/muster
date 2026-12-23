// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package upgrade

import (
	"os"
	"strings"
	"testing"
)

func TestUpgradeIdentity(t *testing.T) {
	for _, bad := range []string{"", "muster dev (commit unknown)", "muster dev (commit dead)", "muster dev (commit deadbeef)\nextra"} {
		if _, err := identify(bad, ""); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if _, err := identify("muster dev (commit 0000000)", baseline); err == nil {
		t.Fatal("commit mismatch")
	}
	a, err := identify("muster 0.0.0-dev (commit 0095e253)\n", baseline)
	if err != nil {
		t.Fatal(err)
	}
	b, err := identify("muster 0.0.0-dev (commit 123456789abc)", "")
	if err != nil {
		t.Fatal(err)
	}
	a.digest, b.digest = "hash1", "hash2"
	if distinct(a, b) != nil || distinct(b, a) == nil || !strings.Contains(a.String(), a.revision) {
		t.Fatal("the baseline is the revision, not the version label")
	}
	for _, same := range []artifact{a, {revision: baseline, digest: b.digest}, {revision: baseline[:7], digest: b.digest}, {revision: b.revision, digest: a.digest}} {
		if err := distinct(a, same); err == nil || !strings.Contains(err.Error(), "identical") {
			t.Fatal("accepted identical binaries or revisions")
		}
	}
}

func TestUpgradeInputs(t *testing.T) {
	t.Setenv("PREVIOUS_MUSTER", "")
	if _, _, err := inputs(t.Context()); err == nil || !strings.Contains(err.Error(), "PREVIOUS_MUSTER") {
		t.Fatal("missing input accepted")
	}
	name, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{".", name, "testdata/nonexistent"} {
		if _, err := inspect(t.Context(), bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
