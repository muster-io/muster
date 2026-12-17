// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The step-by-step test's words and order (C-42.FR-1, FR-2, FR-4): the eight steps in order with their names and the
// text of "Next: {step}" in English and Russian, which step follows one that succeeded and that the last one ends the
// run, a failed step — not the bot's press — and a step tried again taking its place, whom a step would mention with
// each reason, and the notices of a run that ended, the expiry after an hour included.

import { afterEach, describe, expect, test } from "vitest";

import type { WouldMentionReason } from "../api/gen/model";
import i18n from "../i18n";
import { runRequest, stepResult, wouldMentionEntry } from "../test/fixtures/destination-test-run";
import {
  TEST_RUN_STEPS,
  nextStepLabel,
  pressPerson,
  runEndText,
  stepAfter,
  stepFailed,
  testRunStepName,
  withStep,
  wouldMentionLine,
  wouldMentionReasonText,
  wouldMentionText,
} from "./destination-test-run";

const t = i18n.t.bind(i18n);

afterEach(async () => {
  await i18n.changeLanguage("en");
});

describe("the steps", () => {
  test("go in their order with their names, in English and Russian", async () => {
    expect(TEST_RUN_STEPS).toEqual([
      "created",
      "new_alert",
      "acknowledge",
      "reminder",
      "takeover",
      "snooze",
      "resolve",
      "unresolve",
    ]);
    expect(TEST_RUN_STEPS.map((s) => testRunStepName(t, s))).toEqual([
      "Created",
      "New Alert",
      "Acknowledge",
      "Reminder",
      "Takeover",
      "Snooze",
      "Resolve",
      "Unresolve",
    ]);
    expect(nextStepLabel(t, "new_alert")).toBe("Next: New Alert");
    await i18n.changeLanguage("ru");
    expect(TEST_RUN_STEPS.map((s) => testRunStepName(t, s))).toEqual([
      "Создан",
      "Новый алерт",
      "Подтверждение",
      "Напоминание",
      "Перехват",
      "Откладывание",
      "Решение",
      "Возобновление",
    ]);
    expect(nextStepLabel(t, "new_alert")).toBe("Дальше: Новый алерт");
  });

  test("follow one another, and the last one has none after it", () => {
    expect(stepAfter("created")).toBe("new_alert");
    expect(stepAfter("acknowledge")).toBe("reminder");
    expect(stepAfter("resolve")).toBe("unresolve");
    expect(stepAfter("unresolve")).toBeNull();
  });

  test("fail by a request other than the bot's press", () => {
    expect(stepFailed(stepResult("created"))).toBe(false);
    const pressFailed = stepResult("created", {
      requests: [
        runRequest(),
        runRequest({ name: "press", error_class: "fatal", error_code: "press_not_reached" }),
      ],
    });
    expect(stepFailed(pressFailed)).toBe(false);
    const limited = stepResult("new_alert", {
      requests: [runRequest({ name: "update", error_class: "limited" })],
    });
    expect(stepFailed(limited)).toBe(true);
    const notSent = stepResult("reminder", {
      requests: [
        runRequest({
          name: "reply_in_thread",
          request: undefined,
          response_status: null,
          error: "No discussion group.",
        }),
      ],
    });
    expect(stepFailed(notSent)).toBe(false);
  });

  test("tried again take the failed step's place; another follows the steps made", () => {
    const created = stepResult("created");
    const failed = stepResult("new_alert", {
      requests: [runRequest({ name: "update", error_class: "transient" })],
    });
    const retried = stepResult("new_alert");
    expect(withStep([created], failed)).toEqual([created, failed]);
    expect(withStep([created, failed], retried)).toEqual([created, retried]);
    expect(withStep([created, retried], stepResult("acknowledge")).map((s) => s.name)).toEqual([
      "created",
      "new_alert",
      "acknowledge",
    ]);
  });
});

describe("whom a step would mention", () => {
  test("names each entry, those that mention nobody with their reason", async () => {
    const entries = [
      wouldMentionEntry({ kind: "group", name: "devops" }),
      wouldMentionEntry({ kind: "user", name: "olga", reason: "no_account_link" }),
    ];
    expect(wouldMentionLine(t, entries, "mattermost")).toBe(
      "@devops, olga (has no linked Mattermost account)",
    );
    expect(
      wouldMentionText(
        t,
        wouldMentionEntry({ kind: "on_call", name: "ivan", team: "devops" }),
        "mattermost",
      ),
    ).toBe("@ivan (On-call of devops)");
    expect(wouldMentionText(t, wouldMentionEntry({ kind: "owner", name: "admin" }), "slack")).toBe(
      "@admin (Owner)",
    );
    expect(
      wouldMentionText(
        t,
        wouldMentionEntry({
          kind: "previous_owner",
          name: "Example person",
          reason: "example_person",
        }),
        "mattermost",
      ),
    ).toBe("Example person (previous Owner, an example person of the test)");
    expect(
      wouldMentionText(t, wouldMentionEntry({ kind: "everyone", name: "here" }), "slack"),
    ).toBe("@here");
    expect(wouldMentionLine(t, [], "telegram")).toBe("nobody");

    await i18n.changeLanguage("ru");
    expect(wouldMentionLine(t, entries, "mattermost")).toBe(
      "@devops, olga (нет привязки к Mattermost)",
    );
    expect(
      wouldMentionText(
        t,
        wouldMentionEntry({ kind: "on_call", name: "ivan", team: "devops" }),
        "mattermost",
      ),
    ).toBe("@ivan (дежурный команды devops)");
    expect(wouldMentionLine(t, [], "telegram")).toBe("никого");
  });

  test("has a text for every reason, in English and Russian", async () => {
    const reasons: NonNullable<WouldMentionReason>[] = [
      "no_account_link",
      "deleted",
      "no_team_mention",
      "no_on_call",
      "no_teams",
      "example_person",
      "mention_unavailable",
      "not_in_discussion_group",
    ];
    expect(reasons.map((r) => wouldMentionReasonText(t, r, "telegram"))).toEqual([
      "has no linked Telegram account",
      "deleted",
      "the Team has no Team mention for this Connection",
      "nobody is on call now",
      "the source has no Teams",
      "an example person of the test",
      "this Connection cannot mention it now",
      "is not in the discussion group of the channel",
    ]);
    await i18n.changeLanguage("ru");
    expect(reasons.map((r) => wouldMentionReasonText(t, r, "telegram"))).toEqual([
      "нет привязки к Telegram",
      "удалён",
      "у команды нет упоминания для этого подключения",
      "сейчас никто не дежурит",
      "у источника нет команд",
      "человек из примера теста",
      "это подключение сейчас не может его упомянуть",
      "не состоит в группе обсуждения канала",
    ]);
  });

  test("writes a person who pressed with @, a name with spaces as it is", () => {
    expect(pressPerson("ivan")).toBe("@ivan");
    expect(pressPerson("Vera Petrova")).toBe("Vera Petrova");
  });
});

describe("a run that ended", () => {
  test("says why, and that its Test messages stay", async () => {
    expect(runEndText(t, "expired")).toBe(
      "The test ended after an hour without a step. Its Test messages stay in the Destination.",
    );
    expect(runEndText(t, "ended")).toBe(
      "The test is ended. Its Test messages stay in the Destination.",
    );
    expect(runEndText(t, "finished")).toBe(
      "Every step was made, so the test has ended. Its Test messages stay in the Destination.",
    );
    await i18n.changeLanguage("ru");
    expect(runEndText(t, "expired")).toBe(
      "Тест закончился: целый час не было ни одного шага. Его тестовые сообщения остаются в месте доставки.",
    );
  });
});
