// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Shared words for Pages and skips in the Timeline and "How it went" (C-32 and C-43).

import type { TFunction } from "i18next";

import type {
  ConnectionRef,
  DestinationType,
  EscalationRunPage,
  EscalationRunStep,
  NullableSeverityCondition,
  PageNotDeliveredReason,
  UserRef,
} from "../api/gen/model";
import { messengerName } from "./mention-entries";

export function nameOf(u: UserRef): string {
  return u.login !== undefined && u.login !== "" ? `@${u.login}` : u.name;
}

export function peopleOf(page: UndeliveredPage): string {
  return page.users.map(nameOf).join(", ");
}

/**
 * What the text of an undelivered Page reads: its kind, the people it names, its reason and the types of the
 * Destinations it wrote in.
 */
export type UndeliveredPage = Pick<
  EscalationRunPage,
  "kind" | "users" | "reason" | "destination_types"
>;

/**
 * Why a step was skipped, in words. The reason `severity` names the Severity condition the run's own copy of the step
 * had, which a change of the chain since leaves as it was.
 */
export function skipText(
  t: TFunction,
  reason: EscalationRunStep["reason"],
  condition: NullableSeverityCondition | undefined,
): string {
  switch (reason) {
    case "account_link_deleted":
    case "connection_deleted":
    case "direct_messages_disabled":
      return directReason(t, reason);
    case "outside_working_hours":
      return t("escalation.skip.outsideWorkingHours");
    case "severity":
      if (condition === "critical") {
        return t("escalation.skip.onlyCritical");
      }
      return condition === "below_critical"
        ? t("escalation.skip.onlyBelowCritical")
        : t("escalation.skip.severity");
    case "schedule_gap":
      return t("escalation.skip.scheduleGap");
    case "viewer":
      return t("escalation.skip.viewer");
    case "disabled":
      return t("escalation.skip.disabled");
    case "destination_deleted":
      return t("escalation.skip.destinationDeleted");
    case "webhook_events_required":
      return t("escalation.skip.webhookEventsRequired");
    case "no_mention_possible":
      return t("escalation.skip.noMentionPossible");
    case "gateway_deleted":
      return t("escalation.skip.gatewayDeleted");
    case "no_confirmed_contact":
      return t("escalation.skip.noConfirmedContact");
    default:
      // A reason a later version added shows as it is.
      return reason === null || reason === undefined ? t("escalation.skip.unknown") : reason;
  }
}

/**
 * The messengers of the Destinations a Page wrote its Thread replies in, as a list in the reader's language —
 * "Mattermost or Telegram" —, each once; undefined when it wrote in none that has Account links, as an outgoing webhook.
 */
export function messengersText(
  t: TFunction,
  language: string,
  types: readonly DestinationType[] | undefined,
): string | undefined {
  const names = [...new Set(types ?? [])]
    .filter((type) => type !== "webhook")
    .map((type) => messengerName(t, type));
  if (names.length === 0) {
    return undefined;
  }
  try {
    return new Intl.ListFormat(language, { type: "disjunction" }).format(names);
  } catch {
    return names.join(", ");
  }
}

/** A Page that was not delivered, with its reason: one reason for all the people it names. */
export function notDeliveredText(t: TFunction, language: string, page: UndeliveredPage): string {
  const people = peopleOf(page);
  const count = Math.max(1, page.users.length);
  switch (page.reason) {
    case "no_account_link": {
      const messenger = messengersText(t, language, page.destination_types);
      return messenger === undefined
        ? t("escalation.pages.noAccountLinkHere", { people, count })
        : t("escalation.pages.noAccountLink", { people, messenger, count });
    }
    case "no_root_message":
      return t("escalation.pages.noRootMessage");
    case "not_delivered":
      return t("escalation.pages.threadNotDelivered");
    case "call_refused":
      return t("escalation.pages.callRefused");
    case "call_unknown":
      return t("escalation.pages.callUnknown");
    case "call_budget_used":
      return t("escalation.pages.callBudgetUsed");
    case "no_confirmed_contact":
      return t("escalation.pages.noConfirmedContact", { people, count });
    case "gateway_deleted":
      return t("escalation.pages.gatewayDeleted");
    case "gateway_broken":
      return t("escalation.pages.gatewayBroken");
    case null:
    case undefined:
      return page.kind === "call"
        ? t("escalation.pages.callNotDelivered")
        : t("escalation.pages.severalReasons", { people });
    default:
      return t("escalation.pages.other", { reason: page.reason });
  }
}

/** Omit the messenger where the warning already names it. */
export function directReason(
  t: TFunction,
  reason: NonNullable<PageNotDeliveredReason>,
  messenger?: string,
): string {
  switch (reason) {
    case "no_account_link":
      return t("escalation.direct.noAccount");
    case "account_link_deleted":
      return t("escalation.direct.accountDeleted");
    case "connection_deleted":
      return t("escalation.direct.connectionDeleted");
    case "direct_messages_disabled":
      return t("escalation.direct.disabled");
    case "bot_blocked":
      return messenger
        ? t("escalation.direct.blockedIn", { messenger })
        : t("escalation.direct.blocked");
    case "account_unavailable":
      return messenger
        ? t("escalation.direct.unavailableIn", { messenger })
        : t("escalation.direct.unavailable");
    case "direct_messages_not_accepted":
      return messenger
        ? t("escalation.direct.notAcceptedIn", { messenger })
        : t("escalation.direct.notAccepted");
    case "direct_refused":
      return t("escalation.direct.refused");
    case "direct_unknown":
      return t("escalation.direct.unknown");
    case "direct_budget_used":
      return t("escalation.direct.budgetUsed");
    default:
      return reason;
  }
}

/** A Page that stopped before sending is not a failed attempt (C-43.FR-5). */
export function directPageText(
  t: TFunction,
  users: UserRef[],
  connection: ConnectionRef | null | undefined,
  outcome: EscalationRunPage["outcome"] | undefined,
  reason: PageNotDeliveredReason | undefined,
): string {
  const person = users
    .map((user) =>
      user.deactivated ? t("alertGroups.deactivated", { name: user.name }) : user.name,
    )
    .join(", ");
  const messenger = connection ? messengerName(t, connection.type) : undefined;
  const page = messenger
    ? t("escalation.direct.toIn", { person, messenger })
    : t("escalation.direct.to", { person });
  switch (outcome) {
    case "delivered":
      return t("escalation.direct.delivered", { page });
    case "pending":
      return t("escalation.direct.pending", { page });
    case "not_delivered":
      return reason
        ? t("escalation.direct.failed", { page, reason: directReason(t, reason, messenger) })
        : t("escalation.direct.notMade", { page });
    default:
      return page;
  }
}
