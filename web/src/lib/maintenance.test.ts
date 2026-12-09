// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The times of Maintenance windows (C-34.FR-4): the presets of `maintenance.presets` and the days of
// `maintenance.limits` in English and Russian, an instant sent as RFC 3339 to the whole second with the offset of the
// profile's time zone, the fields of the form on the wall clock of that zone, the span "Start maintenance" sends from a
// minute before now, a read start sent back unchanged, a time shown alone today and with its date on another day, the
// state and the object in words, the end of the banner and the next start or end the section waits for.

import { afterEach, describe, expect, test } from "vitest";

import i18n from "../i18n";
import { maintenanceWindow } from "../test/fixtures/maintenance-windows";
import {
  MAINTENANCE_LIMITS,
  MAINTENANCE_PRESETS,
  START_LEEWAY_SECONDS,
  apiTime,
  daysText,
  enteredSpan,
  inputInstant,
  inputValue,
  maintenanceUntil,
  nextTransition,
  objectTypeText,
  presetLabel,
  startSpan,
  stateText,
  windowSpan,
  windowTime,
} from "./maintenance";

/** Wednesday 9 December 2026, 10:00:00.700 UTC: 11:00 in Berlin. */
const NOW = new Date("2026-12-09T10:00:00.700Z");

afterEach(async () => {
  await i18n.changeLanguage("en");
});

describe("maintenance.presets", () => {
  test("offers 30 minutes, 1 hour, 2 hours and 4 hours", async () => {
    expect(MAINTENANCE_PRESETS).toEqual([1800, 3600, 7200, 14400]);
    expect(MAINTENANCE_PRESETS.map((s) => presetLabel(i18n.t, s))).toEqual([
      "30 minutes",
      "1 hour",
      "2 hours",
      "4 hours",
    ]);
    await i18n.changeLanguage("ru");
    expect(MAINTENANCE_PRESETS.map((s) => presetLabel(i18n.t, s))).toEqual([
      "30 минут",
      "1 час",
      "2 часа",
      "4 часа",
    ]);
  });
});

describe("maintenance.limits", () => {
  test("name 7 and 90 days, with the Russian plurals", async () => {
    expect(MAINTENANCE_LIMITS).toEqual({ longestDays: 7, aheadDays: 90 });
    expect(daysText(i18n.t, MAINTENANCE_LIMITS.longestDays)).toBe("7 days");
    expect(daysText(i18n.t, 1)).toBe("1 day");
    await i18n.changeLanguage("ru");
    expect([1, 2, 7, 21, 90].map((d) => daysText(i18n.t, d))).toEqual([
      "1 день",
      "2 дня",
      "7 дней",
      "21 день",
      "90 дней",
    ]);
  });
});

describe("apiTime", () => {
  test("is RFC 3339 to the whole second with the offset of the zone", () => {
    expect(apiTime(NOW, "Europe/Berlin")).toBe("2026-12-09T11:00:00+01:00");
    expect(apiTime(new Date("2026-07-01T10:00:00.999Z"), "Europe/Berlin")).toBe(
      "2026-07-01T12:00:00+02:00",
    );
    expect(apiTime(NOW, "Asia/Kolkata")).toBe("2026-12-09T15:30:00+05:30");
    expect(apiTime(NOW, "America/New_York")).toBe("2026-12-09T05:00:00-05:00");
    expect(Date.parse(apiTime(NOW, "Asia/Kolkata"))).toBe(Date.parse("2026-12-09T10:00:00Z"));
  });
});

describe("the fields of the form", () => {
  test("show and take the wall clock of the profile's zone", () => {
    expect(inputValue(NOW, "Europe/Berlin")).toBe("2026-12-09T11:00");
    expect(inputValue("2026-12-09T10:00:00Z", "Europe/Moscow")).toBe("2026-12-09T13:00");
    expect(inputInstant("2026-12-12T02:00", "Europe/Moscow")?.toISOString()).toBe(
      "2026-12-11T23:00:00.000Z",
    );
    expect(inputInstant("2026-12-12", "Europe/Moscow")).toBeNull();
    expect(inputInstant("", "Europe/Moscow")).toBeNull();
  });

  test("Start maintenance sends a minute before now and now plus the preset, or the end entered", () => {
    expect(START_LEEWAY_SECONDS).toBe(60);
    expect(startSpan({ kind: "preset", seconds: 1800 }, "", NOW, "Europe/Berlin")).toEqual({
      start: "2026-12-09T10:59:00+01:00",
      end: "2026-12-09T11:30:00+01:00",
    });
    expect(startSpan({ kind: "until" }, "2026-12-10T08:15", NOW, "Asia/Kolkata")).toEqual({
      start: "2026-12-09T15:29:00+05:30",
      end: "2026-12-10T08:15:00+05:30",
    });
    expect(startSpan({ kind: "until" }, "2026-12-10T", NOW, "Europe/Berlin")).toBeUndefined();
  });

  test("Plan a window and Change send the times entered, and a time left as read unchanged", () => {
    expect(enteredSpan("2026-12-12T02:00", "2026-12-12T04:00", "Europe/Berlin")).toEqual({
      start: "2026-12-12T02:00:00+01:00",
      end: "2026-12-12T04:00:00+01:00",
    });
    const read = maintenanceWindow({ start: "2026-12-09T09:30:17Z", end: "2026-12-09T10:30:00Z" });
    expect(enteredSpan("2026-12-09T10:30", "2026-12-09T12:00", "Europe/Berlin", read)).toEqual({
      start: "2026-12-09T09:30:17Z",
      end: "2026-12-09T12:00:00+01:00",
    });
    expect(enteredSpan("", "2026-12-09T12:00", "Europe/Berlin")).toBeUndefined();
  });
});

describe("windowTime and windowSpan", () => {
  test("show the time alone today and the date with it on another day", async () => {
    expect(windowTime("2026-12-09T13:30:00Z", NOW, "Europe/Berlin", "en")).toBe("14:30");
    expect(windowTime("2026-12-12T01:00:00Z", NOW, "Europe/Berlin", "en")).toBe(
      "Sat, Dec 12, 02:00",
    );
    expect(windowTime("2027-01-02T01:00:00Z", NOW, "Europe/Berlin", "en")).toBe(
      "Sat, Jan 2, 2027, 02:00",
    );
    // 23:30 UTC is already tomorrow in Moscow.
    expect(windowTime("2026-12-09T23:30:00Z", NOW, "Europe/Moscow", "en")).toBe(
      "Thu, Dec 10, 02:30",
    );
    expect(windowTime("2026-12-12T01:00:00Z", NOW, "Europe/Berlin", "ru")).toBe(
      "сб, 12 дек., 02:00",
    );
    expect(
      windowSpan("2026-12-09T10:00:00Z", "2026-12-09T10:30:00Z", NOW, "Europe/Berlin", "en"),
    ).toBe("11:00 – 11:30");
    expect(
      windowSpan("2026-12-12T01:00:00Z", "2026-12-12T03:00:00Z", NOW, "Europe/Berlin", "en"),
    ).toBe("Sat, Dec 12, 02:00 – 04:00");
    expect(
      windowSpan("2026-12-09T22:00:00Z", "2026-12-10T01:00:00Z", NOW, "Europe/Berlin", "en"),
    ).toBe("23:00 – Thu, Dec 10, 02:00");
  });
});

describe("words", () => {
  test("name the states and the objects in English and Russian", async () => {
    const states = ["active", "planned", "ended"] as const;
    const objects = ["integration", "route", "team"] as const;
    expect(states.map((s) => stateText(i18n.t, s))).toEqual(["Active", "Planned", "Ended"]);
    expect(objects.map((o) => objectTypeText(i18n.t, o))).toEqual(["Integration", "Route", "Team"]);
    await i18n.changeLanguage("ru");
    expect(states.map((s) => stateText(i18n.t, s))).toEqual([
      "Идёт",
      "Запланировано",
      "Закончилось",
    ]);
    expect(objects.map((o) => objectTypeText(i18n.t, o))).toEqual([
      "Интеграция",
      "Маршрут",
      "Команда",
    ]);
  });
});

describe("the banner and the next change", () => {
  test("the banner names the latest end of the active windows", () => {
    expect(maintenanceUntil([])).toBeUndefined();
    expect(
      maintenanceUntil([
        { end: "2026-12-09T10:30:00Z" },
        { end: "2026-12-09T12:00:00Z" },
        { end: "2026-12-09T11:00:00Z" },
      ]),
    ).toBe("2026-12-09T12:00:00Z");
  });

  test("the next change is the earliest planned start or active end", () => {
    expect(nextTransition([])).toBeUndefined();
    expect(
      nextTransition([
        { state: "active", start: "2026-12-09T09:00:00Z", end: "2026-12-09T12:00:00Z" },
        { state: "planned", start: "2026-12-09T11:00:00Z", end: "2026-12-09T13:00:00Z" },
        { state: "ended", start: "2026-12-09T08:00:00Z", end: "2026-12-09T09:00:00Z" },
      ]),
    ).toBe(Date.parse("2026-12-09T11:00:00Z"));
  });
});
