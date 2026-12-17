// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The step-by-step test of a Destination (C-42.FR-1 to FR-5): the source chosen above and a "Severity level", the
// source's by default, and "Start", which makes a run and its first step, Created. The page then makes one step per
// press of "Next: {step}" — New Alert, Acknowledge, Reminder, Takeover, Snooze, Resolve, Unresolve —, never on its own;
// "Next" is disabled while a step is being made. A step that failed, `limited` included, stops the run and offers "Try
// again", which makes the same step again; "End the test" ends the run. The run lives in the database: the page keeps
// only its id, so a reload ends the page's view and not the run, and several runs, in tabs or of other Admins, go on
// without touching each other. While a messenger's run is open the page reads it every few seconds and lists each
// press on its Test messages that reached Muster under the step whose message was pressed; a Slack, Telegram or Bridge
// bot cannot press its own button, which the page says. A run that answers 404 has ended after an hour without a step
// (`destination_test.idle_timeout`): the page says so and offers "Start" again. Its Test messages always stay in the
// Destination. The first step counts as a test of the Destination, so the page reads its health again after it: a
// Broken Destination whose first step succeeded shows Healthy without a reload.

import { useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  getGetDestinationQueryKey,
  getGetDestinationTestRunQueryKey,
  getListDestinationsQueryKey,
  useCreateDestinationTestRun,
  useCreateDestinationTestRunStep,
  useDeleteDestinationTestRun,
  useGetDestinationTestRun,
} from "../api/gen/endpoints/destinations/destinations";
import type {
  Destination,
  DestinationTestPress,
  DestinationTestStepResult,
  DestinationType,
  SeverityLevel,
} from "../api/gen/model";
import { isApiError, problemText } from "../lib/api";
import { isSourceGone } from "../lib/destination-test";
import {
  type RunEnd,
  nextStepLabel,
  runEndText,
  stepAfter,
  stepFailed,
  testRunStepName,
  withStep,
} from "../lib/destination-test-run";
import { DestinationTestStep, stepOutcome } from "./destination-test-step";
import { severityLabel } from "./integration-alerts";
import {
  type PickedSeverity,
  type PickedSource,
  SeverityLevelPicker,
  TEST_SOURCE_QUERY,
  sourceText,
  testSource,
} from "./test-source-picker";
import { Button } from "./ui/button";

/** How often an open run is read for the presses that reached Muster. */
export const PRESS_POLL_MS = 3000;

/** A run as the page shows it: what it was started from, its steps and how it ended. */
interface ShownRun {
  id: string;
  source: PickedSource;
  severity: SeverityLevel;
  steps: DestinationTestStepResult[];
  /** The presses its answer carried, until the first read of the run. */
  presses: DestinationTestPress[];
  end: RunEnd | null;
  checking: boolean;
}

/** The run after a step's result: a successful last step ends it. */
function withResult(run: ShownRun, step: DestinationTestStepResult): ShownRun {
  const steps = withStep(run.steps, step);
  const finished = !stepFailed(step) && stepAfter(step.name) === null;
  return { ...run, steps, end: finished ? "finished" : run.end };
}

function isGone(err: unknown): boolean {
  return isApiError(err) && err.status === 404;
}

/** What a type's bot cannot do, beside the presses: press its own button. Mattermost's bot presses the first one. */
function botCannotPress(t: TFunction, type: DestinationType): string | null {
  switch (type) {
    case "slack":
      return t("destinationTest.run.botCannotPress.slack");
    case "telegram":
      return t("destinationTest.run.botCannotPress.telegram");
    case "bridge":
      return t("destinationTest.run.botCannotPress.bridge");
    default:
      return null;
  }
}

function PressesNote({
  type,
  presses,
}: {
  type: DestinationType;
  presses: readonly DestinationTestPress[];
}) {
  const { t } = useTranslation();
  const cannot = botCannotPress(t, type);
  return (
    <div
      className="flex min-w-0 flex-col gap-1 rounded-lg border bg-card px-4 py-2.5 text-sm wrap-anywhere"
      data-testid="test-run-presses-note"
    >
      <p>{t("destinationTest.run.pressNote")}</p>
      {cannot !== null && <p data-testid="test-run-bot-cannot-press">{cannot}</p>}
      <p className="text-muted-foreground" role="status" data-testid="test-run-presses-count">
        {presses.length === 0
          ? t("destinationTest.run.presses.none")
          : t("destinationTest.run.presses.count", { count: presses.length })}
      </p>
    </div>
  );
}

export interface DestinationStepTestProps {
  destination: Destination;
  /** The source chosen above, which a new run starts from. */
  source: PickedSource;
  /** The chosen Alert Group is no longer offered: the selector returns to the example and says why. */
  onSourceGone: () => void;
}

export function DestinationStepTest({
  destination,
  source,
  onSourceGone,
}: DestinationStepTestProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [severity, setSeverity] = useState<PickedSeverity>("");
  const [run, setRun] = useState<ShownRun | null>(null);
  const [problem, setProblem] = useState<string | null>(null);
  const startedFrom = useRef<PickedSource>(source);
  const runId = run?.id ?? "";

  const readHealth = () => {
    // The first step is a test of the Destination: one that succeeds ends the Broken state.
    void queryClient.invalidateQueries({ queryKey: getGetDestinationQueryKey(destination.id) });
    void queryClient.invalidateQueries({ queryKey: getListDestinationsQueryKey() });
  };
  const endRun = (end: RunEnd) => setRun((r) => (r === null || r.end !== null ? r : { ...r, end }));

  const start = useCreateDestinationTestRun({
    mutation: {
      onMutate: () => setProblem(null),
      onError: (err) => {
        if (isSourceGone(err)) {
          void queryClient.invalidateQueries({ queryKey: [TEST_SOURCE_QUERY] });
          onSourceGone();
          return;
        }
        setProblem(problemText(t, err));
      },
      onSuccess: (created) => {
        queryClient.setQueryData(
          getGetDestinationTestRunQueryKey(destination.id, created.id),
          created,
        );
        const shown: ShownRun = {
          id: created.id,
          source: startedFrom.current,
          severity: created.severity_level,
          steps: [],
          presses: created.presses,
          end: null,
          checking: false,
        };
        setRun(created.steps.reduce(withResult, shown));
        readHealth();
      },
    },
  });

  const step = useCreateDestinationTestRunStep({
    mutation: {
      onMutate: () => setProblem(null),
      onSuccess: (result) => {
        setRun((r) => (r === null ? r : withResult(r, result)));
        if (result.name === "created") {
          readHealth();
        }
      },
      onError: async (err, { runId: stepRunId }) => {
        if (isGone(err)) {
          endRun("expired");
          return;
        }
        if (isApiError(err) && err.status === 409) {
          // A GET can still see the step before the other transaction commits. Keep reading, even for
          // webhooks, and don't let a click on the old step send the one after it.
          setProblem(t("destinationTest.run.inProgress"));
          setRun((r) => (r?.id === stepRunId ? { ...r, checking: true } : r));
          // Keep the mutation pending until the conflict read replaces any cached failure.
          await poll.refetch();
          return;
        }
        setProblem(problemText(t, err));
      },
    },
  });

  const ending = useDeleteDestinationTestRun({
    mutation: {
      onMutate: () => setProblem(null),
      onSuccess: () => endRun("ended"),
      onError: (err) => {
        if (isGone(err)) {
          endRun("expired");
          return;
        }
        setProblem(problemText(t, err));
      },
    },
  });

  const checking = run?.checking === true && run.end === null;
  const poll = useGetDestinationTestRun(destination.id, runId, {
    query: {
      enabled: run !== null && run.end === null && (destination.type !== "webhook" || checking),
      refetchInterval: PRESS_POLL_MS,
      retry: false,
    },
  });
  const sending = step.isPending || ending.isPending;
  const busy = sending || checking;
  const end = run?.end ?? null;

  // Reconcile only committed progress. A poll started before a POST must never roll that POST back.
  // While a step or the end is in flight, its own answer says how the run ended.
  if (!sending && run !== null && end === null) {
    const read = poll.data;
    if (isGone(poll.error)) {
      setRun({ ...run, end: "expired", checking: false });
    } else if (read?.id === runId) {
      const last = run.steps.at(-1);
      const latest = read.steps.at(-1);
      // Only a fresh conflict read can replace one failure with another. Replica clocks can differ.
      const retried =
        last &&
        latest &&
        last.name === latest.name &&
        stepFailed(last) &&
        (!stepFailed(latest) ||
          (checking && !poll.isError && JSON.stringify(latest) !== JSON.stringify(last)));
      if (read.steps.length > run.steps.length || retried) {
        setRun({ ...run, steps: read.steps, presses: read.presses, checking: false });
      }
    }
  }

  // A rolled-back step leaves no new result. Read once more after the other transaction's budget
  // (testRunTxTimeout), then allow a retry even if the step did not change. Keep polling on a read error.
  const { refetch } = poll;
  useEffect(() => {
    if (!checking) return undefined;
    let done = false;
    const timer = window.setInterval(() => {
      void refetch().then((result) => {
        if (done || !result.isSuccess || result.data.id !== runId) return;
        // Apply the answer before unlocking. A query observer can be notified after this promise resolves.
        const { steps, presses } = result.data;
        setRun((r) =>
          r?.id === runId && r.checking && r.end === null && steps.length >= r.steps.length
            ? { ...r, steps, presses, checking: false }
            : r,
        );
      });
    }, 20_000);
    return () => {
      done = true;
      window.clearInterval(timer);
    };
  }, [checking, refetch, runId]);

  const alive = run !== null && end === null;

  const presses = poll.data?.id === runId ? poll.data.presses : (run?.presses ?? []);
  const last = run?.steps.at(-1);
  const failed = last !== undefined && stepFailed(last);
  const next = last === undefined ? "created" : stepAfter(last.name);
  const messenger = destination.type !== "webhook";
  return (
    <div className="flex min-w-0 flex-col gap-3" data-testid="test-run">
      {!alive && (
        <div className="flex min-w-0 flex-col gap-3" data-testid="test-run-form">
          <SeverityLevelPicker value={severity} onChange={setSeverity} disabled={start.isPending} />
          <div>
            <Button
              disabled={start.isPending}
              onClick={() => {
                startedFrom.current = source;
                start.mutate({
                  destinationId: destination.id,
                  data: {
                    source: testSource(source),
                    ...(severity === "" ? {} : { severity_level: severity }),
                  },
                });
              }}
            >
              {start.isPending ? t("destinationTest.run.starting") : t("destinationTest.run.start")}
            </Button>
          </div>
        </div>
      )}
      {/* One live region, which stays mounted, announces each step's outcome and how the run ended. */}
      <div role="status" aria-live="polite" className="sr-only">
        {end !== null
          ? runEndText(t, end)
          : last !== undefined &&
            `${testRunStepName(t, last.name)}: ${stepOutcome(t, last, destination.type)}`}
      </div>
      {problem !== null && (
        <div
          className="rounded-lg border border-destructive/40 px-4 py-2.5 text-sm wrap-anywhere text-destructive"
          role="alert"
          data-testid="test-run-error"
        >
          {problem}
        </div>
      )}
      {end !== null && (
        <p
          className="rounded-lg border bg-card px-4 py-2.5 text-sm wrap-anywhere"
          data-testid="test-run-ended"
        >
          {runEndText(t, end)}
        </p>
      )}
      {run !== null && (
        <>
          <p className="text-sm wrap-anywhere text-muted-foreground" data-testid="test-run-source">
            {t("destinationTest.run.source", {
              source: sourceText(t, run.source),
              level: severityLabel(t, run.severity),
            })}
          </p>
          <ol key={run.id} className="flex min-w-0 flex-col gap-3" data-testid="test-run-steps">
            {run.steps.map((s, index) => (
              <li key={`${s.name}-${index}`} className="min-w-0">
                <DestinationTestStep
                  step={s}
                  type={destination.type}
                  presses={presses.filter((p) => p.step === s.name)}
                />
              </li>
            ))}
          </ol>
          {alive && failed && (
            <p className="text-sm wrap-anywhere text-destructive" data-testid="test-run-failed">
              {t("destinationTest.run.failed")}
            </p>
          )}
          {alive && (
            <div className="flex flex-wrap items-center gap-3" data-testid="test-run-actions">
              {failed ? (
                <Button
                  disabled={busy}
                  onClick={() => step.mutate({ destinationId: destination.id, runId })}
                >
                  {t("destinationTest.run.tryAgain")}
                </Button>
              ) : (
                next !== null && (
                  <Button
                    disabled={busy}
                    onClick={() => step.mutate({ destinationId: destination.id, runId })}
                  >
                    {nextStepLabel(t, next)}
                  </Button>
                )
              )}
              <Button
                variant="outline"
                disabled={busy}
                onClick={() => ending.mutate({ destinationId: destination.id, runId })}
              >
                {ending.isPending ? t("destinationTest.run.ending") : t("destinationTest.run.end")}
              </Button>
              {step.isPending && (
                <span className="text-sm text-muted-foreground" data-testid="test-run-making">
                  {t("destinationTest.run.making")}
                </span>
              )}
            </div>
          )}
          {messenger && <PressesNote type={destination.type} presses={presses} />}
        </>
      )}
    </div>
  );
}
