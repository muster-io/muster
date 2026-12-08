// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "How it went" on the Escalation chain page (C-32.FR-18, AC-17): the recent runs of the chain, newest first, each with
// its Alert Group, the steps it made with their Pages — by Mention in the Threads, and calls through a Notification
// gateway with the gateway's name —, the Pages that were not delivered with the reason, the steps it skipped with the
// reason, and what stopped it: the Command and the person, or that it ran out. A Page has an outcome of its own, and
// each person it names one of theirs (C-32.FR-10, FR-12): when one of them differs from the Page's, as for a Page
// delivered to one person and not to another, the Page lists its people each with theirs. Everything comes from the
// run alone: a skipped step names the condition its run's own copy of the step had (C-32.FR-16), whatever the chain
// says since, and a person without an Account link the messengers of the Destinations the Page wrote in.

import { Link } from "@tanstack/react-router";
import type { TFunction } from "i18next";
import { useId } from "react";
import { useTranslation } from "react-i18next";

import { useListEscalationChainRuns } from "../api/gen/endpoints/escalation-chains/escalation-chains";
import type {
  ActorRef,
  DestinationType,
  EscalationRun,
  EscalationRunPage,
  EscalationRunPagePerson,
  EscalationRunStep,
  NullableSeverityCondition,
  UserRef,
} from "../api/gen/model";
import { problemText } from "../lib/api";
import { kindName } from "../lib/escalation-steps";
import { messengerName } from "../lib/mention-entries";
import { useTimeFormat } from "../lib/time";

/** The most runs "How it went" lists. */
const RUNS_LIMIT = 20;

function person(t: TFunction, actor: ActorRef | null): string {
  if (actor === null) {
    return t("escalation.runs.byMuster");
  }
  const text = actor.login !== undefined && actor.login !== "" ? `@${actor.login}` : actor.name;
  return actor.deactivated ? t("alertGroups.deactivated", { name: text }) : text;
}

function nameOf(u: UserRef): string {
  return u.login !== undefined && u.login !== "" ? `@${u.login}` : u.name;
}

function peopleOf(page: UndeliveredPage): string {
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

/** What stopped a run, or that it runs on or ran out. */
export function runEnd(t: TFunction, run: EscalationRun): string {
  if (run.state === "running") {
    return t("escalation.runs.running");
  }
  if (run.state === "ran_out" || run.stopped_by === null) {
    return t("escalation.runs.ranOut");
  }
  const who = person(t, run.stopped_by.actor);
  switch (run.stopped_by.command) {
    case "acknowledge":
      return t("escalation.runs.acknowledged", { who });
    case "snooze":
      return t("escalation.runs.snoozed", { who });
    case "resolve":
      return t("escalation.runs.resolved", { who });
    case "started_over":
      return t("escalation.runs.startedOver");
    default:
      return run.stopped_by.command;
  }
}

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

/** Why a Page did not reach a person, in words; undefined for none. */
function personReason(
  t: TFunction,
  language: string,
  reason: EscalationRunPagePerson["reason"],
  types: readonly DestinationType[],
): string | undefined {
  switch (reason) {
    case "no_account_link": {
      const messenger = messengersText(t, language, types);
      return messenger === undefined
        ? t("escalation.pages.person.noAccountLinkHere")
        : t("escalation.pages.person.noAccountLink", { messenger });
    }
    case "no_root_message":
      return t("escalation.pages.person.noRootMessage");
    case "not_delivered":
      return t("escalation.pages.person.threadNotDelivered");
    case "call_refused":
      return t("escalation.pages.person.callRefused");
    case "call_unknown":
      return t("escalation.pages.person.callUnknown");
    case "call_budget_used":
      return t("escalation.pages.person.callBudgetUsed");
    case "no_confirmed_contact":
      return t("escalation.pages.person.noConfirmedContact");
    case "gateway_deleted":
      return t("escalation.pages.person.gatewayDeleted");
    case "gateway_broken":
      return t("escalation.pages.person.gatewayBroken");
    case null:
    case undefined:
      return undefined;
    default:
      // A reason a later version added shows as it is.
      return reason;
  }
}

/**
 * A person a Page names, with the outcome of the Page for them and, when it did not reach them, why; types are those of
 * the Destinations the Page wrote in.
 */
export function personText(
  t: TFunction,
  language: string,
  paged: EscalationRunPagePerson,
  types: readonly DestinationType[],
): string {
  const name = nameOf(paged.user);
  switch (paged.outcome) {
    case "delivered":
      return t("escalation.pages.person.delivered", { person: name });
    case "pending":
      return t("escalation.pages.person.pending", { person: name });
    default: {
      const reason = personReason(t, language, paged.reason, types);
      return reason === undefined
        ? t("escalation.pages.person.notDelivered", { person: name })
        : t("escalation.pages.person.notDeliveredWhy", { person: name, reason });
    }
  }
}

/** Whether every person of the Page has the Page's outcome and reason, so that the Page alone tells it. */
export function peopleAsPage(page: EscalationRunPage): boolean {
  return page.people.every(
    (p) => p.outcome === page.outcome && (p.reason ?? null) === (page.reason ?? null),
  );
}

/** What a Page is: who it names, and the gateway of a call. */
function pageWhat(t: TFunction, page: EscalationRunPage): string {
  if (page.kind === "call") {
    return t("escalation.pages.call", {
      gateway: page.gateway?.name ?? "",
      people: peopleOf(page),
    });
  }
  if (page.team !== null) {
    return t("escalation.pages.team", { team: page.team.name });
  }
  if (page.everyone !== null) {
    return t("escalation.pages.everyone", { word: `@${page.everyone}` });
  }
  if (page.kind === "mention") {
    return t("escalation.pages.mention", { people: peopleOf(page) });
  }
  // A kind a later version added shows as it is.
  return String(page.kind);
}

function PageLine({ page }: { page: EscalationRunPage }) {
  const { t, i18n } = useTranslation();
  const asPage = peopleAsPage(page);
  return (
    <li
      className="flex min-w-0 flex-col gap-0.5 text-sm"
      data-testid="run-page"
      data-outcome={page.outcome}
      data-kind={page.kind}
    >
      <span className="wrap-anywhere">
        {pageWhat(t, page)}
        {" · "}
        <span
          className={
            page.outcome === "not_delivered" ? "text-destructive" : "text-muted-foreground"
          }
        >
          {page.outcome === "delivered"
            ? t("escalation.pages.delivered")
            : page.outcome === "pending"
              ? t("escalation.pages.pending")
              : t("escalation.pages.notDelivered")}
        </span>
      </span>
      {page.outcome === "not_delivered" && asPage && (
        <span className="text-destructive wrap-anywhere" data-testid="run-page-reason">
          {notDeliveredText(t, i18n.language, page)}
        </span>
      )}
      {!asPage && (
        <ul className="flex min-w-0 flex-col gap-0.5" data-testid="run-page-people">
          {page.people.map((paged, i) => (
            <li
              key={`${paged.user.id}-${i}`}
              className={
                paged.outcome === "not_delivered"
                  ? "text-destructive wrap-anywhere"
                  : "text-muted-foreground wrap-anywhere"
              }
              data-testid="run-page-person"
              data-outcome={paged.outcome}
            >
              {personText(t, i18n.language, paged, page.destination_types)}
            </li>
          ))}
        </ul>
      )}
    </li>
  );
}

function StepLine({ step }: { step: EscalationRunStep }) {
  const { t } = useTranslation();
  const { time } = useTimeFormat();
  return (
    <li className="flex min-w-0 flex-col gap-1" data-testid="run-step" data-outcome={step.outcome}>
      <span className="flex flex-wrap items-baseline gap-x-2 text-sm">
        {step.outcome === "skipped" ? (
          <span className="font-medium wrap-anywhere" data-testid="run-step-skipped">
            {step.reason === null
              ? t("escalation.runs.stepSkippedNoReason", { number: step.number })
              : t("escalation.runs.stepSkipped", {
                  number: step.number,
                  reason: skipText(t, step.reason, step.severity_condition),
                })}
          </span>
        ) : (
          <span className="font-medium">{t("escalation.runs.step", { number: step.number })}</span>
        )}
        <span className="text-muted-foreground">
          {kindName(t, step.kind)} · {time(step.at)}
        </span>
      </span>
      {step.pages.length > 0 && (
        <ul className="ml-3 flex flex-col gap-1 border-l pl-3">
          {step.pages.map((page, i) => (
            <PageLine key={`${page.kind}-${i}`} page={page} />
          ))}
        </ul>
      )}
    </li>
  );
}

function Run({ run }: { run: EscalationRun }) {
  const { t } = useTranslation();
  const { dateTime } = useTimeFormat();
  return (
    <li className="flex min-w-0 flex-col gap-2 rounded-lg border px-3 py-3" data-testid="chain-run">
      <div className="flex min-w-0 flex-wrap items-baseline gap-x-3 gap-y-1">
        <Link
          to="/alert-groups/$alertGroupId"
          params={{ alertGroupId: run.alert_group.id }}
          className="font-medium wrap-anywhere text-primary underline-offset-4 hover:underline focus-visible:underline"
        >
          {t("escalation.runs.alertGroup", {
            number: run.alert_group.number,
            title: run.alert_group.title,
          })}
        </Link>
        <span className="text-sm text-muted-foreground">{dateTime(run.started_at)}</span>
      </div>
      {run.steps.length === 0 ? (
        <p className="text-sm text-muted-foreground" data-testid="run-no-steps">
          {t("escalation.runs.noSteps")}
        </p>
      ) : (
        <ol className="flex flex-col gap-2">
          {run.steps.map((step, i) => (
            <StepLine key={`${step.number}-${i}`} step={step} />
          ))}
        </ol>
      )}
      <p className="text-sm font-medium wrap-anywhere" data-testid="run-end">
        {runEnd(t, run)}
      </p>
    </li>
  );
}

export interface EscalationChainRunsProps {
  chainId: string;
}

export function EscalationChainRuns({ chainId }: EscalationChainRunsProps) {
  const { t } = useTranslation();
  const id = useId();
  const runs = useListEscalationChainRuns(
    chainId,
    { limit: RUNS_LIMIT },
    { query: { refetchInterval: 15_000 } },
  );
  return (
    <section
      aria-labelledby={`${id}-title`}
      className="flex min-w-0 flex-col gap-3"
      data-testid="chain-runs"
    >
      <h2 id={`${id}-title`} className="text-lg font-semibold">
        {t("escalation.runs.title")}
      </h2>
      <p className="text-sm text-muted-foreground">{t("escalation.runs.hint")}</p>
      {runs.data === undefined ? (
        <p
          className={runs.isError ? "text-sm text-destructive" : "text-sm text-muted-foreground"}
          role={runs.isError ? "alert" : "status"}
        >
          {runs.isError ? problemText(t, runs.error) : t("common.loading")}
        </p>
      ) : runs.data.items.length === 0 ? (
        <p className="text-sm text-muted-foreground" data-testid="chain-runs-empty">
          {t("escalation.runs.empty")}
        </p>
      ) : (
        <ol className="flex flex-col gap-3">
          {runs.data.items.map((run) => (
            <Run key={run.id} run={run} />
          ))}
        </ol>
      )}
    </section>
  );
}
