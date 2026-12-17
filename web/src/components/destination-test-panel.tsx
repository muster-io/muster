// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Test" of a Destination (C-16.FR-1 to FR-3, C-16.AC-3, AC-7; C-13.FR-13): "Send test message" sends, with the saved
// settings and through the interactive path, one test message to a messenger or the test event and the "create"
// request of an outgoing webhook, and shows one block per step — "Message", "Button press", "Event" or "Create" — with
// its outcome ("Sent" or the text of its error class), the error, the duration, the request with every Secret, the
// Signing secret and the tokens masked, the response status, the response body as plain text and the extracted
// values. The "Button press" block of a Mattermost Destination says whether the bot's press of the test message reached
// Muster and, when it did not, what to do, translated by its error code with the server's English text as the detail.
// The health of the result is the page's at once: a test that succeeded in every step ends the Broken state,
// and when a step failed the Destination stays Broken, which the result explains, the button press included. The hint
// above the button says what the test of each type sends; a Bridge sends one test message through the bridge, and Slack
// one to its channel, whose result says beside its one step that Slack does not let a bot press its own button, so that
// a person's press on the test message checks presses (C-24.FR-13, AC-16). A result names its check run, and "Requests
// of this check" opens the requests it made (C-23.FR-6). Beside it, "Step-by-step test" walks one Test message through
// the life of an Alert Group (C-42.FR-1 to FR-5), with the hint of what each type sends in a step and that a Test
// message mentions nobody; then "Escalation chains" plays the chains that would Page in the Destination on a timeline
// (C-42.FR-7 to FR-9), with what playing is and is not: nothing is sent or recorded and the clock does not move.

import { useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { CircleCheckIcon, CircleXIcon } from "lucide-react";
import { useEffect, useId, useRef } from "react";
import { useTranslation } from "react-i18next";

import {
  getGetDestinationQueryKey,
  getListDestinationsQueryKey,
  useTestDestination,
} from "../api/gen/endpoints/destinations/destinations";
import type {
  Destination,
  DestinationTestResult,
  DestinationType,
  TestStep,
  TestStepName,
} from "../api/gen/model";
import { problemText } from "../lib/api";
import { classText, isSourceGone, unreachable } from "../lib/destination-test";
import { useCan } from "./app-shell";
import { DestinationChainPlay } from "./destination-chain-play";
import { DestinationStepTest } from "./destination-step-test";
import { DocsLink } from "./docs-link";
import { CodeText, RenderedRequest, readableBody } from "./rendered-request";
import { RequestLogButton } from "./request-log";
import { type PickedSource, TEST_SOURCE_QUERY, testSource } from "./test-source-picker";
import { Button } from "./ui/button";
import { cn } from "./ui/utils";
import { requestName } from "./webhook-destination-fields";

// Pages outside the tests of a Destination still import these from the panel, where they were first written; the step
// test imports them from the lib, so that it and the panel do not import each other.
export { classText, isSourceGone, unreachable };

export function stepName(t: TFunction, name: TestStepName): string {
  switch (name) {
    case "message":
      return t("destinationTest.steps.message");
    case "press":
      return t("destinationTest.steps.press");
    case "event":
      return t("destinationTest.steps.event");
    case "create":
      return requestName(t, "create");
    default:
      return unreachable(name);
  }
}

/**
 * The outcome of a step: the button press says whether presses reach Muster, or, by its error code, what to change on
 * the Mattermost server or that the Connection check must learn the bot first; any other step "Sent" or the text of its
 * class, with the webhook steps' limit named as the endpoint's. The server's text of the error is its detail.
 */
export function outcomeText(t: TFunction, step: TestStep): string {
  if (step.name === "press") {
    if (step.error_class === "none") {
      return t("destinationTest.pressReached");
    }
    if (step.error_class === "limited") {
      // The message was posted; only its press waited for a limiter token in vain.
      return t("destinationTest.pressLimited");
    }
    switch (step.error_code) {
      case "press_not_reached":
        return t("destinationTest.pressNotReached");
      case "bot_unknown":
        return t("destinationTest.pressBotUnknown");
      case null:
      case undefined:
        return classText(t, step.error_class);
      default:
        return unreachable(step.error_code);
    }
  }
  if (step.error_class === "limited" && (step.name === "event" || step.name === "create")) {
    // Only an outgoing webhook has these steps; its limiter guards an endpoint, not a messenger.
    return t("destinationTest.endpointLimited");
  }
  return classText(t, step.error_class);
}

function StepBlock({ step }: { step: TestStep }) {
  const { t } = useTranslation();
  const headingId = useId();
  const ok = step.error_class === "none";
  // The outcome is translated; the server's text of the error, in English, is shown below as its detail.
  const error = step.error ?? null;
  const extracted = Object.entries(step.extracted ?? {});
  return (
    <article
      aria-labelledby={headingId}
      className={cn(
        "flex min-w-0 flex-col gap-3 rounded-lg border p-3",
        ok ? "bg-card" : "border-destructive/40",
      )}
      data-testid="test-step"
      data-step={step.name}
      data-class={step.error_class}
    >
      <h3 id={headingId} className="flex min-w-0 items-start gap-2 text-sm">
        {ok ? (
          <CircleCheckIcon
            aria-hidden="true"
            className="mt-0.5 size-4 shrink-0 text-emerald-700 dark:text-emerald-400"
          />
        ) : (
          <CircleXIcon aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-destructive" />
        )}
        <span className="min-w-0 wrap-anywhere" data-testid="test-step-title">
          <span className="font-medium">{stepName(t, step.name)}:</span>{" "}
          <span className={ok ? undefined : "text-destructive"}>{outcomeText(t, step)}</span>
        </span>
      </h3>
      {error !== null && error !== "" && (
        <p
          className="text-sm wrap-anywhere whitespace-pre-wrap text-destructive"
          data-testid="test-step-error"
        >
          {error}
        </p>
      )}
      <p className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
        <span data-testid="test-step-duration">
          {t("destinationTest.duration", { value: step.duration_ms })}
        </span>
        {step.response_status !== null && step.response_status !== undefined && (
          <span data-testid="test-step-status">
            {t("destinationTest.responseStatus", { status: step.response_status })}
          </span>
        )}
      </p>
      {step.request !== undefined && (
        <div className="flex min-w-0 flex-col gap-1">
          <h4 className="text-xs font-medium text-muted-foreground">
            {t("destinationTest.request.title")}
          </h4>
          <RenderedRequest request={step.request} />
        </div>
      )}
      {step.response_body !== null && step.response_body !== undefined && (
        <div className="flex min-w-0 flex-col gap-1">
          <h4 className="text-xs font-medium text-muted-foreground">
            {t("destinationTest.responseBody")}
          </h4>
          {step.response_body === "" ? (
            <p className="text-xs text-muted-foreground">{t("destinationTest.emptyBody")}</p>
          ) : (
            <CodeText text={readableBody(step.response_body)} testId="test-step-response" />
          )}
        </div>
      )}
      {extracted.length > 0 && (
        <table
          className="w-full min-w-0 table-fixed text-left text-xs"
          data-testid="test-step-extracted"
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
    </article>
  );
}

/** Why a Destination that a failed test leaves Broken stays so; nothing when it is healthy or every step succeeded. */
export function stillBrokenText(t: TFunction, result: DestinationTestResult): string | null {
  const failed = result.steps.some((s) => s.error_class !== "none");
  if (!failed || result.health.state !== "broken") {
    return null;
  }
  const message = result.steps.find((s) => s.name === "message");
  const press = result.steps.find((s) => s.name === "press");
  // The message was posted, so only the press keeps the Destination Broken.
  if (message?.error_class === "none" && press !== undefined && press.error_class !== "none") {
    return t("destinationTest.stillBrokenPress");
  }
  return t("destinationTest.stillBroken");
}

/** Whether every step of a test succeeded. */
export function testPassed(result: DestinationTestResult): boolean {
  return result.steps.length > 0 && result.steps.every((s) => s.error_class === "none");
}

/** What the result of a type's test says beside its steps: Slack's, that the test cannot press its own button. */
function testNote(t: TFunction, type: DestinationType): string | null {
  return type === "slack" ? t("destinationTest.slackPressNote") : null;
}

export function TestResult({
  result,
  note = null,
}: {
  result: DestinationTestResult;
  /** A note beside the steps, such as Slack's about presses. */
  note?: string | null;
}) {
  const { t } = useTranslation();
  const passed = testPassed(result);
  const broken = stillBrokenText(t, result);
  return (
    <div className="flex min-w-0 flex-col gap-3" data-testid="test-result">
      <div
        className={cn(
          "rounded-lg border px-4 py-2.5 text-sm",
          passed ? "bg-card" : "border-destructive/40 text-destructive",
        )}
        data-testid="test-summary"
      >
        {passed ? t("destinationTest.passed") : t("destinationTest.failed")}
      </div>
      {broken !== null && (
        <p
          className="rounded-lg border border-destructive/40 bg-card px-4 py-2.5 text-sm wrap-anywhere"
          data-testid="test-still-broken"
        >
          {broken}
        </p>
      )}
      {result.steps.map((step, index) => (
        <StepBlock key={`${step.name}-${index}`} step={step} />
      ))}
      {note !== null && (
        <p
          className="rounded-lg border bg-card px-4 py-2.5 text-sm wrap-anywhere"
          data-testid="test-note"
        >
          {note}
        </p>
      )}
    </div>
  );
}

function testHint(t: TFunction, type: DestinationType): string {
  switch (type) {
    case "mattermost":
      return t("destinationTest.hints.mattermost");
    case "telegram":
      return t("destinationTest.hints.telegram");
    case "bridge":
      return t("destinationTest.hints.bridge");
    case "webhook":
      return t("destinationTest.hints.webhook");
    case "slack":
      return t("destinationTest.hints.slack");
    default:
      return unreachable(type);
  }
}

/** What a step of the step-by-step test sends to a Destination of the type. */
function stepTestHint(t: TFunction, type: DestinationType): string {
  switch (type) {
    case "mattermost":
      return t("destinationTest.run.hints.mattermost");
    case "telegram":
      return t("destinationTest.run.hints.telegram");
    case "bridge":
      return t("destinationTest.run.hints.bridge");
    case "webhook":
      return t("destinationTest.run.hints.webhook");
    case "slack":
      return t("destinationTest.run.hints.slack");
    default:
      return unreachable(type);
  }
}

export interface DestinationTestPanelProps {
  destination: Destination;
  source: PickedSource;
  /** The form has unsaved changes; the test uses the saved Destination. */
  dirty: boolean;
  /**
   * The chosen Alert Group is no longer offered: the selector reads its list again, returns to the example and says
   * why, so the panel does not.
   */
  onSourceGone: () => void;
}

export function DestinationTestPanel({
  destination,
  source,
  dirty,
  onSourceGone,
}: DestinationTestPanelProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const test = useTestDestination({
    mutation: {
      onError: (err) => {
        if (isSourceGone(err)) {
          void queryClient.invalidateQueries({ queryKey: [TEST_SOURCE_QUERY] });
          onSourceGone();
        }
      },
      onSuccess: (result) => {
        // The health of the result is the Destination's now; the page shows it without waiting for the hint.
        queryClient.setQueryData<Destination>(getGetDestinationQueryKey(destination.id), (old) =>
          old === undefined ? old : { ...old, health: result.health },
        );
        void queryClient.invalidateQueries({ queryKey: getGetDestinationQueryKey(destination.id) });
        void queryClient.invalidateQueries({ queryKey: getListDestinationsQueryKey() });
      },
    },
  });
  // A result or a refusal belongs to the source it was sent from; another source starts empty.
  const { reset } = test;
  const sourceKey = source.kind === "example" ? "example" : source.id;
  const sentFrom = useRef(sourceKey);
  useEffect(() => {
    if (sentFrom.current !== sourceKey) {
      sentFrom.current = sourceKey;
      reset();
    }
  }, [sourceKey, reset]);
  // The selector shows a refusal of the source.
  const refusal = test.isError && !isSourceGone(test.error) ? problemText(t, test.error) : null;
  const stepTestId = useId();
  const chainsId = useId();
  // The step-by-step test and the Escalation chains, like the panel, need destinations:test, which only Admins have.
  const canTest = useCan("destinations:test");
  return (
    <div className="flex min-w-0 flex-col gap-6">
      <div className="flex min-w-0 flex-col gap-3" data-testid="destination-test">
        <p className="text-sm text-muted-foreground">
          {testHint(t, destination.type)} {t("destinationTest.hints.broken")}
        </p>
        <div className="flex flex-wrap items-center gap-3">
          <Button
            disabled={test.isPending}
            onClick={() =>
              test.mutate({ destinationId: destination.id, data: { source: testSource(source) } })
            }
          >
            {test.isPending ? t("destinationTest.sending") : t("destinationTest.send")}
          </Button>
          {dirty && (
            <span className="text-sm text-muted-foreground">{t("destinationTest.unsaved")}</span>
          )}
        </div>
        {/* One live region, which stays mounted, announces the outcome or the refusal once; the steps follow it. */}
        <div role="status" aria-live="polite" className="sr-only">
          {test.isSuccess &&
            (testPassed(test.data) ? t("destinationTest.passed") : t("destinationTest.failed"))}
          {refusal}
        </div>
        {refusal !== null && (
          <div
            className="rounded-lg border border-destructive/40 px-4 py-2.5 text-sm wrap-anywhere text-destructive"
            data-testid="test-error"
          >
            {refusal}
          </div>
        )}
        {test.isSuccess && <TestResult result={test.data} note={testNote(t, destination.type)} />}
        {test.isSuccess && (
          <div>
            <RequestLogButton
              scope={{ destination: destination.id, run: test.data.request_log_run }}
              label={t("requestLog.ofThisCheck")}
              title={t("requestLog.ofThisCheck")}
            />
          </div>
        )}
      </div>
      {canTest && (
        <section
          aria-labelledby={stepTestId}
          className="flex min-w-0 flex-col gap-3 border-t pt-4"
          data-testid="destination-step-test"
        >
          <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <h3 id={stepTestId} className="text-base font-medium">
              {t("destinationTest.run.title")}
            </h3>
            <DocsLink
              to="page.destination_test"
              kind="learn_more"
              about={t("docs.guides.destinationTest")}
            />
          </div>
          <p className="text-sm text-muted-foreground">
            {stepTestHint(t, destination.type)}{" "}
            {destination.type !== "webhook" && t("destinationTest.run.mentionsNobody")}
          </p>
          <DestinationStepTest
            destination={destination}
            source={source}
            onSourceGone={onSourceGone}
          />
        </section>
      )}
      {canTest && (
        <section
          aria-labelledby={chainsId}
          className="flex min-w-0 flex-col gap-3 border-t pt-4"
          data-testid="destination-chain-play"
        >
          <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <h3 id={chainsId} className="text-base font-medium">
              {t("destinationTest.chains.title")}
            </h3>
            <DocsLink to="field.chain_play" kind="learn_more" about={t("docs.fields.chainPlay")} />
          </div>
          <p className="text-sm text-muted-foreground" data-testid="chain-play-hint">
            {t("destinationTest.chains.hint")}
          </p>
          <DestinationChainPlay
            destination={destination}
            source={source}
            onSourceGone={onSourceGone}
          />
        </section>
      )}
    </div>
  );
}
