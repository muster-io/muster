// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Audit log page against `muster dev`: Verification step 9 of the admin pages story, with the default time range,
// the filters in the URL, a Secret shown only as changed and the values that deleting a user erased; and a change of the
// Organization's default Notification rules and of a User's rules, each rule before and after.

import { expect, test, type Page } from "@playwright/test";

import {
  ADMIN_LOGIN,
  APP,
  adminApi,
  devClockOffset,
  ensureLocalUser,
  expectNoHorizontalScroll,
  shot,
  signInAdmin,
  watchCsp,
} from "./support";

// The demo client secret of `muster dev` and the one this spec enters; no page may show either.
const DEMO_SECRET = "muster-dev-oidc-secret";
const NEW_SECRET = "rotated-7f3c9a1e5b";

function nav(page: Page) {
  return page.getByRole("navigation", { name: "Main" });
}

/** Opens an entry of a sub-navigation: its section in the main navigation, then the entry. */
async function openSub(page: Page, section: string, entry: string) {
  await nav(page).getByRole("link", { name: section, exact: true }).click();
  await page
    .getByRole("navigation", { name: section })
    .getByRole("link", { name: entry, exact: true })
    .click();
}

function rows(page: Page) {
  return page.getByRole("table", { name: "Audit log" }).getByRole("row");
}

/**
 * The day n days before the instant now (by default the real time, which the page's default range follows) in
 * Europe/Berlin, the browser's time zone of the specs, as YYYY-MM-DD.
 */
function berlinDay(daysBefore: number, now: number = Date.now()): string {
  return new Intl.DateTimeFormat("en-CA", { timeZone: "Europe/Berlin" }).format(
    new Date(now - daysBefore * 24 * 60 * 60 * 1000),
  );
}

test("filters the Audit log and shows a Secret only as changed", async ({ page }) => {
  const csp = watchCsp(page);
  await signInAdmin(page);

  // A new client secret, so that the newest oidc_settings.updated entry is the Admin's.
  await openSub(page, "Access", "OIDC");
  await page
    .getByTestId("secret-oidc-client-secret")
    .getByRole("button", { name: "Replace" })
    .click();
  await page.getByLabel("Client secret", { exact: true }).fill(NEW_SECRET);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByTestId("oidc-status")).toHaveText("Saved.");
  await expect(page.getByLabel("Client secret", { exact: true })).toHaveCount(0);
  expect(await page.content()).not.toContain(NEW_SECRET);
  expect(await page.content()).not.toContain(DEMO_SECRET);

  await openSub(page, "Organization", "Audit log");
  await expect(page).toHaveURL(`${APP}/admin/audit-log`);
  await expect(nav(page).getByRole("link", { name: "Organization", exact: true })).toHaveAttribute(
    "aria-current",
    "page",
  );
  // By default, the last 7 days.
  await expect(page.getByLabel("From", { exact: true })).toHaveValue(berlinDay(7));
  await expect(page.getByLabel("To", { exact: true })).toHaveValue("");
  await expect(rows(page).nth(1)).toBeVisible();

  await page.getByLabel("Action", { exact: true }).fill("oidc_settings.updated");
  await page.getByLabel("Action", { exact: true }).press("Enter");
  await expect(page).toHaveURL(/[?&]action=oidc_settings\.updated/);
  const newest = rows(page).nth(1);
  await expect(newest.getByTestId("audit-actor")).toHaveText("admin");
  await expect(newest).toContainText("oidc_settings.updated");
  await expect(newest).toContainText("Web UI");
  await expect(newest.getByTestId("audit-diff")).toContainText("Client secret:changed");
  expect(await page.content()).not.toContain(NEW_SECRET);
  expect(await page.content()).not.toContain(DEMO_SECRET);
  await shot(page, "audit-log-secret-changed");

  // The filter is in the URL: a reload keeps it, and so does a link.
  await page.reload();
  await expect(page.getByLabel("Action", { exact: true })).toHaveValue("oidc_settings.updated");
  await expect(rows(page).nth(1).getByTestId("audit-actor")).toHaveText("admin");
  await page.setViewportSize({ width: 360, height: 740 });
  await expectNoHorizontalScroll(page);
  await shot(page, "audit-log-360");
  await page.setViewportSize({ width: 1280, height: 800 });

  // A day range and the actor filter. Entries carry the business clock's time, which earlier specs may have moved
  // past midnight, so the range ends on the business clock's today; a range a month after it holds no entry.
  const business = Date.now() + (await devClockOffset()) * 1000;
  const today = berlinDay(0, business);
  const empty = berlinDay(-30, business);
  await page.getByLabel("To", { exact: true }).fill(today);
  await expect(page).toHaveURL(new RegExp(`[?&]to=${today}`));
  await expect(rows(page).nth(1).getByTestId("audit-actor")).toHaveText("admin");
  await page.getByLabel("From", { exact: true }).fill(empty);
  await page.getByLabel("To", { exact: true }).fill(empty);
  await expect(page).toHaveURL(new RegExp(`[?&]from=${empty}`));
  await expect(page).toHaveURL(new RegExp(`[?&]to=${empty}`));
  await expect(page.getByText("No entries match these filters.")).toBeVisible();
  await page.getByRole("button", { name: "Clear filters" }).click();
  await expect(page).toHaveURL(`${APP}/admin/audit-log`);
  await page.getByLabel("Actor", { exact: true }).selectOption({ label: `admin (${ADMIN_LOGIN})` });
  await expect(page).toHaveURL(/[?&]actor=/);
  await expect(rows(page).nth(1).getByTestId("audit-actor")).toHaveText("admin");
  expect(csp).toEqual([]);
});

// The later specs sign in through the fake IdP, which accepts any secret; the demo secret is put back all the same.
test.afterAll(async () => {
  const admin = await adminApi();
  const settings = await admin.call<
    Record<string, unknown> & { etag: string; proxy: Record<string, unknown> }
  >("GET", "/api/v1/oidc-settings");
  const {
    client_secret_status: _status,
    warnings: _warnings,
    updated_at: _updated,
    etag,
    proxy,
    ...rest
  } = settings;
  const { password_status: _password, ...proxyInput } = proxy;
  await admin.call(
    "PUT",
    "/api/v1/oidc-settings",
    { ...rest, proxy: proxyInput, client_secret: DEMO_SECRET },
    { "If-Match": etag },
  );
  await admin.dispose();
});

/** Notification rules whose important rule waits the minutes between two Mentions. */
function rules(minutes: number) {
  return {
    normal: [{ kind: "mention" }],
    important: [
      { kind: "mention" },
      { kind: "wait", wait_seconds: minutes * 60 },
      { kind: "mention" },
    ],
  };
}

test("shows a change of the Organization's default rules and of a User's rules with each rule before and after", async ({
  page,
}) => {
  const admin = await adminApi();
  try {
    await admin.setNotificationRules(rules(10));
    await admin.setNotificationRules(rules(5));
    const userId = await ensureLocalUser(admin, "audit-rules", "responder");
    await admin.setUserNotificationRules(userId, { state: "organization" });
    await admin.setUserNotificationRules(userId, {
      state: "custom",
      normal: rules(10).important,
      important: rules(5).important,
    });
  } finally {
    await admin.dispose();
  }
  await signInAdmin(page);
  // The default important rule, as the editor on Alert handling saves it: organization.updated.
  await page.goto("/admin/audit-log?action=organization.updated");
  const organization = rows(page).nth(1).getByTestId("audit-diff");
  await expect(organization).toContainText("Default important rule:");
  await expect(organization).toContainText('"wait_seconds":600');
  await expect(organization).toContainText('"wait_seconds":300');
  // A User's rules, as the editor on a User's page saves them: notification_rules.updated with the normal rule.
  await page.goto("/admin/audit-log?action=notification_rules.updated");
  const entry = rows(page).filter({ hasText: "audit-rules" }).first();
  await expect(entry).toContainText("notification_rules.updated");
  await expect(entry.getByTestId("audit-diff")).toContainText("Normal:");
  await expect(entry.getByTestId("audit-diff")).toContainText('"wait_seconds":600');
  await shot(page, "audit-log-notification-rules");
});

test("shows the values that deleting a user erased as [erased]", async ({ page }) => {
  const admin = await adminApi();
  const created = await admin.call<{ user: { id: string } }>("POST", "/api/v1/users", {
    name: "Erin Example",
    login: "erin",
    email: "erin@example.org",
    role: "responder",
  });
  await admin.call("DELETE", `/api/v1/users/${created.user.id}`);
  await admin.dispose();

  await signInAdmin(page);
  await page.goto(
    `/admin/audit-log?action=user.created&resource_type=user&resource_id=${created.user.id}`,
  );
  await expect(page.getByText(`Resource: ${created.user.id}`)).toBeVisible();
  const entry = rows(page).nth(1);
  await expect(entry).toContainText(`deleted-user-${created.user.id}`);
  const diff = entry.getByTestId("audit-diff");
  await expect(diff).toContainText("Name:");
  await expect(diff).toContainText("Login:");
  await expect(diff).toContainText("Email:");
  await expect(diff.locator('[data-erased="true"]').first()).toHaveText("[erased]");
  await expect(diff).not.toContainText("erin@example.org");
  await expect(diff).not.toContainText("No entries");
  await expect(diff).not.toContainText("Erin Example");
  await shot(page, "audit-log-erased");

  // The resource filter is cleared from its chip.
  await page.getByRole("button", { name: "Show the entries about every resource" }).click();
  await expect(page).toHaveURL(`${APP}/admin/audit-log?action=user.created&resource_type=user`);
});
