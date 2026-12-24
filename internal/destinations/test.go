// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package destinations

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/routing"
)

// The Audit log action of a Destination test (C-16.FR-5).
const ActionTested = "destination.tested"

// ErrNoTester is a test or a preview of a Destination whose type has no Tester in this build: the API answers 501.
var ErrNoTester = errors.New("this build has no test of destinations of this type")

// The kinds of the source of a test or a preview (TestSource).
const (
	SourceAlertGroup = "alert_group"
	SourceExample    = "example"
)

// The JSON pointers of the source of a test or a preview, and of the Route of an unsaved layout.
const (
	pointerSourceKind  = "/source/kind"
	pointerSourceGroup = "/source/alert_group_id"
	pointerRoute       = "/route_id"
)

// Source is the source of a test or a preview (TestSource): a recent Alert Group of one of the Destination's Routes,
// by its public_id, or the built-in example. A test from the message layout editor also carries the unsaved Layout of
// the Route RouteID, which must be one of the Destination's (C-38.FR-17): its source may then be an Alert Group of any
// Route that the editor's preview offers, rendered as if that Route had taken it. A nil Layout renders with the
// source's own, and RouteID is not read.
type Source struct {
	Profile      *delivery.ProfileTest
	Kind         string
	AlertGroupID string
	Layout       *routing.MessageLayout
	RouteID      string
}

// Samples read the Alert Group a test or a preview renders, declared by their consumer; *messages.Renderer implements
// them. An unknown Alert Group is messages.ErrNotFound; TestPreviewed reads one as the editor's preview offers it, and
// one past retention.alert_details is messages.ErrDetailsRemoved. TestAs renders a source as if the Route routeID had
// taken it with an unsaved layout; an unknown Route is messages.ErrRouteNotFound.
type Samples interface {
	TestSample(ctx context.Context, publicID string) (*messages.Source, error)
	TestPreviewed(ctx context.Context, publicID string) (*messages.Source, error)
	TestExample(ctx context.Context) (*messages.Source, error)
	TestAs(ctx context.Context, src *messages.Source, routeID string, layout messages.LayoutSettings) error
}

// Tester runs the test of one Destination type through the interactive path and renders its preview without sending
// anything (C-16), declared by its consumer; *mattermost.Tester, *telegram.Tester, *bridge.Tester, *slack.Tester and
// *webhooks.Tester implement it.
// An error is a failure of Muster itself, never of the Destination, whose failures are the steps' classes.
type Tester interface {
	Test(ctx context.Context, in delivery.TestInput) ([]delivery.TestStep, error)
	Preview(ctx context.Context, in delivery.TestInput) ([]delivery.PreviewItem, error)
}

// TestResult is the result of testDestination: each step, the health after the test, and the check run its requests
// share in the Request log (C-23.FR-5).
type TestResult struct {
	Steps  []delivery.TestStep
	Health Health
	Run    string
}

// Test runs the Destination test of the Destination publicID from s (C-16.FR-1 to FR-3, FR-5, FR-7): one test message
// to a messenger, or the test event and the "create" request of an outgoing webhook, through the interactive path. A
// step that found no limiter token in time is limited and sent nothing; the operation still succeeds. When every step
// succeeded on a Broken Destination its Broken state ends, as after a successful probe; a failed test changes nothing.
// The test message shows the layout of its source's Route, Muster's default for the example, or the unsaved layout of
// src (C-38.FR-7, FR-17), which an outgoing webhook ignores; it mentions nobody and changes no Desired state and no
// Route. Every test is recorded in the Audit log as destination.tested, with the source, each step's class and, for
// an unsaved layout, the Route and the layout as given — stored nowhere else — and logged as destination_tested; its
// requests are recorded as the kind test with the Destination under one check run, which the result names (C-23.FR-2,
// FR-5).
func (s *Service) Test(ctx context.Context, r Requester, publicID string, src Source) (TestResult, error) {
	d, tester, err := s.tester(ctx, publicID)
	if err != nil {
		return TestResult{}, err
	}
	in, err := s.input(ctx, d, src)
	if err != nil {
		return TestResult{}, err
	}
	in.Actor = groups.Actor{Kind: r.Actor.Kind, Transport: r.Transport, Person: r.Actor, Address: r.Address}
	ctx, run := outbound.StartCheck(ctx, outbound.CheckTest, d.ID)
	steps, err := tester.Test(ctx, in)
	if err != nil {
		return TestResult{}, fmt.Errorf("test destination %s: %w", d.PublicID, err)
	}
	if err := s.recordTest(ctx, r, d, src, steps); err != nil {
		return TestResult{}, err
	}
	out := TestResult{Steps: steps, Health: d.Health, Run: run}
	if passed(steps) && d.Health.State == healthBroken {
		if err := s.testHealthy(ctx, d, src.Profile); err != nil {
			return TestResult{}, err
		}
		after, err := s.Get(ctx, publicID)
		if err != nil {
			return TestResult{}, err
		}
		out.Health = after.Health
	}
	return out, nil
}

// Check and recover within the same transaction. The old test continues
// to use the original health hook. A changed binding is a different test.
func (s *Service) testHealthy(ctx context.Context, d Destination, p *delivery.ProfileTest) error {
	if p == nil {
		return s.healthy(ctx, d.ID)
	}
	var after func(context.Context)
	err := s.writer.Writer.InTx(ctx, func(q TxQueries) error {
		after = nil
		id, err := q.LockTestBinding(ctx, dbgen.LockTestBindingParams{
			OrgID: s.orgID, DestinationID: d.ID, DestinationVersion: p.DestinationVersion,
			ConnectionID: p.ConnectionID, ConnectionVersion: p.ConnectionVersion, Chat: p.Chat, Discussion: p.Discussion, Channel: d.Type,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("check the tested Destination: %w", err)
		}
		after, err = s.writer.TestHealthy(ctx, q.DB(), id)
		return err
	})
	if err == nil && after != nil {
		after(ctx)
	}
	return err
}

// passed reports whether a test had steps and each succeeded.
func passed(steps []delivery.TestStep) bool {
	return len(steps) > 0 && !slices.ContainsFunc(steps, func(st delivery.TestStep) bool { return !st.OK() })
}

// tester reads the Destination publicID and the Tester of its type; a type without one is ErrNoTester.
func (s *Service) tester(ctx context.Context, publicID string) (Destination, Tester, error) {
	d, err := s.Get(ctx, publicID)
	if err != nil {
		return Destination{}, nil, err
	}
	t := s.writer.Testers[d.Type]
	if t == nil {
		return Destination{}, nil, fmt.Errorf("%w: %s", ErrNoTester, d.Type)
	}
	if s.writer.Samples == nil {
		return Destination{}, nil, fmt.Errorf("no samples for the test of destination %s", d.PublicID)
	}
	return d, t, nil
}

// input is the test or preview of d from the source src, which shows the buttons of d's button set (C-16.FR-4,
// C-28.FR-9): an Alert Group that is not of one of the Destination's Routes is unknown_id at /source/alert_group_id,
// as one that does not exist, unless src carries an unsaved layout, with which any Alert Group of the Organization
// that the editor's preview offers renders as if the layout's Route had taken it (C-38.FR-17, testRoute); one resolved
// longer than retention.alert_details ago, which the preview refuses, is then unknown_id too (C-38.FR-11).
func (s *Service) input(ctx context.Context, d Destination, src Source) (delivery.TestInput, error) {
	route, err := testRoute(d, src)
	if err != nil {
		return delivery.TestInput{}, err
	}
	set := d.EffectiveButtons()
	in := delivery.TestInput{Destination: delivery.Destination{ID: d.ID, PublicID: d.PublicID, Name: d.Name,
		Type: d.Type, Buttons: &set}}
	if p := src.Profile; p != nil {
		chat, discussion := d.ProfileAddress()
		if d.ID != p.DestinationID || d.Version != p.DestinationVersion ||
			chat == "" || chat != p.Chat || discussion != p.Discussion || p.Check == nil {
			return delivery.TestInput{}, ErrVersionMismatch
		}
		in.Profile = p
		return in, nil
	}
	switch src.Kind {
	case SourceExample:
		in.Source, err = s.writer.Samples.TestExample(ctx)
	case SourceAlertGroup:
		id := strings.TrimSpace(src.AlertGroupID)
		if id == "" {
			return delivery.TestInput{}, &FieldError{Pointer: pointerSourceGroup, Code: CodeRequired,
				Detail: "The source alert_group needs an alert_group_id."}
		}
		if src.Layout == nil {
			in.Source, err = s.writer.Samples.TestSample(ctx, id)
		} else {
			in.Source, err = s.writer.Samples.TestPreviewed(ctx, id)
		}
		if errors.Is(err, messages.ErrDetailsRemoved) {
			return delivery.TestInput{}, &FieldError{Pointer: pointerSourceGroup, Code: CodeUnknownID,
				Detail: "The details of this Alert Group are past retention; the preview offers it no more."}
		}
		if errors.Is(err, messages.ErrNotFound) || (err == nil && src.Layout == nil && !slices.ContainsFunc(d.Routes,
			func(r RouteRef) bool { return r.PublicID == in.Source.Route.PublicID })) {
			return delivery.TestInput{}, &FieldError{Pointer: pointerSourceGroup, Code: CodeUnknownID,
				Detail: "No such Alert Group of a Route of this Destination."}
		}
	default:
		return delivery.TestInput{}, &FieldError{Pointer: pointerSourceKind, Code: CodeInvalidFormat,
			Detail: "The source is alert_group or example."}
	}
	if err != nil {
		return delivery.TestInput{}, fmt.Errorf("read the source of the test: %w", err)
	}
	if src.Layout != nil {
		err := s.writer.Samples.TestAs(ctx, in.Source, route, messages.LayoutSettings(*src.Layout))
		if errors.Is(err, messages.ErrRouteNotFound) {
			return delivery.TestInput{}, routeUnknown()
		}
		if err != nil {
			return delivery.TestInput{}, fmt.Errorf("read the route of the test: %w", err)
		}
	}
	in.Source.Buttons = &set
	return in, nil
}

// routeUnknown is a route_id that names no Route of the Destination.
func routeUnknown() error {
	return &FieldError{Pointer: pointerRoute, Code: CodeUnknownID, Detail: "No such Route of this Destination."}
}

// testRoute is the Route of the unsaved layout of src, empty for a source without one (C-38.FR-17): the layout needs
// its Route, required at /route_id, which must be one of d's Routes, unknown_id otherwise; and the layout is checked
// by routing's checks of a save, at its pointers under /message_layout (C-38.FR-4). The checks run in that order —
// the Route required, then the layout, then the Route's membership — so the first refusal is the one answered.
func testRoute(d Destination, src Source) (string, error) {
	if src.Layout == nil {
		return "", nil
	}
	id := strings.TrimSpace(src.RouteID)
	if id == "" {
		return "", &FieldError{Pointer: pointerRoute, Code: CodeRequired,
			Detail: "An unsaved message_layout needs the route_id of its Route."}
	}
	if err := src.Layout.Validate(); err != nil {
		return "", err
	}
	if !slices.ContainsFunc(d.Routes, func(r RouteRef) bool { return r.PublicID == id }) {
		return "", routeUnknown()
	}
	return id, nil
}

// auditLayout is the checked layout l as the Audit log records it, as given, with empty lists rather than null ones.
func auditLayout(l routing.MessageLayout) routing.MessageLayout {
	l.Order = append([]string{}, l.Order...)
	l.Fields = append([]routing.LayoutField{}, l.Fields...)
	return l
}

// recordTest writes the Audit log entry destination.tested of a test of d — the source, each step's name and class
// and, for an unsaved layout, its Route and message_layout, the layout as given, which is stored nowhere else
// (C-38.FR-17) — and its log line.
func (s *Service) recordTest(ctx context.Context, r Requester, d Destination, src Source,
	steps []delivery.TestStep) error {
	source := map[string]any{"kind": src.Kind}
	if src.Kind == SourceAlertGroup {
		source["alert_group_id"] = strings.TrimSpace(src.AlertGroupID)
	}
	list := make([]map[string]any, 0, len(steps))
	names := make([]string, 0, len(steps))
	for _, st := range steps {
		list = append(list, map[string]any{"name": st.Name, "error_class": st.ErrorClass})
		names = append(names, st.Name+":"+st.ErrorClass)
	}
	details := map[string]any{"source": source, "steps": list}
	if src.Layout != nil {
		details["route_id"], details["message_layout"] = strings.TrimSpace(src.RouteID), auditLayout(*src.Layout)
	}
	err := s.writer.Writer.InTx(ctx, func(q TxQueries) error {
		return s.writer.Audit.Record(ctx, q, audit.Entry{OrgID: s.orgID, Actor: r.Actor, Transport: r.Transport,
			Action: ActionTested, Resource: audit.Resource{Type: ResourceDestination, PublicID: d.PublicID,
				Name: d.Name}, Details: details, SourceAddress: r.Address})
	})
	if err != nil {
		return fmt.Errorf("record the test of destination %s: %w", d.PublicID, err)
	}
	if s.writer.Log != nil {
		s.writer.Log.Log(ctx, logging.DestinationTested, logging.F("destination", d.PublicID),
			logging.F("steps", strings.Join(names, ",")))
	}
	return nil
}

// ProfileAddress is the checked address used by a draft. For Telegram both
// numeric IDs must be known. A channel username alone can change hands.
func (d Destination) ProfileAddress() (string, string) {
	switch d.Type {
	case TypeMattermost:
		return deref(d.MattermostChannelID), ""
	case TypeSlack:
		return deref(d.SlackChannelID), ""
	case TypeBridge:
		return deref(d.BridgeChannelID), ""
	case TypeTelegram:
		channel, discussion := deref(d.TelegramChannelChatID), deref(d.TelegramDiscussionGroupID)
		if channel != "" && channel != "0" && discussion != "" && discussion != "0" && channel != discussion {
			return channel, discussion
		}
	}
	return "", ""
}
