// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/publicid"
)

// The step-by-step test of a Destination (C-42.FR-1 to FR-6, FR-10, FR-11): a run is a row of the Organization, so that
// any replica makes its next step; its eight steps go one call at a time, each through the Destination type's
// Stepper and the interactive path, and each that sends is recorded in the Audit log as destination.tested. A run
// ends when its last step is made, when a person ends it, or once it has made no step for TestRunIdleTimeout on the
// business clock: the next step, read or new run that finds it so deletes it — lazily, with no Leader task (ADR-0007)
// — and its Test messages stay in the Destination. A run writes nothing outside its row: no Alert Group, delivery or
// Timeline entry.

// TestRunIdleTimeout is destination_test.idle_timeout: how long a run lives without a step, on the business clock.
const TestRunIdleTimeout = time.Hour

// ErrRunNotFound is a run that does not exist, ended, expired or is of another Destination: the API answers 404.
var ErrRunNotFound = fmt.Errorf("no such test run: %w", ErrNotFound)

// ErrRunBusy is a step of a run that another call is making: this call sent nothing, and the API answers 409.
var ErrRunBusy = errors.New("another call is making a step of this test run")

// lockNotAvailable is the SQLSTATE of a row lock that NOWAIT did not get.
const lockNotAvailable = "55P03"

// testRunTxTimeout bounds the transaction of a step, which the request does not cancel: the two requests a step makes
// at most, each within delivery.interactive_budget, and a margin for the reads and writes around them.
// testRunAfterTimeout bounds what follows its commit, the end of a Broken state.
const (
	testRunTxTimeout    = 2*delivery.InteractiveBudget + 10*time.Second
	testRunAfterTimeout = 10 * time.Second
)

// The reasons a run ends (destination_test_run_ended).
const (
	runCompleted = "completed"
	runEnded     = "ended"
	runExpired   = "expired"
)

// pointerSeverity is the JSON pointer of the Severity level of a run.
const pointerSeverity = "/severity_level"

// severityLevels are the Severity levels a run takes (SeverityLevel).
var severityLevels = []string{"critical", "warning", "info"}

// RunQueries are the queries of the runs, inside one transaction with its Audit log entry.
type RunQueries interface {
	LockTestRunStart(ctx context.Context, arg dbgen.LockTestRunStartParams) error
	InsertDestinationTestRun(ctx context.Context, arg dbgen.InsertDestinationTestRunParams) (int64, error)
	GetDestinationTestRun(ctx context.Context, arg dbgen.GetDestinationTestRunParams) (dbgen.GetDestinationTestRunRow,
		error)
	LockDestinationTestRun(ctx context.Context, arg dbgen.LockDestinationTestRunParams) (
		dbgen.LockDestinationTestRunRow, error)
	RecordDestinationTestStep(ctx context.Context, arg dbgen.RecordDestinationTestStepParams) error
	DeleteDestinationTestRun(ctx context.Context, arg dbgen.DeleteDestinationTestRunParams) (int64, error)
	DeleteIdleDestinationTestRuns(ctx context.Context, arg dbgen.DeleteIdleDestinationTestRunsParams) (
		[]dbgen.DeleteIdleDestinationTestRunsRow, error)
	GetTestRunUser(ctx context.Context, arg dbgen.GetTestRunUserParams) (dbgen.GetTestRunUserRow, error)
	GetTestRunServiceAccount(ctx context.Context, arg dbgen.GetTestRunServiceAccountParams) (string, error)
	GetTestRunRoute(ctx context.Context, arg dbgen.GetTestRunRouteParams) (dbgen.GetTestRunRouteRow, error)
	GetTestRunRouteLoudEvents(ctx context.Context, arg dbgen.GetTestRunRouteLoudEventsParams) ([]string, error)
	GetTestRunAbsentUsers(ctx context.Context, arg dbgen.GetTestRunAbsentUsersParams) ([]int64, error)
	GetTestRunBot(ctx context.Context, arg dbgen.GetTestRunBotParams) (string, error)
	InsertDestinationTestPress(ctx context.Context, arg dbgen.InsertDestinationTestPressParams) error
	ListDestinationTestPresses(ctx context.Context, arg dbgen.ListDestinationTestPressesParams) (
		[]dbgen.ListDestinationTestPressesRow, error)
	audit.Store
}

// RunStore runs the queries of a run in one transaction.
type RunStore interface {
	InTx(ctx context.Context, f func(RunQueries) error) error
}

// NewRunStore is the RunStore over db, the main pool, which begins its transactions.
func NewRunStore(db dbgen.DBTX) RunStore { return pgRunStore{db: db} }

type pgRunStore struct {
	db dbgen.DBTX
}

// beginner begins a transaction, as a pool does.
type beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// errNoTransactions is a RunStore over a database that cannot begin a transaction.
var errNoTransactions = errors.New("the database of the test runs begins no transactions")

func (s pgRunStore) InTx(ctx context.Context, f func(RunQueries) error) error {
	b, ok := s.db.(beginner)
	if !ok {
		return errNoTransactions
	}
	return pgx.BeginFunc(ctx, b, func(tx pgx.Tx) error {
		return f(txQueries{Queries: dbgen.New(tx), Store: audit.NewStore(tx), tx: tx})
	})
}

// TestRuns are the step-by-step tests of the Destinations of the Service: its Destinations, sources, Audit log,
// business clock and log, the store of the runs, and the Stepper of each Destination type that has one in this build.
type TestRuns struct {
	s        *Service
	store    RunStore
	steppers map[string]delivery.Stepper
}

// NewTestRuns are the runs of the Destinations of s, stored in store, made by steppers by Destination type.
func NewTestRuns(s *Service, store RunStore, steppers map[string]delivery.Stepper) *TestRuns {
	return &TestRuns{s: s, store: store, steppers: steppers}
}

// TestRun is a run as a read gives it (DestinationTestRun): its public_id, source and Severity level, the steps made —
// and the step last tried when it failed — the step the next call makes, the presses on its Test messages that
// reached Muster, in order (C-42.FR-5), and when it started and when it expires.
type TestRun struct {
	PublicID      string
	Source        Source
	SeverityLevel string
	Steps         []TestRunStep
	NextStep      string
	Presses       []TestRunPress
	CreatedAt     time.Time
	ExpiresAt     time.Time
}

// TestRunStep is a step made or tried (DestinationTestStepResult): its name, its requests masked, whom it would
// mention — nil for a Quiet step — the buttons the Test message shows after it, and when it was made, on the business
// clock. It is stored as JSON in the run's results, with State, what the Destination type's Stepper keeps after it for
// the next step (delivery.StepOutcome.State), and ReplyRef, the identifier of the Thread reply it posted, by which a
// press on that reply's buttons finds the run (C-42.FR-5). RootUpdated remembers a successful edit while the
// Thread reply still needs a retry. None of these fields is exposed by the API.
type TestRunStep struct {
	Name         string                `json:"name"`
	Requests     []delivery.TestStep   `json:"requests"`
	WouldMention *WouldMention         `json:"would_mention"`
	Buttons      []delivery.StepButton `json:"buttons"`
	MadeAt       time.Time             `json:"made_at"`
	State        json.RawMessage       `json:"state,omitempty"`
	ReplyRef     string                `json:"reply_ref,omitempty"`
	RootUpdated  bool                  `json:"root_updated,omitempty"`
}

// OK reports whether the step succeeded.
func (st TestRunStep) OK() bool { return delivery.StepOutcome{Requests: st.Requests}.OK() }

// storedSource is the source of a run as its row keeps it: a run renders with the layout of its source's Route, never an
// unsaved one, so it keeps no Layout or RouteID.
type storedSource struct {
	Kind         string `json:"kind"`
	AlertGroupID string `json:"alert_group_id,omitempty"`
}

// source is the Source of a run kept as s.
func (s storedSource) source() Source { return Source{Kind: s.Kind, AlertGroupID: s.AlertGroupID} }

// run is a run as its row has it.
type run struct {
	id          int64
	publicID    string
	user        int64
	account     int64
	source      Source
	severity    string
	stepNumber  int
	results     []TestRunStep
	messageRef  string
	createdAt   time.Time
	lastStepAt  time.Time
	destination string
	presses     []TestRunPress
}

// state is what the Stepper kept after the last step the run made, which succeeded: nil before the first. A step that
// failed and is made again starts from it, not from what the failed try kept.
func (r run) state() json.RawMessage {
	if r.stepNumber < 1 || r.stepNumber > len(r.results) {
		return nil
	}
	return r.results[r.stepNumber-1].State
}

// view is the run as a read gives it.
func (r run) view() TestRun {
	steps, presses := r.results, r.presses
	if steps == nil {
		steps = []TestRunStep{}
	}
	if presses == nil {
		presses = []TestRunPress{}
	}
	return TestRun{PublicID: r.publicID, Source: r.source, SeverityLevel: r.severity, Steps: steps,
		NextStep: messages.TestStepName(r.stepNumber + 1), Presses: presses, CreatedAt: r.createdAt,
		ExpiresAt: r.lastStepAt.Add(TestRunIdleTimeout)}
}

// Create starts a run of the Destination publicID from src with the Severity level severity — the source's when empty
// — by the requester, and makes its first step (C-42.FR-1): several runs of one Destination go on at once and share
// nothing. A Destination whose type has no Stepper is ErrNoTester, an unknown one ErrNotFound; a source that is not an
// Alert Group of one of its Routes, or a Severity level that is none, a FieldError.
func (t *TestRuns) Create(ctx context.Context, r Requester, publicID string, src Source, severity string) (TestRun,
	error) {
	d, stepper, err := t.stepper(ctx, publicID)
	if err != nil {
		return TestRun{}, err
	}
	if severity != "" && !slices.Contains(severityLevels, severity) {
		return TestRun{}, &FieldError{Pointer: pointerSeverity, Code: CodeInvalidFormat,
			Detail: "The Severity level is critical, warning or info."}
	}
	in, err := t.s.input(ctx, d, src)
	if err != nil {
		return TestRun{}, err
	}
	stored := storedSource{Kind: src.Kind}
	if src.Kind == SourceAlertGroup {
		stored.AlertGroupID = strings.TrimSpace(src.AlertGroupID)
	}
	body, err := json.Marshal(stored)
	if err != nil {
		return TestRun{}, fmt.Errorf("encode the source of a test run: %w", err)
	}
	rn := run{publicID: publicid.New(publicid.DestinationTestRun), source: stored.source(),
		severity: cmp.Or(severity, in.Source.SeverityLevel, "warning"), destination: d.PublicID}
	now := t.now()
	rn.createdAt, rn.lastStepAt = now, now
	p := dbgen.InsertDestinationTestRunParams{OrgID: t.s.orgID, PublicID: rn.publicID, DestinationID: d.ID,
		Source: body, SeverityLevel: rn.severity, Now: now}
	switch r.Actor.Kind {
	case audit.ActorServiceAccount:
		p.ServiceAccountID, rn.account = pgtype.Int8{Int64: r.Actor.ID, Valid: true}, r.Actor.ID
	default:
		p.UserID, rn.user = pgtype.Int8{Int64: r.Actor.ID, Valid: true}, r.Actor.ID
	}
	// The row and its first step are one transaction: a first step that fails inside Muster leaves no run. It is not
	// cancelled with the request, so that a step sent before the client went away is still recorded and audited; only
	// the send is. It ends within testRunTxTimeout all the same.
	kept, cancel := context.WithTimeout(context.WithoutCancel(ctx), testRunTxTimeout)
	defer cancel()
	var expired []dbgen.DeleteIdleDestinationTestRunsRow
	var made madeStep
	err = t.store.InTx(kept, func(q RunQueries) error {
		var err error
		if expired, err = t.expire(kept, q, now); err != nil {
			return err
		}
		if rn.id, err = q.InsertDestinationTestRun(kept, p); err != nil {
			return err
		}
		made, err = t.make(kept, ctx, q, r, d, stepper, &rn, in)
		return err
	})
	if err != nil {
		return TestRun{}, fmt.Errorf("start a test run of destination %s: %w", d.PublicID, err)
	}
	t.ended(kept, expired)
	t.log(kept, logging.DestinationTestRunStarted, logging.F("destination", d.PublicID), logging.F("run", rn.publicID),
		logging.F("source", src.Kind), logging.F("severity_level", rn.severity))
	if err := t.after(kept, d, rn, made); err != nil {
		return TestRun{}, err
	}
	return rn.view(), nil
}

// Step makes the next step of the run runID of the Destination publicID (C-42.FR-2, FR-3): the step after the last
// one made, or the one that failed again. The step that succeeds last ends the run. One call at a time makes a step
// of a run: the run is locked, without waiting, in the transaction that sends the step and records it, so that a call
// while another makes a step sends nothing and is ErrRunBusy. An unknown, ended or expired run is ErrRunNotFound.
func (t *TestRuns) Step(ctx context.Context, r Requester, publicID, runID string) (TestRunStep, error) {
	d, stepper, err := t.stepper(ctx, publicID)
	if err != nil {
		return TestRunStep{}, err
	}
	id, err := publicid.Parse(publicid.DestinationTestRun, runID)
	if err != nil {
		return TestRunStep{}, ErrRunNotFound
	}
	var expired []dbgen.DeleteIdleDestinationTestRunsRow
	err = t.store.InTx(ctx, func(q RunQueries) error {
		var err error
		expired, err = t.expire(ctx, q, t.now())
		return err
	})
	if err != nil {
		return TestRunStep{}, err
	}
	t.ended(ctx, expired)
	// The transaction is not cancelled with the request, so that a step sent before the client went away is still
	// recorded and audited and is not sent again by the next call; only the send is. It ends within testRunTxTimeout
	// all the same, so that a stalled database holds neither a connection nor the run's lock for longer.
	kept, cancel := context.WithTimeout(context.WithoutCancel(ctx), testRunTxTimeout)
	defer cancel()
	var rn run
	var made madeStep
	err = t.store.InTx(kept, func(q RunQueries) error {
		row, err := q.LockDestinationTestRun(kept, dbgen.LockDestinationTestRunParams{OrgID: t.s.orgID,
			DestinationID: d.ID, PublicID: id})
		var pe *pgconn.PgError
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrRunNotFound
		case errors.As(err, &pe) && pe.Code == lockNotAvailable:
			return ErrRunBusy
		case err != nil:
			return fmt.Errorf("lock the test run %s: %w", id, err)
		}
		if rn, err = runOf(dbgen.GetDestinationTestRunRow(row), d.PublicID); err != nil {
			return err
		}
		in, err := t.s.input(kept, d, rn.source)
		var fe *FieldError
		switch {
		case errors.As(err, &fe):
			return fmt.Errorf("the source of test run %s is gone: %w", rn.publicID, ErrRunNotFound)
		case err != nil:
			return err
		}
		made, err = t.make(kept, ctx, q, r, d, stepper, &rn, in)
		return err
	})
	if err != nil {
		return TestRunStep{}, err
	}
	if err := t.after(kept, d, rn, made); err != nil {
		return TestRunStep{}, err
	}
	return made.step, nil
}

// Get reads the run runID of the Destination publicID (C-42.FR-1); a read makes no step and does not keep the run
// from expiring. An unknown, ended or expired run, or one of another Destination, is ErrRunNotFound.
func (t *TestRuns) Get(ctx context.Context, publicID, runID string) (TestRun, error) {
	d, err := t.s.Get(ctx, publicID)
	if err != nil {
		return TestRun{}, err
	}
	rn, err := t.load(ctx, d, runID)
	if err != nil {
		return TestRun{}, err
	}
	return rn.view(), nil
}

// End ends the run runID of the Destination publicID before its last step (C-42.FR-1): its row goes, its Test
// messages stay, and nothing is recorded in the Audit log. An unknown, ended or expired run is ErrRunNotFound.
func (t *TestRuns) End(ctx context.Context, publicID, runID string) error {
	d, err := t.s.Get(ctx, publicID)
	if err != nil {
		return err
	}
	id, err := publicid.Parse(publicid.DestinationTestRun, runID)
	if err != nil {
		return ErrRunNotFound
	}
	now := t.now()
	var expired []dbgen.DeleteIdleDestinationTestRunsRow
	var n int64
	err = t.store.InTx(ctx, func(q RunQueries) error {
		var err error
		if expired, err = t.expire(ctx, q, now); err != nil {
			return err
		}
		n, err = q.DeleteDestinationTestRun(ctx, dbgen.DeleteDestinationTestRunParams{OrgID: t.s.orgID,
			DestinationID: d.ID, PublicID: id})
		return err
	})
	if err != nil {
		return fmt.Errorf("end the test run %s: %w", id, err)
	}
	t.ended(ctx, expired)
	if n == 0 {
		return ErrRunNotFound
	}
	t.log(ctx, logging.DestinationTestRunEnded, logging.F("destination", d.PublicID), logging.F("run", id),
		logging.F("reason", runEnded))
	return nil
}

// stepper reads the Destination publicID and the Stepper of its type; a type without one is ErrNoTester.
func (t *TestRuns) stepper(ctx context.Context, publicID string) (Destination, delivery.Stepper, error) {
	d, err := t.s.Get(ctx, publicID)
	if err != nil {
		return Destination{}, nil, err
	}
	st := t.steppers[d.Type]
	if st == nil {
		return Destination{}, nil, fmt.Errorf("%w: %s", ErrNoTester, d.Type)
	}
	if t.s.writer.Samples == nil {
		return Destination{}, nil, fmt.Errorf("no samples for the test runs of destination %s", d.PublicID)
	}
	return d, st, nil
}

// load ends the idle runs of the Organization, then reads the run runID of d with its presses.
func (t *TestRuns) load(ctx context.Context, d Destination, runID string) (run, error) {
	id, err := publicid.Parse(publicid.DestinationTestRun, runID)
	if err != nil {
		return run{}, ErrRunNotFound
	}
	var row dbgen.GetDestinationTestRunRow
	var presses []dbgen.ListDestinationTestPressesRow
	var expired []dbgen.DeleteIdleDestinationTestRunsRow
	found := true
	err = t.store.InTx(ctx, func(q RunQueries) error {
		var err error
		if expired, err = t.expire(ctx, q, t.now()); err != nil {
			return err
		}
		row, err = q.GetDestinationTestRun(ctx, dbgen.GetDestinationTestRunParams{OrgID: t.s.orgID,
			DestinationID: d.ID, PublicID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			found = false
			return nil
		}
		if err != nil {
			return err
		}
		presses, err = q.ListDestinationTestPresses(ctx, dbgen.ListDestinationTestPressesParams{OrgID: t.s.orgID,
			RunID: row.ID})
		return err
	})
	if err != nil {
		return run{}, fmt.Errorf("read the test run %s: %w", id, err)
	}
	t.ended(ctx, expired)
	if !found {
		return run{}, ErrRunNotFound
	}
	rn, err := runOf(row, d.PublicID)
	rn.presses = pressesOf(presses)
	return rn, err
}

// runOf is the run of a row of the Destination destination.
func runOf(row dbgen.GetDestinationTestRunRow, destination string) (run, error) {
	rn := run{id: row.ID, publicID: row.PublicID, user: row.CreatedByUserID.Int64,
		account: row.CreatedByServiceAccountID.Int64, severity: row.SeverityLevel, stepNumber: int(row.StepNumber),
		messageRef: row.MessageRef.String, createdAt: row.CreatedAt, lastStepAt: row.LastStepAt,
		destination: destination}
	var src storedSource
	if err := json.Unmarshal(row.Source, &src); err != nil {
		return run{}, fmt.Errorf("decode the source of test run %s: %w", row.PublicID, err)
	}
	rn.source = src.source()
	if err := json.Unmarshal(row.Results, &rn.results); err != nil {
		return run{}, fmt.Errorf("decode the steps of test run %s: %w", row.PublicID, err)
	}
	return rn, nil
}

// expire deletes the runs of the Organization that made no step for TestRunIdleTimeout at now.
func (t *TestRuns) expire(ctx context.Context, q RunQueries, now time.Time) ([]dbgen.DeleteIdleDestinationTestRunsRow,
	error) {
	rows, err := q.DeleteIdleDestinationTestRuns(ctx, dbgen.DeleteIdleDestinationTestRunsParams{OrgID: t.s.orgID,
		IdleBefore: now.Add(-TestRunIdleTimeout)})
	if err != nil {
		return nil, fmt.Errorf("end the idle test runs: %w", err)
	}
	return rows, nil
}

// ended logs the runs that expired.
func (t *TestRuns) ended(ctx context.Context, rows []dbgen.DeleteIdleDestinationTestRunsRow) {
	for _, r := range rows {
		t.log(ctx, logging.DestinationTestRunEnded, logging.F("destination", r.DestinationPublicID),
			logging.F("run", r.PublicID), logging.F("reason", runExpired))
	}
}

// madeStep is a step made or tried in the transaction that recorded it: its result, whether it ended the run, whether
// it was the first step and succeeded, and the Command of the button the bot pressed and the run recorded, empty for
// none.
type madeStep struct {
	step    TestRunStep
	done    bool
	first   bool
	pressed string
}

// make makes the next step of rn on d from the source of in through stepper, inside the transaction q that holds the
// run: the step made, or tried and failed, which the next call makes again, is recorded — the row is deleted after
// the last step — and, when the step sent anything, so is its one Audit log entry destination.tested with the run and
// the step (C-42.FR-10). The step's loudness follows the Loud events of the source's Route (C-36.FR-2, FR-3). ctx is
// the transaction's, which the request does not cancel; send, the request's, is the stepper's alone.
func (t *TestRuns) make(ctx, send context.Context, q RunQueries, r Requester, d Destination, stepper delivery.Stepper,
	rn *run, in delivery.TestInput) (madeStep, error) {
	n := rn.stepNumber + 1
	name := messages.TestStepName(n)
	plan, ok := delivery.PlanOf(name)
	if !ok {
		return madeStep{}, ErrRunNotFound
	}
	loud, err := t.route(ctx, q, d, rn.source, in.Source)
	if err != nil {
		return madeStep{}, err
	}
	plan = plan.On(loud)
	people, owner, err := t.people(ctx, q, d, rn, in.Source)
	if err != nil {
		return madeStep{}, err
	}
	now := t.now()
	src, err := messages.TestStepSource(in.Source, name, people, rn.severity, now)
	if err != nil {
		return madeStep{}, err
	}
	absent, err := t.absent(ctx, q, d, plan)
	if err != nil {
		return madeStep{}, err
	}
	would := wouldMention(d.MentionEntries, plan, in.Source.Teams, owner, absent)
	state := rn.state()
	if n == 1 && d.Type == TypeMattermost {
		// Hold this until commit, including while the bot presses the button. Only people need to wait.
		if err := q.LockTestRunStart(ctx, startLock(rn.publicID)); err != nil {
			return madeStep{}, fmt.Errorf("lock the first post of test run %s: %w", rn.publicID, err)
		}
	}
	sctx, _ := outbound.StartCheck(send, outbound.CheckTest, d.ID)
	out, err := stepper.Step(sctx, delivery.StepInput{Destination: in.Destination, Run: rn.publicID, Step: name,
		Source: src, People: people, Actor: groups.Actor{Kind: r.Actor.Kind, Transport: r.Transport, Person: r.Actor,
			Address: r.Address}, MessageRef: rn.messageRef, WouldMention: messages.WouldMentionLine(src.Route.Language,
			would.Names()), Now: now, State: state})
	if err != nil {
		return madeStep{}, fmt.Errorf("make the step %s of test run %s: %w", name, rn.publicID, err)
	}
	if out.State != nil {
		state = out.State
	}
	res := TestRunStep{Name: name, Requests: out.Requests, WouldMention: would, Buttons: out.Buttons, MadeAt: now,
		State: state, ReplyRef: out.ReplyRef}
	if res.Requests == nil {
		res.Requests = []delivery.TestStep{}
	}
	if res.Buttons == nil {
		res.Buttons = []delivery.StepButton{}
	}
	next := *rn
	if !out.OK() && plan.Root == delivery.RootEdit && plan.Reply {
		// The retry replaces the previous result, even when it fails before another edit.
		res.RootUpdated = len(rn.results) >= n && rn.results[n-1].RootUpdated
		for _, req := range out.Requests {
			if req.Name == delivery.RequestUpdate && req.OK() && req.Error == "" {
				res.RootUpdated = true
			}
		}
	}
	next.results = append(slices.Clone(rn.results[:min(n-1, len(rn.results))]), res)
	if out.OK() {
		next.stepNumber, next.messageRef = n, cmp.Or(out.MessageRef, rn.messageRef)
	}
	next.lastStepAt = now
	made := madeStep{step: res, done: out.OK() && n == len(messages.TestRunSteps), first: n == 1 && out.OK()}
	if err := t.record(ctx, q, r, d, next, res, out.Sent, made.done); err != nil {
		return madeStep{}, err
	}
	if out.BotPress != "" && !made.done {
		pressedAt := out.BotPressedAt
		if pressedAt.IsZero() {
			pressedAt = t.now()
		}
		p, err := t.botPress(ctx, q, d, next, name, out.BotPress, pressedAt)
		if err != nil {
			return madeStep{}, err
		}
		next.presses, made.pressed = append(slices.Clip(next.presses), p), p.Action
	}
	*rn = next
	return made, nil
}

func startLock(run string) dbgen.LockTestRunStartParams {
	return dbgen.LockTestRunStartParams{LockClass: db.TestRunStartLockClass, PublicID: run}
}

// botPress records, through q, the bot's own press of the button command on the Test message of rn's step, which
// reached Muster (C-42.FR-5): it is a press of the run like a person's, by the bot of d's Connection, named by its
// username, at now. It is written in the step's transaction, before which no press can find the run.
func (t *TestRuns) botPress(ctx context.Context, q RunQueries, d Destination, rn run, step, command string,
	now time.Time) (TestRunPress, error) {
	bot, err := q.GetTestRunBot(ctx, dbgen.GetTestRunBotParams{OrgID: t.s.orgID, DestinationID: d.ID})
	if err != nil {
		return TestRunPress{}, fmt.Errorf("read the bot of test run %s: %w", rn.publicID, err)
	}
	p := TestRunPress{Person: cmp.Or(bot, "bot"), Action: command, Step: step, PressedAt: now}
	if err := q.InsertDestinationTestPress(ctx, dbgen.InsertDestinationTestPressParams{OrgID: t.s.orgID,
		RunID: rn.id, Step: step, Action: command, Person: p.Person, PressedAt: now}); err != nil {
		return TestRunPress{}, fmt.Errorf("record the bot's press on test run %s: %w", rn.publicID, err)
	}
	return p, nil
}

// after is what follows a step once its transaction committed: its log line, the end of the run after its last step,
// and the end of the Broken state of d when its first step succeeded (C-16.FR-7).
func (t *TestRuns) after(ctx context.Context, d Destination, rn run, made madeStep) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), testRunAfterTimeout)
	defer cancel()
	t.log(ctx, logging.DestinationTestStepMade, logging.F("destination", d.PublicID), logging.F("run", rn.publicID),
		logging.F("step", made.step.Name), logging.F("requests", requestClasses(made.step.Requests)))
	if made.pressed != "" {
		t.log(ctx, logging.DestinationTestPress, logging.F("destination", d.PublicID), logging.F("run", rn.publicID),
			logging.F("step", made.step.Name), logging.F("action", made.pressed))
	}
	if made.done {
		t.log(ctx, logging.DestinationTestRunEnded, logging.F("destination", d.PublicID),
			logging.F("run", rn.publicID), logging.F("reason", runCompleted))
	}
	if made.first && d.Health.State == healthBroken {
		return t.s.healthy(ctx, d.ID)
	}
	return nil
}

// record writes the step res of the run, now next, through q: the run's row — deleted once done — and, when the step
// sent anything, the Audit log entry destination.tested with the run and the step (C-42.FR-10).
func (t *TestRuns) record(ctx context.Context, q RunQueries, r Requester, d Destination, next run, res TestRunStep,
	sent, done bool) error {
	results, err := json.Marshal(next.results)
	if err != nil {
		return fmt.Errorf("encode the steps of test run %s: %w", next.publicID, err)
	}
	if done {
		_, err = q.DeleteDestinationTestRun(ctx, dbgen.DeleteDestinationTestRunParams{OrgID: t.s.orgID,
			DestinationID: d.ID, PublicID: next.publicID})
	} else {
		err = q.RecordDestinationTestStep(ctx, dbgen.RecordDestinationTestStepParams{
			StepNumber: int32(next.stepNumber), Results: results, //nolint:gosec // at most 8
			MessageRef: pgtype.Text{String: next.messageRef, Valid: next.messageRef != ""}, Now: next.lastStepAt,
			OrgID: t.s.orgID, ID: next.id})
	}
	if err != nil {
		return fmt.Errorf("record the step %s of test run %s: %w", res.Name, next.publicID, err)
	}
	if !sent {
		return nil
	}
	list := make([]map[string]any, 0, len(res.Requests))
	for _, st := range res.Requests {
		list = append(list, map[string]any{"name": st.Name, "error_class": st.ErrorClass})
	}
	err = t.s.writer.Audit.Record(ctx, q, audit.Entry{OrgID: t.s.orgID, Actor: r.Actor, Transport: r.Transport,
		Action: ActionTested, Resource: audit.Resource{Type: ResourceDestination, PublicID: d.PublicID, Name: d.Name},
		Details: map[string]any{"run": next.publicID, "step": res.Name, "requests": list}, SourceAddress: r.Address})
	if err != nil {
		return fmt.Errorf("record the step %s of test run %s: %w", res.Name, next.publicID, err)
	}
	return nil
}

// people are who the steps of rn name, from its creator, read through q: the User who runs it — their display name
// and, for the Reminder and the Takeover, their Account link in d's identity space — or the Service account, for which
// the example people acknowledge and take over, named in the language of src's Route, which route set before.
func (t *TestRuns) people(ctx context.Context, q RunQueries, d Destination, rn *run, src *messages.Source) (
	messages.TestPeople, TestOwner, error) {
	if rn.account != 0 {
		name, err := q.GetTestRunServiceAccount(ctx, dbgen.GetTestRunServiceAccountParams{OrgID: t.s.orgID,
			ID: rn.account})
		if err != nil {
			return messages.TestPeople{}, TestOwner{}, fmt.Errorf("read who runs test run %s: %w", rn.publicID, err)
		}
		p := messages.TestPeople{Runner: name, ServiceAccount: true}
		return p, TestOwner{Name: p.Owner(src.Route.Language), Example: true}, nil
	}
	u, err := q.GetTestRunUser(ctx, dbgen.GetTestRunUserParams{DestinationID: d.ID, OrgID: t.s.orgID,
		UserID: rn.user})
	if err != nil {
		return messages.TestPeople{}, TestOwner{}, fmt.Errorf("read who runs test run %s: %w", rn.publicID, err)
	}
	return messages.TestPeople{Runner: u.Name}, TestOwner{Name: u.Name, Username: u.Username, Linked: u.Linked,
		UserID: rn.user}, nil
}

// absent reads, through q, the people whom a Mention of a step of the plan p in d would not reach for being outside its
// discussion group: those the last check of a Telegram Destination saw outside it, for a step whose Mentions stand in
// a comment there (inDiscussionGroup); none for any other step. A Destination deleted since the step read it is
// ErrNotFound, as the next call's read of it is: the step sends nothing.
func (t *TestRuns) absent(ctx context.Context, q RunQueries, d Destination, p delivery.StepPlan) ([]int64, error) {
	if !inDiscussionGroup(d.Type, p) {
		return nil, nil
	}
	ids, err := q.GetTestRunAbsentUsers(ctx, dbgen.GetTestRunAbsentUsersParams{OrgID: t.s.orgID, ID: d.ID})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("destination %s was deleted: %w", d.PublicID, ErrNotFound)
	case err != nil:
		return nil, fmt.Errorf("read who is outside the discussion group of destination %s: %w", d.PublicID, err)
	}
	return ids, nil
}

// route reads, through q, the Route of the run's source: for the built-in example the first Route, by name, that
// names d — whose language src then takes (C-42.FR-11) — or the Default route when none does, and for an Alert Group
// its own. It answers that Route's Loud events (route.loud_events, C-36.FR-2); a Route that is gone keeps the table of
// L1, every Loud event.
func (t *TestRuns) route(ctx context.Context, q RunQueries, d Destination, source Source, src *messages.Source) (
	[]string, error) {
	if source.Kind == SourceExample {
		rt, err := q.GetTestRunRoute(ctx, dbgen.GetTestRunRouteParams{OrgID: t.s.orgID, DestinationID: d.ID})
		switch {
		case err == nil:
			src.Route.Language = rt.Language
			return rt.LoudEvents, nil
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, fmt.Errorf("read the routes of destination %s: %w", d.PublicID, err)
		}
	}
	loud, err := q.GetTestRunRouteLoudEvents(ctx, dbgen.GetTestRunRouteLoudEventsParams{OrgID: t.s.orgID,
		PublicID: src.Route.PublicID})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return mentions.Events, nil
	case err != nil:
		return nil, fmt.Errorf("read the loud events of the route of destination %s: %w", d.PublicID, err)
	}
	return loud, nil
}

// requestClasses are the requests of a step as name:class separated by commas, for its log line.
func requestClasses(list []delivery.TestStep) string {
	out := make([]string, 0, len(list))
	for _, st := range list {
		out = append(out, st.Name+":"+st.ErrorClass)
	}
	return strings.Join(out, ",")
}

// now is the business clock's now.
func (t *TestRuns) now() time.Time { return t.s.writer.Business.Now().UTC() }

// log writes a line of the event, when the Service has a log.
func (t *TestRuns) log(ctx context.Context, e logging.Event, fields ...logging.Field) {
	if t.s.writer.Log != nil {
		t.s.writer.Log.Log(ctx, e, fields...)
	}
}
