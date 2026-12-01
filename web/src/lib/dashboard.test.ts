// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The dashboard's arithmetic (C-40.FR-2, FR-4, FR-5): the read of the period, the period just before it, the change of a
// figure as "+150 %" or "−2 min" and none without a previous count, the filters and links of "Open now" without the
// period and without "Acknowledged first by", and the days and hours of the chart with the empty ones filled in.

import { afterEach, beforeEach, describe, expect, test } from "vitest";

import i18n from "../i18n";
import { statisticsDay, statisticsHour } from "../test/fixtures/dashboard";
import {
  chartDays,
  chartHours,
  countChange,
  dashboardStatisticsParams,
  durationChange,
  durationChangeText,
  openNowParams,
  openNowSearch,
  percentChangeText,
  previousPeriod,
  previousPeriodText,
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
