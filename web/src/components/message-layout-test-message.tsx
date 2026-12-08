// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Send test message" of the message layout editor (C-38.FR-17, AC-12; C-16.FR-1 as revised for L2): the unsaved
// layout, sent to a chosen Destination of the Route through the Destination test, built from the Alert Group the
// preview shows — of any Route, rendered as if this Route had taken it — or from the example. The test mentions
// nobody, changes no Desired state and no Route: the Route's open Root messages are not edited and its saved layout
// stays. The result shows each step with its outcome, a failed one with its class, and "Sent to {Destination}" once
// the message went out. Only Users with destinations:test see it.

import { useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  getGetDestinationQueryKey,
  getListDestinationsQueryKey,
  useTestDestination,
} from "../api/gen/endpoints/destinations/destinations";
import type {
  DestinationRef,
  DestinationTestRequest,
  DestinationTestResult,
  RouteMessageLayout,
} from "../api/gen/model";
import { problemText } from "../lib/api";
import { useCan } from "./app-shell";
import { TestResult } from "./destination-test-panel";
import type { PreviewSource } from "./message-layout-group-picker";
import { Button } from "./ui/button";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";

/** The request of a test message with the unsaved layout of the Route, from the source the preview shows. */
export function testMessageRequest(
  routeId: string,
  layout: RouteMessageLayout,
  source: PreviewSource,
): DestinationTestRequest {
  return {
    source:
      source.kind === "alert_group"
        ? { kind: "alert_group", alert_group_id: source.id }
        : { kind: "example" },
    message_layout: layout,
    route_id: routeId,
  };
}

/** "Sent to {Destination}" once the first step, the message itself, went out; null otherwise. */
export function sentText(
  t: TFunction,
  result: DestinationTestResult,
  destination: string,
): string | null {
  return result.steps[0]?.error_class === "none"
    ? t("routes.messageLayout.test.sent", { destination })
    : null;
}

export function MessageLayoutTestMessage({
  routeId,
  destinations,
  layout,
  source,
  disabled = false,
}: {
  routeId: string;
  /** The Route's Destinations, which a test message may go to. */
  destinations: readonly DestinationRef[];
  layout: RouteMessageLayout;
  /** What the preview shows; null while it is read. */
  source: PreviewSource | null;
  /** The draft cannot be sent as it is. */
  disabled?: boolean;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const canTest = useCan("destinations:test");
  const selectId = useId();
  const headingId = useId();
  // An outgoing webhook ignores the layout, so it has nothing to show of it.
  const offered = destinations.filter((d) => d.type !== "webhook");
  const [destinationId, setDestinationId] = useState(offered[0]?.id ?? "");
  // The name the result names, of the Destination it was sent to.
  const [sentTo, setSentTo] = useState("");
  const test = useTestDestination({
    mutation: {
      onSuccess: (_result, { destinationId: id }) => {
        // A successful test of a Broken Destination makes it healthy, which its pages show at once.
        void queryClient.invalidateQueries({ queryKey: getGetDestinationQueryKey(id) });
        void queryClient.invalidateQueries({ queryKey: getListDestinationsQueryKey() });
      },
    },
  });
  // A result belongs to the layout and the Alert Group it was sent with; another draft or source starts empty.
  const { reset } = test;
  const sentWith = JSON.stringify({ layout, source });
  const shownWith = useRef(sentWith);
  useEffect(() => {
    if (shownWith.current !== sentWith) {
      shownWith.current = sentWith;
      reset();
    }
  }, [sentWith, reset]);
  if (!canTest) {
    return null;
  }
  const chosen = offered.find((d) => d.id === destinationId);
  const sent = test.isSuccess ? sentText(t, test.data, sentTo) : null;
  const refusal = test.isError ? problemText(t, test.error) : null;
  return (
    <section
      aria-labelledby={headingId}
      className="flex min-w-0 flex-col gap-3 border-t pt-4"
      data-testid="layout-test-message"
    >
      <h3 id={headingId} className="text-sm font-semibold">
        {t("destinationTest.send")}
      </h3>
      <p className="text-sm text-muted-foreground">{t("routes.messageLayout.test.hint")}</p>
      {offered.length === 0 ? (
        <p className="text-sm text-muted-foreground" data-testid="layout-test-none">
          {t("routes.messageLayout.test.noDestinations")}
        </p>
      ) : (
        <div className="flex min-w-0 flex-wrap items-end gap-2">
          <div className="flex min-w-0 flex-col gap-1.5">
            <Label htmlFor={selectId}>{t("routes.messageLayout.test.destination")}</Label>
            <NativeSelect
              id={selectId}
              className="w-full max-w-xs min-w-0"
              value={destinationId}
              data-testid="layout-test-destination"
              onChange={(e) => {
                setDestinationId(e.target.value);
                test.reset();
              }}
            >
              {offered.map((d) => (
                <NativeSelectOption key={d.id} value={d.id}>
                  {d.name}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
          <Button
            type="button"
            disabled={disabled || source === null || chosen === undefined || test.isPending}
            data-testid="layout-test-send"
            onClick={() => {
              if (source === null || chosen === undefined) {
                return;
              }
              setSentTo(chosen.name);
              test.mutate({
                destinationId: chosen.id,
                data: testMessageRequest(routeId, layout, source),
              });
            }}
          >
            {test.isPending ? t("destinationTest.sending") : t("destinationTest.send")}
          </Button>
        </div>
      )}
      {/* One live region, which stays mounted, announces where the message went or why it was refused. */}
      <p role="status" aria-live="polite" className="sr-only">
        {sent ?? refusal ?? ""}
      </p>
      {sent !== null && (
        <p className="text-sm font-medium wrap-anywhere" data-testid="layout-test-sent">
          {sent}
        </p>
      )}
      {refusal !== null && (
        <p
          className="rounded-lg border border-destructive/40 px-4 py-2.5 text-sm wrap-anywhere text-destructive"
          data-testid="layout-test-error"
        >
          {refusal}
        </p>
      )}
      {test.isSuccess && <TestResult result={test.data} />}
    </section>
  );
}
