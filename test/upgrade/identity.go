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

// v0.2.5 can have the same dev version label as the candidate.
const baseline = "0095e25396c89bfa23ebc4ad3f55c825ffed1433"

type artifact struct {
	path, version, revision, digest string
}

func (a artifact) String() string {
	return fmt.Sprintf("muster %s (commit %s) sha256=%s", a.version, a.revision, a.digest)
}

var versionLine = regexp.MustCompile(`^muster ([^[:space:]]+) \(commit ([0-9a-fA-F]{7,40})\)$`)

func identify(line, vcs string) (artifact, error) {
	parts := versionLine.FindStringSubmatch(strings.TrimSpace(line))
	if parts == nil {
		return artifact{}, errors.New("expected muster version with an explicit Git revision")
	}
	rev := strings.ToLower(parts[2])
	if vcs != "" && !strings.HasPrefix(vcs, rev) {
		return artifact{}, errors.New("muster version disagrees with the embedded Git revision")
	}
	return artifact{version: parts[1], revision: rev}, nil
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
	var vcs string
	for _, v := range build.Settings {
		if v.Key == "vcs.revision" {
			vcs = v.Value
		}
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
	a, err := identify(string(out), vcs)
	if err != nil {
		return artifact{}, err
	}
	a.path = abs
	a.digest = fmt.Sprintf("%x", digest.Sum(nil))
	return a, nil
}

func distinct(old, next artifact) error {
	if old.digest == next.digest || strings.HasPrefix(old.revision, next.revision) || strings.HasPrefix(next.revision, old.revision) {
		return errors.New("upgrade-check refuses identical binaries or revisions")
	}
	if !strings.HasPrefix(baseline, old.revision) {
		return errors.New("PREVIOUS_MUSTER must be built from v0.2.5 (" + baseline + ")")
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
	return old, next, distinct(old, next)
}
