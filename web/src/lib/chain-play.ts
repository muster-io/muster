// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The Escalation chains of the Destination test (C-42.FR-7 to FR-9): the chains offered, each named with its origin —
// "devops · Route Infrastructure" — and the Destinations its Pages reach; the play of one offer; the start chosen on the
// wall clock of the person's time zone (C-09.FR-17) as the instant the API takes; and the timeline of a play as the page
// writes it, in either language from the structured entries: "+10 min", each entry after its chain and step number —
// "would Page @ivan (On-call of devops, Main) normally in the Threads of infra-critical and infra-notice", "would call
// @ivan through Phone gateway", "skipped: only during Working hours", "would send escalation_webhook to ops-bot", the
// passes of a repeat folded with their count — and the moment the Alert Group would become Unclaimed, placed by its
// time. As C-42 scenario 5 writes it, a Page is one line: the first Mention of the rule of a person it names, due at the
// same moment, is that Page's Mention and has no line of its own, and a person it would not reach is appended to it —
// "would Page @petr importantly in the Threads of infra-critical: Page not delivered, @petr has no linked Mattermost
// account"; a later Mention of the rule that would not reach them has "Page not delivered: …" on a line of its own. A
// step all of whose people are skipped has only their skips in the answer, so the timeline says before them that the
// step Pages nobody. Every reason code has words in English and Russian; a code that a later version adds is shown as
// it is.

import type { TFunction } from "i18next";

import type {
  ChainPlay,
  ChainPlayChoice,
  ChainPlayEntry,
  ChainPlayOffer,
  ChainPlayReason,
  ChainPlayTarget,
  DestinationType,
  PageImportance,
  UserRef,
} from "../api/gen/model";
import { isApiError, problemText } from "./api";
import { unreachable } from "./destination-test";
import { messengerName } from "./mention-entries";
import { directReason } from "./page-words";
import { fromLocalInput } from "./schedule-time";

/** The steps a run makes at most (`escalation.MaxStepsPerRun`), where a chain that repeats without end stops. */
export const MAX_STEPS_PER_RUN = 4020;

/** The key of an offer: its chain from its origin, since a chain that two Routes name is offered from each. */
export function offerKey(offer: ChainPlayOffer): string {
  return `${offer.chain.id}:${offer.origin.kind}:${offer.origin.id}`;
}

/** The play of one offer, its chain from its Route or its Team. */
export function playChoice(offer: ChainPlayOffer): ChainPlayChoice {
  return offer.origin.kind === "route"
    ? { chain_id: offer.chain.id, route_id: offer.origin.id }
    : { chain_id: offer.chain.id, team_id: offer.origin.id };
}

/** Where an offered chain comes from: "Route Infrastructure" or "Team payments". */
export function originText(t: TFunction, offer: ChainPlayOffer): string {
  return offer.origin.kind === "route"
    ? t("destinationTest.chains.offers.route", { name: offer.origin.name })
    : t("destinationTest.chains.offers.team", { name: offer.origin.name });
}

/** An offer as the page names it: "devops · Route Infrastructure". */
export function offerText(t: TFunction, offer: ChainPlayOffer): string {
  return `${offer.chain.name} · ${originText(t, offer)}`;
}

/** A list in the reader's language: "infra-critical and infra-notice", «infra-critical и infra-notice». */
export function listText(language: string, items: readonly string[]): string {
  try {
    return new Intl.ListFormat(language, { type: "conjunction" }).format(items);
  } catch {
    return items.join(", ");
  }
}

/** The Destinations an offer's Pages reach: "Pages in the Threads of infra-critical and infra-notice". */
export function offerDestinationsText(
  t: TFunction,
  language: string,
  offer: ChainPlayOffer,
): string {
  return t("destinationTest.chains.offers.pagesIn", {
    destinations: listText(
      language,
      offer.destinations.map((d) => d.name),
    ),
  });
}

/** The time of a moment from the start in whole minutes: "+0 min", "+10 min", "+1 h", "+2 h 5 min". */
export function offsetText(t: TFunction, seconds: number): string {
  const minutes = Math.max(0, Math.floor(seconds / 60));
  if (minutes < 60) {
    return t("destinationTest.chains.offset.minutes", { minutes });
  }
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  return rest === 0
    ? t("destinationTest.chains.offset.hours", { hours })
    : t("destinationTest.chains.offset.hoursMinutes", { hours, minutes: rest });
}

/**
 * The start that a `datetime-local` value names on the wall clock of the person's time zone, as the instant the API
 * takes; null when it names no time that exists there, such as an hour the clocks skip.
 */
export function startFromLocal(value: string, zone: string): string | null {
  const at = fromLocalInput(value, zone);
  return at === null ? null : at.toISOString();
}

/** A start as the page writes it, in the person's time zone and language: "Sat, Dec 12, 03:00". */
export function startText(iso: string, zone: string, language: string): string {
  return new Intl.DateTimeFormat(language, {
    weekday: "short",
    day: "numeric",
    month: "short",
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
    timeZone: zone,
  }).format(new Date(iso));
}

/** A person as the timeline names them: "@ivan", or the name of one without a login. */
export function personText(user: UserRef): string {
  return user.login === undefined || user.login === "" ? user.name : `@${user.login}`;
}

/**
 * Whom a Page names: "@ivan (On-call of devops, Main)", "@ivan and @petr", "the Team payments" or "everyone in the chat
 * (@here)".
 */
export function targetText(t: TFunction, language: string, target: ChainPlayTarget): string {
  switch (target.kind) {
    case "on_call": {
      const person = target.people[0];
      const schedule = target.schedule;
      if (person === undefined) {
        return schedule === null
          ? t("destinationTest.chains.target.onCallAny")
          : t("destinationTest.chains.target.onCallNobody", {
              team: schedule.team.name,
              schedule: schedule.name,
            });
      }
      return schedule === null
        ? t("destinationTest.chains.target.onCallNoSchedule", { person: personText(person) })
        : t("destinationTest.chains.target.onCall", {
            person: personText(person),
            team: schedule.team.name,
            schedule: schedule.name,
          });
    }
    case "people":
      return listText(language, target.people.map(personText));
    case "team":
      return target.team === null
        ? t("destinationTest.chains.target.teamGone")
        : t("destinationTest.chains.target.team", { team: target.team.name });
    case "everyone":
      return t("destinationTest.chains.target.everyone", { word: target.everyone ?? "here" });
    default:
      return unreachable(target.kind);
  }
}

/** Why a step is skipped, or a person not reached, without naming the person: "only during Working hours"… */
export function skipReasonText(
  t: TFunction,
  reason: ChainPlayReason,
  action?: ChainPlayEntry["action"],
): string {
  switch (reason) {
    case "account_link_deleted":
      return t("destinationTest.chains.reasons.accountLinkDeleted");
    case "connection_deleted":
      return t("destinationTest.chains.reasons.connectionDeleted");
    case "direct_messages_disabled":
      return t("destinationTest.chains.reasons.directMessagesDisabled");
    case "outside_working_hours":
      return t("destinationTest.chains.reasons.outsideWorkingHours");
    case "severity":
      return t("destinationTest.chains.reasons.severity");
    case "schedule_gap":
      return t("destinationTest.chains.reasons.scheduleGap");
    case "viewer":
      return t("destinationTest.chains.reasons.viewer");
    case "disabled":
      return t("destinationTest.chains.reasons.disabled");
    case "destination_deleted":
      return t("destinationTest.chains.reasons.destinationDeleted");
    case "webhook_events_required":
      return t("destinationTest.chains.reasons.webhookEventsRequired");
    case "no_mention_possible":
      return t("destinationTest.chains.reasons.noMentionPossible");
    case "gateway_deleted":
      return t("destinationTest.chains.reasons.gatewayDeleted");
    case "no_confirmed_contact":
      return t("destinationTest.chains.reasons.noConfirmedContact");
    case "no_root_message":
      return t("destinationTest.chains.reasons.noRootMessage");
    case "no_account_link":
      return action === "direct_message"
        ? directReason(t, reason)
        : t("destinationTest.chains.reasons.noAccountLink");
    case "not_delivered":
      return t("destinationTest.chains.reasons.notDelivered");
    case null:
      return t("destinationTest.chains.reasons.unknown");
    default:
      // A reason a later version added is shown as it is.
      return unreachable(reason);
  }
}

/** Why a person a step names is skipped: "@olga is a Viewer", "@ivan has no confirmed contact at Phone gateway". */
export function personSkipText(t: TFunction, entry: ChainPlayEntry): string {
  const person = entry.person === null ? "" : personText(entry.person);
  switch (entry.reason) {
    case "viewer":
      return t("destinationTest.chains.person.viewer", { person });
    case "disabled":
      return t("destinationTest.chains.person.disabled", { person });
    case "no_confirmed_contact":
      return entry.gateway === null
        ? t("destinationTest.chains.person.noConfirmedContactHere", { person })
        : t("destinationTest.chains.person.noConfirmedContact", {
            person,
            gateway: entry.gateway.name,
          });
    case "gateway_deleted":
      return t("destinationTest.chains.person.gatewayDeleted", { person });
    default:
      return t("destinationTest.chains.person.other", {
        person,
        reason: skipReasonText(t, entry.reason, entry.action),
      });
  }
}

/** A person a Page would not reach, and why: "Page not delivered: @petr has no linked Mattermost account". */
export function notReachedText(t: TFunction, entry: ChainPlayEntry, type: DestinationType): string {
  const person = entry.person === null ? "" : personText(entry.person);
  switch (entry.reason) {
    case "no_account_link":
      // The chain's Destinations include this one, in whose Identity space the person has no Account link either.
      return t("destinationTest.chains.notReached.noAccountLink", {
        person,
        messenger: messengerName(t, type),
      });
    case "no_root_message":
      return t("destinationTest.chains.notReached.noRootMessage", { person });
    case "not_delivered":
      return t("destinationTest.chains.notReached.notDelivered", { person });
    default:
      return t("destinationTest.chains.notReached.other", {
        person,
        reason: skipReasonText(t, entry.reason),
      });
  }
}

/** A person a Page would not reach, as its line ends: "Page not delivered, @petr has no linked Mattermost account". */
function notReachedFoldedText(t: TFunction, entry: ChainPlayEntry, type: DestinationType): string {
  const person = entry.person === null ? "" : personText(entry.person);
  switch (entry.reason) {
    case "no_account_link":
      return t("destinationTest.chains.notReachedFolded.noAccountLink", {
        person,
        messenger: messengerName(t, type),
      });
    case "no_root_message":
      return t("destinationTest.chains.notReachedFolded.noRootMessage", { person });
    case "not_delivered":
      return t("destinationTest.chains.notReachedFolded.notDelivered", { person });
    default:
      return t("destinationTest.chains.notReachedFolded.other", {
        person,
        reason: skipReasonText(t, entry.reason),
      });
  }
}

/** The people a Page's line says it would not reach, or null when it reaches everyone it names. */
export function foldedText(
  t: TFunction,
  notReached: readonly ChainPlayEntry[],
  type: DestinationType,
): string | null {
  return notReached.length === 0
    ? null
    : notReached.map((entry) => notReachedFoldedText(t, entry, type)).join("; ");
}

function importanceText(t: TFunction, importance: PageImportance): string {
  return importance === "important"
    ? t("destinationTest.chains.entry.importantly")
    : t("destinationTest.chains.entry.normally");
}

/** The rule an action of a person's Notification rule belongs to: "by their important Notification rule". */
function ruleText(t: TFunction, importance: PageImportance | null): string {
  return importance === "important"
    ? t("destinationTest.chains.entry.byImportantRule")
    : t("destinationTest.chains.entry.byNormalRule");
}

/** Where a Page or a Mention would be made: "in the Threads of infra-critical and infra-notice". */
function whereText(t: TFunction, language: string, entry: ChainPlayEntry): string {
  return entry.destinations.length === 0
    ? t("destinationTest.chains.entry.inNoThread")
    : t("destinationTest.chains.entry.inThreads", {
        destinations: listText(
          language,
          entry.destinations.map((d) => d.name),
        ),
      });
}

/** Whom a call would call: the person, with their On-call role for a step that calls the On-call. */
function calleeText(t: TFunction, language: string, entry: ChainPlayEntry): string {
  if (entry.target?.kind === "on_call" && entry.target.schedule !== null && entry.person !== null) {
    return targetText(t, language, { ...entry.target, people: [entry.person] });
  }
  return entry.person === null ? "" : personText(entry.person);
}

/** What an entry says after its chain and step number, in the reader's language. */
export function entryWords(
  t: TFunction,
  language: string,
  entry: ChainPlayEntry,
  type: DestinationType,
): string {
  switch (entry.kind) {
    case "page": {
      const parts = [
        t("destinationTest.chains.entry.wouldPage", {
          whom: entry.target === null ? "" : targetText(t, language, entry.target),
        }),
      ];
      if (entry.importance !== null) {
        parts.push(importanceText(t, entry.importance));
      }
      parts.push(whereText(t, language, entry));
      return parts.join(" ");
    }
    case "rule_action":
      return [
        t("destinationTest.chains.entry.wouldMention", {
          person: entry.person === null ? "" : personText(entry.person),
        }),
        ruleText(t, entry.importance),
        whereText(t, language, entry),
      ].join(" ");
    case "direct_message": {
      const action = t("destinationTest.chains.entry.wouldDirectMessage", {
        person: entry.person === null ? "" : personText(entry.person),
        messenger: entry.messenger === null ? "" : messengerName(t, entry.messenger),
      });
      // A refusal on the link is evidence of a previous failure. The next Page still tries.
      return entry.direct_unreachable_reason === null
        ? action
        : t("destinationTest.chains.entry.previousRefusal", {
            action,
            reason: directReason(t, entry.direct_unreachable_reason),
          });
    }
    case "call": {
      const person = calleeText(t, language, entry);
      const call =
        entry.gateway === null
          ? t("destinationTest.chains.entry.wouldCallGone", { person })
          : t("destinationTest.chains.entry.wouldCall", { person, gateway: entry.gateway.name });
      return entry.action === "call" ? `${call} ${ruleText(t, entry.importance)}` : call;
    }
    case "skipped": {
      if (entry.person === null) {
        return t("destinationTest.chains.entry.skipped", {
          reason: skipReasonText(t, entry.reason, entry.action),
        });
      }
      const reason = personSkipText(t, entry);
      return entry.action === "call"
        ? t("destinationTest.chains.entry.skippedRuleCall", {
            rule: ruleText(t, entry.importance),
            reason,
          })
        : t("destinationTest.chains.entry.skipped", { reason });
    }
    case "not_reached":
      return notReachedText(t, entry, type);
    case "webhook":
      return t("destinationTest.chains.entry.wouldSend", {
        destination: entry.destinations[0]?.name ?? "",
      });
    case "repeats":
      return t("destinationTest.chains.entry.repeats", { count: entry.count ?? 1 });
    default:
      return unreachable(entry.kind);
  }
}

/** The chain and the step of a line: "devops · Step 1". */
export function stepText(t: TFunction, chain: string, step: number): string {
  return `${chain} · ${t("destinationTest.chains.step", { number: step })}`;
}

/** One entry as the timeline writes it: "devops · Step 1 · would Page …". */
export function entryLine(
  t: TFunction,
  language: string,
  entry: ChainPlayEntry,
  type: DestinationType,
): string {
  return `${stepText(t, entry.chain.name, entry.step)} · ${entryWords(t, language, entry, type)}`;
}

/**
 * A line of a moment: an entry of the answer, a Page with the people it would not reach, or the step that Pages nobody
 * since every person it names is skipped.
 */
export type TimelineLine =
  | { kind: "entry"; entry: ChainPlayEntry; notReached: ChainPlayEntry[] }
  | { kind: "nobody"; chain: string; step: number };

/** A line of an entry of the answer. */
type EntryLine = Extract<TimelineLine, { kind: "entry" }>;

/** The text of a line, as entryLine writes an entry, a Page ending with the people it would not reach. */
export function lineText(
  t: TFunction,
  language: string,
  line: TimelineLine,
  type: DestinationType,
): string {
  if (line.kind === "nobody") {
    return `${stepText(t, line.chain, line.step)} · ${t("destinationTest.chains.entry.nobody")}`;
  }
  const folded = foldedText(t, line.notReached, type);
  if (folded === null) {
    return entryLine(t, language, line.entry, type);
  }
  return `${stepText(t, line.entry.chain.name, line.entry.step)} · ${t(
    "destinationTest.chains.entry.withNotReached",
    { page: entryWords(t, language, line.entry, type), notReached: folded },
  )}`;
}

/** A row of the timeline: a moment with its lines, or the moment the Alert Group would become Unclaimed. */
export type TimelineRow =
  | { kind: "moment"; offset: number; at: string; lines: TimelineLine[] }
  | { kind: "unclaimed"; offset: number; at: string };

function stepKey(entry: Pick<ChainPlayEntry, "chain" | "step">): string {
  return `${entry.chain.id}#${entry.step}`;
}

/** A skip of one person a step names — not of a step, and not of an action of a person's rule. */
function isPersonSkip(entry: ChainPlayEntry): boolean {
  return entry.kind === "skipped" && entry.person !== null && entry.action === null;
}

/**
 * The steps all of whose people are skipped, by chain and step: the answer then has a skip of each person and none of
 * the step, as a run records the step skipped with them (S-235).
 */
function stepsPagingNobody(play: ChainPlay): Set<string> {
  const whole = new Map<string, boolean>();
  for (const moment of play.moments) {
    for (const entry of moment.entries) {
      if (entry.kind === "repeats") {
        continue;
      }
      const key = stepKey(entry);
      whole.set(key, (whole.get(key) ?? true) && isPersonSkip(entry));
    }
  }
  return new Set([...whole].filter(([, all]) => all).map(([key]) => key));
}

/** Whether a Page names the person: as the On-call or one of the people it Pages. */
function pageNames(page: ChainPlayEntry, person: UserRef | null): boolean {
  return person !== null && (page.target?.people ?? []).some((p) => p.id === person.id);
}

/** Whether an entry is the same step of the same chain as a Page. */
function sameStep(page: ChainPlayEntry, entry: ChainPlayEntry): boolean {
  return page.chain.id === entry.chain.id && page.step === entry.step;
}

/**
 * The entries of a moment as lines, as C-42 scenario 5 writes them. A Page names only the people whose rules Mention
 * them at once, so the first Mention of such a person's rule at the moment of the Page, of its chain and step, is the
 * Page's own Mention and gets no line. A person the Page would not reach, whose entry directly follows it, ends the
 * Page's line instead of standing on a line of its own.
 */
function momentLines(entries: readonly ChainPlayEntry[]): EntryLine[] {
  const pages = new Map<string, EntryLine>();
  const mentioned = new Set<string>();
  const lines: EntryLine[] = [];
  let page: EntryLine | null = null;
  for (const entry of entries) {
    if (entry.kind === "rule_action" && entry.action === "mention" && entry.person !== null) {
      const origin = pages.get(stepKey(entry));
      const key = `${stepKey(entry)}:${entry.person.id}`;
      if (origin && pageNames(origin.entry, entry.person) && !mentioned.has(key)) {
        // A call from the preceding person's rule can separate this first Mention from its Page.
        mentioned.add(key);
        page = origin;
        continue;
      }
    }
    if (
      page !== null &&
      entry.kind === "not_reached" &&
      sameStep(page.entry, entry) &&
      pageNames(page.entry, entry.person)
    ) {
      page.notReached.push(entry);
      continue;
    }
    const line: EntryLine = { kind: "entry", entry, notReached: [] };
    lines.push(line);
    page = entry.kind === "page" ? line : null;
    if (page) pages.set(stepKey(entry), page);
  }
  return lines;
}

/**
 * The rows of a timeline in their order: each moment with its lines, a step that Pages nobody said before the skips
 * of its people, and the moment of Unclaimed after the moments at or before it, since the actions of the people's
 * rules may come after it.
 */
export function timelineRows(play: ChainPlay): TimelineRow[] {
  const nobody = stepsPagingNobody(play);
  const said = new Set<string>();
  const rows: TimelineRow[] = play.moments.map((moment) => {
    const lines: TimelineLine[] = [];
    for (const line of momentLines(moment.entries)) {
      const key = stepKey(line.entry);
      if (nobody.has(key) && !said.has(key)) {
        said.add(key);
        lines.push({ kind: "nobody", chain: line.entry.chain.name, step: line.entry.step });
      }
      lines.push(line);
    }
    return { kind: "moment", offset: moment.offset_seconds, at: moment.at, lines };
  });
  if (play.unclaimed_at === null) {
    return rows;
  }
  const offset = Math.round((Date.parse(play.unclaimed_at) - Date.parse(play.start)) / 1000);
  const after = rows.findIndex((r) => r.offset > offset);
  const unclaimed: TimelineRow = { kind: "unclaimed", offset, at: play.unclaimed_at };
  return after === -1
    ? [...rows, unclaimed]
    : [...rows.slice(0, after), unclaimed, ...rows.slice(after)];
}

/** "the chains have run out: Unclaimed", or that the step limit of a run ends a chain that repeats without end. */
export function unclaimedText(t: TFunction, language: string, play: ChainPlay): string {
  if (play.repeats_without_end) {
    return t("destinationTest.chains.unclaimed.limit", {
      limit: new Intl.NumberFormat(language).format(MAX_STEPS_PER_RUN),
    });
  }
  const chains = new Set(play.moments.flatMap((m) => m.entries.map((e) => e.chain.id)));
  return chains.size === 1
    ? t("destinationTest.chains.unclaimed.oneChain")
    : t("destinationTest.chains.unclaimed.chains");
}

/** That a chain repeats without end, which a run stops at its step limit. */
export function withoutEndText(t: TFunction, language: string): string {
  return t("destinationTest.chains.withoutEnd", {
    limit: new Intl.NumberFormat(language).format(MAX_STEPS_PER_RUN),
  });
}

/** Whether the offers were refused because the chosen Alert Group is no longer offered. */
export function isOffersSourceGone(err: unknown): boolean {
  return (
    isApiError(err) &&
    err.status === 422 &&
    (err.errors ?? []).some(
      (e) => e.code === "unknown_id" && e.pointer === "/query/source_alert_group_id",
    )
  );
}

/** Whether a play was refused because a chain or its Route or Team changed since the offers were read. */
export function isChainChanged(err: unknown): boolean {
  return (
    isApiError(err) &&
    err.status === 422 &&
    (err.errors ?? []).some((e) => e.code === "unknown_id" && e.pointer.startsWith("/plays/"))
  );
}

/** The problem of a refused play as the form shows it: too many chains, one chosen twice, one changed, or else. */
export function playProblemText(t: TFunction, err: unknown): string {
  if (isApiError(err) && err.status === 422) {
    const errors = err.errors ?? [];
    if (errors.some((e) => e.pointer === "/plays" && e.code === "too_long")) {
      return t("destinationTest.chains.errors.tooMany");
    }
    if (errors.some((e) => e.pointer.startsWith("/plays") && e.code === "duplicate")) {
      return t("destinationTest.chains.errors.duplicate");
    }
    if (isChainChanged(err)) {
      return t("destinationTest.chains.errors.changed");
    }
  }
  return problemText(t, err);
}
