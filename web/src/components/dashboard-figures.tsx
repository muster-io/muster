// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The figures of the dashboard of the Home page (C-40.FR-4, FR-9): "Alert Groups" that started in the period, "Time to
// acknowledge" and "Time to resolve" with their median and 95th percentile, each with its change against the period of
// the same length just before it, in a neutral colour that judges no change as good or bad; and "Open now", the open
// Alert Groups that match the filters whatever the period, each number a link to the Alert Group list. A figure without
// data shows "—", never 0 minutes, and a period without Alert Groups says so.

import { Link } from "@tanstack/react-router";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";

import type { DurationStats } from "../api/gen/model";
import {
  type OpenNowKind,
  type PeriodQuery,
  countChange,
  countsQuery,
  durationChange,
  durationChangeText,
  openCount,
  openNowParams,
  openNowSearch,
  percentChangeText,
  previousPeriodText,
  selection,
} from "../lib/dashboard";
import type { PeriodFilterSearch } from "../lib/statistics-search";
import { DashboardPart, useDashboardRead } from "./dashboard-part";
import { durationText } from "./statistics-chart";

/** A median or a 95th percentile, or "—" when nothing was measured. */
function measured(t: TFunction, stats: DurationStats, value: "median" | "p95"): string {
  if (stats.count <= 0) {
    return t("statistics.none");
  }
  return durationText(t, value === "median" ? stats.median_seconds : stats.p95_seconds);
}

/** The change of a figure against the previous period, in a neutral colour; nothing when there is no change to show. */
export function FigureChange({ change, search }: { change?: string; search: PeriodFilterSearch }) {
  const { t } = useTranslation();
  if (change === undefined) {
    return null;
  }
  return (
    <p className="text-xs text-muted-foreground" data-testid="figure-change">
      <span className="font-medium text-foreground tabular-nums" data-testid="figure-change-value">
        {change}
      </span>{" "}
      {previousPeriodText(t, search)}
    </p>
  );
}

/** "Alert Groups": how many started in the period, with the change in percent. */
export function AlertGroupsFigure({
  query,
  search,
}: {
  query: PeriodQuery;
  search: PeriodFilterSearch;
}) {
  const { t, i18n } = useTranslation();
  const read = useDashboardRead(query);
  return (
    <DashboardPart
      title={t("dashboard.figures.alertGroups")}
      hint={t("dashboard.figures.alertGroupsHint")}
      reads={[read]}
      error={read.data?.previousError}
      testId="figure-alert-groups"
    >
      {() => {
        if (read.data?.previous === undefined) {
          return null;
        }
        const now = selection(read.data.current);
        const before = selection(read.data.previous);
        const change = countChange(now.alert_group_count, before.alert_group_count);
        return (
          <div className="flex flex-col gap-1">
            <p className="text-3xl font-semibold tabular-nums" data-testid="figure-value">
              {new Intl.NumberFormat(i18n.resolvedLanguage ?? "en").format(now.alert_group_count)}
            </p>
            <FigureChange
              change={change === undefined ? undefined : percentChangeText(t, change)}
              search={search}
            />
            {now.alert_group_count === 0 && (
              <p className="text-sm text-muted-foreground" data-testid="dashboard-empty">
                {t("dashboard.empty")}
              </p>
            )}
          </div>
        );
      }}
    </DashboardPart>
  );
}

/** "Time to acknowledge" or "Time to resolve": the median and the 95th percentile, with the change of the median. */
export function TimeFigure({
  kind,
  query,
  search,
}: {
  kind: "acknowledge" | "resolve";
  query: PeriodQuery;
  search: PeriodFilterSearch;
}) {
  const { t } = useTranslation();
  const read = useDashboardRead(query);
  const ack = kind === "acknowledge";
  return (
    <DashboardPart
      title={ack ? t("dashboard.figures.timeToAcknowledge") : t("dashboard.figures.timeToResolve")}
      hint={
        ack
          ? t("dashboard.figures.timeToAcknowledgeHint")
          : t("dashboard.figures.timeToResolveHint")
      }
      reads={[read]}
      error={read.data?.previousError}
      testId={ack ? "figure-time-to-acknowledge" : "figure-time-to-resolve"}
    >
      {() => {
        if (read.data?.previous === undefined) {
          return null;
        }
        const now = selection(read.data.current);
        const before = selection(read.data.previous);
        const stats = ack ? now.time_to_acknowledge : now.time_to_resolve;
        const previous = ack ? before.time_to_acknowledge : before.time_to_resolve;
        const change = durationChange(stats, previous, before.alert_group_count);
        return (
          <div className="flex flex-col gap-1">
            <p className="flex flex-wrap items-baseline gap-x-2">
              <span className="text-3xl font-semibold tabular-nums" data-testid="figure-value">
                {measured(t, stats, "median")}
              </span>
              <span className="text-sm text-muted-foreground">{t("dashboard.figures.median")}</span>
            </p>
            <p className="flex flex-wrap items-baseline gap-x-2 text-sm">
              <span className="text-muted-foreground">{t("dashboard.figures.p95")}</span>
              <span className="font-medium tabular-nums" data-testid="figure-p95">
                {measured(t, stats, "p95")}
              </span>
            </p>
            <FigureChange
              change={change === undefined ? undefined : durationChangeText(t, change)}
              search={search}
            />
          </div>
        );
      }}
    </DashboardPart>
  );
}

/** "Open now": Firing, Acknowledged, Snoozed and Unclaimed, each a link to the Alert Group list. */
export function OpenNowFigure({ search }: { search: PeriodFilterSearch }) {
  const { t } = useTranslation();
  const params = openNowParams(search);
  const counts = useDashboardRead(countsQuery(params));
  const unclaimed = useDashboardRead(countsQuery({ ...params, unclaimed: true }));
  const entries: { kind: OpenNowKind; label: string; count: number }[] = [
    { kind: "firing", label: t("alertGroups.tabs.firing"), count: counts.data?.firing ?? 0 },
    {
      kind: "acknowledged",
      label: t("alertGroups.tabs.acknowledged"),
      count: counts.data?.acknowledged ?? 0,
    },
    { kind: "snoozed", label: t("alertGroups.tabs.snoozed"), count: counts.data?.snoozed ?? 0 },
    {
      kind: "unclaimed",
      label: t("alertGroups.unclaimed"),
      count: unclaimed.data === undefined ? 0 : openCount(unclaimed.data),
    },
  ];
  return (
    <DashboardPart
      title={t("dashboard.figures.openNow")}
      hint={t("dashboard.figures.openNowHint")}
      reads={[counts, unclaimed]}
      testId="figure-open-now"
    >
      {() => (
        <ul className="grid grid-cols-2 gap-2">
          {entries.map((entry) => (
            <li key={entry.kind} className="min-w-0">
              <Link
                to="/alert-groups"
                search={openNowSearch(search, entry.kind)}
                className="flex min-w-0 flex-col rounded-md border px-3 py-2 outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
                data-testid={`open-now-${entry.kind}`}
              >
                <span className="text-2xl font-semibold tabular-nums" data-testid="open-now-count">
                  {entry.count}
                </span>
                <span className="text-xs wrap-anywhere text-muted-foreground">{entry.label}</span>
              </Link>
            </li>
          ))}
        </ul>
      )}
    </DashboardPart>
  );
}
