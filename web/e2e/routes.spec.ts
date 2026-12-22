// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Routes list against `muster dev`: Verification steps 1 and 5 to 8 of the Routes story. The fake Alertmanager
// sends the group rr2 (severity none, P5 and none at all) to the Integration "lab-routes" while only "disk" and the
// Default route exist; then "info" (severity="info") is created with the Informational profile and dragged above
// "disk", newly firing Disk alerts with severity="info" follow the order, a second browser moves "disk" back and a third move over the old order is refused; the Heartbeat
// suggestion creates its Route, is dismissed for one user only, and a Responder sees everything read-only. "Create
// route" offers the profiles Paging and Informational with their lines, Paging pre-fills its Snooze durations, and an
// Admin who reads Muster in Russian sees Paging as «С призывом».

import { expect, test, type Locator, type Page } from "@playwright/test";

import {
  INGEST_URL,
  adminApi,
  createChain,
  createRoutingRoute,
  dropRouting,
  removeChains,
  teamIdOf,
  expectNoHorizontalScroll,
  fam,
  notify,
  seedRouting,
  shot,
  signIn,
  signInAdmin,
  watchCsp,
} from "./support";

const SUGGESTION =
  "Muster raises MusterHeartbeatLost when an Integration loses its Heartbeat, and only the Default route takes it now.";
const STALE_ORDER = "Someone else changed the order. Reload to see it.";
const RU_ADMIN = "rt-admin-ru";
const RU_PASSWORD = "rt-admin-ru-password-1";

test.describe.configure({ mode: "serial" });

let labId = "";

interface ApiRoute {
  id: string;
  name: string;
  is_default: boolean;
}

/** The Route that took the Alert of "lab-routes" with the label node, as the API reads it. */
async function routeOfAlert(node: string): Promise<string | undefined> {
  const admin = await adminApi();
  try {
    const page = await admin.call<{ items: { route?: { name: string } }[] }>(
      "GET",
      `/api/v1/integrations/${labId}/alerts?label=${encodeURIComponent(`node="${node}"`)}`,
    );
    return page.items[0]?.route?.name;
  } finally {
    await admin.dispose();
  }
}

async function routes(): Promise<ApiRoute[]> {
  const admin = await adminApi();
  try {
    return (await admin.call<{ items: ApiRoute[] }>("GET", "/api/v1/routes")).items;
  } finally {
    await admin.dispose();
  }
}

/** "lab-routes" with its fake receiver, the group rr2 sent once, a "disk" Route and an Integration with a Heartbeat. */
async function prepare(): Promise<void> {
  const admin = await adminApi();
  const lab = await admin.call<{ id: string }>("POST", "/api/v1/integrations", {
    name: "lab-routes",
    connection_mode: "webhook_only",
    static_labels: {},
    duplicate_window_seconds: 45,
    heartbeat: { enabled: false },
  });
  labId = lab.id;
  const token = await admin.call<{ value: string }>(
    "POST",
    `/api/v1/integrations/${lab.id}/tokens`,
    {
      name: "fake",
    },
  );
  await admin.call("POST", "/api/v1/integrations", {
    name: "hb-routes",
    connection_mode: "webhook_only",
    static_labels: {},
    duplicate_window_seconds: 45,
    heartbeat: { enabled: true, timeout_seconds: 300 },
  });
  // "disk" as the Routes story's preview spec leaves it, when this spec runs alone.
  const existing = await admin.call<{ items: ApiRoute[] }>("GET", "/api/v1/routes");
  if (!existing.items.some((r) => r.name === "disk")) {
    const profiles = await admin.call<{ items: { id: string; policy: unknown }[] }>(
      "GET",
      "/api/v1/route-profiles",
    );
    await admin.call("POST", "/api/v1/routes", {
      name: "disk",
      matchers: [{ label: "alertname", op: "=", value: "Disk" }],
      group_key: ["alertname", "cluster"],
      destination_ids: [],
      policy: profiles.items.find((p) => p.id === "paging")?.policy,
    });
  }
  await admin.dispose();
  await fam("POST", "/receivers", { name: "lab-routes", url: INGEST_URL, token: token.value });
  await fam("PUT", "/groups/rr2", {
    receiver: "lab-routes",
    route: "{}",
    labels: { alertname: "Sev" },
  });
  await fam("PUT", "/groups/rr2/alerts/n", { labels: { severity: "none", k: "none" } });
  await fam("PUT", "/groups/rr2/alerts/p", { labels: { severity: "P5", k: "p5" } });
  await fam("PUT", "/groups/rr2/alerts/m", { labels: { k: "missing" } });
  await notify(labId, "rr2", { reason: "first notification" });
  await fam("PUT", "/groups/rdisk", {
    receiver: "lab-routes",
    route: "{}",
    labels: { alertname: "Disk" },
  });
}

function rows(page: Page): Locator {
  return page.getByTestId("route-row");
}

function routeRow(page: Page, name: string): Locator {
  return rows(page).filter({ has: page.getByRole("link", { name, exact: true }) });
}

function names(page: Page): Locator {
  return rows(page).getByRole("link");
}

/** Drags a Route by its handle onto the upper half of another Route's row and waits for the answer of its save. */
async function dragAbove(page: Page, name: string, target: string): Promise<void> {
  const saved = page.waitForResponse(
    (r) => r.url().endsWith("/api/v1/route-order") && r.request().method() === "PUT",
  );
  await routeRow(page, name)
    .getByTestId("drag-handle")
    .dragTo(routeRow(page, target), { targetPosition: { x: 40, y: 4 } });
  await saved;
}

/** A new alert of the group rdisk with severity="info", sent and processed. */
async function newDiskAlert(node: string): Promise<void> {
  await fam("PUT", `/groups/rdisk/alerts/${node}`, { labels: { node, severity: "info" } });
  await notify(labId, "rdisk", { reason: "new alerts added" });
}

test("lists the Routes, reorders them by dragging and refuses a move over a newer order", async ({
  page,
  browser,
}) => {
  test.setTimeout(240_000);
  const csp = watchCsp(page);
  await prepare();
  // The first browser gets no live hints, as if it missed the second browser's move.
  await page.route("**/api/v1/live-updates", (route) => route.abort());
  await signInAdmin(page);

  // 1. The list ends with "Default", which has no drag handle and no move buttons.
  await page
    .getByRole("navigation", { name: "Main" })
    .getByRole("link", { name: "Routes" })
    .click();
  await expect(names(page).last()).toHaveText("Default");
  const defaultRow = routeRow(page, "Default");
  await expect(defaultRow).toHaveAttribute("data-default", "true");
  await expect(defaultRow.getByTestId("drag-handle")).toHaveCount(0);
  await expect(defaultRow.getByRole("button")).toHaveCount(0);
  await expect(defaultRow).toContainText("Takes every alert no other route took. Always last.");
  await expect(routeRow(page, "disk").getByTestId("drag-handle")).toHaveCount(1);
  await shot(page, "routes-list");

  // 5. "Create route" → "Informational" → "info" for severity="info": it goes just before the Default route.
  await page.getByRole("link", { name: "Create route" }).click();
  await page.getByRole("button", { name: "Informational" }).click();
  await page.getByRole("textbox", { name: "Name" }).fill("info");
  await page.getByRole("button", { name: "Add matcher" }).click();
  await page.getByRole("textbox", { name: "Label of matcher 1" }).fill("severity");
  await page.getByRole("textbox", { name: "Value of matcher 1" }).fill("info");
  await page.getByRole("button", { name: "Create", exact: true }).click();
  await expect(page).toHaveURL(/\/routes$/);
  await expect(names(page).nth(-2)).toHaveText("info");
  await expect(routeRow(page, "info").getByTestId("route-matchers")).toHaveText('severity="info"');

  // Dragging "info" above "disk" saves the order; it holds over a reload.
  await dragAbove(page, "info", "disk");
  await expect(names(page)).toHaveText(["info", "disk", "Default"]);
  await expect
    .poll(async () => (await routes()).map((r) => r.name))
    .toEqual(["info", "disk", "Default"]);
  await page.reload();
  await expect(names(page)).toHaveText(["info", "disk", "Default"]);
  // A newly firing Disk alert with severity="info" matches both; it now goes to "info", which comes first.
  await newDiskAlert("order-1");
  expect(await routeOfAlert("order-1")).toBe("info");

  // A second browser drags "disk" back above "info"; the next such alert goes to "disk".
  const other = await browser.newContext();
  const second = await other.newPage();
  const secondCsp = watchCsp(second);
  await signInAdmin(second);
  await second.goto("/routes");
  await expect(names(second)).toHaveText(["info", "disk", "Default"]);
  await dragAbove(second, "disk", "info");
  await expect(names(second)).toHaveText(["disk", "info", "Default"]);
  await expect
    .poll(async () => (await routes()).map((r) => r.name))
    .toEqual(["disk", "info", "Default"]);
  await newDiskAlert("order-2");
  expect(await routeOfAlert("order-2")).toBe("disk");
  expect(await routeOfAlert("order-1")).toBe("info");
  expect(secondCsp).toEqual([]);
  await other.close();

  // The first browser still shows the old order; moving over it is refused and the order it read comes back.
  await expect(names(page)).toHaveText(["info", "disk", "Default"]);
  await dragAbove(page, "disk", "info");
  await expect(page.getByTestId("route-order-stale")).toHaveText(`${STALE_ORDER}Reload`);
  await expect(names(page)).toHaveText(["info", "disk", "Default"]);
  await shot(page, "routes-order-conflict");
  await page.getByRole("button", { name: "Reload" }).click();
  await expect(names(page)).toHaveText(["disk", "info", "Default"]);
  await expect(page.getByTestId("route-order-stale")).toHaveCount(0);
  // The refusal is gone with its banner: no other error takes its place.
  await expect(
    page.getByText("Someone else changed these settings. Reload to see them."),
  ).toHaveCount(0);
  await expect(page.getByRole("alert")).toHaveCount(0);

  // The keyboard moves a Route with "Move down"; the focus stays on the button and the move is announced.
  const down = page.getByRole("button", { name: "Move disk down" });
  await down.focus();
  await page.keyboard.press("Enter");
  await expect(names(page)).toHaveText(["info", "disk", "Default"]);
  await expect(page.getByRole("button", { name: "Move disk down" })).toBeFocused();
  await expect(
    page.getByRole("status").filter({ hasText: "disk moved to position 2 of 3." }),
  ).toBeAttached();
  await page.keyboard.press("Enter");
  await expect(names(page)).toHaveText(["info", "disk", "Default"]);
  await expect(page.getByRole("button", { name: "Move disk down" })).toHaveAttribute(
    "aria-disabled",
    "true",
  );
  await page.getByRole("button", { name: "Move disk up" }).click();
  await expect(names(page)).toHaveText(["disk", "info", "Default"]);
  await expect
    .poll(async () => (await routes()).map((r) => r.name))
    .toEqual(["disk", "info", "Default"]);

  // 360 px wide with the move controls: the page scrolls vertically only.
  await page.setViewportSize({ width: 360, height: 800 });
  await expect(page.getByRole("button", { name: "Move info up" })).toBeVisible();
  await expectNoHorizontalScroll(page);
  await shot(page, "routes-list-360");
  expect(csp).toEqual([]);
});

test("the Heartbeat suggestion creates its Route at the top, and a dismissal holds for one user", async ({
  page,
  browser,
}) => {
  test.setTimeout(120_000);
  const csp = watchCsp(page);
  await signInAdmin(page);
  await page.goto("/routes");

  // 6. The suggestion is on top; "Create the route" adds "Muster: Heartbeat lost" first and the suggestion is gone.
  const suggestion = page.getByTestId("route-suggestion");
  await expect(suggestion).toContainText(SUGGESTION);
  await shot(page, "routes-suggestion");
  await suggestion.getByRole("button", { name: "Create the route" }).click();
  await expect(names(page).first()).toHaveText("Muster: Heartbeat lost");
  await expect(names(page).first()).toBeFocused();
  await expect(suggestion).toHaveCount(0);
  await expect(routeRow(page, "Muster: Heartbeat lost").getByTestId("route-matchers")).toHaveText(
    'alertname="MusterHeartbeatLost"',
  );
  await page.reload();
  await expect(names(page).first()).toHaveText("Muster: Heartbeat lost");
  await expect(suggestion).toHaveCount(0);

  // Deleting the Route brings the suggestion back; "Dismiss" hides it for the Admin only.
  await routeRow(page, "Muster: Heartbeat lost").getByRole("link").click();
  await page.getByRole("button", { name: "Delete" }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByRole("heading")).toHaveText("Delete route Muster: Heartbeat lost?");
  await expect(dialog).toContainText("Alerts it would take go to the next matching Route.");
  await dialog.getByRole("button", { name: "Delete" }).click();
  await expect(page).toHaveURL(/\/routes$/);
  await expect(routeRow(page, "Muster: Heartbeat lost")).toHaveCount(0);
  await expect(suggestion).toContainText(SUGGESTION);
  await suggestion.getByRole("button", { name: "Dismiss" }).click();
  await expect(suggestion).toHaveCount(0);
  await expect(page.getByRole("heading", { level: 1, name: "Routes" })).toBeFocused();
  await page.reload();
  await expect(names(page).first()).toHaveText("disk");
  await expect(suggestion).toHaveCount(0);

  // 8. A Responder: the suggestion without its actions, no "Create route", no move controls, "disk" read-only.
  const admin = await adminApi();
  const { token } = await admin.createUser("routes-responder", "responder");
  await admin.call("POST", "/api/v1/password-setups", { token, password: "routes-responder-1" });
  await admin.dispose();
  const context = await browser.newContext({ viewport: { width: 360, height: 800 } });
  const responder = await context.newPage();
  const responderCsp = watchCsp(responder);
  await signIn(responder, "routes-responder", "routes-responder-1");
  await responder
    .getByRole("navigation", { name: "Main" })
    .getByRole("link", { name: "Routes" })
    .click();
  await expect(names(responder)).toHaveText(["disk", "info", "Default"]);
  await expect(responder.getByTestId("route-suggestion")).toContainText(SUGGESTION);
  await expect(responder.getByTestId("route-suggestion").getByRole("button")).toHaveCount(0);
  await expect(responder.getByRole("link", { name: "Create route" })).toHaveCount(0);
  await expect(responder.getByTestId("drag-handle")).toHaveCount(0);
  await expect(responder.getByTestId("route-list").getByRole("button")).toHaveCount(0);
  await expectNoHorizontalScroll(responder);
  await shot(responder, "routes-list-responder-360");
  await routeRow(responder, "disk").getByRole("link").click();
  await expect(responder.getByTestId("route-read-only")).toBeVisible();
  await expect(responder.getByText("You can view this route but not change it.")).toBeVisible();
  await expect(responder.getByTestId("matcher-text")).toHaveText(['alertname="Disk"']);
  for (const name of ["Save", "Delete", "Preview", "Add matcher"]) {
    await expect(responder.getByRole("button", { name })).toHaveCount(0);
  }
  await expect(responder.getByRole("textbox")).toHaveCount(0);
  await expectNoHorizontalScroll(responder);
  await responder.goto("/routes/new");
  await expect(responder.getByText("You do not have permission to see this page.")).toBeVisible();
  expect(responderCsp).toEqual([]);
  await context.close();
  expect(csp).toEqual([]);
});

test("the Alerts view shows each Alert's Route and Severity level", async ({ page }) => {
  const csp = watchCsp(page);
  await signInAdmin(page);
  // 7. Integrations → "lab-routes" → Alerts: severity P5 shows "warning (P5)", none and a missing one show "info".
  await page
    .getByRole("navigation", { name: "Main" })
    .getByRole("link", { name: "Integrations" })
    .click();
  await page.getByRole("link", { name: "lab-routes", exact: true }).click();
  const table = page.getByRole("table", { name: "Alerts" });
  await expect(table.getByRole("columnheader", { name: "Route" })).toBeVisible();
  await expect(table.getByRole("columnheader", { name: "Severity" })).toBeVisible();
  const alert = (k: string) => table.getByRole("row").filter({ hasText: `k=${k}` });
  await expect(alert("p5").getByTestId("alert-route")).toHaveText("Default");
  await expect(alert("p5").getByTestId("alert-severity")).toHaveText("warning (P5)");
  await expect(alert("none").getByTestId("alert-severity")).toHaveText("info");
  await expect(alert("missing").getByTestId("alert-severity")).toHaveText("info");
  const order2 = table.getByRole("row").filter({ hasText: "node=order-2" });
  await expect(order2.getByTestId("alert-route")).toHaveText("disk");
  await shot(page, "routes-alerts-view");
  await order2.getByTestId("alert-route").click();
  await expect(page.getByRole("heading", { level: 1, name: "disk" })).toBeVisible();
  expect(csp).toEqual([]);
});

/** The Admin who reads Muster in Russian, created once. */
async function ensureRussianAdmin(): Promise<void> {
  const admin = await adminApi();
  try {
    const directory = await admin.call<{ items: { login?: string }[] }>(
      "GET",
      `/api/v1/user-directory?q=${encodeURIComponent(RU_ADMIN)}`,
    );
    if (!directory.items.some((u) => u.login === RU_ADMIN)) {
      const { token } = await admin.createUser(RU_ADMIN, "admin");
      await admin.call("POST", "/api/v1/password-setups", { token, password: RU_PASSWORD });
    }
  } finally {
    await admin.dispose();
  }
}

test("Create route offers Paging and Informational, and Paging reads «С призывом» in Russian", async ({
  page,
  browser,
}) => {
  const csp = watchCsp(page);
  await signInAdmin(page);
  await page.goto("/routes/new");
  const paging = page.getByRole("button", { name: "Paging" });
  await expect(paging).toHaveAccessibleDescription(
    "For alerts someone must act on: ack timeout and Reminders on.",
  );
  await expect(page.getByRole("button", { name: "Informational" })).toHaveAccessibleDescription(
    "For alerts to read later: no ack timeout, no Reminders, long Snooze durations.",
  );
  await paging.click();
  await expect(page.getByTestId("route-profile")).toContainText("Profile: Paging");
  await expect(page.getByTestId("route-snooze").getByTestId("snooze-duration")).toHaveText([
    "1 h",
    "4 h",
    "24 h",
  ]);
  expect(csp).toEqual([]);

  await ensureRussianAdmin();
  const context = await browser.newContext();
  const ru = await context.newPage();
  const ruCsp = watchCsp(ru);
  await signIn(ru, RU_ADMIN, RU_PASSWORD);
  await ru.goto("/profile");
  await ru.getByLabel("Language").selectOption("ru");
  await expect(ru.getByRole("navigation", { name: "Основная" })).toBeVisible();
  await ru.goto("/routes/new");
  await expect(ru.getByRole("button", { name: "С призывом" })).toHaveAccessibleDescription(
    "Для алертов, на которые кто-то должен отреагировать: тайм-аут подтверждения и напоминания включены.",
  );
  await expect(ru.getByRole("button", { name: "Информационный" })).toBeVisible();
  await shot(ru, "routes-profile-choice-ru");
  expect(ruCsp).toEqual([]);
  await context.close();
});

/** The Route "hb" with the Matcher svc="hb", as the API reads it, or undefined. */
async function readHb(): Promise<(ApiRoute & { minimum_severity: string }) | undefined> {
  const admin = await adminApi();
  try {
    const list = await admin.call<{ items: (ApiRoute & { minimum_severity: string })[] }>(
      "GET",
      "/api/v1/routes",
    );
    return list.items.find((r) => r.name === "hb");
  } finally {
    await admin.dispose();
  }
}

test("the Route form chooses the Minimum severity, saves it and the list marks it", async ({
  page,
  browser,
}) => {
  const csp = watchCsp(page);
  const stale = await readHb();
  if (stale !== undefined) {
    const admin = await adminApi();
    await admin.call("DELETE", `/api/v1/routes/${stale.id}`);
    await admin.dispose();
  }
  await signInAdmin(page);
  await page.goto("/routes/new");
  await page.getByTestId("route-profile-paging").click();
  const section = page.getByTestId("route-severity-section");
  await expect(section).toContainText("Severity, Escalation chains and owner");
  await expect(section.getByLabel("Minimum severity", { exact: true })).toHaveValue("none");
  await expect(
    section.getByLabel("Minimum severity", { exact: true }).locator("option"),
  ).toHaveText(["None", "warning", "critical"]);
  await expect(section).toContainText(
    "Only raises the Severity level of the Route's Alert Groups. Replaces the former 'Urgent': an Urgent Alert Group is a critical one.",
  );
  await expect(page.getByRole("switch", { name: /^Urgent/ })).toHaveCount(0);
  await expect(page.getByText("Urgent: every Alert Group of this Route is urgent")).toHaveCount(0);
  await expect(
    section.getByRole("link", { name: "Learn more: Minimum severity (opens in a new tab)" }),
  ).toHaveAttribute("href", /\/concepts\/routes-and-group-keys\/#minimum-severity$/);
  await shot(page, "routes-minimum-severity");

  await page.getByTestId("route-minimum-severity").selectOption("critical");
  await page.getByRole("textbox", { name: "Name" }).fill("hb");
  await page.getByRole("button", { name: "Add matcher" }).click();
  await page.getByRole("textbox", { name: "Label of matcher 1" }).fill("svc");
  await page.getByRole("textbox", { name: "Value of matcher 1" }).fill("hb");
  const request = page.waitForRequest(
    (r) => r.url().endsWith("/api/v1/routes") && r.method() === "POST",
  );
  await page.getByRole("button", { name: "Create" }).click();
  const body: unknown = (await request).postDataJSON();
  expect(body).toMatchObject({ minimum_severity: "critical" });
  expect(body).not.toHaveProperty("urgent");

  await expect(routeRow(page, "hb").getByTestId("route-minimum-severity")).toHaveText(
    "Minimum severity: critical",
  );
  await expect(routeRow(page, "disk").getByTestId("route-minimum-severity")).toHaveCount(0);
  expect((await readHb())?.minimum_severity).toBe("critical");

  await ensureRussianAdmin();
  const context = await browser.newContext({ viewport: { width: 360, height: 800 } });
  const ru = await context.newPage();
  const ruCsp = watchCsp(ru);
  await signIn(ru, RU_ADMIN, RU_PASSWORD);
  // The language is already Russian when the test above ran first.
  await ru.goto("/profile");
  await ru.getByLabel(/^(Language|Язык)$/).selectOption("ru");
  await expect(ru.getByRole("navigation", { name: "Основная" })).toBeVisible();
  await ru.goto("/routes");
  await expect(routeRow(ru, "hb").getByTestId("route-minimum-severity")).toHaveText(
    "Минимальная важность: critical",
  );
  await ru.goto("/routes/new");
  await ru.getByRole("button", { name: "С призывом" }).click();
  const ruSection = ru.getByTestId("route-severity-section");
  await expect(ruSection).toContainText("Важность, эскалация и владелец");
  await expect(ruSection.getByLabel("Минимальная важность маршрута", { exact: true })).toHaveValue(
    "none",
  );
  await expect(
    ruSection.getByLabel("Минимальная важность маршрута", { exact: true }).locator("option"),
  ).toHaveText(["Нет", "warning", "critical"]);
  await expect(ruSection).toContainText(
    "Только поднимает важность групп маршрута. Вместо прежнего «Срочный»: срочная группа — это critical.",
  );
  await expectNoHorizontalScroll(ru);
  await shot(ru, "routes-minimum-severity-ru");
  expect(ruCsp).toEqual([]);
  await context.close();

  const hb = await readHb();
  if (hb !== undefined) {
    const admin = await adminApi();
    await admin.call("DELETE", `/api/v1/routes/${hb.id}`);
    await admin.dispose();
  }
  expect(csp).toEqual([]);
});

const PREFIX = "rtd";

/** Removes the chips of the Group key one by one, then adds the label names. */
async function setGroupKey(page: Page, labels: string[]): Promise<void> {
  const chips = page.getByTestId("group-key-label");
  while ((await chips.count()) > 0) {
    await chips.first().getByRole("button").click();
  }
  for (const label of labels) {
    await page.getByPlaceholder("label name").fill(label);
    await page.getByPlaceholder("label name").press("Enter");
  }
  await expect(chips).toHaveText(labels);
}

test("the Route form gives each Destination a Severity condition and delivers to the Teams from the label, and the list shows them", async ({
  page,
  browser,
}) => {
  const csp = watchCsp(page);
  const seed = await seedRouting(PREFIX);
  const critical = seed.destination("infra-critical");
  const notice = seed.destination("infra-notice");
  const route = `Paging-${PREFIX}`;
  try {
    await signInAdmin(page);
    await page.goto("/routes");
    await page.getByRole("link", { name: "Create route" }).click();
    await page.getByTestId("route-profile-paging").click();

    // The Destinations section with no Destination: its title, hint and empty text, and Learn more.
    const section = page.getByTestId("route-destinations");
    await expect(section.getByRole("heading", { name: "Route Destinations" })).toHaveCount(0);
    await expect(
      page.getByRole("group", { name: "Route Destinations", exact: true }),
    ).toBeVisible();
    await expect(section).toContainText(
      "Where the Route sends the messages of its Alert Groups; each Destination may have a Severity condition",
    );
    await expect(page.getByTestId("route-destinations-none")).toHaveText(
      "No Destinations: Muster sends no messages for this route.",
    );
    await expect(
      section.getByRole("link", { name: "Learn more: Severity conditions (opens in a new tab)" }),
    ).toHaveAttribute("href", /\/concepts\/routing-to-teams\/#severity-conditions$/);

    await page.getByRole("textbox", { name: "Name" }).fill(route);
    await page.getByRole("button", { name: "Add matcher" }).click();
    await page.getByRole("textbox", { name: "Label of matcher 1" }).fill("category");
    await page.getByRole("textbox", { name: "Value of matcher 1" }).fill(seed.category);
    await setGroupKey(page, ["alertname", "system"]);

    // Each Destination gets "Any severity" and the choice of the three conditions.
    await page.getByLabel("Add a Destination").selectOption(critical.id);
    await page.getByLabel("Add a Destination").selectOption(notice.id);
    const criticalCondition = page.getByTestId(`route-destination-condition-${critical.id}`);
    const noticeCondition = page.getByTestId(`route-destination-condition-${notice.id}`);
    await expect(criticalCondition).toHaveValue("any");
    await expect(criticalCondition.locator("option")).toHaveText([
      "Any severity",
      "Severity = critical",
      "Severity < critical",
    ]);
    await criticalCondition.selectOption("critical");
    await noticeCondition.selectOption("below_critical");

    // The option under the Destinations, its sub-option waiting while it is off, and Learn more.
    const option = page.getByTestId("route-deliver-to-teams");
    const chains = page.getByTestId("route-run-team-chains");
    await expect(
      page.getByLabel("Also to the Teams from the label team", { exact: true }),
    ).not.toBeChecked();
    await expect(chains).toBeDisabled();
    await expect(page.getByTestId("shared-key-hint")).toHaveCount(0);
    await option.check();
    await expect(chains).toBeEnabled();
    await expect(chains).toBeChecked();
    await expect(page.getByLabel("Run the Teams' Escalation chains")).toBeVisible();
    await expect(page.getByTestId("route-teams-option")).toContainText(
      "The Alert Group also goes to the Destinations of the Teams whose values are in its Alerts, with their Severity conditions. A new Team adds channels and removes none.",
    );
    await expect(
      page.getByRole("link", { name: "Learn more: Routing to Teams (opens in a new tab)" }),
    ).toHaveAttribute("href", /\/concepts\/routing-to-teams\/#also-to-the-teams-from-the-label$/);

    // The hint under the Group key and its button.
    const hint = page.getByTestId("shared-key-hint");
    await expect(hint).toContainText(
      "Alerts of different Teams with the same key share one Alert Group, shown in the channels of all of them. Add team to the key if each Team needs its own.",
    );
    await shot(page, "route-teams-option");

    // A request that names the first Destination twice (the second entry is replaced on its way) is refused by the
    // server at the entry, which the form shows at that Destination's row, not as a second alert.
    await page.route("**/api/v1/routes", async (r) => {
      if (r.request().method() !== "POST") {
        await r.continue();
        return;
      }
      const body: { destination_entries: unknown[] } = r.request().postDataJSON();
      await r.continue({
        postData: JSON.stringify({
          ...body,
          destination_entries: [body.destination_entries[0], body.destination_entries[0]],
        }),
      });
    });
    await page.getByRole("button", { name: "Create" }).click();
    const second = page.getByTestId("route-destination").nth(1);
    await expect(second.getByRole("alert")).toHaveText("This Destination is listed twice.");
    await expect(page.getByRole("alert")).toHaveCount(1);
    await expect(page).toHaveURL(/\/routes\/new$/);
    await page.unroute("**/api/v1/routes");

    // "Add team to the key" ends the hint and puts the label last in the key; Create saves.
    await page.getByRole("button", { name: "Add team to the key" }).click();
    await expect(hint).toHaveCount(0);
    await expect(page.getByTestId("group-key-label")).toHaveText(["alertname", "system", "team"]);
    const request = page.waitForRequest(
      (r) => r.url().endsWith("/api/v1/routes") && r.method() === "POST",
    );
    await page.getByRole("button", { name: "Create" }).click();
    const body: unknown = (await request).postDataJSON();
    expect(body).toMatchObject({
      group_key: ["alertname", "system", "team"],
      destination_entries: [
        { destination_id: critical.id, severity_condition: "critical" },
        { destination_id: notice.id, severity_condition: "below_critical" },
      ],
      deliver_to_teams: true,
      run_team_chains: true,
    });
    expect(body).not.toHaveProperty("destination_ids");

    // The list shows the Destinations with their conditions and "+ Teams from the label".
    await expect(page).toHaveURL(/\/routes$/);
    const saved = routeRow(page, route);
    await expect(saved.getByTestId("route-destinations-summary")).toHaveText(
      `Destinations: ${critical.name} (critical), ${notice.name} (< critical) + Teams from the label`,
    );
    await shot(page, "routes-destinations-list");

    // The saved Route's editor shows the same, and the option stays on.
    await saved.getByRole("link", { name: route, exact: true }).click();
    await expect(page.getByTestId(`route-destination-condition-${critical.id}`)).toHaveValue(
      "critical",
    );
    await expect(page.getByTestId("route-deliver-to-teams")).toBeChecked();
    await expect(page.getByTestId("shared-key-hint")).toHaveCount(0);

    // Russian at 360 px: the section, the option, the hint and the list.
    const ruAdmin = await adminApi();
    try {
      const directory = await ruAdmin.call<{ items: { login?: string }[] }>(
        "GET",
        `/api/v1/user-directory?q=${encodeURIComponent(RU_ADMIN)}`,
      );
      if (!directory.items.some((u) => u.login === RU_ADMIN)) {
        const { token } = await ruAdmin.createUser(RU_ADMIN, "admin");
        await ruAdmin.call("POST", "/api/v1/password-setups", { token, password: RU_PASSWORD });
      }
    } finally {
      await ruAdmin.dispose();
    }
    const context = await browser.newContext({ viewport: { width: 360, height: 800 } });
    const ru = await context.newPage();
    const ruCsp = watchCsp(ru);
    await signIn(ru, RU_ADMIN, RU_PASSWORD);
    await ru.goto("/profile");
    await ru.getByLabel(/^(Language|Язык)$/).selectOption("ru");
    await expect(ru.getByRole("navigation", { name: "Основная" })).toBeVisible();
    await ru.goto("/routes");
    await expect(routeRow(ru, route).getByTestId("route-destinations-summary")).toHaveText(
      `Места доставки: ${critical.name} (critical), ${notice.name} (< critical) + командам из метки`,
    );
    await expectNoHorizontalScroll(ru);
    await routeRow(ru, route).getByRole("link", { name: route, exact: true }).click();
    const ruSection = ru.getByTestId("route-destinations");
    await expect(ruSection).toContainText("Места доставки маршрута");
    await expect(ruSection).toContainText(
      "Куда маршрут отправляет сообщения своих групп алертов. У каждого места доставки может быть условие по важности.",
    );
    await expect(ru.getByTestId(`route-destination-condition-${critical.id}`)).toHaveValue(
      "critical",
    );
    await expect(
      ru.getByTestId(`route-destination-condition-${critical.id}`).locator("option"),
    ).toHaveText(["любая важность", "важность = critical", "важность < critical"]);
    await expect(ru.getByLabel("Ещё командам из метки team", { exact: true })).toBeChecked();
    await expect(ru.getByLabel("Запускать цепочки эскалации команд")).toBeChecked();
    await expect(ru.getByTestId("route-teams-option")).toContainText(
      "Группа приходит и в места доставки команд, чьи значения метки есть в её алертах, с их условиями важности. Новая команда добавляет места доставки, ничего не убирает.",
    );
    // Without "team" in the key the hint reads in Russian too.
    await ru.getByTestId("group-key-label").filter({ hasText: "team" }).getByRole("button").click();
    await expect(ru.getByTestId("shared-key-hint")).toContainText(
      "Алерты разных команд с одним ключом попадают в одну группу алертов",
    );
    await expect(ru.getByRole("button", { name: "Добавить team в ключ" })).toBeVisible();
    await expectNoHorizontalScroll(ru);
    await shot(ru, "route-teams-ru-360");
    expect(ruCsp).toEqual([]);
    await context.close();
  } finally {
    await dropRouting(PREFIX);
  }
  expect(csp).toEqual([]);
});

const CHAINS_PREFIX = "rtc";
const NO_DESTINATION =
  "Only a Notification gateway or a direct message can reach anyone from this Escalation chain: the Route has no Destination.";

test("the Route form names Escalation chains with their conditions, warns of a Route without a Destination, and the list shows the chains", async ({
  page,
  browser,
}) => {
  const csp = watchCsp(page);
  const seed = await seedRouting(CHAINS_PREFIX);
  const critical = seed.destination("infra-critical");
  const notice = seed.destination("infra-notice");
  const route = `Infrastructure-${CHAINS_PREFIX}`;
  const chain = `${CHAINS_PREFIX}-devops`;
  const admin = await adminApi();
  try {
    const team = await teamIdOf(admin, seed.slugs.pay);
    const chainId = await createChain(admin, chain, team, [{ kind: "page_team" }]);
    await createRoutingRoute(seed, route, {
      entries: [
        { destination_id: critical.id, severity_condition: "critical" },
        { destination_id: notice.id, severity_condition: "below_critical" },
      ],
      deliverToTeams: false,
      groupKey: ["alertname", "system"],
    });
    await signInAdmin(page);
    await page.goto("/routes");
    await expect(routeRow(page, route).getByTestId("route-chains-summary")).toHaveText(
      "Escalation chains: none",
    );
    await routeRow(page, route).getByRole("link", { name: route, exact: true }).click();

    // "Escalation chains" sits in the section of the Minimum severity, with its hint and "Learn more".
    const section = page.getByTestId("route-chains");
    await expect(section).toContainText("Escalation chains");
    await expect(section).toContainText(
      "These chains make Mentions only in the Threads of the Route's Destinations. The Teams from the label Page with their own chains.",
    );
    await expect(
      section.getByRole("link", {
        name: "Learn more: Naming chains on Routes and Teams (opens in a new tab)",
      }),
    ).toHaveAttribute("href", /\/concepts\/escalation-chains\/#naming-chains-on-routes-and-teams$/);
    await expect(page.getByTestId("route-chains-none")).toHaveText(
      "The Route names no Escalation chain.",
    );

    // Name the chain with any severity: with the Destinations in place there is no warning.
    await section.getByLabel("Add Escalation chain").selectOption({ label: chain });
    const condition = page.getByTestId(`route-chain-condition-${chainId}`);
    await expect(condition).toHaveValue("any");
    await expect(condition.locator("option")).toHaveText([
      "Any severity",
      "Severity = critical",
      "Severity < critical",
    ]);
    await expect(page.getByTestId("route-chains-warning")).toHaveCount(0);

    // Remove both Destinations, with "Also to the Teams from the label" off: the Route reaches nobody by a Mention.
    await expect(page.getByTestId("route-deliver-to-teams")).not.toBeChecked();
    await page.getByRole("button", { name: `Remove ${critical.name}`, exact: true }).click();
    await page.getByRole("button", { name: `Remove ${notice.name}`, exact: true }).click();
    await expect(page.getByTestId("route-chains-warning")).toHaveText(NO_DESTINATION);
    await shot(page, "route-chains-warning");

    // Name a Destination: the warning is gone.
    await page.getByLabel("Add a Destination").selectOption(notice.id);
    await expect(page.getByTestId("route-chains-warning")).toHaveCount(0);

    // Save: the condition goes with the chain, and the list shows the chain.
    await condition.selectOption("critical");
    const request = page.waitForRequest(
      (r) => r.url().includes("/api/v1/routes/") && r.method() === "PUT",
    );
    await page.getByRole("button", { name: "Save" }).click();
    expect((await request).postDataJSON()).toMatchObject({
      chain_entries: [{ chain_id: chainId, severity_condition: "critical" }],
    });
    await expect(page).toHaveURL(/\/routes$/);
    await expect(routeRow(page, route).getByTestId("route-chains-summary")).toHaveText(
      `Escalation chains: ${chain} (critical)`,
    );
    await routeRow(page, route).getByRole("link", { name: route, exact: true }).click();
    await expect(page.getByTestId(`route-chain-condition-${chainId}`)).toHaveValue("critical");

    // The chain page lists the Route in "Run for".
    await page.goto(`/escalation-chains/${chainId}`);
    await expect(page.getByTestId("chain-run-for")).toContainText(
      `Route ${route}: Severity = critical`,
    );

    // Russian at 360 px.
    const directory = await admin.call<{ items: { login?: string }[] }>(
      "GET",
      `/api/v1/user-directory?q=${encodeURIComponent(RU_ADMIN)}`,
    );
    if (!directory.items.some((u) => u.login === RU_ADMIN)) {
      const { token } = await admin.createUser(RU_ADMIN, "admin");
      await admin.call("POST", "/api/v1/password-setups", { token, password: RU_PASSWORD });
    }
    const context = await browser.newContext({ viewport: { width: 360, height: 800 } });
    const ru = await context.newPage();
    const ruCsp = watchCsp(ru);
    await signIn(ru, RU_ADMIN, RU_PASSWORD);
    await ru.goto("/profile");
    await ru.getByLabel(/^(Language|Язык)$/).selectOption("ru");
    await expect(ru.getByRole("navigation", { name: "Основная" })).toBeVisible();
    await ru.goto("/routes");
    await expect(routeRow(ru, route).getByTestId("route-chains-summary")).toHaveText(
      `Цепочки эскалации: ${chain} (critical)`,
    );
    await expectNoHorizontalScroll(ru);
    await routeRow(ru, route).getByRole("link", { name: route, exact: true }).click();
    const ruSection = ru.getByTestId("route-chains");
    await expect(ruSection).toContainText("Цепочки эскалации");
    await expect(ruSection).toContainText(
      "Эти цепочки упоминают людей только в тредах мест доставки маршрута. Команды из метки зовут своими цепочками.",
    );
    // With both Destinations removed the warning reads in Russian too.
    await ru.getByRole("button", { name: `Убрать ${notice.name}`, exact: true }).click();
    await expect(ru.getByTestId("route-chains-warning")).toHaveText(
      "До кого-то из этой цепочки могут дойти только звонок через шлюз оповещений или личное сообщение: у маршрута нет места доставки.",
    );
    await expectNoHorizontalScroll(ru);
    await shot(ru, "route-chains-ru-360");
    expect(ruCsp).toEqual([]);
    await context.close();
  } finally {
    await admin.dispose();
    const cleaner = await adminApi();
    try {
      const left = await cleaner.call<{
        items: { id: string; matchers: { value: string }[] }[];
      }>("GET", "/api/v1/routes");
      for (const r of left.items.filter((x) =>
        x.matchers.some((m) => m.value.startsWith(`infra-${CHAINS_PREFIX}-`)),
      )) {
        await cleaner.call("POST", `/api/v1/routes/${r.id}/move-open-alert-groups`);
        await cleaner.call("DELETE", `/api/v1/routes/${r.id}`);
      }
      await removeChains(cleaner, `${CHAINS_PREFIX}-`);
    } finally {
      await cleaner.dispose();
    }
    await dropRouting(CHAINS_PREFIX);
  }
  expect(csp).toEqual([]);
});
