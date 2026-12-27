// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	spec "github.com/muster-io/muster/api"
	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/connections"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/escalation"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/webhooks"
	"github.com/muster-io/muster/pkg/apiclient"
)

const (
	destinationsWriter = "mstr_pat_destinations_write"
	destinationsReader = "mstr_pat_destinations_read"
	mattermostID       = "DSAAAAAAAAAAA1"
	telegramID         = "DSAAAAAAAAAAA2"
	webhookID          = "DSAAAAAAAAAAA3"
)

const noMentions = `{"new_alert_group":{"everyone":"none","user_ids":[],"groups":[]},` +
	`"new_alerts":{"everyone":"none","user_ids":[],"groups":[]},"reopen":{"everyone":"none","user_ids":[],"groups":[]},` +
	`"ack_timeout":{"everyone":"none","user_ids":[],"groups":[]},` +
	`"snooze_ended":{"everyone":"none","user_ids":[],"groups":[]},` +
	`"rise_to_urgent":{"everyone":"here","user_ids":[],"groups":["sre"]}}`

// inputEntries are the Mention entries a save of in writes, as internal/destinations sets them: the entries, else the
// conversion of the L1 settings.
func inputEntries(in destinations.Input) []mentions.Entry {
	var list []mentions.EntryInput
	if in.MentionEntries != nil {
		list = *in.MentionEntries
	} else {
		list = mentions.FromSettings(in.Type, in.Mentions)
	}
	out := make([]mentions.Entry, len(list))
	for i, e := range list {
		if e.Events == nil {
			e.Events = mentions.Events
		}
		out[i] = mentions.Entry{EntryInput: e, Available: true, ResolvesTo: []mentions.Resolution{}}
	}
	return out
}

// storedEntries are the entries of the L1 settings noMentions on a Destination of the type.
func storedEntries(typ string) []mentions.Entry {
	var set mentions.Settings
	if err := json.Unmarshal([]byte(noMentions), &set); err != nil {
		panic(err)
	}
	return inputEntries(destinations.Input{Type: typ, Mentions: set})
}

// fakeDestinations stands for internal/destinations: the Destinations in id order, filtered as the query filters,
// and the deletions with who asked and the version they named.
type fakeDestinations struct {
	list     []destinations.Destination
	refs     map[int64][]destinations.Ref
	filters  []destinations.ListFilter
	deleted  []string
	versions []*int64
	by       []destinations.Requester
	err      error
	// The saves and checks: their inputs and versions, and what they answer.
	saved    []destinations.Input
	saveVers []*int64
	saveErr  error
	check    destinations.CheckResult
	checkErr error
	// The tests and previews: their sources and requesters, and what they answer.
	sources []destinations.Source
	test    destinations.TestResult
	preview []delivery.PreviewItem
	testErr error
}

func (f *fakeDestinations) Create(_ context.Context, r destinations.Requester, in destinations.Input) (
	destinations.Destination, error) {
	f.saved, f.by = append(f.saved, in), append(f.by, r)
	if f.saveErr != nil {
		return destinations.Destination{}, f.saveErr
	}
	set := inputEntries(in)
	if in.Webhook != nil {
		events, _ := json.Marshal(in.Webhook.Events)
		d := destinations.Destination{ID: int64(len(f.list) + 10), PublicID: "DSAAAAAAAAAAA8", Type: in.Type,
			Name: in.Name, WebhookMode: &in.Webhook.Mode, EventsConfig: events,
			Proxy:         destinations.Proxy{Enabled: in.Webhook.Proxy.Enabled, PasswordSet: in.Webhook.Proxy.Password.Given},
			SigningSecret: destinations.SigningSecret{Set: true, UpdatedAt: &t0}, SigningSecretOnce: "whsec_once",
			MentionEntries: set, LimiterLimit: in.Limiter.Limit, LimiterPerSeconds: in.Limiter.PerSeconds,
			Health: destinations.Health{State: "healthy"}, Routes: []destinations.RouteRef{}, CreatedAt: t0, Version: 1}
		d.Buttons = fakeButtons(in, d.Buttons)
		f.list = append(f.list, d)
		return d, nil
	}
	isTest := in.IsTest != nil && *in.IsTest
	if in.Bridge != nil {
		d := destinations.Destination{ID: int64(len(f.list) + 10), PublicID: "DSAAAAAAAAAAA6", Type: in.Type, IsTest: isTest,
			Name: in.Name, Connection: &in.Bridge.Connection, BridgeChannelID: &in.Bridge.ChannelID,
			BridgeChannelName: ptr("alerts"), MentionEntries: set, LimiterLimit: in.Limiter.Limit,
			LimiterPerSeconds: in.Limiter.PerSeconds, Health: destinations.Health{State: "healthy"},
			Routes: []destinations.RouteRef{}, CreatedAt: t0, Version: 1}
		d.Buttons = fakeButtons(in, d.Buttons)
		f.list = append(f.list, d)
		return d, nil
	}
	if in.Slack != nil {
		d := destinations.Destination{ID: int64(len(f.list) + 10), PublicID: "DSAAAAAAAAAAA5", Type: in.Type, IsTest: isTest,
			Name: in.Name, Connection: &in.Slack.Connection, SlackChannelID: &in.Slack.ChannelID,
			SlackChannelName: ptr("alerts"), MentionEntries: set, LimiterLimit: in.Limiter.Limit,
			LimiterPerSeconds: in.Limiter.PerSeconds, Health: destinations.Health{State: "healthy"},
			Routes: []destinations.RouteRef{}, CreatedAt: t0, Version: 1}
		d.Buttons = fakeButtons(in, d.Buttons)
		f.list = append(f.list, d)
		return d, nil
	}
	if in.Telegram != nil {
		d := destinations.Destination{ID: int64(len(f.list) + 10), PublicID: "DSAAAAAAAAAAA7", Type: in.Type, IsTest: isTest,
			Name: in.Name, Connection: &in.Telegram.Connection, TelegramChannelID: &in.Telegram.ChannelID,
			TelegramChannelTitle: ptr("Muster alerts"), TelegramChannelChatID: ptr("-1001000000001"),
			TelegramDiscussionGroupID:    ptr("-1001000000002"),
			TelegramDiscussionGroupTitle: ptr("Muster alerts Chat"), MentionEntries: set, LimiterLimit: in.Limiter.Limit,
			LimiterPerSeconds: in.Limiter.PerSeconds, Health: destinations.Health{State: "healthy"},
			Routes: []destinations.RouteRef{}, CreatedAt: t0, Version: 1}
		d.Buttons = fakeButtons(in, d.Buttons)
		f.list = append(f.list, d)
		return d, nil
	}
	d := destinations.Destination{ID: int64(len(f.list) + 10), PublicID: "DSAAAAAAAAAAA9", Type: in.Type, IsTest: isTest,
		Name: in.Name, Connection: &in.Mattermost.Connection, MattermostTeamID: &in.Mattermost.TeamID,
		MattermostChannelID: &in.Mattermost.ChannelID, MattermostTeamName: ptr("dev"),
		MattermostChannelName: ptr("alerts"), MentionEntries: set, LimiterLimit: in.Limiter.Limit,
		LimiterPerSeconds: in.Limiter.PerSeconds, Health: destinations.Health{State: "healthy"},
		Routes: []destinations.RouteRef{}, CreatedAt: t0, Version: 1}
	d.Buttons = fakeButtons(in, d.Buttons)
	f.list = append(f.list, d)
	return d, nil
}

// fakeButtons is the button set of a save of in over the stored one: the stored one when in sends none.
func fakeButtons(in destinations.Input, stored buttons.Own) buttons.Own {
	if in.Buttons == nil || in.Webhook != nil {
		return stored
	}
	if !in.Buttons.Own {
		return buttons.Own{}
	}
	items, _ := buttons.Validate(in.Buttons.Items)
	return buttons.Own{Set: true, Items: items}
}

func (f *fakeDestinations) Update(_ context.Context, r destinations.Requester, id string, version *int64,
	in destinations.Input) (destinations.Destination, error) {
	f.saved, f.saveVers, f.by = append(f.saved, in), append(f.saveVers, version), append(f.by, r)
	i := slices.IndexFunc(f.list, func(d destinations.Destination) bool { return d.PublicID == id })
	if i < 0 {
		return destinations.Destination{}, destinations.ErrNotFound
	}
	if version != nil && *version != f.list[i].Version {
		return destinations.Destination{}, destinations.ErrVersionMismatch
	}
	if f.saveErr != nil {
		return destinations.Destination{}, f.saveErr
	}
	d := &f.list[i]
	d.Name, d.LimiterLimit = in.Name, in.Limiter.Limit
	if in.IsTest != nil {
		d.IsTest = *in.IsTest
	}
	switch {
	case in.Mattermost != nil:
		d.MattermostChannelID = &in.Mattermost.ChannelID
	case in.Telegram != nil:
		d.TelegramChannelID = &in.Telegram.ChannelID
	case in.Bridge != nil:
		d.BridgeChannelID = &in.Bridge.ChannelID
	case in.Slack != nil:
		d.SlackChannelID = &in.Slack.ChannelID
	}
	d.Buttons = fakeButtons(in, d.Buttons)
	d.Version++
	return *d, nil
}

func (f *fakeDestinations) Check(_ context.Context, id string) (destinations.CheckResult, error) {
	if !slices.ContainsFunc(f.list, func(d destinations.Destination) bool { return d.PublicID == id }) {
		return destinations.CheckResult{}, destinations.ErrNotFound
	}
	res := f.check
	res.Run = cmp.Or(res.Run, checkRun)
	return res, f.checkErr
}

func (f *fakeDestinations) Test(_ context.Context, r destinations.Requester, id string, src destinations.Source) (
	destinations.TestResult, error) {
	f.sources, f.by = append(f.sources, src), append(f.by, r)
	if !slices.ContainsFunc(f.list, func(d destinations.Destination) bool { return d.PublicID == id }) {
		return destinations.TestResult{}, destinations.ErrNotFound
	}
	res := f.test
	res.Run = cmp.Or(res.Run, checkRun)
	return res, f.testErr
}

// PlaySource answers the source of a play of a Destination of the list: the Severity level given, else warning, and
// the Route RT…RA; it records the source.
func (f *fakeDestinations) PlaySource(_ context.Context, _ destinations.DBTX, id string, src destinations.Source,
	severity string) (destinations.PlaySource, error) {
	f.sources = append(f.sources, src)
	if !slices.ContainsFunc(f.list, func(d destinations.Destination) bool { return d.PublicID == id }) {
		return destinations.PlaySource{}, destinations.ErrNotFound
	}
	return destinations.PlaySource{Level: cmp.Or(severity, "warning"), Route: "RT0000000000RA"}, f.testErr
}

func (f *fakeDestinations) Preview(_ context.Context, id string, src destinations.Source) ([]delivery.PreviewItem,
	error) {
	f.sources = append(f.sources, src)
	if !slices.ContainsFunc(f.list, func(d destinations.Destination) bool { return d.PublicID == id }) {
		return nil, destinations.ErrNotFound
	}
	return f.preview, f.testErr
}

func (f *fakeDestinations) Delete(_ context.Context, r destinations.Requester, id string, version *int64) error {
	i := slices.IndexFunc(f.list, func(d destinations.Destination) bool { return d.PublicID == id })
	if i < 0 {
		return destinations.ErrNotFound
	}
	if version != nil && *version != f.list[i].Version {
		return destinations.ErrVersionMismatch
	}
	if f.err != nil {
		return f.err
	}
	f.deleted, f.versions, f.by = append(f.deleted, id), append(f.versions, version), append(f.by, r)
	f.list = slices.Delete(f.list, i, i+1)
	return nil
}

func (f *fakeDestinations) List(_ context.Context, lf destinations.ListFilter) (destinations.Page, error) {
	f.filters = append(f.filters, lf)
	var page destinations.Page
	for _, d := range f.list {
		if lf.After != nil && d.ID <= *lf.After || lf.Type != nil && d.Type != *lf.Type ||
			lf.Health != nil && d.Health.State != *lf.Health ||
			lf.IsTest != nil && (d.Type == destinations.TypeWebhook || d.IsTest != *lf.IsTest) {
			continue
		}
		if len(page.Destinations) == lf.Limit {
			last := page.Destinations[lf.Limit-1].ID
			page.Next = &last
			break
		}
		page.Destinations = append(page.Destinations, d)
	}
	return page, f.err
}

func (f *fakeDestinations) Get(_ context.Context, id string) (destinations.Destination, error) {
	for _, d := range f.list {
		if d.PublicID == id {
			return d, f.err
		}
	}
	return destinations.Destination{}, destinations.ErrNotFound
}

func (f *fakeDestinations) RouteRefs(_ context.Context, ids []int64) (map[int64][]destinations.Ref, error) {
	out := map[int64][]destinations.Ref{}
	for _, id := range ids {
		out[id] = f.refs[id]
	}
	return out, f.err
}

type fakeDeliveries struct {
	states map[string][]delivery.State
	err    error
}

func (f *fakeDeliveries) States(_ context.Context, id string) ([]delivery.State, error) {
	s, ok := f.states[id]
	if !ok {
		return nil, delivery.ErrNotFound
	}
	return s, f.err
}

func newDestinationsAPI(t *testing.T) (*testAPI, *fakeDestinations, *fakeDeliveries) {
	t.Helper()
	x, _, _ := newAlertGroupsAPI(t)
	ft := x.srv.tokens.(*fakeTokens)
	ft.idents[destinationsReader] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "routes:read", "alert-groups:read"},
		Transport:   audit.TransportAPI, Token: &auth.Token{ID: 51, Name: "destinations"}}
	ft.idents[destinationsWriter] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "destinations:write"},
		Transport:   audit.TransportAPI, Token: &auth.Token{ID: 52, Name: "destinations-write"}}
	since := t0.Add(-time.Hour)
	fd := &fakeDestinations{list: []destinations.Destination{
		{ID: 1, PublicID: mattermostID, Type: "mattermost", Name: "ops", Connection: ptr("CNAAAAAAAAAAA1"),
			MattermostTeamID: ptr("team"), MattermostChannelID: ptr("chan"), MattermostChannelName: ptr("ops"),
			MentionEntries: storedEntries("mattermost"), LimiterLimit: 30, LimiterPerSeconds: 60,
			Health: destinations.Health{State: "healthy"}, Routes: []destinations.RouteRef{{PublicID: routeID,
				Name: "payments"}}, CreatedAt: t0, Version: 2},
		{ID: 2, PublicID: telegramID, Type: "telegram", Name: "alerts", Connection: ptr("CNAAAAAAAAAAA2"),
			TelegramChannelID: ptr("@alerts"), TelegramDiscussionGroupID: ptr("-100200"),
			MentionEntries: storedEntries("telegram"), LimiterLimit: 10, LimiterPerSeconds: 60,
			Health: destinations.Health{State: "broken", Since: &since, Reason: ptr("chat not found")},
			Routes: []destinations.RouteRef{}, CreatedAt: t0, Version: 1},
		{ID: 3, PublicID: webhookID, Type: "webhook", Name: "hook", WebhookMode: ptr("both"),
			EventsConfig:   json.RawMessage(`{"url":"https://example.org/{{ .Secrets.path }}","headers":[]}`),
			TemplateConfig: json.RawMessage(`{"create":{"method":"POST","url":"https://example.org","headers":[],"body":"{}"},"update":{"method":"PUT","url":"https://example.org","headers":[],"body":"{}"}}`),
			Proxy: destinations.Proxy{Enabled: true, Type: ptr("http"), Address: ptr("proxy:3128"), PasswordSet: true,
				PasswordUpdatedAt: &since},
			SigningSecret:  destinations.SigningSecret{Set: true, UpdatedAt: &since, PreviousActiveSince: &since},
			MentionEntries: storedEntries("webhook"), LimiterLimit: 60, LimiterPerSeconds: 60,
			Health: destinations.Health{State: "healthy"}, Routes: []destinations.RouteRef{},
			TemplateError: &destinations.TemplateError{Since: since, Error: "template: no value"}, CreatedAt: t0,
			Version: 5},
	}, refs: map[int64][]destinations.Ref{2: {{PublicID: mattermostID, Name: "ops", Type: "mattermost",
		Health: destinations.Health{State: "healthy"}}}}}
	fdl := &fakeDeliveries{states: map[string][]delivery.State{groupID: {{
		Destination: delivery.Ref{PublicID: mattermostID, Name: "ops", Type: "mattermost", Health: "healthy"},
		State:       "delivered", MessageURL: ptr("https://chat.example.org/m/1"), UpdatedAt: t0}, {
		Destination: delivery.Ref{PublicID: telegramID, Name: "alerts", Type: "telegram", Health: "broken",
			BrokenSince: &since, BrokenReason: ptr("chat not found")},
		State: "pending", UpdatedAt: t0}}}}
	x.srv.destinations, x.srv.deliveries = fd, fdl
	return x, fd, fdl
}

// TestListDestinationsAPI is listDestinations (C-11.FR-18): every type with its health and Routes, filtered by type,
// health and Route, paged by cursor, with Secrets only as their status.
func TestListDestinationsAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations?limit=2", "")
	if a.status != http.StatusOK {
		t.Fatalf("list = %d %s", a.status, a.body)
	}
	var page struct {
		Items []map[string]any `json:"items"`
		Next  *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal(a.body, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0]["type"] != "mattermost" || page.Items[1]["type"] != "telegram" ||
		page.Next == nil {
		t.Fatalf("first page %s", a.body)
	}
	if h := page.Items[1]["health"].(map[string]any); h["state"] != "broken" || h["reason"] != "chat not found" {
		t.Errorf("health %v", h)
	}
	if id, ok := page.Items[1]["channel_chat_id"]; !ok || id != nil {
		t.Errorf("a channel chat id before a check: %v %v", id, ok)
	}
	if r := page.Items[0]["routes"].([]any); len(r) != 1 || r[0].(map[string]any)["id"] != routeID {
		t.Errorf("routes %v", r)
	}
	a = x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations?cursor="+*page.Next, "")
	if err := json.Unmarshal(a.body, &page); err != nil || a.status != http.StatusOK || len(page.Items) != 1 ||
		page.Next != nil {
		t.Fatalf("second page %d %s", a.status, a.body)
	}
	hook := page.Items[0]
	if hook["mode"] != "both" || hook["signing_secret_status"].(map[string]any)["set"] != true ||
		hook["proxy"].(map[string]any)["password_status"].(map[string]any)["set"] != true ||
		strings.Contains(string(a.body), "password\"") || hook["template_error"] == nil ||
		len(hook["warnings"].([]any)) != 1 {
		t.Errorf("webhook %s", a.body)
	}
	a = x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations?type=telegram&health=broken&route="+routeID,
		"")
	last := fd.filters[len(fd.filters)-1]
	if a.status != http.StatusOK || *last.Type != "telegram" || *last.Health != "broken" || *last.Route != routeID {
		t.Errorf("filters %d %+v", a.status, last)
	}
	if a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations?cursor=bad", ""); a.status !=
		http.StatusBadRequest {
		t.Errorf("bad cursor = %d", a.status)
	}
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/destinations", ""); a.status != http.StatusForbidden {
		t.Errorf("without destinations:read = %d", a.status)
	}
	fd.list = append(fd.list, destinations.Destination{ID: 4, PublicID: "DSAAAAAAAAAAA4", Type: "carrier-pigeon",
		MentionEntries: storedEntries("mattermost")})
	if a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations", ""); a.status !=
		http.StatusInternalServerError {
		t.Errorf("an unknown type = %d", a.status)
	}
	fd.list = fd.list[:3]
	fd.err = errors.New("down")
	if a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations", ""); a.status !=
		http.StatusInternalServerError {
		t.Errorf("a failed list = %d", a.status)
	}
}

// TestGetDestinationAPI is getDestination: each type with its ETag; an unknown or deleted Destination is 404.
func TestGetDestinationAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	for _, id := range []string{mattermostID, telegramID, webhookID} {
		a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/"+id, "")
		if a.status != http.StatusOK || a.json(t)["id"] != id || a.header.Get("ETag") == "" {
			t.Errorf("%s = %d %s", id, a.status, a.body)
		}
	}
	fd.list[1].TelegramChannelChatID = ptr("-100100")
	a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/"+telegramID, "")
	if a.json(t)["discussion_group_id"] != "-100200" || a.json(t)["channel_chat_id"] != "-100100" {
		t.Errorf("telegram %s", a.body)
	}
	a = x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/DS000000000000", "")
	if a.status != http.StatusNotFound || a.json(t)["detail"] != "No such destination." {
		t.Errorf("unknown = %d %s", a.status, a.body)
	}
	fd.list[2].EventsConfig = json.RawMessage(`[]`)
	if a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/"+webhookID, ""); a.status !=
		http.StatusInternalServerError {
		t.Errorf("unreadable events = %d", a.status)
	}
	fd.list[2].EventsConfig, fd.list[2].TemplateConfig = nil, json.RawMessage(`[]`)
	if a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/"+webhookID, ""); a.status !=
		http.StatusInternalServerError {
		t.Errorf("unreadable templates = %d", a.status)
	}
}

// TestListAlertGroupDeliveriesAPI is listAlertGroupDeliveries (C-11.FR-16): one item per Destination with its state,
// health and message link; an unknown Alert Group is 404.
func TestListAlertGroupDeliveriesAPI(t *testing.T) {
	x, _, fdl := newDestinationsAPI(t)
	a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/deliveries", "")
	if a.status != http.StatusOK {
		t.Fatalf("deliveries = %d %s", a.status, a.body)
	}
	var list struct {
		Items []struct {
			Destination struct {
				ID     string `json:"id"`
				Health struct {
					State  string  `json:"state"`
					Reason *string `json:"reason"`
				} `json:"health"`
			} `json:"destination"`
			State      string  `json:"state"`
			MessageURL *string `json:"message_url"`
		} `json:"items"`
	}
	if err := json.Unmarshal(a.body, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 2 || list.Items[0].State != "delivered" || list.Items[0].MessageURL == nil ||
		list.Items[1].State != "pending" || list.Items[1].Destination.Health.State != "broken" {
		t.Errorf("items %s", a.body)
	}
	a = x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/AG000000000000/deliveries", "")
	if a.status != http.StatusNotFound {
		t.Errorf("unknown = %d", a.status)
	}
	fdl.err = errors.New("down")
	if a := x.as(t, groupsReader, http.MethodGet, "/api/v1/alert-groups/"+groupID+"/deliveries", ""); a.status !=
		http.StatusInternalServerError {
		t.Errorf("failed = %d", a.status)
	}
}

// TestRouteDestinationsAPI is C-08.FR-1: a Route carries its Destinations with their health, in the list and read.
func TestRouteDestinationsAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	a := x.as(t, routesReader, http.MethodGet, "/api/v1/routes/"+routeID, "")
	m := a.json(t)
	ds := m["destinations"].([]any)
	if a.status != http.StatusOK || len(ds) != 1 || ds[0].(map[string]any)["id"] != mattermostID ||
		!slices.Equal(m["destination_ids"].([]any), []any{mattermostID}) {
		t.Errorf("route %d %s", a.status, a.body)
	}
	a = x.as(t, routesReader, http.MethodGet, "/api/v1/routes", "")
	if a.status != http.StatusOK || !strings.Contains(string(a.body), mattermostID) {
		t.Errorf("list %d %s", a.status, a.body)
	}
	fd.err = errors.New("down")
	for _, path := range []string{"/api/v1/routes", "/api/v1/routes/" + routeID} {
		if a := x.as(t, routesReader, http.MethodGet, path, ""); a.status != http.StatusInternalServerError {
			t.Errorf("%s with destinations down = %d", path, a.status)
		}
	}
}

// TestLimitedProblem is the Limited response of the interactive path (C-11.FR-2): 503 interactive-budget-exhausted
// with Retry-After and retry_after_seconds, rounded up.
func TestLimitedProblem(t *testing.T) {
	x := newTestAPI(t)
	p := x.srv.problemFor(t.Context(), "testDestination", &delivery.LimitedError{RetryAfter: 6500 * time.Millisecond})
	w := httptest.NewRecorder()
	writeProblem(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/destinations/x/checks", nil),
		p)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "7" ||
		body["type"] != problemBase+"interactive-budget-exhausted" || body["title"] != "Messenger is busy" ||
		body["retry_after_seconds"] != float64(7) {
		t.Errorf("limited = %d %v %s", w.Code, w.Header(), w.Body)
	}
}

// TestDeleteDestinationAPI is deleteDestination (C-11.FR-14) at the API with destinations:write: 204 with or without
// If-Match, 412 when it is stale, 404 for an unknown or deleted Destination, 403 without the Permission, and the
// deleted Destination no longer read or listed.
func TestDeleteDestinationAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	path := "/api/v1/destinations/"
	if a := x.as(t, destinationsReader, http.MethodDelete, path+webhookID, ""); a.status != http.StatusForbidden {
		t.Errorf("delete by a reader = %d %s", a.status, a.body)
	}
	if a := x.as(t, destinationsWriter, http.MethodDelete, path+webhookID, "", "If-Match", `"4"`); a.status !=
		http.StatusPreconditionFailed {
		t.Errorf("stale = %d %s", a.status, a.body)
	}
	if a := x.as(t, destinationsWriter, http.MethodDelete, path+webhookID, "", "If-Match", `"5"`); a.status !=
		http.StatusNoContent || !slices.Equal(fd.deleted, []string{webhookID}) || *fd.versions[0] != 5 ||
		fd.by[0].Actor.TokenName != "destinations-write" || fd.by[0].Transport != audit.TransportAPI {
		t.Errorf("delete = %d %s, %+v", a.status, a.body, fd.by)
	}
	if a := x.as(t, destinationsWriter, http.MethodDelete, path+telegramID, ""); a.status != http.StatusNoContent ||
		fd.versions[1] != nil {
		t.Errorf("delete without If-Match = %d %s", a.status, a.body)
	}
	for _, id := range []string{webhookID, "DSZZZZZZZZZZZZ"} {
		if a := x.as(t, destinationsWriter, http.MethodDelete, path+id, ""); a.status != http.StatusNotFound {
			t.Errorf("delete %s again = %d %s", id, a.status, a.body)
		}
	}
	if a := x.as(t, destinationsReader, http.MethodGet, path+webhookID, ""); a.status != http.StatusNotFound {
		t.Errorf("read a deleted destination = %d", a.status)
	}
	a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations", "")
	if a.status != http.StatusOK || strings.Contains(string(a.body), webhookID) {
		t.Errorf("list = %d %s", a.status, a.body)
	}
	if a := x.as(t, destinationsWriter, http.MethodDelete, path+mattermostID, "", "If-Match", "garbage"); a.status !=
		http.StatusPreconditionFailed && a.status != http.StatusBadRequest {
		t.Errorf("malformed If-Match = %d", a.status)
	}
	fd.err = errors.New("boom")
	if a := x.as(t, destinationsWriter, http.MethodDelete, path+mattermostID, ""); a.status !=
		http.StatusInternalServerError {
		t.Errorf("failure = %d", a.status)
	}
}

const (
	destinationsTester = "mstr_pat_destinations_test"
	mattermostBody     = `{"type":"mattermost","name":"alerts","connection_id":"CNAAAAAAAAAAA1","team_id":"team-dev",` +
		`"channel_id":"ch-alerts","mentions":` + noMentions + `,"limiter":{"limit":5,"per_seconds":1}}`
)

// TestCreateDestinationAPI is createDestination for Mattermost (C-13.FR-2, FR-3, C-11.FR-18, C-12.FR-8): 201 with
// the Destination, its team and channel names and a null signing_secret; a failing Destination check is 422
// destination_check_failed at the field it concerns; a Mention of no User is 422 unknown_id; no limiter token in time
// is 503 with Retry-After.
func TestCreateDestinationAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	a := x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", mattermostBody)
	if a.status != http.StatusCreated || a.header.Get("ETag") != `"1"` ||
		a.header.Get("Location") != "/api/v1/destinations/DSAAAAAAAAAAA9" {
		t.Fatalf("create = %d %v %s", a.status, a.header, a.body)
	}
	var created gen.DestinationCreated
	decodeInto(t, a, &created)
	d, err := created.Destination.AsMattermostDestination()
	if err != nil || d.IsTest == nil || *d.IsTest || !created.SigningSecret.IsNull() ||
		d.Id != "DSAAAAAAAAAAA9" || d.TeamName.MustGet() != "dev" ||
		d.ChannelName.MustGet() != "alerts" || d.Limiter.Limit != 5 || d.ConnectionId != "CNAAAAAAAAAAA1" {
		t.Errorf("created %+v, %v: %s", d, err, a.body)
	}
	in := fd.saved[0]
	if in.Type != "mattermost" || in.Name != "alerts" || in.Mattermost.Connection != "CNAAAAAAAAAAA1" ||
		in.Mattermost.TeamID != "team-dev" || in.Mattermost.ChannelID != "ch-alerts" || in.Limiter.PerSeconds != 1 ||
		len(in.Mentions) != 6 || in.Mentions["rise_to_urgent"].Everyone != "here" ||
		!slices.Equal(in.Mentions["rise_to_urgent"].Groups, []string{"sre"}) || in.Mentions["reopen"].UserIDs == nil ||
		fd.by[0].Actor.TokenName != "destinations-write" {
		t.Errorf("input %+v", in)
	}
	fd.saveErr = &destinations.CheckFailedError{Items: []destinations.CheckItem{{Name: mattermost.StepBotInChannel,
		Message: mattermost.MessageNotMember, Code: mattermost.CodeNotMember, Pointer: "/channel_id"}}}
	a = x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", mattermostBody)
	if errs := problemErrors(t, a); a.status != http.StatusUnprocessableEntity ||
		a.json(t)["type"] != problemBase+"validation-failed" || len(errs) != 1 || errs[0]["pointer"] != "/channel_id" ||
		errs[0]["code"] != "destination_check_failed" || errs[0]["detail"] != mattermost.MessageNotMember ||
		errs[0]["check_code"] != "bot_not_in_channel" {
		t.Errorf("no bot = %d %s", a.status, a.body)
	}
	fd.saveErr = &destinations.CheckFailedError{Items: []destinations.CheckItem{{Name: mattermost.StepToken,
		Message: mattermost.MessageTokenInvalid, Code: mattermost.CodeTokenInvalid, Pointer: "/connection_id"}}}
	if errs := problemErrors(t, x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations",
		mattermostBody)); len(errs) != 1 || errs[0]["pointer"] != "/connection_id" || errs[0]["check_code"] != "token_invalid" {
		t.Errorf("revoked token = %v", errs)
	}
	fd.saveErr = &destinations.CheckFailedError{Items: []destinations.CheckItem{{Name: mattermost.StepToken,
		Message: "answered 500", Pointer: "/connection_id"}}}
	if errs := problemErrors(t, x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations",
		mattermostBody)); len(errs) != 1 || errs[0]["detail"] != "answered 500" {
		t.Errorf("without a code = %v", errs)
	} else if _, set := errs[0]["check_code"]; set {
		t.Errorf("a check without a code has check_code: %v", errs)
	}
	fd.saveErr = &mentions.FieldError{Pointer: "/mentions/new_alerts/user_ids/0", Code: mentions.CodeUnknownID,
		Detail: "No such user."}
	if errs := problemErrors(t, x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations",
		mattermostBody)); len(errs) != 1 || errs[0]["code"] != "unknown_id" ||
		errs[0]["pointer"] != "/mentions/new_alerts/user_ids/0" {
		t.Errorf("unknown user = %v", errs)
	}
	fd.saveErr = &destinations.FieldError{Pointer: "/connection_id", Code: destinations.CodeUnknownID,
		Detail: "No such Mattermost Connection."}
	if errs := problemErrors(t, x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations",
		mattermostBody)); len(errs) != 1 || errs[0]["code"] != "unknown_id" || errs[0]["pointer"] != "/connection_id" {
		t.Errorf("unknown connection = %v", errs)
	}
	fd.saveErr = &delivery.LimitedError{RetryAfter: 2 * time.Second}
	if a := x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", mattermostBody); a.status !=
		http.StatusServiceUnavailable || a.header.Get("Retry-After") != "2" {
		t.Errorf("limited = %d %v %s", a.status, a.header, a.body)
	}
	fd.saveErr = destinations.ErrNameTaken
	if a := x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", mattermostBody); a.status !=
		http.StatusConflict || a.code(t) != "name_taken" {
		t.Errorf("taken = %d %s", a.status, a.body)
	}
	if a := x.as(t, destinationsReader, http.MethodPost, "/api/v1/destinations", mattermostBody); a.status !=
		http.StatusForbidden {
		t.Errorf("by a reader = %d", a.status)
	}
}

// TestUpdateDestinationAPI is updateDestination: If-Match is required (428) and must be current (412); the save runs
// as createDestination's.
func TestUpdateDestinationAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	path := "/api/v1/destinations/" + mattermostID
	if a := x.as(t, destinationsWriter, http.MethodPut, path, mattermostBody); a.status !=
		http.StatusPreconditionRequired {
		t.Errorf("without If-Match = %d %s", a.status, a.body)
	}
	if a := x.as(t, destinationsWriter, http.MethodPut, path, mattermostBody, "If-Match", `"1"`); a.status !=
		http.StatusPreconditionFailed {
		t.Errorf("stale = %d %s", a.status, a.body)
	}
	a := x.as(t, destinationsWriter, http.MethodPut, path, mattermostBody, "If-Match", `"2"`)
	if a.status != http.StatusOK || a.header.Get("ETag") != `"3"` || a.json(t)["name"] != "alerts" ||
		a.json(t)["channel_id"] != "ch-alerts" || *fd.saveVers[len(fd.saveVers)-1] != 2 {
		t.Errorf("update = %d %s", a.status, a.body)
	}
	fd.saveErr = &destinations.CheckFailedError{Items: []destinations.CheckItem{{Name: mattermost.StepBotInChannel,
		Message: mattermost.MessageNotMember, Pointer: "/channel_id"}}}
	if a := x.as(t, destinationsWriter, http.MethodPut, path, mattermostBody, "If-Match", `"3"`); a.status !=
		http.StatusUnprocessableEntity || problemErrors(t, a)[0]["code"] != "destination_check_failed" {
		t.Errorf("no bot = %d %s", a.status, a.body)
	}
	if a := x.as(t, destinationsWriter, http.MethodPut, "/api/v1/destinations/DS000000000000", mattermostBody,
		"If-Match", `"1"`); a.status != http.StatusNotFound {
		t.Errorf("unknown = %d", a.status)
	}
}

// TestDestinationButtonsAPI is C-28.FR-8 and FR-10 on the API: every messenger Destination reads its button set,
// {"source": "organization"} until a save sends its own; a create or an update takes {"source": "own", "items": [...]}
// with the items of ButtonSetItem and reads them back, an omitted set is nil for the service — "As in the
// Organization" on a creation, kept on an update — and an update with a stale If-Match is 412. An outgoing webhook
// reads no set. An unknown source is a 400 of the request validation, and the service's refusals are 422 at the
// item's pointer.
func TestDestinationButtonsAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	if a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/"+mattermostID, ""); a.status !=
		http.StatusOK || mustJSON(t, a.json(t)["buttons"]) != `{"source":"organization"}` {
		t.Errorf("the default set = %d %s", a.status, a.body)
	}
	if a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/"+webhookID, ""); a.status !=
		http.StatusOK || a.json(t)["buttons"] != nil {
		t.Errorf("an outgoing webhook = %d %s", a.status, a.body)
	}
	const items = `[{"button":"acknowledge"},{"button":"snooze","snooze_seconds":86400},` +
		`{"button":"snooze_preset","preset":"tomorrow"}]`
	body := func(typ string, set string) string {
		var m map[string]any
		if err := json.Unmarshal([]byte(mattermostBody), &m); err != nil {
			t.Fatal(err)
		}
		m["type"] = typ
		if typ != "mattermost" {
			delete(m, "team_id")
		}
		if set != "" {
			m["buttons"] = json.RawMessage(set)
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
	for _, typ := range []string{"mattermost", "telegram", "bridge", "slack"} {
		a := x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", body(typ, ""))
		if a.status != http.StatusCreated || fd.saved[len(fd.saved)-1].Buttons != nil ||
			mustJSON(t, a.json(t)["destination"].(map[string]any)["buttons"]) != `{"source":"organization"}` {
			t.Errorf("%s without a set = %d %s", typ, a.status, a.body)
		}
		a = x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations",
			body(typ, `{"source":"own","items":`+items+`}`))
		in := fd.saved[len(fd.saved)-1].Buttons
		if a.status != http.StatusCreated || in == nil || !in.Own || len(in.Items) != 3 ||
			*in.Items[1].SnoozeSeconds != 86400 || *in.Items[2].Preset != buttons.PresetTomorrow ||
			mustJSON(t, a.json(t)["destination"].(map[string]any)["buttons"]) != `{"items":`+items+`,"source":"own"}` {
			t.Errorf("%s with its own set = %d %s, input %+v", typ, a.status, a.body, in)
		}
	}
	path := "/api/v1/destinations/" + mattermostID
	if a := x.as(t, destinationsWriter, http.MethodPut, path, body("mattermost", `{"source":"own","items":[]}`),
		"If-Match", `"1"`); a.status != http.StatusPreconditionFailed {
		t.Errorf("a stale If-Match = %d %s", a.status, a.body)
	}
	a := x.as(t, destinationsWriter, http.MethodPut, path, body("mattermost", `{"source":"own","items":`+items+`}`),
		"If-Match", `"2"`)
	if a.status != http.StatusOK || mustJSON(t, a.json(t)["buttons"]) != `{"items":`+items+`,"source":"own"}` {
		t.Errorf("an update to its own set = %d %s", a.status, a.body)
	}
	a = x.as(t, destinationsWriter, http.MethodPut, path, body("mattermost", ""), "If-Match", `"3"`)
	if a.status != http.StatusOK || fd.saved[len(fd.saved)-1].Buttons != nil ||
		mustJSON(t, a.json(t)["buttons"]) != `{"items":`+items+`,"source":"own"}` {
		t.Errorf("an update that omits the set = %d %s", a.status, a.body)
	}
	a = x.as(t, destinationsWriter, http.MethodPut, path, body("mattermost", `{"source":"organization","items":[]}`),
		"If-Match", `"4"`)
	if in := fd.saved[len(fd.saved)-1].Buttons; a.status != http.StatusOK || in == nil || in.Own ||
		mustJSON(t, a.json(t)["buttons"]) != `{"source":"organization"}` {
		t.Errorf("back to the organization's set = %d %s", a.status, a.body)
	}
	if a := x.as(t, destinationsWriter, http.MethodPut, path, body("mattermost", `{"source":"team"}`), "If-Match",
		`"5"`); a.status != http.StatusBadRequest || problemErrors(t, a)[0]["pointer"] != "/buttons/source" {
		t.Errorf("an unknown source = %d %s", a.status, a.body)
	}
	fd.saveErr = &destinations.FieldError{Pointer: "/buttons/items/1", Code: buttons.CodeDuplicate,
		Detail: "The item appears twice."}
	if a := x.as(t, destinationsWriter, http.MethodPut, path, body("mattermost",
		`{"source":"own","items":[{"button":"resolve"},{"button":"resolve"}]}`), "If-Match", `"5"`); a.status !=
		http.StatusUnprocessableEntity || problemErrors(t, a)[0]["pointer"] != "/buttons/items/1" ||
		problemErrors(t, a)[0]["code"] != "duplicate" {
		t.Errorf("a duplicate = %d %s", a.status, a.body)
	}
}

// mustJSON is v as compact JSON with sorted keys.
func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestCheckDestinationAPI is checkDestination (C-13.FR-10) with destinations:test: each check with its result and the
// health after it; a type without a check is 422 check_not_supported; no limiter token in time is 503.
func TestCheckDestinationAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	ft := x.srv.tokens.(*fakeTokens)
	ft.idents[destinationsTester] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "destinations:test"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 53, Name: "destinations-test"}}
	path := "/api/v1/destinations/" + mattermostID + "/checks"
	fd.check = destinations.CheckResult{Health: destinations.Health{State: "healthy"}, Items: []destinations.CheckItem{
		{Name: mattermost.StepToken, OK: true}, {Name: mattermost.StepBotInChannel, Message: mattermost.MessageNotMember,
			Code: mattermost.CodeNotMember}}}
	a := x.as(t, destinationsTester, http.MethodPost, path, "")
	var res gen.DestinationCheckResult
	decodeInto(t, a, &res)
	if a.status != http.StatusOK || res.Ok || len(res.Checks) != 2 || res.Checks[0].Name != "token" ||
		!res.Checks[0].Ok || !res.Checks[0].Message.IsNull() || !res.Checks[0].Code.IsNull() ||
		res.Checks[1].Name != "bot_in_channel" ||
		res.Checks[1].Message.MustGet() != "The bot is not a member of this channel." ||
		res.Checks[1].Code.MustGet() != gen.NullableDestinationCheckCodeBotNotInChannel ||
		res.Health.State != gen.Healthy {
		t.Errorf("check = %d %s", a.status, a.body)
	}
	fd.check = destinations.CheckResult{OK: true, Health: destinations.Health{State: "healthy"},
		Items: []destinations.CheckItem{{Name: mattermost.StepToken, OK: true},
			{Name: mattermost.StepBotInChannel, OK: true}}}
	if a := x.as(t, destinationsTester, http.MethodPost, path, ""); a.status != http.StatusOK || a.json(t)["ok"] != true {
		t.Errorf("passing = %d %s", a.status, a.body)
	}
	fd.checkErr = &destinations.FieldError{Pointer: "/path/destination_id", Code: destinations.CodeCheckNotSupported,
		Detail: "This type of Destination has no Destination check."}
	a = x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/"+webhookID+"/checks", "")
	if a.status != http.StatusUnprocessableEntity || problemErrors(t, a)[0]["code"] != "check_not_supported" {
		t.Errorf("webhook = %d %s", a.status, a.body)
	}
	fd.checkErr = &delivery.LimitedError{RetryAfter: 4 * time.Second}
	if a := x.as(t, destinationsTester, http.MethodPost, path, ""); a.status != http.StatusServiceUnavailable ||
		a.header.Get("Retry-After") != "4" {
		t.Errorf("limited = %d %v", a.status, a.header)
	}
	if a := x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/DS000000000000/checks", ""); a.status !=
		http.StatusNotFound {
		t.Errorf("unknown = %d", a.status)
	}
	if a := x.as(t, destinationsWriter, http.MethodPost, path, ""); a.status != http.StatusForbidden {
		t.Errorf("without destinations:test = %d", a.status)
	}
}

// TestMattermostDestinationRead is C-11.FR-18 and C-13.FR-2: a saved Mattermost Destination reads with its
// Connection, team and channel and their names, its Mention settings and its limiter.
func TestMattermostDestinationRead(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	fd.list[0].MattermostTeamName = ptr("dev")
	a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/"+mattermostID, "")
	m := a.json(t)
	if a.status != http.StatusOK || m["connection_id"] != "CNAAAAAAAAAAA1" || m["team_id"] != "team" ||
		m["team_name"] != "dev" || m["channel_name"] != "ops" ||
		m["mentions"].(map[string]any)["rise_to_urgent"].(map[string]any)["everyone"] != "here" ||
		m["limiter"].(map[string]any)["limit"] != float64(30) {
		t.Errorf("read = %d %s", a.status, a.body)
	}
}

// fakeWebhooks stands for internal/webhooks: the Secrets and Signing secrets of the webhook Destination, what they
// were asked with, and the error they answer.
type fakeWebhooks struct {
	secrets  []webhooks.Secret
	version  int64
	values   map[string]logging.Secret
	versions []*int64
	by       []webhooks.Requester
	status   webhooks.SigningStatus
	err      error
}

func (f *fakeWebhooks) check(id string) error {
	switch {
	case f.err != nil:
		return f.err
	case id == mattermostID:
		return webhooks.ErrNotWebhook
	case id != webhookID:
		return webhooks.ErrNotFound
	}
	return nil
}

func (f *fakeWebhooks) ListSecrets(_ context.Context, id string) (webhooks.Secrets, error) {
	if err := f.check(id); err != nil {
		return webhooks.Secrets{}, err
	}
	return webhooks.Secrets{Items: f.secrets, Version: f.version}, nil
}

func (f *fakeWebhooks) SetSecret(_ context.Context, r webhooks.Requester, id string, version *int64, name string,
	value logging.Secret) (webhooks.Secret, int64, error) {
	f.by, f.versions = append(f.by, r), append(f.versions, version)
	if err := f.check(id); err != nil {
		return webhooks.Secret{}, 0, err
	}
	if version != nil && *version != f.version {
		return webhooks.Secret{}, 0, webhooks.ErrVersionMismatch
	}
	if !webhooks.ValidSecretName(name) {
		return webhooks.Secret{}, 0, &webhooks.FieldError{Pointer: "/path/secret_name", Code: "invalid_format",
			Detail: "bad"}
	}
	f.values[name] = value
	f.version++
	return webhooks.Secret{Name: name, UpdatedAt: t0}, f.version, nil
}

func (f *fakeWebhooks) DeleteSecret(_ context.Context, r webhooks.Requester, id string, version *int64,
	name string) error {
	f.by, f.versions = append(f.by, r), append(f.versions, version)
	if err := f.check(id); err != nil {
		return err
	}
	if _, ok := f.values[name]; !ok {
		return webhooks.ErrNoSecret
	}
	delete(f.values, name)
	return nil
}

func (f *fakeWebhooks) SigningStatus(_ context.Context, id string) (webhooks.SigningStatus, error) {
	return f.status, f.check(id)
}

func (f *fakeWebhooks) GenerateSigningSecret(_ context.Context, r webhooks.Requester, id string) (logging.Secret,
	webhooks.SigningStatus, error) {
	f.by = append(f.by, r)
	if err := f.check(id); err != nil {
		return "", webhooks.SigningStatus{}, err
	}
	f.status = webhooks.SigningStatus{Set: true, UpdatedAt: &t0, PreviousActiveSince: &t0}
	return "whsec_new", f.status, nil
}

func (f *fakeWebhooks) RetirePreviousSigningSecret(_ context.Context, r webhooks.Requester, id string) error {
	f.by = append(f.by, r)
	if err := f.check(id); err != nil {
		return err
	}
	f.status.PreviousActiveSince = nil
	return nil
}

const webhookBody = `{"type":"webhook","name":"auto","mode":"events","events":{"url":"http://127.0.0.1:18093/hook/auto",` +
	`"headers":[{"name":"Authorization","value":"Bearer {{ .Secrets.token }}"}]},` +
	`"proxy":{"enabled":false,"password":"pp"},"mentions":` + noMentions + `,"limiter":{"limit":5,"per_seconds":1}}`

// TestCreateWebhookDestinationAPI is createDestination of an outgoing webhook (C-15.FR-1, FR-5, AC-1): the input
// reaches the service with its mode, request and proxy, and the answer carries the Signing secret once; a request
// template that fails names its line and column.
func TestCreateWebhookDestinationAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	a := x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", webhookBody)
	if a.status != http.StatusCreated {
		t.Fatalf("create = %d %s", a.status, a.body)
	}
	var created gen.DestinationCreated
	decodeInto(t, a, &created)
	w, err := created.Destination.AsWebhookDestination()
	if err != nil || created.SigningSecret.MustGet() != "whsec_once" || w.Events == nil || len(w.Events.Headers) != 1 ||
		!w.SigningSecretStatus.Set {
		t.Fatalf("created %+v (%v): %s", w, err, a.body)
	}
	in := fd.saved[0]
	if in.Type != "webhook" || in.Webhook.Mode != "events" || in.Webhook.Events.URL != "http://127.0.0.1:18093/hook/auto" ||
		in.Webhook.Events.Headers[0].Value != "Bearer {{ .Secrets.token }}" || in.Webhook.Proxy.Password.Value != "pp" ||
		in.Limiter.Limit != 5 {
		t.Errorf("input %+v", in.Webhook)
	}
	fd.saveErr = &destinations.FieldError{Pointer: "/events/url", Code: "template_syntax", Detail: "unclosed",
		Line: 2, Column: 7}
	a = x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", webhookBody)
	if errs := problemErrors(t, a); a.status != http.StatusUnprocessableEntity || errs[0]["line"] != 2.0 ||
		errs[0]["column"] != 7.0 || errs[0]["pointer"] != "/events/url" {
		t.Errorf("template error = %d %s", a.status, a.body)
	}
	fd.list[2].WebhookMode = ptr("events")
	fd.saveErr = &destinations.FieldError{Pointer: "/mode", Code: "unsupported", Detail: "later", Line: 1}
	if a := x.as(t, destinationsWriter, http.MethodPut, "/api/v1/destinations/"+webhookID, webhookBody, "If-Match",
		`"5"`); a.status != http.StatusUnprocessableEntity {
		t.Errorf("update = %d %s", a.status, a.body)
	}
	noEvents := strings.Replace(webhookBody, `"events":{"url":"http://127.0.0.1:18093/hook/auto","headers":[{"name":"Authorization","value":"Bearer {{ .Secrets.token }}"}]},`, "", 1)
	fd.saveErr = nil
	x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", noEvents)
	if fd.saved[len(fd.saved)-1].Webhook.Events != nil {
		t.Error("an omitted request reached the service")
	}
}

// TestWebhookDestinationWarnings is C-15.FR-10 and the warnings of an outgoing webhook as read: a literal
// Authorization header gives literal_credential with its JSON Pointer, and a previous Signing secret that still signs
// previous_signing_secret_active with its date.
func TestWebhookDestinationWarnings(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	fd.list[2].EventsConfig = json.RawMessage(`{"url":"https://example.org/hook",` +
		`"headers":[{"name":"Authorization","value":"Bearer abc"}]}`)
	a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/"+webhookID, "")
	var d gen.Destination
	decodeInto(t, a, &d)
	w, err := d.AsWebhookDestination()
	if err != nil || len(w.Warnings) != 2 || w.Warnings[0].Kind != gen.PreviousSigningSecretActive ||
		w.Warnings[1].Kind != "literal_credential" || w.Warnings[1].Field.MustGet() != "/events/headers/0/value" {
		t.Fatalf("warnings %+v (%v): %s", w.Warnings, err, a.body)
	}
	fd.list[2].EventsConfig = json.RawMessage(`{"url":"https://example.org/hook"}`)
	a = x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/"+webhookID, "")
	if !strings.Contains(string(a.body), `"headers":[]`) {
		t.Errorf("headers %s", a.body)
	}
}

// templateBody is an outgoing webhook in the mode both whose requests post to a chat with two-step threads.
const templateBody = `{"type":"webhook","name":"chat","mode":"both","events":{"url":"https://x/hook","headers":[]},` +
	`"template":{"create":{"method":"POST","url":"https://x/chat/ops/messages","headers":[],"body":"{\"t\":1}",` +
	`"extract":[{"name":"id","path":"$.data.id"}]},"update":{"method":"PUT","url":"https://x/m/{{ .Response.id }}",` +
	`"headers":[{"name":"Authorization","value":"Bearer abc"}],"body":null},` +
	`"open_thread":{"method":"POST","url":"https://x/threads","headers":[]},` +
	`"reply_in_thread":{"method":"POST","url":"https://x/threads/{{ .Response.thread }}","headers":[],` +
	`"extract":[]}},"proxy":{"enabled":false},"mentions":` + noMentions + `,"limiter":{"limit":5,"per_seconds":1}}`

// TestTemplateWebhookDestinationAPI is createDestination of an outgoing webhook in the mode both (C-15.FR-1, FR-3):
// every request reaches the service with its method, URL, headers, body — none when null or absent — and extraction
// rules; as read, the requests come back with a literal credential of any request warned at its field, and the
// template error state with fallback not_sent (C-15.FR-7).
func TestTemplateWebhookDestinationAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	if a := x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", templateBody); a.status !=
		http.StatusCreated {
		t.Fatalf("create = %d %s", a.status, a.body)
	}
	tc := fd.saved[0].Webhook.Template
	if tc == nil || tc.Create.Method != http.MethodPost || tc.Create.Body == nil || *tc.Create.Body != `{"t":1}` ||
		tc.Create.Extract[0] != (webhooks.ExtractionRule{Name: "id", Path: "$.data.id"}) || tc.Update.Body != nil ||
		tc.Update.Headers[0].Value != "Bearer abc" || tc.OpenThread == nil || tc.OpenThread.Body != nil ||
		len(tc.OpenThread.Extract) != 0 || tc.ReplyInThread == nil ||
		tc.ReplyInThread.URL != "https://x/threads/{{ .Response.thread }}" {
		t.Fatalf("template %+v", tc)
	}
	fd.list[2].WebhookMode = ptr("template")
	fd.list[2].EventsConfig = nil
	fd.list[2].TemplateConfig = tc.JSON()
	fd.list[2].TemplateError = &destinations.TemplateError{Since: t0, Error: "update/url: the value id is missing"}
	a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/"+webhookID, "")
	var d gen.Destination
	decodeInto(t, a, &d)
	w, err := d.AsWebhookDestination()
	if err != nil || w.Template == nil || w.Template.Create.Url != "https://x/chat/ops/messages" ||
		w.Template.OpenThread == nil || w.TemplateError == nil || w.TemplateError.Fallback != gen.NotSent ||
		w.Warnings[len(w.Warnings)-1].Field.MustGet() != "/template/update/headers/0/value" {
		t.Fatalf("read %+v (%v): %s", w, err, a.body)
	}
	fd.list[2].TemplateConfig = json.RawMessage(`{"create":1}`)
	if a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/"+webhookID, ""); a.status !=
		http.StatusInternalServerError {
		t.Errorf("broken templates = %d", a.status)
	}
}

// TestDestinationSecretsAPI is listDestinationSecrets, setDestinationSecret and deleteDestinationSecret (C-15.FR-10):
// values are write-only; the ETag is the version of the Secrets and If-Match guards the changes; another type is 409
// not_webhook_destination; readers list but do not change them.
func TestDestinationSecretsAPI(t *testing.T) {
	x, _, _ := newDestinationsAPI(t)
	fw := &fakeWebhooks{version: 5, values: map[string]logging.Secret{}}
	x.srv.webhooks = fw
	path := "/api/v1/destinations/" + webhookID + "/secrets"
	a := x.as(t, destinationsWriter, http.MethodPut, path+"/token", `{"value":"s3cr3t-token-value"}`, "If-Match", `"5"`)
	if a.status != http.StatusOK || a.header.Get("ETag") != `"6"` || a.json(t)["name"] != "token" ||
		a.json(t)["set"] != true || strings.Contains(string(a.body), "s3cr3t") || fw.values["token"] != "s3cr3t-token-value" ||
		*fw.versions[0] != 5 || fw.by[0].Actor.TokenName != "destinations-write" {
		t.Fatalf("set = %d %s", a.status, a.body)
	}
	fw.secrets = []webhooks.Secret{{Name: "token", UpdatedAt: t0}}
	a = x.as(t, destinationsReader, http.MethodGet, path, "")
	if a.status != http.StatusOK || a.header.Get("ETag") != `"6"` ||
		!strings.Contains(string(a.body), `{"name":"token","set":true,"updated_at":"2026-`) {
		t.Fatalf("list = %d %s", a.status, a.body)
	}
	for name, c := range map[string]struct {
		method, path, body string
		headers            []string
		status             int
		code               string
	}{
		"stale":       {http.MethodPut, path + "/token", `{"value":"x"}`, []string{"If-Match", `"1"`}, 412, ""},
		"bad name":    {http.MethodPut, path + "/9x", `{"value":"x"}`, nil, 400, ""},
		"no value":    {http.MethodPut, path + "/token", `{}`, nil, 400, ""},
		"bad etag":    {http.MethodPut, path + "/token", `{"value":"x"}`, []string{"If-Match", `x`}, 412, ""},
		"not webhook": {http.MethodGet, "/api/v1/destinations/" + mattermostID + "/secrets", "", nil, 409, codeNotWebhook},
		"unknown":     {http.MethodGet, "/api/v1/destinations/DS000000000000/secrets", "", nil, 404, ""},
		"no secret":   {http.MethodDelete, path + "/other", "", nil, 404, ""},
		"del stale":   {http.MethodDelete, path + "/token", "", []string{"If-Match", `x`}, 412, ""},
		"del other":   {http.MethodDelete, "/api/v1/destinations/" + mattermostID + "/secrets/a", "", nil, 409, codeNotWebhook},
	} {
		a := x.as(t, destinationsWriter, c.method, c.path, c.body, c.headers...)
		if a.status != c.status || (c.code != "" && a.code(t) != c.code) {
			t.Errorf("%s = %d %s", name, a.status, a.body)
		}
	}
	if a := x.as(t, destinationsReader, http.MethodPut, path+"/token", `{"value":"x"}`); a.status != http.StatusForbidden {
		t.Errorf("by a reader = %d", a.status)
	}
	if a := x.as(t, destinationsWriter, http.MethodDelete, path+"/token", ""); a.status != http.StatusNoContent ||
		len(fw.values) != 0 {
		t.Errorf("delete = %d %s", a.status, a.body)
	}
	fw.err = errors.New("down")
	if a := x.as(t, destinationsReader, http.MethodGet, path, ""); a.status != http.StatusInternalServerError {
		t.Errorf("failure = %d", a.status)
	}
}

// TestSigningSecretAPI is getSigningSecret, generateSigningSecret and retirePreviousSigningSecret (C-15.FR-5, AC-2):
// the status never carries a value; a new secret is shown once, and the previous one signs until it is retired.
func TestSigningSecretAPI(t *testing.T) {
	x, _, _ := newDestinationsAPI(t)
	fw := &fakeWebhooks{values: map[string]logging.Secret{}, status: webhooks.SigningStatus{Set: true, UpdatedAt: &t0}}
	x.srv.webhooks = fw
	path := "/api/v1/destinations/" + webhookID + "/signing-secret"
	a := x.as(t, destinationsReader, http.MethodGet, path, "")
	if a.status != http.StatusOK || a.json(t)["set"] != true || a.json(t)["previous_active_since"] != nil {
		t.Fatalf("status = %d %s", a.status, a.body)
	}
	a = x.as(t, destinationsWriter, http.MethodPost, path, "")
	var gen1 gen.SigningSecretGenerated
	decodeInto(t, a, &gen1)
	if a.status != http.StatusCreated || gen1.Secret != "whsec_new" || gen1.Status.PreviousActiveSince.IsNull() {
		t.Fatalf("generate = %d %s", a.status, a.body)
	}
	if a := x.as(t, destinationsWriter, http.MethodDelete, path+"/previous", ""); a.status != http.StatusNoContent ||
		fw.status.PreviousActiveSince != nil {
		t.Fatalf("retire = %d %s", a.status, a.body)
	}
	for _, c := range []struct{ method, path string }{{http.MethodGet, ""}, {http.MethodPost, ""},
		{http.MethodDelete, "/previous"}} {
		a := x.as(t, destinationsWriter, c.method, "/api/v1/destinations/"+mattermostID+"/signing-secret"+c.path, "")
		if a.status != http.StatusConflict || a.code(t) != codeNotWebhook {
			t.Errorf("%s %s = %d %s", c.method, c.path, a.status, a.body)
		}
	}
	if a := x.as(t, destinationsReader, http.MethodPost, path, ""); a.status != http.StatusForbidden {
		t.Errorf("by a reader = %d", a.status)
	}
}

// TestTelegramDestinationAPI is createDestination and updateDestination of type telegram (C-14.FR-2, C-14.AC-13,
// C-11.FR-18): the body names the Connection and the channel only; the Destination shows the discussion group its
// check found, read-only; a refused check is 422 destination_check_failed with the check's message as the detail.
func TestTelegramDestinationAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	body := `{"type":"telegram","name":"tg","connection_id":"CNAAAAAAAAAAA2","channel_id":"@muster_alerts",` +
		`"mentions":` + noMentions + `,"limiter":{"limit":10,"per_seconds":60}}`
	a := x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", body)
	if a.status != http.StatusCreated {
		t.Fatalf("create = %d %s", a.status, a.body)
	}
	created := a.json(t)["destination"].(map[string]any)
	in := fd.saved[len(fd.saved)-1]
	if in.Type != "telegram" || in.Telegram == nil || in.Telegram.Connection != "CNAAAAAAAAAAA2" ||
		in.Telegram.ChannelID != "@muster_alerts" || in.Mattermost != nil || in.Limiter.Limit != 10 {
		t.Errorf("input %+v", in)
	}
	if created["type"] != "telegram" || created["channel_id"] != "@muster_alerts" ||
		created["channel_chat_id"] != "-1001000000001" || created["discussion_group_id"] != "-1001000000002" || created["discussion_group_title"] != "Muster alerts Chat" ||
		created["channel_title"] != "Muster alerts" {
		t.Errorf("created %s", a.body)
	}
	update := strings.Replace(body, `"name":"tg"`, `"name":"tg2"`, 1)
	a = x.as(t, destinationsWriter, http.MethodPut, "/api/v1/destinations/DSAAAAAAAAAAA7", update,
		"If-Match", `"1"`)
	if a.status != http.StatusOK || a.json(t)["name"] != "tg2" || fd.saved[len(fd.saved)-1].Telegram == nil {
		t.Errorf("update = %d %s", a.status, a.body)
	}
	fd.saveErr = &destinations.CheckFailedError{Items: []destinations.CheckItem{{Name: "discussion_group",
		Pointer: "/channel_id", Message: "Comments are not enabled for this channel. Enable comments in the channel " +
			"settings in Telegram; this creates its discussion group."}}}
	a = x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", body)
	if errs := problemErrors(t, a); a.status != http.StatusUnprocessableEntity || errs[0]["code"] != "destination_check_failed" ||
		errs[0]["pointer"] != "/channel_id" || !strings.HasPrefix(errs[0]["detail"].(string), "Comments are not enabled") {
		t.Errorf("refused = %d %s", a.status, a.body)
	}
	fd.saveErr = nil
	if a := x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations",
		strings.Replace(body, `"channel_id":"@muster_alerts",`, "", 1)); a.status != http.StatusBadRequest {
		t.Errorf("without a channel = %d %s", a.status, a.body)
	}
}

// TestBridgeDestinationAPI is createDestination, updateDestination, getDestination, listDestinations and
// checkDestination of type bridge (C-22.FR-3, AC-2): the body names the Connection and the channel id; the Destination
// reads with them and the channel's name its check read; a refused check is 422 destination_check_failed at
// /channel_id with the bridge's detail and the check code channel_forbidden; the check's one item is channel; a test
// and a preview answer 501.
func TestBridgeDestinationAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	ft := x.srv.tokens.(*fakeTokens)
	ft.idents[destinationsTester] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "destinations:test"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 53, Name: "destinations-test"}}
	body := `{"type":"bridge","name":"br","connection_id":"CNAAAAAAAAAAA3","channel_id":"ch-alerts",` +
		`"mentions":` + noMentions + `,"limiter":{"limit":30,"per_seconds":60}}`
	a := x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", body)
	if a.status != http.StatusCreated {
		t.Fatalf("create = %d %s", a.status, a.body)
	}
	in := fd.saved[len(fd.saved)-1]
	if in.Type != "bridge" || in.Bridge == nil || in.Bridge.Connection != "CNAAAAAAAAAAA3" ||
		in.Bridge.ChannelID != "ch-alerts" || in.Mattermost != nil || in.Telegram != nil || in.Limiter.Limit != 30 ||
		in.Limiter.PerSeconds != 60 || in.Mentions["rise_to_urgent"].Everyone != "here" {
		t.Errorf("input %+v", in)
	}
	created := a.json(t)["destination"].(map[string]any)
	if created["type"] != "bridge" || created["connection_id"] != "CNAAAAAAAAAAA3" ||
		created["channel_id"] != "ch-alerts" || created["channel_name"] != "alerts" || created["id"] != "DSAAAAAAAAAAA6" {
		t.Errorf("created %s", a.body)
	}
	a = x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/DSAAAAAAAAAAA6", "")
	var got gen.BridgeDestination
	decodeInto(t, a, &got)
	if a.status != http.StatusOK || got.Type != gen.BridgeDestinationTypeBridge || got.ConnectionId != "CNAAAAAAAAAAA3" ||
		got.ChannelId != "ch-alerts" || got.ChannelName.MustGet() != "alerts" || got.Limiter.Limit != 30 ||
		a.header.Get("ETag") != `"1"` {
		t.Errorf("get = %d %s", a.status, a.body)
	}
	a = x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations?type=bridge", "")
	items, _ := a.json(t)["items"].([]any)
	if a.status != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["channel_name"] != "alerts" ||
		*fd.filters[len(fd.filters)-1].Type != "bridge" {
		t.Errorf("list = %d %s", a.status, a.body)
	}
	fd.list[len(fd.list)-1].BridgeChannelName = nil
	a = x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/DSAAAAAAAAAAA6", "")
	if m := a.json(t); a.status != http.StatusOK || m["channel_name"] != nil {
		t.Errorf("without a name = %d %s", a.status, a.body)
	}
	update := strings.Replace(body, `"channel_id":"ch-alerts"`, `"channel_id":"ch-alerts-prod"`, 1)
	a = x.as(t, destinationsWriter, http.MethodPut, "/api/v1/destinations/DSAAAAAAAAAAA6", update, "If-Match", `"1"`)
	if a.status != http.StatusOK || a.json(t)["channel_id"] != "ch-alerts-prod" ||
		fd.saved[len(fd.saved)-1].Bridge.ChannelID != "ch-alerts-prod" || *fd.saveVers[len(fd.saveVers)-1] != 1 {
		t.Errorf("update = %d %s", a.status, a.body)
	}
	fd.saveErr = &destinations.CheckFailedError{Items: []destinations.CheckItem{{Name: "channel",
		Pointer: "/channel_id", Message: "The bot is not a member of this channel.", Code: "channel_forbidden"}}}
	a = x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", body)
	if errs := problemErrors(t, a); a.status != http.StatusUnprocessableEntity ||
		errs[0]["code"] != "destination_check_failed" || errs[0]["pointer"] != "/channel_id" ||
		errs[0]["detail"] != "The bot is not a member of this channel." || errs[0]["check_code"] != "channel_forbidden" {
		t.Errorf("refused = %d %s", a.status, a.body)
	}
	fd.saveErr = &destinations.FieldError{Pointer: "/connection_id", Code: destinations.CodeUnknownID,
		Detail: "No such Bridge Connection."}
	a = x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", body)
	if errs := problemErrors(t, a); a.status != http.StatusUnprocessableEntity || errs[0]["code"] != "unknown_id" ||
		errs[0]["pointer"] != "/connection_id" {
		t.Errorf("another type's connection = %d %s", a.status, a.body)
	}
	fd.saveErr = nil
	if a := x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations",
		strings.Replace(body, `"channel_id":"ch-alerts",`, "", 1)); a.status != http.StatusBadRequest {
		t.Errorf("without a channel = %d %s", a.status, a.body)
	}
	if _, err := bridgeDestinationInputOf(gen.DestinationInput{}); err == nil {
		t.Error("a body that is not a Bridge Destination")
	}
	fd.check = destinations.CheckResult{Health: destinations.Health{State: "healthy"}, Items: []destinations.CheckItem{
		{Name: "channel", Message: "The bot is not a member of this channel.", Code: "channel_forbidden"}}}
	a = x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/DSAAAAAAAAAAA6/checks", "")
	var res gen.DestinationCheckResult
	decodeInto(t, a, &res)
	if a.status != http.StatusOK || res.Ok || len(res.Checks) != 1 || res.Checks[0].Name != gen.DestinationCheckItemNameChannel ||
		res.Checks[0].Code.MustGet() != gen.NullableDestinationCheckCodeChannelForbidden ||
		res.Checks[0].Message.MustGet() != "The bot is not a member of this channel." {
		t.Errorf("check = %d %s", a.status, a.body)
	}
	fd.testErr = errors.Join(destinations.ErrNoTester, errors.New("bridge"))
	for _, op := range []string{"tests", "previews"} {
		a := x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/DSAAAAAAAAAAA6/"+op,
			`{"source":{"kind":"example"}}`)
		if a.status != http.StatusNotImplemented || !strings.HasSuffix(a.json(t)["type"].(string), "/not-implemented") ||
			a.json(t)["detail"] != "This build cannot test or preview Destinations of this type yet." {
			t.Errorf("%s = %d %s", op, a.status, a.body)
		}
	}
}

// TestSlackDestinationAPI covers C-24.FR-3 and AC-4 on the API: a Slack Destination is created with its Connection, its
// channel id — a string the spec does not pattern, so that the domain refuses a D… or U… with 422 invalid_format, not
// request validation with 400 — its Mention settings and limiter, and reads with channel_name; the type filter selects
// it; a save its check refuses is 422 destination_check_failed with the check_code and the text that names the bot,
// a missing scope at /connection_id with the scopes in missing_scopes; checkDestination answers its item channel with missing_scopes (D396); its test
// answers the one step message and its preview the item message in the format json, the body of chat.postMessage with
// its request (C-24.FR-13).
func TestSlackDestinationAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	ft := x.srv.tokens.(*fakeTokens)
	ft.idents[destinationsTester] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "destinations:test"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 53, Name: "destinations-test"}}
	body := `{"type":"slack","name":"sl","connection_id":"CNAAAAAAAAAAS1","channel_id":"C0FAKEALERTS",` +
		`"mentions":` + strings.Replace(noMentions, `"groups":["sre"]`, `"groups":[]`, 1) +
		`,"limiter":{"limit":30,"per_seconds":60}}`
	a := x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", body)
	if a.status != http.StatusCreated {
		t.Fatalf("create = %d %s", a.status, a.body)
	}
	in := fd.saved[len(fd.saved)-1]
	if in.Type != "slack" || in.Slack == nil || in.Slack.Connection != "CNAAAAAAAAAAS1" ||
		in.Slack.ChannelID != "C0FAKEALERTS" || in.Mattermost != nil || in.Bridge != nil || in.Limiter.Limit != 30 ||
		in.Limiter.PerSeconds != 60 || in.Mentions["rise_to_urgent"].Everyone != "here" {
		t.Errorf("input %+v", in)
	}
	created := a.json(t)["destination"].(map[string]any)
	if created["type"] != "slack" || created["connection_id"] != "CNAAAAAAAAAAS1" ||
		created["channel_id"] != "C0FAKEALERTS" || created["channel_name"] != "alerts" || created["id"] != "DSAAAAAAAAAAA5" {
		t.Errorf("created %s", a.body)
	}
	a = x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/DSAAAAAAAAAAA5", "")
	var got gen.SlackDestination
	decodeInto(t, a, &got)
	if a.status != http.StatusOK || got.Type != gen.SlackDestinationTypeSlack || got.ConnectionId != "CNAAAAAAAAAAS1" ||
		got.ChannelId != "C0FAKEALERTS" || got.ChannelName.MustGet() != "alerts" || got.Limiter.Limit != 30 ||
		a.header.Get("ETag") != `"1"` {
		t.Errorf("get = %d %s", a.status, a.body)
	}
	a = x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations?type=slack", "")
	items, _ := a.json(t)["items"].([]any)
	if a.status != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["channel_name"] != "alerts" ||
		*fd.filters[len(fd.filters)-1].Type != "slack" {
		t.Errorf("list = %d %s", a.status, a.body)
	}
	fd.list[len(fd.list)-1].SlackChannelName = nil
	a = x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/DSAAAAAAAAAAA5", "")
	if m := a.json(t); a.status != http.StatusOK || m["channel_name"] != nil {
		t.Errorf("without a name = %d %s", a.status, a.body)
	}
	update := strings.Replace(body, `"channel_id":"C0FAKEALERTS"`, `"channel_id":"G0FAKEOPS"`, 1)
	a = x.as(t, destinationsWriter, http.MethodPut, "/api/v1/destinations/DSAAAAAAAAAAA5", update, "If-Match", `"1"`)
	if a.status != http.StatusOK || a.json(t)["channel_id"] != "G0FAKEOPS" ||
		fd.saved[len(fd.saved)-1].Slack.ChannelID != "G0FAKEOPS" || *fd.saveVers[len(fd.saveVers)-1] != 1 {
		t.Errorf("update = %d %s", a.status, a.body)
	}
	for _, tc := range []struct {
		item     destinations.CheckItem
		checkErr string
	}{
		{destinations.CheckItem{Name: "channel", Pointer: "/channel_id", Code: "bot_not_in_channel",
			Message: "Invite the bot to the channel: /invite @muster-dev-bot-b"}, "bot_not_in_channel"},
		{destinations.CheckItem{Name: "channel", Pointer: "/channel_id", Code: "channel_archived",
			Message: "The channel is archived."}, "channel_archived"},
		{destinations.CheckItem{Name: "channel", Pointer: "/connection_id", Code: "missing_scope",
			Message: "The bot token lacks the scopes channels:read.", MissingScopes: []string{"channels:read"}},
			"missing_scope"},
	} {
		fd.saveErr = &destinations.CheckFailedError{Items: []destinations.CheckItem{tc.item}}
		a = x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", body)
		errs := problemErrors(t, a)
		if a.status != http.StatusUnprocessableEntity ||
			errs[0]["code"] != "destination_check_failed" || errs[0]["pointer"] != tc.item.Pointer ||
			errs[0]["detail"] != tc.item.Message || errs[0]["check_code"] != tc.checkErr {
			t.Errorf("refused %s = %d %s", tc.checkErr, a.status, a.body)
		}
		scopes, set := errs[0]["missing_scopes"]
		if list, _ := scopes.([]any); set != (len(tc.item.MissingScopes) > 0) ||
			(set && (len(list) != 1 || list[0] != "channels:read")) {
			t.Errorf("refused %s has missing_scopes %v (%t)", tc.checkErr, scopes, set)
		}
	}
	for _, channel := range []string{"D0FAKEDM", "U0MUSTERUSR1", "#alerts"} {
		fd.saveErr = &destinations.FieldError{Pointer: "/channel_id", Code: destinations.CodeInvalidFormat,
			Detail: "A Slack channel id starts with C or G and has upper-case letters and digits, such as C0123456789."}
		a = x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations",
			strings.Replace(body, "C0FAKEALERTS", channel, 1))
		if errs := problemErrors(t, a); a.status != http.StatusUnprocessableEntity ||
			errs[0]["code"] != "invalid_format" || errs[0]["pointer"] != "/channel_id" ||
			fd.saved[len(fd.saved)-1].Slack.ChannelID != channel {
			t.Errorf("%s = %d %s", channel, a.status, a.body)
		}
	}
	fd.saveErr = nil
	if a := x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations",
		strings.Replace(body, `"channel_id":"C0FAKEALERTS",`, "", 1)); a.status != http.StatusBadRequest {
		t.Errorf("without a channel = %d %s", a.status, a.body)
	}
	if _, err := slackDestinationInputOf(gen.DestinationInput{}); err == nil {
		t.Error("a body that is not a Slack Destination")
	}
	fd.check = destinations.CheckResult{Health: destinations.Health{State: "healthy"}, Items: []destinations.CheckItem{
		{Name: "channel", Message: "The bot token lacks the scopes channels:read.", Code: "missing_scope",
			MissingScopes: []string{"channels:read"}}}}
	a = x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/DSAAAAAAAAAAA5/checks", "")
	var res gen.DestinationCheckResult
	decodeInto(t, a, &res)
	if a.status != http.StatusOK || res.Ok || len(res.Checks) != 1 ||
		res.Checks[0].Name != gen.DestinationCheckItemNameChannel ||
		res.Checks[0].Code.MustGet() != gen.NullableDestinationCheckCodeMissingScope ||
		res.Checks[0].MissingScopes == nil || !slices.Equal(*res.Checks[0].MissingScopes, []string{"channels:read"}) {
		t.Errorf("check = %d %s", a.status, a.body)
	}
	fd.check = destinations.CheckResult{OK: true, Health: destinations.Health{State: "healthy"},
		Items: []destinations.CheckItem{{Name: "channel", OK: true}}}
	a = x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/DSAAAAAAAAAAA5/checks", "")
	if a.status != http.StatusOK || strings.Contains(string(a.body), "missing_scopes") {
		t.Errorf("a passing check = %d %s", a.status, a.body)
	}
	sent, answer := `{"channel":"C0FAKEALERTS","text":"🧪 Test message · 🔴 #3 CheckoutLatency"}`, `{"ok":true,"ts":"1.000001"}`
	fd.test = destinations.TestResult{Health: destinations.Health{State: "healthy"}, Steps: []delivery.TestStep{{
		Name: "message", Request: &delivery.TestRequest{Method: http.MethodPost,
			URL:     "https://slack.com/api/chat.postMessage",
			Headers: [][2]string{{"Authorization", "Bearer [redacted]"}}, Body: &sent}, ResponseStatus: 200,
		ResponseBody: &answer, ErrorClass: "none"}}}
	a = x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/DSAAAAAAAAAAA5/tests",
		`{"source":{"kind":"example"}}`)
	var tested gen.DestinationTestResult
	decodeInto(t, a, &tested)
	if a.status != http.StatusOK || len(tested.Steps) != 1 || tested.Steps[0].Name != "message" ||
		tested.Steps[0].ErrorClass != gen.DeliveryErrorClassNone ||
		tested.Steps[0].Request.Url != "https://slack.com/api/chat.postMessage" ||
		tested.Steps[0].ResponseBody.MustGet() != answer {
		t.Errorf("test = %d %s", a.status, a.body)
	}
	body = `{"channel":"C0FAKEALERTS","text":"🔴 #3 CheckoutLatency"}`
	fd.preview = []delivery.PreviewItem{{Name: "message", Format: "json", Text: &body,
		Request: &delivery.TestRequest{Method: http.MethodPost, URL: "https://slack.com/api/chat.postMessage",
			Headers: [][2]string{{"Authorization", "Bearer [redacted]"}}, Body: &body}}}
	a = x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/DSAAAAAAAAAAA5/previews",
		`{"source":{"kind":"example"}}`)
	items, _ = a.json(t)["items"].([]any)
	if a.status != http.StatusOK || len(items) != 1 {
		t.Fatalf("preview = %d %s", a.status, a.body)
	}
	if item := items[0].(map[string]any); item["name"] != "message" || item["format"] != "json" ||
		item["text"] != body || item["request"].(map[string]any)["body"] != body {
		t.Errorf("preview = %d %s", a.status, a.body)
	}
}

// TestWebhookRequestPreviewAPI (C-12.FR-4): a request template's preview has no built-in source and no markup.
func TestWebhookRequestPreviewAPI(t *testing.T) {
	x, _ := newLinksAPI(t)
	fake := &fakeTemplates{}
	x.srv.templates = fake
	a := x.as(t, linksWriter, http.MethodPost, "/api/v1/template-previews",
		`{"kind":"webhook_request","template":"Bearer {{ .Secrets.token }}"}`)
	m := a.json(t)
	if a.status != http.StatusOK || m["valid"] != true || m["source"] != nil || fake.reqs[0].Kind != "webhook_request" ||
		fake.reqs[0].Template != "Bearer {{ .Secrets.token }}" {
		t.Errorf("preview = %d %s", a.status, a.body)
	}
}

// TestTestDestinationAPI is testDestination (C-16.FR-1, FR-2) at the API with destinations:test: each step with its
// masked request, its response and its class, null for what it lacks; the health after the test; a limited step
// still answers 200; the source reaches the domain; an Alert Group of another Route is 422 unknown_id; an unknown
// Destination 404; a body that is not a source 400; without the Permission 403.
func TestTestDestinationAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	ft := x.srv.tokens.(*fakeTokens)
	ft.idents[destinationsTester] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "destinations:test"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 53, Name: "destinations-test"}}
	path := "/api/v1/destinations/" + webhookID + "/tests"
	body, resp := `{"a":"[redacted]"}`, `{"ok":true}`
	fd.test = destinations.TestResult{Health: destinations.Health{State: "healthy"}, Steps: []delivery.TestStep{
		{Name: "event", Request: &delivery.TestRequest{Method: "POST", URL: "https://example.org/hook?k=[redacted]",
			Headers: [][2]string{{"Authorization", "Bearer [redacted]"}}, Body: &body}, ResponseStatus: 200,
			ResponseBody: &resp, Duration: 1500 * time.Millisecond, ErrorClass: "none"},
		{Name: "create", Request: &delivery.TestRequest{Method: "POST", URL: "https://example.org/chat"},
			Extracted: map[string]string{"id": "m1"}, ErrorClass: "limited", Error: "no token"},
		{Name: "press", ErrorClass: "unknown", Error: "The button press did not reach Muster.",
			ErrorCode: delivery.CodePressNotReached}}}
	a := x.as(t, destinationsTester, http.MethodPost, path, `{"source":{"kind":"example"}}`)
	var res gen.DestinationTestResult
	decodeInto(t, a, &res)
	if a.status != http.StatusOK || len(res.Steps) != 3 || res.Health.State != gen.Healthy {
		t.Fatalf("test = %d %s", a.status, a.body)
	}
	ev, cr, press := res.Steps[0], res.Steps[1], res.Steps[2]
	if press.ErrorCode.MustGet() != gen.NullableTestStepErrorCodePressNotReached ||
		press.Error.MustGet() != "The button press did not reach Muster." || !cr.ErrorCode.IsNull() {
		t.Errorf("press %s", a.body)
	}
	if ev.Name != "event" || ev.ErrorClass != gen.DeliveryErrorClassNone || ev.DurationMs != 1500 ||
		ev.ResponseStatus.MustGet() != 200 || ev.ResponseBody.MustGet() != resp || !ev.Error.IsNull() ||
		ev.Request.Url != "https://example.org/hook?k=[redacted]" || ev.Request.Body.MustGet() != body ||
		ev.Request.Headers[0].Value != "Bearer [redacted]" || ev.Extracted != nil {
		t.Errorf("event %s", a.body)
	}
	if cr.ErrorClass != gen.DeliveryErrorClassLimited || cr.Error.MustGet() != "no token" ||
		!cr.ResponseStatus.IsNull() || !cr.ResponseBody.IsNull() || (*cr.Extracted)["id"] != "m1" ||
		!cr.Request.Body.IsNull() {
		t.Errorf("create %s", a.body)
	}
	if fd.sources[0].Kind != "example" || fd.by[0].Transport != audit.TransportAPI {
		t.Errorf("source %+v %+v", fd.sources, fd.by)
	}
	fd.test.Steps[0].Request = nil
	a = x.as(t, destinationsTester, http.MethodPost, path,
		`{"source":{"kind":"alert_group","alert_group_id":"AGAAAAAAAAAA21"}}`)
	if a.status != http.StatusOK || fd.sources[1].AlertGroupID != "AGAAAAAAAAAA21" ||
		strings.Contains(string(a.body), `"request":null`) {
		t.Errorf("alert group = %d %s %+v", a.status, a.body, fd.sources)
	}
	fd.testErr = &destinations.FieldError{Pointer: "/source/alert_group_id", Code: destinations.CodeUnknownID,
		Detail: "No such Alert Group of a Route of this Destination."}
	a = x.as(t, destinationsTester, http.MethodPost, path,
		`{"source":{"kind":"alert_group","alert_group_id":"AGAAAAAAAAAA22"}}`)
	if a.status != http.StatusUnprocessableEntity || problemErrors(t, a)[0]["code"] != "unknown_id" {
		t.Errorf("other route = %d %s", a.status, a.body)
	}
	fd.testErr = nil
	if a := x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/DS000000000000/tests",
		`{"source":{"kind":"example"}}`); a.status != http.StatusNotFound {
		t.Errorf("unknown = %d", a.status)
	}
	if a := x.as(t, destinationsTester, http.MethodPost, path, `{"source":{"kind":"other"}}`); a.status !=
		http.StatusBadRequest {
		t.Errorf("bad kind = %d", a.status)
	}
	if a := x.as(t, destinationsWriter, http.MethodPost, path, `{"source":{"kind":"example"}}`); a.status !=
		http.StatusForbidden {
		t.Errorf("without destinations:test = %d", a.status)
	}
}

// TestTestDestinationLayoutAPI is testDestination with the unsaved layout of the message layout editor (C-16.FR-1 as
// revised for L2, C-38.FR-17, C-38.AC-12) at the API: the layout as routing reads it and its Route reach the domain
// with an Alert Group of another Route for a Destination of each type — Mattermost, Telegram, a Bridge, Slack and an
// outgoing webhook, whose test the domain runs as before; a route_id without a layout, or a null layout, is the saved
// layout's test; the domain's refusals answer 422 at /route_id and at the layout's pointers under /message_layout; a
// block outside the enum is 400 by request validation; a Responder's token, without destinations:test, gets 403 and
// nothing reaches the domain, so nothing is sent.
func TestTestDestinationLayoutAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	ft := x.srv.tokens.(*fakeTokens)
	ft.idents[destinationsTester] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "destinations:test"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 53, Name: "destinations-test"}}
	const responderToken = "mstr_pat_destinations_responder"
	ft.idents[responderToken] = &auth.Identity{Session: auth.Session{User: auth.Principal{ID: 2,
		PublicID: bobPublicID, Name: "Petr", Role: auth.RoleResponder}}, Permissions: []auth.Permission{
		"destinations:read", "routes:read", "alert-groups:read", "alert-groups:write"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 54, Name: "responder"}}
	fd.list = append(fd.list, destinations.Destination{ID: 4, PublicID: "DSAAAAAAAAAAA4", Type: "bridge",
		Name: "alerts-br", Health: destinations.Health{State: "healthy"}, CreatedAt: t0},
		destinations.Destination{ID: 5, PublicID: "DSAAAAAAAAAAA5", Type: "slack", Name: "alerts-sl",
			Health: destinations.Health{State: "healthy"}, CreatedAt: t0})
	fd.test = destinations.TestResult{Health: destinations.Health{State: "healthy"},
		Steps: []delivery.TestStep{{Name: "message", ErrorClass: "none"}}}
	body := func(layout string) string {
		return `{"source":{"kind":"alert_group","alert_group_id":"AGAAAAAAAAAA22"},"route_id":"` + routeID +
			`","message_layout":` + layout + `}`
	}
	want := routing.MessageLayout{Order: []string{"fields", "text", "alerts", "labels"},
		Fields: []routing.LayoutField{{Field: "severity"}, {Field: "started"}, {Field: "firing_total"},
			{Field: "label", Label: "cluster"}}, ShowSummary: true, ShowLabels: true, ShowAlerts: true,
		AlertsListed: 5, ShowLinks: true}
	for _, id := range []string{mattermostID, telegramID, "DSAAAAAAAAAAA4", "DSAAAAAAAAAAA5", webhookID} {
		n := len(fd.sources)
		a := x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/"+id+"/tests", body(testLayout))
		if a.status != http.StatusOK || len(fd.sources) != n+1 {
			t.Fatalf("%s: test = %d %s", id, a.status, a.body)
		}
		src := fd.sources[n]
		if src.Kind != "alert_group" || src.AlertGroupID != "AGAAAAAAAAAA22" || src.RouteID != routeID ||
			src.Layout == nil || !src.Layout.Equal(want) {
			t.Errorf("%s: source %+v", id, src)
		}
	}
	// Without a layout, the saved one: a route_id alone is not read.
	for _, b := range []string{`{"source":{"kind":"example"},"route_id":"` + routeID + `"}`,
		`{"source":{"kind":"example"},"route_id":null,"message_layout":null}`} {
		if a := x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/"+mattermostID+"/tests",
			b); a.status != http.StatusOK || fd.sources[len(fd.sources)-1].Layout != nil ||
			fd.sources[len(fd.sources)-1].RouteID != "" {
			t.Errorf("%s = %d %+v", b, a.status, fd.sources[len(fd.sources)-1])
		}
	}
	// The domain's refusals: the Route required, the layout's own checks, a Route not of the Destination.
	zero := want
	zero.AlertsListed = 0
	for _, c := range []struct {
		err           error
		pointer, code string
	}{
		{&destinations.FieldError{Pointer: "/route_id", Code: destinations.CodeRequired,
			Detail: "An unsaved message_layout needs the route_id of its Route."}, "/route_id", "required"},
		{zero.Validate(), "/message_layout/alerts_listed", "out_of_range"},
		{&destinations.FieldError{Pointer: "/route_id", Code: destinations.CodeUnknownID,
			Detail: "No such Route of this Destination."}, "/route_id", "unknown_id"},
	} {
		fd.testErr = c.err
		a := x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/"+mattermostID+"/tests",
			body(testLayout))
		if a.status != http.StatusUnprocessableEntity || problemErrors(t, a)[0]["pointer"] != c.pointer ||
			problemErrors(t, a)[0]["code"] != c.code {
			t.Errorf("%s = %d %s", c.pointer, a.status, a.body)
		}
	}
	fd.testErr = nil
	n := len(fd.sources)
	if a := x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/"+mattermostID+"/tests",
		body(strings.Replace(testLayout, `"alerts","labels"`, `"alerts","nope"`, 1))); a.status !=
		http.StatusBadRequest || len(fd.sources) != n {
		t.Errorf("a block outside the enum = %d %s", a.status, a.body)
	}
	// C-38.AC-12: a Responder's token gets 403 and nothing reaches the domain.
	if a := x.as(t, responderToken, http.MethodPost, "/api/v1/destinations/"+mattermostID+"/tests",
		body(testLayout)); a.status != http.StatusForbidden || len(fd.sources) != n {
		t.Errorf("a responder = %d %s", a.status, a.body)
	}
}

// TestPreviewDestinationAPI is previewDestination (C-16.FR-4) at the API with destinations:test: each item with its
// format, text and request, null for what it lacks.
func TestPreviewDestinationAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	ft := x.srv.tokens.(*fakeTokens)
	ft.idents[destinationsTester] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "destinations:test"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 53, Name: "destinations-test"}}
	text := "🔴 #1 HighErrorRate"
	fd.preview = []delivery.PreviewItem{{Name: "message", Format: "markdown", Text: &text,
		Request: &delivery.TestRequest{Method: "POST", URL: "http://mm/api/v4/posts"}}, {Name: "update"}}
	path := "/api/v1/destinations/" + mattermostID + "/previews"
	a := x.as(t, destinationsTester, http.MethodPost, path, `{"source":{"kind":"example"}}`)
	var res gen.DestinationPreview
	decodeInto(t, a, &res)
	if a.status != http.StatusOK || len(res.Items) != 2 || res.Items[0].Format.MustGet() != "markdown" ||
		res.Items[0].Text.MustGet() != text || res.Items[0].Request.Url != "http://mm/api/v4/posts" ||
		!res.Items[1].Format.IsNull() || !res.Items[1].Text.IsNull() || res.Items[1].Request != nil {
		t.Fatalf("preview = %d %s", a.status, a.body)
	}
	if a := x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/DS000000000000/previews",
		`{"source":{"kind":"example"}}`); a.status != http.StatusNotFound {
		t.Errorf("unknown = %d", a.status)
	}
	if a := x.as(t, destinationsWriter, http.MethodPost, path, `{"source":{"kind":"example"}}`); a.status !=
		http.StatusForbidden {
		t.Errorf("without destinations:test = %d", a.status)
	}
	srv := x.srv
	for _, call := range []func() error{
		func() error {
			_, err := srv.TestDestination(t.Context(), gen.TestDestinationRequestObject{})
			return err
		},
		func() error {
			_, err := srv.PreviewDestination(t.Context(), gen.PreviewDestinationRequestObject{})
			return err
		},
	} {
		if call() == nil {
			t.Error("a missing body or identity is not refused")
		}
	}
}

// TestDestinationMentionEntriesAPI is C-28.FR-1, FR-2 and FR-5 at the API: a body takes mention_entries, each target
// with the fields of its kind and its events, all seven when omitted, and needs no mentions; a read gives the entries
// with the User or Team they name, whether the Connection can mention them now with the reason, and what they mention
// now, beside the L1 form computed from them; mention_unsupported is a 422 at the entry's target.
func TestDestinationMentionEntriesAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	body := `{"type":"mattermost","name":"alerts","connection_id":"CNAAAAAAAAAAA1","team_id":"team-dev",` +
		`"channel_id":"ch-alerts","limiter":{"limit":5,"per_seconds":1},"mention_entries":[` +
		`{"target":{"kind":"on_call_of_teams_from_label"}},` +
		`{"target":{"kind":"everyone","everyone":"here"},"events":["new_alert_group","storm_started"]},` +
		`{"target":{"kind":"group","group":"payments-team","group_id":"S0FAKEPAYTEAM"}},` +
		`{"target":{"kind":"user","user_id":"SR0000000000AL"}},{"target":{"kind":"team","team_id":"TM0000000000PA"}}]}`
	a := x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", body)
	if a.status != http.StatusCreated {
		t.Fatalf("create = %d %s", a.status, a.body)
	}
	in := fd.saved[0]
	want := []mentions.EntryInput{{Target: mentions.EntryTarget{Kind: mentions.TargetOnCallOfTeamsFromLabel}},
		{Target: mentions.EntryTarget{Kind: mentions.TargetEveryone, Everyone: mentions.EveryoneHere},
			Events: []string{mentions.KindNewAlertGroup, mentions.EventStormStarted}},
		{Target: mentions.EntryTarget{Kind: mentions.TargetGroup, Group: "payments-team", GroupID: "S0FAKEPAYTEAM"}},
		{Target: mentions.EntryTarget{Kind: mentions.TargetUser, UserID: "SR0000000000AL"}},
		{Target: mentions.EntryTarget{Kind: mentions.TargetTeam, TeamID: "TM0000000000PA"}}}
	if in.Mentions != nil || in.MentionEntries == nil || !reflect.DeepEqual(*in.MentionEntries, want) {
		t.Errorf("input %+v %+v", in.Mentions, in.MentionEntries)
	}
	payments := &mentions.TeamRef{PublicID: "TM0000000000PA", Name: "Payments", Slug: "payments"}
	fd.list[0].MentionEntries = []mentions.Entry{
		{EntryInput: mentions.EntryInput{Target: mentions.EntryTarget{Kind: mentions.TargetEveryone,
			Everyone: mentions.EveryoneEveryone}, Events: mentions.Events}, Available: false,
			UnavailableReason: mentions.ReasonMessengerHasNoToken, ResolvesTo: []mentions.Resolution{{Mentions: []mentions.Resolved{}}}},
		{EntryInput: mentions.EntryInput{Target: mentions.EntryTarget{Kind: mentions.TargetUser,
			UserID: "SR0000000000AL"}, Events: []string{mentions.KindAckTimeout}},
			User: &mentions.UserRef{PublicID: "SR0000000000AL", Name: "Alice", Login: "alice"}, Available: true,
			ResolvesTo: []mentions.Resolution{{Mentions: []mentions.Resolved{{Kind: mentions.TargetUser,
				Name: "alice", Linked: true}}}}},
		{EntryInput: mentions.EntryInput{Target: mentions.EntryTarget{Kind: mentions.TargetTeam,
			TeamID: "TM0000000000PA"}, Events: mentions.Events}, Team: payments, Available: true,
			ResolvesTo: []mentions.Resolution{{Team: payments, Mentions: []mentions.Resolved{{Kind: mentions.TargetGroup,
				Name: "payments_team", Linked: true}}}}},
	}
	a = x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/"+mattermostID, "")
	var read gen.MattermostDestination
	decodeInto(t, a, &read)
	if a.status != http.StatusOK || len(read.MentionEntries) != 3 {
		t.Fatalf("read = %d %s", a.status, a.body)
	}
	e0, e1, e2 := read.MentionEntries[0], read.MentionEntries[1], read.MentionEntries[2]
	if e0.Available || e0.UnavailableReason.MustGet() != gen.MentionUnavailableReason(mentions.ReasonMessengerHasNoToken) ||
		*e0.Target.Everyone != "everyone" || len(e0.Events) != 7 || !e0.ResolvesTo[0].Team.IsNull() {
		t.Errorf("everyone %s", a.body)
	}
	if e1.Target.User == nil || e1.Target.User.Name != "Alice" || e1.ResolvesTo[0].Mentions[0].Name != "alice" ||
		!e1.UnavailableReason.IsNull() || *e1.Target.UserId != "SR0000000000AL" {
		t.Errorf("user %s", a.body)
	}
	if e2.Target.Team == nil || e2.Target.Team.Slug != "payments" || e2.ResolvesTo[0].Team.MustGet().Slug !=
		"payments" || e2.ResolvesTo[0].Mentions[0].Kind != gen.MentionResolvedKindGroup {
		t.Errorf("team %s", a.body)
	}
	if read.Mentions.AckTimeout.UserIds[0] != "SR0000000000AL" || read.Mentions.NewAlertGroup.Everyone != "none" {
		t.Errorf("the L1 form %+v", read.Mentions)
	}
	fd.saveErr = &mentions.FieldError{Pointer: "/mention_entries/1/target", Code: mentions.CodeMentionUnsupported,
		Detail: "Telegram cannot mention everyone or groups."}
	if errs := problemErrors(t, x.as(t, destinationsWriter, http.MethodPost, "/api/v1/destinations", body)); len(errs) !=
		1 || errs[0]["code"] != "mention_unsupported" || errs[0]["pointer"] != "/mention_entries/1/target" {
		t.Errorf("unsupported = %v", errs)
	}
}

// TestDestinationCheckGroupPeopleAPI is the item discussion_group_members of a Telegram Destination's check at the API
// (C-27.FR-8): it passes and names in absent_users the people the check saw outside the discussion group, an empty
// list when there are none, and the other items have no absent_users.
func TestDestinationCheckGroupPeopleAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	ft := x.srv.tokens.(*fakeTokens)
	ft.idents[destinationsTester] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "destinations:test"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 53, Name: "destinations-test"}}
	for _, absent := range [][]destinations.UserRef{
		{{PublicID: "SRAAAAAAAAAAB0", Name: "Bob", Login: "bob", Deactivated: true}}, {}} {
		fd.check = destinations.CheckResult{OK: true, Health: destinations.Health{State: "healthy"},
			Items: []destinations.CheckItem{{Name: "bot_rights_group", OK: true},
				{Name: "discussion_group_members", OK: true, AbsentUsers: absent}}}
		a := x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/DSAAAAAAAAAAA2/checks", "")
		var res gen.DestinationCheckResult
		decodeInto(t, a, &res)
		if a.status != http.StatusOK || !res.Ok || len(res.Checks) != 2 || res.Checks[0].AbsentUsers != nil ||
			res.Checks[1].Name != gen.DestinationCheckItemNameDiscussionGroupMembers || !res.Checks[1].Ok ||
			res.Checks[1].AbsentUsers == nil || len(*res.Checks[1].AbsentUsers) != len(absent) {
			t.Fatalf("check = %d %s", a.status, a.body)
		}
		if len(absent) == 1 {
			u := (*res.Checks[1].AbsentUsers)[0]
			if u.Id != "SRAAAAAAAAAAB0" || u.Name != "Bob" || u.Login == nil || *u.Login != "bob" || !u.Deactivated {
				t.Errorf("absent %+v", u)
			}
		}
	}
}

// TestMentionNotDeliveredReasons pins every reason a Mention is recorded as not delivered with (C-28.FR-3) to
// MentionNotDeliveredReason of the spec, so that the code and the spec cannot drift apart.
func TestMentionNotDeliveredReasons(t *testing.T) {
	for _, r := range []string{mentions.ReasonNoAccountLink, mentions.ReasonBridgeCannotMentionPeople,
		mentions.ReasonMessageTooLong} {
		if !gen.MentionNotDeliveredReason(r).Valid() {
			t.Errorf("%q is not a MentionNotDeliveredReason of the spec", r)
		}
	}
}

// TestDestinationMentionWarningsAPI is C-28.FR-3 and AC-4 at the API: every Destination read carries mention_warnings
// — a list and a read of one, empty when there are none — each with the person, the entry as it is on the Destination
// now with its position and target, the messenger, the reason and since when.
func TestDestinationMentionWarningsAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	onCall := mentions.Entry{EntryInput: mentions.EntryInput{Target: mentions.EntryTarget{
		Kind: mentions.TargetOnCallOfTeamsFromLabel}, Events: mentions.Events}, Available: true,
		ResolvesTo: []mentions.Resolution{}}
	fd.list[0].MentionEntries = []mentions.Entry{onCall}
	fd.list[0].MentionWarnings = []destinations.MentionWarning{{
		User:  mentions.UserRef{ID: 2, PublicID: "SR0000000000BB", Name: "Bob", Login: "bob"},
		Entry: onCall, Messenger: destinations.TypeMattermost, Reason: mentions.ReasonNoAccountLink,
		Since: t0.Add(-time.Hour)}, {
		// A Team mention that a bridge's Mention line left out (#626) names the group and no person.
		Mention: mentions.Mention{Kind: mentions.TargetGroup, Name: "payments_team"}, Entry: onCall,
		Messenger: destinations.TypeMattermost, Reason: mentions.ReasonMessageTooLong, Since: t0}}
	a := x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations/"+mattermostID, "")
	var read gen.MattermostDestination
	decodeInto(t, a, &read)
	if a.status != http.StatusOK || len(read.MentionWarnings) != 2 {
		t.Fatalf("read = %d %s", a.status, a.body)
	}
	w := read.MentionWarnings[0]
	if w.User == nil || w.User.Id != "SR0000000000BB" || w.User.Name != "Bob" || *w.User.Login != "bob" ||
		w.User.Deactivated || w.Mention != nil ||
		w.Entry.Position != 0 || w.Entry.Target.Kind != gen.MentionTargetKindOnCallOfTeamsFromLabel ||
		w.Messenger != gen.ConnectionTypeMattermost || w.Reason != gen.MentionNotDeliveredReasonNoAccountLink ||
		!w.Since.Equal(t0.Add(-time.Hour)) {
		t.Errorf("warning %s", a.body)
	}
	if g := read.MentionWarnings[1]; g.User != nil || g.Mention == nil || g.Mention.Kind != gen.NamedMentionKindGroup ||
		g.Mention.Name != "payments_team" || g.Reason != gen.MentionNotDeliveredReasonMessageTooLong {
		t.Errorf("group warning %s", a.body)
	}
	a = x.as(t, destinationsReader, http.MethodGet, "/api/v1/destinations", "")
	var page struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(a.body, &page); err != nil || a.status != http.StatusOK {
		t.Fatalf("list = %d %s", a.status, a.body)
	}
	for i, item := range page.Items {
		ws, ok := item["mention_warnings"].([]any)
		if !ok || len(ws) != map[int]int{0: 2}[i] {
			t.Errorf("item %d: mention_warnings %v", i, item["mention_warnings"])
		}
	}
}

// fakeTestRuns are the step-by-step tests the API reaches: each call is recorded and answered as scripted.
type fakeTestRuns struct {
	run   destinations.TestRun
	step  destinations.TestRunStep
	err   error
	calls []string
	by    []destinations.Requester
	srcs  []destinations.Source
	sev   []string
}

func (f *fakeTestRuns) Create(_ context.Context, r destinations.Requester, id string, src destinations.Source,
	severity string) (destinations.TestRun, error) {
	f.calls, f.by, f.srcs, f.sev = append(f.calls, "create "+id), append(f.by, r), append(f.srcs, src),
		append(f.sev, severity)
	return f.run, f.err
}

func (f *fakeTestRuns) Step(_ context.Context, r destinations.Requester, id, run string) (destinations.TestRunStep,
	error) {
	f.calls, f.by = append(f.calls, "step "+id+" "+run), append(f.by, r)
	return f.step, f.err
}

func (f *fakeTestRuns) Get(_ context.Context, id, run string) (destinations.TestRun, error) {
	f.calls = append(f.calls, "get "+id+" "+run)
	return f.run, f.err
}

func (f *fakeTestRuns) End(_ context.Context, id, run string) error {
	f.calls = append(f.calls, "end "+id+" "+run)
	return f.err
}

// The tokens of a Responder and a Viewer, who have no destinations:test, and of an Admin Service account.
const (
	runsResponder = "mstr_pat_runs_responder"
	runsViewer    = "mstr_pat_runs_viewer"
	runsService   = "mstr_sat_runs_admin"
)

// TestDestinationTestRunsAPI is C-42.FR-1 to FR-5 and FR-10 at the API: the four operations with destinations:test —
// a run with its source, Severity level, steps, the next step, its presses and its times; a step with its masked
// requests, whom it would mention with the reasons, null for a Quiet step, and its buttons; 201 for the creations and
// 204 for the end; a Service account's token reaches the domain as itself; a type without a Stepper is 501, an ended
// or unknown run 404; a Responder and a Viewer get 403 on each operation and a request without authentication 401.
func TestDestinationTestRunsAPI(t *testing.T) {
	x, _, _ := newDestinationsAPI(t)
	ft := x.srv.tokens.(*fakeTokens)
	ft.idents[destinationsTester] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "destinations:test"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 53, Name: "destinations-test"}}
	ft.idents[runsResponder] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "alert-groups:read", "alert-groups:acknowledge"},
		Transport:   audit.TransportAPI, Token: &auth.Token{ID: 54, Name: "responder"}}
	ft.idents[runsViewer] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 55, Name: "viewer"}}
	ft.idents[runsService] = &auth.Identity{Permissions: []auth.Permission{"destinations:read", "destinations:test"},
		Transport: audit.TransportAPI, Token: &auth.Token{ID: 56, Name: "ci",
			ServiceAccount: &auth.Principal{ID: 3, PublicID: saPublicID, Name: "terraform", Role: "admin"}}}
	fr := &fakeTestRuns{}
	x.srv.testRuns = fr
	body := `{"text":"[redacted]"}`
	created := destinations.TestRunStep{Name: messages.StepCreated, MadeAt: t0,
		Requests: []delivery.TestStep{{Name: delivery.RequestMessage, Request: &delivery.TestRequest{Method: "POST",
			URL: "https://mm.example.org/api/v4/posts", Headers: [][2]string{{"Authorization", "Bearer [redacted]"}},
			Body: &body}, ResponseStatus: 201, ErrorClass: delivery.ClassNone}},
		WouldMention: &destinations.WouldMention{Entries: []destinations.WouldMentionEntry{
			{Kind: destinations.WouldGroup, Name: "devops"},
			{Kind: destinations.WouldOnCall, Name: "ivan", Team: "devops"},
			{Kind: destinations.WouldUser, Name: "olga", Reason: destinations.ReasonNoAccountLink}}},
		Buttons: []delivery.StepButton{{Message: delivery.ButtonOnRoot, Command: "acknowledge", Label: "Ack"}}}
	fr.run = destinations.TestRun{PublicID: "DTAAAAAAAAAAA1", Source: destinations.Source{Kind: "alert_group",
		AlertGroupID: groupID}, SeverityLevel: "critical", Steps: []destinations.TestRunStep{created},
		NextStep: messages.StepNewAlert, CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}
	base := "/api/v1/destinations/" + mattermostID + "/test-runs"

	a := x.as(t, destinationsTester, http.MethodPost, base,
		`{"source":{"kind":"alert_group","alert_group_id":"`+groupID+`"},"severity_level":"critical"}`)
	var run gen.DestinationTestRun
	decodeInto(t, a, &run)
	if a.status != http.StatusCreated || run.Id != "DTAAAAAAAAAAA1" || run.SeverityLevel != gen.SeverityLevelCritical ||
		run.Source.AlertGroupId.MustGet() != groupID || run.NextStep != gen.TestRunStepNameNewAlert ||
		len(run.Presses) != 0 || !run.ExpiresAt.Equal(t0.Add(time.Hour)) || len(run.Steps) != 1 {
		t.Fatalf("create = %d %s", a.status, a.body)
	}
	st := run.Steps[0]
	w := st.WouldMention.MustGet()
	if st.Name != gen.TestRunStepNameCreated || st.Requests[0].Name != gen.TestRunRequestName("message") ||
		st.Requests[0].Request.Headers[0].Value != "Bearer [redacted]" || len(w.Entries) != 3 ||
		w.Entries[0].Name != "devops" || !w.Entries[0].Team.IsNull() || !w.Entries[0].Reason.IsNull() ||
		w.Entries[1].Team.MustGet() != "devops" || w.Entries[2].Reason.MustGet() != gen.WouldMentionReason(
		"no_account_link") || st.Buttons[0].Message != gen.TestMessageButtonMessage("root") ||
		st.Buttons[0].Label != "Ack" {
		t.Errorf("step %s", a.body)
	}
	if fr.srcs[0].AlertGroupID != groupID || fr.sev[0] != "critical" || fr.by[0].Actor.Kind != audit.ActorUser {
		t.Errorf("reached %+v %v %+v", fr.srcs, fr.sev, fr.by)
	}
	// The Severity level is the source's when it is left out; a Service account's token is the Service account.
	if a := x.as(t, runsService, http.MethodPost, base, `{"source":{"kind":"example"}}`); a.status !=
		http.StatusCreated || fr.sev[1] != "" || fr.by[1].Actor.Kind != audit.ActorServiceAccount {
		t.Errorf("service account = %d %s, %+v", a.status, a.body, fr.by[1])
	}
	fr.step = destinations.TestRunStep{Name: messages.StepAcknowledge, MadeAt: t0, Buttons: []delivery.StepButton{},
		Requests: []delivery.TestStep{{Name: delivery.RequestUpdate, ErrorClass: delivery.ClassLimited,
			Error: "no token"}}}
	a = x.as(t, destinationsTester, http.MethodPost, base+"/DTAAAAAAAAAAA1/steps", "")
	var step gen.DestinationTestStepResult
	decodeInto(t, a, &step)
	if a.status != http.StatusCreated || step.Name != gen.TestRunStepNameAcknowledge || !step.WouldMention.IsNull() ||
		step.Requests[0].ErrorClass != gen.DeliveryErrorClassLimited || len(step.Buttons) != 0 {
		t.Errorf("step = %d %s", a.status, a.body)
	}
	// The read lists the presses that reached Muster (C-42.FR-5): a person without an Account link by the name the
	// messenger gives them, with no User, and a linked one with their User; the bot's own press shows as a request of
	// the first step, with why it did not reach Muster.
	fr.run.Presses = []destinations.TestRunPress{{Person: "muster-bot", Action: "acknowledge", Step: "created",
		PressedAt: t0}, {Person: "anna", User: &destinations.UserRef{PublicID: "SR0000000000AN", Name: "Anna",
		Login: "anna"}, Action: "still_on_it", Step: "reminder", PressedAt: t0.Add(time.Minute)}}
	fr.run.Steps[0].Requests = append(slices.Clone(created.Requests), delivery.TestStep{Name: delivery.RequestPress,
		ErrorClass: "unknown", Error: "The button press did not reach Muster.", ErrorCode: delivery.CodePressNotReached})
	a = x.as(t, destinationsTester, http.MethodGet, base+"/DTAAAAAAAAAAA1", "")
	run = gen.DestinationTestRun{}
	decodeInto(t, a, &run)
	if a.status != http.StatusOK || !strings.Contains(string(a.body), `"next_step":"new_alert"`) ||
		len(run.Presses) != 2 || run.Presses[0].Person != "muster-bot" || !run.Presses[0].User.IsNull() ||
		run.Presses[0].Action != gen.DestinationTestPressActionAcknowledge ||
		run.Presses[0].Step != gen.TestRunStepNameCreated || !run.Presses[0].PressedAt.Equal(t0) ||
		run.Presses[1].User.MustGet() != (gen.EntityRef{Id: "SR0000000000AN", Name: "Anna"}) ||
		run.Presses[1].Action != gen.DestinationTestPressActionStillOnIt ||
		run.Presses[1].Step != gen.TestRunStepNameReminder {
		t.Errorf("read = %d %s", a.status, a.body)
	}
	if r := run.Steps[0].Requests; len(r) != 2 || r[1].Name != gen.TestRunRequestNamePress ||
		r[1].ErrorCode.MustGet() != gen.NullableTestStepErrorCodePressNotReached || !r[0].ErrorCode.IsNull() {
		t.Errorf("the bot's press %s", a.body)
	}
	if a := x.as(t, destinationsTester, http.MethodDelete, base+"/DTAAAAAAAAAAA1", ""); a.status !=
		http.StatusNoContent {
		t.Errorf("end = %d %s", a.status, a.body)
	}
	want := []string{"create " + mattermostID, "create " + mattermostID, "step " + mattermostID + " DTAAAAAAAAAAA1",
		"get " + mattermostID + " DTAAAAAAAAAAA1", "end " + mattermostID + " DTAAAAAAAAAAA1"}
	if !slices.Equal(fr.calls, want) {
		t.Errorf("calls %v", fr.calls)
	}
	// An outgoing webhook's step names its requests as the webhook does and shows the values "create" extracted; what
	// its Stepper keeps for the next step never shows.
	fr.step = destinations.TestRunStep{Name: messages.StepCreated, MadeAt: t0, Buttons: []delivery.StepButton{},
		Requests: []delivery.TestStep{{Name: delivery.RequestEvent, ErrorClass: delivery.ClassNone},
			{Name: delivery.RequestCreate, ErrorClass: delivery.ClassNone, Extracted: map[string]string{"id": "m1"}}},
		State: json.RawMessage(`{"values":{"id":"kept-value"}}`)}
	a = x.as(t, destinationsTester, http.MethodPost, base+"/DTAAAAAAAAAAA1/steps", "")
	step = gen.DestinationTestStepResult{}
	decodeInto(t, a, &step)
	if a.status != http.StatusCreated || len(step.Requests) != 2 ||
		step.Requests[0].Name != gen.TestRunRequestName("event") || step.Requests[0].Extracted != nil ||
		step.Requests[1].Name != gen.TestRunRequestName("create") || step.Requests[1].Extracted == nil ||
		(*step.Requests[1].Extracted)["id"] != "m1" || strings.Contains(string(a.body), "kept-value") ||
		strings.Contains(string(a.body), `"state"`) {
		t.Errorf("a webhook step = %d %s", a.status, a.body)
	}
	// A type without a Stepper is 501; an ended run is 404, on every operation.
	fr.err = destinations.ErrNoTester
	for _, c := range []struct{ method, path, body string }{{http.MethodPost, base, `{"source":{"kind":"example"}}`},
		{http.MethodPost, base + "/DTAAAAAAAAAAA1/steps", ""}} {
		if a := x.as(t, destinationsTester, c.method, c.path, c.body); a.status != http.StatusNotImplemented {
			t.Errorf("%s %s without a stepper = %d", c.method, c.path, a.status)
		}
	}
	// A step while another call makes one is 409 test_step_in_progress.
	fr.err = fmt.Errorf("step: %w", destinations.ErrRunBusy)
	if a := x.as(t, destinationsTester, http.MethodPost, base+"/DTAAAAAAAAAAA1/steps", ""); a.status !=
		http.StatusConflict || !strings.Contains(string(a.body), `"code":"test_step_in_progress"`) {
		t.Errorf("a step in progress = %d %s", a.status, a.body)
	}
	fr.err = destinations.ErrRunNotFound
	ops := []struct{ method, path, body string }{{http.MethodPost, base, `{"source":{"kind":"example"}}`},
		{http.MethodGet, base + "/DTAAAAAAAAAAA1", ""}, {http.MethodDelete, base + "/DTAAAAAAAAAAA1", ""},
		{http.MethodPost, base + "/DTAAAAAAAAAAA1/steps", ""}}
	for _, c := range ops {
		if a := x.as(t, destinationsTester, c.method, c.path, c.body); a.status != http.StatusNotFound {
			t.Errorf("%s %s of an ended run = %d", c.method, c.path, a.status)
		}
	}
	fr.err = &destinations.FieldError{Pointer: "/severity_level", Code: destinations.CodeInvalidFormat,
		Detail: "The Severity level is critical, warning or info."}
	if a := x.as(t, destinationsTester, http.MethodPost, base, `{"source":{"kind":"example"}}`); a.status !=
		http.StatusUnprocessableEntity {
		t.Errorf("a refused severity = %d %s", a.status, a.body)
	}
	if a := x.as(t, destinationsTester, http.MethodPost, base, ""); a.status != http.StatusBadRequest {
		t.Errorf("no body = %d", a.status)
	}
	fr.err, fr.calls = nil, nil
	for _, c := range ops {
		for _, token := range []string{runsResponder, runsViewer} {
			if a := x.as(t, token, c.method, c.path, c.body); a.status != http.StatusForbidden {
				t.Errorf("%s %s by %s = %d", c.method, c.path, token, a.status)
			}
		}
		if a := x.call(t, c.method, c.path, c.body); a.status != http.StatusUnauthorized {
			t.Errorf("%s %s without authentication = %d", c.method, c.path, a.status)
		}
	}
	if len(fr.calls) != 0 {
		t.Errorf("a refused request reached the domain: %v", fr.calls)
	}
}

// fakeChainPlays are the plays the API reaches: each play is recorded and answered with the timeline or err, each ask
// for offers recorded and answered with the offers or err.
type fakeChainPlays struct {
	play   escalation.Play
	err    error
	ins    []escalation.PlayInput
	offers []escalation.PlayOffer
	asked  []escalation.OffersInput
}

func (f *fakeChainPlays) Play(ctx context.Context, in escalation.PlayInput) (escalation.Play, error) {
	var err error
	in.Level, in.Route, err = in.Source(ctx, nil)
	if err != nil {
		return escalation.Play{}, err
	}
	f.ins = append(f.ins, in)
	return f.play, f.err
}

func (f *fakeChainPlays) Offers(ctx context.Context, in escalation.OffersInput) (escalation.PlayOffers, error) {
	var err error
	in.Level, in.Route, err = in.Source(ctx, nil)
	if err != nil {
		return escalation.PlayOffers{}, err
	}
	f.asked = append(f.asked, in)
	return escalation.PlayOffers{Level: in.Level, Items: f.offers}, f.err
}

// TestDestinationChainPlayOffersAPI is C-42.FR-7, FR-10 and C-42.AC-8 at the API: listDestinationChainPlayOffers with
// destinations:test takes the source flattened into the query and the Severity level, resolves them as a play does,
// and answers the chains offered with their origins and Destinations and the Severity level they are for, the
// source's without one; a refused source or Severity level is 422 at its query parameter, a query that is not one
// 400, an unknown Destination 404; a Responder and a Viewer get 403 and a request without authentication 401, none
// of them reaching the domain.
func TestDestinationChainPlayOffersAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	ft := x.srv.tokens.(*fakeTokens)
	ft.idents[destinationsTester] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "destinations:test"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 53, Name: "destinations-test"}}
	ft.idents[runsResponder] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "alert-groups:read", "alert-groups:acknowledge"},
		Transport:   audit.TransportAPI, Token: &auth.Token{ID: 54, Name: "responder"}}
	ft.idents[runsViewer] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 55, Name: "viewer"}}
	critical := escalation.PlayDestination{PublicID: mattermostID, Name: "infra-critical", Type: "mattermost"}
	fp := &fakeChainPlays{offers: []escalation.PlayOffer{
		{Chain: escalation.PlayChainRef{PublicID: "EC0000000000DV", Name: "devops"},
			Origin: escalation.PlayOrigin{Kind: escalation.OriginRoute, PublicID: "RT0000000000RA",
				Name: "Infrastructure"}, Destinations: []escalation.PlayDestination{critical,
				{PublicID: "DS0000000000NT", Name: "infra-notice", Type: "telegram"}}},
		{Chain: escalation.PlayChainRef{PublicID: "EC0000000000PA", Name: "payments"},
			Origin:       escalation.PlayOrigin{Kind: escalation.OriginTeam, PublicID: "TM0000000000PA", Name: "payments"},
			Destinations: []escalation.PlayDestination{critical}}}}
	x.srv.chainPlays = fp
	base := "/api/v1/destinations/" + mattermostID + "/chain-play-offers"
	a := x.as(t, destinationsTester, http.MethodGet, base+"?source_kind=alert_group&source_alert_group_id="+groupID+
		"&severity_level=critical", "")
	var o gen.ChainPlayOffers
	decodeInto(t, a, &o)
	if a.status != http.StatusOK || o.SeverityLevel != gen.SeverityLevelCritical || len(o.Items) != 2 {
		t.Fatalf("offers = %d %s", a.status, a.body)
	}
	devops, payments := o.Items[0], o.Items[1]
	if devops.Chain != (gen.EntityRef{Id: "EC0000000000DV", Name: "devops"}) ||
		devops.Origin != (gen.ChainPlayOrigin{Kind: gen.ChainPlayOriginKindRoute, Id: "RT0000000000RA",
			Name: "Infrastructure"}) || len(devops.Destinations) != 2 ||
		devops.Destinations[0] != (gen.ChainPlayDestination{Id: mattermostID, Name: "infra-critical",
			Type: gen.DestinationTypeMattermost}) || devops.Destinations[1].Type != gen.DestinationTypeTelegram ||
		payments.Origin.Kind != gen.ChainPlayOriginKindTeam || payments.Origin.Id != "TM0000000000PA" ||
		len(payments.Destinations) != 1 {
		t.Errorf("offers %s", a.body)
	}
	src := fd.sources[len(fd.sources)-1]
	if src.Kind != "alert_group" || src.AlertGroupID != groupID || len(fp.asked) != 1 ||
		fp.asked[0].Destination != mattermostID || fp.asked[0].Level != "critical" || fp.asked[0].Route != "RT0000000000RA" {
		t.Errorf("reached %+v from %+v", fp.asked, src)
	}
	// Without a Severity level, the source's; no chain offered is an empty list. Nothing is played.
	fp.offers = nil
	a = x.as(t, destinationsTester, http.MethodGet, base+"?source_kind=example", "")
	if src := fd.sources[len(fd.sources)-1]; a.status != http.StatusOK || src.Kind != "example" ||
		src.AlertGroupID != "" || fp.asked[1].Level != "warning" ||
		!strings.Contains(string(a.body), `"severity_level":"warning"`) ||
		!strings.Contains(string(a.body), `"items":[]`) || len(fp.ins) != 0 {
		t.Errorf("defaults = %d %s %+v", a.status, a.body, fp.asked)
	}
	asked := len(fp.asked)
	for _, q := range []string{"", "?source_kind=nope", "?source_kind=example&severity_level=major"} {
		if a := x.as(t, destinationsTester, http.MethodGet, base+q, ""); a.status != http.StatusBadRequest {
			t.Errorf("%q = %d %s", q, a.status, a.body)
		}
	}
	for pointer, query := range map[string]string{"/source/alert_group_id": "/query/source_alert_group_id",
		"/source/kind": "/query/source_kind", "/severity_level": "/query/severity_level", "/route_id": "/route_id"} {
		fd.testErr = &destinations.FieldError{Pointer: pointer, Code: destinations.CodeRequired, Detail: "Refused."}
		a := x.as(t, destinationsTester, http.MethodGet, base+"?source_kind=alert_group", "")
		if a.status != http.StatusUnprocessableEntity || !strings.Contains(string(a.body), `"pointer":"`+query+`"`) ||
			!strings.Contains(string(a.body), `"code":"required"`) {
			t.Errorf("%s refused = %d %s", pointer, a.status, a.body)
		}
	}
	fd.testErr = nil
	if a := x.as(t, destinationsTester, http.MethodGet, "/api/v1/destinations/DSAAAAAAAAAAZZ/chain-play-offers"+
		"?source_kind=example", ""); a.status != http.StatusNotFound {
		t.Errorf("an unknown destination = %d %s", a.status, a.body)
	}
	for _, token := range []string{runsResponder, runsViewer} {
		if a := x.as(t, token, http.MethodGet, base+"?source_kind=example", ""); a.status != http.StatusForbidden {
			t.Errorf("by %s = %d", token, a.status)
		}
	}
	if a := x.call(t, http.MethodGet, base+"?source_kind=example", ""); a.status != http.StatusUnauthorized {
		t.Errorf("without authentication = %d", a.status)
	}
	if len(fp.asked) != asked {
		t.Errorf("a refused request reached the offers: %+v", fp.asked[asked:])
	}
	fp.err = errors.New("boom")
	if a := x.as(t, destinationsTester, http.MethodGet, base+"?source_kind=example", ""); a.status !=
		http.StatusInternalServerError {
		t.Errorf("a failed read = %d %s", a.status, a.body)
	}
}

// TestDestinationChainPlaysAPI is C-42.FR-8 to FR-10 and C-42.AC-8 at the API: createDestinationChainPlay with
// destinations:test takes the source, the Severity level, the plays with their origins and the start, and answers
// the timeline — each moment's offset and entries with their kind, chain, step, importance, target, Destinations,
// person, action, gateway, reason and count, null where the kind has none — and when the Alert Group would be
// Unclaimed; a start that is not a time is 400, a refused play 422 at its pointer, an unknown Destination 404; a
// Responder and a Viewer get 403 and a request without authentication 401, none of them reaching the domain; playing
// writes no Audit log entry.
func TestDestinationChainPlaysAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	ft := x.srv.tokens.(*fakeTokens)
	ft.idents[destinationsTester] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "destinations:test"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 53, Name: "destinations-test"}}
	ft.idents[runsResponder] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read", "alert-groups:read", "alert-groups:acknowledge"},
		Transport:   audit.TransportAPI, Token: &auth.Token{ID: 54, Name: "responder"}}
	ft.idents[runsViewer] = &auth.Identity{Session: ft.idents[fullToken].Session,
		Permissions: []auth.Permission{"destinations:read"}, Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 55, Name: "viewer"}}
	fp := &fakeChainPlays{}
	x.srv.chainPlays = fp
	chain := escalation.PlayChainRef{PublicID: "EC0000000000DV", Name: "devops"}
	ivan := escalation.UserRef{PublicID: "SR0000000000AV", Name: "Ivan", Login: "ivan", Status: "active"}
	dest := escalation.PlayDestination{PublicID: mattermostID, Name: "infra-critical", Type: "mattermost"}
	unclaimed := t0.Add(10 * time.Minute)
	fp.play = escalation.Play{Start: t0, UnclaimedAt: &unclaimed, Moments: []escalation.PlayMoment{
		{At: t0, Entries: []escalation.PlayEntry{
			{Kind: escalation.PlayPage, Chain: chain, Step: 1, Importance: "normal", Target: &escalation.PlayTarget{
				Kind: escalation.TargetOnCall, Schedule: &escalation.ScheduleRef{PublicID: "SC0000000000MA",
					Name: "Main", Team: escalation.TeamRef{PublicID: "TM0000000000DV", Name: "devops",
						Slug: "devops"}}, People: []escalation.UserRef{ivan}},
				Destinations: []escalation.PlayDestination{dest}},
			{Kind: escalation.PlaySkipped, Chain: chain, Step: 2, Reason: "outside_working_hours"},
			{Kind: escalation.PlayPage, Chain: chain, Step: 3, Target: &escalation.PlayTarget{
				Kind: escalation.TargetTeam, Team: &escalation.TeamRef{PublicID: "TM0000000000DV", Name: "devops",
					Slug: "devops"}}},
			{Kind: escalation.PlayPage, Chain: chain, Step: 4, Target: &escalation.PlayTarget{
				Kind: escalation.TargetEveryone, Everyone: "here"}},
			{Kind: escalation.PlayRepeats, Chain: chain, Step: 5, Count: 2}}},
		{At: t0.Add(15 * time.Minute), Offset: 15 * time.Minute, Entries: []escalation.PlayEntry{
			{Kind: escalation.PlayCall, Chain: chain, Step: 1, Importance: "important", Person: &ivan,
				Action: escalation.ActionCall, Gateway: &escalation.GatewayRef{PublicID: "CN0000000000G1",
					Name: "Phone", Live: true}},
			{Kind: escalation.PlayNotReached, Chain: chain, Step: 1, Person: &escalation.UserRef{
				PublicID: "SR0000000000PE", Name: "deleted-user", Login: "deleted-user", Status: "deleted"},
				Reason: "no_account_link"}}}}}
	base := "/api/v1/destinations/" + mattermostID + "/chain-plays"
	body := `{"source":{"kind":"alert_group","alert_group_id":"` + groupID + `"},"severity_level":"critical",` +
		`"start":"2026-11-28T03:00:00+01:00","plays":[{"chain_id":"EC0000000000DV","route_id":"RT0000000000RA"},` +
		`{"chain_id":"EC0000000000PA","team_id":"TM0000000000PA"}]}`
	a := x.as(t, destinationsTester, http.MethodPost, base, body)
	var p gen.ChainPlay
	decodeInto(t, a, &p)
	if a.status != http.StatusOK || !p.Start.Equal(t0) || !p.UnclaimedAt.MustGet().Equal(unclaimed) ||
		p.RepeatsWithoutEnd || len(p.Moments) != 2 || p.Moments[1].OffsetSeconds != 900 ||
		len(p.Moments[0].Entries) != 5 {
		t.Fatalf("play = %d %s", a.status, a.body)
	}
	in, src := fp.ins[0], fd.sources[len(fd.sources)-1]
	if src.Kind != "alert_group" || src.AlertGroupID != groupID || in.Level != "critical" ||
		in.Route != "RT0000000000RA" || !in.Start.Equal(time.Date(2026, 11, 28, 2, 0, 0, 0, time.UTC)) ||
		!slices.Equal(in.Plays, []escalation.PlayChain{{Chain: "EC0000000000DV", Route: "RT0000000000RA"},
			{Chain: "EC0000000000PA", Team: "TM0000000000PA"}}) {
		t.Errorf("reached %+v from %+v", in, src)
	}
	page := p.Moments[0].Entries[0]
	target := page.Target.MustGet()
	if page.Kind != gen.ChainPlayEntryKindPage || page.Chain != (gen.EntityRef{Id: "EC0000000000DV", Name: "devops"}) ||
		page.Step != 1 || page.Importance.MustGet() != gen.PageImportanceNormal || target.Kind != "on_call" ||
		target.Schedule.MustGet().Team.Name != "devops" || target.People[0].Id != "SR0000000000AV" ||
		*target.People[0].Login != "ivan" || !target.Team.IsNull() || !target.Everyone.IsNull() ||
		page.Destinations[0] != (gen.ChainPlayDestination{Id: mattermostID, Name: "infra-critical",
			Type: gen.DestinationTypeMattermost}) || !page.Person.IsNull() || !page.Action.IsNull() ||
		!page.Gateway.IsNull() || !page.Reason.IsNull() || !page.Count.IsNull() {
		t.Errorf("page %s", a.body)
	}
	e := p.Moments[0].Entries
	if e[1].Reason.MustGet() != "outside_working_hours" || len(e[1].Destinations) != 0 || !e[1].Target.IsNull() ||
		e[2].Target.MustGet().Team.MustGet().Slug != "devops" || e[3].Target.MustGet().Everyone.MustGet() != "here" ||
		e[4].Kind != gen.ChainPlayEntryKindRepeats || e[4].Count.MustGet() != 2 {
		t.Errorf("entries %s", a.body)
	}
	call, missed := p.Moments[1].Entries[0], p.Moments[1].Entries[1]
	if call.Action.MustGet() != gen.ChainPlayEntryActionCall || call.Gateway.MustGet().Name != "Phone" ||
		call.Person.MustGet().Deactivated || !missed.Person.MustGet().Deactivated ||
		missed.Reason.MustGet() != "no_account_link" {
		t.Errorf("later %s", a.body)
	}
	// A play without a start, nor a Severity level, leaves them to the domain; no chain played reads null.
	fp.play = escalation.Play{Start: t0, Moments: []escalation.PlayMoment{}}
	a = x.as(t, destinationsTester, http.MethodPost, base, `{"source":{"kind":"example"},"plays":[{"chain_id":`+
		`"EC0000000000DV","route_id":"RT0000000000RA"}]}`)
	if a.status != http.StatusOK || !fp.ins[1].Start.IsZero() || fp.ins[1].Level != "warning" ||
		fp.ins[1].Destination != "" || !strings.Contains(string(a.body), `"unclaimed_at":null`) ||
		!strings.Contains(string(a.body), `"moments":[]`) {
		t.Errorf("defaults = %d %s %+v", a.status, a.body, fp.ins[1])
	}
	// C-42.FR-8: plays left out play every chain offered for the Destination, "All chains".
	a = x.as(t, destinationsTester, http.MethodPost, base, `{"source":{"kind":"example"},"severity_level":"critical"}`)
	if in := fp.ins[2]; a.status != http.StatusOK || in.Plays != nil || in.Destination != mattermostID ||
		in.Level != "critical" || in.Route != "RT0000000000RA" {
		t.Errorf("all chains = %d %s %+v", a.status, a.body, in)
	}
	fp.err = &escalation.FieldError{Pointer: "/plays", Code: escalation.CodeTooLong, Detail: "Too many."}
	if a := x.as(t, destinationsTester, http.MethodPost, base, `{"source":{"kind":"example"}}`); a.status !=
		http.StatusUnprocessableEntity || !strings.Contains(string(a.body), `"pointer":"/plays"`) ||
		!strings.Contains(string(a.body), `"code":"too_long"`) {
		t.Errorf("too many chains = %d %s", a.status, a.body)
	}
	fp.err = nil
	calls := len(fp.ins)
	for _, c := range []struct {
		body   string
		status int
	}{
		{`{"source":{"kind":"example"},"start":"saturday","plays":[{"chain_id":"EC0000000000DV",` +
			`"route_id":"RT0000000000RA"}]}`, http.StatusBadRequest},
		{`{"source":{"kind":"example"},"plays":[]}`, http.StatusBadRequest},
		{`{"plays":[{"chain_id":"EC0000000000DV","route_id":"RT0000000000RA"}]}`, http.StatusBadRequest},
		{``, http.StatusBadRequest},
	} {
		if a := x.as(t, destinationsTester, http.MethodPost, base, c.body); a.status != c.status {
			t.Errorf("%s = %d %s", c.body, a.status, a.body)
		}
	}
	if len(fp.ins) != calls {
		t.Errorf("a bad request reached the domain: %+v", fp.ins[calls:])
	}
	ok := `{"source":{"kind":"example"},"plays":[{"chain_id":"EC0000000000DV","route_id":"RT0000000000RA"}]}`
	fp.err = &escalation.FieldError{Pointer: "/plays/0/chain_id", Code: escalation.CodeUnknownID,
		Detail: "No such Escalation chain."}
	if a := x.as(t, destinationsTester, http.MethodPost, base, ok); a.status != http.StatusUnprocessableEntity ||
		!strings.Contains(string(a.body), `"pointer":"/plays/0/chain_id"`) ||
		!strings.Contains(string(a.body), `"code":"unknown_id"`) {
		t.Errorf("an unknown chain = %d %s", a.status, a.body)
	}
	fp.err, fp.ins = nil, nil
	if a := x.as(t, destinationsTester, http.MethodPost, "/api/v1/destinations/DSAAAAAAAAAAZZ/chain-plays",
		ok); a.status != http.StatusNotFound {
		t.Errorf("an unknown destination = %d %s", a.status, a.body)
	}
	fd.testErr = &destinations.FieldError{Pointer: "/source/alert_group_id", Code: destinations.CodeUnknownID,
		Detail: "No such Alert Group of a Route of this Destination."}
	if a := x.as(t, destinationsTester, http.MethodPost, base, ok); a.status != http.StatusUnprocessableEntity ||
		!strings.Contains(string(a.body), `"pointer":"/source/alert_group_id"`) {
		t.Errorf("a source refused = %d %s", a.status, a.body)
	}
	fd.testErr = nil
	if len(fp.ins) != 0 {
		t.Errorf("a refused source reached the play: %+v", fp.ins)
	}
	for _, token := range []string{runsResponder, runsViewer} {
		if a := x.as(t, token, http.MethodPost, base, ok); a.status != http.StatusForbidden {
			t.Errorf("by %s = %d", token, a.status)
		}
	}
	if a := x.call(t, http.MethodPost, base, ok); a.status != http.StatusUnauthorized {
		t.Errorf("without authentication = %d", a.status)
	}
	if len(fp.ins) != 0 {
		t.Errorf("a refused request reached the domain: %+v", fp.ins)
	}
}
func TestDestinationProfileDraftAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	fd.test.Health.State = "healthy"
	tokens := x.srv.tokens.(*fakeTokens)
	endpoint := "/api/v1/destinations/" + mattermostID + "/tests"
	post := func(body string) answer { return x.as(t, fullToken, http.MethodPost, endpoint, body) }
	const request = `{"profile_draft":{"channel":"mattermost","document":{"blocks":[{"id":"MB0000000000AA","kind":"heading","settings":{}},{"id":"MB0000000000AB","kind":"buttons","settings":{}}]}}}`
	const legacy = `{"source":{"kind":"example"}}`
	tokens.idents[fullToken].Permissions = []auth.Permission{"destinations:test", "destinations:read", "templates:preview"}
	if a := post(request); a.status != 501 {
		t.Fatalf("inactive %d %s", a.status, a.body)
	}
	render := &budgetProfileRenderer{}
	profiles := &fakeProfiles{}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = render, profiles, newFakeOrganization()
	x.srv.connections = &fakeConnections{list: []connections.Connection{{ID: 7, Version: 8, PublicID: "CNAAAAAAAAAAA1", Type: connections.TypeMattermost}}}
	for _, c := range []struct {
		body   string
		status int
	}{
		{"{}", 400}, {legacy[:len(legacy)-1] + "," + request[1:], 400}, {`{"message_layout":null,` + request[1:], 400},
		{strings.Replace(request, `"channel"`, `"event":"ack_timeout","channel"`, 1), 422},
		{strings.Replace(request, `"channel"`, `"destination_id":"`+telegramID+`","channel"`, 1), 422},
		{strings.Replace(request, `"channel"`, `"destination_etag":"\"1\"","channel"`, 1), 412},
		{strings.Replace(request, `"channel"`, `"destination_etag":"*","channel"`, 1), 412},
		{strings.Replace(request, "mattermost", "telegram", 1), 422},
		{strings.Replace(request, "mattermost", "slack", 1), 422},
		{strings.Replace(request, "mattermost", "bridge", 1), 422},
	} {
		if a := post(c.body); a.status != c.status {
			t.Errorf("%s returned %d %s", c.body, a.status, a.body)
		}
	}
	for _, missing := range []auth.Permission{"destinations:read", "destinations:test", "templates:preview", "alert-groups:read", "alerts:read", "stored-snapshots:read", "routes:read", "message-profiles:read"} {
		rights := []auth.Permission{"destinations:read", "destinations:test", "templates:preview", "alert-groups:read", "alerts:read", "stored-snapshots:read", "routes:read", "message-profiles:read"}
		tokens.idents[fullToken].Permissions = slices.DeleteFunc(rights, func(p auth.Permission) bool { return p == missing })
		body := strings.Replace(request, `"channel"`, `"stored_snapshot_id":"SSAAAAAAAAAAA1","profile_id":"MP0000000000AA","route_id":"RTAAAAAAAAAAA1","channel"`, 1)
		if a := post(body); a.status != 403 {
			t.Errorf("missing %s: %d %s", missing, a.status, a.body)
		}
	}
	if len(fd.sources) != 0 || len(render.profiles) != 0 {
		t.Fatal("invalid inputs reached the renderer or tester")
	}
	tokens.idents[fullToken].Permissions = []auth.Permission{"destinations:test", "destinations:read"}
	if a := post(legacy); a.status != 200 {
		t.Fatalf("original permissions %d %s", a.status, a.body)
	}
	tokens.idents[fullToken].Permissions = append(tokens.idents[fullToken].Permissions, "templates:preview")
	if a := post(request); a.status != 200 || len(fd.sources) != 2 || len(render.profiles) != 1 {
		t.Fatalf("draft %d %s", a.status, a.body)
	}
	p := fd.sources[1].Profile
	in := render.profiles[0]
	if p == nil || p.DestinationVersion != 2 || p.ConnectionID != 7 || p.ConnectionVersion != 8 || p.Chat != "chan" || !in.Test || in.NativePayload == nil || in.DestinationID != mattermostID {
		t.Fatalf("binding %+v %+v", p, in)
	}
	if err := p.Check(t.Context()); err != nil || profiles.access == nil || len(profiles.access.Required) != 3 || len(profiles.created)+len(profiles.updated) > 0 {
		t.Fatalf("access %+v %v", profiles.access, err)
	}
	bound := strings.Replace(request, `"channel"`, `"destination_etag":"\"2\"","channel"`, 1)
	if a := post(bound); a.status != http.StatusOK || len(fd.sources) != 3 || fd.sources[2].Profile.DestinationVersion != 2 {
		t.Fatalf("path Destination with matching ETag: %d %s", a.status, a.body)
	}
}
func TestTelegramDestinationProfileDraft(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	fd.test.Health.State = "healthy"
	tokens := x.srv.tokens.(*fakeTokens)
	tokens.idents[fullToken].Permissions = []auth.Permission{"destinations:test", "destinations:read", "templates:preview"}
	endpoint := "/api/v1/destinations/" + telegramID + "/tests"
	const request = `{"profile_draft":{"channel":"telegram","document":{"blocks":[{"id":"MB0000000000AA","kind":"heading","settings":{}},{"id":"MB0000000000AB","kind":"buttons","settings":{}}]}}}`
	render := &budgetProfileRenderer{}
	profiles := &fakeProfiles{}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = render, profiles, newFakeOrganization()
	x.srv.connections = &fakeConnections{list: []connections.Connection{{ID: 8, Version: 3, PublicID: "CNAAAAAAAAAAA2", Type: connections.TypeTelegram}}}
	if a := x.as(t, fullToken, http.MethodPost, endpoint, request); a.status != 422 || len(fd.sources) != 0 {
		t.Fatalf("unchecked channel %d %s", a.status, a.body)
	}
	fd.list[1].TelegramChannelChatID = ptr("-100100")
	if a := x.as(t, fullToken, http.MethodPost, endpoint, request); a.status != 200 || len(fd.sources) != 1 || len(render.profiles) != 1 {
		t.Fatalf("telegram draft %d %s", a.status, a.body)
	}
	p := fd.sources[0].Profile
	in := render.profiles[0]
	if p == nil || p.ConnectionID != 8 || p.ConnectionVersion != 3 || p.Chat != "-100100" || p.Discussion != "-100200" || !in.Test || in.NativePayload == nil || in.DestinationID != telegramID {
		t.Fatalf("binding %+v %+v", p, in)
	}
	if err := p.Check(t.Context()); err != nil || profiles.access == nil || profiles.access.Chat != p.Chat || profiles.access.Discussion != p.Discussion {
		t.Fatalf("check %+v %v", profiles.access, err)
	}
}
func TestDestinationTestSchema(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromData(spec.Spec())
	if err != nil {
		t.Fatal(err)
	}
	schema := doc.Components.Schemas["DestinationTestRequest"].Value
	const legacy = `{"source":{"kind":"example"}}`
	const draft = `{"profile_draft":{"channel":"mattermost","profile_id":"MP0000000000AA"}}`
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{legacy, true}, {draft, true}, {`{}`, false}, {legacy[:len(legacy)-1] + "," + draft[1:], false},
		{`{"source":{"kind":"example"},"message_layout":null,"route_id":null}`, true},
		{`{"route_id":null,` + draft[1:], false},
	} {
		var value any
		if err := json.Unmarshal([]byte(tc.body), &value); err != nil {
			t.Fatal(err)
		}
		if err := schema.VisitJSON(value); (err == nil) != tc.valid {
			t.Errorf("schema %s: %v", tc.body, err)
		}
	}
	var req apiclient.DestinationTestRequest
	if err := req.FromDestinationSourceTest(apiclient.DestinationSourceTest{Source: apiclient.TestSource{Kind: "example"}}); err != nil {
		t.Fatal(err)
	}
	if wire, err := json.Marshal(req); err != nil || string(wire) != legacy {
		t.Fatalf("old client: %s %v", wire, err)
	}
	if err := req.FromDestinationProfileTest(apiclient.DestinationProfileTest{ProfileDraft: apiclient.MessageProfileDraft{Channel: "mattermost", ProfileId: new("MP0000000000AA")}}); err != nil {
		t.Fatal(err)
	}
	if wire, err := json.Marshal(req); err != nil || string(wire) != draft {
		t.Fatalf("draft: %s %v", wire, err)
	}
}

func TestSlackDestinationProfileDraft(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	fd.test.Health.State = "healthy"
	const dest, connection = "DSAAAAAAAAAAA5", "CNAAAAAAAAAAA5"
	fd.list = append(fd.list, destinations.Destination{ID: 5, PublicID: dest, Type: destinations.TypeSlack,
		Name: "alerts", Connection: ptr(connection), Version: 9, Health: destinations.Health{State: "healthy"}})
	const route = "/api/v1/destinations/" + dest + "/tests"
	const request = `{"profile_draft":{"channel":"slack","document":{"blocks":[{"id":"MB0000000000AA","kind":"heading","settings":{}},{"id":"MB0000000000AB","kind":"buttons","settings":{}}]}}}`
	render := &budgetProfileRenderer{}
	profiles := &fakeProfiles{}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = render, profiles, newFakeOrganization()
	x.srv.connections = &fakeConnections{list: []connections.Connection{{ID: 17, Version: 4, PublicID: connection, Type: connections.TypeSlack}}}
	token := x.srv.tokens.(*fakeTokens).idents[fullToken]
	token.Permissions = []auth.Permission{"destinations:read", "templates:preview"}
	if a := x.as(t, fullToken, http.MethodPost, route, request); a.status != 403 || len(fd.sources) != 0 {
		t.Fatalf("missing destinations:test %d %s", a.status, a.body)
	}
	token.Permissions = append(token.Permissions, "destinations:test")
	if a := x.as(t, fullToken, http.MethodPost, route, request); a.status != 422 || len(render.profiles)+len(fd.sources) != 0 {
		t.Fatalf("missing channel %d %s", a.status, a.body)
	}
	fd.list[len(fd.list)-1].SlackChannelID = ptr("C0ALERTS")
	if a := x.as(t, fullToken, http.MethodPost, route, request); a.status != 200 || len(render.profiles) != 1 || len(fd.sources) != 1 {
		t.Fatalf("slack draft %d %s", a.status, a.body)
	}
	p, in := fd.sources[0].Profile, render.profiles[0]
	if p == nil || p.ConnectionID != 17 || p.ConnectionVersion != 4 || p.DestinationVersion != 9 || p.Chat != "C0ALERTS" || p.Discussion != "" ||
		!in.Test || in.Format != messages.MarkupMrkdwn || in.NativePayload == nil || in.DestinationID != dest {
		t.Fatalf("binding %+v %+v", p, in)
	}
	if err := p.Check(t.Context()); err != nil || profiles.access == nil || profiles.access.Chat != p.Chat || profiles.access.Channel != "slack" {
		t.Fatalf("check %+v %v", profiles.access, err)
	}
}

func TestDestinationRefusesSimulatedDraft(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	render := &fakeTemplates{}
	x.srv.templates, x.srv.messageProfiles = render, &fakeProfiles{}
	x.srv.tokens.(*fakeTokens).idents[fullToken].Permissions = []auth.Permission{"destinations:test", "destinations:read", "templates:preview"}
	for key, value := range map[string]string{"source": `{"example":"single_alert"}`, "simulation": `{"status":"resolved"}`} {
		body := `{"profile_draft":` + strings.TrimSuffix(minimalDraft, "}") + `,"` + key + `":` + value + `}}`
		a := x.as(t, fullToken, http.MethodPost, "/api/v1/destinations/"+mattermostID+"/tests", body)
		if a.status != http.StatusUnprocessableEntity || !strings.Contains(string(a.body), "/profile_draft/"+key) || len(render.profiles) != 0 || len(fd.sources) != 0 {
			t.Fatalf("unexpected test for %s: %d %s, %+v", key, a.status, a.body, fd.test)
		}
	}
}

func TestDestinationTestMarkAPI(t *testing.T) {
	const base = "/api/v1/destinations"
	for _, typ := range []string{"mattermost", "telegram", "bridge", "slack"} {
		t.Run(typ, func(t *testing.T) {
			x, fd, _ := newDestinationsAPI(t)
			var in map[string]any
			if err := json.Unmarshal([]byte(mattermostBody), &in); err != nil {
				t.Fatal(err)
			}
			in["type"], in["is_test"] = typ, true
			if typ != "mattermost" {
				delete(in, "team_id")
			}
			a := x.as(t, destinationsWriter, http.MethodPost, base, mustJSON(t, in))
			if a.status != http.StatusCreated || a.header.Get("ETag") != `"1"` ||
				a.json(t)["destination"].(map[string]any)["is_test"] != true {
				t.Fatalf("create marked: %d %s", a.status, a.body)
			}
			path := a.header.Get("Location")
			a = x.as(t, destinationsReader, http.MethodGet, path, "")
			if a.status != http.StatusOK || a.json(t)["is_test"] != true {
				t.Fatalf("get marked: %d %s", a.status, a.body)
			}
			delete(in, "is_test")
			in["name"] = "renamed"
			a = x.as(t, destinationsWriter, http.MethodPut, path, mustJSON(t, in), "If-Match", `"1"`)
			if a.status != http.StatusOK || a.json(t)["is_test"] != true || fd.saved[1].IsTest != nil {
				t.Fatalf("legacy update: %d %s", a.status, a.body)
			}
			in["is_test"] = false
			body := mustJSON(t, in)
			if a = x.as(t, destinationsWriter, http.MethodPut, path, body); a.status != http.StatusPreconditionRequired {
				t.Fatalf("missing If-Match: %d %s", a.status, a.body)
			}
			a = x.as(t, destinationsWriter, http.MethodPut, path, body, "If-Match", `"1"`)
			if a.status != http.StatusPreconditionFailed {
				t.Fatalf("stale If-Match: %d %s", a.status, a.body)
			}
			a = x.as(t, destinationsWriter, http.MethodPut, path, body, "If-Match", `"2"`)
			if a.status != http.StatusOK || a.header.Get("ETag") != `"3"` || a.json(t)["is_test"] != false {
				t.Fatalf("clear mark: %d %s", a.status, a.body)
			}
		})
	}
}

func TestDestinationTestMarkListAPI(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	fd.list[1].IsTest = true
	const base = "/api/v1/destinations"
	for _, tc := range []struct {
		query string
		mark  bool
		id    string
	}{
		{"?is_test=true&health=broken", true, telegramID},
		{"?is_test=false", false, mattermostID},
	} {
		a := x.as(t, destinationsReader, http.MethodGet, base+tc.query, "")
		if a.status != http.StatusOK {
			t.Fatalf("list %s: %d %s", tc.query, a.status, a.body)
		}
		items := a.json(t)["items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["id"] != tc.id || items[0].(map[string]any)["is_test"] != tc.mark {
			t.Fatalf("list %s: %s", tc.query, a.body)
		}
	}
	a := x.as(t, destinationsReader, http.MethodGet, base, "")
	if a.status != http.StatusOK || len(a.json(t)["items"].([]any)) != 3 || fd.filters[2].IsTest != nil {
		t.Fatalf("list without filter: %d %s", a.status, a.body)
	}
	a = x.as(t, destinationsReader, http.MethodGet, base+"/"+webhookID, "")
	if _, found := a.json(t)["is_test"]; found || a.status != http.StatusOK {
		t.Fatalf("webhook exposes a mark: %d %s", a.status, a.body)
	}
	for _, value := range []string{"true", "false", "null"} {
		body := `{"is_test":` + value + "," + webhookBody[1:]
		for _, a := range []answer{
			x.as(t, destinationsWriter, http.MethodPost, base, body),
			x.as(t, destinationsWriter, http.MethodPut, base+"/"+webhookID, body, "If-Match", `"5"`),
		} {
			if a.status != http.StatusUnprocessableEntity || problemErrors(t, a)[0]["pointer"] != "/is_test" {
				t.Fatalf("webhook with is_test=%s: %d %s", value, a.status, a.body)
			}
		}
	}
	if len(fd.saved) != 0 {
		t.Fatal("saved unsupported webhook field")
	}
}

type destinationMarkSessions struct {
	*fakeSessions
	permissions []auth.Permission
}

func (s *destinationMarkSessions) Permissions(auth.Session) []auth.Permission { return s.permissions }

func TestDestinationTestMarkPermissions(t *testing.T) {
	const path = "/api/v1/destinations/" + mattermostID
	body := `{"is_test":true,` + mattermostBody[1:]
	for _, actor := range []string{"user", "personal token", "service account"} {
		t.Run(actor, func(t *testing.T) {
			x, fd, _ := newDestinationsAPI(t)
			sessions := &destinationMarkSessions{fakeSessions: x.sessions}
			x.srv.sessions = sessions
			headers := []string{"Cookie", "admin-cookie", auth.CSRFHeader, "csrf-admin-cookie"}
			permissions := &sessions.permissions
			want := audit.User(1, "SRAAAAAAAAAAAA")
			if actor != "user" {
				token := destinationsWriter
				if actor == "service account" {
					token = serviceToken
				}
				id := x.srv.tokens.(*fakeTokens).idents[token]
				headers, permissions, want = bearer(token), &id.Permissions, id.Actor()
			}
			mark := func() answer {
				return x.call(t, http.MethodPut, path, body, append(headers, "If-Match", `"2"`)...)
			}
			*permissions = []auth.Permission{"destinations:read", "destinations:test"}
			a := x.call(t, http.MethodPost, "/api/v1/destinations", body, headers...)
			if a.status != http.StatusForbidden || len(fd.saved) != 0 {
				t.Fatalf("create marked without write permission: %d %s", a.status, a.body)
			}
			if a := mark(); a.status != http.StatusForbidden || len(fd.saved) != 0 {
				t.Fatalf("mark without write permission: %d %s", a.status, a.body)
			}
			*permissions = []auth.Permission{"destinations:read", "destinations:write"}
			if a := mark(); a.status != http.StatusOK || a.json(t)["is_test"] != true ||
				len(fd.by) != 1 || fd.by[0].Actor != want {
				t.Fatalf("mark with write permission: %d %s, requesters %+v", a.status, a.body, fd.by)
			}
			a = x.call(t, http.MethodPost, path+"/tests", `{"source":{"kind":"example"}}`, headers...)
			if a.status != http.StatusForbidden || len(fd.sources) != 0 {
				t.Fatalf("send without test permission: %d %s", a.status, a.body)
			}
		})
	}
}
