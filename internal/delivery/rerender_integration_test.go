// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/routing"
)

// TestIntegrationRouteMessageLayoutRerender is C-38.FR-14, C-38.AC-1 and C-38.AC-5 on PostgreSQL, with the renderer
// and delivery of the runtime: two open Alert Groups and a resolved one of the Route db are published in two
// Mattermost Destinations. A route_message_settings row of the Route while it has no layout of its own — the release
// that brings the editor — edits no Root message. Three saves of a layout before the re-render runs leave one row, whose
// run edits each of the four open Root messages once, Quietly, with no Mention and no new message, to the last layout
// saved; the resolved Alert Group's are not edited. A save that changes the layout but no Root message in Mattermost —
// the Fields block moved, the empty text block moved, one more value of the Alert list, which lists two Alerts — writes
// its row and edits nothing; a reset to Muster's default edits them back.
func TestIntegrationRouteMessageLayoutRerender(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		ctx := t.Context()
		l.fresh(t, 1000, 1)
		l.attach(t, l.dests...)
		w := l.worker("ml")
		updates := l.updates()
		l.fire(t, "ml", "MlA/a", "MlA/b", "MlB/a", "MlC/a")
		l.resolve(t, l.group(t, "MlC"))
		l.round(t, w)
		if n := l.count(t, `SELECT count(*) FROM deliveries WHERE state = 'delivered'`); n != 6 {
			t.Fatalf("%d of 6 delivered\n%s", n, l.log)
		}
		var routeID string
		if err := l.d.Pool.QueryRow(ctx, `SELECT public_id FROM routes WHERE id = $1`, l.routeID).Scan(
			&routeID); err != nil {
			t.Fatal(err)
		}
		rows := func(t *testing.T) int64 {
			t.Helper()
			return l.count(t, `SELECT count(*) FROM open_group_updates WHERE org_id = $1 AND kind = $2`, l.orgID,
				groups.KindRouteMessageSettings)
		}
		run := func(t *testing.T) []deliverytest.Call {
			t.Helper()
			l.rec.Reset()
			if _, err := updates.Round(ctx); err != nil {
				t.Fatal(err)
			}
			l.round(t, w)
			if n := l.count(t, `SELECT count(*) FROM open_group_updates`); n != 0 {
				t.Fatalf("%d rows left\n%s", n, l.log)
			}
			return l.rec.Calls()
		}
		by := routing.Requester{Actor: audit.System, Transport: audit.TransportAPI}
		save := func(t *testing.T, own bool, layout routing.MessageLayout) {
			t.Helper()
			r, err := l.routes.Get(ctx, routeID)
			if err != nil {
				t.Fatal(err)
			}
			l.business.Advance(time.Second)
			if _, err := l.routes.Update(ctx, by, routeID, nil, routing.Input{Name: r.Name, Matchers: r.Matchers,
				GroupKey: r.GroupKey, Policy: r.Policy, OwnMessageLayout: &own, MessageLayout: &layout}); err != nil {
				t.Fatal(err)
			}
		}
		edited := func(t *testing.T, what string, calls []deliverytest.Call, shows func(m messages.Message) bool) {
			t.Helper()
			if len(calls) != 4 {
				t.Fatalf("%s: %d calls %s, want 4 edits", what, len(calls), methods(calls))
			}
			seen := map[string]int{}
			for _, c := range calls {
				seen[head(c.Message)]++
				if c.Method != deliverytest.MethodUpdate || c.Loudness != groups.Quiet || len(c.Mentions) != 0 ||
					len(c.Targets) != 0 || !shows(c.Message) || strings.Contains(head(c.Message), "MlC") {
					t.Errorf("%s: %s %s, %s, mentions %v %v\n%s", what, c.Method, head(c.Message), c.Loudness,
						c.Mentions, c.Targets, c.Message.Text())
				}
			}
			for h, n := range seen {
				if n != 2 {
					t.Errorf("%s: %s edited %d times", what, h, n)
				}
			}
		}

		// The release that brings the editor: a row while the Route follows Muster's default edits nothing.
		l.exec(t, `INSERT INTO open_group_updates (org_id, kind, route_id, requested_at) VALUES ($1, $2, $3, $4)`,
			l.orgID, groups.KindRouteMessageSettings, l.routeID, l.business.Now())
		if calls := run(t); len(calls) != 0 {
			t.Fatalf("the default edited %s", methods(calls))
		}

		// Three saves before the re-render runs: one row, one edit per Root message, to the last layout.
		first := routing.DefaultMessageLayout()
		first.ShowLinks = false
		second := first
		second.Fields = []routing.LayoutField{{Field: routing.FieldFiringTotal}}
		last := second
		last.Order = []string{routing.BlockAlerts, routing.BlockFields, routing.BlockText, routing.BlockLabels}
		last.Fields = []routing.LayoutField{{Field: routing.FieldFiringTotal}, {Field: routing.FieldSeverity}}
		for _, layout := range []routing.MessageLayout{first, second, last} {
			save(t, true, layout)
		}
		if n := rows(t); n != 1 {
			t.Fatalf("three saves wrote %d rows", n)
		}
		// The Alert list first shows as Muster's default does here, where it is the one block with content: the
		// Mattermost message carries no order.
		edited(t, "the layout", run(t), func(m messages.Message) bool {
			return m.Order == nil && len(m.Fields) == 2 && m.Fields[0].Name == "Firing / total" &&
				m.Fields[1].Name == "Severity"
		})

		// Changes of the layout that alter no Root message in Mattermost edit none: the Fields block moved, which
		// Mattermost draws under the text wherever it stands (F-148); the empty text block moved; one more value of
		// the Alert list, which lists two Alerts. Each writes its row.
		fieldsMoved := last
		fieldsMoved.Order = []string{routing.BlockFields, routing.BlockAlerts, routing.BlockText, routing.BlockLabels}
		textMoved := fieldsMoved
		textMoved.Order = []string{routing.BlockFields, routing.BlockText, routing.BlockAlerts, routing.BlockLabels}
		more := textMoved
		more.AlertsListed++
		for _, c := range []struct {
			name   string
			layout routing.MessageLayout
		}{{"the fields moved", fieldsMoved}, {"the empty text moved", textMoved}, {"one more value", more}} {
			save(t, true, c.layout)
			if n := rows(t); n != 1 {
				t.Fatalf("%s wrote %d rows", c.name, n)
			}
			if calls := run(t); len(calls) != 0 {
				t.Errorf("%s edited an unchanged root message: %s", c.name, methods(calls))
			}
		}

		// The reset to Muster's default edits them back.
		save(t, false, routing.DefaultMessageLayout())
		edited(t, "the reset", run(t), func(m messages.Message) bool {
			return m.Order == nil && len(m.Fields) == 3 && m.Fields[0].Name == "Severity"
		})
		l.noDeadlock(t)
	})
}

// TestIntegrationRerenderAfterRotation covers C-20.FR-7 and AC-5 on PostgreSQL: after a rotation the re-render
// selects only the deliveries of open Alert Groups signed by another key that have a Root message to edit or still to
// publish; deliveries deleted in the messenger, withheld or retired, final edits and resolved Alert Groups keep their
// Desired state; a delivery held by a Storm is re-rendered and stays held; an Alert Group a transaction holds is
// skipped and picked up by the next run; the worker edits the Root messages with buttons the new key signed and
// records it as the actual key, after which no open Root message carries the old key; a run after that changes
// nothing.
func TestIntegrationRerenderAfterRotation(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		ctx := t.Context()
		l.fresh(t, 1000, 1)
		l.attach(t, l.dests...)
		l.fire(t, "rerender", "RA/a", "RB/a", "RC/a", "RD/a", "RE/a")
		l.round(t, l.a)
		old := l.keys.ActiveKeyID()
		groups := map[string]string{}
		for _, name := range []string{"RA", "RB", "RC", "RD", "RE"} {
			groups[name] = l.group(t, name)
		}
		if n := l.count(t, `SELECT count(*) FROM deliveries WHERE state = 'delivered' AND actual_button_key_id = $1
			AND desired_button_key_id = $1`, old); n != 10 {
			t.Fatalf("%d deliveries delivered with the old key\n%s", n, l.log)
		}
		l.resolve(t, groups["RE"])
		l.round(t, l.a)
		set := func(name string, dest int64, set string) {
			t.Helper()
			l.exec(t, `UPDATE deliveries d SET `+set+` FROM alert_groups g
				WHERE g.id = d.alert_group_id AND g.public_id = $1 AND d.destination_id = $2`, groups[name], dest)
		}
		set("RB", l.dests[0], `state = 'deleted_in_messenger'`)
		set("RB", l.dests[1], `state = 'withheld'`)
		set("RC", l.dests[0], `state = 'retired'`)
		set("RC", l.dests[1], `desired_retire = true, state = 'pending'`)
		set("RD", l.dests[1], `state = 'not_delivered', last_error = 'unknown response'`)
		var storm int64
		if err := l.d.Pool.QueryRow(ctx, `INSERT INTO storms (org_id, route_id, started_at, alert_group_count)
			VALUES ($1, $2, $3, 2) RETURNING id`, l.orgID, l.routeID, l.business.Now()).Scan(&storm); err != nil {
			t.Fatal(err)
		}
		set("RD", l.dests[0], `held_by_storm_id = `+strconv.FormatInt(storm, 10)+`, state = 'pending', published_at = NULL,
			message_id = NULL, actual_button_key_id = NULL`)

		active := l.rotate(t)
		// A Command holds RA meanwhile: its own re-render signs with the active key, the next run picks it up.
		tx, err := l.d.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		if _, err := tx.Exec(ctx, `SELECT id FROM alert_groups WHERE public_id = $1 FOR NO KEY UPDATE`,
			groups["RA"]); err != nil {
			t.Fatal(err)
		}
		n, err := l.svc.RerenderOpen(ctx, active)
		if err != nil || n != 2 {
			t.Fatalf("re-rendered %d while RA was held, %v\n%s", n, err, l.log)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if n, err = l.svc.RerenderOpen(ctx, active); err != nil || n != 2 {
			t.Fatalf("re-rendered %d once RA was free, %v", n, err)
		}
		keyOf := func(name string, dest int64) (string, string, bool) {
			t.Helper()
			var key, state string
			var held bool
			if err := l.d.Pool.QueryRow(ctx, `SELECT coalesce(d.desired_button_key_id, ''), d.state,
				d.held_by_storm_id IS NOT NULL FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
				WHERE g.public_id = $1 AND d.destination_id = $2`, groups[name], dest).Scan(&key, &state,
				&held); err != nil {
				t.Fatal(err)
			}
			return key, state, held
		}
		for _, c := range []struct {
			name  string
			dest  int64
			key   string
			state string
			held  bool
		}{
			{"RA", l.dests[0], active, "pending", false}, {"RA", l.dests[1], active, "pending", false},
			{"RB", l.dests[0], old, "deleted_in_messenger", false}, {"RB", l.dests[1], old, "withheld", false},
			{"RC", l.dests[0], old, "retired", false}, {"RC", l.dests[1], old, "pending", false},
			{"RD", l.dests[0], active, "pending", true}, {"RD", l.dests[1], active, "pending", false},
		} {
			if key, state, held := keyOf(c.name, c.dest); key != c.key || state != c.state || held != c.held {
				t.Errorf("%s in %d: key %s, %s, held %v; want %s, %s, %v", c.name, c.dest, key, state, held, c.key,
					c.state, c.held)
			}
		}
		if l.count(t, `SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
			WHERE g.public_id = $1 AND d.desired_button_key_id = $2`, groups["RE"], active) != 0 {
			t.Error("the resolved alert group was re-rendered")
		}

		// Until the worker edits them, the Root messages of RA, RC's pending final edit and RD's Not delivered one
		// keep the old key needed; the withheld and the retired one never do: the re-render does not re-sign them.
		st, err := keyring.ReadStatus(ctx, keyring.NewStatusQueries(l.d.Pool), l.keys.KeyIDs(), l.real.Now())
		if err != nil {
			t.Fatal(err)
		}
		if k, ok := st.Key(old); !ok || k.State != keyring.KeyNeeded || k.OpenMessages != 4 {
			t.Errorf("the old key before the edits %+v", k)
		}

		l.rec.Reset()
		l.round(t, l.a)
		edits := 0
		for _, c := range l.rec.Calls() {
			if c.Method == deliverytest.MethodUpdate && len(c.Message.Buttons) > 0 {
				edits++
				if c.Message.Buttons[0].KeyID != active {
					t.Errorf("an edit signed by %s", c.Message.Buttons[0].KeyID)
				}
			}
		}
		if edits != 3 {
			t.Errorf("%d edits with buttons, want RA twice and RD once: %+v", edits, l.rec.Calls())
		}
		// The final edit of RC cleared its key; the rows set withheld and retired above keep theirs.
		if n := l.count(t, `SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
			WHERE g.status <> 'resolved' AND d.state <> 'deleted_in_messenger' AND d.actual_button_key_id = $1`,
			old); n != 2 {
			t.Errorf("%d open root messages with the old key", n)
		}
		if n := l.count(t, `SELECT count(*) FROM deliveries WHERE actual_button_key_id = $1`, active); n != 3 {
			t.Errorf("%d deliveries carry the new key", n)
		}
		// The Keyring status counts the Root messages of open Alert Groups that still carry the old key and that the
		// re-render would re-sign: not the one deleted in the messenger, the withheld or the retired one, nor those of
		// the resolved Alert Group: only the Secrets it still encrypts may need it (C-20.FR-6).
		st, err = keyring.ReadStatus(ctx, keyring.NewStatusQueries(l.d.Pool), l.keys.KeyIDs(), l.real.Now())
		if err != nil {
			t.Fatal(err)
		}
		if k, ok := st.Key(old); !ok || k.OpenMessages != 0 || k.Needed != (k.EncryptedValues > 0) {
			t.Errorf("the old key %+v", k)
		}
		if k, ok := st.Key(active); !ok || k.State != keyring.KeyActive || k.OpenMessages != 3 {
			t.Errorf("the active key %+v", k)
		}
		if n, err := l.svc.RerenderOpen(ctx, active); err != nil || n != 0 {
			t.Errorf("a second run re-rendered %d, %v", n, err)
		}
		l.noDeadlock(t)
	})
}

// TestIntegrationAttachedLine is C-37.FR-10, FR-11, C-37.AC-1, AC-5, AC-6 and AC-8 on PostgreSQL, with the renderer and
// delivery of the runtime: attaching the Alert Group Att to Main edits its Root message, Quietly, to its line — one
// line, "Attached to #M Main", linked to Main's page, no buttons — with the Quiet Thread reply "Attached to #M by
// @alice; it follows the status of #M.", and Main's Root message to its line "Attached: #A", with no reply in its
// Thread. An Acknowledge of Main counts Att among those that followed it and edits nothing of Att's line, which shows
// no status; a Reminder queued for Att before is dropped when the worker finds it attached. The Detach edits Att's Root message back to its acknowledged
// layout with its buttons and replies "Detached from #M by @alice", and Main's loses its line; attached again, Main's
// resolve by a person resolves Att, whose Root message shows "Resolved with #M", and Main's shows no line.
func TestIntegrationAttachedLine(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		ctx := t.Context()
		l.fresh(t, 1000, 1)
		w := l.worker("att")
		l.fire(t, "main", "Main/a")
		l.fire(t, "att", "Att/a")
		l.round(t, w)
		main, att := l.group(t, "Main"), l.group(t, "Att")
		number := func(id string) int64 {
			t.Helper()
			return l.count(t, `SELECT number FROM alert_groups WHERE public_id = $1`, id)
		}
		m, a := strconv.FormatInt(number(main), 10), strconv.FormatInt(number(att), 10)
		caller := l.alice
		caller.Permissions = append(caller.Permissions, groups.PermissionAttach, groups.PermissionSnooze)
		calls := func(t *testing.T) (attCalls, mainCalls []deliverytest.Call) {
			t.Helper()
			l.round(t, w)
			for _, c := range l.rec.Calls() {
				if c.Message.Kind == messages.KindReply || c.Message.Heading == nil {
					// A reply's Alert Group is the Root message's it goes under.
					if c.MessageID == l.messageOf(t, att) {
						attCalls = append(attCalls, c)
					} else {
						mainCalls = append(mainCalls, c)
					}
					continue
				}
				if c.Message.Heading.Number == number(att) {
					attCalls = append(attCalls, c)
				} else {
					mainCalls = append(mainCalls, c)
				}
			}
			for _, c := range l.rec.Calls() {
				if c.Loudness != groups.Quiet || len(c.Mentions) != 0 {
					t.Errorf("a loud call %s %s %v", c.Method, c.Loudness, c.Mentions)
				}
			}
			l.rec.Reset()
			return attCalls, mainCalls
		}
		zw := string(rune(0x200b))

		l.rec.Reset()
		if _, err := l.groups.Attach(ctx, caller, att, main); err != nil {
			t.Fatal(err)
		}
		ac, mc := calls(t)
		if methods(ac) != "update,reply" || methods(mc) != "update" {
			t.Fatalf("the attach: %s on att, %s on main", methods(ac), methods(mc))
		}
		line := ac[0].Message
		if !line.Attached || len(line.Buttons) != 0 || line.Heading != nil || line.StatusWord != "" ||
			line.Colour != "" || len(line.Notices) != 0 || len(line.Links) != 1 ||
			line.Links[0].Text != "Attached to #"+m+" Main" ||
			line.Links[0].URL != "http://localhost:8080/alert-groups/"+main || len(line.Fields) != 0 ||
			line.Text() != "Attached to #"+m+" Main http://localhost:8080/alert-groups/"+main {
			t.Errorf("the line %+v", line)
		}
		if got := ac[1].Message.Lines; len(got) != 1 ||
			got[0] != "Attached to #"+m+" by @"+zw+"alice; it follows the status of #"+m+"." {
			t.Errorf("the attached reply %q", got)
		}
		if !slices.Contains(mc[0].Message.Notices, "Attached: #"+a) || len(mc[0].Message.Buttons) == 0 {
			t.Errorf("the main root message %+v", mc[0].Message.Notices)
		}

		// A Reminder queued for Att before it was found attached is dropped by the worker.
		l.exec(t, `INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event,
			event_seqs, loudness, state, next_attempt_at, created_at)
			SELECT d.org_id, d.id, d.alert_group_id, d.destination_id, 'reminder', '{90}', 'loud', 'pending', $2, $2
			FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
			WHERE g.public_id = $1`, att, l.business.Now())
		res, err := l.groups.Acknowledge(ctx, caller, main)
		if err != nil || res.Attached != 1 || res.Takeover {
			t.Fatalf("acknowledge %+v, %v", res, err)
		}
		ac, mc = calls(t)
		// The replies of a delivery are claimed one per round.
		ac2, _ := calls(t)
		ac = append(ac, ac2...)
		// The line shows no status: following the acknowledgement edits nothing of it, while the main Root message
		// is edited (C-37.FR-7).
		if methods(ac) != "" || methods(mc) != "update" {
			t.Errorf("following: %s on att, %s on main", methods(ac), methods(mc))
		}
		if n := l.count(t, `SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
			WHERE g.public_id = $1 AND d.desired_version = d.actual_version AND d.state = 'delivered'`, att); n != 1 {
			t.Errorf("the delivery of the line after following: %d delivered at its version", n)
		}
		if n := l.count(t, `SELECT count(*) FROM thread_replies r JOIN alert_groups g ON g.id = r.alert_group_id
			WHERE g.public_id = $1 AND r.event = 'reminder' AND r.state = 'dropped'`, att); n != 1 {
			t.Errorf("%d reminders dropped", n)
		}

		if _, err := l.groups.Detach(ctx, caller, att); err != nil {
			t.Fatal(err)
		}
		ac, mc = calls(t)
		if methods(ac) != "update,reply" || ac[0].Message.Attached || len(ac[0].Message.Buttons) == 0 ||
			ac[0].Message.StatusWord != "Acknowledged" ||
			strings.Join(ac[1].Message.Lines, "|") != "Detached from #"+m+" by @"+zw+"alice" {
			t.Errorf("the detach: %s %+v", methods(ac), ac)
		}
		if methods(mc) != "update" || slices.ContainsFunc(mc[0].Message.Notices, func(n string) bool {
			return strings.HasPrefix(n, "Attached")
		}) {
			t.Errorf("the main root message after the detach: %s %+v", methods(mc), mc)
		}

		if _, err := l.groups.Attach(ctx, caller, att, main); err != nil {
			t.Fatal(err)
		}
		calls(t)
		res, err = l.groups.Resolve(ctx, caller, main, nil)
		if err != nil || res.Attached != 1 {
			t.Fatalf("resolve %+v, %v", res, err)
		}
		ac, mc = calls(t)
		if methods(ac) != "update" || ac[0].Message.Attached || ac[0].Message.StatusWord != "Resolved" ||
			!slices.Contains(ac[0].Message.Notices, "Resolved with #"+m) {
			t.Errorf("resolved with the main: %s %+v", methods(ac), ac)
		}
		if methods(mc) != "update" || slices.ContainsFunc(mc[0].Message.Notices, func(n string) bool {
			return strings.HasPrefix(n, "Attached")
		}) {
			t.Errorf("the resolved main root message: %s %+v", methods(mc), mc)
		}
	})
}

// TestIntegrationBridgeDetachReply runs a second replica after the bridge
// accepted the new Root message but before the first replica recorded it.
func TestIntegrationBridgeDetachReply(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		_, dest := l.bridgeDestination(t)
		l.attach(t, dest)
		l.a.Adapters[delivery.TypeBridge] = windowed(l.rec)
		l.b.Adapters[delivery.TypeBridge] = windowed(l.rec)
		l.fire(t, "main", "Main/a")
		l.fire(t, "att", "Att/a")
		l.round(t, l.a)
		main, att := l.group(t, "Main"), l.group(t, "Att")
		caller := l.alice
		caller.Permissions = append(caller.Permissions, groups.PermissionAttach)
		ctx := t.Context()
		if _, err := l.groups.Attach(ctx, caller, att, main); err != nil {
			t.Fatal(err)
		}
		l.round(t, l.a)
		old := l.messageOf(t, att)
		l.rec.Reset()
		l.business.Advance(11 * time.Minute)
		if _, err := l.groups.Detach(ctx, caller, att); err != nil {
			t.Fatal(err)
		}
		var wait time.Duration
		var err error
		replacement := publishedAs("new", "new-thread")
		replacement.Then = func() { wait, err = l.b.Round(ctx) }
		l.rec.Script(deliverytest.MethodPublish, replacement)
		l.round(t, l.a)
		if err != nil || wait <= 0 {
			t.Fatalf("second replica: wait %v, error %v", wait, err)
		}
		l.round(t, l.b)
		calls := l.rec.Calls()
		if callMethods(calls) != "publish,reply,reply" || calls[1].Root.MessageID != old ||
			!strings.Contains(textOf(calls[1]), "no longer updated") || calls[2].Root.MessageID != "new" ||
			calls[2].Root.ThreadAnchorID != "new-thread" || !strings.Contains(textOf(calls[2]), "Detached from #") ||
			calls[2].Loudness != groups.Quiet {
			t.Errorf("calls %+v", calls)
		}
	})
}

// A leased reply waiting for a replacement must not wake the worker ahead
// of another delivery's leased reply, even with a free reply due behind it.
func TestIntegrationBridgeReplyWake(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		n := newNextFixture(t, l)
		_, dest := l.bridgeDestination(t)
		first := n.delivery(t, dest, 0, noLease, "delivered")
		replacing := n.delivery(t, dest, 30*time.Second, noLease)
		free := n.delivery(t, dest, 0, noLease, "delivered")
		n.reply(t, first, -time.Second, "pending", heldFor(20*time.Second))
		n.reply(t, replacing, 0, "pending", heldFor(2*time.Second))
		n.reply(t, free, 25*time.Second, "pending", noLease)
		l.exec(t, `UPDATE thread_replies SET event = 'detached' WHERE delivery_id = $1`, replacing)
		l.exec(t, `UPDATE deliveries SET desired_payload = '{"colour":"firing"}' WHERE id = $1`, replacing)
		if wait, err := l.a.Round(t.Context()); err != nil || wait != 20*time.Second {
			t.Fatalf("waiting for replacement: wait %v, error %v", wait, err)
		}
		// A pending edit of the same status leaves the Thread usable.
		l.exec(t, `UPDATE deliveries SET actual_status = 'firing' WHERE id = $1`, replacing)
		if wait, err := l.a.Round(t.Context()); err != nil || wait != 2*time.Second {
			t.Errorf("waiting for edit: wait %v, error %v", wait, err)
		}
		// An outstanding lifecycle edit can change the status the Root message shows.
		l.exec(t, `UPDATE deliveries SET lease_owner = 'r2', lease_until = $2 WHERE id = $1`, replacing,
			n.realNow.Add(40*time.Second))
		if wait, err := l.a.Round(t.Context()); err != nil || wait != 20*time.Second {
			t.Errorf("outstanding lifecycle edit: wait %v, error %v", wait, err)
		}
		l.exec(t, `UPDATE deliveries SET configuration_only = true WHERE id = $1`, replacing)
		if wait, err := l.a.Round(t.Context()); err != nil || wait != 20*time.Second {
			t.Errorf("outstanding configuration edit: wait %v, error %v", wait, err)
		}
		l.exec(t, `UPDATE deliveries SET lease_owner = NULL, lease_until = NULL WHERE id = $1`, replacing)
		if wait, err := l.a.Round(t.Context()); err != nil || wait != 2*time.Second {
			t.Errorf("queued configuration edit: wait %v, error %v", wait, err)
		}
	})
}

// messageOf is the message id of the Root message of the Alert Group publicID in the first Destination.
func (l *live) messageOf(t *testing.T, publicID string) string {
	t.Helper()
	var id string
	if err := l.d.Pool.QueryRow(t.Context(), `SELECT d.message_id FROM deliveries d
		JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
		WHERE g.public_id = $1 ORDER BY d.destination_id LIMIT 1`, publicID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
