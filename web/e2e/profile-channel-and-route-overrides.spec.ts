// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, type Page } from "@playwright/test";

import type { MessageProfile, MessageProfileDraft, Route, RouteInput } from "../src/api/gen/model";
import { test } from "./admin-language";
import { profiles, routes } from "./message-block-fixtures";
import { dropOverrides, overridesName, seedLayers } from "./profile-override-fixtures";
import {
  type Api,
  adminApi,
  expectNoHorizontalScroll,
  shot,
  signInAdmin,
  watchCsp,
} from "./support";

test.describe.configure({ mode: "serial" });

let admin: Api;
let seed: Awaited<ReturnType<typeof seedLayers>>;
const routePath = () => routes + "/" + seed.route.id;
const profilePath = () => profiles + "/" + seed.profile.id;
const readRoute = () => admin.call<Route>("GET", routePath());
const readProfile = () => admin.call<MessageProfile>("GET", profilePath());
const open = (page: Page, route = true) =>
  page.goto(
    route
      ? "/routes/" + seed.route.id + "/message-layout?profile=true"
      : "/message-profiles/" + seed.profile.id,
  );
const channel = (page: Page) => page.locator("#editing-channel");
const layer = (page: Page) => page.locator("#editing-layer");
const message = (page: Page) => page.locator("#editing-message");
const tree = (page: Page) => page.locator("#profile-structure");
const field = (page: Page, name: string) =>
  page.getByTestId("block-properties").getByLabel(name, { exact: true });
const save = (page: Page) => page.getByTestId("profile-save");
const button = (page: Page, name: string) => page.getByRole("button", { name, exact: true });
const pick = (page: Page, id: string) =>
  tree(page)
    .locator('[data-block="' + id + '"]')
    .click();
const preview = "/api/v1/message-profile-previews";

async function submit(page: Page, path: string, status = 200) {
  const answer = page.waitForResponse(
    (response) =>
      new URL(response.url()).pathname === path && response.request().method() === "PUT",
  );
  await save(page).click();
  const response = await answer;
  expect(response.status(), await response.text()).toBe(status);
  if (status === 200) await expect(page.getByText("Saved.", { exact: true })).toBeVisible();
  return response.request();
}

test.beforeAll(async () => {
  admin = await adminApi();
  seed = await seedLayers(admin);
});

test.afterAll(async () => {
  try {
    await dropOverrides(admin, overridesName);
  } finally {
    await admin.dispose();
  }
});

for (const ru of [false, true]) {
  const locale = ru ? "ru" : "en";
  test(
    "profile and Route layers at 1280 and 360 in " + locale,
    async ({ page, signInAdmin: signInWithLanguage }) => {
      const csp = watchCsp(page);
      await signInWithLanguage(admin, locale);
      if (ru) {
        await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
      }
      for (const local of [false, true]) {
        const name = "layer-" + locale + (local ? "-route" : "-profile");
        await page.setViewportSize({ width: 1280, height: 800 });
        await open(page, local);
        await channel(page).selectOption("telegram");
        await layer(page).selectOption("channel");
        await pick(page, seed.alerts.id);
        await expect(
          page.getByTestId("block-properties").locator('[data-setting="limit"] input'),
        ).toHaveValue("5");
        await expect(page.getByTestId("profile-preview")).toBeVisible();
        await expectNoHorizontalScroll(page);
        await shot(page, name + "-wide");
        await page.setViewportSize({ width: 360, height: 740 });
        await message(page).selectOption("thread");
        const settings = page.getByTestId("thread-settings");
        await expect(settings).toBeVisible();
        await expectNoHorizontalScroll(page);
        await shot(page, name + "-thread");
        await button(page, ru ? "Предпросмотр" : "Preview").click();
        await expect(page.getByTestId("thread-output")).toBeVisible();
        await expectNoHorizontalScroll(page);
        await shot(page, name + "-preview");
        if (local) {
          await button(page, ru ? "Перенести шаблон" : "Transfer template").click();
          await expect(page.getByTestId("transfer-after")).toContainText("MovedRoot");
          await expectNoHorizontalScroll(page);
          await shot(page, name + "-transfer");
          await page.keyboard.press("Escape");
        }
      }
      expect(csp).toEqual([]);
      expect((await readRoute()).etag).toBe(seed.route.etag);
      expect((await readProfile()).etag).toBe(seed.profile.etag);
    },
  );
}

test("a Telegram limit of 7 inherits 20 then 5 without losing local order", async ({ page }) => {
  await signInAdmin(page);
  await open(page);
  await channel(page).selectOption("telegram");
  await pick(page, seed.alerts.id);
  const limit = field(page, "Alert limit");
  const source = page.getByTestId("block-properties").locator('[data-setting="limit"]');
  await expect(limit).toHaveValue("5");
  await expect(source).toContainText("Profile channel");
  await limit.fill("20");
  await layer(page).selectOption("channel");
  await expect(limit).toHaveValue("20");
  await limit.fill("7");
  await expect(source).toContainText("Route channel");
  const local = seed.route.message_profile?.route_override;
  const changes = [{ id: seed.alerts.id, settings: { limit: 7 } }];
  const first: RouteInput = (await submit(page, routePath())).postDataJSON();
  expect(first.message_profile).toEqual({
    route_override: {
      ...local,
      changes: [...(local?.changes ?? []), { id: seed.alerts.id, settings: { limit: 20 } }],
    },
    route_channels: { telegram: { changes } },
  });
  await page.reload();
  await channel(page).selectOption("telegram");
  await layer(page).selectOption("channel");
  await pick(page, seed.alerts.id);
  await expect(limit).toHaveValue("7");
  await button(page, "Reset Alert limit").click();
  await expect(limit).toHaveValue("20");
  await expect(source.getByText("Route", { exact: true })).toBeVisible();
  const second: RouteInput = (await submit(page, routePath())).postDataJSON();
  expect(second.message_profile).toEqual({ route_channels: {} });
  await layer(page).selectOption("common");
  await button(page, "Reset Alert limit").click();
  await expect(limit).toHaveValue("5");
  await expect(source).toContainText("Profile channel");
  await submit(page, routePath());
  await channel(page).selectOption("mattermost");
  await expect(limit).toHaveValue("10");
  const saved = await readRoute();
  expect(saved.message_profile).toEqual(seed.route.message_profile);
  expect((await readProfile()).etag).toBe(seed.profile.etag);
});

test("an inserted parent block follows the retained predecessor across reversed neighbours", async ({
  page,
}) => {
  await signInAdmin(page);
  const before = await readRoute();
  await open(page, false);
  await tree(page).getByLabel("Add block").selectOption("annotations");
  const selected = tree(page).locator('[data-block][aria-pressed="true"]');
  const id = await selected.getAttribute("data-block");
  expect(id).toMatch(/^MB/);
  await selected.focus();
  await selected.press("Alt+ArrowUp");
  await button(page, "Move up").click();
  await submit(page, profilePath());
  await open(page);
  for (const name of ["mattermost", "telegram"]) {
    await channel(page).selectOption(name);
    await expect
      .poll(() =>
        tree(page)
          .locator("[data-block][aria-keyshortcuts]")
          .evaluateAll((blocks) => blocks.map((item) => item.getAttribute("data-block"))),
      )
      .toEqual([seed.alerts.id, seed.labels.id, id, seed.text.id, seed.links.id]);
    await pick(page, seed.labels.id);
    await expect(field(page, "Block caption")).toHaveValue("Local labels");
  }
  expect((await readRoute()).etag).toBe(before.etag);
});

test("Thread settings are sparse, its samples are exclusive and no Destination test is offered", async ({
  page,
}) => {
  await signInAdmin(page);
  const requests: MessageProfileDraft[] = [];
  page.on("request", (request) => {
    if (new URL(request.url()).pathname === preview) requests.push(request.postDataJSON());
  });
  await open(page);
  await channel(page).selectOption("telegram");
  await layer(page).selectOption("channel");
  await message(page).selectOption("thread");
  const panel = page.getByTestId("thread-settings");
  await panel.getByLabel("Alert limit", { exact: true }).fill("2");
  await panel.getByLabel("Show links in the Thread", { exact: true }).selectOption("no");
  await panel.getByLabel("Link placement", { exact: true }).selectOption("label");
  await expect(page.getByTestId("thread-output")).toBeVisible();
  await expect
    .poll(() => requests.at(-1))
    .toMatchObject({
      event: "alerts_added",
      channel: "telegram",
      profile_id: seed.profile.id,
      route_id: seed.route.id,
      route_channels: {
        telegram: { thread: { limit: 2, links_enabled: false, placement: "label" } },
      },
    });
  await page.locator("#thread-event").selectOption("ack_timeout");
  await expect.poll(() => requests.at(-1)?.event).toBe("ack_timeout");
  await expect(page.getByTestId("thread-output")).toBeVisible();
  await page.locator("#thread-event").selectOption("republication");
  await expect.poll(() => requests.at(-1)?.republication).toBe(true);
  expect(requests.at(-1)?.event).toBeUndefined();
  await expect(page.getByTestId("profile-test")).toHaveCount(0);
  const sent: RouteInput = (await submit(page, routePath())).postDataJSON();
  expect(sent.message_profile).toEqual({
    route_channels: {
      telegram: { thread: { limit: 2, links_enabled: false, placement: "label" } },
    },
  });
  await page.reload();
  await channel(page).selectOption("telegram");
  await layer(page).selectOption("channel");
  await message(page).selectOption("thread");
  await expect(panel.getByLabel("Alert limit", { exact: true })).toHaveValue("2");
  await button(page, "Inherit all Thread settings").click();
  await expect(panel.getByLabel("Alert limit", { exact: true })).toHaveValue("5");
  await submit(page, routePath());
});

test("a dependent deletion stops for impact and a concurrent channel save keeps the entered value", async ({
  page,
}) => {
  await signInAdmin(page);
  const profile = await readProfile();
  await open(page, false);
  await pick(page, seed.labels.id);
  await button(page, "Remove block").click();
  const dialog = page.getByRole("dialog", { name: "Delete saved block" });
  await expect(dialog).toContainText(seed.labels.id);
  await expect(dialog.getByTestId("impact-route")).toContainText("Remove only the settings");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(save(page)).toBeDisabled();
  expect((await readProfile()).etag).toBe(profile.etag);
  await page.reload();
  await open(page);
  await channel(page).selectOption("telegram");
  await layer(page).selectOption("channel");
  await pick(page, seed.alerts.id);
  await field(page, "Alert limit").fill("8");
  const route = await readRoute();
  await page.route("**" + routePath(), async (request) => {
    if (request.request().method() === "PUT") {
      const { name, matchers, group_key, policy } = route;
      await admin.call(
        "PUT",
        routePath(),
        { name, matchers, group_key, policy, description: "Second session" },
        { "If-Match": route.etag },
      );
    }
    await request.continue();
  });
  await submit(page, routePath(), 412);
  await expect(field(page, "Alert limit")).toHaveValue("8");
  await expect(save(page)).toBeDisabled();
  await expect(page.getByText(/Your draft is still here/)).toBeVisible();
});

test("a local Line transfer keeps route order and a document-only notice cannot silently clear it", async ({
  page,
}) => {
  await signInAdmin(page);
  const initial = await readRoute();
  const profile = await readProfile();
  await open(page);
  await button(page, "Transfer template").click();
  await page.locator("#transfer-slot").selectOption("line");
  await page.locator("#transfer-target").selectOption("local");
  await expect(page.getByTestId("transfer-after")).toContainText("MovedLine");
  await button(page, "Save settings on this Route").click();
  await expect(page.getByRole("dialog")).toContainText("original template is still active");
  const local = await readRoute();
  expect(local.policy.templates).toEqual(initial.policy.templates);
  expect(local.message_profile?.route_override?.order).toEqual(
    initial.message_profile?.route_override?.order,
  );
  expect(local.message_profile?.route_override?.changes).toContainEqual({
    id: seed.alerts.id,
    settings: { enabled: true, format: "d", template: initial.policy.templates.line },
  });
  await button(page, "Disable the Route template for Alert line").click();
  await expect(page.getByRole("dialog").getByRole("status")).toContainText("is off");
  const lineOff = await readRoute();
  expect(lineOff.policy.templates).toEqual({ ...initial.policy.templates, line: null });
  expect(lineOff.message_profile).toEqual(local.message_profile);
  await page.reload();
  await button(page, "Transfer template").click();
  await page.locator("#transfer-slot").selectOption("ack_timeout_notice");
  await expect(page.locator('#transfer-target option[value="local"]')).toHaveCount(0);
  const name = overridesName + " · notice";
  await page.locator("#transfer-name").fill(name);
  const created = page.waitForResponse(
    (res) => res.url().endsWith(profiles) && res.request().method() === "POST",
  );
  await button(page, "Save independent profile").click();
  const copy: MessageProfile = await (await created).json();
  expect(copy.name).toBe(name);
  await button(page, "Assign " + name + " to this Route").click();
  await expect(page.getByRole("dialog").getByRole("alert")).toContainText(
    "needs impact confirmation",
  );
  expect(await readRoute()).toEqual(lineOff);
  expect((await readProfile()).etag).toBe(profile.etag);
  await button(page, "Review changes").click();
  const impact = page.getByRole("dialog", { name: "Assign Message profile" });
  const affected = impact.getByTestId("impact-route");
  await expect(affected).toContainText("Block order");
  await expect(affected).toContainText("clear all local presentation settings");
  await expect(affected.getByText(/Removed block settings and positions/)).toContainText(
    seed.alerts.id,
  );
  await affected.getByText("Compare settings by block ID").click();
  const states = affected.locator("pre");
  await expect(states).toHaveCount(2);
  await expect(states.first()).toContainText("MovedLine");
  await expect(states.last()).not.toContainText("MovedLine");
  await impact.getByRole("button", { name: "Cancel" }).click();
  expect(await readRoute()).toEqual(lineOff);
  await button(page, "Review changes").click();
  await impact.getByRole("button", { name: "Confirm changes" }).click();
  await expect(impact).toHaveCount(0);
  await expect(page.getByTestId("transfer-after")).toContainText("MovedTimeout");
  const assigned = await readRoute();
  expect(assigned.message_profile).toEqual({ profile_id: copy.id });
  expect(assigned.policy.templates).toEqual(lineOff.policy.templates);
  await button(page, "Disable the Route template for Ack timeout notice").click();
  await expect(page.getByRole("dialog").getByRole("status")).toContainText("is off");
  const noticeOff = await readRoute();
  expect(noticeOff.message_profile).toEqual(assigned.message_profile);
  expect(noticeOff.policy.templates).toEqual({
    ...lineOff.policy.templates,
    ack_timeout_notice: null,
  });
  expect((await readProfile()).etag).toBe(profile.etag);
});
