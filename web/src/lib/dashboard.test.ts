// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The dashboard's arithmetic (C-40.FR-2, FR-4 to FR-7): the read of the period, the period just before it, the change of
// a figure as "+150 %" or "−2 min" and none without a previous count, the filters and links of "Open now" without the
// period and without "Acknowledged first by", the days and hours of the chart with the empty ones filled in, the reads
// of the two tables, the order of "Who was Paged" and the link of a noisy title.

import { afterEach, beforeEach, describe, expect, test } from "vitest";

import i18n from "../i18n";
import {
  ANNA_DIRECT,
  PERIOD,
  pageItem,
  statisticsDay,
  statisticsHour,
} from "../test/fixtures/dashboard";
import { actor } from "../test/fixtures/statistics";
import { alertGroupSearchSchema, countParams, tabStatuses } from "./alert-group-search";
import {
  chartDays,
  chartHours,
  countChange,
  dashboardStatisticsParams,
  durationChange,
  durationChangeText,
  nextPagedSort,
  noisyTitleSearch,
  openNowParams,
  openNowSearch,
  pageStatisticsParams,
  percentChangeText,
  previousPeriod,
  previousPeriodText,
  sortPaged,
  titleStatisticsParams,
} from "./dashboard";

const NOW = Date.parse("2026-12-01T12:00:00Z");
const FILTERED = {
  route: ["RT0000000000K8"],
  severity: ["critical" as const],
  urgent: true,
  team: "TM0000000000PA",
  reopened: false,
  label: ['namespace="payments"'],
  first_acknowledged_by: "me",
};

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

afterEach(async () => {
  await i18n.changeLanguage("en");
});

describe("the read of the period", () => {
  test("the default period is left to the server, with the whole selection and the time zone", () => {
    expect(dashboardStatisticsParams({}, "Europe/Berlin", NOW)).toEqual({
      group_by: "all",
      time_zone: "Europe/Berlin",
    });
  });

  test("the filters, a preset and a custom period are sent as the statistics page sends them", () => {
    expect(dashboardStatisticsParams({ ...FILTERED, period: "30d" }, "UTC", NOW)).toEqual({
      ...FILTERED,
      from: "2026-11-01T12:00:00.000Z",
      group_by: "all",
      time_zone: "UTC",
    });
    expect(
      dashboardStatisticsParams(
        { period: "custom", from: "2026-11-30", to: "2026-11-30" },
        "Europe/Berlin",
        NOW,
      ),
    ).toEqual({
      from: "2026-11-30T00:00:00.000+01:00",
      to: "2026-12-01T00:00:00.000+01:00",
      group_by: "all",
      time_zone: "Europe/Berlin",
    });
    expect(dashboardStatisticsParams({ period: "custom" }, "UTC", NOW)).toBe("incomplete");
  });
});

describe("the previous period", () => {
  test("a preset: as long as the bounds the server answered, just before them", () => {
    expect(
      previousPeriod(
        {},
        { from: "2026-11-24T12:00:00.123456Z", to: "2026-12-01T12:00:00.123456Z" },
        "UTC",
      ),
    ).toEqual({ from: "2026-11-17T12:00:00.123Z", to: "2026-11-24T12:00:00.123456Z" });
  });

  test("a custom period: as many whole days of the time zone before it, across a change of the clock", () => {
    // 26–27 October 2026 in Berlin: the clock goes back on the 25th, which the previous two days include.
    const search = { period: "custom" as const, from: "2026-10-26", to: "2026-10-27" };
    expect(
      previousPeriod(
        search,
        { from: "2026-10-25T23:00:00Z", to: "2026-10-27T23:00:00Z" },
        "Europe/Berlin",
      ),
    ).toEqual({ from: "2026-10-23T22:00:00.000Z", to: "2026-10-25T23:00:00.000Z" });
  });

  test("the text names the length of the period, a single day apart", () => {
    expect(previousPeriodText(i18n.t, {})).toBe("vs the previous 7 days");
    expect(previousPeriodText(i18n.t, { period: "90d" })).toBe("vs the previous 90 days");
    expect(
      previousPeriodText(i18n.t, { period: "custom", from: "2026-11-30", to: "2026-11-30" }),
    ).toBe("vs the previous day");
  });

  test("the Russian text takes the plural of the days", async () => {
    await i18n.changeLanguage("ru");
    expect(previousPeriodText(i18n.t, {})).toBe("к предыдущим 7 дням");
    expect(
      previousPeriodText(i18n.t, { period: "custom", from: "2026-11-10", to: "2026-11-30" }),
    ).toBe("к предыдущим 21 дню");
    expect(
      previousPeriodText(i18n.t, { period: "custom", from: "2026-11-30", to: "2026-11-30" }),
    ).toBe("к предыдущему дню");
  });
});

describe("the change against the previous period", () => {
  test("a count changes in percent, and not at all without a previous count", () => {
    expect(countChange(5, 2)).toBe(150);
    expect(countChange(1, 3)).toBe(-67);
    expect(countChange(4, 4)).toBe(0);
    expect(countChange(5, 0)).toBeUndefined();
    expect(percentChangeText(i18n.t, 150)).toBe("+150 %");
    expect(percentChangeText(i18n.t, -67)).toBe("−67 %");
    expect(percentChangeText(i18n.t, 0)).toBe("0 %");
  });

  test("a median changes by its difference, and not when a period has nothing to measure", () => {
    const now = { count: 3, median_seconds: 240, p95_seconds: 348 };
    const before = { count: 2, median_seconds: 360, p95_seconds: 400 };
    expect(durationChange(now, before, 2)).toBe(-120);
    expect(durationChangeText(i18n.t, -120)).toBe("−2 min");
    expect(durationChangeText(i18n.t, 3900)).toBe("+1 h 5 min");
    expect(durationChange(now, before, 0)).toBeUndefined();
    expect(durationChange(now, { count: 0, median_seconds: null }, 2)).toBeUndefined();
    expect(durationChange({ count: 0, median_seconds: 0 }, before, 2)).toBeUndefined();
  });
});

describe("Open now", () => {
  test("takes the dashboard's filters, but no period and not Acknowledged first by", () => {
    const search = { ...FILTERED, period: "30d" as const };
    expect(openNowParams(search)).toEqual({
      route: FILTERED.route,
      severity: FILTERED.severity,
      urgent: true,
      team: FILTERED.team,
      reopened: false,
      label: FILTERED.label,
    });
  });

  test("each number opens the list on its tab, or with the filter Unclaimed, with the same filters", () => {
    const search = { team: "mine", first_acknowledged_by: "me", period: "90d" as const };
    expect(openNowSearch(search, "firing")).toEqual({ tab: "firing", team: "mine" });
    expect(openNowSearch(search, "snoozed")).toEqual({ tab: "snoozed", team: "mine" });
    expect(openNowSearch(search, "unclaimed")).toEqual({ unclaimed: true, team: "mine" });
  });
});

describe("the days and hours of the chart", () => {
  test("every day of the period in the time zone, those without Alert Groups empty", () => {
    const days = chartDays(
      [statisticsDay("2026-11-27", { alert_group_count: 3, critical_count: 2 })],
      { from: "2026-11-24T12:00:00Z", to: "2026-12-01T12:00:00Z" },
      "Europe/Berlin",
    );
    expect(days.map((d) => d.date)).toEqual([
      "2026-11-24",
      "2026-11-25",
      "2026-11-26",
      "2026-11-27",
      "2026-11-28",
      "2026-11-29",
      "2026-11-30",
      "2026-12-01",
    ]);
    expect(days.map((d) => d.alert_group_count)).toEqual([0, 0, 0, 3, 0, 0, 0, 0]);
    expect(days[3]?.critical_count).toBe(2);
    expect(days[0]?.time_to_resolve.median_seconds).toBeNull();
  });

  test("a custom period of whole days ends with its last day", () => {
    const days = chartDays(
      [],
      { from: "2026-11-29T23:00:00Z", to: "2026-11-30T23:00:00Z" },
      "Europe/Berlin",
    );
    expect(days.map((d) => d.date)).toEqual(["2026-11-30"]);
  });

  test("every hour of a day in the time zone, 25 on the day the clock goes back", () => {
    const hours = chartHours(
      [statisticsHour("2026-10-25T01:00:00Z", { alert_group_count: 1 })],
      { from: "2026-10-24T22:00:00Z", to: "2026-10-25T23:00:00Z" },
      "Europe/Berlin",
    );
    expect(hours).toHaveLength(25);
    expect(hours[0]?.hour).toBe("2026-10-24T22:00:00.000Z");
    expect(hours.filter((h) => h.alert_group_count === 1).map((h) => h.hour)).toEqual([
      "2026-10-25T01:00:00Z",
    ]);
  });

  test("the hours of a zone half an hour off UTC start at :30", () => {
    const hours = chartHours(
      [],
      { from: "2026-11-30T18:30:00Z", to: "2026-12-01T18:30:00Z" },
      "Asia/Kolkata",
    );
    expect(hours).toHaveLength(24);
    expect(hours.every((h) => h.hour.slice(14, 16) === "30")).toBe(true);
  });
});

describe("the reads of the tables", () => {
  test("take the period and the filters of the statistics, Acknowledged first by included", () => {
    const params = dashboardStatisticsParams({ ...FILTERED, period: "30d" }, "UTC", NOW);
    expect(typeof params).toBe("object");
    if (typeof params === "string") {
      return;
    }
    // getPageStatistics has no time zone; getAlertTitleStatistics takes it, so that one query string serves both.
    expect(pageStatisticsParams(params)).toEqual({ ...FILTERED, from: "2026-11-01T12:00:00.000Z" });
    expect(titleStatisticsParams(params)).toEqual({
      ...FILTERED,
      from: "2026-11-01T12:00:00.000Z",
      time_zone: "UTC",
    });
    expect(pageStatisticsParams({ group_by: "all", time_zone: "UTC" })).toEqual({});
  });
});

const PETR = actor({ id: "SR0000000000PE", name: "Petr", login: "petr" });
const OLGA = actor({ id: "SR0000000000OL", name: "olga", login: "olga" });
const IVAN = actor({ id: "SR0000000000IV", name: "Ivan", login: "ivan" });

/** Ivan, olga and Petr have four Pages each in the order returned by the API. Anna has one. */
function people() {
  return [
    pageItem({ user: IVAN, paged_count: 1, calls_count: 3, acknowledged_first_count: 4 }),
    pageItem({ user: OLGA, paged_count: 4, outside_working_hours_count: 1 }),
    pageItem({
      user: PETR,
      paged_count: 2,
      calls_count: 2,
      outside_working_hours_count: 2,
      not_reached_count: 1,
      acknowledged_first_count: 1,
    }),
    pageItem({ user: actor({ id: "SR0000000000AN", name: "anna" }), paged_count: 1 }),
  ];
}

const names = (rows: ReturnType<typeof people>) => rows.map((r) => r.user.name);

describe("the order of Who was Paged", () => {
  test("keeps the API order for equal totals across accents and identical names, including numeric column ties", () => {
    // Go lowercases İ to i. In JavaScript it becomes i followed by a combining dot.
    const ipek = pageItem({
      user: actor({ id: "SR0000000000IP", name: "İpek" }),
      direct_messages_count: 2,
    });
    const ivan = pageItem({ user: IVAN, direct_messages_count: 2 });
    const zoe = pageItem({
      user: actor({ id: "SR0000000000AA", name: "Zoe" }),
      direct_messages_count: 2,
    });
    const eva = pageItem({ user: actor({ id: "SR0000000000BB", name: "Éva" }), calls_count: 2 });
    const other = pageItem({ user: actor({ id: "SR0000000000CC", name: "Zoe" }), paged_count: 2 });
    expect(sortPaged([zoe, eva], undefined)).toEqual([zoe, eva]);
    const lower = pageItem({ user: actor({ id: "SR0000000000DD", name: "zoe" }), calls_count: 2 });
    const rows = [ipek, ivan, zoe, other, lower, eva];
    expect(sortPaged(rows, undefined)).toEqual(rows);
    expect(sortPaged(rows, { column: "direct_messages", descending: true })).toEqual(rows);
    expect(sortPaged(rows, { column: "direct_messages", descending: false })).toEqual([
      other,
      lower,
      eva,
      ipek,
      ivan,
      zoe,
    ]);
  });

  test("counts direct messages alongside Mentions and calls and preserves name order on ties", () => {
    const rows = [...people().slice(0, 3), ANNA_DIRECT];
    expect(names(sortPaged(rows, undefined))).toEqual(["Anna", "Ivan", "olga", "Petr"]);
    expect(names(sortPaged(rows, { column: "direct_messages", descending: false }))).toEqual([
      "Ivan",
      "olga",
      "Petr",
      "Anna",
    ]);
  });
  test("goes by total Pages, most first, then by name regardless of case", () => {
    expect(names(sortPaged(people(), undefined))).toEqual(["Ivan", "olga", "Petr", "anna"]);
  });

  test("a column sorts both ways, its ties in the order of total Pages", () => {
    expect(names(sortPaged(people(), { column: "calls", descending: true }))).toEqual([
      "Ivan",
      "Petr",
      "olga",
      "anna",
    ]);
    expect(names(sortPaged(people(), { column: "calls", descending: false }))).toEqual([
      "olga",
      "anna",
      "Petr",
      "Ivan",
    ]);
    expect(names(sortPaged(people(), { column: "paged", descending: true }))).toEqual([
      "olga",
      "Petr",
      "Ivan",
      "anna",
    ]);
    expect(
      names(sortPaged(people(), { column: "outside_working_hours", descending: true })),
    ).toEqual(["Petr", "olga", "Ivan", "anna"]);
    expect(names(sortPaged(people(), { column: "not_reached", descending: true }))[0]).toBe("Petr");
    expect(names(sortPaged(people(), { column: "acknowledged_first", descending: true }))).toEqual([
      "Ivan",
      "Petr",
      "olga",
      "anna",
    ]);
    expect(names(sortPaged(people(), { column: "name", descending: false }))).toEqual([
      "anna",
      "Ivan",
      "olga",
      "Petr",
    ]);
    expect(names(sortPaged(people(), { column: "name", descending: true }))).toEqual([
      "Petr",
      "olga",
      "Ivan",
      "anna",
    ]);
  });

  test("a header sorts its column most first, names from A, and the other way when pressed again", () => {
    const calls = nextPagedSort(undefined, "calls");
    expect(calls).toEqual({ column: "calls", descending: true });
    expect(nextPagedSort(calls, "calls")).toEqual({ column: "calls", descending: false });
    expect(nextPagedSort({ column: "calls", descending: false }, "calls")).toEqual(calls);
    expect(nextPagedSort(calls, "name")).toEqual({ column: "name", descending: false });
    expect(nextPagedSort(undefined, "acknowledged_first")).toEqual({
      column: "acknowledged_first",
      descending: true,
    });
  });
});

describe("the link of a noisy title", () => {
  test("searches the list by the title on every tab, with the filters and the period, without Acknowledged first by", () => {
    const search = noisyTitleSearch({ ...FILTERED, period: "30d" }, "KubePodCrashLooping", PERIOD);
    expect(search).toEqual({
      tab: "all",
      route: FILTERED.route,
      severity: FILTERED.severity,
      urgent: true,
      team: FILTERED.team,
      reopened: false,
      label: FILTERED.label,
      range: "custom",
      from: PERIOD.from,
      to: PERIOD.to,
      q: "KubePodCrashLooping",
    });
    // The list reads it as its own view: no new filter, the statuses of every tab, the range of the period.
    expect(alertGroupSearchSchema.parse(search)).toEqual(search);
    expect(tabStatuses("all")).toEqual(["firing", "acknowledged", "snoozed", "resolved"]);
    expect(countParams(search, NOW)).toMatchObject({
      q: "KubePodCrashLooping",
      from: PERIOD.from,
      to: PERIOD.to,
      team: FILTERED.team,
    });
    expect(Object.keys(search)).not.toContain("first_acknowledged_by");
  });

  test("without filters it carries the title and the range alone", () => {
    expect(noisyTitleSearch({}, "Disk full: /var", PERIOD)).toEqual({
      tab: "all",
      range: "custom",
      from: PERIOD.from,
      to: PERIOD.to,
      q: "Disk full: /var",
    });
  });
});
