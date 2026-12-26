// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, type Page } from "@playwright/test";

import type { AlertGroup, MessageProfileDraft } from "../src/api/gen/model";
import { test } from "./admin-language";
import {
  type Api,
  TEAM_SPEC_PASSWORD,
  adminApi,
  alertGroupOf,
  chooseLanguage,
  ensureLocalUser,
  expectNoHorizontalScroll,
  fam,
  notify,
  shot,
  signIn,
  watchCsp,
} from "./support";
import {
  common,
  dropVisual,
  line,
  preview,
  seedVisualConfiguration,
} from "./visual-message-profile-fixtures";

test.describe.configure({ mode: "serial" });

let admin: Api;
let seed: Awaited<ReturnType<typeof seedVisualConfiguration>>;
let real: AlertGroup;

test.beforeAll(async () => {
  test.setTimeout(120_000);
  admin = await adminApi();
  seed = await seedVisualConfiguration(admin);
  // This Alert Group uses the Organization default, not the edited profile.
  const alertname = "PreviewQueueDepth";
  const key = "interactive-preview";
  await fam("PUT", "/groups/" + key, {
    receiver: seed.receiver,
    route: "{}",
    labels: { alertname },
  });
  await fam("PUT", "/groups/" + key + "/alerts/queue", {
    labels: { alertname, category: seed.inherited.name, pod: "queue-worker", cluster: "east" },
    annotations: { summary: "Growing queue" },
  });
  await notify(seed.integrationId, key, { reason: "first notification" });
  const id = await alertGroupOf(seed.integrationId, alertname);
  real = await admin.call<AlertGroup>("GET", "/api/v1/alert-groups/" + id);
  expect(real.route.id).toBe(seed.inherited.id);
});

test.afterAll(async () => {
  try {
    await dropVisual(admin);
  } finally {
    await admin.dispose();
  }
});

function observe(page: Page) {
  const drafts: MessageProfileDraft[] = [];
  const writes: string[] = [];
  page.on("request", (request) => {
    const path = new URL(request.url()).pathname;
    if (path === preview && request.method() === "POST") {
      const draft: MessageProfileDraft = request.postDataJSON();
      drafts.push(draft);
    } else if (
      request.method() !== "GET" &&
      (path.endsWith("/tests") ||
        /^\/api\/v1\/(?:message-profiles|routes|destinations)\//.test(path))
    ) {
      writes.push(path);
    }
  });
  return { latest: () => drafts.at(-1), writes };
}

for (const language of ["en", "ru"] as const) {
  const ru = language === "ru";
  const previewTab = (page: Page) =>
    page.getByRole("button", { name: ru ? "Предпросмотр" : "Preview", exact: true });

  test(
    "a draft on Route B previews values from A at 1280 and 360 in " + language,
    async ({ page, signInAdmin }) => {
      const violations = watchCsp(page);
      await signInAdmin(admin, language);
      const { latest, writes } = observe(page);
      await page.goto("/message-profiles/" + seed.profile.id);
      const root = page.getByTestId("profile-preview");
      const context = page.getByTestId("preview-context");
      const source = page.locator("#preview-source");
      const state = page.getByTestId("simulation-state");
      await expect(context).toHaveText(ru ? "Только профиль" : "Profile only");
      await expect(root).toContainText("MPBase");
      const labels = page.locator(`#profile-structure [data-block="${common}"]`);
      await labels.focus();
      await labels.press("Alt+ArrowUp");
      await expect(labels).toBeFocused();
      await expect(page.getByTestId("profile-save")).toBeEnabled();
      await source.selectOption("mixed_statuses");
      await expect(state).toContainText(ru ? "Закрытых · 1" : "Resolved · 1");
      expect(latest()).not.toHaveProperty("route_id");
      await expectNoHorizontalScroll(page);
      await shot(page, "interactive-profile-" + language);

      await page.locator("#profile-route").selectOption(seed.route.id);
      await expect(context).toContainText(seed.route.name);
      await expect(root).toContainText("MPRoute");
      await expect(page.getByTestId("block-properties")).toContainText(ru ? "Маршрут" : "Route");
      const target = seed.route.destinations.find((item) => item.type === "mattermost");
      if (!target) throw new Error("Missing Mattermost Destination");
      await page.locator("#profile-target").selectOption(target.id);
      await source.selectOption("alert_group");
      await page.locator("#preview-number").fill(String(real.number));
      await page.locator("#preview-group").selectOption(real.id);
      await expect(root).toContainText("MPLine queue-worker");
      await expect(root).toContainText("MPRoute");
      await expect(page.getByTestId("preview-controls")).toContainText(real.route.name);
      expect(latest()).toMatchObject({
        route_id: seed.route.id,
        profile_id: seed.profile.id,
        destination_id: target.id,
        source: { alert_group_id: real.id },
      });
      expect(latest()).not.toHaveProperty("alert_group_id");
      const ids = latest()?.document?.blocks.map((b) => b.id) ?? [];
      expect(ids.indexOf(common)).toBeGreaterThan(0);
      expect(ids.indexOf(common)).toBeLessThan(ids.indexOf(line));
      await expect(page.getByTestId("profile-test")).toHaveCount(0);
      await expectNoHorizontalScroll(page);

      await page.setViewportSize({ width: 360, height: 740 });
      await previewTab(page).click();
      await page.locator("#profile-language").selectOption(language);
      await source.selectOption("mixed_statuses");
      await source.selectOption("single_alert");
      await source.selectOption("mixed_statuses");
      const status = page.locator("#preview-status");
      await status.selectOption("snoozed");
      await status.selectOption("acknowledged");
      await expect(state).toContainText(ru ? "Подтверждена" : "Acknowledged");
      await expect(state).toContainText(ru ? "Закрытых · 1" : "Resolved · 1");
      const toggle = page.getByTestId("toggle-preview-root");
      await toggle.press("Enter");
      await expect(toggle).toBeFocused();
      await expect(toggle).toHaveAttribute("aria-expanded", "false");
      await page.locator("#preview-event").selectOption("reminder");
      const reply = page.getByTestId("profile-reply");
      const output = reply.getByTestId("thread-output");
      await expect(output).toContainText(
        ru
          ? "Напоминание: Alex, вы ещё работаете над этим?"
          : "Reminder: Alex, are you still on it?",
      );
      await expect(root).toBeHidden();
      expect(latest()).toMatchObject({
        source: { example: "mixed_statuses" },
        simulation: { status: "acknowledged", event: "reminder" },
      });
      await output.evaluate((node) => node.scrollIntoView({ block: "center" }));
      await expect(output).toBeInViewport({ ratio: 1 });
      await expectNoHorizontalScroll(page);
      await shot(page, "interactive-reply-" + language);

      await source.selectOption("alertmanager");
      const input = page.locator("#preview-json");
      await input.fill('{"alerts":');
      await expect(input).toHaveAttribute("aria-invalid", "true");
      const issue = page.getByTestId("preview-controls").getByRole("alert");
      await expect(issue).toContainText(ru ? "Некорректный JSON" : "Invalid JSON");
      await expect(reply).toHaveCount(0);
      const alert = {
        status: "firing",
        labels: { alertname: "PrivateSample", pod: "unit-42" },
        startsAt: "2026-10-12T03:00:00Z",
      };
      const body = {
        groupKey: "preview",
        status: "firing",
        groupLabels: { alertname: "PrivateSample" },
        alerts: [alert],
      };
      await input.fill(JSON.stringify({ ...body, alerts: [{ ...alert, labels: { pod: 42 } }] }));
      await expect(issue).toContainText("/source/alertmanager/alerts/0/labels/pod");
      await expectNoHorizontalScroll(page);
      await shot(page, "interactive-json-" + language);
      await input.fill(JSON.stringify(body));
      await expect(reply).toBeVisible();
      await toggle.press("Enter");
      await expect(root).toContainText("MPLine unit-42");
      await page.getByTestId("preview-controls").locator("summary").press("Enter");
      await page.locator("#preview-total").fill("4");
      await page.locator("#preview-membership").selectOption("positions");
      await page.locator("#preview-positions").fill("2, 4");
      await expect(state).toContainText(ru ? "Закрытых · 2" : "Resolved · 2");
      expect(latest()?.simulation).toMatchObject({ alert_count: 4, resolved_indices: [1, 3] });
      await expect(page.getByTestId("profile-test")).toHaveCount(0);
      await expect(page.getByTestId("profile-save")).toBeEnabled();
      await expectNoHorizontalScroll(page);
      expect(writes).toEqual([]);
      expect(violations).toEqual([]);
    },
  );

  test(
    "Route and Destination resolve the selected presentation in " + language,
    async ({ page, signInAdmin }) => {
      await signInAdmin(admin, language);
      const { latest, writes } = observe(page);
      await page.goto("/routes/" + seed.route.id + "/message-layout?profile=true");
      const mode = page.locator("#preview-mode");
      const root = page.getByTestId("profile-preview");
      await expect(mode).toHaveValue("route");
      await page.locator("#preview-source").selectOption("unavailable_link");
      await expect(root).toContainText("MPRoute");
      await mode.selectOption("profile");
      await expect(root).toContainText("MPBase");
      expect(latest()).not.toHaveProperty("route_id");
      expect(latest()?.source).toEqual({ example: "unavailable_link" });
      await expectNoHorizontalScroll(page);

      const before = latest();
      const id = seed.inherited.destinations[0]?.id;
      if (!id) throw new Error("Missing Destination");
      await page.goto("/destinations/" + id);
      const route = page.locator("#destination-preview-route");
      await expect(route).toHaveValue("");
      expect(latest()).toBe(before);
      const panel = page.getByTestId("destination-profile-preview");
      await route.selectOption(seed.inherited.id);
      await expect(mode).toHaveValue("route");
      await expect(panel.getByTestId("simulation-result")).toBeVisible();
      expect(latest()).toMatchObject({ route_id: seed.inherited.id, destination_id: id });
      await page.locator("#preview-source").selectOption("long_content");
      await route.selectOption(seed.route.id);
      await expect(root).toContainText("MPRoute");
      expect(latest()).toMatchObject({
        route_id: seed.route.id,
        destination_id: id,
        source: { example: "long_content" },
      });
      await page.setViewportSize({ width: 360, height: 760 });
      await mode.selectOption("profile");
      await expect(root).toContainText("MPBase");
      await expectNoHorizontalScroll(page);
      await shot(page, "interactive-destination-" + language);
      expect(writes).toEqual([]);
    },
  );

  test("a viewer cannot preview or send in " + language, async ({ page }) => {
    const login = "preview-viewer-" + language;
    await ensureLocalUser(admin, login, "viewer");
    await signIn(page, login, TEAM_SPEC_PASSWORD);
    if (ru) {
      await page.goto("/profile");
      await chooseLanguage(page, "ru");
    }
    const { latest, writes } = observe(page);
    await page.goto("/message-profiles/" + seed.profile.id);
    await expect(page.getByTestId("profile-scope")).toBeVisible();
    for (const width of [1280, 360]) {
      await page.setViewportSize({ width, height: 780 });
      if (width === 360) await previewTab(page).click();
      await expect(page.locator("#profile-preview")).toContainText(
        ru ? "Для предпросмотра нужен доступ" : "Preview requires access",
      );
      await expect(page.locator("#preview-source")).toHaveCount(0);
      await expect(page.getByTestId("profile-test")).toHaveCount(0);
      await expectNoHorizontalScroll(page);
    }
    expect(latest()).toBeUndefined();
    expect(writes).toEqual([]);
  });
}
