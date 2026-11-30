// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// A User's Notification rules on their page in a real browser (C-31.FR-4, C-41.FR-3, FR-7, C-41.AC-3, AC-6): both
// rules in words with the switch and "Reset to the Organization's rules", which users:write changes, and read-only
// without "Edit sequences" for a viewer without it; a refused read shown; "Edit sequences" for users:write opening the
// editor that names the User and saves custom rules with If-Match; a call only for a gateway at which the User has a
// confirmed contact, the note naming the User otherwise.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRouter,
} from "@tanstack/react-router";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { Permission, User } from "../api/gen/model";
import i18n from "../i18n";
import {
  GATEWAY,
  type RulesApi,
  SECOND_GATEWAY,
  contactAt,
  installRulesApi,
  mention,
  newRulesApi,
} from "../test/fixtures/notification-rules";
import { OLGA, PETR, hasText, seedSession } from "../test/fixtures/schedules";
import { UserNotificationRules } from "./user-notification-rules";

const USER: User = {
  id: PETR.id,
  name: "Petr Example",
  login: "petr",
  role: "responder",
  source: "local",
  sign_in_method: "local",
  status: "active",
  totp_enabled: false,
  created_at: "2026-10-13T09:00:00Z",
  etag: '"1"',
};

let api: RulesApi;

async function renderRules(canWrite: boolean) {
  const permissions: Permission[] = ["connections:read", "users:read"];
  if (canWrite) {
    permissions.push("users:write");
  }
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  seedSession(queryClient, OLGA, "admin", permissions);
  const root = createRootRoute({
    component: () => <UserNotificationRules user={USER} canWrite={canWrite} />,
  });
  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const card = () => page.getByTestId("user-notification-rules");
const important = () => page.getByTestId("rule-important");
const radio = (name: string) => page.getByRole("radio", { name, exact: true });

beforeEach(async () => {
  api = newRulesApi(`/api/v1/users/${USER.id}/notification-rules`);
  api.contacts = [contactAt(GATEWAY, "+10000000002")];
  await i18n.changeLanguage("en");
  installRulesApi(api);
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

describe("an Admin", () => {
  test("sees the rules in words and changes them with the switch, sending the version read", async () => {
    await renderRules(true);
    await expect.element(card().getByRole("heading", { name: "Notification rules" })).toBeVisible();
    await hasText(
      page.getByTestId("rule-normal"),
      "Normal: a Mention in the Thread of the Root message.",
    );
    await userEvent.click(radio("Call"));
    await hasText(
      important(),
      "Important: a Mention in the Thread and a call to +10000000002 at the same time, again after 5 minutes.",
    );
    const put = api.calls.find((c) => c.method === "PUT");
    expect(put?.url).toBe(`/api/v1/users/${USER.id}/notification-rules`);
    expect(put?.body).toEqual({ state: "call", gateway_id: GATEWAY.id });
    expect(put?.ifMatch).toBe('"1"');

    await userEvent.click(radio("As in the Organization"));
    await hasText(
      important(),
      "Important: a Mention in the Thread and again after 5 minutes if you did not answer.",
    );
    const last = api.calls.filter((c) => c.method === "PUT").at(-1);
    expect(last?.body).toEqual({ state: "organization" });
    expect(last?.ifMatch).toBe('"2"');
  });

  test("resets custom rules to the Organization's", async () => {
    api.stored = {
      ...api.stored,
      state: "custom",
      normal: [mention, mention, mention],
      important: [mention],
    };
    await renderRules(true);
    await hasText(page.getByTestId("rule-normal"), "3 Mentions in the Thread at the same time.");
    expect(page.getByRole("radio").elements()).toHaveLength(0);
    await userEvent.click(page.getByRole("button", { name: "Reset to the Organization's rules" }));
    await expect.element(radio("As in the Organization")).toBeChecked();
  });

  test("a User without a confirmed contact cannot be called, and the note names them", async () => {
    api.contacts = [];
    await renderRules(true);
    await hasText(
      page.getByTestId("rules-no-contact"),
      "Petr Example has no confirmed contact for calls and SMS.",
    );
    await expect.element(radio("Call")).toBeDisabled();
  });

  test("reads in Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderRules(true);
    await expect
      .element(card().getByRole("heading", { name: "Правила уведомлений" }))
      .toBeVisible();
    await userEvent.click(radio("Звонить"));
    await hasText(
      important(),
      "Важное: упоминание в треде и звонок на +10000000002 одновременно, ещё раз через 5 минут.",
    );
  });

  test("custom rules name the User among who may have set them, in Russian too", async () => {
    api.stored = { ...api.stored, state: "custom", normal: [mention], important: [mention] };
    await i18n.changeLanguage("ru");
    await renderRules(true);
    await hasText(
      page.getByTestId("rules-custom"),
      "Эти правила особые: их задал пользователь Petr Example, администратор или кто-то через API.",
    );
  });
});

describe("anyone without users:write", () => {
  test("reads the rules and the switch, and cannot change them", async () => {
    api.stored = { ...api.stored, state: "no_call", normal: [mention], important: [mention] };
    await renderRules(false);
    await hasText(page.getByTestId("rule-normal"), "Normal: a Mention in the Thread");
    await expect.element(radio("Don't call")).toBeChecked();
    await expect.element(radio("Call")).toBeDisabled();
    await expect.element(radio("As in the Organization")).toBeDisabled();
  });

  test("sees no Reset on custom rules", async () => {
    api.stored = { ...api.stored, state: "custom", normal: [mention], important: [mention] };
    await renderRules(false);
    await hasText(
      page.getByTestId("rules-custom"),
      "These rules are custom: they were set by Petr Example, through the API or by an Admin.",
    );
    expect(
      page.getByRole("button", { name: "Reset to the Organization's rules" }).elements(),
    ).toHaveLength(0);
  });

  test("sees no Edit sequences", async () => {
    await renderRules(false);
    await hasText(page.getByTestId("rule-normal"), "Normal: a Mention in the Thread");
    expect(page.getByRole("button", { name: "Edit sequences" }).elements()).toHaveLength(0);
  });

  test("a refused read of another User's rules shows the refusal", async () => {
    api.readStatus = 403;
    await renderRules(false);
    await hasText(card(), "You do not have permission to do this.");
    expect(page.getByTestId("rule-normal").elements()).toHaveLength(0);
  });
});

describe("Edit sequences, for users:write", () => {
  test("opens the editor of the User's rules, which saves them as custom with If-Match", async () => {
    await renderRules(true);
    await userEvent.click(page.getByRole("button", { name: "Edit sequences" }));
    const editor = page.getByTestId("notification-rules-editor");
    await expect.element(editor).toBeVisible();
    await hasText(
      editor,
      "Petr Example's rules will no longer follow the Organization's rules. 'Reset to the Organization's rules' brings that back.",
    );
    await expect
      .element(
        editor.getByRole("heading", { name: "What happens when Petr Example is Paged normally" }),
      )
      .toBeVisible();
    expect(editor.getByText("Managed by").elements()).toHaveLength(0);
    const normal = page.getByTestId("editor-normal");
    await userEvent.click(normal.getByRole("button", { name: "Add action", exact: true }));
    await userEvent.selectOptions(
      normal.getByRole("combobox", { name: "Action 2", exact: true }),
      "wait",
    );
    await userEvent.fill(
      normal.getByRole("spinbutton", { name: "Wait in minutes: action 2", exact: true }),
      "10",
    );
    await userEvent.click(normal.getByRole("button", { name: "Add action", exact: true }));
    await hasText(normal, "After 10 min: the Mention again");
    await userEvent.click(editor.getByRole("button", { name: "Save", exact: true }));
    await expect.element(editor).not.toBeInTheDocument();
    const put = api.calls.filter((c) => c.method === "PUT").at(-1);
    expect(put?.url).toBe(`/api/v1/users/${USER.id}/notification-rules`);
    expect(put?.ifMatch).toBe('"1"');
    expect(put?.body).toMatchObject({
      state: "custom",
      normal: [{ kind: "mention" }, { kind: "wait", wait_seconds: 600 }, { kind: "mention" }],
    });
    await hasText(page.getByTestId("rules-custom"), "These rules are custom");
    await expect.element(page.getByRole("button", { name: "Edit sequences" })).toHaveFocus();
  });

  test("lists a gateway without the User's contact as unavailable, naming them", async () => {
    api.gateways = [GATEWAY, SECOND_GATEWAY];
    await renderRules(true);
    await userEvent.click(page.getByRole("button", { name: "Edit sequences" }));
    const normal = page.getByTestId("editor-normal");
    await userEvent.selectOptions(
      normal.getByRole("combobox", { name: "Action 1", exact: true }),
      "call",
    );
    const through = normal.getByRole("combobox", { name: "Call through: action 1", exact: true });
    const options = [...through.element().querySelectorAll("option")];
    expect(options.map((o) => [o.textContent, o.disabled])).toEqual([
      ["Example Gateway", false],
      ["Backup Gateway — Petr Example has no confirmed contact for calls and SMS.", true],
    ]);
  });
});
