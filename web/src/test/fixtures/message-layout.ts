// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// A complete MessageLayout for the web tests: the firing Alert Group #1287 of three KubernetesContainerOOMKilled Alerts
// of C-29's first scenario. A test passes, field by field, only what it cares about.
//
// The message layout of a Route (C-38.FR-2) as the API gives it: Muster's default, and the Route "Infrastructure" with
// or without a layout of its own, for the tests of the editor and its preview.

import type { MessageLayout, Route, RouteMessageLayout } from "../../api/gen/model";

/** Muster's default layout as a read gives it: the fields of C-29, every block shown, five values listed. */
export function routeMessageLayout(
  overrides: Partial<RouteMessageLayout> = {},
): RouteMessageLayout {
  return {
    order: ["fields", "text", "labels", "alerts"],
    fields: [{ field: "severity" }, { field: "route" }, { field: "teams" }, { field: "started" }],
    show_summary: true,
    show_description: true,
    show_labels: true,
    show_alerts: true,
    alerts_listed: 5,
    show_links: true,
    ...overrides,
  };
}

export const LAYOUT_ROUTE_ID = "RT0000000000IN";

/**
 * The Route "Infrastructure", following Muster's default layout and the computed "Labels in the message" unless the
 * overrides give it its own.
 */
export function layoutRoute(overrides: Partial<Route> = {}): Route {
  return {
    id: LAYOUT_ROUTE_ID,
    name: "Infrastructure",
    description: "",
    matchers: [{ label: "category", op: "=", value: "infra" }],
    minimum_severity: "none",
    urgent: false,
    group_key: ["alertname", "system", "team"],
    destination_entries: [],
    destination_ids: [],
    chain_entries: [],
    chains: [],
    deliver_to_teams: false,
    run_team_chains: true,
    own_message_labels: false,
    message_labels: ["system", "team", "namespace"],
    own_message_layout: false,
    message_layout: routeMessageLayout(),
    owning_team: null,
    position: 0,
    is_default: false,
    destinations: [],
    storm_active: false,
    open_alert_group_count: 1,
    created_at: "2026-11-30T09:00:00Z",
    etag: '"1"',
    policy: {
      reopen_window_seconds: 900,
      grace_period_seconds: 900,
      urgent_rise_removes_ack: true,
      snooze_durations_seconds: [3600],
      thread_batching_window_seconds: 60,
      storm_threshold: 20,
      language: "en",
      templates: { root_message: null, line: null, ack_timeout_notice: null },
      ack_timeout: { enabled: true, first_interval_seconds: 900 },
      reminders: { enabled: true, first_interval_seconds: 14400, cap_seconds: 86400 },
      auto_unacknowledge: false,
      loud_events: ["new_alert_group", "new_alerts", "reopen"],
      new_alerts_remove_ack: false,
    },
    ...overrides,
  };
}

export function messageLayout(overrides: Partial<MessageLayout> = {}): MessageLayout {
  return {
    number: 1287,
    title: "KubernetesContainerOOMKilled",
    status: { key: "firing", word: "Firing" },
    fields: [
      { name: "Severity", value: "warning" },
      { name: "Route", value: "Infrastructure" },
      { name: "Teams", value: "payments" },
      { name: "Started", value: "03:12" },
    ],
    summary: "Container restarted for lack of memory",
    description: "A container in checkout went over its memory limit and was stopped.",
    labels: [
      { key: "system", value: "kubernetes" },
      { key: "team", value: "payments" },
      { key: "namespace", value: "checkout" },
    ],
    alerts: {
      label: "pod",
      values: [
        { value: "checkout-api-7d9f4", resolved: false },
        { value: "checkout-api-5b2c1", resolved: false },
        { value: "checkout-worker-8e6a0", resolved: true },
      ],
      total: 3,
    },
    notices: [],
    assignees: [
      { name: "@ivan", ref: null, team: { name: "devops" } },
      { name: "@petr", ref: null, team: { name: "payments" } },
    ],
    owner: null,
    links: [
      { label: "Open in Muster", url: "https://muster.example.org/alert-groups/AG1287" },
      { label: "Runbook", url: "https://wiki.example.org/runbooks/oom" },
      { label: "Source", url: "javascript:alert(1)" },
    ],
    ...overrides,
  };
}
