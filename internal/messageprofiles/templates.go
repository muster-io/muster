// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"errors"
	"strings"
	"time"

	"github.com/muster-io/muster/internal/templates"
)

// A profile has no sample Route. As for a new Route, use the two firing Alerts
// of the built-in example, never an unrelated Organization's or Route's data.
func example(now time.Time) templates.Data {
	start := now.UTC().Add(-10 * time.Minute)
	d := templates.Data{
		Status: templates.StatusFiring, GroupLabels: templates.KV{"alertname": "HighErrorRate"},
		CommonLabels: templates.KV{"alertname": "HighErrorRate", "cluster": "prod", "namespace": "shop", "severity": "critical"},
		CommonAnnotations: templates.KV{"summary": "Error rate above 5%", "description": "The checkout service answers 5% of requests with errors.",
			"runbook_url": "https://runbooks.example.org/high-error-rate"},
		AlertGroup: templates.AlertGroup{Number: 1, Title: "HighErrorRate", Summary: "Error rate above 5%", Status: "firing", Route: "Example",
			SeverityLevel: "critical", Urgent: true, StartedAt: start, URL: "https://example.org/alert-groups/1"},
	}
	for _, pod := range []string{"checkout-1", "checkout-2"} {
		labels := d.CommonLabels.Remove(nil)
		labels["pod"] = pod
		d.Alerts = append(d.Alerts, templates.Alert{Status: d.Status, Labels: labels, Annotations: d.CommonAnnotations, StartsAt: start,
			GeneratorURL: "https://prometheus.example.org/graph", Fingerprint: "example-" + pod})
	}
	return d
}

// Cache only the dry-run result for the same template and data shape.
// A private template can differ between recipients at the very same path.
// Its output must still be checked against each channel's own format.
func (s *Service) templateCheck() func(map[string]any, *BlockSource, bool) error {
	type key struct {
		text string
		line bool
	}
	multiline := map[key]bool{}
	return func(settings map[string]any, source *BlockSource, line bool) error {
		src, ok := settings["template"].(string)
		if !ok || settings["enabled"] == false {
			return nil
		}
		path := source.paths["template"]
		k := key{src, line}
		multi, checked := multiline[k]
		if !checked {
			var err error
			multi, err = s.dryRun(path, src, line)
			if err != nil {
				return err
			}
			multiline[k] = multi
		}
		// An omitted format renders as B in both the Root message and the Thread.
		if multi && line && (settings["format"] == nil || settings["format"] == "a" || settings["format"] == "b") {
			path := latestField(source.field("template"), source.field("format"), source.field("enabled"))
			return invalid(path, "Formats A and B need single-line output. Use D for multiple lines.")
		}
		return nil
	}
}

// PinnedTemplateCheck is scoped to one save, across all of its recipients.
type PinnedTemplateCheck func(settings map[string]any, line bool) error

// PinnedTemplates checks a newly enabled template without fetching a profile.
func (s *Service) PinnedTemplates() PinnedTemplateCheck {
	check := s.templateCheck()
	return func(settings map[string]any, line bool) error {
		return check(settings, &BlockSource{}, line)
	}
}

func (s *Service) validateDocument(draft Draft) error {
	check := s.templateCheck()
	validate := func(_ string, r Resolved) error {
		for _, b := range r.Blocks {
			if err := check(b.Settings, r.Sources[b.ID], b.Kind == "alerts"); err != nil {
				return err
			}
		}
		return check(r.Thread, &BlockSource{Settings: r.ThreadSources, paths: r.threadPaths}, true)
	}
	if err := draft.eachChannel(validate); err != nil {
		return err
	}
	if len(draft.Document.ProfileChannels) != 0 || len(draft.RouteChannels) != 0 {
		// Also check the common values in isolation when all channels replace
		// them. This includes a Thread inheriting its root Line template.
		r, err := draft.common()
		if err != nil {
			return err
		}
		if err := validate("", r); err != nil {
			return err
		}
	}
	// A profile channel can also provide a narrower format or enable a
	// template. Check the Route's common edit against that parent before
	// a Route channel replaces the edited value.
	if len(draft.Document.ProfileChannels) != 0 && len(draft.RouteChannels) != 0 {
		draft.RouteChannels = nil
		if err := draft.eachChannel(validate); err != nil {
			return err
		}
	}
	if ack := draft.Document.AckTimeoutNotice; ack != nil {
		_, err := s.dryRun("/document/ack_timeout_notice", *ack, false)
		return err
	}
	return nil
}

// Line templates see one Alert at a time, including the second example Alert.
func (s *Service) dryRun(path, src string, line bool) (bool, error) {
	if strings.ContainsRune(src, 0) {
		return false, invalid(path, "Remove the NUL character.")
	}
	if strings.TrimSpace(src) == "" {
		return false, invalid(path, "Supply a template or omit it.")
	}
	tmpl, err := s.sandbox.Parse("message_profile", src)
	multiline := false
	if err == nil {
		data := example(s.business.Now())
		if line {
			for _, alert := range data.Alerts {
				var output string
				output, err = tmpl.Execute(templates.LineData{Alert: alert, AlertGroup: data.AlertGroup})
				if err != nil {
					break
				}
				multiline = multiline || strings.ContainsAny(output, "\r\n\u0085\u2028\u2029")
			}
		} else {
			_, err = tmpl.Execute(data)
		}
	}
	if e, ok := errors.AsType[*templates.Error](err); ok {
		return false, &FieldError{Pointer: path, Code: e.Code, Detail: e.Detail, Line: e.Line, Column: e.Column}
	}
	return multiline, err
}

// CheckTemplateSyntax checks the submitted draft before reading any sample.
// Execution uses the selected sample and produces local editor diagnostics.
func (d Draft) CheckTemplateSyntax(sandbox *templates.Sandbox) error {
	checked := map[string]bool{}
	check := func(path, text string) error {
		if checked[text] {
			return nil
		}
		if strings.TrimSpace(text) == "" || strings.ContainsRune(text, 0) {
			return invalid(path, "Supply a template or omit it.")
		}
		_, err := sandbox.Parse("message_profile", text)
		if e, ok := errors.AsType[*templates.Error](err); ok {
			return &FieldError{Pointer: path, Code: e.Code, Detail: e.Detail, Line: e.Line, Column: e.Column}
		}
		checked[text] = true
		return err
	}
	if ack := d.Document.AckTimeoutNotice; ack != nil {
		if err := check("/document/ack_timeout_notice", *ack); err != nil {
			return err
		}
	}
	return d.eachChannel(func(_ string, r Resolved) error {
		for _, b := range r.Blocks {
			if t, ok := b.Settings["template"].(string); ok {
				if err := check(r.Sources[b.ID].paths["template"], t); err != nil {
					return err
				}
			}
		}
		if t, ok := r.Thread["template"].(string); ok {
			return check(r.threadPaths["template"], t)
		}
		return nil
	})
}
