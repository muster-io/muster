// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Complete reads of the dashboard of the Home page for the web tests: the statistics of the whole selection
// (group_by=all) with its days or hours, the counts of the Alert Group list, the noisy alert titles and the people
// Paged, each with neutral values that a test overrides field by field; and the data of C-40.AC-1: 5 Alert Groups in
// the period, 2 critical, acknowledged after 2, 4 and 6 minutes and resolved after 10, 20, 40 and 60 minutes, and 2 in
// the 7 days before. A required field added to a read is set here, the one place the TypeScript check names.

import type {
  AlertGroupCounts,
  AlertGroupStatistics,
  AlertGroupStatisticsItem,
  AlertTitleStatisticsItem,
  PageStatisticsItem,
  StatisticsDay,
  StatisticsHour,
} from "../../api/gen/model";
import { NO_DURATION, actor } from "./statistics";

/** The bounds of the period of the acceptance data: the 7 days up to 1 December 2026, 12:00 UTC. */
export const PERIOD = { from: "2026-11-24T12:00:00Z", to: "2026-12-01T12:00:00Z" };
/** The 7 days before it. */
export const PREVIOUS = { from: "2026-11-17T12:00:00Z", to: "2026-11-24T12:00:00Z" };

/** The one item of group_by=all, the whole selection. */
export function selectionItem(
  overrides: Partial<AlertGroupStatisticsItem> = {},
): AlertGroupStatisticsItem {
  return {
    subject: null,
    alert_group_count: 0,
    time_to_acknowledge: NO_DURATION,
    time_to_resolve: NO_DURATION,
    per_day: [],
    ...overrides,
  };
}

/** A read of group_by=all for the bounds. */
export function selectionRead(
  item: AlertGroupStatisticsItem = selectionItem(),
  bounds: { from: string; to: string } = PERIOD,
): AlertGroupStatistics {
  return { group_by: "all", ...bounds, items: [item] };
}

export function statisticsDay(date: string, overrides: Partial<StatisticsDay> = {}): StatisticsDay {
  return {
    date,
    alert_group_count: 0,
    critical_count: 0,
    time_to_acknowledge: NO_DURATION,
    time_to_resolve: NO_DURATION,
    ...overrides,
  };
}

export function statisticsHour(
  hour: string,
  overrides: Partial<StatisticsHour> = {},
): StatisticsHour {
  return {
    hour,
    alert_group_count: 0,
    critical_count: 0,
    time_to_acknowledge: NO_DURATION,
    time_to_resolve: NO_DURATION,
    ...overrides,
  };
}

/** The counts of the Alert Group list per status tab. */
export function counts(overrides: Partial<AlertGroupCounts> = {}): AlertGroupCounts {
  return { firing: 0, acknowledged: 0, snoozed: 0, resolved: 0, all: 0, ...overrides };
}

/** The period of C-40.AC-1: 5 Alert Groups on two days, 2 critical, the medians of 4 and 30 minutes. */
export function acceptanceItem(): AlertGroupStatisticsItem {
  return selectionItem({
    alert_group_count: 5,
    time_to_acknowledge: { count: 3, median_seconds: 240, p95_seconds: 348 },
    time_to_resolve: { count: 4, median_seconds: 1800, p95_seconds: 3420 },
    per_day: [
      statisticsDay("2026-11-27", {
        alert_group_count: 3,
        critical_count: 2,
        time_to_acknowledge: { count: 2, median_seconds: 180, p95_seconds: 234 },
        time_to_resolve: { count: 2, median_seconds: 900, p95_seconds: 1170 },
      }),
      statisticsDay("2026-12-01", {
        alert_group_count: 2,
        time_to_acknowledge: { count: 1, median_seconds: 360, p95_seconds: 360 },
        time_to_resolve: { count: 2, median_seconds: 3000, p95_seconds: 3540 },
      }),
    ],
  });
}

/** The 7 days before it: 2 Alert Groups, neither acknowledged nor resolved. */
export function acceptancePrevious(): AlertGroupStatisticsItem {
  return selectionItem({
    alert_group_count: 2,
    per_day: [statisticsDay("2026-11-20", { alert_group_count: 2, critical_count: 1 })],
  });
}

/** A noisy alert title (C-40.FR-7). */
export function titleItem(
  overrides: Partial<AlertTitleStatisticsItem> = {},
): AlertTitleStatisticsItem {
  return {
    title: "KubePodCrashLooping",
    alert_group_count: 2,
    reopen_count: 0,
    never_acknowledged_count: 0,
    time_to_resolve: NO_DURATION,
    routes: [],
    ...overrides,
  };
}

/** A row of "Who was Paged" (C-40.FR-6). */
export function pageItem(overrides: Partial<PageStatisticsItem> = {}): PageStatisticsItem {
  return {
    user: actor(),
    paged_count: 0,
    calls_count: 0,
    outside_working_hours_count: 0,
    not_reached_count: 0,
    acknowledged_first_count: 0,
    ...overrides,
  };
}
