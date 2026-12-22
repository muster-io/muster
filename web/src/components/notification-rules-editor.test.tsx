// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The editor of whole Notification rule sequences in the profile, in a real browser against a stubbed API (C-41.FR-1 to
// FR-6, FR-8, C-41.AC-1, AC-2, AC-4, AC-5, AC-9): it starts from the rules in effect; "Save" stores both rules as
// custom with If-Match and only the fields a request takes, after the note for a person who follows the Organization;
// a save that changes nothing sends nothing; "Cancel"; a stale If-Match shows the rules as they are now and keeps the
// edits; leaving with unsaved edits asks first; rules equal to the Organization's show their note and "Reset to the
// Organization's rules"; a call of the Organization's rules without a contact is a problem until it is removed; a kept
// call whose gateway was deleted saves; a 422 shows at its pointers; no "Managed by" marker — in English and Russian.
// For every owner, "Learn more" opens the section of the editor in the documentation (C-41.FR-11).

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from "@tanstack/react-router";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import i18n from "../i18n";
import type { RulesOwner } from "../lib/notification-rule-editor";
import {
  GATEWAY,
  type RulesApi,
  SECOND_GATEWAY,
  callThrough,
  contactAt,
  installRulesApi,
  mention,
  newRulesApi,
  organizationOf,
  reading,
  storeRules,
  wait,
} from "../test/fixtures/notification-rules";
import { PETR, hasText, seedSession } from "../test/fixtures/schedules";
import { NotificationRulesEditor } from "./notification-rules-editor";
import { NotificationRulesSection } from "./notification-rules-section";

const PHONE = "+10000000005";
const GONE = { id: "CN00000000GW09", name: "Old Gateway" };
let api: RulesApi;

async function renderProfile() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  seedSession(queryClient, PETR, "responder", ["connections:read"]);
  const root = createRootRoute({ component: () => <Outlet /> });
  const profile = createRoute({
    getParentRoute: () => root,
    path: "/",
    component: () => <NotificationRulesSection />,
  });
  const elsewhere = createRoute({
    getParentRoute: () => root,
    path: "/elsewhere",
    component: () => <p>Elsewhere</p>,
  });
  const router = createRouter({
    routeTree: root.addChildren([profile, elsewhere]),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return router;
}

const editor = () => page.getByTestId("notification-rules-editor");
const rule = (name: "normal" | "important") => page.getByTestId(`editor-${name}`);
const rows = (name: "normal" | "important") => rule(name).getByTestId("rule-action");
const button = (name: string) => page.getByRole("button", { name, exact: true });
const puts = () => api.calls.filter((c) => c.method === "PUT");
const kinds = (name: "normal" | "important") =>
  rows(name)
    .elements()
    .map((e) => e.getAttribute("data-kind"));
const texts = (testId: string) =>
  page
    .getByTestId(testId)
    .elements()
    .map((e) => e.textContent);

/** "Add action" at the end of a rule. */
async function addTo(name: "normal" | "important") {
  await userEvent.click(rule(name).getByRole("button", { name: "Add action", exact: true }));
}

async function open() {
  await userEvent.click(button("Edit sequences"));
  await expect.element(editor()).toBeVisible();
}

/** Whether the page asks before it unloads: the browser's beforeunload is cancelled. */
function unload(): boolean {
  const event = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(event);
  return event.defaultPrevented;
}

/** Presses a button from the keyboard. */
async function press(locator: { element: () => Element }) {
  await expect.poll(() => locator.element()).toBeTruthy();
  const el = locator.element();
  if (el instanceof HTMLElement) {
    el.focus();
  }
  await userEvent.keyboard("{Enter}");
}

async function kindAt(name: "normal" | "important", index: number, kind: string) {
  const select = rule(name).getByRole("combobox", { name: `Action ${index + 1}`, exact: true });
  await userEvent.selectOptions(select, kind);
}

beforeEach(async () => {
  api = newRulesApi();
  api.contacts = [contactAt(GATEWAY, PHONE)];
  await i18n.changeLanguage("en");
  installRulesApi(api);
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

describe("saving", () => {
  test("a person can reorder two direct messages and save rules with no Mention or call", async () => {
    const first = { kind: "direct_message" as const, account_link_id: "AK0000000000A1" };
    const second = { kind: "direct_message" as const, account_link_id: "AK0000000000A2" };
    storeRules(api, "custom", { normal: [first], important: [first, second] });
    await renderProfile();
    await hasText(page.getByTestId("rule-normal"), "Normal: direct_message.");
    await open();
    await userEvent.click(rule("important").getByRole("button", { name: "Move down: action 1" }));
    await userEvent.click(button("Save"));
    await expect.poll(() => puts().length).toBe(1);
    expect(puts()[0]?.body).toEqual({
      state: "custom",
      normal: [first],
      important: [second, first],
    });
    await expect.element(editor()).not.toBeInTheDocument();
  });

  test("from the Organization's rules: the note, the preview, and Save stores both rules as custom with If-Match", async () => {
    await renderProfile();
    await open();
    expect(kinds("normal")).toEqual(["mention"]);
    expect(kinds("important")).toEqual(["mention", "wait", "mention"]);
    await hasText(
      page.getByTestId("rules-first-save"),
      "Your rules will no longer follow the Organization's rules. 'Reset to the Organization's rules' brings that back.",
    );
    expect(page.getByTestId("rules-equal").elements()).toHaveLength(0);
    // The important rule becomes a Mention, a wait of 3 minutes, a call, a wait of 10 minutes and a call.
    await userEvent.fill(rows("important").nth(1).getByRole("spinbutton"), "3");
    await kindAt("important", 2, "call");
    await addTo("important");
    await kindAt("important", 3, "wait");
    await userEvent.fill(rows("important").nth(3).getByRole("spinbutton"), "10");
    await addTo("important");
    await kindAt("important", 4, "call");
    await expect
      .poll(() =>
        rule("important")
          .getByTestId("preview-moment")
          .elements()
          .map((e) => e.textContent),
      )
      .toEqual([
        "At once: a Mention in the Thread",
        "After 3 min: a call to +1000*****05 through Example Gateway",
        "After 13 min: the call again",
      ]);
    expect(page.getByText("Managed by").elements()).toHaveLength(0);
    await userEvent.click(button("Save"));
    await expect.poll(() => puts().length).toBe(1);
    expect(puts()[0]?.ifMatch).toBe('"1"');
    expect(puts()[0]?.body).toEqual({
      state: "custom",
      normal: [{ kind: "mention" }],
      important: [
        { kind: "mention" },
        { kind: "wait", wait_seconds: 180 },
        { kind: "call", gateway_id: GATEWAY.id },
        { kind: "wait", wait_seconds: 600 },
        { kind: "call", gateway_id: GATEWAY.id },
      ],
    });
    await expect.element(editor()).not.toBeInTheDocument();
    await hasText(
      page.getByTestId("rules-custom"),
      "These rules are custom: they were set by you, through the API or by an Admin.",
    );
    await expect.element(button("Edit sequences")).toHaveFocus();
  });

  test("a save that changes nothing sends nothing; Cancel leaves the rules as they were", async () => {
    storeRules(api, "custom", { normal: [mention, mention], important: [mention] });
    await renderProfile();
    await open();
    expect(page.getByTestId("rules-first-save").elements()).toHaveLength(0);
    await userEvent.click(button("Save"));
    await expect.element(editor()).not.toBeInTheDocument();
    await open();
    await userEvent.click(rule("normal").getByRole("button", { name: "Remove: action 1" }));
    await userEvent.click(button("Cancel"));
    await expect.element(editor()).not.toBeInTheDocument();
    expect(puts()).toHaveLength(0);
    await hasText(
      page.getByTestId("rule-normal"),
      "Normal: 2 Mentions in the Thread at the same time.",
    );
  });

  test("the rules of the state Don't call saved unchanged become custom", async () => {
    storeRules(api, "no_call");
    await renderProfile();
    await open();
    await userEvent.click(button("Save"));
    await expect.poll(() => puts().length).toBe(1);
    expect(puts()[0]?.body).toEqual({
      state: "custom",
      normal: [{ kind: "mention" }],
      important: [{ kind: "mention" }, { kind: "wait", wait_seconds: 300 }, { kind: "mention" }],
    });
  });
});

describe("the Organization's rules", () => {
  test("rules equal to them show the note and Reset, which returns the state organization", async () => {
    storeRules(api, "custom", {
      normal: [mention, mention],
      important: api.organization.important,
    });
    await renderProfile();
    await open();
    expect(page.getByTestId("rules-equal").elements()).toHaveLength(0);
    await userEvent.click(rule("normal").getByRole("button", { name: "Remove: action 2" }));
    await hasText(
      page.getByTestId("rules-equal"),
      "These are the Organization's rules. Saved here, they will no longer follow its changes.",
    );
    const reset = editor().getByRole("button", { name: "Reset to the Organization's rules" });
    await userEvent.click(reset);
    await expect.element(editor()).not.toBeInTheDocument();
    expect(api.calls.some((c) => c.method === "POST" && c.url.endsWith("/reset"))).toBe(true);
    expect(api.stored.state).toBe("organization");
    await expect.element(page.getByRole("radio", { name: "As in the Organization" })).toBeChecked();
  });

  test("a call of the Organization's rules without a confirmed contact is a problem until it is removed", async () => {
    api.contacts = [];
    api.organization = { normal: [mention], important: [mention, callThrough(GATEWAY)] };
    await renderProfile();
    await open();
    const problems = rows("important").nth(1).getByTestId("rule-action-problems");
    await hasText(problems, "Confirm your contact for calls and SMS below first.");
    // One polite live region per action reads the problems, and Save says why it is unavailable.
    expect(problems.element().parentElement?.getAttribute("aria-live")).toBe("polite");
    expect(problems.element().querySelectorAll("[role=alert]")).toHaveLength(0);
    await expect.element(button("Save")).toBeDisabled();
    const reason = page.getByTestId("rules-blocked");
    await hasText(reason, "Fix the problems shown above to save.");
    expect(button("Save").element().getAttribute("aria-describedby")).toBe(reason.element().id);
    await userEvent.click(rule("important").getByRole("button", { name: "Remove: action 2" }));
    await expect.element(button("Save")).toBeEnabled();
    expect(button("Save").element().getAttribute("aria-describedby")).toBeNull();
    expect(page.getByTestId("rules-blocked").elements()).toHaveLength(0);
  });

  test("Don't call, unedited, keeps the Organization's rules as chosen and shows no note", async () => {
    storeRules(api, "no_call");
    await renderProfile();
    await open();
    await expect.element(button("Save")).toBeEnabled();
    expect(page.getByTestId("rules-equal").elements()).toHaveLength(0);
  });

  test("Don't call edited to equal the Organization's current rules shows the note", async () => {
    // The Organization's rules changed after "Don't call" was chosen; the person edits theirs to equal them.
    storeRules(api, "no_call", {
      normal: [mention, mention],
      important: api.organization.important,
    });
    await renderProfile();
    await open();
    expect(page.getByTestId("rules-equal").elements()).toHaveLength(0);
    await userEvent.click(rule("normal").getByRole("button", { name: "Remove: action 2" }));
    await hasText(
      page.getByTestId("rules-equal"),
      "These are the Organization's rules. Saved here, they will no longer follow its changes.",
    );
  });
});

describe("calls that cannot run", () => {
  test("a stored call whose gateway was deleted reads unavailable and saves when kept", async () => {
    api.deletedGateways = [GONE];
    storeRules(api, "custom", { normal: [mention], important: [mention, callThrough(GONE)] });
    await renderProfile();
    await open();
    await hasText(
      rows("important").nth(1).getByTestId("rule-action-unavailable"),
      "unavailable: the Notification gateway was deleted",
    );
    await hasText(
      rule("important").getByTestId("rule-preview"),
      "At once: a Mention in the Thread and a call that reaches nobody: the Notification gateway was deleted",
    );
    await addTo("normal");
    await expect.element(button("Save")).toBeEnabled();
    await userEvent.click(button("Save"));
    await expect.poll(() => puts().length).toBe(1);
    expect(puts()[0]?.body).toMatchObject({
      important: [{ kind: "mention" }, { kind: "call", gateway_id: GONE.id }],
    });
    await expect.element(editor()).not.toBeInTheDocument();
  });

  test("without a Notification gateway the call is unavailable, with the note", async () => {
    api.gateways = [];
    api.contacts = [];
    await renderProfile();
    await open();
    await hasText(
      editor().getByTestId("gateway-unavailable"),
      "Unavailable: a Notification gateway is needed (a bridge for calls and SMS)",
    );
    const option = rule("normal").getByRole("option", { name: /^Call through/ });
    await expect.element(option).toBeDisabled();
  });
});

describe("refusals", () => {
  test("a stale If-Match shows the rules as they are now, keeps the edits, and the next Save stores them", async () => {
    storeRules(api, "custom", { normal: [mention], important: [mention] });
    await renderProfile();
    await open();
    await addTo("normal");
    // Another tab saves first.
    storeRules(api, "custom", { normal: [mention, wait(2), mention], important: [mention] });
    await userEvent.click(button("Save"));
    await hasText(
      page.getByTestId("rules-stale"),
      "The rules changed in the meantime. They are shown as they are now; try again.",
    );
    await hasText(
      page.getByTestId("rules-current-normal"),
      "Normal: a Mention in the Thread and again after 2 minutes if you did not answer.",
    );
    expect(kinds("normal")).toEqual(["mention", "mention"]);
    await userEvent.click(button("Save"));
    await expect.element(editor()).not.toBeInTheDocument();
    expect(puts().map((c) => c.ifMatch)).toEqual(['"2"', '"3"']);
    expect(api.stored.normal).toEqual([{ kind: "mention" }, { kind: "mention" }]);
  });

  test("a 422 shows its problems at the action and the rule its pointers name, each until its rule is edited", async () => {
    storeRules(api, "custom", { normal: [mention], important: [mention, wait(5), mention] });
    api.updateErrors = [
      { pointer: "/important/1/wait_seconds", code: "out_of_range" },
      { pointer: "/normal", code: "required" },
    ];
    await renderProfile();
    await open();
    await addTo("normal");
    await userEvent.click(button("Save"));
    await hasText(
      rows("important").nth(1).getByTestId("rule-action-problems"),
      "A wait is 1 to 60 minutes.",
    );
    await hasText(rule("normal").getByTestId("rule-problem"), "A rule needs a Mention or a call.");
    await expect.element(button("Save")).toBeDisabled();
    // Editing the important rule clears its refusal only; the normal rule's stays until it is edited.
    await userEvent.fill(rows("important").nth(1).getByRole("spinbutton"), "6");
    expect(rule("important").getByTestId("rule-action-problems").elements()).toHaveLength(0);
    expect(texts("rule-problem")).toEqual(["A rule needs a Mention or a call."]);
    await expect.element(button("Save")).toBeDisabled();
    await addTo("normal");
    await expect.element(button("Save")).toBeEnabled();
    expect(texts("rule-problem")).toEqual([]);
  });
});

describe("leaving with unsaved edits", () => {
  test("asks first in the app and in the browser; Stay keeps the edits, Leave goes", async () => {
    const router = await renderProfile();
    await open();
    expect(unload()).toBe(false);
    await addTo("normal");
    expect(unload()).toBe(true);
    router.history.push("/elsewhere");
    const dialog = page.getByRole("dialog", { name: "Leave without saving?" });
    await expect.element(dialog).toBeVisible();
    await hasText(dialog, "Your changes to the Notification rules are not saved.");
    // The pointer is still over the inert layer of the modal; the keyboard answers it.
    await press(dialog.getByRole("button", { name: "Stay" }));
    await expect.element(dialog).not.toBeInTheDocument();
    expect(kinds("normal")).toEqual(["mention", "mention"]);
    router.history.push("/elsewhere");
    await press(page.getByRole("dialog").getByRole("button", { name: "Leave", exact: true }));
    await expect.element(page.getByText("Elsewhere")).toBeVisible();
    expect(unload()).toBe(false);
  });

  test("without edits it does not ask", async () => {
    const router = await renderProfile();
    await open();
    router.history.push("/elsewhere");
    await expect.element(page.getByText("Elsewhere")).toBeVisible();
  });
});

test("reads in Russian", async () => {
  await i18n.changeLanguage("ru");
  await renderProfile();
  await userEvent.click(button("Редактировать цепочки"));
  await expect.element(rule("normal").getByRole("heading", { name: "Обычное" })).toBeVisible();
  await expect.element(rule("important").getByRole("heading", { name: "Важное" })).toBeVisible();
  await hasText(
    page.getByTestId("rules-first-save"),
    "Ваши правила больше не будут следовать правилам организации. «Вернуть правила организации» вернёт их.",
  );
  await hasText(rule("important"), "Через 5 мин: снова упоминание");
  await expect.element(button("Сохранить")).toBeEnabled();
  await expect.element(button("Отмена")).toBeEnabled();
});

const PERSON = { id: PETR.id, name: "Petr Example" };

/** The editor alone for an owner, as a User's page and Organization → Alert handling mount it. */
async function renderEditor(owner: RulesOwner, onClose = vi.fn()) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  seedSession(queryClient, PETR, "admin", [
    "connections:read",
    "users:write",
    "organization:write",
  ]);
  const props =
    owner.kind === "organization"
      ? { rules: organizationOf(api), contacts: [], organization: undefined }
      : { rules: reading(api), contacts: api.contacts, organization: api.organization };
  const root = createRootRoute({
    component: () => (
      <NotificationRulesEditor owner={owner} gateways={api.gateways} onClose={onClose} {...props} />
    ),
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
  return onClose;
}

const kindOptions = (name: "normal" | "important", label = "Action 1") =>
  [
    ...rule(name)
      .getByRole("combobox", { name: label, exact: true })
      .element()
      .querySelectorAll("option"),
  ].map((o) => [o.textContent, o.disabled]);
const orgPuts = () =>
  api.calls.filter((c) => c.method === "PUT" && c.url === "/api/v1/organization");

describe("a User's rules, edited by an Admin", () => {
  beforeEach(() => {
    api = newRulesApi(`/api/v1/users/${PERSON.id}/notification-rules`);
    api.gateways = [GATEWAY, SECOND_GATEWAY];
    api.contacts = [contactAt(GATEWAY, PHONE)];
    installRulesApi(api);
  });

  test("name the User, offer a call where they have a confirmed contact, and save as custom with If-Match", async () => {
    const onClose = await renderEditor({ kind: "user", ...PERSON });
    await hasText(
      page.getByTestId("rules-first-save"),
      "Petr Example's rules will no longer follow the Organization's rules. 'Reset to the Organization's rules' brings that back.",
    );
    await expect
      .element(
        page.getByRole("heading", { name: "What happens when Petr Example is Paged importantly" }),
      )
      .toBeVisible();
    await addTo("normal");
    await kindAt("normal", 1, "call");
    const through = rule("normal").getByRole("combobox", {
      name: "Call through: action 2",
      exact: true,
    });
    await expect.element(through).toHaveValue(GATEWAY.id);
    const options = [...through.element().querySelectorAll("option")];
    expect(options.map((o) => [o.textContent, o.disabled])).toEqual([
      ["Example Gateway", false],
      ["Backup Gateway — Petr Example has no confirmed contact for calls and SMS.", true],
    ]);
    await hasText(rule("normal"), `a call to +1000*****05 through ${GATEWAY.name}`);
    expect(page.getByText("Managed by").elements()).toHaveLength(0);
    await userEvent.click(button("Save"));
    await expect.poll(() => onClose.mock.calls.length).toBe(1);
    expect(puts()).toHaveLength(1);
    expect(puts()[0]?.url).toBe(api.path);
    expect(puts()[0]?.ifMatch).toBe('"1"');
    expect(puts()[0]?.body).toEqual({
      state: "custom",
      normal: [{ kind: "mention" }, { kind: "call", gateway_id: GATEWAY.id }],
      important: [{ kind: "mention" }, { kind: "wait", wait_seconds: 300 }, { kind: "mention" }],
    });
  });

  test("a User without a confirmed contact cannot be called, and the call reads why", async () => {
    api.contacts = [];
    await renderEditor({ kind: "user", ...PERSON });
    expect(kindOptions("normal")).toEqual([
      ["Mention in the Thread", false],
      [
        "Call through a Notification gateway — Petr Example has no confirmed contact for calls and SMS.",
        true,
      ],
      ["Wait", false],
    ]);
  });

  test("without any gateway the call reads that one is needed", async () => {
    api.gateways = [];
    api.contacts = [];
    await renderEditor({ kind: "user", ...PERSON });
    expect(kindOptions("normal")[1]).toEqual([
      "Call through a Notification gateway — Unavailable: a Notification gateway is needed (a bridge for calls and SMS)",
      true,
    ]);
    await expect.element(page.getByTestId("gateway-unavailable")).toBeVisible();
  });

  test("custom rules equal to the Organization's reset with the User's If-Match", async () => {
    storeRules(api, "custom", {
      normal: [mention, mention],
      important: api.organization.important,
    });
    const onClose = await renderEditor({ kind: "user", ...PERSON });
    await userEvent.click(rule("normal").getByRole("button", { name: "Remove: action 2" }));
    await hasText(
      page.getByTestId("rules-equal"),
      "These are the Organization's rules. Saved here, they will no longer follow its changes.",
    );
    await userEvent.click(button("Reset to the Organization's rules"));
    await expect.poll(() => onClose.mock.calls.length).toBe(1);
    expect(puts()[0]?.body).toEqual({ state: "organization" });
    expect(puts()[0]?.ifMatch).toBe('"2"');
    expect(api.stored.state).toBe("organization");
  });

  test("reads in Russian", async () => {
    api.contacts = [];
    await i18n.changeLanguage("ru");
    await renderEditor({ kind: "user", ...PERSON });
    await hasText(
      page.getByTestId("rules-first-save"),
      "Правила пользователя Petr Example больше не будут следовать правилам организации. «Вернуть правила организации» вернёт их.",
    );
    await expect
      .element(
        page.getByRole("heading", {
          name: "Что произойдёт, когда пользователя Petr Example вызовут важно",
        }),
      )
      .toBeVisible();
    expect(kindOptions("normal", "Действие 1")[1]?.[0]).toBe(
      "Звонок через шлюз оповещений — У пользователя Petr Example нет подтверждённого контакта для звонков и SMS.",
    );
  });
});

describe("the Organization's default rules", () => {
  beforeEach(() => {
    api = newRulesApi();
    api.gateways = [GATEWAY, SECOND_GATEWAY];
    api.managedBy = "terraform";
    installRulesApi(api);
  });

  test("offer a call through any gateway, say that followers follow at once, and save the settings with If-Match", async () => {
    const onClose = await renderEditor({ kind: "organization" });
    await hasText(
      page.getByTestId("rules-follow"),
      "Users who follow these rules follow a change at once.",
    );
    expect(page.getByTestId("rules-first-save").elements()).toHaveLength(0);
    await expect
      .element(
        page.getByRole("heading", {
          name: "What happens when someone who follows these rules is Paged normally",
        }),
      )
      .toBeVisible();
    // The Organization has no contacts: every gateway is offered, and a call names its gateway.
    await addTo("normal");
    await kindAt("normal", 1, "call");
    const through = rule("normal").getByRole("combobox", {
      name: "Call through: action 2",
      exact: true,
    });
    const options = [...through.element().querySelectorAll("option")];
    expect(options.map((o) => [o.textContent, o.disabled])).toEqual([
      ["Example Gateway", false],
      ["Backup Gateway", false],
    ]);
    await userEvent.selectOptions(through, SECOND_GATEWAY.id);
    await hasText(
      rule("normal"),
      "At once: a Mention in the Thread and a call through Backup Gateway",
    );
    // Mention, wait 2, wait 3, Mention: the waits merge into one of 5.
    await userEvent.fill(rows("important").nth(1).getByRole("spinbutton"), "2");
    await userEvent.click(
      rule("important").getByRole("button", { name: "Add action after action 2" }),
    );
    await kindAt("important", 2, "wait");
    await userEvent.fill(rows("important").nth(2).getByRole("spinbutton"), "3");
    await hasText(rows("important").nth(2), "Two waits in a row add up");
    await userEvent.click(button("Merge the waits"));
    expect(page.getByText("Managed by").elements()).toHaveLength(0);
    expect(
      page.getByRole("button", { name: "Reset to the Organization's rules" }).elements(),
    ).toHaveLength(0);
    await userEvent.click(button("Save"));
    await expect.poll(() => onClose.mock.calls.length).toBe(1);
    expect(orgPuts()).toHaveLength(1);
    expect(orgPuts()[0]?.ifMatch).toBe('"1"');
    const sent = orgPuts()[0]?.body;
    expect(sent).toMatchObject({
      name: "Example",
      instance_labels: ["pod"],
      notification_rules: {
        normal: [{ kind: "mention" }, { kind: "call", gateway_id: SECOND_GATEWAY.id }],
        important: [{ kind: "mention" }, { kind: "wait", wait_seconds: 300 }, { kind: "mention" }],
      },
    });
    expect(sent !== null && typeof sent === "object" && "managed_by" in sent).toBe(false);
    expect(api.managedBy).toBe("terraform");
  });

  test("a stale If-Match after another change of the settings shows the rules as they are now and keeps the edits", async () => {
    await renderEditor({ kind: "organization" });
    await addTo("normal");
    // Another change of the Organization's settings, its name, raises the version.
    api.organizationVersion += 1;
    await userEvent.click(button("Save"));
    await hasText(
      page.getByTestId("rules-stale"),
      "The rules changed in the meantime. They are shown as they are now; try again.",
    );
    await hasText(
      page.getByTestId("rules-current-normal"),
      "Normal: a Mention in the Thread of the Root message.",
    );
    expect(kinds("normal")).toEqual(["mention", "mention"]);
    await userEvent.click(button("Save"));
    await expect.poll(() => api.organization.normal.length).toBe(2);
    expect(orgPuts().map((c) => c.ifMatch)).toEqual(['"1"', '"2"']);
  });

  test("a 422 at /notification_rules/... shows at the action", async () => {
    api.organizationErrors = [
      { pointer: "/notification_rules/important/1/wait_seconds", code: "out_of_range" },
    ];
    await renderEditor({ kind: "organization" });
    await addTo("normal");
    await userEvent.click(button("Save"));
    await hasText(
      rows("important").nth(1).getByTestId("rule-action-problems"),
      "A wait is 1 to 60 minutes.",
    );
    await expect.element(button("Save")).toBeDisabled();
  });

  test("a stored call through a deleted gateway is kept, a second one is a problem", async () => {
    api.deletedGateways = [GONE];
    api.organization = { normal: [mention], important: [mention, callThrough(GONE)] };
    await renderEditor({ kind: "organization" });
    await hasText(
      rows("important").nth(1).getByTestId("rule-action-unavailable"),
      "unavailable: the Notification gateway was deleted",
    );
    await expect.element(button("Save")).toBeEnabled();
  });

  test("reads in Russian", async () => {
    await i18n.changeLanguage("ru");
    await renderEditor({ kind: "organization" });
    await hasText(
      page.getByTestId("rules-follow"),
      "Пользователи, которые следуют этим правилам, сразу получат изменение.",
    );
    await expect
      .element(
        page.getByRole("heading", {
          name: "Что произойдёт, когда того, кто следует этим правилам, вызовут важно",
        }),
      )
      .toBeVisible();
  });
});

describe("Learn more", () => {
  test.each([{ kind: "me" }, { kind: "user", ...PERSON }, { kind: "organization" }] as const)(
    "about the editor of $kind opens the section of the editor",
    async (owner) => {
      await renderEditor(owner);
      const link = page.getByRole("link", {
        name: "Learn more: Edit sequences (opens in a new tab)",
        exact: true,
      });
      await expect
        .element(link)
        .toHaveAttribute(
          "href",
          "https://muster-io.github.io/muster/latest/concepts/notification-rules/#editor",
        );
      await expect.element(link).toHaveAttribute("target", "_blank");
    },
  );
});
