// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/api/gen"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/connections"
	"github.com/muster-io/muster/internal/destinations"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/organization"
)

const (
	profilesURL = "/api/v1/message-profiles"
	compactID   = "MP0000000000AA"
)

type fakeProfiles struct {
	backfill     bool
	readyErr     error
	access       *messageprofiles.DraftAccess
	change       *messageprofiles.ImpactRequest
	created      []messageprofiles.Creation
	updated      []messageprofiles.Input
	version      *int64
	by           messageprofiles.Requester
	writeErr     error
	page         messageprofiles.Page
	profile      messageprofiles.Profile
	after        int64
	limit, reads int
}

func (f *fakeProfiles) Ready(context.Context) (bool, error) {
	return !f.backfill, f.readyErr
}

func (f *fakeProfiles) List(_ context.Context, after int64, limit int) (messageprofiles.Page, error) {
	f.reads++
	f.after, f.limit = after, limit
	return f.page, nil
}

func (f *fakeProfiles) Get(_ context.Context, id string) (messageprofiles.Profile, error) {
	f.reads++
	if id != f.profile.PublicID {
		return messageprofiles.Profile{}, messageprofiles.ErrNotFound
	}
	return f.profile, nil
}

func TestMessageProfileReads(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	for _, token := range []string{fullToken, serviceToken} {
		tokens.idents[token].Permissions = []auth.Permission{"message-profiles:read"}
	}
	summary := messageprofiles.Summary{PublicID: compactID, Name: "Compact", SystemKey: messageprofiles.Compact,
		CreatedAt: t0, Version: 3}
	style := messageprofiles.StatusStyle{Emoji: "🟢", Color: "#388e3c"}
	f := &fakeProfiles{page: messageprofiles.Page{
		Items: []messageprofiles.Summary{summary}, DefaultID: compactID, LabelExclusions: []string{}, Next: 8,
		Styles: messageprofiles.Styles{Firing: style, Acknowledged: style, Snoozed: style, Resolved: style, Storm: style},
	}, profile: messageprofiles.Profile{Summary: summary, FormatVersion: 1, ContentRevision: 2,
		Document: messageprofiles.Document{Blocks: []messageprofiles.Block{{
			ID: "MB0000000000AB", Kind: "heading", Settings: map[string]any{"show_number": true},
		}}},
	}}
	x.srv.messageProfiles = f
	a := x.as(t, fullToken, http.MethodGet, profilesURL+"?limit=1", "")
	page := a.json(t)
	if a.status != http.StatusOK || f.limit != 1 || f.after != 0 || page["default_message_profile_id"] != compactID ||
		page["next_cursor"] == nil || strings.Contains(string(a.body), "document") {
		t.Fatalf("list: %d %s", a.status, a.body)
	}
	f.page.Next = 0
	f.page.Items = nil
	a = x.as(t, serviceToken, http.MethodGet, profilesURL+"?cursor="+page["next_cursor"].(string), "")
	if a.status != http.StatusOK || f.after != 8 || f.limit != 50 || a.json(t)["next_cursor"] != nil ||
		!strings.Contains(string(a.body), `"items":[]`) {
		t.Fatalf("last page: %d %s", a.status, a.body)
	}
	a = x.as(t, serviceToken, http.MethodGet, profilesURL+"/"+compactID, "")
	profile := a.json(t)
	if a.status != http.StatusOK || a.header.Get("ETag") != `"3"` || profile["etag"] != a.header.Get("ETag") ||
		profile["content_revision"] != float64(2) || profile["system_key"] != "compact" ||
		!strings.Contains(string(a.body), `"show_number":true`) {
		t.Fatalf("get: %d %s", a.status, a.body)
	}
	a = x.as(t, fullToken, http.MethodGet, profilesURL+"/MP0000000000BB", "")
	if a.status != http.StatusNotFound || strings.Contains(string(a.body), "owning_team_id") ||
		strings.Contains(string(a.body), "document") || a.header.Get("ETag") != "" {
		t.Fatalf("foreign profile: %d %s", a.status, a.body)
	}
	for _, cursor := range []string{"!", encodeCursor("link-rules", idKey{ID: 3}), encodeCursor(messageProfilesCursor, idKey{})} {
		a = x.as(t, fullToken, http.MethodGet, profilesURL+"?cursor="+cursor, "")
		if a.status != http.StatusBadRequest || !strings.Contains(string(a.body), "invalid_cursor") {
			t.Errorf("bad cursor: %d %s", a.status, a.body)
		}
	}
	if f.reads != 4 {
		t.Errorf("%d reads, want four", f.reads)
	}
}

func TestMessageProfileReadiness(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	tokens.idents[fullToken].Permissions = []auth.Permission{"message-profiles:read"}
	f := &fakeProfiles{backfill: true}
	x.srv.messageProfiles = f
	me := func(ready bool) {
		t.Helper()
		a := x.call(t, http.MethodGet, "/api/v1/me", "", "Cookie", "viewer-cookie")
		if a.status != http.StatusOK || a.json(t)["message_profiles_ready"] != ready || len(a.json(t)["permissions"].([]any)) != 2 {
			t.Fatalf("getMe = %d %s", a.status, a.body)
		}
	}
	me(false)
	if a := x.call(t, http.MethodGet, profilesURL, "", "Cookie", viewerCookie); a.status != http.StatusForbidden || f.reads != 0 {
		t.Fatalf("unprivileged catalogue = %d %s", a.status, a.body)
	}
	if a := x.as(t, fullToken, http.MethodGet, profilesURL, ""); a.status != http.StatusNotImplemented || f.reads != 0 {
		t.Fatalf("mixed catalogue = %d %s", a.status, a.body)
	}
	f.backfill = false
	me(true)
	f.readyErr = errors.New("unavailable")
	me(false)
}

func TestMessageProfilePermissionAndActivation(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	f := &fakeProfiles{}
	tokens.idents[fullToken].Permissions = []auth.Permission{"message-profiles:read"}
	for _, path := range []string{profilesURL, profilesURL + "/" + compactID} {
		x.srv.messageProfiles = nil
		if a := x.as(t, fullToken, http.MethodGet, path, ""); a.status != http.StatusNotImplemented {
			t.Errorf("before activation: %d %s", a.status, a.body)
		}
		x.srv.messageProfiles = f
		if a := x.call(t, http.MethodGet, path, ""); a.status != http.StatusUnauthorized {
			t.Errorf("missing credentials: %d %s", a.status, a.body)
		}
		for _, token := range []string{readOnlyToken, serviceToken} {
			tokens.idents[token].Permissions = []auth.Permission{"organization:read", "message-profiles:write"}
			a := x.as(t, token, http.MethodGet, path, "")
			if a.status != http.StatusForbidden || !strings.Contains(string(a.body), "message-profiles:read") {
				t.Errorf("without profile read access: %d %s", a.status, a.body)
			}
		}
	}
	if f.reads != 0 {
		t.Errorf("unauthorized requests reached the catalogue %d times", f.reads)
	}
	for _, path := range []string{"/api/v1/organization/keyring", "/api/v1/organization/outbound-policy"} {
		if a := x.as(t, fullToken, http.MethodGet, path, ""); a.status != http.StatusForbidden {
			t.Errorf("profile reader got %d on %s", a.status, path)
		}
	}
}

func (f *fakeProfiles) Create(_ context.Context, r messageprofiles.Requester, in messageprofiles.Creation) (messageprofiles.Profile, error) {
	f.by = r
	f.created = append(f.created, in)
	return f.profile, f.writeErr
}

func (f *fakeProfiles) Update(_ context.Context, r messageprofiles.Requester, id string, version *int64, in messageprofiles.Input) (messageprofiles.Profile, error) {
	f.by, f.version = r, version
	f.updated = append(f.updated, in)
	if id != f.profile.PublicID {
		return messageprofiles.Profile{}, messageprofiles.ErrNotFound
	}
	return f.profile, f.writeErr
}

func TestMessageProfileWritePermissions(t *testing.T) {
	const doc = `{"name":"Test","document":{"blocks":[{"kind":"heading","id":"MB0000000000AA","settings":{}}]}}`
	const copyBody = `{"name":"Copy","source_id":"MP0000000000AA","source_etag":"\"3\""}`
	const url = profilesURL + "/" + compactID
	for _, tok := range []string{fullToken, serviceToken} {
		x, tokens, _, _ := newTokensAPI(t)
		token := tokens.idents[tok]
		f := &fakeProfiles{profile: messageprofiles.Profile{ContentRevision: 1, FormatVersion: 1, Summary: messageprofiles.Summary{PublicID: compactID, Version: 3, Name: "Private"}}}
		post := func(body string) answer { return x.as(t, tok, http.MethodPost, profilesURL, body) }
		put := func(body string) answer { return x.as(t, tok, http.MethodPut, url, body, "If-Match", `"3"`) }
		token.Permissions = []auth.Permission{"message-profiles:write", "message-profiles:read"}
		if a := post(doc); a.status != 501 || put("{}").status != 501 {
			t.Fatalf("outside development: %d %s", a.status, a.body)
		}
		x.srv.messageProfiles = f
		for _, permission := range []auth.Permission{"message-profiles:read", "message-profiles:write"} {
			token.Permissions = []auth.Permission{permission}
			denied := []answer{put(`{"name":"Renamed"}`), post(copyBody)}
			if permission == "message-profiles:read" {
				denied = append(denied, post(doc))
			}
			for _, a := range denied {
				if a.status != 403 || a.header.Get("ETag") != "" || strings.Contains(string(a.body), "Private") {
					t.Fatalf("only %s: %d %s", permission, a.status, a.body)
				}
			}
		}
		if len(f.created)+len(f.updated)+f.reads != 0 {
			t.Fatal("partial permissions reached the service")
		}
		if a := post(doc); a.status != 201 || a.header.Get("Location") != url || a.header.Get("ETag") != `"3"` || len(f.created) != 1 || f.created[0].Document == nil {
			t.Fatalf("from scratch: %d %s", a.status, a.body)
		}
		token.Permissions = []auth.Permission{"message-profiles:write", "message-profiles:read", "link-rules:read"}
		if a := post(copyBody); a.status != 201 || f.created[1].SourceID != compactID || *f.created[1].SourceVersion != 3 || !f.by.CanReadRules {
			t.Fatalf("copy: %d %s", a.status, a.body)
		}
		if a := x.as(t, tok, http.MethodPut, url, "{}"); a.status != 428 {
			t.Errorf("without If-Match: %d", a.status)
		}
		if a := put(`{"name":"Renamed","managed_by":null,"owning_team_id":null}`); a.status != 200 || a.header.Get("ETag") != `"3"` ||
			len(f.updated) != 1 || !f.updated[0].ManagedBy.Given || f.updated[0].ManagedBy.Value != nil || *f.updated[0].OwningTeamID != "" || *f.version != 3 {
			t.Fatalf("update: %d %s", a.status, a.body)
		}
		if a := put(`{"managed_by":"Bad"}`); a.status != 422 || !strings.Contains(string(a.body), "/managed_by") {
			t.Fatalf("mark: %d %s", a.status, a.body)
		}
		if a := post(strings.Replace(copyBody, `\"3\"`, "stale", 1)); a.status != 412 {
			t.Fatalf("source ETag: %d %s", a.status, a.body)
		}
	}
}

func TestMessageProfileWriteProblemsAndRoundTrip(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	tokens.idents[fullToken].Permissions = []auth.Permission{"message-profiles:write", "message-profiles:read"}
	const path = profilesURL + "/" + compactID
	f := &fakeProfiles{profile: messageprofiles.Profile{ContentRevision: 1, FormatVersion: 1, Summary: messageprofiles.Summary{PublicID: compactID, Version: 3}}}
	x.srv.messageProfiles = f
	put := func(body string) answer { return x.as(t, fullToken, http.MethodPut, path, body, "If-Match", "*") }
	const body = `{"document":{"blocks":[{"kind":"heading","id":"MB0000000000AA","settings":{}}],
		"thread":{"limit":3},"ack_timeout_notice":"{{ .AlertGroup.Title }}",
		"profile_channels":{"slack":{"blocks":[{"id":"MB0000000000AB","kind":"custom_text","settings":{"text":"hi"}}],
		"thread":{"limit":5},"reset_thread":["order"],"order":["MB0000000000AB"],
		"changes":[{"id":"MB0000000000AB","after":"MB0000000000AC","before":"MB0000000000AD","settings":{"enabled":false},"reset":["text"]}]}}}}`
	if a := put(body); a.status != 200 {
		t.Fatalf("document: %d %s", a.status, a.body)
	}
	f.profile.Document = *f.updated[0].Document
	a := x.as(t, fullToken, http.MethodGet, path, "")
	var want map[string]any
	if err := json.Unmarshal([]byte(body), &want); err != nil {
		t.Fatal(err)
	}
	if a.status != 200 || !reflect.DeepEqual(a.json(t)["document"], want["document"]) {
		t.Fatalf("round trip: %s", a.body)
	}
	for _, tc := range []struct {
		err    error
		status int
		detail string
	}{
		{messageprofiles.ErrBuiltinImmutable, 409, "builtin_immutable"},
		{messageprofiles.ErrNameTaken, 409, "name_taken"},
		{messageprofiles.ErrVersionMismatch, 412, "precondition-failed"},
		{messageprofiles.ErrRuleRead, 403, "link-rules:read"},
		{organization.ErrProfileImpactRequired, 409, "profile_impact_required"},
		{&messageprofiles.FieldError{Pointer: "/document/ack_timeout_notice", Code: "template_syntax", Line: 2, Column: 9}, 422, `"line":2`},
	} {
		f.writeErr = tc.err
		if a = put("{}"); a.status != tc.status || a.header.Get("ETag") != "" || !strings.Contains(string(a.body), tc.detail) {
			t.Errorf("want %d %s: %d %s", tc.status, tc.detail, a.status, a.body)
		}
	}
}

func TestMessageProfileSavedChannelPreview(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	tokens.idents[fullToken].Permissions = []auth.Permission{"message-profiles:read", "templates:preview"}
	x.srv.messageProfiles = &fakeProfiles{profile: messageprofiles.Profile{Summary: messageprofiles.Summary{PublicID: compactID, Version: 3},
		Document: messageprofiles.Document{Blocks: []messageprofiles.Block{{ID: "MB0000000000AA", Kind: "heading"}},
			ProfileChannels: map[string]messageprofiles.Override{"slack": {Blocks: []messageprofiles.Block{{ID: "MB0000000000AB", Kind: "links",
				Settings: map[string]any{"rules": []any{"KR0000000000AA"}}}}}}}}}
	a := x.as(t, fullToken, http.MethodPost, "/api/v1/message-profile-previews", `{"channel":"slack","profile_id":"`+compactID+`"}`)
	if a.status != http.StatusForbidden || !strings.Contains(string(a.body), "link-rules:read") {
		t.Fatalf("saved channel: %d %s", a.status, a.body)
	}
}

func (f *fakeProfiles) ChangeProfile(_ context.Context, in messageprofiles.ImpactRequest) (messageprofiles.Impact, error) {
	f.change = &in
	return messageprofiles.Impact{Action: in.Proposal.Action, TargetID: compactID, Applied: in.Apply, Complete: true,
		OrganizationID: "RG0000000000AA", DefaultProfileID: compactID, NewDefaultProfileID: new(compactID), ETag: `"3"`, OrganizationETag: `"1"`,
		Profiles: []messageprofiles.ProfileEffect{{Revision: messageprofiles.Revision{ID: compactID, ETag: `"1"`}, ContentRevision: 1}},
		Routes: []messageprofiles.RouteEffect{{Revision: messageprofiles.Revision{ID: "RT0000000000AA", ETag: `"3"`}, Effect: "replace",
			Before: messageprofiles.RouteState{Effective: compactID, Labels: new([]string{})}}}, Teams: []messageprofiles.Revision{}}, f.writeErr
}

func TestMessageProfileChangePermissions(t *testing.T) {
	const url = "/api/v1/message-profile-changes"
	const body = `{"action":"change_route_owner","route_id":"RT0000000000AA","owning_team_id":null,"managed_by":null,"replacements":[{"route_id":"RT0000000000AA","profile_id":null}]}`
	const apply = `{"change":` + body + `,"confirmation":"test-proof"}`
	for _, token := range []string{fullToken, serviceToken} {
		x, tokens, _, _ := newTokensAPI(t)
		id := tokens.idents[token]
		all := []auth.Permission{"message-profiles:read", "routes:read", "routes:write"}
		id.Permissions = all
		preview := func() answer { return x.as(t, token, http.MethodPost, url+"/preview", body) }
		confirm := func() answer { return x.as(t, token, http.MethodPost, url, apply, "If-Match", `"3"`) }
		if preview().status != 501 || confirm().status != 501 {
			t.Fatal("active outside development")
		}
		f := &fakeProfiles{}
		x.srv.messageProfiles = f
		badMark := strings.Replace(body, `"managed_by":null`, `"managed_by":"Bad Mark"`, 1)
		if a := x.as(t, token, http.MethodPost, url+"/preview", badMark); a.status != 422 || !strings.Contains(string(a.body), "/managed_by") || f.change != nil {
			t.Fatalf("mark validation: %d %s", a.status, a.body)
		}
		for i, missing := range all {
			id.Permissions = append(append([]auth.Permission{}, all[:i]...), all[i+1:]...)
			if preview().status != 403 || confirm().status != 403 || f.change != nil {
				t.Fatalf("missing %s reached service", missing)
			}
		}
		id.Permissions = all
		if a := x.as(t, token, http.MethodPost, url, apply); a.status != 428 {
			t.Fatalf("without If-Match: %d %s", a.status, a.body)
		}
		if a := preview(); a.status != 200 || f.change.Apply || f.change.SessionID != id.Session.ID || f.change.Actor != id.Actor() {
			t.Fatalf("preview %d %s", a.status, a.body)
		}
		if a := confirm(); a.status != 200 || !f.change.Apply || *f.change.Version != 3 ||
			f.change.Confirmation != "test-proof" || *f.change.Proposal.Owner != "" || !f.change.Proposal.ManagedBy.Given ||
			len(f.change.Proposal.Replacements) != 1 || f.change.Proposal.Replacements[0].ProfileID != "" {
			t.Fatalf("apply %d %s", a.status, a.body)
		}
		for _, tc := range []struct {
			err    error
			status int
		}{
			{messageprofiles.Denied("organization:write"), 403},
			{organization.ErrProfileImpactRequired, 409},
			{messageprofiles.ErrVersionMismatch, 412},
		} {
			f.writeErr = tc.err
			if a := confirm(); a.status != tc.status || strings.Contains(string(a.body), "test-proof") {
				t.Fatalf("confirmation error %d %s", a.status, a.body)
			}
		}
	}
}

type failingProfileRenderer struct{ fakeTemplates }

func (f *failingProfileRenderer) PreviewProfile(_ context.Context, req messages.ProfileRequest) (messages.ProfilePreview, error) {
	f.profiles = append(f.profiles, req)
	return messages.ProfilePreview{Sample: messages.SampleExample, Sections: []messages.ProfileSection{
		{ID: req.Blocks[0].ID, Status: "rendered", Output: "Heading"},
		{ID: req.Blocks[1].ID, Status: "empty", TemplateSlot: "custom_text", Diagnostic: "template_execution_failed"},
	}}, nil
}

func TestProfileTemplatePreviewAPI(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	tokens.idents[fullToken].Permissions = []auth.Permission{"templates:preview"}
	f := &failingProfileRenderer{}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = f, &fakeProfiles{}, newFakeOrganization()
	a := x.as(t, fullToken, http.MethodPost, draftPreviewURL, `{"channel":"telegram","event":"ack_timeout","document":{
    "blocks":[{"id":"MB0000000000AA","kind":"heading","settings":{}},{"id":"MB0000000000AB","kind":"custom_text","settings":{"template":"{{ .Status }}"}}],
    "ack_timeout_notice":"notice","thread":{"template":"inherited"}},"route_channels":{"telegram":{"thread":{"template":"override"}}}}`)
	if a.status != http.StatusOK || len(f.profiles) != 1 {
		t.Fatalf("%d %s", a.status, a.body)
	}
	req := f.profiles[0]
	if req.Event != "ack_timeout" || req.Thread["template"] != "override" || req.AckTimeoutNotice == nil || *req.AckTimeoutNotice != "notice" || req.Buttons == nil || req.Draft == nil {
		t.Fatalf("missing draft settings %+v", req)
	}
	for _, want := range []string{`"id":"MB0000000000AB"`, `"template":{"slot":"custom_text","substituted":true}`, `"diagnostic":"template_execution_failed"`} {
		if !strings.Contains(string(a.body), want) {
			t.Fatalf("missing %s: %s", want, a.body)
		}
	}
}

type linkProfileRenderer struct{ fakeTemplates }

func (f *linkProfileRenderer) PreviewProfile(_ context.Context, req messages.ProfileRequest) (messages.ProfilePreview, error) {
	f.profiles = append(f.profiles, req)
	return messages.ProfilePreview{Sample: messages.SampleExample, Sections: []messages.ProfileSection{
		{ID: req.Blocks[0].ID, Status: "rendered", Output: "Heading"},
		{ID: req.Blocks[1].ID, Status: "rendered", Block: messages.ProfileBlock{ID: req.Blocks[1].ID, Kind: "alerts", Rows: []messages.ProfileRow{
			{AlertID: 42, Episode: 2, IntegrationID: "NT0000000000AA", Fingerprint: "fp", Labels: []messages.ProfileValue{{Key: "pod", Values: []string{"pod-1"}}}},
		}}},
		{ID: req.Blocks[2].ID, Status: "rendered", Diagnostic: "link_rule_failed", Links: &messages.ProfileLinkBlock{Placement: "label", Items: []messages.ProfileLinkTarget{
			{ProfileLink: messages.ProfileLink{Kind: "link_rule", Name: "Logs", Href: "https://logs/pod-1"}, RuleID: ruleID, BlockID: req.Blocks[1].ID, Inline: true, RowIndex: new(0), LabelIndex: new(0), ValueIndex: new(0)},
			{ProfileLink: messages.ProfileLink{Kind: "source", Name: "Source", Href: "https://source/"}, BlockID: req.Blocks[1].ID, RowIndex: new(0)},
		}}},
	}}, nil
}

func TestMessageProfileLinksPreviewAPI(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	tokens.idents[fullToken].Permissions = []auth.Permission{"templates:preview"}
	f := &linkProfileRenderer{}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization, x.srv.links = f, &fakeProfiles{}, newFakeOrganization(), &fakeLinks{}
	body := `{"channel":"mattermost","document":{"blocks":[{"id":"MB0000000000AA","kind":"heading","settings":{}},
	{"id":"MB0000000000AB","kind":"alerts","settings":{}},{"id":"MB0000000000AC","kind":"links","settings":{"rules":["` + ruleID + `"],"placement":"label"}}]}}`
	post := func(v string) answer { return x.as(t, fullToken, http.MethodPost, draftPreviewURL, v) }
	if a := post(body); a.status != http.StatusForbidden || !strings.Contains(string(a.body), "link-rules:read") || strings.Contains(string(a.body), ruleID) {
		t.Fatalf("permission %d %s", a.status, a.body)
	}
	tokens.idents[fullToken].Permissions = append(tokens.idents[fullToken].Permissions, "link-rules:read")
	if a := post(strings.ReplaceAll(body, ruleID, "KR0000000000AA")); a.status != http.StatusNotFound {
		t.Fatalf("unknown ID %d %s", a.status, a.body)
	}
	if a := post(strings.ReplaceAll(body, `"label"`, `"bogus"`)); a.status != http.StatusUnprocessableEntity || !strings.Contains(string(a.body), "/settings/placement") || len(f.profiles) != 0 {
		t.Fatalf("placement %d %s", a.status, a.body)
	}
	a := post(body)
	if a.status != http.StatusOK || len(f.profiles) != 1 || strings.Contains(string(a.body), `"alert_id":`) {
		t.Fatalf("preview %d %s", a.status, a.body)
	}
	for _, want := range []string{`"diagnostic":"link_rule_failed"`, `"placement":"label"`, `"block_id":"MB0000000000AB"`, `"row_index":0`, `"label_index":0`, `"value_index":0`, `"inline":true`, `"href":"https://logs/pod-1"`, `"link_rule_id":"` + ruleID + `"`, `"episode":2`} {
		if !strings.Contains(string(a.body), want) {
			t.Fatalf("missing %s in %s", want, a.body)
		}
	}
	if strings.Count(string(a.body), `"link_rule_id"`) != 1 {
		t.Fatalf("Source acquired rule ID: %s", a.body)
	}
}

type threadPreviewRenderer struct{ fakeTemplates }

func (f *threadPreviewRenderer) PreviewProfile(_ context.Context, req messages.ProfileRequest) (messages.ProfilePreview, error) {
	f.profiles = append(f.profiles, req)
	return messages.ProfilePreview{Sample: messages.SampleAlertGroup, Output: "safe", ThreadEvent: &messages.ThreadPresentation{
		Kind: req.Event, Notice: "safe", TimelineEntryID: req.TimelineEntryID, Degraded: true, Buttons: &messages.ButtonBlock{Items: []messages.ProfileButton{{Command: "still_on_it", Label: "Still on it"}}}},
		Sections: []messages.ProfileSection{{ID: req.Blocks[0].ID, Status: "hidden"}}}, nil
}

func TestMessageProfileThreadPreviewAPI(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	token := tokens.idents[fullToken]
	token.Permissions = []auth.Permission{"templates:preview"}
	f := &threadPreviewRenderer{}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = f, &fakeProfiles{}, newFakeOrganization()
	const group = `"alert_group_id":"AG0000000000AA",`
	const sample = group + `"event":"reminder","timeline_entry_id":"TE0000000000AB",`
	post := func(options, thread string) answer {
		return x.as(t, fullToken, http.MethodPost, draftPreviewURL, `{"channel":"telegram",`+options+`"document":{"blocks":[{"id":"MB0000000000AA","kind":"heading","settings":{}},{"id":"MB0000000000AB","kind":"alerts","settings":{"limit":4}}],"thread":`+thread+`}}`)
	}
	for _, p := range []auth.Permission{"alert-groups:read", "alerts:read"} {
		if a := post(sample, "{}"); a.status != http.StatusForbidden || len(f.profiles) > 0 || !strings.Contains(string(a.body), string(p)) {
			t.Fatalf("without %s: %d %s", p, a.status, a.body)
		}
		token.Permissions = append(token.Permissions, p)
	}
	if a := post(group+`"event":"paged","timeline_entry_id":"TE0000000000AB",`, "{}"); a.status != http.StatusForbidden || !strings.Contains(string(a.body), "destinations:read") {
		t.Fatalf("unprotected Page: %d %s", a.status, a.body)
	}
	for _, bad := range []string{group + `"event":"reminder","timeline_entry_id":"NE0000000000AB",`, group + `"timeline_entry_id":"TE0000000000AB",`, `"event":"reminder","timeline_entry_id":"TE0000000000AB",`, sample + `"republication":true,`, `"event":"alerts_added","republication":true,`} {
		if a := post(bad, "{}"); a.status != http.StatusUnprocessableEntity || len(f.profiles) > 0 {
			t.Fatalf("accepted %s: %d %s", bad, a.status, a.body)
		}
	}
	for _, bad := range []string{`{"links_enabled":"yes"}`, `{"placement":"other"}`, `{"rules":"all"}`} {
		if a := post(sample, bad); a.status != http.StatusUnprocessableEntity || len(f.profiles) > 0 {
			t.Fatalf("accepted %s: %d %s", bad, a.status, a.body)
		}
	}
	a := post(sample, `{"placement":"shared","links_enabled":false}`)
	if a.status != 200 || len(f.profiles) != 1 || f.profiles[0].TimelineEntryID != "TE0000000000AB" || f.profiles[0].Event != "reminder" || f.profiles[0].Thread["links_enabled"] != false || f.profiles[0].Thread["placement"] != "shared" || f.profiles[0].Thread["limit"] != float64(4) {
		t.Fatalf("request %d %s %+v", a.status, a.body, f.profiles)
	}
	for _, key := range []string{`"thread_event"`, `"timeline_entry_id":"TE0000000000AB"`, `"degraded":true`, `"notice":"safe"`, `"label":"Still on it"`} {
		if !strings.Contains(string(a.body), key) || strings.Contains(string(a.body), "event_seq") || strings.Contains(string(a.body), "action_id") {
			t.Fatalf("preview %s", a.body)
		}
	}
	if a := post(`"republication":true,`, "{}"); a.status != 200 || len(f.profiles) != 2 || f.profiles[1].Event != messages.Republication {
		t.Fatalf("pointer %d %s", a.status, a.body)
	}
}

type budgetProfileRenderer struct{ fakeTemplates }

func (f *budgetProfileRenderer) PreviewProfile(_ context.Context, in messages.ProfileRequest) (messages.ProfilePreview, error) {
	f.profiles = append(f.profiles, in)
	return messages.ProfilePreview{Sample: messages.SampleExample,
		Sections:    []messages.ProfileSection{{ID: in.Blocks[0].ID, Status: "rendered", Output: "heading"}, {ID: in.Blocks[1].ID, Status: "hidden"}},
		Budget:      messages.ProfileRenderBudget{Used: 300, Limit: in.BridgeLimit, Fits: true, RequestBytes: 800, TitleLength: 8, Basis: "bridge_cached", Unit: "code_points"},
		Diagnostics: []messages.BlockDiagnostic{{BlockID: in.Blocks[1].ID, Stage: "optional", Reason: "block_removed"}, {BlockID: in.Blocks[0].ID, Stage: "title", Reason: "title_shortened"}}}, nil
}

func TestMessageProfileBudgetPreviewAPI(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	f := &budgetProfileRenderer{}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = f, &fakeProfiles{}, newFakeOrganization()
	x.srv.destinations = &fakeDestinations{list: []destinations.Destination{{PublicID: "DSAAAAAAAAAAA2", Version: 2, Type: destinations.TypeBridge, Connection: new("CNAAAAAAAAAAA2")}}}
	x.srv.connections = &fakeConnections{list: []connections.Connection{{PublicID: "CNAAAAAAAAAAA2", Type: connections.TypeBridge,
		BridgeInfo: json.RawMessage(`{"capabilities":{},"limits":{"max_body_length":723,"edit_max_age_seconds":null}}`)}}}
	request := `{"channel":"bridge","destination_id":"DSAAAAAAAAAAA2","document":{"blocks":[
		{"id":"MB0000000000AA","kind":"heading","settings":{}},
		{"id":"MB0000000000AB","kind":"custom_text","settings":{"text":"demo","priority":"low"}}]}}`
	preview := func(body string) answer { return x.as(t, fullToken, http.MethodPost, draftPreviewURL, body) }
	tokens.idents[fullToken].Permissions = []auth.Permission{"templates:preview"}
	if a := preview(request); a.status != http.StatusForbidden || len(f.profiles) != 0 {
		t.Fatalf("unauthorized Destination: %d %s", a.status, a.body)
	}
	tokens.idents[fullToken].Permissions = []auth.Permission{"templates:preview", "destinations:read"}
	bound := strings.Replace(request, `"channel"`, `"destination_etag":"\"2\"","channel"`, 1)
	if a := preview(strings.Replace(bound, `"destination_id":"DSAAAAAAAAAAA2",`, "", 1)); a.status != http.StatusUnprocessableEntity || !strings.Contains(string(a.body), "/destination_id") {
		t.Fatalf("missing Destination: %d %s", a.status, a.body)
	}
	if a := preview(strings.Replace(bound, `\"2\"`, `\"1\"`, 1)); a.status != http.StatusPreconditionFailed || len(f.profiles) != 0 {
		t.Fatalf("stale Destination: %d %s", a.status, a.body)
	}
	if a := preview(strings.Replace(request, `"low"`, `"urgent"`, 1)); a.status != http.StatusUnprocessableEntity || !strings.Contains(string(a.body), "/settings/priority") || len(f.profiles) != 0 {
		t.Fatalf("bad priority: %d %s", a.status, a.body)
	}
	a := preview(bound)
	if a.status != http.StatusOK || len(f.profiles) != 1 || f.profiles[0].BridgeLimit != 723 {
		t.Fatalf("authorized cache: %d %s %+v", a.status, a.body, f.profiles)
	}
	out := a.json(t)
	d := out["diagnostics"].([]any)
	b := out["budget"].(map[string]any)
	if len(d) != 2 || d[0].(map[string]any)["block_id"] != "MB0000000000AB" || d[1].(map[string]any)["block_id"] != "MB0000000000AA" ||
		b["basis"] != "bridge_cached" || b["request_bytes"] != float64(800) || b["title_length"] != float64(8) || b["blocks"] != nil {
		t.Fatalf("editor response: %s", a.body)
	}
	x.srv.connections = nil
	if a := preview(strings.Replace(request, "bridge", "telegram", 1)); a.status != http.StatusOK || f.profiles[1].BridgeLimit != 0 {
		t.Fatalf("non-Bridge request: %d %s", a.status, a.body)
	}
}

func (f *fakeProfiles) CheckDraft(_ context.Context, a messageprofiles.DraftAccess) error {
	f.access = &a
	return f.writeErr
}

func TestSimulationPermissionsBeforeReads(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	profiles, render := &fakeProfiles{}, &fakeTemplates{}
	x.srv.messageProfiles, x.srv.templates = profiles, render
	const body = `{"channel":"telegram","source":{"alert_group_id":"AG0000000000AA"},
		"profile_id":"MP0000000000AA","route_id":"RT0000000000AA","destination_id":"DS0000000000AA",
		"route_channels":{"bridge":{"blocks":[{"id":"MB0000000000AB","kind":"links","settings":{"rules":["KRAAAAAAAAAAAA"]}}]}}}`
	all := []auth.Permission{"templates:preview", "alerts:read", "alert-groups:read", "routes:read",
		"message-profiles:read", "destinations:read", "link-rules:read"}
	for _, token := range []string{fullToken, serviceToken} {
		for i, skipped := range all {
			tokens.idents[token].Permissions = append(append([]auth.Permission{}, all[:i]...), all[i+1:]...)
			a := x.as(t, token, http.MethodPost, draftPreviewURL, body)
			if a.status != http.StatusForbidden || !strings.Contains(string(a.body), string(skipped)) ||
				strings.Contains(string(a.body), "0000000000AA") || profiles.reads != 0 || len(render.profiles) != 0 {
				t.Fatalf("missing %s: %d %s", skipped, a.status, a.body)
			}
		}
	}
}

const simulationJSON = `"source":{"alertmanager":{"groupKey":"sample","status":"firing","alerts":[
	{"status":"firing","labels":{"pod":"a"},"annotations":{"summary":"up"},"startsAt":"2026-10-12T03:00:00Z","endsAt":"0001-01-01T00:00:00Z"}]}}`

func TestSimulationProblems(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	f := &fakeTemplates{}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = f, &fakeProfiles{}, newFakeOrganization()
	tokens.idents[fullToken].Permissions = []auth.Permission{"templates:preview", "alert-groups:read", "alerts:read", "destinations:read"}
	x.srv.destinations = &fakeDestinations{list: []destinations.Destination{{PublicID: "DS0000000000AA", Type: destinations.TypeBridge, Version: 2}}}
	post := func(fields string) answer {
		return x.as(t, fullToken, http.MethodPost, draftPreviewURL, strings.TrimSuffix(minimalDraft, "}")+","+fields+"}")
	}
	const example = `"source":{"example":"single_alert"}`
	const prefix = "/source/alertmanager/alerts/0/"
	for _, c := range []struct {
		fields string
		status int
		path   string
	}{
		{`"source":{}`, 400, "/source"},
		{example + "," + simulationJSON, 400, "/source"},
		{simulationJSON + "," + example, 400, "/source"},
		{example + `,"source":{"alert_group_id":"AG0000000000AA"}`, 400, "/source"},
		{`"source":{"example":"single_alert","alert_group_id":"AG0000000000AA"}`, 400, "/source"},
		{`"simulation":{}`, 422, "/simulation"},
		{example + `,"alert_group_id":"AG0000000000AA"`, 422, "/alert_group_id"},
		{example + `,"stored_snapshot_id":"SS0000000000AA"`, 422, "/stored_snapshot_id"},
		{example + `,"event":"reminder"`, 422, "/event"},
		{example + `,"timeline_entry_id":"TE0000000000AA"`, 422, "/timeline_entry_id"},
		{example + `,"republication":false`, 422, "/republication"},
		{example + `,"simulation":{"resolved_indices":[],"resolved_count":0}`, 422, "/simulation/resolved_indices"},
		{example + `,"simulation":{"alert_count":1001}`, 400, "/simulation/alert_count"},
		{example + `,"destination_id":"DS0000000000AA"`, 422, "/destination_id"},
		{example + `,"destination_id":"DS0000000000AA","destination_etag":"\"1\""`, 412, ""},
		{`"source":{"alertmanager":{"groupKey":"a","status":"firing","alerts":[]}}`, 422, "/source/alertmanager/alerts"},
		{strings.Replace(simulationJSON, `"sample"`, `""`, 1), 422, "/source/alertmanager/groupKey"},
		{strings.Replace(simulationJSON, `"pod":"a"`, "", 1), 422, prefix + "labels"},
		{strings.Replace(simulationJSON, `"pod"`, `" "`, 1), 422, prefix + "labels/"},
		{strings.Replace(simulationJSON, `"pod":"a"`, `"pod":false`, 1), 400, prefix + "labels"},
		{strings.Replace(simulationJSON, `"summary"`, `""`, 1), 422, prefix + "annotations/"},
		{strings.Replace(simulationJSON, `"up"`, "123", 1), 400, prefix + "annotations"},
		{strings.Replace(simulationJSON, `"alerts"`, `"groupLabels":{" ":"x"},"alerts"`, 1), 422, "/source/alertmanager/groupLabels/"},
		{strings.Replace(simulationJSON, "2026-10-12T03:00:00Z", "0001-01-01T00:00:00Z", 1), 422, prefix + "startsAt"},
		{strings.Replace(simulationJSON, "0001-01-01T00:00:00Z", "bad", 1), 422, prefix + "endsAt"},
		{strings.Replace(simulationJSON, "0001-01-01T00:00:00Z", "2026-10-12T4:00:00Z", 1), 422, prefix + "endsAt"},
		{strings.Replace(simulationJSON, "0001-01-01T00:00:00Z", "2026-10-12T04:00:00,1Z", 1), 422, prefix + "endsAt"},
		{strings.Replace(simulationJSON, "0001-01-01T00:00:00Z", "2026-10-12T04:00:00-24:00", 1), 422, prefix + "endsAt"},
		{strings.Replace(simulationJSON, "0001-01-01T00:00:00Z", "2026-10-12T04:00:00-00:60", 1), 422, prefix + "endsAt"},
		{strings.Replace(simulationJSON, "0001-01-01T00:00:00Z", "2025-01-01T00:00:00Z", 1), 422, prefix + "endsAt"},
		{strings.ReplaceAll(simulationJSON, "firing", "resolved"), 422, prefix + "endsAt"},
		{strings.Replace(simulationJSON, `"up"`, `"`+strings.Repeat("x", 1<<20)+`"`, 1), 413, ""},
	} {
		a := post(c.fields)
		want := c.path
		if want == "/source" || want == prefix+"endsAt" {
			want = `"pointer":"` + want + `"`
		}
		if a.status != c.status || !strings.Contains(string(a.body), want) || len(f.profiles) != 0 {
			t.Errorf("want %d at %s: %d %s", c.status, c.path, a.status, a.body)
		}
	}
	f.profileErr = messages.ErrDetailsRemoved
	if a := post(`"source":{"alert_group_id":"AG0000000000AA"}`); a.status != 422 || !strings.Contains(string(a.body), "/source/alert_group_id") {
		t.Fatalf("expired: %d %s", a.status, a.body)
	}
	f.profileErr = messages.ErrNotFound
	if a := post(`"source":{"alert_group_id":"AG0000000000AA"}`); a.status != 404 || strings.Contains(string(a.body), "AG0000000000AA") {
		t.Fatalf("foreign: %d %s", a.status, a.body)
	}
}

type simulationRenderer struct {
	fakeTemplates
	duringRender func()
	link         string
}

func (f *simulationRenderer) PreviewProfile(_ context.Context, in messages.ProfileRequest) (messages.ProfilePreview, error) {
	f.profiles = append(f.profiles, in)
	if f.duringRender != nil {
		f.duringRender()
	}
	s := in.Simulation
	const text = "sample https://example.org/?secret=never-show"
	head := &messages.HeaderBlock{Text: text, Emoji: "🟢", Color: "#009900", Status: "firing", URL: "https://example.org"}
	part := messages.ProfileBlock{ID: "MB0000000000AA", Kind: "heading", Header: head}
	root := messages.ProfilePreview{Sample: "alertmanager", State: &messages.PreviewState{Status: s.Status, Language: "en", Firing: 1, StartedAt: s.Webhook.Alerts[0].StartsAt},
		Output: text, Sections: []messages.ProfileSection{{ID: part.ID, Block: part, Output: text, Status: "rendered"}},
		Message: messages.Message{Kind: messages.KindRoot, Language: "en", Blocks: []messages.ProfileBlock{part}}}
	reply := messages.ProfilePreview{ThreadEvent: &messages.ThreadPresentation{Kind: s.Event, Notice: text},
		Sections: []messages.ProfileSection{{ID: part.ID, Status: "hidden"}},
		Message:  messages.Message{Kind: messages.KindReply, Language: "en", Blocks: []messages.ProfileBlock{{Kind: "thread_event", Source: s.Event, Text: text}}}}
	if f.link != "" {
		link := messages.ProfileLink{Kind: "source", Name: "Source", Href: f.link}
		block := messages.ProfileBlock{ID: "MB0000000000AB", Kind: "links", Links: []messages.ProfileLink{link}}
		section := messages.ProfileSection{ID: block.ID, Block: block, Status: "rendered",
			Links: &messages.ProfileLinkBlock{Placement: "shared", Items: []messages.ProfileLinkTarget{{ProfileLink: link, BlockID: block.ID}}}}
		root.Message.Blocks = append(root.Message.Blocks, block)
		reply.Message.Blocks[0].Links = block.Links
		root.Sections = append(root.Sections, section)
		reply.Sections = append(reply.Sections, section)
	}
	root.Budget = messages.MeasureProfile(in.Format, in.BridgeLimit, in.NativePayload(root))
	reply.Budget = messages.MeasureProfile(in.Format, in.BridgeLimit, in.NativePayload(reply))
	root.Reply = &reply
	return root, nil
}

func TestSimulationPayloadAPI(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	f := &simulationRenderer{}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = f, &fakeProfiles{}, newFakeOrganization()
	tokens.idents[fullToken].Permissions = []auth.Permission{"templates:preview"}
	for i, channel := range []string{"telegram", "bridge", "slack", "mattermost"} {
		body := strings.TrimSuffix(strings.Replace(minimalDraft, "telegram", channel, 1), "}") + "," + simulationJSON +
			`,"simulation":{"status":"firing","resolved_indices":[],"event":"reminder"}}`
		a := x.as(t, fullToken, http.MethodPost, draftPreviewURL, body)
		if a.status != http.StatusOK || len(f.profiles) != i+1 || strings.Contains(string(a.body), "never-show") {
			t.Fatalf("%s: %d %s", channel, a.status, a.body)
		}
		in := f.profiles[i]
		if in.Test || in.Event != "" || in.Simulation.ResolvedIndices == nil || in.Simulation.Webhook.Alerts[0].Labels["pod"] != "a" {
			t.Fatalf("wrong input %+v", in)
		}
		root := a.json(t)
		reply := root["reply"].(map[string]any)
		if root["sample"] != "alertmanager" || root["state"].(map[string]any)["firing_count"] != float64(1) ||
			root["thread_event"] != nil || reply["thread_event"].(map[string]any)["kind"] != "reminder" {
			t.Fatalf("wrong result %s", a.body)
		}
		for _, result := range []map[string]any{root, reply} {
			tech := result["technical"].(map[string]any)
			if tech["assumed_limits"] != (channel == "bridge") || len(tech["payload"].(map[string]any)) == 0 ||
				result["budget"].(map[string]any)["basis"] != "payload" || result["diagnostics"] == nil {
				t.Fatalf("bad payload %s", a.body)
			}
		}
	}
}

func TestSimulationWebhookEndTimes(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	f := &simulationRenderer{}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = f, &fakeProfiles{}, newFakeOrganization()
	tokens.idents[fullToken].Permissions = []auth.Permission{"templates:preview"}
	for i, tc := range []struct {
		end  string
		want time.Time
	}{
		{"0001-01-01T00:00:00Z", time.Time{}},
		{"2026-10-12T09:15:00.123400+05:30", time.Date(2026, 10, 12, 3, 45, 0, 123400000, time.UTC)},
	} {
		source := strings.Replace(simulationJSON, "0001-01-01T00:00:00Z", tc.end, 1)
		body := strings.TrimSuffix(minimalDraft, "}") + "," + source + `,"simulation":{"status":"firing","event":"reminder"}}`
		a := x.as(t, fullToken, http.MethodPost, draftPreviewURL, body)
		if a.status != http.StatusOK || len(f.profiles) != i+1 {
			t.Fatalf("valid endsAt %s: %d %s", tc.end, a.status, a.body)
		}
		if got := f.profiles[i].Simulation.Webhook.Alerts[0].EndsAt; got != tc.want {
			t.Fatalf("endsAt %s: got %v, want %v", tc.end, got, tc.want)
		}
	}
}

func TestSimulationCalendarErrors(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	f := &fakeTemplates{}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = f, &fakeProfiles{}, newFakeOrganization()
	tokens.idents[fullToken].Permissions = []auth.Permission{"templates:preview"}
	const impossible = "2026-02-30T03:00:00Z"
	second := `,{"status":"firing","labels":{"pod":"b"},"startsAt":"` + impossible + `"}]`
	for path, fields := range map[string]string{
		"/source/alertmanager/alerts/0/startsAt": strings.Replace(simulationJSON, "2026-10-12T03:00:00Z", impossible, 1),
		"/source/alertmanager/alerts/1/startsAt": strings.Replace(simulationJSON, "]", second, 1),
		"/simulation/started_at":                 simulationJSON + `,"simulation":{"started_at":"` + impossible + `"}`,
		"/simulation/resolved_at":                simulationJSON + `,"simulation":{"status":"resolved","resolved_at":"` + impossible + `"}`,
	} {
		body := strings.TrimSuffix(minimalDraft, "}") + "," + fields + "}"
		a := x.as(t, fullToken, http.MethodPost, draftPreviewURL, body)
		if a.status != http.StatusBadRequest || !strings.Contains(string(a.body), `"pointer":"`+path+`"`) ||
			strings.Contains(string(a.body), impossible) || len(f.profiles) != 0 {
			t.Fatalf("expected 400 at %s before rendering, got %d %s", path, a.status, a.body)
		}
	}
}

func TestSimulationOrganizationVersion(t *testing.T) {
	for _, destination := range []string{"", `,"destination_id":"DS0000000000AA"`} {
		x, tokens, _, _ := newTokensAPI(t)
		f, org := &simulationRenderer{}, newFakeOrganization()
		dests := &fakeDestinations{list: []destinations.Destination{{PublicID: "DS0000000000AA", Type: destinations.TypeTelegram,
			Version: 2, OrganizationButtons: org.org.Buttons}}}
		x.srv.templates, x.srv.messageProfiles, x.srv.organization, x.srv.destinations = f, &fakeProfiles{}, org, dests
		tokens.idents[fullToken].Permissions = []auth.Permission{"templates:preview", "destinations:read"}
		body := strings.TrimSuffix(minimalDraft, "}") + "," + simulationJSON + destination + `,"simulation":{"status":"firing","event":"reminder"}}`
		f.duringRender = func() {
			// A single Organization edit changes both the inherited
			// buttons and the settings visible in the render transaction.
			org.org.Version++
			org.org.Buttons = buttons.Set{}
			org.org.MessageLabelExclusions = []string{"private"}
			dests.list[0].OrganizationButtons = org.org.Buttons
		}
		post := func() answer { return x.as(t, fullToken, http.MethodPost, draftPreviewURL, body) }
		if a := post(); a.status != http.StatusPreconditionFailed || len(f.profiles) != 1 || !f.profiles[0].Buttons.All ||
			strings.Contains(string(a.body), "technical") || strings.Contains(string(a.body), "never-show") {
			t.Fatalf("mixed Organization versions: %d %s", a.status, a.body)
		}
		f.duringRender = nil
		if a := post(); a.status != http.StatusOK || len(f.profiles) != 2 || f.profiles[1].Buttons.All {
			t.Fatalf("retry: %d %s", a.status, a.body)
		}
	}
}

func TestSimulationBridgeMasksBothLayouts(t *testing.T) {
	x, tokens, _, _ := newTokensAPI(t)
	tokens.idents[fullToken].Permissions = []auth.Permission{"templates:preview", "destinations:read"}
	f := &simulationRenderer{link: "https://example.org/runbook?token=sample(part)synthetic-tail&panel=42"}
	x.srv.templates, x.srv.messageProfiles, x.srv.organization = f, &fakeProfiles{}, newFakeOrganization()
	x.srv.destinations = &fakeDestinations{list: []destinations.Destination{{PublicID: "DSAAAAAAAAAAA2", Version: 2,
		Type: destinations.TypeBridge, Connection: new("CNAAAAAAAAAAA2"), BridgeChannelID: new("channel")}}}
	x.srv.connections = &fakeConnections{list: []connections.Connection{{PublicID: "CNAAAAAAAAAAA2", Type: connections.TypeBridge,
		BridgeInfo: json.RawMessage(`{"capabilities":{"structured_blocks":true},"limits":{"max_body_length":1500,"edit_max_age_seconds":null}}`)}}}
	body := `{"channel":"bridge","destination_id":"DSAAAAAAAAAAA2","document":{"blocks":[
		{"id":"MB0000000000AA","kind":"heading","settings":{}},{"id":"MB0000000000AB","kind":"links","settings":{}}]},` +
		simulationJSON + `,"simulation":{"status":"firing","event":"ack_timeout"}}`
	a := x.as(t, fullToken, http.MethodPost, draftPreviewURL, body)
	if a.status != http.StatusOK || strings.Contains(string(a.body), "synthetic-tail") || strings.Contains(string(a.body), "never-show") {
		t.Fatalf("unsafe Bridge response: %d %s", a.status, a.body)
	}
	type obj = map[string]any
	root := a.json(t)
	const masked = "https://example.org/runbook?token=[redacted]&panel=42"
	for _, result := range []obj{root, root["reply"].(obj)} {
		section := result["sections"].([]any)[1].(obj)
		href := section["links"].(obj)["items"].([]any)[0].(obj)["href"]
		wire := result["technical"].(obj)["payload"].(obj)
		block := wire["layout"].(obj)["blocks"].([]any)[0].(obj)
		if href != masked || block["links"].([]any)[0].(obj)["url"] != masked || !strings.Contains(wire["body"].(string), "panel=42") {
			t.Fatalf("Bridge URL and visible text: %v / %v", href, wire)
		}
	}
}

// Give the two independently rendered messages opposite budgets.
type editorReplyRenderer struct {
	simulationRenderer
	fits bool
}

func (f *editorReplyRenderer) PreviewProfile(ctx context.Context, in messages.ProfileRequest) (messages.ProfilePreview, error) {
	p, err := f.simulationRenderer.PreviewProfile(ctx, in)
	if err == nil {
		p.Budget.Fits, p.Reply.Budget.Fits = !f.fits, f.fits
	}
	return p, err
}

func TestMessageProfileEditorRoot(t *testing.T) {
	x, fd, _ := newDestinationsAPI(t)
	id := x.srv.tokens.(*fakeTokens).idents[fullToken]
	id.Permissions = []auth.Permission{"destinations:test", "destinations:read", "templates:preview"}
	ctx := auth.WithIdentity(t.Context(), id)
	render := &budgetProfileRenderer{}
	x.srv.messageProfiles, x.srv.templates, x.srv.organization = &fakeProfiles{}, render, newFakeOrganization()
	fd.list = []destinations.Destination{{ID: 5, PublicID: mattermostID, Version: 2, Type: destinations.TypeBridge,
		Connection: new("CNAAAAAAAAAAA2"), BridgeChannelID: new("actual")}}
	x.srv.connections = &fakeConnections{list: []connections.Connection{{ID: 7, Version: 8, PublicID: "CNAAAAAAAAAAA2", Type: connections.TypeBridge,
		BridgeInfo: json.RawMessage(`{"limits":{"max_body_length":823,"edit_max_age_seconds":null}}`)}}}
	var draft gen.MessageProfileDraft
	data := strings.Replace(editorDraft, `"channel":"mattermost"`,
		`"channel":"bridge","source":{"example":"single_alert"},"simulation":{"event":"reminder"}`, 1)
	if err := json.Unmarshal([]byte(data), &draft); err != nil {
		t.Fatal(err)
	}
	live := json.RawMessage(`{"capabilities":{},"limits":{"max_body_length":653,"edit_max_age_seconds":null}}`)
	_, access, err := x.srv.editorRender(&draft, "root")(ctx, mattermostID, live)
	if err != nil || len(render.profiles) != 1 || access.DestinationVersion != 2 ||
		access.Chat != "actual" || access.ConnectionID != 7 || access.ConnectionVersion != 8 {
		t.Fatalf("render or binding: %+v, %v", access, err)
	}
	in := render.profiles[0]
	if in.Test || in.Simulation == nil || in.Simulation.Event != "" || in.Simulation.Example != "single_alert" ||
		in.NativePayload == nil || in.BridgeLimit != 653 || in.DestinationID != mattermostID {
		t.Fatal("the editor used a signed test, the simulated reply or the cached Bridge limit")
	}

	reply := &editorReplyRenderer{fits: true}
	x.srv.templates = reply
	var selected gen.MessageProfileDraft
	data = strings.Replace(data, `"source":{"example":"single_alert"}`, simulationJSON, 1)
	if err := json.Unmarshal([]byte(data), &selected); err != nil {
		t.Fatal(err)
	}
	child, binding, err := x.srv.editorRender(&selected, "reminder")(ctx, mattermostID, live)
	if err != nil || child.Message.Kind != messages.KindReply || len(reply.profiles) != 1 ||
		reply.profiles[0].BridgeLimit != 653 || reply.profiles[0].Simulation.Event != "reminder" ||
		binding.Chat != access.Chat || binding.ConnectionVersion != access.ConnectionVersion {
		t.Fatalf("reply used the wrong preview, limits or address: %+v, %v", binding, err)
	}
}
