// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The dashboard of the Home page (C-40.FR-2, FR-4 to FR-8): what its parts ask the server for the period and the
// filters of the URL, the period of the same length just before it, the change of a figure against that period as
// "+150 %" or "−2 min", the search of the links of "Open now" and of the noisy titles to the Alert Group list, the days or
// hours of the chart with those without Alert Groups filled in, and the order of "Who was Paged". The server counts a
// preset period with its own clock, the business clock, so the previous period and the time range of a title's link
// follow the bounds it answered with, never the browser's clock.

import { TZDate } from "@date-fns/tz";
import { startOfHour } from "date-fns";
import type { TFunction } from "i18next";

import {
  getAlertGroupCounts,
  getAlertGroupStatistics,
  getAlertTitleStatistics,
  getGetAlertGroupCountsQueryKey,
  getPageStatistics,
} from "../api/gen/endpoints/alert-groups/alert-groups";
import type {
  AlertGroupCounts,
  AlertGroupStatistics,
  AlertGroupStatisticsItem,
  AlertTitleStatistics,
  DurationStats,
  GetAlertGroupCountsParams,
  GetAlertGroupStatisticsParams,
  GetAlertTitleStatisticsParams,
  GetPageStatisticsParams,
  PageStatistics,
  PageStatisticsItem,
  StatisticsDay,
  StatisticsHour,
} from "../api/gen/model";
import {
  type AlertGroupSearch,
  type AlertGroupTab,
  compact,
  textSearch,
} from "./alert-group-search";
import {
  DEFAULT_PERIOD,
  type PeriodFilterSearch,
  filterParams,
  periodDays,
  periodParams,
} from "./statistics-search";
import { dayIn, formatDuration, startOfDayIn } from "./time";

/** dashboard.refresh_interval: how often the parts are read again while the page is visible. */
export const DASHBOARD_REFRESH_MS = 5 * 60 * 1000;

/** dashboard.noisy_alerts: how many titles "Noisy alerts" lists at most, as the server answers them. */
export const NOISY_ALERTS = 10;

const HOUR_MS = 60 * 60 * 1000;
/** The minus sign of a change, as typography writes it. */
const MINUS = "−";
const NO_DURATION: DurationStats = { count: 0, median_seconds: null, p95_seconds: null };

/** The read of the statistics of the whole selection for the period of the URL, or why the period cannot be sent. */
export function dashboardStatisticsParams(
  search: PeriodFilterSearch,
  timeZone: string,
  now: number,
): GetAlertGroupStatisticsParams | "incomplete" | "invalid" {
  const period = periodParams(search, timeZone, now);
  if (typeof period === "string") {
    return period;
  }
  return compact({
    ...filterParams(search),
    ...period,
    group_by: "all" as const,
    time_zone: timeZone,
  });
}

/**
 * The period of the same length just before the one the server answered for: whole days of the time zone for a custom
 * period, so that a day on which the clock changes stays a day; for a preset, as long as the bounds the server answered.
 */
export function previousPeriod(
  search: PeriodFilterSearch,
  read: { from: string; to: string },
  timeZone: string,
): { from: string; to: string } {
  const days = periodDays(search);
  if ((search.period ?? DEFAULT_PERIOD) === "custom" && search.from !== undefined && days) {
    return {
      from: new Date(startOfDayIn(search.from, timeZone, -days).getTime()).toISOString(),
      to: new Date(startOfDayIn(search.from, timeZone).getTime()).toISOString(),
    };
  }
  const from = Date.parse(read.from);
  const length = Date.parse(read.to) - from;
  return { from: new Date(from - length).toISOString(), to: read.from };
}

/** The statistics of the period and of the period of the same length just before it. */
export type PeriodStatistics =
  | { current: AlertGroupStatistics; previous: AlertGroupStatistics; previousError?: undefined }
  | { current: AlertGroupStatistics; previous?: undefined; previousError: unknown };

/** The one item of the whole selection; a read without it counts nothing. */
export function selection(read: AlertGroupStatistics): AlertGroupStatisticsItem {
  return (
    read.items[0] ?? {
      subject: null,
      alert_group_count: 0,
      time_to_acknowledge: NO_DURATION,
      time_to_resolve: NO_DURATION,
      per_day: [],
    }
  );
}

/**
 * The query of the figures and of the chart: the period, then the period just before it, which the server's answer
 * bounds; a failed read of the previous period is kept beside the period's numbers, as the figures' failure alone. Its
 * key is the dashboard's own, so that no hint of the live stream reads it again (C-40.FR-8).
 */
export function periodStatisticsQuery(
  params: GetAlertGroupStatisticsParams,
  search: PeriodFilterSearch,
  timeZone: string,
) {
  return {
    queryKey: ["dashboard-statistics", params] as const,
    queryFn: async ({ signal }: { signal: AbortSignal }): Promise<PeriodStatistics> => {
      const current = await getAlertGroupStatistics(params, { signal });
      try {
        const previous = await getAlertGroupStatistics(
          { ...params, ...previousPeriod(search, current, timeZone) },
          { signal },
        );
        return { current, previous };
      } catch (err) {
        if (signal.aborted) {
          throw err;
        }
        // Only the figures compare with the previous period, so its failure is theirs; the chart keeps its numbers.
        return { current, previousError: err };
      }
    },
  };
}

/** The query of the statistics of the period and of the period before it, which the figures and the chart share. */
export type PeriodQuery = ReturnType<typeof periodStatisticsQuery>;

/** The filters of "Open now": those of the dashboard, with no period and without "Acknowledged first by". */
export function openNowParams(search: PeriodFilterSearch): GetAlertGroupCountsParams {
  return compact({
    route: search.route,
    integration: search.integration,
    severity: search.severity,
    urgent: search.urgent,
    team: search.team,
    reopened: search.reopened,
    label: search.label,
  });
}

/**
 * The query of a count of "Open now", under the key of the list's counts, so that the hints of the live stream that
 * read the list's counts again (lib/live.ts) read it again too.
 */
export function countsQuery(params: GetAlertGroupCountsParams) {
  return {
    queryKey: getGetAlertGroupCountsQueryKey(params),
    queryFn: ({ signal }: { signal: AbortSignal }): Promise<AlertGroupCounts> =>
      getAlertGroupCounts(params, { signal }),
  };
}

/** The open Alert Groups of a count: Firing, Acknowledged and Snoozed. */
export function openCount(counts: AlertGroupCounts): number {
  return counts.firing + counts.acknowledged + counts.snoozed;
}

/** What a number of "Open now" opens: a tab of the Alert Group list, or its filter Unclaimed. */
export type OpenNowKind =
  | Extract<AlertGroupTab, "firing" | "acknowledged" | "snoozed">
  | "unclaimed";

/** The filters of the links to the Alert Group list: the dashboard's, without "Acknowledged first by" (C-40.FR-2). */
function listFilters(search: PeriodFilterSearch): AlertGroupSearch {
  return {
    route: search.route,
    integration: search.integration,
    severity: search.severity,
    urgent: search.urgent,
    team: search.team,
    reopened: search.reopened,
    label: search.label,
  };
}

/** The view of the Alert Group list a number of "Open now" opens, with the dashboard's filters and no period. */
export function openNowSearch(search: PeriodFilterSearch, kind: OpenNowKind): AlertGroupSearch {
  const view = listFilters(search);
  return compact(kind === "unclaimed" ? { ...view, unclaimed: true } : { tab: kind, ...view });
}

/**
 * The view of the Alert Group list a noisy title opens (C-40.FR-7): searched by the title, with the dashboard's filters
 * and the time range of the period the server answered for. The list has no filter by exact title, so the search also
 * matches the Alert Groups whose title or summary only contains it, and the range those whose lifetime overlaps it.
 */
export function noisyTitleSearch(
  search: PeriodFilterSearch,
  title: string,
  bounds: { from: string; to: string },
): AlertGroupSearch {
  return textSearch(title, listFilters(search), bounds);
}

/** The read of "Who was Paged" for the period and the filters of the statistics of the whole selection. */
export function pageStatisticsParams(
  params: GetAlertGroupStatisticsParams,
): GetPageStatisticsParams {
  const { group_by: _all, time_zone: _zone, ...rest } = params;
  return rest;
}

/** The read of "Noisy alerts" for the period and the filters of the statistics of the whole selection. */
export function titleStatisticsParams(
  params: GetAlertGroupStatisticsParams,
): GetAlertTitleStatisticsParams {
  const { group_by: _all, ...rest } = params;
  return rest;
}

/** The query of "Who was Paged", under a key of the dashboard's own, which no hint of the live stream reads again. */
export function pageStatisticsQuery(params: GetPageStatisticsParams) {
  return {
    queryKey: ["dashboard-page-statistics", params] as const,
    queryFn: ({ signal }: { signal: AbortSignal }): Promise<PageStatistics> =>
      getPageStatistics(params, { signal }),
  };
}

/** The query of "Noisy alerts", under a key of the dashboard's own, which no hint of the live stream reads again. */
export function titleStatisticsQuery(params: GetAlertTitleStatisticsParams) {
  return {
    queryKey: ["dashboard-title-statistics", params] as const,
    queryFn: ({ signal }: { signal: AbortSignal }): Promise<AlertTitleStatistics> =>
      getAlertTitleStatistics(params, { signal }),
  };
}

/** The columns of "Who was Paged", each of which sorts. */
export const PAGED_COLUMNS = [
  "name",
  "paged",
  "calls",
  "direct_messages",
  "outside_working_hours",
  "not_reached",
  "acknowledged_first",
] as const;
export type PagedColumn = (typeof PAGED_COLUMNS)[number];

/** A sorting of "Who was Paged" chosen by a header; none is the server's order, total Pages, most first. */
export interface PagedSort {
  column: PagedColumn;
  descending: boolean;
}

function pagedValue(item: PageStatisticsItem, column: Exclude<PagedColumn, "name">): number {
  switch (column) {
    case "paged":
      return item.paged_count;
    case "calls":
      return item.calls_count;
    case "direct_messages":
      return item.direct_messages_count;
    case "outside_working_hours":
      return item.outside_working_hours_count;
    case "not_reached":
      return item.not_reached_count;
    default:
      return item.acknowledged_first_count;
  }
}

function byName(a: PageStatisticsItem, b: PageStatisticsItem): number {
  const name = a.user.name.localeCompare(b.user.name, undefined, { sensitivity: "base" });
  if (name !== 0) {
    return name;
  }
  return a.user.id < b.user.id ? -1 : a.user.id > b.user.id ? 1 : 0;
}

function totalPages(item: PageStatisticsItem): number {
  return item.paged_count + item.calls_count + item.direct_messages_count;
}

/** Stable sorting preserves the API's order by lower-case name and public_id for equal totals. */
function byLoad(a: PageStatisticsItem, b: PageStatisticsItem): number {
  return totalPages(b) - totalPages(a);
}

/** The rows in the order of the sorting; ties of a column keep the order of total Pages, then of the name. */
export function sortPaged(
  items: readonly PageStatisticsItem[],
  sort: PagedSort | undefined,
): PageStatisticsItem[] {
  const ordered = items.toSorted(byLoad);
  if (sort === undefined) {
    return ordered;
  }
  const { column, descending } = sort;
  const compare =
    column === "name"
      ? byName
      : (a: PageStatisticsItem, b: PageStatisticsItem) =>
          pagedValue(a, column) - pagedValue(b, column);
  return ordered
    .map((item, index) => ({ item, index }))
    .toSorted((a, b) => {
      const order = compare(a.item, b.item);
      return order === 0 ? a.index - b.index : descending ? -order : order;
    })
    .map((x) => x.item);
}

/** The sorting a press on a header gives: the other direction on the sorted column, else names A to Z and most first. */
export function nextPagedSort(sort: PagedSort | undefined, column: PagedColumn): PagedSort {
  if (sort?.column === column) {
    return { column, descending: !sort.descending };
  }
  return { column, descending: column !== "name" };
}

/** The change of a count in percent of the previous one; none when the previous period has no Alert Groups. */
export function countChange(current: number, previous: number): number | undefined {
  if (previous <= 0) {
    return undefined;
  }
  return Math.round(((current - previous) / previous) * 100);
}

/**
 * The change of a median in seconds; none when the previous period has no Alert Groups, or when either period has
 * nothing to measure.
 */
export function durationChange(
  current: DurationStats,
  previous: DurationStats,
  previousCount: number,
): number | undefined {
  const now = current.median_seconds;
  const before = previous.median_seconds;
  if (previousCount <= 0 || current.count <= 0 || previous.count <= 0) {
    return undefined;
  }
  if (now === null || now === undefined || before === null || before === undefined) {
    return undefined;
  }
  return Math.round(now - before);
}

function signed(value: number, text: string): string {
  if (value > 0) {
    return `+${text}`;
  }
  return value < 0 ? `${MINUS}${text}` : text;
}

/** A change in percent, such as "+150 %" or "−20 %". */
export function percentChangeText(t: TFunction, percent: number): string {
  return t("dashboard.change.percent", { value: signed(percent, String(Math.abs(percent))) });
}

/** A change of a time, such as "−2 min" or "+1 h 5 min". */
export function durationChangeText(t: TFunction, seconds: number): string {
  return signed(seconds, formatDuration(t, Math.abs(seconds)));
}

/** "vs the previous 7 days", or "vs the previous day" for a period of one day. */
export function previousPeriodText(t: TFunction, search: PeriodFilterSearch): string {
  const days = periodDays(search) ?? 1;
  return days === 1
    ? t("dashboard.change.vsPreviousDay")
    : t("dashboard.change.vsPrevious", { period: t("dashboard.change.days", { count: days }) });
}

function emptyDay(date: string): StatisticsDay {
  return {
    date,
    alert_group_count: 0,
    critical_count: 0,
    time_to_acknowledge: NO_DURATION,
    time_to_resolve: NO_DURATION,
  };
}

/** Every day of the period in the time zone, oldest first, those without Alert Groups with none. */
export function chartDays(
  days: readonly StatisticsDay[],
  bounds: { from: string; to: string },
  timeZone: string,
): StatisticsDay[] {
  const known = new Map(days.map((d) => [d.date, d]));
  const out: StatisticsDay[] = [];
  const last = dayIn(new Date(Date.parse(bounds.to) - 1), timeZone);
  let day = dayIn(new Date(bounds.from), timeZone);
  // A period spans at most some hundred days; the bound stops a malformed answer.
  for (let i = 0; day <= last && i < 1000; i++) {
    out.push(known.get(day) ?? emptyDay(day));
    known.delete(day);
    day = dayIn(startOfDayIn(day, timeZone, 1), timeZone);
  }
  return [...out, ...known.values()].toSorted((a, b) => a.date.localeCompare(b.date));
}

/**
 * Every hour of the period in the time zone, oldest first, those without Alert Groups with none. An hour starts where
 * the clock of the time zone shows a whole hour, so the hours of a zone half an hour off UTC start at :30 UTC; a day on
 * which the clock goes back has 25 of them, and one on which it goes forward 23.
 */
export function chartHours(
  hours: readonly StatisticsHour[],
  bounds: { from: string; to: string },
  timeZone: string,
): StatisticsHour[] {
  const known = new Map(hours.map((h) => [Date.parse(h.hour), h]));
  const out: StatisticsHour[] = [];
  const end = Date.parse(bounds.to);
  let at = startOfHour(new TZDate(Date.parse(bounds.from), timeZone)).getTime();
  for (let i = 0; at < end && i < 100; i++, at += HOUR_MS) {
    out.push(
      known.get(at) ?? {
        hour: new Date(at).toISOString(),
        alert_group_count: 0,
        critical_count: 0,
        time_to_acknowledge: NO_DURATION,
        time_to_resolve: NO_DURATION,
      },
    );
    known.delete(at);
  }
  return [...out, ...known.values()].toSorted((a, b) => Date.parse(a.hour) - Date.parse(b.hour));
}
