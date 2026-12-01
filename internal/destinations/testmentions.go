// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"slices"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/mentions"
)

// "Would mention" of the step-by-step test (C-42.FR-4): for each Loud step, whom the Destination's Mention entries for
// the step's event would mention, read as the Destination page reads them — each entry with what it mentions now on
// the business clock — and, for the Reminder and the Takeover, the Owner and the previous Owner, whom L1 mentions
// whatever the entries (C-28.FR-4). It reads and sends nothing: a Test message carries no Mention, records no "Mention
// not delivered" and changes no warning of the Destination (C-28.FR-3).

// The kinds of whom a step would mention (WouldMentionKind).
const (
	WouldEveryone      = "everyone"
	WouldUser          = "user"
	WouldGroup         = "group"
	WouldTeam          = "team"
	WouldOnCall        = "on_call"
	WouldOwner         = "owner"
	WouldPreviousOwner = "previous_owner"
)

// Why an entry would mention nobody (WouldMentionReason).
const (
	ReasonNoAccountLink      = "no_account_link"
	ReasonDeleted            = "deleted"
	ReasonNoTeamMention      = "no_team_mention"
	ReasonNoOnCall           = "no_on_call"
	ReasonNoTeams            = "no_teams"
	ReasonExamplePerson      = "example_person"
	ReasonMentionUnavailable = "mention_unavailable"
)

// WouldMentionEntry is one Mention a step would make (WouldMentionEntry): its kind and the name it would write — or,
// with a reason, what its entry names and why it would mention nobody — and the Team of an On-call or of a target from
// the label.
type WouldMentionEntry struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Team   string `json:"team,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// WouldMention is whom a Loud step would mention, in the order of the Destination's entries.
type WouldMention struct {
	Entries []WouldMentionEntry `json:"entries"`
}

// Names are the names a step's Test message writes after "Would mention:": each one it would mention, once.
func (w *WouldMention) Names() []string {
	if w == nil {
		return nil
	}
	var out []string
	for _, e := range w.Entries {
		if e.Reason == "" && !slices.Contains(out, e.Name) {
			out = append(out, e.Name)
		}
	}
	return out
}

// TestOwner is the Owner of a run's Reminder and the previous Owner of its Takeover: the person who acknowledged in
// the step acknowledge, by their display name and the username of their Account link in the Destination's identity
// space, or one of the example people when a Service account runs the test.
type TestOwner struct {
	Name     string
	Username string
	Linked   bool
	Example  bool
}

// wouldMention is whom a step of the plan p would mention through the Destination's entries, with teams, the Teams of
// the run's source, for the targets from the label, and owner as the Owner of the Reminder and the previous Owner of
// the Takeover; nil for a Quiet step.
func wouldMention(entries []mentions.Entry, p delivery.StepPlan, teams []string, owner TestOwner) *WouldMention {
	if !p.Loud {
		return nil
	}
	out := &WouldMention{Entries: []WouldMentionEntry{}}
	for _, m := range p.Mentions {
		switch m {
		case mentions.Owner:
			out.Entries = append(out.Entries, ownerEntry(WouldOwner, owner))
		case mentions.PreviousOwner:
			out.Entries = append(out.Entries, ownerEntry(WouldPreviousOwner, owner))
		default:
			for _, e := range entries {
				if len(e.Events) == 0 || slices.Contains(e.Events, m) {
					out.Entries = append(out.Entries, entryMentions(e, teams)...)
				}
			}
		}
	}
	return out
}

// ownerEntry is the Owner as the kind of Mention: by the username of their Account link, else by their display name
// with the reason that they have none, and an example person with that reason.
func ownerEntry(kind string, o TestOwner) WouldMentionEntry {
	switch {
	case o.Example:
		return WouldMentionEntry{Kind: kind, Name: o.Name, Reason: ReasonExamplePerson}
	case !o.Linked || o.Username == "":
		return WouldMentionEntry{Kind: kind, Name: o.Name, Reason: ReasonNoAccountLink}
	}
	return WouldMentionEntry{Kind: kind, Name: o.Username}
}

// entryMentions is what the entry e would mention now: everyone by its word, a group by its name, a person by the
// username of their Account link, a Team by its Team mention, the On-call of a Team by theirs — the targets from the
// label for each of teams — and, for each that would mention nobody, what it names with the reason.
func entryMentions(e mentions.Entry, teams []string) []WouldMentionEntry {
	kind := wouldKind(e.Target.Kind)
	if !e.Available {
		return []WouldMentionEntry{{Kind: kind, Name: targetName(e), Reason: ReasonMentionUnavailable}}
	}
	switch e.Target.Kind {
	case mentions.TargetEveryone:
		return []WouldMentionEntry{{Kind: kind, Name: e.Target.Everyone}}
	case mentions.TargetGroup:
		return []WouldMentionEntry{{Kind: kind, Name: e.Target.Group}}
	case mentions.TargetUser:
		if e.User == nil || e.User.Deleted {
			return []WouldMentionEntry{{Kind: kind, Name: targetName(e), Reason: ReasonDeleted}}
		}
		return resolved(kind, firstResolution(e), "", e.User.Name, ReasonNoAccountLink)
	case mentions.TargetTeam, mentions.TargetOnCallOfTeam:
		if e.Team == nil || e.Team.Deleted {
			return []WouldMentionEntry{{Kind: kind, Name: targetName(e), Reason: ReasonDeleted}}
		}
		return resolved(kind, firstResolution(e), e.Team.Name, e.Team.Name, emptyReason(e.Target.Kind))
	case mentions.TargetTeamsFromLabel, mentions.TargetOnCallOfTeamsFromLabel:
		var out []WouldMentionEntry
		for _, r := range e.ResolvesTo {
			if r.Team != nil && slices.Contains(teams, r.Team.Name) {
				out = append(out, resolved(kind, r, r.Team.Name, r.Team.Name, emptyReason(e.Target.Kind))...)
			}
		}
		if len(out) == 0 {
			return []WouldMentionEntry{{Kind: kind, Name: e.Target.Kind, Reason: ReasonNoTeams}}
		}
		return out
	}
	return nil
}

// resolved is what the resolution r of an entry of the kind would mention, for the Team team: each Mention by its name,
// a person without an Account link with ReasonNoAccountLink, and, when it mentions nobody, the entry by name with the
// reason none.
func resolved(kind string, r mentions.Resolution, team, name, none string) []WouldMentionEntry {
	if len(r.Mentions) == 0 {
		return []WouldMentionEntry{{Kind: kind, Name: name, Team: team, Reason: none}}
	}
	out := make([]WouldMentionEntry, 0, len(r.Mentions))
	for _, m := range r.Mentions {
		w := WouldMentionEntry{Kind: kind, Name: m.Name, Team: team}
		if m.Kind == mentions.TargetUser && !m.Linked {
			w.Reason = ReasonNoAccountLink
		}
		out = append(out, w)
	}
	return out
}

// firstResolution is what an entry that names no Team from the label mentions now; none for an entry not resolved.
func firstResolution(e mentions.Entry) mentions.Resolution {
	if len(e.ResolvesTo) == 0 {
		return mentions.Resolution{}
	}
	return e.ResolvesTo[0]
}

// emptyReason is why a Team or an On-call target mentions nobody: the Team has no Team mention for the Connection,
// or nobody is on call.
func emptyReason(kind string) string {
	if kind == mentions.TargetOnCallOfTeam || kind == mentions.TargetOnCallOfTeamsFromLabel {
		return ReasonNoOnCall
	}
	return ReasonNoTeamMention
}

// wouldKind is the kind of Mention a target kind makes.
func wouldKind(kind string) string {
	switch kind {
	case mentions.TargetEveryone:
		return WouldEveryone
	case mentions.TargetUser:
		return WouldUser
	case mentions.TargetGroup:
		return WouldGroup
	case mentions.TargetOnCallOfTeam, mentions.TargetOnCallOfTeamsFromLabel:
		return WouldOnCall
	}
	return WouldTeam
}

// targetName is what an entry names, for one that would mention nobody: the word of everyone, the group, the User's
// login, the Team's name, or the kind of a target from the label.
func targetName(e mentions.Entry) string {
	switch {
	case e.Target.Kind == mentions.TargetEveryone:
		return e.Target.Everyone
	case e.Target.Kind == mentions.TargetGroup:
		return e.Target.Group
	case e.User != nil:
		return e.User.Login
	case e.Team != nil:
		return e.Team.Name
	case e.Target.UserID != "":
		return e.Target.UserID
	case e.Target.TeamID != "":
		return e.Target.TeamID
	}
	return e.Target.Kind
}
