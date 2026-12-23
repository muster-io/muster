// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"context"
	"fmt"
	"time"

	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/messageprofiles/dbgen"
)

// UpgradeStatus is an operator's view. No source identifiers or contents
// leave the Organization. Counts alone never authorize activation.
type UpgradeStatus struct {
	Phase                                                                string
	Total, Missing, DirtySources, LegacyReplicas, Draining, LegacyLeases int64
}

// UpgradeStatus counts claims and registrations using the same real instant.
func (s *Service) UpgradeStatus(ctx context.Context, realNow time.Time) (UpgradeStatus, error) {
	r, err := s.store.ReadProfileUpgrade(ctx, dbgen.ReadProfileUpgradeParams{
		OrgID: s.orgID, RealNow: realNow, LiveSince: realNow.Add(-keyring.LiveExpiry),
	})
	if err != nil {
		return UpgradeStatus{}, fmt.Errorf("read Message profile upgrade progress: %w", err)
	}
	return UpgradeStatus{Phase: r.Phase, Total: r.Total, Missing: r.Missing, DirtySources: r.DirtySources,
		LegacyReplicas: r.LegacyReplicas, Draining: int64(r.Draining), LegacyLeases: r.LegacyLeases}, nil
}

// Channel is a resolved document. An empty Thread is explicit even when
// a profile contains no Alerts block. There is no inheritance left to apply.
type Channel struct {
	Blocks           []Block        `json:"blocks"`
	Thread           map[string]any `json:"thread"`
	AckTimeoutNotice *string        `json:"ack_timeout_notice,omitempty"`
}

// Freeze resolves all four channels together. Even a Destination added much
// later needs no profile, draft, Version history or further defaults to render
// its blocks. Link rules bind before condition matching. Their definitions stay live.
func Freeze(doc Document, d Differences, rules []string) (map[string]Channel, error) {
	out := make(map[string]Channel, len(channels))
	err := d.draft(doc).eachChannel(func(ch string, r Resolved) error {
		for _, b := range r.Blocks {
			if b.Kind == "links" && (b.Settings["rules"] == nil || b.Settings["rules"] == "all") {
				b.Settings["rules"] = append([]string{}, rules...)
			}
		}
		out[ch] = Channel{Blocks: r.Blocks, Thread: r.Thread, AckTimeoutNotice: doc.AckTimeoutNotice}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// PreviousStyles is the palette of the 0.2.5 adapters. Later Organization
// choices never change it, even when a legacy source needs another sweep.
func PreviousStyles() Styles {
	return defaultStyles()
}
