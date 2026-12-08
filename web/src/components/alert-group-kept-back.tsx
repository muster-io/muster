// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// A kept-back Alert Group (C-34.FR-20, C-34.AC-16; reference.md "Banners, warnings and notices"): the badge "Kept back"
// of the Alert Group page and of the rows of the list, and the banner of the page, "Kept back by the Maintenance window
// of {object} until {time}: nothing is delivered and no Escalation chain runs.", from the windows its read names. The
// objects of several windows are named together, after "Maintenance windows", which one window or several choose and
// not the plural rules of the language (Russian takes 21 as one), each a link to its page where the session may read
// it; the name comes from a person and is never parsed as markup. The time is when the ends of those windows alone stop keeping it
// back (C-34.FR-6, FR-7): the windows of its Route until the last of them ends, those of its Integrations and of its
// Teams until the first Integration or Team that no window covers any more; the latest of the rules that hold. It is
// in the time zone of the profile, with its date when it is not today. The live hint alert-group reads the Alert Group
// again when it stops being kept back, and the banner goes.

import { Link } from "@tanstack/react-router";
import { WrenchIcon } from "lucide-react";
import { Fragment } from "react";
import { Trans, useTranslation } from "react-i18next";

import type {
  AlertGroup,
  MaintenanceObjectType,
  MaintenanceWindowObject,
  MaintenanceWindowRef,
} from "../api/gen/model";
import { windowTime } from "../lib/maintenance";
import { useTimeFormat } from "../lib/time";
import { useCan } from "./app-shell";
import { useNow } from "./relative-time";
import { cn } from "./ui/utils";

/** The badge of a kept-back Alert Group, on its page and on its row of the list. */
export function KeptBackBadge({ className }: { className?: string }) {
  const { t } = useTranslation();
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 rounded-md border border-warning/60 bg-warning-surface px-1.5 py-0.5 text-xs font-medium whitespace-nowrap text-foreground",
        className,
      )}
      data-testid="kept-back-badge"
    >
      <WrenchIcon aria-hidden="true" className="size-3.5 text-amber-700 dark:text-warning" />
      {t("alertGroups.keptBack.badge")}
    </span>
  );
}

/**
 * When the ends of the windows alone stop keeping the Alert Group back: the windows of a Route hold until the last of
 * them ends; those of Integrations, and those of Teams, while every Integration, or Team, they cover has one, so until
 * the earliest of the last end of each; the Alert Group is kept back while any of these rules holds. Undefined without
 * a window. It reads only the objects and the ends: a window's urgent_passes is not in MaintenanceWindowRef, so for an
 * Urgent Alert Group it also counts the windows that let it through, which alone no longer hold it (C-34.FR-9), and may
 * name a later time than the end that releases it.
 */
export function keptBackUntil(
  windows: readonly Pick<MaintenanceWindowRef, "object" | "end">[],
): Date | undefined {
  const lastEnd = new Map<string, { type: MaintenanceObjectType; end: number }>();
  for (const w of windows) {
    const key = `${w.object.type}:${w.object.id}`;
    const end = Date.parse(w.end);
    const seen = lastEnd.get(key);
    if (seen === undefined || end > seen.end) {
      lastEnd.set(key, { type: w.object.type, end });
    }
  }
  const rules = new Map<MaintenanceObjectType, number>();
  for (const { type, end } of lastEnd.values()) {
    const held = rules.get(type);
    rules.set(
      type,
      held === undefined ? end : type === "route" ? Math.max(held, end) : Math.min(held, end),
    );
  }
  let until: number | undefined;
  for (const end of rules.values()) {
    until = until === undefined ? end : Math.max(until, end);
  }
  return until === undefined ? undefined : new Date(until);
}

/** The objects of the windows, each once, in the order of the windows. */
function objectsOf(windows: readonly MaintenanceWindowRef[]): MaintenanceWindowObject[] {
  const seen = new Set<string>();
  const objects: MaintenanceWindowObject[] = [];
  for (const w of windows) {
    const key = `${w.object.type}:${w.object.id}`;
    if (!seen.has(key)) {
      seen.add(key);
      objects.push(w.object);
    }
  }
  return objects;
}

const LINK =
  "font-medium wrap-anywhere text-primary underline-offset-4 hover:underline focus-visible:underline";

/** An object of a window: a link to its page with the Permission to read it, its name otherwise. */
function ObjectName({ object }: { object: MaintenanceWindowObject }) {
  const canIntegrations = useCan("integrations:read");
  const canRoutes = useCan("routes:read");
  const canTeams = useCan("teams:read");
  const name = <span data-testid="kept-back-object">{object.name}</span>;
  switch (object.type) {
    case "integration":
      return canIntegrations ? (
        <Link
          to="/integrations/$integrationId"
          params={{ integrationId: object.id }}
          className={LINK}
        >
          {name}
        </Link>
      ) : (
        name
      );
    case "route":
      return canRoutes ? (
        <Link to="/routes/$routeId" params={{ routeId: object.id }} className={LINK}>
          {name}
        </Link>
      ) : (
        name
      );
    default:
      return canTeams ? (
        <Link to="/teams/$teamId" params={{ teamId: object.id }} className={LINK}>
          {name}
        </Link>
      ) : (
        name
      );
  }
}

/**
 * The objects as a list in the language of the page, "payments and search"; it ignores the children Trans gives it, so
 * that no name passes through the text Trans parses.
 */
function ObjectList({ objects, locale }: { objects: MaintenanceWindowObject[]; locale: string }) {
  // The list is formatted over the ids, which are distinct, and each element of it is then the object of that id.
  const parts = new Intl.ListFormat(locale, { type: "conjunction" }).formatToParts(
    objects.map((o) => o.id),
  );
  return (
    <>
      {parts.map((part, i) => {
        if (part.type === "literal") {
          return <Fragment key={`literal-${i}`}>{part.value}</Fragment>;
        }
        const object = objects.find((o) => o.id === part.value);
        return object === undefined ? null : <ObjectName key={object.id} object={object} />;
      })}
    </>
  );
}

/** The banner of the Alert Group page while Maintenance windows keep it back; nothing otherwise. */
export function KeptBackBanner({
  group,
}: {
  group: Pick<AlertGroup, "kept_back" | "maintenance_windows">;
}) {
  const { i18n } = useTranslation();
  const { timeZone } = useTimeFormat();
  const now = useNow();
  const windows = group.maintenance_windows;
  const until = keptBackUntil(windows);
  if (!group.kept_back || until === undefined) {
    return null;
  }
  const locale = i18n.resolvedLanguage ?? "en";
  return (
    <p
      className="flex items-start gap-2 rounded-lg border border-warning/60 bg-warning-surface px-3 py-2 text-sm break-words text-foreground"
      role="status"
      data-testid="kept-back-banner"
    >
      <WrenchIcon
        aria-hidden="true"
        className="mt-0.5 size-4 shrink-0 text-amber-700 dark:text-warning"
      />
      <span className="min-w-0">
        <Trans
          i18nKey={
            windows.length === 1
              ? "alertGroups.keptBack.banner"
              : "alertGroups.keptBack.bannerSeveral"
          }
          values={{ time: windowTime(until, new Date(now), timeZone, locale) }}
          components={{ objects: <ObjectList objects={objectsOf(windows)} locale={locale} /> }}
        />
      </span>
    </p>
  );
}
