// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// One part of the dashboard of the Home page (C-40.FR-8): its heading with the hint of what it counts, a skeleton while
// its reads are pending, and, when one of them failed, the problem with "Try again", which reads the failed ones again.
// Each part reads through its own queries, so a failing part leaves the others. A read is read again every
// dashboard.refresh_interval while the page is visible: TanStack Query holds the interval while the document is hidden
// and reads a read older than the interval when it is shown again.

import { type QueryKey, type UseQueryResult, useQuery } from "@tanstack/react-query";
import { type ReactNode, useId } from "react";
import { useTranslation } from "react-i18next";

import { problemText } from "../lib/api";
import { DASHBOARD_REFRESH_MS } from "../lib/dashboard";
import { Button } from "./ui/button";
import { cn } from "./ui/utils";

/** A read of a part: its query, read again every dashboard.refresh_interval while the page is visible. */
export function useDashboardRead<T>(
  query: { queryKey: QueryKey; queryFn: (context: { signal: AbortSignal }) => Promise<T> },
  enabled = true,
): UseQueryResult<T> {
  return useQuery({
    queryKey: query.queryKey,
    queryFn: ({ signal }) => query.queryFn({ signal }),
    enabled,
    refetchInterval: DASHBOARD_REFRESH_MS,
    refetchIntervalInBackground: false,
    staleTime: DASHBOARD_REFRESH_MS,
  });
}

export interface DashboardPartProps {
  title: string;
  /** What the part counts. */
  hint: string;
  /** The part's reads; its body shows once each has data. */
  reads: readonly UseQueryResult[];
  /** A failure inside a read that answered, such as that of the previous period; "Try again" reads them again. */
  error?: unknown;
  testId: string;
  className?: string;
  children: () => ReactNode;
}

export function DashboardPart({
  title,
  hint,
  reads,
  error,
  testId,
  className,
  children,
}: DashboardPartProps) {
  const { t } = useTranslation();
  const id = useId();
  const errored = reads.filter((r) => r.isError);
  const failed = errored.length > 0 ? errored : error === undefined ? [] : reads;
  const problem = errored.length > 0 ? errored[0]?.error : error;
  const pending = reads.some((r) => r.data === undefined);
  return (
    <section
      aria-labelledby={id}
      aria-busy={reads.some((r) => r.isFetching)}
      className={cn("flex min-w-0 flex-col gap-3 rounded-lg border bg-card p-4", className)}
      data-testid={testId}
    >
      <div className="flex flex-col gap-0.5">
        <h3 id={id} className="text-sm font-semibold">
          {title}
        </h3>
        <p className="text-xs text-muted-foreground" data-testid="dashboard-part-hint">
          {hint}
        </p>
      </div>
      {failed.length > 0 ? (
        <div className="flex flex-col items-start gap-2" data-testid="dashboard-part-error">
          <p className="text-sm text-destructive" role="alert">
            {problemText(t, problem)}
          </p>
          <Button
            size="sm"
            variant="outline"
            onClick={() => {
              for (const read of failed) {
                void read.refetch();
              }
            }}
          >
            {t("dashboard.tryAgain")}
          </Button>
        </div>
      ) : pending ? (
        <div className="flex flex-col gap-2" role="status" data-testid="dashboard-part-loading">
          <span className="sr-only">{t("common.loading")}</span>
          <div className="h-8 w-24 animate-pulse rounded-md bg-muted" />
          <div className="h-3 w-40 max-w-full animate-pulse rounded bg-muted" />
        </div>
      ) : (
        children()
      )}
    </section>
  );
}
