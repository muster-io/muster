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
		if _, err := identify(bad, baseline); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, bad := range []string{"", baseline[:12], baseline + "0", strings.Repeat("z", 40), profileRelease} {
		if _, err := identify("muster dev (commit 0095e253)", bad); err == nil {
			t.Fatalf("accepted missing, short or mismatched vcs.revision %q", bad)
		}
	}
	const head = "123456789abcdef0123456789abcdef012345678"
	next, err := identify("muster 0.0.0-dev (commit 123456789abc)", head)
	if err != nil {
		t.Fatal(err)
	}
	next.digest = strings.Repeat("b", 64)
	for rev, schema := range map[string]uint{baseline: 87, profileRelease: 95} {
		old, err := identify("muster 0.0.0-dev (commit "+rev[:8]+")\n", rev)
		if err != nil {
			t.Fatal(err)
		}
		old.digest = strings.Repeat("a", 64)
		if err := distinct(old, next, head); err != nil || old.previousSchema() != schema ||
			old.revision != rev || old.commit != rev[:8] || !strings.Contains(old.String(), rev) {
			t.Fatalf("rejected distinct builds with the same dev label: %v", err)
		}
		for _, same := range []artifact{old, {revision: rev, digest: next.digest}, {revision: head, digest: old.digest}} {
			if err := distinct(old, same, head); err == nil || !strings.Contains(err.Error(), "identical") {
				t.Fatal("accepted identical binaries or revisions")
			}
		}
		for _, wrong := range []string{"", rev[:7], rev[:8] + strings.Repeat("a", 32), head} {
			other := old
			other.revision = wrong
			if distinct(other, next, head) == nil {
				t.Fatalf("accepted wrong previous revision %q", wrong)
			}
		}
		if distinct(next, old, rev) == nil || distinct(old, next, "") == nil || distinct(old, next, rev) == nil ||
			distinct(old, artifact{revision: head, digest: "short"}, head) == nil {
			t.Fatal("accepted swapped, unverified or unexpected inputs")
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
