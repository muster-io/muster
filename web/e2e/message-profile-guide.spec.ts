// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { text } from "node:stream/consumers";
import { isDeepStrictEqual } from "node:util";

import { expect, type Locator, type Page } from "@playwright/test";
import { z } from "zod";

import type {
  AlertGroup,
  MessageProfileDraft,
  MessageProfilePreview,
  MessageTestCleanup,
  MessageTestCleanupInput,
  MessageTestOperation,
  MessageTestOperationInput,
  MessageTestSession,
} from "../src/api/gen/model";
import { test } from "./admin-language";
import { destinationState } from "./editor-test-fixtures";
import { quietBridge } from "./message-payload-fixtures";
import {
  activate,
  checkGuideAddress,
  chooseGuideTarget,
  dropGuide,
  editorAction,
  type GuideChannel,
  guideExample,
  practice,
  prepareGuide,
  testPanel,
  useGuideExample,
} from "./message-profile-guide";
import {
  bridgeMessages,
  type EditorCall,
  editorCreates,
  editorDeletes,
  markedCreates,
  nativePosts,
} from "./message-test-fakes";
import {
  type Api,
  adminApi,
  alertGroupOf,
  checkConnection,
  connectionNamed,
  createRoute,
  DEFAULT_BRIDGE_CAPABILITIES,
  expectNoHorizontalScroll,
  fakeIntegration,
  fam,
  fbr,
  notify,
  scalar,
  watchCsp,
} from "./support";
import { preview } from "./visual-message-profile-fixtures";

test.describe.configure({ mode: "serial" });

let admin: Api;
let setup: Awaited<ReturnType<typeof prepareGuide>>;
let source: AlertGroup;
const sessions = "/api/v1/message-test-sessions/";
const object = z.record(z.string(), z.unknown());

test.beforeAll(async () => {
  admin = await adminApi();
  setup = await prepareGuide(admin);
  // Make one existing example on its own Route with no Destinations. The
  // guide itself only reads this group. Its pasted JSON never enters ingest.
  const key = "profile-guide";
  const route = await createRoute(practice, key, ["alertname"]);
  const integration = await fakeIntegration(practice);
  const labels = { alertname: "PracticeBacklog" };
  await fam("PUT", "/groups/" + key, { receiver: practice, route: "{}", labels });
  await fam("PUT", "/groups/" + key + "/alerts/source", {
    labels: { ...labels, team: key, pod: "worker-1" },
  });
  await notify(integration, key, { reason: "first notification" });
  const id = await alertGroupOf(integration, labels.alertname);
  source = await admin.call<AlertGroup>("GET", "/api/v1/alert-groups/" + id);
  expect(source.route.id).toBe(route);
});

test.afterAll(async () => {
  try {
    await quietBridge(admin, false);
    await dropGuide(admin);
  } finally {
    await admin.dispose();
  }
});

async function state(id: string) {
  return {
    health: await destinationState(admin, id),
    group: await scalar(
      "SELECT json_build_array(g.status, g.owner_user_id, count(t.id)) FROM alert_groups g LEFT JOIN timeline_entries t ON t.org_id=g.org_id AND t.alert_group_id=g.id WHERE g.public_id=$1 GROUP BY g.id",
      [source.id],
    ),
    groups: await scalar(
      "SELECT count(*) FROM alert_groups WHERE group_key_values->>'alertname'='QueueDepth'",
    ),
    alerts: await scalar("SELECT count(*) FROM alerts WHERE labels->>'alertname'='QueueDepth'"),
  };
}

async function exerciseSources(page: Page, ru: boolean) {
  const choice = page.locator("#preview-source");
  await choice.selectOption("mixed_statuses");
  await expect(page.getByTestId("simulation-state")).toContainText(
    ru ? "Закрытых · 1" : "Resolved · 1",
  );
  await choice.selectOption("alert_group");
  await page.locator("#preview-number").fill(String(source.number));
  await page.locator("#preview-group").selectOption(source.id);
  const controls = page.getByTestId("preview-controls");
  await expect(controls).toContainText(source.route.name);
  await expect(page.getByTestId("profile-preview")).toContainText(practice);
  await choice.selectOption("alertmanager");
  await page.locator("#preview-json").fill((await guideExample()).replace('"worker-2"', "2"));
  await expect(controls.getByRole("alert")).toContainText(
    "/source/alertmanager/alerts/0/labels/pod",
  );
  await expect(testPanel(page)).toHaveCount(0);
  await expect(page.getByTestId("download-payload")).toHaveCount(0);
  const ready = page.waitForResponse((res) => {
    if (new URL(res.url()).pathname !== preview) return false;
    const input: MessageProfileDraft = res.request().postDataJSON();
    return !!input.source?.alertmanager && input.simulation?.event === "reminder";
  });
  await useGuideExample(page);
  await expect(page.locator("#preview-status")).toHaveValue("");
  const response = await ready;
  expect(response.status()).toBe(200);
  const draft: MessageProfileDraft = response.request().postDataJSON();
  expect(isDeepStrictEqual(draft.source?.alertmanager, JSON.parse(await guideExample()))).toBe(
    true,
  );
  const result: MessageProfilePreview = await response.json();
  expect(result.state).toMatchObject({
    firing_count: 1,
    resolved_count: 0,
    language: "en",
    status: "firing",
  });
  if (!result.technical || !result.reply) throw new Error("Missing Root message or Reminder");
  expect(result.reply.thread_event.kind).toBe("reminder");
  return { draft, root: result.technical.payload, reply: result.reply.technical.payload };
}

async function compareExport(page: Page, section: Locator, expected: unknown, ru: boolean) {
  await activate(section.getByTestId("show-payload"));
  const displayed = await section.getByTestId("technical-text").textContent();
  if (!displayed) throw new Error("Missing payload text");
  expect(
    /\/callbacks\/|Bearer |"(?:integration|callback_data|data|secret|signature|context|key_id)"\s*:/i.test(
      displayed,
    ),
  ).toBe(false);
  expect(isDeepStrictEqual(JSON.parse(displayed), expected)).toBe(true);
  await activate(section.getByTestId("copy-payload"));
  await expect(section.getByText(ru ? "JSON скопирован." : "JSON copied.")).toBeVisible();
  const copied = await page.evaluate(() => navigator.clipboard.readText());
  const file = page.waitForEvent("download");
  await activate(section.getByTestId("download-payload"));
  const download = await file;
  const downloaded = await text(await download.createReadStream());
  await download.delete();
  expect(copied === displayed && downloaded === displayed).toBe(true);
  await expectNoHorizontalScroll(page);
}

const creates = (channel: GuideChannel, root?: string) => editorCreates(channel, practice, root);

test("profile guide filters fake calls without exposing headers or unrelated bodies", async () => {
  const probe = "GuideHeaderProbe7";
  const body = JSON.stringify({ message: practice });
  const entry = {
    method: "POST",
    path: "/api/v4/posts",
    status: 201,
    body,
    headers: { "X-Probe": [probe] },
  };
  const log = JSON.stringify([entry, { ...entry, body: JSON.stringify({ message: probe }) }]);
  const filtered = await markedCreates(new Response(log), "mattermost", practice);
  expect(filtered.length).toBe(1);
  expect(filtered[0]?.body === body).toBe(true);
  expect(JSON.stringify(filtered).includes(probe)).toBe(false);
  for (const error of [
    new Response(log, { status: 503 }),
    new Response(JSON.stringify([{ ...entry, status: probe }])),
    new Response(JSON.stringify([{ ...entry, body: practice + probe }])),
  ]) {
    let safe = false;
    try {
      await markedCreates(error, "mattermost", practice);
    } catch (reason) {
      safe =
        reason instanceof Error &&
        !reason.message.includes(probe) &&
        !reason.message.includes(practice);
    }
    expect(safe).toBe(true);
  }
});

// Only the test mark and the inert controls differ from the preview for
// this public sample. Never include an entire messenger request in a diff.
function unmark(value: unknown, parent = ""): unknown {
  if (typeof value === "string") return value.replace(/^🧪 Test message(?: · |\n\n?|$)/, "");
  if (Array.isArray(value)) return value.map((part: unknown) => unmark(part, parent));
  if (!value || typeof value !== "object") return value;
  const entries = Object.entries(object.parse(value)).filter(([field, child]) => {
    if (parent === "actions" && field === "integration") {
      const callback = object.parse(child);
      const context = object.parse(callback.context);
      expect(callback.url === "" && context.key_id === "").toBe(true);
      expect(typeof context.action === "string" && /^preview-\d+$/.test(context.action)).toBe(true);
      expect("secret" in context || "test" in context).toBe(false);
      return false;
    }
    if (parent === "buttons" && field === "data") {
      expect(typeof child === "string" && /^preview-\d+$/.test(child)).toBe(true);
      return false;
    }
    return parent !== "actions" || field !== "id";
  });
  return Object.fromEntries(entries.map(([key, item]) => [key, unmark(item, key)]));
}

function compareRequest(
  channel: GuideChannel,
  request: EditorCall | undefined,
  expected: unknown,
  root?: string,
) {
  if (!request) throw new Error("Missing messenger request");
  expect(Math.floor(request.status / 100)).toBe(2);
  expect(request.body.includes("🧪 Test message")).toBe(true);
  let body: Record<string, unknown>;
  try {
    body = object.parse(JSON.parse(request.body));
  } catch {
    throw new Error("Invalid editor request");
  }
  if (channel === "mattermost" && root) {
    expect(body.root_id === root).toBe(true);
    body.root_id = "preview";
  }
  if (channel === "bridge") {
    expect(body.notify === false && Array.isArray(body.mentions) && !body.mentions.length).toBe(
      true,
    );
    if (root) {
      expect(request.path === "/v1/messages/" + root + "/thread-replies").toBe(true);
      expect(body.thread_ref === null).toBe(true);
      body.thread_ref = "preview";
    } else {
      expect(body.kind === "test").toBe(true);
      body.kind = "root";
    }
  }
  expect(
    isDeepStrictEqual(unmark(body), expected),
    channel + (root ? " Reminder" : " Root message"),
  ).toBe(true);
}

async function posted(channel: GuideChannel) {
  if (channel === "mattermost") {
    const root = (await nativePosts(practice)).at(-1);
    if (!root) throw new Error("Missing Mattermost Root message");
    return {
      post: root,
      deleted: !!root.delete_at,
      replies: await nativePosts(practice, root.id),
    };
  }
  const post = (await bridgeMessages(practice)).at(-1);
  if (!post) throw new Error("Missing Bridge Root message");
  return { post, deleted: post.deleted, replies: post.replies };
}

async function operation(page: Page, label: string, ru: boolean, refused = false) {
  const sent = page.waitForResponse(
    (res) => res.request().method() === "POST" && res.url().endsWith("/operations"),
  );
  await activate(editorAction(page, label));
  const response = await sent;
  expect(response.status()).toBe(200);
  const result: MessageTestOperation = await response.json();
  expect(result.state).toBe(refused ? "failed" : "succeeded");
  await expect(editorAction(page, ru ? "Проверить сеанс" : "Check session")).toBeVisible({
    timeout: 30_000,
  });
  return result;
}

async function checkAfterLoss(
  page: Page,
  ru: boolean,
  repeat: string,
  writes: string[],
  expected: number,
) {
  const action = editorAction(page, repeat);
  const warning = ru ? "Браузер не получил ответ" : "The browser lost the response";
  await expect(action).toBeVisible({ timeout: 45_000 });
  await expect(testPanel(page).getByRole("alert")).toContainText(warning);
  const read = page.waitForResponse((res) => {
    const path = new URL(res.url()).pathname;
    return (
      res.request().method() === "GET" &&
      path.startsWith(sessions) &&
      !path.slice(sessions.length).includes("/")
    );
  });
  await activate(editorAction(page, ru ? "Проверить сеанс" : "Check session"));
  const response = await read;
  expect(response.status()).toBe(200);
  const session: MessageTestSession = await response.json();
  await expect(action).toBeVisible({ timeout: 45_000 });
  await expect(testPanel(page).getByRole("alert")).toContainText(warning);
  await expect(
    editorAction(page, ru ? "Отправить · Корневое сообщение" : "Send Root message"),
  ).toHaveCount(0);
  await expect(
    editorAction(page, ru ? "Обновить · Корневое сообщение" : "Update Root message"),
  ).toHaveCount(0);
  expect(writes.length).toBe(expected);
  return session;
}

async function recoverRoot(
  page: Page,
  channel: GuideChannel,
  ru: boolean,
  count: number,
  writes: string[],
  previous?: MessageTestOperation,
) {
  // Abort at the browser boundary on either side of acceptance. Keep the
  // interceptor installed while the resulting session read is in flight.
  let committed: string | undefined;
  let interrupted = false;
  const before = writes.length;
  const pattern = "**/message-test-sessions/*/operations";
  await page.route(pattern, async (route) => {
    if (interrupted) return route.continue();
    interrupted = true;
    if (channel === "bridge") {
      const response = await route.fetch();
      expect(response.status()).toBe(200);
      const recorded: MessageTestOperation = await response.json();
      expect(recorded.state).toBe("succeeded");
      committed = recorded.id;
    }
    return route.abort("failed");
  });
  const send = ru ? "Отправить · Корневое сообщение" : "Send Root message";
  await activate(editorAction(page, previous ? "Update Root message" : send));
  const repeat = ru ? "Повторить исходный запрос" : "Repeat original request";
  const checked = await checkAfterLoss(page, ru, repeat, writes, before + 1);
  expect(interrupted).toBe(true);
  expect(checked.last_operation?.id).toBe(previous?.id ?? committed);
  if (previous) {
    // The browser missed this edit before acceptance. The visible Confirmed
    // belongs to the earlier send, even after an explicit session check.
    await expect(page.getByTestId("editor-test-operation").first()).toContainText("Confirmed.");
    expect((await posted(channel)).post.edits?.length ?? 0).toBe(0);
  }
  expect((await creates(channel)).length).toBe(count + (committed || previous ? 1 : 0));
  const result = await operation(page, repeat, ru);
  await page.unroute(pattern);
  if (committed) expect(result.id).toBe(committed);
  if (previous) expect(result.id).not.toBe(previous.id);
  expect((await creates(channel)).length).toBe(count + 1);
  return result;
}

async function cleanup(
  page: Page,
  ru: boolean,
  id: string,
  channel: GuideChannel,
  writes: string[],
) {
  const saved = await posted(channel);
  const ids = [saved.post.id, ...saved.replies.map((reply) => reply.id)];
  // Lose the request before acceptance on Mattermost and only the response
  // on Bridge. The live Mattermost root is never eligible for removal.
  const accepted = channel === "bridge";
  const eligible = saved.replies.length + (channel === "mattermost" ? 0 : 1);
  expect(await editorDeletes(channel, ids)).toBe(0);
  const read = page.waitForResponse(
    (res) => new URL(res.url()).pathname === sessions + id && res.request().method() === "GET",
  );
  await activate(editorAction(page, ru ? "Проверить перед очисткой" : "Review cleanup"));
  const fresh: MessageTestSession = await (await read).json();
  const before = writes.length;
  const original: { input?: MessageTestCleanupInput; result?: MessageTestCleanup } = {};
  const pattern = "**" + sessions + id + "/cleanup";
  await page.route(pattern, async (route) => {
    if (original.input) return route.continue();
    original.input = route.request().postDataJSON();
    if (accepted) {
      const recorded = await route.fetch();
      expect(recorded.status()).toBe(200);
      original.result = await recorded.json();
    }
    return route.abort("failed");
  });
  await activate(editorAction(page, ru ? "Удалить тестовые сообщения" : "Remove test messages"));
  const repeat = ru ? "Повторить исходную очистку" : "Repeat original cleanup";
  const checked = await checkAfterLoss(page, ru, repeat, writes, before + 1);
  expect(checked.id).toBe(id);
  expect(original.input?.cleanup_revision === fresh.cleanup_revision).toBe(true);
  expect(!!original.result).toBe(accepted);
  expect(isDeepStrictEqual(checked.cleanup, original.result)).toBe(true);
  expect(await editorDeletes(channel, ids)).toBe(accepted ? eligible : 0);
  const result = page.waitForResponse(
    (res) => new URL(res.url()).pathname === sessions + id + "/cleanup",
  );
  await activate(editorAction(page, repeat));
  const response = await result;
  expect(response.status()).toBe(200);
  const input: MessageTestCleanupInput = response.request().postDataJSON();
  expect(isDeepStrictEqual(input, original.input)).toBe(true);
  const outcome: MessageTestCleanup = await response.json();
  if (original.result) expect(isDeepStrictEqual(outcome, original.result)).toBe(true);
  await expect(editorAction(page, repeat)).toHaveCount(0);
  await expect(page.getByTestId("editor-test-cleanup")).toBeVisible();
  await page.unroute(pattern);
  expect(writes.length).toBe(before + 2);
  expect(await editorDeletes(channel, ids)).toBe(eligible);
  return outcome;
}

async function switchToBridge(page: Page, previous: string, writes: string[]) {
  const total = writes.length;
  const count = (await creates("bridge")).length;
  const before = await state(setup.targets.bridge);
  await activate(editorAction(page, "Start new"));
  await expect(editorAction(page, "Check test address")).toBeVisible();
  await activate(page.getByRole("tab", { name: "Bridge", exact: true }));
  await page.locator("#profile-target").selectOption(setup.targets.bridge);
  const status = page.locator("#preview-status");
  await expect(status).toHaveValue("acknowledged");
  const heading = page.getByTestId("simulation-state").locator("strong");
  await expect(heading).toHaveText("Acknowledged · EN");
  await status.selectOption({ label: "Use source value" });
  await expect(heading).toHaveText("Firing · EN");
  await expect(page.locator("#preview-event")).toHaveValue("reminder");
  expect((await page.locator("#preview-json").inputValue()) === (await guideExample())).toBe(true);
  expect(writes.length).toBe(total);
  const checked = await checkGuideAddress(page, false, false);
  expect(checked.destination_id).toBe(setup.targets.bridge);
  const first = await operation(page, "Send Root message", false);
  expect(first.session_id).not.toBe(previous);
  expect((await creates("bridge")).length).toBe(count + 1);
  const result = await cleanup(page, false, first.session_id, "bridge", writes);
  expect(result.items.map((item) => item.state)).toEqual(["removed_or_absent"]);
  expect(writes.slice(total)).toEqual([
    "/api/v1/message-test-targets/preview",
    "/api/v1/message-test-sessions",
    sessions + first.session_id + "/operations",
    sessions + first.session_id + "/cleanup",
    sessions + first.session_id + "/cleanup",
  ]);
  expect(await state(setup.targets.bridge)).toEqual(before);
}

for (const [channel, ru, refused] of [
  ["mattermost", false, false],
  ["bridge", true, false],
  ["bridge", false, true],
] as const) {
  test(
    "profile guide on " + channel + (refused ? " without reply editing" : " with edits"),
    async ({ page, signInAdmin }) => {
      test.setTimeout(150_000);
      await signInAdmin(admin, ru ? "ru" : "en");
      if (channel === "bridge") {
        await fbr("PUT", "/config", {
          capabilities: { ...DEFAULT_BRIDGE_CAPABILITIES, edit_thread_replies: !refused },
        });
        await checkConnection(admin, await connectionNamed(admin, "Example Bridge"));
      }
      const csp = watchCsp(page);
      await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
      const target = setup.targets[channel];
      const before = await state(target);
      const count = (await creates(channel)).length;
      const submissions: MessageTestOperationInput[] = [];
      const writes: string[] = [];
      page.on("request", (request) => {
        const path = new URL(request.url()).pathname;
        if (["GET", "HEAD"].includes(request.method()) || path === preview) return;
        if (path.endsWith("/operations")) submissions.push(request.postDataJSON());
        if (/^\/api\/v1\/(message-|destinations|routes|alert-groups)/.test(path)) writes.push(path);
      });
      await chooseGuideTarget(page, setup, channel);
      const sample = await exerciseSources(page, ru);
      const root = page.getByTestId("profile-preview");
      if (channel === "bridge") {
        await activate(root.getByTestId("show-body"));
        expect((await root.getByTestId("technical-text").textContent()) === sample.root.body).toBe(
          true,
        );
        await activate(root.getByTestId("show-layout"));
        await expect(root.getByTestId("layout-reason")).toContainText(
          ru ? "не поддерживает структурированные блоки" : "does not support structured blocks",
        );
      }
      await compareExport(page, root, sample.root, ru);
      await compareExport(page, page.getByTestId("reply-preview"), sample.reply, ru);
      await page.setViewportSize({ width: 360, height: 800 });
      await activate(
        page.getByRole("button", { name: ru ? "Предпросмотр" : "Preview", exact: true }),
      );
      await expectNoHorizontalScroll(page);
      expect(writes).toEqual([]);
      const checked = await checkGuideAddress(page, ru, channel === "mattermost");
      expect(checked.destination_id).toBe(target);
      expect(checked.capabilities.edit_reply).toBe(!refused);
      expect((await creates(channel)).length).toBe(count);
      const first = await recoverRoot(page, channel, ru, count, writes);
      expect(isDeepStrictEqual(submissions[0], submissions[1])).toBe(true);
      const reply = await operation(page, ru ? "Отправить · Напоминание" : "Send Reminder", ru);
      expect([first.slot, reply.slot]).toEqual(["root", "reminder"]);
      expect(submissions.length).toBe(3);
      for (const input of submissions)
        expect(isDeepStrictEqual(input.draft, sample.draft)).toBe(true);
      const saved = await posted(channel);
      const rootID = saved.post.id;
      expect(saved.replies.length).toBe(1);
      const calls = (await creates(channel, rootID)).slice(count);
      expect(calls.length).toBe(2);
      compareRequest(channel, calls[0], sample.root);
      compareRequest(channel, calls[1], sample.reply, rootID);

      await page.locator("#preview-status").selectOption("acknowledged");
      await expect(page.getByTestId("simulation-state")).toContainText(
        ru ? "Подтверждена" : "Acknowledged",
      );
      const native = channel === "mattermost";
      const edit = native
        ? await recoverRoot(page, channel, ru, count, writes, first)
        : await operation(page, ru ? "Обновить · Корневое сообщение" : "Update Root message", ru);
      if (native) expect(isDeepStrictEqual(submissions[3], submissions[4])).toBe(true);
      expect(edit.slot_revision).toBe(2);
      const child = await operation(
        page,
        ru ? "Обновить · Напоминание" : "Update Reminder",
        ru,
        refused,
      );
      const updated = await posted(channel);
      expect(updated.post.id).toBe(rootID);
      expect(updated.post.edits?.length).toBe(1);
      expect(updated.replies.map((item) => item.id)).toEqual(saved.replies.map((item) => item.id));
      if (refused) {
        expect(child.reason).toBe("unsupported");
        expect(child.replacement_available).toBe(true);
        const review = editorAction(page, "Review replacement · Reminder");
        await activate(review);
        const total = writes.length;
        await activate(editorAction(page, "Cancel"));
        expect(writes).toHaveLength(total);
        expect((await creates(channel, rootID)).length).toBe(count + 2);
        await activate(review);
        await operation(page, "Send new · Reminder", ru);
        const replacement = submissions.at(-1);
        expect(replacement?.replaces_operation_id).toBe(child.id);
        expect(replacement?.acknowledge_duplicate).toBe(true);
        expect(isDeepStrictEqual(replacement?.draft, submissions[4]?.draft)).toBe(true);
        expect(replacement?.operation_key !== submissions[4]?.operation_key).toBe(true);
        expect((await posted(channel)).replies.length).toBe(2);
      } else {
        expect(child.slot_revision).toBe(2);
        expect(updated.replies[0]?.edits?.length).toBe(1);
      }
      await expectNoHorizontalScroll(page);
      const result = await cleanup(page, ru, first.session_id, channel, writes);
      expect(result.items.map((item) => item.state)).toEqual(
        native
          ? ["removed", "unsupported"]
          : Array<string>(refused ? 3 : 2).fill("removed_or_absent"),
      );
      expect([result.remaining_count, result.unlocated_count]).toEqual([native ? 1 : 0, 0]);
      const final = await posted(channel);
      expect(final.deleted).toBe(!native);
      expect(final.replies.length).toBe(0);
      expect((await creates(channel, rootID)).length).toBe(count + (refused ? 3 : 2));
      expect(writes).toEqual([
        "/api/v1/message-test-targets/preview",
        "/api/v1/message-test-sessions",
        ...Array<string>(refused || native ? 6 : 5).fill(
          sessions + first.session_id + "/operations",
        ),
        sessions + first.session_id + "/cleanup",
        sessions + first.session_id + "/cleanup",
      ]);
      expect(await state(target)).toEqual(before);
      if (native) await switchToBridge(page, first.session_id, writes);
      expect(csp).toEqual([]);
      await expectNoHorizontalScroll(page);
    },
  );
}
