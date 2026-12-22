// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The words of the Escalation chains of the Destination test (C-42.FR-7, FR-8): an offer with its origin and the
// Destinations of its Pages, the play of one offer, "+N min", the start chosen on the wall clock of the person's time
// zone as the instant the API takes, every kind of entry and every reason in English and Russian, a Page's line with
// the first Mention of the rules of the people it names and those it would not reach folded in, as C-42 scenario 5
// writes it, the passes of a repeat folded with the Russian plural of their count, a step all of whose people are
// skipped, the moment of
// Unclaimed placed by its time and the step limit of a chain that repeats without end, and the problems of a refused
// play.

import { afterEach, describe, expect, test } from "vitest";

import { ChainPlayReason, type UserRef } from "../api/gen/model";
import i18n from "../i18n";
import {
  GATEWAY,
  INFRA_CRITICAL,
  PAYMENTS_CHAIN,
  PAYMENTS_TEAM,
  START,
  chainOffer,
  chainPlay,
  onCallOfMain,
  person,
  playEntry,
  playMoment,
  playTarget,
  scenarioPlay,
} from "../test/fixtures/chain-play";
import { ApiError } from "./api";
import {
  entryLine,
  isChainChanged,
  isOffersSourceGone,
  lineText,
  offerDestinationsText,
  offerKey,
  offerText,
  offsetText,
  playChoice,
  playProblemText,
  skipReasonText,
  startFromLocal,
  startText,
  timelineRows,
  unclaimedText,
} from "./chain-play";

const t = i18n.t.bind(i18n);

afterEach(async () => {
  await i18n.changeLanguage("en");
});

type EntryKind = Parameters<typeof playEntry>[0];
type EntryFields = Parameters<typeof playEntry>[1];

/** An entry of the kind as the timeline writes it, in the language shown. */
function line(overrides: EntryFields, kind: EntryKind): string {
  return entryLine(t, i18n.resolvedLanguage ?? "en", playEntry(kind, overrides), "mattermost");
}

function words(kind: EntryKind, overrides: EntryFields): string {
  return line(overrides, kind);
}

/** A Mention of the person's normal rule in infra-critical, at step 1 of devops unless the test says otherwise. */
function mention(who: UserRef, fields: EntryFields = {}) {
  return playEntry("rule_action", {
    person: who,
    action: "mention",
    importance: "normal",
    destinations: [INFRA_CRITICAL],
    ...fields,
  });
}

/** A person a Page of step 1 of devops would not reach, unless the test says otherwise. */
function notReached(who: UserRef, reason: ChainPlayReason, fields: EntryFields = {}) {
  return playEntry("not_reached", { person: who, reason, ...fields });
}

/** The lines of each row as the timeline writes them, with "+N min" first. */
function rowsText(play: ReturnType<typeof chainPlay>, language = "en"): string[][] {
  return timelineRows(play).map((row) =>
    row.kind === "moment"
      ? [offsetText(t, row.offset), ...row.lines.map((l) => lineText(t, language, l, "mattermost"))]
      : [offsetText(t, row.offset), unclaimedText(t, language, play)],
  );
}

describe("the offers", () => {
  test("name the chain, its origin and the Destinations of its Pages, and play from their origin", async () => {
    const devops = chainOffer();
    const payments = chainOffer({
      chain: PAYMENTS_CHAIN,
      origin: PAYMENTS_TEAM,
      destinations: [INFRA_CRITICAL],
    });
    expect(offerText(t, devops)).toBe("devops · Route Infrastructure");
    expect(offerText(t, payments)).toBe("payments · Team payments");
    expect(offerDestinationsText(t, "en", devops)).toBe(
      "Pages in the Threads of infra-critical and infra-notice",
    );
    expect(playChoice(devops)).toEqual({ chain_id: "EC00000000DEV1", route_id: "RT0000000INFRA" });
    expect(playChoice(payments)).toEqual({ chain_id: "EC00000000PAY1", team_id: "TM00000000PAY1" });
    // A chain that two Routes name is offered from each.
    expect(offerKey(devops)).not.toBe(
      offerKey(chainOffer({ origin: { kind: "route", id: "RT00000000SRCH", name: "Search" } })),
    );
    await i18n.changeLanguage("ru");
    expect(offerText(t, devops)).toBe("devops · маршрут Infrastructure");
    expect(offerText(t, payments)).toBe("payments · команда payments");
    expect(offerDestinationsText(t, "ru", devops)).toBe(
      "Вызывает в тредах infra-critical и infra-notice",
    );
  });
});

describe("the start", () => {
  test("is a date and time on the wall clock of the person's time zone", () => {
    // Saturday 03:00 in Berlin is 02:00 UTC in winter.
    expect(startFromLocal("2026-12-12T03:00", "Europe/Berlin")).toBe(START);
    expect(startFromLocal("2026-12-12T03:00", "UTC")).toBe("2026-12-12T03:00:00.000Z");
    // An hour the clocks skip, and a value that is no time, name no start.
    expect(startFromLocal("2026-03-29T02:30", "Europe/Berlin")).toBeNull();
    expect(startFromLocal("", "Europe/Berlin")).toBeNull();
    expect(startText(START, "Europe/Berlin", "en")).toBe("Sat, Dec 12, 03:00");
  });

  test('"+N min" from the start, in whole minutes', async () => {
    expect([0, 600, 1500, 3600, 3900].map((s) => offsetText(t, s))).toEqual([
      "+0 min",
      "+10 min",
      "+25 min",
      "+1 h",
      "+1 h 5 min",
    ]);
    await i18n.changeLanguage("ru");
    expect([600, 3900].map((s) => offsetText(t, s))).toEqual(["+10 мин", "+1 ч 5 мин"]);
  });
});

describe("the timeline", () => {
  test("writes C-42 scenario 5 from Saturday 03:00, Unclaimed at the end of the chains", async () => {
    // As the scenario writes it: one line for each Page, whose first Mention of the rule is the Page's own, and the
    // person it would not reach at its end; petr's later Mention, not delivered either, has lines of its own.
    expect(rowsText(scenarioPlay())).toEqual([
      [
        "+0 min",
        "devops · Step 1 · would Page @ivan (On-call of devops, Main) normally in the Threads of infra-critical and infra-notice",
        "payments · Step 1 · skipped: only during Working hours",
      ],
      [
        "+10 min",
        "devops · Step 3 · would call @ivan through Phone gateway by their important Notification rule",
        "payments · Step 3 · would Page @petr importantly in the Threads of infra-critical: Page not delivered, @petr has no linked Mattermost account",
      ],
      [
        "+15 min",
        "payments · Step 3 · would mention @petr by their important Notification rule in the Threads of infra-critical",
        "payments · Step 3 · Page not delivered: @petr has no linked Mattermost account",
      ],
      ["+25 min", "the chains have run out: Unclaimed"],
    ]);
    await i18n.changeLanguage("ru");
    expect(rowsText(scenarioPlay(), "ru").slice(0, 2)).toEqual([
      [
        "+0 мин",
        "devops · Шаг 1 · вызвал бы @ivan (дежурный команды devops, Main) обычно в тредах infra-critical и infra-notice",
        "payments · Шаг 1 · пропущен: только в рабочее время",
      ],
      [
        "+10 мин",
        "devops · Шаг 3 · позвонил бы @ivan через Phone gateway по важному правилу уведомлений",
        "payments · Шаг 3 · вызвал бы @petr важно в тредах infra-critical: Призыв не доставлен, у @petr нет привязки к Mattermost",
      ],
    ]);
    expect(unclaimedText(t, "ru", scenarioPlay())).toBe("цепочки закончились: не взята в работу");
  });

  test("folds into a Page the first Mention of each person it names and those it would not reach, and nothing else", async () => {
    const ivan = person("ivan");
    const petr = person("petr");
    const olga = person("olga");
    const play = chainPlay({
      moments: [
        playMoment(0, [
          playEntry("page", {
            importance: "normal",
            target: playTarget({ people: [ivan, petr] }),
            destinations: [INFRA_CRITICAL],
          }),
          mention(ivan),
          mention(petr),
          notReached(ivan, "no_root_message"),
          notReached(petr, "no_account_link"),
          // A second Mention of the same rule at once is a Mention of its own.
          mention(petr),
          // A call of a rule at once is no Mention of the Page.
          playEntry("call", {
            person: ivan,
            action: "call",
            gateway: GATEWAY,
            importance: "normal",
          }),
          // A person the Page does not name, and a Mention of another step, are not the Page's.
          mention(olga),
          mention(ivan, { step: 2 }),
          // Not directly after the Page: a line of its own.
          notReached(petr, "not_delivered"),
        ]),
      ],
    });
    expect(rowsText(play)[0]).toEqual([
      "+0 min",
      "devops · Step 1 · would Page @ivan and @petr normally in the Threads of infra-critical: Page not delivered to @ivan, no Root message in the chain's Destinations; Page not delivered, @petr has no linked Mattermost account",
      "devops · Step 1 · would mention @petr by their normal Notification rule in the Threads of infra-critical",
      "devops · Step 1 · would call @ivan through Phone gateway by their normal Notification rule",
      "devops · Step 1 · would mention @olga by their normal Notification rule in the Threads of infra-critical",
      "devops · Step 2 · would mention @ivan by their normal Notification rule in the Threads of infra-critical",
      "devops · Step 1 · Page not delivered to @petr: no Thread reply would reach them",
    ]);
    // A Page of everyone in the chat names nobody, so it takes no Mention of a rule, and a person it does not name that
    // it would not reach stands on a line of its own, as does one of another chain right after a Page.
    const others = chainPlay({
      moments: [
        playMoment(0, [
          playEntry("page", {
            target: playTarget({ kind: "everyone", everyone: "here" }),
            destinations: [INFRA_CRITICAL],
          }),
          notReached(petr, "no_account_link"),
          mention(ivan),
        ]),
        playMoment(5, [
          playEntry("page", {
            importance: "normal",
            target: playTarget({ people: [ivan] }),
            destinations: [INFRA_CRITICAL],
          }),
          notReached(ivan, "no_account_link", { chain: PAYMENTS_CHAIN }),
        ]),
      ],
    });
    expect(rowsText(others).slice(0, 2)).toEqual([
      [
        "+0 min",
        "devops · Step 1 · would Page everyone in the chat (@here) in the Threads of infra-critical",
        "devops · Step 1 · Page not delivered: @petr has no linked Mattermost account",
        "devops · Step 1 · would mention @ivan by their normal Notification rule in the Threads of infra-critical",
      ],
      [
        "+5 min",
        "devops · Step 1 · would Page @ivan normally in the Threads of infra-critical",
        "payments · Step 1 · Page not delivered: @ivan has no linked Mattermost account",
      ],
    ]);
    await i18n.changeLanguage("ru");
    expect(rowsText(play, "ru")[0]?.[1]).toBe(
      "devops · Шаг 1 · вызвал бы @ivan и @petr обычно в тредах infra-critical: Призыв не доставлен @ivan, в местах доставки цепочки нет корневого сообщения; Призыв не доставлен, у @petr нет привязки к Mattermost",
    );
  });

  test("a call for one person does not separate the next person's first Mention from the Page", () => {
    const ivan = person("ivan");
    const petr = person("petr");
    const play = chainPlay({
      moments: [
        playMoment(0, [
          playEntry("page", {
            importance: "normal",
            target: playTarget({ people: [ivan, petr] }),
            destinations: [INFRA_CRITICAL],
          }),
          mention(ivan),
          playEntry("call", {
            person: ivan,
            action: "call",
            gateway: GATEWAY,
            importance: "normal",
          }),
          mention(petr),
          notReached(petr, "no_account_link"),
        ]),
      ],
    });
    expect(rowsText(play)[0]).toEqual([
      "+0 min",
      "devops · Step 1 · would Page @ivan and @petr normally in the Threads of infra-critical: Page not delivered, @petr has no linked Mattermost account",
      "devops · Step 1 · would call @ivan through Phone gateway by their normal Notification rule",
    ]);
  });

  test("places Unclaimed by its time, before the actions of a rule that come after it", () => {
    const play = chainPlay({
      moments: [
        playMoment(0, [playEntry("page", { target: onCallOfMain(), importance: "normal" })]),
        playMoment(30, [playEntry("rule_action", { person: person("ivan"), action: "mention" })]),
      ],
    });
    expect(timelineRows(play).map((r) => [r.kind, r.offset])).toEqual([
      ["moment", 0],
      ["unclaimed", 1500],
      ["moment", 1800],
    ]);
    // One chain: "the chain has run out".
    expect(unclaimedText(t, "en", play)).toBe("the chain has run out: Unclaimed");
    // No chain played: no Unclaimed.
    expect(timelineRows(chainPlay({ unclaimed_at: null }))).toEqual([]);
  });

  test("says each kind of entry: whom a step Pages, calls, the webhook and the folded repeats", async () => {
    expect(
      line(
        {
          target: playTarget({ people: [person("ivan"), person("petr")] }),
          importance: "important",
          destinations: [INFRA_CRITICAL],
        },
        "page",
      ),
    ).toBe(
      "devops · Step 1 · would Page @ivan and @petr importantly in the Threads of infra-critical",
    );
    expect(
      line(
        {
          target: playTarget({
            kind: "team",
            team: { id: "TM00000000PAY1", name: "payments", slug: "payments", deleted: false },
          }),
          destinations: [INFRA_CRITICAL],
        },
        "page",
      ),
    ).toBe("devops · Step 1 · would Page the Team payments in the Threads of infra-critical");
    expect(
      line(
        {
          target: playTarget({ kind: "everyone", everyone: "here" }),
          destinations: [INFRA_CRITICAL],
        },
        "page",
      ),
    ).toBe(
      "devops · Step 1 · would Page everyone in the chat (@here) in the Threads of infra-critical",
    );
    // A call step's own call of the On-call names the role, and a rule's names the rule.
    expect(
      line({ step: 2, target: onCallOfMain(), person: person("ivan"), gateway: GATEWAY }, "call"),
    ).toBe("devops · Step 2 · would call @ivan (On-call of devops, Main) through Phone gateway");
    expect(
      line(
        { step: 4, destinations: [{ id: "DS00000000HOOK", name: "ops-bot", type: "webhook" }] },
        "webhook",
      ),
    ).toBe("devops · Step 4 · would send escalation_webhook to ops-bot");
    expect(line({ step: 5, count: 1 }, "repeats")).toBe(
      "devops · Step 5 · repeats: 1 more pass after the first, folded into this line",
    );
    expect(line({ step: 5, count: 3 }, "repeats")).toBe(
      "devops · Step 5 · repeats: 3 more passes after the first, folded into this line",
    );
    await i18n.changeLanguage("ru");
    expect([1, 3, 5, 21].map((count) => line({ step: 5, count }, "repeats"))).toEqual([
      "devops · Шаг 5 · повторяет: ещё 1 проход после первого, свёрнут в эту строку",
      "devops · Шаг 5 · повторяет: ещё 3 прохода после первого, свёрнуты в эту строку",
      "devops · Шаг 5 · повторяет: ещё 5 проходов после первого, свёрнуты в эту строку",
      "devops · Шаг 5 · повторяет: ещё 21 проход после первого, свёрнут в эту строку",
    ]);
    expect(
      line(
        {
          target: playTarget({ kind: "everyone", everyone: "channel" }),
          destinations: [INFRA_CRITICAL],
        },
        "page",
      ),
    ).toBe("devops · Шаг 1 · вызвал бы всех в чате (@channel) в тредах infra-critical");
  });

  test("says why a step or a person is skipped, and a person a Page would not reach", async () => {
    expect(words("skipped", { reason: "schedule_gap" })).toBe(
      "devops · Step 1 · skipped: a gap in the Schedule",
    );
    expect(words("skipped", { reason: "viewer", person: person("olga") })).toBe(
      "devops · Step 1 · skipped: @olga is a Viewer",
    );
    expect(words("skipped", { reason: "disabled", person: person("dora") })).toBe(
      "devops · Step 1 · skipped: @dora is disabled",
    );
    expect(
      words("skipped", {
        step: 4,
        reason: "no_confirmed_contact",
        person: person("petr"),
        gateway: GATEWAY,
      }),
    ).toBe("devops · Step 4 · skipped: @petr has no confirmed contact at Phone gateway");
    expect(
      words("skipped", {
        step: 3,
        importance: "important",
        reason: "gateway_deleted",
        person: person("ivan"),
        action: "call",
      }),
    ).toBe(
      "devops · Step 3 · skipped the call by their important Notification rule: the gateway that would call @ivan is gone",
    );
    expect(words("not_reached", { reason: "no_root_message", person: person("petr") })).toBe(
      "devops · Step 1 · Page not delivered to @petr: no Root message in the chain's Destinations",
    );
    expect(words("not_reached", { reason: "not_delivered", person: person("petr") })).toBe(
      "devops · Step 1 · Page not delivered to @petr: no Thread reply would reach them",
    );
    await i18n.changeLanguage("ru");
    expect(words("skipped", { reason: "outside_working_hours" })).toBe(
      "devops · Шаг 1 · пропущен: только в рабочее время",
    );
    expect(words("skipped", { reason: "viewer", person: person("olga") })).toBe(
      "devops · Шаг 1 · пропущен: @olga — Наблюдатель",
    );
  });

  test("renders direct messages and each reason for skipping one in English and Russian", async () => {
    const direct = {
      person: person("ivan"),
      messenger: "telegram",
      action: "direct_message",
    } as const;
    expect(
      words("skipped", { ...direct, messenger: "bridge", reason: "no_account_link" }),
    ).toContain("no account that can receive it");
    expect(words("skipped", { ...direct, action: "mention", reason: "no_account_link" })).toContain(
      "no linked account",
    );
    const entries = () => [
      words("direct_message", direct),
      words("direct_message", { ...direct, direct_unreachable_reason: "bot_blocked" }),
      ...(
        [
          "account_link_deleted",
          "connection_deleted",
          "direct_messages_disabled",
          "no_account_link",
        ] as const
      ).map((reason) => words("skipped", { ...direct, reason })),
    ];
    expect(entries()).toEqual([
      "devops · Step 1 · would send a direct message to @ivan in Telegram",
      "devops · Step 1 · would send a direct message to @ivan in Telegram (earlier refusal: the bot is blocked)",
      "devops · Step 1 · skipped: @ivan: the Account link was removed",
      "devops · Step 1 · skipped: @ivan: the Connection was deleted",
      "devops · Step 1 · skipped: @ivan: the Organization turned off direct messages",
      "devops · Step 1 · skipped: @ivan: no account that can receive it",
    ]);
    await i18n.changeLanguage("ru");
    expect(entries()).toEqual([
      "devops · Шаг 1 · отправит личное сообщение @ivan в Telegram",
      "devops · Шаг 1 · отправит личное сообщение @ivan в Telegram (предыдущий отказ: бот заблокирован)",
      "devops · Шаг 1 · пропущен: @ivan: привязка аккаунта удалена",
      "devops · Шаг 1 · пропущен: @ivan: подключение удалено",
      "devops · Шаг 1 · пропущен: @ivan: личные сообщения отключены в организации",
      "devops · Шаг 1 · пропущен: @ivan: нет аккаунта, который может его получить",
    ]);
  });

  test("has words for every reason, in English and Russian, and shows a reason a later version adds as it is", async () => {
    const reasons = Object.values(ChainPlayReason);
    expect(reasons).toHaveLength(16);
    for (const language of ["en", "ru"]) {
      await i18n.changeLanguage(language);
      const texts = reasons.map((r) => skipReasonText(t, r));
      for (const text of texts) {
        expect(text).not.toMatch(/destinationTest|^$/);
      }
      expect(new Set(texts).size).toBe(reasons.length);
    }
    // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- a reason the client does not know yet
    expect(skipReasonText(t, "new_reason" as ChainPlayReason)).toBe("new_reason");
  });

  test("says before the skips of its people that a step Pages nobody when all of them are skipped", () => {
    const olga = playEntry("skipped", { step: 2, reason: "viewer", person: person("olga") });
    const dora = playEntry("skipped", { step: 2, reason: "disabled", person: person("dora") });
    const play = chainPlay({ moments: [playMoment(0, [olga, dora])] });
    expect(rowsText(play)[0]).toEqual([
      "+0 min",
      "devops · Step 2 · skipped: nobody it names may be Paged",
      "devops · Step 2 · skipped: @olga is a Viewer",
      "devops · Step 2 · skipped: @dora is disabled",
    ]);
    // One person skipped and another Paged: the step Pages someone.
    const some = chainPlay({
      moments: [
        playMoment(0, [
          olga,
          playEntry("page", {
            step: 2,
            importance: "normal",
            target: playTarget({ people: [person("ivan")] }),
            destinations: [INFRA_CRITICAL],
          }),
        ]),
      ],
    });
    expect(rowsText(some)[0]?.[1]).toBe("devops · Step 2 · skipped: @olga is a Viewer");
    // A skipped call of a person's rule is no skip of the step.
    const ruleCall = chainPlay({
      moments: [
        playMoment(0, [
          playEntry("skipped", {
            reason: "no_confirmed_contact",
            person: person("ivan"),
            action: "call",
            gateway: GATEWAY,
          }),
        ]),
      ],
    });
    expect(rowsText(ruleCall)[0]).toHaveLength(2);
  });

  test("says that a chain repeating without end stops at the step limit of a run", async () => {
    const play = chainPlay({
      repeats_without_end: true,
      moments: [playMoment(0, [playEntry("repeats", { step: 3, count: 4019 })])],
    });
    expect(unclaimedText(t, "en", play)).toBe(
      "the limit of 4,020 steps of a run ends the chains: Unclaimed",
    );
    await i18n.changeLanguage("ru");
    // Russian groups the digits with a no-break space.
    expect(unclaimedText(t, "ru", play)).toBe(
      "предел запуска в 4 020 шагов останавливает цепочки: не взята в работу",
    );
  });
});

function refused(status: number, errors: { pointer: string; code: string }[]): ApiError {
  return new ApiError(status, { title: "Refused", status, errors }, undefined);
}

describe("a refused play", () => {
  test("says what to do, and a chain that changed is known as such", async () => {
    expect(playProblemText(t, refused(422, [{ pointer: "/plays", code: "too_long" }]))).toBe(
      "More than 50 chains would be played: choose the chains to play.",
    );
    expect(
      playProblemText(t, refused(422, [{ pointer: "/plays/1/chain_id", code: "duplicate" }])),
    ).toBe(
      "A chain is chosen twice, from two Routes: an Alert Group runs it once, from one Route. Choose one of them.",
    );
    const changed = refused(422, [{ pointer: "/plays/0/chain_id", code: "unknown_id" }]);
    expect(isChainChanged(changed)).toBe(true);
    expect(playProblemText(t, changed)).toBe(
      "A chain has changed. Check your selection after the list refreshes.",
    );
    expect(playProblemText(t, refused(403, []))).toBe("You do not have permission to do this.");
    expect(
      isOffersSourceGone(
        refused(422, [{ pointer: "/query/source_alert_group_id", code: "unknown_id" }]),
      ),
    ).toBe(true);
    expect(isOffersSourceGone(changed)).toBe(false);
    await i18n.changeLanguage("ru");
    expect(playProblemText(t, refused(422, [{ pointer: "/plays", code: "too_long" }]))).toBe(
      "Цепочек для проигрывания больше 50: выберите, какие проиграть.",
    );
  });
});
