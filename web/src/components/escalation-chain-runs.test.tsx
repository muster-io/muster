// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "How it went" in a real browser, against a stubbed API (C-32.FR-18, C-32.AC-17): the recent runs of a chain with their
// Alert Groups, the Pages — by Mention, and calls through the gateway with its name —, the Pages that were not
// delivered with their reason, the people of a Page with their own outcomes where these differ from the Page's
// (C-32.FR-10, FR-12), the steps that were skipped with theirs, and the acknowledgement that stopped the chain, or that
// it ran out — in English and in Russian, and the empty and failed reads. Everything is read from the runs alone: the
// condition of a skipped step from its run's own copy of the step (C-32.FR-16), and the messengers of "no linked …
// account" from the Destinations its Page wrote in.

import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { page } from "vitest/browser";

import type { EscalationRun, EscalationRunPagePerson } from "../api/gen/model";
import i18n from "../i18n";
import { messengersText } from "../lib/page-words";
import {
  type ChainApi,
  installChainApi,
  newChainApi,
  renderWithApp,
  run,
  runPage,
  runPerson,
  runStep,
} from "../test/fixtures/escalation-chains";
import { OLGA, PETR, SERGEY, hasText, reply } from "../test/fixtures/schedules";
import { EscalationChainRuns, personText } from "./escalation-chain-runs";

let api: ChainApi;

beforeEach(async () => {
  api = newChainApi();
  await i18n.changeLanguage("en");
  installChainApi(api);
});

afterEach(async () => {
  vi.restoreAllMocks();
  await i18n.changeLanguage("en");
});

function renderRuns() {
  return renderWithApp(<EscalationChainRuns chainId="EC0000000PAYM1" />);
}

/** The texts of the skipped steps shown, in their order. */
const skippedTexts = (): (string | null)[] =>
  Array.from(document.querySelectorAll('[data-testid="run-step-skipped"]')).map(
    (el) => el.textContent,
  );

/** The texts of the people the Pages list with their outcomes, in their order. */
const personTexts = (): (string | null)[] =>
  Array.from(document.querySelectorAll('[data-testid="run-page-person"]')).map(
    (el) => el.textContent,
  );

/**
 * The run of a step whose Pages did not reach all their people alike (C-32.FR-10, FR-12): the first was delivered to
 * sergey, and petr has no Account link; the second missed petr without a link and olga, whom no Thread reply reached;
 * the third reached sergey and still waits for olga.
 */
function peopleRun(): EscalationRun {
  return run({
    steps: [
      runStep(1, {
        kind: "page_people",
        pages: [
          runPage({
            people: [
              runPerson(SERGEY, "delivered"),
              runPerson(PETR, "not_delivered", "no_account_link"),
            ],
          }),
          runPage({
            outcome: "not_delivered",
            people: [
              runPerson(PETR, "not_delivered", "no_account_link"),
              runPerson(OLGA, "not_delivered", "not_delivered"),
            ],
          }),
          runPage({
            outcome: "pending",
            people: [runPerson(SERGEY, "delivered"), runPerson(OLGA, "pending")],
          }),
        ],
      }),
    ],
  });
}

/** The run of scenario 2 and 3 of C-32: step 1 pages petr who has no account, step 3 is skipped, ivan acknowledged. */
function acknowledgedRun(): EscalationRun {
  return run({
    state: "stopped",
    ended_at: "2026-11-17T03:24:00Z",
    stopped_by: {
      command: "acknowledge",
      actor: { kind: "user", id: "SR0000000IVAN", name: "ivan", login: "ivan", deactivated: false },
      destination: null,
    },
    steps: [
      runStep(1, {
        pages: [
          runPage({ users: [PETR], outcome: "not_delivered", reason: "no_account_link" }),
          runPage({ users: [SERGEY], outcome: "delivered" }),
        ],
      }),
      runStep(2, { kind: "wait" }),
      runStep(3, { outcome: "skipped", reason: "severity", severity_condition: "critical" }),
    ],
  });
}

describe("the runs", () => {
  test("shows a direct message, its failure and a stop without a failure", async () => {
    const direct = {
      kind: "direct_message",
      direct_connection: { id: "CN0000000000TG", type: "telegram", name: "Example bot" },
    } as const;
    api.runs = [
      run({
        steps: [
          runStep(1, {
            pages: [
              runPage({ ...direct, outcome: "pending" }),
              runPage({ ...direct, outcome: "not_delivered", reason: "bot_blocked" }),
              runPage({ ...direct, outcome: "not_delivered" }),
              runPage(direct),
            ],
          }),
        ],
      }),
    ];
    await renderRuns();
    const pages = page.getByTestId("run-page");
    await hasText(pages.nth(0), "Direct message to petr in Telegram: pending");
    await hasText(
      pages.nth(1),
      "Direct message to petr in Telegram: not delivered: the bot is blocked in Telegram",
    );
    await hasText(pages.nth(2), "Direct message to petr in Telegram: not made");
    await hasText(pages.nth(3), "Direct message to petr in Telegram: delivered");
    await i18n.changeLanguage("ru");
    await hasText(
      pages.nth(1),
      "Личное сообщение petr в Telegram: не доставлено: бот заблокирован в Telegram",
    );
    await hasText(pages.nth(2), "Личное сообщение petr в Telegram: отправка отменена");
  });

  test("list the Alert Group, the Pages, the undelivered Page, the skipped step and the acknowledgement", async () => {
    api.runs = [acknowledgedRun()];
    await renderRuns();
    const runs = page.getByTestId("chain-runs");
    await expect.element(runs.getByRole("heading", { name: "How it went" })).toBeVisible();
    await hasText(runs, "#12 KubernetesContainerOOMKilled");
    await hasText(runs, "Step 1");
    await hasText(
      page.getByTestId("run-page-reason"),
      "Page not delivered: @petr has no linked Mattermost account",
    );
    await hasText(runs, "Mention: @sergey · delivered");
    await hasText(page.getByTestId("run-step-skipped"), "Step 3 skipped: only for critical");
    await hasText(page.getByTestId("run-end"), "Stopped: acknowledged by @ivan");
    await expect
      .element(runs.getByRole("link", { name: "#12 KubernetesContainerOOMKilled" }))
      .toHaveAttribute("href", "/alert-groups/AG0000000000A1");
  });

  test("name the gateway of a call and say why it was not delivered", async () => {
    api.runs = [
      run({
        steps: [
          runStep(1, {
            kind: "call",
            pages: [
              runPage({
                kind: "call",
                gateway: { id: "CN00000000GW01", name: "Example Gateway" },
                users: [PETR],
                outcome: "not_delivered",
                reason: "no_confirmed_contact",
              }),
              runPage({
                kind: "call",
                gateway: { id: "CN00000000GW01", name: "Example Gateway" },
                users: [SERGEY],
                outcome: "pending",
              }),
            ],
          }),
        ],
      }),
    ];
    await renderRuns();
    await hasText(
      page.getByTestId("chain-runs"),
      "Call through Example Gateway: @petr · not delivered",
    );
    await hasText(
      page.getByTestId("run-page-reason"),
      "Call not delivered: @petr has no confirmed contact at the gateway",
    );
    await hasText(
      page.getByTestId("chain-runs"),
      "Call through Example Gateway: @sergey · pending",
    );
    await hasText(page.getByTestId("run-end"), "Still running");
  });

  test("give one reason for all the people of a Page, and the Team and the word of a Page of a Team", async () => {
    api.runs = [
      run({
        state: "ran_out",
        ended_at: "2026-11-17T04:00:00Z",
        steps: [
          runStep(1, {
            kind: "page_people",
            pages: [
              runPage({
                users: [PETR, SERGEY],
                outcome: "not_delivered",
                reason: "no_account_link",
              }),
            ],
          }),
          runStep(6, {
            kind: "page_team",
            pages: [
              runPage({
                users: [],
                team: { id: "TM0000000000PA", name: "payments", slug: "payments", deleted: false },
              }),
              runPage({ users: [], everyone: "here" }),
            ],
          }),
        ],
      }),
    ];
    await renderRuns();
    await hasText(
      page.getByTestId("run-page-reason"),
      "Page not delivered: @petr, @sergey have no linked Mattermost account",
    );
    await hasText(page.getByTestId("chain-runs"), "Team mention: payments · delivered");
    await hasText(page.getByTestId("chain-runs"), "Mention of everyone: @here · delivered");
    await hasText(page.getByTestId("run-end"), "Ran out: nobody acknowledged");
  });

  test("list each person of a Page with their outcome when it differs from the Page's", async () => {
    api.runs = [peopleRun()];
    await renderRuns();
    const runs = page.getByTestId("chain-runs");
    await hasText(runs, "Mention: @sergey, @petr · delivered");
    await hasText(runs, "Mention: @petr, @olga · not delivered");
    await hasText(runs, "Mention: @sergey, @olga · pending");
    await vi.waitFor(() =>
      expect(personTexts()).toEqual([
        "@sergey — delivered",
        "@petr — not delivered: no linked Mattermost account",
        "@petr — not delivered: no linked Mattermost account",
        "@olga — not delivered: no Thread reply reached them",
        "@sergey — delivered",
        "@olga — pending",
      ]),
    );
    // The people say why, so the Pages give no reason of their own, nor "for several reasons".
    expect(document.querySelectorAll('[data-testid="run-page-reason"]')).toHaveLength(0);
    expect(
      Array.from(document.querySelectorAll('[data-testid="run-page-person"]')).map((el) =>
        el.getAttribute("data-outcome"),
      ),
    ).toEqual([
      "delivered",
      "not_delivered",
      "not_delivered",
      "not_delivered",
      "delivered",
      "pending",
    ]);
  });

  test("list no people when they all have the Page's outcome", async () => {
    api.runs = [acknowledgedRun()];
    await renderRuns();
    await hasText(page.getByTestId("chain-runs"), "Mention: @sergey · delivered");
    expect(document.querySelectorAll('[data-testid="run-page-people"]')).toHaveLength(0);
  });

  test("read the reason of a skipped step from the condition its run's copy of the step has", async () => {
    api.runs = [
      run({
        steps: [
          runStep(3, {
            outcome: "skipped",
            reason: "outside_working_hours",
            working_hours_only: true,
          }),
          runStep(5, { outcome: "skipped", reason: "schedule_gap" }),
          runStep(4, {
            outcome: "skipped",
            reason: "severity",
            severity_condition: "below_critical",
          }),
          runStep(2, { outcome: "skipped", reason: "severity", kind: "wait" }),
        ],
      }),
    ];
    await renderRuns();
    await vi.waitFor(() =>
      expect(skippedTexts()).toEqual([
        "Step 3 skipped: outside the working hours",
        "Step 5 skipped: the Schedule has a gap",
        "Step 4 skipped: only below critical",
        "Step 2 skipped: its Severity condition was not met",
      ]),
    );
    // The chain is never read: the run says it all, whatever the chain's steps are now.
    expect(api.calls.map((c) => c.url.split("?")[0])).not.toContain(
      "/api/v1/escalation-chains/EC0000000PAYM1",
    );
  });

  test("name every messenger a Page wrote in for a person without an Account link", async () => {
    api.runs = [
      run({
        steps: [
          runStep(1, {
            kind: "page_people",
            pages: [
              runPage({
                users: [PETR],
                outcome: "not_delivered",
                reason: "no_account_link",
                destination_types: ["mattermost", "telegram"],
              }),
              runPage({
                people: [
                  runPerson(SERGEY, "delivered"),
                  runPerson(OLGA, "not_delivered", "no_account_link"),
                ],
                destination_types: ["telegram", "mattermost", "telegram"],
              }),
            ],
          }),
        ],
      }),
    ];
    await renderRuns();
    await hasText(
      page.getByTestId("run-page-reason"),
      "Page not delivered: @petr has no linked Mattermost or Telegram account",
    );
    await vi.waitFor(() =>
      expect(personTexts()).toEqual([
        "@sergey — delivered",
        "@olga — not delivered: no linked Telegram or Mattermost account",
      ]),
    );
    await i18n.changeLanguage("ru");
    await hasText(
      page.getByTestId("run-page-reason"),
      "Призыв не доставлен: у @petr нет привязки к Mattermost или Telegram",
    );
  });

  test("read in Russian", async () => {
    await i18n.changeLanguage("ru");
    api.runs = [acknowledgedRun()];
    await renderRuns();
    await expect.element(page.getByRole("heading", { name: "Как прошла" })).toBeVisible();
    await hasText(
      page.getByTestId("run-page-reason"),
      "Призыв не доставлен: у @petr нет привязки к Mattermost",
    );
    await hasText(page.getByTestId("run-step-skipped"), "Шаг 3 пропущен: только для critical");
    await hasText(page.getByTestId("run-end"), "Остановлена: подтвердил(а) @ivan");
  });

  test("read the people of a Page in Russian", async () => {
    await i18n.changeLanguage("ru");
    api.runs = [peopleRun()];
    await renderRuns();
    await vi.waitFor(() =>
      expect(personTexts()).toEqual([
        "@sergey — доставлено",
        "@petr — не доставлено: нет привязки к Mattermost",
        "@petr — не доставлено: нет привязки к Mattermost",
        "@olga — не доставлено: ни один ответ в треде не дошёл",
        "@sergey — доставлено",
        "@olga — ожидает",
      ]),
    );
  });

  test("say every catalogued reason of a person in words, in English and Russian", async () => {
    const reasons: Exclude<EscalationRunPagePerson["reason"], null>[] = [
      "no_account_link",
      "no_root_message",
      "not_delivered",
      "call_refused",
      "call_unknown",
      "call_budget_used",
      "no_confirmed_contact",
      "gateway_deleted",
      "gateway_broken",
    ];
    const texts = () =>
      reasons.map((r) =>
        personText(i18n.t, i18n.language, runPerson(PETR, "not_delivered", r), ["mattermost"]),
      );
    expect(texts()).toEqual([
      "@petr — not delivered: no linked Mattermost account",
      "@petr — not delivered: no Root message in the chain's Destinations",
      "@petr — not delivered: no Thread reply reached them",
      "@petr — not delivered: the gateway refused the call",
      "@petr — not delivered: the gateway answered something Muster cannot classify",
      "@petr — not delivered: the gateway kept failing until the retries ran out",
      "@petr — not delivered: no confirmed contact at the gateway",
      "@petr — not delivered: the gateway was deleted before the call was sent",
      "@petr — not delivered: the gateway was Broken when the call came due",
    ]);
    // A Page that wrote in no Destination with Account links, as an outgoing webhook, names no messenger.
    for (const types of [[], ["webhook"]] as const) {
      expect(
        personText(i18n.t, "en", runPerson(PETR, "not_delivered", "no_account_link"), types),
      ).toBe("@petr — not delivered: no linked account");
    }
    await i18n.changeLanguage("ru");
    expect(texts()).toEqual([
      "@petr — не доставлено: нет привязки к Mattermost",
      "@petr — не доставлено: в местах доставки цепочки нет корневого сообщения",
      "@petr — не доставлено: ни один ответ в треде не дошёл",
      "@petr — не доставлено: шлюз отказал в звонке",
      "@petr — не доставлено: шлюз ответил то, что Muster не может разобрать",
      "@petr — не доставлено: шлюз отвечал ошибками, пока не кончились повторы",
      "@petr — не доставлено: нет подтверждённого контакта у шлюза",
      "@petr — не доставлено: шлюз удалили до отправки звонка",
      "@petr — не доставлено: шлюз был в состоянии Broken, когда подошло время звонка",
    ]);
  });

  test("show what a later version adds as it is, and never an empty reason", async () => {
    api.runs = [
      run({
        state: "stopped",
        stopped_by: {
          // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- a command a later version adds
          command: "pause" as unknown as "snooze",
          actor: null,
          destination: null,
        },
        steps: [
          runStep(1, {
            pages: [
              // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- a kind a later version adds
              runPage({ kind: "sms" as unknown as "call" }),
            ],
          }),
          runStep(2, { outcome: "skipped", reason: null }),
          runStep(3, {
            kind: "page_people",
            pages: [
              runPage({
                people: [
                  runPerson(SERGEY, "delivered"),
                  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- a reason a later version adds
                  runPerson(PETR, "not_delivered", "left_out" as unknown as "not_delivered"),
                  runPerson(OLGA, "not_delivered"),
                ],
              }),
            ],
          }),
        ],
      }),
    ];
    await renderRuns();
    await hasText(page.getByTestId("run-page").first(), "sms");
    await vi.waitFor(() =>
      expect(personTexts()).toEqual([
        "@sergey — delivered",
        "@petr — not delivered: left_out",
        "@olga — not delivered",
      ]),
    );
    await hasText(page.getByTestId("run-step-skipped"), "Step 2 skipped");
    expect(document.querySelector('[data-testid="run-step-skipped"]')?.textContent).toBe(
      "Step 2 skipped",
    );
    await hasText(page.getByTestId("run-end"), "pause");
    await hasText(
      page.getByTestId("chain-runs"),
      "Each run keeps the steps the chain had when it started, so a skipped step reads as it was then.",
    );
  });

  test("list the messengers in the reader's language, each once", () => {
    expect(messengersText(i18n.t, "en", ["mattermost", "slack", "telegram"])).toBe(
      "Mattermost, Slack, or Telegram",
    );
    expect(messengersText(i18n.t, "en", ["bridge", "bridge", "webhook"])).toBe("Bridge");
    expect(messengersText(i18n.t, "ru", ["mattermost", "telegram"])).toBe(
      "Mattermost или Telegram",
    );
    expect(messengersText(i18n.t, "en", undefined)).toBeUndefined();
    // A language Intl does not know falls back to a plain list.
    expect(messengersText(i18n.t, "not a language!", ["mattermost", "telegram"])).toBe(
      "Mattermost, Telegram",
    );
  });

  test("say that no Alert Group has run", async () => {
    await renderRuns();
    await hasText(
      page.getByTestId("chain-runs-empty"),
      "No Alert Group has run through this chain yet.",
    );
  });

  test("a failed read shows the problem", async () => {
    api.respond = (call) =>
      call.url.includes("/runs")
        ? reply(500, { type: "about:blank", title: "x", status: 500 })
        : undefined;
    await renderRuns();
    await expect.element(page.getByRole("alert")).toBeVisible();
  });
});
