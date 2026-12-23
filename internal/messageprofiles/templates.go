// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"errors"
	"fmt"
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

// Validate active templates at their source paths. A common block disabled in
// one channel may be enabled in another. Line templates see one Alert at a time.
func (s *Service) validateDocument(draft Draft) error {
	checked := map[string]bool{}
	check := func(path, src string, line bool) error {
		if checked[path] {
			return nil
		}
		checked[path] = true
		if strings.TrimSpace(src) == "" {
			return invalid(path, "Supply a template or omit it.")
		}
		tmpl, err := s.sandbox.Parse("message_profile", src)
		if err == nil {
			data := example(s.business.Now())
			if line {
				for _, alert := range data.Alerts {
					if _, err = tmpl.Execute(templates.LineData{Alert: alert, AlertGroup: data.AlertGroup}); err != nil {
						break
					}
				}
			} else {
				_, err = tmpl.Execute(data)
			}
		}
		if e, ok := errors.AsType[*templates.Error](err); ok {
			return &FieldError{Pointer: path, Code: e.Code, Detail: e.Detail, Line: e.Line, Column: e.Column}
		}
		return err
	}
	if err := draft.eachChannel(func(_ string, r Resolved) error {
		for _, b := range r.Blocks {
			if src, ok := b.Settings["template"].(string); ok && b.Settings["enabled"] != false {
				if err := check(r.Sources[b.ID].paths["template"], src, b.Kind == "alerts"); err != nil {
					return err
				}
			}
		}
		if src, ok := r.Thread["template"].(string); ok && r.Thread["enabled"] != false {
			return check(r.threadPaths["template"], src, true)
		}
		return nil
	}); err != nil {
		return err
	}
	// The common values are themselves configurable even when every channel
	// currently overrides them. Check them before a copy or a later reset.
	for i, b := range draft.Document.Blocks {
		if src, ok := b.Settings["template"].(string); ok && b.Settings["enabled"] != false {
			if err := check(fmt.Sprintf("/document/blocks/%d/settings/template", i), src, b.Kind == "alerts"); err != nil {
				return err
			}
		}
	}
	if src, ok := draft.Document.Thread["template"].(string); ok && draft.Document.Thread["enabled"] != false {
		if err := check("/document/thread/template", src, true); err != nil {
			return err
		}
	}
	if ack := draft.Document.AckTimeoutNotice; ack != nil {
		return check("/document/ack_timeout_notice", *ack, false)
	}
	return nil
}
