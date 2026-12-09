// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Maintenance windows in the SPA (C-34.FR-4, FR-20): the presets of "Start maintenance" (`maintenance.presets`), the
// limits of a window (`maintenance.limits`), the times of a window as a person reads and enters them in the time zone of
// their profile — the time alone on the day of now, the date with it on any other day — and as the API takes them, RFC
// 3339 to the whole second with the offset of that time zone; the span of a window, its state and its object in words,
// and the end the banner of an object names.

import { TZDate } from "@date-fns/tz";
import { formatISO } from "date-fns";
import type { TFunction } from "i18next";

import type {
  MaintenanceObjectType,
  MaintenanceWindow,
  MaintenanceWindowState,
} from "../api/gen/model";
import { clock, fromLocalInput, toLocalInput } from "./schedule-time";
import { dayIn } from "./time";

/** `maintenance.presets`: what "Start maintenance" offers, in seconds — 30 minutes, 1 hour, 2 hours and 4 hours. */
export const MAINTENANCE_PRESETS: readonly number[] = [30 * 60, 60 * 60, 2 * 60 * 60, 4 * 60 * 60];

/** A preset as the form names it: "30 minutes", "1 hour", "2 hours". */
export function presetLabel(t: TFunction, seconds: number): string {
  return seconds < 60 * 60
    ? t("maintenance.presets.minutes", { count: Math.round(seconds / 60) })
    : t("maintenance.presets.hours", { count: Math.round(seconds / (60 * 60)) });
}

/** `maintenance.limits`: a window lasts at most 7 days from its start, and a planned one starts at most 90 days ahead. */
export const MAINTENANCE_LIMITS = { longestDays: 7, aheadDays: 90 } as const;

/** A number of days as the refusals of the limits name it: "7 days", «7 дней». */
export function daysText(t: TFunction, days: number): string {
  return t("maintenance.days", { count: days });
}

/**
 * How long before now "Start maintenance" sends its start, in seconds. The server opens a window now for a start at
 * most 5 minutes before its now and plans one for a later start, so a start a minute back opens it now even when the
 * estimate of the server's clock runs a little ahead; the window starts at the second the server opened it all the same.
 */
export const START_LEEWAY_SECONDS = 60;

/** An instant as the API takes it: RFC 3339 to the whole second with the offset of the zone, "2026-12-12T02:00:00+01:00". */
export function apiTime(instant: Date, zone: string): string {
  return formatISO(new TZDate(Math.floor(instant.getTime() / 1000) * 1000, zone));
}

/** The value of a `datetime-local` field for an instant: the wall clock of the zone, to the minute. */
export function inputValue(instant: Date | string, zone: string): string {
  return toLocalInput(typeof instant === "string" ? new Date(instant) : instant, zone);
}

/** The instant a `datetime-local` value names on the wall clock of the zone; null while it is no date and time. */
export function inputInstant(value: string, zone: string): Date | null {
  return fromLocalInput(value, zone);
}

/** What "Start maintenance" chose: a preset, in seconds, or an end entered ("Until"). */
export type StartChoice = { kind: "preset"; seconds: number } | { kind: "until" };

/**
 * The span "Start maintenance" sends at now, the server's now: from a little before now (START_LEEWAY_SECONDS), which
 * the server opens at its now, to now plus the preset, or to the end entered in the zone; undefined while that end is no
 * date and time.
 */
export function startSpan(
  choice: StartChoice,
  until: string,
  now: Date,
  zone: string,
): { start: string; end: string } | undefined {
  const start = apiTime(new Date(now.getTime() - START_LEEWAY_SECONDS * 1000), zone);
  if (choice.kind === "preset") {
    return { start, end: apiTime(new Date(now.getTime() + choice.seconds * 1000), zone) };
  }
  const end = inputInstant(until, zone);
  return end === null ? undefined : { start, end: apiTime(end, zone) };
}

/**
 * The span of a window entered as two `datetime-local` values in the zone, for "Plan a window" and "Change"; undefined
 * while either is no date and time. A value left as the window had it keeps its exact time, the seconds included, as
 * the read of the window gave it: the start of an active window is sent unchanged.
 */
export function enteredSpan(
  start: string,
  end: string,
  zone: string,
  kept?: Pick<MaintenanceWindow, "start" | "end">,
): { start: string; end: string } | undefined {
  const keep = (value: string, read: string | undefined): string | undefined => {
    if (read !== undefined && value === inputValue(read, zone)) {
      return read;
    }
    const at = inputInstant(value, zone);
    return at === null ? undefined : apiTime(at, zone);
  };
  const from = keep(start, kept?.start);
  const to = keep(end, kept?.end);
  return from === undefined || to === undefined ? undefined : { start: from, end: to };
}

/**
 * A time of a window in the zone: "14:30" on the day of now, "Sat, Dec 12, 02:00" on another day of the same year, and
 * the year with it in another year.
 */
export function windowTime(
  instant: Date | string,
  now: Date,
  zone: string,
  locale: string,
): string {
  const at = typeof instant === "string" ? new Date(instant) : instant;
  const day = dayIn(at, zone);
  const today = dayIn(now, zone);
  if (day === today) {
    return clock(at, zone, locale);
  }
  return new Intl.DateTimeFormat(locale, {
    weekday: "short",
    day: "numeric",
    month: "short",
    ...(day.slice(0, 4) === today.slice(0, 4) ? {} : { year: "numeric" }),
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
    timeZone: zone,
  }).format(at);
}

/** The span of a window: "14:00 – 14:30" today, "Sat, Dec 12, 02:00 – 04:00" within another day, dated at both ends across days. */
export function windowSpan(
  start: Date | string,
  end: Date | string,
  now: Date,
  zone: string,
  locale: string,
): string {
  const from = typeof start === "string" ? new Date(start) : start;
  const to = typeof end === "string" ? new Date(end) : end;
  const finish =
    dayIn(from, zone) === dayIn(to, zone)
      ? clock(to, zone, locale)
      : windowTime(to, now, zone, locale);
  return `${windowTime(from, now, zone, locale)} – ${finish}`;
}

/** The state of a window in words, as the filters of the list name it. */
export function stateText(t: TFunction, state: MaintenanceWindowState): string {
  switch (state) {
    case "active":
      return t("maintenance.state.active");
    case "planned":
      return t("maintenance.state.planned");
    default:
      return t("maintenance.state.ended");
  }
}

/** The kind of the object of a window in words: "Integration", "Route" or "Team". */
export function objectTypeText(t: TFunction, type: MaintenanceObjectType): string {
  switch (type) {
    case "integration":
      return t("maintenance.object.integration");
    case "route":
      return t("maintenance.object.route");
    default:
      return t("maintenance.object.team");
  }
}

/** The end the banner names: the latest end of the active windows, until which the object is in maintenance. */
export function maintenanceUntil(
  windows: readonly Pick<MaintenanceWindow, "end">[],
): string | undefined {
  let latest: string | undefined;
  for (const w of windows) {
    if (latest === undefined || Date.parse(w.end) > Date.parse(latest)) {
      latest = w.end;
    }
  }
  return latest;
}

/**
 * When the windows of an object next change state by the clock: the earliest start of a planned window or end of an
 * active one; undefined when none will.
 */
export function nextTransition(
  windows: readonly Pick<MaintenanceWindow, "state" | "start" | "end">[],
): number | undefined {
  let next: number | undefined;
  for (const w of windows) {
    const at =
      w.state === "planned"
        ? Date.parse(w.start)
        : w.state === "active"
          ? Date.parse(w.end)
          : undefined;
    if (at !== undefined && (next === undefined || at < next)) {
      next = at;
    }
  }
  return next;
}
