// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Organization's default Notification rules in a real browser (C-20.FR-1, C-31.FR-2, C-41.FR-9, C-41.AC-10): the
// normal and the important rule in words, the note that they change here or through the API, and the link to the
// documentation; "Edit sequences" for organization:write only, opening the editor that saves them through
// updateOrganization with If-Match, the "Managed by" mark left out of the update and kept; a stale If-Match after
// another change of the settings — in English and in Russian, and with a changed wait.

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

import type { Organization, Permission } from "../api/gen/model";
import i18n from "../i18n";
import {
  GATEWAY,
  type RulesApi,
  callAt,
  installRulesApi,
  mention,
  newRulesApi,
  organizationOf,
  wait,
} from "../test/fixtures/notification-rules";
import { PETR, hasText, seedSession } from "../test/fixtures/schedules";
import { DefaultNotificationRules } from "./default-notification-rules";

let api: RulesApi;

async function renderDefaults(
  permissions: Permission[] = ["organization:write", "connections:read"],
  onSaved?: (saved: Organization) => void,
) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  seedSession(queryClient, PETR, "admin", permissions);
  const organization = organizationOf(api);
  const root = createRootRoute({
    component: () => <DefaultNotificationRules organization={organization} onSaved={onSaved} />,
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

const card = () => page.getByTestId("default-notification-rules");
const editor = () => page.getByTestId("notification-rules-editor");
const button = (name: string) => page.getByRole("button", { name, exact: true });
const orgPuts = () =>
  api.calls.filter((c) => c.method === "PUT" && c.url === "/api/v1/organization");

beforeEach(async () => {
  api = newRulesApi();
  await i18n.changeLanguage("en");
  installRulesApi(api);
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

describe("the default rules", () => {
  test("show both rules in words, the note about where they change and the link", async () => {
    await renderDefaults();
    await expect
      .element(card().getByRole("heading", { name: "Default notification rules" }))
      .toBeVisible();
    await hasText(
      page.getByTestId("default-rule-normal"),
      "Normal: a Mention in the Thread of the Root message.",
    );
    await hasText(
      page.getByTestId("default-rule-important"),
      "Important: a Mention in the Thread and again after 5 minutes if you did not answer.",
    );
    await hasText(card(), "The rules every User follows until they choose others.");
    await hasText(
      page.getByTestId("default-rules-note"),
      "Change them here or through the API (updateOrganization, field notification_rules), with the same checks; a User who follows the Organization's rules gets the change at once.",
    );
    await expect
      .element(card().getByRole("link", { name: /^Learn more: Notification rules/ }))
      .toHaveAttribute(
        "href",
        "https://muster-io.github.io/muster/latest/concepts/notification-rules/",
      );
  });

  test("follow a changed wait and name the gateway of a call", async () => {
    api.organization = {
      normal: [mention],
      important: [mention, callAt(GATEWAY), wait(10), mention],
    };
    await renderDefaults();
    await hasText(
      page.getByTestId("default-rule-important"),
      "Important: a Mention in the Thread and a call through Example Gateway at the same time, again after 10 minutes.",
    );
  });

  test("read in Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderDefaults();
    await expect
      .element(card().getByRole("heading", { name: "Правила уведомлений по умолчанию" }))
      .toBeVisible();
    await hasText(
      page.getByTestId("default-rule-normal"),
      "Обычное: упоминание в треде корневого сообщения.",
    );
    await hasText(card(), "Правила, которым следует каждый пользователь, пока не выберет другие.");
    await hasText(
      page.getByTestId("default-rule-important"),
      "Важное: упоминание в треде и ещё раз через 5 минут, если вы не ответили.",
    );
    await expect.element(button("Редактировать цепочки")).toBeVisible();
  });

  test("without organization:write stay in words, with no Edit sequences", async () => {
    await renderDefaults(["connections:read"]);
    await hasText(page.getByTestId("default-rule-normal"), "Normal: a Mention in the Thread");
    expect(page.getByRole("button", { name: "Edit sequences" }).elements()).toHaveLength(0);
  });
});

describe("Edit sequences, for organization:write", () => {
  test("hands the page the Organization it saved, the newest version of the settings", async () => {
    const onSaved = vi.fn();
    await renderDefaults(undefined, onSaved);
    await userEvent.click(button("Edit sequences"));
    const normal = page.getByTestId("editor-normal");
    await userEvent.click(normal.getByRole("button", { name: "Add action", exact: true }));
    await userEvent.click(button("Save"));
    await expect.poll(() => onSaved.mock.calls.length).toBe(1);
    expect(onSaved.mock.calls[0]?.[0]).toMatchObject({
      etag: '"2"',
      notification_rules: { normal: [{ kind: "mention" }, { kind: "mention" }] },
    });
  });

  test("a refused list of the gateways shows the refusal instead of an editor without them", async () => {
    api.connectionsStatus = 500;
    await renderDefaults();
    await userEvent.click(button("Edit sequences"));
    await hasText(page.getByTestId("default-rules-failed"), "Something went wrong. Try again.");
    expect(editor().elements()).toHaveLength(0);
    expect(page.getByTestId("gateway-unavailable").elements()).toHaveLength(0);
    await hasText(page.getByTestId("default-rule-normal"), "Normal: a Mention in the Thread");
  });

  test("omits direct messages and shows direct_message_not_allowed at the named action", async () => {
    api.organizationErrors = [
      { pointer: "/notification_rules/normal/0", code: "direct_message_not_allowed" },
    ];
    await renderDefaults();
    await userEvent.click(button("Edit sequences"));
    const normal = page.getByTestId("editor-normal");
    await expect.element(normal).toBeVisible();
    expect(
      editor()
        .getByRole("option", { name: /^Direct message/ })
        .elements(),
    ).toHaveLength(0);
    await userEvent.selectOptions(normal.getByRole("combobox", { name: "Action 1" }), "wait");
    await hasText(normal, "A rule needs a Mention or a call.");
    await userEvent.click(normal.getByRole("button", { name: "Add action", exact: true }));
    await userEvent.click(button("Save"));
    await hasText(
      normal.getByTestId("rule-action").nth(0),
      "Default rules cannot include direct messages.",
    );
    await expect.element(button("Save")).toBeDisabled();
  });

  test("saves the rules through updateOrganization with If-Match, keeping the mark", async () => {
    api.managedBy = "terraform";
    await renderDefaults();
    await userEvent.click(button("Edit sequences"));
    await expect.element(editor()).toBeVisible();
    await hasText(editor(), "Users who follow these rules follow a change at once.");
    const important = page.getByTestId("editor-important");
    await userEvent.fill(
      important.getByRole("spinbutton", { name: "Wait in minutes: action 2", exact: true }),
      "2",
    );
    await userEvent.click(button("Save"));
    await expect.element(editor()).not.toBeInTheDocument();
    expect(orgPuts()).toHaveLength(1);
    expect(orgPuts()[0]?.ifMatch).toBe('"1"');
    const sent = orgPuts()[0]?.body;
    expect(sent).toMatchObject({
      notification_rules: {
        normal: [{ kind: "mention" }],
        important: [{ kind: "mention" }, { kind: "wait", wait_seconds: 120 }, { kind: "mention" }],
      },
    });
    expect(sent !== null && typeof sent === "object" && "managed_by" in sent).toBe(false);
    expect(api.managedBy).toBe("terraform");
    await expect.element(button("Edit sequences")).toHaveFocus();
  });

  test("a stale If-Match after another change of the settings keeps the edits beside the rules as they are now", async () => {
    await renderDefaults();
    await userEvent.click(button("Edit sequences"));
    const normal = page.getByTestId("editor-normal");
    await userEvent.click(normal.getByRole("button", { name: "Add action", exact: true }));
    api.organizationVersion += 1;
    await userEvent.click(button("Save"));
    await hasText(
      page.getByTestId("rules-stale"),
      "The rules changed in the meantime. They are shown as they are now; try again.",
    );
    expect(normal.getByTestId("rule-action").elements()).toHaveLength(2);
    await userEvent.click(button("Save"));
    await expect.element(editor()).not.toBeInTheDocument();
    expect(orgPuts().map((c) => c.ifMatch)).toEqual(['"1"', '"2"']);
  });
});
