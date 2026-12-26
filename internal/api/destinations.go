// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/escalation"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/telegram"
	"github.com/muster-io/muster/internal/webhooks"
)

// Destinations is what the API needs of internal/destinations: reading Destinations of every type with their health
// and Routes, the Destinations of Routes, saving a Destination, its Destination check, deleting a Destination, and
// its test and preview.
type Destinations interface {
	List(ctx context.Context, f destinations.ListFilter) (destinations.Page, error)
	Get(ctx context.Context, publicID string) (destinations.Destination, error)
	RouteRefs(ctx context.Context, routeIDs []int64) (map[int64][]destinations.Ref, error)
	Create(ctx context.Context, r destinations.Requester, in destinations.Input) (destinations.Destination, error)
	Update(ctx context.Context, r destinations.Requester, publicID string, version *int64, in destinations.Input) (
		destinations.Destination, error)
	Check(ctx context.Context, publicID string) (destinations.CheckResult, error)
	Delete(ctx context.Context, r destinations.Requester, publicID string, version *int64) error
	Test(ctx context.Context, r destinations.Requester, publicID string, src destinations.Source) (
		destinations.TestResult, error)
	Preview(ctx context.Context, publicID string, src destinations.Source) ([]delivery.PreviewItem, error)
	PlaySource(ctx context.Context, tx destinations.DBTX, publicID string, src destinations.Source, severity string) (
		destinations.PlaySource, error)
}

// Webhooks is what the API needs of internal/webhooks: the Secrets and the Signing secrets of outgoing webhook
// Destinations.
type Webhooks interface {
	ListSecrets(ctx context.Context, publicID string) (webhooks.Secrets, error)
	SetSecret(ctx context.Context, r webhooks.Requester, publicID string, version *int64, name string,
		value logging.Secret) (webhooks.Secret, int64, error)
	DeleteSecret(ctx context.Context, r webhooks.Requester, publicID string, version *int64, name string) error
	SigningStatus(ctx context.Context, publicID string) (webhooks.SigningStatus, error)
	GenerateSigningSecret(ctx context.Context, r webhooks.Requester, publicID string) (logging.Secret,
		webhooks.SigningStatus, error)
	RetirePreviousSigningSecret(ctx context.Context, r webhooks.Requester, publicID string) error
}

// DestinationTestRuns is what the API needs of the step-by-step tests of Destinations (C-42): start a run with its
// first step, make its next step, read it and end it.
type DestinationTestRuns interface {
	Create(ctx context.Context, r destinations.Requester, publicID string, src destinations.Source, severity string) (
		destinations.TestRun, error)
	Step(ctx context.Context, r destinations.Requester, publicID, runID string) (destinations.TestRunStep, error)
	Get(ctx context.Context, publicID, runID string) (destinations.TestRun, error)
	End(ctx context.Context, publicID, runID string) error
}

// DestinationChainPlays is what the API needs of the plays of Escalation chains (C-42.FR-7 to FR-10): the chains a
// Destination would Page in, and the timeline of the chains played, computed and stored nowhere; (*escalation.Player).
type DestinationChainPlays interface {
	Offers(ctx context.Context, in escalation.OffersInput) (escalation.PlayOffers, error)
	Play(ctx context.Context, in escalation.PlayInput) (escalation.Play, error)
}

// errNoTester is the 501 of a test or a preview of a Destination whose type has no Tester in this build.
var errNoTester = problem(http.StatusNotImplemented, typeNotImplemented, "",
	"This build cannot test or preview Destinations of this type yet.")

// codeNotWebhook is the conflict of a Secret or Signing secret operation on a Destination that is not an outgoing
// webhook.
const codeNotWebhook = "not_webhook_destination"

// codeTestStepInProgress is the conflict of a step of a step-by-step test that another call is making.
const codeTestStepInProgress = "test_step_in_progress"

// Deliveries is what the API needs of internal/delivery: the delivery state of an Alert Group per Destination.
type Deliveries interface {
	States(ctx context.Context, publicID string) ([]delivery.State, error)
}

// destinationsCursor is the cursor of the Destination list.
const destinationsCursor = "destinations"

// ListDestinations is listDestinations: Destinations of every type with their health and Routes, filtered by type,
// health, Route and the Team that owns them or the Teams of the calling User (C-25.FR-2), in pages.
func (s *Server) ListDestinations(ctx context.Context, req gen.ListDestinationsRequestObject) (
	gen.ListDestinationsResponseObject, error) {
	p := req.Params
	f := destinations.ListFilter{Limit: pageSize(p.Limit), Route: p.Route, IsTest: p.IsTest}
	team, user, err := owningTeamQuery(ctx, p.Team)
	if err != nil {
		return nil, err
	}
	switch {
	case user != 0:
		f.TeamUser = &user
	case p.Team != nil:
		f.Team = &team
	}
	var after int64
	if ok, err := decodeCursor(p.Cursor, destinationsCursor, &after); err != nil {
		return nil, err
	} else if ok {
		f.After = &after
	}
	if p.Type != nil {
		t := string(*p.Type)
		f.Type = &t
	}
	if p.Health != nil {
		h := string(*p.Health)
		f.Health = &h
	}
	page, err := s.destinations.List(ctx, f)
	if err != nil {
		return nil, err
	}
	out := gen.ListDestinations200JSONResponse{Items: make([]gen.Destination, 0, len(page.Destinations))}
	for _, d := range page.Destinations {
		item, err := destinationOf(d)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, item)
	}
	out.NextCursor.SetNull()
	if page.Next != nil {
		out.NextCursor.Set(encodeCursor(destinationsCursor, *page.Next))
	}
	return out, nil
}

// GetDestination is getDestination; a deleted Destination reads as 404.
func (s *Server) GetDestination(ctx context.Context, req gen.GetDestinationRequestObject) (
	gen.GetDestinationResponseObject, error) {
	d, err := s.destinations.Get(ctx, req.DestinationId)
	if err != nil {
		return nil, err
	}
	body, err := destinationOf(d)
	if err != nil {
		return nil, err
	}
	tag := etag(d.Version)
	return gen.GetDestination200JSONResponse{Body: body, Headers: gen.GetDestination200ResponseHeaders{ETag: &tag}}, nil
}

func destinationRequester(ctx context.Context) (destinations.Requester, error) {
	id, err := identity(ctx)
	if err != nil {
		return destinations.Requester{}, err
	}
	return destinations.Requester{Actor: id.Actor(), Transport: id.Transport, Address: clientAddress(ctx)}, nil
}

// CreateDestination is createDestination (C-13.FR-2, FR-3, C-14.FR-2, C-22.FR-3, C-24.FR-3): a Mattermost, Telegram,
// Bridge or Slack Destination, saved once its Destination check passed on the interactive path, or an outgoing webhook.
func (s *Server) CreateDestination(ctx context.Context, req gen.CreateDestinationRequestObject) (
	gen.CreateDestinationResponseObject, error) {
	r, err := destinationRequester(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	in, err := destinationInputOf(*req.Body)
	if err != nil {
		return nil, err
	}
	d, err := s.destinations.Create(ctx, r, in)
	if err != nil {
		return nil, templateProblem(err)
	}
	body, err := destinationOf(d)
	if err != nil {
		return nil, err
	}
	out := gen.DestinationCreated{Destination: body}
	out.SigningSecret.SetNull()
	if d.SigningSecretOnce != "" {
		out.SigningSecret.Set(string(d.SigningSecretOnce))
	}
	tag, location := etag(d.Version), BasePath+"/destinations/"+d.PublicID
	return gen.CreateDestination201JSONResponse{Body: out,
		Headers: gen.CreateDestination201ResponseHeaders{ETag: &tag, Location: &location}}, nil
}

// UpdateDestination requires If-Match. A change confined to the marks
// of a messenger Destination skips its Destination check.
func (s *Server) UpdateDestination(ctx context.Context, req gen.UpdateDestinationRequestObject) (
	gen.UpdateDestinationResponseObject, error) {
	r, err := destinationRequester(ctx)
	if err != nil {
		return nil, err
	}
	version, err := ifMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	in, err := destinationInputOf(*req.Body)
	if err != nil {
		return nil, err
	}
	d, err := s.destinations.Update(ctx, r, req.DestinationId, version, in)
	if errors.Is(err, destinations.ErrVersionMismatch) {
		return nil, errPreconditionFailed
	}
	if err != nil {
		return nil, templateProblem(err)
	}
	body, err := destinationOf(d)
	if err != nil {
		return nil, err
	}
	tag := etag(d.Version)
	return gen.UpdateDestination200JSONResponse{Body: body, Headers: gen.UpdateDestination200ResponseHeaders{ETag: &tag}},
		nil
}

// CheckDestination is checkDestination (C-13.FR-10, C-14.FR-14, C-22.FR-3, C-24.FR-3) on the interactive path: each
// check with its result, its English message, the code clients translate and the scopes a missing_scope names (D396),
// and the health after it, with the people a Telegram Destination's step discussion_group_members saw outside its
// discussion group (C-27.FR-8); a passing check ends a Broken state.
func (s *Server) CheckDestination(ctx context.Context, req gen.CheckDestinationRequestObject) (
	gen.CheckDestinationResponseObject, error) {
	res, err := s.destinations.Check(ctx, req.DestinationId)
	if err != nil {
		return nil, err
	}
	out := gen.CheckDestination200JSONResponse{Ok: res.OK, Health: healthOf(res.Health),
		Checks: make([]gen.DestinationCheckItem, 0, len(res.Items)), RequestLogRun: res.Run}
	for _, it := range res.Items {
		item := gen.DestinationCheckItem{Name: gen.DestinationCheckItemName(it.Name), Ok: it.OK}
		if it.Message != "" {
			item.Message.Set(it.Message)
		} else {
			item.Message.SetNull()
		}
		if it.Code != "" {
			item.Code.Set(gen.NullableDestinationCheckCode(it.Code))
		} else {
			item.Code.SetNull()
		}
		if len(it.MissingScopes) > 0 {
			scopes := slices.Clone(it.MissingScopes)
			item.MissingScopes = &scopes
		}
		if it.Name == telegram.StepDiscussionGroupMembers {
			users := make([]gen.UserRef, 0, len(it.AbsentUsers))
			for _, u := range it.AbsentUsers {
				users = append(users, gen.UserRef{Id: u.PublicID, Name: u.Name, Login: &u.Login,
					Deactivated: u.Deactivated})
			}
			item.AbsentUsers = &users
		}
		out.Checks = append(out.Checks, item)
	}
	return out, nil
}

// sourceOf is the source of a test or a preview.
func sourceOf(src gen.TestSource) destinations.Source {
	out := destinations.Source{Kind: string(src.Kind)}
	if id, err := src.AlertGroupId.Get(); err == nil {
		out.AlertGroupID = id
	}
	return out
}

// testSourceOf is the source of a test with the unsaved message layout of the message layout editor and its Route
// (C-38.FR-17); the domain checks both.
func testSourceOf(b gen.DestinationSourceTest) destinations.Source {
	out := sourceOf(b.Source)
	if l, err := b.MessageLayout.Get(); err == nil {
		layout := routeMessageLayoutIn(l)
		out.Layout, out.RouteID = &layout, value(b.RouteId)
	}
	return out
}

// TestDestination is testDestination (C-16.FR-1 to FR-3, FR-5, FR-7) on the interactive path: each step with its
// masked request and response, and the health after the test. A step without a limiter token in time is limited and
// the operation still answers 200. A type without a Tester in this build answers 501. The test message shows the
// layout of its source's Route or the request's unsaved one, from an Alert Group of any Route (C-38.FR-7, FR-17).
func (s *Server) TestDestination(ctx context.Context, req gen.TestDestinationRequestObject) (
	gen.TestDestinationResponseObject, error) {
	r, err := destinationRequester(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	// The schema checks the closed union. The generated As methods decode
	// their own fields but ignore siblings, so also require exactly one
	// discriminator (source.kind or profile_draft.channel) here.
	b, legacyErr := req.Body.AsDestinationSourceTest()
	input, draftErr := req.Body.AsDestinationProfileTest()
	if legacyErr != nil || draftErr != nil || (b.Source.Kind == "") == (input.ProfileDraft.Channel == "") {
		return nil, fieldProblem(http.StatusBadRequest, "/source", fieldInvalidFormat, "Supply exactly one of source and profile_draft.")
	}
	var source destinations.Source
	if input.ProfileDraft.Channel != "" {
		if input.ProfileDraft.Source != nil {
			return nil, fieldProblem(http.StatusUnprocessableEntity, "/profile_draft/source", fieldInvalidFormat, "This source is for previews only.")
		}
		if input.ProfileDraft.Simulation != nil {
			return nil, fieldProblem(http.StatusUnprocessableEntity, "/profile_draft/simulation", fieldInvalidFormat, "Simulation is for previews only.")
		}
		if b.MessageLayout.IsSpecified() || b.RouteId.IsSpecified() {
			return nil, fieldProblem(http.StatusBadRequest, "/profile_draft", fieldInvalidFormat, "Omit the outer message_layout and route_id for a draft.")
		}
		draft, err := s.renderDraft(ctx, &input.ProfileDraft, req.DestinationId)
		if err != nil {
			p := *s.problemFor(ctx, "testDestination", err)
			p.Errors = slices.Clone(p.Errors)
			for i := range p.Errors {
				p.Errors[i].Pointer = "/profile_draft" + p.Errors[i].Pointer
			}
			return nil, &p
		}
		if !draft.preview.Budget.Fits {
			return nil, fieldProblem(http.StatusUnprocessableEntity, "/profile_draft", fieldInvalidFormat, "The required parts exceed the messenger limit.")
		}
		a := draft.access
		source = destinations.Source{Kind: "profile_draft", Profile: &delivery.ProfileTest{
			Message: draft.preview.Message, DestinationID: a.DestinationID, DestinationVersion: a.DestinationVersion,
			ConnectionID: a.ConnectionID, ConnectionVersion: a.ConnectionVersion, Chat: a.Chat, Discussion: a.Discussion,
			Check: func(ctx context.Context) error { return s.messageProfiles.CheckDraft(ctx, a) },
		}}
	} else {
		source = testSourceOf(b)
	}
	res, err := s.destinations.Test(ctx, r, req.DestinationId, source)
	if errors.Is(err, destinations.ErrNoTester) {
		return nil, errNoTester
	}
	if err != nil {
		return nil, err
	}
	out := gen.TestDestination200JSONResponse{Health: healthOf(res.Health),
		Steps: make([]gen.TestStep, 0, len(res.Steps)), RequestLogRun: res.Run}
	for _, st := range res.Steps {
		out.Steps = append(out.Steps, testStepOf(st))
	}
	return out, nil
}

// CreateDestinationTestRun is createDestinationTestRun (C-42.FR-1): a run from the source with the Severity level,
// answered with the result of its first step. A type without a Stepper in this build answers 501.
func (s *Server) CreateDestinationTestRun(ctx context.Context, req gen.CreateDestinationTestRunRequestObject) (
	gen.CreateDestinationTestRunResponseObject, error) {
	r, err := destinationRequester(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	severity := ""
	if req.Body.SeverityLevel != nil {
		severity = string(*req.Body.SeverityLevel)
	}
	run, err := s.testRuns.Create(ctx, r, req.DestinationId, sourceOf(req.Body.Source), severity)
	if errors.Is(err, destinations.ErrNoTester) {
		return nil, errNoTester
	}
	if err != nil {
		return nil, err
	}
	return gen.CreateDestinationTestRun201JSONResponse(testRunOf(run)), nil
}

// GetDestinationTestRun is getDestinationTestRun (C-42.FR-1): the run with its steps; an ended or expired one is 404.
func (s *Server) GetDestinationTestRun(ctx context.Context, req gen.GetDestinationTestRunRequestObject) (
	gen.GetDestinationTestRunResponseObject, error) {
	run, err := s.testRuns.Get(ctx, req.DestinationId, req.RunId)
	if err != nil {
		return nil, err
	}
	return gen.GetDestinationTestRun200JSONResponse(testRunOf(run)), nil
}

// DeleteDestinationTestRun is deleteDestinationTestRun (C-42.FR-1): the run ends and its Test messages stay.
func (s *Server) DeleteDestinationTestRun(ctx context.Context, req gen.DeleteDestinationTestRunRequestObject) (
	gen.DeleteDestinationTestRunResponseObject, error) {
	if err := s.testRuns.End(ctx, req.DestinationId, req.RunId); err != nil {
		return nil, err
	}
	return gen.DeleteDestinationTestRun204Response{}, nil
}

// CreateDestinationTestRunStep is createDestinationTestRunStep (C-42.FR-2, FR-3): the next step of the run, or the
// one that failed again; a run whose last step was made has ended and answers 404.
func (s *Server) CreateDestinationTestRunStep(ctx context.Context, req gen.CreateDestinationTestRunStepRequestObject) (
	gen.CreateDestinationTestRunStepResponseObject, error) {
	r, err := destinationRequester(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.testRuns.Step(ctx, r, req.DestinationId, req.RunId)
	switch {
	case errors.Is(err, destinations.ErrNoTester):
		return nil, errNoTester
	case errors.Is(err, destinations.ErrRunBusy):
		return nil, problem(http.StatusConflict, typeConflict, codeTestStepInProgress,
			"Another call is making a step of this test; nothing was sent.")
	}
	if err != nil {
		return nil, err
	}
	return gen.CreateDestinationTestRunStep201JSONResponse(testRunStepOf(st)), nil
}

// playSource lets the play read the source in the same snapshot as the chains it selects.
func (s *Server) playSource(id string, src destinations.Source, severity string) escalation.PlaySource {
	return func(ctx context.Context, tx escalation.DBTX) (string, string, error) {
		resolved, err := s.destinations.PlaySource(ctx, tx, id, src, severity)
		return resolved.Level, resolved.Route, err
	}
}

// ListDestinationChainPlayOffers is listDestinationChainPlayOffers (C-42.FR-7, FR-10): the Destination resolves the
// source of the query and the Severity level as for a play (destinations.PlaySource), the refusals of the source
// pointing at the query, and escalation lists the chains that would run on such an Alert Group and Page in the
// Destination; nothing is stored or recorded in the Audit log.
func (s *Server) ListDestinationChainPlayOffers(ctx context.Context,
	req gen.ListDestinationChainPlayOffersRequestObject) (gen.ListDestinationChainPlayOffersResponseObject, error) {
	p := req.Params
	severity := ""
	if p.SeverityLevel != nil {
		severity = string(*p.SeverityLevel)
	}
	src := destinations.Source{Kind: string(p.SourceKind), AlertGroupID: deref(p.SourceAlertGroupId)}
	offers, err := s.chainPlays.Offers(ctx, escalation.OffersInput{Destination: req.DestinationId,
		Source: s.playSource(req.DestinationId, src, severity)})
	if err != nil {
		return nil, inQuery(err)
	}
	out := gen.ChainPlayOffers{SeverityLevel: gen.SeverityLevel(offers.Level),
		Items: make([]gen.ChainPlayOffer, 0, len(offers.Items))}
	for _, o := range offers.Items {
		offer := gen.ChainPlayOffer{Chain: gen.EntityRef{Id: o.Chain.PublicID, Name: o.Chain.Name},
			Origin: gen.ChainPlayOrigin{Kind: gen.ChainPlayOriginKind(o.Origin.Kind), Id: o.Origin.PublicID,
				Name: o.Origin.Name}, Destinations: make([]gen.ChainPlayDestination, 0, len(o.Destinations))}
		for _, d := range o.Destinations {
			offer.Destinations = append(offer.Destinations, gen.ChainPlayDestination{Id: d.PublicID, Name: d.Name,
				Type: gen.DestinationType(d.Type)})
		}
		out.Items = append(out.Items, offer)
	}
	return gen.ListDestinationChainPlayOffers200JSONResponse(out), nil
}

// queryPointers are the pointers of the source and the Severity level of a test as the query of the offers carries
// them.
var queryPointers = map[string]string{
	"/source/kind":           "/query/source_kind",
	"/source/alert_group_id": "/query/source_alert_group_id",
	"/severity_level":        "/query/severity_level",
}

// inQuery is err with the pointer of a refused source or Severity level at its query parameter.
func inQuery(err error) error {
	f, ok := errors.AsType[*destinations.FieldError](err)
	if !ok || queryPointers[f.Pointer] == "" {
		return err
	}
	q := *f
	q.Pointer = queryPointers[f.Pointer]
	return &q
}

// CreateDestinationChainPlay is createDestinationChainPlay (C-42.FR-8 to FR-10): the Destination resolves the source
// and the Severity level as a test run takes them (destinations.PlaySource), and escalation plays the chains of the
// request — every chain it offers for the Destination when the request names none — from the start, the business
// clock's now without one, as they would run on such an Alert Group; nothing is stored, sent or recorded in the Audit
// log.
func (s *Server) CreateDestinationChainPlay(ctx context.Context, req gen.CreateDestinationChainPlayRequestObject) (
	gen.CreateDestinationChainPlayResponseObject, error) {
	if req.Body == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	severity := ""
	if req.Body.SeverityLevel != nil {
		severity = string(*req.Body.SeverityLevel)
	}
	in := escalation.PlayInput{Source: s.playSource(req.DestinationId, sourceOf(req.Body.Source), severity)}
	if req.Body.Start != nil {
		in.Start = *req.Body.Start
	}
	if req.Body.Plays == nil {
		in.Destination = req.DestinationId
	} else {
		for _, p := range *req.Body.Plays {
			in.Plays = append(in.Plays, escalation.PlayChain{Chain: p.ChainId, Route: deref(p.RouteId),
				Team: deref(p.TeamId)})
		}
	}
	p, err := s.chainPlays.Play(ctx, in)
	if err != nil {
		return nil, err
	}
	return gen.CreateDestinationChainPlay200JSONResponse(chainPlayOf(p)), nil
}

// chainPlayOf is the API form of the timeline of a play.
func chainPlayOf(p escalation.Play) gen.ChainPlay {
	out := gen.ChainPlay{Start: p.Start, RepeatsWithoutEnd: p.RepeatsWithoutEnd,
		Moments: make([]gen.ChainPlayMoment, 0, len(p.Moments))}
	out.UnclaimedAt.SetNull()
	if p.UnclaimedAt != nil {
		out.UnclaimedAt.Set(*p.UnclaimedAt)
	}
	for _, m := range p.Moments {
		moment := gen.ChainPlayMoment{OffsetSeconds: int(m.Offset / time.Second), At: m.At,
			Entries: make([]gen.ChainPlayEntry, 0, len(m.Entries))}
		for _, x := range m.Entries {
			moment.Entries = append(moment.Entries, chainPlayEntryOf(x))
		}
		out.Moments = append(out.Moments, moment)
	}
	return out
}

// chainPlayEntryOf is the API form of an entry of a play, null for what its kind has not.
func chainPlayEntryOf(x escalation.PlayEntry) gen.ChainPlayEntry {
	e := gen.ChainPlayEntry{Kind: gen.ChainPlayEntryKind(x.Kind), Step: x.Step,
		Chain:        gen.EntityRef{Id: x.Chain.PublicID, Name: x.Chain.Name},
		Destinations: make([]gen.ChainPlayDestination, 0, len(x.Destinations))}
	for _, d := range x.Destinations {
		e.Destinations = append(e.Destinations, gen.ChainPlayDestination{Id: d.PublicID, Name: d.Name,
			Type: gen.DestinationType(d.Type)})
	}
	e.Importance.SetNull()
	if x.Importance != "" {
		e.Importance.Set(gen.PageImportance(x.Importance))
	}
	e.Target.SetNull()
	if x.Target != nil {
		e.Target.Set(chainPlayTargetOf(*x.Target))
	}
	e.Person.SetNull()
	if x.Person != nil {
		e.Person.Set(playUserOf(*x.Person))
	}
	e.Action.SetNull()
	if x.Action != "" {
		e.Action.Set(gen.ChainPlayEntryAction(x.Action))
	}
	e.Messenger.SetNull()
	e.DirectUnreachableReason.SetNull()
	if x.DirectUnreachableReason != "" {
		e.DirectUnreachableReason.Set(gen.DirectUnreachableReason(x.DirectUnreachableReason))
	}
	if x.Messenger != "" {
		e.Messenger.Set(gen.ConnectionType(x.Messenger))
	}
	e.Gateway.SetNull()
	if x.Gateway != nil {
		e.Gateway.Set(gen.EntityRef{Id: x.Gateway.PublicID, Name: x.Gateway.Name})
	}
	e.Reason.SetNull()
	if x.Reason != "" {
		e.Reason.Set(gen.ChainPlayReason(x.Reason))
	}
	e.Count.SetNull()
	if x.Kind == escalation.PlayRepeats {
		e.Count.Set(x.Count)
	}
	return e
}

// chainPlayTargetOf is the API form of whom a Page of a play names.
func chainPlayTargetOf(t escalation.PlayTarget) gen.ChainPlayTarget {
	out := gen.ChainPlayTarget{Kind: gen.ChainPlayTargetKind(t.Kind), People: make([]gen.UserRef, 0, len(t.People))}
	for _, u := range t.People {
		out.People = append(out.People, playUserOf(u))
	}
	out.Schedule.SetNull()
	if sc := t.Schedule; sc != nil {
		out.Schedule.Set(gen.ScheduleRef{Id: sc.PublicID, Name: sc.Name, Team: gen.TeamRef{Id: sc.Team.PublicID,
			Name: sc.Team.Name, Slug: sc.Team.Slug, Deleted: sc.Team.Deleted}})
	}
	out.Team.SetNull()
	if tm := t.Team; tm != nil {
		out.Team.Set(gen.TeamRef{Id: tm.PublicID, Name: tm.Name, Slug: tm.Slug, Deleted: tm.Deleted})
	}
	out.Everyone.SetNull()
	if t.Everyone != "" {
		out.Everyone.Set(gen.ChainPlayTargetEveryone(t.Everyone))
	}
	return out
}

// playUserOf is the API form of a person a play names; a deleted one reads deactivated.
func playUserOf(u escalation.UserRef) gen.UserRef {
	login := u.Login
	return gen.UserRef{Id: u.PublicID, Name: u.Name, Login: &login, Deactivated: u.Status == "deleted"}
}

// testRunOf is the API form of a run, with the presses on its Test messages that reached Muster.
func testRunOf(r destinations.TestRun) gen.DestinationTestRun {
	src := gen.TestSource{Kind: gen.TestSourceKind(r.Source.Kind)}
	if r.Source.AlertGroupID != "" {
		src.AlertGroupId.Set(r.Source.AlertGroupID)
	}
	out := gen.DestinationTestRun{Id: r.PublicID, Source: src, SeverityLevel: gen.SeverityLevel(r.SeverityLevel),
		Steps: make([]gen.DestinationTestStepResult, 0, len(r.Steps)), NextStep: gen.TestRunStepName(r.NextStep),
		Presses: make([]gen.DestinationTestPress, 0, len(r.Presses)), CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt}
	for _, st := range r.Steps {
		out.Steps = append(out.Steps, testRunStepOf(st))
	}
	for _, p := range r.Presses {
		press := gen.DestinationTestPress{Person: p.Person, Action: gen.DestinationTestPressAction(p.Action),
			Step: gen.TestRunStepName(p.Step), PressedAt: p.PressedAt}
		press.User.SetNull()
		if p.User != nil {
			press.User.Set(gen.EntityRef{Id: p.User.PublicID, Name: p.User.Name})
		}
		out.Presses = append(out.Presses, press)
	}
	return out
}

// testRunStepOf is the API form of a step of a run.
func testRunStepOf(st destinations.TestRunStep) gen.DestinationTestStepResult {
	out := gen.DestinationTestStepResult{Name: gen.TestRunStepName(st.Name),
		Requests: make([]gen.TestRunRequest, 0, len(st.Requests)),
		Buttons:  make([]gen.TestMessageButton, 0, len(st.Buttons)), MadeAt: st.MadeAt}
	for _, r := range st.Requests {
		s := testStepOf(r)
		out.Requests = append(out.Requests, gen.TestRunRequest{Name: gen.TestRunRequestName(r.Name),
			Request: s.Request, ResponseStatus: s.ResponseStatus, ResponseBody: s.ResponseBody,
			Extracted: s.Extracted, DurationMs: s.DurationMs, ErrorClass: s.ErrorClass, Error: s.Error,
			ErrorCode: s.ErrorCode})
	}
	for _, b := range st.Buttons {
		out.Buttons = append(out.Buttons, gen.TestMessageButton{Message: gen.TestMessageButtonMessage(b.Message),
			Command: b.Command, Label: b.Label})
	}
	out.WouldMention.SetNull()
	if w := st.WouldMention; w != nil {
		m := gen.WouldMention{Entries: make([]gen.WouldMentionEntry, 0, len(w.Entries))}
		for _, e := range w.Entries {
			entry := gen.WouldMentionEntry{Kind: gen.WouldMentionKind(e.Kind), Name: e.Name}
			entry.Team.SetNull()
			if e.Team != "" {
				entry.Team.Set(e.Team)
			}
			entry.Reason.SetNull()
			if e.Reason != "" {
				entry.Reason.Set(gen.WouldMentionReason(e.Reason))
			}
			m.Entries = append(m.Entries, entry)
		}
		out.WouldMention.Set(m)
	}
	return out
}

// testStepOf is the API form of a step of a test.
func testStepOf(st delivery.TestStep) gen.TestStep {
	out := gen.TestStep{Name: gen.TestStepName(st.Name), ErrorClass: gen.DeliveryErrorClass(st.ErrorClass),
		DurationMs: int(st.Duration.Milliseconds()), Request: renderedRequestOf(st.Request)}
	out.Error.SetNull()
	if st.Error != "" {
		out.Error.Set(st.Error)
	}
	out.ErrorCode.SetNull()
	if st.ErrorCode != "" {
		out.ErrorCode.Set(gen.NullableTestStepErrorCode(st.ErrorCode))
	}
	out.ResponseStatus.SetNull()
	if st.ResponseStatus != 0 {
		out.ResponseStatus.Set(st.ResponseStatus)
	}
	out.ResponseBody.SetNull()
	if st.ResponseBody != nil {
		out.ResponseBody.Set(*st.ResponseBody)
	}
	if st.Extracted != nil {
		extracted := st.Extracted
		out.Extracted = &extracted
	}
	return out
}

// renderedRequestOf is the API form of a request of a test or a preview, nil for none.
func renderedRequestOf(r *delivery.TestRequest) *gen.RenderedRequest {
	if r == nil {
		return nil
	}
	out := &gen.RenderedRequest{Method: r.Method, Url: r.URL, Headers: make([]gen.HeaderTemplate, 0, len(r.Headers))}
	for _, h := range r.Headers {
		out.Headers = append(out.Headers, gen.HeaderTemplate{Name: h[0], Value: h[1]})
	}
	out.Body.SetNull()
	if r.Body != nil {
		out.Body.Set(*r.Body)
	}
	return out
}

// PreviewDestination is previewDestination (C-16.FR-4): what the Destination would receive for the source, rendered
// without sending anything, with every Secret masked. A type without a Tester in this build answers 501.
func (s *Server) PreviewDestination(ctx context.Context, req gen.PreviewDestinationRequestObject) (
	gen.PreviewDestinationResponseObject, error) {
	if req.Body == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	items, err := s.destinations.Preview(ctx, req.DestinationId, sourceOf(req.Body.Source))
	if errors.Is(err, destinations.ErrNoTester) {
		return nil, errNoTester
	}
	if err != nil {
		return nil, err
	}
	out := gen.PreviewDestination200JSONResponse{Items: make([]gen.DestinationPreviewItem, 0, len(items))}
	for _, it := range items {
		item := gen.DestinationPreviewItem{Name: gen.DestinationPreviewItemName(it.Name),
			Request: renderedRequestOf(it.Request)}
		item.Format.SetNull()
		if it.Format != "" {
			item.Format.Set(gen.DestinationPreviewItemFormat(it.Format))
		}
		item.Text.SetNull()
		if it.Text != nil {
			item.Text.Set(*it.Text)
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

// templateProblem is the problem of a request template that failed on save, with its line and column; any other
// error is left to problemFor.
func templateProblem(err error) error {
	if f, ok := errors.AsType[*destinations.FieldError](err); ok && f.Line > 0 {
		p := fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
		p.Errors[0].Line, p.Errors[0].Column = positive(f.Line), positive(f.Column)
		return p
	}
	return err
}

// destinationInputOf is the Input of a Destination's body, by its type.
func destinationInputOf(body gen.DestinationInput) (destinations.Input, error) {
	kind, err := body.Discriminator()
	if err != nil {
		return destinations.Input{}, fieldProblem(http.StatusBadRequest, "/type", fieldInvalidFormat,
			"The type is not mattermost, telegram, webhook, bridge or slack.")
	}
	switch kind {
	case destinations.TypeWebhook:
		return webhookInputOf(body)
	case destinations.TypeTelegram:
		return telegramDestinationInputOf(body)
	case destinations.TypeBridge:
		return bridgeDestinationInputOf(body)
	case destinations.TypeSlack:
		return slackDestinationInputOf(body)
	case destinations.TypeMattermost:
	default:
		return destinations.Input{Type: kind}, nil
	}
	m, err := body.AsMattermostDestinationInput()
	if err != nil {
		return destinations.Input{}, fieldProblem(http.StatusBadRequest, "", fieldInvalidFormat,
			"The body is not a Mattermost Destination.")
	}
	set, err := mentionSettingsOf(m.Mentions)
	if err != nil {
		return destinations.Input{}, err
	}
	entries := mentionEntriesOf(m.MentionEntries)
	return destinations.Input{Type: kind, Name: m.Name, Mentions: set, MentionEntries: entries, Buttons: destinationButtonsInputOf(m.Buttons),
		Limiter: destinations.Limiter{Limit: int64(m.Limiter.Limit), PerSeconds: int64(m.Limiter.PerSeconds)},
		Mattermost: &destinations.MattermostInput{Connection: m.ConnectionId, TeamID: m.TeamId,
			ChannelID: m.ChannelId}, OwningTeamID: owningTeamOf(m.OwningTeamId),
		ManagedBy: managedByIn(m.ManagedBy), IsTest: m.IsTest}, nil
}

// telegramDestinationInputOf is the Input of a Telegram Destination's body: its Connection and its channel (C-14.FR-2).
func telegramDestinationInputOf(body gen.DestinationInput) (destinations.Input, error) {
	t, err := body.AsTelegramDestinationInput()
	if err != nil {
		return destinations.Input{}, fieldProblem(http.StatusBadRequest, "", fieldInvalidFormat,
			"The body is not a Telegram Destination.")
	}
	set, err := mentionSettingsOf(t.Mentions)
	if err != nil {
		return destinations.Input{}, err
	}
	entries := mentionEntriesOf(t.MentionEntries)
	return destinations.Input{Type: destinations.TypeTelegram, Name: t.Name, Mentions: set, MentionEntries: entries,
		Buttons:      destinationButtonsInputOf(t.Buttons),
		Limiter:      destinations.Limiter{Limit: int64(t.Limiter.Limit), PerSeconds: int64(t.Limiter.PerSeconds)},
		Telegram:     &destinations.TelegramInput{Connection: t.ConnectionId, ChannelID: t.ChannelId},
		OwningTeamID: owningTeamOf(t.OwningTeamId), ManagedBy: managedByIn(t.ManagedBy), IsTest: t.IsTest}, nil
}

// bridgeDestinationInputOf is the Input of a Bridge Destination's body: its Connection and its channel id
// (C-22.FR-3).
func bridgeDestinationInputOf(body gen.DestinationInput) (destinations.Input, error) {
	b, err := body.AsBridgeDestinationInput()
	if err != nil {
		return destinations.Input{}, fieldProblem(http.StatusBadRequest, "", fieldInvalidFormat,
			"The body is not a Bridge Destination.")
	}
	set, err := mentionSettingsOf(b.Mentions)
	if err != nil {
		return destinations.Input{}, err
	}
	entries := mentionEntriesOf(b.MentionEntries)
	return destinations.Input{Type: destinations.TypeBridge, Name: b.Name, Mentions: set, MentionEntries: entries,
		Buttons:      destinationButtonsInputOf(b.Buttons),
		Limiter:      destinations.Limiter{Limit: int64(b.Limiter.Limit), PerSeconds: int64(b.Limiter.PerSeconds)},
		Bridge:       &destinations.BridgeInput{Connection: b.ConnectionId, ChannelID: b.ChannelId},
		OwningTeamID: owningTeamOf(b.OwningTeamId), ManagedBy: managedByIn(b.ManagedBy), IsTest: b.IsTest}, nil
}

// slackDestinationInputOf is the Input of a Slack Destination's body: its Connection and its channel id (C-24.FR-3).
func slackDestinationInputOf(body gen.DestinationInput) (destinations.Input, error) {
	sl, err := body.AsSlackDestinationInput()
	if err != nil {
		return destinations.Input{}, fieldProblem(http.StatusBadRequest, "", fieldInvalidFormat,
			"The body is not a Slack Destination.")
	}
	set, err := mentionSettingsOf(sl.Mentions)
	if err != nil {
		return destinations.Input{}, err
	}
	entries := mentionEntriesOf(sl.MentionEntries)
	return destinations.Input{Type: destinations.TypeSlack, Name: sl.Name, Mentions: set, MentionEntries: entries,
		Buttons:      destinationButtonsInputOf(sl.Buttons),
		Limiter:      destinations.Limiter{Limit: int64(sl.Limiter.Limit), PerSeconds: int64(sl.Limiter.PerSeconds)},
		Slack:        &destinations.SlackInput{Connection: sl.ConnectionId, ChannelID: sl.ChannelId},
		OwningTeamID: owningTeamOf(sl.OwningTeamId), ManagedBy: managedByIn(sl.ManagedBy), IsTest: sl.IsTest}, nil
}

// webhookInputOf is the Input of an outgoing webhook's body: its mode, the request of the events mode, the requests of
// the template mode and its proxy.
func webhookInputOf(body gen.DestinationInput) (destinations.Input, error) {
	// The generated webhook variant ignores sibling fields. Retain the
	// presence of is_test so even false or null gets a field problem.
	var w struct {
		gen.WebhookDestinationInput
		IsTest json.RawMessage `json:"is_test"`
	}
	raw, err := body.MarshalJSON()
	if err != nil || json.Unmarshal(raw, &w) != nil {
		return destinations.Input{}, fieldProblem(http.StatusBadRequest, "", fieldInvalidFormat,
			"The body is not an outgoing webhook Destination.")
	}
	if w.IsTest != nil {
		return destinations.Input{}, destinations.ErrWebhookTestMark
	}
	set, err := mentionSettingsOf(w.Mentions)
	if err != nil {
		return destinations.Input{}, err
	}
	entries := mentionEntriesOf(w.MentionEntries)
	in := &destinations.WebhookInput{Mode: string(w.Mode), Proxy: proxyInput(w.Proxy)}
	if w.Events != nil {
		in.Events = &webhooks.EventsConfig{URL: w.Events.Url, Headers: make([]webhooks.Header, 0, len(w.Events.Headers))}
		for _, h := range w.Events.Headers {
			in.Events.Headers = append(in.Events.Headers, webhooks.Header{Name: h.Name, Value: h.Value})
		}
	}
	if t := w.Template; t != nil {
		in.Template = &webhooks.TemplateConfig{Create: requestTemplateOf(t.Create), Update: requestTemplateOf(t.Update)}
		if t.OpenThread != nil {
			r := requestTemplateOf(*t.OpenThread)
			in.Template.OpenThread = &r
		}
		if t.ReplyInThread != nil {
			r := requestTemplateOf(*t.ReplyInThread)
			in.Template.ReplyInThread = &r
		}
	}
	return destinations.Input{Type: destinations.TypeWebhook, Name: w.Name, Mentions: set, MentionEntries: entries,
		Limiter: destinations.Limiter{Limit: int64(w.Limiter.Limit), PerSeconds: int64(w.Limiter.PerSeconds)},
		Webhook: in, OwningTeamID: owningTeamOf(w.OwningTeamId), ManagedBy: managedByIn(w.ManagedBy)}, nil
}

// requestTemplateOf is a request of the template mode as the body gives it.
func requestTemplateOf(r gen.RequestTemplate) webhooks.RequestTemplate {
	out := webhooks.RequestTemplate{Method: string(r.Method), URL: r.Url,
		Headers: make([]webhooks.Header, 0, len(r.Headers)), Extract: []webhooks.ExtractionRule{}}
	for _, h := range r.Headers {
		out.Headers = append(out.Headers, webhooks.Header{Name: h.Name, Value: h.Value})
	}
	if r.Body.IsSpecified() && !r.Body.IsNull() {
		body := r.Body.MustGet()
		out.Body = &body
	}
	if r.Extract != nil {
		for _, e := range *r.Extract {
			out.Extract = append(out.Extract, webhooks.ExtractionRule{Name: e.Name, Path: e.Path})
		}
	}
	return out
}

// destinationButtonsInputOf is the button set of a messenger Destination's body, nil when it is omitted.
func destinationButtonsInputOf(b *gen.DestinationButtonSet) *destinations.ButtonSetInput {
	if b == nil {
		return nil
	}
	return &destinations.ButtonSetInput{Own: b.Source == gen.DestinationButtonSetSourceOwn, Items: itemInputsOf(b.Items)}
}

// destinationButtonsOf is the button set of a messenger Destination as the API shows it.
func destinationButtonsOf(o buttons.Own) gen.DestinationButtonSet {
	if !o.Set {
		return gen.DestinationButtonSet{Source: gen.DestinationButtonSetSourceOrganization}
	}
	items := buttonItemsOf(o.Items)
	return gen.DestinationButtonSet{Source: gen.DestinationButtonSetSourceOwn, Items: &items}
}

// mentionEntriesOf is the Mention entries of a body, nil when it omits them.
func mentionEntriesOf(in *[]gen.MentionEntryInput) *[]mentions.EntryInput {
	if in == nil {
		return nil
	}
	out := make([]mentions.EntryInput, len(*in))
	for i, e := range *in {
		t := mentions.EntryTarget{Kind: string(e.Target.Kind), Everyone: deref((*string)(e.Target.Everyone)),
			UserID: deref(e.Target.UserId), Group: deref(e.Target.Group), GroupID: deref(e.Target.GroupId),
			TeamID: deref(e.Target.TeamId)}
		out[i].Target = t
		if e.Events != nil {
			out[i].Events = make([]string, len(*e.Events))
			for j, ev := range *e.Events {
				out[i].Events[j] = string(ev)
			}
		}
	}
	return &out
}

// mentionTargetRead is the target of the entry e as read, with the User or the Team it names.
func mentionTargetRead(e mentions.Entry) gen.MentionTarget {
	t := gen.MentionTarget{Kind: gen.MentionTargetKind(e.Target.Kind), Group: nonEmptyString(e.Target.Group),
		GroupId: nonEmptyString(e.Target.GroupID), TeamId: nonEmptyString(e.Target.TeamID),
		UserId: nonEmptyString(e.Target.UserID)}
	if e.Target.Everyone != "" {
		w := gen.MentionTargetEveryone(e.Target.Everyone)
		t.Everyone = &w
	}
	if u := e.User; u != nil {
		login := u.Login
		t.User = &gen.UserRef{Id: u.PublicID, Name: u.Name, Login: &login, Deactivated: u.Deleted}
	}
	if tm := e.Team; tm != nil {
		t.Team = &gen.TeamRef{Id: tm.PublicID, Name: tm.Name, Slug: tm.Slug, Deleted: tm.Deleted}
	}
	return t
}

// mentionWarningsRead are the warnings of a Destination about undelivered Mentions (C-28.FR-3), never nil.
func mentionWarningsRead(list []destinations.MentionWarning) []gen.MentionWarning {
	out := make([]gen.MentionWarning, len(list))
	for i, w := range list {
		out[i] = gen.MentionWarning{
			Entry:     gen.MentionEntryRef{Position: w.Entry.Position, Target: mentionTargetRead(w.Entry)},
			Messenger: gen.ConnectionType(w.Messenger), Reason: gen.MentionNotDeliveredReason(w.Reason), Since: w.Since}
		if w.Mention.Kind != "" {
			out[i].Mention = &gen.NamedMention{Kind: gen.NamedMentionKind(w.Mention.Kind), Name: w.Mention.Name}
			continue
		}
		login := w.User.Login
		out[i].User = &gen.UserRef{Id: w.User.PublicID, Name: w.User.Name, Login: &login}
	}
	return out
}

// mentionEntriesRead is the API form of the Mention entries of a read, with what each mentions now.
func mentionEntriesRead(list []mentions.Entry) []gen.MentionEntry {
	out := make([]gen.MentionEntry, len(list))
	for i, e := range list {
		t := mentionTargetRead(e)
		events := make([]gen.MentionEvent, len(e.Events))
		for j, ev := range e.Events {
			events[j] = gen.MentionEvent(ev)
		}
		item := gen.MentionEntry{Target: t, Events: events, Available: e.Available,
			ResolvesTo: make([]gen.MentionResolution, len(e.ResolvesTo))}
		if e.UnavailableReason != "" {
			item.UnavailableReason.Set(gen.MentionUnavailableReason(e.UnavailableReason))
		} else {
			item.UnavailableReason.SetNull()
		}
		for j, r := range e.ResolvesTo {
			res := gen.MentionResolution{Mentions: make([]gen.MentionResolved, len(r.Mentions))}
			if r.Team != nil {
				res.Team = teamRefOf(r.Team.PublicID, r.Team.Name, r.Team.Slug, r.Team.Deleted, true)
			} else {
				res.Team.SetNull()
			}
			for k, m := range r.Mentions {
				res.Mentions[k] = gen.MentionResolved{Kind: gen.MentionResolvedKind(m.Kind), Name: m.Name,
					Linked: m.Linked}
			}
			item.ResolvesTo[j] = res
		}
		out[i] = item
	}
	return out
}

// nonEmptyString is s, nil when it is empty.
func nonEmptyString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// mentionSettingsOf is the Mention settings of a body, keyed by kind, with empty lists for missing ones; nil when the
// body omits them.
func mentionSettingsOf(m *gen.MentionSettings) (mentions.Settings, error) {
	if m == nil {
		return nil, nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var set mentions.Settings
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, err
	}
	for kind, v := range set {
		if v.UserIDs == nil {
			v.UserIDs = []string{}
		}
		if v.Groups == nil {
			v.Groups = []string{}
		}
		set[kind] = v
	}
	return set, nil
}

// DeleteDestination is deleteDestination (C-11.FR-14), with an optional If-Match: the Destination leaves every Route
// and every list, its open Root messages get their final edit and its secrets are wiped once they are done.
func (s *Server) DeleteDestination(ctx context.Context, req gen.DeleteDestinationRequestObject) (
	gen.DeleteDestinationResponseObject, error) {
	id, err := identity(ctx)
	if err != nil {
		return nil, err
	}
	var version *int64
	if req.Params.IfMatch != nil {
		if version, err = ifMatch(*req.Params.IfMatch); err != nil {
			return nil, err
		}
	}
	err = s.destinations.Delete(ctx, destinations.Requester{Actor: id.Actor(), Transport: id.Transport,
		Address: clientAddress(ctx)}, req.DestinationId, version)
	if errors.Is(err, destinations.ErrVersionMismatch) {
		return nil, errPreconditionFailed
	}
	if err != nil {
		return nil, err
	}
	return gen.DeleteDestination204Response{}, nil
}

// healthOf is the API form of the health of a Destination.
func healthOf(h destinations.Health) gen.DestinationHealth {
	return gen.DestinationHealth{State: gen.HealthState(h.State), Since: nullableTime(h.Since),
		Reason: nullableString(h.Reason)}
}

// destinationOf is the API form of a Destination, the variant of its type.
func destinationOf(d destinations.Destination) (gen.Destination, error) {
	tag := etag(d.Version)
	var l1 gen.MentionSettings
	raw, err := json.Marshal(mentions.L1Form(d.Type, mentions.Inputs(d.MentionEntries)))
	if err == nil {
		err = json.Unmarshal(raw, &l1)
	}
	if err != nil {
		return gen.Destination{}, fmt.Errorf("read the mention settings of %s: %w", d.PublicID, err)
	}
	entries := mentionEntriesRead(d.MentionEntries)
	warnings := mentionWarningsRead(d.MentionWarnings)
	limiter := gen.Limiter{Limit: int(d.LimiterLimit), PerSeconds: int(d.LimiterPerSeconds)}
	buttonSet := destinationButtonsOf(d.Buttons)
	routes := make([]gen.EntityRef, 0, len(d.Routes))
	for _, r := range d.Routes {
		routes = append(routes, gen.EntityRef{Id: r.PublicID, Name: r.Name})
	}
	teamRefs := make([]gen.TeamRef, 0, len(d.Teams))
	for _, t := range d.Teams {
		teamRefs = append(teamRefs, gen.TeamRef{Id: t.PublicID, Name: t.Name, Slug: t.Slug, Deleted: t.Deleted})
	}
	var templateError *gen.TemplateErrorState
	if d.TemplateError != nil {
		templateError = &gen.TemplateErrorState{Since: d.TemplateError.Since, Error: d.TemplateError.Error,
			Fallback: gen.NotSent}
	}
	owner, ownerID := teamRefOf("", "", "", false, false), owningTeamIDOf("", false)
	if o := d.OwningTeam; o != nil {
		owner, ownerID = teamRefOf(o.PublicID, o.Name, o.Slug, o.Deleted, true), owningTeamIDOf(o.PublicID, true)
	}
	managedBy := managedByOf(d.ManagedBy)
	var out gen.Destination
	switch d.Type {
	case destinations.TypeMattermost:
		err = out.FromMattermostDestination(gen.MattermostDestination{Id: d.PublicID, Name: d.Name,
			Type: gen.MattermostDestinationTypeMattermost, ConnectionId: deref(d.Connection),
			TeamId: deref(d.MattermostTeamID), ChannelId: deref(d.MattermostChannelID),
			TeamName: nullableString(d.MattermostTeamName), ChannelName: nullableString(d.MattermostChannelName),
			Mentions: l1, MentionEntries: entries, MentionWarnings: warnings, Buttons: buttonSet, Limiter: limiter, Health: healthOf(d.Health), Routes: routes,
			Teams: teamRefs, TemplateError: templateError, CreatedAt: d.CreatedAt, Etag: &tag, OwningTeam: owner,
			OwningTeamId: ownerID, ManagedBy: managedBy, IsTest: &d.IsTest})
	case destinations.TypeTelegram:
		err = out.FromTelegramDestination(gen.TelegramDestination{Id: d.PublicID, Name: d.Name,
			Type: gen.TelegramDestinationTypeTelegram, ConnectionId: deref(d.Connection),
			ChannelId: deref(d.TelegramChannelID), ChannelTitle: nullableString(d.TelegramChannelTitle),
			ChannelChatId:        nullableString(d.TelegramChannelChatID),
			DiscussionGroupId:    nullableString(d.TelegramDiscussionGroupID),
			DiscussionGroupTitle: nullableString(d.TelegramDiscussionGroupTitle),
			Mentions:             l1, MentionEntries: entries, MentionWarnings: warnings, Buttons: buttonSet, Limiter: limiter, Health: healthOf(d.Health), Routes: routes,
			Teams: teamRefs, TemplateError: templateError, CreatedAt: d.CreatedAt, Etag: &tag, OwningTeam: owner,
			OwningTeamId: ownerID, ManagedBy: managedBy, IsTest: &d.IsTest})
	case destinations.TypeBridge:
		err = out.FromBridgeDestination(gen.BridgeDestination{Id: d.PublicID, Name: d.Name,
			Type: gen.BridgeDestinationTypeBridge, ConnectionId: deref(d.Connection),
			ChannelId: deref(d.BridgeChannelID), ChannelName: nullableString(d.BridgeChannelName),
			Mentions: l1, MentionEntries: entries, MentionWarnings: warnings, Buttons: buttonSet, Limiter: limiter, Health: healthOf(d.Health), Routes: routes,
			Teams: teamRefs, TemplateError: templateError, CreatedAt: d.CreatedAt, Etag: &tag, OwningTeam: owner,
			OwningTeamId: ownerID, ManagedBy: managedBy, IsTest: &d.IsTest})
	case destinations.TypeSlack:
		err = out.FromSlackDestination(gen.SlackDestination{Id: d.PublicID, Name: d.Name,
			Type: gen.SlackDestinationTypeSlack, ConnectionId: deref(d.Connection),
			ChannelId: deref(d.SlackChannelID), ChannelName: nullableString(d.SlackChannelName),
			Mentions: l1, MentionEntries: entries, MentionWarnings: warnings, Buttons: buttonSet, Limiter: limiter, Health: healthOf(d.Health), Routes: routes,
			Teams: teamRefs, TemplateError: templateError, CreatedAt: d.CreatedAt, Etag: &tag, OwningTeam: owner,
			OwningTeamId: ownerID, ManagedBy: managedBy, IsTest: &d.IsTest})
	case destinations.TypeWebhook:
		var w gen.WebhookDestination
		if w, err = webhookOf(d); err == nil {
			w.Id, w.Name, w.Type = d.PublicID, d.Name, gen.WebhookDestinationTypeWebhook
			w.Mentions, w.MentionEntries, w.MentionWarnings = l1, entries, warnings
			w.Limiter, w.Health, w.Routes = limiter, healthOf(d.Health), routes
			w.Teams = teamRefs
			w.TemplateError, w.CreatedAt, w.Etag = templateError, d.CreatedAt, &tag
			w.OwningTeam, w.OwningTeamId, w.ManagedBy = owner, ownerID, managedBy
			err = out.FromWebhookDestination(w)
		}
	default:
		err = fmt.Errorf("the destination %s has the unknown type %q", d.PublicID, d.Type)
	}
	if err != nil {
		return gen.Destination{}, err
	}
	return out, nil
}

// webhookOf is the part of an outgoing webhook that only it has: its mode, request templates, proxy and Signing
// secret, with a warning while the previous Signing secret still signs.
func webhookOf(d destinations.Destination) (gen.WebhookDestination, error) {
	w := gen.WebhookDestination{Mode: gen.WebhookDestinationMode(deref(d.WebhookMode)),
		Proxy: gen.ProxyConfig{Enabled: d.Proxy.Enabled, Address: d.Proxy.Address,
			Username:       nullableString(d.Proxy.Username),
			PasswordStatus: &gen.SecretStatus{Set: d.Proxy.PasswordSet, UpdatedAt: nullableTime(d.Proxy.PasswordUpdatedAt)}},
		SigningSecretStatus: gen.SigningSecretStatus{Set: d.SigningSecret.Set,
			UpdatedAt:           nullableTime(d.SigningSecret.UpdatedAt),
			PreviousActiveSince: nullableTime(d.SigningSecret.PreviousActiveSince)},
		Warnings: []gen.DestinationWarning{}}
	if d.Proxy.Type != nil {
		t := gen.ProxyType(*d.Proxy.Type)
		w.Proxy.Type = &t
	}
	if since := d.SigningSecret.PreviousActiveSince; since != nil {
		w.Warnings = append(w.Warnings, gen.DestinationWarning{Kind: gen.PreviousSigningSecretActive,
			Since: nullableTime(since)})
	}
	if len(d.EventsConfig) > 0 {
		w.Events = &gen.WebhookEventsConfig{}
		if err := json.Unmarshal(d.EventsConfig, w.Events); err != nil {
			return w, fmt.Errorf("read the events request of %s: %w", d.PublicID, err)
		}
		if w.Events.Headers == nil {
			w.Events.Headers = []gen.HeaderTemplate{}
		}
		c := webhooks.EventsConfig{URL: w.Events.Url}
		for _, h := range w.Events.Headers {
			c.Headers = append(c.Headers, webhooks.Header{Name: h.Name, Value: h.Value})
		}
		for _, warning := range webhooks.Warnings("/events", c) {
			item := gen.DestinationWarning{Kind: gen.DestinationWarningKind(warning.Kind)}
			item.Field.Set(warning.Field)
			w.Warnings = append(w.Warnings, item)
		}
	}
	if len(d.TemplateConfig) > 0 {
		w.Template = &gen.WebhookTemplateConfig{}
		if err := json.Unmarshal(d.TemplateConfig, w.Template); err != nil {
			return w, fmt.Errorf("read the request templates of %s: %w", d.PublicID, err)
		}
		c, err := webhooks.ParseTemplateConfig(d.TemplateConfig)
		if err != nil {
			return w, err
		}
		for _, warning := range webhooks.TemplateWarnings("/template", c) {
			item := gen.DestinationWarning{Kind: gen.DestinationWarningKind(warning.Kind)}
			item.Field.Set(warning.Field)
			w.Warnings = append(w.Warnings, item)
		}
	}
	return w, nil
}

// errDestinationNotFound is a Destination that does not exist or is deleted.
var errDestinationNotFound = problem(http.StatusNotFound, typeNotFound, "", "No such destination.")

// webhookRequester is who changes the secrets of an outgoing webhook, and how.
func webhookRequester(ctx context.Context) (webhooks.Requester, error) {
	r, err := destinationRequester(ctx)
	if err != nil {
		return webhooks.Requester{}, err
	}
	return webhooks.Requester{Actor: r.Actor, Transport: r.Transport, Address: r.Address}, nil
}

// webhookProblem maps the errors of the Secrets and Signing secrets to their problems.
func webhookProblem(err error) error {
	var f *webhooks.FieldError
	switch {
	case errors.Is(err, webhooks.ErrNotFound):
		return errDestinationNotFound
	case errors.Is(err, webhooks.ErrNotWebhook):
		return problem(http.StatusConflict, typeConflict, codeNotWebhook, "The Destination is not an outgoing webhook.")
	case errors.Is(err, webhooks.ErrNoSecret):
		return problem(http.StatusNotFound, typeNotFound, "", "No such secret.")
	case errors.Is(err, webhooks.ErrVersionMismatch):
		return errPreconditionFailed
	case errors.As(err, &f):
		return fieldProblem(http.StatusUnprocessableEntity, f.Pointer, f.Code, f.Detail)
	}
	return err
}

// signingStatusOf is the API form of the status of the Signing secrets.
func signingStatusOf(st webhooks.SigningStatus) gen.SigningSecretStatus {
	return gen.SigningSecretStatus{Set: st.Set, UpdatedAt: nullableTime(st.UpdatedAt),
		PreviousActiveSince: nullableTime(st.PreviousActiveSince)}
}

// optionalIfMatch is the version an optional If-Match names, nil without one.
func optionalIfMatch(v *string) (*int64, error) {
	if v == nil {
		return nil, nil
	}
	return ifMatch(*v)
}

// ListDestinationSecrets is listDestinationSecrets (C-15.FR-10): the names of the Secrets with their status, never a
// value, and the ETag of the Secrets.
func (s *Server) ListDestinationSecrets(ctx context.Context, req gen.ListDestinationSecretsRequestObject) (
	gen.ListDestinationSecretsResponseObject, error) {
	list, err := s.webhooks.ListSecrets(ctx, req.DestinationId)
	if err != nil {
		return nil, webhookProblem(err)
	}
	out := gen.DestinationSecretList{Items: make([]gen.DestinationSecret, 0, len(list.Items))}
	for _, it := range list.Items {
		item := gen.DestinationSecret{Name: it.Name, Set: true}
		item.UpdatedAt.Set(it.UpdatedAt)
		out.Items = append(out.Items, item)
	}
	tag := etag(list.Version)
	return gen.ListDestinationSecrets200JSONResponse{Body: out,
		Headers: gen.ListDestinationSecrets200ResponseHeaders{ETag: &tag}}, nil
}

// SetDestinationSecret is setDestinationSecret (C-15.FR-10): the value is write-only; the answer is its status.
func (s *Server) SetDestinationSecret(ctx context.Context, req gen.SetDestinationSecretRequestObject) (
	gen.SetDestinationSecretResponseObject, error) {
	r, err := webhookRequester(ctx)
	if err != nil {
		return nil, err
	}
	version, err := optionalIfMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	if req.Body == nil || req.Body.Value == nil {
		return nil, fieldProblem(http.StatusBadRequest, "/value", fieldRequired, "The value is missing.")
	}
	sec, next, err := s.webhooks.SetSecret(ctx, r, req.DestinationId, version, req.SecretName,
		logging.Secret(*req.Body.Value))
	if err != nil {
		return nil, webhookProblem(err)
	}
	item := gen.DestinationSecret{Name: sec.Name, Set: true}
	item.UpdatedAt.Set(sec.UpdatedAt)
	tag := etag(next)
	return gen.SetDestinationSecret200JSONResponse{Body: item,
		Headers: gen.SetDestinationSecret200ResponseHeaders{ETag: &tag}}, nil
}

// DeleteDestinationSecret is deleteDestinationSecret (C-15.FR-10).
func (s *Server) DeleteDestinationSecret(ctx context.Context, req gen.DeleteDestinationSecretRequestObject) (
	gen.DeleteDestinationSecretResponseObject, error) {
	r, err := webhookRequester(ctx)
	if err != nil {
		return nil, err
	}
	version, err := optionalIfMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	if err := s.webhooks.DeleteSecret(ctx, r, req.DestinationId, version, req.SecretName); err != nil {
		return nil, webhookProblem(err)
	}
	return gen.DeleteDestinationSecret204Response{}, nil
}

// GetSigningSecret is getSigningSecret (C-15.FR-5): the status of the Signing secrets, never a value.
func (s *Server) GetSigningSecret(ctx context.Context, req gen.GetSigningSecretRequestObject) (
	gen.GetSigningSecretResponseObject, error) {
	st, err := s.webhooks.SigningStatus(ctx, req.DestinationId)
	if err != nil {
		return nil, webhookProblem(err)
	}
	return gen.GetSigningSecret200JSONResponse(signingStatusOf(st)), nil
}

// GenerateSigningSecret is generateSigningSecret (C-15.FR-5): the new Signing secret, shown once; the previous one
// still signs until it is retired.
func (s *Server) GenerateSigningSecret(ctx context.Context, req gen.GenerateSigningSecretRequestObject) (
	gen.GenerateSigningSecretResponseObject, error) {
	r, err := webhookRequester(ctx)
	if err != nil {
		return nil, err
	}
	secret, st, err := s.webhooks.GenerateSigningSecret(ctx, r, req.DestinationId)
	if err != nil {
		return nil, webhookProblem(err)
	}
	return gen.GenerateSigningSecret201JSONResponse{Secret: string(secret), Status: signingStatusOf(st)}, nil
}

// RetirePreviousSigningSecret is retirePreviousSigningSecret (C-15.FR-5): the previous Signing secret signs no more.
func (s *Server) RetirePreviousSigningSecret(ctx context.Context, req gen.RetirePreviousSigningSecretRequestObject) (
	gen.RetirePreviousSigningSecretResponseObject, error) {
	r, err := webhookRequester(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.webhooks.RetirePreviousSigningSecret(ctx, r, req.DestinationId); err != nil {
		return nil, webhookProblem(err)
	}
	return gen.RetirePreviousSigningSecret204Response{}, nil
}
