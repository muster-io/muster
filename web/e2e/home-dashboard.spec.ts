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

import { type Page, type Request, expect, test } from "@playwright/test";

import {
  APP,
  TEAM_SPEC_PASSWORD,
  adminApi,
  advance,
  createRoute,
  deleteRoute,
  ensureLocalUser,
  ensureTeam,
  expectNoHorizontalScroll,
  fakeIntegration,
  fam,
  notify,
  removeTeamsBySlug,
  shot,
  signIn,
  signInAdmin,
  watchCsp,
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

/** Counts the reads of the statistics and of the counts that the page sends. */
function watchReads(page: Page): { statistics: Request[]; counts: Request[] } {
  const reads = { statistics: [] as Request[], counts: [] as Request[] };
  page.on("request", (request) => {
    const path = new URL(request.url()).pathname;
    if (path === "/api/v1/alert-group-statistics") {
      reads.statistics.push(request);
    } else if (path === "/api/v1/alert-group-counts") {
      reads.counts.push(request);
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
    "Not applied to Open now and its links.",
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

  // Refresh: the period and the period before it once, the two counts once.
  const reads = watchReads(page);
  await dashboard(page).getByRole("button", { name: "Refresh" }).click();
  await expect.poll(() => reads.statistics.length).toBe(2);
  await expect.poll(() => reads.counts.length).toBe(2);
  await page.waitForTimeout(1000);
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
    "Не применяется к разделу «Открыто сейчас» и его ссылкам.",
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
  expect(csp).toEqual([]);
});
