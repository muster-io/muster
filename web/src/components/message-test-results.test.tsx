// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { I18nextProvider } from "react-i18next";
import { beforeEach, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { MessageTestSession } from "../api/gen/model";
import i18n from "../i18n";
import { operationInput, type Submissions } from "../lib/message-test-operations";
import {
  cleanupState,
  opened,
  published,
  replied,
  replySent,
  rootAddress,
  rootSent,
  testDraft,
  unknownRoot,
} from "../test/fixtures/message-tests";
import { MessageTestResults } from "./message-test-results";

const editor = "editor";
const button = (name: string) => page.getByRole("button", { name, exact: true });
const replacement = () => button("Review replacement · Root message");
const confirm = () => button("Send new · Root message");

async function show(session: MessageTestSession, submissions: Submissions = {}) {
  const submit = vi.fn();
  const view = (props: Partial<Parameters<typeof MessageTestResults>[0]>) => (
    <I18nextProvider i18n={i18n}>
      <MessageTestResults
        session={session}
        editor={editor}
        draft={testDraft}
        current
        reply="reminder"
        submissions={submissions}
        submit={submit}
        reviewed={false}
        review={vi.fn()}
        cancel={vi.fn()}
        {...props}
      />
    </I18nextProvider>
  );
  const screen = await render(view({}));
  return { submit, change: (props: Parameters<typeof view>[0]) => screen.rerender(view(props)) };
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

test("a reply needs its previewed event, a source and a confirmed Root message", async () => {
  const { change, submit } = await show(opened);
  await expect.element(button("Send Root message")).toBeVisible();
  await expect.element(button("Send Reminder")).not.toBeInTheDocument();
  await expect.element(page.getByText("Send a Root message before replying.")).toBeVisible();
  await change({ session: published, reply: "resolved" });
  await expect.element(button("Send Reminder")).not.toBeInTheDocument();
  await change({ session: published, draft: { ...testDraft, source: undefined } });
  await expect.element(button("Send Reminder")).not.toBeInTheDocument();
  await change({ session: published });
  await button("Send Reminder").click();
  expect(submit).toHaveBeenCalledWith(
    expect.objectContaining({
      slot: "reminder",
      intent: "create",
      draft: testDraft,
      root_generation: 1,
      slot_revision: 0,
    }),
  );
  await change({ session: replied });
  await button("Update Reminder").click();
  expect(submit).toHaveBeenLastCalledWith(
    expect.objectContaining({ slot: "reminder", intent: "update", slot_revision: 1 }),
  );
});

test.each(["en", "ru"])(
  "keyboard navigation leaves one named replacement decision at a time in %s",
  async (language) => {
    await i18n.changeLanguage(language);
    const ru = language === "ru";
    const root = operationInput(replied, editor, testDraft, "root", "update");
    const child = operationInput(replied, editor, testDraft, "reminder", "update");
    if (!root || !child) throw new Error("Missing update");
    const failure = {
      state: "failed",
      intent: "update",
      replacement_available: true,
      reason: "unsupported",
    } as const;
    const { submit } = await show(
      {
        ...replied,
        last_operation: { ...rootSent, ...failure },
        reply_operations: [{ ...replySent, ...failure }],
      },
      { root: { id: rootSent.id, input: root }, reminder: { id: replySent.id, input: child } },
    );
    const first = ru
      ? "Проверить замену · Корневое сообщение"
      : "Review replacement · Root message";
    const second = ru ? "Проверить замену · Напоминание" : "Review replacement · Reminder";
    for (const name of [first, second]) {
      button(name).element().focus();
      await userEvent.keyboard("{Enter}");
      await expect.element(page.getByRole("group", { name, exact: true })).toBeVisible();
    }
    await expect
      .element(page.getByRole("group", { name: first, exact: true }))
      .not.toBeInTheDocument();
    const cancel = button(ru ? "Отмена" : "Cancel");
    cancel.element().focus();
    await userEvent.keyboard("{Enter}");
    await expect.element(button(first)).toBeVisible();
    await expect.element(button(second)).toBeVisible();
    expect(submit).not.toHaveBeenCalled();
  },
);

test("unknown exposes the risk and no create, cancellation and a draft change revoke replacement", async () => {
  const input = operationInput(opened, editor, testDraft, "root", "create");
  if (!input) throw new Error("Missing input");
  const session = { ...opened, last_operation: unknownRoot };
  const { submit, change } = await show(session, { root: { id: unknownRoot.id, input } });
  await expect.element(button("Send Root message")).not.toBeInTheDocument();
  await expect.element(page.getByText(/Another send may leave a duplicate/)).toBeVisible();
  await replacement().click();
  await button("Cancel").click();
  await expect.element(confirm()).not.toBeInTheDocument();
  await replacement().click();
  await change({ draft: { ...testDraft, language: "ru" } });
  await expect.element(confirm()).not.toBeInTheDocument();
  await expect.element(replacement()).not.toBeInTheDocument();
  await change({});
  await expect.element(confirm()).not.toBeInTheDocument();
  expect(submit).not.toHaveBeenCalled();
  await replacement().click();
  await confirm().click();
  expect(submit).toHaveBeenCalledOnce();
  expect(submit).toHaveBeenCalledWith(
    expect.objectContaining({
      replaces_operation_id: unknownRoot.id,
      acknowledge_duplicate: true,
      draft: testDraft,
      intent: "replace",
      operation_key: expect.not.stringMatching(input.operation_key),
    }),
  );
});

test.each(["en", "ru"])(
  "cleanup distinguishes the retained Mattermost root from a removed reply in %s",
  async (language) => {
    await i18n.changeLanguage(language);
    const ru = language === "ru";
    const cleanup = cleanupState(
      { ...rootAddress, slot: "reminder", state: "removed" },
      { ...rootAddress, state: "unsupported" },
    );
    const { change } = await show({ ...replied, cleanup });
    const results = page.getByTestId("editor-test-cleanup");
    await expect
      .element(
        page.getByRole("heading", {
          name: ru ? "История отправок и правок" : "Send and edit history",
        }),
      )
      .toBeVisible();
    await expect
      .element(results.getByRole("heading"))
      .toHaveTextContent(ru ? "Результаты очистки" : "Cleanup results");
    await expect
      .element(results)
      .toMatchTextContent(ru ? "Удаление подтверждено" : "Removal confirmed");
    await expect
      .element(results)
      .toMatchTextContent(
        ru ? "чтобы не удалить чужие ответы" : "to protect other people's replies",
      );
    await expect
      .element(results)
      .not.toMatchTextContent(ru ? "срок удаления истёк" : "time limit has passed");
    await expect
      .element(results)
      .toMatchTextContent(ru ? "Сообщений без адреса нет." : "All message addresses are known.");
    await expect
      .element(results)
      .not.toMatchTextContent(ru ? "нельзя удалить 0" : "0 sends without");
    await change({
      session: { ...published, cleanup: cleanupState({ ...rootAddress, state: "absent" }) },
    });
    await expect
      .element(results)
      .toMatchTextContent(
        ru ? "Все известные адреса обработаны." : "No known addresses left to clean up.",
      );
    await expect
      .element(results)
      .toMatchTextContent(ru ? "Сообщение уже отсутствовало" : "Already absent");
    await expect
      .element(results)
      .not.toMatchTextContent(ru ? "чужие ответы" : "other people's replies");
  },
);

test("cleanup reports all address states, both Telegram copies and unlocated sends separately", async () => {
  const cleanup = cleanupState(
    { ...rootAddress, state: "removed", current: false },
    { ...rootAddress, discussion_copy: true, state: "absent", current: false },
    { ...rootAddress, slot: "resolved", state: "removed_or_absent" },
    { ...rootAddress, slot: "reminder", state: "unsupported" },
    { ...rootAddress, slot: "unclaimed", state: "inaccessible" },
    { ...rootAddress, slot: "attached", state: "retryable" },
    { ...rootAddress, slot: "detached", state: "unknown" },
    { ...rootAddress, slot: "reopened", state: "accepted" },
    { ...rootAddress, slot: "takeover", state: "started" },
    { ...rootAddress, slot: "paged", state: "pending" },
  );
  await show({ ...replied, cleanup: { ...cleanup, unlocated_count: 2 } });
  const results = page.getByTestId("editor-test-cleanup");
  for (const text of [
    "Removal confirmed",
    "Discussion copy",
    "Already absent",
    "Removed or already absent",
    "Removal unsupported",
    "Access denied",
    "Temporary failure",
    "Removal unconfirmed",
    "Accepted",
    "In progress",
    "No removal attempted",
    "7 addresses still need attention",
    "2 sends without known addresses",
  ])
    await expect.element(results).toMatchTextContent(text);
  await expect.element(button("Update Root message")).not.toBeInTheDocument();
  await expect.element(button("Update Reminder")).not.toBeInTheDocument();
  await i18n.changeLanguage("ru");
  await expect.element(results).toMatchTextContent("Требуют внимания 7 адресов");
  await expect.element(results).toMatchTextContent("Без адреса нельзя удалить 2 сообщения");
});
