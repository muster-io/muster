// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// A complete MessageLayout for the web tests: the firing Alert Group #1287 of three KubernetesContainerOOMKilled Alerts
// of C-29's first scenario. A test passes, field by field, only what it cares about.
//
// The message layout of a Route (C-38.FR-2) as the API gives it: Muster's default, and the Route "Infrastructure" with
// or without a layout of its own, for the tests of the editor and its preview. For the preview on real Alert Groups
// (C-38.FR-11, FR-12): a previewTemplate result per messenger with its payload, length, limit and cut, and the Route's
// recent Alert Groups as listAlertGroups gives them.

import type {
  AlertGroup,
  MessageLayout,
  Route,
  RouteMessageLayout,
  TemplatePreviewCut,
  TemplatePreviewResult,
} from "../../api/gen/model";
import { alertGroup } from "./alert-groups";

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

/** The markup of a tab of the preview. */
export type PreviewMarkup = "markdown" | "mrkdwn" | "html" | "commonmark";

/** What shortening cut: nothing unless the overrides say. */
export function previewCut(overrides: Partial<TemplatePreviewCut> = {}): TemplatePreviewCut {
  return { blocks: [], description: false, summary: false, labels: false, alerts: 0, ...overrides };
}

/** The buttons of the Organization's set as each messenger's payload carries them. */
const BUTTONS = ["Acknowledge", "Resolve", "Snooze 1h"];

/** The payload, length and limit of the Root message of #1287 for the messenger of a tab. */
function payloadOf(markup: PreviewMarkup): Partial<TemplatePreviewResult> {
  switch (markup) {
    case "markdown":
      return {
        length: 812,
        messenger_limit: 16383,
        payload: {
          mattermost_attachment: {
            color: "#d24b4e",
            title: "#1287 KubernetesContainerOOMKilled — Firing",
            title_link: "https://muster.example.org/alert-groups/AG1287",
            text: "Container restarted for lack of memory\npod: checkout-api-7d9f4, checkout-api-5b2c1",
            fields: [
              { title: "Severity", value: "warning", short: true },
              { title: "Route", value: "Infrastructure", short: true },
            ],
            footer: "Muster v0.2.0",
            actions: BUTTONS.map((name, i) => ({ id: `a${i}`, name, type: "button" })),
          },
        },
      };
    case "mrkdwn":
      return {
        length: 412,
        messenger_limit: 3000,
        slack_block_count: 9,
        payload: {
          slack_blocks: [
            {
              type: "header",
              text: { type: "plain_text", text: "#1287 KubernetesContainerOOMKilled" },
            },
            { type: "section", fields: [{ type: "mrkdwn", text: "*Severity*\nwarning" }] },
            {
              type: "actions",
              // Slack folds the Snooze buttons into one menu.
              elements: [
                ...["Acknowledge", "Resolve"].map((text, i) => ({
                  type: "button",
                  action_id: `preview:${i}`,
                  text: { type: "plain_text", text },
                })),
                {
                  type: "static_select",
                  action_id: "snooze",
                  placeholder: { type: "plain_text", text: "Snooze" },
                  options: [
                    { text: { type: "plain_text", text: "1h" }, value: "preview:snooze:3600" },
                  ],
                },
              ],
            },
          ],
        },
      };
    case "html":
      return {
        length: 812,
        messenger_limit: 4096,
        payload: {
          telegram_html: "<b>#1287 KubernetesContainerOOMKilled</b> — Firing\nSeverity: warning",
          telegram_keyboard: [
            [
              { text: "Acknowledge", callback_data: "preview:ack" },
              { text: "Resolve", callback_data: "preview:resolve" },
            ],
            [{ text: "Snooze 1h", callback_data: "preview:snooze:3600" }],
          ],
        },
      };
    default:
      return {
        length: 812,
        messenger_limit: null,
        payload: {
          bridge_buttons: BUTTONS.map((label, i) => ({
            label,
            style: i === 0 ? "primary" : "default",
            data: `preview:${i}`,
          })),
        },
      };
  }
}

/** A previewTemplate result of a Root message for a tab: #1287 laid out, nothing cut, the payload of its messenger. */
export function previewResult(
  markup: PreviewMarkup,
  overrides: Partial<TemplatePreviewResult> = {},
): TemplatePreviewResult {
  return {
    valid: true,
    output:
      markup === "commonmark"
        ? "**#1287** KubernetesContainerOOMKilled — Firing\n\nContainer restarted for lack of memory"
        : "#1287 KubernetesContainerOOMKilled",
    truncated: false,
    format: markup,
    source: "",
    sample: "alert_group",
    layout: messageLayout({ order: ["fields", "text", "labels", "alerts"] }),
    cut: previewCut(),
    slack_block_count: null,
    errors: [],
    ...payloadOf(markup),
    ...overrides,
  };
}

/** The open Alert Groups of the Route "Infrastructure", newest first: #1290 acknowledged with twelve Alerts, #1287. */
export function openGroups(): AlertGroup[] {
  return [
    alertGroup({
      id: "AG000000001290",
      number: 1290,
      title: "NodeDiskPressure",
      status: "acknowledged",
      route: { id: LAYOUT_ROUTE_ID, name: "Infrastructure" },
      firing_alert_count: 12,
      resolved_alert_count: 0,
      started_at: "2026-11-30T10:00:00Z",
    }),
    alertGroup({
      id: "AG000000001287",
      number: 1287,
      title: "KubernetesContainerOOMKilled",
      status: "firing",
      route: { id: LAYOUT_ROUTE_ID, name: "Infrastructure" },
      firing_alert_count: 2,
      resolved_alert_count: 1,
      started_at: "2026-11-30T09:00:00Z",
    }),
  ];
}

/** The resolved Alert Group of the Route "Infrastructure", #1201 of one Alert, resolved yesterday. */
export function resolvedGroups(): AlertGroup[] {
  return [
    alertGroup({
      id: "AG000000001201",
      number: 1201,
      title: "CertificateExpiring",
      status: "resolved",
      route: { id: LAYOUT_ROUTE_ID, name: "Infrastructure" },
      firing_alert_count: 0,
      resolved_alert_count: 1,
      started_at: "2026-11-29T08:00:00Z",
      resolved_at: "2026-11-30T08:00:00Z",
      details_removed: false,
    }),
  ];
}
