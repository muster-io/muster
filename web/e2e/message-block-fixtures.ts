// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect } from "@playwright/test";

import type {
  AlertGroup,
  MattermostDestination,
  MessageProfile,
  MessageProfileList,
  ProfileImpact,
  Route,
} from "../src/api/gen/model";
import {
  type Api,
  alertGroupOf,
  connectionNamed,
  fakeIntegration,
  fam,
  notify,
  removeIntegration,
  removeNamed,
  removeRoute,
} from "./support";

const name = "RabbitMQ block settings";
const receiver = "message-blocks";
const destinations = "/api/v1/destinations";
export const profiles = "/api/v1/message-profiles";
export const routes = "/api/v1/routes";
export const alertname = "RabbitMQUnroutableMessages";
export const buttons = { source: "own", items: [{ button: "acknowledge" }, { button: "resolve" }] };

export function readTarget(admin: Api, id: string) {
  return admin.call<MattermostDestination>("GET", destinations + "/" + id);
}

async function rabbitGroup(admin: Api) {
  const integration = await fakeIntegration(receiver);
  const group = "/groups/" + receiver;
  const labels = { alertname, cluster: "prod" };
  await fam("PUT", group, { receiver, route: "{}", labels });
  const item = (n: number) => group + "/alerts/pod-" + n;
  const details = (n: number) => ({
    labels: {
      ...labels,
      category: receiver,
      namespace: "payments",
      pod: "rabbitmq-server-" + n,
      instance: "192.0.2.1" + n + ":15692",
    },
    annotations: {
      summary: "Messages cannot be routed",
      description: "Check the queue bindings.",
      queue: "unrouted-" + n,
    },
  });
  await fam("PUT", item(0), details(0));
  await fam("PUT", item(1), details(1));
  await notify(integration, receiver, { reason: "first notification" });
  const id = await alertGroupOf(integration, alertname);
  const read = () => admin.call<AlertGroup>("GET", "/api/v1/alert-groups/" + id);
  await expect.poll(read).toMatchObject({ firing_alert_count: 2, resolved_alert_count: 0 });
  await fam("PUT", item(1), { ...details(1), status: "resolved" });
  await notify(integration, receiver, { reason: "some alerts resolved" });
  await expect.poll(read).toMatchObject({ firing_alert_count: 1, resolved_alert_count: 1 });
  return read();
}

export async function seedBlocks(admin: Api) {
  const profile = await admin.call<MessageProfile>("POST", profiles, {
    name,
    document: { blocks: [{ id: "MB000000000001", kind: "heading", settings: {} }] },
  });
  const { destination } = await admin.call<{ destination: { id: string } }>("POST", destinations, {
    type: "mattermost",
    name,
    connection_id: await connectionNamed(admin, "Example Mattermost"),
    team_id: "team-dev",
    channel_id: "ch-infra-notice",
    mention_entries: [],
    limiter: { limit: 30, per_seconds: 1 },
    buttons,
  });
  const target = await readTarget(admin, destination.id);
  expect(target.buttons).toEqual(buttons);
  const policies = await admin.call<{ items: { id: string; policy: unknown }[] }>(
    "GET",
    "/api/v1/route-profiles",
  );
  const route = await admin.call<Route>("POST", routes, {
    name,
    matchers: [{ label: "category", op: "=", value: receiver }],
    group_key: ["alertname", "cluster"],
    destination_entries: [{ destination_id: target.id }],
    policy: policies.items.find((entry) => entry.id === "paging")?.policy,
    message_profile: { profile_id: profile.id },
  });
  const group = await rabbitGroup(admin);
  expect(group.route.id).toBe(route.id);
  return { profile, target, route, group };
}

export async function dropBlocks(admin: Api) {
  await removeRoute(admin, name);
  await removeIntegration(admin, receiver);
  await removeNamed(admin, destinations, name, "?limit=500");
  const list = await admin.call<MessageProfileList>("GET", profiles + "?limit=500");
  for (const item of list.items.filter((profile) => profile.name === name)) {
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
