// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The table of the page "Maintenance windows" (C-34.FR-20): the active, planned and ended windows of the Organization,
// the latest start first and page by page, each with its object linked to its page, its state, its start and end in the
// time zone of the profile, its reason and who opened it; filtered by state and by the kind of object, the filters in
// the URL. With maintenance:write an active window has "End now" and a planned one "Delete"; a Viewer sees the windows
// only, and the buttons of a row are described by its object and start, so that a screen reader tells them apart. The
// table scrolls inside its own box on a phone, so that the page never scrolls sideways. A change of a window sends the
// live hint of its object, on which the list is read again, as it is when the server's clock reaches the next start of a
// planned window or end of an active one it lists.

import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useCallback, useEffect, useMemo } from "react";
import { useTranslation } from "react-i18next";

import {
  deleteMaintenanceWindow,
  endMaintenanceWindow,
  getListMaintenanceWindowsQueryKey,
  listMaintenanceWindows,
} from "../api/gen/endpoints/maintenance-windows/maintenance-windows";
import {
  MaintenanceObjectType,
  type MaintenanceWindow,
  MaintenanceWindowState,
} from "../api/gen/model";
import { objectTypeText, stateText, windowTime } from "../lib/maintenance";
import { onHint } from "../lib/live";
import { useTimeFormat } from "../lib/time";
import { useCan } from "./app-shell";
import { type DataColumn, DataTable, useCursorList } from "./data-table";
import { windowProblemText } from "./maintenance-window-form";
import { openerName, useAtNextTransition } from "./maintenance-windows-section";
import { useNow } from "./relative-time";
import { Button } from "./ui/button";
import { Label } from "./ui/label";
import { NativeSelect, NativeSelectOption } from "./ui/native-select";
import { cn } from "./ui/utils";

/** The filters of the list, as the URL keeps them. */
export interface MaintenanceWindowSearch {
  state?: MaintenanceWindowState;
  object_type?: MaintenanceObjectType;
}

/** The prefix of the keys of every list of Maintenance windows. */
const LISTS_KEY = getListMaintenanceWindowsQueryKey().slice(0, 1);

const LINK =
  "min-w-0 font-medium wrap-anywhere text-primary underline-offset-4 hover:underline focus-visible:underline";

/** The ids of the texts of a row that describe its buttons: the kind of its object, its name and the start. */
function describedBy(row: MaintenanceWindow): { type: string; name: string; start: string } {
  const base = `maintenance-list-${row.id}`;
  return { type: `${base}-type`, name: `${base}-name`, start: `${base}-start` };
}

/** The object of a window, with a link to its page. */
function ObjectCell({ row }: { row: MaintenanceWindow }) {
  const { t } = useTranslation();
  const { object } = row;
  const ids = describedBy(row);
  const link =
    object.type === "integration" ? (
      <Link
        id={ids.name}
        to="/integrations/$integrationId"
        params={{ integrationId: object.id }}
        className={LINK}
      >
        {object.name}
      </Link>
    ) : object.type === "route" ? (
      <Link id={ids.name} to="/routes/$routeId" params={{ routeId: object.id }} className={LINK}>
        {object.name}
      </Link>
    ) : (
      <Link id={ids.name} to="/teams/$teamId" params={{ teamId: object.id }} className={LINK}>
        {object.name}
      </Link>
    );
  return (
    <span className="flex min-w-0 flex-col" data-testid="maintenance-list-object">
      <span id={ids.type} className="text-xs text-muted-foreground">
        {objectTypeText(t, object.type)}
      </span>
      {link}
    </span>
  );
}

function StateCell({ row }: { row: MaintenanceWindow }) {
  const { t } = useTranslation();
  return (
    <span
      className={cn(
        "rounded-md px-1.5 py-0.5 text-xs font-medium whitespace-nowrap",
        row.state === "active"
          ? "bg-warning-surface text-foreground ring-1 ring-warning/60"
          : "bg-muted text-muted-foreground",
      )}
      data-testid="maintenance-list-state"
    >
      {stateText(t, row.state)}
    </span>
  );
}

function TimeCell({ iso, id }: { iso: string; id?: string }) {
  const { i18n } = useTranslation();
  const { timeZone, dateTime } = useTimeFormat();
  const now = useNow();
  return (
    <time id={id} dateTime={iso} title={dateTime(iso)} className="whitespace-nowrap">
      {windowTime(iso, new Date(now), timeZone, i18n.resolvedLanguage ?? "en")}
    </time>
  );
}

function StartCell({ row }: { row: MaintenanceWindow }) {
  return <TimeCell iso={row.start} id={describedBy(row).start} />;
}

function EndCell({ row }: { row: MaintenanceWindow }) {
  return <TimeCell iso={row.end} />;
}

function ReasonCell({ row }: { row: MaintenanceWindow }) {
  const { t } = useTranslation();
  return row.reason === "" ? (
    <span className="text-muted-foreground">{t("maintenance.noReason")}</span>
  ) : (
    <span className="wrap-anywhere">{row.reason}</span>
  );
}

function OpenerCell({ row }: { row: MaintenanceWindow }) {
  const { t } = useTranslation();
  return <span className="wrap-anywhere">{openerName(t, row.created_by)}</span>;
}

/** "End now" of an active window and "Delete" of a planned one, which act at once and say why when refused. */
function ActionsCell({ row }: { row: MaintenanceWindow }) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const done = () => void queryClient.invalidateQueries({ queryKey: LISTS_KEY });
  const end = useMutation({ mutationFn: () => endMaintenanceWindow(row.id), onSuccess: done });
  const remove = useMutation({
    mutationFn: () => deleteMaintenanceWindow(row.id, { headers: { "If-Match": row.etag } }),
    onSuccess: done,
  });
  const error = end.error ?? remove.error;
  // The buttons name what they do; the object and the start of the row say which window they do it to.
  const ids = describedBy(row);
  const described = `${ids.type} ${ids.name} ${ids.start}`;
  return (
    <span className="flex flex-col items-start gap-1">
      {row.state === "active" && (
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={end.isPending}
          aria-describedby={described}
          onClick={() => end.mutate()}
        >
          {t("maintenance.endNow")}
        </Button>
      )}
      {row.state === "planned" && (
        <Button
          type="button"
          variant="destructive"
          size="sm"
          disabled={remove.isPending}
          aria-describedby={described}
          onClick={() => remove.mutate()}
        >
          {t("maintenance.delete")}
        </Button>
      )}
      {error !== null && (
        <span className="text-xs text-destructive" role="alert">
          {windowProblemText(t, error)}
        </span>
      )}
    </span>
  );
}

function Filters({
  search,
  onSearch,
}: {
  search: MaintenanceWindowSearch;
  onSearch: (patch: MaintenanceWindowSearch) => void;
}) {
  const { t } = useTranslation();
  return (
    <div
      className="grid gap-3 sm:grid-cols-[repeat(2,minmax(0,16rem))]"
      role="search"
      aria-label={t("maintenance.list.filters")}
    >
      <div className="flex min-w-0 flex-col gap-1.5">
        <Label htmlFor="maintenance-state">{t("maintenance.list.state")}</Label>
        <NativeSelect
          id="maintenance-state"
          className="w-full"
          value={search.state ?? ""}
          onChange={(e) =>
            onSearch({
              ...search,
              state: Object.values(MaintenanceWindowState).find((s) => s === e.target.value),
            })
          }
        >
          <NativeSelectOption value="">{t("maintenance.list.anyState")}</NativeSelectOption>
          {Object.values(MaintenanceWindowState).map((s) => (
            <NativeSelectOption key={s} value={s}>
              {stateText(t, s)}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      </div>
      <div className="flex min-w-0 flex-col gap-1.5">
        <Label htmlFor="maintenance-object-type">{t("maintenance.list.objectType")}</Label>
        <NativeSelect
          id="maintenance-object-type"
          className="w-full"
          value={search.object_type ?? ""}
          onChange={(e) =>
            onSearch({
              ...search,
              object_type: Object.values(MaintenanceObjectType).find((o) => o === e.target.value),
            })
          }
        >
          <NativeSelectOption value="">{t("maintenance.list.anyObject")}</NativeSelectOption>
          <NativeSelectOption value="integration">
            {t("maintenance.list.integrations")}
          </NativeSelectOption>
          <NativeSelectOption value="route">{t("maintenance.list.routes")}</NativeSelectOption>
          <NativeSelectOption value="team">{t("maintenance.list.teams")}</NativeSelectOption>
        </NativeSelect>
      </div>
    </div>
  );
}

export function MaintenanceWindowList({
  search,
  onSearch,
}: {
  search: MaintenanceWindowSearch;
  onSearch: (next: MaintenanceWindowSearch) => void;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const canWrite = useCan("maintenance:write");
  const filter = {
    ...(search.state === undefined ? {} : { state: search.state }),
    ...(search.object_type === undefined ? {} : { object_type: search.object_type }),
  };
  const list = useCursorList<MaintenanceWindow>(
    getListMaintenanceWindowsQueryKey(filter),
    (cursor, signal) => listMaintenanceWindows({ cursor, ...filter }, { signal }),
  );
  const reread = useCallback(
    () => void queryClient.invalidateQueries({ queryKey: LISTS_KEY }),
    [queryClient],
  );
  // A window changes with the hint of its object.
  useEffect(() => {
    const stops = (["integration", "route", "team"] as const).map((type) => onHint(type, reread));
    return () => {
      for (const stop of stops) {
        stop();
      }
    };
  }, [reread]);
  // A planned window starts and an active one ends by the clock, which sends no hint.
  useAtNextTransition(list.items, reread);
  const columns = useMemo((): DataColumn<MaintenanceWindow>[] => {
    const shown: DataColumn<MaintenanceWindow>[] = [
      {
        id: "object",
        header: t("maintenance.list.object"),
        className: "min-w-36",
        Cell: ObjectCell,
      },
      { id: "state", header: t("maintenance.list.state"), Cell: StateCell },
      { id: "start", header: t("maintenance.form.start"), Cell: StartCell },
      { id: "end", header: t("maintenance.form.end"), Cell: EndCell },
      { id: "reason", header: t("maintenance.reason"), className: "min-w-40", Cell: ReasonCell },
      {
        id: "opened-by",
        header: t("maintenance.list.openedBy"),
        className: "min-w-28",
        Cell: OpenerCell,
      },
    ];
    if (canWrite) {
      shown.push({ id: "actions", header: t("maintenance.list.actions"), Cell: ActionsCell });
    }
    return shown;
  }, [t, canWrite]);
  const filtered = search.state !== undefined || search.object_type !== undefined;
  return (
    <div className="flex min-w-0 flex-col gap-4">
      <Filters search={search} onSearch={onSearch} />
      <DataTable
        label={t("maintenance.title")}
        columns={columns}
        list={list}
        rowId={(row) => row.id}
        empty={filtered ? t("maintenance.list.emptyFiltered") : t("maintenance.list.empty")}
      />
    </div>
  );
}
