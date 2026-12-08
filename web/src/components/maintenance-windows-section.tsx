// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The section "Maintenance windows" of an Integration, a Route and a Team page (C-34.FR-20, C-34.AC-1, AC-16): the
// active windows the read of the object names and its planned ones, each with its span in the time zone of the
// profile, its reason, who opened it and whether it lets Urgent Alert Groups through; with maintenance:write "Start
// maintenance", "Plan a window", and on each window "End now" (active), "Change" and "Delete" (planned). The Team section
// says that a window of a Team keeps an Alert Group back only while every Team of its Alerts is in one. The section
// keeps the read of the object, from which the page's banner counts the Alert Groups kept back, and its windows current:
// it reads them again on the live hint of the object, which a change of its windows sends, on the hints of Alert Groups
// while a window is active, when the server's clock reaches the next start or end, and every half minute for the planned
// ones. The buttons of a window are described by its state and span, so that a screen reader tells them apart. A row
// stacks on a phone, so that nothing scrolls sideways.

import { type QueryKey, useMutation, useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import { getGetIntegrationQueryKey } from "../api/gen/endpoints/integrations/integrations";
import {
  deleteMaintenanceWindow,
  endMaintenanceWindow,
  getListMaintenanceWindowsQueryKey,
  useListMaintenanceWindows,
} from "../api/gen/endpoints/maintenance-windows/maintenance-windows";
import { getGetRouteQueryKey } from "../api/gen/endpoints/routes/routes";
import { getGetTeamQueryKey } from "../api/gen/endpoints/teams/teams";
import type {
  ActorRef,
  HintEventType,
  ListMaintenanceWindowsParams,
  MaintenanceObjectType,
  MaintenanceWindow,
  MaintenanceWindowObject,
  ObjectMaintenance,
} from "../api/gen/model";
import { problemText, serverNow } from "../lib/api";
import { nextTransition, stateText, windowSpan } from "../lib/maintenance";
import { onHint } from "../lib/live";
import { useTimeFormat } from "../lib/time";
import { useCan } from "./app-shell";
import {
  MaintenanceWindowDialog,
  type WindowFormMode,
  windowProblemText,
} from "./maintenance-window-form";
import { useNow } from "./relative-time";
import { Button } from "./ui/button";
import { cn } from "./ui/utils";

/** How often the planned windows are read again, so that they follow the business clock. */
const REFRESH_MS = 30_000;
/** The most planned windows of one object the section lists. */
const PLANNED_LIMIT = 100;
/** The longest wait a browser timer takes (about 24 days); a later start or end is waited for again. */
const LONGEST_TIMER_MS = 2_147_483_647;
/** The prefix of the keys of every list of Maintenance windows. */
const LISTS_KEY: QueryKey = getListMaintenanceWindowsQueryKey().slice(0, 1);

/** The key of the read of the object, whose maintenance holds its active windows and the Alert Groups they keep back. */
function objectKey(type: MaintenanceObjectType, id: string): QueryKey {
  switch (type) {
    case "integration":
      return getGetIntegrationQueryKey(id);
    case "route":
      return getGetRouteQueryKey(id);
    default:
      return getGetTeamQueryKey(id);
  }
}

/** The live hint of the object, which the server sends when one of its windows changes. */
function hintOf(type: MaintenanceObjectType): HintEventType {
  switch (type) {
    case "integration":
      return "integration";
    case "route":
      return "route";
    default:
      return "team";
  }
}

/** Who opened a window: a person, a Service account, or either once deleted. */
export function openerName(
  t: TFunction,
  actor: Pick<ActorRef, "kind" | "name" | "deactivated">,
): string {
  const name =
    actor.kind === "service_account"
      ? t("audit.actor.serviceAccount", { name: actor.name })
      : actor.name;
  return actor.deactivated ? t("alertGroups.deactivated", { name }) : name;
}

/**
 * Calls `reread` a second after the server's clock reaches the next start of a planned window or end of an active one
 * among `windows`, when the server reads it in its new state; again after each read that names a later one.
 */
export function useAtNextTransition(
  windows: readonly Pick<MaintenanceWindow, "state" | "start" | "end">[],
  reread: () => void,
): void {
  const next = nextTransition(windows);
  useEffect(() => {
    if (next === undefined) {
      return undefined;
    }
    const timer = setTimeout(
      reread,
      Math.min(LONGEST_TIMER_MS, Math.max(0, next - serverNow()) + 1000),
    );
    return () => clearTimeout(timer);
  }, [next, reread]);
}

/**
 * Reads the object and its windows again whenever they may have changed. Returns the function that does it now, which
 * the buttons call after a change of their own.
 */
function useMaintenanceLive(
  object: MaintenanceWindowObject,
  active: readonly MaintenanceWindow[],
  planned: readonly MaintenanceWindow[],
): () => void {
  const queryClient = useQueryClient();
  const key = useMemo(() => objectKey(object.type, object.id), [object.type, object.id]);
  const refresh = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: key });
    void queryClient.invalidateQueries({ queryKey: LISTS_KEY });
  }, [queryClient, key]);
  const hasActive = active.length > 0;

  useEffect(
    () =>
      onHint(hintOf(object.type), (id) => {
        if (id === null || id === object.id) {
          refresh();
        }
      }),
    [object.type, object.id, refresh],
  );

  // An Alert Group that becomes kept back or stops being so changes the count of the banner.
  useEffect(() => {
    if (!hasActive) {
      return undefined;
    }
    const recount = () => {
      void queryClient.invalidateQueries({ queryKey: key });
    };
    const stopOne = onHint("alert-group", recount);
    const stopMany = onHint("alert-groups", recount);
    return () => {
      stopOne();
      stopMany();
    };
  }, [hasActive, key, queryClient]);

  // The next start of a planned window or end of an active one, read a moment after the clock reaches it.
  useAtNextTransition([...active, ...planned], refresh);

  // A planned window gone from the list started or was deleted: the read of the object names it once it is active.
  const plannedIds = planned.map((w) => w.id).join(",");
  const before = useRef(plannedIds);
  useEffect(() => {
    const now = new Set(plannedIds.split(","));
    const gone = before.current.split(",").some((id) => id !== "" && !now.has(id));
    before.current = plannedIds;
    if (gone) {
      void queryClient.invalidateQueries({ queryKey: key });
    }
  }, [plannedIds, key, queryClient]);

  return refresh;
}

function StateBadge({ window, id }: { window: MaintenanceWindow; id: string }) {
  const { t } = useTranslation();
  return (
    <span
      id={id}
      className={cn(
        "rounded-md px-1.5 py-0.5 text-xs font-medium",
        window.state === "active"
          ? "bg-warning-surface text-foreground ring-1 ring-warning/60"
          : "bg-muted text-muted-foreground",
      )}
      data-testid="maintenance-window-state"
    >
      {stateText(t, window.state)}
    </span>
  );
}

/** One window of the section with its buttons; "End now" and "Delete" act at once and say why when refused. */
function WindowRow({
  window,
  canWrite,
  onChange,
  onChanged,
}: {
  window: MaintenanceWindow;
  canWrite: boolean;
  onChange: () => void;
  onChanged: () => void;
}) {
  const { t, i18n } = useTranslation();
  const { timeZone } = useTimeFormat();
  const now = useNow();
  const id = useId();
  // The buttons name what they do; the state and the span of the window say which window they do it to.
  const described = `${id}-state ${id}-span`;
  const locale = i18n.resolvedLanguage ?? "en";
  const end = useMutation({
    mutationFn: () => endMaintenanceWindow(window.id),
    onSuccess: onChanged,
  });
  const remove = useMutation({
    mutationFn: () => deleteMaintenanceWindow(window.id, { headers: { "If-Match": window.etag } }),
    onSuccess: onChanged,
  });
  const error = end.error ?? remove.error;
  const busy = end.isPending || remove.isPending;
  return (
    <li
      className="flex min-w-0 flex-col gap-1.5 px-3.5 py-3 not-last:border-b"
      data-testid="maintenance-window"
      data-state={window.state}
      data-window-id={window.id}
    >
      <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        <StateBadge window={window} id={`${id}-state`} />
        <span
          id={`${id}-span`}
          className="text-sm font-medium wrap-anywhere"
          data-testid="maintenance-window-span"
        >
          {windowSpan(window.start, window.end, new Date(now), timeZone, locale)}
        </span>
      </span>
      <span
        className={cn("text-sm wrap-anywhere", window.reason === "" && "text-muted-foreground")}
        data-testid="maintenance-window-reason"
      >
        {window.reason === "" ? t("maintenance.noReason") : window.reason}
      </span>
      <span className="flex min-w-0 flex-wrap gap-x-2 gap-y-0.5 text-xs text-muted-foreground">
        <span className="wrap-anywhere" data-testid="maintenance-window-opener">
          {t("maintenance.openedBy", { name: openerName(t, window.created_by) })}
        </span>
        {window.urgent_passes && (
          <>
            <span aria-hidden="true">·</span>
            <span data-testid="maintenance-window-urgent">{t("maintenance.urgentMark")}</span>
          </>
        )}
      </span>
      {canWrite && (
        <span className="flex flex-wrap gap-2 pt-1">
          {window.state === "active" && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={busy}
              aria-describedby={described}
              onClick={() => {
                remove.reset();
                end.mutate();
              }}
            >
              {t("maintenance.endNow")}
            </Button>
          )}
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={busy}
            aria-describedby={described}
            onClick={onChange}
          >
            {t("maintenance.change")}
          </Button>
          {window.state === "planned" && (
            <Button
              type="button"
              variant="destructive"
              size="sm"
              disabled={busy}
              aria-describedby={described}
              onClick={() => {
                end.reset();
                remove.mutate();
              }}
            >
              {t("maintenance.delete")}
            </Button>
          )}
        </span>
      )}
      {error !== null && (
        <p className="text-sm text-destructive" role="alert" data-testid="maintenance-window-error">
          {windowProblemText(t, error)}
        </p>
      )}
    </li>
  );
}

export interface MaintenanceWindowsSectionProps {
  /** The Integration, Route or Team of the page. */
  object: MaintenanceWindowObject;
  /** The maintenance the read of the object names: its active windows; undefined without maintenance:read. */
  maintenance: ObjectMaintenance | undefined;
  /** Classes of the section, such as a frame that matches the page. */
  className?: string;
}

export function MaintenanceWindowsSection({
  object,
  maintenance,
  className,
}: MaintenanceWindowsSectionProps) {
  const { t } = useTranslation();
  const canRead = useCan("maintenance:read");
  const canWrite = useCan("maintenance:write");
  const params: ListMaintenanceWindowsParams = {
    object_type: object.type,
    object_id: object.id,
    state: "planned",
    limit: PLANNED_LIMIT,
  };
  const plannedRead = useListMaintenanceWindows(params, {
    query: { enabled: canRead, refetchInterval: REFRESH_MS, staleTime: 0 },
  });
  const active = maintenance?.windows ?? [];
  // The list is the latest start first; the section shows the soonest first.
  const planned = (plannedRead.data?.items ?? []).filter((w) => w.state === "planned").toReversed();
  const refresh = useMaintenanceLive(object, active, planned);
  const [dialog, setDialog] = useState<{ mode: WindowFormMode; window?: MaintenanceWindow } | null>(
    null,
  );
  if (!canRead || maintenance === undefined) {
    return null;
  }
  const windows = [...active, ...planned];
  return (
    <section
      className={cn("flex min-w-0 flex-col gap-3", className)}
      aria-labelledby="maintenance-windows-title"
      data-testid="maintenance-windows-section"
    >
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
        <h2 id="maintenance-windows-title" className="text-lg font-semibold">
          {t("maintenance.title")}
        </h2>
        {canWrite && (
          <div className="flex flex-wrap gap-2">
            <Button type="button" onClick={() => setDialog({ mode: "start" })}>
              {t("maintenance.start")}
            </Button>
            <Button type="button" variant="outline" onClick={() => setDialog({ mode: "plan" })}>
              {t("maintenance.plan")}
            </Button>
          </div>
        )}
      </div>
      {object.type === "team" && (
        <p className="text-sm text-muted-foreground" data-testid="maintenance-team-hint">
          {t("maintenance.teamHint")}
        </p>
      )}
      {windows.length === 0 ? (
        <p
          className={cn(
            "rounded-lg border border-dashed px-3.5 py-3 text-sm",
            plannedRead.isError ? "text-destructive" : "text-muted-foreground",
          )}
          role={plannedRead.isError ? "alert" : "status"}
          data-testid="maintenance-windows-empty"
        >
          {plannedRead.isError
            ? problemText(t, plannedRead.error)
            : plannedRead.data === undefined
              ? t("common.loading")
              : t("maintenance.empty")}
        </p>
      ) : (
        <ul className="flex min-w-0 flex-col rounded-lg border" data-testid="maintenance-windows">
          {windows.map((w) => (
            <WindowRow
              key={w.id}
              window={w}
              canWrite={canWrite}
              onChange={() => setDialog({ mode: "change", window: w })}
              onChanged={refresh}
            />
          ))}
        </ul>
      )}
      {windows.length > 0 && plannedRead.isError && (
        <p className="text-sm text-destructive" role="alert">
          {problemText(t, plannedRead.error)}
        </p>
      )}
      {canWrite && (
        <MaintenanceWindowDialog
          open={dialog !== null}
          onOpenChange={(open) => {
            if (!open) {
              setDialog(null);
            }
          }}
          mode={dialog?.mode ?? "start"}
          object={object}
          window={dialog?.window}
          onSaved={() => {
            setDialog(null);
            refresh();
          }}
          onReload={() => {
            setDialog(null);
            refresh();
          }}
        />
      )}
    </section>
  );
}
