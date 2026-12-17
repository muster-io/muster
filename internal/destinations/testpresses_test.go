// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/accountlinks"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
)

// fakePresses are the runs a press may find and the Account links of the accounts that press, in memory: the run of
// the Destination DSAAAAAAAAAAA1 of Connection 3 whose Root message is post-1 after two steps, whose Reminder replied
// reply-4, and which made its last step at last; the presses written; and the failures of each query.
type fakePresses struct {
	last    time.Time
	links   map[string]dbgen.GetTestPressUserRow
	written []dbgen.InsertDestinationTestPressParams
	gone    bool
	fail    map[string]error
	asked   []dbgen.GetTestPressRunParams
}

func (f *fakePresses) GetTestPressRun(_ context.Context, arg dbgen.GetTestPressRunParams) (dbgen.GetTestPressRunRow,
	error) {
	f.asked = append(f.asked, arg)
	if err := f.fail["Run"]; err != nil {
		return dbgen.GetTestPressRunRow{}, err
	}
	results := `[{"name":"created"},{"name":"new_alert","reply_ref":"reply-2"},{"name":"reminder",` +
		`"reply_ref":"reply-4"}]`
	if f.fail["Results"] != nil {
		results = `x`
	}
	row := dbgen.GetTestPressRunRow{ID: 41, PublicID: "DTAAAAAAAAAAA1", DestinationPublicID: "DSAAAAAAAAAAA1",
		StepNumber: 4, Results: []byte(results), OnRoot: arg.Message == "post-1"}
	switch {
	case arg.OrgID != 1 || !arg.ConnectionID.Valid || arg.ConnectionID.Int64 != 3 ||
		(arg.Destination != "" && arg.Destination != row.DestinationPublicID) || !f.last.After(arg.IdleBefore):
		return dbgen.GetTestPressRunRow{}, pgx.ErrNoRows
	case arg.Message == "post-1", strings.HasPrefix(arg.Message, "reply-"), arg.Message == "reply-9":
		return row, nil
	}
	return dbgen.GetTestPressRunRow{}, pgx.ErrNoRows
}

func (f *fakePresses) GetTestPressUser(_ context.Context, arg dbgen.GetTestPressUserParams) (
	dbgen.GetTestPressUserRow, error) {
	if err := f.fail["User"]; err != nil {
		return dbgen.GetTestPressUserRow{}, err
	}
	u, ok := f.links[arg.IdentitySpace+"/"+arg.ExternalID]
	if !ok || arg.OrgID != 1 {
		return dbgen.GetTestPressUserRow{}, pgx.ErrNoRows
	}
	return u, nil
}

func (f *fakePresses) InsertDestinationTestPress(_ context.Context, arg dbgen.InsertDestinationTestPressParams) error {
	if err := f.fail["Insert"]; err != nil {
		return err
	}
	if f.gone {
		return &pgconn.PgError{Code: foreignKeyViolation}
	}
	f.written = append(f.written, arg)
	return nil
}

func newPressesEnv() (*TestPresses, *fakePresses, *bytes.Buffer, *clock.Manual) {
	c := clock.NewManual(t0)
	f := &fakePresses{last: t0.Add(-time.Minute), fail: map[string]error{},
		links: map[string]dbgen.GetTestPressUserRow{accountlinks.SpaceMattermost(3) + "/u-anna": {ID: 1,
			Login: "anna", Language: pgtype.Text{String: "ru", Valid: true}}}}
	var out bytes.Buffer
	return NewTestPresses(1, f, c, logging.New(&out, logging.LevelInfo)), f, &out, c
}

// press is a press of ivan, without an Account link, on the message of the Destination DSAAAAAAAAAAA1.
func press(message, command string) delivery.TestPress {
	return delivery.TestPress{ConnectionID: 3, Destination: "DSAAAAAAAAAAA1", Message: message, Action: command,
		IdentitySpace: accountlinks.SpaceMattermost(3), ExternalID: "u-ivan", Name: "ivan"}
}

// TestTestPress is C-42.FR-5 and AC-3: a press on the Root message of a run going on is recorded on it with the step
// its message shows, the Command and the time on the business clock, the account named by its name in the messenger
// without an Account link, and by the login of its User, with the User, with one; a press on a step's Thread reply is
// recorded with that step; the Destination the press names, its Connection and the time the run expires are asked
// for, a Text command naming no Destination; a press is logged destination_test_press, with no person.
func TestTestPress(t *testing.T) {
	p, f, log, c := newPressesEnv()
	ok, err := p.TestPress(t.Context(), press("post-1", buttons.CommandAcknowledge))
	want := dbgen.InsertDestinationTestPressParams{OrgID: 1, RunID: 41, Step: messages.StepReminder,
		Action: buttons.CommandAcknowledge, Person: "ivan", PressedAt: t0}
	if !ok || err != nil || len(f.written) != 1 || f.written[0] != want {
		t.Fatalf("a press on the root message: %v %v, written %+v", ok, err, f.written)
	}
	if a := f.asked[0]; a.Destination != "DSAAAAAAAAAAA1" || a.Message != "post-1" || a.Chat != "" ||
		!a.IdleBefore.Equal(t0.Add(-TestRunIdleTimeout)) {
		t.Errorf("asked %+v", a)
	}
	if got := log.String(); !strings.Contains(got, `"event":"destination_test_press","destination":"DSAAAAAAAAAAA1",`+
		`"run":"DTAAAAAAAAAAA1","step":"reminder","action":"acknowledge"}`) || strings.Contains(got, "ivan") {
		t.Errorf("log %s", got)
	}
	c.Advance(time.Second)
	linked := press("reply-4", buttons.CommandStillOnIt)
	linked.ExternalID, linked.Name = "u-anna", "anna.mm"
	if ok, err := p.TestPress(t.Context(), linked); !ok || err != nil || f.written[1] !=
		(dbgen.InsertDestinationTestPressParams{OrgID: 1, RunID: 41, Step: messages.StepReminder,
			Action: buttons.CommandStillOnIt, Person: "anna", UserID: pgtype.Int8{Int64: 1, Valid: true},
			PressedAt: t0.Add(time.Second)}) {
		t.Errorf("a linked press on the reminder: %v %v, written %+v", ok, err, f.written[1:])
	}
	text := press("reply-2", buttons.CommandResolve)
	text.Destination, text.Name = "", ""
	if ok, err := p.TestPress(t.Context(), text); !ok || err != nil || f.written[2].Step != messages.StepNewAlert ||
		f.written[2].Person != "u-ivan" || f.asked[2].Destination != "" {
		t.Errorf("a text command without a name: %v %v, written %+v", ok, err, f.written[2:])
	}
}

// TestTestPressNotRecorded is C-42.FR-5: a press whose run has ended, expired or never had the message, a press on a
// Thread reply that no step posted, and a press whose run goes before it is written are recorded nowhere and are no
// error; an account with neither a link, a name nor an id is not recorded; a failed read or write is an error; nil
// TestPresses record nothing.
func TestTestPressNotRecorded(t *testing.T) {
	p, f, _, _ := newPressesEnv()
	for name, in := range map[string]delivery.TestPress{
		"another message":     press("post-2", buttons.CommandAcknowledge),
		"another destination": {ConnectionID: 3, Destination: "DSAAAAAAAAAAA2", Message: "post-1", Name: "ivan"},
		"another connection":  {ConnectionID: 4, Destination: "DSAAAAAAAAAAA1", Message: "post-1", Name: "ivan"},
		"a reply of no step":  press("reply-9", buttons.CommandAcknowledge),
		"nobody":              {ConnectionID: 3, Destination: "DSAAAAAAAAAAA1", Message: "post-1"},
	} {
		if ok, err := p.TestPress(t.Context(), in); ok || err != nil {
			t.Errorf("%s: %v %v", name, ok, err)
		}
	}
	f.last = t0.Add(-TestRunIdleTimeout)
	if ok, err := p.TestPress(t.Context(), press("post-1", buttons.CommandAcknowledge)); ok || err != nil {
		t.Errorf("an expired run: %v %v", ok, err)
	}
	f.last, f.gone = t0, true
	if ok, err := p.TestPress(t.Context(), press("post-1", buttons.CommandAcknowledge)); ok || err != nil {
		t.Errorf("a run gone meanwhile: %v %v", ok, err)
	}
	f.gone = false
	if len(f.written) != 0 {
		t.Errorf("written %+v", f.written)
	}
	for _, fail := range []string{"Run", "Results", "User", "Insert"} {
		f.fail[fail] = errors.New("down")
		if ok, err := p.TestPress(t.Context(), press("reply-4", buttons.CommandAcknowledge)); ok || err == nil {
			t.Errorf("%s failed: %v %v", fail, ok, err)
		}
		delete(f.fail, fail)
	}
	if ok, err := (*TestPresses)(nil).TestPress(t.Context(), press("post-1", buttons.CommandAcknowledge)); ok ||
		err != nil {
		t.Errorf("nil: %v %v", ok, err)
	}
}

// TestPressesOf: a press without a User has none, one with a User names it.
func TestPressesOf(t *testing.T) {
	got := pressesOf([]dbgen.ListDestinationTestPressesRow{{Step: "created", Action: "resolve", Person: "ivan",
		PressedAt: t0}, {Step: "reminder", Action: "still_on_it", Person: "anna", PressedAt: t0,
		UserPublicID: "SR0000000000A1", UserName: "Anna"}})
	if len(got) != 2 || got[0].User != nil || got[1].User == nil || *got[1].User != (UserRef{PublicID: "SR0000000000A1",
		Name: "Anna", Login: "anna"}) {
		t.Errorf("presses %+v", got)
	}
	if got := pressesOf(nil); got == nil || len(got) != 0 {
		t.Errorf("no presses %+v", got)
	}
}

func (f *fakePresses) LockTestRunStart(context.Context, dbgen.LockTestRunStartParams) error {
	return f.fail["LockStart"]
}

func TestPressDuringStart(t *testing.T) {
	p, f, _, _ := newPressesEnv()
	in := press("another-post", buttons.CommandResolve)
	in.StartingRun = "DTAAAAAAAAAAA1"
	if ok, err := p.TestPress(t.Context(), in); ok || err != nil || len(f.asked) != 2 || f.asked[0] != f.asked[1] {
		t.Errorf("a run id alone cannot bind a press: %v %v, reads %+v", ok, err, f.asked)
	}
	f.fail["LockStart"] = errors.New("lock failed")
	if ok, err := p.TestPress(t.Context(), in); ok || !errors.Is(err, f.fail["LockStart"]) {
		t.Errorf("lock error: %v %v", ok, err)
	}
	in.Message, in.ExternalID = "post-1", "u-anna"
	if lang, err := p.TestPressLanguage(t.Context(), in); err != nil || lang != "ru" {
		t.Errorf("an already visible post: %q, %v", lang, err)
	}
}

func TestPressedRootAfterPartialStep(t *testing.T) {
	for _, n := range []int32{2, 5} {
		steps := make([]TestRunStep, n)
		steps[n-1] = TestRunStep{Name: messages.TestStepName(int(n)), RootUpdated: true}
		data, err := json.Marshal(steps)
		if err != nil {
			t.Fatal(err)
		}
		r := dbgen.GetTestPressRunRow{OnRoot: true, StepNumber: n - 1, Results: data}
		if got, err := pressedStep(r, "post-1"); err != nil || got != steps[n-1].Name {
			t.Errorf("after edit of %s: %q, %v", steps[n-1].Name, got, err)
		}
	}
}
