// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Illustrate the choices on fresh data. The history of an installation that
// starts on the earlier binary is checked separately in test/upgrade.
import { expect } from "@playwright/test";

import type { MessageProfile, MessageProfileList, Route } from "../../src/api/gen/model";
import {
  activate,
  checkGuideAddress,
  chooseGuideTarget,
  dropGuide,
  editorAction,
  prepareGuide,
  testPanel,
  useGuideExample,
} from "../message-profile-guide";
import { adminApi, createRoute, deleteRoute, signInAdmin } from "../support";
import { capture, test } from "./capture";

const guide = "configure/message-profiles";

test("inspect Detailed and review a change from Compact", async ({ page }) => {
  test.setTimeout(120_000);
  const admin = await adminApi();
  const routes: string[] = [];
  try {
    const profiles = "/api/v1/message-profiles";
    const list = await admin.call<MessageProfileList>("GET", profiles);
    const compact = list.items.find((item) => item.system_key === "compact");
    const detailed = list.items.find((item) => item.system_key === "detailed");
    if (!compact || !detailed) throw new Error("Expected both built-in Message profiles");
    expect(list.default_message_profile_id).toBe(compact.id);
    const profile = await admin.call<MessageProfile>("GET", profiles + "/" + detailed.id);
    const replace: [string, string][] = [
      [compact.id, "MP000000000001"],
      [detailed.id, "MP000000000002"],
      ...profile.document.blocks.map<[string, string]>((block, i) => [
        block.id,
        "MB" + String(i + 1).padStart(12, "0"),
      ]),
    ];

    await signInAdmin(page);
    await page.goto("/message-profiles");
    await expect(page.getByTestId("message-profile").filter({ hasText: "Compact" })).toContainText(
      "Organization default",
    );
    await page.getByRole("button", { name: "Detailed", exact: true }).click();
    await expect(page.getByText("Common Labels", { exact: true })).toBeVisible();
    const editor = page.getByRole("link", { name: "Open profile", exact: true });
    await capture(page, guide, "01-catalogue", { waitFor: editor, replace });

    await editor.click();
    await expect(page.locator("#profile-structure")).toBeVisible();
    await expect(page.getByTestId("profile-save")).toHaveCount(0);
    await expect(page.getByTestId("profile-scope")).toHaveText(
      "The Detailed profile is read-only. Preview shows how the message looks in the selected channel.",
    );
    await capture(page, guide, "03-editor", {
      waitFor: page.getByTestId("profile-preview"),
      replace,
    });

    const group = ["alertname", "batch_key"];
    const history = await createRoute("History", "history", group);
    routes.push(history);
    const path = "/api/v1/routes/" + history;
    const { name, matchers, group_key, policy, etag, message_layout } = await admin.call<Route>(
      "GET",
      path,
    );
    await admin.call(
      "PUT",
      path,
      {
        name,
        matchers,
        group_key,
        policy,
        own_message_layout: true,
        message_layout: { ...message_layout, alerts_listed: 7 },
        own_message_labels: true,
        message_labels: ["region"],
      },
      { "If-Match": etag },
    );
    const operations = await createRoute("Operations", "fixed", group);
    routes.push(operations);
    const queues = await createRoute("Queues", "follow", group);
    routes.push(queues);

    await page.goto("/routes/" + operations);
    await page.getByRole("button", { name: "Assign Message profile", exact: true }).click();
    const assignment = page.getByRole("dialog", { name: "Assign Message profile" });
    await assignment.getByLabel("Message profile for this Route").selectOption(compact.id);
    await assignment.getByRole("button", { name: "Confirm changes" }).click();
    await expect(assignment).toHaveCount(0);

    await page.goto("/admin/organization/alert-handling");
    const choice = page.getByLabel("Default Message profile", { exact: true });
    await expect(choice).toHaveValue(compact.id);
    await choice.selectOption(detailed.id);
    await page.getByRole("button", { name: "Save", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Change the default Message profile" });
    const impacts = dialog.getByTestId("impact-route");
    for (const [id, effect] of [
      [history, "Pin the previous default"],
      [operations, "Keep the current choice"],
      [queues, "Follow the new default"],
    ] as const) {
      await expect(impacts.filter({ hasText: id })).toContainText(effect);
    }
    await expect(dialog.getByRole("button", { name: "Confirm changes" })).toBeEnabled();
    await capture(page, guide, "02-change-default", {
      locator: dialog,
      replace: [
        ...replace,
        [history, "RT000000000001"],
        [operations, "RT000000000002"],
        [queues, "RT000000000003"],
      ],
    });
    await dialog.getByRole("button", { name: "Cancel" }).click();
    await expect(choice).toHaveValue(detailed.id);
  } finally {
    await admin.dispose();
    for (const id of routes) await deleteRoute(id);
  }
});

test("the guide's Bridge without Layout and a restored Editor test session", async ({
  page,
  context,
}) => {
  test.setTimeout(120_000);
  const admin = await adminApi();
  try {
    const setup = await prepareGuide(admin);
    await signInAdmin(page);
    await chooseGuideTarget(page, setup, "bridge");
    await useGuideExample(page);
    const root = page.getByTestId("profile-preview");
    await activate(root.getByTestId("show-layout"));
    const reason = root.getByTestId("layout-reason");
    await expect(reason).toContainText("does not support structured blocks");
    await expect(root.getByTestId("technical-text")).toHaveCount(0);
    await capture(page, guide, "04-bridge-body", {
      locator: root.getByTestId("technical-views"),
      waitFor: reason,
    });
    const target = await checkGuideAddress(page, false, false);
    await activate(editorAction(page, "Send Root message"));
    await activate(editorAction(page, "Send Reminder"));
    await expect(page.getByTestId("editor-test-count")).toContainText("2 known messages");
    // Playwright has no Reopen Closed Tab. Carry only the reference the
    // browser retained after pagehide. The new page reads the live session.
    const url = page.url();
    await page.goto("/message-profiles");
    const key = "muster.editor.test." + setup.profile.id;
    const saved = await page.evaluate((name) => sessionStorage.getItem(name), key);
    if (!saved) throw new Error("Missing editor reference");
    await page.close();
    const restored = await context.newPage();
    await restored.goto("/profile");
    await restored.evaluate(({ name, value }) => sessionStorage.setItem(name, value), {
      name: key,
      value: saved,
    });
    await restored.goto(url);
    const resume = editorAction(restored, "Continue");
    await expect(resume).toBeVisible();
    await expect(editorAction(restored, "Start new")).toBeVisible();
    await expect(editorAction(restored, "Review cleanup")).toHaveCount(0);
    await expect(restored.getByTestId("editor-test-address")).toContainText(target.chat_id);
    await expect(restored.getByTestId("editor-test-count")).toContainText("2 known messages");
    await expect(restored.getByTestId("editor-test-count")).toContainText("minutes left");
    await capture(restored, guide, "05-restore", {
      locator: testPanel(restored),
      waitFor: resume,
      replace: [[target.connection_id, "CN000000000001"]],
    });
    await activate(resume);
    await activate(editorAction(restored, "Review cleanup"));
    await activate(editorAction(restored, "Remove test messages"));
    await expect(restored.getByTestId("editor-test-cleanup")).toContainText(
      "No known addresses left",
    );
  } finally {
    try {
      await dropGuide(admin);
    } finally {
      await admin.dispose();
    }
  }
});
