// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Alert Group page against `muster dev`: Verification steps 5 to 7 of its story. The fake Alertmanager sends the
// group agd to the Integration "ag-page" on the Route "ag-db" (Group key alertname and cluster): a Replacement of the
// Pod i2 in cluster a, then cluster b resolved by Alertmanager, reopened within the Reopen window, resolved again and,
// after the window, a new Alert Group with the same key. The pages show the header, the notices, the Alerts with their
// details, the labels, the Timeline with loudness and Mentions, and the previous Alert Groups; an Alert Group whose
// details were removed shows the notice; then the page in Russian.

import { expect, test, type Page } from "@playwright/test";

import {
  type AssigneeSeed,
  TEAM_SPEC_PASSWORD,
  adminApi,
  advance,
  alertGroupOf,
  createRoute,
  deleteRoute,
  dropAssignees,
  expectNoHorizontalScroll,
  fakeIntegration,
  fam,
  notify,
  removeIntegration,
  removeMentions,
  removeTeamsBySlug,
  seedAssignees,
  seedMentions,
  seedTeamAlerts,
  teamSlugs,
  setTeamMatchers,
  shot,
  signIn,
  signInAdmin,
  fixtureWrite,
  sql,
  waitAssignees,
  watchCsp,
  withDirectPages,
  checkDirectTimeline,
} from "./support";

test.describe.configure({ mode: "serial" });

const REPLACEMENT =
  "Alerts were replaced because pod changed. Consider removing Instance labels from the rule, for example without(pod, instance).";
const REMOVED =
  "Alerts, Timeline and delivery state of this Alert Group were removed after 90 days; only its summary and Notes are kept.";

let integrationId = "";
let routeId = "";

function db(cluster: string, pod: string, extra: Record<string, unknown> = {}) {
  return { labels: { team: "ag-db", cluster, pod, severity: "warning" }, ...extra };
}

/** The Alert Group of the Alert with the label pod, as the Integration's Alerts view names it. */
async function groupOf(pod: string): Promise<{ id: string; number: number }> {
  const admin = await adminApi();
  try {
    const page = await admin.call<{ items: { alert_group?: { id: string; number: number } }[] }>(
      "GET",
      `/api/v1/integrations/${integrationId}/alerts?label=${encodeURIComponent(`pod="${pod}"`)}`,
    );
    const group = page.items[0]?.alert_group;
    expect(group, `the alert group of ${pod}`).toBeDefined();
    return group ?? { id: "", number: 0 };
  } finally {
    await admin.dispose();
  }
}

async function readGroup(
  id: string,
): Promise<{ status: string; reopen_count: number; severity_level: string }> {
  const admin = await adminApi();
  try {
    return await admin.call("GET", `/api/v1/alert-groups/${id}`);
  } finally {
    await admin.dispose();
  }
}

/**
 * Saves the Route's editor and waits for its PUT to answer 200 and for the editor to leave for the list, which it does
 * only after the save: a page.goto before then drops or aborts the PUT, and the Route keeps its old values.
 */
async function saveRoute(page: Page): Promise<void> {
  const [saved] = await Promise.all([
    page.waitForResponse(
      (r) =>
        new URL(r.url()).pathname === `/api/v1/routes/${routeId}` && r.request().method() === "PUT",
    ),
    page.getByRole("button", { name: "Save" }).click(),
  ]);
  expect(saved.status()).toBe(200);
  await expect(page).toHaveURL(/\/routes$/);
}

function routeRow(page: Page) {
  return page
    .getByTestId("route-row")
    .filter({ has: page.getByRole("link", { name: "ag-db", exact: true }) });
}

function entry(page: Page, text: string) {
  return page.getByTestId("timeline-entry").filter({
    has: page.getByTestId("timeline-text").getByText(text, { exact: true }),
  });
}

test.afterAll(async () => {
  if (routeId !== "") {
    await deleteRoute(routeId);
  }
});

test("shows the header, notices, Alerts, labels, Timeline and previous Alert Groups", async ({
  page,
}) => {
  test.setTimeout(240_000);
  const csp = watchCsp(page);
  integrationId = await fakeIntegration("ag-page");
  routeId = await createRoute("ag-db", "ag-db", ["alertname", "cluster"]);
  await fam("PUT", "/groups/agd", {
    receiver: "ag-page",
    route: "{}",
    labels: { alertname: "DiskFull" },
  });
  await fam(
    "PUT",
    "/groups/agd/alerts/i1",
    db("a", "i1", {
      annotations: { summary: "Disk on i1 is full", description: "Free space below 5 %" },
    }),
  );
  await fam("PUT", "/groups/agd/alerts/i2", db("a", "i2"));
  await fam("PUT", "/groups/agd/alerts/j1", db("b", "j1"));
  await notify(integrationId, "agd", { reason: "first notification" });
  const g1 = await groupOf("i1");
  const g2 = await groupOf("j1");

  // A Replacement: i2 goes, i2b differs from it only in pod.
  await fam("DELETE", "/groups/agd/alerts/i2");
  await fam("PUT", "/groups/agd/alerts/i2b", db("a", "i2b"));
  await notify(integrationId, "agd", { reason: "new alerts added" });

  // Cluster b resolves by Alertmanager.
  await fam("PUT", "/groups/agd/alerts/j1", db("b", "j1", { status: "resolved" }));
  await notify(integrationId, "agd", { reason: "some alerts resolved" });
  await expect.poll(async () => (await readGroup(g2.id)).status).toBe("resolved");

  await signInAdmin(page);

  // 6. Resolved by the system, with the reason.
  await page.goto(`/alert-groups/${g2.id}`);
  await expect(page.getByTestId("alert-group-status")).toHaveText("Resolved");
  await expect(page.getByTestId("alert-group-resolution")).toHaveText(
    "Resolved: Resolved by Alertmanager",
  );
  await expect(entry(page, "Resolved: Resolved by Alertmanager")).toHaveCount(1);

  // 5. The Replacement: the notice, and "Alert replaced" in the Timeline, Quiet.
  await page.goto(`/alert-groups/${g1.id}`);
  await expect(page.getByRole("heading", { name: "DiskFull", level: 1 })).toBeVisible();
  await expect(page.getByTestId("alert-group-number")).toHaveText(`#${g1.number}`);
  await expect(page.getByTestId("alert-group-summary")).toHaveText("Disk on i1 is full");
  await expect(page.getByTestId("fact-route")).toContainText("ag-db");
  await expect(page.getByTestId("fact-integrations")).toContainText("ag-page");
  await expect(page.getByTestId("fact-severity")).toContainText("warning");
  await expect(page.getByTestId("notice-replacement")).toContainText(REPLACEMENT);
  await expect(
    page.getByTestId("notice-replacement").getByRole("link", { name: /^How to fix: / }),
  ).toHaveText("How to fix");
  const fix = page
    .getByTestId("notice-replacement")
    .getByRole("link", { name: "How to fix: Replacement (opens in a new tab)", exact: true });
  const href = new URL((await fix.getAttribute("href")) ?? "");
  expect(href.origin + href.pathname + href.hash).toBe(
    "https://muster-io.github.io/muster/latest/integrations/alertmanager/#instance-labels-in-informational-alerts",
  );
  const replaced = entry(page, "Alert replaced");
  await expect(replaced).toHaveCount(1);
  await expect(replaced.getByTestId("replaced-label")).toHaveText("pod");
  await expect(replaced.getByTestId("timeline-loud")).toHaveCount(0);
  await expect(replaced.getByTestId("timeline-actor")).toHaveText("Muster");
  const created = entry(page, "Alert Group created");
  await expect(created.getByTestId("timeline-loud")).toHaveText("Loud");
  await expect(created.getByTestId("timeline-mentions")).toHaveText("Mentions: new_alert_group");

  // The Alerts, firing first; the details of one open by a click with its annotations, summary first.
  const alerts = page.getByTestId("alert-group-alerts").getByTestId("alert");
  await expect(alerts.first().getByTestId("alert-state")).toHaveText("Firing");
  const i1 = alerts.filter({ hasText: "pod=i1" });
  await i1.getByText("Details", { exact: true }).click();
  await expect(i1.getByTestId("alert-annotation")).toHaveText([
    "Disk on i1 is full",
    "Free space below 5 %",
  ]);
  // The common labels and annotations: summary and description first.
  await expect(page.getByTestId("group-labels")).toContainText("cluster=a");
  await expect(page.getByTestId("common-labels")).toContainText("team=ag-db");
  // The Firing and Resolved filter.
  await page.getByTestId("alert-group-alerts").getByRole("tab", { name: "Resolved" }).click();
  // i2 still fires until Muster sees it gone: nothing has resolved yet.
  await expect(
    page.getByTestId("alert-group-alerts").getByText("No resolved alerts."),
  ).toBeVisible();
  await page.getByTestId("alert-group-alerts").getByRole("tab", { name: "All" }).click();
  await expect(alerts).toHaveCount(3);
  // The Timeline by kind and oldest first.
  await page.getByTestId("timeline").getByRole("button", { name: "Alerts" }).click();
  await expect(entry(page, "Alert Group created")).toHaveCount(0);
  await expect(entry(page, "Alert replaced")).toHaveCount(1);
  await page.getByTestId("timeline").getByRole("button", { name: "Alerts" }).click();
  await page.getByLabel("Order").selectOption("asc");
  await expect(page.getByTestId("timeline-text").first()).toHaveText("Alert Group created");
  await expectNoHorizontalScroll(page);
  await shot(page, "alert-group-page-replacement");

  // 5. A Reopen within the window: "🔁 Reopened ×1", and a Loud "Reopened" mentioning reopen.
  await advance(480);
  await fam("PUT", "/groups/agd/alerts/j1", db("b", "j1", { status: "firing", starts_at: "now" }));
  await notify(integrationId, "agd", { reason: "new alerts added" });
  await expect.poll(async () => (await readGroup(g2.id)).reopen_count).toBe(1);
  await page.goto(`/alert-groups/${g2.id}`);
  await expect(page.getByTestId("reopen-count")).toHaveText("🔁 Reopened ×1");
  const reopened = entry(page, "Reopened");
  await expect(reopened.getByTestId("timeline-loud")).toHaveText("Loud");
  await expect(reopened.getByTestId("timeline-mentions")).toHaveText("Mentions: reopen");

  // A new Alert Group with the same key after the window lists the earlier one as a previous Alert Group.
  await fam("PUT", "/groups/agd/alerts/j1", db("b", "j1", { status: "resolved" }));
  await notify(integrationId, "agd", { reason: "some alerts resolved" });
  await advance(960);
  await expect
    .poll(async () =>
      Number(
        (await sql(`SELECT count(*) AS n FROM timers WHERE kind = 'reopen_window_end'`)).rows[0]?.n,
      ),
    )
    .toBe(0);
  await fam("PUT", "/groups/agd/alerts/j3", db("b", "j3"));
  await notify(integrationId, "agd", { reason: "new alerts added" });
  const g3 = await groupOf("j3");
  expect(g3.number).toBeGreaterThan(g2.number);

  // 6. Previous Alert Groups: the earlier #N, resolved, with its duration.
  await page.goto(`/alert-groups/${g3.id}`);
  const previous = page.getByTestId("related-alert-group");
  await expect(previous).toHaveCount(1);
  await expect(previous.getByRole("link")).toHaveText(`#${g2.number}`);
  await expect(previous.getByTestId("alert-group-status")).toHaveText("Resolved");
  await expect(previous.getByTestId("related-duration")).toHaveText(/^\d+ (s|min|h)/);
  await expect(previous).toContainText("Resolved: Resolved by Alertmanager");
  await shot(page, "alert-group-page-previous");
  await previous.getByRole("link").click();
  await expect(page.getByTestId("alert-group-number")).toHaveText(`#${g2.number}`);

  // 7. Details removed by retention: the resolved g2 as 91 days old. The shared development clock is not moved that
  // far, as the later specs keep dates relative to the real time; test/e2e covers the clock path.
  await fixtureWrite(
    `UPDATE alert_groups SET created_at = created_at - interval '91 days',
       resolved_at = resolved_at - interval '91 days', last_changed_at = last_changed_at - interval '91 days'
     WHERE public_id = $1`,
    [g2.id],
  );
  await page.goto(`/alert-groups/${g2.id}`);
  await expect(page.getByTestId("notice-details_removed")).toHaveText(REMOVED);
  await expect(page.getByTestId("alert-group-alerts")).toHaveCount(0);
  await expect(page.getByTestId("alert-group-deliveries")).toHaveCount(0);
  await expect(page.getByTestId("alert-group-title")).toHaveText("DiskFull");
  await shot(page, "alert-group-page-details-removed");
  expect(csp).toEqual([]);
});

test("a raised Minimum severity of the Route makes an acknowledged warning Alert Group critical", async ({
  page,
}) => {
  const csp = watchCsp(page);
  await fam("PUT", "/groups/agm", {
    receiver: "ag-page",
    route: "{}",
    labels: { alertname: "DiskSlow" },
  });
  await fam("PUT", "/groups/agm/alerts/m1", db("m", "m1"));
  await notify(integrationId, "agm", { reason: "first notification" });
  const group = await groupOf("m1");
  const admin = await adminApi();
  try {
    await admin.call("POST", `/api/v1/alert-groups/${group.id}/acknowledge`);
  } finally {
    await admin.dispose();
  }
  await signInAdmin(page);
  await page.goto(`/alert-groups/${group.id}`);
  await expect(page.getByTestId("fact-severity")).toContainText("warning");
  await expect(page.getByTestId("alert-group-status")).toHaveText("Acknowledged");

  try {
    // The Minimum severity critical on the Route's page, then Save.
    await page.goto(`/routes/${routeId}`);
    await page.getByTestId("route-minimum-severity").selectOption("critical");
    await saveRoute(page);
    await expect(routeRow(page).getByTestId("route-minimum-severity")).toHaveText(
      "Minimum severity: critical",
    );
    // The open Alert Groups of the Route are raised in the background: the page opens once the server has done it.
    await expect.poll(async () => (await readGroup(group.id)).severity_level).toBe("critical");

    await page.goto(`/alert-groups/${group.id}`);
    await expect(page.getByTestId("fact-severity")).toContainText("critical");
    await expect(page.getByTestId("alert-group-status")).toHaveText("Acknowledged");
    await expect(entry(page, "Became Urgent: Minimum severity of the Route")).toHaveCount(1);
    await shot(page, "alert-group-page-minimum-severity");
  } finally {
    // The Route is shared with the next test: back to no Minimum severity.
    await page.goto(`/routes/${routeId}`);
    await page.getByTestId("route-minimum-severity").selectOption("none");
    await saveRoute(page);
    await expect(routeRow(page)).toHaveCount(1);
    await expect(routeRow(page).getByTestId("route-minimum-severity")).toHaveCount(0);
  }
  expect(csp).toEqual([]);
});

const BILLING = 'namespace=~"checkout|billing"';

test("shows the Teams of an Alert Group in its header, Timeline and Alerts", async ({ page }) => {
  test.setTimeout(240_000);
  const csp = watchCsp(page);
  const { pay, sea } = teamSlugs("AT");
  const admin = await adminApi();
  await removeIntegration(admin, "ag-teams");
  await removeTeamsBySlug(admin, [pay, sea]);
  await admin.dispose();
  try {
    // Teams pay (by the Team label and, once it has the matcher, by namespace) and sea; Alert Groups of their slugs,
    // team="Payments" (no Team) and namespace="billing".
    const seed = await seedTeamAlerts("ag-teams", "AT");
    const paymentsGroup = await alertGroupOf(seed.integrationId, seed.name("Payments"));
    const billingGroup = await alertGroupOf(seed.integrationId, seed.name("Billing"));
    const capitalGroup = await alertGroupOf(seed.integrationId, seed.name("Capital"));
    const matcher = await adminApi();
    await setTeamMatchers(matcher, pay, [
      { label: "namespace", op: "=~", value: "checkout|billing" },
    ]);
    await matcher.dispose();
    await signInAdmin(page);

    // 5. The header: "Teams: <team> — by the Team label"; the Timeline: "<team> joined — by the Team label".
    await page.goto(`/alert-groups/${paymentsGroup}`);
    await expect(page.getByTestId("alert-group-teams")).toContainText(
      `Teams: ${pay} — by the Team label`,
    );
    const link = page.getByTestId("alert-group-teams").getByRole("link", { name: pay });
    await expect(link).toHaveAttribute("href", /\/teams\/TM/);
    const teamId = ((await link.getAttribute("href")) ?? "").split("/").pop() ?? "";
    expect(teamId).toMatch(/^TM/);
    await expect(entry(page, `${pay} joined — by the Team label`)).toHaveCount(1);
    await expect(page.getByTestId("alert-group-alerts").getByTestId("alert-teams")).toContainText(
      `${pay} — by the Team label`,
    );
    await shot(page, "alert-group-page-teams");

    // A Team matcher brings the Team to the Alert Group of namespace="billing", which has no Team label.
    await expect(async () => {
      await page.goto(`/alert-groups/${billingGroup}`);
      await expect(page.getByTestId("alert-group-teams")).toContainText(
        `${pay} — by the matcher ${BILLING}`,
        { timeout: 3_000 },
      );
    }).toPass({ timeout: 60_000 });
    await expect(entry(page, `${pay} joined — by the matcher ${BILLING}`)).toHaveCount(1);

    // A value of the Team label that names no Team: the Timeline says so, and the header has no Teams.
    await page.goto(`/alert-groups/${capitalGroup}`);
    await expect(entry(page, "No Team has the value Payments of the Team label")).toHaveCount(1);
    await expect(page.getByTestId("alert-group-teams")).toHaveCount(0);

    // A deleted Team stays among the Teams of the Alert Group, marked as deleted: the Team the header linked.
    const gone = await adminApi();
    await gone.call("DELETE", `/api/v1/teams/${teamId}`);
    await gone.dispose();
    await page.goto(`/alert-groups/${paymentsGroup}`);
    await expect(page.getByTestId("alert-group-teams")).toContainText(
      `${pay} (deleted) — by the Team label`,
    );
    await expect(page.getByTestId("alert-group-teams").getByRole("link")).toHaveCount(0);

    // In Russian.
    await page.goto("/profile");
    await page.getByLabel("Language").selectOption("ru");
    await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
    await page.goto(`/alert-groups/${paymentsGroup}`);
    await expect(page.getByTestId("alert-group-teams")).toContainText(
      `Команды: ${pay} (удалена) — по метке команды`,
    );
    await expect(entry(page, `${pay} (удалена) добавлена — по метке команды`)).toHaveCount(1);
    await page.goto(`/alert-groups/${capitalGroup}`);
    await expect(entry(page, "Нет команды со значением Payments метки команды")).toHaveCount(1);
    await shot(page, "alert-group-page-teams-ru");
  } finally {
    // The language of the Admin goes back to the browser's, and the Teams and the Integration are gone, whatever happened.
    const cleanup = await adminApi();
    const me = await cleanup.call<{ user: { name: string } }>("GET", "/api/v1/me");
    await cleanup.call("PUT", "/api/v1/me", { name: me.user.name, language: null });
    await removeIntegration(cleanup, "ag-teams");
    await removeTeamsBySlug(cleanup, [pay, sea]);
    await cleanup.dispose();
  }
  expect(csp).toEqual([]);
});

test("shows the page in Russian", async ({ page }) => {
  const csp = watchCsp(page);
  const admin = await adminApi();
  const { token } = await admin.createUser("ag-vera", "viewer");
  await admin.call("POST", "/api/v1/password-setups", { token, password: "ag-vera-password-1" });
  await admin.dispose();
  await signIn(page, "ag-vera", "ag-vera-password-1");
  await page.goto("/profile");
  await page.getByLabel("Language").selectOption("ru");
  await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
  const g1 = await groupOf("i1");
  await page.goto(`/alert-groups/${g1.id}`);
  await expect(page.getByTestId("alert-group-status")).toHaveText("Горит");
  await expect(page.getByTestId("notice-replacement")).toHaveText(
    "Алерты заменились, потому что изменилась метка pod. Стоит убрать метки экземпляра из правила, например without(pod, instance). Как исправить",
  );
  await expect(entry(page, "Алерт заменён")).toHaveCount(1);
  await expect(entry(page, "Группа алертов создана").getByTestId("timeline-loud")).toHaveText(
    "Громко",
  );
  await expect(page.getByRole("heading", { name: "Хронология" })).toBeVisible();
  await shot(page, "alert-group-page-ru");
  await page.goto("/alert-groups");
  await expect(page.getByRole("heading", { name: "Группы алертов", level: 1 })).toBeVisible();
  await expect(page.getByRole("tab", { name: /^Открытые \d+$/ })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await shot(page, "alert-group-list-ru");
  expect(csp).toEqual([]);
});

test("the Timeline shows a Mention not delivered with the person, the entry, the event and the reason, in English and Russian", async ({
  browser,
  page,
}) => {
  test.setTimeout(150_000);
  const seed = await seedMentions("mga-");
  const csp = watchCsp(page);
  try {
    await signInAdmin(page);
    await page.goto(`/alert-groups/${seed.alertGroupId}`);
    const undelivered = entry(page, "Mention not delivered in mga-payments-notice");
    await expect(undelivered).toHaveCount(1);
    await expect(undelivered.getByTestId("mention-person")).toHaveText("@petr");
    await expect(undelivered.getByTestId("mention-entry")).toHaveText(
      "On-call of the Team from the label",
    );
    await expect(undelivered.getByTestId("mention-event")).toHaveText("New Alert Group");
    await expect(undelivered.getByTestId("mention-reason")).toHaveText("has no linked account");
    await shot(page, "alert-group-mention-not-delivered");
    expect(csp).toEqual([]);

    // A reader of Russian at phone width reads the same entry.
    const context = await browser.newContext({ viewport: { width: 360, height: 800 } });
    const ru = await context.newPage();
    const ruCsp = watchCsp(ru);
    await signIn(ru, "ag-vera", "ag-vera-password-1");
    await ru.goto(`/alert-groups/${seed.alertGroupId}`);
    const ruEntry = entry(ru, "Упоминание не доставлено в mga-payments-notice");
    await expect(ruEntry).toHaveCount(1);
    await expect(ruEntry.getByTestId("mention-person")).toHaveText("@petr");
    await expect(ruEntry.getByTestId("mention-entry")).toHaveText("Дежурный команды из метки");
    await expect(ruEntry.getByTestId("mention-event")).toHaveText("Новая группа");
    await expect(ruEntry.getByTestId("mention-reason")).toHaveText("нет привязки");
    await expectNoHorizontalScroll(ru);
    await shot(ru, "alert-group-mention-not-delivered-ru-360");
    expect(ruCsp).toEqual([]);
    await context.close();
  } finally {
    const admin = await adminApi();
    try {
      await removeMentions(admin, "mga-");
    } finally {
      await admin.dispose();
    }
  }
});

/** The entries of the Timeline whose text holds a text. */
function timelineText(page: Page, text: string) {
  return page.getByTestId("timeline-entry").filter({ hasText: text });
}

// Scenario 2 of C-32 (Verification of the story "Running chains and Assignees on the Alert Group page…"): the firing
// warning Alert Group KubernetesContainerOOMKilled of the Team payments, on a Route whose chain "devops" Pages ivan and
// whose Team chain "payments" Pages petr and olga, who has no Mattermost Account link. Both chains run: ivan and petr are
// its Assignees with their Teams. The page names the chains with their steps and the next one due, the Timeline
// of "Escalation chains" shows each Page, the Page that was not delivered and the step that was skipped, and ivan's
// acknowledgement reads "Acknowledged by @ivan · Escalation chains stopped" with the chains stopped. A reader of Russian
// at 360 px reads the same, and the page does not scroll sideways.
test.describe("running chains and Assignees", () => {
  test.describe.configure({ mode: "serial" });
  let assign: AssigneeSeed;

  test.beforeAll(async () => {
    test.setTimeout(240_000);
    assign = await seedAssignees("asp");
    await waitAssignees(assign.groupId, 2);
    // Ten minutes on, step 3 of the chain "payments", which is only for critical, is skipped for this warning.
    await advance(700);
    const admin = await adminApi();
    try {
      await expect
        .poll(
          async () => {
            const timeline = await admin.call<{ items: { event: string }[] }>(
              "GET",
              `/api/v1/alert-groups/${assign.groupId}/timeline?kind=escalation&limit=200`,
            );
            return timeline.items.some((e) => e.event === "escalation_step_skipped");
          },
          { timeout: 60_000 },
        )
        .toBe(true);
    } finally {
      await admin.dispose();
    }
  });

  test.afterAll(async () => {
    await dropAssignees("asp");
  });

  test("the page names the running chains, the Assignees with their Teams and the entries of the chains", async ({
    page,
  }) => {
    const csp = watchCsp(page);
    // The page reads no chain: the Timeline's words come from its entries, the condition of a skipped step from its
    // run's own copy of the step and the messengers of an undelivered Page from the Destinations it wrote in.
    const chainReads: string[] = [];
    page.on("request", (request) => {
      const path = new URL(request.url()).pathname;
      if (/^\/api\/v1\/escalation-chains\/[^/]+$/.test(path)) {
        chainReads.push(path);
      }
    });
    await signIn(page, assign.logins.ivan, TEAM_SPEC_PASSWORD);
    await page.goto(`/alert-groups/${assign.groupId}`);

    const chains = page.getByTestId("alert-group-chains");
    await expect(
      chains.getByRole("heading", { name: "Escalation chains", level: 2 }),
    ).toBeVisible();
    const devops = chains
      .getByTestId("alert-group-chain")
      .filter({ hasText: assign.chains.devops });
    const payments = chains
      .getByTestId("alert-group-chain")
      .filter({ hasText: assign.chains.payments });
    await expect(devops.getByRole("link", { name: assign.chains.devops })).toHaveAttribute(
      "href",
      /^\/escalation-chains\/EC/,
    );
    await expect(devops.getByTestId("alert-group-chain-state")).toHaveText(
      /^step 2 · next step at .+/,
    );
    await expect(payments.getByTestId("alert-group-chain-state")).toHaveText(
      /^step 4 · next step at .+/,
    );
    const learn = chains.getByRole("link", {
      name: "Learn more: Escalation chains and Assignees of an Alert Group (opens in a new tab)",
    });
    const target = new URL((await learn.getAttribute("href")) ?? "");
    expect(target.pathname).toBe("/muster/latest/concepts/escalation-chains/");
    expect(target.hash).toBe("#assignees");

    const assignees = page.getByTestId("alert-group-assignees");
    await expect(assignees).toContainText("Assignees: ");
    await expect(assignees).toContainText(`@${assign.logins.ivan} (${assign.teams.devops})`);
    await expect(assignees).toContainText(`@${assign.logins.petr} (${assign.teams.payments})`);
    await expect(assignees).not.toContainText(assign.logins.olga);

    // The Timeline of "Escalation chains": each Page, the Page that was not delivered, the step that was skipped.
    await page
      .getByTestId("timeline")
      .getByRole("button", { name: "Escalation chains", exact: true })
      .click();
    // The first step of "payments" Pages petr and olga together: one entry names both, and a second one that olga's
    // Page was not delivered.
    await expect(
      timelineText(
        page,
        `Step 1 · ${assign.chains.payments}: Paged @${assign.logins.petr}, @${assign.logins.olga}, normal`,
      ),
    ).toHaveCount(1);
    await expect(
      timelineText(page, `Step 1 · ${assign.chains.devops}: Paged @${assign.logins.ivan}, normal`),
    ).toHaveCount(1);
    await expect(
      timelineText(
        page,
        `Page not delivered: @${assign.logins.olga} has no linked Mattermost account`,
      ),
    ).toHaveCount(1);
    await expect(timelineText(page, "Step 3 skipped: only for critical")).toHaveCount(1);
    await expect(timelineText(page, "Assignees: ").first()).toBeVisible();
    expect(chainReads).toEqual([]);
    await shot(page, "alert-group-chains-and-assignees");
    expect(csp).toEqual([]);
  });

  test("a reader of Russian at 360 px reads the same, with no horizontal scrolling", async ({
    browser,
  }) => {
    const context = await browser.newContext({ viewport: { width: 360, height: 800 } });
    const ru = await context.newPage();
    const csp = watchCsp(ru);
    await signIn(ru, assign.logins.olga, TEAM_SPEC_PASSWORD);
    await ru.goto("/profile");
    await ru.getByLabel("Language").selectOption("ru");
    await expect(ru.getByRole("navigation", { name: "Основная" })).toBeVisible();

    await ru.goto(`/alert-groups/${assign.groupId}`);
    const chains = ru.getByTestId("alert-group-chains");
    await expect(
      chains.getByRole("heading", { name: "Цепочки эскалации", level: 2 }),
    ).toBeVisible();
    await expect(
      chains
        .getByTestId("alert-group-chain")
        .filter({ hasText: assign.chains.devops })
        .getByTestId("alert-group-chain-state"),
    ).toHaveText(/^шаг 2 · следующий шаг в .+/);
    await expect(ru.getByTestId("alert-group-assignees")).toContainText(
      `Назначенные: @${assign.logins.ivan} (${assign.teams.devops})`,
    );
    await expect(chains.getByRole("link", { name: /^Подробнее: / })).toBeVisible();
    await ru
      .getByTestId("timeline")
      .getByRole("button", { name: "Цепочки эскалации", exact: true })
      .click();
    await expect(
      timelineText(
        ru,
        `Шаг 1 · ${assign.chains.payments}: Позвала @${assign.logins.petr}, @${assign.logins.olga}, обычно`,
      ),
    ).toHaveCount(1);
    await expect(
      timelineText(ru, `Призыв не доставлен: у @${assign.logins.olga} нет привязки к Mattermost`),
    ).toHaveCount(1);
    await expect(timelineText(ru, "Шаг 3 пропущен: только для critical")).toHaveCount(1);
    await expectNoHorizontalScroll(ru);
    await shot(ru, "alert-group-chains-and-assignees-ru-360");
    await context.close();
    expect(csp).toEqual([]);
  });

  test("an acknowledgement stops the chains: the header names the Owner without a Team and the chains read stopped", async ({
    page,
  }) => {
    const csp = watchCsp(page);
    await signIn(page, assign.logins.ivan, TEAM_SPEC_PASSWORD);
    await page.goto(`/alert-groups/${assign.groupId}`);
    await expect(page.getByTestId("alert-group-assignees")).toBeVisible();
    await page.getByTestId("command-acknowledge").click();
    await expect(page.getByTestId("alert-group-owner")).toHaveText(
      `Acknowledged by @${assign.logins.ivan} · Escalation chains stopped`,
    );
    await expect(page.getByTestId("alert-group-assignees")).toHaveCount(0);
    const states = page.getByTestId("alert-group-chain-state");
    await expect(states).toHaveCount(2);
    await expect(states.first()).toHaveText("stopped");
    await expect(states.last()).toHaveText("stopped");
    // The Timeline says the Assignees are gone.
    await page
      .getByTestId("timeline")
      .getByRole("button", { name: "Escalation chains", exact: true })
      .click();
    await expect(timelineText(page, "No Assignees any more").first()).toBeVisible();
    await expectNoHorizontalScroll(page);
    expect(csp).toEqual([]);
  });
});

test("the Timeline shows both direct messages of a step in English and Russian", async ({
  page,
}) => {
  test.setTimeout(120_000);
  let unlinked = "";
  await withDirectPages(
    page,
    7751,
    "both",
    async ({ group, admin, seed, userId, telegram }, ru) => {
      await checkDirectTimeline(page, group, ru);
      // A stored action loses its link. The other action of this very step still delivers.
      if (!ru) {
        await admin.call("DELETE", `/api/v1/users/${userId}/account-links/${telegram}`);
        await advance(2);
        const alertname = seed.alertName("Unlinked");
        await seed.fire([{ alertname, team: seed.slugs.pay, severity: "warning" }]);
        unlinked = await alertGroupOf(seed.integrationId, alertname);
        await expect
          .poll(
            async () => {
              const { items } = await admin.call<{
                items: { direct_connection?: { type: string }; outcome?: string }[];
              }>("GET", `/api/v1/alert-groups/${unlinked}/timeline?kind=escalation`);
              return items.find((item) => item.direct_connection?.type === "mattermost")?.outcome;
            },
            { timeout: 60_000 },
          )
          .toBe("delivered");
      }
      await page.goto(`/alert-groups/${unlinked}`);
      const step = `${ru ? "Шаг" : "Step"} 1 · ${seed.prefix}-direct: `;
      await expect(
        timelineText(
          page,
          step +
            (ru
              ? "Личное сообщение Anna пропущено: привязка аккаунта удалена"
              : "Direct message to Anna skipped: the account link was deleted"),
        ),
      ).toHaveCount(1);
      await expect(
        timelineText(
          page,
          step +
            (ru
              ? "Личное сообщение Anna в Mattermost: доставлено"
              : "Direct message to Anna in Mattermost: delivered"),
        ),
      ).toHaveCount(1);
    },
  );
});
