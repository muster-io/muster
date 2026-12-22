// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Complete reads of the dashboard of the Home page for the web tests: the statistics of the whole selection
// (group_by=all) with its days or hours, the counts of the Alert Group list, the noisy alert titles and the people
// Paged, each with neutral values that a test overrides field by field; the data of C-40.AC-1: 5 Alert Groups in the
// period, 2 critical, acknowledged after 2, 4 and 6 minutes and resolved after 10, 20, 40 and 60 minutes, and 2 in the
// 7 days before; Petr's row of C-40.AC-4; and the titles of C-40.AC-5. A required field added to a read is set here,
// the one place the TypeScript check names.

import type {
  AlertGroupCounts,
  AlertGroupStatistics,
  AlertGroupStatisticsItem,
  AlertTitleStatistics,
  AlertTitleStatisticsItem,
  PageStatistics,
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
    direct_messages_count: 0,
    calls_count: 0,
    outside_working_hours_count: 0,
    not_reached_count: 0,
    acknowledged_first_count: 0,
    ...overrides,
  };
}

/** The moment from which the Pages of the acceptance data record whether they were made outside Working hours. */
export const OUTSIDE_SINCE = "2026-11-30T10:00:00Z";

/** A read of "Who was Paged" for the bounds. */
export function pageRead(
  items: PageStatisticsItem[] = [],
  overrides: Partial<PageStatistics> = {},
): PageStatistics {
  return { ...PERIOD, outside_working_hours_since: OUTSIDE_SINCE, items, ...overrides };
}

/** The person of C-40.AC-4. */
export const PETR_PAGED = actor({ id: "SR0000000000PE", name: "Petr", login: "petr" });

/**
 * The row of C-40.AC-4: Petr Paged importantly on two Alert Groups by a Mention and, 5 minutes later, a call, the
 * second time outside the Working hours of the chain's owning Team and without his Account link; the number of Alert
 * Groups he acknowledged first is the test's.
 */
export function acceptancePetr(acknowledgedFirst = 0): PageStatisticsItem {
  return pageItem({
    user: PETR_PAGED,
    paged_count: 2,
    calls_count: 2,
    outside_working_hours_count: 2,
    not_reached_count: 1,
    acknowledged_first_count: acknowledgedFirst,
  });
}

/** A read of "Noisy alerts" for the bounds. */
export function titleRead(items: AlertTitleStatisticsItem[] = []): AlertTitleStatistics {
  return { ...PERIOD, items };
}

/**
 * The titles of C-40.AC-5 in the order the server gives them: KubePodCrashLooping 3 with 2 Reopens and 2 never
 * acknowledged, NodeDown 2 with 1 Reopen through two Routes, DiskFull 2; CertExpiring, with one Alert Group, is none.
 */
export function acceptanceTitles(): AlertTitleStatisticsItem[] {
  const route = { id: "RT00000000DASH", name: "dash" };
  return [
    titleItem({
      title: "KubePodCrashLooping",
      alert_group_count: 3,
      reopen_count: 2,
      never_acknowledged_count: 2,
      time_to_resolve: { count: 2, median_seconds: 90, p95_seconds: 117 },
      routes: [route],
    }),
    titleItem({
      title: "NodeDown",
      alert_group_count: 2,
      reopen_count: 1,
      routes: [route, { id: "RT0000000DASH2", name: "dash2" }],
    }),
    titleItem({ title: "DiskFull", alert_group_count: 2, routes: [route] }),
  ];
}

/** A person Paged only by direct messages, including a blocked bot. */
export const ANNA_DIRECT = pageItem({
  user: actor({ id: "SR0000000000AN", name: "Anna", login: "anna" }),
  direct_messages_count: 5,
  not_reached_count: 1,
});
