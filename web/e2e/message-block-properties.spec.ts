// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, type Page, type Request } from "@playwright/test";

import type {
  MessageProfile,
  MessageProfileDraft,
  MessageProfilePreview,
  Route,
} from "../src/api/gen/model";
import { test } from "./admin-language";
import {
  alertname,
  buttons,
  dropBlocks,
  profiles,
  readTarget,
  routes,
  seedBlocks,
} from "./message-block-fixtures";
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

test.describe.configure({ mode: "serial" });

let admin: Api;
let seed: Awaited<ReturnType<typeof seedBlocks>>;
const profilePath = () => profiles + "/" + seed.profile.id;
const routePath = () => routes + "/" + seed.route.id;
const open = (page: Page, local = false) =>
  page.goto(
    local
      ? "/routes/" + seed.route.id + "/message-layout?profile=true"
      : "/message-profiles/" + seed.profile.id,
  );
const preview = "/api/v1/message-profile-previews";
const output = (page: Page) => page.getByTestId("profile-preview");
const panel = (page: Page) => page.getByTestId("block-properties");
const tree = (page: Page) => page.locator("#profile-structure");
const save = (page: Page) => page.getByTestId("profile-save");
const field = (page: Page, label: string) => panel(page).getByLabel(label, { exact: true });
const add = (page: Page, kind: string) => tree(page).getByLabel("Add block").selectOption(kind);

function edits(page: Page) {
  const calls: Request[] = [];
  page.on("request", (request) => {
    const path = new URL(request.url()).pathname;
    if (
      request.method() === "PUT" &&
      (path === profilePath() || path === routePath() || path.startsWith("/api/v1/destinations/"))
    ) {
      calls.push(request);
    }
  });
  return calls;
}

test.beforeAll(async () => {
  test.setTimeout(120_000);
  admin = await adminApi();
  seed = await seedBlocks(admin);
});

test.afterAll(async () => {
  try {
    await dropBlocks(admin);
  } finally {
    await admin.dispose();
  }
});

async function sample(page: Page, local = false) {
  if (!local) await page.locator("#profile-route").selectOption(seed.route.id);
  await page.locator("#profile-group").selectOption(seed.group.id);
  await page.locator("#profile-target").selectOption(seed.target.id);
  await expect(output(page).getByRole("link", { name: new RegExp(alertname) })).toBeVisible();
}

async function labels(page: Page, source: string, key: string) {
  await add(page, "labels");
  await field(page, "Label source").selectOption(source);
  await field(page, "Label names").fill(key);
  await field(page, "Label layout").selectOption("lines");
  await field(page, "Bold label names").selectOption("yes");
  await field(page, "Apply Organization exclusions").selectOption("no");
}

async function checkOutput(page: Page) {
  const rendered = output(page);
  const link = rendered.getByRole("link");
  await expect(link).toHaveCount(1);
  await expect(link).toHaveText("#" + seed.group.number + " " + alertname);
  await expect(link).toHaveAttribute("href", new RegExp("/alert-groups/" + seed.group.id + "$"));
  const text = await rendered.innerText();
  for (const phrase of [
    "Group Labels",
    "Common Labels",
    "cluster: prod",
    "namespace: payments",
    "Messages cannot be routed",
    "Check the queue bindings.",
    alertname,
    "🔴",
    "pod: rabbitmq-server-0, instance: 192.0.2.10:15692",
    "pod: rabbitmq-server-1, instance: 192.0.2.11:15692",
    "queue: unrouted-0",
    "queue: unrouted-1",
  ])
    expect(text.split(phrase).length - 1, phrase + " in " + text).toBe(1);
  const alerts = rendered.getByRole("button", { name: "Alerts", exact: true });
  await expect(alerts.locator("s")).toHaveText([
    "• pod: rabbitmq-server-1, instance: 192.0.2.11:15692",
    "queue: unrouted-1",
  ]);
  await expect(alerts).toHaveText(
    "• pod: rabbitmq-server-0, instance: 192.0.2.10:15692\nqueue: unrouted-0\n" +
      "• pod: rabbitmq-server-1, instance: 192.0.2.11:15692\nqueue: unrouted-1",
  );
}

test("build Detailed for a mixed RabbitMQ Alert Group and save only the profile", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const csp = watchCsp(page);
  await signInAdmin(page);
  const writes = edits(page);
  await page.setViewportSize({ width: 1280, height: 880 });
  await open(page);
  await sample(page);
  await add(page, "summary");
  await field(page, "Bold text").selectOption("yes");
  await add(page, "description");
  await field(page, "When values differ").selectOption("per_alert");
  await add(page, "information");
  await labels(page, "group", "cluster");
  await labels(page, "common", "namespace");
  await add(page, "alerts");
  await field(page, "Labels per Alert").selectOption("names");
  await field(page, "Label names").fill("pod\ninstance");
  await field(page, "Annotation names").fill("queue");
  await field(page, "Apply Organization exclusions").selectOption("no");
  await field(page, "Alert format").selectOption("a");
  const format = field(page, "Alert format");
  await expect(format).toHaveAttribute("aria-invalid", "true");
  await expect(panel(page).getByRole("alert")).toContainText("Format A needs one label");
  await expect(output(page)).toHaveCount(0);
  await expect(save(page)).toBeDisabled();
  await expect(page.getByTestId("profile-test")).toHaveCount(0);
  const alerts = tree(page).getByRole("button", { name: "Alerts" });
  const id = await alerts.getAttribute("data-block");
  await alerts.press("Alt+ArrowUp");
  await page.getByRole("button", { name: "Check Alerts" }).click();
  await expect(format).toBeFocused();
  await expect(tree(page).locator("[data-block]").nth(5)).toHaveAttribute("data-block", String(id));
  await shot(page, "message-block-compact-error");
  await field(page, "Alert format").selectOption("d");
  await expect(field(page, "Label names")).toHaveValue("pod\ninstance");
  await alerts.press("Alt+ArrowDown");
  await add(page, "buttons");
  await expect(output(page).getByRole("button", { name: "Buttons", exact: true })).toContainText(
    "Resolve",
  );
  const next = page.waitForResponse((response) => {
    if (new URL(response.url()).pathname !== preview) return false;
    const draft: MessageProfileDraft = response.request().postDataJSON();
    return (
      draft.document?.blocks.some(
        (block) => block.kind === "buttons" && block.settings.enabled === false,
      ) === true
    );
  });
  await field(page, "Show block").selectOption("no");
  const response = await next;
  expect(response.status(), await response.text()).toBe(200);
  const draft: MessageProfileDraft = response.request().postDataJSON();
  const data: MessageProfilePreview = await response.json();
  expect(draft).toMatchObject({
    alert_group_id: seed.group.id,
    route_id: seed.route.id,
    destination_id: seed.target.id,
  });
  expect(data.sample).toBe("alert_group");
  expect(data.sections.find((section) => section.id === id)).toMatchObject({
    firing_count: 1,
    resolved_count: 1,
    rows: [{ resolved: false }, { resolved: true }],
  });
  expect(data.sections.at(-1)?.status).toBe("hidden");
  await expect(output(page).getByRole("button", { name: "Buttons", exact: true })).toContainText(
    "Hidden",
  );
  await checkOutput(page);
  await expectNoHorizontalScroll(page);
  await shot(page, "message-block-rabbitmq");
  const rows = output(page).getByRole("button", { name: "Alerts", exact: true });
  await rows.evaluate((element) => {
    const area = element.closest("#profile-preview");
    if (!area) throw new Error("Missing preview panel");
    const bounds = area.getBoundingClientRect();
    const rect = element.getBoundingClientRect();
    area.scrollTop += rect.top - bounds.top - (bounds.height - rect.height) / 2;
  });
  await shot(page, "message-block-rabbitmq-alerts");
  expect(writes).toEqual([]);
  const written = page.waitForResponse(
    (event) =>
      new URL(event.url()).pathname === profilePath() && event.request().method() === "PUT",
  );
  await save(page).click();
  const saved = await written;
  expect(saved.status(), await saved.text()).toBe(200);
  expect(saved.request().postDataJSON()).toEqual({ document: draft.document });
  expect(saved.request().headers()["if-match"]).toBe(seed.profile.etag);
  await expect(page.getByText("Saved.", { exact: true })).toBeVisible();
  const profile = await admin.call<MessageProfile>("GET", profilePath());
  expect(profile.document.blocks).toEqual(draft.document?.blocks);
  expect(profile.document.blocks.map((block) => block.kind)).toEqual([
    "heading",
    "summary",
    "description",
    "information",
    "labels",
    "labels",
    "alerts",
    "buttons",
  ]);
  expect(profile.document.blocks.at(-1)?.settings).toEqual({ enabled: false });
  expect(profile.document.blocks.find((block) => block.id === id)?.settings).toMatchObject({
    format: "d",
    labels: ["pod", "instance"],
    annotations: ["queue"],
  });
  const destination = await readTarget(admin, seed.target.id);
  expect(destination.buttons).toEqual(buttons);
  expect(destination.etag).toBe(seed.target.etag);
  expect(writes).toHaveLength(1);
  await page.reload();
  await sample(page);
  await checkOutput(page);
  expect(csp).toEqual([]);
});

for (const language of ["en", "ru"] as const) {
  test(
    "common and Route settings at 1280 and 360 in " + language,
    async ({ page, signInAdmin: signInWithLanguage }) => {
      const ru = language === "ru";
      await signInWithLanguage(admin, language);
      if (ru) {
        await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
      }
      const writes = edits(page);
      for (const local of [false, true]) {
        const name = "message-block-" + (local ? "route-" : "common-") + language;
        await page.setViewportSize({ width: 1280, height: 800 });
        await open(page, local);
        await sample(page, local);
        await tree(page)
          .getByRole("button", { name: ru ? "Алерты" : "Alerts", exact: true })
          .click();
        const format = field(page, ru ? "Формат алертов" : "Alert format");
        await expect(format).toHaveValue("d");
        await expectNoHorizontalScroll(page);
        await shot(page, name + "-wide");
        await page.setViewportSize({ width: 360, height: 720 });
        await page.locator('[aria-controls="profile-properties"]').click();
        await expect(format).toBeVisible();
        await format.focus();
        await format.press("ArrowUp");
        await expect(format).toHaveValue("c");
        await expect(save(page)).toBeEnabled();
        await expectNoHorizontalScroll(page);
        await shot(page, name + "-360");
        await format.press("ArrowDown");
        await expect(format).toHaveValue("d");
        if (local) await panel(page).locator('[data-setting="format"] button').click();
        await expect(save(page)).toBeDisabled();
        await page.locator('[aria-controls="profile-preview"]').click();
        await expect(output(page).getByRole("link")).toContainText(alertname);
        await expectNoHorizontalScroll(page);
        await shot(page, name + "-sample");
      }
      expect(writes).toEqual([]);
    },
  );
}

test("a Route pins inherited values, resets one field and saves only its sparse layer", async ({
  page,
}) => {
  await signInAdmin(page);
  const before = await admin.call<MessageProfile>("GET", profilePath());
  const route = await admin.call<Route>("GET", routePath());
  const alerts = before.document.blocks.find((block) => block.kind === "alerts");
  if (!alerts) throw new Error("Missing Alerts");
  await open(page, true);
  await sample(page, true);
  await tree(page).getByRole("button", { name: "Alerts" }).click();
  await panel(page).getByRole("button", { name: "Pin Alert format" }).click();
  await field(page, "Include resolved Alerts").selectOption("no");
  await field(page, "Alert limit").fill("12");
  await panel(page).getByRole("button", { name: "Reset Alert limit" }).click();
  await panel(page).getByRole("button", { name: "Pin Always include these keys" }).click();
  const local = {
    changes: [{ id: alerts.id, settings: { format: "d", show_resolved: false, allow: [] } }],
  };
  const written = page.waitForResponse(
    (response) =>
      new URL(response.url()).pathname === routePath() && response.request().method() === "PUT",
  );
  await save(page).click();
  const response = await written;
  expect(response.status(), await response.text()).toBe(200);
  expect(response.request().postDataJSON()).toEqual({
    name: route.name,
    policy: route.policy,
    matchers: route.matchers,
    group_key: route.group_key,
    message_profile: { route_override: local },
  });
  expect(response.request().headers()["if-match"]).toBe(route.etag);
  await expect(page.getByText("Saved.", { exact: true })).toBeVisible();
  const updated = await admin.call<Route>("GET", routePath());
  expect(updated.message_profile?.route_override?.changes).toEqual(local.changes);
  expect((await admin.call<MessageProfile>("GET", profilePath())).etag).toBe(before.etag);
  expect((await readTarget(admin, seed.target.id)).buttons).toEqual(buttons);
});

test("a Viewer can inspect common and Route sources without requests to edit, preview or test", async ({
  page,
}) => {
  const login = "message-blocks-viewer";
  await ensureLocalUser(admin, login, "viewer");
  await signIn(page, login, TEAM_SPEC_PASSWORD);
  const writes = edits(page);
  const extra: string[] = [];
  page.on("request", (request) => {
    const path = new URL(request.url()).pathname;
    if (path === preview || path.endsWith("/tests") || path.endsWith("/link-rules"))
      extra.push(path);
  });
  for (const local of [false, true]) {
    await open(page, local);
    await tree(page).getByRole("button", { name: "Alerts" }).click();
    await expect(panel(page)).toContainText("Include resolved Alerts");
    await expect(panel(page).locator('[data-setting="format"]')).toContainText(
      local ? "Route" : "Message profile",
    );
    await expect(panel(page).getByRole("combobox")).toHaveCount(0);
    await expect(tree(page).getByLabel("Add block")).toHaveCount(0);
    await expect(save(page)).toHaveCount(0);
  }
  expect(writes).toEqual([]);
  expect(extra).toEqual([]);
});

for (const explicit of [true, false]) {
  test(
    "a Line template in " +
      (explicit ? "explicit" : "implicit") +
      " B can contain a multiline comment but must render one line",
    async ({ page }) => {
      const template = "{{/* first\nsecond */}}ok";
      const settings = explicit ? { format: "b", template } : { template };
      const before = await admin.call<MessageProfile>("GET", profilePath());
      const blocks = [...before.document.blocks];
      const heading = blocks[0];
      if (!heading) throw new Error("Missing Heading");
      blocks[0] = { ...heading, settings: { ...heading.settings, show_number: true } };
      let index = blocks.findIndex((block) => block.kind === "alerts");
      if (index < 0) {
        index = blocks.length;
        blocks.push({ id: "MB000000000002", kind: "alerts", settings: {} });
      }
      const row = blocks[index];
      if (!row) throw new Error("Missing Alerts");
      blocks[index] = { ...row, settings };
      await admin.call(
        "PUT",
        profilePath(),
        { document: { ...before.document, blocks } },
        { "If-Match": before.etag },
      );
      await signInAdmin(page);
      await open(page);
      const alerts = tree(page).getByRole("button", { name: "Alerts", exact: true });
      await expect(output(page).getByRole("button", { name: "Alerts", exact: true })).toHaveText(
        "ok\nok",
      );
      await field(page, "Show Alert Group number").selectOption("no");
      await save(page).click();
      await expect(page.getByText("Saved.", { exact: true })).toBeVisible();
      const saved = await admin.call<MessageProfile>("GET", profilePath());
      expect(saved.document.blocks[index]?.settings).toEqual(settings);
      expect(saved.document.blocks[0]?.settings.show_number).toBe(false);
      await alerts.click();
      const line = field(page, "Alert line template");
      await expect(line).toHaveValue(template);
      // The source is one line. Only the sandbox knows its rendered value.
      const multiline = '{{"first\\nsecond"}}';
      await line.fill(multiline);
      const next = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === profilePath() &&
          response.request().method() === "PUT",
      );
      await save(page).click();
      const response = await next;
      expect(response.status(), await response.text()).toBe(422);
      expect(await response.json()).toMatchObject({
        errors: [
          { pointer: "/document/blocks/" + index + "/settings/template", code: "invalid_format" },
        ],
      });
      await expect(line).toHaveAttribute("aria-invalid", "true");
      await expect(line).toHaveValue(multiline);
      await expect(save(page)).toBeDisabled();
      const retained = await admin.call<MessageProfile>("GET", profilePath());
      expect(retained.etag).toBe(saved.etag);
      expect(retained.document.blocks[index]?.settings).toEqual(settings);
    },
  );
}

test("a Route can correct per-Alert Description without replacing its template", async ({
  page,
}) => {
  const before = await admin.call<MessageProfile>("GET", profilePath());
  const description = before.document.blocks.find((block) => block.kind === "description");
  const alerts = before.document.blocks.find((block) => block.kind === "alerts");
  if (!description || !alerts) throw new Error("Missing Description or Alerts");
  const template = "Queue details";
  const settings = { enabled: false, differences: "per_alert", template };
  const blocks = before.document.blocks.map((block) => {
    if (block.id === description.id) return { ...block, settings };
    if (block.id === alerts.id) return { ...block, settings: { format: "a" } };
    return block;
  });
  await admin.call(
    "PUT",
    profilePath(),
    { document: { ...before.document, blocks } },
    { "If-Match": before.etag },
  );
  const profile = await admin.call<MessageProfile>("GET", profilePath());
  const route = await admin.call<Route>("GET", routePath());
  const changes = route.message_profile?.route_override?.changes ?? [];
  const pin = changes.find((change) => change.id === alerts.id);
  await signInAdmin(page);
  await open(page, true);
  const writes = edits(page);
  await tree(page).getByRole("button", { name: "Alerts" }).click();
  if (pin?.settings?.format) {
    await panel(page).getByRole("button", { name: "Reset Alert format" }).click();
    delete pin.settings.format;
  }
  await expect(field(page, "Alert format")).toHaveValue("a");
  await tree(page).getByRole("button", { name: "Description" }).click();
  await field(page, "Show block").selectOption("yes");
  await expect(save(page)).toBeDisabled();
  await page.getByRole("button", { name: "Check Description" }).click();
  const differences = field(page, "When values differ");
  await expect(differences).toBeFocused();
  await expect(differences).toHaveAttribute("aria-invalid", "true");
  await expect(differences).toHaveAccessibleDescription(/Format A needs one label/);
  await expect(field(page, "Template")).toHaveValue(template);
  expect(writes).toEqual([]);
  await differences.selectOption("first");
  await expect(differences).toHaveAttribute("aria-invalid", "false");
  const rendered = output(page).getByRole("button", { name: "Description", exact: true });
  await expect(rendered).toHaveText(template);
  await save(page).click();
  await expect(page.getByText("Saved.", { exact: true })).toBeVisible();
  expect(writes).toHaveLength(1);
  const expected = [
    ...changes,
    { id: description.id, settings: { enabled: true, differences: "first" } },
  ];
  expect(writes[0]?.postDataJSON()).toMatchObject({
    message_profile: { route_override: { changes: expected } },
  });
  const saved = await admin.call<Route>("GET", routePath());
  expect(saved.message_profile?.route_override?.changes).toEqual(expected);
  expect((await admin.call<MessageProfile>("GET", profilePath())).etag).toBe(profile.etag);
  await page.reload();
  await tree(page).getByRole("button", { name: "Description" }).click();
  await expect(differences).toHaveValue("first");
  await expect(field(page, "Template")).toHaveValue(template);
});
