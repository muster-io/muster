// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { expect, test } from "vitest";
import type { PageNotDeliveredReason } from "../api/gen/model";
import i18n from "../i18n";
import { directPageText, directReason, skipText } from "./page-words";

test("every direct message failure and the three skips have words in both languages", () => {
  const en = i18n.getFixedT("en");
  const ru = i18n.getFixedT("ru");
  for (const [reason, english, russian] of [
    ["account_link_deleted", "the account link was deleted", "привязка аккаунта удалена"],
    ["connection_deleted", "the Connection was deleted", "подключение удалено"],
    ["direct_messages_disabled", "direct messages are turned off", "личные сообщения выключены"],
  ] as const) {
    expect(skipText(en, reason, undefined)).toBe(english);
    expect(skipText(ru, reason, undefined)).toBe(russian);
    expect(directReason(en, reason)).toBe(english);
    expect(directReason(ru, reason)).toBe(russian);
  }
  for (const [reason, english, russian] of [
    [
      "no_account_link",
      "no account that can receive it",
      "нет аккаунта, который может его получить",
    ],
    ["bot_blocked", "the bot is blocked in Telegram", "бот заблокирован в Telegram"],
    [
      "account_unavailable",
      "the account is unavailable in Telegram",
      "аккаунт в Telegram недоступен",
    ],
    [
      "direct_messages_not_accepted",
      "Telegram does not accept direct messages from the bot",
      "Telegram не принимает личные сообщения от бота",
    ],
    ["direct_refused", "the messenger refused it", "мессенджер отказал"],
    [
      "direct_unknown",
      "the messenger's answer was not understood",
      "ответ мессенджера не распознан",
    ],
    ["direct_budget_used", "it kept failing", "не удавалось отправить"],
  ] as const) {
    expect(directReason(en, reason, "Telegram")).toBe(english);
    expect(directReason(ru, reason, "Telegram")).toBe(russian);
  }
  // oxlint-disable-next-line typescript/no-unsafe-type-assertion -- a reason from a later server
  expect(directReason(en, "new_reason" as NonNullable<PageNotDeliveredReason>)).toBe("new_reason");
});

test("a stop is not pending, even when the recipient was deleted", () => {
  const users = [{ id: "SR0000000ANNA", name: "Anna", deactivated: true }];
  expect(directPageText(i18n.getFixedT("en"), users, null, "not_delivered", null)).toBe(
    "Direct message to Anna (deactivated): not made",
  );
});
