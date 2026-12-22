// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The timeline of a play of Escalation chains in a real browser (C-42.FR-8, C-42.AC-6, AC-7): what it was played from
// and how many moments it has, then the moments one under the other, "+N min" with the time in the person's time zone,
// each entry after its chain and step — the Page of the On-call with its Schedule, normally, in the Threads of every
// Destination of the chain, the action of a person's Notification rule, "would call @ivan through Phone gateway", a
// step skipped outside Working hours and for a gap in the Schedule, "Page not delivered" with its reason at the end of
// the Page's line, as C-42 scenario 5 writes it, or on a line of its own after a later Mention —, and at the end "the
// chains have run out: Unclaimed". A repeating chain folds its passes after the first into one line with
// their count and, repeating without end, says so. In English and Russian, with the Russian plurals.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, test } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import type { ChainPlay, Session } from "../api/gen/model";
import i18n from "../i18n";
import { SESSION_QUERY_KEY, type SessionRead } from "../lib/api";
import {
  PAYMENTS_CHAIN,
  chainPlay,
  person,
  playEntry,
  playMoment,
  playTarget,
  scenarioPlay,
  INFRA_CRITICAL,
} from "../test/fixtures/chain-play";
import { ChainPlayTimeline } from "./chain-play-timeline";
import { EXAMPLE } from "./test-source-picker";

function providers(children: ReactNode) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const read: SessionRead = {
    session: {
      state: "active",
      // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- the timeline reads only the time zone
      user: { id: "SR0000000000AA", name: "Admin", time_zone: "Europe/Berlin" } as Session["user"],
      csrf_token: "csrf",
      expires_at: "2026-12-12T12:00:00Z",
      idle_expires_at: "2026-12-12T12:00:00Z",
      docs_version: "latest",
      method: "local",
      permissions: ["destinations:read", "destinations:test"],
    },
    ended: false,
  };
  queryClient.setQueryData(SESSION_QUERY_KEY, read);
  return (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    </I18nextProvider>
  );
}

function show(play: ChainPlay) {
  return render(
    providers(
      <ChainPlayTimeline play={play} source={EXAMPLE} level="critical" type="mattermost" />,
    ),
  );
}

/** The text of each moment: its heading, then its lines. */
function moments(): string[][] {
  return Array.from(
    document.querySelectorAll(
      '[data-testid="chain-play-moment"], [data-testid="chain-play-unclaimed"]',
    ),
  ).map((m) => [
    m.querySelector("p")?.textContent ?? "",
    ...Array.from(
      m.querySelectorAll(
        '[data-testid="chain-play-entry"], [data-testid="chain-play-unclaimed-text"]',
      ),
    ).map((e) => e.textContent ?? ""),
  ]);
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  await i18n.changeLanguage("en");
});

describe("the timeline", () => {
  test("distinguishes a direct message the chain would retry from a skipped one", async () => {
    const direct = {
      person: person("anna"),
      action: "direct_message",
      messenger: "telegram",
    } as const;
    await show(
      chainPlay({
        moments: [
          playMoment(0, [
            playEntry("direct_message", { ...direct, direct_unreachable_reason: "bot_blocked" }),
            playEntry("skipped", { ...direct, reason: "connection_deleted" }),
          ]),
        ],
      }),
    );
    const entries = page.getByTestId("chain-play-entry");
    await expect
      .element(entries.first())
      .toHaveTextContent(
        "devops · Step 1 · would send a direct message to @anna in Telegram (earlier refusal: the bot is blocked)",
      );
    await expect
      .element(entries.nth(1))
      .toHaveTextContent("devops · Step 1 · skipped: @anna: the Connection was deleted");
    await i18n.changeLanguage("ru");
    await expect
      .element(entries.first())
      .toHaveTextContent(
        "devops · Шаг 1 · отправит личное сообщение @anna в Telegram (предыдущий отказ: бот заблокирован)",
      );
  });
  test("shows C-42 scenario 5 from Saturday 03:00 as moments one under the other, ending Unclaimed", async () => {
    await show(scenarioPlay());
    await expect
      .element(page.getByTestId("chain-play-played"))
      .toHaveTextContent(
        "Played: Example · Severity level: critical · Start: Sat, Dec 12, 03:00 · 3 moments",
      );
    expect(moments()).toEqual([
      [
        "+0 min · Sat 03:00",
        "devops · Step 1 · would Page @ivan (On-call of devops, Main) normally in the Threads of infra-critical and infra-notice",
        "payments · Step 1 · skipped: only during Working hours",
      ],
      [
        "+10 min · Sat 03:10",
        "devops · Step 3 · would call @ivan through Phone gateway by their important Notification rule",
        "payments · Step 3 · would Page @petr importantly in the Threads of infra-critical: Page not delivered, @petr has no linked Mattermost account",
      ],
      [
        "+15 min · Sat 03:15",
        "payments · Step 3 · would mention @petr by their important Notification rule in the Threads of infra-critical",
        "payments · Step 3 · Page not delivered: @petr has no linked Mattermost account",
      ],
      ["+25 min · Sat 03:25", "the chains have run out: Unclaimed"],
    ]);
    // The kinds are told apart for the eye: skips muted, a Page not delivered in the colour of errors — at the end of
    // the Page's line, or on a line of its own after a later Mention.
    const entries = page.getByTestId("chain-play-entry");
    await expect.element(entries.nth(1)).toHaveAttribute("data-kind", "skipped");
    await expect.element(entries.nth(1)).toHaveClass(/text-muted-foreground/);
    await expect.element(entries.nth(3)).toHaveAttribute("data-kind", "page");
    await expect.element(entries.nth(3)).not.toHaveClass(/text-destructive/);
    const folded = entries.nth(3).getByTestId("chain-play-not-delivered");
    await expect.element(folded).toHaveClass(/text-destructive/);
    expect(folded.element().textContent).toBe(
      "Page not delivered, @petr has no linked Mattermost account",
    );
    expect(document.querySelectorAll('[data-testid="chain-play-not-delivered"]')).toHaveLength(1);
    await expect.element(entries.nth(5)).toHaveAttribute("data-kind", "not_reached");
    await expect.element(entries.nth(5)).toHaveClass(/text-destructive/);
    await expect.element(page.getByTestId("chain-play-without-end")).not.toBeInTheDocument();
  });

  test("shows a skip for a gap in the Schedule and the passes of a repeat folded, and a chain without end", async () => {
    await show(
      chainPlay({
        repeats_without_end: true,
        unclaimed_at: "2026-12-14T21:00:00.000Z",
        moments: [
          playMoment(0, [playEntry("skipped", { reason: "schedule_gap" })]),
          playMoment(10, [
            playEntry("page", {
              chain: PAYMENTS_CHAIN,
              step: 2,
              importance: "normal",
              target: playTarget({ people: [person("petr")] }),
              destinations: [INFRA_CRITICAL],
            }),
            playEntry("repeats", { chain: PAYMENTS_CHAIN, step: 4, count: 401 }),
          ]),
        ],
      }),
    );
    await expect
      .element(page.getByTestId("chain-play-without-end"))
      .toHaveTextContent(
        "A chain repeats without end: a run would stop it at its limit of 4,020 steps.",
      );
    expect(moments()).toEqual([
      ["+0 min · Sat 03:00", "devops · Step 1 · skipped: a gap in the Schedule"],
      [
        "+10 min · Sat 03:10",
        "payments · Step 2 · would Page @petr normally in the Threads of infra-critical",
        "payments · Step 4 · repeats: 401 more passes after the first, folded into this line",
      ],
      ["+67 h · Mon 22:00", "the limit of 4,020 steps of a run ends the chains: Unclaimed"],
    ]);
  });

  test("reads in Russian, with the plurals of moments and passes", async () => {
    await i18n.changeLanguage("ru");
    const screen = await show(scenarioPlay());
    await expect
      .element(page.getByTestId("chain-play-played"))
      .toHaveTextContent(
        "Проиграно: Пример · уровень важности: critical · начало: сб, 12 дек., 03:00 · 3 момента",
      );
    expect(moments().slice(0, 2)).toEqual([
      [
        "+0 мин · сб 03:00",
        "devops · Шаг 1 · вызвал бы @ivan (дежурный команды devops, Main) обычно в тредах infra-critical и infra-notice",
        "payments · Шаг 1 · пропущен: только в рабочее время",
      ],
      [
        "+10 мин · сб 03:10",
        "devops · Шаг 3 · позвонил бы @ivan через Phone gateway по важному правилу уведомлений",
        "payments · Шаг 3 · вызвал бы @petr важно в тредах infra-critical: Призыв не доставлен, у @petr нет привязки к Mattermost",
      ],
    ]);
    expect(page.getByTestId("chain-play-not-delivered").element().textContent).toBe(
      "Призыв не доставлен, у @petr нет привязки к Mattermost",
    );
    expect(moments().at(-1)).toEqual([
      "+25 мин · сб 03:25",
      "цепочки закончились: не взята в работу",
    ]);
    await screen.unmount();

    await show(
      chainPlay({
        moments: [
          playMoment(0, [playEntry("repeats", { step: 4, count: 5 })]),
          playMoment(5, [playEntry("repeats", { step: 6, count: 2 })]),
        ],
      }),
    );
    await expect
      .element(page.getByTestId("chain-play-played"))
      .toHaveTextContent(
        "Проиграно: Пример · уровень важности: critical · начало: сб, 12 дек., 03:00 · 2 момента",
      );
    expect(moments().map((m) => m[1])).toEqual([
      "devops · Шаг 4 · повторяет: ещё 5 проходов после первого, свёрнуты в эту строку",
      "devops · Шаг 6 · повторяет: ещё 2 прохода после первого, свёрнуты в эту строку",
      "цепочка закончилась: не взята в работу",
    ]);
  });

  test("says that nothing would happen when no chain was played", async () => {
    await show(chainPlay({ unclaimed_at: null }));
    await expect
      .element(page.getByTestId("chain-play-empty"))
      .toHaveTextContent("Nothing would happen: no chain was played.");
    await expect
      .element(page.getByTestId("chain-play-played"))
      .toHaveTextContent(
        "Played: Example · Severity level: critical · Start: Sat, Dec 12, 03:00 · 0 moments",
      );
  });
});
