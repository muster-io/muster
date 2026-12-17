// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	auditdb "github.com/muster-io/muster/internal/audit/dbgen"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations/dbgen"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
)

// fakeRuns are the runs in memory, with the Audit log entries their steps wrote, the row locks of the transactions
// open, and a transaction that fails left as it was before.
type fakeRuns struct {
	rows     map[string]*dbgen.GetDestinationTestRunRow
	dest     map[string]int64
	next     int64
	audit    []auditdb.InsertAuditEntryParams
	names    map[int64]string
	accounts map[int64]string
	route    *dbgen.GetTestRunRouteRow
	loud     []string
	fail     map[string]error
	locked   []string
	// absent are the Users outside the discussion group of every Telegram Destination, read absentReads times.
	absent      []int64
	absentReads int
	// deadlines are the deadlines of the transactions that inserted or locked a run, zero for none.
	deadlines []time.Time
	// presses are the presses recorded, and bot the username of the bot of every Destination's Connection.
	presses []dbgen.InsertDestinationTestPressParams
	bot     string
}

func newFakeRuns() *fakeRuns {
	return &fakeRuns{rows: map[string]*dbgen.GetDestinationTestRunRow{}, dest: map[string]int64{},
		names: map[int64]string{1: "Anna"}, accounts: map[int64]string{9: "ci"}, fail: map[string]error{},
		loud: mentions.Events}
}

func (f *fakeRuns) InTx(ctx context.Context, fn func(RunQueries) error) error {
	if err := cmp.Or(f.fail["InTx"], ctx.Err()); err != nil {
		return err
	}
	rows := make(map[string]dbgen.GetDestinationTestRunRow, len(f.rows))
	for id, r := range f.rows {
		rows[id] = *r
	}
	audited, held, pressed := len(f.audit), len(f.locked), len(f.presses)
	err := fn(f)
	f.locked = f.locked[:held]
	if err != nil {
		f.rows, f.audit, f.presses = map[string]*dbgen.GetDestinationTestRunRow{}, f.audit[:audited],
			f.presses[:pressed]
		for id, r := range rows {
			f.rows[id] = &r
		}
	}
	return err
}

func (f *fakeRuns) LockDestinationTestRun(ctx context.Context, arg dbgen.LockDestinationTestRunParams) (
	dbgen.LockDestinationTestRunRow, error) {
	row, err := f.GetDestinationTestRun(ctx, dbgen.GetDestinationTestRunParams(arg))
	if err != nil {
		return dbgen.LockDestinationTestRunRow{}, err
	}
	if slices.Contains(f.locked, arg.PublicID) {
		return dbgen.LockDestinationTestRunRow{}, &pgconn.PgError{Code: lockNotAvailable}
	}
	deadline, _ := ctx.Deadline()
	f.deadlines = append(f.deadlines, deadline)
	f.locked = append(f.locked, arg.PublicID)
	return dbgen.LockDestinationTestRunRow(row), nil
}

func (f *fakeRuns) LockTestRunStart(context.Context, dbgen.LockTestRunStartParams) error {
	return f.fail["LockStart"]
}

func (f *fakeRuns) InsertDestinationTestRun(ctx context.Context, arg dbgen.InsertDestinationTestRunParams) (int64,
	error) {
	if err := f.fail["Insert"]; err != nil {
		return 0, err
	}
	deadline, _ := ctx.Deadline()
	f.deadlines = append(f.deadlines, deadline)
	f.next++
	f.rows[arg.PublicID] = &dbgen.GetDestinationTestRunRow{ID: f.next, PublicID: arg.PublicID,
		CreatedByUserID: arg.UserID, CreatedByServiceAccountID: arg.ServiceAccountID, Source: arg.Source,
		SeverityLevel: arg.SeverityLevel, Results: []byte(`[]`), CreatedAt: arg.Now, LastStepAt: arg.Now}
	f.dest[arg.PublicID] = arg.DestinationID
	return f.next, nil
}

func (f *fakeRuns) GetDestinationTestRun(_ context.Context, arg dbgen.GetDestinationTestRunParams) (
	dbgen.GetDestinationTestRunRow, error) {
	if err := f.fail["Get"]; err != nil {
		return dbgen.GetDestinationTestRunRow{}, err
	}
	r, ok := f.rows[arg.PublicID]
	if !ok || arg.OrgID != 1 || f.dest[arg.PublicID] != arg.DestinationID {
		return dbgen.GetDestinationTestRunRow{}, pgx.ErrNoRows
	}
	return *r, nil
}

func (f *fakeRuns) RecordDestinationTestStep(ctx context.Context, arg dbgen.RecordDestinationTestStepParams) error {
	if err := cmp.Or(f.fail["Record"], ctx.Err()); err != nil {
		return err
	}
	for _, r := range f.rows {
		if r.ID == arg.ID && arg.OrgID == 1 {
			r.StepNumber, r.Results, r.MessageRef, r.LastStepAt = arg.StepNumber, arg.Results, arg.MessageRef, arg.Now
		}
	}
	return nil
}

func (f *fakeRuns) DeleteDestinationTestRun(_ context.Context, arg dbgen.DeleteDestinationTestRunParams) (int64,
	error) {
	if err := f.fail["Delete"]; err != nil {
		return 0, err
	}
	if _, ok := f.rows[arg.PublicID]; !ok || f.dest[arg.PublicID] != arg.DestinationID || arg.OrgID != 1 {
		return 0, nil
	}
	delete(f.rows, arg.PublicID)
	return 1, nil
}

func (f *fakeRuns) DeleteIdleDestinationTestRuns(_ context.Context, arg dbgen.DeleteIdleDestinationTestRunsParams) (
	[]dbgen.DeleteIdleDestinationTestRunsRow, error) {
	if err := f.fail["Expire"]; err != nil {
		return nil, err
	}
	var out []dbgen.DeleteIdleDestinationTestRunsRow
	for id, r := range f.rows {
		if !r.LastStepAt.After(arg.IdleBefore) {
			out = append(out, dbgen.DeleteIdleDestinationTestRunsRow{PublicID: id, DestinationPublicID: "DS"})
			delete(f.rows, id)
		}
	}
	return out, nil
}

func (f *fakeRuns) GetTestRunUser(_ context.Context, arg dbgen.GetTestRunUserParams) (dbgen.GetTestRunUserRow,
	error) {
	if err := f.fail["User"]; err != nil {
		return dbgen.GetTestRunUserRow{}, err
	}
	return dbgen.GetTestRunUserRow{Name: f.names[arg.UserID], Username: "anna.mm", Linked: true}, nil
}

func (f *fakeRuns) GetTestRunServiceAccount(_ context.Context, arg dbgen.GetTestRunServiceAccountParams) (string,
	error) {
	return f.accounts[arg.ID], nil
}

func (f *fakeRuns) GetTestRunRoute(context.Context, dbgen.GetTestRunRouteParams) (dbgen.GetTestRunRouteRow, error) {
	if err := f.fail["Route"]; err != nil {
		return dbgen.GetTestRunRouteRow{}, err
	}
	if f.route == nil {
		return dbgen.GetTestRunRouteRow{}, pgx.ErrNoRows
	}
	return *f.route, nil
}

func (f *fakeRuns) GetTestRunRouteLoudEvents(context.Context, dbgen.GetTestRunRouteLoudEventsParams) ([]string,
	error) {
	if err := f.fail["LoudEvents"]; err != nil {
		return nil, err
	}
	if f.loud == nil {
		return nil, pgx.ErrNoRows
	}
	return f.loud, nil
}

func (f *fakeRuns) GetTestRunAbsentUsers(_ context.Context, arg dbgen.GetTestRunAbsentUsersParams) ([]int64,
	error) {
	if err := f.fail["Absent"]; err != nil {
		return nil, err
	}
	if arg.OrgID != 1 {
		return nil, pgx.ErrNoRows
	}
	f.absentReads++
	return f.absent, nil
}

func (f *fakeRuns) GetTestRunBot(_ context.Context, arg dbgen.GetTestRunBotParams) (string, error) {
	if err := f.fail["Bot"]; err != nil || arg.OrgID != 1 {
		return "", cmp.Or(err, pgx.ErrNoRows)
	}
	return f.bot, nil
}

func (f *fakeRuns) InsertDestinationTestPress(_ context.Context, arg dbgen.InsertDestinationTestPressParams) error {
	if err := f.fail["Press"]; err != nil {
		return err
	}
	f.presses = append(f.presses, arg)
	return nil
}

func (f *fakeRuns) ListDestinationTestPresses(_ context.Context, arg dbgen.ListDestinationTestPressesParams) (
	[]dbgen.ListDestinationTestPressesRow, error) {
	if err := f.fail["Presses"]; err != nil {
		return nil, err
	}
	var out []dbgen.ListDestinationTestPressesRow
	for _, p := range f.presses {
		if p.RunID == arg.RunID && p.OrgID == arg.OrgID {
			r := dbgen.ListDestinationTestPressesRow{Step: p.Step, Action: p.Action, Person: p.Person,
				PressedAt: p.PressedAt}
			if p.UserID.Valid {
				r.UserPublicID, r.UserName = "SR0000000000A1", f.names[p.UserID.Int64]
			}
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeRuns) InsertAuditEntry(ctx context.Context, arg auditdb.InsertAuditEntryParams) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.audit = append(f.audit, arg)
	return nil
}

// fakeStepper answers each step with requests of the classes it is given, the next of classes first, else success,
// as sent unless unsent says it failed before anything left, runs during while it makes the step, and records what
// it was given.
type fakeStepper struct {
	classes [][]string
	err     error
	unsent  bool
	during  func()
	ins     []delivery.StepInput
	// states are the States the steps keep, the next first; an empty one keeps none.
	states []string
	// cancelled is whether the context of the last step was cancelled once during ran.
	cancelled bool
	// botPress and replyRef are the BotPress and the ReplyRef of every step, empty for none.
	botPress, replyRef string
	botPressedAt       time.Time
}

func (f *fakeStepper) Step(ctx context.Context, in delivery.StepInput) (delivery.StepOutcome, error) {
	f.ins = append(f.ins, in)
	if f.during != nil {
		during := f.during
		f.during = nil
		during()
	}
	f.cancelled = ctx.Err() != nil
	if f.err != nil {
		return delivery.StepOutcome{}, f.err
	}
	classes := []string{delivery.ClassNone}
	if len(f.classes) > 0 {
		classes, f.classes = f.classes[0], f.classes[1:]
	}
	out := delivery.StepOutcome{MessageRef: in.MessageRef, Buttons: []delivery.StepButton{{
		Message: delivery.ButtonOnRoot, Command: "acknowledge", Label: "Ack"}}, BotPress: f.botPress,
		ReplyRef: f.replyRef, BotPressedAt: f.botPressedAt}
	for _, c := range classes {
		st := delivery.TestStep{Name: delivery.RequestUpdate, ErrorClass: c}
		out.Requests, out.Sent = append(out.Requests, st), out.Sent || (delivery.Left(st) && !f.unsent)
	}
	if in.Step == messages.StepCreated && out.OK() {
		out.MessageRef = "post-1"
	}
	if len(f.states) > 0 {
		if f.states[0] != "" {
			out.State = []byte(f.states[0])
		}
		f.states = f.states[1:]
	}
	return out, nil
}

type runEnv struct {
	*testEnv
	runs    *fakeRuns
	stepper *fakeStepper
	tr      *TestRuns
	clock   *clock.Manual
}

func newRunEnv(t *testing.T) *runEnv {
	t.Helper()
	e := newTestEnv(t)
	c := clock.NewManual(t0)
	e.s.writer.Business = c
	e.samples.groups["AGAAAAAAAAAA21"].Route.Language = messages.LanguageRussian
	e.samples.groups["AGAAAAAAAAAA21"].SeverityLevel = "critical"
	runs, st := newFakeRuns(), &fakeStepper{}
	return &runEnv{testEnv: e, runs: runs, stepper: st, clock: c,
		tr: NewTestRuns(e.s, runs, map[string]delivery.Stepper{TypeMattermost: st})}
}

func (e *runEnv) step(t *testing.T, run string) TestRunStep {
	t.Helper()
	st, err := e.tr.Step(t.Context(), saver, "DSAAAAAAAAAAA1", run)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// TestTestRunCreate is C-42.FR-1 and AC-1 at the service: a run from the example starts as a row of the Organization
// with a DT public_id, its source, its Severity level — the source's when none is given — and its creator, and makes
// its first step at once: created, with the Destination, the source as the step leaves it and the line "Would
// mention:"; the result has the step and the next one, and the run expires an hour after its last step. The start and
// the step are logged; the step is recorded in the Audit log with the run and the step.
func TestTestRunCreate(t *testing.T) {
	e := newRunEnv(t)
	e.w.audit = nil
	e.s.writer.Mentions.(*fakeMentions).entries[1] = []mentions.EntryInput{{Target: mentions.EntryTarget{
		Kind: mentions.TargetGroup, Group: "devops"}, Events: []string{mentions.KindNewAlertGroup}}}
	run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^DT[0-9A-HJKMNP-TV-Z]{12}$`).MatchString(run.PublicID) || run.SeverityLevel != "warning" ||
		run.Source != (Source{Kind: SourceExample}) || run.NextStep != messages.StepNewAlert || len(run.Steps) != 1 ||
		!run.CreatedAt.Equal(t0) || !run.ExpiresAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("run %+v", run)
	}
	row := e.runs.rows[run.PublicID]
	if row.CreatedByUserID.Int64 != 1 || row.CreatedByServiceAccountID.Valid || row.StepNumber != 1 ||
		row.MessageRef.String != "post-1" || string(row.Source) != `{"kind":"example"}` {
		t.Errorf("row %+v", row)
	}
	in := e.stepper.ins[0]
	if in.Step != messages.StepCreated || in.Destination.ID != 1 || in.Destination.Buttons == nil ||
		in.Source.Status != messages.ColourFiring || len(in.Source.Alerts) != 1 || in.Source.SeverityLevel != "warning" ||
		in.WouldMention != "Would mention: devops" || in.People.Runner != "Anna" || in.MessageRef != "" {
		t.Errorf("input %+v", in)
	}
	st := run.Steps[0]
	if st.Name != messages.StepCreated || !st.OK() || st.WouldMention == nil || len(st.WouldMention.Entries) != 1 ||
		len(st.Buttons) != 1 || !st.MadeAt.Equal(t0) {
		t.Errorf("step %+v", st)
	}
	if len(e.runs.audit) != 1 || e.runs.audit[0].Action != ActionTested || len(e.w.audit) != 0 {
		t.Fatalf("audit %+v", e.runs.audit)
	}
	var details map[string]any
	_ = json.Unmarshal(e.runs.audit[0].Details, &details)
	if b, _ := json.Marshal(details); string(b) != `{"requests":[{"error_class":"none","name":"update"}],"run":"`+
		run.PublicID+`","step":"created"}` {
		t.Errorf("details %s", b)
	}
	for _, want := range []string{`"event":"destination_test_run_started"`, `"source":"example"`,
		`"severity_level":"warning"`, `"event":"destination_test_step_made"`, `"step":"created"`,
		`"requests":"update:none"`} {
		if !strings.Contains(e.log.String(), want) {
			t.Errorf("log has no %s: %s", want, e.log)
		}
	}
	got, err := e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", strings.ToLower(run.PublicID))
	if err != nil || got.PublicID != run.PublicID || len(got.Steps) != 1 || got.Steps[0].Name != messages.StepCreated ||
		got.NextStep != messages.StepNewAlert {
		t.Errorf("read %+v %v", got, err)
	}
}

// TestTestRunAllSteps is C-42.FR-2 and AC-1: the eight steps in their order, each a call, the Root message's id kept
// from the first; the run ends with the eighth, which deletes its row and logs its end, and a ninth call is
// ErrRunNotFound; every step that sent is in the Audit log.
func TestTestRunAllSteps(t *testing.T) {
	e := newRunEnv(t)
	run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceAlertGroup,
		AlertGroupID: "AGAAAAAAAAAA21"}, "info")
	if err != nil || run.SeverityLevel != "info" || run.Source.AlertGroupID != "AGAAAAAAAAAA21" {
		t.Fatalf("run %+v %v", run, err)
	}
	for _, step := range messages.TestRunSteps[1:] {
		e.clock.Advance(time.Minute)
		if st := e.step(t, run.PublicID); st.Name != step || !st.OK() || (st.WouldMention == nil) != !slices.Contains(
			[]string{messages.StepNewAlert, messages.StepReminder, messages.StepTakeover}, step) {
			t.Fatalf("%s: %+v", step, st)
		}
	}
	var steps []string
	for _, in := range e.stepper.ins {
		steps = append(steps, in.Step)
		if in.Step != messages.StepCreated && in.MessageRef != "post-1" {
			t.Errorf("%s without the root message %q", in.Step, in.MessageRef)
		}
		if in.Source.Route.Language != messages.LanguageRussian || in.Source.SeverityLevel != "info" {
			t.Errorf("%s: language %q, severity %q", in.Step, in.Source.Route.Language, in.Source.SeverityLevel)
		}
	}
	if !slices.Equal(steps, messages.TestRunSteps) {
		t.Errorf("steps %v", steps)
	}
	if len(e.runs.rows) != 0 || len(e.runs.audit) != 8 {
		t.Errorf("%d rows, %d audit entries", len(e.runs.rows), len(e.runs.audit))
	}
	if !strings.Contains(e.log.String(), `"reason":"completed"`) {
		t.Errorf("log %s", e.log)
	}
	if _, err := e.tr.Step(t.Context(), saver, "DSAAAAAAAAAAA1", run.PublicID); !errors.Is(err, ErrRunNotFound) ||
		!errors.Is(err, ErrNotFound) {
		t.Errorf("a ninth step: %v", err)
	}
	reminder := e.stepper.ins[3]
	if reminder.WouldMention != "Упомянуло бы: anna.mm" || reminder.Source.Owner != "Anna" {
		t.Errorf("reminder %q, owner %q", reminder.WouldMention, reminder.Source.Owner)
	}
}

// TestTestRunFailedStep is C-42.FR-3 and FR-10: a step that failed is kept as the run's last result and stops the run
// — the next call makes it again — and each step that sent is exactly one Audit log entry: the first step, the failed
// one, the one tried again; a limited one, and one that failed before anything left, send nothing and add none.
func TestTestRunFailedStep(t *testing.T) {
	e := newRunEnv(t)
	run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "critical")
	if err != nil {
		t.Fatal(err)
	}
	audited := func(want int) {
		t.Helper()
		if len(e.runs.audit) != want {
			t.Errorf("%d audit entries, want %d", len(e.runs.audit), want)
		}
	}
	audited(1)
	e.stepper.classes = [][]string{{delivery.ClassNone, "transient"}, {delivery.ClassLimited}}
	if st := e.step(t, run.PublicID); st.Name != messages.StepNewAlert || st.OK() {
		t.Fatalf("failed %+v", st)
	}
	audited(2)
	got, _ := e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", run.PublicID)
	if got.NextStep != messages.StepNewAlert || len(got.Steps) != 2 || got.Steps[1].OK() || !got.Steps[1].RootUpdated {
		t.Errorf("after a failure %+v", got)
	}
	if st := e.step(t, run.PublicID); st.Name != messages.StepNewAlert || st.Requests[0].ErrorClass != "limited" ||
		!st.RootUpdated {
		t.Errorf("limited %+v", st)
	}
	audited(2)
	e.stepper.classes, e.stepper.unsent = [][]string{{"transient"}}, true
	if st := e.step(t, run.PublicID); st.Name != messages.StepNewAlert || st.OK() {
		t.Errorf("unsent %+v", st)
	}
	audited(2)
	e.stepper.unsent = false
	if st := e.step(t, run.PublicID); st.Name != messages.StepNewAlert || !st.OK() {
		t.Errorf("tried again %+v", st)
	}
	audited(3)
	got, _ = e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", run.PublicID)
	if got.NextStep != messages.StepAcknowledge || len(got.Steps) != 2 || !got.Steps[1].OK() {
		t.Errorf("after the retry %+v", got)
	}
}

// TestTestRunState is C-42.FR-2 and FR-3 for the Steppers that keep something of their Root message between steps — a
// Bridge's thread_ref and edit window, an outgoing webhook's extracted values: each step is given the run, who makes
// it, its business time and the State the last step that succeeded kept; a failed step's State is not given to the
// step made again, and a step that keeps none keeps the run's, stored with its result.
func TestTestRunState(t *testing.T) {
	e := newRunEnv(t)
	e.stepper.states = []string{`{"n":1}`, `{"n":2}`, "", `{"n":4}`, ""}
	run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Minute)
	e.stepper.classes = [][]string{{"transient"}}
	if st := e.step(t, run.PublicID); st.OK() {
		t.Fatalf("failed %+v", st)
	}
	for range 3 {
		e.clock.Advance(time.Minute)
		if st := e.step(t, run.PublicID); !st.OK() {
			t.Fatalf("step %+v", st)
		}
	}
	var got []string
	for i, in := range e.stepper.ins {
		got = append(got, string(in.State))
		if in.Run != run.PublicID || in.Actor.Person.ID != saver.Actor.ID || in.Actor.Transport != saver.Transport ||
			!in.Now.Equal(t0.Add(time.Duration(i)*time.Minute)) {
			t.Errorf("step %d: run %q, actor %+v, now %v", i, in.Run, in.Actor, in.Now)
		}
	}
	if !slices.Equal(got, []string{"", `{"n":1}`, `{"n":1}`, `{"n":1}`, `{"n":4}`}) {
		t.Errorf("states given %q", got)
	}
	read, err := e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", run.PublicID)
	if err != nil || len(read.Steps) != 4 || string(read.Steps[3].State) != `{"n":4}` {
		t.Fatalf("read %+v %v", read, err)
	}
}

// TestTestRunConcurrentStep is C-42.FR-3 and FR-10 for a double click: a step called while another call makes a step
// of the same run finds the run locked, sends nothing and is ErrRunBusy; the first call sends once, records once and
// is audited once; a step of another run goes on meanwhile.
func TestTestRunConcurrentStep(t *testing.T) {
	e := newRunEnv(t)
	run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil {
		t.Fatal(err)
	}
	var second, third error
	e.stepper.during = func() {
		_, second = e.tr.Step(t.Context(), saver, "DSAAAAAAAAAAA1", run.PublicID)
		_, third = e.tr.Step(t.Context(), saver, "DSAAAAAAAAAAA1", other.PublicID)
	}
	sends, audited := len(e.stepper.ins), len(e.runs.audit)
	if st := e.step(t, run.PublicID); st.Name != messages.StepNewAlert || !st.OK() {
		t.Fatalf("the first call %+v", st)
	}
	if !errors.Is(second, ErrRunBusy) || third != nil {
		t.Errorf("the call at the same time: %v; the other run's: %v", second, third)
	}
	if n := len(e.stepper.ins) - sends; n != 2 {
		t.Errorf("%d steps sent, want the first call's and the other run's", n)
	}
	if n := len(e.runs.audit) - audited; n != 2 {
		t.Errorf("%d audit entries, want one per step sent", n)
	}
	got, _ := e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", run.PublicID)
	if got.NextStep != messages.StepAcknowledge || len(got.Steps) != 2 {
		t.Errorf("run %+v", got)
	}
}

// TestTestRunCancelledAfterSend is C-42.FR-3 and FR-10 when the client goes away once the step was sent: the send has
// the request's context, which is cancelled, while the step is still recorded and audited once, so that the next call
// makes the next step rather than sending this one again; a first step behaves the same.
func TestTestRunCancelledAfterSend(t *testing.T) {
	e := newRunEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	e.stepper.during = cancel
	run, err := e.tr.Create(ctx, saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil || !e.stepper.cancelled || len(e.runs.audit) != 1 || run.NextStep != messages.StepNewAlert {
		t.Fatalf("create %+v %v, cancelled %v, %d audit entries", run, err, e.stepper.cancelled, len(e.runs.audit))
	}
	ctx, cancel = context.WithCancel(t.Context())
	e.stepper.during = cancel
	st, err := e.tr.Step(ctx, saver, "DSAAAAAAAAAAA1", run.PublicID)
	if err != nil || st.Name != messages.StepNewAlert || !st.OK() || !e.stepper.cancelled {
		t.Fatalf("step %+v %v, cancelled %v", st, err, e.stepper.cancelled)
	}
	got, _ := e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", run.PublicID)
	if got.NextStep != messages.StepAcknowledge || len(e.runs.audit) != 2 {
		t.Errorf("next %s, %d audit entries", got.NextStep, len(e.runs.audit))
	}
	if next := e.step(t, run.PublicID); next.Name != messages.StepAcknowledge || len(e.runs.audit) != 3 {
		t.Errorf("the next call %s, %d audit entries", next.Name, len(e.runs.audit))
	}
}

// TestTestRunTimeouts: the transaction of a step, which the request does not cancel, still ends within
// testRunTxTimeout — two requests of the interactive budget and a margin — when the request has no deadline, and the
// end of a Broken state after it within testRunAfterTimeout.
func TestTestRunTimeouts(t *testing.T) {
	e := newRunEnv(t)
	e.store.rows[0].Health = "broken"
	var healed time.Time
	e.s.writer.Healthy = func(ctx context.Context, _ int64) error {
		healed, _ = ctx.Deadline()
		return nil
	}
	start := time.Now()
	run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil {
		t.Fatal(err)
	}
	e.step(t, run.PublicID)
	if testRunTxTimeout != 2*delivery.InteractiveBudget+10*time.Second || len(e.runs.deadlines) != 2 {
		t.Fatalf("timeout %v, %d deadlines", testRunTxTimeout, len(e.runs.deadlines))
	}
	for i, d := range append(e.runs.deadlines, healed) {
		limit := testRunTxTimeout
		if i == 2 {
			limit = testRunAfterTimeout
		}
		if d.IsZero() || d.Before(start) || d.After(time.Now().Add(limit)) {
			t.Errorf("deadline %d: %v, want within %v", i, d, limit)
		}
	}
}

// TestTestRunCreateRollsBack is C-42.FR-1: a first step that fails inside Muster leaves no run and no audit entry.
func TestTestRunCreateRollsBack(t *testing.T) {
	e := newRunEnv(t)
	e.stepper.err = errBoom
	if _, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, ""); !errors.Is(err,
		errBoom) {
		t.Fatalf("create %v", err)
	}
	if len(e.runs.rows) != 0 || len(e.runs.audit) != 0 || strings.Contains(e.log.String(), "run_started") {
		t.Errorf("%d rows, %d audit entries; log %s", len(e.runs.rows), len(e.runs.audit), e.log)
	}
}

// TestTestRunLoudness is C-42.FR-2 and FR-4 with C-36.FR-2, FR-3: on a Route whose Loud events leave out
// new_alert_group, created is Quiet and would mention nobody, while new_alert, which new_alerts governs, stays Loud;
// a Route that is gone keeps every Loud event.
func TestTestRunLoudness(t *testing.T) {
	e := newRunEnv(t)
	e.s.writer.Mentions.(*fakeMentions).entries[1] = []mentions.EntryInput{{Target: mentions.EntryTarget{
		Kind: mentions.TargetGroup, Group: "devops"}}}
	e.runs.route = &dbgen.GetTestRunRouteRow{Language: messages.LanguageEnglish,
		LoudEvents: []string{mentions.KindNewAlerts}}
	run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil {
		t.Fatal(err)
	}
	st := e.step(t, run.PublicID)
	if run.Steps[0].WouldMention != nil || e.stepper.ins[0].WouldMention != "" || st.WouldMention == nil ||
		e.stepper.ins[1].WouldMention != "Would mention: devops" {
		t.Errorf("created %+v / %q, new alert %+v / %q", run.Steps[0].WouldMention, e.stepper.ins[0].WouldMention,
			st.WouldMention, e.stepper.ins[1].WouldMention)
	}
	// An Alert Group's own Route decides; one that is gone keeps the table of L1.
	e.runs.loud = nil
	ag, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceAlertGroup,
		AlertGroupID: "AGAAAAAAAAAA21"}, "")
	if err != nil || ag.Steps[0].WouldMention == nil {
		t.Errorf("alert group of a gone route %+v %v", ag, err)
	}
	e.runs.fail["LoudEvents"] = errBoom
	if _, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceAlertGroup,
		AlertGroupID: "AGAAAAAAAAAA21"}, ""); !errors.Is(err, errBoom) {
		t.Errorf("failed loud events %v", err)
	}
}

// TestTestRunDiscussionGroup is C-42.FR-4 and AC-4 for a Telegram Destination, whose Stepper the registry has like
// Mattermost's: the people its last check saw outside the discussion group are read for each Loud step whose Mentions
// stand in its Thread reply — New Alert, the Reminder, the Takeover — and never for created or a Quiet step, nor for a
// Mattermost Destination; the Owner among them would be mentioned by nobody, not_in_discussion_group; a failed read
// fails the step, and a Destination deleted since the step read it makes the step ErrNotFound with nothing sent.
func TestTestRunDiscussionGroup(t *testing.T) {
	e := newRunEnv(t)
	e.tr.steppers[TypeTelegram] = e.stepper
	e.runs.absent = []int64{1}
	mm, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil {
		t.Fatal(err)
	}
	if st := e.step(t, mm.PublicID); st.Name != messages.StepNewAlert || e.runs.absentReads != 0 {
		t.Errorf("a step of a mattermost destination read the discussion group: %d", e.runs.absentReads)
	}
	run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA2", Source{Kind: SourceExample}, "")
	if err != nil || e.runs.absentReads != 0 {
		t.Fatalf("created %+v %v, %d reads", run, err, e.runs.absentReads)
	}
	var steps []TestRunStep
	for range 3 {
		st, err := e.tr.Step(t.Context(), saver, "DSAAAAAAAAAAA2", run.PublicID)
		if err != nil {
			t.Fatal(err)
		}
		steps = append(steps, st)
	}
	reminder := steps[2]
	if e.runs.absentReads != 2 || steps[1].WouldMention != nil || reminder.Name != messages.StepReminder ||
		len(reminder.WouldMention.Entries) != 1 || reminder.WouldMention.Entries[0] != (WouldMentionEntry{
		Kind: WouldOwner, Name: "anna.mm", Reason: ReasonNotInDiscussionGroup}) ||
		e.stepper.ins[len(e.stepper.ins)-1].WouldMention != "" {
		t.Errorf("%d reads, reminder %+v, input %+v", e.runs.absentReads, reminder.WouldMention,
			e.stepper.ins[len(e.stepper.ins)-1])
	}
	e.runs.fail["Absent"] = errBoom
	if _, err := e.tr.Step(t.Context(), saver, "DSAAAAAAAAAAA2", run.PublicID); !errors.Is(err, errBoom) {
		t.Errorf("a failed read: %v", err)
	}
	// The Destination is deleted after the step read it: the step is ErrNotFound, as the next call's read is, and sends
	// nothing.
	e.runs.fail["Absent"] = pgx.ErrNoRows
	sends := len(e.stepper.ins)
	if _, err := e.tr.Step(t.Context(), saver, "DSAAAAAAAAAAA2", run.PublicID); !errors.Is(err, ErrNotFound) ||
		len(e.stepper.ins) != sends {
		t.Errorf("a deleted destination: %v, %d sends", err, len(e.stepper.ins)-sends)
	}
}

// TestTestRunExpiry is C-42.FR-1 and AC-5: a run that made no step for an hour on the business clock is deleted by the
// next step, read or new run that finds it, and logged as expired; its step is then ErrRunNotFound.
func TestTestRunExpiry(t *testing.T) {
	e := newRunEnv(t)
	run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(59 * time.Minute)
	if _, err := e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", run.PublicID); err != nil {
		t.Fatalf("read before the timeout: %v", err)
	}
	e.clock.Advance(2 * time.Minute)
	if _, err := e.tr.Step(t.Context(), saver, "DSAAAAAAAAAAA1", run.PublicID); !errors.Is(err, ErrRunNotFound) {
		t.Errorf("a step after the timeout: %v", err)
	}
	if len(e.runs.rows) != 0 || !strings.Contains(e.log.String(), `"reason":"expired"`) || len(e.stepper.ins) != 1 {
		t.Errorf("%d rows, %d steps; log %s", len(e.runs.rows), len(e.stepper.ins), e.log)
	}
	// A new run of the Destination ends the idle ones too.
	old, _ := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	e.clock.Advance(time.Hour)
	if _, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.runs.rows[old.PublicID]; ok || len(e.runs.rows) != 1 {
		t.Errorf("rows %v", e.runs.rows)
	}
}

// TestTestRunEnd is C-42.FR-1: ending a run deletes it, logs it and records nothing in the Audit log; an ended, unknown
// or malformed run, and a run of another Destination, are ErrRunNotFound.
func TestTestRunEnd(t *testing.T) {
	e := newRunEnv(t)
	run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil {
		t.Fatal(err)
	}
	audited := len(e.runs.audit)
	if err := e.tr.End(t.Context(), "DSAAAAAAAAAAA1", run.PublicID); err != nil {
		t.Fatal(err)
	}
	if len(e.runs.rows) != 0 || len(e.runs.audit) != audited || !strings.Contains(e.log.String(), `"reason":"ended"`) {
		t.Errorf("%d rows, %d audit entries", len(e.runs.rows), len(e.runs.audit))
	}
	other, _ := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	for name, f := range map[string]func() error{
		"end again": func() error { return e.tr.End(t.Context(), "DSAAAAAAAAAAA1", run.PublicID) },
		"malformed": func() error { return e.tr.End(t.Context(), "DSAAAAAAAAAAA1", "DS0000000000A1") },
		"read malformed": func() error {
			_, err := e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", "x")
			return err
		},
		"read another destination's": func() error {
			_, err := e.tr.Get(t.Context(), "DSAAAAAAAAAAA2", other.PublicID)
			return err
		},
		"end another destination's": func() error { return e.tr.End(t.Context(), "DSAAAAAAAAAAA3", other.PublicID) },
	} {
		if err := f(); !errors.Is(err, ErrRunNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, f := range map[string]func() error{
		"read of an unknown destination": func() error {
			_, err := e.tr.Get(t.Context(), "DSAAAAAAAAAAA9", other.PublicID)
			return err
		},
		"end of an unknown destination": func() error { return e.tr.End(t.Context(), "DSAAAAAAAAAAA9", other.PublicID) },
	} {
		if err := f(); !errors.Is(err, ErrNotFound) || errors.Is(err, ErrRunNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestTestRunsShareNothing is C-42.FR-1: two runs of one Destination, of two people, go on at once, each with its own
// steps and creator.
func TestTestRunsShareNothing(t *testing.T) {
	e := newRunEnv(t)
	e.runs.names[2] = "Boris"
	boris := Requester{Actor: audit.User(2, "USAAAAAAAAAAA2"), Transport: audit.TransportAPI}
	a, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.tr.Create(t.Context(), boris, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "info")
	if err != nil || a.PublicID == b.PublicID {
		t.Fatalf("runs %+v %+v %v", a, b, err)
	}
	e.step(t, a.PublicID)
	e.step(t, a.PublicID)
	ga, _ := e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", a.PublicID)
	gb, _ := e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", b.PublicID)
	if ga.NextStep != messages.StepReminder || gb.NextStep != messages.StepNewAlert || gb.SeverityLevel != "info" {
		t.Errorf("a %s, b %s %s", ga.NextStep, gb.NextStep, gb.SeverityLevel)
	}
	if st := e.step(t, b.PublicID); st.Name != messages.StepNewAlert || e.stepper.ins[len(e.stepper.ins)-1].
		People.Runner != "Boris" {
		t.Errorf("b's step %+v", st)
	}
}

// TestTestRunServiceAccount is C-42.FR-2 and AC-8 for a Service account: its run is created by it and its steps
// acknowledge and take over as the example people, whom the Reminder would not mention.
func TestTestRunServiceAccount(t *testing.T) {
	e := newRunEnv(t)
	ci := Requester{Actor: audit.ServiceAccount(9, "SAAAAAAAAAAAA9"), Transport: audit.TransportAPI}
	run, err := e.tr.Create(t.Context(), ci, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil {
		t.Fatal(err)
	}
	if row := e.runs.rows[run.PublicID]; row.CreatedByServiceAccountID.Int64 != 9 || row.CreatedByUserID.Valid {
		t.Errorf("row %+v", row)
	}
	for range 3 {
		e.step(t, run.PublicID)
	}
	ack, reminder := e.stepper.ins[2], e.stepper.ins[3]
	if ack.Source.Owner != "Example person" || !ack.People.ServiceAccount || ack.People.Runner != "ci" ||
		reminder.WouldMention != "" {
		t.Errorf("acknowledge %+v, reminder %q", ack.People, reminder.WouldMention)
	}
	got, _ := e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", run.PublicID)
	if w := got.Steps[3].WouldMention; w == nil || len(w.Entries) != 1 || w.Entries[0].Reason != ReasonExamplePerson ||
		w.Entries[0].Name != "Example person" {
		t.Errorf("would mention %+v", w)
	}
	// The example of a Destination whose first Route is in Russian names the example people in Russian, also where the
	// Reminder would mention the Owner.
	e.runs.route = &dbgen.GetTestRunRouteRow{Language: messages.LanguageRussian, LoudEvents: mentions.Events}
	ru, err := e.tr.Create(t.Context(), ci, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		e.step(t, ru.PublicID)
	}
	got, _ = e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", ru.PublicID)
	if w := got.Steps[3].WouldMention; w == nil || len(w.Entries) != 1 || w.Entries[0].Name != "Пример человека" ||
		e.stepper.ins[len(e.stepper.ins)-2].Source.Owner != "Пример человека" {
		t.Errorf("russian would mention %+v", w)
	}
}

// TestTestRunLanguage is C-42.FR-11: the example takes the language of the first Route, by name, that names the
// Destination; an Alert Group keeps its Route's; an example of a Destination no Route names keeps the Default route's.
func TestTestRunLanguage(t *testing.T) {
	e := newRunEnv(t)
	e.runs.route = &dbgen.GetTestRunRouteRow{Language: messages.LanguageRussian, LoudEvents: mentions.Events}
	if _, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, ""); err != nil {
		t.Fatal(err)
	}
	e.runs.route = nil
	if _, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, ""); err != nil {
		t.Fatal(err)
	}
	if got := []string{e.stepper.ins[0].Source.Route.Language, e.stepper.ins[1].Source.Route.Language}; got[0] !=
		messages.LanguageRussian || got[1] != "" {
		t.Errorf("languages %v", got)
	}
	e.runs.fail["Route"] = errBoom
	if _, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, ""); !errors.Is(err,
		errBoom) {
		t.Errorf("failed route %v", err)
	}
}

// TestTestRunBroken is C-42.FR-3 with C-16.FR-7: a first step that succeeds on a Broken Destination ends its Broken
// state; a failed one changes nothing.
func TestTestRunBroken(t *testing.T) {
	e := newRunEnv(t)
	e.store.rows[0].Health = "broken"
	e.stepper.classes = [][]string{{"fatal"}}
	run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil || len(*e.healed) != 0 || run.NextStep != messages.StepCreated {
		t.Fatalf("failed first step: %+v %v, healed %v", run, err, *e.healed)
	}
	if st := e.step(t, run.PublicID); !st.OK() || !slices.Equal(*e.healed, []int64{1}) {
		t.Errorf("first step again %+v, healed %v", st, *e.healed)
	}
	if e.step(t, run.PublicID); len(*e.healed) != 1 {
		t.Errorf("a later step healed %v", *e.healed)
	}
}

// TestTestRunRefusals: a type without a Stepper is ErrNoTester, an unknown Destination ErrNotFound, a Severity level
// that is none and an Alert Group of no Route of the Destination a FieldError, and the failures of the store, the
// stepper and the samples errors; nothing is written for a refusal.
func TestTestRunRefusals(t *testing.T) {
	e := newRunEnv(t)
	cases := map[string]struct {
		dest     string
		src      Source
		severity string
		check    func(error) bool
	}{
		"telegram": {"DSAAAAAAAAAAA2", Source{Kind: SourceExample}, "",
			func(err error) bool { return errors.Is(err, ErrNoTester) }},
		"unknown": {"DSAAAAAAAAAAA9", Source{Kind: SourceExample}, "",
			func(err error) bool { return errors.Is(err, ErrNotFound) }},
		"severity": {"DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "urgent", func(err error) bool {
			var fe *FieldError
			return errors.As(err, &fe) && fe.Pointer == pointerSeverity && fe.Code == CodeInvalidFormat
		}},
		"other route": {"DSAAAAAAAAAAA1", Source{Kind: SourceAlertGroup, AlertGroupID: "AGAAAAAAAAAA22"}, "",
			func(err error) bool {
				var fe *FieldError
				return errors.As(err, &fe) && fe.Pointer == pointerSourceGroup
			}},
	}
	for name, c := range cases {
		if _, err := e.tr.Create(t.Context(), saver, c.dest, c.src, c.severity); !c.check(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(e.runs.rows) != 0 || len(e.stepper.ins) != 0 {
		t.Fatalf("a refusal wrote %d rows, %d steps", len(e.runs.rows), len(e.stepper.ins))
	}
	if _, err := e.tr.Step(t.Context(), saver, "DSAAAAAAAAAAA2", "DT0000000000A1"); !errors.Is(err, ErrNoTester) {
		t.Errorf("step of a telegram run: %v", err)
	}
	for _, f := range []string{"InTx", "Insert", "Expire", "LockStart"} {
		e.runs.fail[f] = errBoom
		if _, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, ""); !errors.Is(err,
			errBoom) {
			t.Errorf("failed %s: %v", f, err)
		}
		delete(e.runs.fail, f)
	}
	run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"Get", "Record", "User"} {
		e.runs.fail[f] = errBoom
		if _, err := e.tr.Step(t.Context(), saver, "DSAAAAAAAAAAA1", run.PublicID); !errors.Is(err, errBoom) {
			t.Errorf("failed %s: %v", f, err)
		}
		delete(e.runs.fail, f)
	}
	e.runs.fail["Delete"] = errBoom
	if err := e.tr.End(t.Context(), "DSAAAAAAAAAAA1", run.PublicID); !errors.Is(err, errBoom) {
		t.Errorf("failed end: %v", err)
	}
	delete(e.runs.fail, "Delete")
	e.stepper.err = errBoom
	if _, err := e.tr.Step(t.Context(), saver, "DSAAAAAAAAAAA1", run.PublicID); !errors.Is(err, errBoom) {
		t.Errorf("failed stepper: %v", err)
	}
	e.stepper.err = nil
	// The source's Alert Group is gone: the run cannot go on.
	gone, _ := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceAlertGroup,
		AlertGroupID: "AGAAAAAAAAAA21"}, "")
	delete(e.samples.groups, "AGAAAAAAAAAA21")
	if _, err := e.tr.Step(t.Context(), saver, "DSAAAAAAAAAAA1", gone.PublicID); !errors.Is(err, ErrRunNotFound) {
		t.Errorf("gone source: %v", err)
	}
	e.samples.err = errBoom
	if _, err := e.tr.Step(t.Context(), saver, "DSAAAAAAAAAAA1", run.PublicID); !errors.Is(err, errBoom) {
		t.Errorf("failed samples: %v", err)
	}
	e.samples.err = nil
	e.s.writer.Samples = nil
	if _, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, ""); err == nil {
		t.Error("a run without samples")
	}
}

// TestRunOfRow: a row whose source or results are not JSON cannot be read.
func TestRunOfRow(t *testing.T) {
	if _, err := runOf(dbgen.GetDestinationTestRunRow{Source: []byte(`x`), Results: []byte(`[]`)}, "DS"); err == nil {
		t.Error("a bad source was read")
	}
	if _, err := runOf(dbgen.GetDestinationTestRunRow{Source: []byte(`{}`), Results: []byte(`x`)}, "DS"); err == nil {
		t.Error("bad results were read")
	}
	if got := (run{}).view(); got.Steps == nil || got.Presses == nil || got.NextStep != messages.StepCreated {
		t.Errorf("view %+v", got)
	}
	if err := (pgRunStore{db: nil}).InTx(t.Context(), func(RunQueries) error { return nil }); !errors.Is(err,
		errNoTransactions) {
		t.Errorf("no transactions %v", err)
	}
}

// TestTestRunPresses is C-42.FR-5 at the service: the bot's own press that a step reports reaching Muster is recorded
// on the run in the step's transaction — by the bot of the Destination's Connection, its username, else "bot", with the
// step and the Command — logged once the step is made, and the run's read lists it with the presses recorded since, in
// order, with the User of a linked one; a step keeps the id of its Thread reply for the presses on its buttons; a step
// whose bot cannot be read or whose press cannot be written records nothing, and a read whose presses cannot be read
// fails.
func TestTestRunPresses(t *testing.T) {
	e := newRunEnv(t)
	e.runs.bot = "muster-bot"
	e.stepper.botPress, e.stepper.replyRef = buttons.CommandAcknowledge, "reply-1"
	e.stepper.botPressedAt = t0.Add(2 * time.Second)
	run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, "")
	bot := TestRunPress{Person: "muster-bot", Action: buttons.CommandAcknowledge, Step: messages.StepCreated,
		PressedAt: e.stepper.botPressedAt}
	if err != nil || len(run.Presses) != 1 || run.Presses[0] != bot {
		t.Fatalf("run %+v %v", run.Presses, err)
	}
	row := e.runs.rows[run.PublicID]
	if p := e.runs.presses[0]; p.RunID != row.ID || p.OrgID != 1 || p.UserID.Valid ||
		!strings.Contains(string(row.Results), `"reply_ref":"reply-1"`) {
		t.Errorf("press %+v, results %s", p, row.Results)
	}
	if !strings.Contains(e.log.String(), `"event":"destination_test_press","destination":"DSAAAAAAAAAAA1","run":"`+
		run.PublicID+`","step":"created","action":"acknowledge"`) {
		t.Errorf("log %s", e.log)
	}
	e.runs.presses = append(e.runs.presses, dbgen.InsertDestinationTestPressParams{OrgID: 1, RunID: row.ID,
		Step: messages.StepCreated, Action: buttons.CommandResolve, Person: "anna", UserID: pgtype.Int8{Int64: 1,
			Valid: true}, PressedAt: t0.Add(time.Minute)})
	e.stepper.botPress = ""
	e.clock.Advance(2 * time.Minute)
	e.step(t, run.PublicID)
	got, err := e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", run.PublicID)
	if err != nil || len(got.Presses) != 2 || got.Presses[0] != bot || got.Presses[1].Person != "anna" ||
		got.Presses[1].User == nil || *got.Presses[1].User != (UserRef{PublicID: "SR0000000000A1", Name: "Anna",
		Login: "anna"}) || got.Presses[1].Action != buttons.CommandResolve {
		t.Errorf("read %+v %v", got.Presses, err)
	}
	e.runs.bot, e.stepper.botPress = "", buttons.CommandResolve
	if run, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, ""); err != nil ||
		len(run.Presses) != 1 || run.Presses[0].Person != "bot" || run.Presses[0].Action != buttons.CommandResolve {
		t.Errorf("a bot without a username %+v %v", run.Presses, err)
	}
	runs, presses := len(e.runs.rows), len(e.runs.presses)
	for _, fail := range []string{"Bot", "Press"} {
		e.runs.fail[fail] = errors.New("down")
		if _, err := e.tr.Create(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}, ""); err == nil ||
			len(e.runs.rows) != runs || len(e.runs.presses) != presses {
			t.Errorf("%s failed: %v, %d runs, %d presses", fail, err, len(e.runs.rows), len(e.runs.presses))
		}
		delete(e.runs.fail, fail)
	}
	e.runs.fail["Presses"] = errors.New("down")
	if _, err := e.tr.Get(t.Context(), "DSAAAAAAAAAAA1", run.PublicID); err == nil {
		t.Error("a read without its presses")
	}
}
