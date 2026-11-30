// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The theme switch against `muster dev`, the browser emulating the light scheme: Verification steps 1 to 5 of its
// story. A User chooses Dark in the profile and the page turns dark at once; a reload with the bundle held back is dark
// before the bundle runs, from the browser's copy, and index.html is the same for everybody; the user menu switches
// too, without overwriting a name changed in another tab, and another tab follows on its next read of the profile.
// System follows the emulated scheme while a page is open; sign-out keeps the copy and a fresh browser follows the
// system. The pages of the Alert Group list and page, the profile, the Route page and the statistics page render in
// both themes, at 1280 and 360 px, in English and in Russian.

import { createHash } from "node:crypto";

import { expect, request, test, type Browser, type Page } from "@playwright/test";

import {
  APP,
  Api,
  TEAM_SPEC_PASSWORD,
  adminApi,
  alertGroupOf,
  createRoute,
  deleteRoute,
  ensureLocalUser,
  expectNoHorizontalScroll,
  fakeIntegration,
  fam,
  notify,
  removeIntegration,
  shot,
  signIn,
  watchCsp,
} from "./support";

test.describe.configure({ mode: "serial" });
test.use({ colorScheme: "light" });

type Theme = "system" | "light" | "dark";

/** What the document shows: its theme, its computed color-scheme and whether its background is dark. */
interface Look {
  theme: string | undefined;
  scheme: string;
  dark: boolean;
}

/** Reads the document's look; the background's colour goes through a canvas, which takes any CSS colour. */
function look(page: Page): Promise<Look> {
  return page.evaluate(() => {
    const canvas = document.createElement("canvas");
    canvas.width = 1;
    canvas.height = 1;
    const context = canvas.getContext("2d");
    if (context === null || document.body === null) {
      return { theme: undefined, scheme: "", dark: false };
    }
    context.fillStyle = getComputedStyle(document.body).backgroundColor;
    context.fillRect(0, 0, 1, 1);
    const [r = 0, g = 0, b = 0] = context.getImageData(0, 0, 1, 1).data;
    return {
      theme: document.documentElement.dataset.theme,
      scheme: getComputedStyle(document.documentElement).colorScheme,
      dark: (0.2126 * r + 0.7152 * g + 0.0722 * b) / 255 < 0.5,
    };
  });
}

/** Waits until the page shows the theme, light or dark, in its attribute, its color-scheme and its background. */
async function expectLook(page: Page, shown: "light" | "dark"): Promise<void> {
  await expect
    .poll(() => look(page).catch(() => undefined))
    .toEqual({ theme: shown, scheme: shown, dark: shown === "dark" });
}

/** Marks the page, so that a check after a change can tell that the page was not loaded again. */
async function mark(page: Page): Promise<void> {
  await page.evaluate(() => {
    document.documentElement.dataset.themeSpecMark = "kept";
  });
}

async function expectNotReloaded(page: Page): Promise<void> {
  await expect(page.locator("html")).toHaveAttribute("data-theme-spec-mark", "kept");
}

/** Calls the API in a session of the User's own, which it ends afterwards. */
async function asUser<T>(login: string, work: (own: Api) => Promise<T>): Promise<T> {
  const own = await Api.signIn(login, TEAM_SPEC_PASSWORD);
  try {
    return await work(own);
  } finally {
    await own.call("DELETE", "/api/v1/sessions/current");
    await own.dispose();
  }
}

/** Changes a User's profile, keeping the name unless the change names one. */
async function setProfile(
  login: string,
  change: { name?: string; theme?: Theme; language?: "en" | "ru" | null },
): Promise<void> {
  await asUser(login, async (own) => {
    const me = await own.call<{ user: { name: string } }>("GET", "/api/v1/me");
    await own.call("PUT", "/api/v1/me", { name: me.user.name, ...change });
  });
}

/** The profile as a User reads it. */
function profileOf(login: string): Promise<{ user: { name: string }; theme: Theme }> {
  return asUser(login, (own) => own.call("GET", "/api/v1/me"));
}

/** The theme buttons of the open user menu. */
function menuChoice(page: Page, name: string) {
  return page.getByRole("menu").getByRole("button", { name, exact: true });
}

async function chooseInMenu(page: Page, name: string): Promise<void> {
  await page.getByTestId("user-menu-name").click();
  const saved = page.waitForResponse(
    (r) => r.url().endsWith("/api/v1/me") && r.request().method() === "PUT",
  );
  await menuChoice(page, name).click();
  expect((await saved).status()).toBe(200);
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);
}

function sha256(body: Buffer): string {
  return createHash("sha256").update(body).digest("hex");
}

const OLGA = "theme-olga";
const IVAN = "theme-ivan";

test.beforeAll(async () => {
  const admin = await adminApi();
  try {
    await ensureLocalUser(admin, OLGA, "responder");
    await ensureLocalUser(admin, IVAN, "responder");
  } finally {
    await admin.dispose();
  }
  await setProfile(OLGA, { name: OLGA, theme: "system", language: null });
  await setProfile(IVAN, { name: IVAN, theme: "system", language: null });
});

test("Dark in the profile applies at once, before the first paint after a reload, and in the user menu", async ({
  page,
  browser,
}) => {
  test.setTimeout(180_000);
  const csp = watchCsp(page);
  await signIn(page, OLGA, TEAM_SPEC_PASSWORD);

  // 1. The section "Theme": the hint, three buttons, System pressed; Dark turns the page dark at once.
  await page.goto("/profile");
  const section = page
    .locator('[data-slot="card"]')
    .filter({ has: page.getByRole("heading", { name: "Theme", level: 2 }) });
  await expect(
    section.getByText("Applies at once, on this device and in your profile.", { exact: true }),
  ).toBeVisible();
  await expect(section.getByRole("group", { name: "Theme" }).getByRole("button")).toHaveText([
    "System",
    "Light",
    "Dark",
  ]);
  await expect(section.getByRole("button", { name: "System" })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await expect(section.getByTestId("theme-status")).toHaveText("As in the system: now light.");
  await expectLook(page, "light");
  // The dark: variants follow the document's theme too, not the emulated scheme: the Name field's dark:bg-input/30.
  const nameField = page.getByLabel("Name");
  const fieldBackground = () => nameField.evaluate((el) => getComputedStyle(el).backgroundColor);
  expect(await fieldBackground()).toBe("rgba(0, 0, 0, 0)");
  await mark(page);
  const saved = page.waitForResponse(
    (r) => r.url().endsWith("/api/v1/me") && r.request().method() === "PUT",
  );
  await section.getByRole("button", { name: "Dark", exact: true }).click();
  await expectLook(page, "dark");
  await expect.poll(fieldBackground).not.toBe("rgba(0, 0, 0, 0)");
  await expect(section.getByRole("button", { name: "Dark" })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await expect(section.getByTestId("theme-status")).toHaveText("Always dark.");
  const put = await saved;
  expect(put.status()).toBe(200);
  expect(put.request().postDataJSON()).toEqual({ name: OLGA, theme: "dark" });
  await expectNotReloaded(page);
  const me = await page.request.get("/api/v1/me");
  expect(await me.json()).toMatchObject({ theme: "dark" });
  expect(await page.evaluate(() => window.localStorage.getItem("muster-theme"))).toBe("dark");
  await shot(page, "theme-profile-dark");

  // 2. The Alert Group list, then a reload with the bundle held back: dark before the bundle runs.
  await page.goto("/alert-groups");
  await expect(page.getByRole("heading", { name: "Alert Groups", level: 1 })).toBeVisible();
  let release: (() => void) | undefined;
  const held = new Promise<void>((done) => {
    release = done;
  });
  await page.route(/\/assets\/[^/]+\.js$/, async (route) => {
    await held;
    // A request of the page before the reload ends with it; only the reloaded page's go on.
    await route.continue().catch(() => undefined);
  });
  await page.reload({ waitUntil: "commit" });
  await expectLook(page, "dark");
  expect(await page.evaluate(() => document.getElementById("root")?.childElementCount)).toBe(0);
  await shot(page, "theme-before-bundle-dark");
  release?.();
  await expect(page.getByRole("heading", { name: "Alert Groups", level: 1 })).toBeVisible();
  await expectLook(page, "dark");

  // index.html is the same for every person: with this session, with another, and without one.
  const mine = await (await page.request.get("/")).body();
  const admin = await adminApi();
  const theirs = await (await admin.context.get("/")).body();
  await admin.dispose();
  const anonymous = await request.newContext({ baseURL: APP });
  const nobody = await (await anonymous.get("/")).body();
  await anonymous.dispose();
  const hashes = [sha256(mine), sha256(theirs), sha256(nobody)];
  expect(new Set(hashes).size, hashes.join(" ")).toBe(1);
  expect(mine.toString("utf8")).toContain('<script src="/theme-init.js"></script>');
  const script = await page.request.get("/theme-init.js");
  expect(script.status()).toBe(200);
  expect(script.headers()["content-type"]).toMatch(/^text\/javascript/);

  // 3. The user menu: Light at once, then Dark again.
  await mark(page);
  await page.getByTestId("user-menu-name").click();
  const menu = page.getByRole("menu");
  await expect(menu.getByTestId("theme-switch").getByRole("button")).toHaveText([
    "System",
    "Light",
    "Dark",
  ]);
  await expect(menuChoice(page, "Dark")).toHaveAttribute("aria-pressed", "true");
  await shot(page, "theme-menu-dark");
  const light = page.waitForResponse(
    (r) => r.url().endsWith("/api/v1/me") && r.request().method() === "PUT",
  );
  await menuChoice(page, "Light").click();
  await expectLook(page, "light");
  await expect(menu.getByTestId("theme-status")).toHaveText("Always light.");
  expect((await light).status()).toBe(200);
  await shot(page, "theme-menu-light");
  await page.keyboard.press("Escape");
  await chooseInMenu(page, "Dark");
  await expectLook(page, "dark");
  await expectNotReloaded(page);

  // Another tab renames the person; a choice in the menu of the first tab keeps the new name.
  const other = await page.context().newPage();
  await other.goto("/profile");
  await expectLook(other, "dark");
  await other.getByLabel("Name").fill("Olga Theme");
  await other.getByRole("button", { name: "Save" }).click();
  await expect(other.getByTestId("details-status")).toHaveText("Saved.");
  await page.getByTestId("user-menu-name").click();
  const renamed = page.waitForResponse(
    (r) => r.url().endsWith("/api/v1/me") && r.request().method() === "PUT",
  );
  await menuChoice(page, "Light").click();
  const kept = await renamed;
  expect(kept.request().postDataJSON()).toEqual({ name: "Olga Theme", theme: "light" });
  await page.keyboard.press("Escape");
  await expect(page.getByTestId("user-menu-name")).toHaveText("Olga Theme");
  expect(await profileOf(OLGA)).toMatchObject({ user: { name: "Olga Theme" }, theme: "light" });

  // The other tab follows on its next read of the profile, here the user menu's, without a reload.
  await mark(other);
  await expectLook(other, "dark");
  await other.getByTestId("user-menu-name").click();
  await expectLook(other, "light");
  await expect(
    other.getByRole("menu").getByRole("button", { name: "Light", exact: true }),
  ).toHaveAttribute("aria-pressed", "true");
  await expectNotReloaded(other);
  await other.close();

  // Another browser, whose system is light: dark from the profile's read on, after sign-in.
  await setProfile(OLGA, { theme: "dark" });
  const elsewhere = await newBrowser(browser);
  await signIn(elsewhere, OLGA, TEAM_SPEC_PASSWORD);
  await elsewhere.goto("/alert-groups");
  await expectLook(elsewhere, "dark");
  await elsewhere.context().close();

  await setProfile(OLGA, { theme: "system" });
  expect(csp).toEqual([]);
});

/** A browser of its own, signed out, whose system is light. */
async function newBrowser(browser: Browser): Promise<Page> {
  const context = await browser.newContext({
    baseURL: APP,
    colorScheme: "light",
    locale: "en-US",
    timezoneId: "Europe/Berlin",
    viewport: { width: 1280, height: 800 },
  });
  return context.newPage();
}

test("System follows the system while the page is open; Light and Dark ignore it", async ({
  page,
}) => {
  const csp = watchCsp(page);
  await signIn(page, IVAN, TEAM_SPEC_PASSWORD);
  await page.goto("/alert-groups");
  await expect(page.getByRole("heading", { name: "Alert Groups", level: 1 })).toBeVisible();
  await expectLook(page, "light");
  await mark(page);
  await page.emulateMedia({ colorScheme: "dark" });
  await expectLook(page, "dark");
  await page.emulateMedia({ colorScheme: "light" });
  await expectLook(page, "light");
  await expectNotReloaded(page);

  await chooseInMenu(page, "Dark");
  await page.emulateMedia({ colorScheme: "dark" });
  await page.emulateMedia({ colorScheme: "light" });
  await expectLook(page, "dark");
  await chooseInMenu(page, "Light");
  await page.emulateMedia({ colorScheme: "dark" });
  await expectLook(page, "light");
  await chooseInMenu(page, "System");
  await expectLook(page, "dark");
  await page.getByTestId("user-menu-name").click();
  await expect(page.getByRole("menu").getByTestId("theme-status")).toHaveText(
    "As in the system: now dark.",
  );
  await page.emulateMedia({ colorScheme: "light" });
  await expect(page.getByRole("menu").getByTestId("theme-status")).toHaveText(
    "As in the system: now light.",
  );
  await expectLook(page, "light");
  await expectNotReloaded(page);
  expect(csp).toEqual([]);
});

test("sign-out keeps the copy, which holds the theme only; a fresh browser follows the system", async ({
  page,
  browser,
}) => {
  const csp = watchCsp(page);
  await setProfile(IVAN, { theme: "dark" });
  await signIn(page, IVAN, TEAM_SPEC_PASSWORD);
  await expectLook(page, "dark");
  await page.getByTestId("user-menu-name").click();
  await page.getByRole("menuitem", { name: "Sign out" }).click();
  await expect(page.getByRole("button", { name: "Sign in", exact: true })).toBeVisible();
  await expect(page).toHaveURL(/\/sign-in$/);
  await expectLook(page, "dark");
  await shot(page, "theme-sign-in-after-sign-out");
  // The copy is the theme alone: nothing in the browser's storage names the person.
  const stored = await page.evaluate(() =>
    Object.entries(window.localStorage).map(([key, value]) => `${key}=${value}`),
  );
  expect(stored).toContain("muster-theme=dark");
  expect(stored.join(" ")).not.toMatch(/theme-ivan|US[0-9A-Z]{12}/);
  // The password setup page, which has no profile either, uses the copy too.
  await page.goto("/password-setup");
  await expectLook(page, "dark");

  const fresh = await newBrowser(browser);
  await fresh.goto("/sign-in");
  await expect(fresh.getByRole("button", { name: "Sign in", exact: true })).toBeVisible();
  await expectLook(fresh, "light");
  await mark(fresh);
  await fresh.emulateMedia({ colorScheme: "dark" });
  await expectLook(fresh, "dark");
  await expectNotReloaded(fresh);
  await shot(fresh, "theme-sign-in-fresh-dark");
  await fresh.context().close();

  await setProfile(IVAN, { theme: "system" });
  expect(csp).toEqual([]);
});

test.describe("the five pages in both themes", () => {
  const TITLE = "ThemeSpecDiskFillingUp";
  let integrationId = "";
  let routeId = "";
  let groupId = "";

  test.beforeAll(async () => {
    test.setTimeout(120_000);
    const admin = await adminApi();
    await removeIntegration(admin, "theme-pages");
    await admin.dispose();
    integrationId = await fakeIntegration("theme-pages");
    routeId = await createRoute("theme-pages", "theme-pages", ["alertname"]);
    await fam("PUT", "/groups/thp", {
      receiver: "theme-pages",
      route: "{}",
      labels: { alertname: TITLE },
    });
    await fam("PUT", "/groups/thp/alerts/a1", {
      labels: { team: "theme-pages", alertname: TITLE, severity: "critical", pod: "disk-0" },
      annotations: { summary: "The disk of disk-0 fills up" },
    });
    await notify(integrationId, "thp", { reason: "first notification" });
    groupId = await alertGroupOf(integrationId, TITLE);
  });

  test.afterAll(async () => {
    await setProfile(OLGA, { theme: "system", language: null });
    if (routeId !== "") {
      await deleteRoute(routeId);
    }
    const admin = await adminApi();
    await removeIntegration(admin, "theme-pages");
    await admin.dispose();
  });

  const TEXTS = {
    en: { list: "Alert Groups", profile: "Profile", statistics: "Statistics", firing: "Firing" },
    ru: { list: "Группы алертов", profile: "Профиль", statistics: "Статистика", firing: "Горит" },
  } as const;

  for (const language of ["en", "ru"] as const) {
    test(`in ${language === "en" ? "English" : "Russian"}, light and dark, 1280 and 360 px wide`, async ({
      page,
    }) => {
      test.setTimeout(300_000);
      const csp = watchCsp(page);
      const texts = TEXTS[language];
      await setProfile(OLGA, { language });
      await signIn(page, OLGA, TEAM_SPEC_PASSWORD);
      for (const theme of ["light", "dark"] as const) {
        await setProfile(OLGA, { theme });
        for (const width of [1280, 360]) {
          await page.setViewportSize({ width, height: width === 360 ? 740 : 800 });
          const check = async (shown: string) => {
            await expectLook(page, theme);
            if (width === 360) {
              await expectNoHorizontalScroll(page);
            }
            await shot(page, `theme-${shown}-${theme}-${language}-${width}`);
          };

          await page.goto("/alert-groups");
          await expect(page.getByRole("heading", { name: texts.list, level: 1 })).toBeVisible();
          // A row of the table at 1280 px, a compact row at 360 px.
          const row = page
            .locator('tr, [data-testid="alert-group-row"]')
            .filter({ hasText: TITLE });
          await expect(row.getByTestId("alert-group-status")).toHaveText(texts.firing);
          await check("list");

          await page.goto(`/alert-groups/${groupId}`);
          await expect(page.getByRole("heading", { name: TITLE, level: 1 })).toBeVisible();
          await expect(page.getByTestId("timeline-entry").first()).toBeVisible();
          await check("alert-group");
          if (language === "en") {
            // A dialog in the theme.
            await page.getByRole("button", { name: "Snooze", exact: true }).click();
            await expect(page.getByRole("dialog")).toBeVisible();
            await check("alert-group-dialog");
            await page.keyboard.press("Escape");
            await expect(page.getByRole("dialog")).toHaveCount(0);
          }

          await page.goto("/profile");
          await expect(page.getByRole("heading", { name: texts.profile, level: 1 })).toBeVisible();
          await check("profile");

          await page.goto(`/routes/${routeId}`);
          await expect(page.getByRole("heading", { name: "theme-pages", level: 1 })).toBeVisible();
          await check("route");

          await page.goto("/statistics");
          await expect(
            page.getByRole("heading", { name: texts.statistics, level: 1 }),
          ).toBeVisible();
          // The chart of a Route, per day.
          const item = page.getByTestId("statistics-row").filter({
            has: page.getByTestId("statistics-name").getByText("theme-pages", { exact: true }),
          });
          await item.getByRole("button", { name: "theme-pages" }).click();
          await expect(page.getByTestId("statistics-days")).toBeVisible();
          await check("statistics");

          // The user menu in the theme.
          await page.getByTestId("user-menu-name").click();
          await expect(page.getByRole("menu")).toBeVisible();
          await check("menu");
          await page.keyboard.press("Escape");
        }
      }
      expect(csp).toEqual([]);
    });
  }
});
