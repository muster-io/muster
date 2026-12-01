// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Noisy alerts" of the dashboard of the Home page (C-40.FR-7, FR-9): the titles with the most Alert Groups in the
// period, as the server orders them, each with "Alert Groups", "Reopens", "Never acknowledged", "Median time to resolve"
// ("—" for none) and the Routes they came through. A title is a link to the Alert Group list searched by it with the
// dashboard's filters and the time range of the period; the list has no filter by exact title, and the hint says what
// the search also matches. No title with more than one Alert Group says so. The table scrolls inside its own region,
// so that a phone does not scroll sideways.

import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import type { AlertTitleStatistics } from "../api/gen/model";
import { NOISY_ALERTS, noisyTitleSearch, titleStatisticsQuery } from "../lib/dashboard";
import type { PeriodFilterSearch } from "../lib/statistics-search";
import { DashboardPart, useDashboardRead } from "./dashboard-part";
import { durationText } from "./statistics-chart";

/** The table of a read of "Noisy alerts", whose titles open the list with the dashboard's filters. */
export function NoisyTable({
  statistics,
  search,
}: {
  statistics: AlertTitleStatistics;
  search: PeriodFilterSearch;
}) {
  const { t } = useTranslation();
  if (statistics.items.length === 0) {
    return (
      <p className="text-sm text-muted-foreground" data-testid="noisy-empty">
        {t("dashboard.noisy.empty")}
      </p>
    );
  }
  const title = t("dashboard.noisy.title");
  const head = "px-3 py-2 align-bottom font-medium whitespace-nowrap text-muted-foreground";
  const cell = "px-3 py-2 text-right tabular-nums";
  return (
    <div
      className="overflow-x-auto rounded-md border outline-none focus-visible:ring-2 focus-visible:ring-ring"
      role="region"
      aria-label={title}
      tabIndex={0}
      data-testid="noisy-region"
    >
      <table
        className="w-full min-w-[40rem] border-collapse text-left text-sm"
        data-testid="noisy-table"
      >
        <caption className="sr-only">
          {t("dashboard.noisy.caption", { count: statistics.items.length })}
        </caption>
        <thead className="bg-muted/50">
          <tr>
            <th scope="col" className={`${head} min-w-48`}>
              {t("alertGroups.columns.title")}
            </th>
            <th scope="col" className={`${head} text-right`}>
              {t("statistics.columns.alertGroups")}
            </th>
            <th scope="col" className={`${head} text-right`}>
              {t("dashboard.noisy.reopens")}
            </th>
            <th scope="col" className={`${head} text-right`}>
              {t("dashboard.noisy.neverAcknowledged")}
            </th>
            <th scope="col" className={`${head} text-right`}>
              {t("dashboard.chart.resolveMedian")}
            </th>
            <th scope="col" className={`${head} min-w-32`}>
              {t("dashboard.noisy.routes")}
            </th>
          </tr>
        </thead>
        <tbody>
          {statistics.items.map((item) => (
            <tr key={item.title} className="border-t align-top" data-testid="noisy-row">
              <th scope="row" className="px-3 py-2 font-normal">
                <Link
                  to="/alert-groups"
                  search={noisyTitleSearch(search, item.title, statistics)}
                  className="font-medium wrap-anywhere text-primary underline-offset-4 hover:underline focus-visible:underline focus-visible:outline-none"
                  data-testid="noisy-title"
                >
                  {item.title}
                </Link>
              </th>
              <td className={cell} data-testid="noisy-count">
                {item.alert_group_count}
              </td>
              <td className={cell} data-testid="noisy-reopens">
                {item.reopen_count}
              </td>
              <td className={cell} data-testid="noisy-never-acknowledged">
                {item.never_acknowledged_count}
              </td>
              <td className={`${cell} whitespace-nowrap`} data-testid="noisy-resolve">
                {item.time_to_resolve.count > 0
                  ? durationText(t, item.time_to_resolve.median_seconds)
                  : t("statistics.none")}
              </td>
              <td className="px-3 py-2 wrap-anywhere" data-testid="noisy-routes">
                {item.routes.map((r) => r.name).join(", ")}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** "Noisy alerts": the part of the table, reading the period and the filters of the dashboard. */
export function DashboardNoisyTable({
  query,
  search,
}: {
  query: ReturnType<typeof titleStatisticsQuery>;
  search: PeriodFilterSearch;
}) {
  const { t } = useTranslation();
  const read = useDashboardRead(query);
  return (
    <DashboardPart
      title={t("dashboard.noisy.title")}
      hint={t("dashboard.noisy.hint", { count: NOISY_ALERTS })}
      reads={[read]}
      testId="dashboard-noisy-part"
    >
      {() =>
        read.data === undefined ? null : <NoisyTable statistics={read.data} search={search} />
      }
    </DashboardPart>
  );
}
