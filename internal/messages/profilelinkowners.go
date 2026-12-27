// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/muster-io/muster/internal/links"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages/dbgen"
)

// missingPairs bounds the owner read by matching scope keys on the displayed
// rows and by the values selected for aggregate labels. A missing label can
// still have a named link next to its own visible Alert. Only placement
// "label" can use values from a Labels block without a visible Alert.
func (p profileLabels) missingPairs(keys []string, rows, sample []SourceAlert, blocks []messageprofiles.Block, placement string) map[profilePair]bool {
	wanted := make(map[string]bool, len(keys))
	missing := make(map[profilePair]bool)
	for _, key := range keys {
		wanted[key] = true
		for _, a := range rows {
			if value := a.Labels[key]; value != "" {
				missing[profilePair{key, value}] = true
			}
		}
	}
	if placement == "label" && p.data.labels != nil {
		for _, b := range blocks {
			if b.Kind != "labels" || b.Settings["enabled"] == false {
				continue
			}
			p.eachLabel(b.Settings, func(key string, a profileAggregate) {
				if wanted[key] {
					for _, value := range a.labelValues(b.Settings) {
						if value != "" {
							missing[profilePair{key, value}] = true
						}
					}
				}
			})
		}
	}
	for _, a := range sample {
		if len(missing) == 0 {
			break
		}
		for key, value := range a.Labels {
			delete(missing, profilePair{key, value})
		}
	}
	return missing
}

type ownerPair struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Resolve each pair only once. Keep all the owner's original labels for
// .Labels, but never let another scope key use it as an incidental match.
func (p *profileLinks) resolveOwners(ctx context.Context, q queries, orgID int64, src *Source, showResolved bool, tail []SourceAlert, missing map[profilePair]bool) (map[string][]links.LabelOwner, error) {
	if len(missing) == 0 {
		return nil, nil
	}
	indices := make(map[linkOwner]int, len(p.owners))
	for i, id := range p.owners {
		indices[id] = i
	}
	out := make(map[string][]links.LabelOwner)
	add := func(id linkOwner, labels map[string]string, key string) {
		index, ok := indices[id]
		if !ok {
			index = len(p.owners)
			indices[id] = index
			p.owners = append(p.owners, id)
		}
		out[key] = append(out[key], links.LabelOwner{Index: index, Labels: labels})
	}
	if src.ID == 0 {
		// Snapshot tail is already in stable C-12 order. Keep its original
		// ordinals through the separate display sort, even for equal labels.
		for _, a := range tail {
			for key, value := range a.Labels {
				pair := profilePair{key, value}
				if missing[pair] {
					add(ownerOf(a), a.Labels, key)
					delete(missing, pair)
				}
			}
			if len(missing) == 0 {
				break
			}
		}
		return out, nil
	}
	pairs := make([]ownerPair, 0, len(missing))
	for pair := range missing {
		pairs = append(pairs, ownerPair{pair.key, pair.value})
	}
	raw, _ := json.Marshal(pairs) // strings only
	owners, err := q.ListProfileLinkOwners(ctx, dbgen.ListProfileLinkOwnersParams{
		OrgID: orgID, AlertGroupID: src.ID, Pairs: raw, ShowResolved: showResolved,
		PreviewResolvedFrom: src.selection.from, PreviewResolvedIds: src.selection.ids,
	})
	if err != nil {
		return nil, fmt.Errorf("read Message profile Link rule owners: %w", err)
	}
	for _, owner := range owners {
		id := linkOwner{id: owner.AlertID, episode: owner.Episode}
		labels := jsonMap(owner.Labels)
		for _, key := range owner.Keys {
			add(id, labels, key)
		}
	}
	return out, nil
}
