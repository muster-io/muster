// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Maintenance windows in the web UI against `muster dev`: Verification steps 1 to 7 and 9 of their story; step 8, 360
// px wide and in Russian, is in phone-width.spec.ts. The Team "payments-mw" has nobody in it; the fake Alertmanager
// sends its Alerts (team="payments-mw") through the Integration "mw-team" and other Alerts through "am-prod-mw". The
// Admin starts a window on the Team from the preset "30 minutes": the banner names its end and no Alert Group, then one
// kept back as soon as Muster made it, without a reload; the Responder "mw-rita", who is not in the Team, ends it from
// the Team page and the page "Maintenance windows" lists it as ended. On "am-prod-mw" a window of "1 hour" counts the
// Alert Group of the Integration kept back; a window planned for next Saturday 02:00–04:00 is listed as planned and
// deleted; an end before the start is refused at the End field. The Route page has the same section; the Viewer
// "mw-vera" sees the list and the sections without a button; the Audit log has `maintenance_window.created` and
// `maintenance_window.updated` with their diff and names the Responder.
//
// Kept-back Alert Groups, Verification steps 1, 3 and 4 of their story (2 is in alert-group-list.spec.ts, 5 in
// phone-width.spec.ts): the Team "payments-kb" reaches the Destination "kb-alerts" through the Route "kb-route". An
// Alert Group of the Team made during a window of it shows on its page why it is kept back, with a link to the Team
// page, where "End now" closes the window; its page then has no banner, and its Timeline says that the window was
// closed early. A window that the development clock ends takes the banner away without a reload; an Alert Group that
// becomes Urgent under a window that lets Urgent Alert Groups through is released; one resolved during a window reads
// "Not posted: resolved during a Maintenance window" once the window is closed.

import { type Locator, type Page, expect, test } from "@playwright/test";

import {
  TEAM_SPEC_PASSWORD,
  adminApi,
  advance,
  alertGroupOf,
  alignBrowserClock,
  berlinDay,
  berlinStamp,
  clearWindows,
  createRoute,
  deleteRoute,
  devClockOffset,
  ensureLocalUser,
  ensureTeam,
  expectNoHorizontalScroll,
  fakeIntegration,
  fam,
  fireAlert,
  notify,
  removeConnection,
  removeIntegration,
  removeRoute,
  removeTeamsBySlug,
  shot,
  signIn,
  signInAdmin,
  watchCsp,
  windowTimeText,
  windowsOf,
} from "./support";

test.describe.configure({ mode: "serial" });

const TEAM = "payments-mw";
const TEAM_INTEGRATION = "mw-team";
const AM_PROD = "am-prod-mw";
const RITA = "mw-rita";
const VERA = "mw-vera";
const TEAM_HINT =
  "Keeps back an Alert Group only while every Team of its Alerts is in a Maintenance window: Alert Groups shared with Teams outside a window are still delivered.";
const END_REFUSED =
  "The end must be after the start and after now, at most 7 days after the start.";

/** A token of this run in the Alert names, so that a rerun on the same database makes new Alert Groups. */
const run = Math.random().toString(36).slice(2, 7);
const ids = { team: "", teamIntegration: "", amProd: "", route: "" };

async function businessNow(): Promise<Date> {
  return new Date(Date.now() + (await devClockOffset()) * 1000);
}

/** The day of next Saturday in Berlin after the business clock's today, as YYYY-MM-DD. */
function nextSaturday(now: Date): string {
  const noon = new Date(`${berlinDay(now)}T12:00:00Z`);
  const ahead = (6 - noon.getUTCDay() + 7) % 7 || 7;
  noon.setUTCDate(noon.getUTCDate() + ahead);
  return noon.toISOString().slice(0, 10);
}

function section(page: Page): Locator {
  return page.getByTestId("maintenance-windows-section");
}

function banner(page: Page): Locator {
  return page.getByTestId("maintenance-banner");
}

function windows(page: Page): Locator {
  return section(page).getByTestId("maintenance-window");
}

/** Starts a window from a preset on the open page and returns its end as the API reads it. */
async function startFromPreset(
  page: Page,
  objectId: string,
  preset: string,
  reason: string,
): Promise<string> {
  await section(page).getByRole("button", { name: "Start maintenance", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Start maintenance" });
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole("group", { name: "How long" })).toContainText(
    "30 minutes1 hour2 hours4 hoursUntil",
  );
  await dialog.getByText(preset, { exact: true }).click();
  await dialog.getByLabel("Reason").fill(reason);
  await dialog.getByRole("button", { name: "Start maintenance", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  const admin = await adminApi();
  try {
    let end = "";
    await expect
      .poll(async () => {
        end = (await windowsOf(admin, objectId, "active"))[0]?.end ?? "";
        return end;
      })
      .not.toBe("");
    return end;
  } finally {
    await admin.dispose();
  }
}

test.beforeAll(async () => {
  const admin = await adminApi();
  try {
    await ensureLocalUser(admin, RITA, "responder");
    await ensureLocalUser(admin, VERA, "viewer");
    ids.team = await ensureTeam(admin, TEAM);
    await removeIntegration(admin, TEAM_INTEGRATION);
    await removeIntegration(admin, AM_PROD);
  } finally {
    await admin.dispose();
  }
  ids.teamIntegration = await fakeIntegration(TEAM_INTEGRATION);
  ids.amProd = await fakeIntegration(AM_PROD);
  ids.route = await createRoute(`mw-route-${run}`, `mw-route-${run}`, ["alertname"]);
});

test.afterAll(async () => {
  const admin = await adminApi();
  try {
    for (const id of [ids.team, ids.amProd, ids.route]) {
      if (id !== "") {
        await clearWindows(admin, id);
      }
    }
  } finally {
    await admin.dispose();
  }
  if (ids.route !== "") {
    await deleteRoute(ids.route);
  }
});

test("the Team page starts a window from a preset, counts an Alert Group kept back live, and a Responder outside the Team ends it", async ({
  page,
  browser,
}) => {
  test.setTimeout(150_000);
  const csp = watchCsp(page);
  await signInAdmin(page);
  await alignBrowserClock(page);

  // 1. The section "Maintenance windows" with the hint about every Team of an Alert Group.
  await page.goto(`/teams/${ids.team}`);
  await expect(
    section(page).getByRole("heading", { name: "Maintenance windows", level: 2 }),
  ).toBeVisible();
  await expect(page.getByTestId("maintenance-team-hint")).toHaveText(TEAM_HINT);
  await expect(page.getByTestId("maintenance-windows-empty")).toHaveText(
    "No active or planned Maintenance windows.",
  );
  await expect(banner(page)).toHaveCount(0);

  // 2. "Start maintenance" → "30 minutes", "deploy": the banner and one active window with "End now" and "Change".
  const end = await startFromPreset(page, ids.team, "30 minutes", "deploy");
  const until = windowTimeText(end, await businessNow());
  await expect(banner(page)).toHaveText(
    `In a Maintenance window until ${until}: 0 Alert Groups kept back.`,
  );
  await expect(windows(page)).toHaveCount(1);
  const row = windows(page).first();
  await expect(row.getByTestId("maintenance-window-state")).toHaveText("Active");
  await expect(row.getByTestId("maintenance-window-reason")).toHaveText("deploy");
  await expect(row.getByTestId("maintenance-window-opener")).toHaveText("Opened by admin");
  await expect(row.getByRole("button", { name: "End now" })).toBeVisible();
  await expect(row.getByRole("button", { name: "Change" })).toBeVisible();
  await expect(row.getByRole("button", { name: "Delete" })).toHaveCount(0);
  await expectNoHorizontalScroll(page);
  await shot(page, "maintenance-team-1280");

  // 3. An Alert Group of payments through the fake Alertmanager: the banner counts it live, without a reload.
  await fireAlert(ids.teamIntegration, TEAM_INTEGRATION, `mw-pay-${run}`, {
    alertname: `MwPayments${run}`,
    team: TEAM,
    severity: "critical",
  });
  await expect(banner(page)).toHaveText(
    `In a Maintenance window until ${until}: 1 Alert Group kept back.`,
  );
  expect(csp).toEqual([]);

  // 4. The Responder mw-rita, who is not in the Team, ends the window from the Team page.
  const context = await browser.newContext();
  const rita = await context.newPage();
  try {
    await signIn(rita, RITA, TEAM_SPEC_PASSWORD);
    await alignBrowserClock(rita);
    await rita.goto(`/teams/${ids.team}`);
    await expect(banner(rita)).toHaveText(
      `In a Maintenance window until ${until}: 1 Alert Group kept back.`,
    );
    await windows(rita).first().getByRole("button", { name: "End now" }).click();
    await expect(banner(rita)).toHaveCount(0);
    await expect(rita.getByTestId("maintenance-windows-empty")).toBeVisible();
  } finally {
    await context.close();
  }
  // The Admin's page follows the end of the window through the live hint of the Team.
  await expect(banner(page)).toHaveCount(0);

  // The page "Maintenance windows", from the main navigation, lists the window as ended.
  await page
    .getByRole("navigation", { name: "Main" })
    .getByRole("link", { name: "Maintenance windows", exact: true })
    .click();
  await expect(page).toHaveURL(/\/maintenance-windows$/);
  await expect(page.getByRole("heading", { name: "Maintenance windows", level: 1 })).toBeVisible();
  const listed = page
    .getByRole("table", { name: "Maintenance windows" })
    .getByRole("row")
    .filter({ hasText: TEAM });
  await expect(listed.first().getByTestId("maintenance-list-state")).toHaveText("Ended");
  await expect(listed.first()).toContainText("deploy");
  await expect(listed.first()).toContainText("admin");
  await page.getByLabel("State").selectOption("Ended");
  await expect(page).toHaveURL(/state=ended/);
  await page.getByLabel("Object type").selectOption("Teams");
  await expect(page).toHaveURL(/object_type=team/);
  await expect(listed.first().getByTestId("maintenance-list-state")).toHaveText("Ended");
  await listed.first().getByRole("link", { name: TEAM }).click();
  await expect(page).toHaveURL(new RegExp(`/teams/${ids.team}$`));
  await shot(page, "maintenance-list-1280");
});

test("the Integration page shows the banner with its count, lists a planned window with Delete, and refuses an end before the start at its field", async ({
  page,
}) => {
  test.setTimeout(150_000);
  const csp = watchCsp(page);
  await signInAdmin(page);
  await alignBrowserClock(page);

  // 5. "Start maintenance" with "1 hour" and an Alert Group of am-prod kept back: the banner counts it.
  await page.goto(`/integrations/${ids.amProd}`);
  await expect(
    section(page).getByRole("heading", { name: "Maintenance windows", level: 2 }),
  ).toBeVisible();
  await expect(page.getByTestId("maintenance-team-hint")).toHaveCount(0);
  const end = await startFromPreset(page, ids.amProd, "1 hour", "Alertmanager upgrade");
  const until = windowTimeText(end, await businessNow());
  await expect(banner(page)).toHaveText(
    `In a Maintenance window until ${until}: 0 Alert Groups kept back.`,
  );
  await fireAlert(ids.amProd, AM_PROD, `mw-am-${run}`, {
    alertname: `MwAmProd${run}`,
    severity: "warning",
  });
  await expect(banner(page)).toHaveText(
    `In a Maintenance window until ${until}: 1 Alert Group kept back.`,
  );
  await shot(page, "maintenance-integration-1280");
  await windows(page).first().getByRole("button", { name: "End now" }).click();
  await expect(banner(page)).toHaveCount(0);

  // "Plan a window" next Saturday 02:00–04:00: listed as planned with "Delete", which removes it.
  const saturday = nextSaturday(await businessNow());
  await section(page).getByRole("button", { name: "Plan a window", exact: true }).click();
  let dialog = page.getByRole("dialog", { name: "Plan a window" });
  await dialog.getByLabel("Start", { exact: true }).fill(`${saturday}T02:00`);
  await dialog.getByLabel("End", { exact: true }).fill(`${saturday}T04:00`);
  await expect(dialog.getByTestId("maintenance-zone")).toHaveText(
    "Times are in your time zone, Europe/Berlin.",
  );
  await shot(page, "maintenance-plan-form-1280");
  await dialog.getByRole("button", { name: "Plan a window", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  await expect(windows(page)).toHaveCount(1);
  const planned = windows(page).first();
  await expect(planned).toHaveAttribute("data-state", "planned");
  await expect(planned.getByTestId("maintenance-window-state")).toHaveText("Planned");
  const admin = await adminApi();
  try {
    const [read] = await windowsOf(admin, ids.amProd, "planned");
    if (!read) throw new Error("Missing planned Maintenance window");
    expect(berlinDay(new Date(read.start))).toBe(saturday);
    expect(berlinDay(new Date(read.end))).toBe(saturday);
    expect(berlinStamp(read.start)).toBe("Sat 02:00");
    expect(berlinStamp(read.end)).toBe("Sat 04:00");
    const start = windowTimeText(read.start, await businessNow());
    await expect(planned.getByTestId("maintenance-window-span")).toHaveText(`${start} – 04:00`);
  } finally {
    await admin.dispose();
  }
  await expect(banner(page)).toHaveCount(0);
  await expect(planned.getByRole("button", { name: "End now" })).toHaveCount(0);
  await planned.getByRole("button", { name: "Delete" }).click();
  await expect(windows(page)).toHaveCount(0);
  await expect(page.getByTestId("maintenance-windows-empty")).toBeVisible();

  // 6. An end before the start is refused at the End field.
  await section(page).getByRole("button", { name: "Plan a window", exact: true }).click();
  dialog = page.getByRole("dialog", { name: "Plan a window" });
  await dialog.getByLabel("Start", { exact: true }).fill(`${saturday}T04:00`);
  await dialog.getByLabel("End", { exact: true }).fill(`${saturday}T02:00`);
  await dialog.getByRole("button", { name: "Plan a window", exact: true }).click();
  await expect(dialog.getByTestId("maintenance-end-error")).toHaveText(END_REFUSED);
  await expect(dialog.getByLabel("End", { exact: true })).toHaveAttribute("aria-invalid", "true");
  await shot(page, "maintenance-end-refused-1280");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(windows(page)).toHaveCount(0);
  expect(csp).toEqual([]);
});

test("the Route page has the same section", async ({ page }) => {
  const csp = watchCsp(page);
  await signInAdmin(page);
  await alignBrowserClock(page);
  await page.goto(`/routes/${ids.route}`);
  await expect(
    section(page).getByRole("heading", { name: "Maintenance windows", level: 2 }),
  ).toBeVisible();
  await expect(section(page).getByRole("button", { name: "Plan a window" })).toBeVisible();
  const end = await startFromPreset(page, ids.route, "2 hours", "reindex");
  await expect(banner(page)).toHaveText(
    `In a Maintenance window until ${windowTimeText(end, await businessNow())}: 0 Alert Groups kept back.`,
  );
  await expect(windows(page).first().getByTestId("maintenance-window-state")).toHaveText("Active");
  // The Route's editor stays as it was: the window is not a change of the Route.
  await expect(page.getByTestId("route-replaced")).toHaveCount(0);
  await expectNoHorizontalScroll(page);
  await shot(page, "maintenance-route-1280");
  await windows(page).first().getByRole("button", { name: "End now" }).click();
  await expect(banner(page)).toHaveCount(0);
  expect(csp).toEqual([]);
});

test("a Viewer sees the list and the sections without a button", async ({ page }) => {
  const admin = await adminApi();
  let windowId = "";
  try {
    const now = await businessNow();
    const opened = await admin.call<{ id: string }>("POST", "/api/v1/maintenance-windows", {
      object: { type: "team", id: ids.team },
      start: now.toISOString(),
      end: new Date(now.getTime() + 60 * 60 * 1000).toISOString(),
      reason: "viewer check",
    });
    windowId = opened.id;
  } finally {
    await admin.dispose();
  }
  const csp = watchCsp(page);
  await signIn(page, VERA, TEAM_SPEC_PASSWORD);
  await alignBrowserClock(page);

  // 7. The list from the main navigation, without "End now" or "Delete".
  await page
    .getByRole("navigation", { name: "Main" })
    .getByRole("link", { name: "Maintenance windows", exact: true })
    .click();
  const table = page.getByRole("table", { name: "Maintenance windows" });
  await expect(table.getByRole("row").filter({ hasText: "viewer check" })).toHaveCount(1);
  await expect(table.getByRole("columnheader")).toHaveText([
    "Object",
    "State",
    "Start",
    "End",
    "Reason",
    "Opened by",
  ]);
  await expect(table.getByRole("button")).toHaveCount(0);

  // The Team page: the banner and the window, without "Start maintenance", "Plan a window" or a button of a window.
  await page.goto(`/teams/${ids.team}`);
  await expect(banner(page)).toBeVisible();
  await expect(windows(page)).toHaveCount(1);
  await expect(section(page).getByRole("button")).toHaveCount(0);
  // The Integration page: the section without a button.
  await page.goto(`/integrations/${ids.amProd}`);
  await expect(section(page).getByRole("heading", { name: "Maintenance windows" })).toBeVisible();
  await expect(section(page).getByRole("button")).toHaveCount(0);
  expect(csp).toEqual([]);

  const closing = await adminApi();
  try {
    await closing.call("POST", `/api/v1/maintenance-windows/${windowId}/end`);
  } finally {
    await closing.dispose();
  }
});

test("the Audit log has maintenance_window.created and maintenance_window.updated with their diff, naming the Responder", async ({
  page,
}) => {
  const csp = watchCsp(page);
  await signInAdmin(page);
  await alignBrowserClock(page);
  // 9. The entries of the Team's windows.
  await page.goto("/admin/audit-log?resource_type=maintenance_window");
  const table = page.getByRole("table", { name: "Audit log" });
  const rows = table.getByRole("row").filter({ hasText: TEAM });
  const created = rows
    .filter({ hasText: "maintenance_window.created" })
    .filter({ hasText: "deploy" });
  await expect(created).toHaveCount(1);
  await expect(created).toContainText("admin");
  await expect(created.getByTestId("audit-diff")).toContainText("Object type:");
  await expect(created.getByTestId("audit-diff")).toContainText("Team");
  await expect(created.getByTestId("audit-diff")).toContainText("Reason:");
  await expect(created.getByTestId("audit-diff")).toContainText("deploy");
  // The early close by mw-rita: the end and the time of the close.
  const updated = rows.filter({ hasText: "maintenance_window.updated" }).filter({ hasText: RITA });
  await expect(updated).toHaveCount(1);
  await expect(updated.getByTestId("audit-diff")).toContainText("End:");
  await expect(updated.getByTestId("audit-diff")).toContainText("Closed early at:");
  await shot(page, "maintenance-audit-log-1280");
  expect(csp).toEqual([]);
});

async function endWindow(id: string): Promise<void> {
  const admin = await adminApi();
  try {
    await admin.call("POST", `/api/v1/maintenance-windows/${id}/end`);
  } finally {
    await admin.dispose();
  }
}

function keptBackBanner(page: Page): Locator {
  return page.getByTestId("kept-back-banner");
}

function keptBackBadge(page: Page): Locator {
  return page.getByTestId("alert-group-header").getByTestId("kept-back-badge");
}

function entry(page: Page, text: string): Locator {
  return page.getByTestId("timeline-entry").filter({ hasText: text });
}

function deliveryState(page: Page): Locator {
  return page.getByTestId("alert-group-deliveries").getByTestId("delivery-state");
}

test.describe("kept-back Alert Groups", () => {
  test.describe.configure({ mode: "serial" });

  const KB_TEAM = "payments-kb";
  const KB_INTEGRATION = "kb-team";
  const KB_ROUTE = "kb-route";
  const KB_CONNECTION = "mm-kb";
  const KB_DESTINATION = "kb-alerts";
  const NOTHING_DELIVERED = "nothing is delivered and no Escalation chain runs.";
  const kb = { team: "", integration: "" };

  /** Removes what the tests of kept-back Alert Groups create, whatever an earlier run left. */
  async function dropKeptBack(): Promise<void> {
    const admin = await adminApi();
    try {
      const teams = await admin.call<{ items: { id: string; slug: string }[] }>(
        "GET",
        "/api/v1/teams?limit=500",
      );
      for (const team of teams.items.filter((t) => t.slug === KB_TEAM)) {
        await clearWindows(admin, team.id);
      }
      await removeRoute(admin, KB_ROUTE);
      await removeConnection(admin, KB_CONNECTION);
      await removeIntegration(admin, KB_INTEGRATION);
      await removeTeamsBySlug(admin, [KB_TEAM]);
    } finally {
      await admin.dispose();
    }
  }

  test.beforeAll(async () => {
    await dropKeptBack();
    const admin = await adminApi();
    try {
      kb.team = await ensureTeam(admin, KB_TEAM);
      const connection = await admin.call<{ id: string }>("POST", "/api/v1/connections", {
        type: "mattermost",
        name: KB_CONNECTION,
        server_url: "http://127.0.0.1:18065",
        bot_token: "mm-dev-token",
        proxy: { enabled: false },
        limiter: { limit: 50, per_seconds: 1 },
      });
      const nobody = { everyone: "none", user_ids: [], groups: [] };
      const destination = await admin.call<{ destination: { id: string } }>(
        "POST",
        "/api/v1/destinations",
        {
          type: "mattermost",
          name: KB_DESTINATION,
          connection_id: connection.id,
          team_id: "team-dev",
          channel_id: "ch-alerts-prod",
          mentions: Object.fromEntries(
            [
              "new_alert_group",
              "new_alerts",
              "reopen",
              "ack_timeout",
              "snooze_ended",
              "rise_to_urgent",
            ].map((k) => [k, nobody]),
          ),
          limiter: { limit: 50, per_seconds: 1 },
        },
      );
      const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
        "GET",
        "/api/v1/route-profiles",
      );
      await admin.call("POST", "/api/v1/routes", {
        name: KB_ROUTE,
        matchers: [{ label: "team", op: "=", value: KB_TEAM }],
        group_key: ["alertname"],
        destination_ids: [destination.destination.id],
        policy: profiles.items.find((p) => p.id === "paging")?.policy,
      });
    } finally {
      await admin.dispose();
    }
    kb.integration = await fakeIntegration(KB_INTEGRATION);
  });

  test.afterAll(async () => {
    await dropKeptBack();
  });

  /** Opens a window on the Team "payments-kb" from the business clock's now for the minutes, through the API. */
  async function openWindow(
    minutes: number,
    urgentPasses = false,
  ): Promise<{ id: string; end: string }> {
    const admin = await adminApi();
    try {
      const now = await businessNow();
      return await admin.call<{ id: string; end: string }>("POST", "/api/v1/maintenance-windows", {
        object: { type: "team", id: kb.team },
        start: now.toISOString(),
        end: new Date(now.getTime() + minutes * 60 * 1000).toISOString(),
        reason: "kept back",
        urgent_passes: urgentPasses,
      });
    } finally {
      await admin.dispose();
    }
  }

  /** Fires an Alert of the Team "payments-kb" in a group of its own and returns its Alert Group. */
  async function fireTeamAlert(name: string, severity = "warning"): Promise<string> {
    await fireAlert(kb.integration, KB_INTEGRATION, name, {
      alertname: name,
      team: KB_TEAM,
      severity,
    });
    return alertGroupOf(kb.integration, name);
  }

  test("the page of a kept-back Alert Group says why with a link to the Team page, where End now takes the banner away", async ({
    page,
  }) => {
    test.setTimeout(150_000);
    const csp = watchCsp(page);
    await signInAdmin(page);
    await alignBrowserClock(page);

    // 1. A window on the Team from its page, then an Alert Group of the Team alone.
    await page.goto(`/teams/${kb.team}`);
    const end = await startFromPreset(page, kb.team, "30 minutes", "deploy");
    const until = windowTimeText(end, await businessNow());
    const id = await fireTeamAlert(`KbPayments${run}`);
    await page.goto(`/alert-groups/${id}`);
    await expect(keptBackBanner(page)).toHaveText(
      `Kept back by the Maintenance window of ${KB_TEAM} until ${until}: ${NOTHING_DELIVERED}`,
    );
    await expect(keptBackBadge(page)).toHaveText("Kept back");
    const started = entry(page, "Kept back by a Maintenance window");
    await expect(started.getByTestId("timeline-quiet")).toHaveText("Quiet");
    await expect(started.getByTestId("timeline-maintenance-window")).toContainText(
      `Team ${KB_TEAM}, `,
    );
    // Nothing is delivered while it is kept back.
    await expect(deliveryState(page)).toHaveText("Pending");
    await expectNoHorizontalScroll(page);
    await shot(page, "kept-back-page-1280");

    // 3. The link opens the Team page, where "End now" closes the window.
    await keptBackBanner(page).getByRole("link", { name: KB_TEAM }).click();
    await expect(page).toHaveURL(new RegExp(`/teams/${kb.team}$`));
    await windows(page).first().getByRole("button", { name: "End now" }).click();
    await expect(banner(page)).toHaveCount(0);
    await page.goBack();
    await expect(page).toHaveURL(new RegExp(`/alert-groups/${id}$`));
    await expect(keptBackBanner(page)).toHaveCount(0);
    await expect(keptBackBadge(page)).toHaveCount(0);
    const closed = entry(page, "No longer kept back: the Maintenance window was closed early");
    await expect(closed.getByTestId("timeline-loud")).toHaveText("Loud");
    await expect(closed.getByTestId("timeline-maintenance-window")).toContainText(
      `Team ${KB_TEAM}, `,
    );
    // Published once no window keeps it back.
    await expect(deliveryState(page)).toHaveText(/^Delivered/);
    await shot(page, "kept-back-closed-1280");
    expect(csp).toEqual([]);
  });

  test("the banner goes without a reload when the development clock reaches the end of the window", async ({
    page,
  }) => {
    test.setTimeout(150_000);
    const csp = watchCsp(page);
    await signInAdmin(page);
    await alignBrowserClock(page);
    const opened = await openWindow(10);
    const id = await fireTeamAlert(`KbClock${run}`);
    await page.goto(`/alert-groups/${id}`);
    await expect(keptBackBanner(page)).toHaveText(
      `Kept back by the Maintenance window of ${KB_TEAM} until ${windowTimeText(opened.end, await businessNow())}: ${NOTHING_DELIVERED}`,
    );
    await advance(11 * 60);
    await expect(keptBackBanner(page)).toHaveCount(0);
    await expect(keptBackBadge(page)).toHaveCount(0);
    await expect(
      entry(page, "No longer kept back: the Maintenance window ended").getByTestId("timeline-loud"),
    ).toHaveText("Loud");
    expect(csp).toEqual([]);
  });

  test("an Alert Group that becomes Urgent under a window letting Urgent Alert Groups through is released, and its Timeline says why", async ({
    page,
  }) => {
    test.setTimeout(150_000);
    const csp = watchCsp(page);
    const opened = await openWindow(30, true);
    const name = `KbUrgent${run}`;
    const id = await fireTeamAlert(name);
    await signInAdmin(page);
    await alignBrowserClock(page);
    await page.goto(`/alert-groups/${id}`);
    await expect(keptBackBanner(page)).toBeVisible();
    // A critical Alert joins it: it becomes Urgent, and the window lets it through.
    await fam("PUT", `/groups/${name}/alerts/two`, {
      labels: { alertname: name, team: KB_TEAM, severity: "critical", pod: "b" },
      annotations: { summary: `${name} is critical` },
    });
    await notify(kb.integration, name, { reason: "group changed" });
    await expect(keptBackBanner(page)).toHaveCount(0);
    await expect(
      entry(
        page,
        "No longer kept back: it became Urgent, and every window that kept it back lets Urgent Alert Groups through",
      ),
    ).toHaveCount(1);
    await endWindow(opened.id);
    expect(csp).toEqual([]);
  });

  test("an Alert Group resolved during a window reads Not posted: resolved during a Maintenance window", async ({
    page,
  }) => {
    test.setTimeout(150_000);
    const csp = watchCsp(page);
    const opened = await openWindow(30);
    const id = await fireTeamAlert(`KbResolved${run}`);
    await signInAdmin(page);
    await alignBrowserClock(page);
    await page.goto(`/alert-groups/${id}`);
    await expect(keptBackBanner(page)).toBeVisible();
    // 4. Its Commands work while it is kept back: Resolve, then the window is closed.
    const number = await page.getByTestId("alert-group-number").textContent();
    await page.getByRole("button", { name: "Resolve", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: `Resolve ${number ?? ""}` });
    await dialog.getByRole("button", { name: "Resolve", exact: true }).click();
    await expect(dialog).toHaveCount(0);
    await expect(
      page.getByTestId("alert-group-header").getByTestId("alert-group-status"),
    ).toHaveText("Resolved");
    await endWindow(opened.id);
    await expect(keptBackBanner(page)).toHaveCount(0);
    await expect(deliveryState(page)).toHaveText(
      "Not posted: resolved during a Maintenance window",
    );
    await expect(
      page.getByTestId("alert-group-deliveries").getByTestId("delivery-row"),
    ).toHaveAttribute("data-state", "withheld");
    await expect(
      entry(page, "No longer kept back: the Maintenance window was closed early"),
    ).toHaveCount(1);
    await expectNoHorizontalScroll(page);
    await shot(page, "kept-back-not-posted-1280");
    expect(csp).toEqual([]);
  });
});
