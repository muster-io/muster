// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The step-by-step test of a Destination (C-42.FR-1, FR-2, FR-4): the eight steps in their order and their names, the
// text of "Next: {step}", whether a step failed and which step follows one that succeeded, whom a step would mention as
// the page writes it — "@devops, olga (has no linked Mattermost account)" — and why a run in the page ended: every step
// made, ended by the Admin, or expired after `destination_test.idle_timeout` (1 hour, built in) without a step.

import type { TFunction } from "i18next";

import type {
  DestinationTestStepResult,
  DestinationType,
  TestRunStepName,
  WouldMentionEntry,
  WouldMentionReason,
} from "../api/gen/model";
import { messengerName } from "./mention-entries";

/** The steps of a run in their order (C-42.FR-2). */
export const TEST_RUN_STEPS: readonly TestRunStepName[] = [
  "created",
  "new_alert",
  "acknowledge",
  "reminder",
  "takeover",
  "snooze",
  "resolve",
  "unresolve",
];

/** The step after one that succeeded; null after the last, whose success ends the run. */
export function stepAfter(name: TestRunStepName): TestRunStepName | null {
  return TEST_RUN_STEPS[TEST_RUN_STEPS.indexOf(name) + 1] ?? null;
}

/** The name of a step: "Created", "New Alert", "Acknowledge"… */
export function testRunStepName(t: TFunction, name: TestRunStepName): string {
  switch (name) {
    case "created":
      return t("destinationTest.run.steps.created");
    case "new_alert":
      return t("destinationTest.run.steps.newAlert");
    case "acknowledge":
      return t("destinationTest.run.steps.acknowledge");
    case "reminder":
      return t("destinationTest.run.steps.reminder");
    case "takeover":
      return t("destinationTest.run.steps.takeover");
    case "snooze":
      return t("destinationTest.run.steps.snooze");
    case "resolve":
      return t("destinationTest.run.steps.resolve");
    default:
      return t("destinationTest.run.steps.unresolve");
  }
}

/** The text of the button that makes the next step: "Next: New Alert". */
export function nextStepLabel(t: TFunction, name: TestRunStepName): string {
  return t("destinationTest.run.next", { step: testRunStepName(t, name) });
}

/** Whether a step failed: a request other than the bot's press did not end with `none` (the press fails no step). */
export function stepFailed(step: DestinationTestStepResult): boolean {
  return step.requests.some((r) => r.name !== "press" && r.error_class !== "none");
}

/**
 * The steps after a step's result: a step tried again after it failed takes the failed one's place, and any other is
 * added after the steps made.
 */
export function withStep(
  steps: readonly DestinationTestStepResult[],
  step: DestinationTestStepResult,
): DestinationTestStepResult[] {
  const last = steps.at(-1);
  if (last !== undefined && last.name === step.name && stepFailed(last)) {
    return [...steps.slice(0, -1), step];
  }
  return [...steps, step];
}

/** Why a run shown in the page ended: every step made, ended by the Admin, or expired without a step. */
export type RunEnd = "finished" | "ended" | "expired";

/** What the page says once a run ended; its Test messages always stay in the Destination. */
export function runEndText(t: TFunction, end: RunEnd): string {
  switch (end) {
    case "finished":
      return t("destinationTest.run.ends.finished");
    case "ended":
      return t("destinationTest.run.ends.ended");
    default:
      return t("destinationTest.run.ends.expired");
  }
}

/** Why an entry would mention nobody: "has no linked Mattermost account", "nobody is on call now"… */
export function wouldMentionReasonText(
  t: TFunction,
  reason: NonNullable<WouldMentionReason>,
  type: DestinationType,
): string {
  switch (reason) {
    case "no_account_link":
      return t("destinationTest.run.reasons.noAccountLink", { messenger: messengerName(t, type) });
    case "deleted":
      return t("destinationTest.run.reasons.deleted");
    case "no_team_mention":
      return t("destinationTest.run.reasons.noTeamMention");
    case "no_on_call":
      return t("destinationTest.run.reasons.noOnCall");
    case "no_teams":
      return t("destinationTest.run.reasons.noTeams");
    case "example_person":
      return t("destinationTest.run.reasons.examplePerson");
    case "mention_unavailable":
      return t("destinationTest.run.reasons.mentionUnavailable");
    default:
      return t("destinationTest.run.reasons.notInDiscussionGroup");
  }
}

/** What an entry is of, beside its name: "On-call of devops", "Owner", "previous Owner", "Team payments". */
function entryRole(t: TFunction, entry: WouldMentionEntry): string | null {
  switch (entry.kind) {
    case "on_call":
      return entry.team === null
        ? t("destinationTest.run.kinds.onCall")
        : t("destinationTest.run.kinds.onCallOf", { team: entry.team });
    case "owner":
      return t("destinationTest.run.kinds.owner");
    case "previous_owner":
      return t("destinationTest.run.kinds.previousOwner");
    default:
      return entry.team === null ? null : t("destinationTest.run.kinds.team", { team: entry.team });
  }
}

/**
 * One entry as the page writes it: "@devops", "@ivan (On-call of devops)", or, when it would mention nobody, its name
 * without "@" and why: "olga (has no linked Mattermost account)". The names are text; the page never makes them links.
 */
export function wouldMentionText(
  t: TFunction,
  entry: WouldMentionEntry,
  type: DestinationType,
): string {
  const notes: string[] = [];
  const role = entryRole(t, entry);
  if (role !== null) {
    notes.push(role);
  }
  if (entry.reason !== null) {
    notes.push(wouldMentionReasonText(t, entry.reason, type));
  }
  const name = entry.reason === null ? `@${entry.name}` : entry.name;
  return notes.length === 0 ? name : `${name} (${notes.join(", ")})`;
}

/** Whom a step would mention, after "Would mention:": the entries in their order, or "nobody". */
export function wouldMentionLine(
  t: TFunction,
  entries: readonly WouldMentionEntry[],
  type: DestinationType,
): string {
  if (entries.length === 0) {
    return t("destinationTest.run.nobody");
  }
  return entries.map((e) => wouldMentionText(t, e, type)).join(", ");
}

/** A person who pressed, as the page writes them: "@ivan", or a name with spaces as it is. */
export function pressPerson(person: string): string {
  return /\s/.test(person) || person === "" ? person : `@${person}`;
}
