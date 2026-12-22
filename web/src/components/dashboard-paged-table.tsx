// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Who was Paged" of the dashboard of the Home page (C-40.FR-6, FR-9): the load of On-calls, a row for each User whom a
// Page of an Escalation chain named on the Alert Groups of the period, with "Paged", "Calls", "Direct messages", "Outside Working hours",
// "Not reached" and "Acknowledged first". The rows go by total Pages, most first, then by name, and every
// header sorts in the page's own state, with `aria-sort` on the sorted one. The notes under the table say from when
// "Outside Working hours" counts, how "Acknowledged first" differs from By people, and why time On-call is not shown.
// Nobody Paged says so, and while no Escalation chain exists says that too, with a link for those who may make one.
// The table scrolls inside its own region, so that a phone does not scroll sideways.

import { Link } from "@tanstack/react-router";
import { ArrowDownIcon, ArrowUpDownIcon, ArrowUpIcon } from "lucide-react";
import { useId, useState } from "react";
import { useTranslation } from "react-i18next";

import { useListEscalationChains } from "../api/gen/endpoints/escalation-chains/escalation-chains";
import type { PageStatistics } from "../api/gen/model";
import {
  type PagedColumn,
  type PagedSort,
  nextPagedSort,
  pageStatisticsQuery,
  sortPaged,
} from "../lib/dashboard";
import { useTimeFormat } from "../lib/time";
import { useCan } from "./app-shell";
import { DashboardPart, useDashboardRead } from "./dashboard-part";
import { cn } from "./ui/utils";

const LINK =
  "text-primary underline-offset-4 hover:underline focus-visible:underline focus-visible:outline-none";

/** "Nobody was Paged in this period.", and, while no Escalation chain exists, that none Pages anyone yet. */
function NobodyPaged() {
  const { t } = useTranslation();
  const canRead = useCan("escalation-chains:read");
  const canWrite = useCan("escalation-chains:write");
  const chains = useListEscalationChains({ limit: 1 }, { query: { enabled: canRead } });
  const none = chains.data !== undefined && chains.data.items.length === 0;
  return (
    <div className="flex flex-col gap-1 text-sm text-muted-foreground" data-testid="paged-empty">
      <p>{t("dashboard.paged.empty")}</p>
      {none && (
        <p data-testid="paged-no-chains">
          {t("dashboard.paged.noChains")}{" "}
          {canWrite && (
            <Link to="/escalation-chains" className={LINK}>
              {t("escalation.title")}
            </Link>
          )}
        </p>
      )}
    </div>
  );
}

function SortHeader({
  column,
  sort,
  onSort,
  describedBy,
  className,
  children,
}: {
  column: PagedColumn;
  sort: PagedSort | undefined;
  onSort: (next: PagedSort) => void;
  describedBy?: string;
  className?: string;
  children: string;
}) {
  const sorted = sort?.column === column;
  const Icon = !sorted ? ArrowUpDownIcon : sort.descending ? ArrowDownIcon : ArrowUpIcon;
  return (
    <th
      scope="col"
      aria-sort={sorted ? (sort.descending ? "descending" : "ascending") : undefined}
      className={cn(
        "px-3 py-2 align-bottom font-medium whitespace-nowrap text-muted-foreground",
        className,
      )}
    >
      <button
        type="button"
        className={cn(
          "-mx-1 inline-flex items-center gap-1 rounded-md px-1 text-left text-inherit outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring",
          sorted && "text-foreground",
        )}
        aria-describedby={describedBy}
        data-testid={`paged-sort-${column}`}
        onClick={() => onSort(nextPagedSort(sort, column))}
      >
        <span>{children}</span>
        <Icon aria-hidden="true" className={cn("size-3.5 shrink-0", !sorted && "opacity-50")} />
      </button>
    </th>
  );
}

export interface PagedTableProps {
  statistics: PageStatistics;
  /** The sorting a header chose; none is the order of total Pages. */
  sort: PagedSort | undefined;
  onSort: (next: PagedSort) => void;
}

/** The table of a read of "Who was Paged". */
export function PagedTable({ statistics, sort, onSort: setSort }: PagedTableProps) {
  const { t } = useTranslation();
  const { dateTime } = useTimeFormat();
  const id = useId();
  if (statistics.items.length === 0) {
    return <NobodyPaged />;
  }
  const rows = sortPaged(statistics.items, sort);
  const title = t("dashboard.paged.title");
  const people = t("dashboard.paged.people", { count: statistics.items.length });
  const since = statistics.outside_working_hours_since;
  const cell = "px-3 py-2 text-right tabular-nums";
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <div
        className="overflow-x-auto rounded-md border outline-none focus-visible:ring-2 focus-visible:ring-ring"
        role="region"
        aria-label={title}
        tabIndex={0}
        data-testid="paged-region"
      >
        <table
          className="w-full min-w-[40rem] border-collapse text-left text-sm"
          data-testid="paged-table"
        >
          <caption className="sr-only">
            {sort === undefined ? t("dashboard.paged.captionDefault", { people }) : people}
          </caption>
          <thead className="bg-muted/50">
            <tr>
              <SortHeader column="name" sort={sort} onSort={setSort} className="min-w-32">
                {t("statistics.columns.name")}
              </SortHeader>
              <SortHeader column="paged" sort={sort} onSort={setSort} className="text-right">
                {t("dashboard.paged.paged")}
              </SortHeader>
              <SortHeader column="calls" sort={sort} onSort={setSort} className="text-right">
                {t("dashboard.paged.calls")}
              </SortHeader>
              <SortHeader
                column="direct_messages"
                sort={sort}
                onSort={setSort}
                className="text-right"
              >
                {t("dashboard.paged.directMessages")}
              </SortHeader>
              <SortHeader
                column="outside_working_hours"
                sort={sort}
                onSort={setSort}
                describedBy={`${id}-outside`}
                className="text-right"
              >
                {t("dashboard.paged.outsideWorkingHours")}
              </SortHeader>
              <SortHeader column="not_reached" sort={sort} onSort={setSort} className="text-right">
                {t("dashboard.paged.notReached")}
              </SortHeader>
              <SortHeader
                column="acknowledged_first"
                sort={sort}
                onSort={setSort}
                describedBy={`${id}-first`}
                className="text-right"
              >
                {t("statistics.columns.acknowledgedFirst")}
              </SortHeader>
            </tr>
          </thead>
          <tbody>
            {rows.map((item) => (
              <tr key={item.user.id} className="border-t align-top" data-testid="paged-row">
                <th scope="row" className="px-3 py-2 font-normal">
                  <span className="font-medium wrap-anywhere" data-testid="paged-name">
                    {item.user.deactivated
                      ? t("alertGroups.deactivated", { name: item.user.name })
                      : item.user.name}
                  </span>
                </th>
                <td className={cell} data-testid="paged-paged">
                  {item.paged_count}
                </td>
                <td className={cell} data-testid="paged-calls">
                  {item.calls_count}
                </td>
                <td className={cell} data-testid="paged-direct-messages">
                  {item.direct_messages_count}
                </td>
                <td className={cell} data-testid="paged-outside">
                  {item.outside_working_hours_count}
                </td>
                <td className={cell} data-testid="paged-not-reached">
                  {item.not_reached_count}
                </td>
                <td className={cell} data-testid="paged-first">
                  {item.acknowledged_first_count}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <ul
        className="flex flex-col gap-1 text-xs text-muted-foreground"
        data-testid="paged-notes"
        aria-label={t("dashboard.paged.notes")}
      >
        <li id={`${id}-outside`} data-testid="paged-outside-note">
          {t("dashboard.paged.outsideNote")}{" "}
          {since === null
            ? t("dashboard.paged.outsideNone")
            : t("dashboard.paged.outsideSince", { since: dateTime(since) })}
        </li>
        <li id={`${id}-first`}>{t("dashboard.paged.firstNote")}</li>
        <li>{t("dashboard.paged.onCallNote")}</li>
      </ul>
    </div>
  );
}

/**
 * "Who was Paged": the part of the table, reading the period and the filters of the dashboard. The sorting is the
 * page's own state, kept while the period and the filters change.
 */
export function DashboardPagedTable({ query }: { query: ReturnType<typeof pageStatisticsQuery> }) {
  const { t } = useTranslation();
  const read = useDashboardRead(query);
  const [sort, setSort] = useState<PagedSort | undefined>(undefined);
  return (
    <DashboardPart
      title={t("dashboard.paged.title")}
      hint={t("dashboard.paged.hint")}
      reads={[read]}
      testId="dashboard-paged-part"
    >
      {() =>
        read.data === undefined ? null : (
          <PagedTable statistics={read.data} sort={sort} onSort={setSort} />
        )
      }
    </DashboardPart>
  );
}
