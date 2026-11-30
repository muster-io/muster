// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The screenshots of "Notification rules" (docs/concepts/notification-rules.md): the editor of sequences in the profile,
// with the important rule a Mention, a wait of 3 minutes and a call through the Notification gateway "Phone gateway"
// and the preview of both rules; and the editor of the Organization's default rules on Organization → Alert handling.
// The Admin connects "Phone gateway" on https://bridge.example.org with the token of the fake bridge's gateway bot,
// polling, which muster dev routes to the fake, and confirms the contact +7 900 123 45 00 there through the API. The
// demo gateway "Example Gateway" is removed while the spec runs, so that the editor shows one gateway, and made again
// after it. Nothing is saved: both editors are left with Cancel. The spec removes what it created.

import { expect, test } from "@playwright/test";

import {
  adminApi,
  BRIDGE_EXAMPLE_URL,
  checkConnection,
  ensureGateway,
  GATEWAY_NAME,
  GATEWAY_TOKEN,
  openProfile,
  removeConnection,
  resetFakeBridge,
  sentCode,
  signInAdmin,
} from "../support";
import { capture, nav, organizationNav } from "./capture";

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
  // The editor of Alert handling's narrow column, one rule under the other, is taller than the viewport, and the image
  // takes it whole.
  await page.setViewportSize({ width: 1280, height: 1400 });
  await capture(page, DOCS, "02-organization-editor", { locator: organization, padding: 16 });
  await organization.getByRole("button", { name: "Cancel" }).click();
  await expect(organization).toHaveCount(0);
});
