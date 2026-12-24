// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"net/http"

	"github.com/oapi-codegen/nullable"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/maintenance"
	"github.com/muster-io/muster/internal/routing"
)

// routeRequester is who asks for a change of a Route through the API.
func routeRequester(ctx context.Context) (routing.Requester, error) {
	id, err := identity(ctx)
	if err != nil {
		return routing.Requester{}, err
	}
	return routing.Requester{Actor: id.Actor(), Transport: id.Transport, Address: clientAddress(ctx)}, nil
}

// ListRoutes is listRoutes: every Route in evaluation order, the Default route last, with the list ETag; with team,
// only those a Team owns, or the Teams of the calling User (C-25.FR-2).
func (s *Server) ListRoutes(ctx context.Context, req gen.ListRoutesRequestObject) (gen.ListRoutesResponseObject,
	error) {
	team, user, err := owningTeamQuery(ctx, req.Params.Team)
	if err != nil {
		return nil, err
	}
	var list routing.List
	if req.Params.Team == nil {
		list, err = s.routes.List(ctx)
	} else {
		list, err = s.routes.ListOwned(ctx, routing.OwnerFilter{Team: team, UserID: user})
	}
	if err != nil {
		return nil, err
	}
	body, err := s.routeListView(ctx, list)
	if err != nil {
		return nil, err
	}
	tag := etag(list.Version)
	return gen.ListRoutes200JSONResponse{Body: body, Headers: gen.ListRoutes200ResponseHeaders{ETag: &tag}}, nil
}

// CreateRoute is createRoute: the Route goes before the Default route.
func (s *Server) CreateRoute(ctx context.Context, req gen.CreateRouteRequestObject) (gen.CreateRouteResponseObject,
	error) {
	r, err := routeRequester(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	in, err := s.routeWriteInput(ctx, *req.Body)
	if err != nil {
		return nil, err
	}
	rt, err := s.routes.Create(ctx, r, in)
	if err != nil {
		return nil, err
	}
	body, err := s.routeView(ctx, rt)
	if err != nil {
		return nil, err
	}
	tag, location := etag(rt.Version), BasePath+"/routes/"+rt.PublicID
	return gen.CreateRoute201JSONResponse{Body: body,
		Headers: gen.CreateRoute201ResponseHeaders{ETag: &tag, Location: &location}}, nil
}

// GetRoute is getRoute.
func (s *Server) GetRoute(ctx context.Context, req gen.GetRouteRequestObject) (gen.GetRouteResponseObject, error) {
	rt, err := s.routes.Get(ctx, req.RouteId)
	if err != nil {
		return nil, err
	}
	body, err := s.routeView(ctx, rt)
	if err != nil {
		return nil, err
	}
	if body.Maintenance, err = s.objectMaintenance(ctx, maintenance.ObjectRoute, rt.PublicID); err != nil {
		return nil, err
	}
	tag := etag(rt.Version)
	return gen.GetRoute200JSONResponse{Body: body, Headers: gen.GetRoute200ResponseHeaders{ETag: &tag}}, nil
}

// UpdateRoute is updateRoute, with If-Match; it applies to the next Alerts routed.
func (s *Server) UpdateRoute(ctx context.Context, req gen.UpdateRouteRequestObject) (gen.UpdateRouteResponseObject,
	error) {
	r, err := routeRequester(ctx)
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
	in, err := s.routeWriteInput(ctx, *req.Body)
	if err != nil {
		return nil, err
	}
	rt, err := s.routes.Update(ctx, r, req.RouteId, version, in)
	if err != nil {
		return nil, err
	}
	body, err := s.routeView(ctx, rt)
	if err != nil {
		return nil, err
	}
	tag := etag(rt.Version)
	return gen.UpdateRoute200JSONResponse{Body: body, Headers: gen.UpdateRoute200ResponseHeaders{ETag: &tag}}, nil
}

// DeleteRoute is deleteRoute: the Route leaves the evaluation order at once; the Default route cannot be deleted.
func (s *Server) DeleteRoute(ctx context.Context, req gen.DeleteRouteRequestObject) (gen.DeleteRouteResponseObject,
	error) {
	r, err := routeRequester(ctx)
	if err != nil {
		return nil, err
	}
	var version *int64
	if req.Params.IfMatch != nil {
		if version, err = ifMatch(*req.Params.IfMatch); err != nil {
			return nil, err
		}
	}
	if err := s.routes.Delete(ctx, r, req.RouteId, version); err != nil {
		return nil, err
	}
	return gen.DeleteRoute204Response{}, nil
}

// MoveOpenAlertGroups is moveOpenAlertGroups: the open Alert Groups of the Route move to the Default route, after
// which the Route can be deleted.
func (s *Server) MoveOpenAlertGroups(ctx context.Context, req gen.MoveOpenAlertGroupsRequestObject) (
	gen.MoveOpenAlertGroupsResponseObject, error) {
	r, err := routeRequester(ctx)
	if err != nil {
		return nil, err
	}
	moved, err := s.alertGroups.MoveOpenAlertGroups(ctx, groups.Requester{Actor: r.Actor, Transport: r.Transport,
		Address: r.Address}, req.RouteId)
	if err != nil {
		return nil, err
	}
	return gen.MoveOpenAlertGroups200JSONResponse{Moved: moved}, nil
}

// ReorderRoutes is reorderRoutes: If-Match carries the list ETag of listRoutes.
func (s *Server) ReorderRoutes(ctx context.Context, req gen.ReorderRoutesRequestObject) (
	gen.ReorderRoutesResponseObject, error) {
	r, err := routeRequester(ctx)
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
	list, err := s.routes.Reorder(ctx, r, version, req.Body.RouteIds)
	if err != nil {
		return nil, err
	}
	body, err := s.routeListView(ctx, list)
	if err != nil {
		return nil, err
	}
	tag := etag(list.Version)
	return gen.ReorderRoutes200JSONResponse{Body: body,
		Headers: gen.ReorderRoutes200ResponseHeaders{ETag: &tag}}, nil
}

// ListRouteProfiles is listRouteProfiles: Paging and Informational, from the built-in defaults.
func (s *Server) ListRouteProfiles(context.Context, gen.ListRouteProfilesRequestObject) (
	gen.ListRouteProfilesResponseObject, error) {
	profiles := routing.Profiles()
	out := gen.RouteProfileList{Items: make([]gen.RouteProfile, 0, len(profiles))}
	for _, p := range profiles {
		out.Items = append(out.Items, gen.RouteProfile{Id: gen.RouteProfileId(p.ID), Name: p.Name,
			MinimumSeverity: gen.MinimumSeverity(p.MinimumSeverity),
			Urgent:          p.MinimumSeverity == routing.MinimumCritical, GroupKey: p.GroupKey,
			Policy: routePolicyOf(p.Policy)})
	}
	return gen.ListRouteProfiles200JSONResponse(out), nil
}

// PreviewGroupKey is previewGroupKey: how the Stored Snapshots of the period group with the current and the proposed
// Group key.
func (s *Server) PreviewGroupKey(ctx context.Context, req gen.PreviewGroupKeyRequestObject) (
	gen.PreviewGroupKeyResponseObject, error) {
	if req.Body == nil {
		return nil, fieldProblem(http.StatusBadRequest, "", fieldRequired, "The request body is missing.")
	}
	in := routing.PreviewRequest{ProposedGroupKey: req.Body.ProposedGroupKey}
	if req.Body.RouteId.IsSpecified() && !req.Body.RouteId.IsNull() {
		in.RouteID = req.Body.RouteId.MustGet()
	}
	if req.Body.Matchers != nil {
		in.Matchers = make([]routing.Matcher, 0, len(*req.Body.Matchers))
		for _, m := range *req.Body.Matchers {
			in.Matchers = append(in.Matchers, routing.Matcher{Label: m.Label, Op: string(m.Op), Value: m.Value})
		}
	}
	if req.Body.PeriodSeconds != nil {
		period := int64(*req.Body.PeriodSeconds)
		in.PeriodSeconds = &period
	}
	if m := req.Body.MinimumSeverity; m != nil {
		in.MinimumSeverity = new(string(*m))
	}
	in.DeliverToTeams = req.Body.DeliverToTeams
	if req.Body.DestinationEntries != nil {
		entries := make([]routing.DestinationEntry, 0, len(*req.Body.DestinationEntries))
		for _, e := range *req.Body.DestinationEntries {
			entry := routing.DestinationEntry{DestinationID: e.DestinationId}
			if e.SeverityCondition != nil {
				entry.Condition = routing.SeverityCondition(*e.SeverityCondition)
			}
			entries = append(entries, entry)
		}
		in.DestinationEntries = &entries
	}
	p, err := s.routes.Preview(ctx, in)
	if err != nil {
		return nil, err
	}
	out := gen.GroupKeyPreview{PeriodSeconds: int(p.PeriodSeconds), Truncated: p.Truncated,
		Proposed: previewSideOf(p.Proposed)}
	if p.Current != nil {
		current := previewSideOf(*p.Current)
		out.Current = &current
	}
	if p.Delivery != nil {
		d := deliveryPreviewOf(*p.Delivery)
		out.Delivery = &d
	}
	return gen.PreviewGroupKey200JSONResponse(out), nil
}

func previewTeamRef(t routing.PreviewTeam) gen.TeamRef {
	return gen.TeamRef{Id: t.PublicID, Name: t.Name, Slug: t.Slug}
}

func previewDestinationRef(d routing.PreviewDestination) gen.DestinationRef {
	return gen.DestinationRef{Id: d.PublicID, Name: d.Name, Type: gen.DestinationType(d.Type),
		Health: healthOf(destinations.Health{State: d.Health, Since: d.BrokenSince, Reason: d.BrokenReason})}
}

func deliveryPreviewOf(d routing.DeliveryPreview) gen.DeliveryPreview {
	out := gen.DeliveryPreview{SharedKeyWarning: d.SharedKeyWarning,
		AlertGroups:       make([]gen.DeliveryPreviewGroup, 0, len(d.AlertGroups)),
		DestinationCounts: make([]gen.DeliveryPreviewCount, 0, len(d.DestinationCounts))}
	for _, g := range d.AlertGroups {
		v := gen.DeliveryPreviewGroup{GroupKeyValues: g.GroupKeyValues, AlertCount: g.AlertCount,
			SeverityLevel: gen.SeverityLevel(g.SeverityLevel), Teams: make([]gen.TeamRef, len(g.Teams)),
			Destinations: make([]gen.DeliveryPreviewDestination, len(g.Destinations))}
		for i, t := range g.Teams {
			v.Teams[i] = previewTeamRef(t)
		}
		for i, rd := range g.Destinations {
			dv := gen.DeliveryPreviewDestination{Destination: previewDestinationRef(rd.Destination),
				Entries: make([]gen.DeliveryEntry, len(rd.Entries))}
			for j, e := range rd.Entries {
				dv.Entries[j] = gen.DeliveryEntry{Kind: gen.DeliveryEntryKind(e.Kind),
					SeverityCondition: gen.SeverityCondition(e.Condition)}
				if e.Team != nil {
					dv.Entries[j].Team.Set(previewTeamRef(*e.Team))
				} else {
					dv.Entries[j].Team.SetNull()
				}
			}
			v.Destinations[i] = dv
		}
		out.AlertGroups = append(out.AlertGroups, v)
	}
	for _, c := range d.DestinationCounts {
		out.DestinationCounts = append(out.DestinationCounts, gen.DeliveryPreviewCount{
			Destination: previewDestinationRef(c.Destination), AlertGroupCount: c.AlertGroupCount})
	}
	return out
}

func previewSideOf(side routing.PreviewSide) gen.GroupKeyPreviewSide {
	out := gen.GroupKeyPreviewSide{AlertGroupCount: side.AlertGroupCount,
		Examples: make([]gen.GroupKeyPreviewExample, 0, len(side.Examples))}
	for _, e := range side.Examples {
		out.Examples = append(out.Examples, gen.GroupKeyPreviewExample{GroupKeyValues: e.GroupKeyValues,
			AlertCount: e.AlertCount})
	}
	return out
}

// ListRouteSuggestions is listRouteSuggestions: the suggestions that apply and that the calling User has not
// dismissed; a Service account has no dismissals.
func (s *Server) ListRouteSuggestions(ctx context.Context, _ gen.ListRouteSuggestionsRequestObject) (
	gen.ListRouteSuggestionsResponseObject, error) {
	id, err := identity(ctx)
	if err != nil {
		return nil, err
	}
	var user *int64
	if !id.IsServiceAccount() {
		user = &id.Session.User.ID
	}
	list, err := s.routes.Suggestions(ctx, user)
	if err != nil {
		return nil, err
	}
	out := gen.RouteSuggestionList{Items: make([]gen.RouteSuggestion, 0, len(list))}
	for _, sg := range list {
		out.Items = append(out.Items, gen.RouteSuggestion{Id: gen.RouteSuggestionId(sg.ID), Route: routeInputFor(sg.Route)})
	}
	return gen.ListRouteSuggestions200JSONResponse(out), nil
}

// AcceptRouteSuggestion is acceptRouteSuggestion: the suggested Route at the top of the list.
func (s *Server) AcceptRouteSuggestion(ctx context.Context, req gen.AcceptRouteSuggestionRequestObject) (
	gen.AcceptRouteSuggestionResponseObject, error) {
	r, err := routeRequester(ctx)
	if err != nil {
		return nil, err
	}
	var destinations []string
	if req.Body != nil && req.Body.DestinationIds != nil {
		destinations = *req.Body.DestinationIds
	}
	rt, err := s.routes.AcceptSuggestion(ctx, r, string(req.SuggestionId), destinations)
	if err != nil {
		return nil, err
	}
	body, err := s.routeView(ctx, rt)
	if err != nil {
		return nil, err
	}
	tag, location := etag(rt.Version), BasePath+"/routes/"+rt.PublicID
	return gen.AcceptRouteSuggestion201JSONResponse{Body: body,
		Headers: gen.AcceptRouteSuggestion201ResponseHeaders{ETag: &tag, Location: &location}}, nil
}

// DismissRouteSuggestion is dismissRouteSuggestion: remembered for the calling User, so a Service account is refused.
func (s *Server) DismissRouteSuggestion(ctx context.Context, req gen.DismissRouteSuggestionRequestObject) (
	gen.DismissRouteSuggestionResponseObject, error) {
	id, err := identity(ctx)
	if err != nil {
		return nil, err
	}
	if id.IsServiceAccount() {
		return nil, errServiceAccountDenied
	}
	if err := s.routes.DismissSuggestion(ctx, id.Session.User.ID, string(req.SuggestionId)); err != nil {
		return nil, err
	}
	return gen.DismissRouteSuggestion204Response{}, nil
}

// ListRouteLabelSuggestions is listRouteLabelSuggestions: the labels of the Route's recent Alert Groups to suggest for
// "Labels in the message", each with an example value (C-29.FR-2).
func (s *Server) ListRouteLabelSuggestions(ctx context.Context, req gen.ListRouteLabelSuggestionsRequestObject) (
	gen.ListRouteLabelSuggestionsResponseObject, error) {
	items, err := s.routes.LabelSuggestions(ctx, req.RouteId)
	if err != nil {
		return nil, err
	}
	out := gen.RouteLabelSuggestionList{Items: make([]gen.RouteLabelSuggestion, 0, len(items))}
	for _, it := range items {
		out.Items = append(out.Items, gen.RouteLabelSuggestion{Label: it.Label, ExampleValue: it.ExampleValue,
			AlertGroupCount: int(it.AlertGroupCount)})
	}
	return gen.ListRouteLabelSuggestions200JSONResponse(out), nil
}

// routeInputFor is the API form of a Route to create, with its Minimum severity and the urgent mark that follows it.
func routeInputFor(in routing.Input) gen.RouteInput {
	description := ""
	if in.Description != nil {
		description = *in.Description
	}
	minimum := gen.MinimumSeverityNone
	if in.MinimumSeverity != nil {
		minimum = gen.MinimumSeverity(*in.MinimumSeverity)
	}
	urgent := minimum == gen.MinimumSeverityCritical
	ids := in.DestinationIDs
	if ids == nil {
		ids = []string{}
	}
	entries := make([]gen.DestinationEntry, 0, len(ids))
	for _, id := range ids {
		entries = append(entries, gen.DestinationEntry{DestinationId: id,
			SeverityCondition: new(gen.SeverityConditionAny)})
	}
	deliver, chains := in.DeliverToTeams != nil && *in.DeliverToTeams, in.RunTeamChains == nil || *in.RunTeamChains
	out := gen.RouteInput{Name: in.Name, Description: &description, MinimumSeverity: &minimum, Urgent: &urgent,
		GroupKey: in.GroupKey, DestinationIds: &ids, DestinationEntries: &entries, DeliverToTeams: &deliver,
		RunTeamChains: &chains, Matchers: make([]gen.Matcher, 0, len(in.Matchers)),
		Policy: routePolicyOf(in.Policy), OwnMessageLabels: in.OwnMessageLabels}
	if in.MessageLabels != nil {
		out.MessageLabels = &in.MessageLabels
	}
	for _, m := range in.Matchers {
		out.Matchers = append(out.Matchers, gen.Matcher{Label: m.Label, Op: gen.MatcherOp(m.Op), Value: m.Value})
	}
	return out
}

func routeListOf(list routing.List) gen.RouteList {
	out := gen.RouteList{Items: make([]gen.Route, 0, len(list.Routes))}
	for _, rt := range list.Routes {
		out.Items = append(out.Items, routeOf(rt))
	}
	return out
}

// routeOf is the API form of a Route without its Destinations, which routeView adds, with its template error and its
// active Storm.
func routeOf(rt routing.Route) gen.Route {
	rt = rt.CompatibilityView()
	tag, description := etag(rt.Version), rt.Description
	key := rt.GroupKey
	if key == nil {
		key = []string{}
	}
	out := gen.Route{
		Id: rt.PublicID, Name: rt.Name, Description: &description, Position: rt.Position, IsDefault: rt.IsDefault,
		MinimumSeverity: gen.MinimumSeverity(rt.MinimumSeverity), Urgent: rt.Urgent,
		GroupKey: key, Matchers: make([]gen.Matcher, 0, len(rt.Matchers)),
		DestinationIds: []gen.PublicId{}, Destinations: []gen.DestinationRef{}, Policy: routePolicyOf(rt.Policy),
		DestinationEntries: make([]gen.DestinationEntry, 0, len(rt.DestinationEntries)),
		DeliverToTeams:     rt.DeliverToTeams, RunTeamChains: rt.RunTeamChains,
		StormActive: rt.Storm != nil, OpenAlertGroupCount: int(rt.OpenAlertGroupCount), CreatedAt: rt.CreatedAt.UTC(),
		Etag: &tag, OwnMessageLabels: rt.OwnMessageLabels, MessageLabels: rt.MessageLabels,
		OwnMessageLayout: rt.OwnMessageLayout, MessageLayout: routeMessageLayoutOf(rt.MessageLayout),
		ManagedBy: managedByOf(rt.ManagedBy),
	}
	if out.MessageLabels == nil {
		out.MessageLabels = []string{}
	}
	if o := rt.OwningTeam; o != nil {
		out.OwningTeam = teamRefOf(o.PublicID, o.Name, o.Slug, o.Deleted, true)
		out.OwningTeamId = owningTeamIDOf(o.PublicID, true)
	} else {
		out.OwningTeam = teamRefOf("", "", "", false, false)
		out.OwningTeamId = owningTeamIDOf("", false)
	}
	if rt.Storm != nil {
		out.Storm = &gen.RouteStorm{Since: rt.Storm.Since.UTC(), AlertGroupCount: int(rt.Storm.AlertGroupCount)}
	}
	if te := rt.TemplateError; te != nil {
		out.TemplateError = &gen.TemplateErrorState{Since: te.Since.UTC(), Error: te.Error,
			Fallback: gen.FallbackTemplate}
	}
	for _, m := range rt.Matchers {
		out.Matchers = append(out.Matchers, gen.Matcher{Label: m.Label, Op: gen.MatcherOp(m.Op), Value: m.Value})
	}
	for _, e := range rt.DestinationEntries {
		out.DestinationEntries = append(out.DestinationEntries, gen.DestinationEntry{DestinationId: e.DestinationID,
			SeverityCondition: new(gen.SeverityCondition(e.Condition))})
	}
	out.ChainEntries = make([]gen.ChainEntry, len(rt.ChainEntries))
	for i, e := range rt.ChainEntries {
		out.ChainEntries[i] = gen.ChainEntry{ChainId: e.ChainID, SeverityCondition: new(gen.SeverityCondition(e.Condition))}
	}
	out.Chains = make([]gen.EscalationChainRef, len(rt.Chains))
	for i, c := range rt.Chains {
		out.Chains[i] = gen.EscalationChainRef{Id: c.PublicID, Name: c.Name,
			OwningTeam: teamRefOf("", "", "", false, false)}
		if o := c.OwningTeam; o != nil {
			out.Chains[i].OwningTeam = teamRefOf(o.PublicID, o.Name, o.Slug, o.Deleted, true)
		}
	}
	return out
}

func routePolicyOf(p routing.Policy) gen.RoutePolicy {
	snooze := make([]int, len(p.SnoozeDurationsSeconds))
	for i, d := range p.SnoozeDurationsSeconds {
		snooze[i] = int(d)
	}
	loud := make([]gen.MentionEvent, len(p.LoudEvents))
	for i, e := range p.LoudEvents {
		loud[i] = gen.MentionEvent(e)
	}
	return gen.RoutePolicy{
		ReopenWindowSeconds: int(p.ReopenWindowSeconds), GracePeriodSeconds: int(p.GracePeriodSeconds),
		UrgentRiseRemovesAck: p.UrgentRiseRemovesAck, SnoozeDurationsSeconds: snooze,
		ThreadBatchingWindowSeconds: int(p.ThreadBatchingWindowSeconds), StormThreshold: int(p.StormThreshold),
		Language: gen.Language(p.Language),
		Templates: gen.RouteTemplates{RootMessage: nullableString(p.Templates.RootMessage),
			Line: nullableString(p.Templates.Line), AckTimeoutNotice: nullableString(p.Templates.AckTimeoutNotice)},
		AckTimeout: gen.AckTimeoutPolicy{Enabled: p.AckTimeout.Enabled,
			FirstIntervalSeconds: int(p.AckTimeout.FirstIntervalSeconds)},
		Reminders: gen.RemindersPolicy{Enabled: p.Reminders.Enabled,
			FirstIntervalSeconds: int(p.Reminders.FirstIntervalSeconds), CapSeconds: int(p.Reminders.CapSeconds)},
		AutoUnacknowledge: p.AutoUnacknowledge, LoudEvents: &loud, NewAlertsRemoveAck: &p.NewAlertsRemoveAck,
	}
}

// The old operation still requires only routes:write. A new reference or
// difference also requires read access to the selected presentation.
func (s *Server) routeWriteInput(ctx context.Context, b gen.RouteInput) (routing.Input, error) {
	in := routeInputOf(b)
	p := b.MessageProfile
	if p == nil {
		return in, nil
	}
	if err := s.requireProfiles(ctx); err != nil {
		return in, err
	}
	id, err := identity(ctx)
	if err != nil {
		return in, err
	}
	if !id.Can(auth.Permission(gen.MessageProfilesRead)) {
		return in, forbidden(gen.MessageProfilesRead)
	}
	input := &routing.MessageProfileInput{Channels: profileChannels(p.RouteChannels), CanReadRules: id.Can(auth.Permission(gen.LinkRulesRead))}
	if p.ProfileId.IsSpecified() {
		input.ProfileID = new(string)
		if !p.ProfileId.IsNull() {
			*input.ProfileID = p.ProfileId.MustGet()
		}
	}
	if p.RouteOverride != nil {
		input.Route = new(profileOverride(*p.RouteOverride))
	}
	in.MessageProfile = input
	return in, nil
}

// routeInputOf is the Route a request writes; urgent true without minimum_severity, a 0.1 client's urgent mark, is read
// as the Minimum severity critical by routing (C-26.FR-10).
func routeInputOf(in gen.RouteInput) routing.Input {
	t := in.Policy.Templates
	out := routing.Input{Name: in.Name, Description: in.Description, Urgent: in.Urgent != nil && *in.Urgent,
		GroupKey: in.GroupKey, DeliverToTeams: in.DeliverToTeams, RunTeamChains: in.RunTeamChains,
		Policy: routingPolicyOf(in.Policy), OwningTeamID: owningTeamOf(in.OwningTeamId),
		Keep: routing.KeepTemplates{RootMessage: !t.RootMessage.IsSpecified(), Line: !t.Line.IsSpecified(),
			AckTimeoutNotice: !t.AckTimeoutNotice.IsSpecified()}, OwnMessageLabels: in.OwnMessageLabels,
		KeepNewAlertsRemoveAck: in.Policy.NewAlertsRemoveAck == nil, ManagedBy: managedByIn(in.ManagedBy)}
	if in.MessageLabels != nil {
		out.MessageLabels = append([]string{}, *in.MessageLabels...)
	}
	out.OwnMessageLayout = in.OwnMessageLayout
	if in.MessageLayout != nil {
		out.MessageLayout = new(routeMessageLayoutIn(*in.MessageLayout))
	}
	if in.MinimumSeverity != nil {
		out.MinimumSeverity = new(string(*in.MinimumSeverity))
	}
	if in.DestinationIds != nil {
		out.DestinationIDs = append([]string{}, *in.DestinationIds...)
	}
	if in.DestinationEntries != nil {
		entries := make([]routing.DestinationEntry, len(*in.DestinationEntries))
		for i, e := range *in.DestinationEntries {
			entries[i] = routing.DestinationEntry{DestinationID: e.DestinationId}
			if e.SeverityCondition != nil {
				entries[i].Condition = routing.SeverityCondition(*e.SeverityCondition)
			}
		}
		out.DestinationEntries = &entries
	}
	if in.ChainEntries != nil {
		entries := make([]routing.ChainEntry, len(*in.ChainEntries))
		for i, e := range *in.ChainEntries {
			entries[i] = routing.ChainEntry{ChainID: e.ChainId}
			if e.SeverityCondition != nil {
				entries[i].Condition = routing.SeverityCondition(*e.SeverityCondition)
			}
		}
		out.ChainEntries = &entries
	}
	for _, m := range in.Matchers {
		out.Matchers = append(out.Matchers, routing.Matcher{Label: m.Label, Op: string(m.Op), Value: m.Value})
	}
	return out
}

func routingPolicyOf(p gen.RoutePolicy) routing.Policy {
	snooze := make([]int64, len(p.SnoozeDurationsSeconds))
	for i, d := range p.SnoozeDurationsSeconds {
		snooze[i] = int64(d)
	}
	out := routing.Policy{
		ReopenWindowSeconds: int64(p.ReopenWindowSeconds), GracePeriodSeconds: int64(p.GracePeriodSeconds),
		UrgentRiseRemovesAck: p.UrgentRiseRemovesAck, SnoozeDurationsSeconds: snooze,
		ThreadBatchingWindowSeconds: int64(p.ThreadBatchingWindowSeconds), StormThreshold: int64(p.StormThreshold),
		Language: string(p.Language),
		Templates: routing.Templates{RootMessage: templateOf(p.Templates.RootMessage),
			Line: templateOf(p.Templates.Line), AckTimeoutNotice: templateOf(p.Templates.AckTimeoutNotice)},
		AckTimeout: routing.AckTimeout{Enabled: p.AckTimeout.Enabled,
			FirstIntervalSeconds: int64(p.AckTimeout.FirstIntervalSeconds)},
		Reminders: routing.Reminders{Enabled: p.Reminders.Enabled,
			FirstIntervalSeconds: int64(p.Reminders.FirstIntervalSeconds), CapSeconds: int64(p.Reminders.CapSeconds)},
		AutoUnacknowledge: p.AutoUnacknowledge,
	}
	// Left out, the Loud and Quiet settings stay nil and unset, which routing reads as left out (C-36.FR-10).
	if p.LoudEvents != nil {
		out.LoudEvents = make([]string, len(*p.LoudEvents))
		for i, e := range *p.LoudEvents {
			out.LoudEvents[i] = string(e)
		}
	}
	if p.NewAlertsRemoveAck != nil {
		out.NewAlertsRemoveAck = *p.NewAlertsRemoveAck
	}
	return out
}

// routeMessageLayoutOf is the API form of a Route's effective message layout (C-38.FR-15).
func routeMessageLayoutOf(l routing.MessageLayout) gen.RouteMessageLayout {
	out := gen.RouteMessageLayout{Order: make([]gen.RouteMessageLayoutBlock, len(l.Order)),
		Fields: make([]gen.RouteMessageLayoutField, len(l.Fields)), ShowSummary: l.ShowSummary,
		ShowDescription: l.ShowDescription, ShowLabels: l.ShowLabels, ShowAlerts: l.ShowAlerts,
		AlertsListed: l.AlertsListed, ShowLinks: l.ShowLinks}
	for i, b := range l.Order {
		out.Order[i] = gen.RouteMessageLayoutBlock(b)
	}
	for i, f := range l.Fields {
		out.Fields[i] = gen.RouteMessageLayoutField{Field: gen.RouteMessageLayoutFieldName(f.Field)}
		if f.Label != "" {
			out.Fields[i].Label = new(f.Label)
		}
	}
	return out
}

// routeMessageLayoutIn is the message layout a request writes, checked by routing (C-38.FR-4).
func routeMessageLayoutIn(l gen.RouteMessageLayout) routing.MessageLayout {
	out := routing.MessageLayout{Order: make([]string, len(l.Order)), Fields: make([]routing.LayoutField, len(l.Fields)),
		ShowSummary: l.ShowSummary, ShowDescription: l.ShowDescription, ShowLabels: l.ShowLabels,
		ShowAlerts: l.ShowAlerts, AlertsListed: l.AlertsListed, ShowLinks: l.ShowLinks}
	for i, b := range l.Order {
		out.Order[i] = string(b)
	}
	for i, f := range l.Fields {
		out.Fields[i] = routing.LayoutField{Field: string(f.Field)}
		if f.Label != nil {
			out.Fields[i].Label = *f.Label
		}
	}
	return out
}

// templateOf is a template as given: nil when it is absent or null, which is the built-in template; an update keeps
// the stored template of an absent key (routing.KeepTemplates).
func templateOf(v nullable.Nullable[string]) *string {
	if !v.IsSpecified() || v.IsNull() {
		return nil
	}
	s := v.MustGet()
	return &s
}

// fillDestinations sets the Destinations of the API forms out of the Routes rts, one for one, with their health
// (C-08.FR-1).
func (s *Server) fillDestinations(ctx context.Context, rts []routing.Route, out []gen.Route) error {
	if s.destinations == nil || len(rts) == 0 {
		return nil
	}
	ids := make([]int64, len(rts))
	for i, rt := range rts {
		ids[i] = rt.ID
	}
	refs, err := s.destinations.RouteRefs(ctx, ids)
	if err != nil {
		return err
	}
	for i, rt := range rts {
		o := &out[i]
		for _, r := range refs[rt.ID] {
			o.DestinationIds = append(o.DestinationIds, r.PublicID)
			o.Destinations = append(o.Destinations, gen.DestinationRef{Id: r.PublicID, Name: r.Name,
				Type: gen.DestinationType(r.Type), Health: healthOf(r.Health)})
		}
	}
	return nil
}

func (s *Server) visibleRouteProfile(ctx context.Context, p *routing.MessageProfile) *gen.RouteMessageProfile {
	if s.messageProfiles == nil || p == nil {
		return nil
	}
	id, err := identity(ctx)
	if err != nil || !id.Can(auth.Permission(gen.MessageProfilesRead)) {
		return nil
	}
	result := &gen.RouteMessageProfile{RouteChannels: profileChannelsOf(p.Channels)}
	if p.ProfileID == "" {
		result.ProfileId.SetNull()
	} else {
		result.ProfileId.Set(p.ProfileID)
	}
	if len(p.Route.Blocks)+len(p.Route.Changes)+len(p.Route.Order)+len(p.Route.Thread) > 0 {
		result.RouteOverride = new(profileOverrideOf(p.Route))
	}
	return result
}

// routeView is the API form of one Route with its Destinations.
func (s *Server) routeView(ctx context.Context, rt routing.Route) (gen.Route, error) {
	out := []gen.Route{routeOf(rt)}
	out[0].MessageProfile = s.visibleRouteProfile(ctx, rt.MessageProfile)
	if err := s.fillDestinations(ctx, []routing.Route{rt}, out); err != nil {
		return gen.Route{}, err
	}
	return out[0], nil
}

// routeListView is the API form of the Route list with their Destinations.
func (s *Server) routeListView(ctx context.Context, list routing.List) (gen.RouteList, error) {
	out := routeListOf(list)
	for i, rt := range list.Routes {
		out.Items[i].MessageProfile = s.visibleRouteProfile(ctx, rt.MessageProfile)
	}
	if err := s.fillDestinations(ctx, list.Routes, out.Items); err != nil {
		return gen.RouteList{}, err
	}
	return out, nil
}
