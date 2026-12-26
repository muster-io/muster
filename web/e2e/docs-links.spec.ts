// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The documentation links next to the page titles (C-21.FR-11, C-21.AC-8) against `muster dev`, a development build
// whose documentation version is "latest": every page of Alert Groups, Integrations, Routes, Connections and
// Destinations has the Guide link to its row of reference.md, a Connection or a Destination the one of its type or
// mode; a link opens the page in a new tab, which the spec answers itself, so that the run needs no network, and which
// receives no Referer; nothing is loaded from the site before; "Learn more" beside the dashboard of the Home page opens
// the section of the dashboard (C-40.FR-12); the pages outside an active, full session (sign-in,
// password setup, the TOTP enrolment and prompt), the page about a missing Permission and the empty states have none;
// the link reads «Руководство» in Russian; and the pages keep no horizontal scrollbar at 360 px. "Learn more" in the
// editor of Notification rule sequences opens their page at the section of the editor.

import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { isDeepStrictEqual } from "node:util";

import { type Browser, type BrowserContext, type Page, expect } from "@playwright/test";

import { test } from "./admin-language";
import { activate, guideExample } from "./message-profile-guide";
import {
  type Api,
  adminApi,
  expectNoHorizontalScroll,
  fakeIntegration,
  fam,
  freshCode,
  notify,
  shot,
  signIn,
  signInAdmin,
  signInLocally,
  shownSecret,
  watchCsp,
  withDirectPages,
} from "./support";

test.describe.configure({ mode: "serial" });

const SITE = "https://muster-io.github.io/muster";
const DOCS = `${SITE}/latest/`;
const FWH = "http://127.0.0.1:18093";
const NONE = { everyone: "none", user_ids: [], groups: [] };
const MENTIONS = {
  new_alert_group: NONE,
  new_alerts: NONE,
  reopen: NONE,
  ack_timeout: NONE,
  snooze_ended: NONE,
  rise_to_urgent: NONE,
};
const DESTINATIONS = ["docs-telegram", "docs-slack", "docs-template", "docs-events"];

interface Named {
  id: string;
  name: string;
}

let admin: Api;
const ids = {
  integration: "",
  alertGroup: "",
  snapshot: "",
  route: "",
  connections: {} as Record<string, string>,
  destinations: {} as Record<string, string>,
};

/** The site's pages the context opened, with whether the request carried a Referer. */
interface SiteRequest {
  url: string;
  referer: string | undefined;
}

/** Answers the documentation site inside the context, so that nothing leaves the machine; records the requests. */
async function answerSite(context: BrowserContext, builtPage?: string): Promise<SiteRequest[]> {
  const requests: SiteRequest[] = [];
  await context.route(`${SITE}/**`, async (route) => {
    const headers = await route.request().allHeaders();
    requests.push({ url: route.request().url(), referer: headers.referer });
    await route.fulfill({
      status: 200,
      contentType: "text/html",
      // Only the static article is needed. Never load assets from the public site.
      ...(builtPage && { headers: { "Content-Security-Policy": "default-src 'none'" } }),
      body: builtPage ?? "<!doctype html><title>Muster documentation</title><h1>Documentation</h1>",
    });
  });
  return requests;
}

/** The links of a page to the documentation site. */
function siteLinks(page: Page) {
  return page.locator(`a[href^="${SITE}"]`);
}

/** The Guide link beside the title, by its accessible name. */
function guide(page: Page, about: string) {
  return page.getByRole("link", { name: `Guide: ${about} (opens in a new tab)`, exact: true });
}

/** The page shows its title with exactly one Guide link, to target, beside it. */
async function expectGuide(
  page: Page,
  title: string | RegExp,
  about: string,
  target: string,
): Promise<void> {
  const heading = page.getByRole("heading", { level: 1, name: title, exact: true });
  await expect(heading).toBeVisible();
  const link = guide(page, about);
  await expect(link).toHaveText("Guide");
  await expect(link).toHaveAttribute("href", DOCS + target);
  await expect(link).toHaveAttribute("target", "_blank");
  const rel = (await link.getAttribute("rel")) ?? "";
  expect(rel.split(" ")).toEqual(expect.arrayContaining(["noopener", "noreferrer"]));
  await expect(page.getByTestId("page-title").filter({ has: heading })).toContainText("Guide");
  // One Guide; the fields and problems of a page add their own "Learn more" and "How to fix".
  await expect(page.getByRole("link", { name: /^Guide: / })).toHaveCount(1);
}

test.beforeAll(async () => {
  test.setTimeout(120_000);
  admin = await adminApi();
  ids.integration = await fakeIntegration("docs-links");
  await fam("PUT", "/groups/dl", {
    receiver: "docs-links",
    route: "{}",
    labels: { alertname: "DocsLinks" },
  });
  await fam("PUT", "/groups/dl/alerts/a1", {
    labels: { alertname: "DocsLinks", instance: "a1" },
    annotations: { summary: "Documentation links" },
  });
  await notify(ids.integration, "dl", { reason: "first notification" });

  await test.step("Find the example data and set up the Destinations and Viewer", async () => {
    await removeDestinations(admin);
    const alerts = await admin.call<{ items: { alert_group?: { id: string } }[] }>(
      "GET",
      `/api/v1/integrations/${ids.integration}/alerts`,
    );
    ids.alertGroup = alerts.items[0]?.alert_group?.id ?? "";
    expect(ids.alertGroup, "the Alert Group of the spec").not.toBe("");
    const snapshots = await admin.call<{ items: Named[] }>(
      "GET",
      `/api/v1/stored-snapshots?integration=${ids.integration}`,
    );
    ids.snapshot = snapshots.items[0]?.id ?? "";
    expect(ids.snapshot, "the Stored Snapshot of the spec").not.toBe("");
    const routes = await admin.call<{ items: (Named & { is_default: boolean })[] }>(
      "GET",
      "/api/v1/routes?limit=500",
    );
    ids.route = routes.items.find((r) => r.is_default)?.id ?? "";
    const connections = await admin.call<{ items: Named[] }>(
      "GET",
      "/api/v1/connections?limit=500",
    );
    for (const c of connections.items) {
      ids.connections[c.name] = c.id;
    }
    for (const name of [
      "Example Mattermost",
      "Example Telegram",
      "Example Slack",
      "Example Bridge",
    ]) {
      expect(ids.connections[name], `the demo Connection ${name}`).toBeDefined();
    }

    const create = async (body: Record<string, unknown>) =>
      (
        await admin.call<{ destination: Named }>("POST", "/api/v1/destinations", {
          mentions: MENTIONS,
          ...body,
        })
      ).destination.id;
    ids.destinations.telegram = await create({
      type: "telegram",
      name: "docs-telegram",
      connection_id: ids.connections["Example Telegram"],
      channel_id: "@muster_alerts",
      limiter: { limit: 30, per_seconds: 1 },
    });
    ids.destinations.slack = await create({
      type: "slack",
      name: "docs-slack",
      connection_id: ids.connections["Example Slack"],
      channel_id: "C0FAKEALERTS",
      limiter: { limit: 1, per_seconds: 1 },
    });
    ids.destinations.template = await create({
      type: "webhook",
      name: "docs-template",
      mode: "template",
      template: {
        create: { method: "POST", url: `${FWH}/docs/messages`, headers: [], body: "{}" },
        update: { method: "PUT", url: `${FWH}/docs/messages/1`, headers: [], body: "{}" },
      },
      proxy: { enabled: false },
      limiter: { limit: 50, per_seconds: 1 },
    });
    ids.destinations.events = await create({
      type: "webhook",
      name: "docs-events",
      mode: "events",
      events: { url: `${FWH}/docs/events`, headers: [] },
      proxy: { enabled: false },
      limiter: { limit: 50, per_seconds: 1 },
    });

    const viewer = await admin.createUser("docs-viewer", "viewer");
    await admin.call("POST", "/api/v1/password-setups", {
      token: viewer.token,
      password: "docs-viewer-1",
    });
  });
});

test.afterAll(async () => {
  try {
    await removeDestinations(admin);
  } finally {
    await admin.dispose();
  }
});

async function removeDestinations(api: Api): Promise<void> {
  const list = await api.call<{ items: Named[] }>("GET", "/api/v1/destinations?limit=500");
  for (const d of list.items.filter((x) => DESTINATIONS.includes(x.name))) {
    await api.call("DELETE", `/api/v1/destinations/${d.id}`);
  }
}

test("the Guide link opens the page of the running version in a new tab without a Referer", async ({
  page,
  context,
}) => {
  const requests = await answerSite(context);
  const csp = watchCsp(page);
  await signInAdmin(page);
  await page.goto("/routes");
  await expectGuide(page, "Routes", "Routes", "concepts/routes-and-group-keys/");
  expect(requests, "nothing is loaded from the site before the link is followed").toEqual([]);
  await expect(page.locator('meta[http-equiv="x-dns-prefetch-control"]')).toHaveAttribute(
    "content",
    "off",
  );

  const opened = context.waitForEvent("page");
  await guide(page, "Routes").click();
  const docs = await opened;
  await docs.waitForLoadState();
  expect(docs.url()).toBe(`${DOCS}concepts/routes-and-group-keys/`);
  await expect(docs.getByRole("heading", { name: "Documentation" })).toBeVisible();
  expect(requests).toEqual([{ url: `${DOCS}concepts/routes-and-group-keys/`, referer: undefined }]);
  expect(await docs.evaluate(() => window.opener)).toBeNull();
  await docs.close();
  expect(csp).toEqual([]);
});

test("Learn more in the editor of Notification rules opens their page at the section of the editor", async ({
  page,
  context,
}) => {
  const requests = await answerSite(context);
  await signInAdmin(page);
  await page.goto("/profile");
  const section = page.getByTestId("notification-rules-section");
  await section.getByRole("button", { name: "Edit sequences" }).click();
  const link = section
    .getByTestId("notification-rules-editor")
    .getByRole("link", { name: "Learn more: Edit sequences (opens in a new tab)", exact: true });
  await expect(link).toHaveAttribute("href", `${DOCS}concepts/notification-rules/#editor`);
  const opened = context.waitForEvent("page");
  await link.click();
  const docs = await opened;
  await docs.waitForLoadState();
  expect(docs.url()).toBe(`${DOCS}concepts/notification-rules/#editor`);
  expect(requests).toEqual([{ url: `${DOCS}concepts/notification-rules/`, referer: undefined }]);
  await docs.close();
  await section.getByRole("button", { name: "Cancel" }).click();
});

test("Learn more for direct messages opens each section in a new tab without a Referer", async ({
  page,
  context,
}) => {
  test.setTimeout(180_000);
  const requests = await answerSite(context);
  await withDirectPages(page, 7757, "telegram", async (_, ru) => {
    async function follow(key: string, path: string) {
      const link = page.locator(`a[data-docs="${key}"]`);
      await expect(link).toHaveText(ru ? "Подробнее" : "Learn more");
      const url = `${DOCS}${path}/`;
      await expect(link).toHaveAttribute("href", url + "#direct-messages");
      expect(requests).toEqual([]);
      const opened = context.waitForEvent("page");
      await link.click();
      const tab = await opened;
      await expect(tab).toHaveURL(url + "#direct-messages");
      await tab.waitForLoadState();
      expect(requests.splice(0)).toEqual([{ url, referer: undefined }]);
      await tab.close();
    }

    await page.goto("/profile");
    await expect(page.getByTestId("link-unreachable")).toBeVisible();
    await follow("problem.account_link_unreachable", "messengers/account-links");
    await page
      .getByTestId("notification-rules-section")
      .getByRole("button", { name: ru ? "Редактировать цепочки" : "Edit sequences" })
      .click();
    await follow("field.notification_rules_direct_message", "concepts/notification-rules");
    await page.goto("/admin/organization/alert-handling");
    await expect(
      page.getByRole("switch", { name: ru ? "Личные сообщения" : "Direct messages", exact: true }),
    ).toBeChecked();
    await follow("field.organization_direct_messages", "configure/organization");
  });
});

test("the Test tab of a Destination links its step-by-step test and its Escalation chains to Testing a Destination", async ({
  page,
  context,
}) => {
  await answerSite(context);
  const csp = watchCsp(page);
  await signInAdmin(page);
  await page.goto(`/destinations/${ids.destinations.slack}`);
  await page
    .getByTestId("destination-test-preview")
    .getByRole("tab", { name: "Test", exact: true })
    .click();
  for (const [section, anchor] of [
    ["destination-step-test", "step-by-step"],
    ["destination-chain-play", "play"],
  ] as const) {
    const link = page.getByTestId(section).getByTestId("docs-link");
    const url = `${DOCS}concepts/testing-a-destination/#${anchor}`;
    await expect(link).toHaveText("Learn more");
    await expect(link).toHaveAttribute("href", url);
    await expect(link).toHaveAttribute("target", "_blank");
    const opened = context.waitForEvent("page");
    await link.click();
    const docs = await opened;
    await docs.waitForLoadState();
    expect(docs.url()).toBe(url);
    await expect(docs.getByRole("heading", { name: "Documentation" })).toBeVisible();
    await docs.close();
  }
  expect(csp).toEqual([]);
});

test("every page of Alert Groups, Integrations, Routes, Connections and Destinations links to its guide", async ({
  page,
  context,
}) => {
  test.setTimeout(180_000);
  const requests = await answerSite(context);
  const csp = watchCsp(page);
  await signInAdmin(page);

  await page.goto("/alert-groups");
  await expectGuide(page, "Alert Groups", "Alert Groups", "concepts/alert-groups/");
  await page.goto(`/alert-groups/${ids.alertGroup}`);
  await expectGuide(
    page,
    /DocsLinks/,
    "Alert Group statuses and commands",
    "concepts/statuses-and-commands/",
  );

  await page.goto("/integrations");
  await expectGuide(page, "Integrations", "Integrations", "integrations/alertmanager/");
  await page.goto("/integrations/new");
  await expectGuide(page, "Create integration", "Integrations", "integrations/alertmanager/");
  await page.goto(`/integrations/${ids.integration}`);
  await expectGuide(page, "docs-links", "Integrations", "integrations/alertmanager/");
  await page.goto(`/integrations/${ids.integration}/edit`);
  await expectGuide(page, "Edit integration", "Integrations", "integrations/alertmanager/");
  await page.goto(`/integrations/${ids.integration}/snapshots/${ids.snapshot}`);
  await expectGuide(page, "Stored Snapshot", "Stored Snapshots", "concepts/snapshot-semantics/");

  await page.goto("/routes/new");
  await expectGuide(page, "Create route", "Routes", "concepts/routes-and-group-keys/");
  await page.goto(`/routes/${ids.route}`);
  await expectGuide(page, "Default", "Routes", "concepts/routes-and-group-keys/");

  await page.goto("/connections");
  await expectGuide(page, "Connections", "Connections", "messengers/");
  await page.goto("/connections/new");
  await expectGuide(page, "New Connection", "Connections", "messengers/");
  for (const [name, about, target] of [
    ["Example Telegram", "Telegram Connection", "messengers/telegram/"],
    ["Example Mattermost", "Mattermost Connection", "messengers/mattermost/"],
    ["Example Slack", "Slack Connection", "messengers/slack/"],
    ["Example Bridge", "Bridge Connection", "messengers/bridge/"],
  ] as const) {
    await page.goto(`/connections/${ids.connections[name]}`);
    await expectGuide(page, name, about, target);
  }

  await page.goto("/destinations");
  await expectGuide(
    page,
    "Destinations",
    "Destinations",
    "messengers/#what-each-destination-type-can-do",
  );
  await page.goto("/destinations/new");
  await expectGuide(
    page,
    "New Destination",
    "Destinations",
    "messengers/#what-each-destination-type-can-do",
  );
  for (const [key, name, about, target] of [
    ["telegram", "docs-telegram", "Telegram Destination", "messengers/telegram/#add-a-destination"],
    [
      "slack",
      "docs-slack",
      "Slack Destination",
      "messengers/slack/#invite-the-bot-and-create-destinations",
    ],
    ["template", "docs-template", "Outgoing webhook templates", "outgoing-webhooks/templates/"],
    ["events", "docs-events", "Outgoing webhook events", "outgoing-webhooks/events/"],
  ] as const) {
    await page.goto(`/destinations/${ids.destinations[key]}`);
    await expectGuide(page, name, about, target);
  }

  // From the list: Connections → the demo Telegram Connection.
  await page.goto("/connections");
  await page.getByRole("link", { name: "Example Telegram", exact: true }).click();
  await expect(guide(page, "Telegram Connection")).toHaveAttribute(
    "href",
    `${DOCS}messengers/telegram/`,
  );

  expect(requests, "nothing is loaded from the site while the pages are read").toEqual([]);
  expect(csp).toEqual([]);
});

test("Learn more beside the dashboard of the Home page opens its section of the guide", async ({
  page,
  context,
}) => {
  const requests = await answerSite(context);
  const csp = watchCsp(page);
  await signInAdmin(page);
  await page.goto("/");
  const dashboard = page.getByTestId("home-dashboard");
  await expect(dashboard.getByRole("heading", { level: 2, name: "Dashboard" })).toBeVisible();
  const link = dashboard.getByRole("link", {
    name: "Learn more: Dashboard (opens in a new tab)",
    exact: true,
  });
  await expect(link).toHaveText("Learn more");
  await expect(link).toHaveAttribute("href", `${DOCS}concepts/alert-groups/#dashboard`);
  await expect(link).toHaveAttribute("target", "_blank");
  expect(requests, "nothing is loaded from the site before the link is followed").toEqual([]);

  const opened = context.waitForEvent("page");
  await link.click();
  const docs = await opened;
  await docs.waitForLoadState();
  expect(docs.url()).toBe(`${DOCS}concepts/alert-groups/#dashboard`);
  // The fragment stays in the browser: the site is asked for the page.
  expect(requests).toEqual([{ url: `${DOCS}concepts/alert-groups/`, referer: undefined }]);
  expect(await docs.evaluate(() => window.opener)).toBeNull();
  await docs.close();
  expect(csp).toEqual([]);
});

test("an empty state has no link of its own", async ({ page }) => {
  await signInAdmin(page);
  await page.goto("/alert-groups?q=no-such-alert-group-docs-links");
  await expect(page.getByText("No Alert Groups match these filters.")).toBeVisible();
  await expect(siteLinks(page)).toHaveCount(1);
  await expect(guide(page, "Alert Groups")).toBeVisible();
});

test("the pages keep no horizontal scrollbar at 360 px", async ({ browser }) => {
  await narrow(browser);
});

async function narrow(browser: Browser): Promise<void> {
  const context = await browser.newContext({ viewport: { width: 360, height: 740 } });
  const page = await context.newPage();
  await answerSite(context);
  await signInAdmin(page);
  for (const [address, about] of [
    ["/routes", "Routes"],
    [`/connections/${ids.connections["Example Telegram"]}`, "Telegram Connection"],
    [`/destinations/${ids.destinations.slack}`, "Slack Destination"],
    [`/destinations/${ids.destinations.template}`, "Outgoing webhook templates"],
    [`/alert-groups/${ids.alertGroup}`, "Alert Group statuses and commands"],
    ["/alert-groups", "Alert Groups"],
    [`/integrations/${ids.integration}`, "Integrations"],
  ] as const) {
    await page.goto(address);
    await expect(guide(page, about)).toBeVisible();
    await expectNoHorizontalScroll(page);
    const width = await page.evaluate(() => document.documentElement.scrollWidth);
    expect(width, address).toBeLessThanOrEqual(360);
  }
  await context.close();
}

test("the link reads «Руководство» in Russian", async ({
  page,
  context,
  signInAdmin: signInWithLanguage,
}) => {
  await answerSite(context);
  await signInWithLanguage(admin, "ru");
  await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
  await page.goto("/routes");
  await expect(
    page.getByRole("heading", { level: 1, name: "Маршруты", exact: true }),
  ).toBeVisible();
  const link = page.getByRole("link", {
    name: "Руководство: Маршруты (откроется в новой вкладке)",
    exact: true,
  });
  await expect(link).toHaveText("Руководство");
  await expect(link).toHaveAttribute("href", `${DOCS}concepts/routes-and-group-keys/`);
  await page.goto(`/connections/${ids.connections["Example Telegram"]}`);
  await expect(
    page.getByRole("link", {
      name: "Руководство: Подключение Telegram (откроется в новой вкладке)",
      exact: true,
    }),
  ).toHaveText("Руководство");
  await page.goto("/routes");
  await page.setViewportSize({ width: 360, height: 740 });
  await expectNoHorizontalScroll(page);
});

test("no link outside an active, full session: sign-in, password setup, TOTP enrolment and prompt, no Permission", async ({
  browser,
}) => {
  const context = await browser.newContext();
  const page = await context.newPage();
  await answerSite(context);

  // Signed out: the sign-in page.
  await page.goto("/sign-in");
  await expect(page.getByLabel("Login")).toBeVisible();
  await expect(siteLinks(page)).toHaveCount(0);

  const totpAdmin = await adminApi();
  await totpAdmin.setTotpPolicy("everyone");
  try {
    const user = await totpAdmin.createUser("docs-totp");
    // The password setup page.
    await page.goto(`/password-setup#token=${user.token}`);
    await expect(page.getByLabel("New password")).toBeVisible();
    await expect(siteLinks(page)).toHaveCount(0);
    await page.getByLabel("New password").fill("docs-totp-password-1");
    await page.getByLabel("Repeat the password").fill("docs-totp-password-1");
    await page.getByRole("button", { name: "Set password" }).click();
    await page.getByRole("link", { name: "Sign in" }).click();

    // A user under a TOTP policy who has not enrolled reaches only the enrolment, which has no link.
    await signInLocally(page, "docs-totp", "docs-totp-password-1");
    await expect(page).toHaveURL(/\/totp-enrolment$/);
    await expect(
      page.getByRole("img", { name: "QR code for your authenticator app" }),
    ).toBeVisible();
    await expect(siteLinks(page)).toHaveCount(0);

    // Once enrolled, the TOTP prompt of the next sign-in has no link either.
    const secret = await shownSecret(page);
    await page.getByLabel("Code from the app").fill(await freshCode(page, secret, 0));
    await page.getByRole("button", { name: "Confirm" }).click();
    await expect(page.getByText("Save these recovery codes")).toBeVisible();
    await expect(siteLinks(page)).toHaveCount(0);
    await page.getByRole("button", { name: "Continue" }).click();
    await expect(page.getByTestId("user-menu-name")).toHaveText("docs-totp");
    await page.getByRole("button", { name: /docs-totp/ }).click();
    await page.getByRole("menuitem", { name: "Sign out" }).click();
    await signInLocally(page, "docs-totp", "docs-totp-password-1");
    await expect(page).toHaveURL(/\/sign-in\/totp$/);
    await expect(page.getByText("Enter the code from your authenticator app.")).toBeVisible();
    await expect(siteLinks(page)).toHaveCount(0);
  } finally {
    await totpAdmin.setTotpPolicy("nobody");
    await totpAdmin.dispose();
  }
  await context.close();

  // A Viewer opening a page of the Admin sees the page about the missing Permission, without a link.
  const viewerContext = await browser.newContext();
  const viewer = await viewerContext.newPage();
  await answerSite(viewerContext);
  await signIn(viewer, "docs-viewer", "docs-viewer-1");
  for (const address of [
    "/connections/new",
    "/destinations/new",
    "/routes/new",
    "/integrations/new",
  ]) {
    await viewer.goto(address);
    await expect(
      viewer.getByRole("heading", { level: 1, name: "No access", exact: true }),
    ).toBeVisible();
    await expect(siteLinks(viewer)).toHaveCount(0);
  }
  // The pages a Viewer may read do have the link.
  await viewer.goto("/routes");
  await expect(guide(viewer, "Routes")).toBeVisible();
  await viewerContext.close();
});

for (const language of ["en", "ru"] as const) {
  test(
    "editor test help opens the guide from both forms in " + language,
    async ({ page, context, signInAdmin: signInWithLanguage }) => {
      const directory = process.env.MUSTER_E2E_DOCS_SITE;
      const article = directory
        ? await readFile(join(directory, "configure/message-profiles/index.html"), "utf8")
        : undefined;
      const requests = await answerSite(context, article);
      const ru = language === "ru";
      await signInWithLanguage(admin, language);
      const slack = ids.destinations.slack;
      if (!slack) throw new Error("Missing Slack Destination");
      const url = DOCS + "configure/message-profiles/";
      const csp = watchCsp(page);
      for (const source of ["destination", "editor"]) {
        const marker = source === "destination";
        const about = marker
          ? ru
            ? "Выбор тестового места доставки"
            : "Choosing a test Destination"
          : ru
            ? "Предпросмотр и тестирование черновика"
            : "Previewing and testing a draft";
        const anchor = marker ? "choose-a-test-destination" : "preview-and-test-a-draft";
        const name = ru
          ? "Подробнее: " + about + " (откроется в новой вкладке)"
          : "Learn more: " + about + " (opens in a new tab)";
        await page.setViewportSize({ width: 1280, height: 800 });
        if (marker) {
          await page.goto("/destinations/" + slack);
          await expect(
            page.getByRole("checkbox", {
              name: ru ? "Тестовое место доставки" : "Test destination",
              exact: true,
            }),
          ).toBeVisible();
        } else {
          await page.goto("/message-profiles");
          await activate(page.getByRole("button", { name: "Detailed", exact: true }));
          await activate(
            page.getByRole("link", {
              name: ru ? "Открыть профиль" : "Open profile",
              exact: true,
            }),
          );
          await page.locator("#editing-channel").selectOption("slack");
          await page.locator("#profile-target").selectOption(slack);
          await page.locator("#preview-source").selectOption("single_alert");
          await expect(page.getByTestId("editor-tests")).toBeVisible();
        }
        for (const width of [1280, 360]) {
          await page.setViewportSize({ width, height: 800 });
          if (!marker && width === 360)
            await activate(
              page.getByRole("button", { name: ru ? "Предпросмотр" : "Preview", exact: true }),
            );
          const link = page.getByRole("link", { name, exact: true });
          await expect(link).toHaveText(ru ? "Подробнее" : "Learn more");
          await expect(link).toHaveAttribute("href", url + "#" + anchor);
          await expect(link).toHaveAttribute("target", "_blank");
          await expect(link).toHaveAttribute("rel", "noopener noreferrer");
          await expectNoHorizontalScroll(page);
          expect(requests).toEqual([]);
          const opened = context.waitForEvent("page");
          await activate(link);
          const doc = await opened;
          await expect(doc).toHaveURL(url + "#" + anchor);
          await doc.waitForLoadState();
          expect(await doc.evaluate(() => window.opener)).toBeNull();
          expect(requests.splice(0)).toEqual([{ url, referer: undefined }]);
          if (directory) {
            await expect(doc.locator("#" + anchor)).toContainText(
              marker ? "Choose a test Destination" : "Preview and test a draft",
            );
            const example = doc.locator("pre code").filter({ hasText: "queue-practice" });
            expect(
              isDeepStrictEqual(
                JSON.parse((await example.textContent()) ?? ""),
                JSON.parse(await guideExample()),
              ),
            ).toBe(true);
            await expect(doc.locator("#recover-a-test-session")).toBeVisible();
            await expect(doc.locator("#remove-known-test-messages")).toBeVisible();
          }
          await doc.close();
        }
      }
      await page.goto("/destinations/" + ids.destinations.template);
      await expect(page.getByTestId("page-title")).toBeVisible();
      await expect(page.locator('a[data-docs="field.test_destination"]')).toHaveCount(0);
      expect(csp).toEqual([]);
    },
  );

  test(
    "the catalogue, both profile editors and the earlier layout open their own guide in " +
      language,
    async ({ page, context, signInAdmin: signInWithLanguage }) => {
      test.setTimeout(120_000);
      const ru = language === "ru";
      const requests = await answerSite(context);
      const csp = watchCsp(page);
      if (ru) {
        await signInWithLanguage(admin, language);
        await expect(page.getByRole("navigation", { name: "Основная" })).toBeVisible();
      } else {
        await signIn(page, "docs-viewer", "docs-viewer-1");
      }
      const profiles = ru ? "Профили сообщений" : "Message profiles";
      const layout = ru ? "Макет сообщения" : "Message layout";
      const routeTitle =
        (ru ? "Макет сообщения · маршрут " : "Message layout · Route ") + "Default";
      const label = ru ? "Руководство" : "Guide";
      const suffix = ru ? " (откроется в новой вкладке)" : " (opens in a new tab)";
      const routePath = "/routes/" + ids.route + "/message-layout";
      for (const width of [1280, 360]) {
        await page.setViewportSize({ width, height: 800 });
        const check = async (name: string, heading: string, earlier = false) => {
          const about = earlier ? layout : profiles;
          const target =
            DOCS +
            (earlier
              ? "configure/messages-and-templates/#message-layout"
              : "configure/message-profiles/");
          const title = page.getByTestId("page-title");
          await expect(
            title.getByRole("heading", { level: 1, name: heading, exact: true }),
          ).toBeVisible();
          const link = title.getByRole("link", {
            name: label + ": " + about + suffix,
            exact: true,
          });
          await expect(link).toHaveText(label);
          await expect(link).toHaveAttribute("href", target);
          await expect(link).toHaveAttribute("target", "_blank");
          await expect(page.getByRole("link", { name: /^(Guide|Руководство): / })).toHaveCount(1);
          await expectNoHorizontalScroll(page);
          await shot(page, "guide-" + name + "-" + language + "-" + width);
          expect(requests).toEqual([]);
          const opened = context.waitForEvent("page");
          await link.click();
          const doc = await opened;
          await expect(doc).toHaveURL(target);
          await expect(doc.getByRole("heading", { name: "Documentation" })).toBeVisible();
          expect(await doc.evaluate(() => window.opener)).toBeNull();
          expect(requests.splice(0)).toEqual([{ url: target.split("#")[0], referer: undefined }]);
          await doc.close();
        };

        await page.goto("/message-profiles");
        await expect(page.getByRole("button", { name: "Detailed", exact: true })).toBeVisible();
        await check("catalogue", profiles);
        await page.getByRole("button", { name: "Detailed", exact: true }).click();
        await page
          .getByRole("link", { name: ru ? "Открыть профиль" : "Open profile", exact: true })
          .click();
        await expect(page.getByTestId("profile-editor")).toBeVisible();
        await expect(page.getByTestId("profile-save")).toHaveCount(0);
        const scope = page.getByTestId("profile-scope");
        await expect(scope).toHaveText(
          ru
            ? "Профиль «Detailed» доступен только для чтения. В предпросмотре видно, как сообщение выглядит в выбранном канале."
            : "The Detailed profile is read-only.",
        );
        await check("profile", "Detailed");
        await page.goto(routePath + "?profile=true");
        await expect(page.getByTestId("profile-editor")).toBeVisible();
        if (ru) {
          await expect(scope).toContainText(
            "Сохранение изменит настройки только на маршруте «Default»",
          );
        } else {
          await expect(page.getByTestId("profile-save")).toHaveCount(0);
          await expect(scope).toHaveText("Message settings on Route Default are read-only.");
        }
        await check("route", routeTitle);
        await page.goto(routePath);
        await expect(page.getByTestId("layout-source")).toBeVisible();
        await check("layout", routeTitle, true);
      }
      expect(csp).toEqual([]);
    },
  );
}

for (const state of ["before activation", "without profile read access"]) {
  test(
    state + " direct profile links explain why and the earlier layout keeps its guide",
    async ({ page, context }) => {
      const requests = await answerSite(context);
      await signInAdmin(page);
      await page.goto("/message-profiles");
      await page.getByRole("button", { name: "Detailed", exact: true }).click();
      const editor = await page
        .getByRole("link", { name: "Open profile", exact: true })
        .getAttribute("href");
      if (!editor) throw new Error("Missing link to Detailed");
      const pending = state === "before activation";
      if (pending) {
        await page.route("**/api/v1/me", async (route) => {
          const response = await route.fetch();
          const me: { message_profiles_ready?: boolean } = await response.json();
          me.message_profiles_ready = false;
          await route.fulfill({ response, json: me });
        });
      } else {
        // Every built-in Role has profile read access. Narrow just this browser's session.
        await page.route("**/api/v1/sessions/current", async (route) => {
          const response = await route.fetch();
          const session: { permissions: string[] } = await response.json();
          session.permissions = session.permissions.filter((p) => p !== "message-profiles:read");
          await route.fulfill({ response, json: session });
        });
      }
      const path = "/routes/" + ids.route + "/message-layout";
      for (const url of ["/message-profiles", editor, path + "?profile=true"]) {
        await page.goto(url);
        await expect(
          page.getByText(pending ? /Message profiles are unavailable/ : /^No access$/),
        ).toBeVisible();
        await expect(guide(page, "Message profiles")).toHaveCount(0);
      }
      await expect(
        page.getByRole("heading", {
          level: 1,
          name: "Message layout · Route Default",
          exact: true,
        }),
      ).toBeVisible();
      await page.goto(path);
      await expectGuide(
        page,
        "Message layout · Route Default",
        "Message layout",
        "configure/messages-and-templates/#message-layout",
      );
      expect(requests).toEqual([]);
    },
  );
}
