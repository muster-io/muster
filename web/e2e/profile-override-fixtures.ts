// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect } from "@playwright/test";

import type {
  MessageProfile,
  MessageProfileList,
  ProfileImpact,
  Route,
  RoutePolicy,
} from "../src/api/gen/model";
import { profiles, routes } from "./message-block-fixtures";
import {
  type Api,
  alertGroupOf,
  checkConnection,
  connectionNamed,
  fakeIntegration,
  fam,
  fmm,
  notify,
  removeIntegration,
  removeNamed,
  removeRoute,
} from "./support";

export const overridesName = "Message layer example";
export const transferName = "Message transfer example";
export const bridgeName = "Bridge timeout preview";
export const runbook = "https://wiki.example.org/template-transfer";
const destinations = "/api/v1/destinations";
const receiver = "template-transfer-example";
const channel = "ch-infra-notice";
export const templates = {
  root_message: "MovedRoot {{ .AlertGroup.Title }}",
  line: "MovedLine {{ .Labels.pod }}",
  ack_timeout_notice: "MovedTimeout {{ .AlertGroup.Title }}",
};

async function preset(admin: Api, key: string) {
  const catalogue = await admin.call<MessageProfileList>("GET", profiles + "?limit=500");
  const profile = catalogue.items.find((item) => item.system_key === key);
  if (!profile) throw new Error("Missing preset " + key);
  return profile;
}

async function policy(admin: Api) {
  const list = await admin.call<{ items: { id: string; policy: RoutePolicy }[] }>(
    "GET",
    "/api/v1/route-profiles",
  );
  const paging = list.items.find((item) => item.id === "paging");
  if (!paging) throw new Error("Missing Paging policy");
  return paging.policy;
}

export async function seedLayers(admin: Api) {
  const parent = await preset(admin, "detailed");
  const copy = await admin.call<MessageProfile>("POST", profiles, {
    name: overridesName,
    source_id: parent.id,
    source_etag: parent.etag,
  });
  const block = (kind: string) => {
    const item = copy.document.blocks.find((entry) => entry.kind === kind);
    if (!item) throw new Error("Missing " + kind);
    return item;
  };
  const heading = block("heading");
  const labels = block("labels");
  const alerts = block("alerts");
  const links = block("links");
  expect(alerts.settings.limit).toBe(10);
  const profile = await admin.call<MessageProfile>(
    "PUT",
    profiles + "/" + copy.id,
    {
      document: {
        blocks: [heading, labels, alerts, links, block("service"), block("buttons")],
        profile_channels: { telegram: { changes: [{ id: alerts.id, settings: { limit: 5 } }] } },
      },
    },
    { "If-Match": copy.etag },
  );
  const text = { id: "MB000000000091", kind: "custom_text", settings: { text: "Route marker" } };
  const route = await admin.call<Route>("POST", routes, {
    name: overridesName,
    matchers: [{ label: "category", op: "=", value: "profile-override-example" }],
    group_key: ["alertname"],
    policy: { ...(await policy(admin)), templates },
    message_profile: {
      profile_id: profile.id,
      route_override: {
        blocks: [text],
        order: [alerts.id, labels.id, text.id, links.id],
        changes: [{ id: labels.id, settings: { caption: "Local labels" } }],
      },
    },
  });
  return { route, profile, alerts, labels, links, text };
}

export async function seedTransfer(admin: Api) {
  const compact = await preset(admin, "compact");
  const { destination } = await admin.call<{ destination: { id: string } }>("POST", destinations, {
    type: "mattermost",
    name: transferName,
    connection_id: await connectionNamed(admin, "Example Mattermost"),
    team_id: "team-dev",
    channel_id: channel,
    mention_entries: [],
    limiter: { limit: 30, per_seconds: 1 },
  });
  const settings = await policy(admin);
  const input = {
    group_key: ["alertname"],
    message_profile: { profile_id: compact.id },
    policy: {
      ...settings,
      templates,
      thread_batching_window_seconds: 0,
      ack_timeout: { enabled: true, first_interval_seconds: 120 },
    },
  };
  const sibling = await admin.call<Route>("POST", routes, {
    ...input,
    name: transferName + " sibling",
    matchers: [{ label: "category", op: "=", value: receiver + "-other" }],
  });
  const route = await admin.call<Route>("POST", routes, {
    ...input,
    name: transferName,
    matchers: [{ label: "category", op: "=", value: receiver }],
    destination_entries: [{ destination_id: destination.id }],
  });
  return { route, compact, sibling, destination, integration: await fakeIntegration(receiver) };
}

export async function seedBridgeTimeout(admin: Api) {
  const connection = await connectionNamed(admin, "Example Bridge");
  await checkConnection(admin, connection);
  const { destination } = await admin.call<{ destination: { id: string } }>("POST", destinations, {
    type: "bridge",
    name: bridgeName,
    connection_id: connection,
    channel_id: "ch-alerts",
    mention_entries: [],
    limiter: { limit: 30, per_seconds: 1 },
  });
  const profile = await admin.call<MessageProfile>("POST", profiles, {
    name: bridgeName,
    document: {
      blocks: [
        { id: "MB000000000092", kind: "heading", settings: {} },
        { id: "MB000000000093", kind: "links", settings: { rules: [] } },
      ],
      thread: { links_enabled: true },
      ack_timeout_notice: templates.ack_timeout_notice,
    },
  });
  const route = await admin.call<Route>("POST", routes, {
    name: bridgeName,
    matchers: [{ label: "category", op: "=", value: bridgeName }],
    group_key: ["alertname"],
    policy: {
      ...(await policy(admin)),
      templates: { ack_timeout_notice: templates.ack_timeout_notice },
    },
    message_profile: { profile_id: profile.id },
    destination_entries: [{ destination_id: destination.id }],
  });
  return { route, profile, destination };
}

export async function alertSample(
  integration: string,
  alertname: string,
  resolved = false,
  category = receiver,
) {
  const key = receiver + "-" + alertname;
  const path = "/groups/" + key;
  if (!resolved) await fam("PUT", path, { receiver, route: "{}", labels: { alertname } });
  for (const pod of ["east", "west"]) {
    await fam("PUT", path + "/alerts/" + pod, {
      labels: { alertname, category, pod, severity: "warning" },
      annotations: { runbook_url: runbook },
      ...(resolved && { status: "resolved" }),
    });
  }
  await notify(integration, key, {
    reason: resolved ? "some alerts resolved" : "first notification",
  });
  return resolved ? "" : alertGroupOf(integration, alertname);
}

interface Post {
  id: string;
  root_id: string;
  channel_id: string;
  message: string;
  props?: {
    attachments?: { title?: string; title_link?: string; text?: string; actions?: unknown[] }[];
  };
}

export async function posts() {
  return (await fmm<Post[]>("GET", "/posts")).filter((post) => post.channel_id === channel);
}

export async function dropOverrides(admin: Api, name: string) {
  await removeRoute(admin, name);
  if (name === bridgeName) await removeNamed(admin, destinations, name, "?limit=500");
  if (name === transferName) {
    await removeRoute(admin, name + " sibling");
    await removeIntegration(admin, receiver);
    await removeNamed(admin, destinations, name, "?limit=500");
  }
  const list = await admin.call<MessageProfileList>("GET", profiles + "?limit=500");
  for (const item of list.items.filter(
    (profile) => profile.name === name || profile.name.startsWith(name + " · "),
  )) {
    const change = { action: "delete_profile", profile_id: item.id };
    const path = "/api/v1/message-profile-changes";
    const impact = await admin.call<ProfileImpact>("POST", path + "/preview", change);
    expect(impact.complete).toBe(true);
    await admin.call(
      "POST",
      path,
      { change, confirmation: impact.confirmation },
      { "If-Match": impact.etag },
    );
  }
}
