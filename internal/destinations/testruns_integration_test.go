// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package destinations_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/accountlinks"
	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/config"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/db/dbtest/migrated"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	destinationsdb "github.com/muster-io/muster/internal/destinations/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mentions"
	profilesdb "github.com/muster-io/muster/internal/messageprofiles/dbgen"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/routing"
)

// recordingStepper makes every step succeed as sent, records what it was given and, while hold is set, tells entered
// that a step started and waits for hold to close before it answers. With presses, the step created reports the bot's
// press of Acknowledge and every step a Thread reply reply-<step>.
type recordingStepper struct {
	mu      sync.Mutex
	ins     []delivery.StepInput
	entered chan struct{}
	hold    chan struct{}
	presses bool
}

func (r *recordingStepper) Step(_ context.Context, in delivery.StepInput) (delivery.StepOutcome, error) {
	r.mu.Lock()
	r.ins = append(r.ins, in)
	hold, entered, presses := r.hold, r.entered, r.presses
	r.mu.Unlock()
	if hold != nil {
		entered <- struct{}{}
		<-hold
	}
	ref := in.MessageRef
	if in.Step == messages.StepCreated {
		ref = "post-" + in.Source.Route.Language
	}
	out := delivery.StepOutcome{MessageRef: ref, Sent: true, Requests: []delivery.TestStep{{
		Name: delivery.RequestUpdate, ErrorClass: delivery.ClassNone}}}
	if presses {
		out.ReplyRef = "reply-" + in.Step
		if in.Step == messages.StepCreated {
			out.BotPress = buttons.CommandAcknowledge
		}
	}
	return out, nil
}

func (r *recordingStepper) steps() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.ins)
}

// TestIntegrationTestRuns is C-42.FR-1, FR-4, FR-6, FR-11, AC-4 and AC-5 against PostgreSQL: runs are rows of the
// Organization; two runs, of a person and of a Service account, go on at once on one Destination and share nothing;
// a run ends with its eighth step and its row goes, so that a ninth step and a read are ErrRunNotFound, as a run of
// another Destination is; a run idle for 61 minutes on the business clock is deleted by the next step that finds it;
// "Would mention" names the entry of a person without an Account link with its reason; each step that sent is one
// destination.tested entry, and nothing else is written — no Alert Group, Timeline entry, delivery, Thread reply,
// webhook event or delivery event — and no warning of the Destination changes; the example takes the language of the
// first Route, by name, that names the Destination.
func TestIntegrationTestRuns(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		conn := config.Database{URL: logging.Secret(migrated.NewDatabase(t, s)), SSLMode: "disable"}
		d, err := db.Open(ctx, conn, conn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.Close)
		var logs bytes.Buffer
		logger := logging.New(&logs, logging.LevelInfo)
		t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		business := clock.NewManual(t0)
		if err := organization.Ensure(ctx, organization.NewStore(d.Pool), logger, t0); err != nil {
			t.Fatal(err)
		}
		org, err := organization.NewStore(d.Pool).GetOrganization(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := routing.EnsureDefault(ctx, routing.NewStore(d.Pool), org.ID, t0); err != nil {
			t.Fatal(err)
		}
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		exec(`CREATE TABLE audit_log_p202612 PARTITION OF audit_log FOR VALUES FROM ('2026-12-01T00:00:00Z')
			TO ('2027-01-01T00:00:00Z')`)
		id := func(sql string, args ...any) int64 {
			t.Helper()
			var n int64
			if err := d.Pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
			return n
		}
		count := func(sql string, args ...any) int64 { return id(sql, args...) }
		user := func(publicID, login, name string) int64 {
			return id(`INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
				VALUES ($1, $2, $3, $4, 'admin', 'local', 'active', $5, $5) RETURNING id`, org.ID, publicID, login, name,
				t0)
		}
		anna := user("SR0000000000AN", "anna", "Anna")
		user("SR0000000000B2", "olga", "Olga")
		ci := id(`INSERT INTO service_accounts (org_id, public_id, name, role, status, created_at, updated_at)
			VALUES ($1, 'SA0000000000C1', 'ci', 'admin', 'active', $2, $2) RETURNING id`, org.ID, t0)
		mm := id(`INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url, bot_token_ciphertext,
			bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at, updated_at)
			VALUES ($1, 'CN0000000000MM', 'mattermost', 'mm', 'http://mm', '\x01', 'k1', $2, 1, 1, $2, $2)
			RETURNING id`, org.ID, t0)
		exec(`INSERT INTO account_links (org_id, public_id, user_id, messenger, connection_id, external_id, username,
			created_at) VALUES ($1, 'AK0000000000AN', $2, 'mattermost', $3, 'u-anna', 'anna.mm', $4)`, org.ID, anna, mm,
			t0)
		dest := func(publicID string) int64 {
			return id(`INSERT INTO destinations (org_id, public_id, type, name, connection_id, mattermost_team_id,
				mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
				VALUES ($1, $2, 'mattermost', $2, $3, 'team', 'chan', '{}', 1, 1, 'healthy', $4, $4) RETURNING id`,
				org.ID, publicID, mm, t0)
		}
		infra := dest("DS0000000000D1")
		dest("DS0000000000D2")
		route := func(publicID, name, lang string, position int) int64 {
			r := id(`INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
				grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
				storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
				reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
				VALUES ($1, $2, $3, $4, false, '{alertname}', 0, 0, true, '{3600}', 0, 10, $5, false, 60, false, 60,
					60, false, $6, $6) RETURNING id`, org.ID, publicID, name, position, lang, t0)
			exec(`INSERT INTO route_destinations (org_id, route_id, destination_id, added_at) VALUES ($1, $2, $3, $4)`,
				org.ID, r, infra, t0)
			return r
		}
		billing := route("RT0000000000R1", "Billing", "en", 10)
		route("RT0000000000R2", "Infrastructure", "ru", 11)
		ms := mentions.New(org.ID, d.Pool)
		ms.Wire(nil, nil, business)
		if err := ms.WriteEntries(ctx, d.Pool, infra, []mentions.EntryInput{{Target: mentions.EntryTarget{
			Kind: mentions.TargetUser, UserID: "SR0000000000B2"}, Events: []string{mentions.KindNewAlertGroup}}},
			t0); err != nil {
			t.Fatal(err)
		}
		renderer := messages.New(messages.Config{OrgID: org.ID, DB: d.Pool, PublicURL: "http://localhost:8080",
			Business: business, Real: clock.Real{}, Log: logger})
		svc := destinations.New(org.ID, destinations.NewStore(d.Pool))
		svc.SetWriter(destinations.WriterConfig{Writer: destinations.NewWriter(d.Pool),
			Audit: audit.NewWriter(logger, business), Business: business, Mentions: ms, Samples: renderer, Log: logger})
		stepper := &recordingStepper{}
		runs := destinations.NewTestRuns(svc, destinations.NewRunStore(d.Pool),
			map[string]delivery.Stepper{destinations.TypeMattermost: stepper})
		person := destinations.Requester{Actor: audit.User(anna, "SR0000000000AN"), Transport: audit.TransportAPI}
		robot := destinations.Requester{Actor: audit.ServiceAccount(ci, "SA0000000000C1"),
			Transport: audit.TransportAPI}
		before, err := svc.Get(ctx, "DS0000000000D1")
		if err != nil {
			t.Fatal(err)
		}

		a, err := runs.Create(ctx, person, "DS0000000000D1", destinations.Source{Kind: destinations.SourceExample},
			"critical")
		if err != nil {
			t.Fatal(err)
		}
		b, err := runs.Create(ctx, robot, "DS0000000000D1", destinations.Source{Kind: destinations.SourceExample}, "")
		if err != nil {
			t.Fatal(err)
		}
		if n := count(`SELECT count(*) FROM destination_test_runs WHERE org_id = $1 AND destination_id = $2
			AND step_number = 1 AND message_ref = 'post-en'`, org.ID, infra); n != 2 || a.PublicID == b.PublicID {
			t.Fatalf("%d runs %s %s", n, a.PublicID, b.PublicID)
		}
		w := a.Steps[0].WouldMention
		if w == nil || len(w.Entries) != 1 || w.Entries[0] != (destinations.WouldMentionEntry{
			Kind: destinations.WouldUser, Name: "olga", Reason: destinations.ReasonNoAccountLink}) ||
			stepper.ins[0].WouldMention != "" {
			t.Errorf("would mention %+v, line %q", w, stepper.ins[0].WouldMention)
		}
		if n := count(`SELECT count(*) FROM destination_test_runs WHERE public_id = $1
			AND created_by_service_account_id = $2 AND created_by_user_id IS NULL`, b.PublicID, ci); n != 1 {
			t.Errorf("the service account's run: %d", n)
		}
		for range 7 {
			business.Advance(time.Minute)
			if _, err := runs.Step(ctx, person, "DS0000000000D1", a.PublicID); err != nil {
				t.Fatal(err)
			}
			if n := count(`SELECT step_number FROM destination_test_runs WHERE public_id = $1`, b.PublicID); n != 1 {
				t.Fatalf("the other run moved to step %d", n)
			}
		}
		if n := count(`SELECT count(*) FROM destination_test_runs WHERE public_id = $1`, a.PublicID); n != 0 {
			t.Errorf("the run that made its last step is still there")
		}
		if _, err := runs.Step(ctx, person, "DS0000000000D1", a.PublicID); !errors.Is(err,
			destinations.ErrRunNotFound) {
			t.Errorf("a ninth step: %v", err)
		}
		if _, err := runs.Get(ctx, "DS0000000000D2", b.PublicID); !errors.Is(err, destinations.ErrRunNotFound) {
			t.Errorf("a run of another destination: %v", err)
		}
		if got, err := runs.Get(ctx, "DS0000000000D1", b.PublicID); err != nil || got.NextStep != messages.StepNewAlert ||
			!got.ExpiresAt.Equal(t0.Add(time.Hour)) {
			t.Errorf("read %+v %v", got, err)
		}
		// The run of the Service account idles past the timeout: the next step that finds it deletes it.
		business.Set(t0.Add(61 * time.Minute))
		if _, err := runs.Step(ctx, robot, "DS0000000000D1", b.PublicID); !errors.Is(err, destinations.ErrRunNotFound) {
			t.Errorf("a step after the timeout: %v", err)
		}
		if n := count(`SELECT count(*) FROM destination_test_runs`); n != 0 {
			t.Errorf("%d runs after the timeout", n)
		}
		if !strings.Contains(logs.String(), `"reason":"expired"`) || !strings.Contains(logs.String(),
			`"reason":"completed"`) {
			t.Errorf("log %s", logs.String())
		}
		if n := count(`SELECT count(*) FROM audit_log WHERE org_id = $1 AND action = 'destination.tested'`,
			org.ID); n != 9 {
			t.Errorf("%d destination.tested entries, want 9", n)
		}
		if n := count(`SELECT (SELECT count(*) FROM alert_groups) + (SELECT count(*) FROM timeline_entries)
			+ (SELECT count(*) FROM deliveries) + (SELECT count(*) FROM thread_replies)
			+ (SELECT count(*) FROM webhook_events) + (SELECT count(*) FROM delivery_events)
			+ (SELECT count(*) FROM notes)`); n != 0 {
			t.Errorf("a run wrote %d rows outside its own", n)
		}
		after, err := svc.Get(ctx, "DS0000000000D1")
		if err != nil || len(after.MentionWarnings) != len(before.MentionWarnings) || after.Version != before.Version {
			t.Errorf("the destination changed: %+v → %+v", before.MentionWarnings, after.MentionWarnings)
		}
		// The example takes the language of the first Route by name: Billing, English; without it, Infrastructure.
		exec(`DELETE FROM route_destinations WHERE route_id = $1`, billing)
		c, err := runs.Create(ctx, person, "DS0000000000D1", destinations.Source{Kind: destinations.SourceExample}, "")
		if err != nil {
			t.Fatal(err)
		}
		if lang := stepper.ins[len(stepper.ins)-1].Source.Route.Language; lang != messages.LanguageRussian ||
			stepper.ins[0].Source.Route.Language != messages.LanguageEnglish {
			t.Errorf("languages %q then %q", stepper.ins[0].Source.Route.Language, lang)
		}
		if err := runs.End(ctx, "DS0000000000D2", c.PublicID); !errors.Is(err, destinations.ErrRunNotFound) {
			t.Errorf("end through another destination: %v", err)
		}
		if err := runs.End(ctx, "DS0000000000D1", c.PublicID); err != nil {
			t.Fatal(err)
		}
		if n := count(`SELECT count(*) FROM destination_test_runs`); n != 0 {
			t.Errorf("%d runs after the end", n)
		}

		// A double click: while one call makes a step of a run, another finds the run locked, sends nothing and is
		// ErrRunBusy; the first sends once, records the step and writes one destination.tested.
		dc, err := runs.Create(ctx, person, "DS0000000000D1", destinations.Source{Kind: destinations.SourceExample},
			"")
		if err != nil {
			t.Fatal(err)
		}
		tested := func() int64 {
			return count(`SELECT count(*) FROM audit_log WHERE action = 'destination.tested' AND details ->> 'run' = $1`,
				dc.PublicID)
		}
		sends, audited := stepper.steps(), tested()
		hold := make(chan struct{})
		stepper.mu.Lock()
		stepper.entered, stepper.hold = make(chan struct{}), hold
		stepper.mu.Unlock()
		first := make(chan error, 1)
		go func() {
			_, err := runs.Step(ctx, person, "DS0000000000D1", dc.PublicID)
			first <- err
		}()
		<-stepper.entered
		stepper.mu.Lock()
		stepper.hold = nil
		stepper.mu.Unlock()
		_, second := runs.Step(ctx, person, "DS0000000000D1", dc.PublicID)
		close(hold)
		if err := <-first; err != nil || !errors.Is(second, destinations.ErrRunBusy) {
			t.Errorf("the first call: %v; the second: %v", err, second)
		}
		if n := stepper.steps() - sends; n != 1 || tested()-audited != 1 {
			t.Errorf("%d steps sent and %d destination.tested, want one of each", n, tested()-audited)
		}
		if n := count(`SELECT step_number FROM destination_test_runs WHERE public_id = $1`, dc.PublicID); n != 2 {
			t.Errorf("the run made %d steps", n)
		}

		// The lazy expiry skips an idle run whose row a transaction holds, without waiting for it, and the next
		// expiry ends it.
		idle, err := runs.Create(ctx, person, "DS0000000000D1", destinations.Source{Kind: destinations.SourceExample},
			"")
		if err != nil {
			t.Fatal(err)
		}
		business.Advance(61 * time.Minute)
		held, err := d.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = held.Rollback(ctx) }()
		if _, err := held.Exec(ctx, `SELECT id FROM destination_test_runs WHERE org_id = $1 AND public_id = $2
			FOR UPDATE`, org.ID, idle.PublicID); err != nil {
			t.Fatal(err)
		}
		quick, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err = runs.Get(quick, "DS0000000000D1", "DT0000000000Z9")
		cancel()
		if !errors.Is(err, destinations.ErrRunNotFound) {
			t.Fatalf("a read while an idle run is held: %v", err)
		}
		if n := count(`SELECT count(*) FROM destination_test_runs WHERE public_id = $1`, idle.PublicID); n != 1 {
			t.Errorf("the held idle run is gone: %d", n)
		}
		if err := held.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := runs.Get(ctx, "DS0000000000D1", idle.PublicID); !errors.Is(err, destinations.ErrRunNotFound) {
			t.Errorf("the idle run after it was released: %v", err)
		}
		if n := count(`SELECT count(*) FROM destination_test_runs`); n != 0 {
			t.Errorf("%d runs after the next expiry", n)
		}
	})
}

// TestIntegrationTestPresses is C-42.FR-5, FR-6 and AC-3 against PostgreSQL: the bot's own press that the first step
// of a Mattermost run reports is recorded in the step's transaction, by the bot's username; a press on the run's Root
// message by an account without an Account link is recorded with the step the message shows and the account's name, a
// press on a step's Thread reply by a linked account with that step and the User; a step being made holds the run
// without keeping a press from being recorded; the read lists the presses in order; a press of another Destination,
// Connection or message, or on a run that has expired, is recorded nowhere; a Telegram run is found by the chat of the
// message, its channel for the Root message and its discussion group for a Thread reply, and before a check learned the
// channel's id a press in its discussion group is never taken for one on the Root message; the presses go with their
// run, and nothing else is written — no Alert Group, Command or Audit log entry.
func TestIntegrationTestPresses(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		conn := config.Database{URL: logging.Secret(migrated.NewDatabase(t, s)), SSLMode: "disable"}
		d, err := db.Open(ctx, conn, conn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.Close)
		var logs bytes.Buffer
		logger := logging.New(&logs, logging.LevelInfo)
		t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		business := clock.NewManual(t0)
		if err := organization.Ensure(ctx, organization.NewStore(d.Pool), logger, t0); err != nil {
			t.Fatal(err)
		}
		org, err := organization.NewStore(d.Pool).GetOrganization(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := routing.EnsureDefault(ctx, routing.NewStore(d.Pool), org.ID, t0); err != nil {
			t.Fatal(err)
		}
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		exec(`CREATE TABLE audit_log_p202612 PARTITION OF audit_log FOR VALUES FROM ('2026-12-01T00:00:00Z')
			TO ('2027-01-01T00:00:00Z')`)
		id := func(sql string, args ...any) int64 {
			t.Helper()
			var n int64
			if err := d.Pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
			return n
		}
		anna := id(`INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at, updated_at)
			VALUES ($1, 'SR0000000000AN', 'anna', 'Anna', 'admin', 'local', 'active', $2, $2) RETURNING id`, org.ID, t0)
		mm := id(`INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url, bot_token_ciphertext,
			bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, bot_user_id, bot_username,
			created_at, updated_at)
			VALUES ($1, 'CN0000000000MM', 'mattermost', 'mm', 'http://mm', '\x01', 'k1', $2, 1, 1, 'bot-id',
				'muster-bot', $2, $2) RETURNING id`, org.ID, t0)
		exec(`INSERT INTO account_links (org_id, public_id, user_id, messenger, connection_id, external_id, username,
			created_at) VALUES ($1, 'AK0000000000AN', $2, 'mattermost', $3, 'u-anna', 'anna.mm', $4)`, org.ID, anna, mm,
			t0)
		for _, publicID := range []string{"DS0000000000D1", "DS0000000000D2"} {
			exec(`INSERT INTO destinations (org_id, public_id, type, name, connection_id, mattermost_team_id,
				mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
				VALUES ($1, $2, 'mattermost', $2, $3, 'team', 'chan', '{}', 1, 1, 'healthy', $4, $4)`, org.ID, publicID,
				mm, t0)
		}
		renderer := messages.New(messages.Config{OrgID: org.ID, DB: d.Pool, PublicURL: "http://localhost:8080",
			Business: business, Real: clock.Real{}, Log: logger})
		svc := destinations.New(org.ID, destinations.NewStore(d.Pool))
		svc.SetWriter(destinations.WriterConfig{Writer: destinations.NewWriter(d.Pool),
			Audit: audit.NewWriter(logger, business), Business: business, Mentions: mentions.New(org.ID, d.Pool),
			Samples: renderer, Log: logger})
		stepper := &recordingStepper{presses: true}
		runs := destinations.NewTestRuns(svc, destinations.NewRunStore(d.Pool),
			map[string]delivery.Stepper{destinations.TypeMattermost: stepper})
		presses := destinations.NewTestPresses(org.ID, destinationsdb.New(d.Pool), business, logger)
		person := destinations.Requester{Actor: audit.User(anna, "SR0000000000AN"), Transport: audit.TransportAPI}
		example := destinations.Source{Kind: destinations.SourceExample}

		run, err := runs.Create(ctx, person, "DS0000000000D1", example, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(run.Presses) != 1 || run.Presses[0].Person != "muster-bot" || run.Presses[0].User != nil ||
			run.Presses[0].Step != messages.StepCreated || run.Presses[0].Action != buttons.CommandAcknowledge {
			t.Fatalf("the bot's press %+v", run.Presses)
		}
		audited := id(`SELECT count(*) FROM audit_log WHERE org_id = $1`, org.ID)
		press := func(destination, message, command, external, name string) delivery.TestPress {
			return delivery.TestPress{ConnectionID: mm, Destination: destination, Message: message, Action: command,
				IdentitySpace: accountlinks.SpaceMattermost(mm), ExternalID: external, Name: name}
		}
		business.Advance(time.Minute)
		if _, err := runs.Step(ctx, person, "DS0000000000D1", run.PublicID); err != nil {
			t.Fatal(err)
		}
		business.Advance(time.Minute)
		ok, err := presses.TestPress(ctx, press("DS0000000000D1", "post-en", buttons.CommandResolve, "u-ivan", "ivan"))
		if !ok || err != nil {
			t.Fatalf("a press on the root message: %v %v", ok, err)
		}
		// A step being made holds the run; a press on its Thread reply is recorded meanwhile, without waiting for it.
		hold := make(chan struct{})
		stepper.mu.Lock()
		stepper.entered, stepper.hold = make(chan struct{}), hold
		stepper.mu.Unlock()
		stepped := make(chan error, 1)
		go func() {
			_, err := runs.Step(ctx, person, "DS0000000000D1", run.PublicID)
			stepped <- err
		}()
		<-stepper.entered
		stepper.mu.Lock()
		stepper.hold = nil
		stepper.mu.Unlock()
		quick, cancel := context.WithTimeout(ctx, 5*time.Second)
		ok, err = presses.TestPress(quick, press("", "reply-new_alert", buttons.CommandAcknowledge, "u-anna", "anna.mm"))
		cancel()
		close(hold)
		if !ok || err != nil {
			t.Errorf("a press on a thread reply while a step is made: %v %v", ok, err)
		}
		if err := <-stepped; err != nil {
			t.Fatal(err)
		}
		got, err := runs.Get(ctx, "DS0000000000D1", run.PublicID)
		if err != nil || len(got.Presses) != 3 {
			t.Fatalf("read %+v %v", got.Presses, err)
		}
		if p := got.Presses[1]; p.Person != "ivan" || p.User != nil || p.Step != messages.StepNewAlert ||
			p.Action != buttons.CommandResolve || !p.PressedAt.Equal(t0.Add(2*time.Minute)) {
			t.Errorf("the root message's press %+v", p)
		}
		if p := got.Presses[2]; p.Person != "anna" || p.User == nil || p.User.PublicID != "SR0000000000AN" ||
			p.User.Name != "Anna" || p.Step != messages.StepNewAlert || p.Action != buttons.CommandAcknowledge {
			t.Errorf("the reply's press %+v", p)
		}
		for name, in := range map[string]delivery.TestPress{
			"another destination": press("DS0000000000D2", "post-en", buttons.CommandResolve, "u-ivan", "ivan"),
			"another message":     press("DS0000000000D1", "post-xx", buttons.CommandResolve, "u-ivan", "ivan"),
			"another connection": {ConnectionID: mm + 100, Destination: "DS0000000000D1", Message: "post-en",
				Action: buttons.CommandResolve, Name: "ivan"},
		} {
			if ok, err := presses.TestPress(ctx, in); ok || err != nil {
				t.Errorf("%s: %v %v", name, ok, err)
			}
		}
		business.Advance(61 * time.Minute)
		if ok, err := presses.TestPress(ctx, press("DS0000000000D1", "post-en", buttons.CommandResolve, "u-ivan",
			"ivan")); ok || err != nil {
			t.Errorf("a press on an expired run: %v %v", ok, err)
		}
		if _, err := runs.Get(ctx, "DS0000000000D1", run.PublicID); !errors.Is(err, destinations.ErrRunNotFound) {
			t.Errorf("the expired run: %v", err)
		}
		if n := id(`SELECT count(*) FROM destination_test_presses`); n != 0 {
			t.Errorf("%d presses after their run went", n)
		}

		// Telegram: the run is found by the chat of the message pressed.
		tg := id(`INSERT INTO connections (org_id, public_id, type, name, telegram_bot_api_base_url,
			telegram_update_mode, bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit,
			limiter_per_seconds, created_at, updated_at) VALUES ($1, 'CN0000000000TG', 'telegram', 'tg',
			'https://api.telegram.org', 'long_polling', '\x00', 'k1', $2, 30, 1, $2, $2) RETURNING id`, org.ID, t0)
		tgDest := id(`INSERT INTO destinations (org_id, public_id, type, name, connection_id, telegram_channel_id,
			telegram_channel_chat_id, telegram_discussion_chat_id, mentions, limiter_limit, limiter_per_seconds, health,
			created_at, updated_at) VALUES ($1, 'DS0000000000T1', 'telegram', 'alerts-tg', $2, '@alerts', -1001, -1002,
			'{}', 30, 1, 'healthy', $3, $3) RETURNING id`, org.ID, tg, t0)
		now := business.Now()
		exec(`INSERT INTO destination_test_runs (org_id, public_id, destination_id, created_by_user_id, source,
			severity_level, step_number, results, message_ref, created_at, last_step_at)
			VALUES ($1, 'DT0000000000T1', $2, $3, '{"kind":"example"}', 'critical', 5,
				'[{"name":"created"},{"name":"new_alert","reply_ref":"7"},{"name":"acknowledge"},
				{"name":"reminder","reply_ref":"9"},{"name":"takeover","reply_ref":"7"}]', '7', $4, $4)`,
			org.ID, tgDest, anna, now)
		tgPress := func(chat, message string) (bool, error) {
			return presses.TestPress(ctx, delivery.TestPress{ConnectionID: tg, Destination: "DS0000000000T1",
				Message: message, Chat: chat, Action: buttons.CommandAcknowledge,
				IdentitySpace: accountlinks.SpaceTelegram, ExternalID: "5001", Name: "bobtg"})
		}
		for _, c := range []struct {
			chat, message string
			recorded      bool
		}{{"-1001", "7", true}, {"-1002", "9", true}, {"-1002", "7", true}, {"-1003", "7", false},
			{"-1001", "9", false}} {
			if ok, err := tgPress(c.chat, c.message); ok != c.recorded || err != nil {
				t.Errorf("telegram %s/%s: %v %v", c.chat, c.message, ok, err)
			}
		}
		var steps string
		if err := d.Pool.QueryRow(ctx, `SELECT string_agg(step, ',' ORDER BY id) FROM destination_test_presses`).Scan(
			&steps); err != nil || steps != "takeover,reminder,new_alert" {
			t.Errorf("telegram steps %q %v", steps, err)
		}

		// A Destination whose channel's id no check has learned: its Root message is pressed in any chat but its
		// discussion group, where a Thread reply whose id is the channel post's is the reply, never the Root message.
		unchecked := id(`INSERT INTO destinations (org_id, public_id, type, name, connection_id, telegram_channel_id,
			telegram_discussion_chat_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			VALUES ($1, 'DS0000000000T2', 'telegram', 'unchecked-tg', $2, '@unchecked', -1012, '{}', 30, 1, 'healthy',
				$3, $3) RETURNING id`, org.ID, tg, t0)
		exec(`INSERT INTO destination_test_runs (org_id, public_id, destination_id, created_by_user_id, source,
			severity_level, step_number, results, message_ref, created_at, last_step_at)
			VALUES ($1, 'DT0000000000T2', $2, $3, '{"kind":"example"}', 'critical', 3,
				'[{"name":"created"},{"name":"new_alert","reply_ref":"7"},{"name":"acknowledge"}]', '7', $4, $4)`,
			org.ID, unchecked, anna, now)
		for _, chat := range []string{"-1012", "-1011"} {
			if ok, err := presses.TestPress(ctx, delivery.TestPress{ConnectionID: tg, Destination: "DS0000000000T2",
				Message: "7", Chat: chat, Action: buttons.CommandAcknowledge, IdentitySpace: accountlinks.SpaceTelegram,
				ExternalID: "5001", Name: "bobtg"}); !ok || err != nil {
				t.Errorf("unchecked telegram %s/7: %v %v", chat, ok, err)
			}
		}
		if err := d.Pool.QueryRow(ctx, `SELECT string_agg(p.step, ',' ORDER BY p.id) FROM destination_test_presses p
			JOIN destination_test_runs r ON r.id = p.run_id WHERE r.public_id = 'DT0000000000T2'`).Scan(
			&steps); err != nil || steps != "new_alert,acknowledge" {
			t.Errorf("unchecked telegram steps %q %v", steps, err)
		}
		if n := id(`SELECT (SELECT count(*) FROM alert_groups) + (SELECT count(*) FROM timeline_entries)
			+ (SELECT count(*) FROM notes) + (SELECT count(*) FROM audit_log WHERE org_id = $1) - $2`, org.ID,
			audited); n != 2 {
			t.Errorf("the presses wrote %d rows outside the runs, besides the audit entries of two steps", n-2)
		}
		if strings.Count(logs.String(), `"event":"destination_test_press"`) != 8 {
			t.Errorf("logged %s", logs.String())
		}

		// Anna can already see the first post while the bot is still pressing its button.
		hold = make(chan struct{})
		release := sync.OnceFunc(func() { close(hold) })
		defer release()
		stepper.entered, stepper.hold = make(chan struct{}), hold
		created := make(chan error, 1)
		go func() {
			_, err := runs.Create(ctx, person, "DS0000000000D1", example, "")
			created <- err
		}()
		select {
		case err := <-created:
			t.Fatalf("creation finished before publication: %v", err)
		case <-stepper.entered:
		}
		stepper.mu.Lock()
		first := stepper.ins[len(stepper.ins)-1].Run
		stepper.mu.Unlock()
		human := press("DS0000000000D1", "post-en", buttons.CommandResolve, "u-anna", "anna.mm")
		human.StartingRun = first
		q := &pressDuringStart{Queries: destinationsdb.New(d.Pool)}
		q.before = func(arg destinationsdb.LockTestRunStartParams) {
			var free bool
			err := d.Pool.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1, hashtext($2))",
				arg.LockClass, arg.PublicID).Scan(&free)
			if err != nil || free || arg.PublicID != first {
				t.Errorf("no start lock for %s: %v, %v", first, free, err)
			}
			release()
		}
		other := destinations.NewTestPresses(org.ID, q, business, logger)
		ok, err = other.TestPress(ctx, human)
		release()
		if createErr := <-created; createErr != nil || !ok || err != nil {
			t.Fatalf("create: %v, concurrent press: %v %v", createErr, ok, err)
		}
		got, err = runs.Get(ctx, "DS0000000000D1", first)
		if err != nil || len(got.Presses) != 2 || got.Presses[1].Person != "anna" ||
			got.Presses[1].Step != messages.StepCreated {
			t.Errorf("presses on first post: %+v, %v", got.Presses, err)
		}
	})
}

// pressDuringStart lets the bot finish only after the human callback has missed the uncommitted run.
type pressDuringStart struct {
	*destinationsdb.Queries
	before func(destinationsdb.LockTestRunStartParams)
}

func (q *pressDuringStart) LockTestRunStart(ctx context.Context, arg destinationsdb.LockTestRunStartParams) error {
	q.before(arg)
	return q.Queries.LockTestRunStart(ctx, arg)
}

// Both boundaries of a draft test must reject a replacement, even if it
// reused the channel ID. A late success must never authorize recovery.
func TestIntegrationSlackDraftBinding(t *testing.T) {
	testDraftBinding(t, "slack")
}

func TestIntegrationBridgeDraftBinding(t *testing.T) {
	testDraftBinding(t, "bridge")
}

func testDraftBinding(t *testing.T, channel string) {
	t.Helper()
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		conn := config.Database{URL: logging.Secret(migrated.NewDatabase(t, s)), SSLMode: "disable"}
		d, err := db.Open(ctx, conn, conn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(d.Close)
		now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		if err := organization.Ensure(ctx, organization.NewStore(d.Pool), logging.New(&bytes.Buffer{}, logging.LevelInfo), now); err != nil {
			t.Fatal(err)
		}
		var ref profilesdb.CheckDraftReferencesParams
		if err := d.Pool.QueryRow(ctx, "SELECT id, version FROM organizations").Scan(&ref.OrgID, &ref.OrganizationVersion); err != nil {
			t.Fatal(err)
		}
		ref.Channel, ref.Chat, ref.Now, ref.Rules = channel, "C0ALERTS", now, []byte("{}")
		insertConnection := `INSERT INTO connections (org_id, public_id, type, name, slack_event_mode,
			slack_app_token_ciphertext, slack_app_token_key_id, slack_app_token_updated_at, bot_token_ciphertext,
			bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at, updated_at)
			VALUES ($1, 'CN0000000000S1', 'slack', 'workspace', 'socket', '\x01', 'k1', $2, '\x02', 'k1', $2, 1, 1, $2, $2)
			RETURNING id, version`
		insertDestination := `INSERT INTO destinations (org_id, public_id, type, name, connection_id,
			slack_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			VALUES ($1, 'DS0000000000S1', 'slack', 'alerts', $2, $3, '{}', 1, 1, 'healthy', $4, $4)
			RETURNING id, version`
		move := "UPDATE destinations SET slack_channel_id='C0OTHER', version=version+1 WHERE org_id=$1 AND id=$2"
		if channel == "bridge" {
			insertConnection = `INSERT INTO connections (org_id, public_id, type, name, bridge_base_url,
				bridge_event_delivery, bot_token_ciphertext, bot_token_key_id, bot_token_updated_at,
				limiter_limit, limiter_per_seconds, created_at, updated_at)
				VALUES ($1, 'CN0000000000B1', 'bridge', 'bridge', 'https://bridge.example.org', 'poll', '\x01', 'k1', $2, 1, 1, $2, $2)
				RETURNING id, version`
			insertDestination = `INSERT INTO destinations (org_id, public_id, type, name, connection_id,
				bridge_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
				VALUES ($1, 'DS0000000000B1', 'bridge', 'alerts', $2, $3, '{}', 1, 1, 'healthy', $4, $4)
				RETURNING id, version`
			move = "UPDATE destinations SET bridge_channel_id='C0OTHER', version=version+1 WHERE org_id=$1 AND id=$2"
		}
		if err := d.Pool.QueryRow(ctx, insertConnection, ref.OrgID, now).Scan(&ref.ConnectionID, &ref.ConnectionVersion); err != nil {
			t.Fatal(err)
		}
		if err := d.Pool.QueryRow(ctx, insertDestination, ref.OrgID, ref.ConnectionID, ref.Chat, now).Scan(&ref.DestinationID, &ref.DestinationVersion); err != nil {
			t.Fatal(err)
		}
		check := func(want bool) {
			t.Helper()
			ok, err := profilesdb.New(d.Pool).CheckDraftReferences(ctx, ref)
			if err != nil || ok != want {
				t.Fatalf("draft check = %t, want %t: %v", ok, want, err)
			}
			id, err := destinationsdb.New(d.Pool).LockTestBinding(ctx, destinationsdb.LockTestBindingParams{
				OrgID: ref.OrgID, DestinationID: ref.DestinationID, DestinationVersion: ref.DestinationVersion,
				ConnectionID: ref.ConnectionID, ConnectionVersion: ref.ConnectionVersion, Channel: ref.Channel, Chat: ref.Chat,
			})
			if want && (err != nil || id != ref.DestinationID) || !want && !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("recovery lock = %d, want match %t: %v", id, want, err)
			}
		}
		check(true)
		ref.Chat = "C0OTHER"
		check(false)
		ref.Chat = "C0ALERTS"
		if _, err := d.Pool.Exec(ctx, move, ref.OrgID, ref.DestinationID); err != nil {
			t.Fatal(err)
		}
		check(false)
		ref.Chat = "C0OTHER"
		check(false)
		ref.DestinationVersion++
		check(true)
		if _, err := d.Pool.Exec(ctx, "UPDATE connections SET version=version+1 WHERE org_id=$1 AND id=$2", ref.OrgID, ref.ConnectionID); err != nil {
			t.Fatal(err)
		}
		check(false)
		ref.ConnectionVersion++
		check(true)
	})
}
