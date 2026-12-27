// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { isDeepStrictEqual } from "node:util";

import { expect, type Locator, type Page } from "@playwright/test";

import type {
  MessageProfileDraft,
  MessageProfileDraftChannel,
  MessageTestCleanup,
  MessageTestCleanupInput,
  MessageTestOperation,
  MessageTestOperationInput,
  MessageTestSession,
  MessageTestSessionInput,
  MessageTestTarget,
} from "../src/api/gen/model";
import { test } from "./admin-language";
import {
  bridgePosts,
  creates,
  destinationState,
  dropEditor,
  expectOwner,
  marker,
  mattermostReplies,
  mattermostRoots,
  readOnCompanion,
  secondary,
  seedEditor,
  slackThreads,
  startReplica,
  telegramCopies,
  waitForCopy,
} from "./editor-test-fixtures";
import {
  type Api,
  TEAM_SPEC_PASSWORD,
  adminApi,
  advance,
  chooseLanguage,
  ensureLocalUser,
  expectNoHorizontalScroll,
  fbr,
  scalar,
  shot,
  shotOf,
  signIn,
  watchCsp,
} from "./support";
import { preview } from "./visual-message-profile-fixtures";

test.describe.configure({ mode: "serial" });

let admin: Api;
let seed: Awaited<ReturnType<typeof seedEditor>>;
let pair: Awaited<ReturnType<typeof startReplica>>;
const sessions = "/api/v1/message-test-sessions";
const checkPath = "/api/v1/message-test-targets/preview";
const panel = (page: Page) => page.getByTestId("editor-tests");
const profile = () => "/message-profiles/" + seed.profile.id;
const layout = () => "/routes/" + seed.route.id + "/message-layout";
const route = () => layout() + "?profile=true";
const storage = (scope = seed.profile.id) => "muster.editor.test." + scope;
const stored = (tab: Page, scope?: string) =>
  tab.evaluate((key) => sessionStorage.getItem(key), storage(scope));

test.beforeAll(async () => {
  test.setTimeout(120_000);
  admin = await adminApi();
  pair = await startReplica();
  seed = await seedEditor(admin);
});

test.afterAll(async () => {
  try {
    if (pair) await pair.stop();
    if (admin) await dropEditor(admin);
  } finally {
    await admin?.dispose();
  }
});

const actions = {
  check: ["Check test address", "Проверить адрес для теста"],
  open: ["Open test session", "Начать сеанс тестирования"],
  refresh: ["Check session", "Проверить сеанс"],
  proceed: ["Continue", "Продолжить"],
  restart: ["Start new", "Начать новый"],
  send: ["Send Root message", "Отправить · Корневое сообщение"],
  update: ["Update Root message", "Обновить · Корневое сообщение"],
  reply: ["Send Reminder", "Отправить · Напоминание"],
  editReply: ["Update Reminder", "Обновить · Напоминание"],
  review: ["Review cleanup", "Проверить перед очисткой"],
  remove: ["Remove test messages", "Удалить тестовые сообщения"],
  repeat: ["Repeat original request", "Повторить исходный запрос"],
} as const;

type Language = "en" | "ru";
function button(page: Page, action: keyof typeof actions, language: Language) {
  return panel(page).getByRole("button", {
    name: actions[action][language === "ru" ? 1 : 0],
    exact: true,
  });
}

async function enter(locator: Locator) {
  await expect(locator).toBeEnabled();
  await locator.focus();
  await expect(locator).toBeFocused();
  await locator.press("Enter");
}

async function capture(page: Page, language: Language, name: string, section = panel(page)) {
  for (const width of [1280, 360]) {
    await page.setViewportSize({ width, height: 820 });
    if (width === 360 && !(await section.isVisible()))
      await enter(
        page.getByRole("button", {
          name: language === "ru" ? "Предпросмотр" : "Preview",
          exact: true,
        }),
      );
    await expect(section).toBeVisible();
    await section.scrollIntoViewIfNeeded();
    await expectNoHorizontalScroll(page);
    const file = "editor-" + name + "-" + language + "-" + width;
    await shotOf(section, file);
    await shot(page, file + "-page");
  }
  await page.setViewportSize({ width: 1280, height: 820 });
}

function observe(page: Page) {
  const writes: string[] = [];
  const drafts: MessageProfileDraft[] = [];
  const operations: MessageTestOperationInput[] = [];
  const reads: string[] = [];
  page.on("request", (request) => {
    const path = new URL(request.url()).pathname;
    if (path === preview && request.method() === "POST") {
      drafts.push(request.postDataJSON());
    } else if (request.method() === "GET") {
      if (path.startsWith(sessions + "/")) reads.push(path);
    } else if (/^\/api\/v1\/(message-|destinations|routes|alert-groups)/.test(path)) {
      writes.push(path);
      if (path.endsWith("/operations")) operations.push(request.postDataJSON());
    }
  });
  return { writes, reads, operations, latest: () => drafts.at(-1) };
}

async function choose(page: Page, channel: MessageProfileDraftChannel) {
  await page.locator("#editing-channel").selectOption(channel);
  await page.locator("#profile-target").selectOption(seed.destination(channel));
  await reminder(page);
}

async function reminder(page: Page) {
  await page.locator("#preview-source").selectOption("mixed_statuses");
  await page.locator("#preview-event").selectOption("reminder");
  await expect(page.getByTestId("reply-preview")).toBeVisible();
  await expect(page.getByTestId("profile-test")).toHaveCount(0);
}

function posted(page: Page, suffix: string) {
  return page.waitForResponse(
    (response) =>
      response.request().method() === "POST" && new URL(response.url()).pathname.endsWith(suffix),
  );
}

async function openSession(page: Page, language: Language, ordinary = false) {
  const check = posted(page, checkPath);
  await enter(button(page, "check", language));
  const response = await check;
  expect(response.status()).toBe(200);
  const target: MessageTestTarget = await response.json();
  const address = panel(page).getByTestId("editor-test-address");
  for (const field of [
    target.destination_name,
    target.connection_id,
    target.chat_id,
    target.team_id,
    target.discussion_chat_id,
  ]) {
    if (field) await expect(address).toContainText(field);
  }
  expect(target.confirmation_required).toBe(ordinary);
  const acknowledge = panel(page).getByRole("checkbox");
  if (ordinary) {
    await expect(button(page, "open", language)).toBeDisabled();
    await expect(acknowledge).not.toBeChecked();
    await expect(address).toContainText("ch-infra-notice");
    await capture(page, language, "ordinary");
    await acknowledge.press("Space");
    await expect(acknowledge).toBeChecked();
  } else {
    await expect(acknowledge).toHaveCount(0);
  }
  const opened = posted(page, sessions);
  await enter(button(page, "open", language));
  const answer = await opened;
  expect(answer.status()).toBe(201);
  const input: MessageTestSessionInput = answer.request().postDataJSON();
  expect(input.acknowledge_ordinary === true).toBe(ordinary);
  expect(input.confirmation === target.confirmation).toBe(true);
  const session: MessageTestSession = await answer.json();
  expect(session.known_message_count).toBe(0);
  await expect(button(page, "send", language)).toBeVisible();
  await expect(button(page, "reply", language)).toHaveCount(0);
  return { id: session.id, editor: input.editor_id };
}

// Keep interception active until the browser finishes recovery. Removing the
// last route at abort time can race the session GET issued by that abort.
// On Mattermost each GET repeats three interactive checks with separate
// limiter waits. Observe both real responses before measuring the UI transition.
async function loseRootResponse(page: Page, language: Language, id: string) {
  const sessionPath = sessions + "/" + id;
  const operationPath = sessionPath + "/operations";
  const matches = (url: URL) =>
    url.pathname === sessionPath || url.pathname.startsWith(operationPath);
  const results: string[] = [];
  const reads: string[] = [];
  await page.route(matches, async (intercepted) => {
    const request = intercepted.request();
    const path = new URL(request.url()).pathname;
    if (request.method() === "POST" && path === operationPath && results.length === 0) {
      const response = await intercepted.fetch();
      expect(response.status()).toBe(200);
      const committed: MessageTestOperation = await response.json();
      expect(committed.state).toBe("succeeded");
      results.push(committed.id);
      await intercepted.abort("failed");
      return;
    }
    if (request.method() === "GET" && results.length) {
      reads.push(path);
      await expect(panel(page)).toBeVisible();
      await expect(panel(page).getByRole("button")).toHaveCount(0);
      await expect(page.locator("#profile-target")).toBeEnabled();
    }
    await intercepted.continue();
  });
  try {
    const [state, operation] = await Promise.all([
      page.waitForResponse(
        (response) =>
          results.length === 1 &&
          response.request().method() === "GET" &&
          new URL(response.url()).pathname === sessionPath,
        { timeout: 30_000 },
      ),
      page.waitForResponse(
        (response) =>
          results.length === 1 &&
          response.request().method() === "GET" &&
          new URL(response.url()).pathname.startsWith(operationPath + "/"),
        { timeout: 45_000 },
      ),
      enter(button(page, "send", language)),
    ]);
    expect([state.status(), operation.status()]).toEqual([200, 200]);
    const session: MessageTestSession = await state.json();
    const checked: MessageTestOperation = await operation.json();
    expect(session.last_operation?.id).toBe(results[0]);
    expect(checked.id).toBe(results[0]);
    expect(checked.state).toBe("succeeded");
    expect(reads).toEqual([sessionPath, operationPath + "/" + checked.id]);
    await expect(button(page, "repeat", language)).toBeVisible();
  } finally {
    await page.unroute(matches);
  }
}

async function run(
  page: Page,
  action: "send" | "update" | "reply" | "editReply" | "repeat",
  language: Language,
  expected: MessageTestOperation["state"] = "succeeded",
) {
  const result = posted(page, "/operations");
  await enter(button(page, action, language));
  const response = await result;
  expect(response.status()).toBe(200);
  const operation: MessageTestOperation = await response.json();
  expect(operation.state, operation.reason).toBe(expected);
  await expect(button(page, "refresh", language)).toBeVisible();
  return operation;
}

async function cleanup(page: Page, language: Language) {
  const read = page.waitForResponse(
    (res) =>
      res.request().method() === "GET" && new URL(res.url()).pathname.startsWith(sessions + "/"),
  );
  await enter(button(page, "review", language));
  const fresh: MessageTestSession = await (await read).json();
  const removal = posted(page, "/cleanup");
  await enter(button(page, "remove", language));
  const response = await removal;
  expect(response.status()).toBe(200);
  const input: MessageTestCleanupInput = response.request().postDataJSON();
  expect(input.cleanup_revision === fresh.cleanup_revision).toBe(true);
  const result: MessageTestCleanup = await response.json();
  await expect(page.getByTestId("editor-test-cleanup")).toBeVisible();
  return result;
}

async function copiedCatalogue(page: Page, language: Language) {
  const opened = page.waitForEvent("popup");
  await page.evaluate(() => {
    window.open("/message-profiles", "_blank");
  });
  const copy = await opened;
  await copy.waitForURL("**/message-profiles");
  const reference = await stored(page);
  expect(reference !== null && (await stored(copy)) === reference).toBe(true);
  const log = observe(copy);
  await copy.reload();
  await enter(copy.getByRole("button", { name: marker, exact: true }));
  await enter(copy.locator('a[href="' + profile() + '"]'));
  await expect(button(copy, "proceed", language)).toBeVisible();
  await expect(button(copy, "restart", language)).toBeVisible();
  await expect(button(copy, "review", language)).toHaveCount(0);
  expect(log.writes).toEqual([]);
  await copy.close();
}

async function restoredTab(page: Page, language: Language, checkCopy = false) {
  // Playwright does not expose the browser's Reopen Closed Tab command.
  // Restore just the tab's actual stored reference after closing its owner.
  const context = page.context();
  // A full navigation fires pagehide. Carry the reference the browser
  // actually retained, including the handoff left by the departing owner.
  await page.goto("/message-profiles");
  if (checkCopy) await copiedCatalogue(page, language);
  const reference = await stored(page);
  if (!reference) throw new Error("Missing test reference");
  await page.close();
  const next = await context.newPage();
  const log = observe(next);
  await next.goto("/profile");
  await next.evaluate(({ key, saved }) => sessionStorage.setItem(key, saved), {
    key: storage(),
    saved: reference,
  });
  await next.goto(profile());
  await expect(button(next, "proceed", language)).toBeVisible();
  await expect(button(next, "restart", language)).toBeVisible();
  await expect(button(next, "update", language)).toHaveCount(0);
  await expect(button(next, "review", language)).toHaveCount(0);
  await expect(next.getByTestId("editor-test-address")).toContainText("ch-infra-notice");
  await expect(next.getByTestId("editor-test-count")).toContainText(
    language === "ru" ? "минут" : "minutes left",
  );
  expect(log.reads.length).toBeGreaterThan(0);
  expect(log.writes).toEqual([]);
  return { next, log };
}

const liveBridgeIds = async () =>
  (await bridgePosts()).filter((post) => !post.deleted).map((post) => post.id);

async function duplicate(page: Page, language: Language) {
  const opened = page.waitForEvent("popup");
  await page.evaluate(() => {
    window.open("/profile", "_blank");
  });
  const copy = await opened;
  await copy.waitForURL("**/profile");
  const reference = await stored(page);
  expect(reference !== null && (await stored(copy)) === reference).toBe(true);
  const log = observe(copy);
  await copy.goto(profile());
  await choose(copy, "mattermost");
  await expect(button(copy, "check", language)).toBeVisible();
  await expect(button(copy, "proceed", language)).toHaveCount(0);
  expect(log.reads).toEqual([]);
  expect(log.writes).toEqual([]);
  await copy.close();
  await expect(button(page, "update", language)).toBeVisible();
}

const timeline = () =>
  scalar(
    "SELECT count(*) FROM timeline_entries t JOIN alert_groups g ON g.org_id=t.org_id AND g.id=t.alert_group_id WHERE g.public_id=$1",
    [seed.group],
  );

for (const language of ["en", "ru"] as const) {
  const ru = language === "ru";
  const markerLabel = ru ? "Тестовое место доставки" : "Test destination";

  test("writer changes only the test marker in " + language, async ({ page, signInAdmin }) => {
    await signInAdmin(admin, language);
    const id = seed.destination("mattermost");
    await page.goto("/destinations/" + id);
    const control = page.getByRole("checkbox", { name: markerLabel, exact: true });
    for (const marked of [true, false]) {
      await control.press("Space");
      await expect(control).toBeChecked({ checked: marked });
      await enter(page.getByRole("button", { name: ru ? "Сохранить" : "Save", exact: true }));
      await expect(page.getByTestId("destination-status")).toHaveText(ru ? "Сохранено." : "Saved.");
      expect(await destinationState(admin, id)).toEqual({ state: "broken", marked });
    }
  });

  test("viewer reads the marker without test controls in " + language, async ({ page }) => {
    const login = "editor-viewer-" + language;
    await ensureLocalUser(admin, login, "viewer");
    await signIn(page, login, TEAM_SPEC_PASSWORD);
    if (ru) {
      await page.goto("/profile");
      await chooseLanguage(page, "ru");
    }
    const log = observe(page);
    await page.goto("/destinations/" + seed.destination("slack"));
    const control = page.getByRole("checkbox", { name: markerLabel, exact: true });
    await expect(control).toBeChecked();
    await expect(control).toBeDisabled();
    await page.goto(profile());
    await expect(page.getByTestId("profile-scope")).toBeVisible();
    await expect(panel(page)).toHaveCount(0);
    await expect(page.getByTestId("profile-test")).toHaveCount(0);
    expect(log.writes).toEqual([]);
  });

  test(
    "ordinary address, lost browser response, same-tab edits and restoration in " + language,
    async ({ page, signInAdmin }) => {
      test.setTimeout(150_000);
      const violations = watchCsp(page);
      await signInAdmin(admin, language);
      const history = await timeline();
      const before = (await creates("mattermost")).length;
      const log = observe(page);
      await page.goto(profile());
      await choose(page, "mattermost");
      const { id, editor } = await openSession(page, language, true);
      expect(log.writes).toEqual([checkPath, sessions]);
      expect((await creates("mattermost")).length).toBe(before);
      const operationPath = sessions + "/" + id + "/operations";
      await loseRootResponse(page, language, id);
      const committed = await readOnCompanion(page, id, editor);
      const first = committed.last_operation;
      if (!first) throw new Error("Missing committed Root message");
      expect(first.state).toBe("succeeded");
      await expectOwner(first.id, pair.primary);
      expect(log.reads).toContain(operationPath + "/" + first.id);
      expect(log.operations.length).toBe(1);
      expect(isDeepStrictEqual(log.operations[0]?.draft, log.latest())).toBe(true);
      expect((await creates("mattermost")).length).toBe(before + 1);
      await page.reload();
      await expect(page.locator("#profile-target")).toHaveValue(seed.destination("mattermost"));
      await expect(button(page, "repeat", language)).toHaveCount(0);
      await reminder(page);
      await expect(button(page, "repeat", language)).toBeVisible();
      expect(log.operations.length).toBe(1);
      const replay = await run(page, "repeat", language);
      expect(replay.id).toBe(first.id);
      expect(isDeepStrictEqual(log.operations[0], log.operations[1])).toBe(true);
      expect((await creates("mattermost")).length).toBe(before + 1);
      const root = (await mattermostRoots()).at(-1);
      if (!root) throw new Error("Missing test post");
      const child = await run(page, "reply", language);
      expect(child.slot).toBe("reminder");
      const reply = (await mattermostReplies(root.id)).at(-1);
      if (!reply) throw new Error("Missing test reply");
      expect(isDeepStrictEqual(log.operations[2]?.draft, log.latest())).toBe(true);
      await page.reload();
      await expect(button(page, "update", language)).toBeVisible();
      await expect(button(page, "proceed", language)).toHaveCount(0);
      await reminder(page);
      await duplicate(page, language);
      expect(log.operations.length).toBe(3);
      await page.locator("#preview-status").selectOption("acknowledged");
      await expect(page.getByTestId("simulation-state")).toContainText(
        ru ? "Подтверждена" : "Acknowledged",
      );
      const update = await run(page, "update", language);
      const edit = await run(page, "editReply", language);
      expect([update.slot_revision, edit.slot_revision]).toEqual([2, 2]);
      expect(isDeepStrictEqual(log.operations[4]?.draft, log.latest())).toBe(true);
      const roots = await mattermostRoots();
      expect(roots.at(-1)?.id).toBe(root.id);
      expect(roots.at(-1)?.edits?.length).toBe(1);
      const replies = await mattermostReplies(root.id);
      expect(replies.map((item) => item.id)).toEqual([reply.id]);
      expect(replies[0]?.edits?.length).toBe(1);
      expect(log.writes).toEqual([checkPath, sessions, ...Array<string>(5).fill(operationPath)]);
      const restored = await restoredTab(page, language, true);
      await expect(restored.next.getByTestId("editor-test-count")).toContainText(
        ru ? "Известно 2 сообщения" : "2 known messages",
      );
      await capture(restored.next, language, "restore");
      await enter(button(restored.next, "proceed", language));
      await expect(button(restored.next, "update", language)).toBeVisible();
      expect(restored.log.writes).toEqual([]);
      const result = await cleanup(restored.next, language);
      expect(result.items.map((item) => [item.slot, item.state])).toEqual([
        ["reminder", "removed"],
        ["root", "unsupported"],
      ]);
      expect(result.remaining_count).toBe(1);
      const results = restored.next.getByTestId("editor-test-results");
      await expect(results).toContainText(
        ru ? "История отправок и правок" : "Send and edit history",
      );
      await expect(results).toContainText(
        ru ? "чтобы не удалить чужие ответы" : "to protect other people's replies",
      );
      await expect(results).toContainText(
        ru ? "Сообщений без адреса нет" : "All message addresses are known",
      );
      await capture(restored.next, language, "cleanup", results);
      expect((await mattermostRoots()).find((item) => item.id === root.id)?.delete_at).toBe(0);
      expect((await mattermostReplies(root.id)).length).toBe(0);
      const again = await restoredTab(restored.next, language);
      await enter(button(again.next, "restart", language));
      await expect(again.next.getByTestId("editor-test-address")).toHaveCount(0);
      expect(again.log.writes).toEqual([]);
      expect(await timeline()).toBe(history);
      expect(await destinationState(admin, seed.destination("mattermost"))).toEqual({
        state: "broken",
        marked: false,
      });
      expect(violations).toEqual([]);
    },
  );

  test(
    "Bridge without Layout and unsupported reply edit in " + language,
    async ({ page, signInAdmin }) => {
      await signInAdmin(admin, language);
      const log = observe(page);
      await page.goto(route());
      await choose(page, "bridge");
      const root = page.getByTestId("profile-preview");
      await enter(root.getByTestId("show-layout"));
      await expect(root.getByTestId("layout-reason")).toContainText(
        ru ? "не поддерживает структурированные блоки" : "does not support structured blocks",
      );
      await capture(page, language, "bridge-no-layout", root);
      await openSession(page, language);
      await run(page, "send", language);
      await run(page, "reply", language);
      const refused = await run(page, "editReply", language, "failed");
      expect(refused.reason).toBe("unsupported");
      expect(refused.replacement_available).toBe(true);
      const review = panel(page).getByRole("button", {
        name: ru ? "Проверить замену · Напоминание" : "Review replacement · Reminder",
      });
      await enter(review);
      await page.reload();
      await expect(page.locator("#profile-target")).toHaveValue(seed.destination("bridge"));
      await expect(review).toHaveCount(0);
      await reminder(page);
      await expect(review).toBeVisible();
      await expect(panel(page).getByRole("button", { name: ru ? "Отмена" : "Cancel" })).toHaveCount(
        0,
      );
      expect(log.operations.length).toBe(3);
      const result = await cleanup(page, language);
      expect(result.items.map((item) => item.state)).toEqual([
        "removed_or_absent",
        "removed_or_absent",
      ]);
      await expect(page.getByTestId("editor-test-cleanup")).toContainText(
        ru ? "Мост не различает" : "Bridge cannot distinguish",
      );
      expect(result.remaining_count).toBe(0);
      await expect(page.getByTestId("editor-test-cleanup")).toContainText(
        ru ? "Все известные адреса обработаны" : "No known addresses left to clean up",
      );
    },
  );
}

test("a direct Route editor reload continues and a copied Layout asks before resuming", async ({
  page,
  signInAdmin,
}) => {
  await signInAdmin(admin);
  await page.goto(route());
  await choose(page, "bridge");
  const { id } = await openSession(page, "en");
  const owner = observe(page);
  await page.reload();
  await expect(button(page, "review", "en")).toBeVisible();
  await expect(button(page, "proceed", "en")).toHaveCount(0);
  await expect(page.locator("#profile-target")).toHaveValue(seed.destination("bridge"));
  expect(owner.reads).toContain(sessions + "/" + id);
  expect(owner.writes).toEqual([]);

  await page.goto(layout());
  await expect(page.locator('a[href="' + route() + '"]')).toBeVisible();
  const reference = await stored(page, seed.route.id);
  expect(reference?.includes('"reload":true')).toBe(true);
  const opened = page.waitForEvent("popup");
  await page.evaluate((path) => {
    window.open(path, "_blank");
  }, layout());
  const copy = await opened;
  await copy.waitForURL("**" + layout());
  expect(reference !== null && (await stored(copy, seed.route.id)) === reference).toBe(true);
  await copy.reload();
  const link = copy.locator('a[href="' + route() + '"]');
  await expect(link).toBeVisible();
  const log = observe(copy);
  await enter(link);
  await expect(button(copy, "proceed", "en")).toBeVisible();
  await expect(button(copy, "restart", "en")).toBeVisible();
  await expect(button(copy, "review", "en")).toHaveCount(0);
  await expect(button(copy, "send", "en")).toHaveCount(0);
  expect(await copy.evaluate(() => performance.getEntriesByType("navigation")[0]?.name)).toBe(
    page.url(),
  );
  expect(log.reads).toContain(sessions + "/" + id);
  expect(log.writes).toEqual([]);
  await copy.close();
});

test("Bridge cleanup after a lost browser response uses known addresses with a different sample", async ({
  page,
  signInAdmin,
}) => {
  await signInAdmin(admin);
  const before = (await creates("bridge")).length;
  const original = await liveBridgeIds();
  const log = observe(page);
  await page.goto(route());
  await choose(page, "bridge");
  const { id } = await openSession(page, "en");
  await loseRootResponse(page, "en", id);
  expect(await liveBridgeIds()).toHaveLength(original.length + 1);
  await page.reload();
  await expect(page.locator("#profile-target")).toHaveValue(seed.destination("bridge"));
  await page.locator("#preview-source").selectOption("single_alert");
  await expect.poll(() => log.latest()?.source?.example).toBe("single_alert");
  await expect(panel(page)).toContainText("You can still remove messages with known addresses");
  await expect(button(page, "repeat", "en")).toHaveCount(0);
  await expect(button(page, "send", "en")).toHaveCount(0);
  await expect(button(page, "update", "en")).toHaveCount(0);
  const path = sessions + "/" + id;
  expect(log.writes).toEqual([checkPath, sessions, path + "/operations"]);
  const result = await cleanup(page, "en");
  expect(result.items.map((item) => [item.slot, item.state])).toEqual([
    ["root", "removed_or_absent"],
  ]);
  expect(result.remaining_count).toBe(0);
  await reminder(page);
  await expect(button(page, "repeat", "en")).toHaveCount(0);
  await expect(button(page, "update", "en")).toHaveCount(0);
  expect(log.writes).toEqual([checkPath, sessions, path + "/operations", path + "/cleanup"]);
  expect((await creates("bridge")).length).toBe(before + 1);
  expect(await liveBridgeIds()).toEqual(original);
});

test("Telegram removes the publication and its verified discussion copy separately", async ({
  page,
  signInAdmin,
}) => {
  await signInAdmin(admin);
  await page.goto(route());
  await choose(page, "telegram");
  await openSession(page, "en");
  await run(page, "send", "en");
  await waitForCopy();
  const result = await cleanup(page, "en");
  expect(result.items.map((item) => [item.discussion_copy, item.state])).toEqual([
    [true, "removed"],
    [false, "removed"],
  ]);
  await expect(page.getByTestId("editor-test-cleanup")).toContainText("Discussion copy");
  expect(await telegramCopies()).toEqual({ posts: 0, copies: 0 });
});

test("the companion sends a Slack Reminder in the original Thread", async ({
  page,
  signInAdmin,
}) => {
  await signInAdmin(admin);
  await page.goto(secondary + route());
  await choose(page, "slack");
  await openSession(page, "en");
  const root = await run(page, "send", "en");
  await expectOwner(root.id, pair.companion);
  const reply = await run(page, "reply", "en");
  await expectOwner(reply.id, pair.companion);
  const threads = await slackThreads();
  expect(threads.length).toBe(1);
  const thread = threads[0];
  if (!thread) throw new Error("Missing Slack Thread");
  expect(thread.replies.map((r) => r.thread_ts)).toEqual([thread.ts]);
  expect(thread.replies[0]?.ts).not.toBe(thread.ts);
  const result = await cleanup(page, "en");
  expect(result.remaining_count).toBe(0);
});

test("a lost messenger answer needs confirmed replacement and idle expiry never deletes either post", async ({
  page,
  signInAdmin,
}) => {
  await signInAdmin(admin);
  const log = observe(page);
  await page.goto(route());
  await choose(page, "bridge");
  const before = (await creates("bridge")).length;
  const { id, editor } = await openSession(page, "en");
  await fbr("POST", "/faults", {
    path: "/v1/messages",
    body_contains: marker,
    disconnect_after: true,
    times: 1,
  });
  const lost = await run(page, "send", "en", "unknown");
  await expect(panel(page)).toContainText("Another send may leave a duplicate");
  await expect(panel(page)).toContainText("without a known address cannot be removed");
  await expect(button(page, "send", "en")).toHaveCount(0);
  await expect(button(page, "repeat", "en")).toHaveCount(0);
  const marked = await readOnCompanion(page, id, editor);
  expect(marked.root_revision).toBe(0);
  expect(marked.last_operation?.id).toBe(lost.id);
  const review = panel(page).getByRole("button", { name: "Review replacement · Root message" });
  await enter(review);
  const requests = log.writes.length;
  await enter(panel(page).getByRole("button", { name: "Cancel", exact: true }));
  expect(log.writes.length).toBe(requests);
  expect((await creates("bridge")).slice(before)).toEqual([0]);
  await page.reload();
  await expect(page.locator("#profile-target")).toHaveValue(seed.destination("bridge"));
  await expect(review).toHaveCount(0);
  await reminder(page);
  await expect(review).toBeVisible();
  expect(log.writes.length).toBe(requests);
  await enter(review);
  await enter(panel(page).getByRole("button", { name: "Send new · Root message" }));
  await expect(button(page, "update", "en")).toBeVisible();
  expect(log.operations.length).toBe(2);
  const original = log.operations[0];
  const replacement = log.operations[1];
  expect(replacement?.replaces_operation_id).toBe(lost.id);
  expect(replacement?.acknowledge_duplicate).toBe(true);
  expect(replacement?.operation_key !== original?.operation_key).toBe(true);
  expect(isDeepStrictEqual(replacement?.draft, original?.draft)).toBe(true);
  expect((await creates("bridge")).length).toBe(before + 2);
  const saved = await liveBridgeIds();
  expect(saved.length).toBe(2);
  await advance(4 * 3600);
  await enter(button(page, "refresh", "en"));
  await expect(panel(page)).toContainText("expired or is no longer accessible");
  await expect(button(page, "review", "en")).toHaveCount(0);
  await expect(button(page, "update", "en")).toHaveCount(0);
  expect(await liveBridgeIds()).toEqual(saved);
  expect(log.operations.length).toBe(2);
});
