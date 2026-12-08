// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package webhooks

import (
	"cmp"
	"slices"

	"github.com/muster-io/muster/internal/mentions"
)

// MentionTarget is a resolved Mention as data (WebhookMentionTarget, C-15.FR-11, revised for L2): Muster does not know
// the markup of the receiving endpoint, so everyone has its token — the symbolic name its Mention entry or step chose,
// as a template's `.Mentions` reads it — a group its name, a User — the On-call of a Team among them — their
// public_id, display name and login, and a Team its slug and name. A field a type does not have is left out.
type MentionTarget struct {
	Type  string  `json:"type"`
	Token *string `json:"token,omitempty"`
	ID    *string `json:"id,omitempty"`
	Name  *string `json:"name,omitempty"`
	Login *string `json:"login,omitempty"`
	Slug  *string `json:"slug,omitempty"`
}

// MentionTargets are the targets of a Loud event as the body carries them, in the order Resolve gave them, each once
// — two mentions of everyone with one token are one target of the type everyone; none is the empty list, never null.
func MentionTargets(ts []mentions.Target) []MentionTarget {
	out := make([]MentionTarget, 0, len(ts))
	var tokens []string
	for _, t := range ts {
		switch t.Kind {
		case mentions.TargetEveryone:
			token := cmp.Or(t.Everyone, mentions.EveryoneAll)
			if slices.Contains(tokens, token) {
				continue
			}
			tokens = append(tokens, token)
			out = append(out, MentionTarget{Type: mentions.TargetEveryone, Token: &token})
		case mentions.TargetGroup:
			name := t.Group
			out = append(out, MentionTarget{Type: mentions.TargetGroup, Name: &name})
		case mentions.TargetUser:
			if t.User == nil {
				continue
			}
			id, name, login := t.User.PublicID, t.User.Name, t.User.Login
			out = append(out, MentionTarget{Type: mentions.TargetUser, ID: &id, Name: &name, Login: &login})
		case mentions.TargetTeam:
			if t.Team == nil {
				continue
			}
			slug, name := t.Team.Slug, t.Team.Name
			out = append(out, MentionTarget{Type: mentions.TargetTeam, Name: &name, Slug: &slug})
		}
	}
	return out
}
