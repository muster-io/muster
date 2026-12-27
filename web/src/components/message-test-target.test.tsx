// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { I18nextProvider } from "react-i18next";
import { beforeEach, expect, test, vi } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import i18n from "../i18n";
import { checked } from "../test/fixtures/message-tests";
import { TestTarget } from "./message-test-target";

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

test("the warning names both Telegram chats and cannot transfer consent to another proof", async () => {
  const open = vi.fn();
  const target = {
    ...checked,
    channel: "telegram" as const,
    is_test: false,
    confirmation_required: true,
    chat_name: "<b>not markup</b>",
    chat_id: "-100123",
    discussion_name: "Discussion",
    discussion_chat_id: "-100456",
  };
  const view = (confirmation: string) => (
    <I18nextProvider i18n={i18n}>
      <TestTarget target={{ ...target, confirmation }} busy={false} onOpen={open} />
    </I18nextProvider>
  );
  const screen = await render(view("first"));
  const address = page.getByTestId("editor-test-address");
  for (const label of [
    target.destination_name,
    target.connection_id,
    target.chat_name,
    target.chat_id,
    target.discussion_name,
    target.discussion_chat_id,
  ])
    await expect.element(address).toMatchTextContent(label);
  const action = page.getByRole("button", { name: "Open test session" });
  await expect.element(action).toBeDisabled();
  const checkbox = page.getByRole("checkbox");
  await checkbox.click();
  await expect.element(action).toBeEnabled();
  await screen.rerender(view("changed"));
  await expect.element(checkbox).not.toBeChecked();
  await expect.element(action).toBeDisabled();
  expect(open).not.toHaveBeenCalled();
  await checkbox.click();
  await action.click();
  expect(open).toHaveBeenCalledWith(true);
});

test("a marked Destination keeps the address visible and opens without ordinary consent", async () => {
  const open = vi.fn();
  await render(
    <I18nextProvider i18n={i18n}>
      <TestTarget target={checked} busy={false} onOpen={open} />
    </I18nextProvider>,
  );
  await expect.element(page.getByTestId("editor-test-address").getByText("team-dev")).toBeVisible();
  await expect.element(page.getByRole("checkbox")).not.toBeInTheDocument();
  await page.getByRole("button", { name: "Open test session" }).click();
  expect(open).toHaveBeenCalledWith(false);
});
