// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { spawn } from "node:child_process";
import { resolve } from "node:path";

import { expect, type Page } from "@playwright/test";
import { z } from "zod";

import type {
  MessageProfile,
  MessageProfileDraftChannel,
  MessageTestSession,
  Route,
  RoutePolicy,
} from "../src/api/gen/model";
import { dropPayloads, quietBridge } from "./message-payload-fixtures";
import {
  type Api,
  alertGroupOf,
  connectionNamed,
  fakeIntegration,
  fam,
  fbr,
  fmm,
  fsl,
  ftg,
  notify,
  removeRoute,
  scalar,
} from "./support";
import { channels, profiles, routes } from "./visual-message-profile-fixtures";

export const secondary = "http://localhost:9080";
const ready = () =>
  fetch("http://localhost:9082/health/ready").then(
    (r) => r.ok,
    () => false,
  );

// Global setup creates a private database and a new pair of master keys for
// each suite. Start the companion with exactly those, without another fake.
export async function startReplica() {
  const database = process.env.MUSTER_E2E_WEB_DATABASE_URL;
  const keys = process.env.MUSTER_E2E_SECRET_KEYS;
  if (!database || !keys || (await ready()))
    throw new Error("Expected the isolated Playwright server");
  const primary = await scalar("SELECT replica_id FROM replicas WHERE message_profile_phase = 3");
  if (typeof primary !== "string") throw new Error("Missing primary editor replica");
  const child = spawn(
    resolve(process.env.MUSTER_E2E_BINARY ?? "../bin/muster"),
    ["dev", "--replica"],
    {
      env: { ...process.env, MUSTER_DATABASE_URL: database, MUSTER_SECRET_KEYS: keys },
      stdio: "ignore",
    },
  );
  let failed = false;
  child.once("error", () => {
    failed = true;
  });
  const exited = new Promise<void>((done) => child.once("close", () => done()));
  const stop = async () => {
    if (child.exitCode === null && !failed) {
      const timer = setTimeout(() => child.kill("SIGKILL"), 15_000);
      child.kill("SIGTERM");
      await exited;
      clearTimeout(timer);
    }
  };
  try {
    await expect
      .poll(
        async () => {
          if (failed || child.exitCode !== null) throw new Error("The companion replica stopped");
          return ready();
        },
        { timeout: 45_000 },
      )
      .toBe(true);
    const companion = await scalar(
      "SELECT replica_id FROM replicas WHERE message_profile_phase = 3 AND replica_id <> $1",
      [primary],
    );
    if (typeof companion !== "string" || companion === primary)
      throw new Error("Missing companion editor replica");
    return { primary, companion, stop };
  } catch (error) {
    await stop();
    throw error;
  }
}

export async function expectOwner(id: string, owner: string) {
  expect(
    await scalar("SELECT started_by FROM message_test_operations WHERE public_id = $1", [id]),
  ).toBe(owner);
}

export async function readOnCompanion(page: Page, id: string, editor: string) {
  const res = await page.request.get(
    secondary + "/api/v1/message-test-sessions/" + id + "?editor_id=" + editor,
  );
  expect(res.status()).toBe(200);
  const session: MessageTestSession = await res.json();
  expect(session.id).toBe(id);
  return session;
}

export const marker = "EditorTrial";
const guard = marker + "Guard";
const destinations = "/api/v1/destinations";
const bot = "/channels/ch-infra-notice/members/musterdevbotuserfake000000";
const discussion = "/chats/-1001000000002/members/123456";
const adminBot = { status: "administrator", can_post_messages: true, can_edit_messages: true };

export async function destinationState(admin: Api, id: string) {
  const item = await admin.call<{ health: { state: string }; is_test: boolean }>(
    "GET",
    destinations + "/" + id,
  );
  return { state: item.health.state, marked: item.is_test };
}

export async function seedEditor(admin: Api) {
  await quietBridge(admin, false);
  await ftg("PUT", discussion, { ...adminBot, can_delete_messages: true });
  const profile = await admin.call<MessageProfile>("POST", profiles, {
    name: marker,
    document: {
      blocks: [
        { id: "MB000000000001", kind: "heading", settings: {} },
        { id: "MB000000000002", kind: "custom_text", settings: { text: marker } },
        { id: "MB000000000003", kind: "buttons", settings: {} },
      ],
    },
  });
  const entries = [];
  for (const { channel, tab, address } of channels) {
    const { destination: created } = await admin.call<{ destination: { id: string } }>(
      "POST",
      destinations,
      {
        type: channel,
        name: marker + channel,
        is_test: channel !== "mattermost",
        connection_id: await connectionNamed(admin, "Example " + tab),
        channel_id: address,
        ...(channel === "mattermost" && { team_id: "team-dev" }),
        mention_entries: [],
        limiter: { limit: channel === "slack" ? 1 : 30, per_seconds: 1 },
      },
    );
    entries.push({ destination_id: created.id });
  }
  const presets = await admin.call<{ items: { id: string; policy: RoutePolicy }[] }>(
    "GET",
    "/api/v1/route-profiles",
  );
  const policy = presets.items.find((p) => p.id === "paging")?.policy;
  const route = await admin.call<Route>("POST", routes, {
    name: marker,
    matchers: [{ label: "category", op: "=", value: marker }],
    group_key: ["alertname"],
    destination_entries: entries,
    policy,
    message_profile: { profile_id: profile.id },
  });
  function destination(channel: MessageProfileDraftChannel) {
    const target = route.destinations.find((item) => item.type === channel);
    if (!target) throw new Error("Missing Destination for " + channel);
    return target.id;
  }
  // A separate Alert Group makes this Destination Broken through delivery
  // on a Route outside the edited profile.
  await admin.call("POST", routes, {
    name: guard,
    matchers: [{ label: "category", op: "=", value: guard }],
    group_key: ["alertname"],
    destination_entries: [{ destination_id: destination("mattermost") }],
    policy,
  });
  const integration = await fakeIntegration(marker);
  await fam("PUT", "/groups/" + marker, {
    receiver: marker,
    route: "{}",
    labels: { alertname: guard },
  });
  await fam("PUT", "/groups/" + marker + "/alerts/guard", {
    labels: { alertname: guard, category: guard, severity: "warning" },
  });
  await fmm("DELETE", bot);
  try {
    await notify(integration, marker, { reason: "first notification" });
    await expect
      .poll(() => destinationState(admin, destination("mattermost")), { timeout: 30_000 })
      .toMatchObject({ state: "broken", marked: false });
  } finally {
    await fmm("PUT", bot);
  }
  const group = await alertGroupOf(integration, guard);
  return { profile, route, destination, group };
}

export async function dropEditor(admin: Api) {
  await fbr("DELETE", "/faults");
  await ftg("PUT", discussion, adminBot);
  await removeRoute(admin, guard);
  await dropPayloads(admin, marker);
}

interface Post {
  id: string;
  root_id: string;
  delete_at: number;
  props: unknown;
  edits: unknown[] | null;
}

export async function mattermostRoots() {
  const posts = await fmm<Post[]>("GET", "/posts");
  return posts.filter((post) => !post.root_id && JSON.stringify(post.props).includes(marker));
}

export async function mattermostReplies(root: string) {
  const posts = await fmm<Post[]>("GET", "/posts");
  return posts.filter((post) => post.root_id === root && !post.delete_at);
}

export async function slackThreads() {
  const posts = await fsl<
    { ts: string; text: string; replies: { ts: string; thread_ts: string }[] }[]
  >("GET", "/messages?app=a&channel=C0FAKEALERTS");
  return posts.filter((post) => post.text.includes(marker));
}

export async function bridgePosts() {
  const posts = await fbr<{ id: string; envelope: { body: string }; deleted: boolean }[] | null>(
    "GET",
    "/messages",
  );
  return (posts ?? []).filter((post) => post.envelope.body.includes(marker));
}

export async function creates(channel: "bridge" | "mattermost") {
  const list = channel === "bridge" ? await fbr("GET", "/requests") : await fmm("GET", "/requests");
  const requests = z
    .array(
      z.object({
        method: z.string(),
        path: z.string(),
        body: z.string(),
        status: z.number(),
      }),
    )
    .parse(list);
  const endpoint = channel === "bridge" ? "/v1/messages" : "/api/v4/posts";
  return requests
    .filter((r) => r.path === endpoint && r.method === "POST" && r.body.includes(marker))
    .map((r) => r.status);
}

const telegramGroup = -1001000000002;
const telegramChannel = -1001000000001;

async function telegramMessages(chat: number) {
  return ftg<
    {
      message_id: number;
      text: string;
      forward_origin?: { chat: { id: number }; message_id: number };
    }[]
  >("GET", "/messages?chat=" + chat);
}

export async function telegramCopies() {
  const posts = (await telegramMessages(telegramChannel)).filter((post) =>
    post.text.includes(marker),
  );
  const copies = (await telegramMessages(telegramGroup)).filter(
    (copy) =>
      copy.forward_origin?.chat.id === telegramChannel &&
      (copy.text.includes(marker) ||
        posts.some((post) => copy.forward_origin?.message_id === post.message_id)),
  );
  return { posts: posts.length, copies: copies.length };
}

export async function waitForCopy() {
  await expect.poll(telegramCopies, { timeout: 25_000 }).toEqual({ posts: 1, copies: 1 });
  await expect
    .poll(
      async () => {
        const response = await fetch(
          "http://127.0.0.1:18081/_fake/pending?token=123456:dev-telegram-token",
        ).catch(() => undefined);
        if (!response?.ok) throw new Error("Telegram fake unavailable");
        return z.object({ pending: z.number() }).parse(await response.json()).pending;
      },
      { timeout: 25_000 },
    )
    .toBe(0);
}
