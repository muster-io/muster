// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// One step of the step-by-step test of a Destination (C-42.FR-2 to FR-5): its name and outcome — "Sent", the text of
// the error class of the request that failed, or "Nothing to send" —, its duration, and each of its requests with its
// own outcome, the server's English text of what failed or why it was not sent as untrusted detail text, and folds
// "Request" and "Answer": the request with Secrets, the Signing secret and tokens masked by the server, the answer's
// status, body as plain text and extracted values. The bot's press of a Mattermost run's first button says whether it
// reached Muster, by its error code. A Loud step says whom it would mention after "Would mention:", as plain text, and
// why an entry would mention nobody; a messenger's step lists the buttons its Test message shows and the presses on
// them that reached Muster, each with the person, the button and the time.

import type { TFunction } from "i18next";
import { CircleCheckIcon, CircleXIcon } from "lucide-react";
import { useId } from "react";
import { useTranslation } from "react-i18next";

import type {
  DestinationTestPress,
  DestinationTestPressAction,
  DestinationTestStepResult,
  DestinationType,
  TestRunRequest,
  TestRunRequestName,
} from "../api/gen/model";
import { classText, unreachable } from "../lib/destination-test";
import {
  pressPerson,
  stepFailed,
  testRunStepName,
  wouldMentionLine,
} from "../lib/destination-test-run";
import { DateTime } from "./relative-time";
import { CodeText, RenderedRequest, readableBody } from "./rendered-request";
import { cn } from "./ui/utils";
import { requestName } from "./webhook-destination-fields";

/** The name of a request of a step: a messenger's Root message, its edit, a Thread reply…, or a webhook's request. */
export function runRequestName(
  t: TFunction,
  name: TestRunRequestName,
  type: DestinationType,
): string {
  if (type === "webhook") {
    switch (name) {
      case "event":
        return t("destinationTest.steps.event");
      case "create":
      case "update":
      case "open_thread":
      case "reply_in_thread":
        return requestName(t, name);
      default:
        break;
    }
  }
  switch (name) {
    case "message":
      return t("destinationTest.run.requests.message");
    case "update":
      return t("destinationTest.run.requests.update");
    case "reply_in_thread":
      return t("destinationTest.run.requests.replyInThread");
    case "pointer_reply":
      return t("destinationTest.run.requests.pointerReply");
    case "press":
      return t("destinationTest.steps.press");
    case "event":
      return t("destinationTest.steps.event");
    case "create":
    case "open_thread":
      return requestName(t, name);
    default:
      return unreachable(name);
  }
}

/**
 * The outcome of one request: the bot's press says whether presses reach Muster or, by its error code, what to change;
 * a request that was not sent says so; any other "Sent" or the text of its class, the limit of an outgoing webhook named
 * as its endpoint's.
 */
export function runRequestOutcome(
  t: TFunction,
  req: TestRunRequest,
  type: DestinationType,
): string {
  if (req.name === "press") {
    if (req.error_class === "none") {
      return t("destinationTest.pressReached");
    }
    if (req.error_class === "limited") {
      return t("destinationTest.pressLimited");
    }
    switch (req.error_code) {
      case "press_not_reached":
        return t("destinationTest.pressNotReached");
      case "bot_unknown":
        return t("destinationTest.pressBotUnknown");
      case null:
      case undefined:
        return classText(t, req.error_class);
      default:
        return unreachable(req.error_code);
    }
  }
  if (req.error_class === "none" && req.request === undefined) {
    return t("destinationTest.run.notSent");
  }
  if (req.error_class === "limited" && type === "webhook") {
    return t("destinationTest.endpointLimited");
  }
  return classText(t, req.error_class);
}

/** The outcome of a step: that of its request that failed, else "Sent", or "Nothing to send" when nothing was sent. */
export function stepOutcome(
  t: TFunction,
  step: DestinationTestStepResult,
  type: DestinationType,
): string {
  const failed = step.requests.find((r) => r.name !== "press" && r.error_class !== "none");
  if (failed !== undefined) {
    if (
      failed.error_class === "limited" &&
      step.requests.some(
        (r) => r.name !== "press" && r.error_class === "none" && r.request !== undefined,
      )
    ) {
      return t("destinationTest.run.partialLimit");
    }
    return runRequestOutcome(t, failed, type);
  }
  return step.requests.some((r) => r.name !== "press" && r.request !== undefined)
    ? t("destinationTest.classes.none")
    : t("destinationTest.run.nothingSent");
}

/** The button of a press, as the buttons of an Alert Group name it: "Acknowledge", "Still on it"… */
export function pressButton(t: TFunction, action: DestinationTestPressAction): string {
  switch (action) {
    case "acknowledge":
      return t("commands.buttons.acknowledge");
    case "unacknowledge":
      return t("commands.buttons.unacknowledge");
    case "resolve":
      return t("commands.buttons.resolve");
    case "snooze":
      return t("commands.buttons.snooze");
    case "unsnooze":
      return t("commands.buttons.unsnooze");
    case "still_on_it":
      return t("commands.buttons.stillOnIt");
    default:
      return unreachable(action);
  }
}

/** "A press reached Muster: @ivan, Acknowledge". */
export function pressText(t: TFunction, press: DestinationTestPress): string {
  return t("destinationTest.run.presses.item", {
    person: pressPerson(press.person),
    button: pressButton(t, press.action),
  });
}

function Answer({ req }: { req: TestRunRequest }) {
  const { t } = useTranslation();
  const extracted = Object.entries(req.extracted ?? {});
  const status = req.response_status ?? null;
  const body = req.response_body ?? null;
  if (status === null && body === null && extracted.length === 0) {
    return null;
  }
  return (
    <details className="min-w-0 text-sm" data-testid="test-run-answer">
      <summary className="cursor-pointer text-xs font-medium text-muted-foreground">
        {t("destinationTest.run.answer")}
      </summary>
      <div className="flex min-w-0 flex-col gap-2 pt-2">
        {status !== null && (
          <p className="text-xs" data-testid="test-run-answer-status">
            {t("destinationTest.responseStatus", { status })}
          </p>
        )}
        {body !== null &&
          (body === "" ? (
            <p className="text-xs text-muted-foreground">{t("destinationTest.emptyBody")}</p>
          ) : (
            <CodeText text={readableBody(body)} testId="test-run-answer-body" />
          ))}
        {extracted.length > 0 && (
          <table
            className="w-full min-w-0 table-fixed text-left text-xs"
            data-testid="test-run-extracted"
          >
            <caption className="pb-1 text-left text-xs font-medium text-muted-foreground">
              {t("destinationTest.extracted")}
            </caption>
            <thead className="sr-only">
              <tr>
                <th scope="col">{t("destinationTest.extractedName")}</th>
                <th scope="col">{t("destinationTest.extractedValue")}</th>
              </tr>
            </thead>
            <tbody className="font-mono">
              {extracted.map(([name, value]) => (
                <tr key={name} className="border-t align-top">
                  <th scope="row" className="w-1/3 py-1 pr-2 font-semibold wrap-anywhere">
                    {name}
                  </th>
                  <td className="py-1 wrap-anywhere">{value}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </details>
  );
}

function RequestBlock({ req, type }: { req: TestRunRequest; type: DestinationType }) {
  const { t } = useTranslation();
  const failed = req.error_class !== "none";
  // The outcome is translated; the server's text, in English, is only its detail, shown as text.
  const detail = req.error ?? null;
  return (
    <div
      className="flex min-w-0 flex-col gap-1.5 border-t pt-2"
      data-testid="test-run-request"
      data-request={req.name}
      data-class={req.error_class}
    >
      <p className="text-sm wrap-anywhere" data-testid="test-run-request-title">
        <span className="font-medium">{runRequestName(t, req.name, type)}:</span>{" "}
        <span className={failed ? "text-destructive" : undefined}>
          {runRequestOutcome(t, req, type)}
        </span>
      </p>
      {detail !== null && detail !== "" && (
        <p
          className={cn(
            "text-xs wrap-anywhere whitespace-pre-wrap",
            failed ? "text-destructive" : "text-muted-foreground",
          )}
          data-testid="test-run-request-error"
        >
          {detail}
        </p>
      )}
      <p className="text-xs text-muted-foreground">
        {t("destinationTest.duration", { value: req.duration_ms })}
      </p>
      {req.request !== undefined && (
        <details className="min-w-0 text-sm" data-testid="test-run-request-fold">
          <summary className="cursor-pointer text-xs font-medium text-muted-foreground">
            {t("destinationTest.request.title")}
          </summary>
          <div className="pt-2">
            <RenderedRequest request={req.request} />
          </div>
        </details>
      )}
      <Answer req={req} />
    </div>
  );
}

export interface DestinationTestStepProps {
  step: DestinationTestStepResult;
  type: DestinationType;
  /** The presses on this step's messages that reached Muster, in order. */
  presses?: readonly DestinationTestPress[];
}

export function DestinationTestStep({ step, type, presses = [] }: DestinationTestStepProps) {
  const { t } = useTranslation();
  const headingId = useId();
  const failed = stepFailed(step);
  const total = step.requests.reduce((sum, r) => sum + r.duration_ms, 0);
  const rootButtons = step.buttons.filter((b) => b.message === "root").map((b) => b.label);
  const replyButtons = step.buttons.filter((b) => b.message === "reply").map((b) => b.label);
  return (
    <article
      aria-labelledby={headingId}
      className={cn(
        "flex min-w-0 flex-col gap-2 rounded-lg border p-3",
        failed ? "border-destructive/40" : "bg-card",
      )}
      data-testid="test-run-step"
      data-step={step.name}
      data-failed={failed}
    >
      <h4 id={headingId} className="flex min-w-0 items-start gap-2 text-sm">
        {failed ? (
          <CircleXIcon aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-destructive" />
        ) : (
          <CircleCheckIcon
            aria-hidden="true"
            className="mt-0.5 size-4 shrink-0 text-emerald-700 dark:text-emerald-400"
          />
        )}
        <span className="min-w-0 wrap-anywhere" data-testid="test-run-step-title">
          <span className="font-medium">{testRunStepName(t, step.name)}:</span>{" "}
          <span className={failed ? "text-destructive" : undefined}>
            {stepOutcome(t, step, type)}
          </span>
        </span>
      </h4>
      <p className="text-xs text-muted-foreground" data-testid="test-run-step-duration">
        {t("destinationTest.duration", { value: total })}
      </p>
      {step.would_mention !== null && (
        <p className="text-sm wrap-anywhere" data-testid="test-run-would-mention">
          <span className="font-medium">{t("destinationTest.run.wouldMention")}</span>{" "}
          {wouldMentionLine(t, step.would_mention.entries, type)}
        </p>
      )}
      {rootButtons.length > 0 && (
        <p className="text-sm wrap-anywhere" data-testid="test-run-buttons">
          {t("destinationTest.run.buttons", { labels: rootButtons.join(", ") })}
        </p>
      )}
      {replyButtons.length > 0 && (
        <p className="text-sm wrap-anywhere" data-testid="test-run-reply-buttons">
          {t("destinationTest.run.replyButtons", { labels: replyButtons.join(", ") })}
        </p>
      )}
      {step.requests.map((req, index) => (
        <RequestBlock key={`${req.name}-${index}`} req={req} type={type} />
      ))}
      {presses.length > 0 && (
        <section
          className="flex min-w-0 flex-col gap-1 border-t pt-2"
          data-testid="test-run-presses"
        >
          <h5 className="text-xs font-medium text-muted-foreground">
            {t("destinationTest.run.presses.title")}
          </h5>
          <ul className="flex min-w-0 flex-col gap-1 text-sm">
            {presses.map((press, index) => (
              <li
                key={`${press.pressed_at}-${index}`}
                className="flex min-w-0 flex-wrap items-baseline gap-x-2 wrap-anywhere"
                data-testid="test-run-press"
              >
                <span className="min-w-0 wrap-anywhere" data-testid="test-run-press-text">
                  {pressText(t, press)}
                </span>
                <DateTime iso={press.pressed_at} className="text-xs text-muted-foreground" />
              </li>
            ))}
          </ul>
        </section>
      )}
    </article>
  );
}
