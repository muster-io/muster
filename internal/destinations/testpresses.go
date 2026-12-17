// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/publicid"
)

// The presses on the Test messages of the step-by-step tests (C-42.FR-5): a press on any button of a run's Test
// message, by anyone, or a Text command in the Thread of a Bridge run's Test message, changes nothing — it never
// reaches the dispatcher — and is answered as a press on the one-message test of C-16 is; the interactive path of the
// messenger hands it here, which records it on its run, so that the run's read shows that presses reach Muster, also
// where the bot cannot press its own button (C-24.FR-13). A press whose run has ended or expired is recorded nowhere.

// foreignKeyViolation is the SQLSTATE of a row whose foreign key names no row: a press whose run went meanwhile.
const foreignKeyViolation = "23503"

// TestRunPress is a press on a Test message of a run as a read gives it (DestinationTestPress): who pressed — the
// User's login when the account has an Account link, with User, else the messenger's own name of the person — the
// Command of the button or of the Text command, the step whose message it was on, and when, on the business clock.
type TestRunPress struct {
	Person    string
	User      *UserRef
	Action    string
	Step      string
	PressedAt time.Time
}

// PressQueries are the queries of the presses on Test messages.
type PressQueries interface {
	LockTestRunStart(ctx context.Context, arg dbgen.LockTestRunStartParams) error
	GetTestPressRun(ctx context.Context, arg dbgen.GetTestPressRunParams) (dbgen.GetTestPressRunRow, error)
	GetTestPressUser(ctx context.Context, arg dbgen.GetTestPressUserParams) (dbgen.GetTestPressUserRow, error)
	InsertDestinationTestPress(ctx context.Context, arg dbgen.InsertDestinationTestPressParams) error
}

var _ PressQueries = (*dbgen.Queries)(nil)

// TestPresses record the presses on the Test messages of the runs of the Organization orgID, on the business clock.
type TestPresses struct {
	orgID    int64
	q        PressQueries
	business clock.Clock
	log      *logging.Logger
}

// NewTestPresses are the presses of the Organization orgID through q, the main pool's queries, dated by the business
// clock, logged to log.
func NewTestPresses(orgID int64, q PressQueries, business clock.Clock, log *logging.Logger) *TestPresses {
	return &TestPresses{orgID: orgID, q: q, business: business, log: log}
}

// TestPress records the press p on the run whose Test message it names and reports whether it did (C-42.FR-5): the
// run of a Destination of p's Connection — the Destination p names, any for a Text command — that has not expired,
// whose Root message, or a step's Thread reply, p's message is. The step is the one the Root message shows, or the one
// whose Thread reply was pressed. A run that has ended, expired or never had the message records nothing and is no
// error: the press is answered all the same. The account is named by the login of the User its Account link names,
// else by its name in the messenger; the link is only read. Nil TestPresses record nothing.
func (t *TestPresses) TestPress(ctx context.Context, p delivery.TestPress) (bool, error) {
	lang, err := t.TestPressLanguage(ctx, p)
	return lang != "", err
}

// TestPressLanguage records p and returns the language for its private answer, empty when no press was recorded.
// A Bridge Text command can thus use the same read of the Account link without marking it as used.
func (t *TestPresses) TestPressLanguage(ctx context.Context, p delivery.TestPress) (string, error) {
	if t == nil {
		return "", nil
	}
	now := t.business.Now().UTC()
	args := dbgen.GetTestPressRunParams{OrgID: t.orgID,
		ConnectionID: pgtype.Int8{Int64: p.ConnectionID, Valid: true}, Destination: p.Destination,
		Message: p.Message, Chat: p.Chat, IdleBefore: now.Add(-TestRunIdleTimeout)}
	r, err := t.q.GetTestPressRun(ctx, args)
	if errors.Is(err, pgx.ErrNoRows) && p.StartingRun != "" {
		// The nonce only selects a lock, never a message. Read again with a fresh snapshot once the
		// transaction that posted the first message has finished, even on another replica.
		if id, parseErr := publicid.Parse(publicid.DestinationTestRun, p.StartingRun); parseErr == nil {
			if err := t.q.LockTestRunStart(ctx, startLock(id)); err != nil {
				return "", fmt.Errorf("wait for the first post of a test run: %w", err)
			}
			r, err = t.q.GetTestPressRun(ctx, args)
		}
	}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("read the test run of a press: %w", err)
	}
	step, err := pressedStep(r, p.Message)
	if err != nil || step == "" {
		return "", err
	}
	lang := messages.LanguageEnglish
	person, user := cmp.Or(p.Name, p.ExternalID), pgtype.Int8{}
	u, err := t.q.GetTestPressUser(ctx, dbgen.GetTestPressUserParams{OrgID: t.orgID, IdentitySpace: p.IdentitySpace,
		ExternalID: p.ExternalID})
	switch {
	case err == nil:
		lang = cmp.Or(u.Language.String, lang)
		person, user = u.Login, pgtype.Int8{Int64: u.ID, Valid: true}
	case !errors.Is(err, pgx.ErrNoRows):
		return "", fmt.Errorf("read the user of a press on test run %s: %w", r.PublicID, err)
	}
	if person == "" {
		return "", nil
	}
	err = t.q.InsertDestinationTestPress(ctx, dbgen.InsertDestinationTestPressParams{OrgID: t.orgID, RunID: r.ID,
		Step: step, Action: p.Action, Person: person, UserID: user, PressedAt: now})
	var pe *pgconn.PgError
	switch {
	case errors.As(err, &pe) && pe.Code == foreignKeyViolation:
		return "", nil
	case err != nil:
		return "", fmt.Errorf("record a press on test run %s: %w", r.PublicID, err)
	}
	if t.log != nil {
		t.log.Log(ctx, logging.DestinationTestPress, logging.F("destination", r.DestinationPublicID),
			logging.F("run", r.PublicID), logging.F("step", step), logging.F("action", p.Action))
	}
	return lang, nil
}

// pressedStep is the step whose message the press on message found in r was on: the step the Root message shows, the
// last one made or an edit still waiting for its reply, or the step that posted the Thread reply message.
// An unknown reply has no step.
func pressedStep(r dbgen.GetTestPressRunRow, message string) (string, error) {
	var steps []TestRunStep
	if err := json.Unmarshal(r.Results, &steps); err != nil {
		return "", fmt.Errorf("decode the steps of test run %s: %w", r.PublicID, err)
	}
	if r.OnRoot {
		if n := int(r.StepNumber); n < len(steps) && n >= 0 && steps[n].RootUpdated {
			return steps[n].Name, nil
		}
		return messages.TestStepName(int(r.StepNumber)), nil
	}
	for _, st := range steps {
		if st.ReplyRef == message {
			return st.Name, nil
		}
	}
	return "", nil
}

// pressesOf are the presses of a run as rows reads them, in order.
func pressesOf(rows []dbgen.ListDestinationTestPressesRow) []TestRunPress {
	out := make([]TestRunPress, 0, len(rows))
	for _, r := range rows {
		p := TestRunPress{Person: r.Person, Action: r.Action, Step: r.Step, PressedAt: r.PressedAt}
		if r.UserPublicID != "" {
			p.User = &UserRef{PublicID: r.UserPublicID, Name: r.UserName, Login: r.Person}
		}
		out = append(out, p)
	}
	return out
}
