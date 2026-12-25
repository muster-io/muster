// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Alert Group list and page on a phone against `muster dev`: Verification steps 9 to 11 of their story, in English
// and in Russian. The fake Alertmanager sends the group agp to the Integration "ag-phone": an Alert with a long name and
// many long labels that keeps firing, and one that Alertmanager stops reporting until Muster resolves it as Gone. At
// 360 × 740 the list shows compact rows and a "Filters" button, the page puts the header first, then the Alerts, then
// the Timeline, a tap opens the full reason of the Gone Alert, and neither page scrolls sideways. As the Admin, the main
// navigation scrolls inside itself and the sub-navigations of Organization and Access wrap, so every entry is reachable.
// The editor of Notification rule sequences in the profile, on a User's page and on Organization → Alert handling puts
// one rule under the other with the preview under each, and moves actions with its buttons alone. The theme switch fits
// on one line in the profile and the user menu. The tables of the Home page's dashboard scroll inside their own
// regions, in English and in Russian. The message layout editor of a Route has its blocks full width and its preview
// below them, whose payload scrolls inside its own box. The Maintenance windows of a Team, their form as a full-screen
// sheet, the banner with the plural of its count and the page "Maintenance windows" fit 360 px, in English and in
// Russian; so do the page of a kept-back Alert Group with its banner and badge, and the list with the filter "Kept
// back" and the badge. The step-by-step test of a Destination puts its steps one under the other with the requests
// and answers folded, in English and in Russian with the Russian names of the steps; its Escalation chains keep their
// controls reachable by touch and play a timeline whose moments stand one under the other, with the Russian plurals.
// Attach and Detach fit 360 px, in English and in Russian: the dialog "Attach #{N} to the main
// Alert Group" as a full-screen sheet with its warning, the notice of the attached Alert Group, the section of the main
// one, the list with the mark, the count and the filter "Attached", the bulk bar with "Attach to #…", and the page again
// after "Detach" in the notice, with its commands back.

import { expect, test, type Locator, type Page } from "@playwright/test";

import {
  Api,
  type AssigneeSeed,
  type SeededGroup,
  SUBPIXEL,
  TEAM_BOB,
  TEAM_SPEC_PASSWORD,
  adminApi,
  advance,
  alertGroupOf,
  alignBrowserClock,
  checkConnection,
  connectionNamed,
  removeNamed,
  removeRoute,
  clearWindows,
  devClockOffset,
  ensureTeam,
  fireAlert,
  windowTimeText,
  windowsOf,
  chooseLanguage,
  createRoute,
  deleteRoute,
  dropAssignees,
  dropAttach,
  ensureLocalUser,
  expectNoHorizontalScroll,
  fakeIntegration,
  fam,
  notify,
  onCallNames,
  removeOnCall,
  seedAssignees,
  seedAttach,
  seedOnCall,
  removeIntegration,
  removeTeamsBySlug,
  seedTeamAlerts,
  teamSlugs,
  shot,
  signIn,
  signInAdmin,
  waitAssignees,
  watchCsp,
  withDirectPages,
  checkDirectTimeline,
} from "./support";

test.describe.configure({ mode: "serial" });
test.use({ viewport: { width: 360, height: 740 }, hasTouch: true });

const TITLE = "PersistentVolumeFillingUpInTheProductionPaymentsClusterWithAVeryLongAlertName";
const GONE_TEXT =
  "Alertmanager no longer reports this alert — it resolved without notice, was silenced or inhibited in Alertmanager, or the Alertmanager routing changed";
const RU_GONE_TEXT =
  "Alertmanager больше не присылает этот алерт — он закрылся без уведомления, был заглушён или подавлен в Alertmanager, либо изменилась маршрутизация Alertmanager";

let integrationId = "";
let routeId = "";

function labels(pod: string): Record<string, string> {
  return {
    team: "ag-phone",
    pod,
    namespace: "payments-production-europe-west-with-a-long-namespace-name",
    persistentvolumeclaim: "data-postgres-cluster-payments-production-0-with-a-long-claim-name",
    image: "registry.example.org/payments/postgres:16.4-with-a-very-long-tag-0123456789abcdef",
    severity: "critical",
  };
}

async function prepare(): Promise<void> {
  integrationId = await fakeIntegration("ag-phone");
  routeId = await createRoute("ag-phone", "ag-phone", ["alertname"]);
  await fam("PUT", "/groups/agp", {
    receiver: "ag-phone",
    route: "{}",
    labels: { alertname: TITLE },
  });
  await fam("PUT", "/groups/agp/alerts/a1", {
    labels: labels("postgres-0"),
    annotations: {
      summary: "The volume of postgres-0 fills up and will be full within four hours at this rate",
    },
  });
  await fam("PUT", "/groups/agp/alerts/b1", { labels: labels("postgres-1") });
  await notify(integrationId, "agp", { reason: "first notification" });
  // b1 missing from the Snapshots past processing.gone_min_absence: Gone.
  for (const seconds of [20, 60, 300]) {
    await advance(seconds);
    await notify(integrationId, "agp", { reason: "repeat interval elapsed", list: ["a1"] });
  }
}

test.afterAll(async () => {
  if (routeId !== "") {
    await deleteRoute(routeId);
  }
});

/** The section of the page with the test id, as a box on the screen. */
async function top(page: Page, testId: string): Promise<number> {
  const box = await page.getByTestId(testId).boundingBox();
  expect(box, testId).not.toBeNull();
  return box?.y ?? 0;
}

test("a responder reads the list and an Alert Group 360 px wide", async ({ page }) => {
  test.setTimeout(180_000);
  const csp = watchCsp(page);
  await prepare();
  await signInAdmin(page);

  // 9. Compact rows and a "Filters" button; nothing wider than the screen.
  await page.goto("/alert-groups");
  const row = page.getByTestId("alert-group-row").filter({ hasText: TITLE });
  await expect(row).toHaveCount(1);
  await expect(row.getByTestId("alert-group-status")).toHaveText("Firing");
  await expect(row.getByTestId("urgent-mark")).toHaveText("Urgent");
  await expect(row.getByTestId("duration")).toBeVisible();
  await expect(page.getByRole("table", { name: "Alert Groups" })).toHaveCount(0);
  await expect(page.getByTestId("filters-button")).toHaveText("Filters");
  await expectNoHorizontalScroll(page);
  await shot(page, "alert-group-list-360");

  // 10. The filters open in a sheet; the Firing tab; the first row opens with the header first, then the Alerts, then
  // the Timeline.
  await page.getByTestId("filters-button").tap();
  const sheet = page.getByRole("dialog", { name: "Filters" });
  await expect(sheet).toBeVisible();
  await expect(sheet.getByLabel("Urgent", { exact: true })).toBeVisible();
  await expectNoHorizontalScroll(page);
  await shot(page, "alert-group-filters-360");
  await sheet.getByRole("button", { name: "Show Alert Groups" }).tap();
  await expect(sheet).toHaveCount(0);
  await page.getByRole("tab", { name: /^Firing \d+$/ }).tap();
  await expect(page).toHaveURL(/tab=/);
  await row.getByRole("link").tap();
  await expect(page.getByRole("heading", { name: TITLE, level: 1 })).toBeVisible();
  const header = await top(page, "alert-group-header");
  const alerts = await top(page, "alert-group-alerts");
  const timeline = await top(page, "timeline");
  expect(header).toBeLessThan(alerts);
  expect(alerts).toBeLessThan(timeline);
  await expect(page.getByTestId("timeline-entry").first()).toBeVisible();
  await expectNoHorizontalScroll(page);

  // 11. A tap on the details of the Gone Alert shows its full reason, without a hover.
  const gone = page
    .getByTestId("alert")
    .filter({ has: page.getByTestId("alert-state").getByText("Resolved: Gone", { exact: true }) });
  await expect(gone).toHaveCount(1);
  const reason = gone.getByTestId("alert-reason");
  await expect(reason).toBeHidden();
  await gone.getByText("Details", { exact: true }).tap();
  await expect(reason).toHaveText(GONE_TEXT);
  await expectNoHorizontalScroll(page);
  await shot(page, "alert-group-page-360");
  expect(csp).toEqual([]);
});

test("the list and the page in Russian, 360 px wide", async ({ page }) => {
  const csp = watchCsp(page);
  const admin = await adminApi();
  const { token } = await admin.createUser("ag-nina", "responder");
  await admin.call("POST", "/api/v1/password-setups", { token, password: "ag-nina-password-1" });
  await admin.dispose();
  await signIn(page, "ag-nina", "ag-nina-password-1");
  await page.goto("/profile");
  await page.getByLabel("Language").selectOption("ru");
  await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();

  await page.goto("/alert-groups");
  await expect(page.getByRole("heading", { name: "Группы алертов", level: 1 })).toBeVisible();
  const row = page.getByTestId("alert-group-row").filter({ hasText: TITLE });
  await expect(row.getByTestId("alert-group-status")).toHaveText("Горит");
  await expect(row.getByTestId("urgent-mark")).toHaveText("Срочная");
  await expect(page.getByTestId("filters-button")).toHaveText("Фильтры");
  await expectNoHorizontalScroll(page);
  await shot(page, "alert-group-list-ru-360");

  await row.getByRole("link").tap();
  await expect(page.getByRole("heading", { name: TITLE, level: 1 })).toBeVisible();
  const gone = page
    .getByTestId("alert")
    .filter({ has: page.getByTestId("alert-state").getByText("Закрыт: пропал", { exact: true }) });
  await gone.getByText("Подробности", { exact: true }).tap();
  await expect(gone.getByTestId("alert-reason")).toHaveText(RU_GONE_TEXT);
  await expect(page.getByRole("heading", { name: "Хронология" })).toBeVisible();
  await expectNoHorizontalScroll(page);
  await shot(page, "alert-group-page-ru-360");
  expect(csp).toEqual([]);
});

test("the list with My Teams and the Alert Group page with its Teams fit 360 px, in English and in Russian", async ({
  page,
}) => {
  test.setTimeout(240_000);
  const csp = watchCsp(page);
  const admin = await adminApi();
  await removeIntegration(admin, "ag-phone-teams");
  const slugs = teamSlugs("PhoneTeam");
  await removeTeamsBySlug(admin, [slugs.pay, slugs.sea]);
  await admin.dispose();
  const seed = await seedTeamAlerts("ag-phone-teams", "PhoneTeam");
  const paymentsAlert = seed.name("Payments");
  const searchAlert = seed.name("Search");
  const group = await alertGroupOf(seed.integrationId, paymentsAlert);
  try {
    await signIn(page, TEAM_BOB, TEAM_SPEC_PASSWORD);
    const rowOf = (name: string) => page.getByTestId("alert-group-row").filter({ hasText: name });

    await page.goto("/alert-groups?q=PhoneTeam");
    await expect(rowOf(searchAlert)).toHaveCount(1);
    await page.getByTestId("filter-my-teams").tap();
    await expect(page).toHaveURL(/[?&]team=mine/);
    await expect(page.getByTestId("filter-my-teams")).toHaveAttribute("aria-pressed", "true");
    await expect(rowOf(paymentsAlert)).toHaveCount(1);
    await expect(rowOf(searchAlert)).toHaveCount(0);
    await expectNoHorizontalScroll(page);
    await shot(page, "alert-group-list-my-teams-360");
    // The filter "Team" is in the sheet of filters.
    await page.getByTestId("filters-button").tap();
    const sheet = page.getByRole("dialog", { name: "Filters" });
    await expect(sheet.getByLabel("Team", { exact: true })).toHaveValue("mine");
    await expectNoHorizontalScroll(page);
    await sheet.getByRole("button", { name: "Show Alert Groups" }).tap();

    await page.goto(`/alert-groups/${group}`);
    await expect(page.getByTestId("alert-group-teams")).toContainText(
      `Teams: ${slugs.pay} — by the Team label`,
    );
    await expectNoHorizontalScroll(page);
    await shot(page, "alert-group-page-teams-360");

    await page.goto("/profile");
    await page.getByLabel("Language").selectOption("ru");
    await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
    await page.goto("/alert-groups?q=PhoneTeam&team=mine");
    await expect(page.getByTestId("filter-my-teams")).toHaveText("Мои команды");
    await expect(rowOf(paymentsAlert)).toHaveCount(1);
    await expectNoHorizontalScroll(page);
    await page.goto(`/alert-groups/${group}`);
    await expect(page.getByTestId("alert-group-teams")).toContainText(
      `Команды: ${slugs.pay} — по метке команды`,
    );
    await expectNoHorizontalScroll(page);
    await shot(page, "alert-group-page-teams-ru-360");
  } finally {
    // bob reads English again whatever happened above.
    const bob = await Api.signIn(TEAM_BOB, TEAM_SPEC_PASSWORD);
    const me = await bob.call<{ user: { name: string } }>("GET", "/api/v1/me");
    await bob.call("PUT", "/api/v1/me", { name: me.user.name, language: null });
    await bob.dispose();
    const cleanup = await adminApi();
    await removeIntegration(cleanup, "ag-phone-teams");
    await removeTeamsBySlug(cleanup, [slugs.pay, slugs.sea]);
    await cleanup.dispose();
  }
  expect(csp).toEqual([]);
});

test("the navigations reach every entry 360 px wide", async ({ page }) => {
  const csp = watchCsp(page);
  await signInAdmin(page);
  await page.goto("/alert-groups");

  // 8. The main navigation scrolls inside itself, the page does not; "Organization" scrolls into view and opens.
  const main = page.getByRole("navigation", { name: "Main" });
  await expect(main.getByRole("link")).toHaveCount(10);
  const mainWidths = await main.evaluate((el) => ({
    scroll: el.scrollWidth,
    client: el.clientWidth,
  }));
  expect(mainWidths.scroll).toBeGreaterThan(mainWidths.client);
  await expectNoHorizontalScroll(page);
  const organization = main.getByRole("link", { name: "Organization", exact: true });
  await organization.scrollIntoViewIfNeeded();
  await expect(organization).toBeInViewport();
  await organization.tap();
  await expect(page).toHaveURL(/\/admin\/organization\/general$/);
  await expect(page.getByRole("heading", { name: "General", level: 1 })).toBeVisible();
  await expectNoHorizontalScroll(page);

  // The sub-navigation wraps. All thirteen entries are on the screen without scrolling.
  const sub = page.getByRole("navigation", { name: "Organization" });
  const links = sub.getByRole("link");
  await expect(links).toHaveCount(13);
  await expect(links.last()).toHaveText("Audit log");
  const subWidths = await sub.evaluate((el) => ({
    scroll: el.scrollWidth,
    client: el.clientWidth,
  }));
  expect(subWidths.scroll).toBeLessThanOrEqual(subWidths.client);
  for (const link of await links.all()) {
    await expect(link).toBeInViewport();
  }
  await shot(page, "organization-navigation-360");
  await sub.getByRole("link", { name: "System status", exact: true }).tap();
  await expect(page).toHaveURL(/\/admin\/system-status$/);
  await expect(page.getByRole("heading", { name: "System status", level: 1 })).toBeVisible();
  await expectNoHorizontalScroll(page);
  await sub.getByRole("link", { name: "Audit log", exact: true }).tap();
  await expect(page).toHaveURL(/\/admin\/audit-log$/);
  await expect(page.getByRole("heading", { name: "Audit log", level: 1 })).toBeVisible();
  await expectNoHorizontalScroll(page);

  // "Access" scrolls into view and opens Users; its sub-navigation wraps with its three entries in view.
  const access = main.getByRole("link", { name: "Access", exact: true });
  await access.scrollIntoViewIfNeeded();
  await expect(access).toBeInViewport();
  await access.tap();
  await expect(page).toHaveURL(/\/admin\/users$/);
  await expect(page.getByRole("heading", { name: "Users", level: 1 })).toBeVisible();
  await expectNoHorizontalScroll(page);
  const accessSub = page.getByRole("navigation", { name: "Access" });
  const accessLinks = accessSub.getByRole("link");
  await expect(accessLinks).toHaveText(["Users", "Service accounts", "OIDC"]);
  const accessWidths = await accessSub.evaluate((el) => ({
    scroll: el.scrollWidth,
    client: el.clientWidth,
  }));
  expect(accessWidths.scroll).toBeLessThanOrEqual(accessWidths.client);
  for (const link of await accessLinks.all()) {
    await expect(link).toBeInViewport();
  }
  await shot(page, "access-navigation-360");
  await accessSub.getByRole("link", { name: "OIDC", exact: true }).tap();
  await expect(page).toHaveURL(/\/admin\/oidc$/);
  await expect(page.getByRole("heading", { name: "OIDC", level: 1 })).toBeVisible();
  await expectNoHorizontalScroll(page);
  expect(csp).toEqual([]);
});

test("the Home page with On call now and the dashboard fits 360 px, without horizontal scrolling", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const names = onCallNames("pw-");
  const admin = await adminApi();
  try {
    await seedOnCall(admin, "pw-");
    await signInAdmin(page);
    await page.goto("/");
    await expect(page.getByRole("heading", { name: "Home", level: 1 })).toBeVisible();
    const section = page.getByTestId("on-call-now");
    await expect(section.getByRole("heading", { name: "On call now", level: 2 })).toBeVisible();
    const payments = page.locator(`[data-testid="on-call-row"][data-team="${names.payments}"]`);
    await expect(payments.getByTestId("on-call-unreachable")).toHaveText(
      "unreachable in Mattermost",
    );
    await expect(payments.getByTestId("on-call-gap")).toHaveText("next: gap");
    await expectNoHorizontalScroll(page);
    await shot(page, "home-360");
    await section.getByRole("button", { name: "My Teams" }).click();
    await expect(
      page.locator(`[data-testid="on-call-row"][data-team="${names.devops}"]`),
    ).toBeVisible();
    await expectNoHorizontalScroll(page);

    // The dashboard (C-40.FR-11): the figures in one column, the chart scrolling inside its own region, and the
    // filters in a sheet.
    const dashboard = page.getByTestId("home-dashboard");
    await expect(dashboard.getByRole("heading", { name: "Dashboard", level: 2 })).toBeVisible();
    const figures = ["alert-groups", "time-to-acknowledge", "time-to-resolve", "open-now"];
    for (const name of figures) {
      await expect(dashboard.getByTestId(`figure-${name}`).getByRole("heading")).toBeVisible();
    }
    const lefts = await Promise.all(
      figures.map(async (name) => (await dashboard.getByTestId(`figure-${name}`).boundingBox())?.x),
    );
    expect(new Set(lefts.map((x) => Math.round(x ?? -1))).size).toBe(1);
    const region = dashboard.getByTestId("dashboard-chart-region");
    await expect(region).toBeVisible();
    const widths = await region.evaluate((el) => ({
      scroll: el.scrollWidth,
      client: el.clientWidth,
    }));
    expect(widths.scroll).toBeGreaterThan(widths.client);
    await expectNoHorizontalScroll(page);
    await shot(page, "home-dashboard-360");
    await dashboard.getByRole("button", { name: "Filters" }).tap();
    const sheet = page.getByRole("dialog", { name: "Filters" });
    await expect(sheet.getByLabel("Team", { exact: true })).toBeVisible();
    await expectNoHorizontalScroll(page);
    await sheet.getByRole("button", { name: "Show dashboard" }).tap();
    await expect(sheet).toHaveCount(0);
  } finally {
    await removeOnCall(admin, "pw-");
    await admin.dispose();
  }
});

test("the tables of the dashboard scroll inside their regions 360 px wide, in English and in Russian", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const csp = watchCsp(page);
  // Two Alert Groups with one long title make a noisy alert; nobody is Paged on them.
  const run = Math.random().toString(36).slice(2, 7);
  const name = `pw-dash-${run}`;
  const scope = `pwdash${run}`;
  const integration = await fakeIntegration(name);
  const route = await createRoute(name, scope, ["alertname", "cluster"], "paging", "scope");
  const admin = await adminApi();
  try {
    await fam("PUT", `/groups/${name}`, { receiver: name, route: "{}", labels: {} });
    for (const cluster of ["east", "west"]) {
      await fam("PUT", `/groups/${name}/alerts/${cluster}`, {
        labels: { alertname: TITLE, cluster, scope, severity: "warning" },
      });
    }
    await notify(integration, name, { reason: "first notification" });
    await ensureLocalUser(admin, name, "viewer");
    await signIn(page, name, TEAM_SPEC_PASSWORD);
    for (const language of ["en", "ru"] as const) {
      if (language === "ru") {
        await page.goto("/profile");
        await page.getByLabel("Language").selectOption("ru");
        await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
      }
      await page.goto(`/?label=${encodeURIComponent(`scope="${scope}"`)}`);
      const dashboard = page.getByTestId("home-dashboard");
      const noisy = dashboard.getByTestId("dashboard-noisy-part");
      await expect(noisy.getByRole("link", { name: TITLE })).toBeVisible();
      await expect(noisy.getByTestId("noisy-count")).toHaveText(["2"]);
      await expect(dashboard.getByTestId("paged-empty")).toContainText(
        language === "en" ? "Nobody was Paged in this period." : "За этот период никого не звали.",
      );
      await expect(noisy.getByRole("heading")).toHaveText(
        language === "en" ? "Noisy alerts" : "Шумные алерты",
      );
      const region = noisy.getByTestId("noisy-region");
      const widths = await region.evaluate((el) => ({
        scroll: el.scrollWidth,
        client: el.clientWidth,
      }));
      expect(widths.scroll).toBeGreaterThan(widths.client);
      // The long title wraps inside its cell instead of widening the table.
      const lines = await noisy
        .getByRole("link", { name: TITLE })
        .evaluate((el) => el.getClientRects().length);
      expect(lines).toBeGreaterThan(1);
      await expectNoHorizontalScroll(page);
      await noisy.scrollIntoViewIfNeeded();
      await shot(page, `home-dashboard-tables-${language}-360`);
    }
    await page.goto("/profile");
    await page.getByLabel("Язык").selectOption("en");
  } finally {
    await deleteRoute(route);
    await removeIntegration(admin, name);
    await admin.dispose();
  }
  expect(csp).toEqual([]);
});

/** The three buttons of a theme switch sit on one line, inside the viewport. */
async function onOneLine(page: Page, group: Locator): Promise<void> {
  await expect(group.getByRole("button")).toHaveCount(3);
  const boxes = await group.getByRole("button").evaluateAll((els) =>
    els.map((el) => {
      const r = el.getBoundingClientRect();
      return { top: r.top, left: r.left, right: r.right };
    }),
  );
  expect(boxes).toHaveLength(3);
  expect(new Set(boxes.map((b) => Math.round(b.top))).size).toBe(1);
  const width = page.viewportSize()?.width ?? 360;
  for (const box of boxes) {
    expect(box.left).toBeGreaterThanOrEqual(0);
    expect(box.right).toBeLessThanOrEqual(width + SUBPIXEL);
  }
}

// The theme switch of C-39 at 360 × 740: in the profile and in the user menu its three buttons fit on one line, in
// English and in Russian, and the pages do not scroll sideways in either theme.
test("the theme switch fits 360 px in the profile and the user menu, in English and in Russian", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const csp = watchCsp(page);
  const login = "theme-phone";
  const admin = await adminApi();
  await ensureLocalUser(admin, login, "responder");
  await admin.dispose();
  /** System and the browser's language, through a session of the User's own that ends at once. */
  const reset = async () => {
    const own = await Api.signIn(login, TEAM_SPEC_PASSWORD);
    await own.call("PUT", "/api/v1/me", { name: login, theme: "system", language: null });
    await own.call("DELETE", "/api/v1/sessions/current");
    await own.dispose();
  };
  await reset();
  await signIn(page, login, TEAM_SPEC_PASSWORD);
  const html = page.locator("html");
  try {
    for (const [language, title, dark, system] of [
      ["en", "Theme", "Dark", "System"],
      ["ru", "Тема", "Тёмная", "Как в системе"],
    ] as const) {
      await page.goto("/profile");
      if (language === "ru") {
        await page.getByLabel("Language").selectOption("ru");
      }
      const card = page
        .locator('[data-slot="card"]')
        .filter({ has: page.getByRole("heading", { name: title, level: 2 }) });
      const group = card.getByRole("group", { name: title });
      await onOneLine(page, group);
      await expectNoHorizontalScroll(page);
      await group.getByRole("button", { name: dark }).tap();
      await expect(html).toHaveAttribute("data-theme", "dark");
      await expectNoHorizontalScroll(page);
      await shot(page, `profile-theme-${language}-dark-360`);

      await page.getByTestId("user-menu-name").tap();
      const menu = page.getByRole("menu");
      await expect(menu).toBeVisible();
      await onOneLine(page, menu.getByRole("group", { name: title }));
      await expectNoHorizontalScroll(page);
      await shot(page, `user-menu-theme-${language}-dark-360`);
      await menu.getByRole("button", { name: system }).tap();
      await expect(menu.getByRole("button", { name: system })).toHaveAttribute(
        "aria-pressed",
        "true",
      );
      await expect(html).toHaveAttribute("data-theme", "light");
      await page.keyboard.press("Escape");
      await expect(menu).toHaveCount(0);

      await page.goto("/alert-groups");
      await expect(page.getByTestId("filters-button")).toBeVisible();
      await expectNoHorizontalScroll(page);
    }
  } finally {
    await reset();
  }
  expect(csp).toEqual([]);
});

// Scenario 2 of C-32 (Verification of the story "Running chains and Assignees on the Alert Group page…") at 360 × 740:
// the list with the column Assignees and the filter Assignee, the Alert Group page with its running chains and
// Assignees, and the Home page with "I am an Assignee" do not scroll sideways, in English and in Russian.
test.describe("running chains and Assignees", () => {
  test.describe.configure({ mode: "serial" });
  let assign: AssigneeSeed;

  test.beforeAll(async () => {
    test.setTimeout(240_000);
    assign = await seedAssignees("asw");
    await waitAssignees(assign.groupId, 2);
  });

  test.afterAll(async () => {
    await dropAssignees("asw");
  });

  test("the list with the Assignees and the filter, the page and Home fit 360 px", async ({
    page,
  }) => {
    const csp = watchCsp(page);
    await signIn(page, assign.logins.ivan, TEAM_SPEC_PASSWORD);

    // The list: a compact row names the Assignees; the filter is in the sheet of "Filters".
    await page.goto("/alert-groups");
    await page.getByTestId("filters-button").tap();
    const sheet = page.getByRole("dialog", { name: "Filters" });
    await sheet
      .getByTestId("filter-assignee")
      .getByLabel("Assignee", { exact: true })
      .selectOption("me");
    await expectNoHorizontalScroll(page);
    await sheet.getByRole("button", { name: "Show Alert Groups" }).tap();
    await expect(page).toHaveURL(/[?&]assignee=me(&|$)/);
    const row = page.getByTestId("alert-group-row").filter({ hasText: assign.alertname });
    await expect(row).toHaveCount(1);
    await expect(row.getByTestId("assignees")).toContainText("Assignees: ");
    await expect(row.getByTestId("assignees")).toContainText(
      `@${assign.logins.ivan} (${assign.teams.devops})`,
    );
    await expect(row.getByTestId("assignees")).toContainText(
      `@${assign.logins.petr} (${assign.teams.payments})`,
    );
    await expect(page.getByTestId("filters-button")).toHaveText("Filters (1)");
    await expectNoHorizontalScroll(page);
    await shot(page, "phone-alert-group-list-assignees");

    // The page: the running chains and the Assignees under the header.
    await row.getByTestId("alert-group-title").tap();
    await expect(page.getByTestId("alert-group-chains")).toBeVisible();
    await expect(page.getByTestId("alert-group-chain")).toHaveCount(2);
    await expect(page.getByTestId("alert-group-assignees")).toContainText(
      `@${assign.logins.ivan} (${assign.teams.devops})`,
    );
    await expectNoHorizontalScroll(page);
    await page
      .getByTestId("timeline")
      .getByRole("button", { name: "Escalation chains", exact: true })
      .tap();
    await expect(
      page.getByTestId("timeline-entry").filter({ hasText: `Paged @${assign.logins.ivan}` }),
    ).toHaveCount(1);
    await expectNoHorizontalScroll(page);
    await shot(page, "phone-alert-group-chains");

    // Home: "I am an Assignee" with its row, its chain and its buttons.
    await page.goto("/");
    const mine = page.getByTestId("assignee-row").filter({ hasText: assign.alertname });
    await expect(mine).toHaveCount(1);
    await expect(mine.getByRole("button", { name: "Acknowledge" })).toBeVisible();
    await expect(mine.getByRole("button", { name: "Snooze…" })).toBeVisible();
    await expectNoHorizontalScroll(page);
    await shot(page, "phone-home-assignee");
    expect(csp).toEqual([]);
  });

  test("the same in Russian", async ({ page }) => {
    await signIn(page, assign.logins.petr, TEAM_SPEC_PASSWORD);
    await page.goto("/profile");
    await page.getByLabel("Language").selectOption("ru");
    await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();

    await page.goto("/alert-groups?assignee=me");
    const row = page.getByTestId("alert-group-row").filter({ hasText: assign.alertname });
    await expect(row).toHaveCount(1);
    await expect(row.getByTestId("assignees")).toContainText(
      `Назначенные: @${assign.logins.ivan} (${assign.teams.devops})`,
    );
    await expectNoHorizontalScroll(page);

    await page.goto("/");
    await expect(page.getByRole("heading", { name: "Назначено мне", level: 2 })).toBeVisible();
    await expect(
      page.getByTestId("assignee-row").filter({ hasText: assign.alertname }),
    ).toHaveCount(1);
    await expectNoHorizontalScroll(page);
  });
});

/** The lower element starts below the upper one. */
async function isBelow(upper: Locator, lower: Locator): Promise<void> {
  const above = await upper.boundingBox();
  const below = await lower.boundingBox();
  if (above === null || below === null) {
    throw new Error("an element of the editor is not laid out");
  }
  expect(below.y).toBeGreaterThanOrEqual(above.y + above.height - SUBPIXEL);
}

// The editor of Notification rule sequences at 360 × 740 (C-41.FR-10, C-41.AC-7): the normal rule above the important
// one, the preview under each list, an action moved down and up again with the buttons alone, in English and in
// Russian, without horizontal scrolling.
test("the editor of Notification rules fits 360 px and moves actions with its buttons, in English and in Russian", async ({
  page,
}) => {
  const login = "pw-rules";
  const admin = await adminApi();
  try {
    const id = await ensureLocalUser(admin, login, "responder");
    await admin.setUserNotificationRules(id, { state: "organization" });
  } finally {
    await admin.dispose();
  }
  await signIn(page, login, TEAM_SPEC_PASSWORD);
  await page.goto("/profile");
  const section = page.getByTestId("notification-rules-section");
  await section.getByRole("button", { name: "Edit sequences" }).tap();
  const editor = section.getByTestId("notification-rules-editor");
  const normal = editor.getByTestId("editor-normal");
  const important = editor.getByTestId("editor-important");
  const moments = important.getByTestId("preview-moment");
  await expect(important.getByRole("heading", { name: "Important", exact: true })).toBeVisible();
  await isBelow(normal, important);
  for (const rule of [normal, important]) {
    await isBelow(rule.getByTestId("rule-actions"), rule.getByTestId("rule-preview"));
  }
  await expectNoHorizontalScroll(page);
  await important.getByRole("button", { name: "Move down: action 1", exact: true }).tap();
  await expect(important.getByTestId("rule-action").first()).toHaveAttribute("data-kind", "wait");
  await expect(moments).toHaveText(["After 5 min: 2 Mentions in the Thread"]);
  await important.getByRole("button", { name: "Move up: action 2", exact: true }).tap();
  await expect(moments).toHaveText([
    "At once: a Mention in the Thread",
    "After 5 min: the Mention again",
  ]);
  await expectNoHorizontalScroll(page);
  await shot(page, "rules-editor-360");

  await page.getByLabel("Language").selectOption("ru");
  try {
    await expect(important.getByRole("heading", { name: "Важное", exact: true })).toBeVisible();
    await important.getByRole("button", { name: "Ниже: действие 1", exact: true }).tap();
    await expect(moments).toHaveText(["Через 5 мин: 2 упоминания в треде"]);
    await important.getByRole("button", { name: "Выше: действие 2", exact: true }).tap();
    await expect(moments).toHaveText([
      "Сразу: упоминание в треде",
      "Через 5 мин: снова упоминание",
    ]);
    await isBelow(normal, important);
    await expectNoHorizontalScroll(page);
    await shot(page, "rules-editor-ru-360");
    await editor.getByRole("button", { name: "Отмена" }).tap();
    await expect(editor).toHaveCount(0);
  } finally {
    await chooseLanguage(page, "en");
  }
});

/** Sets the Admin's language through the API, which the next page load applies. */
async function adminLanguage(language: "en" | "ru"): Promise<void> {
  const admin = await adminApi();
  try {
    const me = await admin.call<{ user: { name: string } }>("GET", "/api/v1/me");
    await admin.call("PUT", "/api/v1/me", { name: me.user.name, language });
  } finally {
    await admin.dispose();
  }
}

const RULE_TEXTS = {
  en: {
    edit: "Edit sequences",
    down: "Move down: action 1",
    up: "Move up: action 2",
    moved: ["After 5 min: 2 Mentions in the Thread"],
    back: ["At once: a Mention in the Thread", "After 5 min: the Mention again"],
    cancel: "Cancel",
  },
  ru: {
    edit: "Редактировать цепочки",
    down: "Ниже: действие 1",
    up: "Выше: действие 2",
    moved: ["Через 5 мин: 2 упоминания в треде"],
    back: ["Сразу: упоминание в треде", "Через 5 мин: снова упоминание"],
    cancel: "Отмена",
  },
} as const;

// The same editor for an Admin on a User's page and on Organization → Alert handling at 360 × 740 (C-41.FR-10,
// C-41.AC-7): one rule under the other, the preview under each list, an action moved down and up again with the buttons
// alone, in English and in Russian, without horizontal scrolling.
test("the editor on a User's page and on Alert handling fits 360 px and moves actions with its buttons, in English and in Russian", async ({
  page,
}) => {
  test.setTimeout(120_000);
  let userId = "";
  const admin = await adminApi();
  try {
    userId = await ensureLocalUser(admin, "pw-rules", "responder");
    await admin.setUserNotificationRules(userId, { state: "organization" });
    await admin.setNotificationRules({
      normal: [{ kind: "mention" }],
      important: [{ kind: "mention" }, { kind: "wait", wait_seconds: 300 }, { kind: "mention" }],
    });
  } finally {
    await admin.dispose();
  }
  await signInAdmin(page);
  const places = [
    [`/admin/users/${userId}`, "user-notification-rules"],
    ["/admin/organization/alert-handling", "default-notification-rules"],
  ] as const;
  try {
    for (const language of ["en", "ru"] as const) {
      await adminLanguage(language);
      const texts = RULE_TEXTS[language];
      for (const [path, testId] of places) {
        await page.goto(path);
        const card = page.getByTestId(testId);
        await card.getByRole("button", { name: texts.edit }).tap();
        const editor = card.getByTestId("notification-rules-editor");
        const normal = editor.getByTestId("editor-normal");
        const important = editor.getByTestId("editor-important");
        const moments = important.getByTestId("preview-moment");
        await expect(moments).toHaveText(texts.back);
        await isBelow(normal, important);
        for (const rule of [normal, important]) {
          await isBelow(rule.getByTestId("rule-actions"), rule.getByTestId("rule-preview"));
        }
        await expectNoHorizontalScroll(page);
        await important.getByRole("button", { name: texts.down, exact: true }).tap();
        await expect(moments).toHaveText(texts.moved);
        await important.getByRole("button", { name: texts.up, exact: true }).tap();
        await expect(moments).toHaveText(texts.back);
        await expectNoHorizontalScroll(page);
        await shot(page, `rules-editor-${testId}-${language}-360`);
        await editor.getByRole("button", { name: texts.cancel, exact: true }).tap();
        await expect(editor).toHaveCount(0);
      }
    }
  } finally {
    await adminLanguage("en");
  }
});

const LAYOUT_TEXTS = {
  en: {
    title: "Message layout · Route pw-layout",
    field: "+ field",
    up: "Move up",
    down: "Move down",
    payload: "Show the payload",
    hide: "Hide the payload",
  },
  ru: {
    title: "Макет сообщения · маршрут pw-layout",
    field: "+ поле",
    up: "Выше",
    down: "Ниже",
    payload: "Показать содержимое",
    hide: "Скрыть содержимое",
  },
} as const;

// The message layout editor of a Route at 360 × 740 (C-38 UI, C-38.AC-10): the blocks fill the width, "+ field" opens
// its panel and the Alert list moves up with its button, and the preview follows the blocks with its payload scrolling
// inside its own box, without horizontal scrolling, in English and in Russian.
test("the message layout editor fits 360 px with the blocks full width, in English and in Russian", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const csp = watchCsp(page);
  const id = await createRoute("pw-layout", "pw-layout", ["alertname"]);
  await signInAdmin(page);
  try {
    for (const language of ["en", "ru"] as const) {
      await adminLanguage(language);
      const texts = LAYOUT_TEXTS[language];
      await page.goto(`/routes/${id}/message-layout`);
      await expect(page.getByRole("heading", { name: texts.title, level: 1 })).toBeVisible();
      const width = page.viewportSize()?.width ?? 360;
      const widths = await page
        .getByTestId("layout-block")
        .evaluateAll((els) => els.map((e) => e.getBoundingClientRect().width));
      expect(widths).toHaveLength(4);
      for (const w of widths) {
        expect(w).toBeGreaterThan(width * 0.8);
      }
      await expectNoHorizontalScroll(page);
      await page.getByRole("button", { name: texts.field, exact: true }).tap();
      await expect(page.getByTestId("layout-fields-panel")).toBeVisible();
      await expectNoHorizontalScroll(page);
      const alerts = page.locator('[data-testid="layout-block"][data-block="alerts"]');
      await alerts.getByRole("button", { name: texts.up, exact: true }).tap();
      await expect(page.getByTestId("layout-block").nth(2)).toHaveAttribute("data-block", "alerts");
      await expectNoHorizontalScroll(page);
      await shot(page, `message-layout-${language}-360`);
      // Back where it was, so that the page leaves without unsaved changes.
      await alerts.getByRole("button", { name: texts.down, exact: true }).tap();
      await expect(page.getByTestId("layout-unsaved")).toHaveCount(0);
      // The preview follows the blocks at full width, and its payload scrolls inside its own box.
      const blocks = await page.getByTestId("layout-blocks").boundingBox();
      const pane = await page.getByTestId("message-layout-preview-pane").boundingBox();
      expect(pane?.y ?? 0).toBeGreaterThanOrEqual(
        (blocks?.y ?? 0) + (blocks?.height ?? 0) - SUBPIXEL,
      );
      expect(pane?.width ?? 0).toBeGreaterThan(width * 0.8);
      await expect(page.getByTestId("layout-mattermost")).toBeVisible();
      await page.getByRole("button", { name: texts.payload, exact: true }).tap();
      const payload = page.getByTestId("layout-payload");
      await expect(payload).toBeVisible();
      const box = await payload.evaluate((el) => ({
        scroll: el.scrollWidth,
        client: el.clientWidth,
        right: el.getBoundingClientRect().right,
      }));
      expect(box.scroll).toBeGreaterThan(box.client);
      expect(box.right).toBeLessThanOrEqual(width + SUBPIXEL);
      await expectNoHorizontalScroll(page);
      await shot(page, `message-layout-preview-${language}-360`);
      await page.getByRole("button", { name: texts.hide, exact: true }).tap();
    }
  } finally {
    await adminLanguage("en");
    await deleteRoute(id);
  }
  expect(csp).toEqual([]);
});

test("the Maintenance windows of a Team and the list fit 360 px, with the banner's plural, in English and in Russian", async ({
  page,
}) => {
  test.setTimeout(180_000);
  const csp = watchCsp(page);
  const run = Math.random().toString(36).slice(2, 7);
  const slug = "payments-mwp";
  const admin = await adminApi();
  let teamId = "";
  try {
    teamId = await ensureTeam(admin, slug);
    await removeIntegration(admin, "mwp-team");
  } finally {
    await admin.dispose();
  }
  const integration = await fakeIntegration("mwp-team");
  const section = page.getByTestId("maintenance-windows-section");
  const banner = page.getByTestId("maintenance-banner");
  try {
    // Verification step 8 of the Maintenance windows story: steps 1 and 2 and the list, 360 px wide.
    await signInAdmin(page);
    await alignBrowserClock(page);
    await page.goto(`/teams/${teamId}`);
    await expect(
      section.getByRole("heading", { name: "Maintenance windows", level: 2 }),
    ).toBeVisible();
    await expect(page.getByTestId("maintenance-team-hint")).toBeVisible();
    await expectNoHorizontalScroll(page);
    await section.getByRole("button", { name: "Start maintenance", exact: true }).tap();
    const dialog = page.getByRole("dialog", { name: "Start maintenance" });
    await expect(dialog).toBeVisible();
    const sheet = await dialog.boundingBox();
    expect(sheet?.width ?? Number.POSITIVE_INFINITY).toBeLessThanOrEqual(360 + SUBPIXEL);
    await expectNoHorizontalScroll(page);
    await shot(page, "maintenance-form-360");
    await dialog.getByText("30 minutes", { exact: true }).tap();
    await dialog.getByLabel("Reason").fill("deploy");
    await dialog.getByRole("button", { name: "Start maintenance", exact: true }).tap();
    await expect(dialog).toHaveCount(0);
    const reader = await adminApi();
    let end = "";
    try {
      await expect
        .poll(async () => {
          end = (await windowsOf(reader, teamId, "active"))[0]?.end ?? "";
          return end;
        })
        .not.toBe("");
    } finally {
      await reader.dispose();
    }
    const now = new Date(Date.now() + (await devClockOffset()) * 1000);
    await expect(banner).toHaveText(
      `In a Maintenance window until ${windowTimeText(end, now)}: 0 Alert Groups kept back.`,
    );
    await expect(section.getByTestId("maintenance-window")).toHaveCount(1);
    await expectNoHorizontalScroll(page);
    await fireAlert(integration, "mwp-team", `mwp-${run}`, {
      alertname: `MwPhone${run}`,
      team: slug,
      severity: "critical",
    });
    await expect(banner).toHaveText(
      `In a Maintenance window until ${windowTimeText(end, now)}: 1 Alert Group kept back.`,
    );
    await expectNoHorizontalScroll(page);
    await shot(page, "maintenance-team-360");

    await page.goto("/maintenance-windows");
    await expect(
      page.getByRole("heading", { name: "Maintenance windows", level: 1 }),
    ).toBeVisible();
    const row = page
      .getByRole("table", { name: "Maintenance windows" })
      .getByRole("row")
      .filter({ hasText: slug });
    await expect(row.first().getByTestId("maintenance-list-state")).toHaveText("Active");
    await expectNoHorizontalScroll(page);
    await shot(page, "maintenance-list-360");

    // In Russian: the texts and the plural of the banner.
    await adminLanguage("ru");
    await page.goto(`/teams/${teamId}`);
    await expect(
      section.getByRole("heading", { name: "Окна обслуживания", level: 2 }),
    ).toBeVisible();
    await expect(banner).toHaveText(
      `В окне обслуживания до ${windowTimeText(end, now, "ru")}: удержано групп алертов — 1.`,
    );
    await expect(page.getByTestId("maintenance-team-hint")).toHaveText(
      "Удерживает группу алертов, только пока в окне обслуживания все команды её алертов: группы, общие с командами вне окна, по-прежнему доставляются.",
    );
    for (const name of [
      "Начать обслуживание",
      "Запланировать окно",
      "Закончить сейчас",
      "Изменить",
    ]) {
      await expect(section.getByRole("button", { name, exact: true })).toBeVisible();
    }
    await expect(section.getByTestId("maintenance-window-state")).toHaveText("Идёт");
    await expectNoHorizontalScroll(page);
    await shot(page, "maintenance-team-ru-360");
    await section.getByRole("button", { name: "Начать обслуживание", exact: true }).tap();
    const russian = page.getByRole("dialog", { name: "Начать обслуживание" });
    await expect(russian.getByRole("group", { name: "На сколько" })).toContainText(
      "30 минут1 час2 часа4 часаДо",
    );
    await expect(russian.getByLabel("Причина")).toBeVisible();
    await expect(russian.getByLabel("Пропускать срочные группы алертов")).toBeVisible();
    await expectNoHorizontalScroll(page);
    await russian.getByRole("button", { name: "Отмена", exact: true }).tap();
    await expect(russian).toHaveCount(0);

    await page.goto("/maintenance-windows");
    await expect(page.getByRole("heading", { name: "Окна обслуживания", level: 1 })).toBeVisible();
    await expect(
      page
        .getByRole("table", { name: "Окна обслуживания" })
        .getByRole("row")
        .filter({ hasText: slug })
        .first()
        .getByTestId("maintenance-list-state"),
    ).toHaveText("Идёт");
    await expectNoHorizontalScroll(page);
    await shot(page, "maintenance-list-ru-360");

    await page.goto(`/teams/${teamId}`);
    await section.getByRole("button", { name: "Закончить сейчас", exact: true }).tap();
    await expect(banner).toHaveCount(0);
  } finally {
    await adminLanguage("en");
    const closing = await adminApi();
    try {
      await clearWindows(closing, teamId);
    } finally {
      await closing.dispose();
    }
  }
  expect(csp).toEqual([]);
});

test("a kept-back Alert Group's page and the list with the filter Kept back fit 360 px, in English and in Russian", async ({
  page,
}) => {
  test.setTimeout(180_000);
  const csp = watchCsp(page);
  const run = Math.random().toString(36).slice(2, 7);
  const slug = "payments-kbp";
  const admin = await adminApi();
  let teamId = "";
  let end = "";
  try {
    await removeIntegration(admin, "kbp-team");
    teamId = await ensureTeam(admin, slug);
    const now = new Date(Date.now() + (await devClockOffset()) * 1000);
    const opened = await admin.call<{ end: string }>("POST", "/api/v1/maintenance-windows", {
      object: { type: "team", id: teamId },
      start: now.toISOString(),
      end: new Date(now.getTime() + 30 * 60 * 1000).toISOString(),
      reason: "phone",
    });
    end = opened.end;
  } finally {
    await admin.dispose();
  }
  const integration = await fakeIntegration("kbp-team");
  const name = `KbpPhone${run}`;
  await fireAlert(integration, "kbp-team", `kbp-${run}`, {
    alertname: name,
    team: slug,
    severity: "warning",
  });
  const id = await alertGroupOf(integration, name);
  const banner = page.getByTestId("kept-back-banner");
  const badge = page.getByTestId("alert-group-header").getByTestId("kept-back-badge");
  const row = page.getByTestId("alert-group-row").filter({ hasText: name });
  try {
    // Verification step 5 of the story of kept-back Alert Groups: steps 1 and 2, 360 px wide.
    await signInAdmin(page);
    await alignBrowserClock(page);
    const now = new Date(Date.now() + (await devClockOffset()) * 1000);
    await page.goto(`/alert-groups/${id}`);
    await expect(banner).toHaveText(
      `Kept back by the Maintenance window of ${slug} until ${windowTimeText(end, now)}: nothing is delivered and no Escalation chain runs.`,
    );
    await expect(badge).toHaveText("Kept back");
    await expectNoHorizontalScroll(page);
    await shot(page, "kept-back-page-360");

    await page.goto(`/alert-groups?kept_back=true&q=${run}`);
    await expect(row.getByTestId("kept-back-badge")).toHaveText("Kept back");
    await expect(row.getByRole("link")).toHaveAttribute("aria-label", /, kept back$/);
    await expectNoHorizontalScroll(page);
    await shot(page, "kept-back-list-360");
    await page.getByTestId("filters-button").tap();
    const sheet = page.getByRole("dialog", { name: "Filters" });
    await expect(sheet.getByRole("checkbox", { name: "Kept back" })).toBeChecked();
    await expectNoHorizontalScroll(page);
    await sheet.getByRole("button", { name: "Show Alert Groups" }).tap();
    await expect(sheet).toHaveCount(0);

    await adminLanguage("ru");
    await page.goto(`/alert-groups/${id}`);
    await expect(banner).toHaveText(
      `Удержано окном обслуживания ${slug} до ${windowTimeText(end, now, "ru")}: ничего не доставляется, цепочки эскалации не работают.`,
    );
    await expect(badge).toHaveText("Удержано");
    await expectNoHorizontalScroll(page);
    await shot(page, "kept-back-page-ru-360");
    await page.goto(`/alert-groups?kept_back=true&q=${run}`);
    await expect(row.getByTestId("kept-back-badge")).toHaveText("Удержано");
    await expect(row.getByRole("link")).toHaveAttribute("aria-label", /, удержано$/);
    await expectNoHorizontalScroll(page);
    await page.getByTestId("filters-button").tap();
    const russian = page.getByRole("dialog", { name: "Фильтры" });
    await expect(russian.getByRole("checkbox", { name: "Удержано" })).toBeChecked();
    await expectNoHorizontalScroll(page);
    await shot(page, "kept-back-list-ru-360");
  } finally {
    await adminLanguage("en");
    const cleanup = await adminApi();
    try {
      await clearWindows(cleanup, teamId);
      await removeIntegration(cleanup, "kbp-team");
      await removeTeamsBySlug(cleanup, [slug]);
    } finally {
      await cleanup.dispose();
    }
  }
  expect(csp).toEqual([]);
});

// The step-by-step test of a Destination at 360 × 740 (C-42.FR-11, C-42.AC-9): the steps one under the other, the
// requests and answers folded, no horizontal scrolling with a request open, in English and in Russian.
test("the step-by-step test of a Destination fits 360 px with its steps one under the other, in English and in Russian", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const csp = watchCsp(page);
  const name = "s237-phone";
  let id = "";
  const admin = await adminApi();
  try {
    await removeNamed(admin, "/api/v1/destinations", name, "?limit=500");
    const connection = await connectionNamed(admin, "Example Mattermost");
    await checkConnection(admin, connection);
    const created = await admin.call<{ destination: { id: string } }>(
      "POST",
      "/api/v1/destinations",
      {
        type: "mattermost",
        name,
        connection_id: connection,
        team_id: "team-dev",
        channel_id: "ch-alerts",
        limiter: { limit: 200, per_seconds: 1 },
      },
    );
    id = created.destination.id;
  } finally {
    await admin.dispose();
  }
  const panel = page.getByTestId("destination-test-preview");
  const section = page.getByTestId("destination-step-test");
  const titles = section.getByTestId("test-run-step-title");
  const steps = section.getByTestId("test-run-step");
  try {
    await signInAdmin(page);
    await page.goto(`/destinations/${id}`);
    await panel.getByRole("tab", { name: "Test" }).tap();
    await section.getByRole("button", { name: "Start", exact: true }).tap();
    await expect(titles).toHaveText(["Created: Sent"]);
    await section.getByRole("button", { name: "Next: New Alert" }).tap();
    await expect(titles).toHaveText(["Created: Sent", "New Alert: Sent"]);
    await section.getByRole("button", { name: "Next: Acknowledge" }).tap();
    await expect(titles).toHaveText(["Created: Sent", "New Alert: Sent", "Acknowledge: Sent"]);
    await isBelow(steps.nth(0), steps.nth(1));
    await isBelow(steps.nth(1), steps.nth(2));
    await expect(section.locator("details").first()).toBeVisible();
    await expect(section.locator("details[open]")).toHaveCount(0);
    await expectNoHorizontalScroll(page);
    await shot(page, "s237-phone-360");
    // An open request wraps inside the page.
    await steps.first().getByText("Request", { exact: true }).first().tap();
    await expect(steps.first().getByTestId("rendered-request-line").first()).toBeVisible();
    await expectNoHorizontalScroll(page);
    await section.getByRole("button", { name: "End the test" }).tap();
    await expect(section.getByTestId("test-run-ended")).toBeVisible();

    await adminLanguage("ru");
    await page.goto(`/destinations/${id}`);
    await panel.getByRole("tab", { name: "Тест" }).tap();
    await expect(section.getByRole("heading", { name: "Пошаговый тест" })).toBeVisible();
    await expect(section.getByLabel("Уровень важности")).toHaveValue("");
    await section.getByRole("button", { name: "Начать", exact: true }).tap();
    await expect(titles).toHaveText(["Создан: Отправлено"]);
    await expect(steps.first().getByTestId("test-run-would-mention")).toHaveText(
      "Упомянул бы: никого",
    );
    await expect(section.getByTestId("test-run-presses-count")).toHaveText(
      "До Muster дошло 1 нажатие.",
    );
    await section.getByRole("button", { name: "Дальше: Новый алерт" }).tap();
    await expect(titles).toHaveText(["Создан: Отправлено", "Новый алерт: Отправлено"]);
    await expect(section.getByRole("button", { name: "Дальше: Подтверждение" })).toBeVisible();
    await isBelow(steps.nth(0), steps.nth(1));
    await expect(section.locator("details[open]")).toHaveCount(0);
    await expectNoHorizontalScroll(page);
    await shot(page, "s237-phone-ru-360");
    await section.getByRole("button", { name: "Завершить тест" }).tap();
    await expect(section.getByTestId("test-run-ended")).toHaveText(
      "Тест завершён. Его тестовые сообщения остаются в месте доставки.",
    );
    await expectNoHorizontalScroll(page);
  } finally {
    await adminLanguage("en");
    const cleanup = await adminApi();
    try {
      await removeNamed(cleanup, "/api/v1/destinations", name, "?limit=500");
    } finally {
      await cleanup.dispose();
    }
  }
  expect(csp).toEqual([]);
});

/** Deletes the Escalation chain named name, whatever an earlier run left; the Routes naming it go before. */
async function removeChainNamed(admin: Api, name: string): Promise<void> {
  const list = await admin.call<{ items: { id: string; name: string; etag: string }[] }>(
    "GET",
    "/api/v1/escalation-chains?limit=500",
  );
  for (const chain of list.items.filter((c) => c.name === name)) {
    await admin.call("DELETE", `/api/v1/escalation-chains/${chain.id}`, undefined, {
      "If-Match": chain.etag,
    });
  }
}

// The Escalation chains of a Destination at 360 × 740 (C-42.FR-11, C-42.AC-9): the source, the Severity level, "All
// chains", "Start from" and "Play" reachable by touch, the timeline a list of moments one under the other with a
// long chain name wrapped, and no horizontal scrolling, in English and in Russian with the Russian plurals. The chain
// Pages everyone in the chat and repeats twice, so it needs no person, Schedule or Account link.
test("the Escalation chains of a Destination fit 360 px with the timeline as a list, in English and in Russian", async ({
  page,
}) => {
  test.setTimeout(120_000);
  const csp = watchCsp(page);
  const name = "s238-phone";
  const chain = "s238-phone-chain-that-pages-everyone-in-the-chat-again-and-again";
  let id = "";
  const admin = await adminApi();
  try {
    await removeRoute(admin, name);
    await removeChainNamed(admin, chain);
    await removeNamed(admin, "/api/v1/destinations", name, "?limit=500");
    const created = await admin.call<{ destination: { id: string } }>(
      "POST",
      "/api/v1/destinations",
      {
        type: "mattermost",
        name,
        connection_id: await connectionNamed(admin, "Example Mattermost"),
        team_id: "team-dev",
        channel_id: "ch-alerts",
        limiter: { limit: 200, per_seconds: 1 },
      },
    );
    id = created.destination.id;
    const steps = [
      { kind: "page_team", everyone: "here" },
      { kind: "wait", wait_seconds: 600 },
      { kind: "repeat", repeat_from: 1, repeat_times: 2 },
    ];
    const made = await admin.call<{ id: string }>("POST", "/api/v1/escalation-chains", {
      name: chain,
      owning_team_id: null,
      steps,
    });
    const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
      "GET",
      "/api/v1/route-profiles",
    );
    await admin.call("POST", "/api/v1/routes", {
      name,
      matchers: [{ label: "team", op: "=", value: name }],
      group_key: ["alertname"],
      destination_ids: [id],
      chain_entries: [{ chain_id: made.id }],
      policy: profiles.items.find((p) => p.id === "paging")?.policy,
    });
  } finally {
    await admin.dispose();
  }
  const panel = page.getByTestId("destination-test-preview");
  const section = page.getByTestId("destination-chain-play");
  const moments = section.getByTestId("chain-play-moment");
  try {
    await signInAdmin(page);
    await page.goto(`/destinations/${id}`);
    await panel.getByRole("tab", { name: "Test" }).tap();
    await expect(panel.getByLabel("Based on")).toBeVisible();
    await section.getByLabel("Severity level").selectOption("critical");
    await expect(section.getByTestId("chain-play-offer-name")).toHaveText([
      `${chain} · Route ${name}`,
    ]);
    // Every control is reachable by touch.
    const all = section.getByLabel("All chains");
    await all.tap();
    await expect(all).not.toBeChecked();
    await expect(section.getByRole("button", { name: "Play", exact: true })).toBeDisabled();
    await all.tap();
    await expect(all).toBeChecked();
    await section.getByRole("radio", { name: "A date and time" }).tap();
    await section.getByLabel("Date and time of the start").fill("2026-12-12T03:00");
    await section.getByRole("radio", { name: "Now" }).tap();
    await section.getByRole("button", { name: "Play", exact: true }).tap();
    await expect(moments).toHaveCount(2);
    await expect(moments.nth(0).getByTestId("chain-play-entry")).toHaveText([
      `${chain} · Step 1 · would Page everyone in the chat (@here) in the Threads of ${name}`,
    ]);
    await expect(moments.nth(1).getByTestId("chain-play-entry")).toHaveText([
      `${chain} · Step 3 · repeats: 2 more passes after the first, folded into this line`,
    ]);
    await expect(section.getByTestId("chain-play-unclaimed-text")).toHaveText(
      "the chain has run out: Unclaimed",
    );
    // A list: each moment under the one before, Unclaimed last.
    await isBelow(moments.nth(0), moments.nth(1));
    await isBelow(moments.nth(1), section.getByTestId("chain-play-unclaimed"));
    await expectNoHorizontalScroll(page);
    await shot(page, "s238-phone-360");

    await adminLanguage("ru");
    await page.goto(`/destinations/${id}`);
    await panel.getByRole("tab", { name: "Тест" }).tap();
    await expect(section.getByRole("heading", { name: "Цепочки эскалации" })).toBeVisible();
    await expect(section.getByLabel("Все цепочки")).toBeChecked();
    await expect(section.getByRole("group", { name: "Начиная с" })).toBeVisible();
    await expect(section.getByRole("radio", { name: "Сейчас" })).toBeChecked();
    await section.getByRole("button", { name: "Проиграть", exact: true }).tap();
    await expect(moments).toHaveCount(2);
    await expect(section.getByTestId("chain-play-played")).toContainText("· 2 момента");
    await expect(moments.nth(0).getByTestId("chain-play-entry")).toHaveText([
      `${chain} · Шаг 1 · вызвал бы всех в чате (@here) в тредах ${name}`,
    ]);
    await expect(moments.nth(1).getByTestId("chain-play-entry")).toHaveText([
      `${chain} · Шаг 3 · повторяет: ещё 2 прохода после первого, свёрнуты в эту строку`,
    ]);
    await expect(section.getByTestId("chain-play-unclaimed-text")).toHaveText(
      "цепочка закончилась: не взята в работу",
    );
    await isBelow(moments.nth(0), moments.nth(1));
    await expectNoHorizontalScroll(page);
    await shot(page, "s238-phone-ru-360");
  } finally {
    await adminLanguage("en");
    const cleanup = await adminApi();
    try {
      await removeRoute(cleanup, name);
      await removeChainNamed(cleanup, chain);
      await removeNamed(cleanup, "/api/v1/destinations", name, "?limit=500");
    } finally {
      await cleanup.dispose();
    }
  }
  expect(csp).toEqual([]);
});

/** The width of a box on the screen, at most the viewport's (C-09.FR-24). */
async function fitsWidth(locator: Locator): Promise<void> {
  const box = await locator.boundingBox();
  expect(box).not.toBeNull();
  expect((box?.x ?? 0) + (box?.width ?? 0)).toBeLessThanOrEqual(360 + SUBPIXEL);
  expect(box?.x ?? -1).toBeGreaterThanOrEqual(-SUBPIXEL);
}

// Verification step 9 of the story of the Attach pages (C-37.AC-12): steps 2 to 5 at 360 px, in English with one pair of
// Alert Groups and in Russian with another, each a critical one on payments attached to a warning one on databases.
test("Attach and Detach fit 360 px: the dialog, the notice, the section, the list with its mark and filter and the bulk bar, in English and in Russian", async ({
  page,
}) => {
  test.setTimeout(240_000);
  const csp = watchCsp(page);
  const run = Math.random().toString(36).slice(2, 7);
  const names = {
    main: `PostgresPrimaryDown${run}`,
    attached: `CheckoutLatencyHigh${run}`,
    mainRu: `PostgresReplicaDown${run}`,
    attachedRu: `PaymentsErrorRate${run}`,
  };
  const seeded = await seedAttach("atp", [
    { name: names.main, route: "db", severity: "warning" },
    { name: names.attached, route: "pay", severity: "critical" },
    { name: names.mainRu, route: "db", severity: "warning" },
    { name: names.attachedRu, route: "pay", severity: "critical" },
  ]);
  const of = (name: string) => {
    const found = seeded[name];
    expect(found, name).toBeDefined();
    return found ?? { id: "", number: 0, title: "" };
  };
  const row = (name: string) => page.getByTestId("alert-group-row").filter({ hasText: name });

  /** Steps 2 to 4 and the list of step 5 in the language of the profile, with the texts of that language. */
  const walk = async (
    main: SeededGroup,
    attached: SeededGroup,
    texts: {
      attach: string;
      acknowledge: string;
      title: string;
      search: string;
      submit: string;
      warning: string;
      notice: string;
      detach: string;
      section: string;
      count: string;
      filter: string;
      only: string;
      filters: string;
      done: string;
    },
    lang: "en" | "ru",
  ) => {
    await page.goto(`/alert-groups/${attached.id}`);
    await page.getByRole("button", { name: texts.attach }).tap();
    const dialog = page.getByRole("dialog", { name: texts.title });
    await expect(dialog).toBeVisible();
    await fitsWidth(dialog);
    await dialog.getByLabel(texts.search).fill(String(main.number));
    // The search by the number offers that Alert Group alone.
    await expect(dialog.getByRole("radio")).toHaveCount(1);
    await dialog.getByRole("radio", { name: new RegExp(`#${main.number} ${main.title}`) }).check();
    await expect(dialog.getByTestId("attach-critical-warning")).toHaveText(texts.warning);
    await expectNoHorizontalScroll(page);
    await shot(page, `attach-dialog-${lang}-360`);
    await dialog.getByRole("button", { name: texts.submit, exact: true }).tap();
    await expect(dialog).toHaveCount(0);

    const notice = page.getByTestId("notice-attached");
    await expect(notice.getByTestId("notice-attached-text")).toHaveText(texts.notice);
    await expect(notice.getByRole("button", { name: texts.detach })).toBeVisible();
    await fitsWidth(notice);
    await expectNoHorizontalScroll(page);
    await shot(page, `attach-notice-${lang}-360`);

    await page.goto(`/alert-groups/${main.id}`);
    const section = page.getByTestId("attached-alert-groups");
    await expect(section.getByRole("heading", { name: texts.section })).toBeVisible();
    await expect(section.getByTestId("attached-alert-group")).toHaveCount(1);
    await expect(page.getByTestId("alert-group-header").getByTestId("attached-count")).toHaveText(
      texts.count,
    );
    await expect(
      page.getByTestId("attached-alerts").getByRole("heading", {
        name: `#${attached.number} ${attached.title}`,
      }),
    ).toBeVisible();
    await fitsWidth(section);
    await expectNoHorizontalScroll(page);
    await shot(page, `attach-main-${lang}-360`);

    await page.goto(`/alert-groups?attached=only&q=${run}`);
    await expect(row(attached.title).getByTestId("attached-mark")).toHaveText(`→ #${main.number}`);
    await expect(row(main.title)).toHaveCount(0);
    await expectNoHorizontalScroll(page);
    await shot(page, `attach-list-${lang}-360`);
    await page.getByTestId("filters-button").tap();
    const sheet = page.getByRole("dialog", { name: texts.filters });
    await expect(sheet.getByLabel(texts.filter, { exact: true })).toHaveValue("only");
    await expect(
      sheet.getByLabel(texts.filter, { exact: true }).locator("option:checked"),
    ).toHaveText(texts.only);
    await expectNoHorizontalScroll(page);
    await sheet.getByRole("button", { name: texts.done }).tap();
    await expect(sheet).toHaveCount(0);

    // Step 7 at 360 px: "Detach" in the notice brings the commands back.
    await page.goto(`/alert-groups/${attached.id}`);
    await page.getByTestId("notice-attached").getByRole("button", { name: texts.detach }).tap();
    await expect(page.getByTestId("notice-attached")).toHaveCount(0);
    const bar = page.getByTestId("command-buttons");
    await expect(bar.getByRole("button", { name: texts.attach })).toBeVisible();
    await expect(bar.getByRole("button", { name: texts.acknowledge })).toBeVisible();
    await fitsWidth(bar);
    await expectNoHorizontalScroll(page);
    await shot(page, `attach-detached-${lang}-360`);
  };

  try {
    await signInAdmin(page);
    const main = of(names.main);
    const attached = of(names.attached);
    await walk(
      main,
      attached,
      {
        attach: "Attach to #…",
        acknowledge: "Acknowledge",
        title: `Attach #${attached.number} to the main Alert Group`,
        search: "Number or title",
        submit: "Attach",
        warning: `#${attached.number} is critical and #${main.number} is not: its Escalation chains for critical stop.`,
        notice: `This Alert Group is attached to #${main.number} and follows its status.`,
        detach: "Detach",
        section: "Attached Alert Groups",
        count: "1 attached",
        filter: "Attached",
        only: "Only attached",
        filters: "Filters",
        done: "Show Alert Groups",
      },
      "en",
    );

    // The bulk bar with "Attach to #…" fits too.
    await page.goto(`/alert-groups?q=${run}`);
    await page.getByTestId("select-button").tap();
    await page
      .getByRole("checkbox", { name: `Select #${of(names.attachedRu).number}`, exact: true })
      .check();
    const bar = page.getByTestId("bulk-bar");
    await expect(bar.getByRole("button", { name: "Attach to #…" })).toBeVisible();
    await fitsWidth(bar);
    await expectNoHorizontalScroll(page);
    await shot(page, "attach-bulk-bar-en-360");

    await adminLanguage("ru");
    const mainRu = of(names.mainRu);
    const attachedRu = of(names.attachedRu);
    await walk(
      mainRu,
      attachedRu,
      {
        attach: "Присоединить к #…",
        acknowledge: "Подтвердить",
        title: `Присоединить #${attachedRu.number} к основной группе алертов`,
        search: "Номер или заголовок",
        submit: "Присоединить",
        warning: `#${attachedRu.number} критическая, а #${mainRu.number} нет: её цепочки эскалации для критических останавливаются.`,
        notice: `Эта группа алертов присоединена к #${mainRu.number} и следует её статусу.`,
        detach: "Отсоединить",
        section: "Присоединённые группы алертов",
        count: "1 присоединённая",
        filter: "Присоединение",
        only: "Только присоединённые",
        filters: "Фильтры",
        done: "Показать группы алертов",
      },
      "ru",
    );
  } finally {
    await adminLanguage("en");
    await dropAttach("atp");
  }
  expect(csp).toEqual([]);
});

test("direct messages in the Timeline fit 360 px in English and Russian", async ({ page }) => {
  test.setTimeout(120_000);
  await withDirectPages(page, 7752, "both", async ({ group }, ru) => {
    await checkDirectTimeline(page, group, ru);
    await expectNoHorizontalScroll(page);
    await shot(page, ru ? "direct-timeline-ru-360" : "direct-timeline-en-360");
  });
});
