// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The preview of one Notification rule in a real browser (C-41.FR-5, C-41.AC-1): the moments from the Page with what is
// made then — a Mention in the Thread, a call to the masked contact through the named gateway, the same again, or a
// call that reaches nobody with its reason — and the stop line; it follows every change at once and makes no request,
// in English and in Russian.

import { useState } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page, userEvent } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { GatewayContact } from "../api/gen/model";
import i18n from "../i18n";
import {
  type ActionDraft,
  type RuleName,
  type RulesOwner,
  actionDraft,
  checkDraft,
  newAction,
} from "../lib/notification-rule-editor";
import { accountLink, contactAt, directAt } from "../test/fixtures/notification-rules";
import { NotificationRulePreview } from "./notification-rule-preview";

const GW = { id: "CN00000000GW01", name: "Example Gateway" };
const GONE = "CN00000000GW09";
const PHONE = "+10000000005";

const mention = () => newAction("mention");
const call = (gatewayId = GW.id) => newAction("call", gatewayId);
const direct = (id: string) => actionDraft(directAt(accountLink("telegram", null, id)));
const wait = (minutes: number) => ({ ...newAction("wait"), minutes: String(minutes) });

interface Setup {
  actions: ActionDraft[];
  rule?: RuleName;
  contacts?: GatewayContact[] | null;
  kept?: [string, number][];
  owner?: RulesOwner;
}

function Harness({ setup }: { setup: Setup }) {
  const [actions, setActions] = useState(setup.actions);
  const contacts = setup.contacts === undefined ? [contactAt(GW, PHONE)] : setup.contacts;
  const callable = contacts === null ? null : new Set(contacts.map((c) => c.connection.id));
  const rule = setup.rule ?? "important";
  const draft =
    rule === "normal"
      ? { normal: actions, important: [mention()] }
      : { normal: [mention()], important: actions };
  const checks = checkDraft(draft, { gateways: [GW], callable, kept: new Map(setup.kept ?? []) });
  return (
    <>
      <NotificationRulePreview
        owner={setup.owner}
        rule={rule}
        actions={actions}
        check={checks[rule]}
        names={new Map([[GW.id, GW.name]])}
        contacts={contacts}
      />
      <button type="button" onClick={() => setActions([...actions, wait(10), call()])}>
        change
      </button>
    </>
  );
}

async function renderPreview(setup: Setup) {
  await render(
    <I18nextProvider i18n={i18n}>
      <Harness setup={setup} />
    </I18nextProvider>,
  );
}

const moments = () =>
  page
    .getByTestId("preview-moment")
    .elements()
    .map((e) => e.textContent);
const THREE_MOMENTS = [
  "At once: a Mention in the Thread",
  "After 3 min: a call to +1000*****05 through Example Gateway",
  "After 13 min: the call again",
];

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

describe("the preview", () => {
  test("names a direct message by its messenger, and distinguishes a later one through another link", async () => {
    await renderPreview({ actions: [direct("AK0000000000A1"), wait(3), direct("AK0000000000A2")] });
    expect(moments()).toEqual([
      "At once: a direct message in Telegram",
      "After 3 min: a direct message in Telegram",
    ]);
  });

  test("a repeat through the same link reads the direct message again", async () => {
    await renderPreview({ actions: [direct("AK0000000000A1"), wait(3), direct("AK0000000000A1")] });
    expect(moments()).toEqual([
      "At once: a direct message in Telegram",
      "After 3 min: the direct message again",
    ]);
  });

  test("Mention, wait 3, call, wait 10, call reads three moments at once, after 3 and after 13 minutes", async () => {
    await renderPreview({ actions: [mention(), wait(3), call(), wait(10), call()] });
    await expect
      .element(page.getByRole("heading", { name: "What happens when you are Paged importantly" }))
      .toBeVisible();
    expect(moments()).toEqual(THREE_MOMENTS);
    await expect
      .element(page.getByTestId("preview-stops"))
      .toHaveTextContent(
        "Stops as soon as someone acknowledges, snoozes or resolves the Alert Group, or the chain stops or starts over",
      );
  });

  test("follows every change at once and makes no request", async () => {
    const fetch = vi.spyOn(window, "fetch");
    await renderPreview({ actions: [mention(), wait(3), call()], rule: "normal" });
    await expect
      .element(page.getByRole("heading", { name: "What happens when you are Paged normally" }))
      .toBeVisible();
    expect(moments()).toHaveLength(2);
    await userEvent.click(page.getByRole("button", { name: "change" }));
    await expect.poll(moments).toEqual(THREE_MOMENTS);
    expect(fetch).not.toHaveBeenCalled();
  });

  test("actions without a wait between them are one moment; a repeated Mention or moment is the same again", async () => {
    const twice = [mention(), call(), wait(5), mention(), call()];
    await renderPreview({ actions: [...twice, wait(5), mention(), wait(1), mention()] });
    expect(moments()).toEqual([
      "At once: a Mention in the Thread and a call to +1000*****05 through Example Gateway",
      "After 5 min: the same again",
      "After 10 min: a Mention in the Thread",
      "After 11 min: the Mention again",
    ]);
  });

  test("a call that cannot run reaches nobody, with its reason", async () => {
    await renderPreview({ actions: [mention(), wait(1), call(GONE)], kept: [[GONE, 1]] });
    expect(moments()).toEqual([
      "At once: a Mention in the Thread",
      "After 1 min: a call that reaches nobody: the Notification gateway was deleted",
    ]);
  });

  test("a call through a gateway without a confirmed contact reaches nobody", async () => {
    await renderPreview({ actions: [call(), mention()], contacts: [] });
    expect(moments()).toEqual([
      "At once: a Mention in the Thread and a call that reaches nobody: no confirmed contact for calls and SMS",
    ]);
  });

  test("for an owner without contacts a call names its gateway", async () => {
    await renderPreview({ actions: [call(), wait(2), call()], contacts: null });
    expect(moments()).toEqual([
      "At once: a call through Example Gateway",
      "After 2 min: the call again",
    ]);
  });

  test("a rule of waits alone shows only the stop line", async () => {
    await renderPreview({ actions: [wait(2)] });
    expect(moments()).toEqual([]);
    await expect.element(page.getByTestId("preview-stops")).toBeVisible();
  });
});

describe("the title names whom the rule Pages", () => {
  test.each([
    [
      { kind: "user", id: "SR0000000000PE", name: "Petr Example" },
      "en",
      "What happens when Petr Example is Paged importantly",
    ],
    [
      { kind: "organization" },
      "en",
      "What happens when someone who follows these rules is Paged importantly",
    ],
    [
      { kind: "user", id: "SR0000000000PE", name: "Petr Example" },
      "ru",
      "Что произойдёт, когда пользователя Petr Example вызовут важно",
    ],
    [
      { kind: "organization" },
      "ru",
      "Что произойдёт, когда того, кто следует этим правилам, вызовут важно",
    ],
  ] as const)("%o in %s", async (owner, language, title) => {
    await i18n.changeLanguage(language);
    await renderPreview({
      actions: [mention()],
      owner,
      contacts: owner.kind === "organization" ? null : undefined,
    });
    await expect.element(page.getByRole("heading", { name: title, exact: true })).toBeVisible();
  });
});

test("reads in Russian", async () => {
  await i18n.changeLanguage("ru");
  await renderPreview({ actions: [mention(), wait(3), call(), wait(10), call()] });
  await expect
    .element(page.getByRole("heading", { name: "Что произойдёт, когда вас вызовут важно" }))
    .toBeVisible();
  expect(moments()).toEqual([
    "Сразу: упоминание в треде",
    "Через 3 мин: звонок на +1000*****05 через Example Gateway",
    "Через 13 мин: снова звонок",
  ]);
  await expect
    .element(page.getByTestId("preview-stops"))
    .toHaveTextContent(
      "Останавливается, как только кто-то подтвердит, отложит или закроет группу алертов, или цепочка остановится или начнётся заново",
    );
});
