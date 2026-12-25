// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	spec "github.com/muster-io/muster/api"
	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/routing"
)

const (
	routeID        = "RTAAAAAAAAAAAA"
	defaultRouteID = "RTDDDDDDDDDDDD"
)

// fakeRoutes stands for internal/routing: the Route payments before the Default route, at list version 4.
type fakeRoutes struct {
	list     routing.List
	inputs   []routing.Input
	versions []*int64
	reorders [][]string
	by       []routing.Requester
	err      error

	previews     []routing.PreviewRequest
	users        []*int64
	accepted     [][]string
	dismissed    []int64
	suggestionOK bool
	// owned are the filters of listRoutes by Team.
	owned []routing.OwnerFilter
	// labels are the label suggestions of the Route payments, and labelReads the Routes they were read for.
	labels     []routing.LabelSuggestion
	labelReads []string
}

func newFakeRoutes() *fakeRoutes {
	p := routing.Profiles()[0]
	return &fakeRoutes{list: routing.List{Version: 4, Routes: []routing.Route{
		{ID: 2, PublicID: routeID, Name: "payments", Description: "Payments", Position: 0,
			MinimumSeverity: routing.MinimumCritical, Urgent: true,
			Matchers: []routing.Matcher{{Label: "team", Op: "=", Value: "payments"}}, GroupKey: []string{"alertname"},
			Policy: p.Policy, CreatedAt: t0, Version: 3, MessageLabels: []string{"team", "namespace"},
			MessageLayout: routing.DefaultMessageLayout()},
		{ID: 1, PublicID: defaultRouteID, Name: "Default", Position: 1, IsDefault: true,
			MinimumSeverity: routing.MinimumNone, GroupKey: p.GroupKey, Policy: p.Policy, CreatedAt: t0, Version: 1,
			OwnMessageLayout: true, MessageLayout: routing.MessageLayout{
				Order:       []string{"alerts", "fields", "text", "labels"},
				Fields:      []routing.LayoutField{{Field: "firing_total"}, {Field: "label", Label: "cluster"}},
				ShowSummary: true, ShowAlerts: true, AlertsListed: 3}},
	}}}
}

func (f *fakeRoutes) List(context.Context) (routing.List, error) { return f.list, f.err }

func (f *fakeRoutes) Get(_ context.Context, id string) (routing.Route, error) {
	for _, r := range f.list.Routes {
		if r.PublicID == id {
			return r, f.err
		}
	}
	return routing.Route{}, routing.ErrNotFound
}

func (f *fakeRoutes) Create(_ context.Context, r routing.Requester, in routing.Input) (routing.Route, error) {
	f.by, f.inputs = append(f.by, r), append(f.inputs, in)
	switch {
	case in.Name == "taken":
		return routing.Route{}, routing.ErrNameTaken
	case len(in.Matchers) > 0 && in.Matchers[0].Value == "api-(":
		return routing.Route{}, &routing.FieldError{Pointer: "/matchers/0/value", Code: routing.CodeInvalidRegex,
			Detail: "error parsing regexp: missing closing ): `api-(`"}
	case in.Policy.Templates.RootMessage != nil && *in.Policy.Templates.RootMessage == `{{ env "HOME" }}`:
		return routing.Route{}, &routing.FieldError{Pointer: "/policy/templates/root_message",
			Code: "unknown_function", Detail: `function "env" is not defined`, Line: 1, Column: 4}
	}
	out := f.list.Routes[0]
	out.Name, out.Matchers, out.Version = in.Name, nil, 1
	return out, f.err
}

func (f *fakeRoutes) Update(_ context.Context, r routing.Requester, id string, version *int64, in routing.Input) (
	routing.Route, error) {
	f.by, f.inputs, f.versions = append(f.by, r), append(f.inputs, in), append(f.versions, version)
	rt, err := f.Get(context.Background(), id)
	if err != nil {
		return routing.Route{}, err
	}
	if version != nil && *version != rt.Version {
		return routing.Route{}, routing.ErrVersionMismatch
	}
	rt.Name, rt.Version = in.Name, rt.Version+1
	return rt, f.err
}

func (f *fakeRoutes) Delete(_ context.Context, r routing.Requester, id string, version *int64) error {
	f.by, f.versions = append(f.by, r), append(f.versions, version)
	if id == defaultRouteID {
		return routing.ErrDefaultImmutable
	}
	if _, err := f.Get(context.Background(), id); err != nil {
		return err
	}
	return f.err
}

func (f *fakeRoutes) Reorder(_ context.Context, r routing.Requester, version *int64, ids []string) (routing.List,
	error) {
	f.by, f.versions, f.reorders = append(f.by, r), append(f.versions, version), append(f.reorders, ids)
	switch {
	case version != nil && *version != f.list.Version:
		return routing.List{}, routing.ErrVersionMismatch
	case slices.Contains(ids, defaultRouteID):
		return routing.List{}, routing.ErrDefaultImmutable
	case len(ids) != 1:
		return routing.List{}, &routing.FieldError{Pointer: "/route_ids", Code: routing.CodeRouteSetMismatch,
			Detail: "The Routes differ from the current set."}
	}
	out := f.list
	out.Version++
	return out, f.err
}

func (f *fakeRoutes) Preview(_ context.Context, req routing.PreviewRequest) (routing.Preview, error) {
	f.previews = append(f.previews, req)
	switch {
	case req.RouteID == "" && req.Matchers == nil:
		return routing.Preview{}, &routing.FieldError{Code: routing.CodeOneOfRequired, Detail: "Give one."}
	case req.RouteID == "RTZZZZZZZZZZZZ":
		return routing.Preview{}, routing.ErrNotFound
	}
	side := routing.PreviewSide{AlertGroupCount: 2, Examples: []routing.PreviewExample{
		{GroupKeyValues: map[string]string{"cluster": ""}, AlertCount: 2},
		{GroupKeyValues: map[string]string{"cluster": "a"}, AlertCount: 2}}}
	out := routing.Preview{PeriodSeconds: 86400, Proposed: side, Truncated: true}
	if req.RouteID != "" {
		out.Current = &routing.PreviewSide{AlertGroupCount: 1, Examples: []routing.PreviewExample{
			{GroupKeyValues: map[string]string{}, AlertCount: 4}}}
	}
	if req.DestinationEntries != nil || req.DeliverToTeams != nil {
		team := routing.PreviewTeam{PublicID: "TMAAAAAAAAAAA1", Name: "Payments", Slug: "payments"}
		dest := routing.PreviewDestination{PublicID: "DSAAAAAAAAAAA1", Name: "infra-notice", Type: "mattermost",
			Health: "healthy"}
		out.Delivery = &routing.DeliveryPreview{SharedKeyWarning: true,
			AlertGroups: []routing.DeliveryGroup{{GroupKeyValues: map[string]string{"team": "payments"}, AlertCount: 1,
				SeverityLevel: "warning", Teams: []routing.PreviewTeam{team},
				Destinations: []routing.ReachedDestination{{Destination: dest, Entries: []routing.ReachedEntry{
					{Kind: routing.EntryRoute, Condition: routing.ConditionAny},
					{Kind: routing.EntryTeam, Team: &team, Condition: routing.ConditionBelowCritical}}}}}},
			DestinationCounts: []routing.DestinationCount{{Destination: dest, AlertGroupCount: 3}}}
	}
	return out, f.err
}

func (f *fakeRoutes) Suggestions(_ context.Context, user *int64) ([]routing.Suggestion, error) {
	f.users = append(f.users, user)
	if !f.suggestionOK {
		return nil, f.err
	}
	return []routing.Suggestion{{ID: routing.SuggestionHeartbeatLost, Route: routing.Input{
		Name: routing.HeartbeatLostRouteName, MinimumSeverity: new(routing.MinimumCritical), Urgent: true,
		GroupKey: []string{"alertname", "integration"},
		Matchers: []routing.Matcher{{Label: "alertname", Op: "=", Value: "MusterHeartbeatLost"}},
		Policy:   routing.Profiles()[0].Policy}}}, f.err
}

func (f *fakeRoutes) AcceptSuggestion(_ context.Context, r routing.Requester, id string, destinations []string) (
	routing.Route, error) {
	f.by, f.accepted = append(f.by, r), append(f.accepted, append([]string{id}, destinations...))
	if !f.suggestionOK || id != routing.SuggestionHeartbeatLost {
		return routing.Route{}, routing.ErrSuggestionObsolete
	}
	out := f.list.Routes[0]
	out.Name, out.Version = routing.HeartbeatLostRouteName, 1
	return out, f.err
}

func (f *fakeRoutes) LabelSuggestions(_ context.Context, id string) ([]routing.LabelSuggestion, error) {
	f.labelReads = append(f.labelReads, id)
	if _, err := f.Get(context.Background(), id); err != nil {
		return nil, err
	}
	return f.labels, f.err
}

func (f *fakeRoutes) DismissSuggestion(_ context.Context, user int64, id string) error {
	f.dismissed = append(f.dismissed, user)
	switch {
	case id != routing.SuggestionHeartbeatLost:
		return routing.ErrSuggestionObsolete
	case !f.suggestionOK:
		return routing.ErrSuggestionObsolete
	}
	return f.err
}

// The tokens of the Route tests: one with routes:read and routes:write, as an Admin holds them, and one with
// routes:read alone, as every Role holds it.
const (
	routesWriter  = "mstr_pat_routes_write"
	routesReader  = "mstr_pat_routes_read"
	routesService = "mstr_sat_routes"
)

func newRoutesAPI(t *testing.T) (*testAPI, *fakeRoutes) {
	t.Helper()
	x, ft, _, _ := newTokensAPI(t)
	owner := ft.idents[fullToken].Session
	ft.idents[routesWriter] = &auth.Identity{Session: owner, Permissions: []auth.Permission{"routes:read",
		"routes:write"}, Transport: audit.TransportAPI, Token: &auth.Token{ID: 31, Name: "routes"}}
	ft.idents[routesReader] = &auth.Identity{Session: owner, Permissions: []auth.Permission{"routes:read"},
		Transport: audit.TransportAPI, Token: &auth.Token{ID: 32, Name: "routes-read"}}
	ft.idents[routesService] = &auth.Identity{Permissions: []auth.Permission{"routes:read", "routes:write"},
		Transport: audit.TransportAPI, Token: &auth.Token{ID: 33, Name: "ci",
			ServiceAccount: &auth.Principal{ID: 3, PublicID: saPublicID, Name: "terraform", Role: "admin"}}}
	fr := newFakeRoutes()
	x.srv.routes = fr
	return x, fr
}

// as sends a request with the bearer token.
func (x *testAPI) as(t *testing.T, token, method, path, body string, headers ...string) answer {
	t.Helper()
	return x.call(t, method, path, body, append(bearer(token), headers...)...)
}

const routeBody = `{"name":"payments","matchers":[{"label":"team","op":"=","value":"payments"},
	{"label":"pod","op":"=~","value":"api-.*"}],"urgent":true,"group_key":["alertname"],"destination_ids":[],
	"policy":{"reopen_window_seconds":900,"grace_period_seconds":900,"urgent_rise_removes_ack":true,
	"snooze_durations_seconds":[3600,14400],"thread_batching_window_seconds":60,"storm_threshold":20,"language":"ru",
	"templates":{"root_message":null},"ack_timeout":{"enabled":true,"first_interval_seconds":900},
	"reminders":{"enabled":false,"first_interval_seconds":14400,"cap_seconds":86400},"auto_unacknowledge":true}}`

// TestRoutesAPI is C-08.FR-1, FR-9 and FR-10 at the API with routes:read and routes:write: the Route with its fields
// and the defaults of later capabilities, ETag and Location on creation, If-Match on update (428 without, 412 when
// stale), the Default route refused as default-route-immutable, and the refusals of the domain as problems.
func TestRoutesAPI(t *testing.T) {
	x, fr := newRoutesAPI(t)
	a := x.as(t, routesReader, http.MethodGet, "/api/v1/routes", "")
	var list gen.RouteList
	decodeInto(t, a, &list)
	if a.status != http.StatusOK || a.header.Get("ETag") != `"4"` || len(list.Items) != 2 {
		t.Fatalf("list = %d %v %s", a.status, a.header, a.body)
	}
	p, d := list.Items[0], list.Items[1]
	if p.Id != routeID || p.Position != 0 || p.IsDefault || !p.Urgent || p.MinimumSeverity != gen.MinimumSeverityCritical ||
		d.Urgent || d.MinimumSeverity != gen.MinimumSeverityNone || *p.Etag != `"3"` || *p.Description != "Payments" ||
		len(p.Matchers) != 1 || p.Matchers[0].Op != gen.MatcherOp("=") || len(p.Destinations) != 0 ||
		len(p.DestinationIds) != 0 || p.StormActive || p.Storm != nil || p.TemplateError != nil ||
		p.OpenAlertGroupCount != 0 || p.Policy.Language != gen.LanguageEn || !p.Policy.Templates.RootMessage.IsNull() ||
		!slices.Equal(p.Policy.SnoozeDurationsSeconds, []int{3600, 14400, 86400}) || !d.IsDefault || d.Position != 1 ||
		len(d.Matchers) != 0 {
		t.Errorf("list %s", a.body)
	}
	if strings.Contains(string(a.body), `"template_error"`) {
		t.Errorf("template_error is present: %s", a.body)
	}

	a = x.as(t, routesWriter, http.MethodPost, "/api/v1/routes", routeBody)
	if a.status != http.StatusCreated || a.header.Get("ETag") != `"1"` || a.header.Get("Location") != "/api/v1/routes/"+routeID ||
		a.json(t)["name"] != "payments" {
		t.Errorf("create = %d %v %s", a.status, a.header, a.body)
	}
	in := fr.inputs[0]
	if in.Name != "payments" || len(in.Matchers) != 2 || in.Matchers[1] != (routing.Matcher{Label: "pod", Op: "=~",
		Value: "api-.*"}) || !in.Urgent || in.MinimumSeverity != nil || !slices.Equal(in.GroupKey, []string{"alertname"}) ||
		len(in.DestinationIDs) != 0 ||
		in.Description != nil || in.Policy.Language != "ru" || in.Policy.Templates != (routing.Templates{}) ||
		!slices.Equal(in.Policy.SnoozeDurationsSeconds, []int64{3600, 14400}) || in.Policy.Reminders.Enabled ||
		in.Policy.Reminders.CapSeconds != 86400 || !in.Policy.AutoUnacknowledge || !in.Policy.AckTimeout.Enabled ||
		in.Policy.StormThreshold != 20 || fr.by[0].Actor.Kind != audit.ActorUser || fr.by[0].Transport != audit.TransportAPI ||
		fr.by[0].Actor.TokenName != "routes" {
		t.Errorf("input %+v by %+v", in, fr.by[0])
	}
	withTemplate := strings.Replace(routeBody, `"root_message":null`, `"root_message":"{{ .Title }}","line":null`, 1)
	if a = x.as(t, routesWriter, http.MethodPost, "/api/v1/routes", withTemplate); a.status != http.StatusCreated ||
		fr.inputs[1].Policy.Templates.RootMessage == nil || *fr.inputs[1].Policy.Templates.RootMessage != "{{ .Title }}" ||
		fr.inputs[1].Policy.Templates.Line != nil {
		t.Errorf("template = %d %+v", a.status, fr.inputs[1].Policy.Templates)
	}
	a = x.as(t, routesWriter, http.MethodPost, "/api/v1/routes", strings.Replace(routeBody, `"name":"payments"`,
		`"name":"taken"`, 1))
	if a.status != http.StatusConflict || a.code(t) != "name_taken" {
		t.Errorf("taken = %d %s", a.status, a.body)
	}
	a = x.as(t, routesWriter, http.MethodPost, "/api/v1/routes", strings.Replace(routeBody, `"value":"payments"`,
		`"value":"api-("`, 1))
	errs, _ := a.json(t)["errors"].([]any)
	first, _ := errs[0].(map[string]any)
	if a.status != http.StatusUnprocessableEntity || first["pointer"] != "/matchers/0/value" ||
		first["code"] != "invalid_regex" {
		t.Errorf("invalid regex = %d %s", a.status, a.body)
	}
	if a = x.as(t, routesWriter, http.MethodPost, "/api/v1/routes", strings.Replace(routeBody, `"op":"=~"`,
		`"op":"=="`, 1)); a.status != http.StatusBadRequest {
		t.Errorf("an operator outside the enum = %d", a.status)
	}
	if a = x.as(t, routesReader, http.MethodPost, "/api/v1/routes", routeBody); a.status != http.StatusForbidden {
		t.Errorf("create by a viewer = %d", a.status)
	}

	path := "/api/v1/routes/" + routeID
	if a = x.as(t, routesReader, http.MethodGet, path, ""); a.status != http.StatusOK ||
		a.header.Get("ETag") != `"3"` {
		t.Errorf("get = %d %s", a.status, a.body)
	}
	if a = x.as(t, routesReader, http.MethodGet, "/api/v1/routes/RTZZZZZZZZZZZZ", ""); a.status !=
		http.StatusNotFound {
		t.Errorf("get unknown = %d", a.status)
	}
	if a = x.as(t, routesWriter, http.MethodPut, path, routeBody); a.status != http.StatusPreconditionRequired {
		t.Errorf("update without If-Match = %d", a.status)
	}
	if a = x.as(t, routesWriter, http.MethodPut, path, routeBody, "If-Match", `"2"`); a.status !=
		http.StatusPreconditionFailed {
		t.Errorf("update with a stale If-Match = %d", a.status)
	}
	if a = x.as(t, routesWriter, http.MethodPut, path, routeBody, "If-Match", `"3"`); a.status != http.StatusOK ||
		a.header.Get("ETag") != `"4"` {
		t.Errorf("update = %d %s", a.status, a.body)
	}
	if a = x.as(t, routesWriter, http.MethodPut, path, routeBody, "If-Match", "*"); a.status != http.StatusOK ||
		fr.versions[len(fr.versions)-1] != nil {
		t.Errorf("update with If-Match * = %d %s", a.status, a.body)
	}
	if a = x.as(t, routesReader, http.MethodPut, path, routeBody, "If-Match", `"3"`); a.status != http.StatusForbidden {
		t.Errorf("update by a viewer = %d", a.status)
	}
	a = x.as(t, routesWriter, http.MethodDelete, "/api/v1/routes/"+defaultRouteID, "")
	if a.status != http.StatusConflict || a.json(t)["type"] != problemBase+"default-route-immutable" {
		t.Errorf("delete the default route = %d %s", a.status, a.body)
	}
	if a = x.as(t, routesWriter, http.MethodDelete, path, "", "If-Match", `"3"`); a.status != http.StatusNoContent ||
		*fr.versions[len(fr.versions)-1] != 3 {
		t.Errorf("delete = %d %s", a.status, a.body)
	}
	if a = x.as(t, routesWriter, http.MethodDelete, path, ""); a.status != http.StatusNoContent ||
		fr.versions[len(fr.versions)-1] != nil {
		t.Errorf("delete without If-Match = %d %s", a.status, a.body)
	}
	if a = x.as(t, routesWriter, http.MethodDelete, "/api/v1/routes/RTZZZZZZZZZZZZ", ""); a.status != http.StatusNotFound {
		t.Errorf("delete unknown = %d", a.status)
	}
	if a = x.call(t, http.MethodGet, "/api/v1/routes", "", bearer(readOnlyToken)...); a.status != http.StatusForbidden {
		t.Errorf("list without routes:read = %d", a.status)
	}
}

// TestRouteTemplatesAPI is C-12.AC-2, C-12.FR-2 and C-08.FR-1 at the API: a template the dry run refuses answers 422
// at /policy/templates/root_message with its code, line and column; a template key left out of policy.templates
// keeps the stored template and null resets it; a Route shows its template error state.
func TestRouteTemplatesAPI(t *testing.T) {
	x, fr := newRoutesAPI(t)
	body := strings.Replace(routeBody, `"root_message":null`, `"root_message":"{{ env \"HOME\" }}"`, 1)
	a := x.as(t, routesWriter, http.MethodPost, "/api/v1/routes", body)
	errs, _ := a.json(t)["errors"].([]any)
	first, _ := errs[0].(map[string]any)
	if a.status != http.StatusUnprocessableEntity || first["pointer"] != "/policy/templates/root_message" ||
		first["code"] != "unknown_function" || first["line"] != float64(1) || first["column"] != float64(4) {
		t.Errorf("refused = %d %s", a.status, a.body)
	}
	a = x.as(t, routesWriter, http.MethodPut, "/api/v1/routes/"+routeID, strings.Replace(routeBody,
		`"templates":{"root_message":null}`, `"templates":{"line":"{{ .Labels.pod }}"}`, 1), "If-Match", `"3"`)
	in := fr.inputs[len(fr.inputs)-1]
	if a.status != http.StatusOK || in.Keep != (routing.KeepTemplates{RootMessage: true, AckTimeoutNotice: true}) ||
		*in.Policy.Templates.Line != "{{ .Labels.pod }}" {
		t.Errorf("update = %d, keep %+v", a.status, in.Keep)
	}
	x.as(t, routesWriter, http.MethodPut, "/api/v1/routes/"+routeID, routeBody, "If-Match", `"3"`)
	if in := fr.inputs[len(fr.inputs)-1]; in.Keep != (routing.KeepTemplates{Line: true, AckTimeoutNotice: true}) ||
		in.Policy.Templates.RootMessage != nil {
		t.Errorf("null resets: keep %+v", in.Keep)
	}
	fr.list.Routes[0].TemplateError = &routing.TemplateError{Since: t0,
		Error: "root_message template failed: line 1: x"}
	a = x.as(t, routesReader, http.MethodGet, "/api/v1/routes/"+routeID, "")
	te, _ := a.json(t)["template_error"].(map[string]any)
	if te["error"] != "root_message template failed: line 1: x" || te["fallback"] != "fallback_template" ||
		te["since"] != t0.Format(time.RFC3339) {
		t.Errorf("template error %s", a.body)
	}
}

// TestReorderRoutesAPI is C-08.FR-10, C-08.AC-6, AC-7 and AC-11 at the API: the list ETag in If-Match (428 without,
// 412 when stale), 409 default-route-immutable for a list with the Default route, 422 route_set_mismatch, and the
// new order with the next list ETag.
func TestReorderRoutesAPI(t *testing.T) {
	x, fr := newRoutesAPI(t)
	body := `{"route_ids":["` + routeID + `"]}`
	if a := x.as(t, routesWriter, http.MethodPut, "/api/v1/route-order", body); a.status !=
		http.StatusPreconditionRequired {
		t.Errorf("without If-Match = %d", a.status)
	}
	if a := x.as(t, routesWriter, http.MethodPut, "/api/v1/route-order", body, "If-Match", `"3"`); a.status !=
		http.StatusPreconditionFailed {
		t.Errorf("stale = %d", a.status)
	}
	a := x.as(t, routesWriter, http.MethodPut, "/api/v1/route-order", `{"route_ids":["`+routeID+`","`+
		defaultRouteID+`"]}`, "If-Match", `"4"`)
	if a.status != http.StatusConflict || a.json(t)["type"] != problemBase+"default-route-immutable" {
		t.Errorf("default = %d %s", a.status, a.body)
	}
	a = x.as(t, routesWriter, http.MethodPut, "/api/v1/route-order", `{"route_ids":[]}`, "If-Match", `"4"`)
	errs, _ := a.json(t)["errors"].([]any)
	first, _ := errs[0].(map[string]any)
	if a.status != http.StatusUnprocessableEntity || first["code"] != "route_set_mismatch" ||
		first["pointer"] != "/route_ids" {
		t.Errorf("mismatch = %d %s", a.status, a.body)
	}
	a = x.as(t, routesWriter, http.MethodPut, "/api/v1/route-order", body, "If-Match", `"4"`)
	var list gen.RouteList
	decodeInto(t, a, &list)
	if a.status != http.StatusOK || a.header.Get("ETag") != `"5"` || len(list.Items) != 2 ||
		!slices.Equal(fr.reorders[len(fr.reorders)-1], []string{routeID}) {
		t.Errorf("reorder = %d %v %s", a.status, a.header, a.body)
	}
	if a = x.as(t, routesWriter, http.MethodPut, "/api/v1/route-order", body, "If-Match", "*"); a.status != http.StatusOK ||
		fr.versions[len(fr.versions)-1] != nil {
		t.Errorf("reorder with If-Match * = %d %s", a.status, a.body)
	}
	if a = x.as(t, routesReader, http.MethodPut, "/api/v1/route-order", body, "If-Match", `"4"`); a.status !=
		http.StatusForbidden {
		t.Errorf("reorder by a viewer = %d", a.status)
	}
}

// TestRouteMinimumSeverityAPI is C-26.FR-8 and FR-10 at the API: minimum_severity reaches the Route's input, an
// omitted one stays unset so that an update keeps it, urgent is no longer required and reaches the input as given, for
// routing to read true without a Minimum severity as critical, and a value outside none, warning and critical is
// refused by the specification.
func TestRouteMinimumSeverityAPI(t *testing.T) {
	x, fr := newRoutesAPI(t)
	withoutUrgent := strings.Replace(routeBody, `"urgent":true,`, ``, 1)
	critical := strings.Replace(withoutUrgent, `"group_key"`, `"minimum_severity":"critical","group_key"`, 1)
	if a := x.as(t, routesWriter, http.MethodPost, "/api/v1/routes", critical); a.status != http.StatusCreated ||
		len(fr.inputs) != 1 || fr.inputs[0].MinimumSeverity == nil ||
		*fr.inputs[0].MinimumSeverity != routing.MinimumCritical || fr.inputs[0].Urgent {
		t.Errorf("create with critical = %d %s %+v", a.status, a.body, fr.inputs)
	}
	if a := x.as(t, routesWriter, http.MethodPost, "/api/v1/routes", withoutUrgent); a.status != http.StatusCreated ||
		len(fr.inputs) != 2 || fr.inputs[1].MinimumSeverity != nil {
		t.Errorf("create without urgent = %d %s", a.status, a.body)
	}
	notUrgent := strings.Replace(routeBody, `"urgent":true`, `"urgent":false`, 1)
	if a := x.as(t, routesWriter, http.MethodPut, "/api/v1/routes/"+routeID, notUrgent, "If-Match", "*"); a.status !=
		http.StatusOK || len(fr.inputs) != 3 || fr.inputs[2].MinimumSeverity != nil || fr.inputs[2].Urgent {
		t.Errorf("update with urgent false = %d %s", a.status, a.body)
	}
	info := strings.Replace(withoutUrgent, `"group_key"`, `"minimum_severity":"info","group_key"`, 1)
	if a := x.as(t, routesWriter, http.MethodPost, "/api/v1/routes", info); a.status != http.StatusBadRequest ||
		len(fr.inputs) != 3 {
		t.Errorf("create with info = %d %s", a.status, a.body)
	}
}

// TestListRouteProfilesAPI is C-08.FR-7 and C-08.AC-11: Paging and Informational with the values of defaults.md,
// for routes:read.
func TestListRouteProfilesAPI(t *testing.T) {
	x, _ := newRoutesAPI(t)
	a := x.as(t, routesReader, http.MethodGet, "/api/v1/route-profiles", "")
	var list gen.RouteProfileList
	decodeInto(t, a, &list)
	if a.status != http.StatusOK || len(list.Items) != 2 {
		t.Fatalf("profiles = %d %s", a.status, a.body)
	}
	pg, info := list.Items[0], list.Items[1]
	if pg.Id != gen.Paging || pg.Name != "Paging" || !slices.Equal(pg.Policy.SnoozeDurationsSeconds, []int{3600, 14400, 86400}) ||
		!pg.Policy.AckTimeout.Enabled || pg.Policy.AckTimeout.FirstIntervalSeconds != 900 || !pg.Policy.Reminders.Enabled ||
		pg.Policy.Reminders.FirstIntervalSeconds != 14400 || pg.Policy.Reminders.CapSeconds != 86400 ||
		!slices.Equal(pg.GroupKey, []string{"alertname", "severity", "cluster"}) || pg.Urgent ||
		pg.MinimumSeverity != gen.MinimumSeverityNone {
		t.Errorf("paging %+v", pg)
	}
	if info.Id != gen.Informational || info.Name != "Informational" || info.Urgent ||
		info.MinimumSeverity != gen.MinimumSeverityNone ||
		!slices.Equal(info.Policy.SnoozeDurationsSeconds, []int{86400, 259200, 604800}) || info.Policy.AckTimeout.Enabled ||
		info.Policy.Reminders.Enabled {
		t.Errorf("informational %+v", info)
	}
	if !strings.Contains(string(a.body), `"templates":{"ack_timeout_notice":null,"line":null,"root_message":null}`) {
		t.Errorf("templates are not null: %s", a.body)
	}
}

// TestRouteLoudAndQuietAPI is C-36.FR-1, FR-8, FR-10, AC-1 and AC-8 at the API: a read always carries
// policy.loud_events and policy.new_alerts_remove_ack, the profiles too; a create or an update that leaves them out
// hands routing nil and KeepNewAlertsRemoveAck, which keep the stored values or take those of Paging, and one that
// gives them hands them over as given, an empty list included; a Loud event listed twice, which routing refuses, is
// 422 duplicate at its pointer; If-Match is required and checked.
func TestRouteLoudAndQuietAPI(t *testing.T) {
	x, fr := newRoutesAPI(t)
	seven := []any{"new_alert_group", "new_alerts", "reopen", "ack_timeout", "snooze_ended", "rise_to_urgent",
		"storm_started"}
	a := x.as(t, routesReader, http.MethodGet, "/api/v1/routes/"+routeID, "")
	if p, _ := a.json(t)["policy"].(map[string]any); a.status != http.StatusOK ||
		!slices.Equal(p["loud_events"].([]any), seven) || p["new_alerts_remove_ack"] != false {
		t.Errorf("get = %d %s", a.status, a.body)
	}
	a = x.as(t, routesReader, http.MethodGet, "/api/v1/route-profiles", "")
	var profiles gen.RouteProfileList
	decodeInto(t, a, &profiles)
	if pg, info := profiles.Items[0].Policy, profiles.Items[1].Policy; len(*pg.LoudEvents) != 7 ||
		(*pg.LoudEvents)[6] != gen.MentionEventStormStarted || *pg.NewAlertsRemoveAck ||
		!slices.Equal(*info.LoudEvents, []gen.MentionEvent{gen.MentionEventNewAlertGroup}) || *info.NewAlertsRemoveAck {
		t.Errorf("profiles %s", a.body)
	}

	if a = x.as(t, routesWriter, http.MethodPost, "/api/v1/routes", routeBody); a.status != http.StatusCreated {
		t.Fatalf("create without them = %d %s", a.status, a.body)
	}
	if in := fr.inputs[len(fr.inputs)-1]; in.Policy.LoudEvents != nil || !in.KeepNewAlertsRemoveAck {
		t.Errorf("create without them: %v keep %v", in.Policy.LoudEvents, in.KeepNewAlertsRemoveAck)
	}
	given := strings.Replace(routeBody, `"auto_unacknowledge":true`,
		`"auto_unacknowledge":true,"loud_events":["new_alert_group","reopen"],"new_alerts_remove_ack":true`, 1)
	if a = x.as(t, routesWriter, http.MethodPost, "/api/v1/routes", given); a.status != http.StatusCreated {
		t.Fatalf("create with them = %d %s", a.status, a.body)
	}
	if in := fr.inputs[len(fr.inputs)-1]; !slices.Equal(in.Policy.LoudEvents, []string{"new_alert_group", "reopen"}) ||
		!in.Policy.NewAlertsRemoveAck || in.KeepNewAlertsRemoveAck {
		t.Errorf("create with them: %v %v keep %v", in.Policy.LoudEvents, in.Policy.NewAlertsRemoveAck,
			in.KeepNewAlertsRemoveAck)
	}
	none := strings.Replace(routeBody, `"auto_unacknowledge":true`,
		`"auto_unacknowledge":true,"loud_events":[],"new_alerts_remove_ack":false`, 1)
	path := "/api/v1/routes/" + routeID
	if a = x.as(t, routesWriter, http.MethodPut, path, none, "If-Match", `"3"`); a.status != http.StatusOK {
		t.Fatalf("update with none Loud = %d %s", a.status, a.body)
	}
	if in := fr.inputs[len(fr.inputs)-1]; in.Policy.LoudEvents == nil || len(in.Policy.LoudEvents) != 0 ||
		in.Policy.NewAlertsRemoveAck || in.KeepNewAlertsRemoveAck || *fr.versions[len(fr.versions)-1] != 3 {
		t.Errorf("update with none Loud: %#v keep %v", in.Policy.LoudEvents, in.KeepNewAlertsRemoveAck)
	}
	if a = x.as(t, routesWriter, http.MethodPut, path, routeBody, "If-Match", `"3"`); a.status != http.StatusOK {
		t.Fatalf("update without them = %d %s", a.status, a.body)
	}
	if in := fr.inputs[len(fr.inputs)-1]; in.Policy.LoudEvents != nil || !in.KeepNewAlertsRemoveAck {
		t.Errorf("update without them: %v keep %v", in.Policy.LoudEvents, in.KeepNewAlertsRemoveAck)
	}
	if a = x.as(t, routesWriter, http.MethodPut, path, given); a.status != http.StatusPreconditionRequired {
		t.Errorf("without If-Match = %d", a.status)
	}
	if a = x.as(t, routesWriter, http.MethodPut, path, given, "If-Match", `"2"`); a.status !=
		http.StatusPreconditionFailed {
		t.Errorf("a stale If-Match = %d", a.status)
	}
	fr.err = &routing.FieldError{Pointer: "/policy/loud_events/1", Code: routing.CodeDuplicate,
		Detail: "The Loud event is already listed."}
	twice := strings.Replace(routeBody, `"auto_unacknowledge":true`,
		`"auto_unacknowledge":true,"loud_events":["reopen","reopen"]`, 1)
	a = x.as(t, routesWriter, http.MethodPut, path, twice, "If-Match", `"3"`)
	errs, _ := a.json(t)["errors"].([]any)
	first, _ := errs[0].(map[string]any)
	if a.status != http.StatusUnprocessableEntity || first["pointer"] != "/policy/loud_events/1" ||
		first["code"] != "duplicate" {
		t.Errorf("twice = %d %s", a.status, a.body)
	}
	if in := fr.inputs[len(fr.inputs)-1]; !slices.Equal(in.Policy.LoudEvents, []string{"reopen", "reopen"}) {
		t.Errorf("twice: routing got %v", in.Policy.LoudEvents)
	}
}

// TestLoudEventsSchema is C-36.FR-1: the Loud events of a Route are the one MentionEvent schema of the Mention entries,
// whose values are mentions.Events in their order, so that the list of a Route cannot drift from the domain's.
func TestLoudEventsSchema(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromData(spec.Spec())
	if err != nil {
		t.Fatal(err)
	}
	want := make([]any, len(mentions.Events))
	for i, e := range mentions.Events {
		want[i] = e
	}
	if events := doc.Components.Schemas["MentionEvent"].Value.Enum; !slices.Equal(events, want) {
		t.Errorf("MentionEvent %v, mentions.Events %v", events, mentions.Events)
	}
	policy := doc.Components.Schemas["RoutePolicy"].Value
	loud := policy.Properties["loud_events"]
	if loud == nil || loud.Value.Items.Ref != "#/components/schemas/MentionEvent" || loud.Value.UniqueItems ||
		slices.Contains(policy.Required, "loud_events") || slices.Contains(policy.Required, "new_alerts_remove_ack") ||
		!policy.Properties["new_alerts_remove_ack"].Value.Type.Is("boolean") {
		t.Errorf("RoutePolicy %+v", policy.Properties)
	}
	if entry := doc.Components.Schemas["MentionEntry"].Value; entry.Properties["events"].Value.Items.Ref !=
		"#/components/schemas/MentionEvent" {
		t.Errorf("a Mention entry's events are not MentionEvent")
	}
}

// TestIntegrationAlertRoute is C-06.FR-19 and C-08.FR-13: the Alerts view shows the Route and the Severity level of
// each routed Alert, and the value as received when it has no mapping.
func TestIntegrationAlertRoute(t *testing.T) {
	level, raw := "warning", "P5"
	got := integrationAlertOf(ingest.ViewAlert{Route: &ingest.RouteRef{PublicID: routeID, Name: "payments"},
		SeverityLevel: &level, SeverityRaw: &raw})
	if got.Route == nil || got.Route.Id != routeID || got.Route.Name != "payments" || got.SeverityLevel == nil ||
		*got.SeverityLevel != gen.SeverityLevel("warning") || got.SeverityRaw.MustGet() != "P5" {
		t.Errorf("routed %+v", got)
	}
	level = "info"
	got = integrationAlertOf(ingest.ViewAlert{Route: &ingest.RouteRef{PublicID: routeID, Name: "payments"},
		SeverityLevel: &level})
	if !got.SeverityRaw.IsNull() || *got.SeverityLevel != gen.SeverityLevel("info") {
		t.Errorf("mapped %+v", got)
	}
	got = integrationAlertOf(ingest.ViewAlert{})
	if got.Route != nil || got.SeverityLevel != nil || got.SeverityRaw.IsSpecified() {
		t.Errorf("before routing %+v", got)
	}
}

// TestPreviewGroupKeyAPI is C-08.FR-5, C-08.AC-2 and C-08.AC-12 at the API with routes:write: the request as the
// domain reads it, the preview with current absent for an unsaved Route, the empty value of a missing label, and the
// refusals as problems.
func TestPreviewGroupKeyAPI(t *testing.T) {
	x, fr := newRoutesAPI(t)
	a := x.as(t, routesWriter, http.MethodPost, "/api/v1/group-key-previews",
		`{"matchers":[{"label":"alertname","op":"=","value":"Disk"}],"proposed_group_key":["alertname","cluster"]}`)
	if a.status != http.StatusOK || strings.Contains(string(a.body), `"current"`) ||
		!strings.Contains(string(a.body), `"examples":[{"alert_count":2,"group_key_values":{"cluster":""}}`) ||
		a.json(t)["truncated"] != true || a.json(t)["period_seconds"] != 86400.0 {
		t.Errorf("unsaved = %d %s", a.status, a.body)
	}
	req := fr.previews[0]
	if req.RouteID != "" || len(req.Matchers) != 1 || req.Matchers[0] != (routing.Matcher{Label: "alertname", Op: "=",
		Value: "Disk"}) || !slices.Equal(req.ProposedGroupKey, []string{"alertname", "cluster"}) || req.PeriodSeconds != nil {
		t.Errorf("request %+v", req)
	}
	a = x.as(t, routesWriter, http.MethodPost, "/api/v1/group-key-previews",
		`{"route_id":"`+routeID+`","proposed_group_key":[],"period_seconds":3600,"matchers":[]}`)
	var p gen.GroupKeyPreview
	decodeInto(t, a, &p)
	if a.status != http.StatusOK || p.Current == nil || p.Current.AlertGroupCount != 1 || p.Proposed.AlertGroupCount != 2 {
		t.Errorf("saved = %d %s", a.status, a.body)
	}
	req = fr.previews[1]
	if req.RouteID != routeID || req.Matchers == nil || len(req.Matchers) != 0 || *req.PeriodSeconds != 3600 {
		t.Errorf("request %+v", req)
	}
	a = x.as(t, routesWriter, http.MethodPost, "/api/v1/group-key-previews",
		`{"route_id":null,"proposed_group_key":["alertname"]}`)
	errs, _ := a.json(t)["errors"].([]any)
	first, _ := errs[0].(map[string]any)
	if a.status != http.StatusUnprocessableEntity || first["code"] != "one_of_required" || fr.previews[2].RouteID != "" {
		t.Errorf("neither = %d %s", a.status, a.body)
	}
	if a = x.as(t, routesWriter, http.MethodPost, "/api/v1/group-key-previews",
		`{"route_id":"RTZZZZZZZZZZZZ","proposed_group_key":[]}`); a.status != http.StatusNotFound {
		t.Errorf("unknown route = %d %s", a.status, a.body)
	}
	if a = x.as(t, routesWriter, http.MethodPost, "/api/v1/group-key-previews",
		`{"route_id":"`+routeID+`","proposed_group_key":[],"period_seconds":0}`); a.status != http.StatusBadRequest {
		t.Errorf("a period below the minimum = %d", a.status)
	}
	if a = x.as(t, routesReader, http.MethodPost, "/api/v1/group-key-previews",
		`{"route_id":"`+routeID+`","proposed_group_key":[]}`); a.status != http.StatusForbidden {
		t.Errorf("preview by a viewer = %d", a.status)
	}
}

// TestPreviewGroupKeyDeliveryAPI is C-26.FR-12 at the API: the unsaved settings reach the domain as given and the
// delivery preview is answered with its Teams, Destinations, entries and counts; without them there is no delivery.
func TestPreviewGroupKeyDeliveryAPI(t *testing.T) {
	x, fr := newRoutesAPI(t)
	a := x.as(t, routesWriter, http.MethodPost, "/api/v1/group-key-previews",
		`{"matchers":[],"proposed_group_key":["team"],"minimum_severity":"warning","deliver_to_teams":true,
		"destination_entries":[{"destination_id":"DSAAAAAAAAAAA1","severity_condition":"critical"},
		{"destination_id":"DSAAAAAAAAAAA2"}]}`)
	var p gen.GroupKeyPreview
	decodeInto(t, a, &p)
	req := fr.previews[0]
	if a.status != http.StatusOK || *req.MinimumSeverity != "warning" || !*req.DeliverToTeams ||
		len(*req.DestinationEntries) != 2 || (*req.DestinationEntries)[0].Condition != routing.ConditionCritical ||
		(*req.DestinationEntries)[1].Condition != "" {
		t.Fatalf("request %+v", req)
	}
	d := p.Delivery
	if d == nil || !d.SharedKeyWarning || len(d.AlertGroups) != 1 || d.AlertGroups[0].SeverityLevel != gen.SeverityLevelWarning ||
		d.AlertGroups[0].Teams[0].Slug != "payments" || d.DestinationCounts[0].AlertGroupCount != 3 {
		t.Fatalf("delivery %s", a.body)
	}
	entries := d.AlertGroups[0].Destinations[0].Entries
	if len(entries) != 2 || entries[0].Team.IsSpecified() && !entries[0].Team.IsNull() ||
		!entries[1].Team.IsSpecified() || entries[1].Team.MustGet().Name != "Payments" ||
		entries[1].SeverityCondition != gen.SeverityConditionBelowCritical ||
		d.AlertGroups[0].Destinations[0].Destination.Health.State != gen.Healthy {
		t.Errorf("entries %s", a.body)
	}
	a = x.as(t, routesWriter, http.MethodPost, "/api/v1/group-key-previews",
		`{"matchers":[],"proposed_group_key":["team"]}`)
	if a.status != http.StatusOK || strings.Contains(string(a.body), `"delivery"`) || fr.previews[1].MinimumSeverity != nil ||
		fr.previews[1].DestinationEntries != nil || fr.previews[1].DeliverToTeams != nil {
		t.Errorf("without settings = %d %s", a.status, a.body)
	}
}

// TestPreviewGroupKeyInvalidSeverityAPI: a Minimum severity outside none, warning and critical is refused by the
// request validation as a 400 invalid_format at /minimum_severity, before the domain sees it.
func TestPreviewGroupKeyInvalidSeverityAPI(t *testing.T) {
	x, fr := newRoutesAPI(t)
	a := x.as(t, routesWriter, http.MethodPost, "/api/v1/group-key-previews",
		`{"matchers":[],"proposed_group_key":["team"],"minimum_severity":"high"}`)
	errs, _ := a.json(t)["errors"].([]any)
	if a.status != http.StatusBadRequest || len(errs) == 0 || len(fr.previews) != 0 {
		t.Errorf("invalid minimum_severity = %d %s", a.status, a.body)
	}
	if first, _ := errs[0].(map[string]any); first["code"] != "invalid_format" || first["pointer"] != "/minimum_severity" {
		t.Errorf("code %v in %s", first["code"], a.body)
	}
}

// TestRouteSuggestionsAPI is C-08.FR-11, C-08.AC-8 and C-08.AC-11 at the API: the list for routes:read with the
// calling User's dismissals, acceptance for routes:write with the created Route, its ETag and Location, 409
// suggestion_obsolete, and dismissal for routes:read, refused to a Service account.
func TestRouteSuggestionsAPI(t *testing.T) {
	x, fr := newRoutesAPI(t)
	fr.suggestionOK = true
	a := x.as(t, routesReader, http.MethodGet, "/api/v1/route-suggestions", "")
	var list gen.RouteSuggestionList
	decodeInto(t, a, &list)
	if a.status != http.StatusOK || len(list.Items) != 1 || list.Items[0].Id != gen.RouteSuggestionIdHeartbeatLost ||
		list.Items[0].Route.Name != "Muster: Heartbeat lost" || !*list.Items[0].Route.Urgent ||
		*list.Items[0].Route.MinimumSeverity != gen.MinimumSeverityCritical ||
		list.Items[0].Route.DestinationIds == nil || *list.Items[0].Route.Description != "" ||
		list.Items[0].Route.Matchers[0].Value != "MusterHeartbeatLost" || fr.users[0] == nil {
		t.Errorf("list = %d %s", a.status, a.body)
	}
	if a = x.as(t, routesService, http.MethodGet, "/api/v1/route-suggestions", ""); a.status != http.StatusOK ||
		fr.users[1] != nil {
		t.Errorf("list by a service account = %d %s", a.status, a.body)
	}

	path := "/api/v1/route-suggestions/heartbeat_lost/"
	a = x.as(t, routesWriter, http.MethodPost, path+"accept", "")
	if a.status != http.StatusCreated || a.header.Get("ETag") != `"1"` ||
		a.header.Get("Location") != "/api/v1/routes/"+routeID || a.json(t)["name"] != "Muster: Heartbeat lost" ||
		!slices.Equal(fr.accepted[0], []string{"heartbeat_lost"}) || fr.by[0].Actor.TokenName != "routes" {
		t.Errorf("accept = %d %v %s", a.status, a.header, a.body)
	}
	if a = x.as(t, routesWriter, http.MethodPost, path+"accept", `{"destination_ids":["DSAAAAAAAAAAAA"]}`); a.status !=
		http.StatusCreated || !slices.Equal(fr.accepted[1], []string{"heartbeat_lost", "DSAAAAAAAAAAAA"}) {
		t.Errorf("accept with destinations = %d %v", a.status, fr.accepted)
	}
	a = x.as(t, routesWriter, http.MethodPost, "/api/v1/route-suggestions/internal_alerts/accept",
		`{"destination_ids":[]}`)
	if a.status != http.StatusConflict || a.code(t) != "suggestion_obsolete" {
		t.Errorf("obsolete = %d %s", a.status, a.body)
	}
	if a = x.as(t, routesReader, http.MethodPost, path+"accept", ""); a.status != http.StatusForbidden {
		t.Errorf("accept by a viewer = %d", a.status)
	}
	if a = x.as(t, routesWriter, http.MethodPost, "/api/v1/route-suggestions/other/accept", ""); a.status !=
		http.StatusBadRequest {
		t.Errorf("accept an id outside the enum = %d", a.status)
	}

	if a = x.as(t, routesReader, http.MethodPost, path+"dismiss", ""); a.status != http.StatusNoContent ||
		len(fr.dismissed) != 1 {
		t.Errorf("dismiss = %d %s", a.status, a.body)
	}
	a = x.as(t, routesService, http.MethodPost, path+"dismiss", "")
	if a.status != http.StatusForbidden || a.code(t) != "service_account_not_allowed" || len(fr.dismissed) != 1 {
		t.Errorf("dismiss by a service account = %d %s", a.status, a.body)
	}
	fr.suggestionOK = false
	if a = x.as(t, routesReader, http.MethodPost, path+"dismiss", ""); a.status != http.StatusConflict ||
		a.code(t) != "suggestion_obsolete" {
		t.Errorf("dismiss obsolete = %d %s", a.status, a.body)
	}
	if a = x.as(t, routesWriter, http.MethodPost, path+"accept", ""); a.status != http.StatusConflict {
		t.Errorf("accept obsolete = %d %s", a.status, a.body)
	}
	if a = x.call(t, http.MethodGet, "/api/v1/route-suggestions", "", bearer(readOnlyToken)...); a.status !=
		http.StatusForbidden {
		t.Errorf("list without routes:read = %d", a.status)
	}
	fr.err = errors.New("boom")
	for _, tt := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/route-suggestions"},
		{http.MethodPost, "/api/v1/group-key-previews"},
	} {
		if a = x.as(t, routesWriter, tt.method, tt.path, `{"matchers":[],"proposed_group_key":[]}`); a.status !=
			http.StatusInternalServerError {
			t.Errorf("%s %s with a failure = %d", tt.method, tt.path, a.status)
		}
	}
}

// TestSuggestionProblems maps the errors of the suggestions to their problems.
func TestSuggestionProblems(t *testing.T) {
	x, _ := newRoutesAPI(t)
	if p := x.srv.problemFor(t.Context(), "", routing.ErrSuggestionNotFound); p.Status != http.StatusNotFound {
		t.Errorf("not found = %+v", p)
	}
}

// TestRouteStormAPI is C-11.FR-6 on the Route: storm_active and storm, since when and how many new Alert Groups its
// Storm summary counts, while a Storm is active; storm_active false and no storm otherwise.
func TestRouteStormAPI(t *testing.T) {
	x, fr := newRoutesAPI(t)
	fr.list.Routes[0].Storm = &routing.Storm{Since: t0, AlertGroupCount: 21}
	a := x.as(t, routesReader, http.MethodGet, "/api/v1/routes", "")
	var list gen.RouteList
	decodeInto(t, a, &list)
	if p, d := list.Items[0], list.Items[1]; a.status != http.StatusOK || !p.StormActive || p.Storm == nil ||
		!p.Storm.Since.Equal(t0) || p.Storm.AlertGroupCount != 21 || d.StormActive || d.Storm != nil {
		t.Errorf("list = %d %s", a.status, a.body)
	}
}

// TestRouteMessageLabelsAPI is C-29.FR-2 at the API: a Route reads with own_message_labels and the effective
// message_labels; a request passes the choice and the list on only when it gives them, an update without them keeping
// the stored ones; listRouteLabelSuggestions answers routes:read with the labels of the Route's recent Alert Groups,
// 404 for an unknown Route and 403 without routes:read.
func TestRouteMessageLabelsAPI(t *testing.T) {
	x, fr := newRoutesAPI(t)
	a := x.as(t, routesReader, http.MethodGet, "/api/v1/routes/"+routeID, "")
	var rt gen.Route
	decodeInto(t, a, &rt)
	if a.status != http.StatusOK || rt.OwnMessageLabels || !slices.Equal(rt.MessageLabels, []string{"team", "namespace"}) {
		t.Errorf("read = %d %s", a.status, a.body)
	}
	a = x.as(t, routesReader, http.MethodGet, "/api/v1/routes/"+defaultRouteID, "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), `"message_labels":[]`) ||
		!strings.Contains(string(a.body), `"own_message_labels":false`) {
		t.Errorf("default route = %d %s", a.status, a.body)
	}
	own := strings.Replace(routeBody, `"group_key"`, `"own_message_labels":true,"message_labels":["system","cluster"],
		"group_key"`, 1)
	if a := x.as(t, routesWriter, http.MethodPut, "/api/v1/routes/"+routeID, own, "If-Match", "*"); a.status !=
		http.StatusOK || len(fr.inputs) != 1 || fr.inputs[0].OwnMessageLabels == nil || !*fr.inputs[0].OwnMessageLabels ||
		!slices.Equal(fr.inputs[0].MessageLabels, []string{"system", "cluster"}) {
		t.Errorf("update with its own list = %d %s %+v", a.status, a.body, fr.inputs)
	}
	if a := x.as(t, routesWriter, http.MethodPut, "/api/v1/routes/"+routeID, routeBody, "If-Match", "*"); a.status !=
		http.StatusOK || len(fr.inputs) != 2 || fr.inputs[1].OwnMessageLabels != nil || fr.inputs[1].MessageLabels != nil {
		t.Errorf("update without them = %d %s %+v", a.status, a.body, fr.inputs)
	}
	empty := strings.Replace(routeBody, `"group_key"`, `"own_message_labels":true,"message_labels":[],"group_key"`, 1)
	if a := x.as(t, routesWriter, http.MethodPost, "/api/v1/routes", empty); a.status != http.StatusCreated ||
		len(fr.inputs) != 3 || fr.inputs[2].MessageLabels == nil || len(fr.inputs[2].MessageLabels) != 0 {
		t.Errorf("create with an empty list = %d %s", a.status, a.body)
	}
	in := routeInputFor(routing.Input{Name: "x", OwnMessageLabels: new(true), MessageLabels: []string{"pod"}})
	if in.OwnMessageLabels == nil || !*in.OwnMessageLabels || in.MessageLabels == nil ||
		!slices.Equal(*in.MessageLabels, []string{"pod"}) {
		t.Errorf("input for %+v", in)
	}
	if in := routeInputFor(routing.Input{Name: "x"}); in.OwnMessageLabels != nil || in.MessageLabels != nil {
		t.Errorf("input without labels %+v", in)
	}

	fr.labels = []routing.LabelSuggestion{{Label: "pod", ExampleValue: "checkout-api-7d9f4", AlertGroupCount: 3}}
	a = x.as(t, routesReader, http.MethodGet, "/api/v1/routes/"+routeID+"/label-suggestions", "")
	if a.status != http.StatusOK || strings.TrimSpace(string(a.body)) !=
		`{"items":[{"alert_group_count":3,"example_value":"checkout-api-7d9f4","label":"pod"}]}` ||
		!slices.Equal(fr.labelReads, []string{routeID}) {
		t.Errorf("suggestions = %d %s", a.status, a.body)
	}
	fr.labels = nil
	if a := x.as(t, routesReader, http.MethodGet, "/api/v1/routes/"+routeID+"/label-suggestions", ""); a.status !=
		http.StatusOK || strings.TrimSpace(string(a.body)) != `{"items":[]}` {
		t.Errorf("no suggestions = %d %s", a.status, a.body)
	}
	if a := x.as(t, routesReader, http.MethodGet, "/api/v1/routes/RTZZZZZZZZZZZZ/label-suggestions", ""); a.status !=
		http.StatusNotFound {
		t.Errorf("unknown route = %d %s", a.status, a.body)
	}
	if a := x.as(t, fullToken, http.MethodGet, "/api/v1/routes/"+routeID+"/label-suggestions", ""); a.status !=
		http.StatusForbidden {
		t.Errorf("without routes:read = %d %s", a.status, a.body)
	}
	fr.err = errBoom
	if a := x.as(t, routesReader, http.MethodGet, "/api/v1/routes/"+routeID+"/label-suggestions", ""); a.status !=
		http.StatusInternalServerError {
		t.Errorf("failing = %d %s", a.status, a.body)
	}
}

// layoutBody is routeBody with own_message_layout and message_layout as given, raw JSON.
func layoutBody(own, layout string) string {
	return strings.Replace(routeBody, `"group_key"`, `"own_message_layout":`+own+`,"message_layout":`+layout+
		`,"group_key"`, 1)
}

// testLayout is the layout of C-38.AC-2 as a request gives it.
const testLayout = `{"order":["fields","text","alerts","labels"],"fields":[{"field":"severity"},{"field":"started"},
	{"field":"firing_total"},{"field":"label","label":"cluster"}],"show_summary":true,"show_description":false,
	"show_labels":true,"show_alerts":true,"alerts_listed":5,"show_links":true}`

// TestRouteMessageLayoutAPI is C-38.FR-1, FR-4, FR-15, AC-1, AC-4 and AC-7 at the API: getRoute and listRoutes carry
// own_message_layout and the effective message_layout to anyone with routes:read, a label only on a label field; a
// create or an update that leaves them out hands routing nil for both, which keeps them or takes Muster's default, and
// one that gives them hands them over field by field; a refusal of routing is 422 at its pointer; If-Match is required
// and checked; and a write with routes:read alone, as a Viewer or a Responder holds it, is 403 before routing sees it.
func TestRouteMessageLayoutAPI(t *testing.T) {
	x, fr := newRoutesAPI(t)
	a := x.as(t, routesReader, http.MethodGet, "/api/v1/routes/"+routeID, "")
	var rt gen.Route
	decodeInto(t, a, &rt)
	l := rt.MessageLayout
	if a.status != http.StatusOK || rt.OwnMessageLayout || l.AlertsListed != 5 || !l.ShowDescription || !l.ShowLinks ||
		!slices.Equal(l.Order, []gen.RouteMessageLayoutBlock{"fields", "text", "labels", "alerts"}) ||
		len(l.Fields) != 4 || l.Fields[3].Field != gen.RouteMessageLayoutFieldNameStarted ||
		slices.ContainsFunc(l.Fields, func(f gen.RouteMessageLayoutField) bool { return f.Label != nil }) {
		t.Errorf("read the default = %d %s", a.status, a.body)
	}
	a = x.as(t, routesReader, http.MethodGet, "/api/v1/routes", "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), `"own_message_layout":true`) ||
		!strings.Contains(string(a.body), `"fields":[{"field":"firing_total"},{"field":"label","label":"cluster"}]`) ||
		!strings.Contains(string(a.body), `"order":["alerts","fields","text","labels"]`) {
		t.Errorf("listed = %d %s", a.status, a.body)
	}

	if a = x.as(t, routesWriter, http.MethodPost, "/api/v1/routes", routeBody); a.status != http.StatusCreated {
		t.Fatalf("create without them = %d %s", a.status, a.body)
	}
	if in := fr.inputs[len(fr.inputs)-1]; in.OwnMessageLayout != nil || in.MessageLayout != nil {
		t.Errorf("create without them: %v %+v", in.OwnMessageLayout, in.MessageLayout)
	}
	path := "/api/v1/routes/" + routeID
	if a = x.as(t, routesWriter, http.MethodPut, path, layoutBody("true", testLayout), "If-Match", `"3"`); a.status !=
		http.StatusOK {
		t.Fatalf("update with a layout = %d %s", a.status, a.body)
	}
	want := routing.MessageLayout{Order: []string{"fields", "text", "alerts", "labels"},
		Fields: []routing.LayoutField{{Field: "severity"}, {Field: "started"}, {Field: "firing_total"},
			{Field: "label", Label: "cluster"}},
		ShowSummary: true, ShowLabels: true, ShowAlerts: true, AlertsListed: 5, ShowLinks: true}
	if in := fr.inputs[len(fr.inputs)-1]; in.OwnMessageLayout == nil || !*in.OwnMessageLayout ||
		in.MessageLayout == nil || !in.MessageLayout.Equal(want) || *fr.versions[len(fr.versions)-1] != 3 {
		t.Errorf("update with a layout: %v %+v", in.OwnMessageLayout, in.MessageLayout)
	}
	if a = x.as(t, routesWriter, http.MethodPut, path, routeBody, "If-Match", `"3"`); a.status != http.StatusOK {
		t.Fatalf("update without them = %d %s", a.status, a.body)
	}
	if in := fr.inputs[len(fr.inputs)-1]; in.OwnMessageLayout != nil || in.MessageLayout != nil {
		t.Errorf("update without them: %v %+v", in.OwnMessageLayout, in.MessageLayout)
	}
	if a = x.as(t, routesWriter, http.MethodPut, path, layoutBody("false", testLayout), "If-Match", `"3"`); a.status !=
		http.StatusOK {
		t.Fatalf("reset = %d %s", a.status, a.body)
	}
	if in := fr.inputs[len(fr.inputs)-1]; in.OwnMessageLayout == nil || *in.OwnMessageLayout {
		t.Errorf("reset: %v", in.OwnMessageLayout)
	}
	if a = x.as(t, routesWriter, http.MethodPut, path, layoutBody("true", testLayout)); a.status !=
		http.StatusPreconditionRequired {
		t.Errorf("without If-Match = %d", a.status)
	}
	if a = x.as(t, routesWriter, http.MethodPut, path, layoutBody("true", testLayout), "If-Match", `"2"`); a.status !=
		http.StatusPreconditionFailed {
		t.Errorf("a stale If-Match = %d", a.status)
	}
	inputs := len(fr.inputs)
	for _, token := range []string{routesReader, fullToken} {
		if a = x.as(t, token, http.MethodPut, path, layoutBody("true", testLayout), "If-Match", `"3"`); a.status !=
			http.StatusForbidden || len(fr.inputs) != inputs {
			t.Errorf("a write by %s = %d %s", token, a.status, a.body)
		}
	}
	fr.err = &routing.FieldError{Pointer: "/message_layout/fields/0/label", Code: routing.CodeInvalidFormat,
		Detail: "A label field names a label."}
	bad := strings.Replace(testLayout, `"label":"cluster"`, `"label":"bad name!"`, 1)
	a = x.as(t, routesWriter, http.MethodPut, path, layoutBody("true", bad), "If-Match", `"3"`)
	errs, _ := a.json(t)["errors"].([]any)
	first, _ := errs[0].(map[string]any)
	if a.status != http.StatusUnprocessableEntity || first["pointer"] != "/message_layout/fields/0/label" ||
		first["code"] != "invalid_format" {
		t.Errorf("a bad label = %d %s", a.status, a.body)
	}
	if in := fr.inputs[len(fr.inputs)-1]; in.MessageLayout == nil || in.MessageLayout.Fields[3].Label != "bad name!" {
		t.Errorf("a bad label: routing got %+v", in.MessageLayout)
	}
	if in := routeInputFor(routing.Input{Name: "x"}); in.OwnMessageLayout != nil || in.MessageLayout != nil {
		t.Errorf("a suggested Route %+v", in)
	}
}

// TestRouteMessageLayoutSchema is C-38.FR-2 and FR-4 in the spec: the blocks and the fields of the catalogue are the
// enums of RouteMessageLayout, the same as routing's, while the label name, the number of fields and alerts_listed have
// no pattern, maxItems, minimum or maximum, which request validation would answer with 400; a read always carries
// own_message_layout and message_layout, and a write may leave them out.
func TestRouteMessageLayoutSchema(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromData(spec.Spec())
	if err != nil {
		t.Fatal(err)
	}
	schemas := doc.Components.Schemas
	if blocks := schemas["RouteMessageLayoutBlock"].Value.Enum; !slices.Equal(blocks, []any{routing.BlockFields,
		routing.BlockText, routing.BlockLabels, routing.BlockAlerts}) {
		t.Errorf("blocks %v", blocks)
	}
	if fields := schemas["RouteMessageLayoutFieldName"].Value.Enum; !slices.Equal(fields, []any{routing.FieldSeverity,
		routing.FieldRoute, routing.FieldTeams, routing.FieldStarted, routing.FieldFiringTotal, routing.FieldLabel}) {
		t.Errorf("fields %v", fields)
	}
	layout := schemas["RouteMessageLayout"].Value
	label := schemas["RouteMessageLayoutField"].Value.Properties["label"].Value
	for name, s := range map[string]*openapi3.Schema{"order": layout.Properties["order"].Value,
		"fields": layout.Properties["fields"].Value, "alerts_listed": layout.Properties["alerts_listed"].Value,
		"label": label} {
		if s.Pattern != "" || s.MaxItems != nil || s.MinItems != 0 || s.Min != nil || s.Max != nil || s.MaxLength != nil ||
			s.UniqueItems {
			t.Errorf("%s is bounded in the spec: %+v", name, s)
		}
	}
	if len(layout.Required) != 8 || slices.Contains(schemas["RouteMessageLayoutField"].Value.Required, "label") {
		t.Errorf("required %v", layout.Required)
	}
	if input := schemas["RouteInput"].Value; slices.Contains(input.Required, "own_message_layout") ||
		slices.Contains(input.Required, "message_layout") ||
		input.Properties["message_layout"].Ref != "#/components/schemas/RouteMessageLayout" {
		t.Errorf("RouteInput %v", input.Required)
	}
	route := schemas["Route"].Value.AllOf[1].Value
	if !slices.Contains(route.Required, "own_message_layout") || !slices.Contains(route.Required, "message_layout") {
		t.Errorf("Route %v", route.Required)
	}
}

// TestRouteMessageProfileScopes checks the handler conjunction and every
// representation with narrowed personal and Service account tokens.
func TestRouteMessageProfileScopes(t *testing.T) {
	const routesPath = "/api/v1/routes"
	const path = routesPath + "/" + routeID
	body := strings.Replace(routeBody, "{", `{"message_profile":{"profile_id":"MP0000000000AA","route_override":{"thread":{"limit":3}},"route_channels":{}},`, 1)
	for _, token := range []string{fullToken, serviceToken} {
		x, tokens, _, _ := newTokensAPI(t)
		fr := newFakeRoutes()
		fr.list.Routes[0].MessageProfile = &routing.MessageProfile{ProfileID: compactID}
		fr.list.Routes[0].MessageProfile.Route.Thread = map[string]any{"limit": 3}
		x.srv.routes = fr
		id := tokens.idents[token]
		id.Permissions = []auth.Permission{"routes:read", "routes:write", "message-profiles:read"}
		put := func(raw string) answer { return x.as(t, token, http.MethodPut, path, raw, "If-Match", `"3"`) }
		if a := put(body); a.status != http.StatusNotImplemented {
			t.Fatalf("production assignment: %d %s", a.status, a.body)
		}
		if a := x.as(t, token, http.MethodGet, path, ""); a.status != http.StatusOK || strings.Contains(string(a.body), compactID) {
			t.Fatalf("production read: %d %s", a.status, a.body)
		}
		x.srv.messageProfiles = &fakeProfiles{}
		for _, scopes := range [][]auth.Permission{{"routes:write"}, {"routes:read", "message-profiles:read"}, {"routes:write", "message-profiles:write"}} {
			id.Permissions = scopes
			if a := put(body); a.status != http.StatusForbidden || strings.Contains(string(a.body), compactID) {
				t.Fatalf("scopes %v: %d %s", scopes, a.status, a.body)
			}
			if a := x.as(t, token, http.MethodPost, routesPath, body); a.status != http.StatusForbidden {
				t.Fatalf("create %v: %d %s", scopes, a.status, a.body)
			}
		}
		if len(fr.inputs) != 0 {
			t.Fatal("refused references reached storage")
		}
		id.Permissions = []auth.Permission{"routes:write"}
		if a := put(routeBody); a.status != http.StatusOK || strings.Contains(string(a.body), "message_profile") || a.json(t)["message_layout"] == nil || fr.inputs[0].MessageProfile != nil {
			t.Fatalf("old writer: %d %s", a.status, a.body)
		}
		if a := x.as(t, token, http.MethodPost, routesPath, routeBody); a.status != http.StatusCreated || strings.Contains(string(a.body), "message_profile") {
			t.Fatalf("old create: %d %s", a.status, a.body)
		}
		for _, read := range []bool{false, true} {
			id.Permissions = []auth.Permission{"routes:read"}
			if read {
				id.Permissions = append(id.Permissions, "message-profiles:read")
			}
			for _, target := range []string{routesPath, path} {
				a := x.as(t, token, http.MethodGet, target, "")
				if a.status != http.StatusOK || strings.Contains(string(a.body), compactID) != read || strings.Contains(string(a.body), "message_profile") != read {
					t.Fatalf("read %t: %d %s", read, a.status, a.body)
				}
			}
		}
		id.Permissions = []auth.Permission{"routes:write", "message-profiles:read", "link-rules:read"}
		if a := put(body); a.status != http.StatusOK || !strings.Contains(string(a.body), compactID) {
			t.Fatalf("combined: %d %s", a.status, a.body)
		}
		p := fr.inputs[len(fr.inputs)-1].MessageProfile
		if p == nil || p.ProfileID == nil || *p.ProfileID != compactID || p.Route == nil || p.Route.Thread["limit"] != float64(3) || p.Channels == nil || !p.CanReadRules {
			t.Fatalf("assignment: %+v", p)
		}
		if a := put(strings.Replace(body, `"MP0000000000AA"`, "null", 1)); a.status != http.StatusOK || *fr.inputs[len(fr.inputs)-1].MessageProfile.ProfileID != "" {
			t.Fatalf("inheritance: %d %s", a.status, a.body)
		}
		if a := put(strings.Replace(body, `"profile_id":"MP0000000000AA",`, "", 1)); a.status != http.StatusOK || fr.inputs[len(fr.inputs)-1].MessageProfile.ProfileID != nil {
			t.Fatalf("omission: %d %s", a.status, a.body)
		}
	}
}
