// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The screenshots of "Notification rules" (docs/concepts/notification-rules.md): the editor of sequences in the profile,
// with the important rule a Mention, a wait of 3 minutes and a call through the Notification gateway "Phone gateway"
// and the preview of both rules; and the editor of the Organization's default rules on Organization → Alert handling.
// The Admin connects "Phone gateway" on https://bridge.example.org with the token of the fake bridge's gateway bot,
// polling, which muster dev routes to the fake, and confirms the contact +7 900 123 45 00 there through the API. The
// demo gateway "Example Gateway" is removed while the spec runs, so that the editor shows one gateway, and made again
// after it. Both editors are left with Cancel. A separate Responder has a direct message in the important rule.
// Capture the preview before a real Page reaches the fake Telegram bot, then the refusal on the Account link.

import { expect } from "@playwright/test";

import {
  adminApi,
  BRIDGE_EXAMPLE_URL,
  checkConnection,
  dropAssignees,
  ensureGateway,
  ensureLocalUser,
  ftg,
  GATEWAY_NAME,
  GATEWAY_TOKEN,
  linkTelegram,
  openProfile,
  pageBlockedTelegram,
  removeConnection,
  resetFakeBridge,
  seedRouting,
  sentCode,
  signIn,
  signInAdmin,
  TEAM_SPEC_PASSWORD,
} from "../support";
import { capture, cardOf, lightTheme, nav, organizationNav, test } from "./capture";

const DOCS = "concepts/notification-rules";
const GATEWAY = "Phone gateway";
const CONTACT = "+7 900 123 45 00";
const DEFAULTS = {
  normal: [{ kind: "mention" }],
  important: [{ kind: "mention" }, { kind: "wait", wait_seconds: 300 }, { kind: "mention" }],
};

test.describe.configure({ mode: "serial" });

async function cleanUp(): Promise<void> {
  const admin = await adminApi();
  try {
    const mine = await admin.call<{ items: { id: string }[] }>(
      "GET",
      "/api/v1/me/gateway-contacts",
    );
    for (const contact of mine.items) {
      await admin.call("DELETE", `/api/v1/me/gateway-contacts/${contact.id}`);
    }
    await removeConnection(admin, GATEWAY);
  } finally {
    await admin.dispose();
  }
  await resetFakeBridge();
}

test.beforeAll(async () => {
  await cleanUp();
  const admin = await adminApi();
  try {
    await removeConnection(admin, GATEWAY_NAME);
    await admin.setNotificationRules(DEFAULTS);
    const me = await admin.call<{ user: { id: string } }>("GET", "/api/v1/me");
    await admin.setUserNotificationRules(me.user.id, { state: "organization" });
  } finally {
    await admin.dispose();
  }
});

test.afterAll(async () => {
  await cleanUp();
  const admin = await adminApi();
  try {
    await ensureGateway(admin);
  } finally {
    await admin.dispose();
  }
});

test("the editor of sequences in the profile and on Alert handling", async ({ page }) => {
  test.setTimeout(180_000);
  const admin = await adminApi();
  try {
    const created = await admin.call<{ id: string }>("POST", "/api/v1/connections", {
      type: "bridge",
      name: GATEWAY,
      base_url: BRIDGE_EXAMPLE_URL,
      bot_token: GATEWAY_TOKEN,
      event_delivery: "poll",
      proxy: { enabled: false },
      limiter: { limit: 10, per_seconds: 1 },
    });
    await checkConnection(admin, created.id);
    const contact = await admin.call<{ id: string }>("POST", "/api/v1/me/gateway-contacts", {
      connection_id: created.id,
      contact: CONTACT,
    });
    const code = await sentCode(CONTACT);
    await admin.call("POST", `/api/v1/me/gateway-contacts/${contact.id}/confirmation`, { code });
  } finally {
    await admin.dispose();
  }

  await signInAdmin(page);

  // The profile: the important rule becomes a Mention, a wait of 3 minutes and a call; the preview follows it.
  await openProfile(page);
  const section = page.getByTestId("notification-rules-section");
  await section.getByRole("button", { name: "Edit sequences" }).click();
  const editor = section.getByTestId("notification-rules-editor");
  const important = editor.getByTestId("editor-important");
  await important.getByTestId("rule-action").nth(1).getByRole("spinbutton").fill("3");
  await important.getByRole("combobox", { name: "Action 3", exact: true }).selectOption("call");
  await expect(important.getByTestId("preview-moment")).toHaveText([
    "At once: a Mention in the Thread",
    `After 3 min: a call to +7 900 *** ** 00 through ${GATEWAY}`,
  ]);
  // Both editors need room for the entire preview and the padding around the card.
  await page.setViewportSize({ width: 1280, height: 1400 });
  await capture(page, DOCS, "01-editor", { locator: editor, padding: 16 });
  await editor.getByRole("button", { name: "Cancel" }).click();
  await expect(editor).toHaveCount(0);

  // Organization → Alert handling: the editor of the default rules, which every User who follows them follows.
  await nav(page, "Organization").click();
  await organizationNav(page, "Alert handling").click();
  const card = page.getByTestId("default-notification-rules");
  await card.getByRole("button", { name: "Edit sequences" }).click();
  const organization = card.getByTestId("notification-rules-editor");
  await expect(organization.getByTestId("rules-follow")).toHaveText(
    "Users who follow these rules follow a change at once.",
  );
  await capture(page, DOCS, "02-organization-editor", { locator: organization, padding: 16 });
  await organization.getByRole("button", { name: "Cancel" }).click();
  await expect(organization).toHaveCount(0);
});

test("a direct message in the editor and the unreachable Account link", async ({ browser }) => {
  test.setTimeout(180_000);
  const key = "docsprivate";
  const login = key + "-ivan";
  const telegramId = 7758;
  const context = await browser.newContext({ viewport: { width: 1280, height: 1400 } });
  const admin = await adminApi();
  let restoreDisabled = false;
  try {
    await lightTheme(context);
    const page = await context.newPage();
    const org = await admin.call<{ direct_messages: boolean }>("GET", "/api/v1/organization");
    if (!org.direct_messages) {
      await admin.setDirectMessages(true);
      restoreDisabled = true;
    }
    await dropAssignees(key);
    const seed = await seedRouting(key);
    const userId = await ensureLocalUser(admin, login, "responder");
    const telegram = await linkTelegram(admin, login, telegramId);
    await admin.setUserNotificationRules(userId, {
      state: "custom",
      normal: [{ kind: "mention" }],
      important: [{ kind: "direct_message", account_link_id: telegram }],
    });
    await signIn(page, login, TEAM_SPEC_PASSWORD);
    await page.goto("/profile");
    const section = page.getByTestId("notification-rules-section");
    await section.getByRole("button", { name: "Edit sequences" }).click();
    const editor = section.getByTestId("notification-rules-editor");
    await expect(editor.getByTestId("editor-important").getByTestId("preview-moment")).toHaveText(
      "At once: a direct message in Telegram",
    );
    await expect(
      editor.locator('[data-docs="field.notification_rules_direct_message"]'),
    ).toBeVisible();
    await capture(page, DOCS, "03-direct-message", { locator: editor, padding: 16 });
    await editor.getByRole("button", { name: "Cancel" }).click();

    await pageBlockedTelegram(admin, seed, userId, telegramId);
    await page.reload();
    const accounts = cardOf(page.getByRole("heading", { name: "Linked accounts", exact: true }));
    await expect(accounts.getByTestId("link-unreachable")).toHaveText(
      "The bot is blocked: direct messages do not reach you",
    );
    await capture(page, DOCS, "04-unreachable", { locator: accounts, padding: 16 });
  } finally {
    try {
      if (restoreDisabled) await admin.setDirectMessages(false);
      await ftg("PUT", `/people/${telegramId}`, { started: false, blocked: false });
      await dropAssignees(key);
    } finally {
      await admin.dispose();
      await context.close();
    }
  }
});
