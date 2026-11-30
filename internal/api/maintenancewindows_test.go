// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/maintenance"
)

const (
	windowID         = "MW0000000000PA"
	windowsAdmin     = "mstr_pat_windows_admin"
	windowsResponder = "mstr_pat_windows_responder"
	windowsViewer    = "mstr_pat_windows_viewer"
	windowsSA        = "mstr_sat_windows"
	windowsNoRead    = "mstr_pat_windows_no_read"
)

// fakeWindows stands for internal/maintenance: one window, what the API asked and by whom.
type fakeWindows struct {
	window     maintenance.Window
	filters    []maintenance.ListFilter
	inputs     []maintenance.Input
	requesters []maintenance.Requester
	versions   []*int64
	active     [][2]string
	deleted    []string
	ended      []string
	err        error
}

func newFakeWindows() *fakeWindows {
	return &fakeWindows{window: maintenance.Window{ID: 1, PublicID: windowID, Start: t0, End: t0.Add(30 * time.Minute),
		Reason: "deploy", State: maintenance.StateActive, CreatedAt: t0, Version: 1,
		Object:    maintenance.Object{Type: maintenance.ObjectTeam, PublicID: teamID, Name: "Payments"},
		CreatedBy: maintenance.Actor{Kind: "service_account", PublicID: saPublicID, Name: "ci"}}}
}

func (f *fakeWindows) List(_ context.Context, lf maintenance.ListFilter) (maintenance.Page, error) {
	f.filters = append(f.filters, lf)
	return maintenance.Page{Windows: []maintenance.Window{f.window},
		Next: &maintenance.Position{Start: t0, ID: 1}}, f.err
}

func (f *fakeWindows) Get(_ context.Context, id string) (maintenance.Window, error) {
	if !strings.EqualFold(id, windowID) {
		return maintenance.Window{}, maintenance.ErrNotFound
	}
	return f.window, f.err
}

func (f *fakeWindows) Create(_ context.Context, r maintenance.Requester, in maintenance.Input) (maintenance.Window,
	error) {
	f.inputs, f.requesters = append(f.inputs, in), append(f.requesters, r)
	w := f.window
	w.Start, w.End = in.Start, in.End // the times as given, in their offset: the API answers them in UTC
	return w, f.err
}

func (f *fakeWindows) Update(_ context.Context, r maintenance.Requester, _ string, version *int64,
	in maintenance.Input) (maintenance.Window, error) {
	f.inputs, f.requesters, f.versions = append(f.inputs, in), append(f.requesters, r), append(f.versions, version)
	if version != nil && *version != f.window.Version {
		return maintenance.Window{}, maintenance.ErrVersionMismatch
	}
	w := f.window
	w.End, w.Version = in.End, w.Version+1
	return w, f.err
}

func (f *fakeWindows) Delete(_ context.Context, r maintenance.Requester, id string, version *int64) error {
	f.deleted, f.requesters, f.versions = append(f.deleted, id), append(f.requesters, r), append(f.versions, version)
	return f.err
}

func (f *fakeWindows) End(_ context.Context, r maintenance.Requester, id string) (maintenance.Window, error) {
	f.ended, f.requesters = append(f.ended, id), append(f.requesters, r)
	w := f.window
	closed := t0.Add(10 * time.Minute)
	w.End, w.ClosedAt, w.State, w.Version = closed, &closed, maintenance.StateEnded, 2
	return w, f.err
}

func (f *fakeWindows) Active(_ context.Context, objectType, objectID string) (maintenance.ObjectMaintenance, error) {
	f.active = append(f.active, [2]string{objectType, objectID})
	return maintenance.ObjectMaintenance{Windows: []maintenance.Window{f.window}}, f.err
}

// newWindowsAPI adds the fake windows, the Teams, Routes and Integrations whose reads name them, and five tokens: an
// Admin's, a Responder's, a Viewer's, a Service account's whose Role is Responder, and one without maintenance:read.
func newWindowsAPI(t *testing.T) (*testAPI, *fakeWindows) {
	t.Helper()
	x, _, _ := newTeamsAPI(t)
	fg := newFakeAlertGroups()
	fg.open = map[string]int64{integrationID: 3}
	x.srv.integrations, x.srv.alertGroups = newFakeIntegrations(), fg
	ft := x.srv.tokens.(*fakeTokens)
	owner := ft.idents[fullToken].Session
	responder := auth.Session{User: auth.Principal{ID: 2, PublicID: bobPublicID, Name: "Petr", Role: auth.RoleResponder}}
	viewer := auth.Session{User: auth.Principal{ID: 4, PublicID: "SRDDDDDDDDDDDD", Name: "Vic", Role: auth.RoleViewer}}
	reads := []auth.Permission{"teams:read", "routes:read", "integrations:read", "alert-groups:read"}
	with := func(p ...auth.Permission) []auth.Permission {
		return append(append([]auth.Permission{}, reads...), p...)
	}
	ft.idents[windowsAdmin] = &auth.Identity{Session: owner, Permissions: with("maintenance:read", "maintenance:write"),
		Transport: audit.TransportAPI, Token: &auth.Token{ID: 91, Name: "windows"}}
	ft.idents[windowsResponder] = &auth.Identity{Session: responder,
		Permissions: with("maintenance:read", "maintenance:write"), Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 92, Name: "responder"}}
	ft.idents[windowsViewer] = &auth.Identity{Session: viewer, Permissions: with("maintenance:read"),
		Transport: audit.TransportAPI, Token: &auth.Token{ID: 93, Name: "viewer"}}
	ft.idents[windowsSA] = &auth.Identity{Permissions: with("maintenance:read", "maintenance:write"),
		Transport: audit.TransportAPI, Token: &auth.Token{ID: 94, Name: "pipeline",
			ServiceAccount: &auth.Principal{ID: 3, PublicID: saPublicID, Name: "ci", Role: auth.RoleResponder}}}
	ft.idents[windowsNoRead] = &auth.Identity{Session: owner, Permissions: with(), Transport: audit.TransportAPI,
		Token: &auth.Token{ID: 95, Name: "no-read"}}
	fw := newFakeWindows()
	x.srv.maintenance = fw
	return x, fw
}

const windowBody = `{"object":{"type":"team","id":"` + teamID + `"},"start":"2026-10-05T12:00:00Z",` +
	`"end":"2026-10-05T12:30:00Z","reason":"deploy"}`

// TestMaintenanceWindowsServiceAccountOpensResponderCloses is C-34.FR-2, FR-5, FR-21 and the API half of C-34.AC-1: a
// Service account whose Role is Responder opens a window on a Team with createMaintenanceWindow (201 with ETag and
// Location), a Responder closes it with endMaintenanceWindow, each as its actor with its token and the Transport api,
// and a Viewer reads the windows with maintenance:read but gets 403 on every change.
func TestMaintenanceWindowsServiceAccountOpensResponderCloses(t *testing.T) {
	x, fw := newWindowsAPI(t)
	a := x.as(t, windowsSA, http.MethodPost, "/api/v1/maintenance-windows", windowBody)
	m := a.json(t)
	object, _ := m["object"].(map[string]any)
	createdBy, _ := m["created_by"].(map[string]any)
	if a.status != http.StatusCreated || a.header.Get("ETag") != `"1"` ||
		a.header.Get("Location") != "/api/v1/maintenance-windows/"+windowID || m["state"] != "active" ||
		m["reason"] != "deploy" || m["urgent_passes"] != false || m["kept_back_count"] != float64(0) ||
		m["closed_at"] != nil || object["type"] != "team" || object["id"] != teamID || object["name"] != "Payments" ||
		createdBy["kind"] != "service_account" || m["etag"] != `"1"` {
		t.Fatalf("create = %d %v %s", a.status, a.header, a.body)
	}
	in, by := fw.inputs[0], fw.requesters[0]
	if in.Object != (maintenance.ObjectInput{Type: "team", ID: teamID}) || !in.Start.Equal(t0) ||
		!in.End.Equal(t0.Add(30*time.Minute)) || in.Reason == nil || *in.Reason != "deploy" || in.UrgentPasses != nil ||
		by.Actor.Kind != audit.ActorServiceAccount || by.Actor.ID != 3 || by.Actor.TokenName != "pipeline" ||
		by.Transport != audit.TransportAPI || !by.Address.IsValid() {
		t.Errorf("create got %+v by %+v", in, by)
	}
	a = x.as(t, windowsResponder, http.MethodPost, "/api/v1/maintenance-windows/"+windowID+"/end", "")
	m = a.json(t)
	if a.status != http.StatusOK || m["state"] != "ended" || m["end"] != "2026-10-05T12:10:00Z" ||
		m["closed_at"] != "2026-10-05T12:10:00Z" || a.header.Get("ETag") != `"2"` || fw.ended[0] != windowID {
		t.Errorf("end = %d %v %s", a.status, a.header, a.body)
	}
	if by := fw.requesters[1]; by.Actor.Kind != audit.ActorUser || by.Actor.ID != 2 || by.Actor.TokenName != "responder" {
		t.Errorf("end by %+v", by)
	}
	a = x.as(t, windowsViewer, http.MethodGet, "/api/v1/maintenance-windows", "")
	if items, _ := a.json(t)["items"].([]any); a.status != http.StatusOK || len(items) != 1 {
		t.Errorf("viewer list = %d %s", a.status, a.body)
	}
	if a = x.as(t, windowsViewer, http.MethodGet, "/api/v1/maintenance-windows/"+windowID, ""); a.status != http.StatusOK {
		t.Errorf("viewer get = %d %s", a.status, a.body)
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/maintenance-windows", windowBody},
		{http.MethodPut, "/api/v1/maintenance-windows/" + windowID, windowBody},
		{http.MethodDelete, "/api/v1/maintenance-windows/" + windowID, ""},
		{http.MethodPost, "/api/v1/maintenance-windows/" + windowID + "/end", ""},
	} {
		if a := x.as(t, windowsViewer, c.method, c.path, c.body, "If-Match", `"1"`); a.status != http.StatusForbidden ||
			!strings.Contains(string(a.body), "maintenance:write") {
			t.Errorf("viewer %s %s = %d %s", c.method, c.path, a.status, a.body)
		}
	}
	if len(fw.inputs) != 1 || len(fw.ended) != 1 || len(fw.deleted) != 0 {
		t.Errorf("the viewer reached the domain: %d inputs, %d ends, %d deletions", len(fw.inputs), len(fw.ended),
			len(fw.deleted))
	}
}

// TestMaintenanceWindowsTimesWithAnOffset is C-34.FR-4 at the API: a start and an end with the offset +03:00 reach the
// domain as the same instants as their Z times, and are answered in UTC; a time without an offset is refused.
func TestMaintenanceWindowsTimesWithAnOffset(t *testing.T) {
	x, fw := newWindowsAPI(t)
	a := x.as(t, windowsAdmin, http.MethodPost, "/api/v1/maintenance-windows", `{"object":{"type":"route",`+
		`"id":"`+routeID+`"},"start":"2026-10-06T05:00:00+03:00","end":"2026-10-06T07:00:00+03:00","urgent_passes":true}`)
	m := a.json(t)
	if a.status != http.StatusCreated || m["start"] != "2026-10-06T02:00:00Z" || m["end"] != "2026-10-06T04:00:00Z" {
		t.Errorf("create = %d %s", a.status, a.body)
	}
	in := fw.inputs[0]
	if !in.Start.Equal(time.Date(2026, 10, 6, 2, 0, 0, 0, time.UTC)) ||
		!in.End.Equal(time.Date(2026, 10, 6, 4, 0, 0, 0, time.UTC)) || in.UrgentPasses == nil || !*in.UrgentPasses ||
		in.Reason != nil {
		t.Errorf("got %+v", in)
	}
	for _, body := range []string{
		`{"object":{"type":"team","id":"` + teamID + `"},"start":"2026-10-06T05:00:00","end":"2026-10-06T07:00:00Z"}`,
		`{"object":{"type":"rack","id":"` + teamID + `"},"start":"2026-10-06T05:00:00Z","end":"2026-10-06T07:00:00Z"}`,
		`{"object":{"type":"team","id":"` + teamID + `"},"end":"2026-10-06T07:00:00Z"}`,
		`{"object":{"type":"team","id":"` + teamID + `"},"start":"2026-10-06T05:00:00Z","end":"2026-10-06T07:00:00Z",` +
			`"reason":"` + strings.Repeat("x", 2001) + `"}`,
	} {
		if a := x.as(t, windowsAdmin, http.MethodPost, "/api/v1/maintenance-windows", body); a.status !=
			http.StatusBadRequest {
			t.Errorf("%s = %d %s", body, a.status, a.body)
		}
	}
	if len(fw.inputs) != 1 {
		t.Errorf("%d inputs reached the domain", len(fw.inputs))
	}
}

// TestMaintenanceWindowsRefusals is C-34.FR-3, C-34.AC-1 and C-34.AC-2 at the API: the refusals of the domain at
// their fields with 422, the built-in Integration with maintenance_object_builtin, a change of an ended window with
// 409 maintenance_window_ended, the deletion of an active one with 409 maintenance_window_active, the close of a
// planned one with 409 maintenance_window_planned, an unknown window with 404, and If-Match: 428 without it and 412
// when stale.
func TestMaintenanceWindowsRefusals(t *testing.T) {
	x, fw := newWindowsAPI(t)
	for _, c := range []struct {
		name                   string
		err                    error
		method, path, body     string
		status                 int
		code, pointer, errCode string
	}{
		{"8 days", &maintenance.FieldError{Pointer: "/end", Code: maintenance.CodeOutOfRange, Detail: "x"},
			http.MethodPost, "/api/v1/maintenance-windows", windowBody, 422, "", "/end", "out_of_range"},
		{"planned start in the past", &maintenance.FieldError{Pointer: "/start", Code: maintenance.CodeOutOfRange,
			Detail: "x"}, http.MethodPost, "/api/v1/maintenance-windows", windowBody, 422, "", "/start", "out_of_range"},
		{"built-in Integration", &maintenance.FieldError{Pointer: "/object/id", Code: maintenance.CodeObjectBuiltin,
			Detail: "x"}, http.MethodPost, "/api/v1/maintenance-windows", windowBody, 422, "", "/object/id",
			"maintenance_object_builtin"},
		{"active start", &maintenance.FieldError{Pointer: "/start", Code: maintenance.CodeUnsupported, Detail: "x"},
			http.MethodPut, "/api/v1/maintenance-windows/" + windowID, windowBody, 422, "", "/start", "unsupported"},
		{"ended change", maintenance.ErrEnded, http.MethodPut, "/api/v1/maintenance-windows/" + windowID, windowBody,
			409, "maintenance_window_ended", "", ""},
		{"ended close", maintenance.ErrEnded, http.MethodPost, "/api/v1/maintenance-windows/" + windowID + "/end",
			"", 409, "maintenance_window_ended", "", ""},
		{"ended deletion", maintenance.ErrEnded, http.MethodDelete, "/api/v1/maintenance-windows/" + windowID, "",
			409, "maintenance_window_ended", "", ""},
		{"active deletion", maintenance.ErrActive, http.MethodDelete, "/api/v1/maintenance-windows/" + windowID, "",
			409, "maintenance_window_active", "", ""},
		{"planned close", maintenance.ErrNotStarted, http.MethodPost,
			"/api/v1/maintenance-windows/" + windowID + "/end", "", 409, "maintenance_window_planned", "", ""},
		{"unknown", nil, http.MethodGet, "/api/v1/maintenance-windows/MW0000000000ZZ", "", 404, "", "", ""},
		{"stale", maintenance.ErrVersionMismatch, http.MethodDelete, "/api/v1/maintenance-windows/" + windowID, "",
			412, "", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			fw.err = c.err
			a := x.as(t, windowsAdmin, c.method, c.path, c.body, "If-Match", `"1"`)
			status, code, pointer, errCode := firstProblemError(t, a)
			if status != c.status || code != c.code || pointer != c.pointer || errCode != c.errCode {
				t.Errorf("= %d %s", a.status, a.body)
			}
		})
	}
	fw.err = nil
	a := x.as(t, windowsAdmin, http.MethodPut, "/api/v1/maintenance-windows/"+windowID, windowBody)
	if a.status != http.StatusPreconditionRequired {
		t.Errorf("without If-Match = %d %s", a.status, a.body)
	}
	a = x.as(t, windowsAdmin, http.MethodPut, "/api/v1/maintenance-windows/"+windowID, windowBody, "If-Match", `"7"`)
	if a.status != http.StatusPreconditionFailed {
		t.Errorf("stale If-Match = %d %s", a.status, a.body)
	}
	a = x.as(t, windowsAdmin, http.MethodPut, "/api/v1/maintenance-windows/"+windowID, windowBody, "If-Match", `"1"`)
	if a.status != http.StatusOK || a.header.Get("ETag") != `"2"` || *fw.versions[len(fw.versions)-1] != 1 {
		t.Errorf("update = %d %v %s", a.status, a.header, a.body)
	}
	a = x.as(t, windowsAdmin, http.MethodDelete, "/api/v1/maintenance-windows/"+windowID, "")
	if a.status != http.StatusNoContent || fw.versions[len(fw.versions)-1] != nil {
		t.Errorf("delete = %d %s", a.status, a.body)
	}
	a = x.as(t, windowsAdmin, http.MethodDelete, "/api/v1/maintenance-windows/"+windowID, "", "If-Match", "nonsense")
	if a.status != http.StatusPreconditionFailed {
		t.Errorf("delete with a malformed If-Match = %d %s", a.status, a.body)
	}
	fw.err = errors.New("boom")
	if a = x.as(t, windowsAdmin, http.MethodGet, "/api/v1/maintenance-windows", ""); a.status != 500 {
		t.Errorf("list with a failing domain = %d %s", a.status, a.body)
	}
}

// TestMaintenanceWindowsList is C-34.FR-1 and FR-21 at the API: listMaintenanceWindows pages by cursor and passes
// object_type, object_id and state to the domain; a cursor of another list is refused.
func TestMaintenanceWindowsList(t *testing.T) {
	x, fw := newWindowsAPI(t)
	a := x.as(t, windowsViewer, http.MethodGet, "/api/v1/maintenance-windows?object_type=team&object_id="+teamID+
		"&state=active&limit=1", "")
	m := a.json(t)
	next, _ := m["next_cursor"].(string)
	if a.status != http.StatusOK || next == "" || fw.filters[0] != (maintenance.ListFilter{ObjectType: "team",
		ObjectID: teamID, State: "active", Limit: 1}) {
		t.Fatalf("list = %d %s, filter %+v", a.status, a.body, fw.filters[0])
	}
	a = x.as(t, windowsViewer, http.MethodGet, "/api/v1/maintenance-windows?cursor="+next, "")
	if f := fw.filters[1]; a.status != http.StatusOK || f.After == nil || !f.After.Start.Equal(t0) || f.After.ID != 1 ||
		f.ObjectType != "" || f.State != "" {
		t.Errorf("next page = %d %s, filter %+v", a.status, a.body, f)
	}
	a = x.as(t, windowsViewer, http.MethodGet, "/api/v1/maintenance-windows?cursor="+
		encodeCursor(escalationChainsCursor, map[string]int{"i": 1}), "")
	if status, _, pointer, code := firstProblemError(t, a); status != 400 || pointer != "/query/cursor" ||
		code != "invalid_cursor" {
		t.Errorf("a cursor of another list = %d %s", a.status, a.body)
	}
	for _, q := range []string{"state=open", "object_type=rack"} {
		if a := x.as(t, windowsViewer, http.MethodGet, "/api/v1/maintenance-windows?"+q, ""); a.status != 400 {
			t.Errorf("%s = %d %s", q, a.status, a.body)
		}
	}
}

// TestObjectReadsNameTheirActiveWindows is C-34.FR-21 at the API: getTeam, getRoute and getIntegration read
// maintenance, the object's active windows and kept_back_count 0, for a caller who holds maintenance:read, and leave
// it out for one who does not; the lists of the objects never carry it.
func TestObjectReadsNameTheirActiveWindows(t *testing.T) {
	x, fw := newWindowsAPI(t)
	for _, c := range []struct{ path, objectType, id string }{
		{"/api/v1/teams/" + teamID, "team", teamID},
		{"/api/v1/routes/" + routeID, "route", routeID},
		{"/api/v1/integrations/" + integrationID, "integration", integrationID},
	} {
		fw.active = nil
		a := x.as(t, windowsViewer, http.MethodGet, c.path, "")
		m, _ := a.json(t)["maintenance"].(map[string]any)
		windows, _ := m["windows"].([]any)
		if a.status != http.StatusOK || len(windows) != 1 || m["kept_back_count"] != float64(0) ||
			windows[0].(map[string]any)["id"] != windowID || len(fw.active) != 1 ||
			fw.active[0] != [2]string{c.objectType, c.id} {
			t.Errorf("%s = %d %s, asked %v", c.path, a.status, a.body, fw.active)
		}
		fw.active = nil
		a = x.as(t, windowsNoRead, http.MethodGet, c.path, "")
		if _, has := a.json(t)["maintenance"]; a.status != http.StatusOK || has || len(fw.active) != 0 {
			t.Errorf("%s without maintenance:read = %d %s", c.path, a.status, a.body)
		}
	}
	a := x.as(t, windowsViewer, http.MethodGet, "/api/v1/teams", "")
	if a.status != http.StatusOK || strings.Contains(string(a.body), `"maintenance"`) {
		t.Errorf("list of Teams = %d %s", a.status, a.body)
	}
	fw.err = errors.New("boom")
	if a := x.as(t, windowsViewer, http.MethodGet, "/api/v1/teams/"+teamID, ""); a.status != 500 {
		t.Errorf("getTeam with a failing read of its windows = %d %s", a.status, a.body)
	}
	x.srv.maintenance = nil
	if a := x.as(t, windowsViewer, http.MethodGet, "/api/v1/teams/"+teamID, ""); a.status != http.StatusOK ||
		strings.Contains(string(a.body), `"maintenance"`) {
		t.Errorf("getTeam without windows = %d %s", a.status, a.body)
	}
}
