// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package routing

import (
	"slices"

	"github.com/muster-io/muster/internal/mentions"
)

// The ids of the Route profiles (C-08.FR-7).
const (
	ProfilePaging        = "paging"
	ProfileInformational = "informational"
)

// Profile is a Route profile: a starting set of Route settings that only pre-fills a new Route and is never stored.
// Neither profile sets a Minimum severity (C-26.FR-11).
type Profile struct {
	ID              string
	Name            string
	MinimumSeverity string
	GroupKey        []string
	Policy          Policy
}

// The values of the "Routing and lifecycle" table of defaults.md.
const (
	hour = 3600
	day  = 24 * hour
)

// paging is the Paging profile, which the Default route also takes: every Loud event of mentions.Events Loud and new
// Alerts leaving the acknowledgement (C-36.FR-8).
func paging() Profile {
	return Profile{
		ID: ProfilePaging, Name: "Paging", MinimumSeverity: MinimumNone,
		GroupKey: []string{"alertname", "severity", "cluster"},
		Policy: Policy{
			ReopenWindowSeconds: 15 * 60, GracePeriodSeconds: 15 * 60, UrgentRiseRemovesAck: true,
			SnoozeDurationsSeconds: []int64{hour, 4 * hour, day}, ThreadBatchingWindowSeconds: 60, StormThreshold: 20,
			Language:   LanguageEnglish,
			AckTimeout: AckTimeout{Enabled: true, FirstIntervalSeconds: 15 * 60},
			Reminders:  Reminders{Enabled: true, FirstIntervalSeconds: 4 * hour, CapSeconds: day},
			LoudEvents: slices.Clone(mentions.Events),
		},
	}
}

// informational is the Informational profile: no ack timeout, no Reminders, long Snooze durations, and only a new
// Alert Group Loud (C-36.FR-8).
func informational() Profile {
	p := paging()
	p.ID, p.Name = ProfileInformational, "Informational"
	p.Policy.SnoozeDurationsSeconds = []int64{day, 3 * day, 7 * day}
	p.Policy.AckTimeout.Enabled = false
	p.Policy.Reminders.Enabled = false
	p.Policy.LoudEvents = []string{mentions.KindNewAlertGroup}
	return p
}

// Profiles are the Route profiles, Paging first, read from the built-in defaults; each call returns fresh copies.
func Profiles() []Profile {
	return []Profile{paging(), informational()}
}
