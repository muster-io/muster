// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/routing"
)

// fakeSamples are the sources of tests: the example, and Alert Groups by public_id, of which TestPreviewed refuses those
// in removed as past retention; TestAs renders one as the Routes in routes, records its calls and fails with asErr.
type fakeSamples struct {
	groups  map[string]*messages.Source
	removed map[string]bool
	err     error
	routes  map[string]messages.RouteRef
	as      []string
	asErr   error
}

func (f *fakeSamples) TestPreviewed(ctx context.Context, id string) (*messages.Source, error) {
	if f.removed[id] {
		return nil, messages.ErrDetailsRemoved
	}
	return f.TestSample(ctx, id)
}

func (f *fakeSamples) TestAs(_ context.Context, src *messages.Source, routeID string,
	layout messages.LayoutSettings) error {
	f.as = append(f.as, routeID)
	if f.asErr != nil {
		return f.asErr
	}
	rt, ok := f.routes[routeID]
	if !ok {
		return messages.ErrRouteNotFound
	}
	src.Route = rt
	src.Route.Layout = &layout
	return nil
}

func (f *fakeSamples) TestSample(_ context.Context, id string) (*messages.Source, error) {
	if f.err != nil {
		return nil, f.err
	}
	src, ok := f.groups[id]
	if !ok {
		return nil, messages.ErrNotFound
	}
	cp := *src
	return &cp, nil
}

func (f *fakeSamples) TestExample(context.Context) (*messages.Source, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &messages.Source{Number: 1, Title: "example"}, nil
}

// fakeTester answers each test with its steps and each preview with its items, and records what it was given.
type fakeTester struct {
	steps []delivery.TestStep
	items []delivery.PreviewItem
	err   error
	ins   []delivery.TestInput
	links []outbound.Links
}

func (f *fakeTester) Test(ctx context.Context, in delivery.TestInput) ([]delivery.TestStep, error) {
	f.ins, f.links = append(f.ins, in), append(f.links, outbound.LinksOf(ctx))
	return f.steps, f.err
}

func (f *fakeTester) Preview(_ context.Context, in delivery.TestInput) ([]delivery.PreviewItem, error) {
	f.ins = append(f.ins, in)
	return f.items, f.err
}

type testEnv struct {
	s       *Service
	store   *fakeStore
	w       *saveWriter
	healed  *[]int64
	samples *fakeSamples
	tester  *fakeTester
	log     *bytes.Buffer
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	s, store, w, _, healed := newSaver(t)
	e := &testEnv{s: s, store: store, w: w, healed: healed, log: &bytes.Buffer{},
		samples: &fakeSamples{groups: map[string]*messages.Source{
			"AGAAAAAAAAAA21": {Number: 21, Route: messages.RouteRef{PublicID: "RTAAAAAAAAAAA1"}},
			"AGAAAAAAAAAA22": {Number: 22, Route: messages.RouteRef{PublicID: "RTAAAAAAAAAAA9"}}}},
		tester: &fakeTester{steps: []delivery.TestStep{{Name: "message", ErrorClass: "none"},
			{Name: "press", ErrorClass: "none"}}}}
	s.writer.Samples, s.writer.Log = e.samples, logging.New(e.log, logging.LevelInfo)
	s.writer.Testers = map[string]Tester{TypeMattermost: e.tester, TypeTelegram: e.tester, TypeWebhook: e.tester}
	return e
}

// TestDestinationTest is C-16.FR-1, FR-5 and AC-1 at the service: the example source reaches the Tester of the type,
// with the Destination and the person; the result keeps every step and the health; the test is recorded once as
// destination.tested with the source and each step's class, and logged; its requests run under the kind test with the
// Destination and a run of their own, which the result names (C-23.FR-2, FR-5).
func TestDestinationTest(t *testing.T) {
	e := newTestEnv(t)
	res, err := e.s.Test(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample})
	if err != nil || len(res.Steps) != 2 || res.Health.State != "healthy" || len(*e.healed) != 0 {
		t.Fatalf("test %+v %v", res, err)
	}
	if !regexp.MustCompile(`^CR[0-9A-HJKMNP-TV-Z]{12}$`).MatchString(res.Run) ||
		e.tester.links[0] != (outbound.Links{Destination: 1, Check: "test", Run: res.Run}) {
		t.Errorf("run %q, links %+v", res.Run, e.tester.links)
	}
	in := e.tester.ins[0]
	if in.Destination.ID != 1 || in.Destination.Type != TypeMattermost || in.Source.Title != "example" ||
		in.Actor.Person.PublicID != "USAAAAAAAAAAA1" || in.Actor.Transport != saver.Transport {
		t.Errorf("input %+v", in)
	}
	if len(e.w.audit) != 1 || e.w.audit[0].Action != ActionTested || e.w.audit[0].ResourcePublicID.String !=
		"DSAAAAAAAAAAA1" {
		t.Fatalf("audit %+v", e.w.audit)
	}
	var details map[string]any
	_ = json.Unmarshal(e.w.audit[0].Details, &details)
	if b, _ := json.Marshal(details); string(b) != `{"source":{"kind":"example"},"steps":[{"error_class":"none",`+
		`"name":"message"},{"error_class":"none","name":"press"}]}` {
		t.Errorf("details %s", b)
	}
	if !strings.Contains(e.log.String(), `"event":"destination_tested"`) ||
		!strings.Contains(e.log.String(), `"steps":"message:none,press:none"`) {
		t.Errorf("log %s", e.log)
	}
	// A recent Alert Group of a Route of the Destination.
	again, err := e.s.Test(t.Context(), saver, "DSAAAAAAAAAAA1", Source{Kind: SourceAlertGroup,
		AlertGroupID: " AGAAAAAAAAAA21 "})
	if err != nil || e.tester.ins[1].Source.Number != 21 || again.Run == res.Run || e.tester.links[1].Run != again.Run {
		t.Fatalf("alert group %v, run %q", err, again.Run)
	}
	_ = json.Unmarshal(e.w.audit[1].Details, &details)
	if src := details["source"].(map[string]any); src["alert_group_id"] != "AGAAAAAAAAAA21" {
		t.Errorf("source %v", src)
	}
}

// TestDestinationTestBroken is C-16.FR-7 and AC-5: a test whose every step succeeded ends the Broken state and answers
// the health after it; a failed test changes nothing, and both are recorded.
func TestDestinationTestBroken(t *testing.T) {
	e := newTestEnv(t)
	e.tester.steps = []delivery.TestStep{{Name: "message", ErrorClass: "fatal", Error: "kicked"}}
	res, err := e.s.Test(t.Context(), saver, "DSAAAAAAAAAAA2", Source{Kind: SourceExample})
	if err != nil || res.Health.State != "broken" || len(*e.healed) != 0 || len(e.w.audit) != 1 {
		t.Fatalf("failed %+v %v %v", res, err, *e.healed)
	}
	e.tester.steps = []delivery.TestStep{{Name: "message", ErrorClass: "none"}}
	res, err = e.s.Test(t.Context(), saver, "DSAAAAAAAAAAA2", Source{Kind: SourceExample})
	if err != nil || res.Health.State != "healthy" || len(*e.healed) != 1 || (*e.healed)[0] != 2 ||
		len(e.w.audit) != 2 {
		t.Fatalf("passed %+v %v %v", res, err, *e.healed)
	}
	// No steps is no success.
	e.store.rows[1].Health = "broken"
	e.tester.steps = nil
	if res, _ := e.s.Test(t.Context(), saver, "DSAAAAAAAAAAA2", Source{Kind: SourceExample}); res.Health.State !=
		"broken" {
		t.Errorf("no steps %+v", res)
	}
}

// TestDestinationTestRefusals: a source that is not an Alert Group of a Route of the Destination is unknown_id, one
// without its id required, another kind invalid_format; an unknown Destination is ErrNotFound; and failures of the
// sources, the Tester, the end of the Broken state and the Audit log are errors, with nothing recorded before.
func TestDestinationTestRefusals(t *testing.T) {
	e := newTestEnv(t)
	ctx := t.Context()
	for _, c := range []struct {
		src     Source
		pointer string
		code    string
	}{
		{Source{Kind: SourceAlertGroup, AlertGroupID: "AGAAAAAAAAAA22"}, "/source/alert_group_id", CodeUnknownID},
		{Source{Kind: SourceAlertGroup, AlertGroupID: "AGAAAAAAAAAA99"}, "/source/alert_group_id", CodeUnknownID},
		{Source{Kind: SourceAlertGroup}, "/source/alert_group_id", CodeRequired},
		{Source{Kind: "other"}, "/source/kind", CodeInvalidFormat},
	} {
		_, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA1", c.src)
		fe, ok := errors.AsType[*FieldError](err)
		if !ok || fe.Pointer != c.pointer || fe.Code != c.code {
			t.Errorf("%+v: %v", c.src, err)
		}
		if _, err := e.s.Preview(ctx, "DSAAAAAAAAAAA1", c.src); !errors.As(err, &fe) {
			t.Errorf("preview %+v: %v", c.src, err)
		}
	}
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA9", Source{Kind: SourceExample}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown %v", err)
	}
	e.samples.err = errBoom
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}); !errors.Is(err, errBoom) {
		t.Errorf("samples %v", err)
	}
	e.samples.err = nil
	e.tester.err = errBoom
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}); !errors.Is(err, errBoom) {
		t.Errorf("tester %v", err)
	}
	if _, err := e.s.Preview(ctx, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}); !errors.Is(err, errBoom) {
		t.Errorf("preview tester %v", err)
	}
	e.tester.err = nil
	if len(e.w.audit) != 0 {
		t.Errorf("recorded %+v", e.w.audit)
	}
	e.w.auditErr = errBoom
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}); !errors.Is(err, errBoom) {
		t.Errorf("audit %v", err)
	}
	e.w.auditErr = nil
	e.tester.steps = []delivery.TestStep{{Name: "message", ErrorClass: "none"}}
	e.store.rows[1].ID = 99 // the end of its Broken state fails
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA2", Source{Kind: SourceExample}); !errors.Is(err, errBoom) {
		t.Errorf("healthy %v", err)
	}
	e.store.rows[1].ID = 2
	e.store.fail["ListDestinationRoutes"] = nil
	calls := 0
	e.s.writer.Healthy = func(context.Context, int64) error {
		calls++
		e.store.fail["GetDestination"] = errBoom
		return nil
	}
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA2", Source{Kind: SourceExample}); !errors.Is(err, errBoom) ||
		calls != 1 {
		t.Errorf("read after %v", err)
	}
	delete(e.store.fail, "GetDestination")
	delete(e.s.writer.Testers, TypeMattermost)
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}); err == nil {
		t.Error("a type without a tester")
	}
}

// TestDestinationPreview is C-16.FR-4 at the service: the items of the Tester of the type, nothing recorded.
func TestDestinationPreview(t *testing.T) {
	e := newTestEnv(t)
	text := "#1 example"
	e.tester.items = []delivery.PreviewItem{{Name: "message", Format: "markdown", Text: &text}}
	items, err := e.s.Preview(t.Context(), "DSAAAAAAAAAAA3", Source{Kind: SourceExample})
	if err != nil || len(items) != 1 || *items[0].Text != text || len(e.w.audit) != 0 ||
		e.tester.ins[0].Destination.Type != TypeWebhook {
		t.Fatalf("preview %+v %v", items, err)
	}
	if _, err := e.s.Preview(t.Context(), "DSAAAAAAAAAAA9", Source{Kind: SourceExample}); !errors.Is(err,
		ErrNotFound) {
		t.Errorf("unknown %v", err)
	}
}

// unsavedLayout is the layout of C-38.AC-2 as the editor sends it: Severity, Started, "Firing / total" and the label
// cluster, the Alert list before the key labels, the description hidden.
func unsavedLayout() *routing.MessageLayout {
	l := routing.DefaultMessageLayout()
	l.Order = []string{routing.BlockFields, routing.BlockText, routing.BlockAlerts, routing.BlockLabels}
	l.Fields = []routing.LayoutField{{Field: routing.FieldSeverity}, {Field: routing.FieldStarted},
		{Field: routing.FieldFiringTotal}, {Field: routing.FieldLabel, Label: "cluster"}}
	l.ShowDescription = false
	return &l
}

// layoutEnv is the environment of the tests with an unsaved layout: the Bridge and Slack Destinations besides the
// Mattermost, Telegram and webhook ones, each a Destination of the Route RTAAAAAAAAAAA1, which the samples render
// as the Route "payments" in Russian; the Alert Group AGAAAAAAAAAA21 has its Route's own layout.
func layoutEnv(t *testing.T) (*testEnv, *messages.LayoutSettings) {
	t.Helper()
	e := newTestEnv(t)
	e.store.rows = append(e.store.rows, bridgeRow(), slackRow())
	for id := int64(2); id <= 5; id++ {
		e.store.routes = append(e.store.routes, dbgen.ListDestinationRoutesRow{DestinationID: id,
			PublicID: "RTAAAAAAAAAAA1", Name: "payments"})
	}
	e.s.writer.Testers[TypeBridge], e.s.writer.Testers[TypeSlack] = e.tester, e.tester
	saved := messages.LayoutSettings(*unsavedLayout())
	e.samples.groups["AGAAAAAAAAAA21"].Route.Layout = &saved
	e.samples.routes = map[string]messages.RouteRef{"RTAAAAAAAAAAA1": {PublicID: "RTAAAAAAAAAAA1",
		Name: "payments", Language: "ru"}}
	return e, &saved
}

// TestDestinationTestLayout is C-38.FR-7, FR-17, AC-9 and AC-12 and C-16.FR-1 as revised for L2 at the service.
// Without a layout the source reaches the Tester as Samples read it — an Alert Group with its Route's own layout, the
// example with none, which is Muster's default — and a route_id is not read. With an unsaved layout and a Route of the
// Destination, an Alert Group of another Route reaches the Tester of each type — Mattermost, Telegram, a Bridge, Slack
// and an outgoing webhook, which ignores the layout and runs its steps — rendered as that Route with the layout and
// with the Destination's buttons, and so does the example. The Audit log entry destination.tested names the source,
// the Route and message_layout, the layout as given, with empty lists rather than null ones.
func TestDestinationTestLayout(t *testing.T) {
	e, saved := layoutEnv(t)
	ctx := t.Context()
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA1", Source{Kind: SourceAlertGroup,
		AlertGroupID: "AGAAAAAAAAAA21", RouteID: "RTAAAAAAAAAAA9"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}); err != nil {
		t.Fatal(err)
	}
	if in := e.tester.ins[0]; in.Source.Route.Layout != saved || in.Source.Route.PublicID != "RTAAAAAAAAAAA1" ||
		e.tester.ins[1].Source.Route.Layout != nil || len(e.samples.as) != 0 {
		t.Fatalf("the saved layouts: %+v, %+v, %v", in.Source.Route, e.tester.ins[1].Source.Route, e.samples.as)
	}
	var details map[string]any
	_ = json.Unmarshal(e.w.audit[0].Details, &details)
	if _, ok := details["message_layout"]; ok || details["route_id"] != nil {
		t.Errorf("a test with the saved layout %v", details)
	}

	layout := unsavedLayout()
	layout.AlertsListed = 3
	for _, id := range []string{"DSAAAAAAAAAAA1", "DSAAAAAAAAAAA2", "DSAAAAAAAAAAA4", "DSAAAAAAAAAAA5",
		"DSAAAAAAAAAAA3"} {
		n, audits := len(e.tester.ins), len(e.w.audit)
		res, err := e.s.Test(ctx, saver, id, Source{Kind: SourceAlertGroup, AlertGroupID: "AGAAAAAAAAAA22",
			Layout: layout, RouteID: " RTAAAAAAAAAAA1 "})
		if err != nil || len(res.Steps) != 2 || len(e.tester.ins) != n+1 || len(e.w.audit) != audits+1 {
			t.Fatalf("%s: %+v %v", id, res, err)
		}
		in := e.tester.ins[n]
		if in.Destination.PublicID != id || in.Source.Number != 22 || in.Source.Route.PublicID != "RTAAAAAAAAAAA1" ||
			in.Source.Route.Language != "ru" || in.Source.Route.Layout == nil ||
			!routing.MessageLayout(*in.Source.Route.Layout).Equal(*layout) || in.Source.Buttons == nil {
			t.Errorf("%s: input %+v", id, in.Source)
		}
		var details map[string]any
		_ = json.Unmarshal(e.w.audit[audits].Details, &details)
		b, _ := json.Marshal(details)
		if string(b) != `{"message_layout":{"alerts_listed":3,"fields":[{"field":"severity"},{"field":"started"},`+
			`{"field":"firing_total"},{"field":"label","label":"cluster"}],"order":["fields","text","alerts",`+
			`"labels"],"show_alerts":true,"show_description":false,"show_labels":true,"show_links":true,`+
			`"show_summary":true},"route_id":"RTAAAAAAAAAAA1","source":{"alert_group_id":"AGAAAAAAAAAA22",`+
			`"kind":"alert_group"},"steps":[{"error_class":"none","name":"message"},`+
			`{"error_class":"none","name":"press"}]}` {
			t.Errorf("%s: details %s", id, b)
		}
	}
	if !slices.Equal(e.samples.as, []string{"RTAAAAAAAAAAA1", "RTAAAAAAAAAAA1", "RTAAAAAAAAAAA1",
		"RTAAAAAAAAAAA1", "RTAAAAAAAAAAA1"}) {
		t.Errorf("rendered as %v", e.samples.as)
	}
	// The example, with a layout without fields, which the Audit log records with an empty list.
	n := len(e.tester.ins)
	bare := unsavedLayout()
	bare.Fields = nil
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample, Layout: bare,
		RouteID: "RTAAAAAAAAAAA1"}); err != nil {
		t.Fatal(err)
	}
	if in := e.tester.ins[n]; in.Source.Title != "example" || in.Source.Route.Layout == nil ||
		in.Source.Route.Name != "payments" {
		t.Errorf("the example with the unsaved layout %+v", in.Source)
	}
	if got := string(e.w.audit[len(e.w.audit)-1].Details); !strings.Contains(got,
		`"message_layout":{"order":["fields","text","alerts","labels"],"fields":[],"show_summary":true,`+
			`"show_description":false,"show_labels":true,"show_alerts":true,"alerts_listed":5,"show_links":true}`) {
		t.Errorf("the layout as given in the Audit log: %s", got)
	}
}

// TestDestinationTestLayoutRefusals is C-38.FR-17 and C-38.FR-4 at the service: an unsaved layout without its Route is
// required at /route_id, an invalid one gets routing's codes at its pointers under /message_layout, a Route that is
// not one of the Destination's or no longer exists is unknown_id at /route_id, and an unknown Alert Group stays
// unknown_id, as does one past retention.alert_details, which the editor's preview no longer offers (C-38.FR-11); a
// failing read of the Route is an error; none of them tests or records anything. Without a layout, the Destination
// test still renders an Alert Group of its Route past retention.
func TestDestinationTestLayoutRefusals(t *testing.T) {
	e, _ := layoutEnv(t)
	ctx := t.Context()
	e.store.routes = append(e.store.routes, dbgen.ListDestinationRoutesRow{DestinationID: 1,
		PublicID: "RTAAAAAAAAAAA7", Name: "gone"})
	e.samples.groups["AGAAAAAAAAAA23"] = &messages.Source{Number: 23,
		Route: messages.RouteRef{PublicID: "RTAAAAAAAAAAA1"}}
	e.samples.removed = map[string]bool{"AGAAAAAAAAAA23": true}
	zero, twice := unsavedLayout(), unsavedLayout()
	zero.AlertsListed = 0
	twice.Order = []string{routing.BlockFields, routing.BlockFields, routing.BlockAlerts, routing.BlockLabels}
	group := func(id string) Source { return Source{Kind: SourceAlertGroup, AlertGroupID: id} }
	with := func(src Source, l *routing.MessageLayout, route string) Source {
		src.Layout, src.RouteID = l, route
		return src
	}
	for _, c := range []struct {
		src     Source
		pointer string
		code    string
	}{
		{with(group("AGAAAAAAAAAA22"), unsavedLayout(), ""), "/route_id", CodeRequired},
		{with(Source{Kind: SourceExample}, unsavedLayout(), "  "), "/route_id", CodeRequired},
		{with(group("AGAAAAAAAAAA22"), zero, "RTAAAAAAAAAAA1"), "/message_layout/alerts_listed", "out_of_range"},
		{with(group("AGAAAAAAAAAA22"), twice, "RTAAAAAAAAAAA1"), "/message_layout/order/1", "duplicate"},
		{with(group("AGAAAAAAAAAA22"), unsavedLayout(), "RTAAAAAAAAAAA9"), "/route_id", CodeUnknownID},
		{with(group("AGAAAAAAAAAA22"), unsavedLayout(), "RTAAAAAAAAAAA7"), "/route_id", CodeUnknownID},
		{with(group("AGAAAAAAAAAA99"), unsavedLayout(), "RTAAAAAAAAAAA1"), "/source/alert_group_id", CodeUnknownID},
		{with(group("AGAAAAAAAAAA23"), unsavedLayout(), "RTAAAAAAAAAAA1"), "/source/alert_group_id", CodeUnknownID},
	} {
		_, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA1", c.src)
		pointer, code := "", ""
		if fe, ok := errors.AsType[*FieldError](err); ok {
			pointer, code = fe.Pointer, fe.Code
		} else if fe, ok := errors.AsType[*routing.FieldError](err); ok {
			pointer, code = fe.Pointer, fe.Code
		}
		if pointer != c.pointer || code != c.code {
			t.Errorf("%+v: %v", c.src, err)
		}
	}
	e.samples.asErr = errBoom
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA1", with(group("AGAAAAAAAAAA22"), unsavedLayout(),
		"RTAAAAAAAAAAA1")); !errors.Is(err, errBoom) {
		t.Errorf("the read of the route %v", err)
	}
	if len(e.tester.ins) != 0 || len(e.w.audit) != 0 {
		t.Errorf("tested %d, recorded %d", len(e.tester.ins), len(e.w.audit))
	}
	e.samples.asErr = nil
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA1", group("AGAAAAAAAAAA23")); err != nil ||
		len(e.tester.ins) != 1 || e.tester.ins[0].Source.Number != 23 {
		t.Errorf("past retention without a layout: %v", err)
	}
}

// TestDestinationTestButtons is C-16.FR-4 revised for L2 and C-28.FR-9 at the service: the test and the preview of a
// Destination render its button set — its own, else the Organization's, which a Destination "As in the Organization"
// follows — on the source the Tester receives and on the Destination it names.
func TestDestinationTestButtons(t *testing.T) {
	e := newTestEnv(t)
	ctx := t.Context()
	org := `{"all": false, "items": [{"button": "acknowledge"}]}`
	e.store.rows[0].OrganizationButtons = []byte(org)
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}); err != nil {
		t.Fatal(err)
	}
	want := []buttons.Item{{Button: buttons.ItemAcknowledge}}
	in := e.tester.ins[0]
	if in.Source.Buttons == nil || in.Source.Buttons.All || !slices.Equal(in.Source.Buttons.Items, want) ||
		in.Destination.Buttons == nil || !slices.Equal(in.Destination.Buttons.Items, want) {
		t.Errorf("as in the organization: %+v, %+v", in.Source.Buttons, in.Destination.Buttons)
	}
	e.store.rows[0].Buttons = []byte(`[{"button": "resolve"}, {"button": "snooze", "snooze_seconds": 3600}]`)
	if _, err := e.s.Preview(ctx, "DSAAAAAAAAAAA1", Source{Kind: SourceAlertGroup,
		AlertGroupID: "AGAAAAAAAAAA21"}); err != nil {
		t.Fatal(err)
	}
	want = []buttons.Item{{Button: buttons.ItemResolve}, {Button: buttons.ItemSnooze, SnoozeSeconds: 3600}}
	if in := e.tester.ins[1]; in.Source.Buttons == nil || in.Source.Number != 21 ||
		!slices.Equal(in.Source.Buttons.Items, want) {
		t.Errorf("its own set in the preview: %+v", in.Source.Buttons)
	}
	e.store.rows[0].Buttons, e.store.rows[0].OrganizationButtons = nil, nil
	if _, err := e.s.Test(ctx, saver, "DSAAAAAAAAAAA1", Source{Kind: SourceExample}); err != nil ||
		!e.tester.ins[2].Source.Buttons.All {
		t.Errorf("every button: %v, %+v", err, e.tester.ins[2].Source.Buttons)
	}
}

// TestSaveBrokenWebhookProbes is the note of S-047 (C-11.FR-9): saving a Broken outgoing webhook, changed or not, makes
// its probe due at once; a healthy one is not probed; a probe that cannot be scheduled fails the save's answer.
func TestSaveBrokenWebhookProbes(t *testing.T) {
	e := newTestEnv(t)
	var probed []int64
	e.s.writer.Probe = func(_ context.Context, id int64) error {
		probed = append(probed, id)
		if id == 99 {
			return errBoom
		}
		return nil
	}
	ctx := t.Context()
	in := webhookInput("hook", "https://example.org/v2")
	if _, err := e.s.Update(ctx, saver, "DSAAAAAAAAAAA3", nil, in); err != nil || len(probed) != 0 {
		t.Fatalf("healthy %v %v", err, probed)
	}
	e.store.rows[2].Health = "broken"
	if _, err := e.s.Update(ctx, saver, "DSAAAAAAAAAAA3", nil, in); err != nil || len(probed) != 1 || probed[0] != 3 {
		t.Fatalf("changed %v %v", err, probed)
	}
	e.store.rows[2].LimiterLimit, e.store.rows[2].LimiterPerSeconds = 5, 1
	e.store.rows[2].WebhookEventsConfig = in.Webhook.Events.JSON()
	e.store.rows[2].Proxy, e.store.rows[2].ProxyPasswordSet = []byte(`{"enabled":false}`), false
	sets := len(e.w.hookSets)
	if _, err := e.s.Update(ctx, saver, "DSAAAAAAAAAAA3", nil, in); err != nil || len(probed) != 2 ||
		len(e.w.hookSets) != sets {
		t.Fatalf("unchanged %v %v %d", err, probed, len(e.w.hookSets)-sets)
	}
	e.store.rows[2].ID = 99
	if _, err := e.s.Update(ctx, saver, "DSAAAAAAAAAAA3", nil, in); !errors.Is(err, errBoom) {
		t.Errorf("failed probe %v", err)
	}
	e.s.writer.Probe = nil
	if _, err := e.s.Update(ctx, saver, "DSAAAAAAAAAAA3", nil, in); err != nil {
		t.Errorf("without a probe %v", err)
	}
}
func TestDestinationProfileAudit(t *testing.T) {
	e := newTestEnv(t)
	d, err := e.s.Get(t.Context(), "DSAAAAAAAAAAA1")
	if err != nil {
		t.Fatal(err)
	}
	p := &delivery.ProfileTest{Message: messages.Message{Body: &messages.Body{Text: "PRIVATE TITLE"}}, ConnectionID: 1, DestinationID: d.ID, DestinationVersion: d.Version, Chat: *d.MattermostChannelID, Check: func(context.Context) error { return nil }}
	src := Source{Kind: "profile_draft", Profile: p}
	p.DestinationVersion++
	if _, err := e.s.Test(t.Context(), saver, d.PublicID, src); !errors.Is(err, ErrVersionMismatch) || len(e.tester.ins) > 0 {
		t.Fatalf("stale binding: %v", err)
	}
	p.DestinationVersion--
	if _, err := e.s.Test(t.Context(), saver, d.PublicID, src); err != nil {
		t.Fatal(err)
	}
	if len(e.tester.ins) != 1 || e.tester.ins[0].Source != nil || e.tester.ins[0].Profile != p || len(e.w.audit) != 1 {
		t.Fatal("unexpected source or writes")
	}
	details := string(e.w.audit[0].Details)
	if !strings.Contains(details, "profile_draft") || strings.Contains(details+e.log.String(), "PRIVATE TITLE") {
		t.Fatalf("unsafe audit %s", details)
	}
}
func (w *fakeWriter) LockTestBinding(context.Context, dbgen.LockTestBindingParams) (int64, error) {
	return 0, pgx.ErrNoRows
}

func (w *saveWriter) LockTestBinding(_ context.Context, p dbgen.LockTestBindingParams) (int64, error) {
	if err := w.fail["LockTestBinding"]; err != nil {
		return 0, err
	}
	if w.versions["DSAAAAAAAAAAA1"] != p.DestinationVersion || p.ConnectionID != 5 || p.ConnectionVersion != 7 || p.OrgID != 1 {
		return 0, pgx.ErrNoRows
	}
	return p.DestinationID, nil
}

func TestDestinationProfileLateSuccess(t *testing.T) {
	e := newTestEnv(t)
	d, err := e.s.Get(t.Context(), "DSAAAAAAAAAAA1")
	if err != nil {
		t.Fatal(err)
	}
	p := &delivery.ProfileTest{ConnectionID: 5, ConnectionVersion: 7, DestinationID: d.ID, DestinationVersion: d.Version, Chat: *d.MattermostChannelID, Check: func(context.Context) error { return nil }}
	src := Source{Kind: "profile_draft", Profile: p}
	e.store.rows[0].Health = "broken"
	recovered := false
	e.s.writer.TestHealthy = func(_ context.Context, _ dbgen.DBTX, id int64) (func(context.Context), error) {
		if id != d.ID {
			t.Fatal("wrong destination")
		}
		e.store.rows[0].Health = "healthy"
		return func(context.Context) { recovered = true }, nil
	}
	e.w.versions[d.PublicID]++
	if got, err := e.s.Test(t.Context(), saver, d.PublicID, src); err != nil || got.Health.State != "broken" || recovered {
		t.Fatalf("healed replacement %+v %v", got, err)
	}
	e.w.versions[d.PublicID]--
	e.tester.steps[1].ErrorClass = "fatal"
	if got, err := e.s.Test(t.Context(), saver, d.PublicID, src); err != nil || got.Health.State != "broken" || recovered {
		t.Fatalf("failed press %+v %v", got, err)
	}
	e.tester.steps[1].ErrorClass = "none"
	if got, err := e.s.Test(t.Context(), saver, d.PublicID, src); err != nil || got.Health.State != "healthy" || !recovered {
		t.Fatalf("same address %+v %v", got, err)
	}
}

func TestTelegramDraftAddress(t *testing.T) {
	e := newTestEnv(t)
	d, err := e.s.Get(t.Context(), "DSAAAAAAAAAAA1")
	if err != nil {
		t.Fatal(err)
	}
	channel, discussion := "-1001", "-1002"
	d.Type, d.TelegramChannelChatID, d.TelegramDiscussionGroupID = TypeTelegram, &channel, &discussion
	p := &delivery.ProfileTest{DestinationID: d.ID, DestinationVersion: d.Version, Chat: channel, Discussion: discussion, Check: func(context.Context) error { return nil }}
	src := Source{Kind: "profile_draft", Profile: p}
	if in, err := e.s.input(t.Context(), d, src); err != nil || in.Profile != p || in.Source != nil {
		t.Fatalf("checked pair %+v %v", in, err)
	}
	for _, pair := range [][2]string{{"-1001", "-1001"}, {"-1001", "-1003"}, {"-1003", "-1002"}, {"", "-1002"}, {"-1001", "0"}} {
		channel, discussion = pair[0], pair[1]
		if _, err := e.s.input(t.Context(), d, src); !errors.Is(err, ErrVersionMismatch) {
			t.Fatalf("accepted %v: %v", pair, err)
		}
	}
}

func TestSlackDraftAddress(t *testing.T) {
	e := newTestEnv(t)
	channel := "C0ALERTS"
	d := Destination{ID: 7, Type: TypeSlack, SlackChannelID: &channel, Version: 3}
	p := &delivery.ProfileTest{DestinationID: d.ID, DestinationVersion: d.Version, Chat: channel, Check: func(context.Context) error { return nil }}
	src := Source{Kind: "profile_draft", Profile: p}
	if in, err := e.s.input(t.Context(), d, src); err != nil || in.Profile != p || in.Source != nil {
		t.Fatalf("checked channel %+v %v", in, err)
	}
	for _, replacement := range []string{"", "C0OTHER"} {
		channel = replacement
		if _, err := e.s.input(t.Context(), d, src); !errors.Is(err, ErrVersionMismatch) {
			t.Fatalf("accepted replacement %q: %v", replacement, err)
		}
	}
}
