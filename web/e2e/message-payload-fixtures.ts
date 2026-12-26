// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect } from "@playwright/test";
import { z } from "zod";

import type {
  AlertGroup,
  MessageProfile,
  MessageProfileDraftChannel,
  MessageProfileList,
  ProfileImpact,
  Route,
  RoutePolicy,
} from "../src/api/gen/model";
import {
  type Api,
  DEFAULT_BRIDGE_CAPABILITIES,
  FBR,
  FMM,
  FSL,
  FTG,
  advance,
  alertGroupOf,
  checkConnection,
  connectionNamed,
  fakeIntegration,
  fam,
  fbr,
  notify,
  removeIntegration,
  removeNamed,
  removeRoute,
} from "./support";
import { channels, profiles, routes } from "./visual-message-profile-fixtures";

type Channel = MessageProfileDraftChannel;
const destinations = "/api/v1/destinations";
const endpoints = { mattermost: FMM, telegram: FTG, slack: FSL, bridge: FBR };
const creates = {
  mattermost: /\/api\/v4\/posts$/,
  telegram: /\/sendMessage$/,
  slack: /\/chat\.postMessage$/,
  bridge: /\/v1\/messages(?:\/[^/]+\/thread-replies)?$/,
};
const probe = "C45SyntheticValue9";
const link = "https://example.org/path?sig=" + probe + " example";
const record = z.object({
  method: z.string(),
  path: z.string(),
  body: z.string(),
  status: z.number(),
});
const wire = z.record(z.string(), z.unknown());

// Do not print fake headers or unmasked request bodies on failure. Match
// only this run's unique marker, never requests from another spec.
async function received(channel: Channel, marker: string) {
  const response = await fetch(endpoints[channel] + "/requests");
  expect(response.ok).toBe(true);
  const calls = z.array(record).parse(await response.json());
  return calls.filter(
    (r) => r.method === "POST" && creates[channel].test(r.path) && r.body.includes(marker),
  );
}

function masked(value: unknown, parent = ""): unknown {
  if (Array.isArray(value)) return value.map((item: unknown) => masked(item, parent));
  if (typeof value === "string") return value.replaceAll(probe, "[redacted]");
  if (!value || typeof value !== "object") return value;
  const fields = Object.entries(value).filter(([key]) => {
    if (parent === "actions" && (key === "id" || key === "integration")) return false;
    if (parent === "buttons" && key === "data") return false;
    if (parent === "elements" && key === "action_id") return false;
    return key !== "value" || (parent !== "elements" && parent !== "options");
  });
  return Object.fromEntries(fields.map(([key, child]) => [key, masked(child, key)]));
}

const telegramMessage = z.object({
  message_id: z.number().int().positive(),
  text: z.string(),
  is_automatic_forward: z.boolean().optional(),
  forward_origin: z
    .object({ chat: z.object({ id: z.number() }), message_id: z.number() })
    .optional(),
});
const pendingPath = "/pending?token=123456:dev-telegram-token";

// Neither the poller's URL nor a response containing live button data
// belongs in a failed assertion, even when the fake returns invalid JSON.
async function telegramRead<T>(path: string, schema: z.ZodType<T>) {
  const response = await fetch(FTG + path).catch(() => undefined);
  if (!response) throw new Error("Telegram fake unavailable");
  expect(response.status).toBe(200);
  const result = schema.safeParse(await response.json().catch(() => undefined));
  if (!result.success) throw new Error("Invalid Telegram fake response");
  return result.data;
}

async function telegramIds(
  chat: number,
  matches: (message: z.infer<typeof telegramMessage>) => boolean,
) {
  const messages = await telegramRead(`/messages?chat=${chat}`, z.array(telegramMessage));
  return messages.filter(matches).map((message) => message.message_id);
}

// The fake forwards on the real clock. Advancing the business clock before
// the poller confirms this copy would also expire telegram.copy_wait.
async function telegramAnchor(marker: string) {
  const channel = -1001000000001;
  const discussion = -1001000000002;
  const posts = await telegramIds(channel, (message) => message.text.includes(marker));
  expect(posts.length).toBe(1);
  const post = posts[0];
  let anchor = 0;
  await expect
    .poll(
      async () => {
        const copies = await telegramIds(
          discussion,
          (message) =>
            message.is_automatic_forward === true &&
            message.forward_origin?.chat.id === channel &&
            message.forward_origin.message_id === post,
        );
        anchor = copies[0] ?? 0;
        return copies.length;
      },
      { message: "Telegram forwarded the current post", timeout: 25_000 },
    )
    .toBe(1);
  await expect
    .poll(
      async () => {
        const queue = await telegramRead(pendingPath, z.object({ pending: z.number() }));
        return queue.pending;
      },
      { message: "Example Telegram confirmed the update", timeout: 25_000 },
    )
    .toBe(0);
  return anchor;
}

// The wire carries a real parent address. A preview uses a placeholder.
// Telegram omits the signed keyboard entirely. Keep its actual button
// labels separately for comparison with the inert preview section.
async function capture(channel: Channel, marker: string, reply: boolean, anchor?: number) {
  let body = "";
  await expect
    .poll(
      async () => {
        const matches = await received(channel, marker);
        body = matches[0]?.body ?? "";
        return matches.map((r) => Math.trunc(r.status / 100));
      },
      { message: channel + " " + marker, timeout: 25_000 },
    )
    .toEqual([2]);
  expect(body.includes(probe)).toBe(true);
  const value = wire.parse(JSON.parse(body));
  let keyboard: string[] | undefined;
  if (reply) {
    switch (channel) {
      case "mattermost":
        expect(value.root_id).toMatch(/\S/);
        value.root_id = "preview";
        break;
      case "telegram": {
        const target = wire.parse(value.reply_parameters);
        expect(target.message_id).toBeGreaterThan(0);
        expect(target.message_id).toBe(anchor);
        value.reply_parameters = { ...target, message_id: 0 };
        break;
      }
      case "slack":
        expect(value.thread_ts).toMatch(/\S/);
        value.thread_ts = "preview";
        break;
      case "bridge":
        expect(Object.hasOwn(value, "thread_ref")).toBe(true);
        value.thread_ref = "preview";
        break;
    }
  } else if (channel === "telegram") {
    const key = z.object({ text: z.string(), callback_data: z.string().min(1) });
    const markup = z
      .strictObject({ inline_keyboard: z.array(z.array(key)).min(1) })
      .parse(value.reply_markup);
    keyboard = markup.inline_keyboard.flat().map((item) => item.text);
    delete value.reply_markup;
  }
  return { marker, keyboard, expected: masked(value) };
}

type Recording = Awaited<ReturnType<typeof capture>>;

export async function quietBridge(admin: Api, structured: boolean) {
  await fbr("PUT", "/config", {
    capabilities: {
      ...DEFAULT_BRIDGE_CAPABILITIES,
      ...(structured && { structured_blocks: true }),
    },
  });
  await checkConnection(admin, await connectionNamed(admin, "Example Bridge"));
}

export async function seedPayloads(admin: Api, name: string, structured: boolean) {
  await quietBridge(admin, structured);
  const targets = channels.filter(({ channel }) => structured || channel === "bridge");
  const root = name + "Root";
  const reply = name + "Reply";
  const profile = await admin.call<MessageProfile>("POST", profiles, {
    name,
    document: {
      blocks: [
        { id: "MB000000000001", kind: "heading", settings: {} },
        { id: "MB000000000002", kind: "custom_text", settings: { text: root + " " + link } },
        {
          id: "MB000000000003",
          kind: "labels",
          settings: { source: "group", labels: ["alertname"], repeat: true },
        },
        { id: "MB000000000004", kind: "buttons", settings: {} },
      ],
      ack_timeout_notice: reply + " " + link,
    },
  });
  const entries = [];
  for (const { channel, tab, address } of targets) {
    const { destination } = await admin.call<{ destination: { id: string } }>(
      "POST",
      destinations,
      {
        type: channel,
        name: name + channel,
        connection_id: await connectionNamed(admin, "Example " + tab),
        channel_id: address,
        ...(channel === "mattermost" && { team_id: "team-dev" }),
        mention_entries: [],
        limiter: { limit: channel === "slack" ? 1 : 30, per_seconds: 1 },
      },
    );
    entries.push({ destination_id: destination.id });
  }
  const presets = await admin.call<{ items: { id: string; policy: RoutePolicy }[] }>(
    "GET",
    "/api/v1/route-profiles",
  );
  const paging = presets.items.find((p) => p.id === "paging");
  if (!paging) throw new Error("Missing Paging policy");
  const route = await admin.call<Route>("POST", routes, {
    name,
    matchers: [{ label: "category", op: "=", value: name }],
    group_key: ["alertname"],
    destination_entries: entries,
    policy: {
      ...paging.policy,
      loud_events: [],
      thread_batching_window_seconds: 0,
      language: "en",
      ack_timeout: { enabled: true, first_interval_seconds: 300 },
    },
    message_profile: { profile_id: profile.id },
  });
  const integration = await fakeIntegration(name);
  const alertname = name + "Depth";
  await fam("PUT", "/groups/" + name, { receiver: name, route: "{}", labels: { alertname } });
  await fam("PUT", "/groups/" + name + "/alerts/queue", {
    labels: { alertname, category: name, severity: "warning", pod: "worker" },
    annotations: { summary: "Queue depth" },
  });
  await notify(integration, name, { reason: "first notification" });
  const id = await alertGroupOf(integration, alertname);
  const group = await admin.call<AlertGroup>("GET", "/api/v1/alert-groups/" + id);
  expect(group.route.id).toBe(route.id);
  const roots = new Map<Channel, Recording>();
  const replies = new Map<Channel, Recording>();
  for (const { channel } of targets) roots.set(channel, await capture(channel, root, false));
  const anchor = roots.has("telegram") ? await telegramAnchor(root) : undefined;
  await advance(301);
  for (const { channel } of targets)
    replies.set(channel, await capture(channel, reply, true, anchor));
  return { group, route, roots, replies, targets };
}

export async function expectNoNewPosts(seed: Awaited<ReturnType<typeof seedPayloads>>) {
  for (const recordings of [seed.roots, seed.replies]) {
    for (const [channel, { marker }] of recordings) {
      expect((await received(channel, marker)).length, channel + " " + marker).toBe(1);
    }
  }
}

export async function dropPayloads(admin: Api, name: string) {
  await removeRoute(admin, name);
  await removeIntegration(admin, name);
  for (const { channel } of channels)
    await removeNamed(admin, destinations, name + channel, "?limit=500");
  const list = await admin.call<MessageProfileList>("GET", profiles + "?limit=500");
  for (const item of list.items.filter((p) => p.name === name)) {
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
