// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// The rows of the Alert Group list (C-09.FR-13, FR-24; C-10.FR-13, FR-14, FR-16; C-13.FR-12; C-17.FR-3; C-34.FR-20;
// C-37.FR-13). On a desktop a table: status with the badge "Kept back" and the Delivery problem mark, #N with the mark
// "→ #{M}" of an attached Alert Group or how many are attached to a main one, title, Severity level, Urgent, Route,
// Integrations, Teams, firing and total Alerts, Owner, Assignees (C-32.FR-18), Snooze end, the badge "Unclaimed",
// start, duration, last change, Reopen count, the label columns the user picked and the "…" menu of Commands. On a
// phone compact rows — status, the badges "Unclaimed" and "Kept back", #N with the mark or the count, title, Urgent
// mark, duration, Owner, Assignees and the Delivery problem in words, a link to the page, with the menu beside it — so
// that nothing scrolls sideways. While the user selects, each row has a checkbox. Titles, summaries and label values
// come from alerts: text only.

import { Link } from "@tanstack/react-router";
import type { TFunction } from "i18next";
import { MailWarningIcon } from "lucide-react";
import { createContext, useContext, useMemo, useSyncExternalStore } from "react";
import { useTranslation } from "react-i18next";

import type { AlertGroup } from "../api/gen/model";
import { problemText } from "../lib/api";
import { useTimeFormat } from "../lib/time";
import {
  AttachedCount,
  AttachedMark,
  EntityLink,
  StatusBadge,
  UnclaimedBadge,
  UrgentMark,
  assigneesText,
  statusLabel,
} from "./alert-group-header";
import { KeptBackBadge } from "./alert-group-kept-back";
import { useCan } from "./app-shell";
import { CommandMenu, personName } from "./command-buttons";
import { type CursorList, type DataColumn, DataTable } from "./data-table";
import { severityLabel } from "./integration-alerts";
import { DateTime, Duration, elapsedSeconds, formatElapsed, useNow } from "./relative-time";
import { TeamEntries } from "./team-membership";
import { Button } from "./ui/button";

/** The width from which the list is a table and the filters a side panel (Tailwind's lg). */
const WIDE = "(min-width: 1024px)";

function subscribeWide(callback: () => void): () => void {
  const query = window.matchMedia(WIDE);
  query.addEventListener("change", callback);
  return () => query.removeEventListener("change", callback);
}

/** Whether the window is wide enough for the table and the side panel. */
export function useWideLayout(): boolean {
  return useSyncExternalStore(subscribeWide, () => window.matchMedia(WIDE).matches);
}

const NONE = <span className="text-muted-foreground">—</span>;

/** The selection of the list for a bulk command: whether rows show checkboxes, and which are ticked. */
export interface Selection {
  selecting: boolean;
  selected: ReadonlySet<string>;
  toggle: (id: string) => void;
}

export const SelectionContext = createContext<Selection>({
  selecting: false,
  selected: new Set(),
  toggle: () => {},
});

function SelectBox({ row }: { row: AlertGroup }) {
  const { t } = useTranslation();
  const { selected, toggle } = useContext(SelectionContext);
  return (
    <input
      type="checkbox"
      className="size-4 shrink-0 accent-primary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
      aria-label={t("commands.bulk.selectOne", { number: row.number })}
      checked={selected.has(row.id)}
      onChange={() => toggle(row.id)}
      data-testid="select-row"
    />
  );
}

/** The mark of a row with a Delivery problem; its tooltip says where to look. */
export function DeliveryProblemMark() {
  const { t } = useTranslation();
  const text = t("alertGroups.deliveryProblem");
  return (
    <span
      role="img"
      aria-label={text}
      title={text}
      className="inline-flex shrink-0 text-destructive"
      data-testid="delivery-problem-mark"
    >
      <MailWarningIcon aria-hidden="true" className="size-4" />
    </span>
  );
}

function StatusCell({ row }: { row: AlertGroup }) {
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      <StatusBadge status={row.status} />
      {row.kept_back && <KeptBackBadge />}
      {row.delivery_problem && <DeliveryProblemMark />}
    </span>
  );
}

function OwnerCell({ row }: { row: AlertGroup }) {
  const { t } = useTranslation();
  return row.owner === undefined ? (
    NONE
  ) : (
    <span className="wrap-anywhere" data-testid="owner">
      {personName(t, row.owner)}
    </span>
  );
}

function AssigneesCell({ row }: { row: AlertGroup }) {
  const { t } = useTranslation();
  return row.assignees.length === 0 ? (
    NONE
  ) : (
    <span className="wrap-anywhere" data-testid="assignees">
      {assigneesText(t, row.assignees)}
    </span>
  );
}

function SnoozeEndCell({ row }: { row: AlertGroup }) {
  const { t } = useTranslation();
  const { dateTime } = useTimeFormat();
  if (row.status !== "snoozed") {
    return NONE;
  }
  return (
    <span className="whitespace-nowrap" data-testid="snooze-end">
      {row.snooze_until ? dateTime(row.snooze_until) : t("alertGroups.noEnd")}
    </span>
  );
}

function NumberCell({ row }: { row: AlertGroup }) {
  return (
    <span className="inline-flex flex-col items-start gap-0.5">
      <Link
        to="/alert-groups/$alertGroupId"
        params={{ alertGroupId: row.id }}
        className="font-mono whitespace-nowrap text-primary underline-offset-4 hover:underline focus-visible:underline"
      >
        #{row.number}
      </Link>
      {row.attached_to !== null && <AttachedMark main={row.attached_to} className="text-xs" />}
      {row.attached_count > 0 && <AttachedCount count={row.attached_count} />}
    </span>
  );
}

function TitleCell({ row }: { row: AlertGroup }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <Link
        to="/alert-groups/$alertGroupId"
        params={{ alertGroupId: row.id }}
        className="font-medium wrap-anywhere text-foreground underline-offset-4 hover:underline focus-visible:underline"
        data-testid="alert-group-title"
      >
        {row.title}
      </Link>
      {row.summary && (
        <span className="line-clamp-2 text-xs text-muted-foreground wrap-anywhere">
          {row.summary}
        </span>
      )}
    </div>
  );
}

function RouteCell({ row }: { row: AlertGroup }) {
  const can = useCan("routes:read");
  return <EntityLink entity={row.route} to="/routes/$routeId" can={can} />;
}

function alertCounts(t: TFunction, row: AlertGroup): string {
  return t("alertGroups.alertCounts", {
    count: row.firing_alert_count,
    total: row.firing_alert_count + row.resolved_alert_count,
  });
}

/** The desktop columns, with one per picked label, a checkbox while selecting and the menu of Commands. */
function useColumns(labelColumns: readonly string[], selecting: boolean): DataColumn<AlertGroup>[] {
  const { t } = useTranslation();
  return useMemo(
    (): DataColumn<AlertGroup>[] => [
      ...(selecting
        ? [
            {
              id: "select",
              header: t("commands.bulk.selectColumn"),
              className: "w-8",
              Cell: SelectBox,
            },
          ]
        : []),
      {
        id: "status",
        header: t("alertGroups.columns.status"),
        Cell: StatusCell,
      },
      { id: "number", header: "#", Cell: NumberCell },
      {
        id: "title",
        header: t("alertGroups.columns.title"),
        className: "min-w-56",
        Cell: TitleCell,
      },
      {
        id: "severity",
        header: t("alertGroups.fields.severity"),
        text: (row) => severityLabel(t, row.severity_level),
      },
      {
        id: "urgent",
        header: t("alertGroups.urgent"),
        Cell: ({ row }) => (row.urgent ? <UrgentMark /> : NONE),
      },
      {
        id: "route",
        header: t("alertGroups.fields.route"),
        className: "min-w-24",
        Cell: RouteCell,
      },
      {
        id: "integrations",
        header: t("alertGroups.fields.integrations"),
        className: "min-w-24",
        Cell: ({ row }) => (
          <span className="wrap-anywhere">{row.integrations.map((i) => i.name).join(", ")}</span>
        ),
      },
      {
        id: "teams",
        header: t("alertGroups.fields.teams"),
        className: "min-w-24",
        Cell: ({ row }) =>
          row.teams.length === 0 ? NONE : <TeamEntries entries={row.teams} testId="teams" />,
      },
      {
        id: "alerts",
        header: t("alertGroups.fields.alerts"),
        className: "whitespace-nowrap",
        text: (row) => alertCounts(t, row),
      },
      { id: "owner", header: t("alertGroups.columns.owner"), Cell: OwnerCell },
      {
        id: "assignees",
        header: t("alertGroups.assignees.column"),
        className: "min-w-28",
        Cell: AssigneesCell,
      },
      { id: "snooze_end", header: t("alertGroups.columns.snoozeEnd"), Cell: SnoozeEndCell },
      {
        id: "unclaimed",
        header: t("alertGroups.columns.unclaimed"),
        Cell: ({ row }) => (row.unclaimed ? <UnclaimedBadge /> : null),
      },
      {
        id: "started",
        header: t("alertGroups.fields.started"),
        Cell: ({ row }) => <DateTime iso={row.started_at} />,
      },
      {
        id: "duration",
        header: t("alertGroups.fields.duration"),
        Cell: ({ row }) => <Duration start={row.started_at} end={row.resolved_at} />,
      },
      {
        id: "last_change",
        header: t("alertGroups.columns.lastChange"),
        Cell: ({ row }) => <DateTime iso={row.last_changed_at} />,
      },
      {
        id: "reopened",
        header: t("alertGroups.columns.reopened"),
        Cell: ({ row }) =>
          row.reopen_count > 0 ? (
            <span className="whitespace-nowrap">×{row.reopen_count}</span>
          ) : (
            NONE
          ),
      },
      ...labelColumns.map((name): DataColumn<AlertGroup> => ({
        id: `label:${name}`,
        header: name,
        className: "min-w-24 font-mono text-xs",
        Cell: ({ row }) => {
          const value = row.label_values?.[name];
          return value === undefined ? (
            NONE
          ) : (
            <span className="wrap-anywhere" data-testid="label-value">
              {value}
            </span>
          );
        },
      })),
      {
        id: "commands",
        header: t("commands.column"),
        Cell: ({ row }) => <CommandMenu group={row} />,
      },
    ],
    [t, labelColumns, selecting],
  );
}

/** A compact row of a phone: status, #N, Urgent mark and duration over the title, all one link. */
function CompactRow({ row }: { row: AlertGroup }) {
  const { t } = useTranslation();
  const at = useNow();
  const { selecting } = useContext(SelectionContext);
  const owner = row.owner === undefined ? undefined : personName(t, row.owner);
  const base = t(row.urgent ? "alertGroups.rowLabelUrgent" : "alertGroups.rowLabel", {
    title: row.title,
    number: row.number,
    status: statusLabel(t, row.status),
    duration: formatElapsed(t, elapsedSeconds(row.started_at, row.resolved_at, at)),
  });
  const withOwner =
    owner === undefined ? base : t("alertGroups.rowLabelOwner", { label: base, name: owner });
  const withUnclaimed = row.unclaimed
    ? t("alertGroups.rowLabelUnclaimed", { label: withOwner })
    : withOwner;
  const withKeptBack = row.kept_back
    ? t("alertGroups.keptBack.rowLabel", { label: withUnclaimed })
    : withUnclaimed;
  const withAttached =
    row.attached_to !== null
      ? t("alertGroups.attach.rowLabel", { label: withKeptBack, number: row.attached_to.number })
      : row.attached_count > 0
        ? t("alertGroups.attach.rowLabelMain", { label: withKeptBack, count: row.attached_count })
        : withKeptBack;
  const label = row.delivery_problem
    ? t("alertGroups.rowLabelDeliveryProblem", { label: withAttached })
    : withAttached;
  return (
    <li
      className="flex min-w-0 items-start border-t first:border-t-0"
      data-testid="alert-group-row"
    >
      {selecting && (
        <div className="flex shrink-0 items-center self-stretch pl-3">
          <SelectBox row={row} />
        </div>
      )}
      <Link
        to="/alert-groups/$alertGroupId"
        params={{ alertGroupId: row.id }}
        aria-label={label}
        className="flex min-w-0 flex-1 flex-col gap-1 px-3 py-2.5 outline-none hover:bg-accent focus-visible:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
      >
        <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <StatusBadge status={row.status} />
          {row.unclaimed && <UnclaimedBadge />}
          {row.kept_back && <KeptBackBadge />}
          <span className="font-mono text-sm text-muted-foreground">#{row.number}</span>
          {row.attached_to !== null && <AttachedMark main={row.attached_to} />}
          {row.attached_count > 0 && <AttachedCount count={row.attached_count} />}
          {row.urgent && <UrgentMark />}
          <Duration
            start={row.started_at}
            end={row.resolved_at}
            className="ml-auto text-sm text-muted-foreground"
          />
        </span>
        <span className="text-sm font-medium wrap-anywhere" data-testid="alert-group-title">
          {row.title}
        </span>
        {owner !== undefined && (
          <span className="text-xs text-muted-foreground wrap-anywhere" data-testid="owner">
            {t("alertGroups.owner", { name: owner })}
          </span>
        )}
        {row.assignees.length > 0 && (
          <span className="text-xs text-muted-foreground wrap-anywhere" data-testid="assignees">
            {t("alertGroups.assignees.line", { list: assigneesText(t, row.assignees) })}
          </span>
        )}
        {row.delivery_problem && (
          <span
            className="flex items-start gap-1 text-xs text-destructive"
            data-testid="delivery-problem-text"
          >
            <MailWarningIcon aria-hidden="true" className="mt-px size-3.5 shrink-0" />
            <span className="min-w-0 wrap-anywhere">{t("alertGroups.deliveryProblem")}</span>
          </span>
        )}
      </Link>
      <div className="shrink-0 py-2 pr-2">
        <CommandMenu group={row} />
      </div>
    </li>
  );
}

export interface AlertGroupTableProps {
  list: CursorList<AlertGroup>;
  labelColumns: readonly string[];
  /** The text when nothing matches. */
  empty: string;
  wide: boolean;
}

export function AlertGroupTable({ list, labelColumns, empty, wide }: AlertGroupTableProps) {
  const { t } = useTranslation();
  const { selecting } = useContext(SelectionContext);
  const columns = useColumns(labelColumns, selecting);
  if (wide) {
    return (
      <DataTable
        label={t("alertGroups.title")}
        columns={columns}
        list={list}
        rowId={(g) => g.id}
        empty={empty}
      />
    );
  }
  return (
    <div className="flex flex-col gap-3">
      <div className="rounded-lg border">
        {list.items.length === 0 ? (
          <p className="px-3 py-6 text-center text-sm text-muted-foreground" role="status">
            {list.isLoading ? t("common.loading") : list.error ? problemText(t, list.error) : empty}
          </p>
        ) : (
          <ul aria-label={t("alertGroups.title")}>
            {list.items.map((g) => (
              <CompactRow key={g.id} row={g} />
            ))}
          </ul>
        )}
      </div>
      {list.items.length > 0 && list.error !== null && (
        <p className="text-sm text-destructive" role="alert">
          {problemText(t, list.error)}
        </p>
      )}
      {list.hasMore && (
        <div>
          <Button
            variant="outline"
            className="w-full"
            disabled={list.isLoadingMore}
            onClick={list.loadMore}
          >
            {list.isLoadingMore ? t("common.loading") : t("table.loadMore")}
          </Button>
        </div>
      )}
    </div>
  );
}
