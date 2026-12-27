// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package upgrade

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// All three builds can have the same development version label.
const (
	baseline       = "0095e25396c89bfa23ebc4ad3f55c825ffed1433"
	profileRelease = "905ab81c0c8945d53e6865593e55bf32da974162"
	baselineSchema = 87
	profileSchema  = 95
	markerSchema   = 96
	editorSchema   = 97
)

type artifact struct {
	path, version, commit, revision, digest string
}

func (a artifact) String() string {
	return fmt.Sprintf("muster %s (commit %s) vcs.revision=%s sha256=%s", a.version, a.commit, a.revision, a.digest)
}

func (a artifact) previousSchema() uint {
	switch a.revision {
	case baseline:
		return baselineSchema
	case profileRelease:
		return profileSchema
	default:
		return 0
	}
}

var (
	fullRevision = regexp.MustCompile("^[0-9a-f]{40}$")
	fullDigest   = regexp.MustCompile("^[0-9a-f]{64}$")
	versionLine  = regexp.MustCompile(`^muster ([^[:space:]]+) \(commit ([0-9a-fA-F]{7,40})\)$`)
)

func identify(line, vcs string) (artifact, error) {
	parts := versionLine.FindStringSubmatch(strings.TrimSpace(line))
	if parts == nil {
		return artifact{}, errors.New("expected muster version with an explicit Git revision")
	}
	rev := strings.ToLower(parts[2])
	if !fullRevision.MatchString(vcs) || !strings.HasPrefix(vcs, rev) {
		return artifact{}, errors.New("muster version disagrees with the embedded Git revision")
	}
	return artifact{version: parts[1], commit: rev, revision: vcs}, nil
}

func inspect(ctx context.Context, path string) (artifact, error) {
	if path == "" {
		return artifact{}, errors.New("supply an explicit path to an executable")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return artifact{}, err
	}
	info, err := os.Stat(abs) //nolint:gosec // G703: the executable path is the explicit test input
	if err != nil {
		return artifact{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return artifact{}, errors.New("expected a regular executable")
	}
	// Inspect the same file whose bytes we fingerprint, including in a stripped build.
	f, err := os.Open(abs) //nolint:gosec // G304, G703: the executable path is the explicit test input
	if err != nil {
		return artifact{}, err
	}
	defer f.Close()
	build, err := buildinfo.Read(f)
	if err != nil || build.Path != "github.com/muster-io/muster/cmd/muster" {
		return artifact{}, errors.New("expected the Go executable built from cmd/muster")
	}
	var vcs, revision, modified string
	for _, v := range build.Settings {
		switch v.Key {
		case "vcs":
			vcs = v.Value
		case "vcs.revision":
			revision = v.Value
		case "vcs.modified":
			modified = v.Value
		}
	}
	if vcs != "git" || modified != "false" || !fullRevision.MatchString(revision) {
		return artifact{}, errors.New("expected a clean Git build with a full vcs.revision")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return artifact{}, err
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, f); err != nil {
		return artifact{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, abs, "version") //nolint:gosec // G204: explicit executable under test
	cmd.Env = []string{}
	out, err := cmd.Output()
	if err != nil {
		return artifact{}, fmt.Errorf("run muster version: %w", err)
	}
	a, err := identify(string(out), revision)
	if err != nil {
		return artifact{}, err
	}
	a.path = abs
	a.digest = fmt.Sprintf("%x", digest.Sum(nil))
	return a, nil
}

func distinct(old, next artifact, expected string) error {
	if old.digest == next.digest || old.revision == next.revision {
		return errors.New("upgrade-check refuses identical binaries or revisions")
	}
	if !fullDigest.MatchString(old.digest) || !fullDigest.MatchString(next.digest) {
		return errors.New("expected two complete executable SHA-256 digests")
	}
	if old.previousSchema() == 0 {
		return errors.New("PREVIOUS_MUSTER must be built from v0.2.5 (" + baseline + ") or C-44 (" + profileRelease + ")")
	}
	if !fullRevision.MatchString(expected) || next.revision != expected || next.previousSchema() != 0 {
		return errors.New("CANDIDATE_MUSTER must be built from the checkout under test")
	}
	return nil
}

// Verify the bytes again before a migration or restart. A replacement at
// the same path can still print the original version line.
func (a artifact) verify(ctx context.Context) error {
	current, err := inspect(ctx, a.path)
	if err != nil {
		return err
	}
	if current != a {
		return errors.New("the executable changed after the upgrade preflight")
	}
	return nil
}

func inputs(ctx context.Context) (artifact, artifact, error) {
	old, err := inspect(ctx, os.Getenv("PREVIOUS_MUSTER"))
	if err != nil {
		return artifact{}, artifact{}, fmt.Errorf("PREVIOUS_MUSTER: %w", err)
	}
	next, err := inspect(ctx, os.Getenv("CANDIDATE_MUSTER"))
	if err != nil {
		return artifact{}, artifact{}, fmt.Errorf("CANDIDATE_MUSTER: %w", err)
	}
	return old, next, distinct(old, next, os.Getenv("UPGRADE_CANDIDATE_REVISION"))
}
