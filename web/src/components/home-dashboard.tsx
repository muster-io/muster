// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// "Dashboard" on the Home page (C-40.FR-1, FR-2, FR-8, FR-11, FR-12): under "I am an Assignee" and "On call now", its
// title with "Learn more" beside it, to its section of the guide; the period and the filters of the statistics page,
// which the Home page keeps in its URL so that a view is a link, "Refresh", "Open in Statistics" with the same period
// and filters, and the parts: the figures, "Open now", the chart per day, "Who was Paged" and "Noisy alerts". Below 640
// CSS pixels the filters open in a sheet; from there they show in a panel under the header. The figures and the chart
// read the period and the period before it once, and each table its own statistics; "Open now" reads the counts of the
// Alert Group list, which the hints of the live stream read again. "Refresh" reads every part again.

import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { RefreshCwIcon, SlidersHorizontalIcon } from "lucide-react";
import { useId, useMemo, useState, useSyncExternalStore } from "react";
import { useTranslation } from "react-i18next";

import {
  countsQuery,
  dashboardStatisticsParams,
  openNowParams,
  pageStatisticsParams,
  pageStatisticsQuery,
  periodStatisticsQuery,
  titleStatisticsParams,
  titleStatisticsQuery,
} from "../lib/dashboard";
import {
  type PeriodFilterSearch,
  activeFilterCount,
  periodFilterSearch,
} from "../lib/statistics-search";
import { useTimeFormat } from "../lib/time";
import { DashboardChart } from "./dashboard-chart";
import { AlertGroupsFigure, OpenNowFigure, TimeFigure } from "./dashboard-figures";
import { DashboardNoisyTable } from "./dashboard-noisy-table";
import { DashboardPagedTable } from "./dashboard-paged-table";
import { DocsLink } from "./docs-link";
import { PeriodPicker, StatisticsFilters } from "./statistics-filters";
import { Alert, AlertDescription } from "./ui/alert";
import { Button, buttonVariants } from "./ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "./ui/dialog";
import { cn } from "./ui/utils";

/** The width from which the filters show in a panel instead of a sheet (Tailwind's sm). */
const PANEL = "(min-width: 640px)";

function subscribePanel(callback: () => void): () => void {
  const query = window.matchMedia(PANEL);
  query.addEventListener("change", callback);
  return () => query.removeEventListener("change", callback);
}

function usePanelLayout(): boolean {
  return useSyncExternalStore(subscribePanel, () => window.matchMedia(PANEL).matches);
}

export interface HomeDashboardProps {
  /** The period and the filters of the URL of the Home page. */
  search: PeriodFilterSearch;
  onChange: (patch: Partial<PeriodFilterSearch>) => void;
}

export function HomeDashboard({ search, onChange }: HomeDashboardProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const { timeZone } = useTimeFormat();
  const panel = usePanelLayout();
  const panelId = useId();
  const [open, setOpen] = useState(() => activeFilterCount(search) > 0);
  const [sheet, setSheet] = useState(false);
  // The presets count back from when the page opened or the period was chosen, so the view holds still.
  const [at, setAt] = useState(() => Date.now());
  const update = (patch: Partial<PeriodFilterSearch>) => {
    if ("period" in patch) {
      setAt(Date.now());
    }
    onChange(patch);
  };
  const params = useMemo(
    () => dashboardStatisticsParams(search, timeZone, at),
    [search, timeZone, at],
  );
  const period =
    typeof params === "string" ? undefined : periodStatisticsQuery(params, search, timeZone);
  const paged =
    typeof params === "string" ? undefined : pageStatisticsQuery(pageStatisticsParams(params));
  const noisy =
    typeof params === "string" ? undefined : titleStatisticsQuery(titleStatisticsParams(params));
  const openNow = openNowParams(search);

  const refresh = () => {
    const keys = [
      countsQuery(openNow).queryKey,
      countsQuery({ ...openNow, unclaimed: true }).queryKey,
      ...(period === undefined ? [] : [period.queryKey]),
      ...(paged === undefined ? [] : [paged.queryKey]),
      ...(noisy === undefined ? [] : [noisy.queryKey]),
    ];
    for (const queryKey of keys) {
      void queryClient.refetchQueries({ queryKey, exact: true });
    }
  };

  // New Matchers are checked by the server first, through the counts, which take them whatever the period; a refused
  // one leaves the URL as it was, and the field shows why.
  const applyMatchers = async (next: string[]) => {
    if (next.length > 0) {
      await queryClient.fetchQuery({ ...countsQuery({ ...openNow, label: next }), staleTime: 0 });
    }
    update({ label: next.length > 0 ? next : undefined });
  };

  const active = activeFilterCount(search);
  const filters = (grid: boolean) => (
    <StatisticsFilters
      search={search}
      onChange={update}
      applyMatchers={applyMatchers}
      firstAcknowledgedByHint={t("dashboard.filters.firstAcknowledgedByHint")}
      layout={grid ? "grid" : "column"}
    />
  );
  return (
    <section
      className="flex min-w-0 flex-col gap-4"
      aria-labelledby="home-dashboard-title"
      data-testid="home-dashboard"
    >
      <div className="flex flex-col gap-0.5">
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <h2 id="home-dashboard-title" className="text-lg font-semibold">
            {t("dashboard.title")}
          </h2>
          <DocsLink to="page.dashboard" kind="learn_more" about={t("docs.guides.dashboard")} />
        </div>
        <p className="text-sm text-muted-foreground">{t("dashboard.hint", { timeZone })}</p>
      </div>
      <div
        className="flex min-w-0 flex-wrap items-end gap-3"
        role="group"
        aria-label={t("dashboard.controls")}
      >
        <div className="w-full min-w-0 sm:w-80">
          <PeriodPicker search={search} timeZone={timeZone} onChange={update} />
        </div>
        <div className="flex min-w-0 flex-wrap gap-2">
          <Button
            variant="outline"
            onClick={() => (panel ? setOpen((prev) => !prev) : setSheet(true))}
            aria-expanded={panel ? open : undefined}
            aria-controls={panel && open ? panelId : undefined}
            aria-haspopup={panel ? undefined : "dialog"}
            data-testid="dashboard-filters-button"
          >
            <SlidersHorizontalIcon aria-hidden="true" />
            {active > 0
              ? t("alertGroups.filters.buttonActive", { count: active })
              : t("alertGroups.filters.button")}
          </Button>
          <Button variant="outline" onClick={refresh} data-testid="dashboard-refresh">
            <RefreshCwIcon aria-hidden="true" />
            {t("dashboard.refresh")}
          </Button>
          <Link
            to="/statistics"
            search={periodFilterSearch(search)}
            className={cn(buttonVariants({ variant: "outline" }))}
            data-testid="dashboard-open-statistics"
          >
            {t("dashboard.openInStatistics")}
          </Link>
        </div>
      </div>
      {panel && open && (
        <div
          id={panelId}
          className="rounded-lg border p-3"
          role="group"
          aria-label={t("alertGroups.filters.title")}
        >
          {filters(true)}
        </div>
      )}
      {!panel && (
        <Dialog open={sheet} onOpenChange={setSheet}>
          <DialogContent
            closeLabel={t("common.close")}
            className="top-0 right-0 bottom-0 left-auto flex h-dvh max-h-dvh w-full max-w-[min(24rem,100%)] translate-x-0 translate-y-0 flex-col gap-4 overflow-y-auto rounded-none sm:max-w-sm"
          >
            <DialogHeader>
              <DialogTitle>{t("alertGroups.filters.title")}</DialogTitle>
            </DialogHeader>
            {filters(false)}
            <Button onClick={() => setSheet(false)}>{t("dashboard.filters.done")}</Button>
          </DialogContent>
        </Dialog>
      )}
      {typeof params === "string" && (
        <Alert variant="destructive">
          <AlertDescription className="text-current">
            {params === "invalid"
              ? t("statistics.period.invalid")
              : t("statistics.period.incomplete")}
          </AlertDescription>
        </Alert>
      )}
      <div
        className="grid min-w-0 gap-4 sm:grid-cols-2 xl:grid-cols-4"
        data-testid="dashboard-figures"
      >
        {period !== undefined && (
          <>
            <AlertGroupsFigure query={period} search={search} />
            <TimeFigure kind="acknowledge" query={period} search={search} />
            <TimeFigure kind="resolve" query={period} search={search} />
          </>
        )}
        <OpenNowFigure search={search} />
      </div>
      {period !== undefined && <DashboardChart query={period} timeZone={timeZone} />}
      {paged !== undefined && <DashboardPagedTable query={paged} />}
      {noisy !== undefined && <DashboardNoisyTable query={noisy} search={search} />}
    </section>
  );
}
