// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The period and the filters of the statistics page (C-09.FR-30), which the dashboard of the Home page shares (C-40.FR-2).
// The period is a preset or whole days of a custom range. The filters are Routes, Integrations, Severity level, Urgent,
// Team with "My Teams", Reopened, label Matchers and "Acknowledged first by", the pickers of the Alert Group list. They
// apply to every view and live in the URL. The list's other filters — resolved by, Owner, Assignee, snoozed with no end,
// Delivery problem and Unclaimed — are not offered. "Acknowledged first by" names a User only (C-09.FR-27): "Anyone",
// "Me" and the Users of the directory, never a Service account; the dashboard says under it what it does not apply to.

import type { TFunction } from "i18next";
import { useId } from "react";
import { useTranslation } from "react-i18next";

import { useListIntegrations } from "../api/gen/endpoints/integrations/integrations";
import { useListRoutes } from "../api/gen/endpoints/routes/routes";
import { SeverityLevel } from "../api/gen/model";
import {
  DEFAULT_PERIOD,
  ME,
  PERIODS,
  type Period,
  type PeriodFilterSearch,
  STATISTICS_FILTER_KEYS,
  activeFilterCount,
} from "../lib/statistics-search";
import { dayIn } from "../lib/time";
import { MultiPicker, OnePicker, flag, fromFlag, severityChoices } from "./alert-group-filters";
import { useCan } from "./app-shell";
import { LabelMatchersInput } from "./label-matchers-input";
import { UserFilter } from "./owner-filter";
import { TeamFilter } from "./team-filter";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";
import { cn } from "./ui/utils";

const DAY_MS = 24 * 60 * 60 * 1000;

/** The name of a period, such as "Last 7 days". */
export function periodLabel(t: TFunction, period: Period): string {
  switch (period) {
    case "7d":
      return t("statistics.period.last7Days");
    case "30d":
      return t("statistics.period.last30Days");
    case "90d":
      return t("statistics.period.last90Days");
    default:
      return t("statistics.period.custom");
  }
}

/** "Period": a preset, or a custom range of whole days with its two days. */
export function PeriodPicker({
  search,
  timeZone,
  onChange,
}: {
  search: PeriodFilterSearch;
  timeZone: string;
  onChange: (patch: Partial<PeriodFilterSearch>) => void;
}) {
  const { t } = useTranslation();
  const id = useId();
  const period = search.period ?? DEFAULT_PERIOD;
  return (
    <div className="flex min-w-0 flex-col gap-3">
      <div className="flex min-w-0 flex-col gap-1.5">
        <Label htmlFor={`${id}-period`}>{t("statistics.period.label")}</Label>
        <NativeSelect
          id={`${id}-period`}
          className="w-full"
          value={period}
          onChange={(e) => {
            const next = PERIODS.find((p) => p === e.target.value);
            if (next === undefined) {
              return;
            }
            if (next !== "custom") {
              onChange({
                period: next === DEFAULT_PERIOD ? undefined : next,
                from: undefined,
                to: undefined,
              });
              return;
            }
            // A custom period starts as the last 7 days, so that the inputs are never empty.
            const now = Date.now();
            onChange({
              period: "custom",
              from: dayIn(new Date(now - 6 * DAY_MS), timeZone),
              to: dayIn(new Date(now), timeZone),
            });
          }}
        >
          {PERIODS.map((p) => (
            <NativeSelectOption key={p} value={p}>
              {periodLabel(t, p)}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      </div>
      {period === "custom" && (
        <div className="grid min-w-0 gap-3 sm:grid-cols-2">
          {(["from", "to"] as const).map((bound) => (
            <div key={bound} className="flex min-w-0 flex-col gap-1.5">
              <Label htmlFor={`${id}-${bound}`}>
                {bound === "from" ? t("statistics.period.from") : t("statistics.period.to")}
              </Label>
              <Input
                id={`${id}-${bound}`}
                type="date"
                className="min-w-0"
                value={search[bound] ?? ""}
                onChange={(e) => {
                  const value = e.target.value;
                  if (value === "" || /^\d{4}-\d{2}-\d{2}$/.test(value)) {
                    onChange({ [bound]: value === "" ? undefined : value });
                  }
                }}
              />
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

export interface StatisticsFiltersProps {
  search: PeriodFilterSearch;
  onChange: (patch: Partial<PeriodFilterSearch>) => void;
  /** Applies new Matchers after the server checked them; a refusal is thrown and shown under the field. */
  applyMatchers: (next: string[]) => Promise<void>;
  /** The error of the statistics, shown under the label Matchers when it is about them. */
  problem?: unknown;
  /** What "Acknowledged first by" does not apply to, said under it; nothing by default. */
  firstAcknowledgedByHint?: string;
  /** One filter under the other, as in a side panel or a sheet, or side by side in a grid that wraps. */
  layout?: "column" | "grid";
}

export function StatisticsFilters({
  search,
  onChange,
  applyMatchers,
  problem,
  firstAcknowledgedByHint,
  layout = "column",
}: StatisticsFiltersProps) {
  const { t } = useTranslation();
  const id = useId();
  const canRoutes = useCan("routes:read");
  const canIntegrations = useCan("integrations:read");
  const routes = useListRoutes(undefined, { query: { enabled: canRoutes } });
  const integrations = useListIntegrations({ limit: 500 }, { query: { enabled: canIntegrations } });
  return (
    <div
      className={cn(
        "min-w-0 gap-4",
        layout === "grid"
          ? "grid items-start sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4"
          : "flex flex-col",
      )}
      data-testid="statistics-filters"
    >
      {(canRoutes || search.route !== undefined) && (
        <MultiPicker
          testId="filter-route"
          label={t("alertGroups.filters.route")}
          placeholder={t("alertGroups.filters.addRoute")}
          choices={(routes.data?.items ?? []).map((r) => ({ value: r.id, label: r.name }))}
          value={search.route ?? []}
          onChange={(next) => onChange({ route: next.length > 0 ? next : undefined })}
        />
      )}
      {(canIntegrations || search.integration !== undefined) && (
        <MultiPicker
          testId="filter-integration"
          label={t("alertGroups.filters.integration")}
          placeholder={t("alertGroups.filters.addIntegration")}
          choices={(integrations.data?.items ?? []).map((i) => ({ value: i.id, label: i.name }))}
          value={search.integration ?? []}
          onChange={(next) => onChange({ integration: next.length > 0 ? next : undefined })}
        />
      )}
      <MultiPicker
        testId="filter-severity"
        label={t("alertGroups.filters.severity")}
        placeholder={t("alertGroups.filters.addSeverity")}
        choices={severityChoices(t)}
        value={search.severity ?? []}
        onChange={(next) =>
          onChange({
            severity:
              next.length > 0
                ? Object.values(SeverityLevel).filter((l) => next.includes(l))
                : undefined,
          })
        }
      />
      <OnePicker
        label={t("alertGroups.filters.urgent")}
        choices={[
          { value: "", label: t("alertGroups.filters.any") },
          { value: "yes", label: t("alertGroups.filters.urgentOnly") },
          { value: "no", label: t("alertGroups.filters.notUrgent") },
        ]}
        value={flag(search.urgent)}
        onChange={(next) => onChange({ urgent: fromFlag(next) })}
      />
      <TeamFilter value={search.team} onChange={(team) => onChange({ team })} />
      <OnePicker
        label={t("alertGroups.filters.reopened")}
        choices={[
          { value: "", label: t("alertGroups.filters.any") },
          { value: "yes", label: t("alertGroups.filters.reopenedOnly") },
          { value: "no", label: t("alertGroups.filters.neverReopened") },
        ]}
        value={flag(search.reopened)}
        onChange={(next) => onChange({ reopened: fromFlag(next) })}
      />
      <LabelMatchersInput
        id={`${id}-matchers`}
        value={search.label ?? []}
        onChange={applyMatchers}
        problem={problem}
      />
      <div className="flex min-w-0 flex-col gap-1.5">
        <UserFilter
          value={search.first_acknowledged_by}
          onChange={(next) => onChange({ first_acknowledged_by: next })}
          label={t("statistics.filters.firstAcknowledgedBy")}
          searchLabel={t("alertGroups.filters.ownerSearch")}
          specials={[{ value: ME, label: t("statistics.filters.me") }]}
          testId="filter-first-acknowledged-by"
        />
        {firstAcknowledgedByHint !== undefined && (
          <p className="text-xs text-muted-foreground" data-testid="first-acknowledged-by-hint">
            {firstAcknowledgedByHint}
          </p>
        )}
      </div>
      {activeFilterCount(search) > 0 && (
        <div>
          <Button
            variant="outline"
            onClick={() =>
              onChange(Object.fromEntries(STATISTICS_FILTER_KEYS.map((k) => [k, undefined])))
            }
          >
            {t("alertGroups.filters.clear")}
          </Button>
        </div>
      )}
    </div>
  );
}
