// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Alert Group list against `muster dev`: Verification steps 1 to 4 and 8 of its story. The fake Alertmanager sends
// the group ag1 to the Integration "ag-list": two crash-looping postgres Pods in payments (critical, so Urgent) on the
// Route "ag-k8s", and two Alerts of the Route "ag-mix" in payments and billing. The list opens on "Open" with counts,
// a view built from filters, a range, a label column and a search is reproduced from its URL in another browser, "#N"
// finds an Alert Group outside the range, a new Alert Group appears as "1 new" without moving the rows, a changed one
// updates in place, and a duration shows its absolute start on hover. The badge and the filter "Kept back" mark and
// list the Alert Groups that a Maintenance window keeps back; the mark "→ #{M}", the count of attached ones and the
// filter "Attached" mark and list attached and main Alert Groups.

import { expect, test, type Page } from "@playwright/test";

import {
  APP,
  type AssigneeSeed,
  TEAM_BOB,
  TEAM_SPEC_PASSWORD,
  adminApi,
  attachThroughApi,
  clearWindows,
  createRoute,
  deleteRoute,
  devClockOffset,
  dropAssignees,
  dropAttach,
  ensureTeam,
  expectNoHorizontalScroll,
  fakeIntegration,
  fam,
  fireAlert,
  notify,
  removeIntegration,
  removeTeamsBySlug,
  seedAssignees,
  seedAttach,
  seedTeamAlerts,
  teamSlugs,
  shot,
  signIn,
  signInAdmin,
  waitAssignees,
  watchCsp,
} from "./support";

test.describe.configure({ mode: "serial" });

let integrationId = "";
const routes: string[] = [];

const PAYMENTS = 'namespace="payments"';

function k8s(pod: string, extra: Record<string, unknown> = {}) {
  return {
    labels: { team: "ag-k8s", namespace: "payments", pod, severity: "critical" },
    ...extra,
  };
}

async function prepare(): Promise<void> {
  integrationId = await fakeIntegration("ag-list");
  routes.push(await createRoute("ag-k8s", "ag-k8s", ["alertname", "namespace"]));
  routes.push(await createRoute("ag-mix", "ag-mix", ["alertname"]));
  await fam("PUT", "/groups/ag1", {
    receiver: "ag-list",
    route: "{}",
    labels: { alertname: "KubePodCrashLooping" },
  });
  await fam(
    "PUT",
    "/groups/ag1/alerts/p0",
    k8s("postgres-0", { annotations: { summary: "Pod postgres-0 is crash looping" } }),
  );
  await fam("PUT", "/groups/ag1/alerts/p1", k8s("postgres-1"));
  await fam("PUT", "/groups/ag1/alerts/m0", {
    labels: { team: "ag-mix", namespace: "payments", pod: "a" },
  });
  await fam("PUT", "/groups/ag1/alerts/m1", {
    labels: { team: "ag-mix", namespace: "billing", pod: "b" },
  });
  await notify(integrationId, "ag1", { reason: "first notification" });
}

test.afterAll(async () => {
  for (const id of routes) {
    await deleteRoute(id);
  }
});

/** The rows of the desktop table, the header row left out. */
function rows(page: Page, table = "Alert Groups") {
  return page
    .getByRole("table", { name: table })
    .getByRole("row")
    .filter({
      has: page.getByRole("cell"),
    });
}

/** The row of the Alert Group of the postgres Pods, found by its summary. */
function payRow(page: Page) {
  return rows(page).filter({ hasText: "Pod postgres-0 is crash looping" });
}

/** The numbers of the rows, in their order. */
function numbers(page: Page) {
  return rows(page)
    .getByRole("link", { name: /^#\d+$/ })
    .allTextContents();
}

function tab(page: Page, name: string) {
  return page.getByRole("tab", { name: new RegExp(`^${name} \\d+$`) });
}

async function count(page: Page, name: string): Promise<number> {
  return Number(await tab(page, name).getByTestId("tab-count").textContent());
}

async function addMatcher(page: Page, matcher: string): Promise<void> {
  await page.getByRole("textbox", { name: "Label filters" }).fill(matcher);
  await page.getByRole("button", { name: "Add matcher" }).click();
  await expect(page.getByTestId("matcher-chip").getByText(matcher, { exact: true })).toBeVisible();
}

test("lists Alert Groups with counts, filters, search and live updates in the URL", async ({
  page,
  browser,
}) => {
  test.setTimeout(180_000);
  const csp = watchCsp(page);
  await prepare();
  await signInAdmin(page);

  // 1. "/alert-groups" opens "Alert Groups" on "Open" with counts on every tab; "/" is the Home page.
  await page.goto("/alert-groups");
  await expect(page).toHaveURL(`${APP}/alert-groups`);
  await expect(page.getByRole("heading", { name: "Alert Groups", level: 1 })).toBeVisible();
  await expect(tab(page, "Open")).toHaveAttribute("aria-selected", "true");
  for (const name of ["Open", "Firing", "Acknowledged", "Snoozed", "Resolved", "All"]) {
    await expect(tab(page, name)).toBeVisible();
  }
  const k8sRow = payRow(page);
  await expect(k8sRow).toHaveCount(1);
  await expect(k8sRow.getByTestId("urgent-mark")).toHaveText("Urgent");
  await expect(k8sRow.getByTestId("alert-group-status")).toHaveText("Firing");
  await expect(k8sRow).toContainText("2 of 2 firing");
  await expect(k8sRow).toContainText("Pod postgres-0 is crash looping");
  await expect(k8sRow).toContainText("ag-k8s");
  await expect(rows(page).filter({ hasText: "ag-mix" })).toHaveCount(1);
  await expectNoHorizontalScroll(page);
  await shot(page, "alert-group-list-desktop");

  // 2. Labels namespace="payments", Urgent, the last 30 days and the label column pod: the ag-k8s Alert Group only.
  await addMatcher(page, PAYMENTS);
  await page.getByLabel("Urgent", { exact: true }).selectOption({ label: "Urgent only" });
  await page.getByLabel("Time range").selectOption({ label: "Last 30 days" });
  await page.getByRole("textbox", { name: "Label columns" }).fill("pod");
  await page.getByRole("button", { name: "Add column" }).click();
  await expect(rows(page)).toHaveCount(1);
  await expect(rows(page).first()).toContainText("ag-k8s");
  await expect(
    page.getByRole("table", { name: "Alert Groups" }).getByRole("columnheader", { name: "pod" }),
  ).toBeVisible();
  await expect(page).toHaveURL(/label=/);
  await expect(page).toHaveURL(/urgent=true/);
  await expect(page).toHaveURL(/range=30d/);
  await expect(page).toHaveURL(/columns=/);
  const url = page.url();

  // ...and the URL opens the same view in another browser.
  const other = await browser.newContext();
  const second = await other.newPage();
  const secondCsp = watchCsp(second);
  await signInAdmin(second);
  await second.goto(url);
  await expect(rows(second)).toHaveCount(1);
  await expect(rows(second).first()).toContainText("ag-k8s");
  await expect(second.getByTestId("matcher-chip")).toHaveText(PAYMENTS);
  await expect(second.getByLabel("Urgent", { exact: true })).toHaveValue("yes");
  await expect(second.getByLabel("Time range")).toHaveValue("30d");
  await expect(second.getByTestId("label-column-chip")).toHaveText("pod");
  await expect(
    second.getByRole("table", { name: "Alert Groups" }).getByRole("columnheader", { name: "pod" }),
  ).toBeVisible();
  expect(secondCsp).toEqual([]);
  await other.close();

  // 3. Search postgres: one row; #N finds the same row, also with a range it does not overlap.
  await page.getByRole("button", { name: "Clear filters" }).click();
  await page.getByLabel("Search", { exact: true }).fill("postgres");
  await expect(rows(page)).toHaveCount(1);
  await expect(payRow(page)).toHaveCount(1);
  const number = (await payRow(page).getByRole("link").first().textContent()) ?? "";
  expect(number).toMatch(/^#\d+$/);
  await page.getByLabel("Time range").selectOption({ label: "Custom" });
  await page.getByLabel("From", { exact: true }).fill("2020-01-01T00:00");
  await page.getByLabel("To", { exact: true }).fill("2020-01-02T00:00");
  await expect(page.getByText("No Alert Groups match these filters.")).toBeVisible();
  await page.getByLabel("Search", { exact: true }).fill(number);
  await expect(rows(page)).toHaveCount(1);
  await expect(payRow(page)).toHaveCount(1);

  // 4. The Firing tab; a new Alert of a new key appears as "1 new" within 5 seconds and the Firing count grows by
  // one, without moving the rows.
  await page.goto("/alert-groups?tab=%22firing%22");
  await expect(tab(page, "Firing")).toHaveAttribute("aria-selected", "true");
  await expect(payRow(page)).toHaveCount(1);
  const firing = await count(page, "Firing");
  const before = await numbers(page);
  await fam("PUT", "/groups/ag1/alerts/q0", {
    labels: { team: "ag-k8s", namespace: "ledger", pod: "ledger-0", severity: "warning" },
  });
  await notify(integrationId, "ag1", { reason: "new alerts added" });
  await expect(page.getByTestId("new-alert-groups")).toHaveText("1 new", { timeout: 5_000 });
  await expect.poll(() => count(page, "Firing"), { timeout: 5_000 }).toBe(firing + 1);
  expect(await numbers(page)).toEqual(before);
  await shot(page, "alert-group-list-new");

  // A changed Alert Group updates its row in place: one of its Alerts resolves.
  await fam("PUT", "/groups/ag1/alerts/p1", k8s("postgres-1", { status: "resolved" }));
  await notify(integrationId, "ag1", { reason: "some alerts resolved" });
  const pay = payRow(page);
  await expect(pay).toContainText("1 of 2 firing", { timeout: 5_000 });
  expect(await numbers(page)).toEqual(before);

  // "1 new" shows it: the new Alert Group is the first row.
  await page.getByTestId("new-alert-groups").click();
  await expect(page.getByTestId("new-alert-groups")).toHaveCount(0);
  await expect(rows(page)).toHaveCount(before.length + 1);
  await expect(rows(page).first()).toContainText("KubePodCrashLooping");
  await expect(rows(page).first()).toContainText("1 of 1 firing");

  // 8. A duration shows its absolute start, in the time zone of the profile (here the browser's), on hover.
  const duration = pay.getByTestId("duration");
  const admin = await adminApi();
  const found = await admin.call<{ items: { started_at: string }[] }>(
    "GET",
    "/api/v1/alert-groups?q=postgres",
  );
  await admin.dispose();
  const started = found.items[0]?.started_at ?? "";
  const shown = new Intl.DateTimeFormat("en", {
    dateStyle: "medium",
    timeStyle: "short",
    hourCycle: "h23",
    timeZone: "Europe/Berlin",
  }).format(new Date(started));
  await duration.hover();
  await expect(duration).toHaveAttribute("title", `Since ${shown}`);
  expect(csp).toEqual([]);
});

/** The row of the Alert Group called name. */
function groupRow(page: Page, name: string) {
  return rows(page).filter({ hasText: name });
}

test("lists the Teams of each Alert Group and filters by Team and My Teams, which keep their values in the URL", async ({
  page,
  browser,
}) => {
  test.setTimeout(240_000);
  const csp = watchCsp(page);
  const admin = await adminApi();
  await removeIntegration(admin, "ag-list-teams");
  const slugs = teamSlugs("ListTeam");
  await removeTeamsBySlug(admin, [slugs.pay, slugs.sea]);
  await admin.dispose();
  // "payments" has bob in it and "search" has nobody; one Alert Group each by the Team label.
  const seed = await seedTeamAlerts("ag-list-teams", "ListTeam");
  const paymentsAlert = seed.name("Payments");
  const searchAlert = seed.name("Search");
  const capitalAlert = seed.name("Capital");
  try {
    await signInAdmin(page);
    await page.goto("/alert-groups?q=ListTeam");
    await expect(page.getByRole("columnheader", { name: "Teams" })).toBeVisible();
    await expect(groupRow(page, paymentsAlert).getByTestId("team-entry")).toHaveText(
      `${slugs.pay} — by the Team label`,
    );
    await expect(groupRow(page, searchAlert).getByTestId("team-entry")).toHaveText(
      `${slugs.sea} — by the Team label`,
    );
    // An Alert Group with a value of no Team has none: a dash.
    await expect(groupRow(page, capitalAlert).getByTestId("team-entry")).toHaveCount(0);
    await shot(page, "alert-group-list-teams");

    // The filter "Team" puts the Team in the URL; only the Alert Groups of "search" remain.
    await page
      .getByTestId("filter-team")
      .getByLabel("Team", { exact: true })
      .selectOption({ label: slugs.sea });
    await expect(page).toHaveURL(/[?&]team=TM[0-9A-Z]+/);
    await expect(groupRow(page, searchAlert)).toHaveCount(1);
    await expect(groupRow(page, paymentsAlert)).toHaveCount(0);
    // The address alone reproduces the view in another browser.
    const view = page.url();
    const other = await browser.newContext();
    const copy = await other.newPage();
    await signInAdmin(copy);
    await copy.goto(view);
    await expect(groupRow(copy, searchAlert)).toHaveCount(1);
    await expect(groupRow(copy, paymentsAlert)).toHaveCount(0);
    await expect(copy.getByTestId("filter-team").getByLabel("Team", { exact: true })).toHaveValue(
      /^TM/,
    );
    await other.close();

    // "My Teams" as the admin, who is in no Team: nothing, with the value in the URL.
    await page.goto("/alert-groups?q=ListTeam");
    await page.getByTestId("filter-my-teams").click();
    await expect(page).toHaveURL(/[?&]team=mine/);
    await expect(page.getByTestId("filter-my-teams")).toHaveAttribute("aria-pressed", "true");
    await expect(groupRow(page, paymentsAlert)).toHaveCount(0);
    await expect(groupRow(page, searchAlert)).toHaveCount(0);

    // bob is in "payments" and not in "search": "My Teams" lists the Alert Groups of "payments" only.
    const bobContext = await browser.newContext();
    const bob = await bobContext.newPage();
    await signIn(bob, TEAM_BOB, TEAM_SPEC_PASSWORD);
    await bob.goto("/alert-groups?q=ListTeam");
    await expect(groupRow(bob, paymentsAlert)).toHaveCount(1);
    await expect(groupRow(bob, searchAlert)).toHaveCount(1);
    await bob.getByTestId("filter-my-teams").click();
    await expect(bob).toHaveURL(/[?&]team=mine/);
    await expect(groupRow(bob, paymentsAlert)).toHaveCount(1);
    await expect(groupRow(bob, searchAlert)).toHaveCount(0);
    await expect(groupRow(bob, capitalAlert)).toHaveCount(0);
    await shot(bob, "alert-group-list-my-teams");
    await bob.getByTestId("filter-my-teams").click();
    await expect(groupRow(bob, searchAlert)).toHaveCount(1);
    await bobContext.close();
  } finally {
    const cleanup = await adminApi();
    await removeIntegration(cleanup, "ag-list-teams");
    await removeTeamsBySlug(cleanup, [slugs.pay, slugs.sea]);
    await cleanup.dispose();
  }
  expect(csp).toEqual([]);
});

// Verification step 2 of the story of kept-back Alert Groups (C-34.FR-20): a window on the Team "payments-kbl" keeps
// back the Alert Group of its Alert, and not the one of an Alert of no Team. The list shows the badge "Kept back" on
// the first row alone; the filter "Kept back" lists only that row, keeps `kept_back=true` in the URL, and the address
// alone reproduces the view in another browser.
test("the filter Kept back lists only the kept-back Alert Groups, each with its badge, and keeps kept_back=true in the URL", async ({
  page,
  browser,
}) => {
  test.setTimeout(150_000);
  const csp = watchCsp(page);
  const run = Math.random().toString(36).slice(2, 7);
  const slug = "payments-kbl";
  const admin = await adminApi();
  let teamId = "";
  try {
    await removeIntegration(admin, "kbl-team");
    teamId = await ensureTeam(admin, slug);
    const now = new Date(Date.now() + (await devClockOffset()) * 1000);
    await admin.call("POST", "/api/v1/maintenance-windows", {
      object: { type: "team", id: teamId },
      start: now.toISOString(),
      end: new Date(now.getTime() + 30 * 60 * 1000).toISOString(),
      reason: "list",
    });
  } finally {
    await admin.dispose();
  }
  const integration = await fakeIntegration("kbl-team");
  const kept = `KblKept${run}`;
  const free = `KblFree${run}`;
  await fireAlert(integration, "kbl-team", `kbl-kept-${run}`, {
    alertname: kept,
    team: slug,
    severity: "warning",
  });
  await fireAlert(integration, "kbl-team", `kbl-free-${run}`, {
    alertname: free,
    team: "nobody-kbl",
    severity: "warning",
  });
  try {
    await signInAdmin(page);
    await page.goto(`/alert-groups?q=${run}`);
    await expect(groupRow(page, kept).getByTestId("kept-back-badge")).toHaveText("Kept back");
    await expect(groupRow(page, free)).toHaveCount(1);
    await expect(groupRow(page, free).getByTestId("kept-back-badge")).toHaveCount(0);

    // The box follows the URL, which the router changes a moment after the click.
    const filter = page.getByRole("checkbox", { name: "Kept back" });
    await filter.click();
    await expect(filter).toBeChecked();
    await expect(page).toHaveURL(/[?&]kept_back=true(&|$)/);
    await expect(groupRow(page, kept)).toHaveCount(1);
    await expect(groupRow(page, free)).toHaveCount(0);
    await expectNoHorizontalScroll(page);
    await shot(page, "alert-group-list-kept-back");

    const other = await browser.newContext();
    const copy = await other.newPage();
    await signInAdmin(copy);
    await copy.goto(page.url());
    await expect(copy.getByRole("checkbox", { name: "Kept back" })).toBeChecked();
    await expect(groupRow(copy, kept)).toHaveCount(1);
    await expect(groupRow(copy, free)).toHaveCount(0);
    await other.close();

    await filter.click();
    await expect(filter).not.toBeChecked();
    await expect(page).not.toHaveURL(/kept_back/);
    await expect(groupRow(page, free)).toHaveCount(1);
  } finally {
    const cleanup = await adminApi();
    try {
      await clearWindows(cleanup, teamId);
      await removeIntegration(cleanup, "kbl-team");
      await removeTeamsBySlug(cleanup, [slug]);
    } finally {
      await cleanup.dispose();
    }
  }
  expect(csp).toEqual([]);
});

// Verification step 5 of the story of the Attach pages (C-37.FR-13, AC-12): CheckoutLatencyHigh is attached to
// PostgresPrimaryDown. The list marks the first with "→ #{M}" and the second with "1 attached"; the filter "Attached"
// lists with "Only attached" the first alone and with "None attached" the second alone, keeps `attached` in the URL
// across a reload and in another browser, combines with the tab, and "All" brings both back.
test("the filter Attached lists only attached or none attached Alert Groups, with the mark or the count, and keeps attached in the URL", async ({
  page,
  browser,
}) => {
  test.setTimeout(150_000);
  const csp = watchCsp(page);
  const run = Math.random().toString(36).slice(2, 7);
  const mainName = `PostgresPrimaryDown${run}`;
  const attachedName = `CheckoutLatencyHigh${run}`;
  const seeded = await seedAttach("atl", [
    { name: mainName, route: "db", severity: "warning" },
    { name: attachedName, route: "pay", severity: "critical" },
  ]);
  const main = seeded[mainName];
  const attached = seeded[attachedName];
  expect(main && attached).toBeTruthy();
  try {
    await attachThroughApi(attached?.id ?? "", main?.id ?? "");
    await signInAdmin(page);
    await page.goto(`/alert-groups?q=${run}`);
    await expect(groupRow(page, attachedName).getByTestId("attached-mark")).toHaveText(
      `→ #${main?.number}`,
    );
    await expect(groupRow(page, mainName).getByTestId("attached-count")).toHaveText("1 attached");

    const filter = page.getByLabel("Attached", { exact: true });
    await expect(filter).toHaveValue("");
    await filter.selectOption({ label: "Only attached" });
    await expect(page).toHaveURL(/[?&]attached=only(&|$)/);
    await expect(groupRow(page, attachedName)).toHaveCount(1);
    await expect(groupRow(page, mainName)).toHaveCount(0);
    await expect(groupRow(page, attachedName).getByTestId("attached-mark")).toHaveText(
      `→ #${main?.number}`,
    );
    await shot(page, "alert-group-list-attached-only");

    await filter.selectOption({ label: "None attached" });
    await expect(page).toHaveURL(/[?&]attached=none(&|$)/);
    await expect(groupRow(page, mainName)).toHaveCount(1);
    await expect(groupRow(page, attachedName)).toHaveCount(0);
    await expect(groupRow(page, mainName).getByTestId("attached-count")).toHaveText("1 attached");

    // Kept across a reload, combined with the tab, and reproduced from the address in another browser.
    await page.reload();
    await expect(page.getByLabel("Attached", { exact: true })).toHaveValue("none");
    await expect(groupRow(page, mainName)).toHaveCount(1);
    await expect(groupRow(page, attachedName)).toHaveCount(0);
    await page.goto(`/alert-groups?tab=all&attached=only&q=${run}`);
    await expect(groupRow(page, attachedName)).toHaveCount(1);
    await expect(groupRow(page, mainName)).toHaveCount(0);
    const other = await browser.newContext();
    const copy = await other.newPage();
    await signInAdmin(copy);
    await copy.goto(page.url());
    await expect(copy.getByLabel("Attached", { exact: true })).toHaveValue("only");
    await expect(groupRow(copy, attachedName)).toHaveCount(1);
    await expect(groupRow(copy, mainName)).toHaveCount(0);
    await other.close();

    await page.getByLabel("Attached", { exact: true }).selectOption({ label: "All" });
    await expect(page).not.toHaveURL(/attached=/);
    await expect(groupRow(page, mainName)).toHaveCount(1);
    await expect(groupRow(page, attachedName)).toHaveCount(1);
    await expectNoHorizontalScroll(page);
  } finally {
    await dropAttach("atl");
  }
  expect(csp).toEqual([]);
});

// Scenario 2 of C-32 (Verification of the story "Running chains and Assignees on the Alert Group page…"): ivan (devops)
// and petr (payments) are the Assignees of the firing Alert Group KubernetesContainerOOMKilled; olga, Paged without a
// Mattermost Account link, is not. The list has the column Assignees and the filter Assignee, "me" or a User, which keeps
// its value in the URL and lists the Alert Groups where that User is an Assignee.
test.describe("the Assignee filter and column", () => {
  test.describe.configure({ mode: "serial" });
  let assign: AssigneeSeed;

  test.beforeAll(async () => {
    test.setTimeout(240_000);
    assign = await seedAssignees("asl");
    await waitAssignees(assign.groupId, 2);
  });

  test.afterAll(async () => {
    await dropAssignees("asl");
  });

  test("the filter Assignee 'me' lists the Alert Group for ivan, keeps `assignee` in the URL, and the column names both Assignees", async ({
    page,
    browser,
  }) => {
    const csp = watchCsp(page);
    await signIn(page, assign.logins.ivan, TEAM_SPEC_PASSWORD);
    await page.goto("/alert-groups");
    const filter = page.getByTestId("filter-assignee");
    await filter.getByLabel("Assignee", { exact: true }).selectOption("me");
    await expect(page).toHaveURL(/[?&]assignee=me(&|$)/);
    const row = groupRow(page, assign.alertname);
    await expect(row).toHaveCount(1);
    await expect(page.getByRole("columnheader", { name: "Assignees" })).toBeVisible();
    await expect(row.getByTestId("assignees")).toContainText(
      `@${assign.logins.ivan} (${assign.teams.devops})`,
    );
    await expect(row.getByTestId("assignees")).toContainText(
      `@${assign.logins.petr} (${assign.teams.payments})`,
    );
    // The filter counts as one of the filters set, and survives a reload and a second browser.
    await expect(page.getByRole("button", { name: "Clear filters" })).toBeVisible();
    await page.reload();
    await expect(filter.getByLabel("Assignee", { exact: true })).toHaveValue("me");
    await expect(groupRow(page, assign.alertname)).toHaveCount(1);
    const other = await browser.newContext();
    const copy = await other.newPage();
    await signIn(copy, assign.logins.ivan, TEAM_SPEC_PASSWORD);
    await copy.goto(page.url());
    await expect(groupRow(copy, assign.alertname)).toHaveCount(1);
    await other.close();
    await shot(page, "alert-group-list-assignee");
    expect(csp).toEqual([]);
  });

  test("a User chosen as the Assignee lists their Alert Groups, and a person who was never reached lists none", async ({
    page,
  }) => {
    await signInAdmin(page);
    // The Admin is no Assignee.
    await page.goto("/alert-groups?assignee=me");
    await expect(groupRow(page, assign.alertname)).toHaveCount(0);
    const select = page.getByTestId("filter-assignee").getByLabel("Assignee", { exact: true });
    for (const [login, listed] of [
      [assign.logins.petr, 1],
      [assign.logins.olga, 0],
    ] as const) {
      await page.goto("/alert-groups");
      await page.getByTestId("filter-assignee").getByRole("searchbox").fill(login);
      await select.selectOption({ label: login });
      await expect(page).toHaveURL(/[?&]assignee=SR/);
      await expect(groupRow(page, assign.alertname)).toHaveCount(listed);
    }
  });

  test("the filter and the column read in Russian", async ({ browser }) => {
    const context = await browser.newContext();
    const ru = await context.newPage();
    await signIn(ru, assign.logins.petr, TEAM_SPEC_PASSWORD);
    await ru.goto("/profile");
    await ru.getByLabel("Language").selectOption("ru");
    await expect(ru.getByRole("navigation", { name: "Основная" })).toBeVisible();
    await ru.goto("/alert-groups?assignee=me");
    await expect(
      ru.getByTestId("filter-assignee").getByLabel("Назначенный", { exact: true }),
    ).toHaveValue("me");
    // The table is named after the page title, which reads in Russian too.
    const row = rows(ru, "Группы алертов").filter({ hasText: assign.alertname });
    await expect(row).toHaveCount(1);
    await expect(ru.getByRole("columnheader", { name: "Назначенные" })).toBeVisible();
    await expect(row.getByTestId("assignees")).toContainText(
      `@${assign.logins.petr} (${assign.teams.payments})`,
    );
    await context.close();
  });
});
