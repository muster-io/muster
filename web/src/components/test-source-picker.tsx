// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// What a Destination test or preview is built from (C-16.FR-1, FR-4): the built-in example, the default, or a recent
// Alert Group of one of the Destination's Routes by its #N and title, in a native select. A search narrows the Alert
// Groups by #N or text; the list covers the Alert Groups of the last 7 days (alert_group.list_range) of every status.
// Without alert-groups:read, or without a Route, only the example is offered. When a test or a preview was refused
// because the chosen Alert Group is no longer offered, the selector says so under it until another source is chosen.
// The step-by-step test takes a Severity level beside the source (C-42.FR-1): the source's by default, or one chosen;
// so do the Escalation chains of the test (C-42.FR-7), with a level of their own.

import { keepPreviousData, useQuery } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useId, useState } from "react";
import { useTranslation } from "react-i18next";

import { listAlertGroups } from "../api/gen/endpoints/alert-groups/alert-groups";
import type { AlertGroupStatus, SeverityLevel, TestSource } from "../api/gen/model";
import { problemText } from "../lib/api";
import { useCan } from "./app-shell";
import { severityLabel } from "./integration-alerts";
import { useDebounced } from "./template-preview";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOptGroup, NativeSelectOption } from "./ui/native-select";

/** What a test or a preview is built from; an Alert Group keeps its #N and title for the select. */
export type PickedSource =
  | { kind: "example" }
  | { kind: "alert_group"; id: string; number: number; title: string };

export const EXAMPLE: PickedSource = { kind: "example" };

/** The TestSource of the API for a picked source. */
export function testSource(source: PickedSource): TestSource {
  return source.kind === "example"
    ? { kind: "example" }
    : { kind: "alert_group", alert_group_id: source.id };
}

/** The first part of the query key of the offered Alert Groups. */
export const TEST_SOURCE_QUERY = "test-source-picker";

/** How many Alert Groups the select offers. */
const ALERT_GROUPS = 20;
const ALL_STATUSES: AlertGroupStatus[] = ["firing", "acknowledged", "snoozed", "resolved"];
const SEARCH_DELAY_MS = 300;

function optionText(g: { number: number; title: string }): string {
  return `#${g.number} ${g.title}`;
}

/** How a source picked for a run or a play is named once it started: "Example" or "#12 DiskFull". */
export function sourceText(t: TFunction, source: PickedSource): string {
  return source.kind === "example" ? t("destinationTest.source.example") : optionText(source);
}

/** The Severity level of a step-by-step test; "" for the source's own. */
export type PickedSeverity = SeverityLevel | "";

const SEVERITY_LEVELS: readonly SeverityLevel[] = ["critical", "warning", "info"];

/**
 * The Severity level beside the source: the source's by default, or critical, warning or info; the hint says what it
 * is the level of, the Test message's unless the caller names another.
 */
export function SeverityLevelPicker({
  value,
  onChange,
  disabled = false,
  hint,
}: {
  value: PickedSeverity;
  onChange: (level: PickedSeverity) => void;
  disabled?: boolean;
  hint?: string;
}) {
  const { t } = useTranslation();
  const id = useId();
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <Label htmlFor={id}>{t("destinationTest.severity.label")}</Label>
      <NativeSelect
        id={id}
        className="w-full max-w-sm min-w-0"
        aria-describedby={`${id}-hint`}
        value={value}
        disabled={disabled}
        onChange={(e) => {
          const picked = SEVERITY_LEVELS.find((level) => level === e.target.value);
          onChange(picked ?? "");
        }}
        data-testid="test-severity-select"
      >
        <NativeSelectOption value="">{t("destinationTest.severity.source")}</NativeSelectOption>
        {SEVERITY_LEVELS.map((level) => (
          <NativeSelectOption key={level} value={level}>
            {severityLabel(t, level)}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      <p id={`${id}-hint`} className="text-sm text-muted-foreground">
        {hint ?? t("destinationTest.severity.hint")}
      </p>
    </div>
  );
}

export function TestSourcePicker({
  routeIds,
  value,
  onChange,
  gone = false,
}: {
  /** The Destination's Routes, whose Alert Groups are offered. */
  routeIds: string[];
  value: PickedSource;
  onChange: (source: PickedSource) => void;
  /** The Alert Group chosen before was no longer offered, and the selector returned to the example. */
  gone?: boolean;
}) {
  const { t } = useTranslation();
  const id = useId();
  const canAlertGroups = useCan("alert-groups:read");
  const [search, setSearch] = useState("");
  const q = useDebounced(search.trim(), search.trim(), SEARCH_DELAY_MS);
  const offersGroups = canAlertGroups && routeIds.length > 0;
  const groups = useQuery({
    queryKey: [TEST_SOURCE_QUERY, routeIds, q],
    queryFn: ({ signal }) =>
      listAlertGroups(
        { limit: ALERT_GROUPS, status: ALL_STATUSES, route: routeIds, q: q === "" ? undefined : q },
        { signal },
      ),
    enabled: offersGroups,
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  });
  const items = groups.data?.items ?? [];
  // The chosen Alert Group stays in the select while a search shows others.
  const chosen =
    value.kind === "alert_group" && !items.some((g) => g.id === value.id) ? value : null;
  const hintId = `${id}-hint`;
  let hint: string;
  if (!canAlertGroups) {
    hint = t("destinationTest.source.exampleOnly");
  } else if (routeIds.length === 0) {
    hint = t("destinationTest.source.noRoutes");
  } else {
    hint = t("destinationTest.source.hint");
  }
  return (
    <div className="flex min-w-0 flex-col gap-2" data-testid="test-source-picker">
      <div className="flex min-w-0 flex-col gap-1.5">
        <Label htmlFor={`${id}-select`}>{t("destinationTest.source.label")}</Label>
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <NativeSelect
            id={`${id}-select`}
            className="w-full max-w-sm min-w-0"
            aria-describedby={hintId}
            value={value.kind === "example" ? "example" : value.id}
            onChange={(e) => {
              const picked = e.target.value;
              if (picked === "example") {
                onChange(EXAMPLE);
                return;
              }
              const g = items.find((x) => x.id === picked);
              if (g !== undefined) {
                onChange({ kind: "alert_group", id: g.id, number: g.number, title: g.title });
              }
            }}
            data-testid="test-source-select"
          >
            <NativeSelectOption value="example">
              {t("destinationTest.source.example")}
            </NativeSelectOption>
            {(chosen !== null || items.length > 0) && (
              <NativeSelectOptGroup label={t("destinationTest.source.alertGroups")}>
                {chosen !== null && (
                  <NativeSelectOption value={chosen.id}>{optionText(chosen)}</NativeSelectOption>
                )}
                {items.map((g) => (
                  <NativeSelectOption key={g.id} value={g.id}>
                    {optionText(g)}
                  </NativeSelectOption>
                ))}
              </NativeSelectOptGroup>
            )}
          </NativeSelect>
          {offersGroups && (
            <Input
              type="search"
              className="w-full max-w-56 min-w-0"
              aria-label={t("destinationTest.source.search")}
              placeholder={t("destinationTest.source.searchPlaceholder")}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          )}
        </div>
      </div>
      <p id={hintId} className="text-sm text-muted-foreground">
        {hint}
      </p>
      {/* Stays mounted, so that a change of its text is announced. */}
      <p className="text-sm text-muted-foreground empty:hidden" role="status">
        {offersGroups && groups.isError && problemText(t, groups.error)}
        {offersGroups &&
          groups.isSuccess &&
          items.length === 0 &&
          (q === "" ? t("destinationTest.source.none") : t("destinationTest.source.noMatch"))}
      </p>
      {gone && (
        <p
          className="text-sm wrap-anywhere text-destructive"
          role="alert"
          data-testid="test-source-gone"
        >
          {t("destinationTest.errors.unknownAlertGroup")}
        </p>
      )}
    </div>
  );
}
