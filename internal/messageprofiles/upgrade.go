// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/messageprofiles/dbgen"
)

// Ready reads only the committed phase. It never counts the queue or
// reveals the upgrade status to an ordinary caller.
func (s *Service) Ready(ctx context.Context) (bool, error) {
	ready, err := s.store.ProfilesReady(ctx, s.orgID)
	if err != nil {
		return false, fmt.Errorf("read Message profile readiness: %w", err)
	}
	return ready, nil
}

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
	ThreadLimitSet   bool           `json:"thread_limit_set,omitempty"`
	AckTimeoutNotice *string        `json:"ack_timeout_notice,omitempty"`
	LinkPosition     *linkPosition  `json:"link_position,omitempty"`
}

// Freeze resolves all four channels together. Even a Destination added much
// later needs no profile, draft, Version history or further defaults to render
// its blocks. Link rules bind before condition matching. Their definitions stay live.
func Freeze(doc Document, d Differences, rules []string) (map[string]Channel, error) {
	original, err := d.beforeLegacyOrder(doc, storedSettings)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Channel, len(channels))
	draft := d.draft(doc)
	draft.settings = storedSettings
	err = draft.eachChannel(func(ch string, r Resolved) error {
		for _, b := range r.Blocks {
			if b.Kind == "links" && (b.Settings["rules"] == nil || b.Settings["rules"] == "all") {
				b.Settings["rules"] = append([]string{}, rules...)
			}
		}
		source := r
		if original != nil {
			source = original[ch]
		}
		out[ch] = Channel{Blocks: r.Blocks, Thread: r.Thread, ThreadLimitSet: strings.HasSuffix(r.threadPaths["limit"], "/thread/limit"),
			AckTimeoutNotice: doc.AckTimeoutNotice, LinkPosition: d.linkPosition(ch, source)}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// FreezeLegacy binds even computed 0.2.5 values. The C-38 link line is
// shared and follows all four movable parts, independent of their order.
// Pin its ID explicitly so moving Alerts cannot pull Links along with it.
// Ordinary profile edits keep the placement selected by the profile.
func FreezeLegacy(compact Document, layout Legacy, rules []string) (map[string]Channel, error) {
	layout.OwnLabels, layout.OwnLayout = true, true
	d, err := ApplyLegacy(compact, Differences{}, Differences{}, layout.Changes(Legacy{}, true, nil))
	if err != nil {
		return nil, err
	}
	for _, b := range compact.Blocks {
		if b.Kind == "links" {
			editSetting(&d.Route, b.ID, "placement", "shared", false)
			d.Route.Order = slices.DeleteFunc(d.Route.Order, func(id string) bool { return id == b.ID })
			d.Route.Order = append(d.Route.Order, b.ID)
		}
	}
	return Freeze(compact, d, rules)
}

// PreviousStyles is the palette of the 0.2.5 adapters. Later Organization
// choices never change it, even when a legacy source needs another sweep.
func PreviousStyles() Styles {
	return defaultStyles()
}
