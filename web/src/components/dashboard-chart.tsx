// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Volume and times per day" of the dashboard of the Home page (C-40.FR-5): a bar per day of start, as long as its
// number of Alert Groups and split into the critical ones (C-26.FR-8) and those below critical, with the median time to
// acknowledge and the median time to resolve of the day beside it; a period of one day goes by hour. Every day or hour
// of the period has its row, those without Alert Groups too. As on the statistics page, the bars are SVG rectangles
// sized by attributes, so the chart needs no style element and no style attribute under the Content Security Policy of
// the app listener, and the chart is a table, so the numbers it draws are also its text alternative. It scrolls inside
// its own region, so that a phone does not scroll sideways.

import { useTranslation } from "react-i18next";

import type { AlertGroupStatistics, DurationStats } from "../api/gen/model";
import { type PeriodQuery, chartDays, chartHours, selection } from "../lib/dashboard";
import { useTimeFormat } from "../lib/time";
import { DashboardPart, useDashboardRead } from "./dashboard-part";
import { barPercent, durationText } from "./statistics-chart";

interface Row {
  key: string;
  /** The day (YYYY-MM-DD) or the start of the hour (an instant). */
  at: string;
  label: string;
  total: number;
  critical: number;
  ack: DurationStats;
  resolve: DurationStats;
}

/** The widths of the two parts of a bar, in percent of the longest bar; a part with Alert Groups always shows. */
export function barParts(
  total: number,
  critical: number,
  max: number,
): { critical: number; below: number } {
  const width = barPercent(total, max);
  if (width === 0) {
    return { critical: 0, below: 0 };
  }
  const below = total - critical;
  let part = Math.round((width * critical) / total);
  if (critical > 0 && part === 0) {
    part = 1;
  }
  if (below > 0 && part === width) {
    part = width - 1;
  }
  return { critical: part, below: width - part };
}

function median(stats: DurationStats): number | null | undefined {
  return stats.count > 0 ? stats.median_seconds : null;
}

function Swatch({ className }: { className: string }) {
  return (
    <svg viewBox="0 0 10 10" width="10" height="10" aria-hidden="true" className="shrink-0">
      <rect x="0" y="0" width="10" height="10" rx="2" className={className} />
    </svg>
  );
}

/** The chart of a read of the whole selection, in the time zone of the read. */
export function VolumeChart({
  statistics,
  timeZone,
}: {
  statistics: AlertGroupStatistics;
  timeZone: string;
}) {
  const { t } = useTranslation();
  const { date, time } = useTimeFormat();
  const item = selection(statistics);
  if (item.alert_group_count === 0) {
    return (
      <p className="text-sm text-muted-foreground" data-testid="dashboard-chart-empty">
        {t("dashboard.empty")}
      </p>
    );
  }
  const hourly = item.per_hour !== undefined;
  const rows: Row[] = hourly
    ? chartHours(item.per_hour ?? [], statistics, timeZone).map((h) => ({
        key: h.hour,
        at: h.hour,
        label: time(h.hour),
        total: h.alert_group_count,
        critical: h.critical_count,
        ack: h.time_to_acknowledge,
        resolve: h.time_to_resolve,
      }))
    : chartDays(item.per_day, statistics, timeZone).map((d) => ({
        key: d.date,
        at: d.date,
        label: date(d.date),
        total: d.alert_group_count,
        critical: d.critical_count,
        ack: d.time_to_acknowledge,
        resolve: d.time_to_resolve,
      }));
  const max = Math.max(...rows.map((r) => r.total));
  const critical = rows.reduce((sum, r) => sum + r.critical, 0);
  const caption = hourly ? t("dashboard.chart.captionHours") : t("dashboard.chart.captionDays");
  const head = "sticky top-0 bg-card py-1 pr-3 font-medium whitespace-nowrap";
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <p className="text-sm" data-testid="dashboard-chart-summary">
        {t("dashboard.chart.summary", {
          groups: t("dashboard.chart.groups", { count: item.alert_group_count }),
          critical: t("dashboard.chart.critical", { count: critical }),
          below: t("dashboard.chart.below", { count: item.alert_group_count - critical }),
        })}
      </p>
      <ul
        className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground"
        aria-hidden="true"
      >
        <li className="flex items-center gap-1.5">
          <Swatch className="fill-destructive" />
          {t("dashboard.chart.criticalColumn")}
        </li>
        <li className="flex items-center gap-1.5">
          <Swatch className="fill-primary" />
          {t("dashboard.chart.belowColumn")}
        </li>
      </ul>
      <div
        className="max-h-96 overflow-auto rounded-md outline-none focus-visible:ring-2 focus-visible:ring-ring"
        role="region"
        aria-label={caption}
        tabIndex={0}
        data-testid="dashboard-chart-region"
      >
        <table
          className="w-full min-w-[36rem] border-collapse text-left text-sm"
          data-testid="dashboard-chart"
        >
          <caption className="sr-only">{caption}</caption>
          <thead>
            <tr className="text-muted-foreground">
              <th scope="col" className={head}>
                {hourly ? t("dashboard.chart.hour") : t("dashboard.chart.day")}
              </th>
              <th scope="col" className={`${head} w-full min-w-28`}>
                {t("dashboard.figures.alertGroups")}
              </th>
              <th scope="col" className={head}>
                {t("dashboard.chart.criticalColumn")}
              </th>
              <th scope="col" className={head}>
                {t("dashboard.chart.belowColumn")}
              </th>
              <th scope="col" className={head}>
                {t("dashboard.chart.ackMedian")}
              </th>
              <th scope="col" className={`${head} pr-0`}>
                {t("dashboard.chart.resolveMedian")}
              </th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => {
              const parts = barParts(row.total, row.critical, max);
              return (
                <tr key={row.key} className="border-t" data-testid="dashboard-chart-row">
                  <th scope="row" className="py-1.5 pr-3 font-normal whitespace-nowrap">
                    <time dateTime={row.at}>{row.label}</time>
                  </th>
                  <td className="py-1.5 pr-6">
                    <div className="flex items-center gap-2">
                      <svg
                        viewBox="0 0 100 10"
                        preserveAspectRatio="none"
                        className="h-3 min-w-0 flex-1"
                        aria-hidden="true"
                        data-testid="dashboard-chart-bar"
                      >
                        <rect
                          x="0"
                          y="0"
                          height="10"
                          width={parts.critical}
                          className="fill-destructive"
                          data-testid="bar-critical"
                        />
                        <rect
                          x={parts.critical}
                          y="0"
                          height="10"
                          width={parts.below}
                          className="fill-primary"
                          data-testid="bar-below"
                        />
                      </svg>
                      <span
                        className="w-8 shrink-0 text-right tabular-nums"
                        data-testid="chart-total"
                      >
                        {row.total}
                      </span>
                    </div>
                  </td>
                  <td className="py-1.5 pr-3 tabular-nums" data-testid="chart-critical">
                    {row.critical}
                  </td>
                  <td className="py-1.5 pr-3 tabular-nums" data-testid="chart-below">
                    {row.total - row.critical}
                  </td>
                  <td
                    className="py-1.5 pr-3 whitespace-nowrap tabular-nums"
                    data-testid="chart-ack"
                  >
                    {durationText(t, median(row.ack))}
                  </td>
                  <td className="py-1.5 whitespace-nowrap tabular-nums" data-testid="chart-resolve">
                    {durationText(t, median(row.resolve))}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </div>
  );
}

/** "Volume and times per day": the part of the chart. */
export function DashboardChart({ query, timeZone }: { query: PeriodQuery; timeZone: string }) {
  const { t } = useTranslation();
  const read = useDashboardRead(query);
  return (
    <DashboardPart
      title={t("dashboard.chart.title")}
      hint={t("dashboard.chart.hint", { timeZone })}
      reads={[read]}
      testId="dashboard-chart-part"
    >
      {() =>
        read.data === undefined ? null : (
          <VolumeChart statistics={read.data.current} timeZone={timeZone} />
        )
      }
    </DashboardPart>
  );
}
