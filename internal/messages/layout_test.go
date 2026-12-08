// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/links"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/templates"
)

// TestLayoutOf is C-29.FR-8 for the structured content of a Root message: the number alone and the title without it,
// the status by its key and word, the fields, the summary and the description as plain text without CommonMark
// escapes, the key labels with "N values", the Alerts with every listed value, whether it is resolved and the total of
// the Alert Group, the notices with the footer last, and the links with "Open in Muster" first.
func TestLayoutOf(t *testing.T) {
	r := newRenderer(t)
	src := source("firing", 7)
	src.Summary, src.ReopenCount = "Queue *full* on #1", 1
	src.Alerts[0].Labels["namespace"] = "checkout"
	m := r.Root(src, MarkupCommonMark).Message
	l := LayoutOf(m)
	if l.Number != 12 || l.Title != "PodDown" || l.Status != ColourFiring || l.StatusWord != "Firing" ||
		l.Summary != "Queue *full* on #1" || l.Description != "The pods of the shop do not answer." ||
		!slices.Equal(l.Fields, m.Fields) || len(l.Fields) != 4 ||
		!slices.Equal(l.Labels, []Label{{Name: "namespace", Value: "2 values"}, {Name: "cluster", Value: "prod"}}) ||
		!slices.Equal(l.Notices, []string{"🔁 Reopened ×1"}) || l.Owner != nil || len(l.Assignees) != 0 ||
		l.Links[0] != (Link{Text: "Open in Muster", URL: "https://muster.example.org/alert-groups/AGK7M3QX9P2RTA"}) {
		t.Fatalf("layout %+v", l)
	}
	if a := l.Alerts; a == nil || a.Label != "pod" || a.Total != 7 || len(a.Values) != CompactAlertsListed ||
		a.Values[0] != (AlertValue{Value: "p1"}) || slices.ContainsFunc(a.Values, func(v AlertValue) bool {
		return v.Resolved
	}) {
		t.Fatalf("alerts %+v", l.Alerts)
	}
	src = source("firing", 3)
	if a := LayoutOf(r.Root(src, MarkupCommonMark).Message).Alerts; a == nil || len(a.Values) != 3 ||
		a.Values[2] != (AlertValue{Value: "p2", Resolved: true}) || a.Total != 3 {
		t.Fatalf("a resolved Alert %+v", a)
	}
	if one := LayoutOf(r.Root(source("firing", 1), MarkupCommonMark).Message); one.Alerts != nil {
		t.Fatalf("one Alert %+v", one.Alerts)
	}
	ru := source("acknowledged", 3)
	ru.Route.Language, ru.Owner = LanguageRussian, "Алиса"
	if l := LayoutOf(r.Root(ru, MarkupCommonMark).Message); l.StatusWord != T(LanguageRussian, "status.acknowledged", nil) ||
		l.StatusWord == "Acknowledged" || l.StatusWord == "" || l.Owner == nil || l.Owner.Name != "Алиса" {
		t.Fatalf("in Russian %q %+v", l.StatusWord, l.Owner)
	}
}

// TestLayoutOfRouteLayout is C-38.FR-6 and C-38.FR-8 for the structured content: under a Route's layout the fields
// are the layout's in its order, "Firing / total" and a label among them; a hidden block is empty — no fields, an
// empty summary and description, no labels and no Alerts — and the links are "Open in Muster" alone when the other
// links are hidden; HasLayout stays true for the layout and false for a template, a line template and the Fallback
// template under it.
func TestLayoutOfRouteLayout(t *testing.T) {
	r := newRenderer(t)
	src := acSource()
	src.Links = []links.Link{{Kind: links.KindRunbook, URL: "https://runbooks.example.org/x"}}
	ac := acLayout()
	src.Route.Layout = &ac
	l := LayoutOf(r.Root(src, MarkupCommonMark).Message)
	if !slices.Equal(l.Fields, []Label{{Name: "Severity", Value: "critical"},
		{Name: "Started", Value: "2026-10-04 14:05 UTC"}, {Name: "Firing / total", Value: "2 / 3"},
		{Name: "cluster", Value: "2 values"}}) || l.Description != "" || l.Summary != "Pods are down" ||
		!slices.Equal(l.Labels, []Label{{Name: "namespace", Value: "shop"}}) || l.Alerts == nil || len(l.Links) != 2 {
		t.Fatalf("the layout of C-38.AC-2 %+v", l)
	}
	hidden := LayoutSettings{Order: []string{"text", "alerts", "fields", "labels"}, AlertsListed: 5}
	src.Route.Layout = &hidden
	m := r.Root(src, MarkupCommonMark).Message
	l = LayoutOf(m)
	if !HasLayout(m) || l.Fields != nil || l.Summary != "" || l.Description != "" || l.Labels != nil ||
		l.Alerts != nil || len(l.Links) != 1 || l.Links[0].Text != "Open in Muster" || l.Number != 12 ||
		l.StatusWord != "Firing" {
		t.Fatalf("hidden blocks %+v", l)
	}
	for name, change := range map[string]func(*Source){
		"a template":      func(s *Source) { s.Route.RootMessage = ptr("{{ .AlertGroup.Title }}") },
		"a line template": func(s *Source) { s.Route.Line = ptr("{{ .Labels.pod }}") },
		"the fallback":    func(s *Source) { s.Route.RootMessage = ptr("{{ fail }}") },
	} {
		s := acSource()
		s.Route.Layout = &ac
		change(s)
		if m := r.Root(s, MarkupCommonMark).Message; HasLayout(m) {
			t.Errorf("%s has a layout", name)
		}
	}
}

// TestLayoutOfOrder is C-38.FR-6, C-38.AC-2 and C-38.AC-11 for the order of the structured content: in CommonMark it
// is the order of the Route's layout, hidden blocks included — the fields, the text, the Alert list and the key labels
// for the layout of C-38.AC-2, the Alert list first with the key labels hidden and empty for C-38.AC-11, every block of
// a layout that hides them all — and Muster's default spelled out for a Route without a layout of its own, whose
// message carries none; a template, a line template, the Fallback template and a Desired state of an earlier version
// have no layout, so no order.
func TestLayoutOfOrder(t *testing.T) {
	r := newRenderer(t)
	src := acSource()
	if m := r.Root(src, MarkupCommonMark).Message; m.Order != nil ||
		!slices.Equal(LayoutOf(m).Order, []string{"fields", "text", "labels", "alerts"}) {
		t.Fatalf("Muster's default: message %v, layout %v", m.Order, LayoutOf(m).Order)
	}
	ac := acLayout()
	src.Route.Layout = &ac
	if l := LayoutOf(r.Root(src, MarkupCommonMark).Message); !slices.Equal(l.Order,
		[]string{"fields", "text", "alerts", "labels"}) || l.Description != "" || len(l.Fields) != 4 {
		t.Fatalf("the layout of C-38.AC-2 %+v", l)
	}
	ac11 := DefaultLayout(CompactAlertsListed)
	ac11.Order, ac11.ShowLabels = []string{BlockAlerts, BlockFields, BlockText, BlockLabels}, false
	src.Route.Layout = &ac11
	if l := LayoutOf(r.Root(src, MarkupCommonMark).Message); !slices.Equal(l.Order,
		[]string{"alerts", "fields", "text", "labels"}) || l.Labels != nil || l.Alerts == nil || len(l.Fields) != 4 {
		t.Fatalf("the layout of C-38.AC-11 %+v", l)
	}
	hidden := LayoutSettings{Order: []string{"text", "alerts", "fields", "labels"}, AlertsListed: 5}
	src.Route.Layout = &hidden
	if l := LayoutOf(r.Root(src, MarkupCommonMark).Message); !slices.Equal(l.Order, hidden.Order) ||
		l.Fields != nil || l.Summary != "" || l.Labels != nil || l.Alerts != nil {
		t.Fatalf("every block hidden %+v", l)
	}
	for name, change := range map[string]func(*Source){
		"a template":      func(s *Source) { s.Route.RootMessage = ptr("{{ .AlertGroup.Title }}") },
		"a line template": func(s *Source) { s.Route.Line = ptr("{{ .Labels.pod }}") },
		"the fallback":    func(s *Source) { s.Route.RootMessage = ptr("{{ fail }}") },
	} {
		s := acSource()
		s.Route.Layout = &ac11
		change(s)
		if l := LayoutOf(r.Root(s, MarkupCommonMark).Message); l.Order != nil {
			t.Errorf("%s has the order %v", name, l.Order)
		}
	}
	earlier := r.Root(acSource(), MarkupCommonMark).Message
	earlier.StatusWord = ""
	if l := LayoutOf(earlier); l.Order != nil {
		t.Errorf("a Desired state of an earlier version has the order %v", l.Order)
	}
}

// TestLayoutAssignees is C-29.FR-8, C-32.FR-12 and C-32.AC-13 for the people of the layout: before an acknowledgement the
// Assignees in `assignees`, each with the owning Team of their chain, and their footer no notice; after an
// acknowledgement that stopped running chains the Owner without a Team in `owner` and "Escalation chains stopped" the
// last line of the notices, which the early return of the Owner does not swallow; without chains stopped only the
// Owner; a shortened footer leaves the Assignees whole.
func TestLayoutAssignees(t *testing.T) {
	r := newRenderer(t)
	src := source("firing", 1)
	src.ReopenCount = 1
	src.Assignees = []SourceAssignee{{ID: 1, Name: "Ivan", Team: "devops",
		Links: map[string]mentions.User{"bridge:4": {Name: "Ivan", ExternalID: "u-ivan"}}}, {ID: 2, Name: "Petr"}}
	m := r.Root(src, MarkupCommonMark).Message
	l := LayoutOf(m.WithFooterIn("bridge:4", nil))
	if !slices.Equal(l.Assignees, []LayoutPerson{{Name: "Ivan", Team: "devops"}, {Name: "Petr"}}) || l.Owner != nil ||
		!slices.Equal(l.Notices, []string{"🔁 Reopened ×1"}) {
		t.Errorf("before an acknowledgement %+v", l)
	}
	short := m
	short.Footer = ""
	if l := LayoutOf(short); len(l.Assignees) != 2 {
		t.Errorf("a cut footer %+v", l.Assignees)
	}
	ack := source("acknowledged", 1)
	ack.Owner, ack.ChainsStopped = "Ivan", true
	l = LayoutOf(r.Root(ack, MarkupCommonMark).Message)
	if l.Owner == nil || *l.Owner != (LayoutPerson{Name: "Ivan"}) || len(l.Assignees) != 0 ||
		!slices.Equal(l.Notices, []string{"Escalation chains stopped"}) {
		t.Errorf("after an acknowledgement %+v", l)
	}
	ack.ChainsStopped = false
	if l := LayoutOf(r.Root(ack, MarkupCommonMark).Message); len(l.Notices) != 0 || l.Owner == nil {
		t.Errorf("without chains stopped %+v", l)
	}
	ack.Route.Language, ack.ChainsStopped = LanguageRussian, true
	if l := LayoutOf(r.Root(ack, MarkupCommonMark).Message); !slices.Equal(l.Notices,
		[]string{"Цепочки эскалации остановлены"}) {
		t.Errorf("in Russian %+v", l.Notices)
	}
}

// TestLoadAssignees is C-32.FR-12 for the read of a Root message: the Assignees of a firing Alert Group with their
// Teams and Account links, once per person and Team; none for another status; a failing read fails the load.
func TestLoadAssignees(t *testing.T) {
	f := &fakeQueries{group: source("firing", 1)}
	f.group.Assignees = []SourceAssignee{{ID: 1, Name: "Ivan", Team: "devops"}, {ID: 2, Name: "Petr", Team: "payments"},
		{ID: 1, Name: "Ivan", Team: "devops"}, {ID: 1, Name: "Ivan", Team: "search"}}
	r := withFake(t, f)
	r.names = fakeNames{}
	src, err := r.Load(t.Context(), nil, 9)
	if err != nil {
		t.Fatal(err)
	}
	if len(src.Assignees) != 3 || src.Assignees[0].Links["telegram"].ExternalID != "7101" ||
		src.Assignees[1].Links["mattermost:3"].Username != "petr.mm" || src.Assignees[2].Team != "search" {
		t.Errorf("assignees %+v", src.Assignees)
	}
	f.group.Status = "acknowledged"
	if src, err := r.Load(t.Context(), nil, 9); err != nil || src.Assignees != nil {
		t.Errorf("acknowledged %+v %v", src.Assignees, err)
	}
	f.group.Status = "firing"
	r.names = fakeNames{assigneesFail: errBoom}
	if _, err := r.Load(t.Context(), nil, 9); err == nil {
		t.Error("a failing read of the links")
	}
	r.names = nil
	f.fail["ListRenderAssignees"] = errBoom
	if _, err := r.Load(t.Context(), nil, 9); err == nil {
		t.Error("a failing read of the assignees")
	}
	f.group.Assignees = nil
	// An Alert Group without Assignees does not read them: the failing read is not made.
	if src, err := r.Load(t.Context(), nil, 9); err != nil || src.Assignees != nil {
		t.Errorf("none %+v %v", src.Assignees, err)
	}
}

// TestLoadTeams is C-25.FR-6 in the read of a message: the names of the Teams come with the Alert Group, in the order
// they joined, and an Alert Group without a Team has none, an empty list as the read of the Teams gave.
func TestLoadTeams(t *testing.T) {
	f := &fakeQueries{group: source("firing", 1)}
	f.group.Teams = []string{"Search", "Payments"}
	r := withFake(t, f)
	src, err := r.Load(t.Context(), nil, 9)
	if err != nil || !slices.Equal(src.Teams, []string{"Search", "Payments"}) {
		t.Errorf("teams %q, %v", src.Teams, err)
	}
	f.group.Teams = nil
	if src, err := r.Load(t.Context(), nil, 9); err != nil || src.Teams == nil || len(src.Teams) != 0 {
		t.Errorf("no teams %#v, %v", src.Teams, err)
	}
}

// TestLoadFooterUsers is C-12.FR-12 in the read of a message: the users of the footer are read for an Alert Group
// whose footer names one — acknowledged, snoozed or resolved — and not for a firing one, whose footer names nobody.
func TestLoadFooterUsers(t *testing.T) {
	f := &fakeQueries{group: source("firing", 1)}
	r := withFake(t, f)
	r.names = fakeNames{fail: errBoom}
	if src, err := r.Load(t.Context(), nil, 9); err != nil || src.FooterUsers != nil {
		t.Errorf("firing: %+v, %v", src.FooterUsers, err)
	}
	for _, status := range []string{"acknowledged", "snoozed", "resolved"} {
		f.group.Status = status
		r.names = fakeNames{fail: errBoom}
		if _, err := r.Load(t.Context(), nil, 9); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", status, err)
		}
		r.names = fakeNames{}
		if src, err := r.Load(t.Context(), nil, 9); err != nil || len(src.FooterUsers) != 2 {
			t.Errorf("%s: %+v, %v", status, src.FooterUsers, err)
		}
	}
}

// TestHasLayout is C-29.FR-8 and C-29.FR-5: only a Root message of Muster's compact default content has a layout; a
// Route's own root_message template or line template, the Fallback template and a Desired state stored before the compact layout have
// content that only the body holds, and so have none, nor does a Thread reply or a Storm summary; the preview of a
// Route's own template or line template carries no layout either.
func TestHasLayout(t *testing.T) {
	r := newRenderer(t)
	src := source("firing", 3)
	compact := r.Root(src, MarkupCommonMark).Message
	templated := source("firing", 3)
	templated.Route.RootMessage = ptr("{{ .AlertGroup.Title }} is down")
	withTemplate := r.Root(templated, MarkupCommonMark).Message
	fallback := r.fallback(compact, src, LanguageEnglish)
	earlier := compact
	earlier.StatusWord = ""
	lined := source("firing", 3)
	lined.Route.Line = ptr(`{{ .Labels.pod }} is down`)
	withLine := r.Root(lined, MarkupCommonMark).Message
	if withLine.AlertsLine == nil || len(withLine.AlertsLine.Lines) == 0 || HasLayout(withLine) {
		t.Fatalf("a line template %+v %v", withLine.AlertsLine, HasLayout(withLine))
	}
	if !HasLayout(compact) || withTemplate.Body == nil || HasLayout(withTemplate) || HasLayout(fallback) ||
		HasLayout(earlier) || HasLayout(Message{Kind: KindReply, Lines: []string{"x"}}) ||
		HasLayout(Message{Kind: KindStorm, Lines: []string{"x"}}) {
		t.Fatalf("compact %v, template %v, fallback %v, earlier %v", HasLayout(compact), HasLayout(withTemplate),
			HasLayout(fallback), HasLayout(earlier))
	}
	f := &fakeQueries{group: source("firing", 3)}
	pr := withFake(t, f)
	res, err := pr.Preview(t.Context(), PreviewRequest{Kind: TemplateRootMessage, AlertGroupID: "AGK7M3QX9P2RTA",
		Template: "{{ .AlertGroup.Title }} is down", Format: MarkupCommonMark})
	if err != nil || !res.Valid || res.Layout != nil || res.Length == 0 {
		t.Fatalf("the preview of a Route's own template %+v %v", res, err)
	}
	// The preview of a line template is of the kind line, which has no layout; the preview of root_message renders
	// without the Route's line template, as its output does, so its layout is the compact default's.
	f.group.Route.Line = ptr(`{{ .Labels.pod }} is down`)
	res, err = pr.Preview(t.Context(), PreviewRequest{Kind: TemplateLine, AlertGroupID: "AGK7M3QX9P2RTA",
		Template: `{{ .Labels.pod }} is down`, Format: MarkupCommonMark})
	if err != nil || !res.Valid || res.Layout != nil || !strings.Contains(res.Output, "p1 is down") {
		t.Fatalf("the preview of a line template %+v %v", res, err)
	}
	res, err = pr.Preview(t.Context(), PreviewRequest{Kind: TemplateRootMessage, AlertGroupID: "AGK7M3QX9P2RTA",
		Format: MarkupCommonMark})
	if err != nil || res.Layout == nil || strings.Contains(res.Output, "is down") {
		t.Fatalf("the preview of root_message beside a line template %+v %v", res, err)
	}
}

// TestLayoutPeople is C-29.FR-8 and C-29.AC-6 for the people of the layout: in CommonMark, the markup of bridges, an
// acknowledged Alert Group has its Owner by their Muster display name, and the footer of the acknowledgement, which
// names only them, is no notice; every other markup keeps the footer among the notices and has no Owner, and so does
// a snoozed or resolved Alert Group, whose footer names someone else. A footer an adapter chose names its user by the
// Muster display name, never by the adapter's Mention of them.
func TestLayoutPeople(t *testing.T) {
	r := newRenderer(t)
	src := source("acknowledged", 3)
	src.Owner = "Alice <@here>"
	m := r.Root(src, MarkupCommonMark).Message
	if m.Owner != Value("Alice <@here>") {
		t.Fatalf("owner %q", m.Owner)
	}
	l := LayoutOf(m)
	if l.Owner == nil || l.Owner.Name != Value("Alice <@here>") || len(l.Notices) != 0 {
		t.Fatalf("acknowledged %+v %+v", l.Owner, l.Notices)
	}
	for _, markup := range []Markup{MarkupMarkdown, MarkupHTML, MarkupMrkdwn, MarkupPlain} {
		m := r.Root(src, markup).Message
		if l := LayoutOf(m); m.Owner != "" || l.Owner != nil ||
			!slices.Equal(l.Notices, []string{"Acknowledged by " + Value("Alice <@here>")}) {
			t.Errorf("%s: %q %+v %v", markup, m.Owner, l.Owner, l.Notices)
		}
	}
	for _, status := range []string{"firing", "snoozed", "resolved"} {
		src := source(status, 3)
		src.Owner, src.SnoozedBy, src.ResolvedBy, src.ResolvedByKind = "Alice", "Bob", "Bob", "user"
		m := r.Root(src, MarkupCommonMark).Message
		if l := LayoutOf(m); m.Owner != "" || l.Owner != nil || (status != "firing" && len(l.Notices) == 0) {
			t.Errorf("%s: %q %+v %v", status, m.Owner, l.Owner, l.Notices)
		}
	}
	// The colour decides: an Owner left in a message of another status is no person of its layout.
	if l := LayoutOf(Message{Colour: ColourResolved, Owner: "Alice", Footer: "Resolved by Bob"}); l.Owner != nil ||
		!slices.Equal(l.Notices, []string{"Resolved by Bob"}) {
		t.Errorf("resolved with an Owner %+v", l)
	}
	src = source("snoozed", 3)
	src.SnoozedBy = "Bob Brown"
	src.FooterUsers = map[string]mentions.User{"bridge:7": {Name: "Bob Brown", ExternalID: "u-bob",
		DisplayName: "bob"}}
	snoozed := r.Root(src, MarkupCommonMark).Message
	marked := snoozed.WithFooterIn("bridge:7", func(mentions.User) string {
		return "[@bob](muster-mention:m1)"
	})
	if l := LayoutOf(marked); len(l.Notices) != 1 || l.Notices[0] != LayoutOf(snoozed).Notices[0] ||
		l.Notices[0] == "" || templates.StripTokens(l.Notices[0]) != l.Notices[0] {
		t.Errorf("a footer with a Mention %q, without %q", l.Notices, LayoutOf(snoozed).Notices)
	}
	if l := LayoutOf(snoozed.WithFooterIn("bridge:7", nil)); !slices.Equal(l.Notices, LayoutOf(snoozed).Notices) {
		t.Errorf("a footer without a Mention %q", l.Notices)
	}
}

// TestLayoutInTheDesiredState is C-29.FR-8 for the Desired state, whose payload is the JSON of the Message and whose
// hash, in internal/delivery, is the SHA-256 of that payload: the layout of a Message restored from its JSON is the
// layout of the Message, so a layout is never lost between the render and the call; and every change of the layout —
// here the number, which only the envelope's title shows, the total of the Alerts, which the body shows only through
// "…and K more", and the Owner — alters the JSON, and with it the hash, so that it edits the Root message. The hash
// itself is unexported in internal/delivery (encode), which this test cannot reach.
func TestLayoutInTheDesiredState(t *testing.T) {
	r := newRenderer(t)
	src := source("acknowledged", 7)
	src.Owner = "Alice"
	m := r.Root(src, MarkupCommonMark).Message
	payload, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var restored Message
	if err := json.Unmarshal(payload, &restored); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(LayoutOf(restored), LayoutOf(m)) {
		t.Fatalf("restored %+v\nrendered %+v", LayoutOf(restored), LayoutOf(m))
	}
	for name, change := range map[string]func(*Message){
		"number": func(m *Message) { h := *m.Heading; h.Number++; m.Heading = &h },
		"total":  func(m *Message) { a := *m.AlertsLine; a.Total++; m.AlertsLine = &a },
		"owner":  func(m *Message) { m.Owner = "Bob" },
	} {
		cp := m
		change(&cp)
		changed, _ := json.Marshal(cp)
		if reflect.DeepEqual(LayoutOf(cp), LayoutOf(m)) || string(changed) == string(payload) {
			t.Errorf("%s: the layout or the payload did not change", name)
		}
	}
}

// TestLayoutCarriesMaintenanceMark is C-34.FR-11 with C-29.FR-8: the `layout` a bridge receives of a Root message whose
// Alert Group a Maintenance window keeps back carries the mark "In a Maintenance window until {time}" among its
// notices, before the footer's line, in the Root message's data and not only in its rendered text, also once the
// Desired state is stored and read back; the compact default keeps its layout.
func TestLayoutCarriesMaintenanceMark(t *testing.T) {
	r := newRenderer(t)
	src := source("firing", 3)
	src.Unclaimed = true
	m := MaintenanceNote(r.Root(src, MarkupCommonMark).Message, t0.Add(time.Hour))
	payload, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var restored Message
	if err := json.Unmarshal(payload, &restored); err != nil {
		t.Fatal(err)
	}
	const mark = "In a Maintenance window until 2026-10-04 15:05 UTC"
	for _, msg := range []Message{m, restored} {
		l := LayoutOf(msg)
		if !HasLayout(msg) || !slices.Contains(l.Notices, mark) ||
			slices.Index(l.Notices, mark) != slices.Index(l.Notices, T("en", "notice.unclaimed", nil))+1 {
			t.Errorf("the layout's notices %q", l.Notices)
		}
	}
	if !strings.Contains(m.Text(), mark) {
		t.Errorf("the rendered text %q", m.Text())
	}
}

// TestLayoutCarriesReleasedMark is C-34.FR-18 with C-29.FR-8: the `layout` a bridge receives of a Root message first
// published at the release of a Maintenance window carries its mark — "Published after a Maintenance window that ended
// at {time}", or without a time — among its notices, before the footer's line, as the worker adds it to the message of
// each call; the compact default keeps its layout.
func TestLayoutCarriesReleasedMark(t *testing.T) {
	r := newRenderer(t)
	src := source("firing", 3)
	src.Unclaimed = true
	end := t0.Add(time.Hour)
	for _, c := range []struct {
		end  *time.Time
		mark string
	}{
		{&end, "Published after a Maintenance window that ended at 15:05"},
		{nil, "Published after a Maintenance window"},
	} {
		m := ReleasedNote(r.Root(src, MarkupCommonMark).Message, c.end)
		l := LayoutOf(m)
		if !HasLayout(m) || !slices.Contains(l.Notices, c.mark) ||
			slices.Index(l.Notices, c.mark) != slices.Index(l.Notices, T("en", "notice.unclaimed", nil))+1 {
			t.Errorf("the layout's notices %q", l.Notices)
		}
		if !strings.Contains(m.Text(), c.mark) {
			t.Errorf("the rendered text %q", m.Text())
		}
	}
}

// TestOnlyFooterIn is C-12.FR-12 for the Desired state of one Destination: the footer and the user of its identity space
// are kept, those of the other spaces dropped, so that a link there changes nothing it stores; without an entry for the
// space only the footer that names the user by their Muster display name is left, and WithFooterIn lays both out as
// it lays out the message with every space. A message without footers by identity space is returned as it is.
func TestOnlyFooterIn(t *testing.T) {
	token := templates.MentionToken(templates.Token{Name: FooterUserToken})
	m := Message{Footer: "Acknowledged by Alice", Footers: map[string]string{"mattermost:3": "Acknowledged by " + token,
		"telegram": "Acknowledged by " + token}, FooterUsers: map[string]FooterUser{
		"mattermost:3": {Name: "Alice", Username: "alice"}, "telegram": {Name: "Alice", ExternalID: "7001"}}}
	mention := func(u mentions.User) string { return "@" + u.Username + u.ExternalID }
	for _, space := range []string{"mattermost:3", "telegram", "slack:9"} {
		got := m.OnlyFooterIn(space)
		if _, ok := m.Footers[space]; ok != (len(got.Footers) == 1 && len(got.FooterUsers) == 1) ||
			(!ok && (got.Footers != nil || got.FooterUsers != nil)) || got.Footer != m.Footer {
			t.Errorf("%s: %+v", space, got)
		}
		if a, b := m.WithFooterIn(space, mention), got.WithFooterIn(space, mention); a.Footer != b.Footer ||
			a.FooterMention != b.FooterMention || a.FooterName != b.FooterName {
			t.Errorf("%s: laid out %+v, want %+v", space, b, a)
		}
	}
	plain := Message{Footer: "Acknowledged by Alice"}
	if got := plain.OnlyFooterIn("telegram"); !reflect.DeepEqual(got, plain) {
		t.Errorf("a message without footers by space: %+v", got)
	}
}

// TestMaintenanceMarkUnderRouteLayout is C-34.FR-11 and C-34.FR-18 with C-38.FR-6: under a Route's message layout
// that puts the Alert list first, the mark of a kept-back Alert Group and the mark of one published at the release,
// with and without the window's end, stay the last of the notices, which follow every movable block in the layout's
// order and come before the buttons — in Mattermost's Markdown, Telegram's HTML, Slack's mrkdwn and a bridge's
// CommonMark, whose links keep their place before the notices — and the `layout` a bridge receives keeps the Route's
// order beside the mark among its notices.
func TestMaintenanceMarkUnderRouteLayout(t *testing.T) {
	r := newRenderer(t)
	src := acSource()
	src.Unclaimed = true
	l := DefaultLayout(CompactAlertsListed)
	l.Order = []string{BlockAlerts, BlockFields, BlockText, BlockLabels}
	src.Route.Layout = &l
	end := t0.Add(time.Hour)
	for _, c := range []struct {
		name string
		note func(Message) Message
		mark string
	}{
		{"in a window", func(m Message) Message { return MaintenanceNote(m, t0.Add(time.Hour)) },
			"In a Maintenance window until 2026-10-04 15:05 UTC"},
		{"after a window's end", func(m Message) Message { return ReleasedNote(m, &end) },
			"Published after a Maintenance window that ended at 15:05"},
		{"after a window", func(m Message) Message { return ReleasedNote(m, nil) },
			"Published after a Maintenance window"},
	} {
		for _, mk := range []Markup{MarkupMarkdown, MarkupHTML, MarkupMrkdwn, MarkupCommonMark} {
			m := c.note(r.Root(src, mk).Message)
			out := Layout(m, mk)
			at := strings.Index(out, c.mark)
			if at < 0 || m.Notices[len(m.Notices)-1] != c.mark || at > strings.Index(out, "Ack") {
				t.Errorf("%s %s: notices %q\n%s", c.name, mk, m.Notices, out)
				continue
			}
			for _, block := range []string{"pod: p1", "Severity: critical", "Pods are down", "namespace=shop"} {
				if i := strings.LastIndex(out, block); i < 0 || i > at {
					t.Errorf("%s %s: %q is not before the mark\n%s", c.name, mk, block, out)
				}
			}
		}
		got := LayoutOf(c.note(r.Root(src, MarkupCommonMark).Message))
		if !slices.Equal(got.Order, l.Order) || len(got.Notices) == 0 || got.Notices[len(got.Notices)-1] != c.mark {
			t.Errorf("%s: the bridge's layout has the order %v and the notices %q", c.name, got.Order, got.Notices)
		}
	}
}
