// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/destinations/dbgen"
	"github.com/muster-io/muster/internal/managedby"
	"github.com/muster-io/muster/internal/mentions"
)

// markOnlyKind is a type of Destination with a Destination check for TestMarkOnlySave: the row of a Broken
// Destination of it whose check fails, the input that saves it as stored, with the name given, the count of its
// checks, and a change of the input to another channel whose check fails too.
type markOnlyKind struct {
	typ     string
	row     func(store *fakeStore) *dbgen.GetDestinationRow
	input   func(name string) Input
	checks  func(s *Service) int
	channel func(in *Input)
}

func markOnlyKinds() []markOnlyKind {
	since := pgtype.Timestamptz{Time: t0.Add(-time.Hour), Valid: true}
	return []markOnlyKind{
		{TypeMattermost, func(store *fakeStore) *dbgen.GetDestinationRow {
			r := &store.rows[0]
			r.MattermostChannelID = txt("ch-nobot")
			r.Health, r.BrokenSince, r.BrokenReason = healthBroken, since, txt("not a member")
			return r
		}, func(name string) Input {
			return Input{Type: TypeMattermost, Name: name, Limiter: Limiter{Limit: 30, PerSeconds: 60},
				Mattermost: &MattermostInput{Connection: "cnaaaaaaaaaaa1", TeamID: "team", ChannelID: "ch-nobot"}}
		}, func(s *Service) int { return len(s.writer.Mattermost.(*fakeChecker).calls) },
			func(in *Input) { in.Mattermost.ChannelID = "revoked" }},
		{TypeTelegram, func(store *fakeStore) *dbgen.GetDestinationRow {
			r := &store.rows[1]
			r.TelegramChannelID = txt("@revoked")
			return r
		}, func(name string) Input {
			return Input{Type: TypeTelegram, Name: name, Limiter: Limiter{Limit: 10, PerSeconds: 60},
				Telegram: &TelegramInput{Connection: "cnaaaaaaaaaaa2", ChannelID: "@revoked"}}
		}, func(s *Service) int { return len(s.writer.Telegram.(*fakeTelegram).calls) },
			func(in *Input) { in.Telegram.ChannelID = "@no_comments" }},
		{TypeBridge, func(store *fakeStore) *dbgen.GetDestinationRow {
			store.rows = append(store.rows, bridgeRow())
			r := &store.rows[len(store.rows)-1]
			r.BridgeChannelID = txt("revoked")
			return r
		}, func(name string) Input {
			return Input{Type: TypeBridge, Name: name, Limiter: Limiter{Limit: 30, PerSeconds: 60},
				Bridge: &BridgeInput{Connection: "cnaaaaaaaaaaa3", ChannelID: "revoked"}}
		}, func(s *Service) int { return len(s.writer.Bridge.(*fakeBridge).calls) },
			func(in *Input) { in.Bridge.ChannelID = "ch-nobot" }},
		{TypeSlack, func(store *fakeStore) *dbgen.GetDestinationRow {
			store.rows = append(store.rows, slackRow())
			r := &store.rows[len(store.rows)-1]
			r.SlackChannelID = txt("CREVOKED")
			return r
		}, func(name string) Input {
			return Input{Type: TypeSlack, Name: name, Limiter: Limiter{Limit: 30, PerSeconds: 60},
				Slack: &SlackInput{Connection: "cnaaaaaaaaaaa8", ChannelID: "CREVOKED"}}
		}, func(s *Service) int { return len(s.writer.Slack.(*fakeSlack).calls) },
			func(in *Input) { in.Slack.ChannelID = "C0FAKEARCH" }},
	}
}

// configWrites counts the writes of the configured fields of a Mattermost, Telegram, Bridge or Slack Destination.
func configWrites(w *saveWriter) int {
	return len(w.updated) + len(w.tgSets) + len(w.brSets) + len(w.slSets)
}

// TestMarkOnlySave is C-33.FR-11 on the Destinations that have a Destination check: a save of a Mattermost, Telegram,
// Bridge or Slack Destination that changes its mark managed_by and nothing else runs no Destination check, so it is
// saved while the check fails; it writes the mark alone, moves the version, records /managed_by alone and requests no
// re-render and no write of the Mention entries, the owning Team or what a check found; a Broken Destination stays
// Broken, since nothing was checked. The same save with any other field that its diff compares changed — the name,
// the channel, the team of a Mattermost one, an own button set, the owning Team or the Mention entries — runs the check
// and is refused while it fails, and a save of the mark alone over a stale version is refused.
func TestMarkOnlySave(t *testing.T) {
	for _, k := range markOnlyKinds() {
		t.Run(k.typ, func(t *testing.T) {
			s, store, w, _, healed := newSaver(t)
			ctx := t.Context()
			row := k.row(store)
			w.versions[row.PublicID] = row.Version
			mentionWrites := len(s.writer.Mentions.(*fakeMentions).writes)
			checks, writes, entries, reRenders := k.checks(s), configWrites(w), len(w.audit), len(w.updates)
			seen, hints := len(w.tgSeen), len(w.hints)

			in := k.input(row.Name)
			in.ManagedBy = managedby.Set("terraform")
			d, err := s.Update(ctx, saver, row.PublicID, new(row.Version), in)
			if err != nil {
				t.Fatalf("a save of the mark alone while the check fails = %v", err)
			}
			if d.ManagedBy == nil || *d.ManagedBy != "terraform" || d.Version != row.Version+1 {
				t.Errorf("the saved Destination: mark %v, version %d, want terraform and %d", d.ManagedBy, d.Version,
					row.Version+1)
			}
			if got := k.checks(s); got != checks {
				t.Errorf("a save of the mark alone ran the Destination check %d times", got-checks)
			}
			if got := configWrites(w); got != writes {
				t.Errorf("a save of the mark alone wrote the configured fields %d times", got-writes)
			}
			assertMarkWritten(t, w, row.ID, "terraform")
			if len(w.audit) != entries+1 {
				t.Fatalf("%d Audit log entries, want 1", len(w.audit)-entries)
			}
			var diff []audit.Change
			if err := json.Unmarshal(w.audit[len(w.audit)-1].Diff, &diff); err != nil {
				t.Fatal(err)
			}
			if len(diff) != 1 || diff[0].Pointer != managedby.Pointer || diff[0].Before != nil ||
				diff[0].After != "terraform" || w.audit[len(w.audit)-1].Action != ActionUpdated {
				t.Errorf("the Audit log of the mark alone: %s %s", w.audit[len(w.audit)-1].Action,
					w.audit[len(w.audit)-1].Diff)
			}
			if len(w.updates) != reRenders || len(w.owners) != 0 || len(w.tgSeen) != seen ||
				len(s.writer.Mentions.(*fakeMentions).writes) != mentionWrites {
				t.Errorf("a save of the mark alone requested %d re-renders, wrote %d owners, %d records of the "+
					"discussion group and %d Mention entries", len(w.updates)-reRenders, len(w.owners),
					len(w.tgSeen)-seen, len(s.writer.Mentions.(*fakeMentions).writes)-mentionWrites)
			}
			if len(*healed) != 0 || d.Health.State != healthBroken {
				t.Errorf("a save of the mark alone ended the Broken state: healed %v, health %s", *healed,
					d.Health.State)
			}
			if len(w.hints) != hints+1 || w.hints[len(w.hints)-1].ID != row.PublicID {
				t.Errorf("the hints of the mark alone: %+v", w.hints[hints:])
			}

			// The mark together with any field that the diff compares runs the check, which fails, and writes nothing:
			// neither the mark alone nor anything else.
			others := []struct {
				name string
				edit func(in *Input)
			}{
				{"name", func(in *Input) { in.Name += "-2" }},
				{"channel_id", k.channel},
				{"own button set", func(in *Input) {
					in.Buttons = &ButtonSetInput{Own: true, Items: []buttons.ItemInput{{Button: buttons.ItemAcknowledge}}}
				}},
				{"owning_team_id", func(in *Input) { in.OwningTeamID = new("TM0000000000PA") }},
				{"mention_entries", func(in *Input) {
					in.MentionEntries = &[]mentions.EntryInput{entry(everyoneChannel, mentions.KindNewAlertGroup)}
				}},
			}
			if k.typ == TypeMattermost {
				others = append(others, struct {
					name string
					edit func(in *Input)
				}{"team_id", func(in *Input) { in.Mattermost.TeamID = "team-2" }})
			}
			for _, o := range others {
				t.Run("mark and "+o.name, func(t *testing.T) {
					before, entries, marks := k.checks(s), len(w.audit), len(w.marks)
					in := k.input(row.Name)
					o.edit(&in)
					in.ManagedBy = managedby.Set("opentofu")
					if _, err := s.Update(ctx, saver, row.PublicID, nil, in); !errors.As(err, new(*CheckFailedError)) {
						t.Errorf("the mark and %s while the check fails = %v, want a *CheckFailedError", o.name, err)
					}
					if got := k.checks(s); got != before+1 {
						t.Errorf("the mark and %s ran the Destination check %d times, want once", o.name, got-before)
					}
					if len(w.marks) != marks || len(w.audit) != entries || configWrites(w) != writes {
						t.Errorf("the mark and %s, refused by its check, wrote %d marks and %d entries", o.name,
							len(w.marks)-marks, len(w.audit)-entries)
					}
				})
			}
			checks, entries = k.checks(s), len(w.audit)

			// A save of the mark alone over a version that changed since it was read is refused.
			w.versions[row.PublicID] = row.Version + 1
			in = k.input(row.Name)
			in.ManagedBy = managedby.Set("opentofu")
			if _, err := s.Update(ctx, saver, row.PublicID, nil, in); !errors.Is(err, ErrVersionMismatch) {
				t.Errorf("the mark alone over a changed version = %v, want ErrVersionMismatch", err)
			}
			if _, err := s.Update(ctx, saver, row.PublicID, new(row.Version-1), in); !errors.Is(err,
				ErrVersionMismatch) {
				t.Errorf("the mark alone with a stale If-Match = %v, want ErrVersionMismatch", err)
			}
			if len(w.audit) != entries || k.checks(s) != checks {
				t.Error("a refused save of the mark alone wrote or checked")
			}
		})
	}
}

// assertMarkWritten checks that w wrote the mark alone once, of the Destination id, at the business time of the save.
func assertMarkWritten(t *testing.T, w *saveWriter, id int64, mark string) {
	t.Helper()
	if len(w.marks) != 1 || w.marks[0].ID != id || w.marks[0].OrgID != 1 || w.marks[0].ManagedBy.String != mark ||
		!w.marks[0].Now.Equal(t0) {
		t.Errorf("the writes of the mark alone: %+v, want one of %s on %d", w.marks, mark, id)
	}
}

// TestMarkOnlySaveFailures: a save of the mark alone of a Destination that is gone since it was read is ErrNotFound,
// and one whose lock, write or Audit log entry fails is that error; none of them runs the Destination check.
func TestMarkOnlySaveFailures(t *testing.T) {
	k := markOnlyKinds()[0]
	for _, tc := range []struct {
		name string
		set  func(w *saveWriter, id string)
		want func(err error) bool
	}{
		{"gone", func(w *saveWriter, id string) { delete(w.versions, id) },
			func(err error) bool { return errors.Is(err, ErrNotFound) }},
		{"lock", func(w *saveWriter, _ string) { w.fail["LockDestination"] = errBoom },
			func(err error) bool { return errors.Is(err, errBoom) }},
		{"write", func(w *saveWriter, _ string) { w.fail["SetDestinationMark"] = errBoom },
			func(err error) bool { return errors.Is(err, errBoom) }},
		{"audit", func(w *saveWriter, _ string) { w.auditErr = errBoom },
			func(err error) bool { return errors.Is(err, errBoom) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, store, w, _, _ := newSaver(t)
			row := k.row(store)
			w.versions[row.PublicID] = row.Version
			tc.set(w, row.PublicID)
			in := k.input(row.Name)
			in.ManagedBy = managedby.Set("terraform")
			if _, err := s.Update(t.Context(), saver, row.PublicID, nil, in); !tc.want(err) {
				t.Errorf("%s: %v", tc.name, err)
			}
			if k.checks(s) != 0 {
				t.Errorf("%s: the Destination check ran", tc.name)
			}
		})
	}
}

func TestDestinationTestMarkOnly(t *testing.T) {
	for _, k := range markOnlyKinds() {
		t.Run(k.typ, func(t *testing.T) {
			s, store, w, _, healed := newSaver(t)
			ctx := t.Context()
			row := k.row(store)
			row.ManagedBy = txt("terraform")
			w.versions[row.PublicID] = row.Version
			in := k.input(row.Name)
			in.IsTest = new(true)
			save := func() []audit.Change {
				t.Helper()
				n := len(w.audit)
				d, err := s.Update(ctx, saver, row.PublicID, new(row.Version), in)
				if err != nil || d.Version != row.Version+1 || d.Health.State != healthBroken ||
					d.Health.Since == nil || !d.Health.Since.Equal(row.BrokenSince.Time) || deref(d.Health.Reason) != row.BrokenReason.String {
					t.Fatalf("mark on a Broken Destination: version %d, health %+v, %v", d.Version, d.Health, err)
				}
				if len(w.marks) != n+1 || len(w.audit) != n+1 || w.audit[n].Action != ActionUpdated ||
					len(w.hints) != n+1 || w.hints[n].ID != row.PublicID {
					t.Fatalf("writes %d, audit %d, hints %d after %d saves", len(w.marks), len(w.audit), len(w.hints), n+1)
				}
				got := w.marks[n]
				if got.IsTest != nullBool(in.IsTest) || got.ManagedBy.String != deref(d.ManagedBy) ||
					in.IsTest != nil && d.IsTest != *in.IsTest || in.IsTest == nil && d.IsTest != row.IsTest {
					t.Fatalf("saved marks %+v, returned %t, %q", got, d.IsTest, deref(d.ManagedBy))
				}
				row.IsTest, row.ManagedBy, row.Version = d.IsTest, got.ManagedBy, d.Version
				w.versions[row.PublicID] = row.Version
				var diff []audit.Change
				if err := json.Unmarshal(w.audit[n].Diff, &diff); err != nil {
					t.Fatal(err)
				}
				return diff
			}
			diff := save()
			if len(diff) != 1 || diff[0].Pointer != "/is_test" || diff[0].Before != false || diff[0].After != true ||
				row.ManagedBy.String != "terraform" || !row.IsTest {
				t.Fatalf("mark: %+v", diff)
			}
			in.IsTest, in.ManagedBy = nil, managedby.Set("opentofu")
			if diff = save(); !managedby.Only(diff) || !row.IsTest {
				t.Fatalf("older client changed the test mark: %+v", diff)
			}
			in.IsTest, in.ManagedBy = new(false), managedby.Clear
			diff = save()
			if len(diff) != 2 || diff[0].Pointer != managedby.Pointer || diff[0].After != nil ||
				diff[1].Pointer != "/is_test" || diff[1].Before != true || diff[1].After != false ||
				row.ManagedBy.Valid || row.IsTest {
				t.Fatalf("clear both marks: %+v", diff)
			}
			in.IsTest = new(true)
			if _, err := s.Update(ctx, saver, row.PublicID, new(row.Version-1), in); !errors.Is(err, ErrVersionMismatch) {
				t.Fatalf("stale If-Match: %v", err)
			}
			w.versions[row.PublicID]++
			if _, err := s.Update(ctx, saver, row.PublicID, new(row.Version), in); !errors.Is(err, ErrVersionMismatch) {
				t.Fatalf("version changed before lock: %v", err)
			}
			if k.checks(s) != 0 || len(*healed) != 0 || configWrites(w) != 0 || len(w.updates) != 0 ||
				len(w.tgSeen) != 0 || len(s.writer.Mentions.(*fakeMentions).writes) != 0 {
				t.Fatal("a mark changed delivery, health or checked the channel")
			}
			k.channel(&in)
			if _, err := s.Update(ctx, saver, row.PublicID, new(row.Version), in); !errors.As(err, new(*CheckFailedError)) {
				t.Fatalf("a changed channel bypassed the check: %v", err)
			}
			if len(w.marks) != 3 || len(w.audit) != 3 || k.checks(s) != 1 {
				t.Fatal("a failed save changed the marks or skipped the channel check")
			}
		})
	}
}

func TestDestinationTestMarkWrites(t *testing.T) {
	for _, k := range markOnlyKinds() {
		t.Run(k.typ, func(t *testing.T) {
			s, store, w, _, _ := newSaver(t)
			ctx := t.Context()
			row := k.row(store)
			row.Health, row.BrokenReason, row.BrokenSince = "healthy", pgtype.Text{}, pgtype.Timestamptz{}
			w.versions[row.PublicID] = row.Version
			var in Input
			var inserted func() bool
			var updated func() pgtype.Bool
			switch k.typ {
			case TypeMattermost:
				in = mattermostInput("new", "ch-alerts")
				inserted = func() bool { return w.inserted[len(w.inserted)-1].IsTest }
				updated = func() pgtype.Bool { return w.updated[len(w.updated)-1].IsTest }
			case TypeTelegram:
				in = telegramInput("new", "@muster_alerts")
				inserted = func() bool { return w.tgIns[len(w.tgIns)-1].IsTest }
				updated = func() pgtype.Bool { return w.tgSets[len(w.tgSets)-1].IsTest }
			case TypeBridge:
				in = bridgeInput("new", "ch-alerts")
				inserted = func() bool { return w.brIns[len(w.brIns)-1].IsTest }
				updated = func() pgtype.Bool { return w.brSets[len(w.brSets)-1].IsTest }
			case TypeSlack:
				in = slackInput("new", "C0FAKEALERTS")
				inserted = func() bool { return w.slIns[len(w.slIns)-1].IsTest }
				updated = func() pgtype.Bool { return w.slSets[len(w.slSets)-1].IsTest }
			}
			for _, mark := range []*bool{nil, new(true)} {
				in.IsTest = mark
				d, err := s.Create(ctx, saver, in)
				if err != nil || d.IsTest != (mark != nil) || inserted() != d.IsTest {
					t.Fatalf("create with mark %v: got %t, %v", mark, d.IsTest, err)
				}
			}
			for _, mark := range []*bool{new(true), nil, new(false)} {
				in.IsTest = mark
				in.Name += "-edited"
				d, err := s.Update(ctx, saver, row.PublicID, new(row.Version), in)
				if err != nil || d.IsTest != (mark == nil || *mark) || updated() != nullBool(mark) {
					t.Fatalf("update with mark %v: got %t, %v", mark, d.IsTest, err)
				}
				row.IsTest, row.Version = d.IsTest, d.Version
				w.versions[row.PublicID] = d.Version
			}
		})
	}
}

func TestDestinationTestMarkFilter(t *testing.T) {
	s, store, _, _, _ := newSaver(t)
	ctx := t.Context()
	for _, mark := range []*bool{nil, new(true), new(false)} {
		store.rows[0].IsTest = mark != nil && *mark
		page, err := s.List(ctx, ListFilter{Type: new(TypeMattermost), IsTest: mark, Limit: 10})
		if err != nil || len(page.Destinations) != 1 || page.Destinations[0].IsTest != store.rows[0].IsTest {
			t.Fatalf("read mark from list: %+v, %v", page, err)
		}
		// The fake records the parameters. PostgreSQL applies the filter.
		q := store.lists[len(store.lists)-1]
		if q.IsTest.Valid != (mark != nil) || mark != nil && q.IsTest.Bool != *mark || q.Type.String != TypeMattermost {
			t.Fatalf("filter: %+v", q)
		}
	}
}

func TestDestinationTestMarkWebhook(t *testing.T) {
	s, store, w, _, _ := newSaver(t)
	ctx := t.Context()
	in := webhookInput("hook", "https://example.org")
	in.IsTest = new(false)
	if _, err := s.Create(ctx, saver, in); !errors.Is(err, ErrWebhookTestMark) {
		t.Fatalf("create webhook with is_test=false: %v", err)
	}
	in.IsTest = new(true)
	if _, err := s.Update(ctx, saver, store.rows[2].PublicID, nil, in); !errors.Is(err, ErrWebhookTestMark) {
		t.Fatalf("update webhook with is_test=true: %v", err)
	}
	if len(w.hooks)+len(w.hookSets)+len(w.marks)+len(w.audit) != 0 {
		t.Fatal("webhook test mark wrote configuration")
	}
}
