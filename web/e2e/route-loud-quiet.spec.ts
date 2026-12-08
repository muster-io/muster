// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The section "Loud and Quiet" of the Route form against `muster dev` (C-36.FR-9, FR-11, AC-1, AC-10): the
// Verification of its story. The Admin creates "certificates" from the Informational profile: only "New Alert Group"
// is ticked and "Ack timeout" is unavailable while the ack timeout is off; turning the ack timeout on ticks it, the Admin
// unticks it and the Route stores `loud_events` [new_alert_group]. Paging ticks all seven. Ticking "New Alerts remove
// the acknowledgement" saves with If-Match, the API reads it back and the Audit log shows the diff. A Viewer sees the
// section read-only with the same ticks, 360 px wide. A Russian Admin, 360 px wide, sees the Russian texts, saves a
// change that the Audit log names in Russian, and the Routes list says nothing of Loud and Quiet; a Russian Viewer reads
// the ticks at 1280 px.

import { expect, test, type Locator, type Page } from "@playwright/test";

import {
  TEAM_SPEC_PASSWORD,
  adminApi,
  ensureLocalUser,
  expectNoHorizontalScroll,
  removeRoute,
  shot,
  shotOf,
  signIn,
  signInAdmin,
  watchCsp,
} from "./support";

test.describe.configure({ mode: "serial" });

const NAME = "certificates";
const VIEWER = "lq-viewer";
const RU_ADMIN = "lq-admin-ru";
const RU_VIEWER = "lq-viewer-ru";

const EN = {
  title: "Loud and Quiet",
  intro:
    "Which events of this Route are Loud. A Quiet event is still delivered, without Mentions and without a sound where the messenger allows it. Whom to mention is set on each Destination.",
  events: [
    "New Alert Group",
    "New Alerts",
    "Reopen",
    "Ack timeout",
    "End of Snooze",
    "Rise to critical",
    "Start of a Storm",
  ],
  ackOff: "The ack timeout is off on this Route",
  note: "Pages of Escalation chains, Reminders, Takeovers and the Mention of an Owner who loses an acknowledgement are always Loud.",
  removeAck: "New Alerts remove the acknowledgement",
  removeAckHint:
    "An acknowledged Alert Group becomes firing without an Owner when a new Alert joins it; its Escalation chains, or its ack timeout, start over.",
  learnMore: "Learn more: Loud and Quiet (opens in a new tab)",
};

const RU = {
  title: "Громкие и тихие события",
  intro:
    "Какие события этого маршрута громкие. Тихое событие всё равно доставляется — без упоминаний и, где мессенджер это позволяет, без звука. Кого упоминать, задаётся в каждом месте доставки.",
  events: [
    "Новая группа алертов",
    "Новые алерты",
    "Переоткрытие",
    "Тайм-аут подтверждения",
    "Конец откладывания",
    "Переход в критические",
    "Начало шторма",
  ],
  ackOff: "На этом маршруте тайм-аут подтверждения выключен",
  note: "Вызовы людей цепочками эскалации, напоминания, перехваты и упоминание владельца, потерявшего подтверждение, всегда громкие.",
  removeAck: "Новые алерты снимают подтверждение",
  removeAckHint:
    "Подтверждённая группа алертов снова становится активной без владельца, когда в неё приходит новый алерт; её цепочки эскалации или тайм-аут подтверждения начинаются заново.",
  learnMore: "Подробнее: Громкие и тихие события (откроется в новой вкладке)",
};

type Texts = typeof EN;

interface StoredRoute {
  id: string;
  name: string;
  policy: {
    loud_events: string[];
    new_alerts_remove_ack: boolean;
    ack_timeout: { enabled: boolean };
  };
}

let routeId = "";

async function stored(): Promise<StoredRoute> {
  const admin = await adminApi();
  try {
    return await admin.call<StoredRoute>("GET", `/api/v1/routes/${routeId}`);
  } finally {
    await admin.dispose();
  }
}

async function removeCertificates(): Promise<void> {
  const admin = await adminApi();
  try {
    await removeRoute(admin, NAME);
  } finally {
    await admin.dispose();
  }
}

/** A local user with the role whose web UI speaks language, ready to sign in with TEAM_SPEC_PASSWORD. */
async function ensureUser(login: string, role: string): Promise<void> {
  const admin = await adminApi();
  try {
    await ensureLocalUser(admin, login, role);
  } finally {
    await admin.dispose();
  }
}

/** Switches the signed-in user's web UI to Russian on the Profile. */
async function speakRussian(page: Page): Promise<void> {
  await page.goto("/profile");
  await page.getByLabel(/^(Language|Язык)$/).selectOption("ru");
  await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
}

function section(page: Page): Locator {
  return page.getByTestId("route-loud-quiet");
}

function box(page: Page, name: string): Locator {
  return section(page).getByRole("checkbox", { name, exact: true });
}

/** The seven tick boxes ticked as expected, in the order of the section. */
async function expectTicks(page: Page, texts: Texts, ticked: boolean[]): Promise<void> {
  await expect(section(page).getByTestId("route-loud-events").locator("label")).toHaveText(
    texts.events,
  );
  for (const [i, name] of texts.events.entries()) {
    await expect(box(page, name), name).toBeChecked({ checked: ticked[i] === true });
  }
}

/** The texts of the section: the title, the introduction, the note, the removal with its explanation, Learn more. */
async function expectTexts(page: Page, texts: Texts): Promise<void> {
  await expect(
    page.getByRole("group", { name: texts.title, exact: true }),
  ).toHaveAccessibleDescription(texts.intro);
  await expect(section(page).getByTestId("route-loud-quiet-always")).toHaveText(texts.note);
  await expect(box(page, texts.removeAck)).toHaveAccessibleDescription(texts.removeAckHint);
  await expect(
    section(page).getByRole("link", { name: texts.learnMore, exact: true }),
  ).toHaveAttribute("href", /\/concepts\/loud-and-quiet\/$/);
}

const ONLY_NEW_GROUP = [true, false, false, false, false, false, false];
const ALL_SEVEN = [true, true, true, true, true, true, true];

test.beforeAll(removeCertificates);
test.afterAll(removeCertificates);

test("the Informational profile ticks only New Alert Group, the ack timeout ticks Ack timeout, and Paging ticks all seven", async ({
  page,
}) => {
  const csp = watchCsp(page);
  await signInAdmin(page);

  // 1. New Route → Informational: only "New Alert Group", and "Ack timeout" unavailable while the ack timeout is off.
  await page.goto("/routes/new");
  await page.getByRole("button", { name: "Informational" }).click();
  await expectTexts(page, EN);
  await expectTicks(page, EN, ONLY_NEW_GROUP);
  await expect(box(page, "Ack timeout")).toBeDisabled();
  await expect(box(page, "Ack timeout")).toHaveAccessibleDescription(EN.ackOff);
  await expect(box(page, EN.removeAck)).not.toBeChecked();
  await shotOf(section(page), "loud-quiet-1-informational-en-1280");

  // 2. The ack timeout turned on ticks "Ack timeout"; the Admin unticks it and creates "certificates".
  await page
    .getByTestId("route-timers")
    .getByRole("switch", { name: "Ack timeout", exact: true })
    .check();
  await expect(box(page, "Ack timeout")).toBeEnabled();
  await expect(box(page, "Ack timeout")).toBeChecked();
  await expect(box(page, "Ack timeout")).not.toHaveAccessibleDescription(EN.ackOff);
  await shotOf(section(page), "loud-quiet-2-ack-timeout-turned-on-en-1280");
  await box(page, "Ack timeout").uncheck();
  await page.getByRole("textbox", { name: "Name" }).fill(NAME);
  await page.getByRole("button", { name: "Add matcher" }).click();
  await page.getByRole("textbox", { name: "Label of matcher 1" }).fill("alertname");
  await page.getByRole("textbox", { name: "Value of matcher 1" }).fill("LoudQuietCertificates");
  const create = page.waitForRequest(
    (r) => r.url().endsWith("/api/v1/routes") && r.method() === "POST",
  );
  await page.getByRole("button", { name: "Create", exact: true }).click();
  const sent: unknown = (await create).postDataJSON();
  expect(sent).toMatchObject({
    name: NAME,
    policy: {
      ack_timeout: { enabled: true },
      loud_events: ["new_alert_group"],
      new_alerts_remove_ack: false,
    },
  });
  await expect(page).toHaveURL(/\/routes$/);
  const admin = await adminApi();
  try {
    const list = await admin.call<{ items: { id: string; name: string }[] }>(
      "GET",
      "/api/v1/routes",
    );
    routeId = list.items.find((r) => r.name === NAME)?.id ?? "";
  } finally {
    await admin.dispose();
  }
  expect(routeId).not.toBe("");
  expect((await stored()).policy).toMatchObject({
    ack_timeout: { enabled: true },
    loud_events: ["new_alert_group"],
    new_alerts_remove_ack: false,
  });

  // The Route page: "New Alert Group" ticked, the other six unticked.
  await page.goto(`/routes/${routeId}`);
  await expectTicks(page, EN, ONLY_NEW_GROUP);
  await expect(box(page, "Ack timeout")).toBeEnabled();
  await expect(box(page, EN.removeAck)).not.toBeChecked();

  // 3. Paging on another new Route: all seven, and "New Alerts remove the acknowledgement" unticked.
  await page.goto("/routes/new");
  await page.getByRole("button", { name: "Paging" }).click();
  await expectTicks(page, EN, ALL_SEVEN);
  await expect(box(page, EN.removeAck)).not.toBeChecked();
  await shotOf(section(page), "loud-quiet-3-paging-en-1280");
  await page.setViewportSize({ width: 360, height: 800 });
  await expectTicks(page, EN, ALL_SEVEN);
  await expectNoHorizontalScroll(page);
  await shotOf(section(page), "loud-quiet-3-paging-en-360");
  expect(csp).toEqual([]);
});

test("New Alerts remove the acknowledgement is saved with If-Match and the Audit log shows its diff", async ({
  page,
}) => {
  const csp = watchCsp(page);
  await signInAdmin(page);

  // 4. Tick "New Alerts remove the acknowledgement" on "certificates" and save.
  await page.goto(`/routes/${routeId}`);
  await expect(box(page, EN.removeAck)).not.toBeChecked();
  await box(page, EN.removeAck).check();
  const put = page.waitForRequest(
    (r) => r.url().endsWith(`/api/v1/routes/${routeId}`) && r.method() === "PUT",
  );
  await page.getByRole("button", { name: "Save", exact: true }).click();
  const request = await put;
  expect(request.headers()["if-match"] ?? "").not.toBe("");
  const sent: unknown = request.postDataJSON();
  expect(sent).toMatchObject({
    policy: { loud_events: ["new_alert_group"], new_alerts_remove_ack: true },
  });
  await expect(page).toHaveURL(/\/routes$/);
  expect((await stored()).policy.new_alerts_remove_ack).toBe(true);

  await page.goto(`/admin/audit-log?resource_type=route&resource_id=${routeId}`);
  const diff = page
    .getByRole("row")
    .filter({ hasText: "route.updated" })
    .first()
    .getByTestId("audit-diff");
  await expect(diff).toHaveText(`${EN.removeAck}:no→changed toyes`);
  await shot(page, "loud-quiet-4-audit-log-en-1280");
  expect(csp).toEqual([]);
});

test("a Viewer sees the section read-only with the same ticks, 360 px wide", async ({
  browser,
}) => {
  await ensureUser(VIEWER, "viewer");
  const context = await browser.newContext({ viewport: { width: 360, height: 800 } });
  const page = await context.newPage();
  const csp = watchCsp(page);
  // 5. The Viewer's Route page.
  await signIn(page, VIEWER, TEAM_SPEC_PASSWORD);
  await page.goto(`/routes/${routeId}`);
  await expect(page.getByTestId("route-read-only")).toBeVisible();
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0);
  await expectTexts(page, EN);
  await expectTicks(page, EN, ONLY_NEW_GROUP);
  for (const name of [...EN.events, EN.removeAck]) {
    await expect(box(page, name), name).toBeDisabled();
  }
  await expect(box(page, EN.removeAck)).toBeChecked();
  await expectNoHorizontalScroll(page);
  await shotOf(section(page), "loud-quiet-5-viewer-en-360");
  expect(csp).toEqual([]);
  await context.close();
});

test("a Russian Admin, 360 px wide, reads the section in Russian, and the Audit log and the Routes list follow", async ({
  browser,
}) => {
  await ensureUser(RU_ADMIN, "admin");
  const context = await browser.newContext({ viewport: { width: 360, height: 800 } });
  const page = await context.newPage();
  const csp = watchCsp(page);
  await signIn(page, RU_ADMIN, TEAM_SPEC_PASSWORD);
  await speakRussian(page);

  // 6. The Russian texts of a new Route from the Informational profile.
  await page.goto("/routes/new");
  await page.getByRole("button", { name: "Информационный" }).click();
  await expectTexts(page, RU);
  await expectTicks(page, RU, ONLY_NEW_GROUP);
  await expect(box(page, "Тайм-аут подтверждения")).toBeDisabled();
  await expect(box(page, "Тайм-аут подтверждения")).toHaveAccessibleDescription(RU.ackOff);
  await expect(box(page, RU.removeAck)).toBeVisible();
  await expect(box(page, RU.removeAck)).not.toBeChecked();
  await expectNoHorizontalScroll(page);
  await shotOf(section(page), "loud-quiet-6-informational-ru-360");
  await page
    .getByTestId("route-timers")
    .getByRole("switch", { name: "Тайм-аут подтверждения", exact: true })
    .check();
  await expect(box(page, "Тайм-аут подтверждения")).toBeEnabled();
  await expect(box(page, "Тайм-аут подтверждения")).toBeChecked();
  await expectNoHorizontalScroll(page);

  // The Routes list is unchanged: nothing of Loud and Quiet in the row of "certificates".
  await page.goto("/routes");
  const row = page
    .getByTestId("route-row")
    .filter({ has: page.getByRole("link", { name: NAME, exact: true }) });
  await expect(row).toBeVisible();
  await expect(row).not.toContainText(/громк|тих/i);
  await expectNoHorizontalScroll(page);
  await shot(page, "loud-quiet-6-routes-list-ru-360");

  // A change of the Loud events, saved and named in the Audit log in Russian.
  await page.goto(`/routes/${routeId}`);
  await expectTicks(page, RU, ONLY_NEW_GROUP);
  await expect(box(page, RU.removeAck)).toBeChecked();
  await box(page, "Переоткрытие").check();
  const put = page.waitForRequest(
    (r) => r.url().endsWith(`/api/v1/routes/${routeId}`) && r.method() === "PUT",
  );
  await page.getByRole("button", { name: "Сохранить", exact: true }).click();
  const sent: unknown = (await put).postDataJSON();
  expect(sent).toMatchObject({
    policy: { loud_events: ["new_alert_group", "reopen"], new_alerts_remove_ack: true },
  });
  await expect(page).toHaveURL(/\/routes$/);
  expect((await stored()).policy.loud_events).toEqual(["new_alert_group", "reopen"]);
  await page.goto(`/admin/audit-log?resource_type=route&resource_id=${routeId}`);
  const diffs = page
    .getByRole("row")
    .filter({ hasText: "route.updated" })
    .getByTestId("audit-diff");
  await expect(diffs).toHaveText([
    'Громкие события:["new_alert_group"]→изменено на["new_alert_group","reopen"]',
    `${RU.removeAck}:нет→изменено нада`,
  ]);
  await shot(page, "loud-quiet-6-audit-log-ru-360");
  expect(csp).toEqual([]);
  await context.close();
});

test("a Russian Viewer reads the ticks at 1280 px", async ({ browser }) => {
  await ensureUser(RU_VIEWER, "viewer");
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  const page = await context.newPage();
  const csp = watchCsp(page);
  await signIn(page, RU_VIEWER, TEAM_SPEC_PASSWORD);
  await speakRussian(page);
  await page.goto(`/routes/${routeId}`);
  await expect(page.getByTestId("route-read-only")).toBeVisible();
  await expectTexts(page, RU);
  await expectTicks(page, RU, [true, false, true, false, false, false, false]);
  for (const name of [...RU.events, RU.removeAck]) {
    await expect(box(page, name), name).toBeDisabled();
  }
  await expect(box(page, RU.removeAck)).toBeChecked();
  await shotOf(section(page), "loud-quiet-6-viewer-ru-1280");
  expect(csp).toEqual([]);
  await context.close();
});
