// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Exercise the same editor from both owners. The fake messengers receive
// real draft tests and a new Alert Group after the saved order changes.
import { expect, test, type Locator, type Page, type Request } from "@playwright/test";

import type {
  MessageProfile,
  MessageProfileDraft,
  MessageProfileList,
  MessageProfilePreview,
  Route,
} from "../src/api/gen/model";
import {
  type Api,
  TEAM_SPEC_PASSWORD,
  adminApi,
  ensureLocalUser,
  expectNoHorizontalScroll,
  shot,
  signIn,
  signInAdmin,
  watchCsp,
} from "./support";
import {
  body,
  channels,
  common,
  dropVisual,
  fire,
  group,
  line,
  preview,
  profiles,
  received,
  routes,
  seedVisual,
  setDefault,
} from "./visual-message-profile-fixtures";

test.describe.configure({ mode: "serial" });

let admin: Api;
let seed: Awaited<ReturnType<typeof seedVisual>>;
const profilePath = () => profiles + "/" + seed.profile.id;
const routePath = () => routes + "/" + seed.route.id;
const open = (page: Page) => page.goto("/message-profiles/" + seed.profile.id);
const result = (page: Page) => page.getByTestId("profile-preview");
const tree = (page: Page) => page.locator("#profile-structure");
const occurrence = (within: Locator, id: string) => within.locator(`[data-block="${id}"]`);
const button = (page: Page, name: string) => page.getByRole("button", { name, exact: true });
const save = (page: Page) => page.getByTestId("profile-save");
const selectRoute = (page: Page) => page.locator("#profile-route").selectOption(seed.route.id);
const moved = [group, common, line];
const original = [group, line, common];

function sideEffects(page: Page) {
  const requests: Request[] = [];
  page.on("request", (request) => {
    const path = new URL(request.url()).pathname;
    if (
      path.endsWith("/tests") ||
      (request.method() === "PUT" &&
        [profilePath(), routePath(), routes + "/" + seed.inherited.id].includes(path))
    ) {
      requests.push(request);
    }
  });
  return requests;
}

async function order(within: Locator, ids: string[]) {
  await expect
    .poll(() =>
      within
        .locator("[data-block]")
        .evaluateAll((elements) =>
          elements.slice(1, 4).map((element) => element.getAttribute("data-block")),
        ),
    )
    .toEqual(ids);
}

async function keyboardMove(page: Page) {
  const labels = occurrence(tree(page), common);
  await labels.click();
  await labels.press("Alt+ArrowUp");
  await expect(labels).toBeFocused();
  await order(tree(page), moved);
  await order(result(page), moved);
  await expect(save(page)).toBeEnabled();
}

test.beforeAll(async () => {
  test.setTimeout(120_000);
  admin = await adminApi();
  seed = await seedVisual(admin);
});

test.afterAll(async () => {
  try {
    await dropVisual(admin);
  } finally {
    await admin.dispose();
  }
});

for (const ru of [false, true]) {
  test(
    "selection, scroll and layout at 1280 and 360 in " + (ru ? "Russian" : "English"),
    async ({ page }) => {
      const csp = watchCsp(page);
      const language = ru ? "ru" : "en";
      const login = "mp-visual-" + language;
      await ensureLocalUser(admin, login, "admin");
      await signIn(page, login, TEAM_SPEC_PASSWORD);
      if (ru) {
        await page.goto("/profile");
        await page.getByLabel(/^(Language|Язык)$/).selectOption("ru");
        await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
      }
      const effects = sideEffects(page);
      await page.setViewportSize({ width: 1280, height: 720 });
      await open(page);
      await selectRoute(page);
      await order(result(page), original);
      const panels = page.locator("[data-editor-panel]");
      await expect(panels).toHaveCount(3);
      const properties = page.getByTestId("block-properties");
      const label = occurrence(result(page), common);
      await label.click();
      await expect(occurrence(tree(page), common)).toHaveAttribute("aria-pressed", "true");
      await expect(properties).toContainText(ru ? "Общие метки" : "Common Labels");
      await expect(properties).toContainText(ru ? "Маршрут" : "Route");
      await expect(page.getByTestId("profile-scope")).toContainText(
        ru ? "в профиле" : "in Visual Operations",
      );
      await expectNoHorizontalScroll(page);
      await shot(page, "mp-editor-" + language + "-wide");
      const scrolls = await panels.evaluateAll((elements) =>
        elements.map((el) => {
          const others = elements.filter((other) => other !== el);
          const before = others.map((other) => other.scrollTop);
          el.scrollTop = 20;
          return (
            getComputedStyle(el).overflowY === "auto" &&
            el.scrollTop > 0 &&
            others.every((other, i) => other.scrollTop === before[i])
          );
        }),
      );
      expect(scrolls).toEqual([true, true, true]);
      await occurrence(tree(page), group).click();
      await expect(occurrence(result(page), group)).toHaveAttribute("aria-pressed", "true");
      await expect(properties).toContainText(ru ? "Метки группировки" : "Group Labels");
      await page.setViewportSize({ width: 360, height: 680 });
      const structure = button(page, ru ? "Структура" : "Structure");
      const inspect = button(page, ru ? "Свойства" : "Properties");
      const showPreview = button(page, ru ? "Предпросмотр" : "Preview");
      await expect(tree(page)).toBeVisible();
      await expect(properties).toBeHidden();
      await expect(result(page)).toBeHidden();
      await expectNoHorizontalScroll(page);
      await shot(page, "mp-editor-" + language + "-structure");
      await showPreview.click();
      await label.click();
      const previewPanel = page.locator("#profile-preview");
      const position = await previewPanel.evaluate((el) => {
        el.scrollTop = 75;
        return el.scrollTop;
      });
      expect(position).toBeGreaterThan(0);
      await expectNoHorizontalScroll(page);
      await shot(page, "mp-editor-" + language + "-preview");
      await inspect.click();
      await expect(properties).toContainText(common);
      await expectNoHorizontalScroll(page);
      await shot(page, "mp-editor-" + language + "-properties");
      await structure.click();
      await expect(occurrence(tree(page), common)).toHaveAttribute("aria-pressed", "true");
      await showPreview.click();
      await expect(label).toHaveAttribute("aria-pressed", "true");
      expect(await previewPanel.evaluate((el) => el.scrollTop)).toBe(position);
      expect(effects).toEqual([]);
      expect(csp).toEqual([]);
    },
  );
}

test("the inherited parent changes in a second session while both resource ETags stay valid", async ({
  page,
}) => {
  await signInAdmin(page);
  const effects = sideEffects(page);
  const path = routes + "/" + seed.inherited.id;
  const list = await admin.call<MessageProfileList>("GET", profiles);
  const initial = list.default_message_profile_id;
  const parent = await admin.call<MessageProfile>("GET", profiles + "/" + initial);
  const before = await admin.call<Route>("GET", path);
  expect(before.message_profile).toBeDefined();
  expect(before.message_profile?.profile_id ?? null).toBeNull();
  await page.goto("/routes/" + seed.inherited.id + "/message-layout?profile=true");
  await expect(result(page)).toBeVisible();
  const item = tree(page).locator("[data-block][aria-keyshortcuts]").nth(1);
  await item.click();
  await button(page, "Move up").click();
  await expect(save(page)).toBeEnabled();
  const retained = await tree(page).locator("[data-block]").allTextContents();
  try {
    await setDefault(admin, seed.profile.id);
    await expect.poll(async () => (await admin.call<Route>("GET", path)).etag).toBe(before.etag);
    expect((await admin.call<MessageProfile>("GET", profiles + "/" + initial)).etag).toBe(
      parent.etag,
    );
    // The live hint may already have flagged the stale parent. Otherwise
    // the explicit action must discover it before sending a write.
    if (await save(page).isEnabled()) await save(page).press("Enter");
    await expect(page.getByText(/Your draft is still here/)).toBeVisible();
    expect(await tree(page).locator("[data-block]").allTextContents()).toEqual(retained);
    await expect(save(page)).toBeDisabled();
    expect(effects).toEqual([]);
  } finally {
    await setDefault(admin, initial);
  }
});

test("a delayed original preview cannot overwrite the next revision", async ({ page }) => {
  await signInAdmin(page);
  const effects = sideEffects(page);
  let release!: () => void;
  let captured!: () => void;
  let delivered!: () => void;
  const held = new Promise<void>((resolve) => {
    release = resolve;
  });
  const originalReady = new Promise<void>((resolve) => {
    captured = resolve;
  });
  const dispatched = new Promise<void>((resolve) => {
    delivered = resolve;
  });
  await page.route(
    "**" + preview,
    async (intercept) => {
      const response = await intercept.fetch();
      expect(response.status(), await response.text()).toBe(200);
      captured();
      await held;
      await intercept.fulfill({ response });
      delivered();
    },
    { times: 1 },
  );
  await open(page);
  try {
    await originalReady;
    await keyboardMove(page);
  } finally {
    release();
  }
  await dispatched;
  await order(result(page), moved);
  await expect(occurrence(result(page), common)).toHaveAttribute("aria-pressed", "true");
  expect(effects).toEqual([]);
});

test("a server without the preview operation retains the Route link and never starts a test", async ({
  page,
}) => {
  await signInAdmin(page);
  const effects = sideEffects(page);
  let previews = 0;
  await page.route("**" + preview, async (request) => {
    previews++;
    await request.fulfill({
      status: 501,
      contentType: "application/problem+json",
      json: { status: 501 },
    });
  });
  await page.goto("/routes/" + seed.route.id + "/message-layout?profile=true");
  await expect(page.getByText(/Message profiles are unavailable/)).toBeVisible();
  await expect(page.getByTestId("profile-test")).toHaveCount(0);
  await page.getByRole("link", { name: "Open message layout" }).click();
  await expect(page.getByTestId("message-layout-hint")).toBeVisible();
  await expect(
    page.getByRole("link", { name: "Open Message profile for this Route" }),
  ).toBeVisible();
  expect(previews).toBe(1);
  expect(effects).toEqual([]);
});

test("the unsaved four-channel test matches delivery after the same change is saved", async ({
  page,
}) => {
  test.setTimeout(150_000);
  await page.setViewportSize({ width: 1280, height: 840 });
  await signInAdmin(page);
  const effects = sideEffects(page);
  await page.goto("/message-profiles");
  await button(page, seed.profile.name).click();
  await page.getByRole("link", { name: "Open profile" }).click();
  await order(result(page), original);
  await keyboardMove(page);
  await button(page, "Move down").click();
  await order(result(page), original);
  await expect(save(page)).toBeDisabled();
  await button(page, "Move up").click();
  await order(result(page), moved);
  await selectRoute(page);
  await page.locator("#profile-group").selectOption(seed.groupId);
  await page.locator("#profile-language").selectOption("en");
  const outputs = new Map<string, string>();
  const changed = [...seed.profile.document.blocks];
  changed.splice(2, 2, ...changed.slice(2, 4).toReversed());
  const document = { ...seed.profile.document, blocks: changed };
  for (const { channel, tab } of channels) {
    const target = seed.route.destinations.find((d) => d.type === channel);
    if (!target) throw new Error("Missing " + tab + " Destination");
    await page.getByRole("tab", { name: tab, exact: true }).click();
    const next = page.waitForResponse((response) => {
      if (new URL(response.url()).pathname !== preview) return false;
      const draft: MessageProfileDraft = response.request().postDataJSON();
      return draft.destination_id === target.id;
    });
    await page.locator("#profile-target").selectOption(target.id);
    const response = await next;
    expect(response.status(), await response.text()).toBe(200);
    const draft: MessageProfileDraft = response.request().postDataJSON();
    expect(draft).toEqual({
      profile_id: seed.profile.id,
      profile_etag: seed.profile.etag,
      document,
      route_id: seed.route.id,
      route_etag: seed.route.etag,
      route_override: seed.route.message_profile?.route_override,
      route_channels: seed.route.message_profile?.route_channels,
      channel,
      language: "en",
      destination_id: target.id,
      alert_group_id: seed.groupId,
    });
    const data: MessageProfilePreview = await response.json();
    expect(data.budget.fits).toBe(true);
    await order(result(page), moved);
    await expect(occurrence(result(page), common)).toContainText("mpwest");
    await expect(occurrence(result(page), line)).toContainText("MPLine checkout-a");
    await expect(occurrence(result(page), line)).toContainText("MPLine checkout-b");
    const visible = body(data.output);
    expect(visible).toMatch(/MPGroup.*MPCommon.*MPLine.*MPRoute/s);
    expect(visible).toContain(channel + "Profile");
    expect(visible).toContain(channel + "Route");
    const posted = page.waitForResponse("**/destinations/" + target.id + "/tests");
    await page.getByTestId("profile-test").click();
    const testResponse = await posted;
    expect(testResponse.status(), await testResponse.text()).toBe(200);
    expect(testResponse.request().postDataJSON()).toEqual({ profile_draft: draft });
    await expect(page.getByText("Sent to " + target.name)).toBeVisible();
    const [tested] = await received(channel, true, 1);
    expect(tested).toBe(visible);
    outputs.set(channel, visible);
    const [prior] = await received(channel, false, 1);
    expect(prior).toMatch(/MPGroup.*MPLine.*MPCommon/s);
  }
  expect(effects.map((request) => request.method())).toEqual(["POST", "POST", "POST", "POST"]);
  await button(page, "Move down").click();
  await order(result(page), original);
  await expect(page.getByText(/^Sent to visual-profile-/)).toHaveCount(0);
  await button(page, "Move up").click();
  await order(result(page), moved);
  expect(await admin.call("GET", profilePath())).toEqual(seed.profile);
  const unchanged = await admin.call<Route>("GET", routePath());
  expect(unchanged.etag).toBe(seed.route.etag);
  expect(unchanged.message_profile).toEqual(seed.route.message_profile);

  page.once("dialog", (dialog) => dialog.accept());
  await page.reload();
  await order(result(page), original);
  await keyboardMove(page);
  await selectRoute(page);
  await order(result(page), moved);
  const put = page.waitForResponse(
    (response) =>
      new URL(response.url()).pathname === profilePath() && response.request().method() === "PUT",
  );
  await save(page).click();
  const updated = await put;
  expect(updated.status(), await updated.text()).toBe(200);
  expect(await updated.request().headerValue("if-match")).toBe(seed.profile.etag);
  expect(updated.request().postDataJSON()).toEqual({ document });
  await expect(page.getByText("Saved.", { exact: true })).toBeVisible();
  await page.reload();
  await order(result(page), moved);
  await expect(save(page)).toBeDisabled();
  const saved = await admin.call<MessageProfile>("GET", profilePath());
  expect(saved.document).toEqual(document);
  expect(saved.etag).not.toBe(seed.profile.etag);
  await fire(seed.integrationId, "after-save");
  for (const { channel } of channels) {
    const live = await received(channel, false, 2);
    expect(live).toContain(outputs.get(channel));
    expect(live.some((text) => /MPGroup.*MPLine.*MPCommon/s.test(text))).toBe(true);
  }
});

test("Route saves only the local order, keeping both sparse layers and C-38 available", async ({
  page,
}) => {
  await signInAdmin(page);
  const before = await admin.call<MessageProfile>("GET", profilePath());
  const route = await admin.call<Route>("GET", routePath());
  await page.goto("/routes/" + seed.route.id);
  await page.getByRole("link", { name: "Open Message profile for this Route" }).click();
  await expect(page.getByTestId("profile-scope")).toContainText("only");
  await order(result(page), moved);
  await occurrence(tree(page), common).click();
  await button(page, "Move down").click();
  await order(result(page), original);
  await button(page, "Inherit order").click();
  await order(result(page), moved);
  await button(page, "Move down").click();
  await order(result(page), original);
  const put = page.waitForResponse(
    (response) =>
      new URL(response.url()).pathname === routePath() && response.request().method() === "PUT",
  );
  await save(page).click();
  const updated = await put;
  expect(updated.status(), await updated.text()).toBe(200);
  expect(await updated.request().headerValue("if-match")).toBe(route.etag);
  const local = {
    ...route.message_profile?.route_override,
    order: seed.profile.document.blocks.slice(1, -2).map((b) => b.id),
  };
  const request: { message_profile: unknown } = updated.request().postDataJSON();
  expect(request.message_profile).toEqual({ route_override: local });
  await expect(page.getByText("Saved.", { exact: true })).toBeVisible();
  await page.reload();
  await order(result(page), original);
  const after = await admin.call<Route>("GET", routePath());
  expect(after.message_profile).toEqual({ ...route.message_profile, route_override: local });
  expect(await admin.call("GET", profilePath())).toEqual(before);
  await page.getByRole("link", { name: "Open message layout" }).click();
  await expect(
    page.getByRole("link", { name: "Open Message profile for this Route" }),
  ).toBeVisible();
});

test("a second session writes between preflight and If-Match, leaving the unsaved order intact", async ({
  page,
}) => {
  await signInAdmin(page);
  await open(page);
  await order(result(page), moved);
  await occurrence(tree(page), common).click();
  await button(page, "Move down").click();
  await order(result(page), original);
  const before = await admin.call<MessageProfile>("GET", profilePath());
  let attempts = 0;
  await page.route("**" + profilePath(), async (intercept) => {
    if (intercept.request().method() === "PUT") {
      attempts++;
      await admin.call(
        "PUT",
        profilePath(),
        { name: "Visual Operations renamed" },
        { "If-Match": before.etag },
      );
    }
    await intercept.continue();
  });
  try {
    const stale = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === profilePath() && response.request().method() === "PUT",
    );
    await save(page).click();
    expect((await stale).status()).toBe(412);
    await expect(page.getByText(/Your draft is still here/)).toBeVisible();
    await order(tree(page), original);
    await expect(save(page)).toBeDisabled();
    expect(attempts).toBe(1);
  } finally {
    const after = await admin.call<MessageProfile>("GET", profilePath());
    if (after.name !== before.name)
      await admin.call("PUT", profilePath(), { name: before.name }, { "If-Match": after.etag });
  }
});

async function renameRoute(name: string) {
  const { matchers, group_key, policy, etag } = await admin.call<Route>("GET", routePath());
  await admin.call("PUT", routePath(), { name, matchers, group_key, policy }, { "If-Match": etag });
}

async function renameProfile(name: string) {
  const { etag } = await admin.call<MessageProfile>("GET", profilePath());
  await admin.call("PUT", profilePath(), { name }, { "If-Match": etag });
}

for (const language of ["en", "ru"]) {
  test(
    "long profile and Route names fit both save targets at 360 in " + language,
    async ({ page }) => {
      const login = "mp-long-" + language;
      await ensureLocalUser(admin, login, "admin");
      await signIn(page, login, TEAM_SPEC_PASSWORD);
      if (language === "ru") {
        await page.goto("/profile");
        await page.getByLabel(/^(Language|Язык)$/).selectOption("ru");
        await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
      }
      const effects = sideEffects(page);
      const longProfile = "W".repeat(90);
      const longRoute = "M".repeat(90);
      await page.setViewportSize({ width: 360, height: 740 });
      await renameProfile(longProfile);
      try {
        await renameRoute(longRoute);
        try {
          await open(page);
          await selectRoute(page);
          const scope = page.getByTestId("profile-scope");
          await expect(scope).toContainText(longProfile);
          await expectNoHorizontalScroll(page);
          await shot(page, "mp-long-profile-" + language);
          await page
            .getByRole("link", {
              name:
                language === "ru"
                  ? "Открыть профиль сообщений для этого маршрута"
                  : "Open Message profile for this Route",
            })
            .click();
          await expect(scope).toContainText(longRoute);
          await expectNoHorizontalScroll(page);
          await shot(page, "mp-long-route-" + language);
          expect(effects).toEqual([]);
        } finally {
          await renameRoute(seed.route.name);
        }
      } finally {
        await renameProfile(seed.profile.name);
      }
    },
  );
}

for (const owner of ["profile", "route"]) {
  test(
    "two saves without reloading a direct " + owner + " link use successive ETags",
    async ({ page }) => {
      await signInAdmin(page);
      const route = owner === "route";
      const path = route ? routePath() : profilePath();
      const id = (route ? seed.route.id : seed.profile.id).toLowerCase();
      await page.goto(
        route ? "/routes/" + id + "/message-layout?profile=true" : "/message-profiles/" + id,
      );
      await expect(result(page)).toBeVisible();
      let { etag } = await admin.call<{ etag: string }>("GET", path);
      for (const direction of ["Move down", "Move up"]) {
        await occurrence(tree(page), group).click();
        await button(page, direction).click();
        await expect(save(page)).toBeEnabled();
        const put = page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname === path && response.request().method() === "PUT",
        );
        await save(page).click();
        const updated = await put;
        expect(updated.status(), await updated.text()).toBe(200);
        expect(await updated.request().headerValue("if-match")).toBe(etag);
        await expect(page.getByText("Saved.", { exact: true })).toBeVisible();
        await expect(result(page)).toBeVisible();
        const fresh = await admin.call<{ etag: string }>("GET", path);
        expect(fresh.etag).not.toBe(etag);
        etag = fresh.etag;
      }
      await expect(page.getByText(/Your draft is still here/)).toHaveCount(0);
    },
  );
}
