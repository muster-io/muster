// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The dashboard of the Home page against `muster dev`: the Verification of its story with the data of C-40.AC-1, made
// through the fake Alertmanager and the development clock as test/e2e/dashboard_statistics_test.go makes it. Two Alert
// Groups start, the clock goes 7 days and an hour on, and five more start, two of them critical; three are acknowledged
// after 2, 4 and 6 minutes and four resolved after 10, 20, 40 and 60 minutes. Every Alert carries the label scope of
// this run, which the dashboard's URL filters by, so that the Alert Groups of the other specs stay out. The page reads 5
// Alert Groups with "+150 %" against the previous 7 days, a median time to acknowledge of 4 minutes and to resolve of
// 30 minutes, and the chart 2 critical and 3 below critical; the Team, the period and "Acknowledged first by" follow the
// URL; one failing part leaves the others; "Refresh" reads each part once and a hint of the live stream reads "Open
// now" alone; an empty selection says so; a Viewer reads the same; and at 360 px in Russian nothing scrolls sideways.
//
// Then "Who was Paged" and "Noisy alerts", on data of their own with the label scope of the run and an "t" after it,
// made as test/e2e/dashboard_pages_test.go and dashboard_statistics_test.go make it: the chain of the Team payments-…,
// whose Working hours are Monday to Friday 09:00 to 18:00 in Berlin, Pages Petr importantly (a Mention, a wait of 5
// minutes and a call through the demo Notification gateway), olga normally (a Mention, without an Account link) and
// the whole Team; one Alert Group at the next 11:00 of a weekday in Berlin, with Petr's Mattermost Account link, and
// one at 21:00 the same day, once the Admin removed it, advanced with the development clock. Petr reads Paged 2,
// Calls 2, Outside Working hours 2, Not reached 1, and Acknowledged first 1 once he acknowledges one; the titles of
// C-40.AC-5 read KubePodCrashLooping 3, 2, 2, then NodeDown, then DiskFull, and the link of KubePodCrashLooping opens
// the list with exactly its 3 Alert Groups. These tests run last, as the clock goes at most 3 days and 10 hours on,
// which keeps the whole file well within the 14 days of retention.stored_snapshots.

import { TZDate } from "@date-fns/tz";
import { type Locator, type Page, type Request, expect, test } from "@playwright/test";

import {
  APP,
  Api,
  TEAM_SPEC_PASSWORD,
  adminApi,
  advance,
  confirmContact,
  createChain,
  createRoute,
  deleteRoute,
  devClockOffset,
  dropRouting,
  ensureGateway,
  ensureLocalUser,
  ensureTeam,
  expectNoHorizontalScroll,
  fakeIntegration,
  fam,
  linkMattermost,
  notify,
  removeChains,
  removeTeamsBySlug,
  seedRouting,
  shot,
  signIn,
  signInAdmin,
  teamIdOf,
  watchCsp,
  withDirectPages,
} from "./support";

test.describe.configure({ mode: "serial" });

const RUN = Math.random().toString(36).slice(2, 7);
const SCOPE = `dash${RUN}`;
const MATCHER = `scope="${SCOPE}"`;
const RECEIVER = `dash-${RUN}`;
const PREVIOUS_GROUP = `dash-prev-${RUN}`;
const CURRENT_GROUP = `dash-cur-${RUN}`;
const PAYMENTS = `payments-${SCOPE}`;
const VIEWER = "dash-viewer";
const DAY = 24 * 3600;

/** The Alerts, each its own Alert Group; p1 and p2 start 7 days before the others. */
const ALERTS: Record<string, { group: string; labels: Record<string, string> }> = {
  p1: { group: PREVIOUS_GROUP, labels: { alertname: `PrevOne${RUN}`, severity: "warning" } },
  p2: { group: PREVIOUS_GROUP, labels: { alertname: `PrevTwo${RUN}`, severity: "critical" } },
  d1: { group: CURRENT_GROUP, labels: { alertname: `DashOne${RUN}`, severity: "critical" } },
  d2: { group: CURRENT_GROUP, labels: { alertname: `DashTwo${RUN}`, severity: "critical" } },
  d3: { group: CURRENT_GROUP, labels: { alertname: `DashThree${RUN}`, severity: "warning" } },
  d4: { group: CURRENT_GROUP, labels: { alertname: `DashFour${RUN}`, severity: "warning" } },
  d5: { group: CURRENT_GROUP, labels: { alertname: `DashFive${RUN}`, severity: "info" } },
};
/** The Alerts of the Team payments, by its Team label. */
const IN_PAYMENTS = new Set(["p1", "d1", "d2"]);

let integrationId = "";
let routeId = "";
let teamId = "";
const ids: Record<string, string> = {};

function labelsOf(key: string): Record<string, string> {
  const alert = ALERTS[key];
  expect(alert, key).toBeDefined();
  return {
    ...alert?.labels,
    scope: SCOPE,
    ...(IN_PAYMENTS.has(key) ? { team: PAYMENTS } : {}),
  };
}

async function fire(group: string, keys: string[]): Promise<void> {
  for (const key of keys) {
    await fam("PUT", `/groups/${group}/alerts/${key}`, { labels: labelsOf(key) });
  }
  await notify(integrationId, group, { reason: "new alerts" });
}

async function resolve(key: string): Promise<void> {
  await fam("PUT", `/groups/${CURRENT_GROUP}/alerts/${key}`, {
    labels: labelsOf(key),
    status: "resolved",
  });
  await notify(integrationId, CURRENT_GROUP, { reason: "some alerts resolved" });
}

/** The id of the Alert Group of an Alert, through the list searched by its label. */
async function groupOf(key: string): Promise<string> {
  const admin = await adminApi();
  try {
    let id = "";
    const name = labelsOf(key).alertname ?? "";
    await expect
      .poll(async () => {
        const list = await admin.call<{ items: { id: string; title: string }[] }>(
          "GET",
          `/api/v1/alert-groups?status=firing&status=acknowledged&status=snoozed&status=resolved&label=${encodeURIComponent(`alertname="${name}"`)}`,
        );
        id = list.items[0]?.id ?? "";
        return id;
      })
      .not.toBe("");
    return id;
  } finally {
    await admin.dispose();
  }
}

test.beforeAll(async () => {
  test.setTimeout(240_000);
  const admin = await adminApi();
  try {
    await ensureLocalUser(admin, VIEWER, "viewer");
    teamId = await ensureTeam(admin, PAYMENTS);
  } finally {
    await admin.dispose();
  }
  integrationId = await fakeIntegration(RECEIVER);
  routeId = await createRoute(`dash-${RUN}`, SCOPE, ["alertname"], "paging", "scope");
  for (const group of [PREVIOUS_GROUP, CURRENT_GROUP]) {
    await fam("PUT", `/groups/${group}`, { receiver: RECEIVER, route: "{}", labels: {} });
  }
  await fire(PREVIOUS_GROUP, ["p1", "p2"]);
  await advance(7 * DAY + 3600);
  await fire(CURRENT_GROUP, ["d1", "d2", "d3", "d4", "d5"]);
  for (const key of Object.keys(ALERTS)) {
    ids[key] = await groupOf(key);
  }
  // Acknowledged after 2, 4 and 6 minutes, by the Admin; resolved after 10, 20, 40 and 60 minutes.
  const admin2 = await adminApi();
  try {
    for (const key of ["d1", "d2", "d3"]) {
      await advance(120);
      await admin2.call("POST", `/api/v1/alert-groups/${ids[key]}/acknowledge`);
    }
  } finally {
    await admin2.dispose();
  }
  for (const [key, seconds] of [
    ["d1", 240],
    ["d2", 600],
    ["d3", 1200],
    ["d4", 1200],
  ] as const) {
    await advance(seconds);
    await resolve(key);
  }
});

test.afterAll(async () => {
  if (routeId !== "") {
    await deleteRoute(routeId);
  }
  const admin = await adminApi();
  try {
    await removeTeamsBySlug(admin, [PAYMENTS]);
  } finally {
    await admin.dispose();
  }
});

/** The Home page filtered by the label of this run, with more of the dashboard's search. */
function home(extra = ""): string {
  return `/?label=${encodeURIComponent(MATCHER)}${extra}`;
}

const dashboard = (page: Page) => page.getByTestId("home-dashboard");
const figure = (page: Page, name: string) => dashboard(page).getByTestId(`figure-${name}`);
const openNow = (page: Page, kind: string) =>
  dashboard(page).getByTestId(`open-now-${kind}`).getByTestId("open-now-count");

/** A time as the page shows it below an hour, such as "4 min". */
function minutes(seconds: number | null | undefined): string {
  return seconds === null || seconds === undefined ? "—" : `${Math.round(seconds / 60)} min`;
}

interface Item {
  alert_group_count: number;
  time_to_acknowledge: { median_seconds?: number | null; p95_seconds?: number | null };
  time_to_resolve: { median_seconds?: number | null; p95_seconds?: number | null };
}

interface Counts {
  firing: number;
  acknowledged: number;
  snoozed: number;
}

/** What the API answers for the same view, the oracle of the page. */
async function oracle(query: string): Promise<{ item: Item; open: Counts; unclaimed: Counts }> {
  const admin = await adminApi();
  try {
    const label = `label=${encodeURIComponent(MATCHER)}`;
    const stats = await admin.call<{ items: Item[] }>(
      "GET",
      `/api/v1/alert-group-statistics?group_by=all&time_zone=Europe%2FBerlin&${label}${query}`,
    );
    const open = await admin.call<Counts>("GET", `/api/v1/alert-group-counts?${label}`);
    const unclaimed = await admin.call<Counts>(
      "GET",
      `/api/v1/alert-group-counts?${label}&unclaimed=true`,
    );
    const [item] = stats.items;
    if (item === undefined) {
      throw new Error("group_by=all answered no item");
    }
    return { item, open, unclaimed };
  } finally {
    await admin.dispose();
  }
}

/** Finishes the transitions a change of the theme starts, so that a screenshot shows the colours they end on. */
async function settle(page: Page): Promise<void> {
  await page.evaluate(() => {
    for (const animation of document.getAnimations()) {
      animation.finish();
    }
  });
}

/** Whether a URL is a read of the statistics. */
function statistics(url: URL): boolean {
  return url.pathname === "/api/v1/alert-group-statistics";
}

/** Counts the reads of the statistics, of the counts and of the two tables that the page sends. */
function watchReads(page: Page): { statistics: Request[]; counts: Request[]; tables: Request[] } {
  const reads = { statistics: [] as Request[], counts: [] as Request[], tables: [] as Request[] };
  page.on("request", (request) => {
    const path = new URL(request.url()).pathname;
    if (path === "/api/v1/alert-group-statistics") {
      reads.statistics.push(request);
    } else if (path === "/api/v1/alert-group-counts") {
      reads.counts.push(request);
    } else if (path === "/api/v1/page-statistics" || path === "/api/v1/alert-title-statistics") {
      reads.tables.push(request);
    }
  });
  return reads;
}

test("the Admin reads the dashboard after I am an Assignee and On call now, with the figures and the chart of C-40.AC-1", async ({
  page,
}) => {
  const csp = watchCsp(page);
  const api = await oracle("");
  expect(api.item.alert_group_count).toBe(5);
  await signInAdmin(page);
  await page.goto(home());

  // 1. The sections in their places, then the dashboard on the last 7 days.
  await expect(dashboard(page).getByRole("heading", { name: "Dashboard", level: 2 })).toBeVisible();
  const headings = await page.getByRole("heading", { level: 2 }).allTextContents();
  const assignee = headings.indexOf("I am an Assignee");
  const onCall = headings.indexOf("On call now");
  expect(assignee).toBeGreaterThanOrEqual(0);
  expect(onCall).toBeGreaterThan(assignee);
  expect(headings.indexOf("Dashboard")).toBeGreaterThan(onCall);
  const controls = dashboard(page).getByRole("group", {
    name: "Period and filters of the dashboard",
  });
  await expect(controls.getByLabel("Period")).toHaveValue("7d");
  await expect(controls.getByLabel("Period").locator("option:checked")).toHaveText("Last 7 days");
  await expect(controls.getByRole("button", { name: "Filters (1)" })).toBeVisible();
  await expect(controls.getByRole("button", { name: "Refresh" })).toBeVisible();
  await expect(controls.getByRole("link", { name: "Open in Statistics" })).toBeVisible();

  const groups = figure(page, "alert-groups");
  await expect(groups.getByRole("heading", { name: "Alert Groups" })).toBeVisible();
  await expect(groups.getByTestId("figure-value")).toHaveText("5");
  await expect(groups.getByTestId("figure-change")).toHaveText("+150 % vs the previous 7 days");
  const ack = figure(page, "time-to-acknowledge");
  await expect(ack.getByTestId("figure-value")).toHaveText("4 min");
  await expect(ack.getByTestId("figure-value")).toHaveText(
    minutes(api.item.time_to_acknowledge.median_seconds),
  );
  await expect(ack.getByText("95th percentile")).toBeVisible();
  await expect(ack.getByTestId("figure-p95")).toHaveText(
    minutes(api.item.time_to_acknowledge.p95_seconds),
  );
  const resolved = figure(page, "time-to-resolve");
  await expect(resolved.getByTestId("figure-value")).toHaveText("30 min");
  await expect(resolved.getByTestId("figure-p95")).toHaveText(
    minutes(api.item.time_to_resolve.p95_seconds),
  );
  await expect(openNow(page, "firing")).toHaveText(String(api.open.firing));
  await expect(openNow(page, "acknowledged")).toHaveText(String(api.open.acknowledged));
  await expect(openNow(page, "snoozed")).toHaveText(String(api.open.snoozed));
  await expect(openNow(page, "unclaimed")).toHaveText(
    String(api.unclaimed.firing + api.unclaimed.acknowledged + api.unclaimed.snoozed),
  );
  for (const hint of [
    "Started in the period.",
    "From the start to the first acknowledgement, over the Alert Groups acknowledged at least once.",
    "From the start to the resolve, over the resolved Alert Groups.",
    "Open Alert Groups that match the filters now, whatever the period.",
  ]) {
    await expect(dashboard(page).getByText(hint)).toBeVisible();
  }

  // 2. The chart: 2 critical and 3 below critical on their day, with its table as its text alternative.
  const chart = dashboard(page).getByTestId("dashboard-chart-part");
  await expect(chart.getByRole("heading", { name: "Volume and times per day" })).toBeVisible();
  await expect(chart.getByTestId("dashboard-chart-summary")).toHaveText(
    "5 Alert Groups: 2 critical, 3 below critical",
  );
  const table = chart.getByRole("table", { name: "Alert Groups per day of start" });
  await expect(table.getByTestId("dashboard-chart-row")).toHaveCount(8);
  const busy = table.getByTestId("dashboard-chart-row").filter({
    has: page.getByTestId("chart-total").getByText("5", { exact: true }),
  });
  await expect(busy).toHaveCount(1);
  await expect(busy.getByTestId("chart-critical")).toHaveText("2");
  await expect(busy.getByTestId("chart-below")).toHaveText("3");
  await expect(busy.getByTestId("chart-ack")).toHaveText("4 min");
  await expect(busy.getByTestId("chart-resolve")).toHaveText("30 min");
  expect(await busy.getByTestId("bar-critical").getAttribute("width")).toBe("40");
  expect(await busy.getByTestId("bar-below").getAttribute("width")).toBe("60");
  expect(await chart.locator("[style]").count()).toBe(0);
  await shot(page, "home-dashboard");
  await page.emulateMedia({ colorScheme: "dark" });
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await settle(page);
  await shot(page, "home-dashboard-dark");
  await page.emulateMedia({ colorScheme: "light" });
  expect(csp).toEqual([]);
});

test("the Team and the period follow the URL and Open in Statistics; Acknowledged first by leaves Open now alone", async ({
  page,
}) => {
  const csp = watchCsp(page);
  await signInAdmin(page);
  await page.goto(home());
  await expect(figure(page, "alert-groups").getByTestId("figure-value")).toHaveText("5");
  const before = {
    groups: "5",
    ack: "4 min",
    resolve: "30 min",
    firing: (await openNow(page, "firing").textContent()) ?? "",
  };

  // 3. The Team payments and the last 30 days: every figure changes, and the URL carries both.
  await dashboard(page).getByLabel("Period", { exact: true }).selectOption("30d");
  await expect(page).toHaveURL(/period=30d/);
  // A view with a filter opens with the panel of the filters open.
  await expect(dashboard(page).getByRole("button", { name: "Filters (1)" })).toHaveAttribute(
    "aria-expanded",
    "true",
  );
  await dashboard(page).getByLabel("Team", { exact: true }).selectOption({ label: PAYMENTS });
  await expect.poll(() => new URL(page.url()).searchParams.get("team")).toBe(teamId);
  await expect(figure(page, "alert-groups").getByTestId("figure-value")).toHaveText("3");
  await expect(figure(page, "time-to-acknowledge").getByTestId("figure-value")).toHaveText("3 min");
  await expect(figure(page, "time-to-resolve").getByTestId("figure-value")).not.toHaveText(
    before.resolve,
  );
  await expect(openNow(page, "firing")).not.toHaveText(before.firing);
  const api = await oracle(
    `&team=${teamId}&from=${encodeURIComponent(new Date(Date.now() - 30 * DAY * 1000).toISOString())}`,
  );
  await expect(figure(page, "alert-groups").getByTestId("figure-value")).toHaveText(
    String(api.item.alert_group_count),
  );
  await expect(figure(page, "time-to-resolve").getByTestId("figure-value")).toHaveText(
    minutes(api.item.time_to_resolve.median_seconds),
  );
  const team = await (async () => {
    const admin = await adminApi();
    try {
      return await admin.call<Counts>(
        "GET",
        `/api/v1/alert-group-counts?label=${encodeURIComponent(MATCHER)}&team=${teamId}`,
      );
    } finally {
      await admin.dispose();
    }
  })();
  await expect(openNow(page, "firing")).toHaveText(String(team.firing));
  await shot(page, "home-dashboard-team");

  // "Acknowledged first by" Me: the statistics follow it, "Open now" keeps its numbers and its links do not carry it.
  const firing = (await openNow(page, "firing").textContent()) ?? "";
  await dashboard(page).getByLabel("Acknowledged first by").selectOption("me");
  await expect(page).toHaveURL(/first_acknowledged_by=me/);
  await expect(dashboard(page).getByTestId("first-acknowledged-by-hint")).toHaveText(
    "Not applied to Open now and the links to the Alert Group list.",
  );
  await expect(figure(page, "alert-groups").getByTestId("figure-value")).toHaveText("2");
  await expect(openNow(page, "firing")).toHaveText(firing);
  for (const kind of ["firing", "acknowledged", "snoozed", "unclaimed"]) {
    const href = (await dashboard(page).getByTestId(`open-now-${kind}`).getAttribute("href")) ?? "";
    expect(href).not.toContain("first_acknowledged_by");
    expect(href).not.toContain("period");
    expect(href).toContain(teamId);
  }

  // Open in Statistics: the same period and filters on the statistics page.
  await dashboard(page).getByRole("link", { name: "Open in Statistics" }).click();
  await expect(page).toHaveURL(/\/statistics\?/);
  const url = new URL(page.url());
  expect(url.searchParams.get("period")).toBe("30d");
  expect(url.searchParams.get("team")).toBe(teamId);
  expect(url.searchParams.get("first_acknowledged_by")).toBe("me");
  expect(url.searchParams.get("label")).toContain(SCOPE);
  await expect(page.getByRole("heading", { name: "Statistics", level: 1 })).toBeVisible();
  await expect(page.getByLabel("Period", { exact: true })).toHaveValue("30d");

  // The bare address again: the last 7 days without filters, remembered nowhere.
  await page.goto("/");
  await expect(dashboard(page).getByLabel("Period", { exact: true })).toHaveValue("7d");
  await expect(dashboard(page).getByRole("button", { name: "Filters", exact: true })).toBeVisible();
  expect(new URL(page.url()).search).toBe("");
  expect(csp).toEqual([]);
});

test("Open now opens the Alert Group list on its tab with the dashboard's filters", async ({
  page,
}) => {
  await signInAdmin(page);
  await page.goto(home(`&team=${teamId}`));
  await expect(figure(page, "alert-groups").getByTestId("figure-value")).toHaveText("2");
  const firing = Number(await openNow(page, "firing").textContent());

  // 4. Firing: the list on the Firing tab, with the label and the Team: the firing Alert Groups of payments only.
  await dashboard(page).getByTestId("open-now-firing").click();
  await expect(page).toHaveURL(/\/alert-groups\?/);
  const url = new URL(page.url());
  expect(url.searchParams.get("tab")).toBe("firing");
  expect(url.searchParams.get("team")).toBe(teamId);
  expect(url.searchParams.get("label")).toContain(SCOPE);
  await expect(page.getByRole("tab", { name: /^Firing/ })).toHaveAttribute("aria-selected", "true");
  const rows = page
    .getByRole("table", { name: "Alert Groups" })
    .getByRole("row")
    .filter({ has: page.getByRole("link", { name: /^#\d+$/ }) });
  await expect(rows).toHaveCount(firing);
  // PrevOne is the one Alert Group of payments that can still fire; DashFive fires outside payments.
  await expect(rows.filter({ hasText: `PrevOne${RUN}` })).toHaveCount(firing);
  await expect(rows.filter({ hasText: `DashFive${RUN}` })).toHaveCount(0);
});

test("a failing part shows its error and Try again, and Refresh reads each part once", async ({
  page,
}) => {
  const csp = watchCsp(page);
  await signInAdmin(page);

  // 5. The read of the previous period answers 500: the figures say so, the chart and Open now show their numbers.
  await page.route(statistics, async (route) => {
    if (new URL(route.request().url()).searchParams.has("to")) {
      await route.fulfill({
        status: 500,
        contentType: "application/problem+json",
        body: JSON.stringify({ type: "about:blank", title: "Internal Server Error", status: 500 }),
      });
      return;
    }
    await route.continue();
  });
  await page.goto(home());
  const groups = figure(page, "alert-groups");
  await expect(groups.getByTestId("dashboard-part-error")).toBeVisible({ timeout: 20_000 });
  await expect(groups.getByRole("button", { name: "Try again" })).toBeVisible();
  await expect(dashboard(page).getByTestId("dashboard-chart-summary")).toHaveText(
    "5 Alert Groups: 2 critical, 3 below critical",
  );
  await expect(openNow(page, "firing")).toHaveText(/^\d+$/);
  await shot(page, "home-dashboard-error");
  await page.unroute(statistics);
  await groups.getByRole("button", { name: "Try again" }).click();
  await expect(groups.getByTestId("figure-value")).toHaveText("5");
  await expect(groups.getByTestId("figure-change")).toHaveText("+150 % vs the previous 7 days");

  // Refresh: the period and the period before it once, the two counts once, the two tables once.
  const reads = watchReads(page);
  await dashboard(page).getByRole("button", { name: "Refresh" }).click();
  await expect.poll(() => reads.statistics.length).toBe(2);
  await expect.poll(() => reads.counts.length).toBe(2);
  await expect.poll(() => reads.tables.length).toBe(2);
  await page.waitForTimeout(1000);
  expect(reads.tables.map((r) => new URL(r.url()).pathname).toSorted()).toEqual([
    "/api/v1/alert-title-statistics",
    "/api/v1/page-statistics",
  ]);
  expect(reads.statistics.map((r) => new URL(r.url()).searchParams.has("to"))).toEqual([
    false,
    true,
  ]);
  expect(
    reads.counts.map((r) => new URL(r.url()).searchParams.get("unclaimed") ?? "-").toSorted(),
  ).toEqual(["-", "true"]);

  // The read of the period itself answers 500 on Refresh: the figures and the chart, which read it, say so; Open now
  // keeps its numbers; Try again brings them back.
  await page.route(statistics, async (route) => {
    await route.fulfill({
      status: 500,
      contentType: "application/problem+json",
      body: JSON.stringify({ type: "about:blank", title: "Internal Server Error", status: 500 }),
    });
  });
  await dashboard(page).getByRole("button", { name: "Refresh" }).click();
  const chart = dashboard(page).getByTestId("dashboard-chart-part");
  await expect(chart.getByTestId("dashboard-part-error")).toBeVisible({ timeout: 20_000 });
  for (const name of ["alert-groups", "time-to-acknowledge", "time-to-resolve"]) {
    await expect(figure(page, name).getByTestId("dashboard-part-error")).toBeVisible();
  }
  await expect(openNow(page, "firing")).toHaveText(/^\d+$/);
  await expect(figure(page, "open-now").getByTestId("dashboard-part-error")).toHaveCount(0);
  await page.unroute(statistics);
  await chart.getByRole("button", { name: "Try again" }).click();
  await expect(chart.getByTestId("dashboard-chart-summary")).toHaveText(
    "5 Alert Groups: 2 critical, 3 below critical",
  );
  await expect(groups.getByTestId("figure-value")).toHaveText("5");
  expect(csp).toEqual([]);
});

test("an empty selection says so, a Viewer reads the same dashboard, and a token without alert-groups:read reads nothing", async ({
  page,
}) => {
  // 6. No Alert Group matches: "No Alert Groups started in this period." and "—", never 0 minutes.
  await signInAdmin(page);
  await page.goto(`/?label=${encodeURIComponent(`scope="${SCOPE}-none"`)}`);
  await expect(figure(page, "alert-groups").getByTestId("dashboard-empty")).toHaveText(
    "No Alert Groups started in this period.",
  );
  await expect(figure(page, "alert-groups").getByTestId("figure-value")).toHaveText("0");
  for (const name of ["time-to-acknowledge", "time-to-resolve"]) {
    await expect(figure(page, name).getByTestId("figure-value")).toHaveText("—");
    await expect(figure(page, name).getByTestId("figure-p95")).toHaveText("—");
  }
  await expect(dashboard(page).getByTestId("dashboard-chart-empty")).toHaveText(
    "No Alert Groups started in this period.",
  );
  await expect(
    dashboard(page).getByTestId("paged-empty").getByText("Nobody was Paged in this period."),
  ).toBeVisible();
  await expect(dashboard(page).getByTestId("noisy-empty")).toHaveText(
    "No alert started more than one Alert Group in this period.",
  );
  await expect(dashboard(page)).not.toContainText("0 min");
  await shot(page, "home-dashboard-empty");

  // A token without alert-groups:read gets 403 from both reads of the dashboard; it is revoked after, so that the specs
  // after this one see no token of the Admin.
  const admin = await adminApi();
  try {
    const created = await admin.call<{ id: string; value: string }>(
      "POST",
      "/api/v1/me/personal-access-tokens",
      { name: `dash-${RUN}`, permissions: ["routes:read"] },
    );
    for (const path of ["alert-group-statistics?group_by=all", "alert-group-counts"]) {
      const res = await fetch(`${APP}/api/v1/${path}`, {
        headers: { Authorization: `Bearer ${created.value}` },
      });
      expect(res.status, path).toBe(403);
    }
    const tokens = await admin.call<{ items: { id: string; name: string }[] }>(
      "GET",
      "/api/v1/me/personal-access-tokens",
    );
    for (const mine of tokens.items.filter((item) => item.name === `dash-${RUN}`)) {
      await admin.call("DELETE", `/api/v1/me/personal-access-tokens/${mine.id}`);
    }
  } finally {
    await admin.dispose();
  }

  // A Viewer reads what the Admin reads.
  await page.context().clearCookies();
  await signIn(page, VIEWER, TEAM_SPEC_PASSWORD);
  await page.goto(home());
  await expect(dashboard(page).getByRole("heading", { name: "Dashboard", level: 2 })).toBeVisible();
  await expect(figure(page, "alert-groups").getByTestId("figure-value")).toHaveText("5");
  await expect(figure(page, "alert-groups").getByTestId("figure-change")).toHaveText(
    "+150 % vs the previous 7 days",
  );
  await expect(figure(page, "time-to-acknowledge").getByTestId("figure-value")).toHaveText("4 min");
  await expect(figure(page, "time-to-resolve").getByTestId("figure-value")).toHaveText("30 min");
});

test("at 360 px in Russian the figures stack, the chart scrolls inside its region and the page does not scroll sideways", async ({
  page,
}) => {
  const csp = watchCsp(page);
  await signIn(page, VIEWER, TEAM_SPEC_PASSWORD);
  await page.goto("/profile");
  await page.getByLabel("Language").selectOption("ru");
  await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
  await page.setViewportSize({ width: 360, height: 740 });
  await page.goto(home());

  // 7. The Russian texts and plurals.
  await expect(dashboard(page).getByRole("heading", { name: "Дашборд", level: 2 })).toBeVisible();
  await expect(
    dashboard(page).getByLabel("Период", { exact: true }).locator("option:checked"),
  ).toHaveText("Последние 7 дней");
  await expect(dashboard(page).getByRole("button", { name: "Обновить" })).toBeVisible();
  await expect(dashboard(page).getByRole("link", { name: "Открыть в статистике" })).toBeVisible();
  const groups = figure(page, "alert-groups");
  await expect(groups.getByRole("heading", { name: "Группы алертов" })).toBeVisible();
  await expect(groups.getByTestId("figure-value")).toHaveText("5");
  await expect(groups.getByTestId("figure-change")).toHaveText("+150 % к предыдущим 7 дням");
  await expect(figure(page, "time-to-acknowledge").getByTestId("figure-value")).toHaveText("4 мин");
  await expect(figure(page, "time-to-acknowledge").getByText("медиана")).toBeVisible();
  await expect(figure(page, "time-to-resolve").getByText("95-й перцентиль")).toBeVisible();
  await expect(
    figure(page, "time-to-resolve").getByRole("heading", { name: "Время до закрытия" }),
  ).toBeVisible();
  await expect(figure(page, "time-to-resolve").getByTestId("figure-value")).toHaveText("30 мин");
  await expect(
    figure(page, "open-now").getByRole("heading", { name: "Открыто сейчас" }),
  ).toBeVisible();
  await expect(dashboard(page).getByTestId("dashboard-chart-summary")).toHaveText(
    "5 групп алертов: 2 критические, 3 ниже критического",
  );
  await expect(
    dashboard(page).getByRole("heading", { name: "Объём и время по дням" }),
  ).toBeVisible();

  // The figures in one column, the chart scrolling inside its region, the page not sideways.
  const lefts = await Promise.all(
    ["alert-groups", "time-to-acknowledge", "time-to-resolve", "open-now"].map(
      async (name) => (await figure(page, name).boundingBox())?.x ?? -1,
    ),
  );
  expect(new Set(lefts.map(Math.round)).size).toBe(1);
  const region = dashboard(page).getByTestId("dashboard-chart-region");
  const scroll = await region.evaluate((el) => ({
    scroll: el.scrollWidth,
    client: el.clientWidth,
  }));
  expect(scroll.scroll).toBeGreaterThan(scroll.client);
  await expectNoHorizontalScroll(page);
  await shot(page, "home-dashboard-ru-360");
  await page.emulateMedia({ colorScheme: "dark" });
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await settle(page);
  await expectNoHorizontalScroll(page);
  await shot(page, "home-dashboard-ru-360-dark");
  await page.emulateMedia({ colorScheme: "light" });

  // The filters open in a sheet.
  await dashboard(page).getByRole("button", { name: "Фильтры (1)" }).click();
  const sheet = page.getByRole("dialog", { name: "Фильтры" });
  await expect(sheet.getByLabel("Команда", { exact: true })).toBeVisible();
  await expect(sheet.getByTestId("first-acknowledged-by-hint")).toHaveText(
    "Не применяется к разделу «Открыто сейчас» и к ссылкам на список групп алертов.",
  );
  await expectNoHorizontalScroll(page);
  await shot(page, "home-dashboard-ru-360-filters");
  await sheet.getByRole("button", { name: "Показать дашборд" }).click();
  await expect(sheet).toHaveCount(0);
  await page.goto("/profile");
  await page.getByLabel("Язык").selectOption("en");
  expect(csp).toEqual([]);
});

test("a hint of the live stream reads Open now again, and no other part", async ({ page }) => {
  const csp = watchCsp(page);
  await signInAdmin(page);
  await page.goto(home());
  await expect(figure(page, "alert-groups").getByTestId("figure-value")).toHaveText("5");
  await expect(page.getByTestId("live-indicator")).toBeVisible();
  const firing = Number(await openNow(page, "firing").textContent());
  const acknowledged = Number(await openNow(page, "acknowledged").textContent());
  const reads = watchReads(page);

  // 5. Acknowledging DashFive through the API sends a hint: "Open now" reads again within a moment, the rest does not.
  const admin = await adminApi();
  try {
    await admin.call("POST", `/api/v1/alert-groups/${ids.d5}/acknowledge`);
  } finally {
    await admin.dispose();
  }
  await expect(openNow(page, "firing")).toHaveText(String(firing - 1));
  await expect(openNow(page, "acknowledged")).toHaveText(String(acknowledged + 1));
  expect(reads.counts.length).toBeGreaterThanOrEqual(2);
  await page.waitForTimeout(1500);
  expect(reads.statistics).toHaveLength(0);
  // Neither "Who was Paged" nor "Noisy alerts" is read again (C-40.FR-8).
  expect(reads.tables).toHaveLength(0);
  expect(csp).toEqual([]);
});

// "Who was Paged" and "Noisy alerts".

const KEY = `dpg${RUN}`;
const TSCOPE = `${SCOPE}t`;
const TMATCHER = `scope="${TSCOPE}"`;
const RECEIVER_T = `${KEY}-routing`;
const BERLIN = "Europe/Berlin";
const PETR = `${KEY}-petr`;
const OLGA = `${KEY}-olga`;
const CONTACT = `+1226${String(Math.floor(Math.random() * 1e7)).padStart(7, "0")}`;
const TITLES_ROUTE = `${KEY}-titles`;
const WEEKDAYS = ["monday", "tuesday", "wednesday", "thursday", "friday"];

interface PageRow {
  user: { id: string; name: string; login?: string };
  paged_count: number;
  calls_count: number;
  direct_messages_count: number;
  outside_working_hours_count: number;
  not_reached_count: number;
  acknowledged_first_count: number;
}
interface TitleRow {
  title: string;
  alert_group_count: number;
  reopen_count: number;
  never_acknowledged_count: number;
  routes: { name: string }[];
}

let seed: Awaited<ReturnType<typeof seedRouting>>;
let paymentsId = "";
let petrId = "";
const made = new Set<string>();
const groupIds: Record<string, string> = {};

/** The Home page filtered by the label of these tables, with more of the dashboard's search. */
const tables = (extra = "") => `/?label=${encodeURIComponent(TMATCHER)}${extra}`;
const pagedPart = (page: Page) => dashboard(page).getByTestId("dashboard-paged-part");
const noisyPart = (page: Page) => dashboard(page).getByTestId("dashboard-noisy-part");
const pagedRow = (page: Page, login: string) =>
  pagedPart(page).getByTestId("paged-row").filter({ hasText: login });

/** A row as the page shows it: Paged, Calls, Direct messages, Outside Working hours, Not reached and Acknowledged first. */
async function shownRow(row: Locator): Promise<string> {
  const cells = [
    "paged-paged",
    "paged-calls",
    "paged-direct-messages",
    "paged-outside",
    "paged-not-reached",
    "paged-first",
  ];
  const values = await Promise.all(cells.map((id) => row.getByTestId(id).textContent()));
  return values.join("/");
}

function numbers(row: PageRow | undefined): string {
  return row === undefined
    ? ""
    : [
        row.paged_count,
        row.calls_count,
        row.direct_messages_count,
        row.outside_working_hours_count,
        row.not_reached_count,
        row.acknowledged_first_count,
      ].join("/");
}

/** What getPageStatistics answers for the label of these tables, the oracle of the table. */
async function pageStats(
  query = "",
): Promise<{ outside_working_hours_since: string | null; items: PageRow[] }> {
  const admin = await adminApi();
  try {
    return await admin.call(
      "GET",
      `/api/v1/page-statistics?label=${encodeURIComponent(TMATCHER)}${query}`,
    );
  } finally {
    await admin.dispose();
  }
}

/** What getAlertTitleStatistics answers for the label of these tables. */
async function titleStats(query = ""): Promise<TitleRow[]> {
  const admin = await adminApi();
  try {
    const read = await admin.call<{ items: TitleRow[] }>(
      "GET",
      `/api/v1/alert-title-statistics?label=${encodeURIComponent(TMATCHER)}&time_zone=Europe%2FBerlin${query}`,
    );
    return read.items;
  } finally {
    await admin.dispose();
  }
}

async function waitRow(login: string, want: string): Promise<void> {
  await expect
    .poll(async () => numbers((await pageStats()).items.find((i) => i.user.login === login)), {
      message: `${login}: ${want}`,
      timeout: 90_000,
    })
    .toBe(want);
}

/** The business clock of `muster dev` now: the real clock, which the specs share with it, plus its offset. */
async function businessNow(): Promise<Date> {
  return new Date(Date.now() + (await devClockOffset()) * 1000);
}

/** Moves the development clock forward to the instant. */
async function advanceTo(at: Date): Promise<void> {
  const seconds = Math.ceil((at.getTime() - (await businessNow()).getTime()) / 1000) + 1;
  expect(seconds).toBeGreaterThan(0);
  await advance(seconds);
}

function alertLabels(group: string, title: string, team: string, category: string) {
  return {
    alertname: title,
    category,
    cluster: group,
    severity: "warning",
    team,
    scope: TSCOPE,
  };
}

/** Fires the Alert of the fake group, its own Alert Group, and notifies; returns its id. */
async function fireAlert(
  group: string,
  alert: string,
  title: string,
  team: string,
  category: string,
): Promise<string> {
  const name = `${KEY}-${group}`;
  if (!made.has(name)) {
    // Group labels of its own give the group a groupKey of its own, so that no other group's notification leaves its
    // Alert out of a Snapshot of the same groupKey, which would resolve it as Gone.
    await fam("PUT", `/groups/${name}`, {
      receiver: RECEIVER_T,
      route: "{}",
      labels: { cluster: name },
    });
    made.add(name);
  }
  await fam("PUT", `/groups/${name}/alerts/${alert}`, {
    labels: alertLabels(name, title, team, category),
  });
  await notify(seed.integrationId, name, { reason: "new alerts" });
  const admin = await adminApi();
  try {
    let id = "";
    await expect
      .poll(async () => {
        const list = await admin.call<{ items: { id: string }[] }>(
          "GET",
          `/api/v1/alert-groups?status=firing&status=acknowledged&status=snoozed&status=resolved&label=${encodeURIComponent(`cluster="${name}"`)}`,
        );
        id = list.items[0]?.id ?? "";
        return id;
      })
      .not.toBe("");
    groupIds[group] = id;
    return id;
  } finally {
    await admin.dispose();
  }
}

/** Resolves the Alert of the fake group and notifies. */
async function endAlert(
  group: string,
  alert: string,
  title: string,
  team: string,
  category: string,
): Promise<void> {
  const name = `${KEY}-${group}`;
  await fam("PUT", `/groups/${name}/alerts/${alert}`, {
    labels: alertLabels(name, title, team, category),
    status: "resolved",
  });
  await notify(seed.integrationId, name, { reason: "some alerts resolved" });
}

/** Sets the Working hours of the Team payments-… and its Team mention, as the Team page saves them. */
async function workingHours(start: string, finish: string): Promise<void> {
  const admin = await adminApi();
  try {
    const res = await admin.context.get(`/api/v1/teams/${paymentsId}`);
    const team: { name: string; slug: string } = await res.json();
    await admin.call(
      "PUT",
      `/api/v1/teams/${paymentsId}`,
      {
        name: team.name,
        slug: team.slug,
        own_working_hours: true,
        working_hours: { days: WEEKDAYS, start, end: finish, time_zone: BERLIN },
        team_mentions: [{ connection_id: seed.connectionId, group: "payments-oncall" }],
      },
      { "If-Match": res.headers().etag ?? "" },
    );
  } finally {
    await admin.dispose();
  }
}

/** Removes what these tests made: the Routes that name the chain, the chain, the people, then the rest of the seed. */
async function dropPaging(): Promise<void> {
  const admin = await adminApi();
  try {
    const routes = await admin.call<{ items: { id: string; matchers: { value: string }[] }[] }>(
      "GET",
      "/api/v1/routes",
    );
    for (const r of routes.items.filter((x) =>
      x.matchers.some((m) => m.value.startsWith(`infra-${KEY}-`)),
    )) {
      await admin.call("POST", `/api/v1/routes/${r.id}/move-open-alert-groups`);
      await admin.call("DELETE", `/api/v1/routes/${r.id}`);
    }
    await removeChains(admin, `${KEY}-`);
    for (const login of [PETR, OLGA]) {
      const found = await admin.call<{ items: { id: string; login?: string }[] }>(
        "GET",
        `/api/v1/user-directory?q=${encodeURIComponent(login)}`,
      );
      for (const u of found.items.filter((x) => x.login === login)) {
        await admin.call("DELETE", `/api/v1/users/${u.id}`);
      }
    }
  } finally {
    await admin.dispose();
  }
  await dropRouting(KEY);
}

/** Saves a screenshot of a part of the page for the pull request next to the other test output. */
async function partShot(part: Locator, name: string): Promise<void> {
  const dir = process.env.MUSTER_E2E_SCREENSHOTS;
  if (dir !== undefined && dir !== "") {
    await part.screenshot({ path: `${dir}/${name}.png` });
  }
}

/** An instant as the page writes a date with its time, formatted by the page's own Intl. */
function shown(page: Page, iso: string, locale: "en" | "ru"): Promise<string> {
  return page.evaluate(
    ([at, language, timeZone]) =>
      new Intl.DateTimeFormat(language, {
        dateStyle: "medium",
        timeStyle: "short",
        hourCycle: "h23",
        timeZone,
      }).format(new Date(at)),
    [iso, locale, BERLIN] as const,
  );
}

/** The reads of the Escalation chains and of "Who was Paged", which some checks answer themselves. */
function escalationChains(url: URL): boolean {
  return url.pathname === "/api/v1/escalation-chains";
}

function pageStatistics(url: URL): boolean {
  return url.pathname === "/api/v1/page-statistics";
}

test.describe("Who was Paged and Noisy alerts", () => {
  test.beforeAll(async () => {
    test.setTimeout(360_000);
    seed = await seedRouting(KEY);
    const admin = await adminApi();
    let olgaId = "";
    try {
      petrId = await ensureLocalUser(admin, PETR, "responder");
      olgaId = await ensureLocalUser(admin, OLGA, "responder");
      const gateway = await ensureGateway(admin);
      await confirmContact(PETR, gateway, CONTACT);
      // Petr's important rule: a Mention, a wait of 5 minutes and a call through the gateway; olga keeps the
      // Organization's, whose normal rule is a Mention.
      await admin.setUserNotificationRules(petrId, {
        state: "custom",
        normal: [{ kind: "mention" }],
        important: [
          { kind: "mention" },
          { kind: "wait", wait_seconds: 300 },
          { kind: "call", gateway_id: gateway },
        ],
      });
      paymentsId = await teamIdOf(admin, seed.slugs.pay);
    } finally {
      await admin.dispose();
    }
    await workingHours("09:00", "18:00");
    const again = await adminApi();
    try {
      const chain = await createChain(again, `${KEY}-chain`, paymentsId, [
        { kind: "page_people", user_ids: [petrId], importance: "important" },
        { kind: "page_people", user_ids: [olgaId], importance: "normal" },
        { kind: "page_team" },
      ]);
      const profiles = await again.call<{ items: { id: string; policy: unknown }[] }>(
        "GET",
        "/api/v1/route-profiles",
      );
      const policy = profiles.items.find((p) => p.id === "paging")?.policy;
      await again.call("POST", "/api/v1/routes", {
        name: `${KEY}-pages`,
        matchers: [{ label: "category", op: "=", value: seed.category }],
        group_key: ["alertname", "cluster"],
        deliver_to_teams: false,
        run_team_chains: false,
        policy,
        chain_entries: [{ chain_id: chain }],
        destination_entries: [
          { destination_id: seed.destination("payments-notice").id, severity_condition: "any" },
        ],
      });
      await again.call("POST", "/api/v1/routes", {
        name: TITLES_ROUTE,
        matchers: [{ label: "category", op: "=", value: `${seed.category}-t` }],
        group_key: ["alertname", "cluster"],
        destination_ids: [],
        policy,
      });
    } finally {
      await again.dispose();
    }
    // Petr links his Mattermost account now, as the jumps of the development clock end his sessions.
    await linkMattermost(PETR, seed.connectionId, "petr", "u-petr");

    // To the next 11:00 of a weekday in Berlin that is still ahead, at most 3 days on: inside the Working hours of
    // payments.
    const now = new TZDate((await businessNow()).getTime(), BERLIN);
    const elevenAt = (days: number) =>
      new TZDate(now.getFullYear(), now.getMonth(), now.getDate() + days, 11, 0, BERLIN);
    let ahead = 0;
    while (
      elevenAt(ahead).getDay() === 0 ||
      elevenAt(ahead).getDay() === 6 ||
      elevenAt(ahead).getTime() <= now.getTime() + 60_000
    ) {
      ahead++;
    }
    const morning = elevenAt(ahead);
    await advanceTo(morning);
    await fireAlert("w1", "a", `PayMorning${RUN}`, seed.slugs.pay, seed.category);
    await waitRow(PETR, "1/0/0/0/0/0");
    await advance(300);
    await waitRow(PETR, "1/1/0/0/0/0");

    // The Admin removes Petr's Account link; the same day, 21:00 in Berlin, outside the Working hours.
    const admin2 = await adminApi();
    try {
      const links = await admin2.call<{ items: { id: string }[] }>(
        "GET",
        `/api/v1/users/${petrId}/account-links`,
      );
      expect(links.items).toHaveLength(1);
      for (const link of links.items) {
        await admin2.call("DELETE", `/api/v1/users/${petrId}/account-links/${link.id}`);
      }
    } finally {
      await admin2.dispose();
    }
    const evening = new TZDate(
      morning.getFullYear(),
      morning.getMonth(),
      morning.getDate(),
      21,
      0,
      BERLIN,
    );
    await advanceTo(evening);
    await fireAlert("w2", "a", `PayEvening${RUN}`, seed.slugs.sea, seed.category);
    await waitRow(PETR, "2/1/0/1/1/0");
    await advance(300);
    await waitRow(PETR, "2/2/0/2/1/0");
    await waitRow(OLGA, "2/0/0/1/2/0");

    // The titles of C-40.AC-5 on the Route of titles: KubePodCrashLooping 3, one reopened twice and two resolved
    // without an acknowledgement; NodeDown 2 with one Reopen; DiskFull 2; CertExpiring 1. Those of payments: two
    // KubePodCrashLooping and both DiskFull.
    const titles = `${seed.category}-t`;
    const pay = seed.slugs.pay;
    const sea = seed.slugs.sea;
    const starts: [string, string, string][] = [
      ["k1", "KubePodCrashLooping", pay],
      ["k2", "KubePodCrashLooping", pay],
      ["k3", "KubePodCrashLooping", sea],
      ["n1", "NodeDown", sea],
      ["n2", "NodeDown", sea],
      ["df1", "DiskFull", pay],
      ["df2", "DiskFull", pay],
      ["c1", "CertExpiring", sea],
    ];
    for (const [group, title, team] of starts) {
      await fireAlert(group, "a", title, team, titles);
    }
    await endAlert("k2", "a", "KubePodCrashLooping", pay, titles);
    await endAlert("k3", "a", "KubePodCrashLooping", sea, titles);
    for (const [group, title, team, before, after] of [
      ["k1", "KubePodCrashLooping", pay, "a", "b"],
      ["k1", "KubePodCrashLooping", pay, "b", "c"],
      ["n1", "NodeDown", sea, "a", "b"],
    ] as const) {
      await endAlert(group, before, title, team, titles);
      await advance(60);
      await fireAlert(group, after, title, team, titles);
    }
    await expect
      .poll(async () =>
        (await titleStats()).map(
          (t) =>
            `${t.title}:${t.alert_group_count}:${t.reopen_count}:${t.never_acknowledged_count}`,
        ),
      )
      .toEqual(["KubePodCrashLooping:3:2:2", "NodeDown:2:1:0", "DiskFull:2:0:0"]);
  });

  test.afterAll(async () => {
    await dropPaging();
  });

  test("the Admin reads Who was Paged with Petr's numbers of C-40.AC-4, sorts it by every header and reads its hint", async ({
    page,
  }) => {
    const csp = watchCsp(page);
    const api = await pageStats();
    const petrApi = api.items.find((i) => i.user.login === PETR);
    expect(numbers(petrApi)).toBe("2/2/0/2/1/0");
    await signInAdmin(page);
    await page.goto(tables());

    // 1. After the chart: "Who was Paged", then "Noisy alerts".
    await expect(
      dashboard(page).getByRole("heading", { level: 3, name: "Volume and times per day" }),
    ).toBeVisible();
    const headings = await dashboard(page).getByRole("heading", { level: 3 }).allTextContents();
    const chart = headings.indexOf("Volume and times per day");
    expect(chart).toBeGreaterThanOrEqual(0);
    expect(headings.slice(chart)).toEqual([
      "Volume and times per day",
      "Who was Paged",
      "Noisy alerts",
    ]);
    const paged = pagedPart(page);
    await expect(
      paged.getByRole("table", {
        name: "Who was Paged: 2 people, by total Pages, most first, then by name",
      }),
    ).toBeVisible();
    await expect(paged.getByRole("columnheader")).toHaveText([
      "Name",
      "Paged",
      "Calls",
      "Direct messages",
      "Outside Working hours",
      "Not reached",
      "Acknowledged first",
    ]);
    await expect(paged.getByTestId("paged-name")).toHaveText([PETR, OLGA]);
    expect(await shownRow(pagedRow(page, PETR))).toBe("2/2/0/2/1/0");
    expect(await shownRow(pagedRow(page, PETR))).toBe(numbers(petrApi));
    expect(await shownRow(pagedRow(page, OLGA))).toBe(
      numbers(api.items.find((i) => i.user.login === OLGA)),
    );
    // A step that Pages the whole Team adds no row.
    await expect(paged.getByTestId("paged-row")).toHaveCount(api.items.length);

    // Petr acknowledges the Alert Group of the evening first; Refresh reads it.
    const petr = await Api.signIn(PETR, TEAM_SPEC_PASSWORD);
    try {
      await petr.call("POST", `/api/v1/alert-groups/${groupIds.w2}/acknowledge`);
    } finally {
      await petr.dispose();
    }
    await dashboard(page).getByRole("button", { name: "Refresh" }).click();
    await expect(pagedRow(page, PETR).getByTestId("paged-first")).toHaveText("1");
    expect(numbers((await pageStats()).items.find((i) => i.user.login === PETR))).toBe(
      "2/2/0/2/1/1",
    );

    // After the Team's Working hours change to 12:00 to 22:00, which would put the morning outside and the
    // evening inside, the counts stay: each Page keeps what was recorded when it was made.
    await workingHours("12:00", "22:00");
    await dashboard(page).getByRole("button", { name: "Refresh" }).click();
    await expect(pagedRow(page, PETR).getByTestId("paged-first")).toHaveText("1");
    expect(await shownRow(pagedRow(page, PETR))).toBe("2/2/0/2/1/1");
    await shot(page, "s226-tables-1280");
    await partShot(paged, "s226-paged-1280");

    // Sorting: Not reached, most first, puts olga first; again, Petr; Calls, most first, Petr; again, olga.
    const header = (name: string) => paged.getByRole("columnheader", { name });
    await paged.getByRole("button", { name: "Not reached" }).click();
    await expect(header("Not reached")).toHaveAttribute("aria-sort", "descending");
    await expect(paged.getByTestId("paged-name")).toHaveText([OLGA, PETR]);
    await paged.getByRole("button", { name: "Not reached" }).click();
    await expect(header("Not reached")).toHaveAttribute("aria-sort", "ascending");
    await expect(paged.getByTestId("paged-name")).toHaveText([PETR, OLGA]);
    await paged.getByRole("button", { name: "Calls" }).click();
    await expect(header("Calls")).toHaveAttribute("aria-sort", "descending");
    await expect(header("Not reached")).not.toHaveAttribute("aria-sort");
    await expect(paged.getByTestId("paged-name")).toHaveText([PETR, OLGA]);
    await paged.getByRole("button", { name: "Calls" }).click();
    await expect(header("Calls")).toHaveAttribute("aria-sort", "ascending");
    await expect(paged.getByTestId("paged-name")).toHaveText([OLGA, PETR]);

    // 2. The hint and the notes: from the moment of outside_working_hours_since on, Pages count outside Working hours.
    await expect(paged.getByTestId("dashboard-part-hint")).toHaveText(
      "The table counts Pages of every kind that named a person on the Alert Groups of the period, whenever the Pages were made. Paged counts Mentions. Calls through a Notification gateway and direct messages have separate columns. A combined call counts once per Page. Pages of a Team or of everyone in the chat are excluded.",
    );
    expect(api.outside_working_hours_since).not.toBeNull();
    const since = await shown(page, api.outside_working_hours_since ?? "", "en");
    await expect(paged.getByTestId("paged-outside-note")).toHaveText(
      `Outside Working hours: by the Working hours of the chain's owning Team, else the Organization's, as they were when the Page was made. It counts from ${since}; Pages made before then count as inside Working hours.`,
    );
    await expect(paged.getByTestId("paged-notes")).toContainText(
      "Time On-call is not shown: for a past period it would be computed from the current Rotation layers and Overrides, so it would change whenever a Schedule changes.",
    );
    await expect(paged.getByTestId("paged-notes")).toContainText(
      "Only people who were Paged are listed here; By people on the statistics page lists everyone who acknowledged.",
    );
    await page.emulateMedia({ colorScheme: "dark" });
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    await settle(page);
    await shot(page, "s226-tables-1280-dark");
    await partShot(paged, "s226-paged-1280-dark");
    await partShot(noisyPart(page), "s226-noisy-1280-dark");
    await page.emulateMedia({ colorScheme: "light" });
    expect(csp).toEqual([]);
  });

  test("Noisy alerts lists the titles of C-40.AC-5, and a title opens the list searched by it with its 3 Alert Groups", async ({
    page,
  }) => {
    const csp = watchCsp(page);
    const api = await titleStats();
    await signInAdmin(page);
    await page.goto(tables());

    // 3. KubePodCrashLooping 3, 2, 2 first, then NodeDown, then DiskFull, with their Routes; no CertExpiring.
    const noisy = noisyPart(page);
    await expect(noisy.getByRole("table", { name: "Noisy alerts: 3 titles" })).toBeVisible();
    await expect(noisy.getByRole("columnheader")).toHaveText([
      "Title",
      "Alert Groups",
      "Reopens",
      "Never acknowledged",
      "Median time to resolve",
      "Routes",
    ]);
    await expect(noisy.getByTestId("noisy-title")).toHaveText([
      "KubePodCrashLooping",
      "NodeDown",
      "DiskFull",
    ]);
    await expect(noisy.getByTestId("noisy-title")).toHaveText(api.map((t) => t.title));
    await expect(noisy.getByTestId("noisy-count")).toHaveText(["3", "2", "2"]);
    await expect(noisy.getByTestId("noisy-reopens")).toHaveText(["2", "1", "0"]);
    await expect(noisy.getByTestId("noisy-never-acknowledged")).toHaveText(["2", "0", "0"]);
    await expect(noisy.getByTestId("noisy-routes")).toHaveText(
      api.map((t) => t.routes.map((r) => r.name).join(", ")),
    );
    await expect(noisy.getByTestId("noisy-routes").first()).toHaveText(TITLES_ROUTE);
    // DiskFull has nothing resolved: "—".
    await expect(noisy.getByTestId("noisy-resolve").nth(2)).toHaveText("—");
    await expect(noisy.getByTestId("noisy-resolve").first()).toHaveText(/^\d+ (s|min)$/);
    await expect(noisy).not.toContainText("CertExpiring");
    await expect(noisy.getByTestId("dashboard-part-hint")).toHaveText(
      "Up to 10 titles with the most Alert Groups that started in the period, from their summary rows; a title with a single Alert Group is not listed. A title opens the Alert Group list searched by it with the dashboard's filters: the search also matches Alert Groups whose title or summary only contains it, and those whose lifetime overlaps the period.",
    );
    await shot(page, "s226-tables-noisy-1280");
    await partShot(noisy, "s226-noisy-1280");

    // The title opens the list searched by it, with the label, on every tab, over a range covering the period.
    await noisy.getByRole("link", { name: "KubePodCrashLooping" }).click();
    await expect(page).toHaveURL(/\/alert-groups\?/);
    const url = new URL(page.url());
    expect(url.searchParams.get("q")).toBe("KubePodCrashLooping");
    expect(url.searchParams.get("tab")).toBe("all");
    expect(url.searchParams.get("label")).toContain(TSCOPE);
    expect(url.searchParams.get("range")).toBe("custom");
    // The bounds the server answered for the last 7 days.
    const from = Date.parse(url.searchParams.get("from") ?? "");
    const to = Date.parse(url.searchParams.get("to") ?? "");
    expect(Math.abs(to - from - 7 * DAY * 1000)).toBeLessThan(1000);
    expect(url.searchParams.has("title")).toBe(false);
    expect(url.searchParams.has("first_acknowledged_by")).toBe(false);
    await expect(page.getByRole("tab", { name: /^All/ })).toHaveAttribute("aria-selected", "true");
    const rows = page
      .getByRole("table", { name: "Alert Groups" })
      .getByRole("row")
      .filter({ has: page.getByRole("link", { name: /^#\d+$/ }) });
    await expect(rows).toHaveCount(3);
    await expect(rows.filter({ hasText: "KubePodCrashLooping" })).toHaveCount(3);
    await shot(page, "s226-noisy-list");
    expect(csp).toEqual([]);
  });

  test("with the Team payments both tables count only its Alert Groups, and a Viewer reads the same rows", async ({
    page,
  }) => {
    await signInAdmin(page);
    await page.goto(tables());
    await expect(pagedPart(page).getByTestId("paged-row")).toHaveCount(2);
    const admin = {
      people: await pagedPart(page).getByTestId("paged-row").allTextContents(),
      titles: await noisyPart(page).getByTestId("noisy-row").allTextContents(),
    };

    // 4. The Team payments: Petr's morning alone, olga's morning alone, and two titles; the URL carries the Team.
    await dashboard(page)
      .getByLabel("Team", { exact: true })
      .selectOption({ label: seed.slugs.pay });
    await expect.poll(() => new URL(page.url()).searchParams.get("team")).toBe(paymentsId);
    const api = await pageStats(`&team=${paymentsId}`);
    await expect(pagedRow(page, PETR).getByTestId("paged-paged")).toHaveText("1");
    expect(await shownRow(pagedRow(page, PETR))).toBe("1/1/0/0/0/0");
    expect(await shownRow(pagedRow(page, PETR))).toBe(
      numbers(api.items.find((i) => i.user.login === PETR)),
    );
    expect(await shownRow(pagedRow(page, OLGA))).toBe(
      numbers(api.items.find((i) => i.user.login === OLGA)),
    );
    const titles = await titleStats(`&team=${paymentsId}`);
    await expect(noisyPart(page).getByTestId("noisy-title")).toHaveText([
      "KubePodCrashLooping",
      "DiskFull",
    ]);
    await expect(noisyPart(page).getByTestId("noisy-count")).toHaveText(
      titles.map((t) => String(t.alert_group_count)),
    );
    const href =
      (await noisyPart(page)
        .getByRole("link", { name: "KubePodCrashLooping" })
        .getAttribute("href")) ?? "";
    expect(href).toContain(`team=${paymentsId}`);
    await shot(page, "s226-tables-team");

    // A Viewer reads both tables with the same rows as the Admin.
    await page.context().clearCookies();
    await signIn(page, VIEWER, TEAM_SPEC_PASSWORD);
    await page.goto(tables());
    await expect(pagedPart(page).getByTestId("paged-row")).toHaveCount(2);
    await expect(pagedPart(page).getByTestId("paged-row")).toHaveText(admin.people);
    await expect(noisyPart(page).getByTestId("noisy-row")).toHaveText(admin.titles);
  });

  test("an empty selection shows the empty states, the link to Escalation chains for the Admin alone, and a failing table its error", async ({
    page,
  }) => {
    const csp = watchCsp(page);
    // 5. No Escalation chain: the specs share one installation, whose other specs leave chains, so the read of the
    // chains answers none here; the empty installation of the live check reads it from the server.
    await page.route(escalationChains, (route) =>
      route.fulfill({
        status: 200,
        contentType: "application/json",
        body: '{"items":[],"next_cursor":null}',
      }),
    );
    await signInAdmin(page);
    await page.goto(`/?label=${encodeURIComponent(`scope="${TSCOPE}-none"`)}`);
    const paged = pagedPart(page);
    await expect(
      paged.getByTestId("paged-empty").getByText("Nobody was Paged in this period."),
    ).toBeVisible();
    await expect(paged.getByTestId("paged-no-chains")).toHaveText(
      "No Escalation chain Pages anyone yet. Escalation chains",
    );
    await expect(paged.getByRole("link", { name: "Escalation chains" })).toHaveAttribute(
      "href",
      "/escalation-chains",
    );
    await expect(noisyPart(page).getByTestId("noisy-empty")).toHaveText(
      "No alert started more than one Alert Group in this period.",
    );
    await expect(figure(page, "alert-groups").getByTestId("dashboard-empty")).toHaveText(
      "No Alert Groups started in this period.",
    );
    await shot(page, "s226-empty");
    await partShot(paged, "s226-paged-empty");
    await page.context().clearCookies();
    await signIn(page, VIEWER, TEAM_SPEC_PASSWORD);
    await page.goto(`/?label=${encodeURIComponent(`scope="${TSCOPE}-none"`)}`);
    await expect(pagedPart(page).getByTestId("paged-no-chains")).toHaveText(
      "No Escalation chain Pages anyone yet.",
    );
    await expect(pagedPart(page).getByRole("link")).toHaveCount(0);
    await partShot(pagedPart(page), "s226-paged-empty-viewer");
    await page.unroute(escalationChains);

    // page-statistics answers 500: its table shows the error and Try again; the other parts their numbers.
    await page.route(pageStatistics, (route) =>
      route.fulfill({
        status: 500,
        contentType: "application/problem+json",
        body: JSON.stringify({ type: "about:blank", title: "Internal Server Error", status: 500 }),
      }),
    );
    await page.goto(tables());
    await expect(pagedPart(page).getByTestId("dashboard-part-error")).toBeVisible({
      timeout: 20_000,
    });
    await expect(pagedPart(page).getByRole("button", { name: "Try again" })).toBeVisible();
    await expect(noisyPart(page).getByTestId("noisy-title").first()).toHaveText(
      "KubePodCrashLooping",
    );
    await expect(figure(page, "alert-groups").getByTestId("figure-value")).toHaveText(/^\d+$/);
    await expect(dashboard(page).getByTestId("dashboard-chart-summary")).toBeVisible();
    await shot(page, "s226-paged-error");
    await page.unroute(pageStatistics);
    await pagedPart(page).getByRole("button", { name: "Try again" }).click();
    await expect(pagedRow(page, PETR).getByTestId("paged-paged")).toHaveText("2");
    expect(csp).toEqual([]);
  });

  test("a hint of the live stream reads neither table", async ({ page }) => {
    await signInAdmin(page);
    await page.goto(tables());
    await expect(pagedRow(page, PETR).getByTestId("paged-paged")).toHaveText("2");
    await expect(page.getByTestId("live-indicator")).toBeVisible();
    const acknowledged = Number(await openNow(page, "acknowledged").textContent());
    const reads = watchReads(page);

    // 6. Acknowledging NodeDown's open Alert Group through the API: "Open now" changes, the tables are not read. A
    // second acknowledgement bounds the wait: once its hint has read the counts, the first hint has been handled, and
    // any read of a table that either started would have been sent with the counts' read.
    const admin = await adminApi();
    try {
      await admin.call("POST", `/api/v1/alert-groups/${groupIds.n1}/acknowledge`);
      await expect(openNow(page, "acknowledged")).toHaveText(String(acknowledged + 1));
      await admin.call("POST", `/api/v1/alert-groups/${groupIds.k1}/acknowledge`);
      await expect(openNow(page, "acknowledged")).toHaveText(String(acknowledged + 2));
    } finally {
      await admin.dispose();
    }
    expect(reads.counts.length).toBeGreaterThanOrEqual(4);
    expect(reads.tables).toHaveLength(0);
    expect(reads.statistics).toHaveLength(0);
  });

  for (const language of ["en", "ru"] as const) {
    test(`at 360 px in ${language === "en" ? "English" : "Russian"} both tables scroll inside their regions and the page does not scroll sideways`, async ({
      page,
    }) => {
      const csp = watchCsp(page);
      await signIn(page, VIEWER, TEAM_SPEC_PASSWORD);
      if (language === "ru") {
        await page.goto("/profile");
        await page.getByLabel("Language").selectOption("ru");
        await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
      }
      await page.setViewportSize({ width: 360, height: 740 });
      await page.goto(tables());
      const paged = pagedPart(page);
      const noisy = noisyPart(page);
      await expect(paged.getByTestId("paged-row")).toHaveCount(2);
      await expect(noisy.getByTestId("noisy-row")).toHaveCount(3);

      // 7. The texts, the headers and the plurals of the language.
      if (language === "ru") {
        await expect(paged.getByRole("heading", { name: "Кого звали" })).toBeVisible();
        await expect(noisy.getByRole("heading", { name: "Шумные алерты" })).toBeVisible();
        await expect(paged.getByRole("columnheader")).toHaveText([
          "Имя",
          "Призывов",
          "Звонков",
          "Личные сообщения",
          "Вне рабочего времени",
          "Не дошли",
          "Подтверждено первым",
        ]);
        await expect(noisy.getByRole("columnheader")).toHaveText([
          "Название",
          "Группы алертов",
          "Переоткрытий",
          "Ни разу не подтверждены",
          "Медиана времени до закрытия",
          "Маршруты",
        ]);
        await expect(
          paged.getByRole("table", {
            name: "Кого звали: 2 человека, по сумме призывов всех видов, по убыванию, затем по имени",
          }),
        ).toBeVisible();
        await expect(noisy.getByRole("table", { name: "Шумные алерты: 3 названия" })).toBeVisible();
        await expect(noisy.getByTestId("dashboard-part-hint")).toContainText(
          "До 10 названий с наибольшим числом групп алертов",
        );
        await expect(paged.getByTestId("paged-outside-note")).toContainText(
          "призывы до этого момента считаются сделанными в рабочее время.",
        );
      } else {
        await expect(paged.getByRole("table", { name: /^Who was Paged: 2 people/ })).toBeVisible();
      }

      for (const region of [paged.getByTestId("paged-region"), noisy.getByTestId("noisy-region")]) {
        await expect(region).toBeVisible();
        const widths = await region.evaluate((el) => ({
          scroll: el.scrollWidth,
          client: el.clientWidth,
        }));
        expect(widths.scroll).toBeGreaterThan(widths.client);
      }
      await expectNoHorizontalScroll(page);
      const suffix = language === "en" ? "360" : "ru-360";
      await paged.scrollIntoViewIfNeeded();
      await shot(page, `s226-tables-${suffix}`);
      await partShot(paged, `s226-paged-${suffix}`);
      await partShot(noisy, `s226-noisy-${suffix}`);
      await page.emulateMedia({ colorScheme: "dark" });
      await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
      await settle(page);
      await expectNoHorizontalScroll(page);
      await shot(page, `s226-tables-${suffix}-dark`);
      await partShot(paged, `s226-paged-${suffix}-dark`);
      await partShot(noisy, `s226-noisy-${suffix}-dark`);
      await page.emulateMedia({ colorScheme: "light" });
      if (language === "ru") {
        await page.goto("/profile");
        await page.getByLabel("Язык").selectOption("en");
      }
      expect(csp).toEqual([]);
    });
  }
});

test("Who was Paged counts and sorts real direct messages in English and Russian", async ({
  page,
}) => {
  test.setTimeout(120_000);
  await withDirectPages(page, 7755, "both", async ({ seed: direct }, ru) => {
    await page.goto(`/?label=${encodeURIComponent(`category="${direct.category}"`)}`);
    const row = pagedRow(page, "Anna");
    await expect(row.getByTestId("paged-direct-messages")).toHaveText("2");
    await expect(row.getByTestId("paged-not-reached")).toHaveText("1");
    const heading = pagedPart(page).getByRole("columnheader", {
      name: ru ? "Личные сообщения" : "Direct messages",
    });
    await heading.getByRole("button").click();
    await expect(heading).toHaveAttribute("aria-sort", "descending");
    await heading.getByRole("button").click();
    await expect(heading).toHaveAttribute("aria-sort", "ascending");
  });
});
