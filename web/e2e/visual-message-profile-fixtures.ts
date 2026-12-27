// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// A saved document with two distinct Labels occurrences, plus actual values
// supplied by the other three layers. No shared messenger settings are changed.
import { expect } from "@playwright/test";

import type {
  MessageBlock,
  MessageProfile,
  MessageProfileDraftChannel,
  MessageProfileList,
  Organization,
  ProfileImpact,
  Route,
} from "../src/api/gen/model";
import {
  type Api,
  FTG,
  alertGroupOf,
  checkConnection,
  connectionNamed,
  fakeIntegration,
  fam,
  fbr,
  fmm,
  fsl,
  notify,
  removeIntegration,
  removeNamed,
  removeRoute,
} from "./support";

type Channel = MessageProfileDraftChannel;
export const channels = [
  { channel: "mattermost", tab: "Mattermost", address: "ch-infra-notice" },
  { channel: "telegram", tab: "Telegram", address: "@muster_alerts" },
  { channel: "slack", tab: "Slack", address: "C0FAKEALERTS" },
  { channel: "bridge", tab: "Bridge", address: "ch-alerts" },
] as const;

export const profiles = "/api/v1/message-profiles";
export const routes = "/api/v1/routes";
export const preview = "/api/v1/message-profile-previews";
const organization = "/api/v1/organization";
const destinations = "/api/v1/destinations";
const routeName = "Visual operations";
const inheritedName = "Visual inherited";
const integration = "visual-profile";
const alertname = "CheckoutLatency";
const block = (id: number) => "MB" + String(id).padStart(12, "0");
export const group = block(2);
export const line = block(3);
export const common = block(4);

const blocks: MessageBlock[] = [
  { id: block(1), kind: "heading", settings: {} },
  {
    id: group,
    kind: "labels",
    settings: { source: "group", labels: ["alertname"], caption: "MPGroup", repeat: true },
  },
  {
    id: line,
    kind: "alerts",
    settings: {
      format: "b",
      labels: ["pod"],
      template: "MPLine {{ .Alert.Labels.pod }}",
      single: "all",
    },
  },
  {
    id: common,
    kind: "labels",
    settings: {
      source: "common",
      labels: ["cluster"],
      caption: "MPCommon",
      repeat: true,
      inherit_exclusions: false,
    },
  },
  { id: block(5), kind: "custom_text", settings: { text: "MPBase" } },
  { id: block(6), kind: "custom_text", settings: { text: "MPChannel" } },
  { id: block(7), kind: "custom_text", settings: { text: "MPLocal" } },
  { id: block(8), kind: "custom_text", settings: { text: "MPFinish" } },
  { id: block(9), kind: "service", settings: {} },
  { id: block(10), kind: "buttons", settings: {} },
];

function channelText(id: string, suffix: string) {
  return Object.fromEntries(
    channels.map(({ channel }) => [
      channel,
      { changes: [{ id, settings: { text: channel + suffix } }] },
    ]),
  );
}

export async function fire(integrationId: string, series: string) {
  const key = integration + "-" + series;
  await fam("PUT", "/groups/" + key, {
    receiver: integration,
    route: "{}",
    labels: { alertname, series },
  });
  for (const pod of ["checkout-a", "checkout-b"]) {
    await fam("PUT", "/groups/" + key + "/alerts/" + pod, {
      labels: {
        alertname,
        category: integration,
        severity: "warning",
        series,
        cluster: "mpwest",
        pod,
      },
      annotations: { summary: "Checkout response time" },
    });
  }
  await notify(integrationId, key, { reason: "first notification" });
}

// The interactive preview only needs the configuration and its registered receiver.
// Publishing the visual editor's initial message here would change the fake post counts.
export async function seedVisualConfiguration(admin: Api) {
  const profile = await admin.call<MessageProfile>("POST", profiles, {
    name: "Visual Operations",
    document: {
      blocks,
      thread: { show_resolved: false },
      profile_channels: channelText(block(6), "Profile"),
    },
  });
  const entries = [];
  const mentions = Object.fromEntries(
    [
      "new_alert_group",
      "new_alerts",
      "reopen",
      "ack_timeout",
      "snooze_ended",
      "rise_to_urgent",
    ].map((name) => [name, { everyone: "none", user_ids: [], groups: [] }]),
  );
  for (const { channel, address, tab } of channels) {
    const connection = await connectionNamed(admin, "Example " + tab);
    if (channel === "bridge") await checkConnection(admin, connection);
    const { destination } = await admin.call<{ destination: { id: string } }>(
      "POST",
      destinations,
      {
        type: channel,
        name: integration + "-" + channel,
        connection_id: connection,
        channel_id: address,
        ...(channel === "mattermost" && { team_id: "team-dev" }),
        mentions,
        limiter: { limit: channel === "slack" ? 1 : 30, per_seconds: 1 },
      },
    );
    entries.push({ destination_id: destination.id });
  }
  const policies = await admin.call<{ items: { id: string; policy: unknown }[] }>(
    "GET",
    "/api/v1/route-profiles",
  );
  const policy = policies.items.find((p) => p.id === "paging")?.policy;
  const route = await admin.call<Route>("POST", routes, {
    name: routeName,
    matchers: [{ label: "category", op: "=", value: integration }],
    group_key: ["alertname", "series"],
    destination_entries: entries,
    policy,
    message_profile: {
      profile_id: profile.id,
      route_override: {
        changes: [
          { id: common, settings: { repeat: true, allow: [], bold_names: false } },
          { id: block(5), settings: { text: "MPRoute" } },
        ],
        thread: { show_resolved: false },
      },
      route_channels: channelText(block(7), "Route"),
    },
  });
  const inherited = await admin.call<Route>("POST", routes, {
    name: inheritedName,
    matchers: [{ label: "category", op: "=", value: inheritedName }],
    group_key: ["alertname"],
    destination_entries: entries.slice(0, 1),
    policy,
  });
  const integrationId = await fakeIntegration(integration);
  return { profile, route, integrationId, inherited, receiver: integration };
}

export async function seedVisual(admin: Api) {
  const { profile, route, integrationId, inherited } = await seedVisualConfiguration(admin);
  await fire(integrationId, "initial");
  const groupId = await alertGroupOf(integrationId, alertname);
  return { profile, route, groupId, integrationId, inherited };
}

export async function setDefault(admin: Api, id: string) {
  const {
    id: _id,
    etag,
    critical_is_urgent: _urgent,
    managed_by: _managed,
    outgoing_heartbeat: heartbeat,
    ...rest
  } = await admin.call<Organization>("GET", organization);
  const { password_status: _password, ...proxy } = heartbeat.proxy;
  await admin.call(
    "PUT",
    organization,
    {
      ...rest,
      outgoing_heartbeat: { proxy },
      default_message_profile_id: id,
    },
    { "If-Match": etag },
  );
}

export async function dropVisual(admin: Api) {
  await removeRoute(admin, inheritedName);
  await removeRoute(admin, routeName);
  await removeIntegration(admin, integration);
  for (const { channel } of channels) {
    await removeNamed(admin, destinations, integration + "-" + channel, "?limit=500");
  }
  const list = await admin.call<MessageProfileList>("GET", profiles + "?limit=500");
  for (const item of list.items.filter((p) => p.name === "Visual Operations")) {
    const change = { action: "delete_profile", profile_id: item.id };
    const changes = "/api/v1/message-profile-changes";
    const impact = await admin.call<ProfileImpact>("POST", changes + "/preview", change);
    expect(impact.complete).toBe(true);
    await admin.call(
      "POST",
      changes,
      { change, confirmation: impact.confirmation },
      { "If-Match": impact.etag },
    );
  }
}

interface Post {
  props?: { attachments?: { title?: string; text?: string }[] };
}

interface TextMessage {
  text: string;
}

async function messages(channel: Channel): Promise<string[]> {
  if (channel === "mattermost") {
    const posts = await fmm<Post[]>("GET", "/posts");
    return posts.flatMap((post) =>
      (post.props?.attachments ?? []).map((a) => (a.title ?? "") + "\n" + (a.text ?? "")),
    );
  }
  if (channel === "bridge") {
    const all = await fbr<{ envelope: { body: string } }[] | null>("GET", "/messages");
    return (all ?? []).map(({ envelope }) => envelope.body);
  }
  if (channel === "slack") {
    const all = await fsl<TextMessage[]>("GET", "/messages?app=a&channel=C0FAKEALERTS");
    return all.map(({ text }) => text);
  }
  const response = await fetch(FTG + "/messages?chat=-1001000000001");
  expect(response.ok).toBe(true);
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the fake Telegram messages endpoint
  const all = (await response.json()) as TextMessage[];
  return all.map(({ text }) => text);
}

// Retain the entire configured body between fixed markers. Native headings
// carry the new Alert Group number, generated links and the test marker.
export function body(text: string) {
  expect(text).toContain("MPGroup");
  expect(text).toContain("MPFinish");
  return text.slice(text.indexOf("MPGroup"), text.indexOf("MPFinish") + "MPFinish".length);
}

export async function received(channel: Channel, marked: boolean, amount: number) {
  let matching: string[] = [];
  await expect
    .poll(
      async () => {
        matching = (await messages(channel)).filter(
          (text) => text.includes("MPFinish") && text.startsWith("🧪 Test message") === marked,
        );
        return matching.length;
      },
      { message: channel + " marked=" + String(marked), timeout: 20_000 },
    )
    .toBe(amount);
  return matching.map(body);
}
