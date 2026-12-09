// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"slices"
	"testing"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
)

// mentionEntry is a Mention entry for the events with what it resolves to now, as a read gives it.
func mentionEntry(target mentions.EntryTarget, events []string, res ...mentions.Resolution) mentions.Entry {
	return mentions.Entry{EntryInput: mentions.EntryInput{Target: target, Events: events}, Available: true,
		ResolvesTo: res}
}

func resolution(team *mentions.TeamRef, ms ...mentions.Resolved) mentions.Resolution {
	return mentions.Resolution{Team: team, Mentions: ms}
}

func plan(t *testing.T, step string) delivery.StepPlan {
	t.Helper()
	p, ok := delivery.PlanOf(step)
	if !ok {
		t.Fatalf("no plan of %s", step)
	}
	return p
}

// TestWouldMention is C-42.FR-4 and AC-4: for the step created, whom the entries for new_alert_group would mention
// in their order — a messenger group, a Team by its Team mention, the On-call of a Team, everyone, a person by their
// Account link — and each entry that would mention nobody with its reason: a person without an Account link, a Team
// without a Team mention, nobody on call, a deleted User, a target the Connection cannot mention, the Teams from the
// label of a source without Teams; an entry for another event is left out.
func TestWouldMention(t *testing.T) {
	devops := &mentions.TeamRef{ID: 1, PublicID: "TMAAAAAAAAAAA1", Name: "devops", Slug: "devops"}
	payments := &mentions.TeamRef{ID: 2, PublicID: "TMAAAAAAAAAAA2", Name: "payments", Slug: "payments"}
	all := []string{mentions.KindNewAlertGroup}
	olga := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetUser, UserID: "SRAAAAAAAAAAA1"}, all,
		resolution(nil, mentions.Resolved{Kind: mentions.TargetUser, Name: "olga", Linked: false}))
	olga.User = &mentions.UserRef{ID: 5, PublicID: "SRAAAAAAAAAAA1", Name: "Olga", Login: "olga"}
	ivan := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetUser, UserID: "SRAAAAAAAAAAA2"}, nil,
		resolution(nil, mentions.Resolved{Kind: mentions.TargetUser, Name: "ivan.mm", Linked: true}))
	ivan.User = &mentions.UserRef{ID: 6, PublicID: "SRAAAAAAAAAAA2", Name: "Ivan", Login: "ivan"}
	gone := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetUser, UserID: "SRAAAAAAAAAAA3"}, all)
	gone.User = &mentions.UserRef{ID: 7, Login: "petr", Deleted: true}
	team := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetTeam, TeamID: devops.PublicID}, all,
		resolution(devops, mentions.Resolved{Kind: mentions.TargetGroup, Name: "devops-team", Linked: true}))
	team.Team = devops
	silent := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetTeam, TeamID: payments.PublicID}, all,
		resolution(payments))
	silent.Team = payments
	onCall := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetOnCallOfTeam, TeamID: devops.PublicID}, all,
		resolution(devops, mentions.Resolved{Kind: mentions.TargetUser, Name: "ivan.mm", Linked: true}))
	onCall.Team = devops
	gap := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetOnCallOfTeam, TeamID: payments.PublicID}, all,
		resolution(payments))
	gap.Team = payments
	unavailable := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetEveryone, Everyone: "all"}, all)
	unavailable.Available, unavailable.UnavailableReason = false, mentions.ReasonMessengerHasNoToken
	label := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetTeamsFromLabel}, all)
	other := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetGroup, Group: "night"}, []string{mentions.KindNewAlerts})
	entries := []mentions.Entry{
		mentionEntry(mentions.EntryTarget{Kind: mentions.TargetGroup, Group: "sre"}, all),
		team, onCall, mentionEntry(mentions.EntryTarget{Kind: mentions.TargetEveryone, Everyone: "here"}, all), ivan,
		olga, silent, gap, gone, unavailable, label, other,
	}
	w := wouldMention(entries, plan(t, messages.StepCreated), nil, TestOwner{Name: "Anna"}, nil)
	want := []WouldMentionEntry{
		{Kind: WouldGroup, Name: "sre"},
		{Kind: WouldTeam, Name: "devops-team", Team: "devops"},
		{Kind: WouldOnCall, Name: "ivan.mm", Team: "devops"},
		{Kind: WouldEveryone, Name: "here"},
		{Kind: WouldUser, Name: "ivan.mm"},
		{Kind: WouldUser, Name: "olga", Reason: ReasonNoAccountLink},
		{Kind: WouldTeam, Name: "payments", Team: "payments", Reason: ReasonNoTeamMention},
		{Kind: WouldOnCall, Name: "payments", Team: "payments", Reason: ReasonNoOnCall},
		{Kind: WouldUser, Name: "petr", Reason: ReasonDeleted},
		{Kind: WouldEveryone, Name: "all", Reason: ReasonMentionUnavailable},
		{Kind: WouldTeam, Name: mentions.TargetTeamsFromLabel, Reason: ReasonNoTeams},
	}
	if !slices.Equal(w.Entries, want) {
		t.Errorf("entries\n%+v\nwant\n%+v", w.Entries, want)
	}
	if got := w.Names(); !slices.Equal(got, []string{"sre", "devops-team", "ivan.mm", "here"}) {
		t.Errorf("names %v", got)
	}
	// new_alerts: only the entries for it and those for every event.
	w = wouldMention(entries, plan(t, messages.StepNewAlert), nil, TestOwner{Name: "Anna"}, nil)
	if got := w.Names(); !slices.Equal(got, []string{"ivan.mm", "night"}) {
		t.Errorf("new alerts %v", got)
	}
	// A Quiet step mentions nobody and lists nothing.
	if w := wouldMention(entries, plan(t, messages.StepAcknowledge), nil, TestOwner{Name: "Anna"}, nil); w != nil ||
		w.Names() != nil {
		t.Errorf("quiet %+v", w)
	}
	// No entries: a Loud step lists none.
	if w := wouldMention(nil, plan(t, messages.StepCreated), nil, TestOwner{}, nil); w == nil || len(w.Entries) != 0 {
		t.Errorf("no entries %+v", w)
	}
}

// TestWouldMentionFromLabel: the Teams and the On-call from the label are those of the source's Teams, each with its
// Team, and a deleted Team mentions nobody.
func TestWouldMentionFromLabel(t *testing.T) {
	devops := &mentions.TeamRef{ID: 1, Name: "devops"}
	web := &mentions.TeamRef{ID: 3, Name: "web"}
	label := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetOnCallOfTeamsFromLabel}, nil,
		resolution(devops, mentions.Resolved{Kind: mentions.TargetUser, Name: "ivan", Linked: true}),
		resolution(web))
	deleted := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetTeam}, nil)
	deleted.Team = &mentions.TeamRef{Name: "old", Deleted: true}
	w := wouldMention([]mentions.Entry{label, deleted}, plan(t, messages.StepCreated), []string{"devops", "web"},
		TestOwner{}, nil)
	want := []WouldMentionEntry{{Kind: WouldOnCall, Name: "ivan", Team: "devops"},
		{Kind: WouldOnCall, Name: "web", Team: "web", Reason: ReasonNoOnCall},
		{Kind: WouldTeam, Name: "old", Reason: ReasonDeleted}}
	if !slices.Equal(w.Entries, want) {
		t.Errorf("entries %+v", w.Entries)
	}
}

// TestWouldMentionOwners is C-42.FR-4 with C-28.FR-4: the Reminder would mention the Owner and the Takeover the
// previous Owner whatever the entries — by the username of their Account link, by name with the reason when they have
// none, and an example person with that reason.
func TestWouldMentionOwners(t *testing.T) {
	entries := []mentions.Entry{mentionEntry(mentions.EntryTarget{Kind: mentions.TargetGroup, Group: "sre"}, nil)}
	cases := []struct {
		step  string
		owner TestOwner
		want  WouldMentionEntry
	}{
		{messages.StepReminder, TestOwner{Name: "Anna", Username: "anna.mm", Linked: true},
			WouldMentionEntry{Kind: WouldOwner, Name: "anna.mm"}},
		{messages.StepTakeover, TestOwner{Name: "Anna", Username: "anna.mm", Linked: true},
			WouldMentionEntry{Kind: WouldPreviousOwner, Name: "anna.mm"}},
		{messages.StepReminder, TestOwner{Name: "Anna"},
			WouldMentionEntry{Kind: WouldOwner, Name: "Anna", Reason: ReasonNoAccountLink}},
		{messages.StepTakeover, TestOwner{Name: "Example person", Example: true},
			WouldMentionEntry{Kind: WouldPreviousOwner, Name: "Example person", Reason: ReasonExamplePerson}},
	}
	for _, c := range cases {
		w := wouldMention(entries, plan(t, c.step), nil, c.owner, nil)
		if len(w.Entries) != 1 || w.Entries[0] != c.want {
			t.Errorf("%s %+v: %+v", c.step, c.owner, w.Entries)
		}
	}
}

// TestTargetNames: what an entry names when it would mention nobody.
func TestTargetNames(t *testing.T) {
	cases := map[string]mentions.EntryTarget{
		"channel":                     {Kind: mentions.TargetEveryone, Everyone: "channel"},
		"oncall":                      {Kind: mentions.TargetGroup, Group: "oncall"},
		"SRAAAAAAAAAAA9":              {Kind: mentions.TargetUser, UserID: "SRAAAAAAAAAAA9"},
		"TMAAAAAAAAAAA9":              {Kind: mentions.TargetTeam, TeamID: "TMAAAAAAAAAAA9"},
		mentions.TargetTeamsFromLabel: {Kind: mentions.TargetTeamsFromLabel},
	}
	for want, target := range cases {
		e := mentions.Entry{EntryInput: mentions.EntryInput{Target: target}}
		if got := targetName(e); got != want {
			t.Errorf("%+v: %q, want %q", e.Target, got, want)
		}
	}
	e := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetOnCallOfTeam}, nil)
	if got := entryMentions(e, nil, nil); len(got) != 1 || got[0].Reason != ReasonDeleted {
		t.Errorf("on-call of no team %+v", got)
	}
	if got := entryMentions(mentions.Entry{Available: true, EntryInput: mentions.EntryInput{
		Target: mentions.EntryTarget{Kind: "unknown"}}}, nil, nil); got != nil {
		t.Errorf("unknown kind %+v", got)
	}
	u := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetUser}, nil)
	u.User = &mentions.UserRef{Name: "Vera"}
	if got := entryMentions(u, nil, nil); len(got) != 1 || got[0].Name != "Vera" ||
		got[0].Reason != ReasonNoAccountLink {
		t.Errorf("unresolved user %+v", got)
	}
}

// TestWouldMentionTelegramAndSlack is C-42.FR-4 and AC-4 for Telegram and Slack: a person without an Account link in
// the messenger's identity space is no_account_link, as in Mattermost; a user group of a Slack Connection whose check
// found no usergroups:read, and a group in Telegram, are targets the Connection cannot mention, mention_unavailable;
// and in a Telegram Destination a person whom its last check saw outside the discussion group — by an entry, as an
// On-call or as the Owner — is not_in_discussion_group for a step whose Mentions stand in its Thread reply, which
// reaches only the group's members (F-014), but not for the step created, whose Mentions stand in the channel post,
// nor in Slack.
func TestWouldMentionTelegramAndSlack(t *testing.T) {
	devops := &mentions.TeamRef{ID: 1, Name: "devops", Slug: "devops"}
	olga := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetUser, UserID: "SRAAAAAAAAAAA1"}, nil,
		resolution(nil, mentions.Resolved{Kind: mentions.TargetUser, Name: "olga", UserID: 5}))
	olga.User = &mentions.UserRef{ID: 5, Name: "Olga", Login: "olga"}
	petr := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetUser, UserID: "SRAAAAAAAAAAA2"}, nil,
		resolution(nil, mentions.Resolved{Kind: mentions.TargetUser, Name: "petr_tg", Linked: true, UserID: 8}))
	petr.User = &mentions.UserRef{ID: 8, Name: "Petr", Login: "petr"}
	onCall := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetOnCallOfTeam, TeamID: "TMAAAAAAAAAAA1"}, nil,
		resolution(devops, mentions.Resolved{Kind: mentions.TargetUser, Name: "petr_tg", Linked: true, UserID: 8},
			mentions.Resolved{Kind: mentions.TargetUser, Name: "ivan_tg", Linked: true, UserID: 9}))
	onCall.Team = devops
	group := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetGroup, Group: "payments-team",
		GroupID: "S0FAKEPAYTEAM"}, nil)
	group.Available, group.UnavailableReason = false, mentions.ReasonUsergroupsReadMissing
	entries := []mentions.Entry{olga, petr, onCall, group}
	absent := []int64{8}
	show := func(w *WouldMention) []string {
		var out []string
		for _, e := range w.Entries {
			out = append(out, e.Kind+":"+e.Name+":"+e.Reason)
		}
		return out
	}
	created := plan(t, messages.StepCreated)
	newAlert := plan(t, messages.StepNewAlert)
	if inDiscussionGroup(TypeTelegram, created) || !inDiscussionGroup(TypeTelegram, newAlert) ||
		!inDiscussionGroup(TypeTelegram, plan(t, messages.StepReminder)) ||
		!inDiscussionGroup(TypeTelegram, plan(t, messages.StepTakeover)) ||
		inDiscussionGroup(TypeTelegram, plan(t, messages.StepAcknowledge)) ||
		inDiscussionGroup(TypeTelegram, newAlert.On(nil)) || inDiscussionGroup(TypeSlack, newAlert) ||
		inDiscussionGroup(TypeMattermost, newAlert) {
		t.Error("the steps whose Mentions stand in the discussion group")
	}
	want := []string{"user:olga:no_account_link", "user:petr_tg:not_in_discussion_group", "on_call:petr_tg:" +
		"not_in_discussion_group", "on_call:ivan_tg:", "group:payments-team:mention_unavailable"}
	if got := show(wouldMention(entries, newAlert, nil, TestOwner{}, absent)); !slices.Equal(got, want) {
		t.Errorf("new alert in telegram %q", got)
	}
	want = []string{"user:olga:no_account_link", "user:petr_tg:", "on_call:petr_tg:", "on_call:ivan_tg:",
		"group:payments-team:mention_unavailable"}
	if got := show(wouldMention(entries, created, nil, TestOwner{}, nil)); !slices.Equal(got, want) {
		t.Errorf("created %q", got)
	}
	owner := TestOwner{Name: "Petr", Username: "petr_tg", Linked: true, UserID: 8}
	if got := show(wouldMention(nil, plan(t, messages.StepReminder), nil, owner, absent)); !slices.Equal(got,
		[]string{"owner:petr_tg:not_in_discussion_group"}) {
		t.Errorf("reminder %q", got)
	}
	if got := show(wouldMention(nil, plan(t, messages.StepTakeover), nil, owner, []int64{9})); !slices.Equal(got,
		[]string{"previous_owner:petr_tg:"}) {
		t.Errorf("takeover %q", got)
	}
	if w := wouldMention(entries, newAlert, nil, TestOwner{}, absent); !slices.Equal(w.Names(),
		[]string{"ivan_tg"}) {
		t.Errorf("names %v", w.Names())
	}
}

// TestWouldMentionBridgeAndWebhook is C-42.FR-4 and AC-4 for a Bridge and an outgoing webhook: through a bridge, a
// person without an Account link in the Identity space of its Connection would mention nobody (no_account_link), and so
// would a group or a mention of everyone that its info does not declare (mention_unavailable, their entries showing
// bridge_no_group_mentions and bridge_not_declared); an outgoing webhook takes every person as data, by their login,
// the Owner of a Reminder too. Neither has a discussion group.
func TestWouldMentionBridgeAndWebhook(t *testing.T) {
	olga := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetUser, UserID: "SRAAAAAAAAAAA1"}, nil,
		resolution(nil, mentions.Resolved{Kind: mentions.TargetUser, Name: "olga", UserID: 5}))
	olga.User = &mentions.UserRef{ID: 5, Name: "Olga", Login: "olga"}
	alice := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetUser, UserID: "SRAAAAAAAAAAA2"}, nil,
		resolution(nil, mentions.Resolved{Kind: mentions.TargetUser, Name: "u-alice", Linked: true, UserID: 6}))
	alice.User = &mentions.UserRef{ID: 6, Name: "Alice", Login: "alice"}
	group := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetGroup, Group: "ops"}, nil)
	group.Available, group.UnavailableReason = false, mentions.ReasonBridgeNoGroupMentions
	here := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetEveryone, Everyone: "here"}, nil)
	here.Available, here.UnavailableReason = false, mentions.ReasonBridgeNotDeclared
	show := func(w *WouldMention) []string {
		var out []string
		for _, e := range w.Entries {
			out = append(out, e.Kind+":"+e.Name+":"+e.Reason)
		}
		return out
	}
	newAlert := plan(t, messages.StepNewAlert)
	if inDiscussionGroup(TypeBridge, newAlert) || inDiscussionGroup(TypeWebhook, newAlert) {
		t.Error("a discussion group of a bridge or a webhook")
	}
	bridge := wouldMention([]mentions.Entry{olga, alice, group, here}, plan(t, messages.StepCreated), nil, TestOwner{},
		[]int64{6})
	if got := show(bridge); !slices.Equal(got, []string{"user:olga:no_account_link", "user:u-alice:",
		"group:ops:mention_unavailable", "everyone:here:mention_unavailable"}) {
		t.Errorf("bridge %q", got)
	}
	if !slices.Equal(bridge.Names(), []string{"u-alice"}) {
		t.Errorf("bridge names %v", bridge.Names())
	}
	// An outgoing webhook resolves every person as linked, by their login (mentions.describe), and the Owner the same
	// (GetTestRunUser).
	olga.ResolvesTo = []mentions.Resolution{resolution(nil, mentions.Resolved{Kind: mentions.TargetUser, Name: "olga",
		Linked: true, UserID: 5})}
	ops := mentionEntry(mentions.EntryTarget{Kind: mentions.TargetGroup, Group: "ops"}, nil)
	hook := wouldMention([]mentions.Entry{olga, ops}, newAlert, nil, TestOwner{}, nil)
	if got := show(hook); !slices.Equal(got, []string{"user:olga:", "group:ops:"}) {
		t.Errorf("webhook %q", got)
	}
	owner := TestOwner{Name: "Anna", Username: "anna", Linked: true, UserID: 1}
	if got := show(wouldMention(nil, plan(t, messages.StepReminder), nil, owner, nil)); !slices.Equal(got,
		[]string{"owner:anna:"}) {
		t.Errorf("webhook reminder %q", got)
	}
}
