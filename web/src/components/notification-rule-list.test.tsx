// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// One Notification rule in the editor in a real browser (C-41.FR-2 to FR-4, C-41.AC-2, AC-3, AC-7, AC-8): the actions
// with their kinds and moments; "Move up", "Move down", "Remove" and "Add action" from the keyboard; changing the kind;
// "Add action" unavailable at 10; a wait of 0 or 61 minutes; the warnings and "Merge the waits"; the call offered only
// through a gateway with a confirmed contact and the others listed as unavailable; a kept call whose gateway was
// deleted; the problems of the server at the action — in English and in Russian with its plurals.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { EntityRef } from "../api/gen/model";
import i18n from "../i18n";
import {
  directOffers,
  type DirectOffers,
  type ActionDraft,
  type ActionProblem,
  type RuleProblem,
  actionDraft,
  checkDraft,
  newAction,
} from "../lib/notification-rule-editor";
import { accountLink, directAt } from "../test/fixtures/notification-rules";
import { PETR, hasText, seedSession } from "../test/fixtures/schedules";
import { NotificationRuleList } from "./notification-rule-list";

const GW = { id: "CN00000000GW01", name: "Example Gateway" };
const GW2 = { id: "CN00000000GW02", name: "Backup Gateway" };
const NO_CONTACT = "Confirm your contact for calls and SMS below first.";

const mention = () => newAction("mention");
const call = (gatewayId = GW.id) => newAction("call", gatewayId);
const wait = (minutes: number) => ({ ...newAction("wait"), minutes: String(minutes) });

interface Setup {
  actions: ActionDraft[];
  direct?: DirectOffers;
  gateways?: EntityRef[];
  callable?: string[] | null;
  kept?: [string, number][];
  names?: [string, string][];
  server?: { rule: RuleProblem[]; actions: [number, ActionProblem[]][] };
}

let current: ActionDraft[] = [];

function Harness({ setup }: { setup: Setup }) {
  const [actions, setActions] = useState(setup.actions);
  const gateways = setup.gateways ?? [GW];
  const callable = setup.callable === undefined ? [GW.id] : setup.callable;
  const ctx = {
    gateways,
    callable: callable === null ? null : new Set(callable),
    kept: new Map(setup.kept ?? []),
  };
  const checks = checkDraft({ normal: actions, important: [mention()] }, ctx);
  const server = setup.server ?? { rule: [], actions: [] };
  const byKey = new Map<string, ActionProblem[]>();
  for (const [i, problems] of server.actions) {
    const key = actions[i]?.key;
    if (key !== undefined) {
      byKey.set(key, problems);
    }
  }
  const names = new Map(gateways.map((g) => [g.id, g.name]));
  for (const [id, name] of setup.names ?? []) {
    names.set(id, name);
  }
  return (
    <NotificationRuleList
      id="rule"
      actions={actions}
      check={checks.normal}
      serverProblems={{ rule: server.rule, actions: byKey }}
      gateways={gateways}
      names={names}
      callable={ctx.callable}
      direct={setup.direct ?? directOffers([], true)}
      noContact={NO_CONTACT}
      disabled={false}
      onChange={(next) => {
        current = next;
        setActions(next);
      }}
    />
  );
}

async function renderList(setup: Setup) {
  current = setup.actions;
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  seedSession(queryClient, PETR, "responder", []);
  await render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>
        <Harness setup={setup} />
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const rows = () => page.getByTestId("rule-action");
const row = (i: number) => rows().nth(i);
const kinds = () => current.map((a) => (a.kind === "wait" ? `wait ${a.minutes}` : a.kind));
const button = (name: string) => page.getByRole("button", { name, exact: true });
const select = (i: number) => page.getByRole("combobox", { name: `Action ${i}`, exact: true });
const texts = (testId: string) =>
  page
    .getByTestId(testId)
    .elements()
    .map((e) => e.textContent);

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  await i18n.changeLanguage("en");
});

describe("the actions of a rule", () => {
  test("a direct message can be added, moved, changed and removed", async () => {
    const first = accountLink("mattermost");
    const second = {
      ...accountLink("mattermost", null, "AK0000000000A2"),
      connection: { id: "CN0000000000A2", name: "Backup" },
    };
    await renderList({
      actions: [mention(), mention()],
      direct: directOffers([first, second], true),
    });
    await userEvent.selectOptions(select(1), "direct_message");
    await expect
      .element(
        row(0).getByRole("link", { name: "Learn more: Direct message (opens in a new tab)" }),
      )
      .toHaveAttribute(
        "href",
        "https://muster-io.github.io/muster/latest/concepts/notification-rules/#direct-messages",
      );
    const links = page.getByRole("combobox", { name: "Account link: action 1" });
    await hasText(links, "in Mattermost · Example mattermost");
    await hasText(links, "in Mattermost · Backup");
    await userEvent.selectOptions(links, second.id);
    const action = current[0];
    expect(action?.accountLinkId).toBe(second.id);
    await expect.element(select(1)).toHaveValue("direct_message");
    await userEvent.click(button("Move down: action 1"));
    expect(current[1]).toEqual(action);
    await userEvent.selectOptions(select(2), "mention");
    expect(current[1]?.accountLinkId).toBeUndefined();
    await userEvent.click(button("Remove: action 2"));
    expect(kinds()).toEqual(["mention"]);
  });

  test.each([
    [accountLink("telegram", "bot_blocked"), "The bot is blocked in Telegram"],
    [
      accountLink("bridge", "bridge_no_direct_messages"),
      "The bridge does not declare direct messages",
    ],
    [
      accountLink("slack", "direct_messages_not_accepted"),
      "Slack does not accept direct messages from the bot.",
    ],
    [accountLink("mattermost", "account_unavailable"), "The account is unavailable in Mattermost"],
  ] as const)("offers no new action through %s", async (link, reason) => {
    await renderList({ actions: [mention()], direct: directOffers([link], true) });
    const option = page.getByRole("option", { name: /^Direct message/ });
    await expect.element(option).toBeDisabled();
    await hasText(option, reason);
  });

  test.each([
    ["account_link_deleted", "the account link was deleted"],
    ["connection_deleted", "the Connection was deleted"],
    ["bridge_no_direct_messages", "the bridge no longer declares direct messages"],
    ["direct_messages_disabled", "turned off by an Admin"],
  ] as const)("names the reason of a stored action: %s", async (unavailable_reason, text) => {
    const action = actionDraft({
      ...directAt(accountLink()),
      available: false,
      unavailable_reason,
    });
    const links =
      unavailable_reason === "account_link_deleted"
        ? []
        : [accountLink("bridge", unavailable_reason)];
    await renderList({
      actions: [action],
      direct: directOffers(links, unavailable_reason !== "direct_messages_disabled"),
    });
    await hasText(page.getByTestId("rule-action-unavailable"), "unavailable: " + text);
    await expect.element(select(1)).toBeEnabled();
    await userEvent.click(button("Remove: action 1"));
    expect(kinds()).toEqual([]);
  });

  test("show their kind, minutes and moment, actions without a wait between them as one moment", async () => {
    await renderList({ actions: [mention(), call(), wait(3), call(), wait(10), mention()] });
    await expect.poll(() => rows().elements().length).toBe(6);
    await expect.element(select(1)).toHaveValue("mention");
    await expect.element(select(2)).toHaveValue("call");
    await expect.element(select(3)).toHaveValue("wait");
    expect(texts("rule-action-moment")).toEqual([
      "At once",
      "at the same time",
      "After 3 min",
      "After 13 min",
    ]);
    const minutes = page.getByRole("spinbutton", {
      name: "Wait in minutes: action 3",
      exact: true,
    });
    await expect
      .element(page.getByRole("spinbutton", { name: "Wait in minutes: action 5", exact: true }))
      .toHaveValue(10);
    await expect.element(minutes).toHaveValue(3);
    await hasText(row(2), "minutes");
    expect(page.getByText("Call through", { exact: true }).elements()).toHaveLength(0);
    const buttons = row(1).getByRole("button").elements();
    expect(buttons.map((e) => e.textContent)).toEqual([
      "Move up",
      "Move down",
      "Remove",
      "Add action",
    ]);
    await expect.element(button("Move up: action 1")).toBeDisabled();
    await expect.element(button("Move down: action 6")).toBeDisabled();
  });

  test("move up and down from the keyboard, keeping the focus on the moved action", async () => {
    await renderList({ actions: [mention(), wait(3), call()] });
    const first = button("Move down: action 1").element();
    if (first instanceof HTMLElement) {
      first.focus();
    }
    await userEvent.keyboard("{Enter}");
    await expect.poll(kinds).toEqual(["wait 3", "mention", "call"]);
    await expect.element(button("Move down: action 2")).toHaveFocus();
    await userEvent.keyboard(" ");
    await expect.poll(kinds).toEqual(["wait 3", "call", "mention"]);
    // At the end "Move down" is unavailable; the focus goes to "Move up" of the same action.
    await expect.element(button("Move up: action 3")).toHaveFocus();
    await userEvent.keyboard("{Enter}");
    await expect.poll(kinds).toEqual(["wait 3", "mention", "call"]);
    await expect.element(button("Move up: action 2")).toHaveFocus();
  });

  test("Add action adds after an action or at the end, the kind changes, Remove removes", async () => {
    await renderList({ actions: [mention(), call()] });
    await userEvent.click(button("Add action after action 1"));
    await expect.poll(kinds).toEqual(["mention", "mention", "call"]);
    const second = page.getByRole("combobox", { name: "Action 2", exact: true });
    await expect.element(second).toHaveFocus();
    await userEvent.selectOptions(second, "wait");
    await expect.poll(kinds).toEqual(["mention", "wait 5", "call"]);
    await userEvent.click(button("Add action"));
    await expect.poll(kinds).toEqual(["mention", "wait 5", "call", "mention"]);
    await userEvent.selectOptions(page.getByRole("combobox", { name: "Action 4" }), "call");
    expect(current[3]).toMatchObject({ kind: "call", gatewayId: GW.id });
    await userEvent.click(button("Remove: action 1"));
    await expect.poll(kinds).toEqual(["wait 5", "call", "call"]);
    await expect.element(button("Remove: action 1")).toHaveFocus();
    await userEvent.fill(row(0).getByRole("spinbutton"), "12");
    await expect.poll(kinds).toEqual(["wait 12", "call", "call"]);
  });

  test("Add action is unavailable at 10 actions, with the limit", async () => {
    await renderList({ actions: [mention(), ...Array.from({ length: 8 }, () => wait(1))] });
    await userEvent.click(button("Add action"));
    await expect.poll(() => current.length).toBe(10);
    await expect.element(button("Add action")).toBeDisabled();
    await expect.element(button("Add action after action 1")).toBeDisabled();
    await hasText(page.getByTestId("rule-full"), "A rule has at most 10 actions, waits included.");
    await userEvent.click(button("Remove: action 10"));
    await expect.element(button("Add action")).toBeEnabled();
    expect(page.getByTestId("rule-full").elements()).toHaveLength(0);
  });

  test("a wait of 0 or 61 minutes and a rule without a Page show their problem", async () => {
    await renderList({ actions: [mention(), wait(3), mention()] });
    const minutes = row(1).getByRole("spinbutton");
    for (const value of ["0", "61", "2.5"]) {
      await userEvent.fill(minutes, value);
      await hasText(row(1).getByTestId("rule-action-problems"), "A wait is 1 to 60 minutes.");
      await expect.element(minutes).toHaveAttribute("aria-invalid", "true");
    }
    await userEvent.fill(minutes, "60");
    expect(row(1).getByTestId("rule-action-problems").elements()).toHaveLength(0);
    await userEvent.click(button("Remove: action 3"));
    await userEvent.click(button("Remove: action 1"));
    await hasText(
      page.getByTestId("rule-problem"),
      "A rule needs a Mention, a direct message or a call.",
    );
  });

  test("a wait at the end and two waits in a row warn; Merge the waits makes 20 and 30 one of 50", async () => {
    await renderList({ actions: [mention(), wait(20), wait(30), mention(), wait(40), wait(30)] });
    expect(texts("rule-action-warning")).toEqual([
      "Two waits in a row add upMerge the waits",
      "A wait at the end does nothing",
      "Two waits in a row add up",
    ]);
    expect(page.getByRole("button", { name: "Merge the waits" }).elements()).toHaveLength(1);
    await userEvent.click(button("Merge the waits"));
    await expect.poll(kinds).toEqual(["mention", "wait 50", "mention", "wait 40", "wait 30"]);
    await expect.element(row(1).getByRole("spinbutton")).toHaveFocus();
    expect(page.getByRole("button", { name: "Merge the waits" }).elements()).toHaveLength(0);
  });
});

describe("a call", () => {
  test("with two gateways and a confirmed contact at one, only that one is offered", async () => {
    await renderList({ actions: [mention(), call()], gateways: [GW, GW2], callable: [GW.id] });
    // The visible label is "Call through"; each action's select is named by its number.
    const through = page.getByRole("combobox", { name: "Call through: action 2", exact: true });
    await expect.element(through).toHaveValue(GW.id);
    expect(page.getByText("Call through", { exact: true }).elements()).toHaveLength(1);
    const options = through.element().querySelectorAll("option");
    expect([...options].map((o) => [o.textContent, o.disabled])).toEqual([
      ["Example Gateway", false],
      [`Backup Gateway — ${NO_CONTACT}`, true],
    ]);
  });

  test("without any gateway the call is unavailable with its reason", async () => {
    await renderList({ actions: [mention()], gateways: [], callable: [] });
    const option = page.getByRole("option", { name: /^Call through a Notification gateway/ });
    await expect.element(option).toBeDisabled();
    await expect
      .element(option)
      .toHaveTextContent(
        "Call through a Notification gateway — Unavailable: a Notification gateway is needed (a bridge for calls and SMS)",
      );
  });

  test("with a gateway but no confirmed contact the call is unavailable with the contact text", async () => {
    await renderList({ actions: [mention()], callable: [] });
    const option = page.getByRole("option", { name: /^Call through a Notification gateway/ });
    await expect.element(option).toBeDisabled();
    await expect
      .element(option)
      .toHaveTextContent(`Call through a Notification gateway — ${NO_CONTACT}`);
  });

  test("a kept call whose gateway was deleted reads unavailable and can be moved to a gateway that exists", async () => {
    const gone = "CN00000000GW09";
    await renderList({
      actions: [mention(), call(gone)],
      gateways: [GW],
      kept: [[gone, 1]],
      names: [[gone, "Old Gateway"]],
    });
    await hasText(
      page.getByTestId("rule-action-unavailable"),
      "unavailable: the Notification gateway was deleted",
    );
    expect(page.getByTestId("rule-action-problems").elements()).toHaveLength(0);
    const through = page.getByRole("combobox", { name: "Call through: action 2", exact: true });
    const options = through.element().querySelectorAll("option");
    expect([...options].map((o) => [o.textContent, o.disabled])).toEqual([
      ["Example Gateway", false],
      ["Old Gateway — unavailable: the Notification gateway was deleted", true],
    ]);
    await userEvent.selectOptions(through, GW.id);
    expect(current[1]?.gatewayId).toBe(GW.id);
    expect(page.getByTestId("rule-action-unavailable").elements()).toHaveLength(0);
  });

  test("a kept call without a confirmed contact reads the contact text; one not kept is a problem", async () => {
    await renderList({ actions: [call(), call()], callable: [], kept: [[GW.id, 1]] });
    await hasText(row(0).getByTestId("rule-action-unavailable"), NO_CONTACT);
    await hasText(row(1).getByTestId("rule-action-problems"), NO_CONTACT);
  });

  test("the problems of the server show at their action and rule", async () => {
    await renderList({
      actions: [mention(), wait(3)],
      server: { rule: ["too_many"], actions: [[1, ["wait_range"]]] },
    });
    await hasText(row(1).getByTestId("rule-action-problems"), "A wait is 1 to 60 minutes.");
    await hasText(
      page.getByTestId("rule-problem"),
      "A rule has at most 10 actions, waits included.",
    );
  });
});

test("reads in Russian, with the plurals of minutes", async () => {
  await i18n.changeLanguage("ru");
  await renderList({ actions: [mention(), wait(1), wait(3), mention(), wait(5)] });
  expect(texts("rule-action-moment")).toEqual(["Сразу", "Через 4 мин"]);
  await hasText(row(1), "минута");
  await hasText(row(2), "минуты");
  await hasText(row(4), "минут");
  await hasText(row(2), "Два ожидания подряд складываются");
  await hasText(row(4), "Ожидание в конце ничего не делает");
  await expect.element(button("Выше: действие 2")).toBeEnabled();
  await expect.element(button("Ниже: действие 2")).toBeEnabled();
  await expect.element(button("Убрать: действие 2")).toBeEnabled();
  await expect.element(button("Добавить действие")).toBeEnabled();
  await expect.element(button("Объединить ожидания")).toBeVisible();
  const kind = page.getByRole("combobox", { name: "Действие 1", exact: true });
  const options = [...kind.element().querySelectorAll("option")].map((o) => o.textContent);
  expect(options).toEqual([
    "Упоминание в треде",
    "Звонок через шлюз оповещений",
    "Личное сообщение — Сначала привяжите аккаунт Telegram, Mattermost или Slack",
    "Ожидание",
  ]);
  await userEvent.fill(row(1).getByRole("spinbutton"), "0");
  await hasText(row(1), "Ожидание — от 1 до 60 минут.");
});
